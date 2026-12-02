package main

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"sync"
	"time"

	"messwa/internal/market"
	"messwa/internal/store"
)

const (
	defaultWaveCoalesce    = 1500 * time.Millisecond
	defaultStaleLease      = 4 * time.Minute
	minStaleLease          = 90 * time.Second
	minDeadlineLease       = 45 * time.Second
	deadlineCompressWindow = 30 * time.Minute
	inFlightLeaseTimeout   = 90 * time.Second
	buyPostClaimTTL        = 4 * time.Minute
	medianCacheTTL         = 5 * time.Minute
)

// coordBucket groups accounts competing to sell the same meal serving (or the
// same separately sold extra).
type coordBucket struct {
	Date  string
	Meal  string // base meal name (e.g. "breakfast")
	Mess  string
	Diet  string
	Extra string // lowercase extra name when selling an extra separately
}

// coordKey uniquely identifies one active sell task across all accounts.
// Each account has its own private SQLite database, so task IDs are only
// unique within one userID.
type coordKey struct {
	UserID int64
	TaskID int64
}

// coordTask describes a sell task entering the cross-account coordinator.
type coordTask struct {
	Key       coordKey
	Bucket    coordBucket
	MinPaise  int64
	MaxPaise  int64
	ShowPrice bool
	EndsAt    time.Time
	CreatedAt time.Time
	Groups    []string
	// AlreadyPosted are groups that already have a live copy from this task
	// (e.g. after a restart or pool handover), with their latest post times.
	AlreadyPosted map[string]time.Time
	// AlreadyFailed are groups whose copy already failed or was claimed without
	// a pending send, so this task will not try to post there again automatically.
	AlreadyFailed map[string]bool
	// Hot starts the entry hot when resuming a task whose buyer is already paying.
	Hot bool
	// Variant and HasVariant restore the exact phrasing variant of an already-
	// posted copy on restart or pool handover so syncCopies never edits live posts.
	Variant    int
	HasVariant bool
}

// CoordQueueStatus describes a queued task's live position while waiting for
// its first group slot.
type CoordQueueStatus struct {
	Position int       // 1-based position among active sellers in the bucket
	Total    int       // total active sellers in the bucket
	WaitPos  int       // 1-based position among waiting (unposted) sellers
	NextAt   time.Time // latest time the next slot opens if no earlier sale happens
}

type coordLease struct {
	Holder    coordKey
	PostedAt  time.Time
	ExpiresAt time.Time
	InFlight  bool
}

type pendingFairness struct {
	waveKey string
	userID  int64
	dLead   float64
	dRank   float64
}

type coordEntry struct {
	key           coordKey
	bucket        coordBucket
	minPaise      int64
	maxPaise      int64
	showPrice     bool
	endsAt        time.Time
	createdAt     time.Time
	groups        []string
	posted        map[string]time.Time // group JID -> latest posted time
	inFlight      map[string]bool      // group JID currently being sent
	failed        map[string]bool      // group JID permanently failed for this task
	hot           bool                 // buyer agreed/paying; stops holding group leases
	tier          int                  // 0 = competitive price band, 1 = long-shot ask
	leadBalance   float64
	rankBalance   float64
	tieBreak      uint64
	variant       int
	variantFrozen bool
	waveAwardSeq  int
	waveAwardPos  int
	pending       []pendingFairness
	notify        chan struct{}
	buyNotify     chan struct{}
}

func (e *coordEntry) effectiveBalances() (lead, rank float64) {
	lead, rank = e.leadBalance, e.rankBalance
	for _, p := range e.pending {
		lead = clampFairness(lead+p.dLead, 2.0)
		rank = clampFairness(rank+p.dRank, 4.0)
	}
	return lead, rank
}

func (e *coordEntry) addPending(p pendingFairness) {
	for i := range e.pending {
		if e.pending[i].waveKey == p.waveKey {
			e.pending[i] = p
			return
		}
	}
	e.pending = append(e.pending, p)
}

func (e *coordEntry) hasPendingGroup() bool {
	for _, g := range e.groups {
		if _, posted := e.posted[g]; posted || e.failed[g] {
			continue
		}
		return true
	}
	return false
}

// exhausted reports whether e has never posted, is not sending, and has no
// remaining unfailed group it could ever post to.
func (e *coordEntry) exhausted() bool {
	return len(e.posted) == 0 && len(e.inFlight) == 0 && !e.hasPendingGroup()
}

type medianCache struct {
	val       float64
	have      bool
	fetchedAt time.Time
}

type bucketState struct {
	entries      map[coordKey]*coordEntry
	leases       map[string]coordLease // group JID -> current lease
	waveOpenedAt time.Time
	waveDeadline time.Time
	waveSettled  bool
	waveSeq      int
	median       medianCache
}

// postCoordinator coordinates group posts, reposts and fairness across all
// user accounts running inside one messwa process. Every sale remains 100%
// peer-to-peer (each user's own WhatsApp and UPI); the coordinator only
// choreographs posting order, group spread, copy phrasing, and leases.
type postCoordinator struct {
	st           *store.Store
	log          *slog.Logger
	loc          *time.Location
	now          func() time.Time
	prices       func(ctx context.Context, from, to string) ([]store.ServingPrices, error)
	waveCoalesce time.Duration
	baseLease    time.Duration

	mu       sync.Mutex
	buckets  map[coordBucket]*bucketState
	byKey    map[coordKey]*coordEntry
	onChange []func()
}

func newPostCoordinator(st *store.Store, log *slog.Logger, loc *time.Location) *postCoordinator {
	if loc == nil {
		loc = time.UTC
	}
	if log == nil {
		log = slog.Default()
	}
	var prices func(context.Context, string, string) ([]store.ServingPrices, error)
	if st != nil {
		prices = st.Prices
	}
	return &postCoordinator{
		st:           st,
		log:          log.With("component", "coordinator"),
		loc:          loc,
		now:          time.Now,
		prices:       prices,
		waveCoalesce: defaultWaveCoalesce,
		baseLease:    defaultStaleLease,
		buckets:      map[coordBucket]*bucketState{},
		byKey:        map[coordKey]*coordEntry{},
	}
}

// OnChange registers a callback invoked (outside internal locks) whenever
// queue membership or posting slots change, so dashboards update live.
func (c *postCoordinator) OnChange(fn func()) {
	if c == nil || fn == nil {
		return
	}
	c.mu.Lock()
	c.onChange = append(c.onChange, fn)
	c.mu.Unlock()
}

func (c *postCoordinator) fireChange() {
	c.mu.Lock()
	cbs := append([]func(){}, c.onChange...)
	c.mu.Unlock()
	for _, fn := range cbs {
		fn()
	}
}

func dailyTieBreak(b coordBucket, userID int64) uint64 {
	h := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%s|%s|%s|%d", b.Date, b.Meal, b.Mess, b.Diet, b.Extra, userID)))
	return binary.BigEndian.Uint64(h[:8])
}

func computePriceTier(minPaise, maxPaise int64, showPrice bool, median float64, haveMedian bool) int {
	if !haveMedian || median <= 0 {
		return 0
	}
	buf := math.Max(10.0, median*0.25)
	minR := float64(minPaise) / 100.0
	maxR := float64(maxPaise) / 100.0
	if minR > median+buf {
		return 1
	}
	if showPrice && maxR > median+buf+10.0 {
		return 1
	}
	return 0
}

func (c *postCoordinator) fetchMedian(ctx context.Context, b coordBucket) (float64, bool) {
	if c.prices == nil || b.Mess == "" || b.Extra != "" {
		return 0, false
	}
	now := c.now().In(c.loc)
	today := now.Format("2006-01-02")
	ps, err := c.prices(ctx, now.Add(-market.Window-7*24*time.Hour).Format("2006-01-02"), today)
	if err != nil {
		c.log.Warn("coordinator could not read market prices", "bucket", b, "err", err)
		return 0, false
	}
	ps = market.Regular(ps)
	return market.MedianAsk(ps, pastWeekday(b.Date, today, c.loc), b.Meal, b.Mess, b.Diet)
}

func (c *postCoordinator) bucketLocked(b coordBucket) *bucketState {
	bs := c.buckets[b]
	if bs == nil {
		bs = &bucketState{
			entries: map[coordKey]*coordEntry{},
			leases:  map[string]coordLease{},
		}
		c.buckets[b] = bs
	}
	return bs
}

// Register adds a selling task to the coordinator. Calling Register again for
// an already-registered key updates its metadata cleanly.
func (c *postCoordinator) Register(ctx context.Context, t coordTask) {
	if c == nil || t.Bucket.Mess == "" || len(t.Groups) == 0 {
		return
	}
	now := c.now()

	c.mu.Lock()
	bs := c.buckets[t.Bucket]
	needMedian := bs == nil || now.Sub(bs.median.fetchedAt) > medianCacheTTL
	var medVal float64
	var medHave bool
	if bs != nil {
		medVal, medHave = bs.median.val, bs.median.have
	}
	c.mu.Unlock()

	if needMedian {
		medVal, medHave = c.fetchMedian(ctx, t.Bucket)
	}

	var bal store.SellerFairness
	if c.st != nil {
		if m, err := c.st.FairnessBalances(ctx, []int64{t.Key.UserID}); err == nil {
			bal = m[t.Key.UserID]
		}
	}

	c.mu.Lock()
	bs = c.bucketLocked(t.Bucket)
	if needMedian {
		bs.median = medianCache{val: medVal, have: medHave, fetchedAt: now}
	}

	e := c.byKey[t.Key]
	if e == nil {
		e = &coordEntry{
			key:       t.Key,
			bucket:    t.Bucket,
			posted:    map[string]time.Time{},
			inFlight:  map[string]bool{},
			failed:    map[string]bool{},
			tieBreak:  dailyTieBreak(t.Bucket, t.Key.UserID),
			variant:   int(dailyTieBreak(t.Bucket, t.Key.UserID) % offerVariantCount),
			notify:    make(chan struct{}, 1),
			buyNotify: make(chan struct{}, 1),
		}
		bs.entries[t.Key] = e
		c.byKey[t.Key] = e
	}
	if t.HasVariant {
		e.variant = t.Variant
		e.variantFrozen = true
	}
	e.minPaise = t.MinPaise
	e.maxPaise = t.MaxPaise
	e.showPrice = t.ShowPrice
	e.endsAt = t.EndsAt
	e.createdAt = t.CreatedAt
	e.groups = append([]string(nil), t.Groups...)
	e.hot = e.hot || t.Hot
	e.tier = computePriceTier(e.minPaise, e.maxPaise, e.showPrice, bs.median.val, bs.median.have)
	e.leadBalance = bal.LeadBalance
	e.rankBalance = bal.RankBalance

	for g, failed := range t.AlreadyFailed {
		if failed {
			e.failed[g] = true
		}
	}
	for g, at := range t.AlreadyPosted {
		delete(e.failed, g)
		e.posted[g] = at
		e.variantFrozen = true
		if !e.hot && !at.IsZero() {
			exp := at.Add(c.baseLease)
			if exp.After(now) {
				if cur, ok := bs.leases[g]; !ok || !cur.ExpiresAt.After(now) {
					bs.leases[g] = coordLease{Holder: t.Key, PostedAt: at, ExpiresAt: exp}
				}
			}
		}
	}

	// Open a short coalescing window when a fresh unposted seller with at least
	// one pending group arrives and a group has no active unexpired lease,
	// unless an already-settled wave still has an unfulfilled winner award.
	if !e.hot && len(e.posted) == 0 && e.hasPendingGroup() && c.waveCoalesce > 0 &&
		c.hasFreeGroupLocked(bs, e.groups, e.failed, now) && !c.hasUnfulfilledAwardLocked(bs) {
		if bs.waveDeadline.IsZero() || (!now.Before(bs.waveDeadline) && bs.waveSettled) {
			bs.waveOpenedAt = now
			bs.waveDeadline = now.Add(c.waveCoalesce)
			bs.waveSettled = false
			bs.waveSeq++
		}
	}

	c.wakeAllLocked(bs)
	c.mu.Unlock()
	c.fireChange()
}

func (c *postCoordinator) hasFreeGroupLocked(bs *bucketState, groups []string, failed map[string]bool, now time.Time) bool {
	for _, g := range groups {
		if failed[g] {
			continue
		}
		l, ok := bs.leases[g]
		if !ok || !l.ExpiresAt.After(now) {
			return true
		}
	}
	return false
}

func (c *postCoordinator) hasUnfulfilledAwardLocked(bs *bucketState) bool {
	for _, e := range bs.entries {
		if !e.hot && len(e.posted) == 0 && e.hasPendingGroup() && e.waveAwardSeq == bs.waveSeq && e.waveAwardPos > 0 {
			return true
		}
	}
	return false
}

func (c *postCoordinator) wakeAllLocked(bs *bucketState) {
	for _, e := range bs.entries {
		select {
		case e.notify <- struct{}{}:
		default:
		}
		select {
		case e.buyNotify <- struct{}{}:
		default:
		}
	}
}

// avoidUsedVariantLocked moves e off a phrasing another seller in its bucket
// already posted or locked in, as for a late arrival that never got a wave
// assignment. It keeps e's variant when all are taken. c.mu must be held.
func (c *postCoordinator) avoidUsedVariantLocked(bs *bucketState, e *coordEntry) {
	used := map[int]bool{}
	for _, x := range bs.entries {
		if x != e && (x.variantFrozen || len(x.posted) > 0 || len(x.inFlight) > 0) {
			used[x.variant] = true
		}
	}
	for tries := 0; tries < offerVariantCount; tries++ {
		cand := (e.variant + tries) % offerVariantCount
		if !used[cand] {
			e.variant = cand
			return
		}
	}
}

// OfferVariant returns the phrasing variant index assigned to key so multiple
// accounts in the same wave use distinct natural phrasings.
func (c *postCoordinator) OfferVariant(key coordKey) int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := c.byKey[key]; e != nil {
		return e.variant
	}
	return 0
}

// UpdatePrices updates a registered task's price range and re-evaluates its
// competitive price tier.
func (c *postCoordinator) UpdatePrices(key coordKey, minPaise, maxPaise int64) {
	if c == nil {
		return
	}
	c.mu.Lock()
	e := c.byKey[key]
	if e == nil {
		c.mu.Unlock()
		return
	}
	bs := c.buckets[e.bucket]
	e.minPaise = minPaise
	e.maxPaise = maxPaise
	if bs != nil {
		e.tier = computePriceTier(minPaise, maxPaise, e.showPrice, bs.median.val, bs.median.have)
		c.wakeAllLocked(bs)
	}
	c.mu.Unlock()
	c.fireChange()
}

// MarkHot marks a task as actively closing with a buyer (agreed / payment
// turn). Its active non-in-flight group leases are released immediately so the
// next queued seller can post without waiting for stale-lease expiry.
func (c *postCoordinator) MarkHot(key coordKey) {
	if c == nil {
		return
	}
	c.mu.Lock()
	e := c.byKey[key]
	if e == nil {
		c.mu.Unlock()
		return
	}
	changed := !e.hot
	e.hot = true
	bs := c.buckets[e.bucket]
	if bs != nil {
		for g, l := range bs.leases {
			if l.Holder == key && !l.InFlight {
				delete(bs.leases, g)
				changed = true
			}
		}
		if changed {
			c.wakeAllLocked(bs)
		}
	}
	c.mu.Unlock()
	if changed {
		c.fireChange()
	}
}

// ClearHot reverses MarkHot when a buyer's payment turn lapses unsold, letting
// the task resume posting to any remaining unposted groups.
func (c *postCoordinator) ClearHot(key coordKey) {
	if c == nil {
		return
	}
	c.mu.Lock()
	e := c.byKey[key]
	if e == nil || !e.hot {
		c.mu.Unlock()
		return
	}
	e.hot = false
	if bs := c.buckets[e.bucket]; bs != nil {
		c.wakeAllLocked(bs)
	}
	c.mu.Unlock()
	c.fireChange()
}

// TransferLease moves any active group leases held by oldKey to newKey when a
// pool leader finishes one meal and hands its live posts to a pool mate.
func (c *postCoordinator) TransferLease(oldKey, newKey coordKey) {
	if c == nil || oldKey == newKey {
		return
	}
	c.mu.Lock()
	e := c.byKey[oldKey]
	if e == nil {
		c.mu.Unlock()
		return
	}
	bs := c.buckets[e.bucket]
	if bs != nil {
		for g, l := range bs.leases {
			if l.Holder == oldKey {
				l.Holder = newKey
				bs.leases[g] = l
			}
		}
	}
	c.mu.Unlock()
}

// Unregister removes a finished task, releases all of its leases, and wakes
// queued sellers immediately. When natural is true (sold, expired, handed_off),
// any pending waiter fairness credit earned by staying in the queue is
// committed; cancelled tasks drop uncommitted positive credit so join-and-cancel
// cannot farm lead_balance.
func (c *postCoordinator) Unregister(key coordKey, natural bool) {
	if c == nil {
		return
	}
	c.mu.Lock()
	e := c.byKey[key]
	if e == nil {
		c.mu.Unlock()
		return
	}
	var commits []pendingFairness
	if natural && len(e.pending) > 0 {
		commits = append(commits, e.pending...)
		e.pending = nil
	}
	now := c.now()
	delete(c.byKey, key)
	bs := c.buckets[e.bucket]
	if bs != nil {
		delete(bs.entries, key)
		for g, l := range bs.leases {
			if l.Holder == key {
				delete(bs.leases, g)
			}
		}
		c.wakeAllLocked(bs)
		if len(bs.entries) == 0 && len(bs.leases) == 0 {
			delete(c.buckets, e.bucket)
		}
	}
	c.mu.Unlock()

	for i := range commits {
		c.commitPending(context.Background(), &commits[i], now)
	}
	c.fireChange()
}

func (c *postCoordinator) commitPending(ctx context.Context, p *pendingFairness, now time.Time) {
	if c.st == nil || p == nil {
		return
	}
	if _, err := c.st.CommitFairnessDelta(ctx, p.waveKey, p.userID, p.dLead, p.dRank, now); err != nil {
		c.log.Warn("could not commit fairness delta", "wave", p.waveKey, "user", p.userID, "err", err)
	}
}

// NotePosted confirms that key finished posting to groupJID at at, starting
// its dynamic stale lease (unless another account has already acquired an
// active lease on groupJID) and committing any pending fairness delta.
func (c *postCoordinator) NotePosted(key coordKey, groupJID string, at time.Time) {
	if c == nil || groupJID == "" {
		return
	}
	c.mu.Lock()
	e := c.byKey[key]
	if e == nil {
		c.mu.Unlock()
		return
	}
	now := c.now()
	if at.IsZero() {
		at = now
	}
	delete(e.inFlight, groupJID)
	delete(e.failed, groupJID)
	e.posted[groupJID] = at
	e.variantFrozen = true
	e.waveAwardSeq = 0
	e.waveAwardPos = 0

	var commits []pendingFairness
	if len(e.pending) > 0 {
		commits = append(commits, e.pending...)
		e.pending = nil
		for _, p := range commits {
			e.leadBalance = clampFairness(e.leadBalance+p.dLead, 2.0)
			e.rankBalance = clampFairness(e.rankBalance+p.dRank, 4.0)
		}
	}

	bs := c.buckets[e.bucket]
	if bs != nil {
		if e.hot {
			if l, ok := bs.leases[groupJID]; ok && l.Holder == key {
				delete(bs.leases, groupJID)
			}
		} else {
			cur, exists := bs.leases[groupJID]
			if !exists || cur.Holder == key || !cur.ExpiresAt.After(now) {
				waiting := c.countUnpostedWaitersLocked(bs, groupJID)
				dur := c.leaseDurationLocked(waiting, e.endsAt, now)
				bs.leases[groupJID] = coordLease{Holder: key, PostedAt: at, ExpiresAt: now.Add(dur)}
			}
		}
		c.wakeAllLocked(bs)
	}
	c.mu.Unlock()

	for i := range commits {
		c.commitPending(context.Background(), &commits[i], now)
	}
	c.fireChange()
}

func clampFairness(v, limit float64) float64 {
	return math.Max(-limit, math.Min(limit, v))
}

// NotePostFailed marks groupJID failed for key and releases its lease so the
// next queued seller takes the slot immediately.
func (c *postCoordinator) NotePostFailed(key coordKey, groupJID string) {
	if c == nil || groupJID == "" {
		return
	}
	c.mu.Lock()
	e := c.byKey[key]
	if e == nil {
		c.mu.Unlock()
		return
	}
	delete(e.inFlight, groupJID)
	e.failed[groupJID] = true
	if !e.hasPendingGroup() {
		e.waveAwardSeq = 0
		e.waveAwardPos = 0
	}
	if bs := c.buckets[e.bucket]; bs != nil {
		if l, ok := bs.leases[groupJID]; ok && l.Holder == key {
			delete(bs.leases, groupJID)
		}
		c.wakeAllLocked(bs)
	}
	c.mu.Unlock()
	c.fireChange()
}

// ReleaseInFlight drops an in-flight lease without marking groupJID failed
// (e.g. when a send is cancelled before reaching WhatsApp).
func (c *postCoordinator) ReleaseInFlight(key coordKey, groupJID string) {
	if c == nil || groupJID == "" {
		return
	}
	c.mu.Lock()
	e := c.byKey[key]
	if e == nil {
		c.mu.Unlock()
		return
	}
	delete(e.inFlight, groupJID)
	if bs := c.buckets[e.bucket]; bs != nil {
		if l, ok := bs.leases[groupJID]; ok && l.Holder == key && l.InFlight {
			delete(bs.leases, groupJID)
		}
		c.wakeAllLocked(bs)
	}
	c.mu.Unlock()
	c.fireChange()
}

// CanRepost reports whether key may repost in groupJID right now. It defers
// when another active account is waiting for its first post in groupJID or
// holds an unexpired lease there. When it returns true, it claims an in-flight
// lease for key until NotePosted, NotePostFailed, or ReleaseInFlight runs.
func (c *postCoordinator) CanRepost(key coordKey, groupJID string) bool {
	if c == nil || groupJID == "" {
		return true
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	e := c.byKey[key]
	if e == nil {
		// Unregistered (e.g. a resumed task whose initial group lookup failed):
		// still avoid colliding with any active lease or waiter in groupJID,
		// but do not permanently disable reposting.
		for _, bs := range c.buckets {
			if l, ok := bs.leases[groupJID]; ok && l.Holder != key && l.ExpiresAt.After(now) {
				return false
			}
			if c.countUnpostedWaitersLocked(bs, groupJID) > 0 {
				return false
			}
		}
		return true
	}
	if e.hot {
		return false
	}
	bs := c.buckets[e.bucket]
	if bs == nil {
		return true
	}
	if l, ok := bs.leases[groupJID]; ok && l.Holder != key && l.ExpiresAt.After(now) {
		return false
	}
	if c.countUnpostedWaitersLocked(bs, groupJID) > 0 {
		return false
	}
	bs.leases[groupJID] = coordLease{Holder: key, PostedAt: now, ExpiresAt: now.Add(inFlightLeaseTimeout), InFlight: true}
	return true
}

// WaitBuyPostTurn waits for any active wave-coalescing window to settle and
// then applies a small rank-proportional delay so the highest-priority fair
// seller claims open buy posts first.
func (c *postCoordinator) WaitBuyPostTurn(ctx context.Context, key coordKey) bool {
	if c == nil {
		return true
	}
	for {
		c.mu.Lock()
		e := c.byKey[key]
		if e == nil {
			c.mu.Unlock()
			return ctx.Err() == nil
		}
		bs := c.buckets[e.bucket]
		if bs == nil {
			c.mu.Unlock()
			return ctx.Err() == nil
		}
		now := c.now()
		if !bs.waveDeadline.IsZero() && !bs.waveSettled {
			if now.Before(bs.waveDeadline) {
				wait := bs.waveDeadline.Sub(now)
				notify := e.buyNotify
				c.mu.Unlock()
				timer := time.NewTimer(wait)
				select {
				case <-ctx.Done():
					timer.Stop()
					return false
				case <-notify:
					timer.Stop()
				case <-timer.C:
				}
				continue
			}
			c.mu.Unlock()
			c.settleWave(ctx, key)
			continue
		}
		ranked := c.rankedEntriesLocked(bs)
		delay := time.Duration(0)
		for i, r := range ranked {
			if r.key == key {
				delay = time.Duration(i) * 2 * time.Second
				if delay > 20*time.Second {
					delay = 20 * time.Second
				}
				break
			}
		}
		c.mu.Unlock()
		if delay <= 0 {
			return ctx.Err() == nil
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return false
		case <-timer.C:
			return true
		}
	}
}

// QueueStatus returns key's live queue position while it has not posted in any
// group yet and is waiting behind at least one other active seller in its bucket.
func (c *postCoordinator) QueueStatus(key coordKey) (CoordQueueStatus, bool) {
	if c == nil {
		return CoordQueueStatus{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.byKey[key]
	if e == nil || e.hot || len(e.posted) > 0 || len(e.inFlight) > 0 || !e.hasPendingGroup() {
		return CoordQueueStatus{}, false
	}
	bs := c.buckets[e.bucket]
	if bs == nil {
		return CoordQueueStatus{}, false
	}
	now := c.now()
	ranked := c.rankedEntriesLocked(bs)
	if len(ranked) < 2 {
		return CoordQueueStatus{}, false
	}
	live := 0
	waiters := 0
	waitPos := 0
	for _, x := range ranked {
		if len(x.posted) > 0 || len(x.inFlight) > 0 {
			live++
			continue
		}
		waiters++
		if x.key == key {
			waitPos = waiters
		}
	}
	if waitPos == 0 {
		return CoordQueueStatus{}, false
	}
	pos := live + waitPos
	var earliest time.Time
	for _, g := range e.groups {
		if e.failed[g] {
			continue
		}
		if l, ok := bs.leases[g]; ok && l.ExpiresAt.After(now) {
			if earliest.IsZero() || l.ExpiresAt.Before(earliest) {
				earliest = l.ExpiresAt
			}
		}
	}
	if earliest.IsZero() && !bs.waveDeadline.IsZero() && bs.waveDeadline.After(now) {
		earliest = bs.waveDeadline
	}
	return CoordQueueStatus{Position: pos, Total: len(ranked), WaitPos: waitPos, NextAt: earliest}, true
}

// CoordStanding is one task's place in its bucket's posting order, for the
// admin view of who posts next.
type CoordStanding struct {
	Bucket string // the same for every seller competing for one meal serving
	Rank   int    // 1-based place in posting order; 0 when busy or done
	Total  int    // sellers in the posting order
	// State is "posting" (sending now), "live" (has a post up), "next" (the
	// first seller still waiting), "waiting", "busy" (with a paying buyer,
	// out of the order) or "done" (every group failed).
	State    string
	LongShot bool // ask well above the usual price, so it goes after the rest
	WavePos  int  // place won in the current posting wave, 0 if none
	// Lead and Order are fairness balances carried across days. Positive
	// means the seller lost out before and moves up.
	Lead   float64
	Order  float64
	Groups int // groups this task posts to
	Posted int // groups with a live post
	NextAt time.Time
}

// Standing reports key's place in its bucket's posting order.
func (c *postCoordinator) Standing(key coordKey) (CoordStanding, bool) {
	if c == nil {
		return CoordStanding{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.byKey[key]
	if e == nil {
		return CoordStanding{}, false
	}
	bs := c.buckets[e.bucket]
	if bs == nil {
		return CoordStanding{}, false
	}
	b := e.bucket
	st := CoordStanding{Bucket: b.Date + "|" + b.Meal + "|" + b.Mess + "|" + b.Diet + "|" + b.Extra,
		LongShot: e.tier > 0, Groups: len(e.groups), Posted: len(e.posted)}
	st.Lead, st.Order = e.effectiveBalances()
	ranked := c.rankedEntriesLocked(bs)
	st.Total = len(ranked)
	waiting := 0
	for i, x := range ranked {
		queued := len(x.posted) == 0 && len(x.inFlight) == 0
		if queued {
			waiting++
		}
		if x.key != key {
			continue
		}
		st.Rank = i + 1
		switch {
		case len(x.inFlight) > 0:
			st.State = "posting"
		case len(x.posted) > 0:
			st.State = "live"
		case waiting == 1:
			st.State = "next"
		default:
			st.State = "waiting"
		}
		if queued && x.waveAwardSeq == bs.waveSeq && x.waveAwardPos > 0 {
			st.WavePos = x.waveAwardPos
		}
	}
	if st.Rank == 0 {
		st.State = "done"
		if e.hot {
			st.State = "busy"
		}
		return st, true
	}
	if st.State == "next" || st.State == "waiting" {
		now := c.now()
		for _, g := range e.groups {
			if e.failed[g] {
				continue
			}
			if l, ok := bs.leases[g]; ok && l.ExpiresAt.After(now) && (st.NextAt.IsZero() || l.ExpiresAt.Before(st.NextAt)) {
				st.NextAt = l.ExpiresAt
			}
		}
		if st.NextAt.IsZero() && !bs.waveDeadline.IsZero() && bs.waveDeadline.After(now) {
			st.NextAt = bs.waveDeadline
		}
	}
	return st, true
}

// WaitNextGroup blocks until key is granted an unposted, non-failed group to
// post in. It returns ("", false) when all of key's groups have been attempted
// or ctx is cancelled.
func (c *postCoordinator) WaitNextGroup(ctx context.Context, key coordKey) (string, bool) {
	if c == nil {
		return "", false
	}
	for {
		if ctx.Err() != nil {
			return "", false
		}
		group, waitUntil, done, needSettle, notify := c.tryAcquireGroup(key)
		if done {
			return "", false
		}
		if needSettle {
			c.settleWave(ctx, key)
			continue
		}
		if group != "" {
			c.fireChange()
			return group, true
		}

		var timer *time.Timer
		var timerCh <-chan time.Time
		if !waitUntil.IsZero() {
			d := waitUntil.Sub(c.now())
			if d <= 0 {
				continue
			}
			timer = time.NewTimer(d)
			timerCh = timer.C
		}
		select {
		case <-ctx.Done():
			if timer != nil {
				timer.Stop()
			}
			return "", false
		case <-notify:
			if timer != nil {
				timer.Stop()
			}
		case <-timerCh:
		}
	}
}

// settleWave refreshes fairness balances for all unposted contenders in key's
// bucket, ranks them fairly, assigns distinct phrasing variants to unfrozen
// entries, and computes exact per-user fairness deltas for tier-0 contenders
// that actually overlap on groups. Deltas are persisted when each user posts
// (or finishes naturally), preventing join-and-cancel farming.
func (c *postCoordinator) settleWave(ctx context.Context, key coordKey) {
	c.mu.Lock()
	e := c.byKey[key]
	if e == nil {
		c.mu.Unlock()
		return
	}
	bs := c.buckets[e.bucket]
	if bs == nil || bs.waveSettled {
		c.mu.Unlock()
		return
	}
	waveSeq := bs.waveSeq
	bucket := e.bucket
	var userIDs []int64
	for _, x := range bs.entries {
		if !x.hot && len(x.posted) == 0 && len(x.inFlight) == 0 && x.hasPendingGroup() {
			userIDs = append(userIDs, x.key.UserID)
		}
	}
	c.mu.Unlock()

	var freshBal map[int64]store.SellerFairness
	if c.st != nil && len(userIDs) > 0 {
		if m, err := c.st.FairnessBalances(ctx, userIDs); err == nil {
			freshBal = m
		}
	}

	c.mu.Lock()
	bs = c.buckets[bucket]
	if bs == nil || bs.waveSettled || bs.waveSeq != waveSeq {
		c.mu.Unlock()
		return
	}
	now := c.now()
	for _, x := range bs.entries {
		if b, ok := freshBal[x.key.UserID]; ok {
			x.leadBalance = b.LeadBalance
			x.rankBalance = b.RankBalance
		}
	}

	ranked := c.rankedEntriesLocked(bs)

	// Assign distinct phrasing variants only to entries that have not posted yet,
	// skipping variants already frozen on live/resumed peers so new accounts do
	// not repeat a resumed seller's wording.
	usedVariants := map[int]bool{}
	for _, x := range bs.entries {
		if x.variantFrozen || len(x.posted) > 0 || len(x.inFlight) > 0 {
			usedVariants[x.variant] = true
		}
	}
	baseOffset := int(dailyTieBreak(bucket, 0) % offerVariantCount)
	varIdx := 0
	for _, x := range ranked {
		if !x.variantFrozen && len(x.posted) == 0 && len(x.inFlight) == 0 {
			picked := (baseOffset + varIdx) % offerVariantCount
			for tries := 0; tries < offerVariantCount; tries++ {
				cand := (baseOffset + varIdx + tries) % offerVariantCount
				if !usedVariants[cand] {
					picked = cand
					break
				}
			}
			x.variant = picked
			usedVariants[picked] = true
			varIdx++
		}
	}

	// Simulate exact greedy group assignment over tier-0 unposted contenders so
	// fairness only charges actual winners and credits overlapping waiters.
	var tier0 []*coordEntry
	seenUser := map[int64]bool{}
	for _, x := range ranked {
		if x.tier != 0 || len(x.posted) > 0 || len(x.inFlight) > 0 || !x.hasPendingGroup() {
			continue
		}
		if seenUser[x.key.UserID] {
			continue
		}
		seenUser[x.key.UserID] = true
		tier0 = append(tier0, x)
	}

	reserved := map[string]bool{}
	var winners []*coordEntry
	var losers []*coordEntry
	for _, x := range tier0 {
		gotGroup := ""
		for _, g := range x.groups {
			if x.failed[g] || reserved[g] {
				continue
			}
			if l, ok := bs.leases[g]; !ok || !l.ExpiresAt.After(now) {
				gotGroup = g
				break
			}
		}
		if gotGroup != "" {
			reserved[gotGroup] = true
			winners = append(winners, x)
		} else {
			losers = append(losers, x)
		}
	}

	// Only waiters whose groups overlap a winner's claimed group competed in
	// this wave.
	var overlappingWaiters []*coordEntry
	for _, x := range losers {
		overlaps := false
		for _, g := range x.groups {
			if !x.failed[g] && reserved[g] {
				overlaps = true
				break
			}
		}
		if overlaps {
			overlappingWaiters = append(overlappingWaiters, x)
		}
	}

	// Clear old pins and pin the actual winners of this wave so their slots
	// stay intact until they post or fail.
	for _, x := range bs.entries {
		x.waveAwardSeq = 0
		x.waveAwardPos = 0
	}
	for i, w := range winners {
		w.waveAwardSeq = waveSeq
		w.waveAwardPos = i + 1
	}

	participating := make([]*coordEntry, 0, len(winners)+len(overlappingWaiters))
	participating = append(participating, winners...)
	participating = append(participating, overlappingWaiters...)
	k := len(participating)
	leads := len(winners)
	if k >= 2 && leads >= 1 {
		opened := bs.waveOpenedAt
		if opened.IsZero() {
			opened = now
		}
		waveKey := fmt.Sprintf("%s|%s|%s|%s|%s|%d",
			bucket.Date, bucket.Meal, bucket.Mess, bucket.Diet, bucket.Extra, opened.Unix())
		leadCredit := 0.0
		if leads < k {
			leadCredit = float64(leads) / float64(k)
		}
		for i, x := range participating {
			dLead := leadCredit
			if leads < k && i < leads {
				dLead -= 1.0
			}
			dRank := store.NormalizedRankDelta(i, k)
			x.addPending(pendingFairness{
				waveKey: waveKey,
				userID:  x.key.UserID,
				dLead:   dLead,
				dRank:   dRank,
			})
		}
	}

	bs.waveSettled = true
	c.wakeAllLocked(bs)
	c.mu.Unlock()
}

func (c *postCoordinator) tryAcquireGroup(key coordKey) (group string, waitUntil time.Time, done bool, needSettle bool, notify <-chan struct{}) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.byKey[key]
	if e == nil {
		return "", time.Time{}, true, false, nil
	}
	bs := c.buckets[e.bucket]
	if bs == nil {
		return "", time.Time{}, true, false, nil
	}
	notify = e.notify
	now := c.now()

	remaining := make([]string, 0, len(e.groups))
	for _, g := range e.groups {
		if _, posted := e.posted[g]; posted || e.failed[g] || e.inFlight[g] {
			continue
		}
		remaining = append(remaining, g)
	}
	if len(remaining) == 0 {
		return "", time.Time{}, true, false, notify
	}
	if e.hot {
		return "", time.Time{}, false, false, notify
	}

	if len(e.posted) == 0 && !bs.waveDeadline.IsZero() && !bs.waveSettled {
		if now.Before(bs.waveDeadline) {
			return "", bs.waveDeadline, false, false, notify
		}
		return "", time.Time{}, false, true, notify
	}

	// Greedy multi-group round-robin simulation in fair priority order:
	// higher-priority unexposed entries with pending groups reserve their first
	// free group first, so regardless of goroutine wakeup order, #1 gets
	// Group A, #2 gets Group B, #3 gets Group C, and #4+ wait.
	ranked := c.rankedEntriesLocked(bs)
	reserved := map[string]bool{}
	for _, x := range ranked {
		if x.key == key {
			break
		}
		if len(x.inFlight) > 0 || !x.hasPendingGroup() {
			continue
		}
		for _, g := range x.groups {
			if _, posted := x.posted[g]; posted || x.failed[g] || reserved[g] {
				continue
			}
			if l, ok := bs.leases[g]; !ok || !l.ExpiresAt.After(now) {
				reserved[g] = true
				break
			}
		}
	}

	for _, g := range remaining {
		if reserved[g] {
			continue
		}
		if l, ok := bs.leases[g]; !ok || !l.ExpiresAt.After(now) {
			if !e.variantFrozen {
				c.avoidUsedVariantLocked(bs, e)
			}
			e.inFlight[g] = true
			e.variantFrozen = true
			bs.leases[g] = coordLease{Holder: key, PostedAt: now, ExpiresAt: now.Add(inFlightLeaseTimeout), InFlight: true}
			return g, time.Time{}, false, false, notify
		}
	}

	for _, g := range remaining {
		if l, ok := bs.leases[g]; ok && l.ExpiresAt.After(now) {
			if waitUntil.IsZero() || l.ExpiresAt.Before(waitUntil) {
				waitUntil = l.ExpiresAt
			}
		}
	}
	if waitUntil.IsZero() {
		waitUntil = now.Add(250 * time.Millisecond)
	}
	return "", waitUntil, false, false, notify
}

// rankedEntriesLocked returns active non-hot, non-exhausted entries ordered by
// posting priority:
//  1. Competitive price tier (0) before overpriced long-shot tier (1).
//  2. Unexposed entries (0 posted groups so far) before already-live entries.
//  3. Pinned winners of the current settled wave keep their awarded order.
//  4. Higher lead_balance, then higher rank_balance.
//  5. Deterministic daily hash tie-break (never biased toward lower user ID).
func (c *postCoordinator) rankedEntriesLocked(bs *bucketState) []*coordEntry {
	out := make([]*coordEntry, 0, len(bs.entries))
	for _, e := range bs.entries {
		if e.hot || e.exhausted() {
			continue
		}
		out = append(out, e)
	}
	slices.SortFunc(out, func(a, b *coordEntry) int {
		if d := cmp.Compare(a.tier, b.tier); d != 0 {
			return d
		}
		aExp := len(a.posted) > 0
		bExp := len(b.posted) > 0
		if aExp != bExp {
			if !aExp {
				return -1
			}
			return 1
		}
		aWin := !aExp && a.waveAwardSeq == bs.waveSeq && a.waveAwardPos > 0
		bWin := !bExp && b.waveAwardSeq == bs.waveSeq && b.waveAwardPos > 0
		if aWin != bWin {
			if aWin {
				return -1
			}
			return 1
		}
		if aWin && bWin {
			if d := cmp.Compare(a.waveAwardPos, b.waveAwardPos); d != 0 {
				return d
			}
		}
		aLead, aRank := a.effectiveBalances()
		bLead, bRank := b.effectiveBalances()
		if math.Abs(aLead-bLead) > 1e-9 {
			if aLead > bLead {
				return -1
			}
			return 1
		}
		if math.Abs(aRank-bRank) > 1e-9 {
			if aRank > bRank {
				return -1
			}
			return 1
		}
		if d := cmp.Compare(a.tieBreak, b.tieBreak); d != 0 {
			return d
		}
		if !a.createdAt.Equal(b.createdAt) {
			if a.createdAt.Before(b.createdAt) {
				return -1
			}
			return 1
		}
		if d := cmp.Compare(a.key.UserID, b.key.UserID); d != 0 {
			return d
		}
		return cmp.Compare(a.key.TaskID, b.key.TaskID)
	})
	return out
}

func (c *postCoordinator) countUnpostedWaitersLocked(bs *bucketState, groupJID string) int {
	n := 0
	for _, e := range bs.entries {
		if e.hot || e.failed[groupJID] || e.inFlight[groupJID] {
			continue
		}
		if _, posted := e.posted[groupJID]; posted {
			continue
		}
		if slices.Contains(e.groups, groupJID) {
			n++
		}
	}
	return n
}

func (c *postCoordinator) leaseDurationLocked(waiting int, endsAt, now time.Time) time.Duration {
	lease := c.baseLease
	if lease <= 0 {
		lease = defaultStaleLease
	}
	if waiting > 4 {
		scaled := (20 * time.Minute) / time.Duration(waiting)
		if scaled < minStaleLease {
			scaled = minStaleLease
		}
		if scaled < lease {
			lease = scaled
		}
	}
	if !endsAt.IsZero() {
		rem := endsAt.Sub(now)
		if rem > 0 && rem < deadlineCompressWindow {
			denom := max(waiting+2, 2)
			compressed := max(rem/time.Duration(denom), minDeadlineLease)
			if compressed < lease {
				lease = compressed
			}
		}
	}
	return lease
}
