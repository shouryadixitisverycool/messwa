package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"

	"messwa/internal/mcpserver"
	"messwa/internal/store"
)

// Four things you can do to a running sell task by hand, from the
// dashboard or an MCP tool, instead of editing the database:
//
//   - MarkSold: you sold the meal yourself. The task stops, the sale goes
//     in the ledger as manual, buyers still in the running hear "sorry
//     sold" as after a bot sale, and the offer posts get their ✅. The
//     buyer you sold to gets the meal QR when you ask for it, and nothing
//     otherwise.
//   - AddBuyer: queue someone as if they had replied privately to the
//     offer. The bot quotes them like any other buyer.
//   - MuteBuyer: the bot sends a buyer nothing more for the task, not even
//     "sorry sold", and ignores what they write. Their record stays;
//     payments while muted do not trigger an automatic QR.
//   - ResendOffer: post the offer again in a group whose last copy failed
//     to send. The reposter never retries such a group by itself.
//
// Each one writes an event to the task's log.

var _ mcpserver.SellOperator = (*sellManager)(nil)

var (
	errBuyerMuted = errors.New("buyer is muted for this task")
	errSoldByYou  = errors.New("sold by you")
)

// manualSale is a sale MarkSold hands to the running task.
type manualSale struct {
	peer, name, amount, note string
	at                       time.Time
	// qr is the meal QR to send to as message qrID, or nil to send the
	// buyer nothing.
	qr   *waE2E.Message
	to   types.JID
	qrID string
	// recorded gets the ledger write's result, once.
	recorded chan error
	// release frees the extra reserved for this sale. The task calls it
	// once the sale is in the ledger (or failed to get there), so a
	// cancelled MarkSold request can't free the extra early. Idempotent;
	// nil when nothing was reserved.
	release func()
}

func (ms *manualSale) releaseExtra() {
	if ms.release != nil {
		ms.release()
	}
}

// manualSoldError ends a task you sold by hand; detail is for the status.
type manualSoldError struct{ detail string }

func (e manualSoldError) Error() string { return "sold by you: " + e.detail }

func buyerJIDError(err error) error {
	msg := err.Error()
	if strings.Contains(msg, "WhatsApp JID") {
		return errors.New("buyer must be a phone number with country code")
	}
	return errors.New(strings.Replace(msg, "-peer", "buyer", 1))
}

// soldBuyer names the buyer of a manual sale. It returns the peer to
// record ("" for a name alone) and the name. A phone number or JID that
// matches one of the task's buyers records them as stored.
func (m *sellManager) soldBuyer(ctx context.Context, id int64, who, name string) (string, string, error) {
	who, name = strings.TrimSpace(who), strings.TrimSpace(name)
	if who == "" {
		if name == "" {
			return "", "", errors.New("say who bought it: one of the task's buyers, a phone number, or a name")
		}
		return "", name, nil
	}
	jid, err := parseBuyerJID(who)
	if err != nil {
		return "", "", buyerJIDError(err)
	}
	peers := m.peerForms(ctx, jid)
	buyers, err := m.st.SellTaskBuyers(ctx, id)
	if err != nil {
		return "", "", err
	}
	for _, b := range buyers {
		for _, p := range peers {
			if p == b.Peer || (b.Alt != "" && p == b.Alt) {
				if name == "" {
					name = firstOf(b.Name, m.st.PeerName(ctx, b.Peer, b.Alt))
				}
				return b.Peer, name, nil
			}
		}
	}
	return jid.String(), name, nil
}

func firstOf(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}

// peerForms are the JIDs a buyer may be stored under: jid, and the phone
// number behind a LID.
func (m *sellManager) peerForms(ctx context.Context, jid types.JID) []string {
	jid = jid.ToNonAD()
	out := []string{jid.String()}
	if jid.Server == types.HiddenUserServer {
		if pn := m.conn.PNForLID(ctx, jid); !pn.IsEmpty() {
			out = append(out, pn.String())
		}
	}
	return out
}

// MarkSold records that you sold task id's meal yourself to who (a phone
// number or JID, one of the task's buyers or not) or to name, for
// priceRupees. With sendQR it also sends who the meal QR; that needs a
// phone number or JID. It returns once the sale is in the ledger and any
// QR went out; "sorry sold" notices and the ✅ follow in the background.
func (m *sellManager) MarkSold(ctx context.Context, id int64, who, name string, priceRupees int, note string, sendQR bool) error {
	if priceRupees <= 0 || priceRupees > 10000 {
		return errors.New("price must be between 1 and 10000 rupees")
	}
	rt, err := m.runningActive(ctx, id)
	if err != nil {
		return err
	}
	switch _, state, err := m.st.TaskDelivery(ctx, id); {
	case err != nil:
		return err
	case state == "sending" || state == "sent":
		return errors.New("the bot already sold this meal; check your active sales")
	}
	peer, name, err := m.soldBuyer(ctx, id, who, name)
	if err != nil {
		return err
	}
	ms := &manualSale{peer: peer, name: name, amount: store.FormatPaise(int64(priceRupees) * 100),
		note: strings.TrimSpace(note), at: time.Now(), recorded: make(chan error, 1)}
	if sendQR {
		// Fetch and upload the QR while the task still runs, so a portal
		// or upload failure leaves the sale untouched.
		if peer == "" {
			return errors.New("sending the QR needs their phone number, not only a name")
		}
		if ms.to, err = types.ParseJID(peer); err != nil {
			return err
		}
		m.mu.Lock()
		task := rt.task
		m.mu.Unlock()
		if task.Extra != "" {
			release, rerr := m.reserveManualExtra(ctx, task.UserID, task.Date, task.Meal, task.Extra)
			if rerr != nil {
				return fmt.Errorf("could not get the meal QR, nothing changed: %w", rerr)
			}
			ms.release = release
		}
		if ms.qr, err = m.manualQR(ctx, task); err != nil {
			ms.releaseExtra()
			return fmt.Errorf("could not get the meal QR, nothing changed: %w", err)
		}
		ms.qrID = m.conn.GenerateMessageID()
	}
	m.mu.Lock()
	if rt.manual != nil {
		m.mu.Unlock()
		ms.releaseExtra()
		return errors.New("a manual sale for this task is already being recorded")
	}
	rt.manual = ms
	m.mu.Unlock()
	// Nothing else goes out from here: the task's own sends stop now, and
	// only "sorry sold" goes out once the sale is recorded.
	rt.gate.active.Store(false)
	rt.cancel(errSoldByYou)
	select {
	case err := <-ms.recorded:
		return err
	case <-rt.done:
		select {
		case err := <-ms.recorded:
			return err
		default:
			ms.releaseExtra()
			return errors.New("this sale ended before it could be recorded; check your active sales")
		}
	case <-ctx.Done():
		return ctx.Err()
	}
}

// manualQR is task t's meal (or extra) QR from the portal, uploaded and ready to send.
func (m *sellManager) manualQR(ctx context.Context, t store.SellTask) (*waE2E.Message, error) {
	p, err := m.portalFor(ctx, t.UserID)
	if err != nil {
		return nil, err
	}
	s := m.newSale(t.Date, t.Meal, t.EndsAt)
	s.extra = t.Extra
	s.accountHash = t.AccountHash
	if err := s.usePortal(ctx, p, m.cfg.VegOnly); err != nil {
		return nil, err
	}
	return s.prepareQR(ctx, store.Delivery{Date: t.Date, Meal: t.Meal, Mess: s.mess, Extra: t.Extra}, false)
}

// runningActive is task id while it runs in this process.
func (m *sellManager) runningActive(ctx context.Context, id int64) (*runningTask, error) {
	m.mu.Lock()
	rt := m.running[id]
	m.mu.Unlock()
	if rt != nil {
		return rt, nil
	}
	t, err := m.st.GetSellTask(ctx, id)
	switch {
	case err != nil:
		return nil, err
	case t == nil:
		return nil, fmt.Errorf("no sell task %d", id)
	case t.State != store.TaskActive:
		return nil, fmt.Errorf("this sale is no longer running (%s)", t.State)
	}
	return nil, errors.New("this sale isn't ready yet; try again in a moment")
}

// finishManualSale runs in the task once MarkSold stopped it, however the
// task's selling returned: it records the sale, then tells buyers still in
// the running that it sold, as after a bot sale. It returns the error that
// ends the task. If the bot sold the meal in the meantime, recording fails
// and end sees the bot's sale.
func (m *sellManager) finishManualSale(ctx context.Context, t store.SellTask, gate *taskGate) error {
	m.mu.Lock()
	ms := m.running[t.ID].manual
	m.mu.Unlock()
	notifyCtx := context.WithoutCancel(ctx)
	err := m.st.RecordTaskManualSale(notifyCtx, t.ID, store.TaskManualSale{Peer: ms.peer, BuyerName: ms.name, Amount: ms.amount, At: ms.at, QRMessageID: ms.qrID})
	// Recorded, the sale counts as sold in the store, so the reservation
	// can go; not recorded, nothing is sold.
	ms.releaseExtra()
	if err != nil {
		ms.recorded <- err
		m.log.Warn("could not record your sale", "task", t.ID, "err", err)
		return fmt.Errorf("could not record your sale: %w", err)
	}
	who := describeBuyer(ms.peer, ms.name)
	sent := "the bot sent them nothing"
	if ms.qr != nil {
		if qerr := m.sendManualQR(notifyCtx, t, gate, ms); qerr != nil {
			m.log.Error("QR for your sale failed", "task", t.ID, "buyer", ms.peer, "err", qerr)
			sent = "the QR send failed or is uncertain, check their chat: " + qerr.Error()
			err = fmt.Errorf("sale recorded, but the QR send failed or is uncertain; check their chat: %w", qerr)
		} else {
			sent = "the bot sent them the QR"
		}
	}
	ms.recorded <- err
	detail := fmt.Sprintf("sold by you to %s for INR %s; %s", who, strings.TrimSuffix(ms.amount, ".00"), sent)
	if ms.note != "" {
		detail += ". Note: " + ms.note
	}
	m.log.Info("sell task sold by you", "task", t.ID, "buyer", ms.peer, "name", ms.name, "amount", ms.amount)
	m.event(notifyCtx, store.SellEvent{TaskID: t.ID, Peer: ms.peer, Kind: store.EventSoldByYou, N: paise(ms.amount), Text: ms.note})

	buyers, err := m.st.SellTaskBuyers(notifyCtx, t.ID)
	if err != nil {
		m.log.Warn("could not list buyers to tell it sold", "task", t.ID, "err", err)
	}
	// In a pool, buyers still in play move to the slots still selling
	// first, as after a bot sale; only the rest hear it sold.
	moved := m.passOn(notifyCtx, t)
	var waiting []types.JID
	for _, b := range buyers {
		if peer, err := types.ParseJID(b.Peer); err == nil && b.Peer != ms.peer && !moved[b.Peer] {
			waiting = append(waiting, peer)
		}
	}
	// The gate is closed to the task's own sends; these go through
	// sendSoldNotice, which only lets out the "sorry sold" claimed for them.
	s := m.newSale(t.Date, t.Meal, t.EndsAt)
	s.extra = t.Extra
	s.send, s.event = gate.sendSoldNotice, m.saleEvents(t.ID)
	s.tellSold(notifyCtx, &taskJournal{st: m.st, t: t}, waiting)
	return manualSoldError{detail: detail}
}

// sendManualQR sends the QR MarkSold prepared and marks the delivery sent.
// Like the bot's own deliveries, a failed send stays 'sending' and is never
// retried.
func (m *sellManager) sendManualQR(ctx context.Context, t store.SellTask, gate *taskGate, ms *manualSale) error {
	sendCtx, stop := context.WithTimeout(ctx, time.Minute)
	defer stop()
	if _, err := gate.sendManualQR(sendCtx, ms.to, ms.qr, whatsmeow.SendRequestExtra{ID: ms.qrID}); err != nil {
		return err
	}
	if err := m.st.FinishDelivery(sendCtx, store.Delivery{Date: t.Date, Meal: t.Meal}, ms.qrID); err != nil {
		return fmt.Errorf("QR sent but completion could not be recorded: %w", err)
	}
	m.event(ctx, store.SellEvent{TaskID: t.ID, Peer: ms.peer, Kind: store.EventQRSent, N: paise(ms.amount)})
	return nil
}

// sendManualQR sends the meal QR for a sale you recorded by hand. It skips
// the checks on who may hear from the task, since you picked the buyer
// yourself, but only sends an image to the delivery's own peer while the
// delivery waits in 'sending'.
func (g *taskGate) sendManualQR(ctx context.Context, to types.JID, msg *waE2E.Message, extra ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
	if msg.GetImageMessage() == nil {
		return whatsmeow.SendResponse{}, errors.New("only the meal QR can be sent for a sale you made")
	}
	d, state, err := g.m.st.TaskDelivery(ctx, g.id)
	if err != nil {
		return whatsmeow.SendResponse{}, err
	}
	if d == nil || state != "sending" || d.Peer != to.String() {
		return whatsmeow.SendResponse{}, errors.New("no QR waiting to go to this buyer")
	}
	return g.m.send(ctx, to, msg, extra...)
}

func describeBuyer(peer, name string) string {
	who := peer
	if user, ok := strings.CutSuffix(peer, "@"+types.DefaultUserServer); ok {
		who = "+" + user
	}
	switch {
	case who == "":
		return name
	case name != "":
		return name + " (" + who + ")"
	}
	return who
}

// sendSoldNotice sends "sorry sold" after you sold the meal by hand, once
// the task's own sends have stopped. It skips only the active check, and
// only for a buyer the store moved to told_sold.
func (g *taskGate) sendSoldNotice(ctx context.Context, to types.JID, msg *waE2E.Message, extra ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
	if to.Server == types.GroupServer {
		return whatsmeow.SendResponse{}, errors.New("a sold notice goes to a buyer, not a group")
	}
	if err := g.allowed(ctx, to, extra); err != nil {
		return whatsmeow.SendResponse{}, err
	}
	if g.turnsAway(ctx, to) {
		return whatsmeow.SendResponse{}, errSavedContact
	}
	if g.muted(ctx, to) {
		return whatsmeow.SendResponse{}, errBuyerMuted
	}
	told := false
	if buyers, err := g.m.st.SellTaskBuyers(ctx, g.id); err == nil {
		forms := g.m.peerForms(ctx, to)
		for _, b := range buyers {
			for _, p := range forms {
				told = told || (b.State == store.BuyerToldSold && (p == b.Peer || p == b.Alt))
			}
		}
	}
	if !told {
		return whatsmeow.SendResponse{}, errors.New("no sold notice was claimed for this buyer")
	}
	if err := g.m.limits.wait(ctx, g.id); err != nil {
		return whatsmeow.SendResponse{}, err
	}
	if g.muted(ctx, to) {
		return whatsmeow.SendResponse{}, errBuyerMuted
	}
	return g.m.send(ctx, to, msg, extra...)
}

// muted reports whether the task's buyer to is muted. A failed read counts
// as muted: better to miss a message than send one you stopped.
func (g *taskGate) muted(ctx context.Context, to types.JID) bool {
	muted, err := g.m.st.SellTaskBuyerMuted(ctx, g.id, g.m.peerForms(ctx, to)...)
	if err != nil {
		g.m.log.Warn("could not read whether a buyer is muted; not messaging them", "task", g.id, "err", err)
		return true
	}
	return muted
}

func (j *taskJournal) muted(ctx context.Context, buyer types.JID) bool {
	muted, err := j.st.SellTaskBuyerMuted(ctx, j.t.ID, buyer.String())
	return err != nil || muted
}

// acceptAdded lets AddBuyer queue buyers on task t once it listens.
func (m *sellManager) acceptAdded(t store.SellTask, gate *taskGate, queue *offerQueue) {
	add := func(ctx context.Context, peer types.JID, name string) error {
		if gate.turnsAway(ctx, peer) {
			return errSavedContact
		}
		if ok, err := m.st.IsSellTaskBuyer(ctx, t.ID, m.peerForms(ctx, peer)...); err != nil {
			return err
		} else if ok || queue.has(peer) {
			return errors.New("they are already one of this task's buyers")
		}
		// As if they had replied to the offer: join records them, and a
		// negotiating task opens with its price, since there is no first
		// message to answer.
		if !queue.addFrom(peer, peer, name) {
			return errors.New("could not add them; they already joined or the task ended")
		}
		if ok, err := m.st.IsSellTaskBuyer(ctx, t.ID, peer.String()); err != nil || !ok {
			return errors.Join(err, errors.New("could not add them; the task may have just ended"))
		}
		if name != "" {
			if err := m.st.NameSellTaskBuyer(ctx, t.ID, peer.String(), name); err != nil {
				m.log.Warn("could not record the buyer's name", "task", t.ID, "err", err)
			}
		}
		m.event(ctx, store.SellEvent{TaskID: t.ID, Peer: peer.String(), Kind: store.EventAddedByYou, Text: name})
		m.log.Info("buyer added by you", "task", t.ID, "buyer", peer)
		return nil
	}
	m.mu.Lock()
	if rt := m.running[t.ID]; rt != nil {
		rt.add = add
	}
	m.mu.Unlock()
}

// AddBuyer queues who (a phone number with country code, or a WhatsApp
// JID) on task id as if they had replied privately to its offer. The bot
// then quotes them like anyone who replied. name is optional.
func (m *sellManager) AddBuyer(ctx context.Context, id int64, who, name string) error {
	jid, err := parseBuyerJID(who)
	if err != nil {
		return buyerJIDError(err)
	}
	rt, err := m.runningActive(ctx, id)
	if err != nil {
		return err
	}
	m.mu.Lock()
	add := rt.add
	m.mu.Unlock()
	if add == nil || !rt.gate.active.Load() {
		return errors.New("the task is not taking buyers right now; try again in a moment")
	}
	return add(ctx, jid, strings.TrimSpace(name))
}

// MuteBuyer mutes or unmutes who, one of task id's buyers. While muted the
// bot sends them nothing for the task and ignores their messages; their
// record stays as it was.
func (m *sellManager) MuteBuyer(ctx context.Context, id int64, who string, muted bool) error {
	jid, err := parseBuyerJID(who)
	if err != nil {
		return buyerJIDError(err)
	}
	t, err := m.st.GetSellTask(ctx, id)
	switch {
	case err != nil:
		return err
	case t == nil:
		return fmt.Errorf("no sell task %d", id)
	case t.State != store.TaskActive:
		return fmt.Errorf("this sale is no longer running (%s)", t.State)
	}
	if muted {
		d, state, err := m.st.TaskDelivery(ctx, id)
		if err != nil {
			return err
		}
		if d != nil && state == "sending" {
			for _, p := range m.peerForms(ctx, jid) {
				if p == d.Peer {
					return errors.New("this buyer's paid QR is already being delivered; try again after delivery finishes")
				}
			}
		}
	}
	peer, changed, err := m.st.MuteSellTaskBuyer(ctx, id, muted, time.Now(), m.peerForms(ctx, jid)...)
	if err != nil || !changed {
		return err
	}
	kind := store.EventMuted
	if !muted {
		kind = store.EventUnmuted
	}
	m.event(ctx, store.SellEvent{TaskID: id, Peer: peer, Kind: kind})
	m.log.Info("buyer "+kind+" by you", "task", id, "buyer", peer)
	return nil
}

// acceptResend lets ResendOffer post a fresh copy in a group whose last
// copy failed. The reposter skips such a group, since it would most likely
// refuse a repost too, so trying again is left to you.
func (m *sellManager) acceptResend(taskCtx context.Context, t store.SellTask, gate *taskGate, posting *groupOffer,
	targets func(context.Context) ([]offerTarget, error), send sendCopy, record func(postedOffer)) {
	var mu sync.Mutex // one resend at a time, so two clicks claim one copy
	resend := func(ctx context.Context, group string) error {
		mu.Lock()
		defer mu.Unlock()
		// The send stops with the task as well as with the request.
		ctx, stop := context.WithCancel(ctx)
		defer stop()
		defer context.AfterFunc(taskCtx, stop)()
		all, err := targets(ctx)
		if err != nil {
			return err
		}
		var g offerTarget
		for _, x := range all {
			if x.JID.String() == group || x.Name == group {
				g = x
			}
		}
		if g.JID.IsEmpty() {
			return errors.New("that group is not one of the groups this task posts in")
		}
		// In a pool the last copy may be another task's.
		copies, err := m.poolCopies(ctx, t)
		if err != nil {
			return err
		}
		last := poolCopy{SellOffer: store.SellOffer{Seq: -1}}
		for _, c := range copies {
			if c.Group == g.JID.String() && c.Seq > last.Seq {
				last = c
			}
		}
		switch last.State {
		case "":
			return errors.New("the offer hasn't been posted in that group yet")
		case store.OfferPosting:
			return errors.New("a copy is still sending in that group")
		case store.OfferPosted:
			return errors.New("the offer is already up in that group")
		}
		if !gate.active.Load() {
			return errors.New("the task is no longer selling")
		}
		// Take the group's slot like a repost: another seller's lease or
		// queued first post goes first, and post_gap holds across loops.
		key := coordKey{UserID: t.UserID, TaskID: t.ID}
		gap := m.cfg.Live().Sell.PostGap.Duration
		if err := posting.waitGap(ctx, gap); err != nil {
			return err
		}
		if m.coord != nil && !m.coord.CanRepost(key, g.JID.String()) {
			return errors.New("another seller of this meal is posting in that group right now; try again in a few minutes")
		}
		if !posting.claimGroupSend(gap) {
			if m.coord != nil {
				m.coord.ReleaseInFlight(key, g.JID.String())
			}
			return errors.New("the offer just went out in another group; try again in a minute")
		}
		g = refreshGroup(ctx, posting.conn, m.log, g)
		p, err := send(ctx, posting, g, last.Seq+1)
		if err != nil {
			if m.coord != nil {
				if ctx.Err() != nil {
					m.coord.ReleaseInFlight(key, g.JID.String())
				} else {
					m.coord.NotePostFailed(key, g.JID.String())
				}
			}
			return fmt.Errorf("WhatsApp refused the post again: %w", err)
		}
		posting.addPosted(p)
		if m.coord != nil {
			m.coord.NotePosted(key, g.JID.String(), p.At)
		}
		record(p)
		m.log.Info("offer resent by you", "task", t.ID, "group", g.Name, "offer_id", p.ID, "copy", last.Seq+1)
		return nil
	}
	m.mu.Lock()
	if rt := m.running[t.ID]; rt != nil {
		rt.resend = resend
	}
	m.mu.Unlock()
}

// ResendOffer posts a fresh copy of task id's offer in group (its JID or
// name) when the last copy there failed to send.
func (m *sellManager) ResendOffer(ctx context.Context, id int64, group string) error {
	rt, err := m.runningActive(ctx, id)
	if err != nil {
		return err
	}
	m.mu.Lock()
	resend := rt.resend
	m.mu.Unlock()
	if resend == nil || !rt.gate.active.Load() {
		return errors.New("the task is not posting right now; try again in a moment")
	}
	return resend(ctx, strings.TrimSpace(group))
}
