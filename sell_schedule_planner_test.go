package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"messwa/internal/config"
	"messwa/internal/mcpserver"
	"messwa/internal/portal"
	"messwa/internal/store"
)

func TestPlannerScheduleEditsAreVersionedAndFrozen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.db")
	synctest.Test(t, func(t *testing.T) {
		f := newSellFixture(t, path)
		f.cfg.MCP.SellTasks = true
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		m := f.manager(ctx)
		slot, _ := findSlot(f.cfg, f.date, "lunch")
		at := slot.Start.Add(-25 * time.Minute)
		id, got, err := m.PlanSchedule(ctx, 0, 0, 0, f.date, "lunch", 30, 60, at, false, true)
		if err != nil || !got.Equal(at) {
			t.Fatalf("plan %v %v", got, err)
		}
		sc := f.schedule(id)
		if _, err := f.cfg.Update(config.Settings{"sell.list_at": []byte(`-300`)}); err != nil {
			t.Fatal(err)
		}
		if _, _, err = m.PlanSchedule(ctx, 0, id, sc.Revision, f.date, "lunch", 35, 70, at, true, true); err != nil {
			t.Fatal(err)
		}
		if _, _, err = m.PlanSchedule(ctx, 0, id, sc.Revision, f.date, "lunch", 40, 80, at, false, true); err == nil {
			t.Fatal("stale edit overwrote a newer schedule")
		}
		if err = m.CancelPlannedSchedule(ctx, id, sc.Revision); err == nil {
			t.Fatal("stale cancellation removed edited schedule")
		}
		if _, _, err = m.PlanSchedule(ctx, 99, id, f.schedule(id).Revision, f.date, "lunch", 40, 80, at, false, true); err == nil {
			t.Fatal("another user edited the schedule")
		}
		time.Sleep(time.Until(at) + time.Second)
		synctest.Wait()
		task := f.activeTask("lunch")
		if task == nil || task.MinPaise != 3500 || task.MaxPaise != 7000 || !task.Autopilot {
			t.Fatalf("task %+v schedule %+v", task, f.schedule(id))
		}
		if !f.schedule(id).StartsAt.Equal(at) {
			t.Fatal("defaults changed the saved posting time")
		}
		cancel()
		synctest.Wait()
	})
}

func TestPlannerScheduleTemporaryPortalFailureRetries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.db")
	synctest.Test(t, func(t *testing.T) {
		f := newSellFixture(t, path)
		f.cfg.MCP.SellTasks = true
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		m := f.manager(ctx)
		// The timer reads portalFor on its own goroutine, so the fake is
		// set once and switched with a flag.
		var down atomic.Bool
		original := m.portalFor
		m.portalFor = func(ctx context.Context, user int64) (mealPortal, error) {
			if down.Load() {
				return nil, portal.HTTPError{Status: 503}
			}
			return original(ctx, user)
		}
		id, at, err := m.StartOrSchedule(ctx, 0, f.date, "lunch", 40, 60, false)
		if err != nil {
			t.Fatal(err)
		}
		down.Store(true)
		time.Sleep(time.Until(at) + time.Second)
		synctest.Wait()
		sc := f.schedule(id)
		if sc.State != store.ScheduleWaiting || sc.Attempts != 1 || sc.RetryAt.IsZero() || sc.Detail == "" {
			t.Fatalf("retry %+v", sc)
		}
		down.Store(false)
		time.Sleep(time.Until(sc.RetryAt) + time.Second)
		synctest.Wait()
		if sc = f.schedule(id); sc.State != store.ScheduleStarted || sc.TaskID == 0 {
			t.Fatalf("not started after recovery: %+v", sc)
		}
		cancel()
		synctest.Wait()
	})
}

func TestPlannerScheduleInvalidRegistrationDoesNotRetry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.db")
	synctest.Test(t, func(t *testing.T) {
		f := newSellFixture(t, path)
		f.cfg.MCP.SellTasks = true
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		m := f.manager(ctx)
		var used atomic.Bool
		original := m.portalFor
		m.portalFor = func(ctx context.Context, user int64) (mealPortal, error) {
			if used.Load() {
				return nil, errors.New("meal is cancelled or used")
			}
			return original(ctx, user)
		}
		id, at, err := m.StartOrSchedule(ctx, 0, f.date, "lunch", 40, 60, false)
		if err != nil {
			t.Fatal(err)
		}
		used.Store(true)
		time.Sleep(time.Until(at) + time.Minute)
		synctest.Wait()
		if sc := f.schedule(id); sc.State != store.ScheduleFailed || sc.Attempts != 0 || sc.Detail != "meal is cancelled or used" {
			t.Fatalf("invalid registration %+v", sc)
		}
		if len(f.conn.messages()) != 0 {
			t.Fatal("invalid registration posted an offer")
		}
		cancel()
		synctest.Wait()
	})
}

func TestPlannerScheduleDisconnectedRetriesAreBounded(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.db")
	synctest.Test(t, func(t *testing.T) {
		f := newSellFixture(t, path)
		f.cfg.MCP.SellTasks = true
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		m := f.manager(ctx)
		var offline atomic.Bool
		m.connected = func(time.Duration) bool { return !offline.Load() }
		id, at, err := m.StartOrSchedule(ctx, 0, f.date, "lunch", 40, 60, false)
		if err != nil {
			t.Fatal(err)
		}
		offline.Store(true)
		time.Sleep(time.Until(at) + 9*time.Minute)
		synctest.Wait()
		if sc := f.schedule(id); sc.State != store.ScheduleFailed || sc.Attempts != 5 {
			t.Fatalf("unbounded retries: %+v", sc)
		}
		if f.activeTask("lunch") != nil || len(f.conn.messages()) != 0 {
			t.Fatal("disconnected schedule started a sale")
		}
		cancel()
		synctest.Wait()
	})
}

func TestPlannerScheduleRecoversInterruptedClaim(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.db")
	synctest.Test(t, func(t *testing.T) {
		f := newSellFixture(t, path)
		f.cfg.MCP.SellTasks = true
		ctx, stop := context.WithCancel(t.Context())
		id, at, err := f.manager(ctx).StartOrSchedule(ctx, 0, f.date, "lunch", 40, 60, false)
		if err != nil {
			t.Fatal(err)
		}
		stop()
		synctest.Wait()
		if ok, err := f.st.EndSellSchedule(t.Context(), id, store.ScheduleStarting, 0, "", time.Now()); err != nil || !ok {
			t.Fatalf("claim %v %v", ok, err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		if err := f.manager(ctx).Resume(ctx, true); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Until(at) + time.Minute)
		synctest.Wait()
		sc := f.schedule(id)
		if sc.State != store.ScheduleStarted || sc.TaskID == 0 || f.activeTask("lunch") == nil {
			t.Fatalf("lost interrupted schedule: %+v", sc)
		}
		cancel()
		synctest.Wait()
	})
}

type firingPortal struct {
	mu  sync.Mutex
	err error
}

func (p *firingPortal) setErr(err error) {
	p.mu.Lock()
	p.err = err
	p.mu.Unlock()
}

func (p *firingPortal) RequireRegistration(_ context.Context, date, meal string) (portal.Registration, error) {
	p.mu.Lock()
	err := p.err
	p.mu.Unlock()
	if err != nil {
		return portal.Registration{}, err
	}
	return portal.Registration{Date: date, Meal: meal, Mess: "palash", Category: "registered"}, nil
}

func (p *firingPortal) QRForMeal(ctx context.Context, date, meal, _ string) (portal.CurrentQR, error) {
	reg, err := p.RequireRegistration(ctx, date, meal)
	if err != nil {
		return portal.CurrentQR{}, err
	}
	return portal.CurrentQR{PNG: placeholderQR, AccountHash: "account", Registration: reg}, nil
}

func TestScheduleIgnoreUnregisteredSkipsWithoutWarning(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.db")
	synctest.Test(t, func(t *testing.T) {
		f := newSellFixture(t, path)
		f.cfg.MCP.SellTasks = true
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		m := f.manager(ctx)
		fp := &firingPortal{}
		m.portalFor = func(context.Context, int64) (mealPortal, error) { return fp, nil }

		id, at, err := m.StartOrSchedule(ctx, 0, f.date, "lunch", 40, 60, false)
		if err != nil {
			t.Fatal(err)
		}
		if !f.schedule(id).IgnoreUnregistered {
			t.Fatal("StartOrSchedule did not default IgnoreUnregistered to true")
		}
		// Simulate cancellation through RequireRegistration -> QRForMeal -> usePortal -> fire.
		fp.setErr(fmt.Errorf("%w: meal is cancelled", portal.ErrMealUnregistered))
		time.Sleep(time.Until(at) + time.Minute)
		synctest.Wait()
		sc := f.schedule(id)
		if sc.State != store.ScheduleSkipped || sc.Attempts != 0 {
			t.Fatalf("expected skipped schedule without retries, got %+v", sc)
		}
		if len(f.conn.messages()) != 0 {
			t.Fatal("unregistered schedule posted an offer")
		}
		srv := mcpserver.New(f.cfg, f.st, nil)
		items, err := srv.Attention(ctx, 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(items) != 0 {
			t.Fatalf("expected no attention warnings for skipped schedule, got %+v", items)
		}
		cancel()
		synctest.Wait()
	})
}

func TestScheduleWarnWhenIgnoreUnregisteredIsOff(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.db")
	synctest.Test(t, func(t *testing.T) {
		f := newSellFixture(t, path)
		f.cfg.MCP.SellTasks = true
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		m := f.manager(ctx)
		fp := &firingPortal{}
		m.portalFor = func(context.Context, int64) (mealPortal, error) { return fp, nil }

		id, at, err := m.StartOrSchedule(ctx, 0, f.date, "lunch", 40, 60, false)
		if err != nil {
			t.Fatal(err)
		}
		if err := m.SetScheduleIgnoreUnregistered(ctx, id, false); err != nil {
			t.Fatal(err)
		}
		fp.setErr(fmt.Errorf("%w: no active registration for this meal", portal.ErrMealUnregistered))
		time.Sleep(time.Until(at) + time.Minute)
		synctest.Wait()
		sc := f.schedule(id)
		if sc.State != store.ScheduleFailed {
			t.Fatalf("expected failed schedule when IgnoreUnregistered=false, got %+v", sc)
		}
		srv := mcpserver.New(f.cfg, f.st, nil)
		items, err := srv.Attention(ctx, 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(items) != 1 || items[0].Kind != "schedule" {
			t.Fatalf("expected schedule attention warning, got %+v", items)
		}
		cancel()
		synctest.Wait()
	})
}

func TestScheduleIgnoreUnregisteredFailsOnUsedAndRetriesTransient(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.db")
	synctest.Test(t, func(t *testing.T) {
		f := newSellFixture(t, path)
		f.cfg.MCP.SellTasks = true
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		m := f.manager(ctx)
		fp := &firingPortal{}
		m.portalFor = func(context.Context, int64) (mealPortal, error) { return fp, nil }

		id, at, err := m.StartOrSchedule(ctx, 0, f.date, "lunch", 40, 60, false)
		if err != nil {
			t.Fatal(err)
		}
		// Transient error retries even when IgnoreUnregistered is true.
		fp.setErr(portal.HTTPError{Status: 503})
		time.Sleep(time.Until(at) + time.Second)
		synctest.Wait()
		sc := f.schedule(id)
		if sc.State != store.ScheduleWaiting || sc.Attempts != 1 || sc.RetryAt.IsZero() {
			t.Fatalf("expected transient retry, got %+v", sc)
		}
		// Non-unregistered error (e.g. already availed/used) fails loudly and warns.
		fp.setErr(errors.New("meal is used or not a regular registration"))
		time.Sleep(time.Until(sc.RetryAt) + time.Second)
		synctest.Wait()
		sc = f.schedule(id)
		if sc.State != store.ScheduleFailed {
			t.Fatalf("expected used meal to fail loudly, got %+v", sc)
		}
		srv := mcpserver.New(f.cfg, f.st, nil)
		items, err := srv.Attention(ctx, 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(items) != 1 || items[0].Kind != "schedule" {
			t.Fatalf("expected attention warning for used meal, got %+v", items)
		}
		cancel()
		synctest.Wait()
	})
}

func TestStartNowBeforeOpensPreservesIgnoreUnregistered(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.db")
	synctest.Test(t, func(t *testing.T) {
		f := newSellFixture(t, path)
		f.cfg.MCP.SellTasks = true
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		m := f.manager(ctx)
		snacks, _ := findSlot(f.cfg, f.date, "snacks")
		time.Sleep(time.Until(snacks.Start.Add(5 * time.Minute)))
		id, at, err := m.StartNow(ctx, 0, f.date, "dinner", 40, 60, false, false)
		if err != nil || at.IsZero() {
			t.Fatalf("StartNow before opens: id=%d at=%v err=%v", id, at, err)
		}
		if sc := f.schedule(id); sc.IgnoreUnregistered {
			t.Fatalf("StartNow clobbered IgnoreUnregistered=false: %+v", sc)
		}
		cancel()
		synctest.Wait()
	})
}

func TestExtraScheduleIgnoreUnregisteredSkipsWithoutWarning(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.db")
	synctest.Test(t, func(t *testing.T) {
		f := newSellFixture(t, path)
		f.cfg.MCP.SellTasks = true
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		m := f.manager(ctx)
		ep := &fakeExtraPortal{
			fakeMealPortal: fakeMealPortal{mess: "kadamba"},
			extras: []portal.ExtraRegistration{
				{Date: f.date, Meal: "lunch", Mess: "kadamba", Name: "Egg"},
			},
		}
		var mu sync.Mutex
		m.portalFor = func(context.Context, int64) (mealPortal, error) {
			mu.Lock()
			defer mu.Unlock()
			return &fakeExtraPortal{fakeMealPortal: ep.fakeMealPortal, extras: append([]portal.ExtraRegistration(nil), ep.extras...)}, nil
		}
		slot, _ := findSlot(f.cfg, f.date, "lunch")
		at := slot.Start.Add(-15 * time.Minute)
		res, err := m.StartExtras(ctx, 0, f.date, "lunch", "Egg", 1, 10, 15, at, false, false, true)
		if err != nil || len(res.IDs) != 1 {
			t.Fatalf("StartExtras: %+v %v", res, err)
		}
		// Unregister the extra on the portal before the schedule fires.
		mu.Lock()
		ep.extras = nil
		mu.Unlock()
		time.Sleep(time.Until(at) + time.Minute)
		synctest.Wait()
		sc := f.schedule(res.IDs[0])
		if sc.State != store.ScheduleSkipped {
			t.Fatalf("expected extra schedule skipped, got %+v", sc)
		}
		srv := mcpserver.New(f.cfg, f.st, nil)
		items, err := srv.Attention(ctx, 0)
		if err != nil || len(items) != 0 {
			t.Fatalf("expected zero attention items for skipped extra, got %+v %v", items, err)
		}
		cancel()
		synctest.Wait()
	})
}

// A schedule that fails before it reaches the portal check, say because
// sell tasks were turned off, is skipped quietly when the meal is no longer
// registered (over a semester break, for example) and still alerts when it is.
func TestScheduleEarlyFailureSkipsUnregisteredMeal(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		ignore bool
		want   string
	}{
		{"unregistered", fmt.Errorf("%w: no active registration for this meal", portal.ErrMealUnregistered), true, store.ScheduleSkipped},
		{"registered", nil, true, store.ScheduleFailed},
		{"unregistered but alerts on", fmt.Errorf("%w: no active registration for this meal", portal.ErrMealUnregistered), false, store.ScheduleFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "data.db")
			synctest.Test(t, func(t *testing.T) {
				f := newSellFixture(t, path)
				f.cfg.MCP.SellTasks = true
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				m := f.manager(ctx)
				fp := &firingPortal{}
				m.portalFor = func(context.Context, int64) (mealPortal, error) { return fp, nil }
				id, at, err := m.StartOrSchedule(ctx, 0, f.date, "lunch", 40, 60, false)
				if err != nil {
					t.Fatal(err)
				}
				if !tc.ignore {
					if err := m.SetScheduleIgnoreUnregistered(ctx, id, false); err != nil {
						t.Fatal(err)
					}
				}
				fp.setErr(tc.err)
				if _, err := f.cfg.Update(config.Settings{"mcp.sell_tasks": []byte("false")}); err != nil {
					t.Fatal(err)
				}
				time.Sleep(time.Until(at) + time.Minute)
				synctest.Wait()
				if sc := f.schedule(id); sc.State != tc.want {
					t.Fatalf("state = %q, want %q: %+v", sc.State, tc.want, sc)
				}
				items, err := mcpserver.New(f.cfg, f.st, nil).Attention(ctx, 0)
				if err != nil {
					t.Fatal(err)
				}
				if alerted := len(items) > 0; alerted != (tc.want == store.ScheduleFailed) {
					t.Fatalf("attention items %+v for state %q", items, tc.want)
				}
				cancel()
				synctest.Wait()
			})
		})
	}
}

// Running out of WhatsApp retries on an unregistered meal is skipped too.
func TestScheduleRetriesExhaustedSkipsUnregisteredMeal(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.db")
	synctest.Test(t, func(t *testing.T) {
		f := newSellFixture(t, path)
		f.cfg.MCP.SellTasks = true
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		m := f.manager(ctx)
		fp := &firingPortal{}
		m.portalFor = func(context.Context, int64) (mealPortal, error) { return fp, nil }
		m.connected = func(time.Duration) bool { return false }
		id, at, err := m.StartOrSchedule(ctx, 0, f.date, "lunch", 40, 60, false)
		if err != nil {
			t.Fatal(err)
		}
		fp.setErr(fmt.Errorf("%w: meal is cancelled", portal.ErrMealUnregistered))
		time.Sleep(time.Until(at) + time.Hour)
		synctest.Wait()
		if sc := f.schedule(id); sc.State != store.ScheduleSkipped {
			t.Fatalf("expected skipped schedule after retries, got %+v", sc)
		}
		items, err := mcpserver.New(f.cfg, f.st, nil).Attention(ctx, 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(items) != 0 {
			t.Fatalf("expected no attention items for a skipped schedule, got %+v", items)
		}
		cancel()
		synctest.Wait()
	})
}

// Running out of WhatsApp retries on a registered meal still fails and alerts.
func TestScheduleRetriesExhaustedFailsRegisteredMeal(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.db")
	synctest.Test(t, func(t *testing.T) {
		f := newSellFixture(t, path)
		f.cfg.MCP.SellTasks = true
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		m := f.manager(ctx)
		fp := &firingPortal{}
		m.portalFor = func(context.Context, int64) (mealPortal, error) { return fp, nil }
		m.connected = func(time.Duration) bool { return false }
		id, at, err := m.StartOrSchedule(ctx, 0, f.date, "lunch", 40, 60, false)
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Until(at) + time.Hour)
		synctest.Wait()
		if sc := f.schedule(id); sc.State != store.ScheduleFailed {
			t.Fatalf("expected failed schedule after retries, got %+v", sc)
		}
		items, err := mcpserver.New(f.cfg, f.st, nil).Attention(ctx, 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(items) == 0 || items[0].Kind != "schedule" {
			t.Fatalf("expected a schedule alert, got %+v", items)
		}
		cancel()
		synctest.Wait()
	})
}
