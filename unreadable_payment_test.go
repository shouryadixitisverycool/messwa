package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	"messwa/internal/store"
)

// blankPayment is a WhatsApp Pay message as a linked device sometimes gets
// it: no note, no transaction data, so no amount or currency.
func blankPayment(buyer types.JID, id string) *events.Message {
	return &events.Message{
		Info:    types.MessageInfo{MessageSource: types.MessageSource{Chat: buyer}, ID: id, Timestamp: time.Now()},
		Message: &waE2E.Message{SendPaymentMessage: &waE2E.SendPaymentMessage{}},
	}
}

// TestUnreadablePaymentSetting is the 17 Nov case: the buyer pays with
// WhatsApp Pay and the linked device gets a payment with no amount. With
// [sell] accept_truncated_payments off, the QR stays put after recovery;
// on, the QR goes out at the agreed price once recovery gives up. The
// screenshot switch (accept_unreadable_payments) plays no part.
func TestUnreadablePaymentSetting(t *testing.T) {
	for _, on := range []bool{false, true} {
		path := filepath.Join(t.TempDir(), "data.db")
		synctest.Test(t, func(t *testing.T) {
			f := newSellFixture(t, path)
			f.cfg.Sell.AcceptTruncatedPayments = on
			f.cfg.Sell.AcceptUnreadablePayments = !on
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			m := f.manager(ctx)
			id, err := m.Start(ctx, 0, f.date, "lunch", 20, 20, "")
			if err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
			f.conn.emit(f.reply(buyerA, "interested"))
			synctest.Wait()
			time.Sleep(time.Second)
			f.conn.emit(blankPayment(buyerA, "pay-a"))
			synctest.Wait()
			if got := texts(sentTo(f.conn.messages(), buyerA)); len(got) != 3 {
				t.Fatalf("on=%v: A got %q before recovery ended", on, got)
			}
			time.Sleep(45 * time.Second)
			synctest.Wait()
			got := texts(sentTo(f.conn.messages(), buyerA))
			task := f.task(id)
			if on {
				if len(got) != 4 || got[3] != "[QR]" || task.State != store.TaskSold {
					t.Fatalf("on: A got %q, task %s", got, task.State)
				}
				ds, err := f.st.Deliveries(ctx)
				if err != nil || len(ds) != 1 || ds[0].State != "sent" || ds[0].Amount != "20.00" || ds[0].PaymentKind != store.PaidUnreadable {
					t.Fatalf("ledger = %+v, %v", ds, err)
				}
			} else if len(got) != 3 || task.State != store.TaskActive {
				t.Fatalf("off: A got %q, task %s", got, task.State)
			}
			cancel()
			synctest.Wait()
		})
	}
}

// On autopilot nobody is there to check, so a WhatsApp Pay message with no
// amount gets the QR once recovery gives up, even with
// accept_truncated_payments off.
// The sale is marked unverified. Unreadable screenshots still don't count.
func TestAutopilotUnreadablePaymentInTurn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.db")
	synctest.Test(t, func(t *testing.T) {
		f := newSellFixture(t, path)
		f.cfg.Sell.AcceptTruncatedPayments = false
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		m := f.manager(ctx)
		id, _, err := m.StartNow(ctx, 0, f.date, "lunch", 20, 20, true, true)
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		f.conn.emit(f.reply(buyerA, "interested"))
		synctest.Wait()
		time.Sleep(time.Second)
		f.conn.emit(blankPayment(buyerA, "pay-a"))
		synctest.Wait()
		time.Sleep(45 * time.Second)
		synctest.Wait()
		got := texts(sentTo(f.conn.messages(), buyerA))
		task := f.task(id)
		if len(got) == 0 || got[len(got)-1] != "[QR]" || task.State != store.TaskSold {
			t.Fatalf("A got %q, task %s", got, task.State)
		}
		if !strings.Contains(task.Detail, "NOT verified") {
			t.Fatalf("detail = %q", task.Detail)
		}
		ds, err := f.st.Deliveries(ctx)
		if err != nil || len(ds) != 1 || ds[0].PaymentKind != store.PaidUnreadable {
			t.Fatalf("ledger = %+v, %v", ds, err)
		}
		cancel()
		synctest.Wait()
	})
}

// The 30 Nov dinner: the bot quoted ₹60 and the buyer paid straight away,
// before agreeing, so the payment came outside a turn with no amount. On
// autopilot, or with the setting on, the buyer gets the QR at the bot's
// ask and the sale is marked unverified. Without either they still need
// you.
func TestUnreadablePaymentBeforeTurn(t *testing.T) {
	for _, c := range []struct{ autopilot, setting bool }{{false, false}, {true, false}, {false, true}} {
		autopilot := c.autopilot
		path := filepath.Join(t.TempDir(), "data.db")
		synctest.Test(t, func(t *testing.T) {
			f := newSellFixture(t, path)
			f.cfg.Sell.AcceptTruncatedPayments = c.setting
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			m := f.negotiatingManager(ctx, 50)
			id, _, err := m.StartNow(ctx, 0, f.date, "lunch", 30, 60, autopilot, true)
			if err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
			f.conn.emit(f.reply(buyerA, "price"))
			f.conn.emit(f.reply(buyerB, "price?"))
			settle()
			f.conn.emit(blankPayment(buyerA, "pay-a"))
			synctest.Wait()
			toA := texts(sentTo(f.conn.messages(), buyerA))
			task := f.task(id)
			if !autopilot && !c.setting {
				if b := buyerState(t, f, id, buyerA); b.State != store.BuyerParked || len(toA) != 1 || task.State != store.TaskActive {
					t.Fatalf("manual: A = %+v, got %q, task %s", b, toA, task.State)
				}
				cancel()
				synctest.Wait()
				return
			}
			if len(toA) != 2 || toA[1] != "[QR]" || task.State != store.TaskSold {
				t.Fatalf("%+v: A got %q, task %s (%s)", c, toA, task.State, task.Detail)
			}
			if !strings.Contains(task.Detail, "NOT verified") {
				t.Fatalf("detail = %q", task.Detail)
			}
			ds, err := f.st.Deliveries(ctx)
			if err != nil || len(ds) != 1 || ds[0].Amount != "60.00" || ds[0].PaymentKind != store.PaidUnreadable {
				t.Fatalf("ledger = %+v, %v", ds, err)
			}
			if toB := texts(sentTo(f.conn.messages(), buyerB)); len(toB) == 0 || toB[len(toB)-1] != "sold sorry" {
				t.Fatalf("B got %q", toB)
			}
			cancel()
			synctest.Wait()
		})
	}
}

// An unreadable payment while another buyer holds the meal can't get it.
// The refund is recorded without an amount, since the bot only guessed
// what they sent.
func TestUnreadablePaymentWhileAnotherHolds(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.db")
	synctest.Test(t, func(t *testing.T) {
		f := newSellFixture(t, path)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		m := f.negotiatingManager(ctx, 50)
		id, _, err := m.StartNow(ctx, 0, f.date, "lunch", 30, 60, true, true)
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		f.conn.emit(f.reply(buyerB, "price?"))
		settle()
		f.conn.emit(f.reply(buyerA, "ok same number?"))
		settle()
		if b := buyerState(t, f, id, buyerA); b.State != store.BuyerOffered {
			t.Fatalf("A = %+v", b)
		}
		f.conn.emit(blankPayment(buyerB, "pay-b"))
		synctest.Wait()
		if got := texts(sentTo(f.conn.messages(), buyerB)); len(got) != 1 {
			t.Fatalf("B got %q", got)
		}
		if b := buyerState(t, f, id, buyerB); b.State != store.BuyerParked || b.Refund != store.RefundUnknown {
			t.Fatalf("B = %+v", b)
		}
		cancel()
		synctest.Wait()
	})
}

// A buyer who timed out on ₹40, which a lowered floor now meets, then pays
// with no readable amount, is assumed to have paid their ₹40, the price a
// readable payment would get the meal at, not the bot's older ask.
func TestUnreadablePaymentAssumesEndedOffer(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.db")
	synctest.Test(t, func(t *testing.T) {
		f := newSellFixture(t, path)
		f.cfg.Sell.AcceptTruncatedPayments = true
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		m := f.negotiatingManager(ctx, 50)
		id, err := m.Start(ctx, 0, f.date, "lunch", 50, 60, "")
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		f.conn.emit(f.reply(buyerA, "40"))
		settle()
		time.Sleep(f.silence() + time.Second)
		synctest.Wait()
		if b := buyerState(t, f, id, buyerA); b.State != store.BuyerTimedOut {
			t.Fatalf("A = %+v", b)
		}
		if err := m.SetPrices(ctx, id, 40, 60); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		f.conn.emit(blankPayment(buyerA, "pay-a"))
		synctest.Wait()
		if toA := texts(sentTo(f.conn.messages(), buyerA)); len(toA) == 0 || toA[len(toA)-1] != "[QR]" {
			t.Fatalf("A got %q", toA)
		}
		ds, err := f.st.Deliveries(ctx)
		if err != nil || len(ds) != 1 || ds[0].Amount != "40.00" || ds[0].PaymentKind != store.PaidUnreadable {
			t.Fatalf("ledger = %+v, %v", ds, err)
		}
		cancel()
		synctest.Wait()
	})
}
