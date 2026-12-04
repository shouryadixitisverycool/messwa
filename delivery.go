package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"errors"
	"flag"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"log/slog"
	"os"
	"strings"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	"messwa/internal/config"
	"messwa/internal/portal"
	"messwa/internal/store"
	"messwa/internal/wa"
)

//go:embed assets/qr-placeholder.png
var placeholderQR []byte

func deliverQR(ctx context.Context, cfg *config.Config, log *slog.Logger, args []string) error {
	fs := flag.NewFlagSet("deliver-qr", flag.ContinueOnError)
	date := fs.String("date", "", "meal date, YYYY-MM-DD in the configured timezone")
	meal := fs.String("meal", "", "configured meal name")
	peer := fs.String("peer", "", "reserved buyer's full WhatsApp JID")
	amount := fs.String("amount", "", "agreed INR amount, e.g. 60.00")
	qr := fs.String("qr", "", "PNG or JPEG image to send (defaults to an embedded, labelled test image)")
	portalQR := fs.Bool("portal-qr", false, "fetch the current QR from the portal immediately before delivery, with -user's mess API key")
	user := fs.String("user", "", "with -portal-qr, whose mess API key to use; defaults to the first admin")
	offer := fs.String("offer-text", "", "group post, posted as written, or optional private offer with -peer")
	diagnostics := fs.Bool("diagnostics", false, "log delivery checks for the selected buyer without message contents")
	readSellFlags := addSellFlags(fs)
	handoffFlag := fs.String("handoff", "", "for a group offer, overrides [sell] handoff for this run: never or on_reply")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	var scopeErr error
	cfg, scopeErr = scopeCLI(ctx, cfg, *user)
	if scopeErr != nil {
		return scopeErr
	}
	overrides := readSellFlags()
	if *peer != "" && overrides.pickGroups() {
		return errors.New("choose either -peer or -group/-group-count")
	}
	var sell sellSettings
	if *peer == "" {
		var err error
		if sell, err = resolveSellSettings(cfg, overrides); err != nil {
			return err
		}
		if len(sell.Groups) == 0 {
			return errors.New("choose -peer, or -group/-group-count, or set groups or group_count under [sell] in the config")
		}
	} else {
		// A -peer sale takes only the payment settings.
		sell.AcceptPaymentImages = cfg.Sell.AcceptPaymentImages
		if overrides.paymentImages != nil {
			sell.AcceptPaymentImages = *overrides.paymentImages
		}
		sell.UPI, sell.PayeeName = cfg.Sell.UPI, cfg.Sell.PayeeName
		sell.AcceptUnreadablePayments = cfg.Sell.AcceptUnreadablePayments
		sell.AcceptTruncatedPayments = cfg.Sell.AcceptTruncatedPayments
		if overrides.unreadable != nil {
			sell.AcceptTruncatedPayments = *overrides.unreadable
		}
	}
	groupMode := len(sell.Groups) > 0
	if groupMode && !*portalQR && strings.TrimSpace(*offer) == "" {
		return errors.New("a group offer requires -offer-text or -portal-qr")
	}
	if *portalQR && *qr != "" {
		return errors.New("choose either -portal-qr or -qr")
	}
	if *peer != "" && *handoffFlag != "" {
		return errors.New("-handoff applies only to group offers; -peer is already your own buyer")
	}
	if *peer != "" && overrides.acceptPlainDMs != nil {
		return errors.New("-accept-plain-dms applies only to group offers; -peer is already your own buyer")
	}
	if *peer != "" && overrides.buyers != nil {
		return errors.New("-buyers applies only to group offers; -peer is already your own buyer")
	}
	handoff := config.HandoffNever
	if groupMode {
		var err error
		if handoff, err = cfg.Sell.Handoff.Resolve(*handoffFlag); err != nil {
			return err
		}
	}
	slot, err := findSlot(cfg, *date, *meal)
	if err != nil {
		return errors.New("-" + err.Error())
	}
	if !time.Now().Before(slot.End) {
		return errors.New("meal has already ended")
	}
	var jid types.JID
	if *peer != "" {
		jid, err = types.ParseJID(*peer)
		if err != nil || jid.User == "" || (jid.Server != types.DefaultUserServer && jid.Server != types.HiddenUserServer) {
			return errors.New("-peer must be a personal WhatsApp JID")
		}
		jid = jid.ToNonAD()
	}
	if *amount, err = normalizeAmount(*amount); err != nil {
		return errors.New("-amount must be a positive INR value with two decimal places")
	}
	data, _, _, _, err := readDeliveryImage(*qr)
	if err != nil {
		return err
	}
	s := &sale{
		log: log, loc: cfg.Location(), date: *date, meal: *meal, end: slot.End, cfg: cfg,
		image: data, testImage: *qr == "", imageHash: fmt.Sprintf("%x", sha256.Sum256(data)),
		diagnostics: *diagnostics, assumeUnreadable: sell.AcceptUnreadablePayments, assumeTruncated: sell.AcceptTruncatedPayments, acceptImages: sell.AcceptPaymentImages,
		upi: sell.UPI, reader: screenshotReader(), payeeName: sell.PayeeName,
	}
	switch {
	case s.acceptImages && s.reader != nil:
		fmt.Fprintln(os.Stderr, "accept_payment_images is on with GEMINI_API_KEY: the bot reads each payment screenshot and sends the meal QR once they add up to the price. A screenshot can be faked; check your UPI app.")
		if s.assumeUnreadable {
			fmt.Fprintln(os.Stderr, "accept_unreadable_payments is on: a screenshot the bot couldn't read counts as payment of the agreed price. Check your UPI app before trusting the sale.")
		}
	case s.acceptImages:
		fmt.Fprintln(os.Stderr, "accept_payment_images is on: an image the buyer sends after the payment prompt counts as payment. Nothing verifies it; check your UPI app before trusting the sale. Set GEMINI_API_KEY to have the bot read the amount.")
	}
	if s.assumeTruncated {
		fmt.Fprintln(os.Stderr, "accept_truncated_payments is on: a WhatsApp Pay message with no readable amount counts as payment of the agreed price. Check your UPI app before trusting the sale.")
	}
	var extras []string
	if *portalQR {
		portalClient, err := userPortal(ctx, cfg, *user)
		if err != nil {
			return err
		}
		s.image, s.testImage = nil, false
		if err := s.usePortal(ctx, portalClient, cfg.VegOnly); err != nil {
			return err
		}
		if groupMode && sell.MentionExtras && strings.TrimSpace(*offer) == "" {
			extras = readExtras(ctx, portalClient, log, *date, *meal, s.mess)
		}
	}
	c, err := wa.Open(ctx, cfg, log)
	if err != nil {
		return err
	}
	if !c.LoggedIn() {
		return errors.New("not linked; run messwa login first")
	}
	if *peer != "" && (jid == c.WA.Store.GetJID().ToNonAD() || jid == c.WA.Store.GetLID().ToNonAD()) {
		return errors.New("buyer cannot be your own account")
	}
	st, err := openCommandStore(cfg)
	if err != nil {
		return err
	}
	defer st.Close()
	s.st, s.conn = st, waConn{c.WA}
	s.send, s.sendPaid = c.WA.SendMessage, c.WA.SendMessage
	own := newOwnGroupLog(ctx, cfg, st, c)
	commandCtx := ctx
	ctx, cancel := context.WithDeadline(ctx, slot.End)
	defer cancel()
	defer c.WA.Disconnect()
	// The meal is sold once its QR is out, so tick every offer post for it,
	// including ones from an earlier group offer. The deadline is the
	// command's, not the meal's: a sale in the last seconds still gets its ✅.
	tickOffers := func() {
		dbCtx, dbStop := context.WithTimeout(commandCtx, reactWriteTimeout)
		posts, err := st.OfferPosts(dbCtx, *date, *meal)
		dbStop()
		if err != nil {
			log.Warn("could not read the offer posts to mark them sold", "err", err)
			return
		}
		pending := unreacted(posts)
		if len(pending) == 0 {
			return
		}
		tickCtx, stop := context.WithTimeout(commandCtx, reactBudget(len(pending)))
		defer stop()
		reactSoldPosts(tickCtx, st, own, waReaction(c, log), log, pending)
	}
	if *peer != "" {
		err := s.takeTurn(ctx, jid, s.reservation(jid, *amount), turn{
			arm:    st.ArmDelivery,
			prompt: offerPrompt(*offer),
			listening: func() error {
				if err := c.WA.Connect(); err != nil {
					return err
				}
				if (*diagnostics || *offer != "") && !c.WA.WaitForConnection(20*time.Second) {
					return errors.New("WhatsApp connection not ready; offer was not sent")
				}
				return nil
			},
		})
		if err != nil {
			return err
		}
		tickOffers()
		return nil
	}
	if sell.Buyers.UnsavedOnly() {
		fmt.Fprintln(os.Stderr, "Buyers is unsaved_only: replies from saved contacts are skipped and get nothing.")
	}
	if sell.MentionExtras && (!*portalQR || strings.TrimSpace(*offer) != "") {
		log.Info("extras are only listed in the offer built with -portal-qr and no -offer-text")
	}
	exists, err := st.DeliveryExists(ctx, *date, *meal)
	if err != nil {
		return err
	}
	if exists {
		return errors.New("meal already has a delivery reservation; if it was handed off to you, finish it with -peer or free it with release-handoff")
	}
	if err := c.WA.ConnectContext(ctx); err != nil {
		return err
	}
	if !c.WA.WaitForConnection(20 * time.Second) {
		return errors.New("WhatsApp connection not ready")
	}
	targets, err := findGroups(ctx, s.conn, sell.Groups)
	if err != nil {
		return err
	}
	groupPost := *offer
	if strings.TrimSpace(groupPost) == "" {
		groupPost = offerText(offerDetails{Mess: s.mess, Diet: s.diet, Meal: *meal, Price: rupees(*amount),
			ShowPrice: sell.ShowPrice, Day: offerDay(cfg, *date), Extras: extras})
	}
	queue := newOfferQueue()
	s.joined = queue
	queue.join = savedContactFilter(ctx, s.conn, log, sell.Buyers)
	posting := watchGroupOffer(ctx, s.conn, queue)
	defer posting.close()
	if sell.AcceptPlainDMs {
		fmt.Fprintln(os.Stderr, "accept_plain_dms is on: DMs that ask about the offer join the queue without quoting it.")
		posting.acceptPlainDMs(newPlainDMs(cfg, st, log, s.mess, *meal, groupPost))
	}
	// Record each copy as it posts, so the ✅ after a sale reaches copies
	// that went out after the first.
	record := func(p postedOffer) {
		writeCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), reactWriteTimeout)
		defer stop()
		recordOffers(writeCtx, st, own, log, *date, *meal, []postedOffer{p})
	}
	send := directCopy(s.conn, s.send, groupPost)
	posting.post(ctx, log, targets, 0, sell.PostGap, send, record)
	posting.keepInView(ctx, &reposter{
		log: log, st: st, rules: sell.Repost, end: slot.End, gap: sell.PostGap,
		groups: func(context.Context) ([]offerTarget, error) { return targets, nil },
		copies: posting.memoryCopies, send: send, record: record,
	})
	if err := posting.waitPosted(); err != nil {
		return err
	}
	s.sold = func() {
		// Post no more copies of a sold offer.
		log.Info("offer sold", "copies_posted", len(posting.stop()))
	}
	if handoff.HandsOffOnReply() {
		fmt.Fprintln(os.Stderr, "Handoff is on_reply: the first private reply hands the chat to you and the bot sends that buyer nothing.")
		s.handoff = func(ctx context.Context, buyer types.JID, d store.Delivery, others []types.JID) error {
			// You have a buyer, so post no more copies.
			log.Info("offer handed off", "copies_posted", len(posting.stop()))
			return handOff(ctx, st, log, os.Stdout, d, posting.queue.name(buyer), resumeFlags(*portalQR, *user, *qr), others)
		}
	}
	saleCtx, firstWait := ctx, firstReplyWait
	if sell.Repost.On {
		// Reposts keep the offer up, so the wait for a first reply runs
		// from the last copy, once no more will go out.
		var stopWaiting context.CancelCauseFunc
		saleCtx, stopWaiting = context.WithCancelCause(ctx)
		defer stopWaiting(nil)
		firstWait = 0
		go waitForFirstReply(saleCtx, posting, firstReplyWait, stopWaiting)
	}
	err = s.sellToQueue(saleCtx, commandCtx, posting.queue, memoryJournal{amount: *amount, st: st}, firstWait, nil)
	switch {
	case errors.Is(err, errHandedOff):
		return nil
	case errors.Is(context.Cause(saleCtx), errNoFirstReply):
		return fmt.Errorf("%w; %d copies posted", errNoFirstReply, len(posting.stop()))
	case err != nil:
		return err
	}
	tickOffers()
	return nil
}

// firstReplyWait is how long deliver-qr -group waits for a first private
// reply after the offer goes up, or with reposts after its latest copy.
const firstReplyWait = 10 * time.Minute

var errNoFirstReply = fmt.Errorf("no private reply within %s of the last copy of the offer", firstReplyWait)

// waitForFirstReply ends a reposting offer with errNoFirstReply when nobody
// joined the queue by wait after its last copy, once no more copies will go
// out.
func waitForFirstReply(ctx context.Context, o *groupOffer, wait time.Duration, stop context.CancelCauseFunc) {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if o.queue.joined() {
			return
		}
		select {
		case <-o.repostsDone():
		default:
			continue
		}
		if last := o.lastPosted(); !last.IsZero() && time.Since(last) >= wait {
			stop(errNoFirstReply)
			return
		}
	}
}

// resumeFlags are the image flags for resuming a handed-off sale with
// deliver-qr -peer, so it sends the same kind of image the offer promised.
func resumeFlags(portalQR bool, user, qr string) string {
	flags := ""
	if portalQR {
		flags = " -portal-qr"
	} else if qr != "" {
		flags = " -qr " + qr
	}
	if user != "" {
		flags += " -user " + user
	}
	return flags
}

// extrasPortal reads the extras registered for a meal.
type extrasPortal interface {
	ExtraRegistrations(ctx context.Context, date, meal string) ([]portal.ExtraRegistration, error)
}

// readExtras lists the extras to mention in an offer. Extras are a
// nice-to-have, so a failed read is logged and never blocks the sale.
func readExtras(ctx context.Context, p extrasPortal, log *slog.Logger, date, meal, mess string) []string {
	rows, err := p.ExtraRegistrations(ctx, date, meal)
	if err != nil {
		log.Warn("could not read extra registrations; posting the offer without extras", "err", err)
		return nil
	}
	return offerExtras(rows, mess)
}

// offerPrompt is deliver-qr -peer's -offer-text as a reply; empty sends
// nothing.
func offerPrompt(text string) reply {
	if text == "" {
		return nil
	}
	return reply{text}
}

// rupees is an amount as a group post shows it: "60", or "60.50", with
// no ₹ sign, the way people in the groups write it.
func rupees(amount string) string { return strings.TrimSuffix(amount, ".00") }

// offerDay labels a meal that isn't today's: "tmrw" or "5 nov".
func offerDay(cfg *config.Config, date string) string {
	return dayLabel(time.Now().In(cfg.Location()), date)
}

// dayLabel names date the way a buyer would, seen from now: "" for today,
// "tmrw", or "13 nov".
func dayLabel(now time.Time, date string) string {
	if date == now.Format("2006-01-02") {
		return ""
	}
	if date == now.AddDate(0, 0, 1).Format("2006-01-02") {
		return "tmrw"
	}
	day, err := time.ParseInLocation("2006-01-02", date, now.Location())
	if err != nil {
		return ""
	}
	return strings.ToLower(day.Format("2 Jan"))
}

// normalizeAmount checks an INR amount with two decimal places and drops
// leading zeros without floats, so 060.00 matches the received 60.00.
func normalizeAmount(amount string) (string, error) {
	if !decimalAmount.MatchString(amount) || strings.Trim(amount, "0.") == "" {
		return "", errors.New("not a positive INR amount with two decimal places")
	}
	parts := strings.Split(amount, ".")
	parts[0] = strings.TrimLeft(parts[0], "0")
	if parts[0] == "" {
		parts[0] = "0"
	}
	return parts[0] + "." + parts[1], nil
}

// buyerPassed reports whether a DM gives up the buyer's turn: a short
// decline such as "pass", "no thanks" or "Not intrested", see passMessage.
func buyerPassed(message *waE2E.Message) bool {
	return passMessage(dmText(message))
}

func portalMealLabel(mess, diet, meal string) string {
	return portalItemLabel(mess, diet, meal, "")
}

// portalItemLabel formats a meal ("kadamba non-veg dinner") or a separately
// sold extra ("kadamba dinner egg").
func portalItemLabel(mess, diet, meal, extra string) string {
	meal = baseMeal(meal)
	if extra = strings.ToLower(strings.Join(strings.Fields(extra), " ")); extra != "" {
		return strings.Join(strings.Fields(mess+" "+meal+" "+extra), " ")
	}
	if diet == "nonveg" {
		diet = "non-veg"
	}
	return strings.Join(strings.Fields(mess+" "+diet+" "+meal), " ")
}

func waitForPaymentRecovery(ctx context.Context, request func(context.Context, int)) {
	requestCtx, stopRequests := context.WithTimeout(ctx, 40*time.Second)
	defer stopRequests()
	for attempt := 1; attempt <= 6 && requestCtx.Err() == nil; attempt++ {
		request(requestCtx, attempt)
		select {
		case <-requestCtx.Done():
		case <-time.After(5 * time.Second):
		}
	}
}

func deliverOnce(ctx context.Context, st *store.Store, d store.Delivery, paid store.Payment, messageID string, send func() error) error {
	return deliverOnceGuarded(ctx, st, d, paid, messageID, nil, send)
}

// refusedPaymentError means a claim guard turned down a payment the buyer
// already made, before anything was claimed or sent: the buyer is owed a
// refund.
type refusedPaymentError struct{ err error }

func (e *refusedPaymentError) Error() string {
	return "payment received but not honoured: " + e.err.Error()
}
func (e *refusedPaymentError) Unwrap() error { return e.err }

func deliverOnceGuarded(ctx context.Context, st *store.Store, d store.Delivery, paid store.Payment, messageID string, guard func(context.Context, func() (bool, error)) (bool, error), send func() error) error {
	claim := func() (bool, error) {
		return st.ClaimDelivery(ctx, d, paid, messageID)
	}
	var claimed bool
	var err error
	if guard != nil {
		if claimed, err = guard(ctx, claim); err != nil {
			return &refusedPaymentError{err: err}
		}
	} else {
		claimed, err = claim()
	}
	if err != nil {
		return err
	}
	if !claimed {
		return errors.New("meal already claimed; no duplicate delivery attempted")
	}
	if err := send(); err != nil {
		return fmt.Errorf("delivery attempt failed or is uncertain; no automatic retry: %w", err)
	}
	if err := st.FinishDelivery(ctx, d, messageID); err != nil {
		return fmt.Errorf("image sent but completion could not be recorded: %w", err)
	}
	return nil
}

func qualifiesForDelivery(e *events.Message, amount string, armedAt, endsAt, now time.Time) bool {
	return deliveryRejection(e, amount, armedAt, endsAt, now) == nil
}

// paymentMatch checks e against each acceptable amount in turn and returns
// the one it pays. The error is the rejection for the first amount.
func paymentMatch(e *events.Message, amounts []string, armedAt, endsAt, now time.Time) (string, error) {
	if len(amounts) == 0 {
		return "", errors.New("no amount to match")
	}
	var first error
	for i, a := range amounts {
		err := deliveryRejection(e, a, armedAt, endsAt, now)
		if err == nil {
			return a, nil
		}
		if i == 0 {
			first = err
		}
	}
	return "", first
}

// dmRejection checks what every message that can trigger a delivery needs:
// an incoming personal DM sent inside the delivery window.
func dmRejection(e *events.Message, armedAt, endsAt, now time.Time) error {
	if e == nil || e.Info.IsFromMe || e.Info.IsGroup || e.Info.ID == "" {
		return errors.New("not an incoming DM with a message ID")
	}
	if e.Info.Chat.Server != types.DefaultUserServer && e.Info.Chat.Server != types.HiddenUserServer {
		return errors.New("not a personal chat")
	}
	if e.Info.Timestamp.Before(armedAt) || !e.Info.Timestamp.Before(endsAt) || !now.Before(endsAt) || e.Info.Timestamp.After(now.Add(5*time.Second)) {
		return errors.New("message time outside the delivery window")
	}
	return nil
}

// imagePaymentRejection checks an image the buyer sent as their payment
// under [sell] accept_payment_images. Only who sent it and when are
// checked; what the image shows is not.
func imagePaymentRejection(e *events.Message, armedAt, endsAt, now time.Time) error {
	if err := dmRejection(e, armedAt, endsAt, now); err != nil {
		return err
	}
	if e.Message.GetImageMessage() == nil {
		return errors.New("not an image")
	}
	return nil
}

func deliveryRejection(e *events.Message, amount string, armedAt, endsAt, now time.Time) error {
	if err := dmRejection(e, armedAt, endsAt, now); err != nil {
		return err
	}
	payment := e.Message.GetSendPaymentMessage()
	if payment == nil {
		return errors.New("no sendPaymentMessage field")
	}
	info := e.SourceWebMsg.GetPaymentInfo()
	status, txnStatus := info.GetStatus(), info.GetTxnStatus()
	if (status != waWeb.PaymentInfo_UNKNOWN_STATUS && status != waWeb.PaymentInfo_COMPLETE) ||
		(txnStatus != waWeb.PaymentInfo_UNKNOWN && txnStatus != waWeb.PaymentInfo_SUCCESS && txnStatus != waWeb.PaymentInfo_COMPLETED) {
		return errors.New("WhatsApp reports that payment is not complete")
	}
	p, err := decodePaymentPayload(payment.GetTransactionData())
	if p != nil && (p.Timestamp.Before(armedAt) || !p.Timestamp.Before(endsAt) || p.Timestamp.After(now.Add(5*time.Second))) {
		return errors.New("transaction time outside the delivery window")
	}
	if errors.Is(err, errTruncatedPayment) && info != nil {
		currency := info.GetCurrency()
		if currency != "" && currency != "INR" {
			return errors.New("payment currency does not match")
		}
		timestamp := time.Unix(int64(info.GetTransactionTimestamp()), 0)
		if info.TransactionTimestamp != nil && (timestamp.Before(armedAt) || !timestamp.Before(endsAt) || timestamp.After(now.Add(5*time.Second))) {
			return errors.New("transaction time outside the delivery window")
		}
		if info.Amount1000 != nil {
			thousandths := info.GetAmount1000()
			reported := fmt.Sprintf("%d.%02d", thousandths/1000, thousandths%1000/10)
			if thousandths%10 != 0 || reported != amount {
				return errors.New("payment amount does not match")
			}
			if status == waWeb.PaymentInfo_COMPLETE && txnStatus == waWeb.PaymentInfo_SUCCESS && currency != "" && info.TransactionTimestamp != nil {
				p = &paymentPayloadSummary{
					Currency:  currency,
					Amount:    reported,
					Timestamp: timestamp,
				}
				err = nil
			}
		} else if primary := info.GetPrimaryAmount(); primary != nil && primary.Value != nil {
			return errors.New("unsupported payment amount format")
		}
	}
	if err != nil {
		return err
	}
	if p.Currency != "INR" || p.Amount != amount {
		return errors.New("payment amount or currency does not match")
	}
	return nil
}

func readDeliveryImage(path string) ([]byte, string, int, int, error) {
	data := placeholderQR
	if path != "" {
		f, err := os.Open(path)
		if err != nil {
			return nil, "", 0, 0, err
		}
		defer f.Close()
		data, err = io.ReadAll(io.LimitReader(f, 5*1024*1024+1))
		if err != nil {
			return nil, "", 0, 0, err
		}
	}
	return deliveryImageBytes(data)
}

func deliveryImageBytes(data []byte) ([]byte, string, int, int, error) {
	if len(data) > 5*1024*1024 {
		return nil, "", 0, 0, errors.New("image exceeds 5 MiB")
	}
	info, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "png" && format != "jpeg") || info.Width <= 0 || info.Height <= 0 || info.Width > 8192 || info.Height > 8192 {
		return nil, "", 0, 0, errors.New("image must be a valid PNG or JPEG, up to 8192 pixels per side")
	}
	return data, "image/" + format, info.Width, info.Height, nil
}
