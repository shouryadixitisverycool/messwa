package notify

import (
	"fmt"
	"hash/fnv"
	"net/url"
	"strconv"
	"time"
)

// Steps of a sale's live card. Sold is SoldNotice, sent on the same tag.
const (
	LivePosted   = "posted"   // the offer is up in the groups
	LiveHaggling = "haggling" // buyers are talking or offering
	LivePaying   = "paying"   // a buyer was asked to pay
	LiveExpired  = "expired"  // the meal ended unsold
)

// LiveSale is one sell task as its live card shows it.
type LiveSale struct {
	TaskID            int64
	Date, Meal, Extra string
	// Slot is the full meal slot key (for example "dinner#e1") used in the
	// dashboard URL. Falls back to Meal when empty.
	Slot     string
	Mess     string
	Step     string
	Ask      float64 // the opening price, in rupees
	Groups   int     // groups the offer is up in
	Buyers   int     // buyers still in the running
	Best     float64 // haggling: the best offer, 0 when none
	BestFrom string  // haggling: who made it; untrusted
	Paying   float64 // paying: the price asked
	Payer    string  // paying: who; untrusted
	PayUntil time.Time
	Ends     time.Time // when the task stops; for expired, when it ended
	// Redraw is true when a posted card is updating an already-shown card
	// (for example after buyers clear out, a price edit, or another group
	// finishing), so it redraws quietly instead of ringing again.
	Redraw bool
}

// LiveTag is the notification tag a sell task's card keeps for its whole
// run. It is "" for 0, which leaves a notice on its own ID.
func LiveTag(taskID int64) string {
	if taskID == 0 {
		return ""
	}
	return "sale:" + strconv.FormatInt(taskID, 10)
}

// LiveSaleNotice words one step of a sale's card. The ID changes when the
// card has something new to say, so the dispatcher sends it once; the tag
// stays, so it replaces the step before. Posted, the card's first step,
// and expired make a sound; haggling and paying redraw it quietly, and
// sold rings on its own.
func LiveSaleNotice(s LiveSale) Notice {
	what := s.Meal
	if s.Extra != "" {
		what = s.Extra
	}
	name := capWord(what)
	if s.Mess != "" && s.Extra == "" {
		name = capWord(s.Mess) + " " + what
	}
	slot := s.Slot
	if slot == "" {
		slot = s.Meal
	}
	key := s.Date + "|" + slot
	n := Notice{
		Kind:  KindSold,
		URL:   "sales.html#sell=" + url.PathEscape(key),
		Tag:   LiveTag(s.TaskID),
		Quiet: true,
		Until: s.Ends,
	}
	stepKey := fmt.Sprintf("live:%d|%s", s.TaskID, s.Step)
	var lines []string
	var extraKey int64
	switch s.Step {
	case LivePosted:
		lines = []string{
			"Your " + what + " is out there",
			capWord(what) + " is up for grabs",
			"Your " + what + " is on the market",
		}
		n.Quiet = s.Redraw
		n.Body = name + " · asking " + rupees(s.Ask)
		if s.Groups > 1 {
			n.Body += fmt.Sprintf(" in %d groups", s.Groups)
		}
	case LiveHaggling:
		lines = []string{"Someone wants your " + what, "A buyer bit"}
		if s.Buyers > 1 {
			lines = []string{"Bidding war on your " + what, "They're lining up for your " + what}
		}
		switch {
		case s.Best > 0:
			n.Body = "Best " + rupees(s.Best) + " from " + buyerName(s.BestFrom)
		default:
			n.Body = name + " · asking " + rupees(s.Ask)
		}
		if s.Buyers > 1 {
			n.Body += fmt.Sprintf(" · %d buyers", s.Buyers)
		}
	case LivePaying:
		amt := rupees(s.Paying)
		lines = []string{amt + " is on its way", "Almost there: " + amt}
		n.Body = buyerName(s.Payer) + " is paying"
		if !s.PayUntil.IsZero() {
			n.Body += ", by " + s.PayUntil.Format("3:04pm")
			n.Until = s.PayUntil
			extraKey = s.PayUntil.Unix()
		}
	case LiveExpired:
		lines = []string{
			"Nobody bit this time",
			"Your " + what + " didn't sell",
			"No takers for your " + what,
		}
		n.Body = name + " ended unsold"
		if s.Best > 0 {
			n.Body += ", best offer " + rupees(s.Best)
		}
		n.Quiet = false
		n.Until = s.Ends.Add(SoldFreshFor)
	default:
		return Notice{}
	}
	n.Title = pickLine(lines, stepKey)
	h := fnv.New64a()
	fmt.Fprintf(h, "%s\x00%s\x00%s\x00%d", n.Title, n.Body, n.URL, extraKey)
	n.ID = fmt.Sprintf("%s|%x", stepKey, h.Sum64())
	return n
}
