package mcpserver

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"messwa/internal/config"
	"messwa/internal/store"
)

func TestSaleViews(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 11, 12, 13, 52, 0, 0, time.UTC)
	cfg := config.Default()
	cfg.Sell.SmartHaggle = true
	s := New(cfg, st, nil)
	s.SetClock(func() time.Time { return now })

	// An earlier try for the same meal, cancelled.
	old, err := st.CreateSellTask(ctx, store.SellTask{Date: "2026-11-12", Meal: "lunch", MinPaise: 1000, MaxPaise: 4000, CreatedAt: now.Add(-time.Hour), EndsAt: now.Add(38 * time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	st.EndSellTask(ctx, old, store.TaskCancelled, "cancelled", now.Add(-40*time.Minute))
	id, err := st.CreateSellTask(ctx, store.SellTask{Date: "2026-11-12", Meal: "lunch", MinPaise: 1000, MaxPaise: 4000, Mess: "kadamba", Diet: "veg",
		CreatedAt: now.Add(-32 * time.Minute), EndsAt: now.Add(38 * time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	st.SetSellTaskTarget(ctx, id, 3000)

	// Two posts: one went up and got buried under 23 others, one failed.
	posted := now.Add(-31 * time.Minute)
	st.ClaimOfferPost(ctx, id, "a@g.us", "o1", 0, posted)
	st.SetOfferState(ctx, id, "o1", store.OfferPosted)
	st.ClaimOfferPost(ctx, id, "b@g.us", "o2", 0, posted)
	st.SetOfferFailed(ctx, id, "o2", "server returned error 479")
	mine := &store.Listing{Seller: "me", Kind: "sell", Meal: "lunch", MealDate: "2026-11-12", MealEnd: now.Add(38 * time.Minute), FirstSeen: posted, LastSeen: posted}
	st.CreateListing(ctx, mine)
	st.AddPost(ctx, store.Post{Chat: "a@g.us", ID: "o1", ListingID: mine.ID, Sender: "me", TS: posted, Text: "sell"})
	for i := range 23 {
		l := &store.Listing{Seller: fmt.Sprint(i), Kind: "sell", Meal: "lunch", MealDate: "2026-11-12", MealEnd: now, FirstSeen: now, LastSeen: now}
		st.CreateListing(ctx, l)
		st.AddPost(ctx, store.Post{Chat: "a@g.us", ID: fmt.Sprint("p", i), ListingID: l.ID, Sender: fmt.Sprint(i), TS: posted.Add(time.Duration(i+1) * time.Minute), Text: "sell"})
	}

	// Mikhail went below the lowest and needs you. Only his reading is
	// stored, never his words.
	mikhail := "911111111111@s.whatsapp.net"
	st.AddSellTaskBuyer(ctx, id, mikhail, "", now.Add(-14*time.Minute))
	st.ClaimNegotiationMessage(ctx, id, mikhail, 0, store.Negotiation{Ask: 3000, BotMsgs: 1, LastOffer: 1500, StartedAt: now})
	st.ParkSellTaskBuyer(ctx, id, mikhail, "offered ₹15 after the bot's lowest of ₹30")
	for _, e := range []store.SellEvent{
		{Kind: store.EventRead, N: 1000, Text: "offer"},
		{Kind: store.EventBotSaid, N: 3000, Text: "₹30 is the lowest I can do"},
		{Kind: store.EventRead, N: 1500, Text: "offer"},
		{Kind: store.EventParked, Text: "offered ₹15 after the bot's lowest of ₹30"},
		{Kind: store.EventJoined, Peer: "someone-else"},
	} {
		if e.Peer == "" {
			e.Peer = mikhail
		}
		e.TaskID, e.At = id, now.Add(-12*time.Minute)
		if err := st.AddSellTaskEvent(ctx, e); err != nil {
			t.Fatal(err)
		}
	}

	vs, err := s.SaleViews(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// The cancelled try ended 40 minutes ago, past the linger.
	if len(vs) != 1 {
		t.Fatalf("views = %+v", vs)
	}
	v := vs[0]
	if v.ID != id || v.Min != 10 || v.Max != 40 || v.Target != 30 || !v.Negotiates {
		t.Fatalf("view = %+v", v)
	}
	// 38 minutes left of the 2-hour slide from ₹30 to ₹10, in ₹5 steps.
	if v.Lowest != 20 || v.Held || !v.Smart {
		t.Fatalf("lowest = %v held = %v", v.Lowest, v.Held)
	}
	if len(v.Posts) != 2 || v.Posts[0].After != 23 || v.Posts[1].State != "failed" || v.Posts[1].Error != "server returned error 479" {
		t.Fatalf("posts = %+v", v.Posts)
	}
	if len(v.Listings) != 1 || v.Listings[0] != mine.ID {
		t.Fatalf("listings = %v", v.Listings)
	}
	b := v.Buyers[0]
	if b.Key != "+911111111111" || b.State != store.BuyerParked || b.Offer != 15 || b.Ask != 30 || len(b.Events) != 4 {
		t.Fatalf("buyer = %+v", b)
	}
	if len(v.History) != 2 || v.History[0].State != store.TaskCancelled || v.History[1].Buyers != 1 {
		t.Fatalf("history = %+v", v.History)
	}

	// Two active buyers don't hold the price; a third does.
	for i, peer := range []string{"922222222222@s.whatsapp.net", "933333333333@s.whatsapp.net", "944444444444@s.whatsapp.net"} {
		st.AddSellTaskBuyer(ctx, id, peer, "", now)
		st.ClaimNegotiationMessage(ctx, id, peer, 0, store.Negotiation{Ask: 4000, BotMsgs: 1, StartedAt: now})
		vs, _ = s.SaleViews(ctx)
		if held := i == 2; vs[0].Held != held || (held && vs[0].Lowest != 30) || (!held && vs[0].Lowest != 20) {
			t.Fatalf("%d active: lowest = %v held = %v", i+1, vs[0].Lowest, vs[0].Held)
		}
	}

	// Without smart haggle the bot takes the floor, whoever is active.
	cfg.Sell.SmartHaggle = false
	vs, _ = s.SaleViews(ctx)
	if v := vs[0]; v.Lowest != 10 || v.Target != 10 || v.Held || v.Smart {
		t.Fatalf("plain: %+v", v)
	}
}

func TestSaleViewFriend(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 11, 13, 20, 0, 0, 0, time.UTC)
	s := New(config.Default(), st, nil)
	s.SetClock(func() time.Time { return now })
	slot, err := st.AddFriendMeal(ctx, store.FriendMeal{Date: "2026-11-13", Slot: "dinner", Mess: "kadamba-nonveg", Friend: "Ravi", QR: []byte("png")})
	if err != nil {
		t.Fatal(err)
	}
	for _, meal := range []string{slot, "lunch"} {
		if _, err := st.CreateSellTask(ctx, store.SellTask{Date: "2026-11-13", Meal: meal, MinPaise: 5000, MaxPaise: 5000, CreatedAt: now, EndsAt: now.Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	vs, err := s.SaleViews(ctx)
	if err != nil || len(vs) != 2 {
		t.Fatalf("views %+v %v", vs, err)
	}
	for _, v := range vs {
		switch v.Meal {
		case slot:
			if v.BaseMeal != "dinner" || !v.ForFriend || v.Friend != "Ravi" {
				t.Errorf("friend's view %+v", v)
			}
		case "lunch":
			if v.BaseMeal != "lunch" || v.ForFriend || v.Friend != "" {
				t.Errorf("own view %+v", v)
			}
		}
	}
}

func TestQuietUntil(t *testing.T) {
	silence := 2 * time.Minute
	ev := func(at int64, kind string) SaleEvent { return SaleEvent{At: at, Kind: kind} }
	for _, c := range []struct {
		name   string
		events []SaleEvent
		want   int64
	}{
		{"nothing said yet", []SaleEvent{ev(100, store.EventRead)}, 0},
		{"silence after the last message", []SaleEvent{ev(100, store.EventBotSaid), ev(130, store.EventRead), ev(160, store.EventBotSaid)}, 160 + 120},
		{"the session limit comes first", []SaleEvent{ev(100, store.EventBotSaid), ev(400, store.EventBotSaid)}, 100 + 360},
		{"a revival starts the clock again", []SaleEvent{ev(100, store.EventBotSaid), ev(900, store.EventTimedOut), ev(1000, store.EventRevived), ev(1010, store.EventBotSaid)}, 1010 + 120},
	} {
		if got := quietUntil(c.events, silence); got != c.want {
			t.Errorf("%s: got %d, want %d", c.name, got, c.want)
		}
	}
	// A silence longer than the limit stretches the limit to match.
	if got := quietUntil([]SaleEvent{ev(100, store.EventBotSaid), ev(500, store.EventBotSaid)}, 10*time.Minute); got != 100+600 {
		t.Errorf("long silence: got %d, want %d", got, 100+600)
	}
}

type fakeQueueSell struct {
	pos, total, waitPos int
	nextAt              time.Time
	queued              bool
}

func (f fakeQueueSell) Start(context.Context, int64, string, string, int, int, string) (int64, error) {
	return 0, nil
}
func (f fakeQueueSell) Cancel(context.Context, int64, bool) error        { return nil }
func (f fakeQueueSell) SetPrices(context.Context, int64, int, int) error { return nil }
func (f fakeQueueSell) QueueStatus(int64) (int, int, int, time.Time, bool) {
	return f.pos, f.total, f.waitPos, f.nextAt, f.queued
}

func TestSaleViewIncludesQueueStatus(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s := New(config.Default(), st, nil)
	now := time.Unix(1795225560, 0)
	s.SetClock(func() time.Time { return now })
	next := now.Add(3 * time.Minute)
	s.SetSellTasks(fakeQueueSell{pos: 2, total: 5, waitPos: 1, nextAt: next, queued: true})

	id, err := st.CreateSellTask(ctx, store.SellTask{
		Date: "2026-11-21", Meal: "breakfast", MinPaise: 2500, MaxPaise: 3500,
		Mess: "kadamba", Diet: "veg", CreatedAt: now, EndsAt: now.Add(2 * time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	views, err := s.SaleViews(ctx)
	if err != nil || len(views) != 1 {
		t.Fatalf("SaleViews = %+v, %v", views, err)
	}
	q := views[0].Queue
	if q == nil || q.Position != 2 || q.Total != 5 || q.WaitPos != 1 || q.NextAt != next.Unix() {
		t.Fatalf("SaleView.Queue = %+v, want pos=2 total=5 waitPos=1 next=%d", q, next.Unix())
	}
	out, err := s.sellTask(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if out.Queue == nil || out.Queue.Position != 2 || out.Queue.Total != 5 || out.Queue.WaitPos != 1 || out.Queue.NextAt == "" {
		t.Fatalf("SellTaskOut.Queue = %+v", out.Queue)
	}
}
