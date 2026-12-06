package dashboard

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"messwa/internal/accounts"
	"messwa/internal/config"
	"messwa/internal/mcpserver"
	"messwa/internal/portal"
	"messwa/internal/store"
)

func TestSellRemindersFind(t *testing.T) {
	ctx := context.Background()
	cfg := config.Default()
	cfg.Groups = []string{"g1@g.us"}
	loc := cfg.Location()
	st, err := store.Open(filepath.Join(t.TempDir(), "rem.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// Breakfast is availed (ate), lunch is open, snacks is kept, dinner is sold with an available extra.
	sold := store.Delivery{
		Date: "2026-11-30", Meal: "dinner", Peer: "919876543210@s.whatsapp.net",
		Amount: "50.00", ImageHash: "h", ArmedAt: time.Date(2026, 11, 30, 11, 0, 0, 0, loc),
	}
	if _, err := st.ArmDelivery(ctx, sold); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ClaimDelivery(ctx, sold, store.Payment{ID: "p1", At: sold.ArmedAt.Add(time.Minute), BuyerName: "Rohan"}, "m1"); err != nil {
		t.Fatal(err)
	}
	if err := st.FinishDelivery(ctx, sold, "m1"); err != nil {
		t.Fatal(err)
	}
	// Mark snacks as kept via CancelPlannedSchedule so it is skipped.
	rule, err := st.SaveRecurringRule(ctx, store.RecurringRule{
		UserID: 1, Name: "Snacks", From: "2026-11-30", Through: "2026-11-30",
		Weekdays: []int{1}, Meals: []string{"snacks"}, Min: 20, Max: 30, Before: 15, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	scID, err := st.CreateSellSchedule(ctx, store.SellSchedule{
		UserID: 1, Date: "2026-11-30", Meal: "snacks", MinPaise: 2000, MaxPaise: 3000,
		StartsAt:     time.Date(2026, 11, 30, 16, 30, 0, 0, loc),
		EndsAt:       time.Date(2026, 11, 30, 18, 15, 0, 0, loc),
		RuleID:       rule.ID,
		RuleRevision: rule.Revision,
		CreatedAt:    time.Date(2026, 11, 30, 10, 0, 0, 0, loc),
	})
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := st.CancelPlannedSchedule(ctx, scID, 1); err != nil || !ok {
		t.Fatalf("CancelPlannedSchedule: %v %v", ok, err)
	}

	str := func(s string) *string { return &s }
	origReg := readRegistrations
	defer func() { readRegistrations = origReg }()
	var regFrom, regTo string
	var regErr error
	readRegistrations = func(_ context.Context, _ *accounts.Accounts, _ int64, from, to string) ([]portal.Registration, error) {
		regFrom, regTo = from, to
		if regErr != nil {
			return nil, regErr
		}
		return []portal.Registration{
			{Date: "2026-11-30", Meal: "breakfast", Mess: "palash", Category: "registered", AvailedAt: str("2026-11-30T08:00:00Z")},
			{Date: "2026-11-30", Meal: "lunch", Mess: "kadamba", Category: "registered"},
			{Date: "2026-11-30", Meal: "snacks", Mess: "kadamba", Category: "registered"},
			{Date: "2026-11-30", Meal: "dinner", Mess: "kadamba", Category: "registered"},
		}, nil
	}
	origExtra := readExtras
	defer func() { readExtras = origExtra }()
	var extraMu sync.Mutex
	var extraMeals []string
	readExtras = func(_ context.Context, _ *accounts.Accounts, _ int64, _, meal string) ([]portal.ExtraRegistration, error) {
		extraMu.Lock()
		extraMeals = append(extraMeals, meal)
		extraMu.Unlock()
		switch meal {
		case "breakfast":
			return []portal.ExtraRegistration{
				{ID: "e0", Date: "2026-11-30", Meal: "breakfast", Name: "Omelette", Mess: "palash", Rate: "2500"},
			}, nil
		case "dinner":
			return []portal.ExtraRegistration{
				{ID: "e1", Date: "2026-11-30", Meal: "dinner", Name: "Chicken Biryani", Mess: "kadamba", Rate: "7000"},
			}, nil
		default:
			return nil, nil
		}
	}
	origBill := readBill
	defer func() { readBill = origBill }()
	billCalls := 0
	readBill = func(_ context.Context, _ *accounts.Accounts, _ int64, _, _ int) (portal.Bill, error) {
		billCalls++
		return portal.Bill{}, nil
	}

	srv := mcpserver.New(cfg, st, nil)
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, loc)
	srv.SetClock(func() time.Time { return now })

	u := &accounts.User{ID: 1, Name: "demo", Role: accounts.Admin, Status: accounts.Active}
	rem := NewSellReminders(cfg, srv, nil)
	// Without sell tasks enabled, Find returns nothing.
	if none, err := rem.Find(ctx, u, nil); err != nil || len(none) != 0 {
		t.Fatalf("without sell tasks: got %+v, %v; want empty", none, err)
	}

	srv.SetSellTasks(&extraTestOperator{})
	// With sell_tasks off, Find returns nothing.
	if none, err := rem.Find(ctx, u, nil); err != nil || len(none) != 0 {
		t.Fatalf("with sell_tasks=false: got %+v, %v; want empty", none, err)
	}

	cfg.MCP.SellTasks = true
	// Passing due restricts portal extra lookups to only due meals and skips portal.Bill.
	due := map[string]bool{"2026-11-30|lunch": true, "2026-11-30|dinner": true}
	extraMeals = nil
	got, err := rem.Find(ctx, u, due)
	if err != nil {
		t.Fatal(err)
	}
	if billCalls != 0 {
		t.Fatalf("readBill called %d times, want 0", billCalls)
	}
	if regFrom != "2026-11-30" || regTo != "2026-12-01" {
		t.Fatalf("registrations range = %s..%s, want 2026-11-30..2026-12-01", regFrom, regTo)
	}
	if len(extraMeals) != 2 {
		t.Fatalf("extraMeals fetched = %v, want only lunch and dinner", extraMeals)
	}
	if len(got) != 2 {
		t.Fatalf("got %d reminders, want 2 (open lunch + dinner extra; snacks is kept): %+v", len(got), got)
	}
	if got[0].Meal != "lunch" || got[0].Mess != "kadamba" || got[0].Extra != "" {
		t.Fatalf("got[0] = %+v, want kadamba lunch", got[0])
	}
	if got[0].Start.Location().String() != loc.String() {
		t.Fatalf("Start timezone = %v, want %v", got[0].Start.Location(), loc)
	}
	if got[1].Meal != "dinner" || got[1].Extra != "Chicken Biryani" || got[1].Ask != 70 {
		t.Fatalf("got[1] = %+v, want Chicken Biryani extra on dinner", got[1])
	}

	// Missing portal key returns nil, nil (no error retry storm).
	srv.RegCache().Forget(u.ID)
	remNoKey := NewSellReminders(cfg, srv, nil)
	regErr = portal.ErrNoKey
	if none, err := remNoKey.Find(ctx, u, due); err != nil || len(none) != 0 {
		t.Fatalf("ErrNoKey: got %+v, %v; want nil, nil", none, err)
	}

	// Transient portal errors propagate so sellNotices uses the 3m error backoff.
	srv.RegCache().Forget(u.ID)
	remErr := NewSellReminders(cfg, srv, nil)
	regErr = errors.New("portal 503")
	if _, err := remErr.Find(ctx, u, due); err == nil {
		t.Fatal("transient portal error was swallowed, want error")
	}

	// An eaten main meal still yields its unused registered extra while its window is open.
	srv.RegCache().Forget(u.ID)
	regErr = nil
	now = time.Date(2026, 11, 30, 8, 15, 0, 0, loc)
	remAte := NewSellReminders(cfg, srv, nil)
	ateGot, err := remAte.Find(ctx, u, map[string]bool{"2026-11-30|breakfast": true})
	if err != nil {
		t.Fatal(err)
	}
	if len(ateGot) == 0 || ateGot[0].Meal != "breakfast" || ateGot[0].Extra != "Omelette" {
		t.Fatalf("ate meal with unused extra: got %+v, want Omelette extra on breakfast", ateGot)
	}
}
