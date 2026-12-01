package notify

import (
	"fmt"
	"math"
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
	// HadBuyers is true once the task has had at least one buyer, so returning
	// to posted after buyers clear out redraws quietly instead of ringing again.
	HadBuyers bool
	// Round changes whenever the sale could step back to a card it showed
	// before, such as haggling again after a payer ran out of time, so the
	// step goes out again instead of counting as sent.
	Round string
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
	id := stepKey
	if s.Round != "" && (s.Step == LivePosted || s.Step == LiveHaggling) {
		id += "|" + s.Round
	}
	var lines []string
	switch s.Step {
	case LivePosted:
		lines = []string{
			"Your " + what + " is out there",
			capWord(what) + " is up for grabs",
			"Your " + what + " is on the market",
		}
		n.Quiet = s.HadBuyers
		n.Body = name + " · asking " + rupees(s.Ask)
		if s.Groups > 1 {
			n.Body += fmt.Sprintf(" in %d groups", s.Groups)
		}
	case LiveHaggling:
		id += "|" + paiseKey(s.Best)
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
		id += "|" + paiseKey(s.Paying) + "|" + strconv.FormatInt(s.PayUntil.Unix(), 10)
		amt := rupees(s.Paying)
		lines = []string{amt + " is on its way", "Almost there: " + amt}
		n.Body = buyerName(s.Payer) + " is paying"
		if !s.PayUntil.IsZero() {
			n.Body += ", by " + s.PayUntil.Format("3:04pm")
			n.Until = s.PayUntil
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
	n.ID = id
	n.Title = pickLine(lines, stepKey)
	return n
}

func paiseKey(rupees float64) string {
	return strconv.FormatInt(int64(math.Round(rupees*100)), 10)
}
