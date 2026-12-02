package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"math"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"go.mau.fi/whatsmeow/types"

	"messwa/internal/store"
)

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// multiAccountFixture spins up n independent sellManagers (each with its own
// private store and WhatsApp connection) sharing one board DB and one
// postCoordinator.
type multiAccountFixture struct {
	t      *testing.T
	board  *store.Store
	coord  *postCoordinator
	groups []types.JID
	date   string
	users  []*sellFixture
	mgrs   []*sellManager
}

func newMultiAccountFixture(t *testing.T, ctx context.Context, nUsers, nGroups int) *multiAccountFixture {
	t.Helper()
	dir := t.TempDir()
	board, err := store.Open(filepath.Join(dir, "board.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { board.Close() })

	groups := make([]types.JID, nGroups)
	groupStrs := make([]string, nGroups)
	groupInfos := make([]*types.GroupInfo, nGroups)
	for i := range nGroups {
		g := types.NewJID(fmt.Sprintf("1203630000000000%02d", i+1), types.GroupServer)
		groups[i] = g
		groupStrs[i] = g.String()
		groupInfos[i] = &types.GroupInfo{JID: g, GroupName: types.GroupName{Name: fmt.Sprintf("Mess %d", i+1)}}
	}

	coord := newPostCoordinator(board, testLogger(), time.UTC)
	mf := &multiAccountFixture{t: t, board: board, coord: coord, groups: groups}

	for i := range nUsers {
		f := newSellFixture(t, filepath.Join(dir, fmt.Sprintf("user-%d.db", i+1)))
		// Replace private store with one sharing boardDB.
		f.st.Close()
		priv, err := store.OpenPrivate(filepath.Join(dir, fmt.Sprintf("user-%d-priv.db", i+1)), board)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { priv.Close() })
		f.st = priv
		f.cfg.Groups = append([]string(nil), groupStrs...)
		f.cfg.Sell.GroupCount = nGroups
		f.cfg.Sell.MessageBuyPosts = false
		f.conn.groups = append([]*types.GroupInfo(nil), groupInfos...)
		f.group = groups[0]
		if mf.date == "" {
			mf.date = f.date
		} else {
			f.date = mf.date
		}
		m := f.manager(ctx)
		m.coord = coord
		mf.users = append(mf.users, f)
		mf.mgrs = append(mf.mgrs, m)
	}
	return mf
}

func TestCoordinatorSingleGroupTurnTakingAndPromotion(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		mf := newMultiAccountFixture(t, ctx, 3, 1)

		taskIDs := make([]int64, 3)
		for i := range 3 {
			id, err := mf.mgrs[i].Start(ctx, int64(i+1), mf.date, "lunch", 30, 30, "")
			if err != nil {
				t.Fatalf("user %d start: %v", i+1, err)
			}
			taskIDs[i] = id
		}
		// Let the wave-coalesce window close.
		time.Sleep(defaultWaveCoalesce + 50*time.Millisecond)
		synctest.Wait()

		postedIdx := -1
		queuedCount := 0
		for i := range 3 {
			p := groupPosts(mf.users[i].conn, mf.groups[0])
			if len(p) == 1 {
				if postedIdx != -1 {
					t.Fatalf("more than one account posted in the same group: %d and %d", postedIdx, i)
				}
				postedIdx = i
			} else if len(p) > 1 {
				t.Fatalf("account %d posted %d times", i, len(p))
			} else {
				pos, total, waitPos, nextAt, ok := mf.mgrs[i].QueueStatus(taskIDs[i])
				if !ok || total != 3 || pos < 2 || waitPos < 1 || nextAt.IsZero() {
					t.Fatalf("queued account %d QueueStatus = (%d, %d, %d, %v, %v)", i, pos, total, waitPos, nextAt, ok)
				}
				queuedCount++
			}
		}
		if postedIdx < 0 || queuedCount != 2 {
			t.Fatalf("expected 1 posted and 2 queued, got postedIdx=%d queued=%d", postedIdx, queuedCount)
		}

		// Seller #1 gets a buyer who enters payment (or sells) -> Seller #2 promotes immediately.
		firstPost := groupPosts(mf.users[postedIdx].conn, mf.groups[0])[0]
		mf.users[postedIdx].conn.emit(replyTo(buyerA, mf.groups[0], firstPost.id, "interested"))
		synctest.Wait()

		secondIdx := -1
		for i := range 3 {
			if i == postedIdx {
				continue
			}
			if p := groupPosts(mf.users[i].conn, mf.groups[0]); len(p) == 1 {
				if secondIdx != -1 {
					t.Fatalf("multiple accounts promoted at once: %d and %d", secondIdx, i)
				}
				secondIdx = i
			}
		}
		if secondIdx < 0 {
			t.Fatal("second seller did not promote immediately when first entered payment")
		}
		secondPost := groupPosts(mf.users[secondIdx].conn, mf.groups[0])[0]
		if secondPost.text == firstPost.text {
			t.Fatalf("expected varied phrasing, both posted %q", firstPost.text)
		}

		// Seller #2 gets no reply -> after stale lease expires, Seller #3 promotes automatically.
		thirdIdx := 3 - postedIdx - secondIdx
		if p := groupPosts(mf.users[thirdIdx].conn, mf.groups[0]); len(p) != 0 {
			t.Fatalf("third seller posted early: %+v", p)
		}
		time.Sleep(defaultStaleLease + 50*time.Millisecond)
		synctest.Wait()
		thirdPosts := groupPosts(mf.users[thirdIdx].conn, mf.groups[0])
		if len(thirdPosts) != 1 {
			t.Fatalf("third seller did not promote after stale lease: %+v", thirdPosts)
		}
		if thirdPosts[0].text == firstPost.text || thirdPosts[0].text == secondPost.text {
			t.Fatalf("expected distinct phrasing for third seller: %q vs %q, %q", thirdPosts[0].text, firstPost.text, secondPost.text)
		}
	})
}

func TestCoordinatorMultiGroupRoundRobin(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		mf := newMultiAccountFixture(t, ctx, 4, 3)

		taskIDs := make([]int64, 4)
		for i := range 4 {
			id, err := mf.mgrs[i].Start(ctx, int64(i+1), mf.date, "lunch", 30, 30, "")
			if err != nil {
				t.Fatalf("user %d start: %v", i+1, err)
			}
			taskIDs[i] = id
		}
		time.Sleep(defaultWaveCoalesce + 50*time.Millisecond)
		synctest.Wait()

		// Each of the 3 groups must receive strictly 1 post from 3 distinct accounts,
		// while the 4th account waits in queue.
		perGroup := make([]int, 3)
		perUser := make([]int, 4)
		texts := map[string]bool{}
		for u := range 4 {
			for g := range 3 {
				ps := groupPosts(mf.users[u].conn, mf.groups[g])
				perGroup[g] += len(ps)
				perUser[u] += len(ps)
				for _, p := range ps {
					texts[p.text] = true
				}
			}
		}
		for g, count := range perGroup {
			if count != 1 {
				t.Fatalf("group %d got %d posts, want 1 (all=%v)", g, count, perGroup)
			}
		}
		liveUsers, waitingUsers := 0, 0
		for u, count := range perUser {
			switch count {
			case 1:
				liveUsers++
			case 0:
				waitingUsers++
				if _, _, waitPos, _, ok := mf.mgrs[u].QueueStatus(taskIDs[u]); !ok || waitPos != 1 {
					t.Fatalf("waiting user %d QueueStatus waitPos=%d ok=%v", u, waitPos, ok)
				}
			default:
				t.Fatalf("user %d posted in %d groups before all users got 1 slot", u, count)
			}
		}
		if liveUsers != 3 || waitingUsers != 1 {
			t.Fatalf("liveUsers=%d waitingUsers=%d, want 3 and 1", liveUsers, waitingUsers)
		}
		if len(texts) != 3 {
			t.Fatalf("expected 3 distinct offer texts across groups, got %v", texts)
		}
	})
}

func TestCoordinatorPriceTierPreventsSquatting(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "board.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	now := time.Date(2026, 11, 21, 7, 15, 0, 0, time.UTC)
	c := newPostCoordinator(st, testLogger(), time.UTC)
	c.now = func() time.Time { return now }
	c.waveCoalesce = 0
	c.prices = func(context.Context, string, string) ([]store.ServingPrices, error) {
		return []store.ServingPrices{
			{Date: "2026-11-14", Meal: "breakfast", Mess: "kadamba", Diet: "veg", Prices: []int{30, 30, 30, 35, 25}},
		}, nil
	}

	// Give user 1 a high positive fairness balance to prove overpriced asks
	// still queue behind competitively priced asks.
	if _, err := st.ApplyFairnessWave(ctx, "prior-wave", []int64{99, 1}, 1, now.Add(-24*time.Hour)); err != nil {
		t.Fatal(err)
	}

	bucket := coordBucket{Date: "2026-11-21", Meal: "breakfast", Mess: "kadamba", Diet: "veg"}
	kSquatter := coordKey{UserID: 1, TaskID: 1}
	kNormal := coordKey{UserID: 2, TaskID: 2}
	c.Register(ctx, coordTask{Key: kSquatter, Bucket: bucket, MinPaise: 7000, MaxPaise: 7000, ShowPrice: true, EndsAt: now.Add(2 * time.Hour), CreatedAt: now, Groups: []string{"g1"}})
	c.Register(ctx, coordTask{Key: kNormal, Bucket: bucket, MinPaise: 3000, MaxPaise: 3500, ShowPrice: true, EndsAt: now.Add(2 * time.Hour), CreatedAt: now, Groups: []string{"g1"}})

	// Squatter must not grab g1 while competitive user 2 is waiting.
	g, _, _, _, _ := c.tryAcquireGroup(kSquatter)
	if g != "" {
		t.Fatalf("overpriced squatter acquired %q ahead of normal seller", g)
	}
	g, _, _, _, _ = c.tryAcquireGroup(kNormal)
	if g != "g1" {
		t.Fatalf("normal seller got %q, want g1", g)
	}

	// Lowering squatter's price moves them into tier 0.
	c.UpdatePrices(kSquatter, 3000, 3500)
	c.mu.Lock()
	tier := c.byKey[kSquatter].tier
	c.mu.Unlock()
	if tier != 0 {
		t.Fatalf("updated squatter tier = %d, want 0", tier)
	}
}

func TestCoordinatorFiveDayFairnessRotation(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "board.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	leads := map[int64]int{}
	for day := 1; day <= 5; day++ {
		now := time.Date(2026, 11, 20+day, 7, 15, 0, 0, time.UTC)
		c := newPostCoordinator(st, testLogger(), time.UTC)
		c.now = func() time.Time { return now }
		c.waveCoalesce = time.Second
		c.prices = nil

		bucket := coordBucket{Date: now.Format("2006-01-02"), Meal: "breakfast", Mess: "kadamba", Diet: "veg"}
		for u := int64(1); u <= 5; u++ {
			c.Register(ctx, coordTask{
				Key:       coordKey{UserID: u, TaskID: u},
				Bucket:    bucket,
				MinPaise:  3000,
				MaxPaise:  3000,
				ShowPrice: true,
				EndsAt:    now.Add(2 * time.Hour),
				CreatedAt: now,
				Groups:    []string{"g1"},
			})
		}
		// Advance past waveCoalesce and settle.
		now = now.Add(2 * time.Second)
		c.settleWave(ctx, coordKey{UserID: 1, TaskID: 1})

		var winner int64
		for u := int64(1); u <= 5; u++ {
			g, _, _, _, _ := c.tryAcquireGroup(coordKey{UserID: u, TaskID: u})
			if g == "g1" {
				if winner != 0 {
					t.Fatalf("day %d: multiple winners %d and %d", day, winner, u)
				}
				winner = u
			}
		}
		if winner == 0 {
			t.Fatalf("day %d: no winner selected", day)
		}
		// Winner posts (commits -0.8), waiters stay until natural end (commit +0.2).
		c.NotePosted(coordKey{UserID: winner, TaskID: winner}, "g1", now)
		for u := int64(1); u <= 5; u++ {
			c.Unregister(coordKey{UserID: u, TaskID: u}, true)
		}
		leads[winner]++
	}

	for u := int64(1); u <= 5; u++ {
		if leads[u] != 1 {
			t.Fatalf("user %d led %d times across 5 days, want 1 (leads=%v)", u, leads[u], leads)
		}
	}
	bal, err := st.FairnessBalances(ctx, []int64{1, 2, 3, 4, 5})
	if err != nil {
		t.Fatal(err)
	}
	for u := int64(1); u <= 5; u++ {
		if math.Abs(bal[u].LeadBalance) > 1e-9 {
			t.Fatalf("user %d lead_balance = %v, want 0", u, bal[u].LeadBalance)
		}
	}
}

func TestCoordinatorBuyPostSingleClaimAcrossAccounts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		mf := newMultiAccountFixture(t, ctx, 2, 1)
		for i := range 2 {
			mf.users[i].cfg.Sell.MessageBuyPosts = true
		}

		// Record one open buy post on the shared board DB.
		mf.users[0].buyPost(buyerA, "lunch", "bakul", "", "need bakul lunch")

		id1, err := mf.mgrs[0].Start(ctx, 1, mf.date, "lunch", 30, 30, "")
		if err != nil {
			t.Fatal(err)
		}
		id2, err := mf.mgrs[1].Start(ctx, 2, mf.date, "lunch", 30, 30, "")
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(5 * time.Second)
		synctest.Wait()

		m1 := sentTo(mf.users[0].conn.messages(), buyerA)
		m2 := sentTo(mf.users[1].conn.messages(), buyerA)
		if (len(m1) > 0) == (len(m2) > 0) {
			t.Fatalf("expected strictly 1 account to DM buy poster; u1=%d msgs, u2=%d msgs", len(m1), len(m2))
		}

		// Cancel whichever account claimed the buy post -> its claim releases
		// and the other account reaches the buyer on its next sweep.
		claimer, other := 0, 1
		claimerID := id1
		if len(m2) > 0 {
			claimer, other = 1, 0
			claimerID = id2
		}
		if err := mf.mgrs[claimer].Cancel(ctx, claimerID, false); err != nil {
			t.Fatal(err)
		}
		time.Sleep(buyPostSweep + time.Second)
		synctest.Wait()
		if got := sentTo(mf.users[other].conn.messages(), buyerA); len(got) == 0 {
			t.Fatalf("second account did not pick up buy post after claimer cancelled")
		}
	})
}

func TestCoordinatorDefersRepostWhilePeerQueued(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 21, 7, 15, 0, 0, time.UTC)
	c := newPostCoordinator(nil, testLogger(), time.UTC)
	c.now = func() time.Time { return now }
	c.waveCoalesce = 0

	bucket := coordBucket{Date: "2026-11-21", Meal: "breakfast", Mess: "kadamba", Diet: "veg"}
	k1 := coordKey{UserID: 1, TaskID: 1}
	k2 := coordKey{UserID: 2, TaskID: 2}
	c.Register(ctx, coordTask{Key: k1, Bucket: bucket, EndsAt: now.Add(2 * time.Hour), CreatedAt: now, Groups: []string{"g1"}})
	g, _, _, _, _ := c.tryAcquireGroup(k1)
	if g != "g1" {
		t.Fatalf("k1 got %q", g)
	}
	c.NotePosted(k1, "g1", now)

	// k2 joins and waits for g1.
	c.Register(ctx, coordTask{Key: k2, Bucket: bucket, EndsAt: now.Add(2 * time.Hour), CreatedAt: now.Add(time.Minute), Groups: []string{"g1"}})
	now = now.Add(6 * time.Minute) // past stale lease & MinRepostGap
	if c.CanRepost(k1, "g1") {
		t.Fatal("CanRepost returned true while peer k2 is waiting for its first post")
	}

	// Once k2 unregisters, k1 can repost cleanly.
	c.Unregister(k2, false)
	if !c.CanRepost(k1, "g1") {
		t.Fatal("CanRepost returned false with no waiting peers or competing leases")
	}
}

func TestCoordinatorLeaseCompression(t *testing.T) {
	now := time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC)
	c := newPostCoordinator(nil, testLogger(), time.UTC)

	// Small queue, plenty of time -> base 4m lease.
	if got := c.leaseDurationLocked(2, now.Add(2*time.Hour), now); got != defaultStaleLease {
		t.Fatalf("small queue lease = %v, want %v", got, defaultStaleLease)
	}
	// Deep queue (10 waiting) -> 20m/10 = 2m.
	if got := c.leaseDurationLocked(10, now.Add(2*time.Hour), now); got != 2*time.Minute {
		t.Fatalf("deep queue lease = %v, want 2m", got)
	}
	// Huge queue (30 waiting) -> clamped to minStaleLease (90s).
	if got := c.leaseDurationLocked(30, now.Add(2*time.Hour), now); got != minStaleLease {
		t.Fatalf("huge queue lease = %v, want %v", got, minStaleLease)
	}
	// Near deadline (10m left, 4 waiting) -> 10m / 6 = 1m40s.
	if got := c.leaseDurationLocked(4, now.Add(10*time.Minute), now); got != 100*time.Second {
		t.Fatalf("near deadline lease = %v, want 100s", got)
	}
	// Very close to deadline (2m left) -> minDeadlineLease (45s).
	if got := c.leaseDurationLocked(4, now.Add(2*time.Minute), now); got != minDeadlineLease {
		t.Fatalf("very close deadline lease = %v, want %v", got, minDeadlineLease)
	}
}

func TestCoordinatorNoCancelOrTier1Farming(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "board.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	now := time.Date(2026, 11, 21, 7, 15, 0, 0, time.UTC)
	c := newPostCoordinator(st, testLogger(), time.UTC)
	c.now = func() time.Time { return now }
	c.waveCoalesce = time.Second
	c.prices = func(context.Context, string, string) ([]store.ServingPrices, error) {
		return []store.ServingPrices{
			{Date: "2026-11-14", Meal: "breakfast", Mess: "kadamba", Diet: "veg", Prices: []int{30, 30, 30, 30}},
		}, nil
	}

	bucket := coordBucket{Date: "2026-11-21", Meal: "breakfast", Mess: "kadamba", Diet: "veg"}
	k1 := coordKey{UserID: 1, TaskID: 1}
	k2 := coordKey{UserID: 2, TaskID: 2}
	kSquat := coordKey{UserID: 3, TaskID: 3}
	c.Register(ctx, coordTask{Key: k1, Bucket: bucket, MinPaise: 3000, MaxPaise: 3000, ShowPrice: true, EndsAt: now.Add(2 * time.Hour), CreatedAt: now, Groups: []string{"g1"}})
	c.Register(ctx, coordTask{Key: k2, Bucket: bucket, MinPaise: 3000, MaxPaise: 3000, ShowPrice: true, EndsAt: now.Add(2 * time.Hour), CreatedAt: now, Groups: []string{"g1"}})
	c.Register(ctx, coordTask{Key: kSquat, Bucket: bucket, MinPaise: 7000, MaxPaise: 7000, ShowPrice: true, EndsAt: now.Add(2 * time.Hour), CreatedAt: now, Groups: []string{"g1"}})

	now = now.Add(2 * time.Second)
	c.settleWave(ctx, k1)

	// Figure out which of k1/k2 won and cancel the loser immediately.
	winner, loser := k1, k2
	if g, _, _, _, _ := c.tryAcquireGroup(k1); g != "g1" {
		winner, loser = k2, k1
		if g2, _, _, _, _ := c.tryAcquireGroup(k2); g2 != "g1" {
			t.Fatal("neither tier-0 contender acquired g1")
		}
	}
	c.NotePosted(winner, "g1", now)
	// Loser cancels right away (natural=false) -> must NOT earn fairness credit.
	c.Unregister(loser, false)
	// Squatter finishes naturally -> still tier 1, must NOT earn fairness credit.
	c.Unregister(kSquat, true)

	bal, err := st.FairnessBalances(ctx, []int64{1, 2, 3})
	if err != nil {
		t.Fatal(err)
	}
	if bal[loser.UserID].LeadBalance != 0 {
		t.Fatalf("cancelled loser farmed lead_balance = %v, want 0", bal[loser.UserID].LeadBalance)
	}
	if bal[kSquat.UserID].LeadBalance != 0 || bal[kSquat.UserID].RankBalance != 0 {
		t.Fatalf("tier-1 squatter farmed balance = %+v, want 0", bal[kSquat.UserID])
	}
	if bal[winner.UserID].LeadBalance >= 0 {
		t.Fatalf("posted winner lead_balance = %v, want < 0", bal[winner.UserID].LeadBalance)
	}
}

func TestCoordinatorWavePinAndFrozenVariantAndLeaseGuard(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "board.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	now := time.Date(2026, 11, 21, 7, 15, 0, 0, time.UTC)
	c := newPostCoordinator(st, testLogger(), time.UTC)
	c.now = func() time.Time { return now }
	c.waveCoalesce = time.Second
	c.prices = nil

	bucket := coordBucket{Date: "2026-11-21", Meal: "breakfast", Mess: "kadamba", Diet: "veg"}
	k1 := coordKey{UserID: 1, TaskID: 1}
	k2 := coordKey{UserID: 2, TaskID: 2}
	kLate := coordKey{UserID: 3, TaskID: 3}
	c.Register(ctx, coordTask{Key: k1, Bucket: bucket, EndsAt: now.Add(2 * time.Hour), CreatedAt: now, Groups: []string{"g1"}})
	c.Register(ctx, coordTask{Key: k2, Bucket: bucket, EndsAt: now.Add(2 * time.Hour), CreatedAt: now, Groups: []string{"g1"}})

	now = now.Add(2 * time.Second)
	c.settleWave(ctx, k1)

	// Late arrival registers BEFORE the wave winner calls tryAcquireGroup.
	// It must NOT reset the settled wave or steal the winner's pinned slot.
	c.Register(ctx, coordTask{Key: kLate, Bucket: bucket, EndsAt: now.Add(2 * time.Hour), CreatedAt: now, Groups: []string{"g1"}})
	if g, _, _, _, _ := c.tryAcquireGroup(kLate); g != "" {
		t.Fatalf("late arrival stole pinned slot %q", g)
	}

	var winner coordKey
	for _, k := range []coordKey{k1, k2} {
		if g, _, _, _, _ := c.tryAcquireGroup(k); g == "g1" {
			winner = k
			break
		}
	}
	if winner.UserID == 0 {
		t.Fatal("wave winner failed to acquire g1 after late registration")
	}
	frozenVar := c.OfferVariant(winner)
	c.NotePosted(winner, "g1", now)

	// Advance past stale lease so kLate opens a new wave -> winner's variant must stay frozen.
	now = now.Add(defaultStaleLease + time.Minute)
	k4 := coordKey{UserID: 4, TaskID: 4}
	c.Register(ctx, coordTask{Key: k4, Bucket: bucket, EndsAt: now.Add(2 * time.Hour), CreatedAt: now, Groups: []string{"g1"}})
	now = now.Add(2 * time.Second)
	c.settleWave(ctx, k4)
	if got := c.OfferVariant(winner); got != frozenVar {
		t.Fatalf("posted winner variant mutated from %d to %d on later wave", frozenVar, got)
	}

	// Lease-overwrite guard: whichever waiting peer wins wave 2 takes g1, then
	// a stale NotePosted from wave 1's winner must NOT overwrite the newer lease.
	var nextHolder coordKey
	for _, cand := range []coordKey{k1, k2, kLate, k4} {
		if cand == winner {
			continue
		}
		if gg, _, _, _, _ := c.tryAcquireGroup(cand); gg == "g1" {
			nextHolder = cand
			break
		}
	}
	if nextHolder.UserID == 0 {
		t.Fatal("no waiting peer acquired expired g1")
	}
	c.NotePosted(nextHolder, "g1", now)
	c.NotePosted(winner, "g1", now.Add(-time.Minute))

	c.mu.Lock()
	holder := c.buckets[bucket].leases["g1"].Holder
	c.mu.Unlock()
	if holder != nextHolder {
		t.Fatalf("late NotePosted overwrote lease holder: got %+v, want %+v", holder, nextHolder)
	}
}

func TestCoordinatorAllFailedTaskEndsFailedAndDoesNotBlock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		mf := newMultiAccountFixture(t, ctx, 2, 1)
		mf.users[0].conn.refuse = map[types.JID]bool{mf.groups[0]: true}

		id1, err := mf.mgrs[0].Start(ctx, 1, mf.date, "lunch", 30, 30, "")
		if err != nil {
			t.Fatal(err)
		}
		id2, err := mf.mgrs[1].Start(ctx, 2, mf.date, "lunch", 30, 30, "")
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(defaultWaveCoalesce + 500*time.Millisecond)
		synctest.Wait()

		// If user 2 won first, advance past its stale lease so user 1 attempts
		// its send and fails cleanly; if user 1 won first, user 2 already posted.
		if mf.users[0].task(id1).State == store.TaskActive {
			time.Sleep(defaultStaleLease + 500*time.Millisecond)
			synctest.Wait()
		}
		if p := groupPosts(mf.users[1].conn, mf.groups[0]); len(p) != 1 {
			t.Fatalf("user 2 did not post: %+v", p)
		}
		if task := mf.users[0].task(id1); task.State != store.TaskFailed {
			t.Fatalf("all-failed task state = %s, want failed", task.State)
		}
		// User 2's repost is not blocked by the failed task.
		if !mf.coord.CanRepost(coordKey{UserID: 2, TaskID: id2}, mf.groups[0].String()) {
			t.Fatal("failed peer still blocked CanRepost")
		}
	})
}

func TestCoordinatorBuyPostClaimRenewedDuringNegotiation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		mf := newMultiAccountFixture(t, ctx, 2, 1)
		for i := range 2 {
			mf.users[i].cfg.Sell.MessageBuyPosts = true
			mf.mgrs[i] = mf.users[i].negotiatingManager(ctx, 40)
			mf.mgrs[i].coord = mf.coord
		}

		mf.users[0].buyPost(buyerA, "lunch", "bakul", "", "need bakul lunch")
		if _, err := mf.mgrs[0].Start(ctx, 1, mf.date, "lunch", 30, 60, ""); err != nil {
			t.Fatal(err)
		}
		if _, err := mf.mgrs[1].Start(ctx, 2, mf.date, "lunch", 30, 60, ""); err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Second)
		synctest.Wait()

		claimer, other := 0, 1
		if len(sentTo(mf.users[1].conn.messages(), buyerA)) > 0 {
			claimer, other = 1, 0
		}
		if len(sentTo(mf.users[claimer].conn.messages(), buyerA)) == 0 {
			t.Fatal("neither account messaged buy poster")
		}
		// Buyer replies to start negotiating -> sweeps must renew the claim past 4m.
		mf.users[claimer].conn.emit(dm(buyerA, "35?"))
		synctest.Wait()

		time.Sleep(buyPostClaimTTL + 90*time.Second)
		synctest.Wait()
		if got := sentTo(mf.users[other].conn.messages(), buyerA); len(got) != 0 {
			t.Fatalf("other account interrupted active buy-post negotiation: %+v", got)
		}
	})
}

// A buy poster who got our opening DM while every session slot is taken
// waits for a turn, which can outlast the lease. The claim must hold so a
// second account doesn't DM them too.
func TestCoordinatorBuyPostClaimRenewedWhileAwaitingTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		mf := newMultiAccountFixture(t, ctx, 2, 1)
		for i := range 2 {
			mf.users[i].cfg.Sell.MessageBuyPosts = true
			mf.mgrs[i] = mf.users[i].negotiatingManager(ctx, 40)
			mf.mgrs[i].coord = mf.coord
		}

		id, err := mf.mgrs[0].Start(ctx, 1, mf.date, "lunch", 30, 60, "")
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Second)
		synctest.Wait()
		rt := mf.mgrs[0].runningTask(id)
		if rt == nil || rt.neg.Load() == nil {
			t.Fatal("account 1's task is not negotiating")
		}
		// Every session slot is busy, as with maxSessions buyers haggling.
		n := rt.neg.Load()
		for len(n.slots) < cap(n.slots) {
			n.slots <- struct{}{}
		}

		mf.users[0].buyPost(buyerA, "lunch", "bakul", "", "need bakul lunch")
		time.Sleep(buyPostSweep + 10*time.Second)
		synctest.Wait()
		if len(sentTo(mf.users[0].conn.messages(), buyerA)) == 0 {
			t.Fatal("account 1 never messaged the buy poster")
		}
		if !n.awaitingTurn(buyerA) {
			t.Fatal("buy poster should be waiting for a free session slot")
		}
		if _, err := mf.mgrs[1].Start(ctx, 2, mf.date, "lunch", 30, 60, ""); err != nil {
			t.Fatal(err)
		}

		time.Sleep(buyPostClaimTTL + 90*time.Second)
		synctest.Wait()
		if got := sentTo(mf.users[1].conn.messages(), buyerA); len(got) != 0 {
			t.Fatalf("other account messaged a buy poster who is waiting for their turn: %+v", got)
		}
	})
}

// A seller who joins after the wave settled and only gets a slot once a
// lease expires must not reuse a phrasing another seller already posted.
func TestCoordinatorLateArrivalAvoidsUsedVariant(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "board.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 11, 21, 7, 15, 0, 0, time.UTC)
	c := newPostCoordinator(st, testLogger(), time.UTC)
	c.now = func() time.Time { return now }
	c.waveCoalesce = time.Second
	c.prices = nil
	b := coordBucket{Date: "2026-11-21", Meal: "dinner", Mess: "kadamba", Diet: "veg"}

	early := coordKey{UserID: 1, TaskID: 1}
	c.Register(ctx, coordTask{Key: early, Bucket: b, EndsAt: now.Add(2 * time.Hour), CreatedAt: now, Groups: []string{"g1"}})
	now = now.Add(2 * time.Second)
	c.settleWave(ctx, early)
	if g, _, _, _, _ := c.tryAcquireGroup(early); g != "g1" {
		t.Fatalf("early seller got %q, want g1", g)
	}
	c.NotePosted(early, "g1", now)

	late := coordKey{UserID: 2, TaskID: 2}
	c.Register(ctx, coordTask{Key: late, Bucket: b, EndsAt: now.Add(2 * time.Hour), CreatedAt: now, Groups: []string{"g1"}})
	// Force the clash a hash collision would cause.
	c.mu.Lock()
	c.byKey[late].variant = c.byKey[early].variant
	c.mu.Unlock()

	now = now.Add(defaultStaleLease + time.Minute)
	if g, _, _, _, _ := c.tryAcquireGroup(late); g != "g1" {
		t.Fatalf("late seller got %q after the lease expired, want g1", g)
	}
	if c.OfferVariant(late) == c.OfferVariant(early) {
		t.Fatalf("late seller reused variant %d", c.OfferVariant(early))
	}
}

func TestCoordinatorRestartPreservesVariantAndAccumulatesPendingFairness(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "board.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	now := time.Date(2026, 11, 21, 7, 15, 0, 0, time.UTC)
	c := newPostCoordinator(st, testLogger(), time.UTC)
	c.now = func() time.Time { return now }
	c.waveCoalesce = time.Second
	c.prices = nil

	bucket := coordBucket{Date: "2026-11-21", Meal: "lunch", Mess: "kadamba", Diet: "veg"}
	// Simulate a resumed task whose posted copy used variant 5 (different from its hash default).
	postedText := offerText(offerDetails{Mess: "kadamba", Diet: "veg", Meal: "lunch", Price: "50", ShowPrice: true, Variant: 5})
	v, ok := detectOfferVariant(postedText)
	if !ok || v != 5 {
		t.Fatalf("detectOfferVariant(%q) = (%d, %v), want (5, true)", postedText, v, ok)
	}
	kResumed := coordKey{UserID: 10, TaskID: 1}
	c.Register(ctx, coordTask{
		Key:           kResumed,
		Bucket:        bucket,
		EndsAt:        now.Add(2 * time.Hour),
		CreatedAt:     now,
		Groups:        []string{"g1"},
		AlreadyPosted: map[string]time.Time{"g1": now.Add(-time.Minute)},
		Variant:       v,
		HasVariant:    true,
	})
	if got := c.OfferVariant(kResumed); got != 5 {
		t.Fatalf("resumed OfferVariant = %d, want 5", got)
	}

	// Test multi-wave pending fairness accumulation:
	// Wave 1 has k1, k2, k3; loser stays queued into Wave 2 with k4 -> Wave 1's
	// pending credit must be visible in Wave 2 ranking and preserved on commit!
	c2 := newPostCoordinator(st, testLogger(), time.UTC)
	c2.now = func() time.Time { return now }
	c2.waveCoalesce = time.Second
	c2.prices = nil
	b2 := coordBucket{Date: "2026-11-22", Meal: "breakfast", Mess: "kadamba", Diet: "veg"}
	k1, k2, k3 := coordKey{UserID: 1, TaskID: 1}, coordKey{UserID: 2, TaskID: 2}, coordKey{UserID: 3, TaskID: 3}
	for _, k := range []coordKey{k1, k2, k3} {
		c2.Register(ctx, coordTask{Key: k, Bucket: b2, EndsAt: now.Add(2 * time.Hour), CreatedAt: now, Groups: []string{"g1"}})
	}
	now = now.Add(2 * time.Second)
	c2.settleWave(ctx, k1)

	var w1 coordKey
	for _, k := range []coordKey{k1, k2, k3} {
		if g, _, _, _, _ := c2.tryAcquireGroup(k); g == "g1" {
			w1 = k
			break
		}
	}
	c2.NotePosted(w1, "g1", now)

	// Advance past stale lease and add fresh latecomer k4 (0.0 balance).
	// The two wave-1 waiters have pending +1/3 credit and MUST beat k4 in wave 2!
	now = now.Add(defaultStaleLease + time.Minute)
	k4 := coordKey{UserID: 4, TaskID: 4}
	c2.Register(ctx, coordTask{Key: k4, Bucket: b2, EndsAt: now.Add(2 * time.Hour), CreatedAt: now, Groups: []string{"g1"}})
	now = now.Add(2 * time.Second)
	c2.settleWave(ctx, k4)

	if g, _, _, _, _ := c2.tryAcquireGroup(k4); g != "" {
		t.Fatalf("fresh latecomer k4 stole wave 2 ahead of wave-1 waiters with pending credit")
	}
	var w2 coordKey
	for _, k := range []coordKey{k1, k2, k3} {
		if k == w1 {
			continue
		}
		if g, _, _, _, _ := c2.tryAcquireGroup(k); g == "g1" {
			w2 = k
			break
		}
	}
	if w2.UserID == 0 {
		t.Fatal("neither wave-1 waiter won wave 2")
	}
	// Commit w2 via NotePosted: its persisted lead_balance must reflect BOTH
	// wave 1 (+1/3) and wave 2 (-2/3) = -1/3, not just wave 2 (-2/3)!
	c2.NotePosted(w2, "g1", now)
	bal, err := st.FairnessBalances(ctx, []int64{w2.UserID})
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(bal[w2.UserID].LeadBalance-(-1.0/3.0)) > 1e-6 {
		t.Fatalf("w2 lead_balance after wave 1 + wave 2 = %v, want -1/3", bal[w2.UserID].LeadBalance)
	}

	// Verify settleWave skips a resumed entry's frozen variant when assigning a new seller.
	kNew := coordKey{UserID: 11, TaskID: 2}
	now = now.Add(defaultStaleLease + time.Minute)
	c.Register(ctx, coordTask{Key: kNew, Bucket: bucket, EndsAt: now.Add(2 * time.Hour), CreatedAt: now, Groups: []string{"g1"}})
	now = now.Add(2 * time.Second)
	c.settleWave(ctx, kNew)
	if got := c.OfferVariant(kNew); got == 5 {
		t.Fatalf("new seller collided with resumed seller's frozen variant 5")
	}
}

func TestCoordinatorResumedTaskRepostsLiveGroupWhileNewGroupQueued(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		mf := newMultiAccountFixture(t, ctx, 2, 2)
		g1, g2 := mf.groups[0], mf.groups[1]

		// User 2 holds an active lease in g2.
		mf.users[1].cfg.Groups = []string{g2.String()}
		mf.users[1].cfg.Sell.GroupCount = 1
		if _, err := mf.mgrs[1].Start(ctx, 2, mf.date, "lunch", 30, 30, ""); err != nil {
			t.Fatal(err)
		}
		time.Sleep(defaultWaveCoalesce + 50*time.Millisecond)
		synctest.Wait()
		if p := groupPosts(mf.users[1].conn, g2); len(p) != 1 {
			t.Fatalf("user 2 did not post in g2: %+v", p)
		}

		// User 1 resumes with an already-posted copy in g1 (6m old and buried)
		// and g2 still unposted (queued behind user 2).
		postedAt := time.Now().Add(-6 * time.Minute)
		tid, err := mf.users[0].st.CreateSellTask(ctx, store.SellTask{
			Date: mf.date, Meal: "lunch", MinPaise: 3000, MaxPaise: 3000,
			UserID: 1, Mess: "bakul", Diet: "nonveg", CreatedAt: postedAt, EndsAt: time.Now().Add(2 * time.Hour),
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := mf.users[0].st.ClaimOfferPost(ctx, tid, g1.String(), "prev-g1", 0, postedAt); err != nil {
			t.Fatal(err)
		}
		if err := mf.users[0].st.SetOfferState(ctx, tid, "prev-g1", store.OfferPosted); err != nil {
			t.Fatal(err)
		}
		buryCopy(t, mf.board, g1, "prev-g1", 10)

		if err := mf.mgrs[0].Resume(ctx, true); err != nil {
			t.Fatal(err)
		}
		// Reposter should repost g1 within repostCheck without waiting 4m for g2's lease!
		time.Sleep(repostCheck + 5*time.Second)
		synctest.Wait()
		if p := groupPosts(mf.users[0].conn, g1); len(p) != 1 {
			t.Fatalf("resumed task did not repost buried g1 while g2 was queued: %+v", p)
		}
		if p := groupPosts(mf.users[0].conn, g2); len(p) != 0 {
			t.Fatalf("resumed task posted in leased g2 early: %+v", p)
		}
	})
}

func TestCoordinatorStandingShowsPostingOrder(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "board.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	now := time.Date(2026, 11, 21, 7, 15, 0, 0, time.UTC)
	c := newPostCoordinator(st, testLogger(), time.UTC)
	c.now = func() time.Time { return now }
	c.waveCoalesce = 0
	c.prices = func(context.Context, string, string) ([]store.ServingPrices, error) {
		return []store.ServingPrices{
			{Date: "2026-11-14", Meal: "breakfast", Mess: "kadamba", Diet: "veg", Prices: []int{30, 30, 30, 35, 25}},
		}, nil
	}
	bucket := coordBucket{Date: "2026-11-21", Meal: "breakfast", Mess: "kadamba", Diet: "veg"}
	reg := func(k coordKey, minP, maxP int64) {
		c.Register(ctx, coordTask{Key: k, Bucket: bucket, MinPaise: minP, MaxPaise: maxP, ShowPrice: true,
			EndsAt: now.Add(2 * time.Hour), CreatedAt: now, Groups: []string{"g1"}})
	}
	kFirst, kSecond, kHigh, kBusy := coordKey{UserID: 1, TaskID: 1}, coordKey{UserID: 2, TaskID: 1}, coordKey{UserID: 3, TaskID: 1}, coordKey{UserID: 4, TaskID: 1}
	reg(kFirst, 3000, 3000)
	reg(kSecond, 3000, 3000)
	reg(kHigh, 7000, 7000)
	reg(kBusy, 3000, 3000)
	c.MarkHot(kBusy)

	// Whoever ranks first takes g1; the other competitive seller is next.
	first, second := kFirst, kSecond
	if g, _, _, _, _ := c.tryAcquireGroup(first); g == "" {
		first, second = second, first
		if g, _, _, _, _ := c.tryAcquireGroup(first); g != "g1" {
			t.Fatal("neither competitive seller got g1")
		}
	}

	want := map[coordKey]struct {
		rank  int
		state string
	}{first: {1, "posting"}, second: {2, "next"}, kHigh: {3, "waiting"}, kBusy: {0, "busy"}}
	for k, w := range want {
		s, ok := c.Standing(k)
		if !ok || s.Rank != w.rank || s.State != w.state || s.Total != 3 {
			t.Fatalf("Standing(%v) = %+v, %v; want rank %d state %q of 3", k, s, ok, w.rank, w.state)
		}
		if s.Bucket != "2026-11-21|breakfast|kadamba|veg|" {
			t.Fatalf("Standing(%v).Bucket = %q", k, s.Bucket)
		}
	}
	if s, _ := c.Standing(kHigh); !s.LongShot {
		t.Fatalf("high ask not marked long shot: %+v", s)
	}
	if s, _ := c.Standing(second); s.NextAt.IsZero() {
		t.Fatalf("next seller has no slot time: %+v", s)
	}
	if _, ok := c.Standing(coordKey{UserID: 9, TaskID: 9}); ok {
		t.Fatal("unregistered task has a standing")
	}
}
