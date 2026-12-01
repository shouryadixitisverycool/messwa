package notify

import (
	"strings"
	"testing"
	"time"
)

func TestLiveSaleNoticeSteps(t *testing.T) {
	ends := time.Date(2026, 11, 30, 14, 30, 0, 0, time.UTC)
	base := LiveSale{TaskID: 7, Date: "2026-11-30", Meal: "lunch", Mess: "kadamba", Ask: 45, Ends: ends}

	posted := base
	posted.Step, posted.Groups = LivePosted, 1
	p := LiveSaleNotice(posted)
	if p.Tag != "sale:7" || p.Quiet || p.Kind != KindSold || p.Until != ends {
		t.Fatalf("posted = %+v", p)
	}
	if p.Body != "Kadamba lunch · asking ₹45" {
		t.Fatalf("posted body = %q", p.Body)
	}
	// Another group or a price change gets a new card ID.
	postedMore := posted
	postedMore.Groups, postedMore.Redraw = 3, true
	if pm := LiveSaleNotice(postedMore); !pm.Quiet || pm.ID == p.ID || pm.Body != "Kadamba lunch · asking ₹45 in 3 groups" {
		t.Fatalf("posted more groups = %+v", pm)
	}
	postedCheaper := posted
	postedCheaper.Ask, postedCheaper.Redraw = 40, true
	if pc := LiveSaleNotice(postedCheaper); !pc.Quiet || pc.ID == p.ID {
		t.Fatalf("posted cheaper = %+v", pc)
	}

	hag := base
	hag.Step, hag.Buyers, hag.Best, hag.BestFrom = LiveHaggling, 3, 42, "Aarav"
	h := LiveSaleNotice(hag)
	if h.Body != "Best ₹42 from Aarav · 3 buyers" || h.Tag != "sale:7" || !h.Quiet {
		t.Fatalf("haggling = %+v", h)
	}
	if h.ID == p.ID {
		t.Fatal("haggling reused the posted ID")
	}
	// A better offer is a new step on the same card and keeps the same title.
	hag.Best = 44
	if h2 := LiveSaleNotice(hag); h2.ID == h.ID || h2.Tag != h.Tag || h2.Title != h.Title {
		t.Fatalf("better offer = %+v, was %+v", h2, h)
	}
	// A buyer dropping out without changing best gets a new ID.
	hag.Best, hag.Buyers = 42, 2
	if h3 := LiveSaleNotice(hag); h3.ID == h.ID {
		t.Fatalf("buyer count change kept old ID: %+v", h3)
	}

	// An extra meal keeps its full slot in the dashboard URL.
	extra := LiveSale{TaskID: 8, Date: "2026-11-30", Meal: "dinner", Slot: "dinner#e1", Extra: "Paneer Tikka", Step: LivePosted, Ask: 50, Groups: 1, Ends: ends}
	if ex := LiveSaleNotice(extra); ex.URL != "sales.html#sell=2026-11-30%7Cdinner%23e1" {
		t.Fatalf("extra URL = %q", ex.URL)
	}

	pay := base
	pay.Step, pay.Paying, pay.Payer = LivePaying, 42, "Aarav"
	pay.PayUntil = time.Date(2026, 11, 30, 10, 41, 0, 0, time.UTC)
	y := LiveSaleNotice(pay)
	if y.Body != "Aarav is paying, by 10:41am" || y.Until != pay.PayUntil || !strings.Contains(y.Title, "₹42") || !y.Quiet {
		t.Fatalf("paying = %+v", y)
	}

	exp := base
	exp.Step, exp.Best, exp.Ends = LiveExpired, 30, ends
	e := LiveSaleNotice(exp)
	if e.Quiet || e.Body != "Kadamba lunch ended unsold, best offer ₹30" || e.Until != ends.Add(SoldFreshFor) {
		t.Fatalf("expired = %+v", e)
	}

	// The same step always picks the same line.
	if LiveSaleNotice(exp).Title != e.Title {
		t.Fatal("expired title changed between calls")
	}
	if LiveSaleNotice(LiveSale{TaskID: 1, Step: "nope"}).ID != "" {
		t.Fatal("unknown step made a notice")
	}
}

func TestSoldNoticeJoinsTheLiveCard(t *testing.T) {
	at := time.Date(2026, 11, 30, 10, 41, 0, 0, time.UTC)
	if n := SoldNotice(Sale{Date: "2026-11-30", Meal: "lunch", Amount: 42, Buyer: "Aarav", SentAt: at, TaskID: 7}); n.Tag != "sale:7" || n.Quiet {
		t.Fatalf("sold with task = %+v", n)
	}
	if n := SoldNotice(Sale{Date: "2026-11-30", Meal: "lunch", Amount: 42, SentAt: at}); n.Tag != "" {
		t.Fatalf("sold without task tag = %q", n.Tag)
	}
}
