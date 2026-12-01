package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"messwa/internal/accounts"
	"messwa/internal/config"
	"messwa/internal/mcpserver"
	"messwa/internal/notify"
	"messwa/internal/store"
)

type fakeReminderFinder struct {
	calls int
	due   map[string]bool
	list  []notify.Reminder
	err   error
}

func (f *fakeReminderFinder) Find(_ context.Context, _ *accounts.User, due map[string]bool) ([]notify.Reminder, error) {
	f.calls++
	f.due = due
	return f.list, f.err
}

func TestSellNoticesSold(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "sold.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	cfg := config.Default()
	loc := cfg.Location()
	// FinishDelivery stamps sent_at with time.Now(), so align the server clock with it.
	now := time.Now().In(loc)
	today := now.Format("2006-01-02")

	// 1) Bot-sold lunch (verified, blank BuyerName -> falls back to phone) — should notify.
	d1 := store.Delivery{Date: today, Meal: "lunch", Peer: "919876543210@s.whatsapp.net", Amount: "45.00", ImageHash: "h", ArmedAt: now.Add(-15 * time.Minute)}
	if _, err := st.ArmDelivery(ctx, d1); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ClaimDelivery(ctx, d1, store.Payment{ID: "p1", At: now.Add(-10 * time.Minute)}, "m1"); err != nil {
		t.Fatal(err)
	}
	if err := st.FinishDelivery(ctx, d1, "m1"); err != nil {
		t.Fatal(err)
	}

	// 2) Bot-sold dinner extra paid by image — should notify with "double check once".
	d2 := store.Delivery{Date: today, Meal: "dinner#e1", Extra: "Chicken Biryani", Peer: "919800001111@s.whatsapp.net", Amount: "70.00", ImageHash: "h", ArmedAt: now.Add(-12 * time.Minute)}
	if _, err := st.ArmDelivery(ctx, d2); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ClaimDelivery(ctx, d2, store.Payment{ID: "p2", At: now.Add(-5 * time.Minute), BuyerName: "Priya", Kind: store.PaidByImage}, "m2"); err != nil {
		t.Fatal(err)
	}
	if err := st.FinishDelivery(ctx, d2, "m2"); err != nil {
		t.Fatal(err)
	}

	// 3) Friend's meal — must NOT notify.
	dFriend := store.Delivery{Date: today, Meal: "lunch#f1", Peer: "919811112222@s.whatsapp.net", Amount: "40.00", ImageHash: "h", ArmedAt: now.Add(-12 * time.Minute)}
	if _, err := st.ArmDelivery(ctx, dFriend); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ClaimDelivery(ctx, dFriend, store.Payment{ID: "p3", At: now.Add(-4 * time.Minute), BuyerName: "Asha"}, "m3"); err != nil {
		t.Fatal(err)
	}
	if err := st.FinishDelivery(ctx, dFriend, "m3"); err != nil {
		t.Fatal(err)
	}

	// 4) Manual sale via CLI mark-sold (default "" payment kind) — must NOT notify.
	if _, err := st.RecordManualSale(ctx, store.ManualSale{
		Date: today, Meal: "breakfast", Peer: "919822223333@s.whatsapp.net",
		Amount: "35.00", BuyerName: "Sam", At: now.Add(-2 * time.Minute),
	}, false); err != nil {
		t.Fatal(err)
	}

	// 5) Manual sale via CLI mark-sold with PaidOther — must NOT notify.
	if _, err := st.RecordManualSale(ctx, store.ManualSale{
		Date: today, Meal: "snacks", Peer: "919833334444@s.whatsapp.net",
		Amount: "20.00", BuyerName: "Dev", Kind: store.PaidOther, At: now.Add(-2 * time.Minute),
	}, false); err != nil {
		t.Fatal(err)
	}

	// 6) Armed row overwritten by CLI mark-sold (no payment_id) — must NOT notify.
	dArmedManual := store.Delivery{Date: today, Meal: "dinner", Peer: "919844445555@s.whatsapp.net", Amount: "50.00", ImageHash: "h", ArmedAt: now.Add(-10 * time.Minute)}
	if _, err := st.ArmDelivery(ctx, dArmedManual); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RecordManualSale(ctx, store.ManualSale{
		Date: today, Meal: "dinner", Peer: "919844445555@s.whatsapp.net",
		Amount: "50.00", BuyerName: "Neha", Kind: store.PaidByImage, At: now.Add(-1 * time.Minute),
	}, false); err != nil {
		t.Fatal(err)
	}

	cfg.Sell.Nudge = false // isolate sold notices
	srv := mcpserver.New(cfg, st, nil)
	srv.SetClock(func() time.Time { return time.Now().In(loc) })

	sn := &sellNotices{
		userID: 1,
		srv:    srv,
		st:     st,
		user: func(context.Context) (*accounts.User, error) {
			return &accounts.User{ID: 1, Role: accounts.Admin, Status: accounts.Active}, nil
		},
		finder: &fakeReminderFinder{},
		log:    slog.New(slog.NewTextHandler(io.Discard, nil)),
	}

	got, err := sn.Notices(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d notices, want 2 (only bot sales): %+v", len(got), got)
	}
	var sawLunchPhone, sawExtraUnverified bool
	for _, n := range got {
		if n.Kind != notify.KindSold {
			t.Fatalf("unexpected kind %q", n.Kind)
		}
		if strings.Contains(n.Body, "Sold to +919876543210") && !strings.Contains(n.Body, "double check") {
			sawLunchPhone = true
		}
		if strings.Contains(n.Body, "Sold to Priya") && strings.Contains(n.Body, "double check once") {
			sawExtraUnverified = true
		}
	}
	if !sawLunchPhone || !sawExtraUnverified {
		t.Fatalf("missing expected sold notices: lunchPhone=%v extra=%v (%+v)", sawLunchPhone, sawExtraUnverified, got)
	}

	// Disabling KindSold in alerts.kinds skips sold notices.
	cfg.Alerts.Kinds = []string{"refund"}
	got, err = sn.Notices(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("got %d notices with sold disabled, want 0", len(got))
	}
}

func TestSellNoticesReminders(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "rem.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	cfg := config.Default()
	loc := cfg.Location()
	now := time.Date(2026, 11, 30, 12, 5, 0, 0, loc)
	srv := mcpserver.New(cfg, st, nil)
	srv.SetClock(func() time.Time { return now })

	lunchStart := time.Date(2026, 11, 30, 12, 30, 0, 0, loc)
	lunchEnd := time.Date(2026, 11, 30, 14, 30, 0, 0, loc)
	finder := &fakeReminderFinder{
		list: []notify.Reminder{
			{Date: "2026-11-30", Meal: "lunch", Mess: "kadamba", Start: lunchStart, End: lunchEnd, Ask: 45},
		},
	}
	sn := &sellNotices{
		userID: 1,
		srv:    srv,
		st:     st,
		user: func(context.Context) (*accounts.User, error) {
			return &accounts.User{ID: 1, Role: accounts.Admin, Status: accounts.Active}, nil
		},
		finder: finder,
		log:    slog.New(slog.NewTextHandler(io.Discard, nil)),
	}

	got, err := sn.Notices(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Kind != notify.KindSellReminder || got[0].Body != "Kadamba lunch, in 25m" {
		t.Fatalf("got %+v, want 1 lunch reminder in 25m", got)
	}
	if !finder.due["2026-11-30|lunch"] {
		t.Fatalf("finder did not receive due meal key: %+v", finder.due)
	}

	// Cached on immediate re-poll.
	if _, err := sn.Notices(ctx); err != nil {
		t.Fatal(err)
	}
	if finder.calls != 1 {
		t.Fatalf("finder.calls = %d, want 1 (cached)", finder.calls)
	}

	// Invalidate forces an immediate refresh (e.g. when a sale starts).
	sn.Invalidate()
	if _, err := sn.Notices(ctx); err != nil {
		t.Fatal(err)
	}
	if finder.calls != 2 {
		t.Fatalf("after Invalidate expected refresh, calls=%d", finder.calls)
	}

	// When a failed reminder reaches its RetryAfter (1m < 3m), reminders re-checks
	// immediately so a meal dealt with meanwhile isn't retried.
	if err := st.RecordAlertOutcome(ctx, 1, notify.ChannelWebPush, []string{got[0].ID}, store.AlertFailed, "503", now.Add(time.Minute), now); err != nil {
		t.Fatal(err)
	}
	now = now.Add(30 * time.Second) // before RetryAfter: still cached
	if _, err := sn.Notices(ctx); err != nil {
		t.Fatal(err)
	}
	if finder.calls != 2 {
		t.Fatalf("before RetryAfter expected cached, calls=%d", finder.calls)
	}
	now = now.Add(35 * time.Second) // past RetryAfter: forces fresh check
	if _, err := sn.Notices(ctx); err != nil {
		t.Fatal(err)
	}
	if finder.calls != 3 {
		t.Fatalf("at RetryAfter expected refresh before retry, calls=%d", finder.calls)
	}

	// Once a failed reminder exhausts MaxFailedAttempts, it stops forcing refreshes
	// and falls back to the 10m cache.
	for i := 1; i < notify.MaxFailedAttempts; i++ {
		if err := st.RecordAlertOutcome(ctx, 1, notify.ChannelWebPush, []string{got[0].ID}, store.AlertFailed, "503", now.Add(time.Minute), now); err != nil {
			t.Fatal(err)
		}
	}
	now = now.Add(reminderRecheckSoon + time.Second) // past RetryAfter and 3m, within 10m
	if _, err := sn.Notices(ctx); err != nil {
		t.Fatal(err)
	}
	if finder.calls != 3 {
		t.Fatalf("exhausted failed reminder still forced refresh, calls=%d", finder.calls)
	}

	// Once AlertSent, recheck cadence drops to reminderRecheck (10m).
	if err := st.RecordAlertOutcome(ctx, 1, notify.ChannelWebPush, []string{got[0].ID}, store.AlertSent, "", time.Time{}, now); err != nil {
		t.Fatal(err)
	}
	now = now.Add(reminderRecheckSoon + time.Second)
	if _, err := sn.Notices(ctx); err != nil {
		t.Fatal(err)
	}
	if finder.calls != 3 {
		t.Fatalf("after AlertSent expected 10m cache, calls=%d", finder.calls)
	}

	// Portal error returns no stale reminders and backs off for reminderRecheckSoon (3m).
	finder.err = errors.New("portal down")
	now = now.Add(reminderRecheck)
	got, err = sn.Notices(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("portal error leaked stale reminders: %+v", got)
	}
	if finder.calls != 4 {
		t.Fatalf("finder.calls = %d, want 4", finder.calls)
	}
	now = now.Add(time.Minute) // still in 3m error backoff
	if _, err := sn.Notices(ctx); err != nil {
		t.Fatal(err)
	}
	if finder.calls != 4 {
		t.Fatalf("finder retried too soon after error: calls=%d", finder.calls)
	}
	now = now.Add(reminderRecheckSoon)
	finder.err = nil
	if _, err := sn.Notices(ctx); err != nil {
		t.Fatal(err)
	}
	if finder.calls != 5 {
		t.Fatalf("finder didn't retry after error backoff: calls=%d", finder.calls)
	}

	// Turning sell.nudge off suppresses reminders.
	cfg.Sell.Nudge = false
	got, err = sn.Notices(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("got reminder while sell.nudge=false: %+v", got)
	}
}

func TestSellNoticesLiveCard(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "live.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	cfg := config.Default()
	cfg.Sell.Nudge = false
	loc := cfg.Location()
	now := time.Now().In(loc).Truncate(time.Second)
	srv := mcpserver.New(cfg, st, nil)
	srv.SetClock(func() time.Time { return now })
	sn := &sellNotices{
		userID: 1,
		srv:    srv,
		st:     st,
		user: func(context.Context) (*accounts.User, error) {
			return &accounts.User{ID: 1, Role: accounts.Admin, Status: accounts.Active}, nil
		},
		finder: &fakeReminderFinder{},
		log:    slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	card := func() *notify.Notice {
		t.Helper()
		got, err := sn.Notices(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var out *notify.Notice
		for i := range got {
			if strings.HasPrefix(got[i].ID, "live:") {
				if out != nil {
					t.Fatalf("two live cards: %+v", got)
				}
				out = &got[i]
			}
		}
		return out
	}
	markSent := func(n *notify.Notice) {
		t.Helper()
		if err := st.RecordAlertOutcome(ctx, 1, notify.ChannelWebPush, []string{n.ID}, store.AlertSent, "", time.Time{}, now); err != nil {
			t.Fatal(err)
		}
	}

	today := now.Format("2006-01-02")
	id, err := st.CreateSellTask(ctx, store.SellTask{Date: today, Meal: "lunch", Mess: "kadamba", MinPaise: 3500, MaxPaise: 4500, CreatedAt: now, EndsAt: now.Add(3 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	// A friend's meal never gets a card.
	if _, err := st.CreateSellTask(ctx, store.SellTask{Date: today, Meal: "dinner#f1", MinPaise: 3000, MaxPaise: 4000, CreatedAt: now, EndsAt: now.Add(8 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if c := card(); c != nil {
		t.Fatalf("card before anything was posted: %+v", c)
	}

	if err := st.ClaimOfferPost(ctx, id, "g1@g.us", "ox", 0, now); err != nil {
		t.Fatal(err)
	}
	if err := st.SetOfferState(ctx, id, "ox", store.OfferPosted); err != nil {
		t.Fatal(err)
	}
	posted := card()
	if posted == nil || posted.Tag != notify.LiveTag(id) || posted.Quiet || posted.Body != "Kadamba lunch · asking ₹45" {
		t.Fatalf("posted card = %+v", posted)
	}
	markSent(posted)
	// Repolling with no change keeps the exact same ID and quiet flag.
	if same := card(); same == nil || same.ID != posted.ID || same.Quiet != posted.Quiet {
		t.Fatalf("unchanged repoll = %+v, want %+v", same, posted)
	}

	// A second group finishing and a price edit both get quiet redraws.
	if err := st.ClaimOfferPost(ctx, id, "g2@g.us", "oxx", 0, now); err != nil {
		t.Fatal(err)
	}
	if err := st.SetOfferState(ctx, id, "oxx", store.OfferPosted); err != nil {
		t.Fatal(err)
	}
	posted2 := card()
	if posted2 == nil || posted2.ID == posted.ID || !posted2.Quiet || posted2.Body != "Kadamba lunch · asking ₹45 in 2 groups" {
		t.Fatalf("second group card = %+v", posted2)
	}
	markSent(posted2)
	if _, err := st.SetSellTaskPrices(ctx, id, 3500, 4800); err != nil {
		t.Fatalf("set prices: %v", err)
	}
	postedPrice := card()
	if postedPrice == nil || postedPrice.ID == posted2.ID || !postedPrice.Quiet || postedPrice.Body != "Kadamba lunch · asking ₹48 in 2 groups" {
		t.Fatalf("repriced posted card = %+v", postedPrice)
	}
	markSent(postedPrice)
	if _, err := st.SetSellTaskPrices(ctx, id, 3500, 4500); err != nil {
		t.Fatalf("restore prices: %v", err)
	}
	markSent(card())

	a, b, cPeer := "919876543210@s.whatsapp.net", "919800001111@s.whatsapp.net", "919800002222@s.whatsapp.net"
	for _, p := range []string{a, b, cPeer} {
		if _, err := st.AddSellTaskBuyer(ctx, id, p, "", now); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.RecordBuyerOffer(ctx, id, a, 4200); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordBuyerOffer(ctx, id, b, 3800); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordBuyerOffer(ctx, id, cPeer, 4500); err != nil {
		t.Fatal(err)
	}
	// A pooled buyer moved to another task does not count here.
	if ok, err := st.MoveSellTaskBuyerFrom(ctx, id, cPeer, []string{store.BuyerQueued}, store.BuyerMoved); err != nil || !ok {
		t.Fatalf("move buyer: %v %v", ok, err)
	}
	hag := card()
	if hag == nil || hag.Tag != posted.Tag || hag.ID == posted.ID || hag.Body != "Best ₹42 from +919876543210 · 2 buyers" {
		t.Fatalf("haggling card = %+v", hag)
	}
	markSent(hag)

	// Dropping one buyer without changing best still produces a new haggling ID.
	if ok, err := st.MoveSellTaskBuyerFrom(ctx, id, b, []string{store.BuyerQueued}, store.BuyerPassed); err != nil || !ok {
		t.Fatalf("pass buyer: %v %v", ok, err)
	}
	hagOne := card()
	if hagOne == nil || hagOne.ID == hag.ID || hagOne.Body != "Best ₹42 from +919876543210" {
		t.Fatalf("after drop-out = %+v (was %+v)", hagOne, hag)
	}
	markSent(hagOne)

	// Buyer a times out (quiet fallback to posted), then revives with the exact
	// same offer via ReviveSellTaskBuyer: must get a fresh revision ID so
	// noticeEligible sends it rather than sticking on posted.
	if ok, err := st.MoveSellTaskBuyerFrom(ctx, id, a, []string{store.BuyerQueued}, store.BuyerTimedOut); err != nil || !ok {
		t.Fatalf("timeout buyer: %v %v", ok, err)
	}
	backAfterTimeout := card()
	if backAfterTimeout == nil || !strings.Contains(backAfterTimeout.ID, "posted") || !backAfterTimeout.Quiet {
		t.Fatalf("fallback posted after timeout = %+v", backAfterTimeout)
	}
	markSent(backAfterTimeout)
	if ok, err := st.ReviveSellTaskBuyer(ctx, id, a); err != nil || !ok {
		t.Fatalf("revive buyer: %v %v", ok, err)
	}
	revived := card()
	if revived == nil || !strings.Contains(revived.ID, "haggling") || revived.ID == hagOne.ID || revived.Body != hagOne.Body {
		t.Fatalf("revived haggling = %+v (earlier %+v)", revived, hagOne)
	}
	markSent(revived)
	if same := card(); same == nil || same.ID != revived.ID {
		t.Fatalf("revived repoll changed ID: %+v vs %+v", same, revived)
	}
	if ok, err := st.MoveSellTaskBuyerFrom(ctx, id, a, []string{store.BuyerNegotiating}, store.BuyerQueued); err != nil || !ok {
		t.Fatalf("requeue a: %v %v", ok, err)
	}
	if ok, err := st.MoveSellTaskBuyerFrom(ctx, id, b, []string{store.BuyerPassed}, store.BuyerQueued); err != nil || !ok {
		t.Fatalf("restore buyer: %v %v", ok, err)
	}
	markSent(card())

	until := now.Add(5 * time.Minute)
	if ok, err := st.MoveSellTaskBuyer(ctx, id, a, store.BuyerQueued, store.BuyerOffered, "42.00", until); err != nil || !ok {
		t.Fatalf("offer buyer: %v %v", ok, err)
	}
	pay := card()
	if pay == nil || pay.Tag != posted.Tag || pay.Body != "+919876543210 is paying, by "+until.Format("3:04pm") || pay.Until.Unix() != until.Unix() {
		t.Fatalf("paying card = %+v", pay)
	}
	markSent(pay)

	// Once PayUntil has elapsed, the lapsed payer is excluded even before
	// sell_task transitions them to timed_out.
	savedNow := now
	now = until
	lapsed := card()
	if lapsed == nil || !strings.Contains(lapsed.ID, "haggling") || lapsed.Body != "Best ₹38 from +919800001111" {
		t.Fatalf("lapsed payer card = %+v", lapsed)
	}
	markSent(lapsed)
	now = savedNow

	// The payer runs out of time: the card goes back to haggling under a
	// fresh revision ID, so it is sent again rather than counted as already sent.
	if ok, err := st.MoveSellTaskBuyer(ctx, id, a, store.BuyerOffered, store.BuyerQueued, "", time.Time{}); err != nil || !ok {
		t.Fatalf("requeue buyer: %v %v", ok, err)
	}
	again := card()
	if again == nil || !strings.Contains(again.ID, "haggling") || again.ID == hag.ID {
		t.Fatalf("haggling again = %+v (first %q)", again, hag.ID)
	}
	markSent(again)

	// If every buyer passes, falling back to posted redraws quietly with a fresh ID.
	for _, p := range []string{a, b} {
		if ok, err := st.MoveSellTaskBuyerFrom(ctx, id, p, []string{store.BuyerQueued}, store.BuyerPassed); err != nil || !ok {
			t.Fatalf("pass %s: %v %v", p, ok, err)
		}
	}
	backToPosted := card()
	if backToPosted == nil || !strings.Contains(backToPosted.ID, "posted") || !backToPosted.Quiet || backToPosted.ID == posted.ID || backToPosted.ID == backAfterTimeout.ID {
		t.Fatalf("fallback posted = %+v", backToPosted)
	}
	for _, p := range []string{a, b} {
		if ok, err := st.MoveSellTaskBuyerFrom(ctx, id, p, []string{store.BuyerPassed}, store.BuyerQueued); err != nil || !ok {
			t.Fatalf("unpass %s: %v %v", p, ok, err)
		}
	}

	// The sale goes through while the task still reads as running: no
	// step may follow, or it would redraw the sold card.
	if ok, err := st.MoveSellTaskBuyerFrom(ctx, id, b, []string{store.BuyerQueued}, store.BuyerBought); err != nil || !ok {
		t.Fatalf("buyer bought: %v %v", ok, err)
	}
	if c := card(); c != nil {
		t.Fatalf("card after the buyer bought: %+v", c)
	}
	if ok, err := st.MoveSellTaskBuyerFrom(ctx, id, b, []string{store.BuyerBought}, store.BuyerQueued); err != nil || !ok {
		t.Fatalf("undo bought: %v %v", ok, err)
	}

	if ok, err := st.EndSellTask(ctx, id, store.TaskExpired, "", now.Add(-time.Minute)); err != nil || !ok {
		t.Fatalf("expire: %v %v", ok, err)
	}
	exp := card()
	if exp == nil || exp.Quiet || exp.Tag != posted.Tag || exp.Body != "Kadamba lunch ended unsold, best offer ₹42" {
		t.Fatalf("expired card = %+v", exp)
	}

	// Sales off in alerts.kinds turns the live card off too.
	cfg.Alerts.Kinds = []string{"refund"}
	if c := card(); c != nil {
		t.Fatalf("card with sales off: %+v", c)
	}
}

func TestSellNoticesLiveCardEdgeCases(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "edge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	cfg := config.Default()
	cfg.Sell.Nudge = false
	now := time.Now().In(cfg.Location()).Truncate(time.Second)
	srv := mcpserver.New(cfg, st, nil)
	srv.SetClock(func() time.Time { return now })
	sn := &sellNotices{
		userID: 1,
		srv:    srv,
		st:     st,
		user: func(context.Context) (*accounts.User, error) {
			return &accounts.User{ID: 1, Role: accounts.Admin, Status: accounts.Active}, nil
		},
		finder: &fakeReminderFinder{},
		log:    slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	today := now.Format("2006-01-02")

	// Expired task that never posted and never had a buyer gets no card.
	unposted, err := st.CreateSellTask(ctx, store.SellTask{Date: today, Meal: "breakfast", MinPaise: 2000, MaxPaise: 3000, CreatedAt: now.Add(-time.Hour), EndsAt: now.Add(-time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := st.EndSellTask(ctx, unposted, store.TaskExpired, "", now.Add(-time.Minute)); err != nil || !ok {
		t.Fatalf("expire unposted: %v %v", ok, err)
	}

	// Task created >24h before expiring (e.g. scheduled the day before) still emits expired.
	old, err := st.CreateSellTask(ctx, store.SellTask{Date: today, Meal: "lunch", Mess: "kadamba", MinPaise: 3000, MaxPaise: 4000, CreatedAt: now.Add(-30 * time.Hour), EndsAt: now.Add(-time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.ClaimOfferPost(ctx, old, "g1@g.us", "o-old", 0, now.Add(-2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := st.SetOfferState(ctx, old, "o-old", store.OfferPosted); err != nil {
		t.Fatal(err)
	}
	if ok, err := st.EndSellTask(ctx, old, store.TaskExpired, "", now.Add(-time.Minute)); err != nil || !ok {
		t.Fatalf("expire old: %v %v", ok, err)
	}

	// Extra meal keeps its full slot in the card URL.
	extraID, err := st.CreateSellTask(ctx, store.SellTask{Date: today, Meal: "dinner#e1", Extra: "Paneer Tikka", MinPaise: 4000, MaxPaise: 5000, CreatedAt: now, EndsAt: now.Add(2 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.ClaimOfferPost(ctx, extraID, "g1@g.us", "o-ex", 0, now); err != nil {
		t.Fatal(err)
	}
	if err := st.SetOfferState(ctx, extraID, "o-ex", store.OfferPosted); err != nil {
		t.Fatal(err)
	}

	got, err := sn.Notices(ctx)
	if err != nil {
		t.Fatal(err)
	}
	byTag := map[string]notify.Notice{}
	for _, n := range got {
		if strings.HasPrefix(n.ID, "live:") {
			byTag[n.Tag] = n
		}
	}
	if _, ok := byTag[notify.LiveTag(unposted)]; ok {
		t.Fatalf("unposted expired task emitted card: %+v", byTag[notify.LiveTag(unposted)])
	}
	if n, ok := byTag[notify.LiveTag(old)]; !ok || !strings.Contains(n.ID, "expired") {
		t.Fatalf("old expired task missing card: %+v", byTag)
	}
	wantURL := "sales.html#sell=" + today + "%7Cdinner%23e1"
	if n, ok := byTag[notify.LiveTag(extraID)]; !ok || n.URL != wantURL {
		t.Fatalf("extra task card = %+v, want URL %q", n, wantURL)
	}

	// Pooled follower task: a friend's task leads the pool and owns the group
	// posts, so the seller's own meal gets its posted (and later expired) card
	// from the pool's shared offers.
	friendLeader, err := st.CreateSellTask(ctx, store.SellTask{Date: today, Meal: "snacks#f1", Mess: "palash", Diet: "veg", MinPaise: 2500, MaxPaise: 3500, CreatedAt: now.Add(-10 * time.Minute), EndsAt: now.Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	for i, g := range []string{"g1@g.us", "g2@g.us"} {
		oid := "op" + strings.Repeat("x", i+1)
		if err := st.ClaimOfferPost(ctx, friendLeader, g, oid, 0, now.Add(-9*time.Minute)); err != nil {
			t.Fatal(err)
		}
		if err := st.SetOfferState(ctx, friendLeader, oid, store.OfferPosted); err != nil {
			t.Fatal(err)
		}
	}
	follower, err := st.CreateSellTask(ctx, store.SellTask{Date: today, Meal: "snacks", Mess: "palash", Diet: "veg", MinPaise: 2500, MaxPaise: 3500, CreatedAt: now.Add(-5 * time.Minute), EndsAt: now.Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	got, err = sn.Notices(ctx)
	if err != nil {
		t.Fatal(err)
	}
	byTag = map[string]notify.Notice{}
	for _, n := range got {
		if strings.HasPrefix(n.ID, "live:") {
			byTag[n.Tag] = n
		}
	}
	if _, ok := byTag[notify.LiveTag(friendLeader)]; ok {
		t.Fatalf("friend leader got a card: %+v", byTag[notify.LiveTag(friendLeader)])
	}
	if n, ok := byTag[notify.LiveTag(follower)]; !ok || n.Body != "Palash snacks · asking ₹35 in 2 groups" {
		t.Fatalf("pooled follower posted card = %+v", n)
	}
	// When the follower expires without ever getting a buyer, it still emits
	// expired because its pool had a posted offer.
	if ok, err := st.EndSellTask(ctx, follower, store.TaskExpired, "", now.Add(-time.Minute)); err != nil || !ok {
		t.Fatalf("expire follower: %v %v", ok, err)
	}
	got, err = sn.Notices(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var followerExp *notify.Notice
	for i := range got {
		if got[i].Tag == notify.LiveTag(follower) {
			followerExp = &got[i]
		}
	}
	if followerExp == nil || !strings.Contains(followerExp.ID, "expired") {
		t.Fatalf("pooled follower expired card = %+v", followerExp)
	}
}
