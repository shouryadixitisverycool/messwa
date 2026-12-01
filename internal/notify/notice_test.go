package notify

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"messwa/internal/config"
	"messwa/internal/store"
	"messwa/internal/webpush"
)

func openNoticeTestStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "notify.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func TestSellReminderNoticeFormatting(t *testing.T) {
	loc, _ := time.LoadLocation("Asia/Kolkata")
	start := time.Date(2026, 11, 30, 12, 30, 0, 0, loc)
	end := time.Date(2026, 11, 30, 14, 30, 0, 0, loc)

	// Upcoming meal: "Kadamba lunch, in 30m"
	r := Reminder{
		Date:  "2026-11-30",
		Meal:  "lunch",
		Mess:  "kadamba",
		Start: start,
		End:   end,
		Ask:   47,
	}
	n := SellReminderNotice(r, start.Add(-30*time.Minute))
	if n.Kind != KindSellReminder {
		t.Fatalf("Kind = %q, want %q", n.Kind, KindSellReminder)
	}
	if n.Body != "Kadamba lunch, in 30m" {
		t.Fatalf("Body = %q, want %q", n.Body, "Kadamba lunch, in 30m")
	}
	if n.URL != "sales.html#sell=2026-11-30%7Clunch" {
		t.Fatalf("URL = %q", n.URL)
	}
	if !n.Until.Equal(end.Add(-ReminderCutoff)) {
		t.Fatalf("Until = %v, want %v", n.Until, end.Add(-ReminderCutoff))
	}
	// Deterministic title for the same meal.
	if n2 := SellReminderNotice(r, start.Add(-20*time.Minute)); n2.Title != n.Title {
		t.Fatalf("title changed across calls: %q vs %q", n.Title, n2.Title)
	}

	// Serving now: "Palash dinner, 1h 55m left"
	dStart := time.Date(2026, 11, 30, 19, 30, 0, 0, loc)
	dEnd := time.Date(2026, 11, 30, 21, 30, 0, 0, loc)
	live := SellReminderNotice(Reminder{
		Date: "2026-11-30", Meal: "dinner", Mess: "palash",
		Start: dStart, End: dEnd, Ask: 50,
	}, dStart.Add(5*time.Minute))
	if live.Body != "Palash dinner, 1h 55m left" {
		t.Fatalf("live Body = %q, want %q", live.Body, "Palash dinner, 1h 55m left")
	}

	// Open meal with attached extras lists them in the body.
	withExtras := SellReminderNotice(Reminder{
		Date: "2026-11-30", Meal: "lunch", Mess: "kadamba",
		Extras: []string{"Egg", "Curd"}, Start: start, End: end, Ask: 45,
	}, start.Add(-30*time.Minute))
	if withExtras.Body != "Kadamba lunch + Egg + Curd, in 30m" {
		t.Fatalf("withExtras Body = %q", withExtras.Body)
	}

	// Standalone extra uses #extras= and mentions the extra name.
	extra := SellReminderNotice(Reminder{
		Date: "2026-11-30", Meal: "dinner", Extra: "Chicken Biryani",
		Start: dStart, End: dEnd, Ask: 70,
	}, dStart.Add(-30*time.Minute))
	if extra.Body != "Chicken Biryani, in 30m" {
		t.Fatalf("extra Body = %q", extra.Body)
	}
	if extra.URL != "sales.html#extras=2026-11-30%7Cdinner" {
		t.Fatalf("extra URL = %q, want #extras=...", extra.URL)
	}

	// Tiny ask that rounds to 0 never produces "₹0".
	tiny := Reminder{Date: "2026-11-30", Meal: "lunch", Mess: "kadamba", Start: start, End: end, Ask: 2}
	for _, line := range reminderLines(tiny) {
		if strings.Contains(line, "₹0") {
			t.Fatalf("tiny ask produced ₹0 line: %q", line)
		}
	}

	// Breakfast lines use local clock time (e.g. 7:30am IST, not 2:00am UTC).
	bStart := time.Date(2026, 11, 30, 7, 30, 0, 0, loc)
	foundClock := false
	for _, line := range reminderLines(Reminder{Date: "2026-11-30", Meal: "breakfast", Start: bStart, End: bStart.Add(2 * time.Hour)}) {
		if strings.Contains(line, "7:30am") {
			foundClock = true
		}
	}
	if !foundClock {
		t.Fatalf("expected breakfast line with 7:30am")
	}
}

func TestSoldNoticeFormatting(t *testing.T) {
	sentAt := time.Date(2026, 11, 30, 12, 38, 0, 0, time.UTC)

	// Normal sale.
	n := SoldNotice(Sale{
		Date:   "2026-11-30",
		Meal:   "lunch",
		Amount: 45,
		Buyer:  "Rohan",
		SentAt: sentAt,
	})
	if n.Kind != KindSold {
		t.Fatalf("Kind = %q", n.Kind)
	}
	if !strings.HasPrefix(n.Body, "Sold to Rohan") {
		t.Fatalf("Body = %q, want prefix 'Sold to Rohan'", n.Body)
	}
	if strings.Contains(n.Body, "double check") {
		t.Fatalf("verified sale should not mention double check: %q", n.Body)
	}
	if n.URL != "sales.html#sell=2026-11-30%7Clunch" {
		t.Fatalf("URL = %q", n.URL)
	}

	// Unverified UPI screenshot sale appends ", double check once".
	unv := SoldNotice(Sale{
		Date:       "2026-11-30",
		Meal:       "dinner",
		Amount:     50,
		Buyer:      "Priya",
		SentAt:     sentAt,
		Unverified: true,
	})
	if !strings.HasPrefix(unv.Body, "Sold to Priya") || !strings.HasSuffix(unv.Body, ", double check once") {
		t.Fatalf("unverified Body = %q", unv.Body)
	}

	// Extra sale deep-links to the extra slot and strips control/bidi chars.
	ex := SoldNotice(Sale{
		Date:   "2026-11-30",
		Meal:   "dinner",
		Slot:   "dinner#e1",
		Extra:  "Chicken Biryani",
		Amount: 70,
		Buyer:  "Kabir\n\t\u202eExtra",
		SentAt: sentAt,
	})
	if ex.URL != "sales.html#sell=2026-11-30%7Cdinner%23e1" {
		t.Fatalf("extra URL = %q", ex.URL)
	}
	if strings.ContainsAny(ex.Body, "\n\t\u202e") {
		t.Fatalf("control/bidi chars not stripped from buyer name: %q", ex.Body)
	}

	// Body includes " for ₹X" if and only if the chosen title does not contain ₹X.
	for i := 0; i < 16; i++ {
		s := SoldNotice(Sale{
			Date:   "2026-11-30",
			Meal:   "lunch",
			Amount: 45,
			Buyer:  "Rohan",
			SentAt: sentAt.Add(time.Duration(i) * time.Second),
		})
		inTitle := strings.Contains(s.Title, "₹45")
		inBody := strings.Contains(s.Body, " for ₹45")
		if inTitle == inBody {
			t.Fatalf("i=%d: title=%q body=%q (want amount in exactly one)", i, s.Title, s.Body)
		}
	}

	// Zero amount never produces "₹0".
	zero := SoldNotice(Sale{
		Date:   "2026-11-30",
		Meal:   "lunch",
		Amount: 0,
		Buyer:  "",
		SentAt: sentAt,
	})
	if strings.Contains(zero.Title, "₹0") || strings.Contains(zero.Body, "₹0") {
		t.Fatalf("zero amount leaked ₹0: title=%q body=%q", zero.Title, zero.Body)
	}
	if zero.Body != "Sold to a buyer" {
		t.Fatalf("blank buyer Body = %q, want 'Sold to a buyer'", zero.Body)
	}
}

func TestDispatcherNoticesLifecycle(t *testing.T) {
	ctx := context.Background()
	st := openNoticeTestStore(t)
	cfg := config.Default()
	cfg.Alerts.QuietStart = "00:00"
	cfg.Alerts.QuietEnd = "07:00"
	cfg.Alerts.MaxPerHour = 1 // verify notices do not consume the attention hourly cap

	loc := cfg.Location()
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, loc)

	sender := &fakePushSender{subs: map[int64]int{7: 1}}
	notices := []Notice{
		{
			ID:    "sell-remind:2026-11-30|lunch",
			Kind:  KindSellReminder,
			Title: "Skipping lunch? Get paid instead.",
			Body:  "Kadamba lunch, in 30m",
			URL:   "sales.html#sell=2026-11-30%7Clunch",
			Until: now.Add(2 * time.Hour),
		},
		{
			ID:    "sold:2026-11-30|lunch|100",
			Kind:  KindSold,
			Title: "Lunch sold! 🎉",
			Body:  "Sold to Rohan for ₹45",
			URL:   "sales.html#sell=2026-11-30%7Clunch",
			Until: now.Add(2 * time.Hour),
		},
		{
			ID:    "sell-remind:expired",
			Kind:  KindSellReminder,
			Title: "Too late",
			Body:  "Breakfast, in 1m",
			Until: now.Add(-time.Minute),
		},
	}

	d := NewDispatcher(DispatcherConfig{
		UserID:      7,
		Store:       st,
		Config:      func() *config.Config { return cfg },
		Source:      func(context.Context) ([]Item, error) { return nil, nil },
		Notices:     func(context.Context) ([]Notice, error) { return notices, nil },
		Now:         func() time.Time { return now },
		BatchWindow: NoBatch,
	})
	d.Register(NewWebPushChannel(sender, func(context.Context) int { return 3 }))

	// First step sends both unexpired notices, preserves attention badge (3), and skips expired.
	if err := d.Step(ctx); err != nil {
		t.Fatal(err)
	}
	msgs := sender.messages()
	if len(msgs) != 2 {
		t.Fatalf("sent %d pushes, want 2: %+v", len(msgs), msgs)
	}
	if msgs[0].msg.Badge != 3 || msgs[1].msg.Badge != 3 {
		t.Fatalf("badges = %d, %d; want 3 (unchanged attention badge)", msgs[0].msg.Badge, msgs[1].msg.Badge)
	}

	// Notices must not consume alert_sends hourly quota.
	sends, err := st.CountAlertSendsSince(ctx, 7, ChannelWebPush, now.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if sends != 0 {
		t.Fatalf("CountAlertSendsSince = %d, want 0 (notices shouldn't count against max_per_hour)", sends)
	}

	// Second step dedupes already-sent notices.
	if err := d.Step(ctx); err != nil {
		t.Fatal(err)
	}
	if len(sender.messages()) != 2 {
		t.Fatalf("second step re-sent notices: %d", len(sender.messages()))
	}
}

func TestDispatcherNoticesSkipsSourceWhenNoPushDevices(t *testing.T) {
	ctx := context.Background()
	st := openNoticeTestStore(t)
	cfg := config.Default()
	loc := cfg.Location()
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, loc)

	sender := &fakePushSender{subs: map[int64]int{}} // 0 devices
	sourceCalls := 0
	d := NewDispatcher(DispatcherConfig{
		UserID: 7,
		Store:  st,
		Config: func() *config.Config { return cfg },
		Source: func(context.Context) ([]Item, error) { return nil, nil },
		Notices: func(context.Context) ([]Notice, error) {
			sourceCalls++
			return []Notice{{ID: "n1", Kind: KindSold, Title: "Lunch sold! 🎉", Body: "Sold to Rohan"}}, nil
		},
		Now:         func() time.Time { return now },
		BatchWindow: NoBatch,
	})
	d.Register(NewWebPushChannel(sender, nil))

	if err := d.Step(ctx); err != nil {
		t.Fatal(err)
	}
	if sourceCalls != 0 {
		t.Fatalf("Notices source called %d times with 0 push devices, want 0", sourceCalls)
	}

	// Once a device subscribes, the next step loads and sends the notice.
	sender.mu.Lock()
	sender.subs[7] = 1
	sender.mu.Unlock()
	if err := d.Step(ctx); err != nil {
		t.Fatal(err)
	}
	if sourceCalls != 1 || len(sender.messages()) != 1 {
		t.Fatalf("after subscribe: calls=%d sent=%d, want 1 and 1", sourceCalls, len(sender.messages()))
	}
}

func TestDispatcherNoticesQuietHoursAndOfflineRetry(t *testing.T) {
	ctx := context.Background()
	st := openNoticeTestStore(t)
	cfg := config.Default()
	cfg.Alerts.QuietStart = "00:00"
	cfg.Alerts.QuietEnd = "07:00"
	loc := cfg.Location()
	now := time.Date(2026, 11, 30, 6, 30, 0, 0, loc) // quiet hours

	sender := &fakePushSender{subs: map[int64]int{7: 1}}
	notice := Notice{
		ID:    "sell-remind:2026-11-30|breakfast",
		Kind:  KindSellReminder,
		Title: "Breakfast at 7:30am? Yeah right. Sell it.",
		Body:  "Kadamba breakfast, in 1h",
		Until: time.Date(2026, 11, 30, 9, 10, 0, 0, loc),
	}
	d := NewDispatcher(DispatcherConfig{
		UserID:      7,
		Store:       st,
		Config:      func() *config.Config { return cfg },
		Source:      func(context.Context) ([]Item, error) { return nil, nil },
		Notices:     func(context.Context) ([]Notice, error) { return []Notice{notice}, nil },
		Now:         func() time.Time { return now },
		BatchWindow: NoBatch,
	})
	d.Register(NewWebPushChannel(sender, nil))

	// Quiet hours suppress the notice.
	if err := d.Step(ctx); err != nil {
		t.Fatal(err)
	}
	if len(sender.messages()) != 0 {
		t.Fatalf("sent during quiet hours: %+v", sender.messages())
	}

	// After quiet hours, if Send returns ErrNoDevices (pruned), it records offline
	// and does not retry until ChannelOnline.
	now = time.Date(2026, 11, 30, 7, 1, 0, 0, loc)
	sender.mu.Lock()
	sender.sendErr = webpush.ErrNoDevices
	sender.mu.Unlock()
	if err := d.Step(ctx); err != nil {
		t.Fatal(err)
	}
	if len(sender.messages()) != 0 {
		t.Fatalf("unexpected send when ErrNoDevices")
	}

	// Clear error without ChannelOnline: still suppressed as offline.
	sender.mu.Lock()
	sender.sendErr = nil
	sender.mu.Unlock()
	if err := d.Step(ctx); err != nil {
		t.Fatal(err)
	}
	if len(sender.messages()) != 0 {
		t.Fatalf("retried offline notice before ChannelOnline")
	}

	// ChannelOnline unlocks one retry and delivers.
	d.ChannelOnline(ChannelWebPush)
	if err := d.Step(ctx); err != nil {
		t.Fatal(err)
	}
	if len(sender.messages()) != 1 {
		t.Fatalf("after ChannelOnline sent %d, want 1", len(sender.messages()))
	}

	// Failed send backs off and retries after backoff window.
	sender.mu.Lock()
	sender.sendErr = errors.New("temporary 503")
	sender.mu.Unlock()
	notice2 := Notice{ID: "sold:2026-11-30|lunch|200", Kind: KindSold, Title: "Lunch sold! 🎉", Body: "Sold to Rohan"}
	notice = notice2
	if err := d.Step(ctx); err != nil {
		t.Fatal(err)
	}
	sender.mu.Lock()
	sender.sendErr = nil
	sender.mu.Unlock()
	// Still inside 1m backoff.
	now = now.Add(30 * time.Second)
	if err := d.Step(ctx); err != nil {
		t.Fatal(err)
	}
	if len(sender.messages()) != 1 {
		t.Fatalf("retried failed notice before backoff elapsed")
	}
	now = now.Add(time.Minute)
	if err := d.Step(ctx); err != nil {
		t.Fatal(err)
	}
	if len(sender.messages()) != 2 {
		t.Fatalf("after backoff sent %d, want 2", len(sender.messages()))
	}

	// Exhausting maxFailedAttempts stops retrying permanently.
	failCalls := 0
	sender.mu.Lock()
	sender.sendErr = errors.New("permanent 500")
	sender.mu.Unlock()
	notice = Notice{ID: "sold:2026-11-30|dinner|300", Kind: KindSold, Title: "Dinner sold! 🎉", Body: "Sold to Priya"}
	for attempt := 0; attempt < maxFailedAttempts+2; attempt++ {
		now = now.Add(20 * time.Minute)
		if err := d.Step(ctx); err != nil {
			t.Fatal(err)
		}
		got, err := st.AlertDeliveriesForItems(ctx, 7, ChannelWebPush, []string{notice.ID})
		if err != nil {
			t.Fatal(err)
		}
		failCalls = got[notice.ID].Attempts
	}
	if failCalls != maxFailedAttempts {
		t.Fatalf("failed attempts = %d, want capped at %d", failCalls, maxFailedAttempts)
	}
}

func TestWebPushChannelNoticeReadyAndSendNotice(t *testing.T) {
	ctx := context.Background()
	sender := &fakePushSender{subs: map[int64]int{}}
	ch := NewWebPushChannel(sender, func(context.Context) int { return 5 })

	ready, err := ch.NoticeReady(ctx, 7)
	if err != nil || ready {
		t.Fatalf("NoticeReady with 0 subs = %v, %v; want false, nil", ready, err)
	}
	if err := ch.SendNotice(ctx, 7, Notice{ID: "n1", Kind: KindSold, Title: "Hi", Body: "Body"}); !errors.Is(err, ErrChannelUnavailable) {
		t.Fatalf("SendNotice with 0 subs err = %v, want ErrChannelUnavailable", err)
	}

	sender.subs[7] = 1
	ready, err = ch.NoticeReady(ctx, 7)
	if err != nil || !ready {
		t.Fatalf("NoticeReady with 1 sub = %v, %v; want true, nil", ready, err)
	}
	if err := ch.SendNotice(ctx, 7, Notice{ID: "n1", Kind: KindSold, Title: "Lunch sold!", Body: "Sold to Rohan"}); err != nil {
		t.Fatal(err)
	}
	msgs := sender.messages()
	if len(msgs) != 1 {
		t.Fatalf("sent %d, want 1", len(msgs))
	}
	if msgs[0].msg.URL != "./" || msgs[0].msg.Badge != 5 || msgs[0].msg.Tag != "n1" || msgs[0].msg.Topic != "" || msgs[0].msg.Silent {
		t.Fatalf("SendNotice msg = %+v, want url=./ badge=5 tag=n1 no topic and a sound", msgs[0].msg)
	}

	// A live card's step keeps the sale's tag, sets Topic for push collapsing, and redraws quietly.
	if err := ch.SendNotice(ctx, 7, Notice{ID: "live:3|haggling", Tag: "sale:3", Quiet: true, Kind: KindSold, Title: "Bidding war"}); err != nil {
		t.Fatal(err)
	}
	msgs = sender.messages()
	if last := msgs[len(msgs)-1].msg; last.Tag != "sale:3" || last.Topic != "sale:3" || !last.Silent || last.ID != "live:3|haggling" {
		t.Fatalf("live step msg = %+v", last)
	}
}
