package main

import (
	"context"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"go.mau.fi/whatsmeow/types"

	"messwa/internal/payshot"
	"messwa/internal/store"
)

// lateFixture starts a negotiating task with screenshots counting and has
// buyerA agree ₹40 and get the payment prompt.
func lateFixture(t *testing.T, ctx context.Context) (*sellFixture, int64) {
	t.Helper()
	f, _ := screenshotFixture(t, map[string]payshot.Receipt{
		"a40": paidShot(40, "Shourya Dixit", "111"),
		"b50": paidShot(50, "Shourya Dixit", "222"),
	}, nil)
	m := f.negotiatingManager(ctx, 40)
	id, err := m.Start(ctx, 0, f.date, "lunch", 30, 60, "")
	if err != nil {
		t.Fatal(err)
	}
	synctest.Wait()
	f.conn.emit(f.reply(buyerA, "40?"))
	settle()
	if a := buyerState(t, f, id, buyerA); a.State != store.BuyerOffered || a.Amount != "40.00" {
		t.Fatalf("A = %+v", a)
	}
	return f, id
}

func lastText(f *sellFixture, who types.JID) string {
	got := texts(sentTo(f.conn.messages(), who))
	if len(got) == 0 {
		return ""
	}
	return got[len(got)-1]
}

// TestLateScreenshotGetsTheMeal is the 28 Nov case: the buyer paid during
// their turn, but the screenshot arrived seconds after it ran out. The bot
// renegotiated with them, then sold the meal to the next buyer. Now the
// screenshot gives them the turn back and the meal QR, with no second
// prompt.
func TestLateScreenshotGetsTheMeal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		f, id := lateFixture(t, ctx)
		prompt := texts(sentTo(f.conn.messages(), buyerA))

		time.Sleep(payTurn + payGrace + time.Second)
		settle()
		if a := buyerState(t, f, id, buyerA); a.State != store.BuyerTimedOut {
			t.Fatalf("A = %+v, want timed out", a)
		}

		f.shot(buyerA, "a40")
		settle()
		got := texts(sentTo(f.conn.messages(), buyerA))
		if !slices.Equal(got, append(slices.Clone(prompt), "[QR]")) {
			t.Fatalf("A got %q after the late screenshot, want only the meal QR after %q", got, prompt)
		}
		if task := f.task(id); task.State != store.TaskSold {
			t.Fatalf("task is %s (%s)", task.State, task.Detail)
		}
		if d, state, _ := f.st.TaskDelivery(ctx, id); state != "sent" || d.Peer != buyerA.String() || d.Amount != "40.00" {
			t.Fatalf("delivery = %+v %q", d, state)
		}
		if a := buyerState(t, f, id, buyerA); a.Refund != "" {
			t.Fatalf("A got the meal but is marked for a refund: %+v", a)
		}
	})
}

// TestLatePayerWaitsForHolderThenGetsTurn: B holds the turn when A's late
// screenshot comes in. A goes to the head of the queue; once B's turn runs
// out, A's screenshot sells the meal without A sending it again.
func TestLatePayerWaitsForHolderThenGetsTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		f, id := lateFixture(t, ctx)
		prompt := texts(sentTo(f.conn.messages(), buyerA))
		time.Sleep(payTurn + payGrace + time.Second)
		settle()

		f.conn.emit(f.reply(buyerB, "50?"))
		settle()
		if b := buyerState(t, f, id, buyerB); b.State != store.BuyerOffered {
			t.Fatalf("B = %+v, want holding the turn", b)
		}

		f.shot(buyerA, "a40")
		settle()
		if a := buyerState(t, f, id, buyerA); a.State != store.BuyerAgreed {
			t.Fatalf("A = %+v, want back in the queue", a)
		}
		if got := texts(sentTo(f.conn.messages(), buyerA)); !slices.Equal(got, prompt) {
			t.Fatalf("A heard %q while B held the turn", got[len(prompt):])
		}

		time.Sleep(payTurn + payGrace + time.Second)
		settle()
		if got := lastText(f, buyerA); got != "[QR]" {
			t.Fatalf("A got %q after B's turn ran out, want the meal QR", texts(sentTo(f.conn.messages(), buyerA)))
		}
		if d, state, _ := f.st.TaskDelivery(ctx, id); state != "sent" || d.Peer != buyerA.String() {
			t.Fatalf("delivery = %+v %q", d, state)
		}
	})
}

// TestLatePayerLosesToHolderIsOwedRefund: B pays during their turn after
// A's late screenshot. B gets the meal; A hears it sold and shows up as a
// refund due.
func TestLatePayerLosesToHolderIsOwedRefund(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		f, id := lateFixture(t, ctx)
		time.Sleep(payTurn + payGrace + time.Second)
		settle()
		f.conn.emit(f.reply(buyerB, "50?"))
		settle()
		f.shot(buyerA, "a40")
		settle()

		f.shot(buyerB, "b50")
		settle()
		if d, state, _ := f.st.TaskDelivery(ctx, id); state != "sent" || d.Peer != buyerB.String() {
			t.Fatalf("delivery = %+v %q", d, state)
		}
		if got := lastText(f, buyerA); got != "sold sorry" {
			t.Fatalf("A got %q, want sold sorry", texts(sentTo(f.conn.messages(), buyerA)))
		}
		a := buyerState(t, f, id, buyerA)
		if a.Refund != "40.00" || a.Note == "" {
			t.Fatalf("A = %+v, want a ₹40 refund due", a)
		}
		if b := buyerState(t, f, id, buyerB); b.Refund != "" {
			t.Fatalf("B got the meal but is marked for a refund: %+v", b)
		}
	})
}

// TestLatePaidClaimThenScreenshot: "paid" after the turn ran out brings
// the buyer back instead of restarting the haggle, and the screenshot that
// follows gets the QR.
func TestLatePaidClaimThenScreenshot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		f, id := lateFixture(t, ctx)
		prompt := texts(sentTo(f.conn.messages(), buyerA))
		time.Sleep(payTurn + payGrace + time.Second)
		settle()

		f.conn.emit(f.reply(buyerA, "paid"))
		settle()
		if a := buyerState(t, f, id, buyerA); a.State != store.BuyerOffered {
			t.Fatalf("A = %+v, want holding the turn again", a)
		}
		got := texts(sentTo(f.conn.messages(), buyerA))
		for _, m := range got[len(prompt):] {
			if m == "40" || m == "ok 40" {
				t.Fatalf("A was quoted or prompted again: %q", got[len(prompt):])
			}
		}

		f.shot(buyerA, "a40")
		settle()
		if got := lastText(f, buyerA); got != "[QR]" {
			t.Fatalf("A got %q, want the meal QR", texts(sentTo(f.conn.messages(), buyerA)))
		}
	})
}

// TestLateScreenshotAfterQrQuestion: the buyer asks "qr?" before the
// screenshot comes in. The question restarts the haggle, but the
// screenshot still brings them back and gets the QR.
func TestLateScreenshotAfterQrQuestion(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		f, id := lateFixture(t, ctx)
		time.Sleep(payTurn + payGrace + time.Second)
		settle()

		f.conn.emit(f.reply(buyerA, "qr?"))
		settle()
		if a := buyerState(t, f, id, buyerA); a.State != store.BuyerNegotiating {
			t.Fatalf("A = %+v, want haggling again", a)
		}
		f.shot(buyerA, "a40")
		settle()
		if got := lastText(f, buyerA); got != "[QR]" {
			t.Fatalf("A got %q, want the meal QR", texts(sentTo(f.conn.messages(), buyerA)))
		}
		if d, state, _ := f.st.TaskDelivery(ctx, id); state != "sent" || d.Peer != buyerA.String() {
			t.Fatalf("delivery = %+v %q", d, state)
		}
	})
}

// TestLatePaidTwiceDoesNotJumpQueueAgain: "paid" brings a lapsed buyer
// back once. If that turn runs out too, another "paid" doesn't put them
// ahead of the queue again; only a screenshot does.
func TestLatePaidTwiceDoesNotJumpQueueAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		f, id := lateFixture(t, ctx)
		time.Sleep(payTurn + payGrace + time.Second)
		settle()
		f.conn.emit(f.reply(buyerA, "paid"))
		settle()
		time.Sleep(payTurn + payGrace + time.Second)
		settle()
		if a := buyerState(t, f, id, buyerA); a.State != store.BuyerTimedOut && a.State != store.BuyerParked {
			t.Fatalf("A = %+v, want their late turn over", a)
		}
		f.conn.emit(f.reply(buyerA, "paid"))
		settle()
		if a := buyerState(t, f, id, buyerA); a.State == store.BuyerOffered || a.State == store.BuyerAgreed {
			t.Fatalf("A = %+v, a second bare paid put them back in the queue", a)
		}
	})
}

// TestLatePaidClaimNotParkedDuringHoldersTurn: A's turn runs out, B
// takes the turn, and A says "paid". A waits behind B's 5-minute turn; the
// 3-minute "paid, no screenshot" grace must not park A meanwhile.
func TestLatePaidClaimNotParkedDuringHoldersTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		f, id := lateFixture(t, ctx)
		time.Sleep(payTurn + payGrace + time.Second)
		settle()
		f.conn.emit(f.reply(buyerB, "50?"))
		settle()
		if b := buyerState(t, f, id, buyerB); b.State != store.BuyerOffered {
			t.Fatalf("B = %+v, want holding the turn", b)
		}
		f.conn.emit(f.reply(buyerA, "paid"))
		settle()
		time.Sleep(payTurn - 30*time.Second)
		settle()
		if a := buyerState(t, f, id, buyerA); a.State != store.BuyerAgreed {
			t.Fatalf("A = %+v while B held the turn, want still waiting", a)
		}
		time.Sleep(time.Minute)
		settle()
		if a := buyerState(t, f, id, buyerA); a.State != store.BuyerOffered {
			t.Fatalf("A = %+v after B's turn ran out, want A's turn", a)
		}
		f.shot(buyerA, "a40")
		settle()
		if got := lastText(f, buyerA); got != "[QR]" {
			t.Fatalf("A got %q, want the meal QR", texts(sentTo(f.conn.messages(), buyerA)))
		}
	})
}

// TestPoolLatePayerOwedRefundStaysOnTask: in a pool, a late payer who
// loses the meal is flagged for a refund on the task they paid, rather
// than being passed to the other meal and asked to pay again.
func TestPoolLatePayerOwedRefundStaysOnTask(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		f, _ := screenshotFixture(t, map[string]payshot.Receipt{"a60": paidShot(60, "Shourya Dixit", "111")}, nil)
		m := f.negotiatingManager(ctx, 0)
		first, err := m.Start(ctx, 0, f.date, "lunch", 50, 60, "")
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		second, err := m.Start(ctx, 0, f.date, "lunch#2", 50, 60, "")
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()

		// A holds the first meal, B the second, a minute later.
		f.conn.emit(f.reply(buyerA, "60"))
		settle()
		time.Sleep(time.Minute)
		f.conn.emit(f.reply(buyerB, "60"))
		settle()
		if b := buyerState(t, f, second, buyerB); b.State != store.BuyerOffered {
			t.Fatalf("B in second = %+v", b)
		}
		// A's turn runs out; C takes the first meal's turn.
		time.Sleep(payTurn + payGrace - time.Minute + time.Second)
		settle()
		f.conn.emit(f.reply(buyerC, "60"))
		settle()
		if c := buyerState(t, f, first, buyerC); c.State != store.BuyerOffered {
			t.Fatalf("C in first = %+v", c)
		}
		// A's late screenshot queues them behind C, then C pays.
		f.shot(buyerA, "a60")
		settle()
		f.conn.emit(paymentOf(buyerC, "pay-c", "60.00", time.Now()))
		synctest.Wait()
		settle()
		if task := f.task(first); task.State != store.TaskSold {
			t.Fatalf("first task is %s (%s)", task.State, task.Detail)
		}
		if a := buyerState(t, f, first, buyerA); a.Refund != "60.00" {
			t.Fatalf("A in first = %+v, want a ₹60 refund due", a)
		}
	})
}

// TestAutopilotHolderSaysPaidKeepsTurn: on autopilot, a holder who says
// "paid" isn't dropped when the 3-minute screenshot grace runs out inside
// their 5-minute turn; the screenshot after it still gets the QR.
func TestAutopilotHolderSaysPaidKeepsTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		f, _ := screenshotFixture(t, map[string]payshot.Receipt{"a40": paidShot(40, "Shourya Dixit", "111")}, nil)
		m := f.negotiatingManager(ctx, 40)
		id, _, err := m.StartNow(ctx, 0, f.date, "lunch", 30, 60, true, true)
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		f.conn.emit(f.reply(buyerA, "40?"))
		settle()
		if a := buyerState(t, f, id, buyerA); a.State != store.BuyerOffered {
			t.Fatalf("A = %+v", a)
		}
		f.conn.emit(dm(buyerA, "paid"))
		settle()
		time.Sleep(screenshotGrace + 10*time.Second)
		settle()
		if a := buyerState(t, f, id, buyerA); a.State != store.BuyerOffered {
			t.Fatalf("A = %+v after the screenshot grace, want still holding the turn", a)
		}
		f.shot(buyerA, "a40")
		settle()
		if got := lastText(f, buyerA); got != "[QR]" {
			t.Fatalf("A got %q, want the meal QR", texts(sentTo(f.conn.messages(), buyerA)))
		}
	})
}

// TestLateScreenshotAfterOfferNotBackedOut: after a late "qr?" restarts
// the haggle, the buyer writes "35?" and sends the screenshot before the
// bot answers. The screenshot takes over; the stale "35?" doesn't back
// them out.
func TestLateScreenshotAfterOfferNotBackedOut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		f, id := lateFixture(t, ctx)
		time.Sleep(payTurn + payGrace + time.Second)
		settle()
		f.conn.emit(f.reply(buyerA, "qr?"))
		settle()
		f.conn.emit(dm(buyerA, "35?"))
		f.shot(buyerA, "a40")
		settle()
		if got := lastText(f, buyerA); got != "[QR]" {
			t.Fatalf("A got %q, want the meal QR", texts(sentTo(f.conn.messages(), buyerA)))
		}
		if d, state, _ := f.st.TaskDelivery(ctx, id); state != "sent" || d.Peer != buyerA.String() {
			t.Fatalf("delivery = %+v %q", d, state)
		}
	})
}

// TestPoolTimedOutLatePayerNotPassedOn: a late payer whose late turn also
// ran out is flagged for a refund when the meal sells, and stays on the
// task they paid instead of moving to the other meal.
func TestPoolTimedOutLatePayerNotPassedOn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		f, _ := screenshotFixture(t, nil, nil)
		m := f.negotiatingManager(ctx, 0)
		first, err := m.Start(ctx, 0, f.date, "lunch", 50, 60, "")
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		second, err := m.Start(ctx, 0, f.date, "lunch#2", 50, 60, "")
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()

		// A holds the first meal, B the second, a minute later.
		f.conn.emit(f.reply(buyerA, "60"))
		settle()
		time.Sleep(time.Minute)
		f.conn.emit(f.reply(buyerB, "60"))
		settle()
		// A's turn runs out; "paid" brings them back and their late turn
		// runs out too (no screenshot).
		time.Sleep(payTurn + payGrace - time.Minute + time.Second)
		settle()
		f.conn.emit(f.reply(buyerA, "paid"))
		settle()
		time.Sleep(payTurn + payGrace + time.Second)
		settle()
		if a := buyerState(t, f, first, buyerA); a.State != store.BuyerTimedOut {
			t.Fatalf("A in first = %+v, want their late turn over", a)
		}
		// C takes the first meal and pays.
		f.conn.emit(f.reply(buyerC, "60"))
		settle()
		f.conn.emit(paymentOf(buyerC, "pay-c", "60.00", time.Now()))
		synctest.Wait()
		settle()
		if task := f.task(first); task.State != store.TaskSold {
			t.Fatalf("first task is %s (%s)", task.State, task.Detail)
		}
		if a := buyerState(t, f, first, buyerA); a.Refund != "60.00" {
			t.Fatalf("A in first = %+v, want a ₹60 refund due", a)
		}
		if got := lastText(f, buyerA); got != "sold sorry" {
			t.Fatalf("A got %q, want to hear it sold", texts(sentTo(f.conn.messages(), buyerA)))
		}
		buyers, _ := f.st.SellTaskBuyers(ctx, second)
		for _, b := range buyers {
			if b.Peer == buyerA.String() {
				t.Fatalf("A was passed to the second meal: %+v", b)
			}
		}
	})
}

// TestHolderPaidClaimTimesOutWithNote: with screenshots counting, a holder
// who says "paid" and never sends anything that counts isn't parked
// mid-turn, but when the turn runs out you get a note to check.
func TestHolderPaidClaimTimesOutWithNote(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		f, id := lateFixture(t, ctx)
		f.conn.emit(dm(buyerA, "paid"))
		settle()
		time.Sleep(screenshotGrace + 10*time.Second)
		settle()
		if a := buyerState(t, f, id, buyerA); a.State != store.BuyerOffered || a.Note != "" {
			t.Fatalf("A = %+v mid-turn, want still holding it with no note", a)
		}
		time.Sleep(payTurn + payGrace - screenshotGrace)
		settle()
		a := buyerState(t, f, id, buyerA)
		if a.State != store.BuyerTimedOut || !strings.Contains(a.Note, "said they paid") {
			t.Fatalf("A = %+v after the turn, want timed out with a note", a)
		}
		// A screenshot after that still brings them back.
		f.shot(buyerA, "a40")
		settle()
		if got := lastText(f, buyerA); got != "[QR]" {
			t.Fatalf("A got %q, want the meal QR", texts(sentTo(f.conn.messages(), buyerA)))
		}
	})
}

// TestLatePaidFromRunningHaggle: after a late "qr?" restarts the haggle,
// "paid" takes the running session over. The buyer gets the turn back
// with no new quote, and the screenshot after it gets the QR.
func TestLatePaidFromRunningHaggle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		f, id := lateFixture(t, ctx)
		time.Sleep(payTurn + payGrace + time.Second)
		settle()
		f.conn.emit(f.reply(buyerA, "qr?"))
		settle()
		if a := buyerState(t, f, id, buyerA); a.State != store.BuyerNegotiating {
			t.Fatalf("A = %+v, want haggling again", a)
		}
		before := len(texts(sentTo(f.conn.messages(), buyerA)))
		f.conn.emit(dm(buyerA, "paid"))
		settle()
		if a := buyerState(t, f, id, buyerA); a.State != store.BuyerOffered {
			t.Fatalf("A = %+v after paid, want holding the turn again", a)
		}
		for _, m := range texts(sentTo(f.conn.messages(), buyerA))[before:] {
			if m == "40" || m == "ok 40" {
				t.Fatalf("A was quoted or prompted again: %q", m)
			}
		}
		f.shot(buyerA, "a40")
		settle()
		if got := lastText(f, buyerA); got != "[QR]" {
			t.Fatalf("A got %q, want the meal QR", texts(sentTo(f.conn.messages(), buyerA)))
		}
	})
}

// TestQueuedLatePayerGotTy: a queued buyer who already paid says "got ty"
// to the bot's messages. That isn't bought elsewhere, so they keep their
// place.
func TestQueuedLatePayerGotTy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		f, id := lateFixture(t, ctx)
		time.Sleep(payTurn + payGrace + time.Second)
		settle()
		f.conn.emit(f.reply(buyerB, "50?"))
		settle()
		f.shot(buyerA, "a40")
		settle()
		if a := buyerState(t, f, id, buyerA); a.State != store.BuyerAgreed {
			t.Fatalf("A = %+v, want back in the queue", a)
		}
		f.conn.emit(dm(buyerA, "got ty"))
		settle()
		if a := buyerState(t, f, id, buyerA); a.State != store.BuyerAgreed {
			t.Fatalf("A = %+v after got ty, want still queued", a)
		}
	})
}
