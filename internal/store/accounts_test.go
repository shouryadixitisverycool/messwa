package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestAccountsStore(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Now()
	id, err := st.AddUser(ctx, "Asha", "member", "h", "active", now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddUser(ctx, "asha", "admin", "h", "active", now); !errors.Is(err, ErrNameTaken) {
		t.Errorf("names must be unique ignoring case: %v", err)
	}
	if u, _ := st.UserByName(ctx, "ASHA"); u == nil || u.ID != id {
		t.Errorf("lookup ignoring case: %+v", u)
	}
	if a, _ := st.FirstAdmin(ctx); a != nil {
		t.Errorf("no admin yet, got %+v", a)
	}

	st.AddSession(ctx, []byte("live"), id, "c", now, now.Add(time.Hour))
	st.AddSession(ctx, []byte("old"), id, "c", now.Add(-2*time.Hour), now.Add(-time.Hour))
	if s, _ := st.Session(ctx, []byte("old"), now); s != nil {
		t.Error("expired session returned")
	}
	if err := st.Prune(ctx, now, now.Add(-14*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	var n int
	st.db.QueryRow(`SELECT count(*) FROM sessions`).Scan(&n)
	if n != 1 {
		t.Errorf("prune left %d sessions, want 1", n)
	}

	st.AddToken(ctx, id, "", []byte("tok"), "mwa_x", now)
	if err := st.RemoveUser(ctx, id); err != nil {
		t.Fatal(err)
	}
	st.db.QueryRow(`SELECT (SELECT count(*) FROM sessions) + (SELECT count(*) FROM mcp_tokens)`).Scan(&n)
	if n != 0 {
		t.Errorf("removing a user left %d sessions and tokens", n)
	}
}

// Accounts from before the welcome tour have used the dashboard already,
// so the migration marks them done, except ones still waiting for
// approval. Accounts made after start without it.
func TestTourDoneMigration(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "legacy.db")
	raw, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`CREATE TABLE users (id INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE COLLATE NOCASE, role TEXT NOT NULL, pw_hash TEXT NOT NULL, mess_key BLOB, mess_key_at INTEGER, created_at INTEGER NOT NULL, disabled INTEGER NOT NULL DEFAULT 0, status TEXT NOT NULL DEFAULT 'active', status_at INTEGER)`,
		`INSERT INTO users(id,name,role,pw_hash,created_at) VALUES(1,'old','member','h',1)`,
		`INSERT INTO users(id,name,role,pw_hash,created_at,status) VALUES(2,'waiting','member','h',1,'requested')`,
	} {
		if _, err := raw.Exec(q); err != nil {
			raw.Close()
			t.Fatal(err)
		}
	}
	raw.Close()

	st, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if u, _ := st.UserByName(ctx, "old"); u == nil || !u.TourDone {
		t.Errorf("an existing account should have the tour done: %+v", u)
	}
	if u, _ := st.UserByName(ctx, "waiting"); u == nil || u.TourDone {
		t.Errorf("an account waiting for approval should still get the tour: %+v", u)
	}
	id, err := st.AddUser(ctx, "new", "member", "h", "pending", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if u, _ := st.User(ctx, id); u == nil || u.TourDone {
		t.Errorf("a new account should start without the tour done: %+v", u)
	}
	if err := st.SetTourDone(ctx, id, true); err != nil {
		t.Fatal(err)
	}
	if u, _ := st.User(ctx, id); !u.TourDone {
		t.Error("SetTourDone didn't stick")
	}

	// The migration runs once: opening the store again leaves the flag be,
	// even for an account that is waiting again.
	w, _ := st.UserByName(ctx, "waiting")
	if err := st.SetTourDone(ctx, w.ID, true); err != nil {
		t.Fatal(err)
	}
	st.Close()
	st, err = Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if u, _ := st.UserByName(ctx, "waiting"); u == nil || !u.TourDone {
		t.Errorf("reopening the store reset tour_done: %+v", u)
	}
}
