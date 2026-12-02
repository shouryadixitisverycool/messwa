package store

import (
	"context"
	"math"
	"path/filepath"
	"testing"
	"time"
)

func TestFairnessFiveDayRotationAndIdempotency(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "board.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// Uncontested wave (k=1) does nothing.
	now := time.Unix(1795225500, 0)
	applied, err := st.ApplyFairnessWave(ctx, "2026-11-21|breakfast|kadamba|veg|1", []int64{1}, 1, now)
	if err != nil || applied {
		t.Fatalf("k=1 wave: applied=%v err=%v", applied, err)
	}

	// Simulate 5 days with 5 regulars (1 group -> leads=1). Each day pick
	// highest lead_balance, then highest rank_balance.
	users := []int64{1, 2, 3, 4, 5}
	leads := map[int64]int{}
	for day := 1; day <= 5; day++ {
		bal, err := st.FairnessBalances(ctx, users)
		if err != nil {
			t.Fatal(err)
		}
		order := append([]int64(nil), users...)
		for i := 1; i < len(order); i++ {
			for j := i; j > 0; j-- {
				a, b := bal[order[j]], bal[order[j-1]]
				if a.LeadBalance > b.LeadBalance+1e-9 || (math.Abs(a.LeadBalance-b.LeadBalance) <= 1e-9 && a.RankBalance > b.RankBalance+1e-9) {
					order[j], order[j-1] = order[j-1], order[j]
				}
			}
		}
		leads[order[0]]++
		key := "2026-11-2" + string(rune('0'+day)) + "|breakfast|kadamba|veg"
		ok, err := st.ApplyFairnessWave(ctx, key, order, 1, now.Add(time.Duration(day)*24*time.Hour))
		if err != nil || !ok {
			t.Fatalf("day %d apply: ok=%v err=%v", day, ok, err)
		}
		// Re-applying same waveKey is a no-op (restart safe).
		again, err := st.ApplyFairnessWave(ctx, key, order, 1, now.Add(time.Duration(day)*24*time.Hour))
		if err != nil || again {
			t.Fatalf("day %d duplicate apply: again=%v err=%v", day, again, err)
		}
	}

	for _, u := range users {
		if leads[u] != 1 {
			t.Fatalf("user %d led %d times in 5 days, want 1 (all=%v)", u, leads[u], leads)
		}
	}
	bal, err := st.FairnessBalances(ctx, users)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range users {
		if math.Abs(bal[u].LeadBalance) > 1e-9 {
			t.Fatalf("user %d lead_balance = %v, want 0", u, bal[u].LeadBalance)
		}
	}
}

func TestFairnessMultiGroupZeroSum(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "board.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	now := time.Unix(1795225500, 0)
	// 5 users across 3 groups -> 3 get immediate slots (-0.4), 2 wait (+0.6).
	ok, err := st.ApplyFairnessWave(ctx, "2026-11-21|breakfast|kadamba|veg", []int64{1, 2, 3, 4, 5}, 3, now)
	if err != nil || !ok {
		t.Fatalf("apply: ok=%v err=%v", ok, err)
	}
	bal, err := st.FairnessBalances(ctx, []int64{1, 2, 3, 4, 5})
	if err != nil {
		t.Fatal(err)
	}
	sum := 0.0
	for id := int64(1); id <= 5; id++ {
		sum += bal[id].LeadBalance
	}
	if math.Abs(sum) > 1e-9 {
		t.Fatalf("lead_balance sum = %v, want 0", sum)
	}
	if math.Abs(bal[1].LeadBalance-(-0.4)) > 1e-9 || math.Abs(bal[4].LeadBalance-0.6) > 1e-9 {
		t.Fatalf("unexpected balances: %+v", bal)
	}
}

func TestBuyPostClaimsSharedAcrossPrivateStores(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	board, err := Open(filepath.Join(dir, "board.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer board.Close()
	u1, err := OpenPrivate(filepath.Join(dir, "u1.db"), board)
	if err != nil {
		t.Fatal(err)
	}
	defer u1.Close()
	u2, err := OpenPrivate(filepath.Join(dir, "u2.db"), board)
	if err != nil {
		t.Fatal(err)
	}
	defer u2.Close()

	now := time.Unix(1795225500, 0)
	ok, err := u1.ClaimBuyPost(ctx, 42, 1, 10, now, 4*time.Minute)
	if err != nil || !ok {
		t.Fatalf("u1 claim: ok=%v err=%v", ok, err)
	}
	// Second user is blocked while lease is active.
	ok, err = u2.ClaimBuyPost(ctx, 42, 2, 20, now.Add(time.Minute), 4*time.Minute)
	if err != nil || ok {
		t.Fatalf("u2 claim during active lease: ok=%v err=%v", ok, err)
	}
	// Same user/task can renew cleanly.
	ok, err = u1.ClaimBuyPost(ctx, 42, 1, 10, now.Add(time.Minute), 4*time.Minute)
	if err != nil || !ok {
		t.Fatalf("u1 renew: ok=%v err=%v", ok, err)
	}
	// Releasing u1's claims lets u2 claim immediately.
	if err := u1.ReleaseTaskBuyPostClaims(ctx, 1, 10); err != nil {
		t.Fatal(err)
	}
	ok, err = u2.ClaimBuyPost(ctx, 42, 2, 20, now.Add(2*time.Minute), 4*time.Minute)
	if err != nil || !ok {
		t.Fatalf("u2 claim after release: ok=%v err=%v", ok, err)
	}
	// After TTL expires, u1 can claim again.
	ok, err = u1.ClaimBuyPost(ctx, 42, 1, 11, now.Add(7*time.Minute), 4*time.Minute)
	if err != nil || !ok {
		t.Fatalf("u1 claim after expiry: ok=%v err=%v", ok, err)
	}
}

func TestAfterIgnoresCoordinatedPostsInListingsCount(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "board.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	chat := "120363000000000001@g.us"
	base := time.Unix(1795225500, 0)
	addSell := func(id, seller string, ts time.Time, coordinated bool) {
		t.Helper()
		if _, err := st.AppendLog(ctx, LogEntry{Chat: chat, ID: id, Type: "post", Sender: seller, TS: ts, Text: "sell kadamba veg breakfast 30"}); err != nil {
			t.Fatal(err)
		}
		l := Listing{Seller: seller, Kind: "sell", Meal: "breakfast", MealSource: "named", MealDate: "2026-11-21", MealEnd: base.Add(2 * time.Hour), Mess: "kadamba", Diet: "veg", Price: 30, Qty: 1, Text: "sell kadamba veg breakfast 30", Norm: "sell kadamba veg breakfast 30", FirstSeen: ts, LastSeen: ts}
		if err := st.CreateListing(ctx, &l); err != nil {
			t.Fatal(err)
		}
		if err := st.AddPost(ctx, Post{Chat: chat, ID: id, ListingID: l.ID, Sender: seller, TS: ts, Text: l.Text}); err != nil {
			t.Fatal(err)
		}
		if coordinated {
			if err := st.RecordCoordinatedPost(ctx, chat, id, 2, ts); err != nil {
				t.Fatal(err)
			}
		}
	}

	addSell("p0", "910000000001@s.whatsapp.net", base, true)
	addSell("p1", "910000000002@s.whatsapp.net", base.Add(10*time.Second), true)  // fellow messwa account
	addSell("p2", "910000000003@s.whatsapp.net", base.Add(20*time.Second), false) // external seller

	after, known, err := st.After(ctx, chat, "p0")
	if err != nil || !known {
		t.Fatalf("After: known=%v err=%v", known, err)
	}
	if after.Messages != 1 {
		t.Fatalf("Messages = %d, want 1 (coordinated fellow post must not count)", after.Messages)
	}
	if after.Listings != 1 {
		t.Fatalf("Listings = %d, want 1 (coordinated fellow post must not count)", after.Listings)
	}
}

func TestNormalizedRankBalanceScalesTo20Users(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "board.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	users := make([]int64, 20)
	for i := range 20 {
		users[i] = int64(i + 1)
	}
	now := time.Unix(1795225500, 0)
	ok, err := st.ApplyFairnessWave(ctx, "20-user-wave", users, 1, now)
	if err != nil || !ok {
		t.Fatalf("apply: ok=%v err=%v", ok, err)
	}
	bal, err := st.FairnessBalances(ctx, users)
	if err != nil {
		t.Fatal(err)
	}
	rankSum := 0.0
	for i, u := range users {
		rb := bal[u].RankBalance
		rankSum += rb
		if math.Abs(rb) > 1.0+1e-9 {
			t.Fatalf("user %d rank_balance = %v, should stay within [-1, 1] after one wave", u, rb)
		}
		if i > 0 && rb <= bal[users[i-1]].RankBalance {
			t.Fatalf("rank_balance not strictly increasing at %d: %v <= %v", i, rb, bal[users[i-1]].RankBalance)
		}
	}
	if math.Abs(rankSum) > 1e-9 {
		t.Fatalf("rank_balance sum = %v, want 0", rankSum)
	}
}

func TestCommitFairnessDeltaIdempotent(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "board.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	now := time.Unix(1795225500, 0)
	ok, err := st.CommitFairnessDelta(ctx, "w1", 7, 0.2, 0.5, now)
	if err != nil || !ok {
		t.Fatalf("first commit: ok=%v err=%v", ok, err)
	}
	again, err := st.CommitFairnessDelta(ctx, "w1", 7, 0.2, 0.5, now)
	if err != nil || again {
		t.Fatalf("duplicate commit: again=%v err=%v", again, err)
	}
	bal, err := st.FairnessBalances(ctx, []int64{7})
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(bal[7].LeadBalance-0.2) > 1e-9 || math.Abs(bal[7].RankBalance-0.5) > 1e-9 {
		t.Fatalf("bal = %+v", bal[7])
	}
}
