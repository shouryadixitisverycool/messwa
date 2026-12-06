package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"

	"messwa/internal/config"
	"messwa/internal/mcpserver"
	"messwa/internal/portal"
	"messwa/internal/repost"
	"messwa/internal/store"
)

// Sell tasks sell one registered meal from inside run, on run's WhatsApp
// connection, so the board keeps working during a sale. They reuse the
// sale engine deliver-qr uses. The rules below are enforced here, not left
// to the agent that starts the task:
//
//   - ended tasks can only finish a paid QR delivery or send a sold notice;
//   - besides the group post, messages go only to people who replied
//     privately to that post, with [sell] accept_plain_dms DMed about it
//     (see plain_dm.go), or with [sell] message_buy_posts posted that they
//     want the meal (see buy_posts.go);
//   - with [sell] buyers = "unsaved_only", saved contacts never join the
//     queue and get nothing;
//   - no buyer is quoted, agreed with, asked, or armed for below the floor
//     price (see negotiate.go for how a task haggles);
//   - sends are rate-limited per task and across all tasks;
//   - a task ends when its meal ends.
//
// Every send is claimed in the store first, so a restart resumes a task
// without posting, prompting or saying "sorry sold" twice.

// Send limits. A sale needs the group post, a few negotiation messages per
// buyer, one prompt per paying buyer, the QR and a "sorry sold" to each
// buyer still waiting. Buyers message several sellers at once and leave
// within a minute, so a burst of replies needs quick quotes; these still
// stop a runaway loop.
const (
	taskSendsPerMinute   = 12
	globalSendsPerMinute = 15
	taskSendCap          = 80
)

// resumeGrace is how long a resumed buyer's turn lasts at least, so a
// payment sent while run was down still counts.
const resumeGrace = 30 * time.Second

var errTaskInactive = errors.New("sell task is not active; nothing was sent")
var errCancelledByUser = errors.New("cancelled")
var errSavedContact = errors.New(`recipient is a saved contact and [sell] buyers is "unsaved_only"`)

// allPostsFailedError ends a coordinated task when every first-round group
// send failed before any buyer joined.
type allPostsFailedError struct{ err error }

func (e allPostsFailedError) Error() string {
	return fmt.Sprintf("the offer could not be posted in any group: %v", e.err)
}
func (e allPostsFailedError) Unwrap() error { return e.err }

// taskSellSettings is how a task posts its offer: the [sell] section, in
// the first configured group when [sell] picks none. With show_price the
// post shows the task's max price.
func taskSellSettings(cfg *config.Config) (sellSettings, error) {
	s, err := resolveSellSettings(cfg, sellFlags{})
	if err == nil && len(s.Groups) == 0 && len(cfg.Groups) > 0 {
		s.Groups = cfg.Groups[:1]
	}
	return s, err
}

// handedOffError ends a task that handed its first buyer to you. detail
// says who, for sell_task_status.
type handedOffError struct{ detail string }

func (e handedOffError) Error() string { return "handed off: " + e.detail }
func (e handedOffError) Unwrap() error { return errHandedOff }

type sellManager struct {
	rulesMu   sync.Mutex
	rulesOnce sync.Once
	cfg       *config.Config
	log       *slog.Logger
	st        *store.Store
	conn      saleConn
	// send is the raw WhatsApp send. Only taskGate calls it.
	send      sendFunc
	connected func(time.Duration) bool
	portalFor func(ctx context.Context, userID int64) (mealPortal, error)
	// prices reads asking prices for the negotiation's target; tests fake it.
	prices func(ctx context.Context, from, to string) ([]store.ServingPrices, error)
	limits *sendLimits
	// own writes the task's offer posts and ✅ into the group log, since
	// run never gets events for messages it sent itself.
	own ownGroupLog

	// notify tells the dashboard a sale changed. Nil when nothing watches.
	notify func()
	// coord, when set (under deviceAccounts), coordinates group posts, reposts
	// and fairness across all accounts in this process.
	coord *postCoordinator

	base    context.Context // run's context; tasks stop with it and resume next start
	mu      sync.Mutex
	running map[int64]*runningTask
	// dead are the posts of cancelled tasks whose meal hasn't ended, by
	// message ID, so a reply to one can go to a task still selling that
	// meal. See adoptTarget.
	dead map[string]deadPost
	// pricesMu serializes SetPrices with each other and with StartExtras.
	pricesMu sync.Mutex
	// extrasMu serializes StartExtras and extra capacity reservations so
	// concurrent starts, payments, and manual QR sends can't oversell.
	extrasMu sync.Mutex
	// manualExtraReserved counts in-flight MarkSold(..., sendQR=true) calls
	// per "date|baseMeal|lower(extra)" while QR upload runs outside extrasMu.
	manualExtraReserved map[string]int
	// pauseMu serializes syncPoolPause so concurrent turn changes cannot
	// leave a pool's paused state stale.
	pauseMu sync.Mutex
	// tickMu guards tickLocks, per-slot ("date|baseMeal") size-1 semaphores
	// that serialize tickPool so tasks ending together don't double-react.
	tickMu    sync.Mutex
	tickLocks map[string]chan struct{}
	// resCh is closed and replaced under mu whenever any task's reservation
	// state changes, waking waitUnreserved.
	resCh chan struct{}
	// timers start waiting sell schedules, by schedule id. Guarded by mu.
	timers map[int64]*time.Timer
}

type runningTask struct {
	task   store.SellTask
	cancel context.CancelCauseFunc
	done   chan struct{}
	gate   *taskGate
	// revoke is set by a cancel that deletes the task's posts once it ends.
	revoke atomic.Bool
	// holding is set for a fixed-price task while a buyer holds the payment
	// turn (or handoff), so reposts and buy-post sweeps pause.
	holding atomic.Bool
	// Guarded by sellManager.mu. add queues a buyer you added, once the
	// task listens for replies; manual is a sale you recorded by hand.
	add    func(ctx context.Context, peer types.JID, name string) error
	manual *manualSale
	// resend posts a fresh copy of the offer in a group whose last copy
	// failed; set once the task posts.
	resend func(ctx context.Context, group string) error
	// neg is the task's negotiation once it runs, so a range edit reaches
	// it; nil for a task that doesn't negotiate.
	neg atomic.Pointer[negotiation]
	// queue is the task's buyer queue while running, used to adopt buyers
	// passed between fixed-price pooled extra tasks.
	queue atomic.Pointer[offerQueue]
	// startLead makes the task post for its pool (see pool.go); set under
	// sellManager.mu once the task can. leading is set once it does.
	startLead func()
	leading   atomic.Bool
	// kicks wakes the leader's post sync after the pool changed.
	kicks chan struct{}
}

// busy reports whether this task's meal is currently reserved for a buyer
// (holding a payment turn or handoff, waiting to pay, or already sold).
func (rt *runningTask) busy() bool {
	if n := rt.neg.Load(); n != nil {
		return n.busy()
	}
	return rt.holding.Load()
}

func newSellManager(ctx context.Context, cfg *config.Config, log *slog.Logger, st *store.Store, conn saleConn, send sendFunc,
	connected func(time.Duration) bool, portalFor func(context.Context, int64) (mealPortal, error), own ownGroupLog) *sellManager {
	m := &sellManager{
		cfg: cfg, log: log.With("component", "sell"), st: st, conn: conn, send: send, connected: connected,
		portalFor: portalFor, prices: st.Prices, limits: newSendLimits(), own: own, base: ctx, running: map[int64]*runningTask{},
		dead: map[string]deadPost{}, resCh: make(chan struct{}), timers: map[int64]*time.Timer{},
	}
	// Record successful sends without changing their result.
	m.send = func(ctx context.Context, to types.JID, msg *waE2E.Message, extra ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
		resp, err := send(ctx, to, msg, extra...)
		if err == nil && (to.Server == types.DefaultUserServer || to.Server == types.HiddenUserServer) {
			m.recordConversation(to.ToNonAD().String(), "", resp.ID, time.Now(), true, msg)
		}
		return resp, err
	}
	// Schedules resume from the store on the next start.
	context.AfterFunc(ctx, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		for id, t := range m.timers {
			t.Stop()
			delete(m.timers, id)
		}
	})
	if conn != nil {
		observer := conn.AddEventHandler(m.observeConversation)
		context.AfterFunc(ctx, func() { conn.RemoveEventHandler(observer) })
		id := conn.AddEventHandler(m.lateReply)
		context.AfterFunc(ctx, func() { conn.RemoveEventHandler(id) })
	}
	return m
}

// lateWindow is how far back lateReply looks for a task the writer timed
// out of. Only tasks whose meal hasn't ended count anyway.
const lateWindow = 24 * time.Hour

// lateReply answers a buyer who timed out of a negotiating task and
// writes after the task stopped. A running task revives them itself (see
// negotiation.revive). Once the task sold the meal, they hear the sold line
// once during the next 15 minutes. After
// a cancelled, expired or failed task the bot stays quiet: the meal may
// not be gone, and you may be selling it by hand. Nothing is sent once the
// 15-minute reply window ends, or while the writer is a buyer in any
// active task, whose own session answers them.
// New buyers replying after a sale get a sold notice too (sold_reply.go).
func (m *sellManager) lateReply(evt any) {
	e, ok := evt.(*events.Message)
	if !ok || e.Info.IsFromMe || e.Info.IsGroup {
		return
	}
	if e.Info.Chat.Server != types.DefaultUserServer && e.Info.Chat.Server != types.HiddenUserServer {
		return
	}
	if strings.TrimSpace(messageText(e.Message)) == "" {
		return
	}
	go m.answerLate(e)
}

func (m *sellManager) answerLate(e *events.Message) {
	ctx, stop := context.WithTimeout(m.base, 2*time.Minute)
	defer stop()
	info := e.Info
	peer := buyerPeer(ctx, m.conn, info)
	late, active, err := m.st.TimedOutTasks(ctx, time.Now().Add(-lateWindow), peer.String(), info.Chat.ToNonAD().String())
	if err != nil {
		m.log.Warn("could not look up a late reply", "err", err)
		return
	}
	if active {
		return
	}
	// Timeouts from other meals that day don't get in the way of a sold
	// reply to the offer this message is about.
	for _, lb := range late {
		t := lb.Task
		if !negotiates(t) || t.State != store.TaskSold || t.EndedAt.IsZero() || !time.Now().Before(t.EndedAt.Add(store.SoldReplyWindow)) {
			// A fixed-price task never revives anyone, so its buyers
			// expect nothing after their turn lapsed.
			continue
		}
		ok, err := m.st.ToldSoldLate(ctx, t.ID, lb.Peer)
		if err != nil {
			m.log.Warn("could not claim the sold notice", "task", t.ID, "err", err)
		}
		if !ok {
			m.log.Info("buyer wrote after timing out of a task that ended unsold; leaving them to you", "task", t.ID, "buyer", lb.Peer, "state", t.State)
			return
		}
		to, err := types.ParseJID(lb.Peer)
		if err != nil {
			return
		}
		if err := m.sendLateSold(ctx, t, to); err != nil {
			m.log.Warn("could not tell a late buyer the meal sold", "task", t.ID, "err", err)
			return
		}
		m.log.Info("told a buyer who wrote after timing out that the meal sold", "task", t.ID, "buyer", lb.Peer)
		m.event(ctx, store.SellEvent{TaskID: t.ID, Peer: lb.Peer, Kind: store.EventToldSold, Text: "wrote after timing out"})
		return
	}
	m.answerSoldReply(ctx, e, peer)
}

// Start checks the registration, records the task and starts selling in
// the background. Prices are whole rupees; with max above min the task
// negotiates. handoff is "never" (or empty); "on_reply", which ends the
// task at the first private reply and hands that buyer's chat to you; or
// "on_agreement", which hands you the first buyer who agrees a price.
func (m *sellManager) Start(ctx context.Context, userID int64, date, meal string, minRupees, maxRupees int, handoff string) (int64, error) {
	return m.start(ctx, userID, date, meal, minRupees, maxRupees, handoff, false)
}

// StartWithOptions starts a sell task with explicit handoff and autopilot flags.
func (m *sellManager) StartWithOptions(ctx context.Context, userID int64, date, meal string, minRupees, maxRupees int, handoff string, autopilot bool) (int64, error) {
	return m.start(ctx, userID, date, meal, minRupees, maxRupees, handoff, autopilot)
}

// start is Start, on autopilot or not (see store.SellTask.Autopilot). An
// autopilot task never hands off.
func (m *sellManager) start(ctx context.Context, userID int64, date, meal string, minRupees, maxRupees int, handoff string, autopilot bool) (int64, error) {
	return m.startWithExtra(ctx, userID, date, meal, "", minRupees, maxRupees, handoff, autopilot)
}

// ownExtrasPortal reads extra registrations strictly from the seller's own
// real portal account, never from a legacy proxy-meal.json file.
type ownExtrasPortal interface {
	OwnExtraRegistrations(ctx context.Context, date, meal string) ([]portal.ExtraRegistration, error)
}

func readOwnExtras(ctx context.Context, p mealPortal, date, meal string) ([]portal.ExtraRegistration, error) {
	if op, ok := p.(ownExtrasPortal); ok {
		return op.OwnExtraRegistrations(ctx, date, baseMeal(meal))
	}
	ep, ok := p.(extrasPortal)
	if !ok {
		return nil, errors.New("mess portal does not support extra verification")
	}
	return ep.ExtraRegistrations(ctx, date, baseMeal(meal))
}

// errExtraUnavailable marks terminal extra inventory exhaustion (never retried
// as a transient QR preparation error).
var errExtraUnavailable = errors.New("extra unavailable")

func extraReserveKey(date, baseMealName, extraName string) string {
	return date + "|" + baseMealName + "|" + strings.ToLower(portal.NormalizeExtraName(extraName))
}

// verifyExtraCapacity reconciles live portal extra registrations against the
// store's single-transaction slot snapshot and any in-flight manual QR sends.
// Caller must hold m.extrasMu.
func (m *sellManager) verifyExtraCapacity(ctx context.Context, p mealPortal, date, baseMealName, extraName, excludeSlot string, countArmed, countActive, countScheduled bool) (canonical string, total, availed, unavailed, available int, usage store.ExtraSlotUsage, err error) {
	rows, err := readOwnExtras(ctx, p, date, baseMealName)
	if err != nil {
		return "", 0, 0, 0, 0, usage, fmt.Errorf("could not verify extras on the mess portal: %w", err)
	}
	for _, r := range rows {
		name := portal.NormalizeExtraName(r.Name)
		if strings.EqualFold(name, extraName) {
			canonical = name
			break
		}
	}
	if canonical == "" {
		return "", 0, 0, 0, 0, usage, fmt.Errorf("%w: %w: no %s registered for %s %s on the mess portal", errExtraUnavailable, portal.ErrMealUnregistered, extraName, date, baseMealName)
	}
	usage, err = m.st.ExtraSlotUsage(ctx, date, baseMealName, canonical, excludeSlot)
	if err != nil {
		return "", 0, 0, 0, 0, usage, err
	}
	committed := m.manualExtraReserved[extraReserveKey(date, baseMealName, canonical)]
	if countArmed {
		committed += usage.Armed
	}
	if countActive {
		committed += usage.Active
	}
	if countScheduled {
		committed += usage.Scheduled
	}
	total, availed, unavailed, available = portal.AvailableExtras(rows, canonical, usage.SoldSentAt, committed, m.cfg.Location())
	return canonical, total, availed, unavailed, available, usage, nil
}

// reserveManualExtra atomically verifies capacity and reserves one extra unit
// for an in-flight MarkSold(..., sendQR=true) call, returning a release func.
func (m *sellManager) reserveManualExtra(ctx context.Context, userID int64, date, mealSlot, extra string) (func(), error) {
	p, err := m.portalFor(ctx, userID)
	if err != nil {
		return nil, err
	}
	m.extrasMu.Lock()
	defer m.extrasMu.Unlock()
	canonical, total, availed, _, available, usage, err := m.verifyExtraCapacity(ctx, p, date, baseMeal(mealSlot), extra, mealSlot, false, false, false)
	if err != nil {
		return nil, err
	}
	if available < 1 {
		return nil, fmt.Errorf("%w: no %s left available to deliver (%d registered, %d availed, %d sold)",
			errExtraUnavailable, canonical, total, availed, usage.Sold)
	}
	key := extraReserveKey(date, baseMeal(mealSlot), canonical)
	if m.manualExtraReserved == nil {
		m.manualExtraReserved = map[string]int{}
	}
	m.manualExtraReserved[key]++
	released := false
	return func() {
		m.extrasMu.Lock()
		defer m.extrasMu.Unlock()
		if !released {
			released = true
			if m.manualExtraReserved[key] <= 1 {
				delete(m.manualExtraReserved, key)
			} else {
				m.manualExtraReserved[key]--
			}
		}
	}, nil
}

// claimRetryGap spaces extraClaimGuard's portal retries; tests shorten it.
var claimRetryGap = 500 * time.Millisecond

// extraClaimGuard verifies post-payment extra capacity (counting sold
// deliveries and in-flight manual QR sends, NOT unpaid armed holds) and claims
// the delivery atomically under extrasMu so two simultaneous payments for the
// last egg allocate strictly to one buyer.
func (m *sellManager) extraClaimGuard(p mealPortal, date, mealSlot, extra string) func(context.Context, func() (bool, error)) (bool, error) {
	return func(checkCtx context.Context, claim func() (bool, error)) (bool, error) {
		m.extrasMu.Lock()
		defer m.extrasMu.Unlock()
		// The buyer has already paid, so a portal blip gets a few more tries
		// before the payment is turned down.
		var (
			canonical                 string
			total, availed, available int
			usage                     store.ExtraSlotUsage
			err                       error
		)
		for attempt := 0; attempt < 3; attempt++ {
			if attempt > 0 {
				select {
				case <-checkCtx.Done():
					return false, errors.Join(err, checkCtx.Err())
				case <-time.After(time.Duration(attempt) * claimRetryGap):
				}
			}
			canonical, total, availed, _, available, usage, err = m.verifyExtraCapacity(checkCtx, p, date, baseMeal(mealSlot), extra, mealSlot, false, false, false)
			if err == nil {
				break
			}
		}
		if err != nil {
			return false, err
		}
		if available < 1 {
			return false, fmt.Errorf("%w: no %s left available to deliver (%d registered, %d availed, %d sold)",
				errExtraUnavailable, canonical, total, availed, usage.Sold)
		}
		return claim()
	}
}

// extraArmGuard verifies extra capacity (including other armed reservations)
// and writes this slot's armed delivery atomically under extrasMu so two
// concurrent extra tasks cannot both arm the last available egg.
func (m *sellManager) extraArmGuard(p mealPortal, date, mealSlot, extra string) func(context.Context, func() (time.Time, error)) (time.Time, error) {
	return func(checkCtx context.Context, arm func() (time.Time, error)) (time.Time, error) {
		m.extrasMu.Lock()
		defer m.extrasMu.Unlock()
		canonical, total, availed, _, available, usage, err := m.verifyExtraCapacity(checkCtx, p, date, baseMeal(mealSlot), extra, mealSlot, true, false, false)
		if err != nil {
			return time.Time{}, err
		}
		if available < 1 {
			return time.Time{}, fmt.Errorf("%w: no %s left available to sell (%d registered, %d availed, %d sold, %d armed)",
				errExtraUnavailable, canonical, total, availed, usage.Sold, usage.Armed)
		}
		return arm()
	}
}

func (m *sellManager) startWithExtra(ctx context.Context, userID int64, date, meal, extra string, minRupees, maxRupees int, handoff string, autopilot bool) (int64, error) {
	return m.startWithExtraChecked(ctx, userID, date, meal, extra, minRupees, maxRupees, handoff, autopilot, true)
}

func (m *sellManager) startWithExtraChecked(ctx context.Context, userID int64, date, meal, extra string, minRupees, maxRupees int, handoff string, autopilot, verifyCapacity bool) (int64, error) {
	extra = portal.NormalizeExtraName(extra)
	if store.IsExtraSlot(meal) && extra == "" {
		return 0, errors.New("extra slots must be started through StartExtras or an existing extra schedule")
	}
	if autopilot {
		handoff = ""
	}
	if minRupees <= 0 || maxRupees < minRupees || maxRupees > 10000 {
		return 0, errors.New("min_price must be at least 1 and max_price between min_price and 10000")
	}
	h, err := config.ParseTaskHandoff(handoff)
	if err != nil {
		return 0, err
	}
	if m.cfg.Live().HiddenMeal(meal) {
		return 0, errors.New("snacks are turned off in your settings")
	}
	slot, err := findSlot(m.cfg, date, meal)
	if err != nil {
		return 0, err
	}
	if !time.Now().Before(slot.End) {
		return 0, errors.New("meal has already ended")
	}
	if err := tooEarly(m.cfg, slot, time.Now()); err != nil {
		return 0, err
	}
	if settings, err := taskSellSettings(m.cfg); err != nil {
		return 0, err
	} else if len(settings.Groups) == 0 {
		return 0, errors.New("no group to post the offer in; add the mess groups to config.toml")
	}
	if extra != "" && verifyCapacity {
		// Same lock order as StartExtras: a scheduled egg joining a
		// fixed-price pool must not land halfway through a SetPrices.
		m.pricesMu.Lock()
		defer m.pricesMu.Unlock()
		m.extrasMu.Lock()
		defer m.extrasMu.Unlock()
	}
	p, err := m.portalFor(ctx, userID)
	if err != nil {
		return 0, err
	}
	if extra != "" && verifyCapacity {
		canonical, total, availed, _, available, usage, err := m.verifyExtraCapacity(ctx, p, date, baseMeal(meal), extra, meal, true, true, false)
		if err != nil {
			return 0, err
		}
		extra = canonical
		if promised, perr := m.st.MainMealPromisedExtra(ctx, date, baseMeal(meal), canonical, time.Now().Add(-postEditWindow)); perr != nil {
			return 0, perr
		} else if promised {
			return 0, fmt.Errorf("the main %s has a post that offers it with %s; cannot sell %s separately", baseMeal(meal), canonical, canonical)
		}
		if available < 1 {
			return 0, fmt.Errorf("no %s left available to sell (%d registered, %d availed, %d sold, %d selling)",
				canonical, total, availed, usage.Sold, usage.Armed+usage.Active)
		}
		if minRupees == maxRupees && !autopilot && (h == "" || h == config.HandoffNever) {
			if conflict := m.activeFixedExtraPrice(date, baseMeal(meal), canonical, int64(minRupees)*100); conflict > 0 {
				return 0, fmt.Errorf("active fixed-price %s tasks are already selling at %s; change their price or sell at %s",
					canonical, store.FormatPaise(conflict), store.FormatPaise(conflict))
			}
		}
	}
	s := m.newSale(date, meal, slot.End)
	s.extra = extra
	if err := s.usePortal(ctx, p, m.cfg.VegOnly); err != nil {
		return 0, err
	}
	t := store.SellTask{Date: date, Meal: meal, MinPaise: int64(minRupees) * 100, MaxPaise: int64(maxRupees) * 100,
		UserID: userID, AccountHash: s.accountHash, Mess: s.mess, Diet: s.diet, Handoff: string(h), CreatedAt: time.Now(), EndsAt: slot.End, Autopilot: autopilot, Extra: extra}
	if t.ID, err = m.st.CreateSellTask(ctx, t); err != nil {
		return 0, err
	}
	t.State = store.TaskActive
	// Selling it now replaces a schedule still waiting for this meal.
	if sid, err := m.st.EndWaitingSellSchedule(ctx, date, meal, store.ScheduleStarted, t.ID, "started early", time.Now()); err != nil {
		m.log.Warn("could not end the meal's sell schedule", "task", t.ID, "err", err)
	} else if sid != 0 {
		m.disarm(sid)
	}
	m.launch(t, s, nil)
	m.log.Info("sell task started", "task", t.ID, "date", date, "meal", meal, "extra", extra, "min", minRupees, "max", maxRupees, "handoff", h, "autopilot", autopilot)
	m.poolChanged(t)
	return t.ID, nil
}

// StartExtras verifies with the mess portal API how many unavailed
// registrations of extraName the account holds for (date, meal), checks how
// many are already sold/selling/scheduled, and starts or schedules count
// separate extra slots (e.g. dinner#e1..N) that pool together.
func (m *sellManager) StartExtras(ctx context.Context, userID int64, date, meal, extraName string, count, minRupees, maxRupees int, at time.Time, startNow, autopilot, ignoreUnregistered bool) (mcpserver.ExtraSaleResult, error) {
	var res mcpserver.ExtraSaleResult
	extraName = portal.NormalizeExtraName(extraName)
	if extraName == "" {
		return res, errors.New("extra name is required")
	}
	if count < 1 || count > 20 {
		return res, errors.New("count must be between 1 and 20")
	}
	if strings.Contains(meal, "#") {
		return res, errors.New("meal must be a base meal name like dinner")
	}
	if minRupees <= 0 || maxRupees < minRupees || maxRupees > 10000 {
		return res, errors.New("min_price must be at least 1 and max_price between min_price and 10000")
	}
	if m.cfg.Live().HiddenMeal(meal) {
		return res, errors.New("this meal is hidden in settings")
	}
	slot, err := findSlot(m.cfg, date, meal)
	if err != nil {
		return res, err
	}
	now := time.Now()
	if !now.Before(slot.End) {
		return res, errors.New("meal has already ended")
	}
	if settings, err := taskSellSettings(m.cfg); err != nil {
		return res, err
	} else if len(settings.Groups) == 0 {
		return res, errors.New("no group to post the offer in; add the mess groups to config.toml")
	}
	opens := listOpens(m.cfg, slot)
	custom := !at.IsZero()
	if startNow {
		if now.Before(opens) {
			at = opens
		} else {
			at = time.Time{}
		}
	} else {
		if !custom {
			at = listTime(slot.Start, slot.End, m.cfg.Live().Sell.ListAt.Duration, opens)
		} else if at.Before(slot.Start.Add(-30*time.Minute)) || at.After(slot.Start.Add(90*time.Minute)) || !at.Before(slot.End) {
			return res, errors.New("posting time must be within 30 minutes before and 90 minutes after serving starts, and before the meal ends")
		}
		if at.Before(opens) {
			at = opens
		}
		if (!custom && !now.Before(slot.Start)) || !now.Before(at) {
			at = time.Time{}
		}
	}

	// A new fixed-price slot joins its pool at the pool's price; holding
	// pricesMu keeps SetPrices from repricing the pool halfway through.
	// Lock order: pricesMu, then extrasMu.
	m.pricesMu.Lock()
	defer m.pricesMu.Unlock()
	m.extrasMu.Lock()
	unlocked := false
	unlock := func() {
		if !unlocked {
			unlocked = true
			m.extrasMu.Unlock()
		}
	}
	defer unlock()

	p, err := m.portalFor(ctx, userID)
	if err != nil {
		return res, err
	}
	canonical, total, availed, unavailed, available, usage, err := m.verifyExtraCapacity(ctx, p, date, meal, extraName, "", true, true, true)
	if err != nil {
		return res, err
	}
	if promised, perr := m.st.MainMealPromisedExtra(ctx, date, meal, canonical, time.Now().Add(-postEditWindow)); perr != nil {
		return res, perr
	} else if promised {
		return res, fmt.Errorf("the main %s has a post that offers it with %s; cannot sell %s separately", meal, canonical, canonical)
	}
	// Fixed-price pooled extras for the same (date, meal, extra) share one
	// group post and price, so disallow starting a new fixed-price batch at a
	// different price while an active pooled fixed-price batch is running.
	if minRupees == maxRupees && !autopilot && at.IsZero() {
		if existingPaise := m.activeFixedExtraPrice(date, meal, canonical, int64(minRupees)*100); existingPaise > 0 {
			return res, fmt.Errorf("active fixed-price %s tasks are already selling at %s; change their price or sell at %s",
				canonical, store.FormatPaise(existingPaise), store.FormatPaise(existingPaise))
		}
	}
	if count > available {
		return res, fmt.Errorf("only %d of %d registered %s available to sell (%d availed, %d sold, %d selling, %d scheduled)",
			available, total, canonical, availed, usage.Sold, usage.Armed+usage.Active, usage.Scheduled)
	}
	slots, err := m.st.FreeExtraSlots(ctx, date, meal, count)
	if err != nil {
		return res, err
	}
	res = mcpserver.ExtraSaleResult{
		Extra:             canonical,
		Count:             count,
		VerifiedTotal:     total,
		VerifiedUnavailed: unavailed,
		VerifiedAvailable: available - count,
	}
	if !at.IsZero() {
		res.At = at
		for _, sl := range slots {
			id, _, err := m.scheduleExtra(ctx, userID, slot, date, sl, canonical, minRupees, maxRupees, autopilot, ignoreUnregistered, at)
			if err != nil {
				unlock()
				for _, prev := range res.IDs {
					_ = m.CancelSchedule(context.WithoutCancel(ctx), prev)
				}
				return mcpserver.ExtraSaleResult{}, err
			}
			res.IDs = append(res.IDs, id)
			res.Slots = append(res.Slots, sl)
		}
		unlock()
		m.kickMainMealTasks(date, meal)
		return res, nil
	}
	for _, sl := range slots {
		id, err := m.startWithExtraChecked(ctx, userID, date, sl, canonical, minRupees, maxRupees, "", autopilot, false)
		if err != nil {
			// Release extrasMu before Cancel so an already-launched task
			// waiting on extrasMu cannot deadlock rollback.
			unlock()
			for _, prev := range res.IDs {
				_ = m.Cancel(context.WithoutCancel(ctx), prev, true)
			}
			return mcpserver.ExtraSaleResult{}, err
		}
		res.IDs = append(res.IDs, id)
		res.Slots = append(res.Slots, sl)
	}
	unlock()
	m.kickMainMealTasks(date, meal)
	return res, nil
}

// activeFixedExtraPrice returns the price (in paise) of any active pooled
// fixed-price task for (date, meal, extra) whose price differs from wantPaise.
func (m *sellManager) activeFixedExtraPrice(date, meal, extra string, wantPaise int64) int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, ort := range m.running {
		if ort.gate.active.Load() && pooled(ort.task) && !negotiates(ort.task) &&
			ort.task.Date == date && baseMeal(ort.task.Meal) == meal &&
			strings.EqualFold(ort.task.Extra, extra) && ort.task.MinPaise != wantPaise {
			return ort.task.MinPaise
		}
	}
	return 0
}

// kickMainMealTasks wakes any running main-meal task for (date, meal) so its
// offer copy can drop extras that were just allocated to separate extra slots.
func (m *sellManager) kickMainMealTasks(date, meal string) {
	m.mu.Lock()
	var rts []*runningTask
	for _, rt := range m.running {
		if rt.gate.active.Load() && rt.task.Date == date && rt.task.Meal == meal && rt.task.Extra == "" {
			rts = append(rts, rt)
		}
	}
	m.mu.Unlock()
	for _, rt := range rts {
		rt.kick()
	}
}

// event records one step of a task's sale for the dashboard, then tells it.
// A failed write only loses the step from the dashboard, never the sale.
func (m *sellManager) event(ctx context.Context, e store.SellEvent) {
	if e.At.IsZero() {
		e.At = time.Now()
	}
	if err := m.st.AddSellTaskEvent(context.WithoutCancel(ctx), e); err != nil {
		m.log.Warn("could not record a sale event", "task", e.TaskID, "kind", e.Kind, "err", err)
	}
	if m.notify != nil {
		m.notify()
	}
}

// saleEvents lets a task's sale record its steps: prompts, payments, the
// QR, and the buyers whose turn ended.
func (m *sellManager) saleEvents(id int64) func(buyer types.JID, kind string, n int64, text string) {
	return func(buyer types.JID, kind string, n int64, text string) {
		m.event(m.base, store.SellEvent{TaskID: id, Peer: buyer.String(), Kind: kind, N: n, Text: text})
	}
}

// Cancel stops a task. A QR already being delivered for a payment still
// goes out, and the task then ends as sold. A group post in flight is
// allowed to finish. With revoke, once the task has ended as cancelled its
// group posts are deleted for everyone (see revokeCopies); Cancel returns
// after that. Either way, replies to its posts can go to another task
// selling the same meal.
func (m *sellManager) Cancel(ctx context.Context, id int64, revoke bool) error {
	m.mu.Lock()
	rt := m.running[id]
	var task store.SellTask
	if rt != nil {
		task = rt.task
	}
	m.mu.Unlock()
	if rt == nil {
		t, err := m.st.GetSellTask(ctx, id)
		if err != nil {
			return err
		}
		if t == nil || t.State != store.TaskActive {
			return fmt.Errorf("sell task %d is not active", id)
		}
		m.retire(*t)
		if final := m.end(*t, store.TaskCancelled, "cancelled"); final != "" {
			m.endPool(*t, final, revoke)
		}
		return nil
	}
	// Replies that arrive while the task winds down already go elsewhere.
	m.retire(task)
	rt.revoke.Store(revoke)
	rt.gate.active.Store(false)
	rt.cancel(errCancelledByUser)
	select {
	case <-rt.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// SetPrices changes a running task's floor and opening price, in whole
// rupees, without reposting or restarting it. Buyers mid-haggle get the new
// range on their next turn, and one who was last asked more than the new
// opening price hears it right away ("how about 100"). Prices the bot already quoted or agreed stand
// even below a raised floor, and an ask is never raised. Whether the task
// negotiates can't change: a negotiating task keeps max above min, and a
// fixed-price one keeps them equal.
//
// When the floor drops, buyers who left the haggle with a last offer at or
// above the new floor are listed in needs_you, and a WhatsApp Pay payment
// of that offer from them gets the meal. The bot doesn't message them.
func (m *sellManager) SetPrices(ctx context.Context, id int64, minRupees, maxRupees int) error {
	if minRupees <= 0 || maxRupees < minRupees || maxRupees > 10000 {
		return errors.New("min_price must be at least 1 and max_price between min_price and 10000")
	}
	m.pricesMu.Lock()
	defer m.pricesMu.Unlock()
	t, err := m.st.GetSellTask(ctx, id)
	if err != nil {
		return err
	}
	if t == nil {
		return fmt.Errorf("no sell task %d", id)
	}
	if t.State != store.TaskActive {
		return fmt.Errorf("sell task %d is %s, not active", id, t.State)
	}
	switch {
	case negotiates(*t) && maxRupees == minRupees:
		return errors.New("this task negotiates, so max_price must stay above min_price; cancel it and start a fixed-price task instead")
	case !negotiates(*t) && t.Handoff != string(config.HandoffOnReply) && maxRupees != minRupees:
		return errors.New("this task asks one fixed price, so min_price and max_price must be equal; cancel it and start a negotiating task instead")
	}
	minPaise, maxPaise := int64(minRupees)*100, int64(maxRupees)*100
	if minPaise == t.MinPaise && maxPaise == t.MaxPaise {
		return nil
	}
	var oldPool []store.SellTask
	if pooled(*t) {
		if p, perr := m.pool(ctx, id); perr == nil {
			oldPool = p.active
		}
	}
	// A pooled fixed-price extra pool shares one price and one group post:
	// repricing any task in it updates every active mate in the pool together
	// so the pool never splits or strands shared copies.
	targets := []store.SellTask{*t}
	if pooled(*t) && !negotiates(*t) && t.Extra != "" && len(oldPool) > 0 {
		targets = oldPool
	}
	for _, target := range targets {
		old, err := m.st.SetSellTaskPrices(ctx, target.ID, minPaise, maxPaise)
		if err != nil {
			return err
		}
		m.log.Info("sell task prices changed", "task", target.ID, "min", minRupees, "max", maxRupees,
			"was_min", old.MinPaise/100, "was_max", old.MaxPaise/100)
		m.event(ctx, store.SellEvent{TaskID: target.ID, Kind: store.EventPrices, N: minPaise,
			Text: fmt.Sprintf("%s-%s was %s-%s", store.FormatPaise(minPaise), store.FormatPaise(maxPaise),
				store.FormatPaise(old.MinPaise), store.FormatPaise(old.MaxPaise))})
		m.mu.Lock()
		rt := m.running[target.ID]
		if rt != nil {
			rt.task.MinPaise = minPaise
			rt.task.MaxPaise = maxPaise
		}
		m.mu.Unlock()
		if rt != nil {
			if n := rt.neg.Load(); n != nil {
				if err := n.refreshRange(ctx); err != nil {
					m.log.Warn("the running negotiation did not take the new prices", "task", target.ID, "err", err)
				}
			}
		}
		if minPaise < old.MinPaise {
			m.flagOffersAtFloor(ctx, target.ID, minPaise)
		}
		if m.coord != nil {
			m.coord.UpdatePrices(coordKey{UserID: target.UserID, TaskID: target.ID}, minPaise, maxPaise)
		}
	}
	t.MinPaise, t.MaxPaise = minPaise, maxPaise
	m.poolChanged(*t)
	return nil
}

// QueueStatus reports task id's cross-account posting queue position while it
// is waiting for its first group slot.
func (m *sellManager) QueueStatus(id int64) (pos, total, waitPos int, nextAt time.Time, ok bool) {
	if m.coord == nil {
		return 0, 0, 0, time.Time{}, false
	}
	m.mu.Lock()
	rt := m.running[id]
	m.mu.Unlock()
	if rt == nil {
		return 0, 0, 0, time.Time{}, false
	}
	st, queued := m.coord.QueueStatus(coordKey{UserID: rt.task.UserID, TaskID: rt.task.ID})
	if !queued && pooled(rt.task) {
		// Only the pool's leader registers with the coordinator, and every
		// meal in the pool shares its posts.
		for _, mate := range m.poolTasks(rt.task) {
			if mate.task.ID == id {
				continue
			}
			if st, queued = m.coord.QueueStatus(coordKey{UserID: mate.task.UserID, TaskID: mate.task.ID}); queued {
				break
			}
		}
	}
	return st.Position, st.Total, st.WaitPos, st.NextAt, queued
}

// QueueStanding reports task id's place in its meal's cross-account posting
// order. A pooled meal that did not register reports its pool leader's.
func (m *sellManager) QueueStanding(id int64) (mcpserver.QueueStanding, bool) {
	if m.coord == nil {
		return mcpserver.QueueStanding{}, false
	}
	m.mu.Lock()
	rt := m.running[id]
	m.mu.Unlock()
	if rt == nil {
		return mcpserver.QueueStanding{}, false
	}
	st, ok := m.coord.Standing(coordKey{UserID: rt.task.UserID, TaskID: rt.task.ID})
	pooledTo := false
	if !ok && pooled(rt.task) {
		for _, mate := range m.poolTasks(rt.task) {
			if mate.task.ID == id {
				continue
			}
			if st, ok = m.coord.Standing(coordKey{UserID: mate.task.UserID, TaskID: mate.task.ID}); ok {
				pooledTo = true
				break
			}
		}
	}
	if !ok {
		return mcpserver.QueueStanding{}, false
	}
	return mcpserver.QueueStanding{Bucket: st.Bucket, Rank: st.Rank, Total: st.Total, State: st.State, LongShot: st.LongShot,
		WavePos: st.WavePos, Lead: st.Lead, Order: st.Order, Groups: st.Groups, Posted: st.Posted, NextAt: st.NextAt, Pooled: pooledTo}, true
}

// flagOffersAtFloor lists in needs_you the buyers whose last offer the new,
// lower floor now meets but who are no longer haggling: they timed out,
// passed, or were parked. Their earlier note stays in the event log.
func (m *sellManager) flagOffersAtFloor(ctx context.Context, id, floor int64) {
	buyers, err := m.st.SellTaskBuyers(ctx, id)
	if err != nil {
		m.log.Warn("could not look for buyers the new floor meets", "task", id, "err", err)
		return
	}
	for _, b := range buyers {
		if !offerMeetsFloor(b, floor) {
			continue
		}
		offer := strings.TrimSuffix(store.FormatPaise(b.LastOffer), ".00")
		note := fmt.Sprintf("offered %s, which the new floor of %s now meets; message them if you want to sell at %s. A WhatsApp Pay payment of %s from them gets the QR. If a timed-out buyer writes again, the bot haggles with them at the new range",
			offer, strings.TrimSuffix(store.FormatPaise(floor), ".00"), offer, offer)
		if err := m.st.ParkSellTaskBuyer(ctx, id, b.Peer, note); err != nil {
			m.log.Warn("could not list a buyer the new floor meets", "task", id, "buyer", b.Peer, "err", err)
			continue
		}
		m.event(ctx, store.SellEvent{TaskID: id, Peer: b.Peer, Kind: store.EventParked, N: b.LastOffer, Text: note})
	}
}

// Resume restarts the tasks that were active when run last stopped. Call
// it before connecting, so payments and replies that arrived while run was
// down reach the tasks. It returns once every resumed task is listening,
// or after a few seconds. With sell tasks turned off, it cancels them.
func (m *sellManager) Resume(ctx context.Context, enabled bool) error {
	defer m.startRecurring()
	tasks, err := m.st.SellTasks(ctx, time.Now())
	if err != nil {
		return err
	}
	var listening []chan struct{}
	for _, t := range tasks {
		if t.State == store.TaskCancelled && time.Now().Before(t.EndsAt) {
			m.retire(t)
		}
		if t.State != store.TaskActive {
			continue
		}
		switch {
		case !enabled:
			m.end(t, store.TaskCancelled, "sell tasks are turned off in settings")
		case !time.Now().Before(t.EndsAt):
			m.end(t, store.TaskExpired, "the meal ended while messwa was stopped")
		default:
			ready := make(chan struct{})
			listening = append(listening, ready)
			m.log.Info("resuming sell task", "task", t.ID, "date", t.Date, "meal", t.Meal)
			m.launch(t, nil, ready)
		}
	}
	if err := m.resumeSchedules(ctx, enabled); err != nil {
		m.log.Error("resume sell schedules", "err", err)
	}
	timeout := time.After(10 * time.Second)
	for _, ready := range listening {
		select {
		case <-ready:
		case <-timeout:
			m.log.Warn("a resumed sell task is slow to start listening; connecting anyway")
			return nil
		}
	}
	return nil
}

// repostRules are the repost settings as saved now. Running tasks read them
// every round, and so does sell_task_status, so both agree.
func (m *sellManager) repostRules() repost.Rules { return repost.FromConfig(m.cfg.Live().Sell) }

func (m *sellManager) newSale(date, meal string, end time.Time) *sale {
	return &sale{log: m.log, loc: m.cfg.Location(), conn: m.conn, st: m.st, date: date, meal: meal, end: end, cfg: m.cfg}
}

func (m *sellManager) launch(t store.SellTask, s *sale, ready chan struct{}) {
	ctx, cancel := context.WithCancelCause(m.base)
	ctx, stop := context.WithDeadline(ctx, t.EndsAt)
	gate := &taskGate{m: m, id: t.ID}
	gate.active.Store(true)
	rt := &runningTask{task: t, cancel: cancel, done: make(chan struct{}), gate: gate, kicks: make(chan struct{}, 1)}
	m.mu.Lock()
	m.running[t.ID] = rt
	m.mu.Unlock()
	var once sync.Once
	signal := func() {
		if ready != nil {
			once.Do(func() { close(ready) })
		}
	}
	go func() {
		defer close(rt.done)
		defer stop()
		defer signal()
		// Cancel finds the task in running until its final state is
		// written, so it can't record a different one.
		defer func() {
			if m.coord != nil {
				m.coord.Unregister(coordKey{UserID: t.UserID, TaskID: t.ID}, false)
			}
			m.mu.Lock()
			delete(m.running, t.ID)
			m.mu.Unlock()
		}()
		err := m.runTask(ctx, t, s, rt, signal)
		if errors.Is(context.Cause(ctx), errSoldByYou) {
			err = m.finishManualSale(ctx, t, gate)
		}
		gate.active.Store(false)
		state, detail := m.outcome(ctx, err)
		if state == store.TaskSold {
			switch kind, err := m.st.PaymentKind(context.WithoutCancel(ctx), t.Date, t.Meal); {
			case err != nil:
			case kind == store.PaidByImage:
				detail = "QR sent for an image the buyer sent after the payment prompt; the payment is NOT verified, check your UPI app"
			case kind == store.PaidUnreadable:
				detail = "QR sent for a WhatsApp Pay payment with no readable amount; the payment is NOT verified, check your UPI app"
			}
		}
		if state == "" {
			m.log.Info("sell task paused until run restarts", "task", t.ID)
			return
		}
		m.mu.Lock()
		cur := rt.task
		m.mu.Unlock()
		if final := m.end(cur, state, detail); final != "" {
			m.endPool(cur, final, rt.revoke.Load())
		}
		m.notifyReserved()
	}()
}

// outcome maps how runTask ended to the task's final state. An empty state
// means run is shutting down and the task resumes on the next start.
func (m *sellManager) outcome(ctx context.Context, err error) (string, string) {
	var handedOff handedOffError
	var manual manualSoldError
	var postFail allPostsFailedError
	switch cause := context.Cause(ctx); {
	case err == nil:
		return store.TaskSold, "QR delivered after a matching payment"
	case errors.As(err, &manual):
		return store.TaskSold, manual.detail
	case errors.As(err, &handedOff):
		return store.TaskHandedOff, handedOff.detail
	case errors.As(cause, &postFail):
		return store.TaskFailed, postFail.Error()
	case errors.Is(cause, errCancelledByUser):
		return store.TaskCancelled, "cancelled"
	case m.base.Err() != nil:
		return "", ""
	case errors.Is(cause, context.DeadlineExceeded):
		return store.TaskExpired, "the meal ended unsold"
	default:
		return store.TaskFailed, err.Error()
	}
}

// end releases an unpaid reservation and records the task's final state,
// which it returns. A delivery left mid-send makes the task failed, since
// only the buyer's chat can tell whether the QR went out.
func (m *sellManager) end(t store.SellTask, state, detail string) string {
	ctx := context.WithoutCancel(m.base)
	if state != store.TaskSold {
		d, dstate, err := m.st.TaskDelivery(ctx, t.ID)
		switch {
		case err != nil:
			m.log.Error("read sell task delivery", "task", t.ID, "err", err)
		case d != nil && dstate == "armed":
			if err := m.st.ReleaseUnpaidDelivery(ctx, *d); err != nil {
				m.log.Error("release sell task reservation", "task", t.ID, "err", err)
			}
		case d != nil && dstate == "sending":
			state = store.TaskFailed
			detail = "a payment was claimed but the QR send is uncertain; check the buyer's chat: " + detail
		case d != nil && dstate == "sent":
			state, detail = store.TaskSold, "QR delivered after a matching payment"
		case d != nil && dstate == "handed_off" && state == store.TaskExpired:
			// A task that kept selling after a handoff ran out the meal.
			state, detail = store.TaskHandedOff, fmt.Sprintf("the meal ended while %s was handed to you at INR %s", describeBuyer(d.Peer, ""), strings.TrimSuffix(d.Amount, ".00"))
		}
	}
	if m.coord != nil {
		if pooled(t) {
			if p, err := m.pool(ctx, t.ID); err == nil {
				if mates := p.mates(t.ID); len(mates) > 0 {
					m.coord.TransferLease(coordKey{UserID: t.UserID, TaskID: t.ID}, coordKey{UserID: mates[0].UserID, TaskID: mates[0].ID})
				}
			}
		}
		natural := state == store.TaskSold || state == store.TaskExpired || state == store.TaskHandedOff
		m.coord.Unregister(coordKey{UserID: t.UserID, TaskID: t.ID}, natural)
	}
	if err := m.st.ReleaseTaskBuyPostClaims(ctx, t.UserID, t.ID); err != nil {
		m.log.Warn("release buy post claims", "task", t.ID, "err", err)
	}
	if _, err := m.st.EndSellTask(ctx, t.ID, state, detail, time.Now()); err != nil {
		m.log.Error("end sell task", "task", t.ID, "err", err)
		return ""
	}
	m.log.Info("sell task ended", "task", t.ID, "state", state, "detail", detail)
	m.event(ctx, store.SellEvent{TaskID: t.ID, Kind: store.EventEnded, Text: state})
	return state
}

// runTask posts the offer (unless it already went out) and sells to the
// buyers who reply, picking up where a previous run stopped. listening is
// called once replies and any resumed payment are being watched.
func (m *sellManager) runTask(ctx context.Context, t store.SellTask, s *sale, rt *runningTask, listening func()) error {
	gate := rt.gate
	switch _, dstate, err := m.st.TaskDelivery(ctx, t.ID); {
	case err != nil:
		return err
	case dstate == "sent":
		return nil
	case dstate == "sending":
		return errors.New("a payment was claimed but the QR send is uncertain; check the buyer's chat")
	}
	if s == nil {
		p, err := m.portalFor(ctx, t.UserID)
		if err != nil {
			return err
		}
		s = m.newSale(t.Date, t.Meal, t.EndsAt)
		s.extra = t.Extra
		// Binds to the account the task started with.
		s.accountHash = t.AccountHash
		if err := s.usePortal(ctx, p, m.cfg.VegOnly); err != nil {
			return err
		}
	}
	s.send, s.sendPaid = gate.send, gate.sendPaid
	s.muted = gate.muted
	s.event = m.saleEvents(t.ID)
	j := &taskJournal{st: m.st, t: t, syncHot: func() { m.syncPoolPause(t) }}
	settings, err := taskSellSettings(m.cfg)
	if err != nil {
		return err
	}
	// Autopilot takes screenshots too when they count: with a UPI QR
	// they're how most buyers pay. Check your UPI app after.
	s.acceptImages = settings.AcceptPaymentImages
	s.upi = settings.UPI
	s.reader, s.payeeName = screenshotReader(), settings.PayeeName
	s.assumeUnreadable = settings.AcceptUnreadablePayments && !t.Autopilot
	// Autopilot has nobody to ask about a WhatsApp Pay payment with no
	// readable amount, and it is almost always a real payment, so it sends
	// the QR and Home asks you to check your UPI app.
	s.assumeTruncated = settings.AcceptTruncatedPayments || t.Autopilot
	queue := newOfferQueue()
	rt.queue.Store(queue)
	s.joined = queue
	if t.Extra != "" && s.portal != nil {
		s.extraCapacity = func(checkCtx context.Context) error {
			m.extrasMu.Lock()
			defer m.extrasMu.Unlock()
			canonical, total, availed, _, available, usage, err := m.verifyExtraCapacity(checkCtx, s.portal, t.Date, baseMeal(t.Meal), t.Extra, t.Meal, true, false, false)
			if err != nil {
				return err
			}
			if available < 1 {
				return fmt.Errorf("%w: no %s left available to sell (%d registered, %d availed, %d sold, %d armed)",
					errExtraUnavailable, canonical, total, availed, usage.Sold, usage.Armed)
			}
			return nil
		}
		s.armGuard = m.extraArmGuard(s.portal, t.Date, t.Meal, t.Extra)
		s.claimGuard = m.extraClaimGuard(s.portal, t.Date, t.Meal, t.Extra)
		s.refund = func(ctx context.Context, buyer types.JID, amount, reason string) {
			m.log.Warn("payment not honoured", "task", t.ID, "buyer", buyer, "amount", amount, "reason", reason)
			if err := m.st.RefundSellTaskBuyer(ctx, t.ID, buyer.String(), amount, reason); err != nil {
				m.log.Error("could not record the payment to refund", "task", t.ID, "err", err)
			}
			m.event(ctx, store.SellEvent{TaskID: t.ID, Peer: buyer.String(), Kind: store.EventParked, N: paise(amount), Text: reason})
		}
	}
	if t.Extra == "" {
		portalRows := sync.OnceValue(func() []portal.ExtraRegistration {
			ep, ok := s.portal.(extrasPortal)
			if !ok {
				return nil
			}
			// Pass t.Meal (preserving #fN for friend slots) so proxyPortal
			// reads the friend's saved extras rather than the seller's own.
			rows, err := ep.ExtraRegistrations(ctx, t.Date, t.Meal)
			if err != nil {
				m.log.Warn("could not read extra registrations; posting the offer without extras", "err", err)
				return nil
			}
			return rows
		})
		s.extras = func() []string {
			rows := portalRows()
			if len(rows) == 0 {
				return nil
			}
			if store.IsFriendSlot(t.Meal) {
				return offerExtras(rows, s.mess)
			}
			allocated, err := m.st.AllocatedExtras(ctx, t.Date, baseMeal(t.Meal))
			if err != nil {
				m.log.Warn("could not read allocated extra slots; posting the offer without extras", "err", err)
				return nil
			}
			return offerExtrasRemaining(rows, s.mess, allocated, m.cfg.Location())
		}
	}
	queue.join = func(peer, chat types.JID) bool {
		if gate.turnsAway(ctx, peer, chat) {
			logSavedSkip(m.log, peer, "task", t.ID)
			return false
		}
		added, err := m.st.AddSellTaskBuyer(ctx, t.ID, peer.String(), chat.String(), time.Now())
		if err != nil {
			m.log.Error("record sell task buyer", "task", t.ID, "err", err)
		}
		if added {
			m.event(ctx, store.SellEvent{TaskID: t.ID, Peer: peer.String(), Kind: store.EventJoined})
		}
		return added
	}
	var n *negotiation
	if negotiates(t) {
		n = newNegotiation(ctx, m, t, s, gate, queue)
		rt.neg.Store(n)
		queue.opening = func(peer types.JID, price int) bool {
			if err := m.st.SetBuyPostAsk(ctx, t.ID, peer.String(), int64(price)*100); err != nil {
				m.log.Warn("could not save buy post price", "task", t.ID, "err", err)
				return false
			}
			n.mu.Lock()
			n.sessionLocked(peer).hs.ask = price
			n.mu.Unlock()
			return true
		}

		// A range edit made while the task was starting reached the store
		// but not n.
		if err := n.refreshRange(ctx); err != nil {
			return err
		}
	}
	m.acceptAdded(t, gate, queue)
	resume, err := m.restore(ctx, t, queue, gate, n)
	if err != nil {
		return err
	}
	if resume != nil {
		rt.holding.Store(true)
	}
	if n == nil {
		s.holding = func(on bool) {
			if rt.holding.Swap(on) != on {
				m.syncPoolPause(t)
			}
		}
	}
	offers, err := m.st.SellTaskOffers(ctx, t.ID)
	if err != nil {
		return err
	}
	posting := watchGroupOffer(ctx, m.conn, queue)
	defer posting.close()
	posting.adoptReplies(m.adopter(t))
	claimed := map[string]bool{}
	for _, o := range offers {
		claimed[o.Group] = true
		group, err := types.ParseJID(o.Group)
		if err != nil {
			continue
		}
		// A failed send may still have reached the group, so replies to
		// it count, as they did before the restart.
		posting.watch(postedOffer{Chat: group, ID: o.ID, At: o.PostedAt})
	}
	// Only the task leading its pool posts and takes replies; the others
	// wait their turn (see pool.go). The post sync stops when the meal
	// sells.
	syncCtx, stopSync := context.WithCancel(ctx)
	defer stopSync()
	lead := func() error {
		copies, err := m.poolCopies(ctx, t)
		if err != nil {
			return err
		}
		for _, c := range copies {
			if c.TaskID == t.ID {
				continue
			}
			group, err := types.ParseJID(c.Group)
			if err != nil {
				continue
			}
			posting.watch(postedOffer{Chat: group, ID: c.ID, At: c.PostedAt})
			if c.RevokedAt.IsZero() {
				claimed[c.Group] = true
			}
		}
		if settings.AcceptPlainDMs {
			posting.acceptPlainDMs(newPlainDMsForExtra(m.cfg, m.st, m.log.With("task", t.ID), s.mess, s.diet, baseMeal(t.Meal), t.Extra, ""))
		}
		if err := m.postCopies(ctx, syncCtx, t, s, rt, posting, settings, claimed, resume != nil && !resume.handedOff); err != nil {
			return err
		}
		// The pool has one stream of buyers, including people with buy
		// posts. Only its leader approaches them.
		if m.buyPostsWanted(t) {
			go m.messageBuyPosts(syncCtx, t, s, gate, queue)
		}
		return nil
	}
	m.mu.Lock()
	rt.startLead = func() {
		m.log.Info("this task now leads its pool and posts for it", "task", t.ID)
		go func() {
			if err := lead(); err != nil {
				m.log.Warn("could not post for the pool", "task", t.ID, "err", err)
			}
		}()
	}
	m.mu.Unlock()
	if resume == nil {
		listening()
	}
	leads, err := m.leads(ctx, t)
	if err != nil {
		return err
	}
	if leads && rt.leading.CompareAndSwap(false, true) {
		if err := lead(); err != nil {
			return err
		}
	} else if !leads {
		m.log.Info("pooled with an older task selling the same meal; it posts for both", "task", t.ID)
	}
	if resume != nil {
		resume.listening = listening
	}
	s.sold = func() {
		stopSync()
		posting.stop()
		if m.coord != nil {
			hasMates := false
			if pooled(t) {
				if p, err := m.pool(context.WithoutCancel(ctx), t.ID); err == nil && len(p.mates(t.ID)) > 0 {
					hasMates = true
				}
			}
			if !hasMates {
				m.coord.Unregister(coordKey{UserID: t.UserID, TaskID: t.ID}, true)
			}
		}
	}
	var detail string
	if t.Handoff == string(config.HandoffOnReply) || t.Handoff == string(config.HandoffOnAgreement) {
		// A negotiating task that hands off on agreement stays active while
		// the buyer holds the handoff, with other negotiations and outreach
		// paused, so MarkSold can still close the sale cleanly and tell
		// waiting buyers it sold.
		s.holdHandoff = n != nil && t.Handoff == string(config.HandoffOnAgreement)
		s.handoff = func(ctx context.Context, buyer types.JID, d store.Delivery, others []types.JID) error {
			if !s.holdHandoff {
				stopSync()
				posting.stop()
				if m.coord != nil {
					hasMates := false
					if pooled(t) {
						if p, err := m.pool(context.WithoutCancel(ctx), t.ID); err == nil && len(p.mates(t.ID)) > 0 {
							hasMates = true
						}
					}
					if !hasMates {
						m.coord.Unregister(coordKey{UserID: t.UserID, TaskID: t.ID}, true)
					}
				}
			}
			var err error
			detail, err = m.handOff(ctx, t, buyer, d, queue.name(buyer), others)
			return err
		}
	}
	if n != nil {
		err = m.sellNegotiated(ctx, n, s, j, resume)
	} else {
		if pooled(t) {
			s.keep = func(ctx context.Context, buyers []types.JID) []types.JID {
				moved := m.passOn(ctx, t)
				return slices.DeleteFunc(buyers, func(b types.JID) bool { return moved[b.String()] })
			}
		}
		err = s.sellToQueue(ctx, context.WithoutCancel(ctx), queue, j, 0, resume)
	}
	if errors.Is(err, errHandedOff) {
		return handedOffError{detail: detail}
	}
	return err
}

// postCopies posts the offer to every [sell] group that has no copy from
// this task yet, post_gap apart, in the background, then keeps the copies
// in view with reposts. When no copy went out before, it waits for the
// first one and fails if none posts.
func (m *sellManager) postCopies(ctx, syncCtx context.Context, t store.SellTask, s *sale, rt *runningTask, posting *groupOffer, settings sellSettings, claimed map[string]bool, resumeHot bool) error {
	gate := rt.gate
	first := len(claimed) == 0
	var groups []offerTarget
	var listed bool
	var listMu sync.Mutex
	// targets are the [sell] groups we're in, listed once. The reposter
	// and ResendOffer call it from their own goroutines.
	targets := func(ctx context.Context) ([]offerTarget, error) {
		listMu.Lock()
		defer listMu.Unlock()
		if listed {
			return groups, nil
		}
		joined, err := m.conn.GetJoinedGroups(ctx)
		if err != nil {
			return nil, err
		}
		for _, g := range settings.Groups {
			target, err := pickGroup(joined, g)
			if err != nil {
				m.log.Warn("not posting the offer to this group", "task", t.ID, "group", g, "err", err)
				continue
			}
			groups = append(groups, target)
		}
		listed = true
		return groups, nil
	}
	extras := func() []string {
		if t.Extra != "" || s.extras == nil {
			return nil
		}
		if settings.MentionExtras || store.IsFriendSlot(t.Meal) {
			return s.extras()
		}
		return nil
	}
	key := coordKey{UserID: t.UserID, TaskID: t.ID}
	coordinated := m.coord != nil && s.mess != ""
	registerCoord := func(groupJIDs []string, freshSet map[string]bool) {
		if !coordinated {
			return
		}
		already := map[string]time.Time{}
		detectedVar, hasDetectedVar := 0, false
		var latestTextAt time.Time
		if existing, err := m.poolCopies(ctx, t); err == nil {
			for _, c := range existing {
				if c.State == store.OfferPosted && c.RevokedAt.IsZero() {
					if c.PostedAt.After(already[c.Group]) {
						already[c.Group] = c.PostedAt
					}
					if c.Text != "" && (!hasDetectedVar || c.PostedAt.After(latestTextAt)) {
						if v, ok := detectOfferVariant(c.Text); ok {
							detectedVar, hasDetectedVar, latestTextAt = v, true, c.PostedAt
						}
					}
				}
			}
		}
		if len(groupJIDs) == 0 {
			for g := range already {
				groupJIDs = append(groupJIDs, g)
			}
		}
		if len(groupJIDs) == 0 {
			return
		}
		alreadyFailed := map[string]bool{}
		for _, g := range groupJIDs {
			if _, posted := already[g]; !posted && !freshSet[g] {
				alreadyFailed[g] = true
			}
		}
		minP, maxP := t.MinPaise, t.MaxPaise
		if pooled(t) {
			if p, err := m.pool(ctx, t.ID); err == nil && len(p.active) > 0 {
				minP, maxP = poolPrices(p.active)
			}
		}
		extra := strings.ToLower(strings.TrimSpace(t.Extra))
		diet := s.diet
		if extra != "" {
			diet = ""
		}
		m.coord.Register(ctx, coordTask{
			Key:           key,
			Bucket:        coordBucket{Date: t.Date, Meal: baseMeal(t.Meal), Mess: s.mess, Diet: diet, Extra: extra},
			MinPaise:      minP,
			MaxPaise:      maxP,
			ShowPrice:     settings.ShowPrice,
			EndsAt:        t.EndsAt,
			CreatedAt:     t.CreatedAt,
			Groups:        groupJIDs,
			AlreadyPosted: already,
			AlreadyFailed: alreadyFailed,
			Hot:           resumeHot,
			Variant:       detectedVar,
			HasVariant:    hasDetectedVar,
		})
		// A resumed handoff or a reserved pool counts as hot too.
		m.syncPoolPause(t)
	}
	// Each copy shows the opening price and the pool's count as they are
	// now, after any range edit.
	text := func() string {
		price, count := m.offerShows(ctx, t)
		variant := 0
		if coordinated {
			variant = m.coord.OfferVariant(key)
		}
		return offerText(offerDetails{Mess: s.mess, Diet: s.diet, Meal: t.Meal, Extra: t.Extra, Price: rupees(store.FormatPaise(price)),
			ShowPrice: settings.ShowPrice, Day: offerDay(m.cfg, t.Date), Extras: extras(), Count: count, Variant: variant})
	}
	send := m.taskCopy(t, gate, text)
	record := func(p postedOffer) {
		writeCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), reactWriteTimeout)
		defer stop()
		recordOffers(writeCtx, m.st, m.own, m.log, t.Date, t.Meal, []postedOffer{p})
	}
	m.acceptResend(ctx, t, gate, posting, targets, send, record)
	startSync := sync.OnceFunc(func() { go m.syncCopies(syncCtx, t, gate, text, rt.kicks) })
	keepInView := func(afterFirst bool) {
		r := &reposter{
			log: m.log.With("task", t.ID), st: m.st, live: m.repostRules, end: t.EndsAt, gap: settings.PostGap,
			groups: targets,
			copies: func(ctx context.Context) ([]repost.Copy, error) {
				copies, err := m.poolCopies(ctx, t)
				return repostCopies(copies), err
			},
			send: send, record: record,
			room:   func() bool { return m.limits.left(t.ID) > repostReserve },
			paused: func() bool { return m.poolReserved(t) },
		}
		if coordinated {
			r.canRepost = func(groupJID string) bool { return m.coord.CanRepost(key, groupJID) }
			r.onReposted = func(groupJID string, at time.Time) { m.coord.NotePosted(key, groupJID, at) }
			r.onRepostFailed = func(groupJID string) { m.coord.NotePostFailed(key, groupJID) }
			r.onRepostCancel = func(groupJID string) { m.coord.ReleaseInFlight(key, groupJID) }
		}
		posting.keepInViewAfter(ctx, r, afterFirst)
	}
	if !m.connected(30 * time.Second) {
		if first {
			return errors.New("WhatsApp is not connected; the offer was not posted")
		}
		m.log.Warn("WhatsApp is not connected; posting no further copies for now", "task", t.ID)
		registerCoord(nil, nil)
		startSync()
		keepInView(false)
		return nil
	}
	all, err := targets(ctx)
	if err != nil {
		if first {
			return err
		}
		m.log.Warn("could not list groups; posting no further copies for now", "task", t.ID, "err", err)
		registerCoord(nil, nil)
		startSync()
		keepInView(false)
		return nil
	}
	var fresh []offerTarget
	freshSet := map[string]bool{}
	groupJIDs := make([]string, 0, len(all))
	for _, target := range all {
		jid := target.JID.String()
		groupJIDs = append(groupJIDs, jid)
		if !claimed[jid] {
			fresh = append(fresh, target)
			freshSet[jid] = true
		}
	}
	registerCoord(groupJIDs, freshSet)
	startSync()
	if len(fresh) == 0 {
		if first {
			return errors.New("the offer could not be posted in any group")
		}
		keepInView(false)
		return nil
	}
	posting.waitUnreserved = func(ctx context.Context) error { return m.waitUnreserved(ctx, t) }
	posting.reserved = func() bool { return m.poolReserved(t) }
	if coordinated {
		if !first {
			// Resumed tasks already have live copies: let the reposter run
			// immediately without waiting for newly queued groups to post.
			posting.firstOnce.Do(func() { close(posting.firstPosted) })
		}
		var onAllFailed func(error)
		if first {
			onAllFailed = func(err error) {
				if !posting.queue.joined() {
					rt.cancel(allPostsFailedError{err: err})
				}
			}
		}
		posting.postCoordinated(syncCtx, m.log, fresh, settings.PostGap, send, record, m.coord, key, onAllFailed)
		keepInView(true)
		return nil
	}
	var delay time.Duration
	if !first {
		delay = settings.PostGap
	}
	posting.post(ctx, m.log, fresh, delay, settings.PostGap, send, record)
	keepInView(false)
	if !first {
		return nil
	}
	if err := posting.waitPosted(); err != nil {
		return fmt.Errorf("the offer could not be posted in any group: %w", err)
	}
	return nil
}

// taskCopy claims each copy in the store before the gate sends it, so a
// restart never posts to the same group twice. seq numbers the copy among
// the pool's copies in the group; the task claims it under its own number.
func (m *sellManager) taskCopy(t store.SellTask, gate *taskGate, text func() string) sendCopy {
	return func(ctx context.Context, o *groupOffer, g offerTarget, seq int) (postedOffer, error) {
		p := postedOffer{Chat: g.JID, GroupName: g.Name, ID: m.conn.GenerateMessageID(), At: time.Now().Truncate(time.Second), Text: text()}
		copies, err := m.poolCopies(ctx, t)
		if err != nil {
			return p, err
		}
		own := seq
		for _, c := range copies {
			if c.Group == g.JID.String() && c.TaskID != t.ID {
				own--
			}
		}
		if err := m.st.ClaimOfferPost(ctx, t.ID, g.JID.String(), p.ID, own, p.At); err != nil {
			return p, err
		}
		if err := m.st.SetOfferText(ctx, t.ID, p.ID, p.Text); err != nil {
			m.log.Warn("could not record the offer's text", "task", t.ID, "err", err)
		}
		o.watch(p)
		resp, err := gate.send(ctx, g.JID, &waE2E.Message{Conversation: proto.String(p.Text)}, whatsmeow.SendRequestExtra{ID: p.ID})
		// The copy's state must be written even if posting stopped mid-send.
		stateCtx := context.WithoutCancel(ctx)
		if err != nil {
			// It may still have reached WhatsApp, so replies keep counting,
			// but it is never sent again.
			if serr := m.st.SetOfferFailed(stateCtx, t.ID, p.ID, err.Error()); serr != nil {
				m.log.Warn("could not record the failed offer post", "task", t.ID, "err", serr)
			}
			m.event(stateCtx, store.SellEvent{TaskID: t.ID, Peer: g.JID.String(), Kind: store.EventPostFailed, Text: err.Error()})
			return p, fmt.Errorf("group offer send failed or is uncertain: %w", err)
		}
		if err := m.st.SetOfferState(stateCtx, t.ID, p.ID, store.OfferPosted); err != nil {
			m.log.Warn("could not record the offer post", "task", t.ID, "err", err)
		}
		p.At = firstTime(resp.Timestamp, p.At)
		if err := m.st.RecordCoordinatedPost(stateCtx, g.JID.String(), p.ID, t.UserID, p.At); err != nil {
			m.log.Warn("could not record coordinated post", "task", t.ID, "err", err)
		}
		m.event(stateCtx, store.SellEvent{TaskID: t.ID, Peer: g.JID.String(), Kind: store.EventPosted})
		m.log.Info("sell task offer posted", "task", t.ID, "group", g.Name, "offer_id", p.ID, "copy", own)
		return p, nil
	}
}

// handOff records that the task hands buyer to you and returns what
// sell_task_status shows about it. The bot has sent the buyer nothing.
func (m *sellManager) handOff(ctx context.Context, t store.SellTask, buyer types.JID, d store.Delivery, name string, others []types.JID) (string, error) {
	if err := m.st.HandOffTaskDelivery(ctx, t.ID, d, name); err != nil {
		return "", err
	}
	if _, err := m.st.MoveSellTaskBuyerFrom(ctx, t.ID, buyer.String(), []string{store.BuyerQueued, store.BuyerAgreed}, store.BuyerHandedOff); err != nil {
		m.log.Warn("could not record the handed-off buyer", "task", t.ID, "err", err)
	}
	who := buyer.String()
	if buyer.Server == types.DefaultUserServer {
		who = "+" + buyer.User
	}
	if name != "" {
		who = name + " (" + who + ")"
	}
	detail := fmt.Sprintf("handed the chat with %s to you; the bot sent them nothing. The offer asked INR %s.", who, d.Amount)
	if t.Handoff == string(config.HandoffOnAgreement) {
		detail = fmt.Sprintf("handed the chat with %s to you. %s", who, describeAgreement(d.Amount))
	}
	if len(others) > 0 {
		detail += fmt.Sprintf(" %d other buyer(s) replied too.", len(others))
	}
	m.log.Info("sell task handed the sale to you", "task", t.ID, "buyer", d.Peer, "name", name, "asked", d.Amount)
	m.event(ctx, store.SellEvent{TaskID: t.ID, Peer: buyer.String(), Kind: store.EventHandedOff, N: paise(d.Amount), Text: detail})
	return detail, nil
}

// restore rebuilds the queue from the store and finds a buyer whose turn
// was under way. A buyer whose prompt was claimed is never prompted again.
// With n, buyers who were negotiating or waiting to pay get their sessions
// back. A queued buyer the buyers setting now turns away is skipped.
func (m *sellManager) restore(ctx context.Context, t store.SellTask, queue *offerQueue, gate *taskGate, n *negotiation) (*resumedTurn, error) {
	buyers, err := m.st.SellTaskBuyers(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	d, dstate, err := m.st.TaskDelivery(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	var resume *resumedTurn
	for _, b := range buyers {
		peer, err := types.ParseJID(b.Peer)
		if err != nil {
			continue
		}
		switch b.State {
		case store.BuyerMoved:
			// Passed to another task in the pool; theirs now.
			continue
		case store.BuyerQueued:
			alt, _ := types.ParseJID(b.Alt)
			if !gate.turnsAway(ctx, peer, alt) {
				if n != nil && b.Ask > 0 {
					n.mu.Lock()
					n.sessionLocked(peer).hs = haggleFromStore(b.Negotiation, n.h.max)
					n.mu.Unlock()
				}
				queue.restore(peer, true)
				continue
			}
			logSavedSkip(m.log, peer, "task", t.ID)
			if _, err := m.st.MoveSellTaskBuyer(ctx, t.ID, b.Peer, store.BuyerQueued, store.BuyerSkipped, "", time.Time{}); err != nil {
				return nil, err
			}
		case store.BuyerOffered:
			if d != nil && d.Peer == b.Peer && d.Amount == b.Amount {
				// A payment sent while run was down arrives once it
				// reconnects, maybe after the buyer's deadline. Give them
				// a short grace period; nobody else has been asked yet.
				payUntil := b.PayUntil
				if grace := time.Now().Add(resumeGrace).Truncate(time.Second); payUntil.Before(grace) {
					payUntil = grace
				}
				resume = &resumedTurn{buyer: peer, d: *d, payUntil: payUntil}
				d = nil
				if n != nil {
					n.restoreBuyer(b, true)
				}
			} else if _, err := m.st.MoveSellTaskBuyer(ctx, t.ID, b.Peer, store.BuyerOffered, store.BuyerTimedOut, "", time.Time{}); err != nil {
				return nil, err
			} else if n != nil {
				n.restoreBuyer(b, false) // ended, with their haggle
			}
		case store.BuyerHandedOff:
			// A task that keeps selling after a handoff: the buyer still
			// holds it.
			if n != nil && d != nil && dstate == "handed_off" && d.Peer == b.Peer {
				resume = &resumedTurn{buyer: peer, d: *d, handedOff: true}
				d = nil
				n.restoreBuyer(b, true)
			}
		case store.BuyerNegotiating, store.BuyerAgreed, store.BuyerTimedOut:
			// A timed-out buyer comes back ended, ready to be revived by
			// a late reply.
			if n != nil {
				n.restoreBuyer(b, false)
			}
		}
		queue.restore(peer, false)
	}
	// Armed for a buyer who was never prompted: drop the reservation and
	// let them take their turn from the queue.
	if d != nil && dstate == "armed" {
		if err := m.st.ReleaseUnpaidDelivery(ctx, *d); err != nil {
			return nil, err
		}
	}
	return resume, nil
}

// taskJournal persists a task's queue so restarts don't repeat sends.
type taskJournal struct {
	st *store.Store
	t  store.SellTask
	// syncHot, when set, recomputes the pool's reserved state, which marks
	// its coordinator entry hot or not.
	syncHot func()
}

// price is the task's max price as it is now, after any range edit: a task
// that doesn't negotiate asks it of every buyer. A negotiating task uses
// negotiatedJournal instead.
func (j *taskJournal) price(ctx context.Context, buyer types.JID) (string, error) {
	if j.muted(ctx, buyer) {
		return "", errBuyerMuted
	}
	t, err := j.st.GetSellTask(ctx, j.t.ID)
	if err != nil || t == nil {
		return "", errors.Join(err, errors.New("sell task is gone"))
	}
	if t.MaxPaise < t.MinPaise {
		return "", fmt.Errorf("INR %s is below the floor of INR %s", store.FormatPaise(t.MaxPaise), store.FormatPaise(t.MinPaise))
	}
	return store.FormatPaise(t.MaxPaise), nil
}

func (j *taskJournal) arm(ctx context.Context, d store.Delivery) (time.Time, error) {
	at, err := j.st.ArmTaskDelivery(ctx, j.t.ID, d)
	if err == nil && j.syncHot != nil {
		j.syncHot()
	}
	return at, err
}

func (j *taskJournal) prompting(ctx context.Context, buyer types.JID, amount string, payUntil time.Time) (bool, error) {
	ok, err := j.st.MoveSellTaskBuyer(ctx, j.t.ID, buyer.String(), store.BuyerQueued, store.BuyerOffered, amount, payUntil)
	if err == nil && !ok {
		err = errors.New("buyer was already prompted, or the task ended")
	}
	return ok, err
}

// clearHotIfIdle lets the pool post again once no meal in it is reserved.
func (j *taskJournal) clearHotIfIdle(ctx context.Context) {
	if j.syncHot != nil {
		j.syncHot()
	}
}

func (j *taskJournal) turnEnded(ctx context.Context, buyer types.JID, state string) error {
	from := store.BuyerOffered
	if state == store.BuyerSkipped {
		from = store.BuyerQueued
	}
	_, err := j.st.MoveSellTaskBuyer(ctx, j.t.ID, buyer.String(), from, state, "", time.Time{})
	if err == nil && from == store.BuyerOffered {
		j.clearHotIfIdle(ctx)
	}
	return err
}

func (j *taskJournal) claimLine(ctx context.Context, buyer types.JID, kind string) (bool, error) {
	return j.st.ClaimBuyerLine(ctx, j.t.ID, buyer.String(), kind)
}

// tellingSold claims "sorry sold" for a buyer still in the running. A
// muted buyer is never claimed.
func (j *taskJournal) tellingSold(ctx context.Context, buyer types.JID) (bool, error) {
	return j.st.ClaimSoldNotice(ctx, j.t.ID, buyer.String())
}

// taskGate is the only way a task sends. It checks the rules on every
// message, whatever the sale engine or a future negotiator asks for.
type taskGate struct {
	m      *sellManager
	id     int64
	active atomic.Bool
}

func (g *taskGate) send(ctx context.Context, to types.JID, msg *waE2E.Message, extra ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
	return g.deliver(ctx, false, to, msg, extra...)
}

// sendPaid sends the QR for a payment claimed while the task was active.
// It skips only the active check: a buyer who paid gets the QR even if the
// task was cancelled a moment later.
func (g *taskGate) sendPaid(ctx context.Context, to types.JID, msg *waE2E.Message, extra ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
	if msg.GetImageMessage() == nil {
		return whatsmeow.SendResponse{}, errors.New("only the meal QR can be sent after a payment")
	}
	d, state, err := g.m.st.TaskDelivery(ctx, g.id)
	if err != nil {
		return whatsmeow.SendResponse{}, err
	}
	if d == nil || state != "sending" {
		return whatsmeow.SendResponse{}, errors.New("no claimed payment for this task")
	}
	return g.deliver(ctx, true, to, msg, extra...)
}

// sendSold tells one of the task's buyers that the meal sold. Like
// sendPaid it skips the active check, and only after the task sold the
// meal; the message must be a sold line (see isSold).
func (g *taskGate) sendSold(ctx context.Context, to types.JID, msg *waE2E.Message, extra ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
	if !isSold(g.m.cfg, msg.GetConversation()) {
		return whatsmeow.SendResponse{}, errors.New("an ended task may only say the meal sold")
	}
	t, err := g.m.st.GetSellTask(ctx, g.id)
	if err != nil {
		return whatsmeow.SendResponse{}, err
	}
	_, state, err := g.m.st.TaskDelivery(ctx, g.id)
	if err != nil {
		return whatsmeow.SendResponse{}, err
	}
	if t == nil || (t.State != store.TaskSold && state != "sent") {
		return whatsmeow.SendResponse{}, errors.New("the task did not sell the meal")
	}
	if err := g.allowed(ctx, to, extra); err != nil {
		return whatsmeow.SendResponse{}, err
	}
	if g.turnsAway(ctx, to) {
		return whatsmeow.SendResponse{}, errSavedContact
	}
	if err := g.m.limits.wait(ctx, g.id); err != nil {
		return whatsmeow.SendResponse{}, err
	}
	return g.m.send(ctx, to, msg, extra...)
}

// react sends a ✅ to one of the meal's recorded offer posts. Like sendPaid
// it skips the active check, but only once the task's QR went out.
func (g *taskGate) react(ctx context.Context, chat types.JID, target, emoji string) (string, time.Time, error) {
	d, state, err := g.m.st.TaskDelivery(ctx, g.id)
	if err != nil {
		return "", time.Time{}, err
	}
	if d == nil || state != "sent" {
		return "", time.Time{}, errors.New("a task reacts to offer posts only after its QR went out")
	}
	posts, err := g.m.st.OfferPosts(ctx, d.Date, d.Meal)
	if err != nil {
		return "", time.Time{}, err
	}
	known := false
	for _, p := range posts {
		known = known || (p.Chat == chat.String() && p.ID == target)
	}
	if !known {
		return "", time.Time{}, errors.New("not one of this meal's recorded offer posts")
	}
	// No rate limit: there is one reaction per recorded post, after the
	// sale, and waiting behind the sale's own sends could time them out.
	// An empty sender marks the target as our own message.
	resp, err := g.m.send(ctx, chat, g.m.conn.BuildReaction(chat, types.EmptyJID, target, emoji))
	return resp.ID, resp.Timestamp, err
}

// turnsAway is the [sell] buyers check for this task. Every way a buyer
// joins the queue calls it, and so does every DM the task sends.
func (g *taskGate) turnsAway(ctx context.Context, peers ...types.JID) bool {
	return turnsAway(ctx, g.m.conn, g.m.cfg.Live().Sell.Buyers, peers...)
}

func (g *taskGate) deliver(ctx context.Context, paid bool, to types.JID, msg *waE2E.Message, extra ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
	if !paid && !g.active.Load() {
		return whatsmeow.SendResponse{}, errTaskInactive
	}
	if err := g.allowed(ctx, to, extra); err != nil {
		return whatsmeow.SendResponse{}, err
	}
	// A buyer who already paid gets the QR, even if the setting changed
	// across a restart during their turn.
	if !paid && to.Server != types.GroupServer && g.turnsAway(ctx, to) {
		return whatsmeow.SendResponse{}, errSavedContact
	}
	// A muted buyer receives no task messages.
	if to.Server != types.GroupServer && g.muted(ctx, to) {
		return whatsmeow.SendResponse{}, errBuyerMuted
	}
	if err := g.m.limits.wait(ctx, g.id); err != nil {
		return whatsmeow.SendResponse{}, err
	}
	if !paid && !g.active.Load() {
		return whatsmeow.SendResponse{}, errTaskInactive
	}
	if to.Server == types.GroupServer {
		// A cancel must not abort a group post halfway: whatsmeow may
		// have sent it to some members already, and a revoke needs to
		// know it went out. The post finishes or times out, and a
		// cancelled task revokes it with the rest.
		sendCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), groupPostTimeout)
		defer stop()
		return g.m.send(sendCtx, to, msg, extra...)
	}
	if to.Server != types.GroupServer && g.muted(ctx, to) {
		return whatsmeow.SendResponse{}, errBuyerMuted
	}
	return g.m.send(ctx, to, msg, extra...)
}

// allowed lets a task post only the group offer it claimed, and message
// only the buyers its offer queued: people who replied privately to it, or
// DMed about it with [sell] accept_plain_dms on.
func (g *taskGate) allowed(ctx context.Context, to types.JID, extra []whatsmeow.SendRequestExtra) error {
	to = to.ToNonAD()
	if to.Server == types.GroupServer {
		if len(extra) != 1 || extra[0].ID == "" {
			return errors.New("a group message must be the task's claimed offer post")
		}
		ok, err := g.m.st.OfferClaimed(ctx, g.id, to.String(), extra[0].ID)
		if err == nil && !ok {
			err = errors.New("this group post was not claimed by the task, or already went out")
		}
		return err
	}
	if to.Server != types.DefaultUserServer && to.Server != types.HiddenUserServer {
		return errors.New("a task can only message a group or a person")
	}
	peers := []string{to.String()}
	if to.Server == types.HiddenUserServer {
		if pn := g.m.conn.PNForLID(ctx, to); !pn.IsEmpty() {
			peers = append(peers, pn.String())
		}
	}
	ok, err := g.m.st.IsSellTaskBuyer(ctx, g.id, peers...)
	if err == nil && !ok {
		err = errors.New("recipient did not reply to the task's offer")
	}
	return err
}

// sendLimits allows taskSendsPerMinute per task and globalSendsPerMinute
// in all, over a sliding minute, and taskSendCap per task in total.
type sendLimits struct {
	mu     sync.Mutex
	global []time.Time
	tasks  map[int64][]time.Time
	totals map[int64]int
}

func newSendLimits() *sendLimits {
	return &sendLimits{tasks: map[int64][]time.Time{}, totals: map[int64]int{}}
}

// wait blocks until both limits have room, then records one send.
func (l *sendLimits) wait(ctx context.Context, task int64) error {
	for {
		l.mu.Lock()
		if l.totals[task] >= taskSendCap {
			l.mu.Unlock()
			return fmt.Errorf("sell task reached its limit of %d messages", taskSendCap)
		}
		now := time.Now()
		l.global = recent(l.global, now)
		l.tasks[task] = recent(l.tasks[task], now)
		delay := max(room(l.global, globalSendsPerMinute, now), room(l.tasks[task], taskSendsPerMinute, now))
		if delay == 0 {
			l.global = append(l.global, now)
			l.tasks[task] = append(l.tasks[task], now)
			l.totals[task]++
			l.mu.Unlock()
			return nil
		}
		l.mu.Unlock()
		timer := time.NewTimer(delay)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		}
	}
}

// left is how many more messages the task may send in total.
func (l *sendLimits) left(task int64) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return taskSendCap - l.totals[task]
}

// recent drops sends older than a minute.
func recent(sent []time.Time, now time.Time) []time.Time {
	i := 0
	for i < len(sent) && !sent[i].After(now.Add(-time.Minute)) {
		i++
	}
	return sent[i:]
}

// room is how long until another send fits under limit.
func room(sent []time.Time, limit int, now time.Time) time.Duration {
	if len(sent) < limit {
		return 0
	}
	return sent[len(sent)-limit].Add(time.Minute).Sub(now)
}
