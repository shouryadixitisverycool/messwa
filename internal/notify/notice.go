package notify

import (
	"context"
	"errors"
	"time"

	"messwa/internal/store"
)

// Notice kinds. They go in alerts.kinds next to the attention kinds, but a
// notice is news, not something that needs you: it never shows on the
// attention banner or the badge, and it doesn't count toward
// alerts.max_per_hour.
const (
	KindSellReminder = "sell_reminder" // a registered meal nobody is selling is about to start
	KindSold         = "sold"          // the bot sold one of your meals
)

// Notice is one standalone push, such as a sell reminder or a sale.
type Notice struct {
	ID    string // stable per event; a notice goes out once per ID
	Kind  string // KindSellReminder or KindSold; a sale's live card is KindSold too
	Title string
	Body  string
	URL   string // relative to the dashboard
	// Until is when the notice stops being worth sending. A notice held
	// back by quiet hours past Until is dropped. Zero never expires.
	Until time.Time
	// Tag is the browser notification it replaces; ID when empty. A sale's
	// live card keeps one tag across its steps, so each step redraws the
	// same notification instead of adding one.
	Tag string
	// Quiet redraws without sound or vibration.
	Quiet bool
}

// NoticeSender is an optional interface a Channel implements to carry
// notices. Channels without it never get them.
type NoticeSender interface {
	SendNotice(ctx context.Context, userID int64, n Notice) error
}

// NoticeReady is an optional interface a NoticeSender can implement to skip
// loading notices when the user has no active delivery target (for example,
// zero subscribed push devices).
type NoticeReady interface {
	NoticeReady(ctx context.Context, userID int64) (bool, error)
}

// stepNotices sends the notices the source returns over every enabled
// channel that carries them, once per notice ID. Quiet hours hold a notice
// back until it expires; alerts.kinds turns each kind off.
func (d *Dispatcher) stepNotices(ctx context.Context, channels []Channel, now time.Time) {
	if d.notices == nil || d.cfgFn == nil || d.store == nil {
		return
	}
	cfg := d.cfgFn()
	if cfg == nil {
		return
	}
	localNow := now
	if loc := cfg.Location(); loc != nil {
		localNow = now.In(loc)
	}
	if cfg.Alerts.InQuietHours(localNow) {
		return
	}
	type target struct {
		name string
		tx   NoticeSender
	}
	var targets []target
	for _, ch := range channels {
		tx, ok := ch.(NoticeSender)
		if !ok || !ch.Enabled(cfg) {
			continue
		}
		if r, ok := ch.(NoticeReady); ok {
			ready, err := r.NoticeReady(ctx, d.userID)
			if err != nil {
				if ctx.Err() == nil {
					d.log.Warn("check notice channel readiness", "user", d.userID, "channel", ch.Name(), "err", err)
				}
				continue
			}
			if !ready {
				continue
			}
		}
		targets = append(targets, target{ch.Name(), tx})
	}
	if len(targets) == 0 {
		return
	}
	list, err := d.notices(ctx)
	if err != nil {
		if ctx.Err() == nil {
			d.log.Warn("load notices", "user", d.userID, "err", err)
		}
		return
	}
	var due []Notice
	current := map[string]bool{}
	for _, n := range list {
		if n.ID == "" || !cfg.Alerts.AllowsKind(n.Kind) || (!n.Until.IsZero() && !now.Before(n.Until)) {
			continue
		}
		current[n.ID] = true
		due = append(due, n)
	}

	d.mu.Lock()
	for _, m := range d.noticeSent {
		for id := range m {
			if !current[id] {
				delete(m, id)
			}
		}
	}
	d.mu.Unlock()
	if len(due) == 0 {
		return
	}
	ids := make([]string, len(due))
	for i, n := range due {
		ids[i] = n.ID
	}

	for _, t := range targets {
		delivered, err := d.store.AlertDeliveriesForItems(ctx, d.userID, t.name, ids)
		if err != nil {
			if ctx.Err() == nil {
				d.log.Warn("load notice deliveries", "user", d.userID, "channel", t.name, "err", err)
			}
			continue
		}
		d.mu.Lock()
		onlineSeq := d.onlineSeq[t.name]
		d.mu.Unlock()
		for _, n := range due {
			if ctx.Err() != nil {
				return
			}
			if !d.noticeEligible(t.name, n.ID, delivered, onlineSeq, now) {
				continue
			}
			sendCtx, cancel := context.WithTimeout(ctx, sendTimeout)
			err := t.tx.SendNotice(sendCtx, d.userID, n)
			cancel()
			if err != nil && ctx.Err() != nil {
				return
			}
			switch {
			case err == nil:
				d.markNotice(t.name, n.ID, 0)
				// RecordAlertOutcome, unlike RecordAlertSentBatch, adds no
				// alert_sends row, so notices leave the hourly cap alone.
				commitCtx, cancelCommit := context.WithTimeout(context.WithoutCancel(ctx), commitTimeout)
				recErr := d.store.RecordAlertOutcome(commitCtx, d.userID, t.name, []string{n.ID}, store.AlertSent, "", time.Time{}, now)
				cancelCommit()
				if recErr != nil {
					d.log.Error("record sent notice", "user", d.userID, "channel", t.name, "err", recErr)
				}
			case errors.Is(err, ErrChannelUnavailable):
				d.markNotice(t.name, n.ID, onlineSeq+1)
				_ = d.store.RecordAlertOutcome(ctx, d.userID, t.name, []string{n.ID}, store.AlertOffline, err.Error(), time.Time{}, now)
			default:
				d.recordFailed(ctx, t.name, []string{n.ID}, delivered, err, now)
			}
		}
	}
}

// noticeEligible applies the same delivery rules as attention items: once
// sent, never again; offline waits for the channel to come back; failures
// back off and give up after a few tries.
func (d *Dispatcher) noticeEligible(channel, id string, delivered map[string]store.AlertDelivery, onlineSeq uint64, now time.Time) bool {
	d.mu.Lock()
	seq, seen := d.noticeSent[channel][id]
	d.mu.Unlock()
	if seen && seq == 0 {
		return false // sent in this process, maybe not yet recorded
	}
	rec, ok := delivered[id]
	if !ok {
		return !seen || onlineSeq+1 > seq
	}
	switch rec.Status {
	case store.AlertSent:
		return false
	case store.AlertOffline:
		// Retry once per reconnect. seq is onlineSeq+1 from the last try.
		if !seen {
			return onlineSeq > 0
		}
		return onlineSeq+1 > seq
	case store.AlertFailed:
		if rec.Attempts >= maxFailedAttempts {
			return false
		}
		return rec.RetryAfter.IsZero() || !now.Before(rec.RetryAfter)
	}
	return true
}

// markNotice remembers a notice handled on channel: seq 0 means sent,
// otherwise one more than the onlineSeq it was found offline at.
func (d *Dispatcher) markNotice(channel, id string, seq uint64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	m := d.noticeSent[channel]
	if m == nil {
		m = map[string]uint64{}
		d.noticeSent[channel] = m
	}
	m[id] = seq
}
