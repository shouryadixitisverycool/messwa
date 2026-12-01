package notify

import (
	"fmt"
	"math"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Sell reminders go out this long before the meal starts.
const SellReminderLead = 30 * time.Minute

// ReminderCutoff is how long before a meal ends its reminder stops being
// worth sending. A sale stops being news SoldFreshFor after it.
const (
	ReminderCutoff = 20 * time.Minute
	SoldFreshFor   = 2 * time.Hour
)

// Reminder is a meal, or an extra on it, that nobody is selling yet.
type Reminder struct {
	Date  string // 2006-01-02
	Meal  string // breakfast, lunch, ...
	Mess  string
	Extra string // set when the reminder is for this extra alone
	// Extras are registered extras that would sell along with the meal.
	Extras     []string
	Start, End time.Time
	Ask        float64 // rupees it might fetch; 0 when unknown
}

// SellReminderNotice words a reminder. The title is a playful line picked by
// the meal, so the same meal always gets the same line; the body says which
// meal and when.
func SellReminderNotice(r Reminder, now time.Time) Notice {
	key := r.Date + "|" + r.Meal
	id := "sell-remind:" + key
	if r.Extra != "" {
		id += "|" + strings.ToLower(r.Extra)
	}
	name := r.Extra
	if name == "" {
		name = capWord(r.Meal)
		if r.Mess != "" {
			name = capWord(r.Mess) + " " + r.Meal
		}
		if len(r.Extras) > 0 {
			name += " + " + strings.Join(r.Extras, " + ")
		}
	}
	when := "in " + shortDur(r.Start.Sub(now))
	if !now.Before(r.Start) {
		when = shortDur(r.End.Sub(now)) + " left"
	}
	targetURL := "sales.html#sell=" + url.PathEscape(key)
	if r.Extra != "" {
		targetURL = "sales.html#extras=" + url.PathEscape(key)
	}
	return Notice{
		ID:    id,
		Kind:  KindSellReminder,
		Title: pickLine(reminderLines(r), id),
		Body:  name + ", " + when,
		URL:   targetURL,
		Until: r.End.Add(-ReminderCutoff),
	}
}

func reminderLines(r Reminder) []string {
	ask := ""
	if r.Ask > 0 {
		if rounded := math.Round(r.Ask/5) * 5; rounded > 0 {
			ask = rupees(rounded)
		}
	}
	if r.Extra != "" {
		x := r.Extra
		lines := []string{
			"Not eating your " + x + "? Someone else will.",
			"Don't let your " + x + " go to waste",
		}
		if ask != "" {
			lines = append(lines, "Someone would pay ~"+ask+" for that "+x+".")
		}
		return lines
	}
	m := r.Meal
	lines := []string{
		"Skipping " + m + "? Get paid instead.",
		"Not hungry? Someone else is.",
		"Don't let your " + m + " go to waste",
	}
	if ask != "" {
		lines = append(lines,
			"You don't wanna waste "+ask+".",
			"Your "+m+" could be "+ask+".",
			"Free "+ask+", one tap away",
		)
	}
	if m == "breakfast" && !r.Start.IsZero() {
		lines = append(lines, "Breakfast at "+r.Start.Format("3:04pm")+"? Yeah right. Sell it.")
	}
	return lines
}

// Sale is a meal, or an extra, the bot sold.
type Sale struct {
	Date   string
	Meal   string // breakfast, lunch, ...
	Slot   string // the sold slot, such as dinner#e1 for an extra; Meal when empty
	Extra  string // the extra's name when Slot is one
	Amount float64
	Buyer  string // their name or number; untrusted
	SentAt time.Time
	// Unverified is set when an image the buyer sent counted as the
	// payment, so you should check your UPI app.
	Unverified bool
	// TaskID is the sell task that made the sale, 0 when none. The sale
	// then lands on that task's live card.
	TaskID int64
}

// SoldNotice words a sale: a playful title picked by the sale, and a body
// that says who bought it.
func SoldNotice(s Sale) Notice {
	slot := s.Slot
	if slot == "" {
		slot = s.Meal
	}
	key := s.Date + "|" + slot
	id := fmt.Sprintf("sold:%s|%d", key, s.SentAt.Unix())
	what := s.Meal
	if s.Extra != "" {
		what = s.Extra
	}
	amt := ""
	if s.Amount > 0 {
		amt = rupees(s.Amount)
	}
	title := pickLine(soldLines(what, amt), id)
	buyer := buyerName(s.Buyer)
	body := "Sold to " + buyer
	if amt != "" && !strings.Contains(title, amt) {
		body += " for " + amt
	}
	if s.Unverified {
		body += ", double check once"
	}
	return Notice{
		ID:    id,
		Kind:  KindSold,
		Title: title,
		Body:  body,
		URL:   "sales.html#sell=" + url.PathEscape(key),
		Until: s.SentAt.Add(SoldFreshFor),
		Tag:   LiveTag(s.TaskID),
	}
}

func soldLines(w, amt string) []string {
	W := capWord(w)
	if amt == "" {
		return []string{
			W + " sold! 🎉",
			"Your " + w + " found a new home",
		}
	}
	return []string{
		W + " sold! 🎉",
		"You just won " + amt + "! Jk, I sold your " + w,
		"Cha-ching! " + W + " → " + amt,
		"Someone's eating your " + w + ". You're " + amt + " up.",
		W + " gone. You're " + amt + " richer.",
		W + " skipped, " + amt + " earned",
		"Your " + w + " found a new home · " + amt,
		"Free money alert: " + amt + " for a " + w + " you weren't eating",
	}
}

// pickLine picks one of lines by key, the same hash the board's sell nudge
// uses, so a key keeps its line.
func pickLine(lines []string, key string) string {
	var h uint32
	for _, c := range key {
		h = h*31 + uint32(c)
	}
	return lines[h%uint32(len(lines))]
}

func buyerName(s string) string {
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
	}), " ")
	if s == "" {
		return "a buyer"
	}
	if utf8.RuneCountInString(s) > 24 {
		s = strings.TrimSpace(string([]rune(s)[:23])) + "…"
	}
	return s
}

func rupees(a float64) string {
	if a == math.Trunc(a) {
		return fmt.Sprintf("₹%d", int64(a))
	}
	return fmt.Sprintf("₹%.2f", a)
}

// shortDur is "30m" or "1h 55m", rounded to the minute.
func shortDur(d time.Duration) string {
	m := int(d.Round(time.Minute) / time.Minute)
	if m < 1 {
		m = 1
	}
	if m < 60 {
		return fmt.Sprintf("%dm", m)
	}
	if m%60 == 0 {
		return fmt.Sprintf("%dh", m/60)
	}
	return fmt.Sprintf("%dh %dm", m/60, m%60)
}
