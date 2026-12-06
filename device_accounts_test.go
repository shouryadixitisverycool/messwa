package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"messwa/internal/accounts"
	"messwa/internal/config"
	"messwa/internal/dashboard"
	"messwa/internal/mcpserver"
	"messwa/internal/store"
	"messwa/internal/wa"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestAccountConfigKeepsLegacySessionAndIsolatesNewDefaults(t *testing.T) {
	ctx := t.Context()
	cfg := config.Default()
	cfg.StateDir = t.TempDir()
	cfg.MCP.SellTasks = true
	cfg.Sell.SmartHaggle = true
	cfg.Sell.AcceptPaymentImages = false
	st, err := store.Open(cfg.DataDB())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	admin, err := st.AddUser(ctx, "admin", "admin", "hash", "active", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	member, err := st.AddUser(ctx, "member", "member", "hash", "active", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg.SessionDB(), []byte("legacy session keys"), 0600); err != nil {
		t.Fatal(err)
	}
	a, err := accountConfig(ctx, cfg, st, admin)
	if err != nil {
		t.Fatal(err)
	}
	b, err := accountConfig(ctx, cfg, st, member)
	if err != nil {
		t.Fatal(err)
	}
	if a.SessionDB() != cfg.SessionDB() {
		t.Fatal("upgrade moved legacy session")
	}
	if raw, err := os.ReadFile(a.SessionDB()); err != nil || string(raw) != "legacy session keys" {
		t.Fatal("legacy keys changed")
	}
	if b.StateDir != filepath.Join(cfg.StateDir, "user-2") || b.Sell.SmartHaggle || b.MCP.SellTasks {
		t.Fatalf("new account inherited private defaults: %+v", b)
	}
	if b.Sell.AcceptPaymentImages {
		t.Fatalf("new account ignored config.toml accept_payment_images = false: %+v", b.Sell)
	}
	if _, err := a.Update(config.Settings{"sell.accept_plain_dms": []byte("true")}); err != nil {
		t.Fatal(err)
	}
	if b.Live().Sell.AcceptPlainDMs || cfg.Live().Sell.AcceptPlainDMs {
		t.Fatal("live settings crossed account boundary")
	}
}

// Exercise the production wiring: dashboard Device, MCP contacts, task
// connection, send closure and connection waiter keep one stable handle.
func TestDeviceAccountUnlinkRewiresAllConsumers(t *testing.T) {
	ctx := t.Context()
	cfg := config.Default()
	cfg.StateDir = t.TempDir()
	st, err := store.Open(cfg.DataDB())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	id, err := st.AddUser(ctx, "admin", "admin", "hash", "active", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	otherID, err := st.AddUser(ctx, "other", "member", "hash", "active", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	acc, err := accounts.New(st, "0123456789012345678901234567890101234567890123456789012345678901")
	if err != nil {
		t.Fatal(err)
	}
	m := &deviceAccounts{ctx: ctx, cfg: cfg, log: slog.New(slog.NewTextHandler(io.Discard, nil)), st: st, acc: acc, hub: dashboard.NewHub(), users: map[int64]*deviceAccount{}}
	defer m.close()
	srv, err := m.server(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.server(ctx, otherID); err != nil {
		t.Fatal(err)
	}
	a, other := m.users[id], m.users[otherID]
	var old, otherRaw *wa.Client
	_ = a.client.Do(func(c *wa.Client) error { old = c; return nil })
	_ = other.client.Do(func(c *wa.Client) error { otherRaw = c; return nil })
	handle := a.client
	for range 2 {
		a.mu.Lock()
		a.code = "ABCD-1234"
		a.phone = "+91 90000 00000"
		a.mu.Unlock()
		if status := srv.Device.Status().(map[string]any); status["code"] != "ABCD-1234" || status["phone"] != "+91 90000 00000" {
			t.Fatalf("status before unlink = %v", status)
		}
		if err := srv.Device.Unlink(ctx); err != nil {
			t.Fatal(err)
		}
		if a.client != handle || srv.Device != a || a.sell.conn.(accountConn).Runtime != handle {
			t.Fatal("consumer lost stable account handle")
		}
		if p := reflect.ValueOf(srv).Elem().FieldByName("contacts").Elem().Pointer(); p != reflect.ValueOf(handle).Pointer() {
			t.Fatal("MCP contacts bypass account handle")
		}
		if err := handle.Do(func(c *wa.Client) error {
			if c == old || c.WA == old.WA || c.WA.Store == old.WA.Store {
				t.Fatal("client or store reused")
			}
			if n := reflect.ValueOf(c.WA).Elem().FieldByName("eventHandlers").Len(); n != 3 {
				t.Fatalf("handlers registered %d times", n)
			}
			// QR setup is the first relink step. Cancel before any network access.
			qrCtx, cancel := context.WithCancel(ctx)
			_, err := c.WA.GetQRChannel(qrCtx)
			cancel()
			if err != nil {
				return err
			}
			old = c
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		status := srv.Device.Status().(map[string]any)
		if status["linked"] != false || status["connected"] != false || status["code"] != "" || status["phone"] != "" {
			t.Fatal(status)
		}
		if a.sell.connected(0) {
			t.Fatal("fresh device connected without pairing")
		}
		if err := other.client.Do(func(c *wa.Client) error {
			if c != otherRaw {
				t.Fatal("other account replaced")
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
}

// The main account shares cfg's database. After a restart its saved
// settings must stay saved values, not become the defaults the settings
// page compares against, or the next save on that page deletes them.
func TestAccountConfigKeepsMainAccountSavedSettingsOutOfDefaults(t *testing.T) {
	ctx := t.Context()
	cfg := config.Default()
	cfg.StateDir = t.TempDir()
	st, err := store.Open(cfg.DataDB())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	admin, err := st.AddUser(ctx, "admin", "admin", "hash", "active", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	saved := config.Settings{"sell.upi": []byte(`"me@okaxis"`), "sell.smart_haggle": []byte(`true`)}
	if err := st.SaveSettings(ctx, saved, admin); err != nil {
		t.Fatal(err)
	}
	// What run does at start (applySavedSettings), then what
	// deviceAccounts.server does for the account.
	cfg.ApplySaved(saved)
	a, err := accountConfig(ctx, cfg, st, admin)
	if err != nil {
		t.Fatal(err)
	}
	a.ApplySaved(saved)

	file, live := a.File().Values(), a.Live().Values()
	for k, want := range map[string]any{"sell.upi": "me@okaxis", "sell.smart_haggle": true} {
		if fmt.Sprint(file[k]) == fmt.Sprint(want) {
			t.Errorf("%s: saved value %v became the default", k, want)
		}
		if fmt.Sprint(live[k]) != fmt.Sprint(want) {
			t.Errorf("%s: live = %v, want %v", k, live[k], want)
		}
	}
}

func TestDeviceAccountStoreCodeGuards(t *testing.T) {
	sess := make(chan struct{})
	a := &deviceAccount{pairing: true, done: sess}

	// Active matching session stores code and phone.
	if err := a.storeCode(t.Context(), sess, "ABCD-1234", "+91 90000 00000"); err != nil {
		t.Fatalf("storeCode active: %v", err)
	}
	if a.code != "ABCD-1234" || a.phone != "+91 90000 00000" {
		t.Fatalf("got code=%q phone=%q", a.code, a.phone)
	}

	// Cancelled request context must not overwrite the stored code.
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := a.storeCode(canceled, sess, "OLD0-0000", "+91 11111 11111"); err == nil {
		t.Fatal("expected error for cancelled context")
	}
	if a.code != "ABCD-1234" || a.phone != "+91 90000 00000" {
		t.Fatalf("cancelled storeCode overwrote state: code=%q phone=%q", a.code, a.phone)
	}

	// Replaced session must not accept a code from an older session.
	if err := a.storeCode(t.Context(), make(chan struct{}), "STAL-E000", "+91 22222 22222"); err == nil {
		t.Fatal("expected error for mismatched session")
	}
	if a.code != "ABCD-1234" || a.phone != "+91 90000 00000" {
		t.Fatalf("mismatched session overwrote state: code=%q phone=%q", a.code, a.phone)
	}

	// Ended session must not accept a late code.
	a.pairing = false
	if err := a.storeCode(t.Context(), sess, "LATE-0000", "+91 33333 33333"); err == nil {
		t.Fatal("expected error for ended session")
	}
	if a.code != "ABCD-1234" || a.phone != "+91 90000 00000" {
		t.Fatalf("ended session overwrote state: code=%q phone=%q", a.code, a.phone)
	}
}

func TestDeviceAccountsSharedSettingsFanOutNoDeadlock(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	accounts.CheapHashing()
	cfg := config.Default()
	cfg.StateDir = t.TempDir()
	cfg.ApplySaved(nil)
	st, err := store.Open(cfg.DataDB())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	acc, err := accounts.New(st, "")
	if err != nil {
		t.Fatal(err)
	}
	owner, err := acc.Add(ctx, "owner", "long enough pw", accounts.Admin)
	if err != nil {
		t.Fatal(err)
	}
	member, err := acc.Add(ctx, "member", "long enough pw", accounts.Member)
	if err != nil {
		t.Fatal(err)
	}

	rootSrv := mcpserver.New(cfg, st, nil)
	rootSrv.SetAccounts(acc)
	mgr := &deviceAccounts{
		ctx:      ctx,
		cfg:      cfg,
		log:      slog.Default(),
		st:       st,
		acc:      acc,
		hub:      dashboard.NewHub(),
		root:     rootSrv,
		readOnly: true,
		users:    map[int64]*deviceAccount{},
	}
	defer mgr.close()
	rootSrv.ApplySharedSettings = mgr.applySharedSettings

	ownerSrv, err := mgr.server(ctx, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	memberSrv, err := mgr.server(ctx, member.ID)
	if err != nil {
		t.Fatal(err)
	}

	// Owner saving a per-user setting must not deadlock.
	if _, err := ownerSrv.PatchSettings(ctx, config.Settings{"hide_snacks": []byte(`true`)}, nil, config.IsPerUserSetting, owner.ID, nil); err != nil {
		t.Fatalf("owner PatchSettings: %v", err)
	}
	if !ownerSrv.Config().Live().HideSnacks {
		t.Fatal("owner hide_snacks not updated")
	}

	// Admin updating a shared setting on root must fan out to BOTH slot-1 owner
	// and non-owner member without deadlocking.
	if _, err := rootSrv.PatchSettings(ctx, config.Settings{"dedupe.window": []byte(`7200`)}, nil, config.IsSharedSetting, owner.ID, nil); err != nil {
		t.Fatalf("root PatchSettings: %v", err)
	}
	if ownerSrv.Config().Live().Dedupe.Window.Duration != 2*time.Hour {
		t.Fatalf("owner dedupe.window = %v, want 2h", ownerSrv.Config().Live().Dedupe.Window.Duration)
	}
	if memberSrv.Config().Live().Dedupe.Window.Duration != 2*time.Hour {
		t.Fatalf("member dedupe.window = %v, want 2h", memberSrv.Config().Live().Dedupe.Window.Duration)
	}
}
