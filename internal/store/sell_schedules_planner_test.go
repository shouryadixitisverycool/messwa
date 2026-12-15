package store

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

func TestScheduleTaskLinkCommitsTogether(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	now := time.Now()
	id, err := s.CreateSellSchedule(ctx, SellSchedule{Date: "2026-11-16", Meal: "lunch", UserID: 7, MinPaise: 3000, MaxPaise: 6000, StartsAt: now, EndsAt: now.Add(time.Hour), CreatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := s.EndSellSchedule(ctx, id, ScheduleStarting, 0, "", now); err != nil || !ok {
		t.Fatalf("claim %v %v", ok, err)
	}
	if _, err := s.CreateSellSchedule(ctx, SellSchedule{Date: "2026-11-16", Meal: "lunch", MinPaise: 3000, MaxPaise: 6000, StartsAt: now, EndsAt: now.Add(time.Hour), CreatedAt: now}); err == nil {
		t.Fatal("duplicated an in-flight schedule")
	}
	task, err := s.CreateSellTask(ctx, SellTask{Date: "2026-11-16", Meal: "lunch", UserID: 7, MinPaise: 3000, MaxPaise: 6000, CreatedAt: now, EndsAt: now.Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RecoverSellSchedule(ctx, id); err != nil {
		t.Fatal(err)
	}
	sc, err := s.GetSellSchedule(ctx, id)
	if err != nil || sc.TaskID != task || sc.State != ScheduleStarted {
		t.Fatalf("link %+v %v", sc, err)
	}
	if ok, err := s.CancelPlannedSchedule(ctx, id, sc.Revision); err != nil || ok {
		t.Fatalf("cancelled in-flight schedule %v %v", ok, err)
	}
	if _, err := s.CreateSellTask(ctx, SellTask{Date: "2026-11-16", Meal: "lunch", MinPaise: 3000, MaxPaise: 6000, CreatedAt: now, EndsAt: now.Add(time.Hour)}); err == nil {
		t.Fatal("created duplicate task after recovery")
	}
}

func TestScheduleClaimUsesCurrentRevisionAndTime(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "data.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	now := time.Now()
	at := now.Add(time.Minute)
	id, err := s.CreateSellSchedule(ctx, SellSchedule{Date: "2026-11-16", Meal: "lunch", MinPaise: 3000, MaxPaise: 6000, StartsAt: at, EndsAt: at.Add(time.Hour), CreatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	sc, _ := s.GetSellSchedule(ctx, id)
	oldRevision := sc.Revision
	sc.StartsAt = at.Add(time.Minute)
	if ok, err := s.UpdateSellSchedule(ctx, *sc); err != nil || !ok {
		t.Fatalf("edit %v %v", ok, err)
	}
	if ok, err := s.ClaimSellSchedule(ctx, id, oldRevision, at); err != nil || ok {
		t.Fatalf("old timer claimed edited schedule: %v %v", ok, err)
	}
	sc, _ = s.GetSellSchedule(ctx, id)
	if ok, err := s.ClaimSellSchedule(ctx, id, sc.Revision, at); err != nil || ok {
		t.Fatalf("new timer started early: %v %v", ok, err)
	}
	if ok, err := s.ClaimSellSchedule(ctx, id, sc.Revision, sc.StartsAt); err != nil || !ok {
		t.Fatalf("due timer could not claim: %v %v", ok, err)
	}
	if ok, err := s.CancelPlannedSchedule(ctx, id, sc.Revision); err != nil || ok {
		t.Fatalf("cancel won after start claimed: %v %v", ok, err)
	}
}

func TestLegacyScheduleRecoveryFindsItsExistingTask(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "data.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	now := time.Now()
	id, err := s.CreateSellSchedule(ctx, SellSchedule{Date: "2026-11-16", Meal: "lunch", MinPaise: 3000, MaxPaise: 6000, StartsAt: now, EndsAt: now.Add(time.Hour), CreatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := s.EndSellSchedule(ctx, id, ScheduleStarted, 0, "", now); err != nil || !ok {
		t.Fatal(err)
	}
	task, err := s.CreateSellTask(ctx, SellTask{Date: "2026-11-16", Meal: "lunch", MinPaise: 3000, MaxPaise: 6000, CreatedAt: now, EndsAt: now.Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RecoverSellSchedule(ctx, id); err != nil {
		t.Fatal(err)
	}
	sc, err := s.GetSellSchedule(ctx, id)
	if err != nil || sc.TaskID != task || sc.State != ScheduleStarted {
		t.Fatalf("legacy recovery %+v %v", sc, err)
	}
}

func TestMigrateSellSchedulesIgnoreUnregisteredDefaultOn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	// Simulate an existing deployment DB created before ignore_unregistered existed.
	raw, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	if _, err := raw.Exec(`
		CREATE TABLE sell_schedules (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			date TEXT NOT NULL,
			meal TEXT NOT NULL,
			min_paise INTEGER NOT NULL,
			max_paise INTEGER NOT NULL,
			user_id INTEGER NOT NULL,
			handoff TEXT NOT NULL DEFAULT '',
			starts_at INTEGER NOT NULL,
			ends_at INTEGER NOT NULL,
			state TEXT NOT NULL DEFAULT 'waiting',
			task_id INTEGER NOT NULL DEFAULT 0,
			detail TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL,
			ended_at INTEGER NOT NULL DEFAULT 0,
			autopilot INTEGER NOT NULL DEFAULT 0
		);
		INSERT INTO sell_schedules(date,meal,min_paise,max_paise,user_id,starts_at,ends_at,created_at)
		VALUES('2026-11-16','lunch',3000,6000,7,?,?,?);
	`, now+3600, now+7200, now); err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	sc, err := s.GetSellSchedule(t.Context(), 1)
	if err != nil || sc == nil {
		t.Fatalf("get migrated schedule: %v %v", sc, err)
	}
	if !sc.IgnoreUnregistered {
		t.Fatalf("existing schedule after migration has IgnoreUnregistered=false, want true: %+v", sc)
	}
	ok, err := s.SetSellScheduleIgnoreUnregistered(t.Context(), 1, false)
	if err != nil || !ok {
		t.Fatalf("toggle off: %v %v", ok, err)
	}
	sc, err = s.GetSellSchedule(t.Context(), 1)
	if err != nil || sc.IgnoreUnregistered || sc.Revision != 2 {
		t.Fatalf("after toggle off: %+v %v", sc, err)
	}
	// Toggling a rule schedule marks it overridden; toggling a non-waiting schedule returns false.
	r, err := s.SaveRecurringRule(t.Context(), RecurringRule{UserID: 7, Name: "Dinners", Enabled: true, IgnoreUnregistered: true})
	if err != nil {
		t.Fatal(err)
	}
	rid, err := s.CreateSellSchedule(t.Context(), SellSchedule{
		RuleID: r.ID, RuleRevision: r.Revision, UserID: 7, Date: "2026-11-17", Meal: "dinner",
		MinPaise: 3000, MaxPaise: 6000, StartsAt: time.Unix(now+3600, 0), EndsAt: time.Unix(now+7200, 0),
		CreatedAt: time.Unix(now, 0), IgnoreUnregistered: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := s.SetSellScheduleIgnoreUnregistered(t.Context(), rid, false); err != nil || !ok {
		t.Fatalf("toggle rule schedule: %v %v", ok, err)
	}
	rsc, err := s.GetSellSchedule(t.Context(), rid)
	if err != nil || rsc.IgnoreUnregistered || !rsc.Overridden || rsc.Revision != 2 {
		t.Fatalf("rule schedule after toggle: %+v %v", rsc, err)
	}
	if ok, err := s.EndSellSchedule(t.Context(), rid, ScheduleSkipped, 0, "meal is not registered", time.Now()); err != nil || !ok {
		t.Fatalf("skip schedule: %v %v", ok, err)
	}
	if ok, err := s.SetSellScheduleIgnoreUnregistered(t.Context(), rid, true); err != nil || ok {
		t.Fatalf("toggled non-waiting schedule: %v %v", ok, err)
	}
}

// A fired schedule that records its failure late must not overwrite a manual
// start that linked its task in the meantime.
func TestScheduleResultKeepsManualStart(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "data.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	now := time.Now()
	id, err := s.CreateSellSchedule(ctx, SellSchedule{Date: "2026-11-16", Meal: "lunch", UserID: 7, MinPaise: 3000, MaxPaise: 6000, StartsAt: now, EndsAt: now.Add(time.Hour), CreatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := s.EndSellSchedule(ctx, id, ScheduleStarting, 0, "", now); err != nil || !ok {
		t.Fatalf("claim %v %v", ok, err)
	}
	// An earlier attempt left a retry message; starting must clear it.
	if err := s.RetrySellSchedule(ctx, id, now, "WhatsApp is disconnected"); err != nil {
		t.Fatal(err)
	}
	sc, err := s.GetSellSchedule(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := s.ClaimSellSchedule(ctx, id, sc.Revision, now); err != nil || !ok {
		t.Fatalf("reclaim %v %v", ok, err)
	}
	task, err := s.CreateSellTask(ctx, SellTask{Date: "2026-11-16", Meal: "lunch", UserID: 7, MinPaise: 3000, MaxPaise: 6000, CreatedAt: now, EndsAt: now.Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetSellScheduleResult(ctx, id, ScheduleFailed, 0, "sell tasks are turned off in settings"); err != nil {
		t.Fatal(err)
	}
	sc, err = s.GetSellSchedule(ctx, id)
	if err != nil || sc.State != ScheduleStarted || sc.TaskID != task {
		t.Fatalf("late result overwrote the manual start: %+v %v", sc, err)
	}
	if sc.Detail != "" {
		t.Fatalf("started schedule kept the old retry detail %q", sc.Detail)
	}
}
