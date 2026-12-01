package main

import (
	"context"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"messwa/internal/accounts"
	"messwa/internal/dashboard"
	"messwa/internal/mcpserver"
	"messwa/internal/notify"
	"messwa/internal/store"
)

// How often the sell reminders re-read the sales ledger (which asks the mess
// portal) while a meal is due a reminder: sooner while one is waiting to go
// out, so a sale started meanwhile cancels it.
const (
	reminderRecheck     = 10 * time.Minute
	reminderRecheckSoon = 3 * time.Minute
)

// reminderFinder is dashboard.SellReminders, swapped out in tests.
type reminderFinder interface {
	Find(ctx context.Context, u *accounts.User, due map[string]bool) ([]notify.Reminder, error)
}

// sellNotices is one account's source of sell reminders and sold pushes for
// its notify.Dispatcher. Sales come from the database on every poll;
// reminders read the ledger only while a meal is in its reminder window.
type sellNotices struct {
	userID int64
	srv    *mcpserver.Server
	st     interface {
		AlertDeliveriesForItems(ctx context.Context, userID int64, channel string, itemIDs []string) (map[string]store.AlertDelivery, error)
		SentDeliveriesSince(ctx context.Context, since time.Time) ([]store.DeliveryRecord, error)
		SellTasks(ctx context.Context, since time.Time) ([]store.SellTask, error)
		SellTaskBuyers(ctx context.Context, id int64) ([]store.SellBuyer, error)
		SellTaskOffers(ctx context.Context, id int64) ([]store.SellOffer, error)
		PeerName(ctx context.Context, jids ...string) string
	}
	user   func(ctx context.Context) (*accounts.User, error)
	finder reminderFinder
	log    *slog.Logger

	mu       sync.Mutex
	found    []notify.Reminder
	foundAt  time.Time
	foundErr bool
	covered  map[string]bool // meals due when found was read
}

func newSellNotices(id int64, srv *mcpserver.Server, st *store.Store, acc *accounts.Accounts, log *slog.Logger) *sellNotices {
	return &sellNotices{
		userID: id,
		srv:    srv,
		st:     st,
		user:   func(ctx context.Context) (*accounts.User, error) { return acc.User(ctx, id) },
		finder: dashboard.NewSellReminders(srv.Config(), srv, acc),
		log:    log,
	}
}

// Invalidate clears the cached reminder list so the next poll re-checks
// the ledger (for example, after a sale starts or finishes).
func (s *sellNotices) Invalidate() {
	s.mu.Lock()
	s.foundAt = time.Time{}
	s.mu.Unlock()
}

// Notices is the notify.DispatcherConfig.Notices source.
func (s *sellNotices) Notices(ctx context.Context) ([]notify.Notice, error) {
	u, err := s.user(ctx)
	if err != nil || u == nil || !u.IsActive() {
		return nil, err
	}
	now := s.srv.Now()
	live := s.srv.Config().Live()
	var out []notify.Notice
	if live.Alerts.AllowsKind(notify.KindSold) {
		sold, err := s.sold(ctx, now)
		if err != nil {
			return nil, err
		}
		out = append(out, sold...)
		cards, err := s.liveCards(ctx, now)
		if err != nil {
			return nil, err
		}
		// Once a sale is in, its card says sold. A task can still read as
		// running for a moment after the sale, and a step sent then would
		// redraw the sold card on the same tag.
		done := map[string]bool{}
		for _, n := range sold {
			if n.Tag != "" {
				done[n.Tag] = true
			}
		}
		for _, c := range cards {
			if !done[c.Tag] {
				out = append(out, c)
			}
		}
	}
	if live.Sell.Nudge && live.Alerts.AllowsKind(notify.KindSellReminder) {
		out = append(out, s.reminders(ctx, u, now)...)
	}
	return out, nil
}

// sold words each meal the bot sold in the last little while. Sales you
// recorded yourself (mark sold) and friends' meals are left out.
func (s *sellNotices) sold(ctx context.Context, now time.Time) ([]notify.Notice, error) {
	ds, err := s.st.SentDeliveriesSince(ctx, now.Add(-notify.SoldFreshFor))
	if err != nil {
		return nil, err
	}
	live := s.srv.Config().Live()
	var out []notify.Notice
	for _, d := range ds {
		if live.HiddenMeal(d.Meal) || d.SentAt.IsZero() {
			continue
		}
		extra := store.IsExtraSlot(d.Meal) || d.Extra != ""
		if !extra && strings.Contains(d.Meal, "#") {
			continue // a friend's meal
		}
		n := notify.SoldNotice(soldSale(d, extra))
		if now.Before(n.Until) && !d.SentAt.After(now.Add(time.Minute)) {
			out = append(out, n)
		}
	}
	return out, nil
}

func soldSale(d store.DeliveryRecord, extra bool) notify.Sale {
	amount, _ := strconv.ParseFloat(d.Amount, 64)
	sl := notify.Sale{
		Date:       d.Date,
		Meal:       store.BaseMeal(d.Meal),
		Slot:       d.Meal,
		Amount:     amount,
		Buyer:      d.BuyerName,
		SentAt:     d.SentAt,
		Unverified: d.PaymentKind == store.PaidByImage,
		TaskID:     d.TaskID,
	}
	if extra {
		sl.Extra = d.Extra
		if sl.Extra == "" {
			sl.Extra = "extra"
		}
	}
	if strings.TrimSpace(sl.Buyer) == "" {
		sl.Buyer = buyerPhone(d.Peer, d.PeerAlt)
	}
	return sl
}

// buyerPhone is the buyer's number from a phone JID, or "".
func buyerPhone(jids ...string) string {
	for _, j := range jids {
		user, server, ok := strings.Cut(j, "@")
		if ok && server == "s.whatsapp.net" && user != "" {
			user, _, _ = strings.Cut(user, ":")
			return "+" + user
		}
	}
	return ""
}

// liveCards words the current step of each of your running sales, and of
// each that expired in the last little while. Every step of one sale shares
// a notification tag, so the phone shows one card that moves along; the
// sale itself comes from sold on the same tag.
func (s *sellNotices) liveCards(ctx context.Context, now time.Time) ([]notify.Notice, error) {
	// Pass zero since so a task created >24h before expiring (for example
	// scheduled the previous day) still emits its expired card.
	ts, err := s.st.SellTasks(ctx, time.Time{})
	if err != nil {
		return nil, err
	}
	live := s.srv.Config().Live()
	var out []notify.Notice
	for _, t := range ts {
		extra := store.IsExtraSlot(t.Meal) || t.Extra != ""
		if live.HiddenMeal(t.Meal) || (!extra && strings.Contains(t.Meal, "#")) {
			continue // a friend's meal
		}
		var ended bool
		switch t.State {
		case store.TaskActive:
		case store.TaskExpired:
			ended = true
			if t.EndedAt.IsZero() || now.Sub(t.EndedAt) >= notify.SoldFreshFor {
				continue
			}
		default:
			continue
		}
		c, ok, err := s.liveCard(ctx, t, ended, now)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, notify.LiveSaleNotice(c))
		}
	}
	return out, nil
}

// liveCard reads where one task stands. A task with no buyers and no post
// up yet has no card.
func (s *sellNotices) liveCard(ctx context.Context, t store.SellTask, ended bool, now time.Time) (notify.LiveSale, bool, error) {
	c := notify.LiveSale{
		TaskID: t.ID,
		Date:   t.Date,
		Meal:   store.BaseMeal(t.Meal),
		Slot:   t.Meal,
		Mess:   t.Mess,
		Ask:    float64(t.MaxPaise) / 100,
		Ends:   t.EndsAt,
	}
	if t.Extra != "" || store.IsExtraSlot(t.Meal) {
		c.Extra = t.Extra
		if c.Extra == "" {
			c.Extra = "extra"
		}
	}
	buyers, err := s.st.SellTaskBuyers(ctx, t.ID)
	if err != nil {
		return c, false, err
	}
	var payer *store.SellBuyer
	var best, lastPay int64
	var bestFrom *store.SellBuyer
	for i := range buyers {
		b := &buyers[i]
		if b.State == store.BuyerBought {
			return c, false, nil // sold; the sold notice has the card now
		}
		if !b.PayUntil.IsZero() && b.PayUntil.Unix() > lastPay {
			lastPay = b.PayUntil.Unix()
		}
		if b.Muted || buyerGone(b.State) {
			continue
		}
		if b.State == store.BuyerOffered && !b.PayUntil.IsZero() && !b.PayUntil.After(now) {
			continue // payment window elapsed; waiting on sell_task to mark timed out
		}
		c.Buyers++
		if b.State == store.BuyerOffered && b.PayUntil.After(now) && (payer == nil || b.PayUntil.After(payer.PayUntil)) {
			payer = b
		}
		offer := b.LastOffer
		if p, err := store.ParsePaise(b.Agreed); err == nil && p > offer {
			offer = p
		}
		if offer > best {
			best, bestFrom = offer, b
		}
	}
	c.HadBuyers = len(buyers) > 0
	// MoveSellTaskBuyer preserves pay_until on requeue, so lastPay advances
	// across payment-timeout rounds; including c.Buyers updates the card when
	// a buyer drops out without changing best.
	c.Round = strconv.Itoa(len(buyers)) + "." + strconv.Itoa(c.Buyers) + "." + strconv.FormatInt(lastPay, 10)
	c.Best = float64(best) / 100
	if bestFrom != nil {
		c.BestFrom = s.buyerLabel(ctx, bestFrom)
	}
	switch {
	case ended:
		if len(buyers) == 0 {
			offers, err := s.st.SellTaskOffers(ctx, t.ID)
			if err != nil {
				return c, false, err
			}
			posted := false
			for _, o := range offers {
				if o.State == store.OfferPosted {
					posted = true
					break
				}
			}
			if !posted {
				return c, false, nil // never posted and never had a buyer
			}
		}
		c.Step = notify.LiveExpired
		c.Ends = t.EndedAt
	case payer != nil:
		c.Step = notify.LivePaying
		p, _ := store.ParsePaise(payer.Amount)
		c.Paying = float64(p) / 100
		c.Payer = s.buyerLabel(ctx, payer)
		c.PayUntil = payer.PayUntil
	case c.Buyers > 0:
		c.Step = notify.LiveHaggling
	default:
		offers, err := s.st.SellTaskOffers(ctx, t.ID)
		if err != nil {
			return c, false, err
		}
		groups := map[string]bool{}
		for _, o := range offers {
			if o.State == store.OfferPosted && o.RevokedAt.IsZero() {
				groups[o.Group] = true
			}
		}
		if len(groups) == 0 {
			return c, false, nil
		}
		c.Step, c.Groups = notify.LivePosted, len(groups)
	}
	if loc := s.srv.Config().Location(); loc != nil {
		c.PayUntil = c.PayUntil.In(loc)
	}
	return c, true, nil
}

// buyerGone reports a buyer who is out of the running.
func buyerGone(state string) bool {
	switch state {
	case store.BuyerPassed, store.BuyerTimedOut, store.BuyerSkipped, store.BuyerToldSold, store.BuyerBought, store.BuyerMoved:
		return true
	}
	return false
}

// buyerLabel is the name you gave a buyer, their WhatsApp name, or their
// number.
func (s *sellNotices) buyerLabel(ctx context.Context, b *store.SellBuyer) string {
	if n := strings.TrimSpace(b.Name); n != "" {
		return n
	}
	if n := s.st.PeerName(ctx, b.Peer, b.Alt); n != "" {
		return n
	}
	return buyerPhone(b.Peer, b.Alt)
}

// reminders words the meals due a reminder now: from SellReminderLead
// before they start until shortly before they end.
func (s *sellNotices) reminders(ctx context.Context, u *accounts.User, now time.Time) []notify.Notice {
	sc := s.srv.Schedule()
	due := map[string]bool{}
	if sc.Current != nil && reminderDue(sc.Current.Start, sc.Current.End, now) {
		due[sc.Current.Date+"|"+sc.Current.Meal] = true
	}
	if sc.Next != nil && reminderDue(sc.Next.Start, sc.Next.End, now) {
		due[sc.Next.Date+"|"+sc.Next.Meal] = true
	}
	if len(due) == 0 {
		return nil
	}

	s.mu.Lock()
	found, foundAt, foundErr, covered := s.found, s.foundAt, s.foundErr, s.covered
	s.mu.Unlock()
	fresh := !foundAt.IsZero()
	if fresh {
		if foundErr {
			fresh = now.Sub(foundAt) < reminderRecheckSoon
		} else {
			for k := range due {
				if !covered[k] {
					fresh = false
					break
				}
			}
			if fresh {
				unsent, retryDue := s.deliveryState(ctx, found, now)
				if retryDue {
					fresh = false
				} else {
					every := reminderRecheck
					if unsent {
						every = reminderRecheckSoon
					}
					fresh = now.Sub(foundAt) < every
				}
			}
		}
	}
	if !fresh {
		rs, err := s.finder.Find(ctx, u, due)
		if err != nil {
			if ctx.Err() == nil {
				s.log.Warn("find meals to remind about", "user", s.userID, "err", err)
			}
			s.mu.Lock()
			s.found, s.foundAt, s.foundErr = nil, now, true
			s.mu.Unlock()
			return nil
		}
		found = rs
		s.mu.Lock()
		s.found, s.foundAt, s.foundErr, s.covered = rs, now, false, due
		s.mu.Unlock()
	}

	var out []notify.Notice
	for _, r := range found {
		if due[r.Date+"|"+r.Meal] && reminderDue(r.Start, r.End, now) {
			out = append(out, notify.SellReminderNotice(r, now))
		}
	}
	return out
}

// deliveryState reports whether any due reminder hasn't been sent on Web Push
// yet, and whether a failed reminder is due to retry now (which forces a fresh
// ledger check so a meal already dealt with isn't retried).
func (s *sellNotices) deliveryState(ctx context.Context, found []notify.Reminder, now time.Time) (unsent, retryDue bool) {
	var ids []string
	for _, r := range found {
		if reminderDue(r.Start, r.End, now) {
			ids = append(ids, notify.SellReminderNotice(r, now).ID)
		}
	}
	if len(ids) == 0 {
		return false, false
	}
	got, err := s.st.AlertDeliveriesForItems(ctx, s.userID, notify.ChannelWebPush, ids)
	if err != nil {
		return true, false
	}
	for _, id := range ids {
		rec, ok := got[id]
		exhausted := ok && rec.Status == store.AlertFailed && rec.Attempts >= notify.MaxFailedAttempts
		if (!ok || rec.Status != store.AlertSent) && !exhausted {
			unsent = true
		}
		if ok && rec.Status == store.AlertFailed && rec.Attempts < notify.MaxFailedAttempts && (rec.RetryAfter.IsZero() || !now.Before(rec.RetryAfter)) {
			retryDue = true
		}
	}
	return unsent, retryDue
}

func reminderDue(start, end, now time.Time) bool {
	return !now.Before(start.Add(-notify.SellReminderLead)) && now.Before(end.Add(-notify.ReminderCutoff))
}
