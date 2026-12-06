package mcpserver

import (
	"cmp"
	"context"
	"errors"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"messwa/internal/accounts"
	"messwa/internal/config"
	marketask "messwa/internal/market"
	"messwa/internal/meals"
	"messwa/internal/portal"
	"messwa/internal/store"
)

const (
	// SalesDays is the default 4-week rolling window for the sales ledger.
	SalesDays = 28
	minAsks   = marketask.MinAsks
)

type MessOut struct {
	Name    string `json:"name"`
	VegOnly bool   `json:"veg_only"`
}

type SlotOut struct {
	Meal  string `json:"meal"`
	Date  string `json:"date"`
	Start int64  `json:"start"`
	End   int64  `json:"end"`
}

func toSlotOut(s *meals.Slot) SlotOut {
	return SlotOut{Meal: s.Meal, Date: s.Date, Start: s.Start.Unix(), End: s.End.Unix()}
}

// SalesState is the complete sales ledger state shared by the dashboard
// (/api/sales) and MCP (get_sales_ledger, get_weekly_recap).
type SalesState struct {
	Now         int64            `json:"now"`
	TZ          string           `json:"tz"`
	Today       string           `json:"today"`
	From        string           `json:"from"`
	Recent      string           `json:"recent"`
	Messes      []MessOut        `json:"messes"`
	Windows     []SlotOut        `json:"windows"`
	Days        []SalesDay       `json:"days"`
	Upcoming    []SalesDay       `json:"upcoming"`
	Sales       []SaleRecord     `json:"sales"`
	Market      []MealMarket     `json:"market"`
	Month       MonthSummary     `json:"month"`
	Portal      string           `json:"portal,omitempty"`
	PortalErr   error            `json:"-"`
	Owner       bool             `json:"owner"`
	SellOff     string           `json:"sell_off,omitempty"`
	Friends     []FriendMealView `json:"friends"`
	Ahead       *AheadCell       `json:"ahead,omitempty"`
	ListAt      int64            `json:"list_at"`
	FriendSlots []SlotOut        `json:"friend_slots"`
}

type FriendMealView struct {
	Date       string        `json:"date"`
	Meal       string        `json:"meal"`
	Slot       string        `json:"slot"`
	Mess       string        `json:"mess"`
	Diet       string        `json:"diet,omitempty"`
	Friend     string        `json:"friend,omitempty"`
	Extras     []string      `json:"extras,omitempty"`
	Start      int64         `json:"start"`
	End        int64         `json:"end"`
	State      string        `json:"state"`
	Detail     string        `json:"detail,omitempty"`
	Amount     float64       `json:"amount,omitempty"`
	Buyer      string        `json:"buyer,omitempty"`
	Task       *CellTask     `json:"task,omitempty"`
	Ask        *float64      `json:"ask,omitempty"`
	Schedule   *CellSchedule `json:"schedule,omitempty"`
	Opens      int64         `json:"opens,omitempty"`
	OpensAfter string        `json:"opens_after,omitempty"`
}

type SalesDay struct {
	Date  string      `json:"date"`
	Cells []SalesCell `json:"cells"`
}

type SalesCell struct {
	Meal             string        `json:"meal"`
	State            string        `json:"state"`
	Mess             string        `json:"mess,omitempty"`
	Diet             string        `json:"diet,omitempty"`
	Start            int64         `json:"start"`
	End              int64         `json:"end"`
	Sale             *int          `json:"sale,omitempty"`
	Ask              *float64      `json:"ask,omitempty"`
	Task             *CellTask     `json:"task,omitempty"`
	Schedule         *CellSchedule `json:"schedule,omitempty"`
	Sellable         bool          `json:"sellable,omitempty"`
	Kept             bool          `json:"kept,omitempty"`
	ScheduleIssue    string        `json:"schedule_issue,omitempty"`
	ScheduleState    string        `json:"schedule_state,omitempty"`
	Opens            int64         `json:"opens,omitempty"`
	OpensAfter       string        `json:"opens_after,omitempty"`
	Extras           []CellExtra   `json:"extras,omitempty"`
	ExtrasErr        string        `json:"extras_err,omitempty"`
	ExtrasVerifiedAt int64         `json:"extras_verified_at,omitempty"`
}

type CellExtra struct {
	Name      string      `json:"name"`
	Mess      string      `json:"mess,omitempty"`
	Rate      float64     `json:"rate,omitempty"`
	Total     int         `json:"total"`
	Availed   int         `json:"availed"`
	Unavailed int         `json:"unavailed"`
	Available int         `json:"available"`
	Sold      int         `json:"sold"`
	Selling   int         `json:"selling"`
	Scheduled int         `json:"scheduled"`
	Earned    float64     `json:"earned,omitempty"`
	Slots     []ExtraSlot `json:"slots,omitempty"`
}

type ExtraSlot struct {
	Slot     string        `json:"slot"`
	State    string        `json:"state"`
	Amount   float64       `json:"amount,omitempty"`
	Buyer    string        `json:"buyer,omitempty"`
	Task     *CellTask     `json:"task,omitempty"`
	Schedule *CellSchedule `json:"schedule,omitempty"`
}

type CellTask struct {
	ID        int64       `json:"id"`
	Min       float64     `json:"min"`
	Max       float64     `json:"max"`
	Buyers    []TaskBuyer `json:"buyers"`
	Autopilot bool        `json:"autopilot,omitempty"`
}

type AheadCell struct {
	Date string    `json:"date"`
	Cell SalesCell `json:"cell"`
}

type CellSchedule struct {
	RuleID             int64   `json:"rule_id,omitempty"`
	Overridden         bool    `json:"overridden,omitempty"`
	Revision           int64   `json:"revision"`
	State              string  `json:"state"`
	Detail             string  `json:"detail,omitempty"`
	RetryAt            int64   `json:"retry_at,omitempty"`
	ID                 int64   `json:"id"`
	At                 int64   `json:"at"`
	Min                float64 `json:"min"`
	Max                float64 `json:"max"`
	Autopilot          bool    `json:"autopilot,omitempty"`
	IgnoreUnregistered bool    `json:"ignore_unregistered"`
}

type TaskBuyer struct {
	Key   string  `json:"key"`
	Name  string  `json:"name,omitempty"`
	Phone string  `json:"phone,omitempty"`
	State string  `json:"state"`
	Price float64 `json:"price,omitempty"`
	Muted bool    `json:"muted,omitempty"`
}

type SaleRecord struct {
	Date    string   `json:"date"`
	Meal    string   `json:"meal"`
	Slot    string   `json:"slot,omitempty"`
	Extra   string   `json:"extra,omitempty"`
	Mess    string   `json:"mess,omitempty"`
	Diet    string   `json:"diet,omitempty"`
	Amount  float64  `json:"amount"`
	State   string   `json:"state"`
	Buyer   string   `json:"buyer"`
	Name    string   `json:"name,omitempty"`
	Phone   string   `json:"phone,omitempty"`
	End     int64    `json:"end"`
	ArmedAt int64    `json:"armed_at"`
	OfferAt int64    `json:"offer_at,omitempty"`
	PaidAt  int64    `json:"paid_at,omitempty"`
	SentAt  int64    `json:"sent_at,omitempty"`
	PaidBy  string   `json:"paid_by,omitempty"`
	Ask     *float64 `json:"ask,omitempty"`
}

type MealMarket struct {
	Meal   string  `json:"meal"`
	Diet   string  `json:"diet"`
	Q1     float64 `json:"q1"`
	Median float64 `json:"median"`
	Q3     float64 `json:"q3"`
	N      int     `json:"n"`
}

type MonthSummary struct {
	Start        string       `json:"start"`
	Fee          float64      `json:"fee"`
	Bill         *BillSummary `json:"bill,omitempty"`
	BillErr      string       `json:"bill_err,omitempty"`
	Earned       float64      `json:"earned"`
	Sold         int          `json:"sold"`
	ExtrasSold   int          `json:"extras_sold,omitempty"`
	ExtrasEarned float64      `json:"extras_earned,omitempty"`
	Wasted       int          `json:"wasted"`
	Potential    float64      `json:"potential"`
	Unpriced     int          `json:"unpriced"`
}

type BillSummary struct {
	Availed   float64 `json:"availed"`
	Projected float64 `json:"projected"`
}

type MealExtrasResp struct {
	Date       string      `json:"date"`
	Meal       string      `json:"meal"`
	Extras     []CellExtra `json:"extras"`
	VerifiedAt int64       `json:"verified_at"`
	Error      string      `json:"error,omitempty"`
}

type ScheduledSale struct {
	ID                 int64   `json:"id"`
	Date               string  `json:"date"`
	Meal               string  `json:"meal"`
	BaseMeal           string  `json:"base_meal"`
	Extra              string  `json:"extra,omitempty"`
	ForFriend          bool    `json:"for_friend,omitempty"`
	Friend             string  `json:"friend,omitempty"`
	Mess               string  `json:"mess,omitempty"`
	At                 int64   `json:"at"`
	Ends               int64   `json:"ends"`
	Min                float64 `json:"min"`
	Max                float64 `json:"max"`
	Autopilot          bool    `json:"autopilot,omitempty"`
	IgnoreUnregistered bool    `json:"ignore_unregistered"`
	Opens              int64   `json:"opens,omitempty"`
	OpensAfter         string  `json:"opens_after,omitempty"`
}

type HomeVisit struct {
	Since     int64   `json:"since"`
	Sold      int     `json:"sold"`
	Earned    float64 `json:"earned"`
	Refunds   int     `json:"refunds"`
	WeekTotal float64 `json:"week_total"`
	WeekSold  int     `json:"week_sold"`
}

type WeekRecap struct {
	Start      string      `json:"start"`
	End        string      `json:"end"`
	Spare      int         `json:"spare"`
	Sold       int         `json:"sold"`
	Wasted     int         `json:"wasted"`
	Unknown    int         `json:"unknown"`
	ExtrasSold int         `json:"extras_sold"`
	Earned     float64     `json:"earned"`
	VsMarket   *float64    `json:"vs_market"`
	VsMarketN  int         `json:"vs_market_n"`
	TopBuyer   *RecapBuyer `json:"top_buyer"`
	ByMeal     []RecapMeal `json:"by_meal"`
}

type RecapBuyer struct {
	Key     string `json:"key"`
	Name    string `json:"name"`
	Phone   string `json:"phone"`
	Week    int    `json:"week"`
	AllTime int    `json:"all_time"`
}

type RecapMeal struct {
	Meal  string `json:"meal"`
	Spare int    `json:"spare"`
	Sold  int    `json:"sold"`
}

type SalesOpts struct {
	SkipBill     bool
	SkipUpcoming bool
	OnlyDates    bool
	PastDays     int
	ExtrasFilter map[string]bool
}

// ScheduledSales returns waiting schedules sorted soonest first, enriched with
// friend names and opens_at times.
func (s *Server) ScheduledSales(ctx context.Context) ([]ScheduledSale, error) {
	scs, err := s.SellSchedules(ctx)
	if err != nil {
		return nil, err
	}
	var out []ScheduledSale
	var friends []store.FriendMeal
	read := false
	for _, sc := range scs {
		if sc.State != store.ScheduleWaiting {
			continue
		}
		v := ScheduledSale{
			ID: sc.ID, Date: sc.Date, Meal: sc.Meal, Extra: sc.Extra,
			At: s.ScheduledAt(sc).Unix(), Ends: sc.EndsAt.Unix(),
			Min: float64(sc.MinPaise) / 100, Max: float64(sc.MaxPaise) / 100,
			Autopilot: sc.Autopilot, IgnoreUnregistered: sc.IgnoreUnregistered,
		}
		v.Opens, v.OpensAfter = s.opensAt(sc.Date, sc.Meal)
		v.BaseMeal, _, _ = strings.Cut(sc.Meal, "#")
		if store.IsFriendSlot(sc.Meal) {
			v.ForFriend = true
			if !read {
				read = true
				if friends, err = s.FriendMeals(ctx, s.Now().Add(-24*time.Hour).Format(time.DateOnly)); err != nil {
					return nil, err
				}
			}
			for _, f := range friends {
				if f.Date == sc.Date && f.Slot == sc.Meal {
					v.Friend, v.Mess = f.Friend, f.Mess
				}
			}
		}
		out = append(out, v)
	}
	slices.SortFunc(out, func(a, b ScheduledSale) int { return cmp.Compare(a.At, b.At) })
	return out, nil
}

// BuildHomeVisit computes sales since last visit and week-to-date totals.
// When ping is true it also advances the user's last-visit timestamp.
func (s *Server) BuildHomeVisit(ctx context.Context, userID int64, ping bool) (HomeVisit, error) {
	var since int64
	var err error
	if ping {
		since, err = s.PingHomeVisit(ctx, userID)
	} else {
		since, err = s.HomeVisitSince(ctx, userID)
	}
	if err != nil {
		return HomeVisit{}, err
	}
	ds, err := s.Deliveries(ctx)
	if err != nil {
		return HomeVisit{}, err
	}
	loc := s.cfg.Location()
	local := s.Now().In(loc)
	today := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
	offset := (int(today.Weekday()) + 6) % 7
	weekStart := today.AddDate(0, 0, -offset).Format(time.DateOnly)
	weekEnd := today.Format(time.DateOnly)

	resp := HomeVisit{Since: since}
	for _, d := range ds {
		if d.State != "sent" && d.State != "sending" {
			continue
		}
		if isFriendDelivery(d) {
			continue
		}
		amount, _ := strconv.ParseFloat(d.Amount, 64)
		if since > 0 && saleTimestamp(d) > since {
			resp.Sold++
			resp.Earned += amount
		}
		if d.Date >= weekStart && d.Date <= weekEnd {
			resp.WeekSold++
			resp.WeekTotal += amount
		}
	}
	resp.Earned = math.Round(resp.Earned*100) / 100
	resp.WeekTotal = math.Round(resp.WeekTotal*100) / 100

	if since > 0 {
		refunds, err := s.ResolvedAttentionCount(ctx, userID, "refund", since)
		if err != nil {
			return HomeVisit{}, err
		}
		resp.Refunds = refunds
	}
	return resp, nil
}

// BuildSales constructs the full sales ledger for user u using cache (or s.RegCache() if nil).
func (s *Server) BuildSales(ctx context.Context, cache *RegCache, u *accounts.User, opts SalesOpts) (SalesState, error) {
	if cache == nil {
		cache = s.RegCache()
	}
	cfg := s.cfg
	loc := cfg.Location()
	now := s.Now()
	local := now.In(loc)
	today := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
	recent := today.AddDate(0, 0, 1-SalesDays)
	monthStart := time.Date(local.Year(), local.Month(), 1, 0, 0, 0, 0, loc)
	from := recent
	if opts.PastDays > SalesDays {
		from = today.AddDate(0, 0, 1-opts.PastDays)
	}
	if monthStart.Before(from) {
		from = monthStart
	}
	ymd := func(t time.Time) string { return t.Format(time.DateOnly) }
	owner := s.Scoped() || (u != nil && u.IsAdmin())
	out := SalesState{
		Now: now.Unix(), TZ: cfg.Timezone, Today: ymd(today), From: ymd(from), Recent: ymd(recent),
		Days: []SalesDay{}, Sales: []SaleRecord{}, Friends: []FriendMealView{}, FriendSlots: []SlotOut{},
		Market: []MealMarket{}, Month: MonthSummary{Start: ymd(monthStart), Fee: float64(cfg.Live().Sales.MonthlyFee)},
		Owner: owner, ListAt: int64(cfg.Live().Sell.ListAt.Seconds()),
	}
	for _, m := range cfg.Messes {
		out.Messes = append(out.Messes, MessOut{Name: m.Name, VegOnly: m.VegOnly})
	}
	sched := s.MealSchedule()
	for _, w := range sched.Windows(now) {
		out.Windows = append(out.Windows, toSlotOut(&w))
	}

	ps, err := s.Prices(ctx, ymd(from), ymd(today))
	if err != nil {
		return out, err
	}
	asks := newAsks(ps, ymd(recent))
	for _, m := range cfg.Meals {
		if cfg.Live().HiddenMeal(m.Name) {
			continue
		}
		for _, d := range []string{"", "veg", "egg", "nonveg"} {
			if mm, ok := asks.market(m.Name, d); ok {
				out.Market = append(out.Market, mm)
			}
		}
	}

	var ds []store.DeliveryRecord
	running := map[string]*CellTask{}
	waiting := map[string]*CellSchedule{}
	issues := map[string]store.SellSchedule{}
	extraTasks := map[string][]extraTaskRec{}
	extraSchedules := map[string][]extraSchedRec{}
	extraDeliveries := map[string][]extraDelivRec{}
	var ahead *meals.Slot
	sellable := map[string]bool{}
	if out.Owner {
		if ds, err = s.Deliveries(ctx); err != nil {
			return out, err
		}
		views, err := s.SaleViews(ctx)
		if err != nil {
			return out, err
		}
		for _, v := range views {
			if v.State != store.TaskActive {
				continue
			}
			t := &CellTask{ID: v.ID, Min: v.Min, Max: v.Max, Buyers: []TaskBuyer{}, Autopilot: v.Autopilot}
			for _, b := range v.Buyers {
				price := b.Agreed
				if price == 0 {
					price = b.Asked
				}
				if price == 0 {
					price = b.Offer
				}
				t.Buyers = append(t.Buyers, TaskBuyer{Key: b.Key, Name: b.Name, Phone: b.Phone, State: b.State, Price: price, Muted: b.Muted})
			}
			running[v.Date+"|"+v.Meal] = t
			if v.Extra != "" || store.IsExtraSlot(v.Meal) {
				bk := v.Date + "|" + store.BaseMeal(v.Meal)
				extraTasks[bk] = append(extraTasks[bk], extraTaskRec{slot: v.Meal, extra: v.Extra, mess: v.Mess, task: t})
			}
		}
		scs, err := s.SellSchedules(ctx)
		if err != nil {
			return out, err
		}
		for _, sc := range scs {
			if _, ok := issues[sc.Date+"|"+sc.Meal]; !ok {
				issues[sc.Date+"|"+sc.Meal] = sc
			}
			if sc.State == store.ScheduleWaiting || sc.State == store.ScheduleStarting {
				cs := &CellSchedule{
					ID: sc.ID, RuleID: sc.RuleID, Overridden: sc.Overridden, Revision: sc.Revision,
					State: sc.State, Detail: sc.Detail, RetryAt: unix(sc.RetryAt),
					At: s.ScheduledAt(sc).Unix(), Min: float64(sc.MinPaise) / 100, Max: float64(sc.MaxPaise) / 100,
					Autopilot: sc.Autopilot, IgnoreUnregistered: sc.IgnoreUnregistered,
				}
				waiting[sc.Date+"|"+sc.Meal] = cs
				if sc.Extra != "" || store.IsExtraSlot(sc.Meal) {
					bk := sc.Date + "|" + store.BaseMeal(sc.Meal)
					extraSchedules[bk] = append(extraSchedules[bk], extraSchedRec{slot: sc.Meal, extra: sc.Extra, sched: cs})
				}
			}
		}
		if _, err := s.SellControl(); err != nil {
			out.SellOff = err.Error()
		}
		sc := s.Schedule()
		for _, w := range []*meals.Slot{sc.Current, sc.Next} {
			if w != nil {
				sellable[w.Date+"|"+w.Meal] = true
			}
		}
		if sc.Next != nil && sc.Next.Date > ymd(today) {
			ahead = sc.Next
		}
	}

	byMeal := map[string]int{}
	slotSales := map[string]store.DeliveryRecord{}
	for _, d := range ds {
		if d.State != "armed" && d.State != "sending" && d.State != "sent" && d.State != "handed_off" {
			continue
		}
		isExtra := isExtraDelivery(d)
		if isFriendDelivery(d) {
			slotSales[d.Date+"|"+d.Meal] = d
			continue
		}
		baseMeal := store.BaseMeal(d.Meal)
		day, err := time.ParseInLocation(time.DateOnly, d.Date, loc)
		if err != nil {
			continue
		}
		var end time.Time
		for _, w := range sched.Windows(day) {
			if w.Meal == baseMeal {
				end = w.End
			}
		}
		amount, _ := strconv.ParseFloat(d.Amount, 64)
		sr := SaleRecord{
			Date: d.Date, Meal: baseMeal, Mess: d.Mess, Diet: d.Diet, Amount: amount, Name: d.BuyerName,
			End: end.Unix(), ArmedAt: unix(d.ArmedAt), OfferAt: unix(d.OfferAt), PaidAt: unix(d.PaidAt), SentAt: unix(d.SentAt), PaidBy: d.PaymentKind,
		}
		if isExtra {
			sr.Slot = d.Meal
			sr.Extra = d.Extra
			if sr.Extra == "" {
				sr.Extra = "Extra"
			}
		}
		switch {
		case d.State == "sent":
			sr.State = "sold"
		case d.State == "sending":
			sr.State = "sending"
		case d.State == "handed_off":
			sr.State = "handoff"
		case !end.IsZero() && !now.Before(end):
			sr.State = "lapsed"
		default:
			sr.State = "armed"
		}
		sr.Phone = phoneFromJID(d.Peer)
		if sr.Phone == "" {
			sr.Phone = phoneFromJID(d.PeerAlt)
		}
		sr.Buyer = sr.Phone
		if sr.Buyer == "" {
			sr.Buyer = d.Peer
		}
		if isExtra {
			bk := d.Date + "|" + baseMeal
			var sentAt time.Time
			if d.State == "sent" {
				sentAt = d.SentAt
			}
			extraDeliveries[bk] = append(extraDeliveries[bk], extraDelivRec{
				slot: d.Meal, extra: sr.Extra, mess: d.Mess, state: sr.State, amount: amount,
				buyer: firstOf(sr.Name, sr.Phone, sr.Buyer), task: running[d.Date+"|"+d.Meal], sentAt: sentAt,
			})
		} else {
			byMeal[d.Date+"|"+d.Meal] = len(out.Sales)
		}
		out.Sales = append(out.Sales, sr)
	}

	var uid int64
	if u != nil {
		uid = u.ID
	}
	if !opts.SkipBill {
		if b, err := cache.Bill(ctx, uid, local.Year(), int(local.Month())); err != nil {
			out.Month.BillErr = err.Error()
		} else {
			out.Month.Bill = &BillSummary{Availed: float64(b.Availed) / 100, Projected: float64(b.Projected) / 100}
			out.Month.Fee = float64(b.Total()) / 100
		}
	}

	kept, err := s.KeptMeals(ctx, uid)
	if err != nil {
		return out, err
	}
	regs := map[string][]portal.Registration{}
	regFrom := ymd(from)
	to := ymd(today)
	if opts.OnlyDates {
		regFrom = ymd(today)
		to = ymd(today.AddDate(0, 0, 1))
	} else if out.Owner && !opts.SkipUpcoming {
		to = ymd(today.AddDate(0, 0, 27))
	}
	rows, err := cache.Registrations(ctx, uid, regFrom, to)
	if err != nil {
		out.Portal = err.Error()
		out.PortalErr = err
	}
	for _, r := range rows {
		if !r.Cancelled() {
			regs[r.Date+"|"+r.Meal] = append(regs[r.Date+"|"+r.Meal], r)
		}
	}

	todayStr := ymd(today)
	tomorrowStr := ymd(today.AddDate(0, 0, 1))
	wantExtras := map[string][2]string{}
	for _, r := range rows {
		if r.Date == todayStr || r.Date == tomorrowStr {
			k := r.Date + "|" + r.Meal
			if opts.ExtrasFilter == nil || opts.ExtrasFilter[k] {
				wantExtras[k] = [2]string{r.Date, r.Meal}
			}
		}
	}
	for _, mp := range []map[string]struct{}{
		keysOfMap(extraTasks), keysOfMap(extraSchedules), keysOfMap(extraDeliveries),
	} {
		for k := range mp {
			if d, m, ok := strings.Cut(k, "|"); ok && d >= todayStr {
				if opts.ExtrasFilter == nil || opts.ExtrasFilter[k] {
					wantExtras[k] = [2]string{d, m}
				}
			}
		}
	}
	portalExtras := map[string][]portal.ExtraRegistration{}
	portalExtrasErr := map[string]string{}
	portalExtrasAt := map[string]int64{}
	if len(wantExtras) > 0 && out.Portal == "" {
		var wg sync.WaitGroup
		var emu sync.Mutex
		sem := make(chan struct{}, 4)
		for k, dm := range wantExtras {
			wg.Add(1)
			go func(key, date, meal string) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				erows, fetchedAt, eerr := cache.Extras(ctx, uid, date, meal, false)
				emu.Lock()
				defer emu.Unlock()
				if !fetchedAt.IsZero() {
					portalExtrasAt[key] = fetchedAt.Unix()
				}
				if eerr != nil {
					if !errors.Is(eerr, portal.ErrNoKey) {
						portalExtrasErr[key] = eerr.Error()
					}
					return
				}
				portalExtras[key] = erows
			}(k, dm[0], dm[1])
		}
		wg.Wait()
	}

	cellFor := func(date string, w meals.Slot) SalesCell {
		key := date + "|" + w.Meal
		c := SalesCell{Meal: w.Meal, Start: w.Start.Unix(), End: w.End.Unix(), State: "none", Kept: kept[key]}
		c.Opens, c.OpensAfter = s.opensAt(date, w.Meal)
		if issue, ok := issues[key]; ok && (issue.State == store.ScheduleFailed || issue.State == store.ScheduleCancelled) {
			c.ScheduleIssue = issue.Detail
			c.ScheduleState = issue.State
		}
		rs := regs[key]
		if len(rs) > 0 {
			c.Mess, c.Diet = rs[0].MessDiet()
			if c.Diet == "" && cfg.VegOnly(c.Mess) {
				c.Diet = "veg"
			}
		}
		i, sold := byMeal[key]
		if sold {
			sr := &out.Sales[i]
			if sr.Mess == "" {
				sr.Mess, sr.Diet = c.Mess, c.Diet
			}
			c.Mess, c.Diet, c.Sale = sr.Mess, sr.Diet, &i
		}
		switch {
		case sold && out.Sales[i].State == "handoff" && anyAvailed(rs):
			c.State = "ate"
		case sold && out.Sales[i].State != "lapsed":
			c.State = out.Sales[i].State
		case out.Portal != "":
			c.State = "unknown"
		case len(rs) == 0:
			c.State = "none"
		case anyAvailed(rs):
			c.State = "ate"
		case !now.Before(w.End):
			c.State = "wasted"
		default:
			c.State = "open"
			c.Sellable = sellable[key]
		}
		if c.Task = running[key]; c.Task != nil && c.State == "open" {
			c.State = "selling"
		}
		if c.Schedule = waiting[key]; c.Schedule != nil && c.State == "open" {
			c.State = "scheduled"
		}
		if c.State != "none" && c.State != "ate" {
			c.Ask = asks.estimate(date, w.Meal, c.Mess, c.Diet)
		}
		if exs := buildCellExtras(portalExtras[key], extraDeliveries[key], extraTasks[key], extraSchedules[key], c.Mess, loc); len(exs) > 0 {
			c.Extras = exs
			if c.Mess == "" && exs[0].Mess != "" {
				c.Mess = exs[0].Mess
			}
		}
		if vat := portalExtrasAt[key]; vat > 0 {
			c.ExtrasVerifiedAt = vat
		}
		if eerr := portalExtrasErr[key]; eerr != "" {
			c.ExtrasErr = eerr
		}
		return c
	}

	for day := from; !day.After(today); day = day.AddDate(0, 0, 1) {
		sd := SalesDay{Date: ymd(day)}
		for _, w := range sched.Windows(day) {
			c := cellFor(sd.Date, w)
			if c.State == "wasted" && !day.Before(monthStart) {
				out.Month.Wasted++
				if c.Ask != nil {
					out.Month.Potential += *c.Ask
				} else {
					out.Month.Unpriced++
				}
			}
			sd.Cells = append(sd.Cells, c)
		}
		out.Days = append(out.Days, sd)
	}
	if ahead != nil {
		if c := cellFor(ahead.Date, *ahead); c.State != "none" {
			out.Ahead = &AheadCell{Date: ahead.Date, Cell: c}
		}
	}
	if out.Owner {
		if !opts.SkipUpcoming {
			for day := today; !day.After(today.AddDate(0, 0, 27)); day = day.AddDate(0, 0, 1) {
				sd := SalesDay{Date: ymd(day)}
				for _, w := range sched.Windows(day) {
					c := cellFor(sd.Date, w)
					c.Sellable = c.State == "open"
					sd.Cells = append(sd.Cells, c)
				}
				out.Upcoming = append(out.Upcoming, sd)
			}
		}
		if err := s.fillFriendMeals(ctx, sched, asks, &out, ymd(recent), now, loc, running, waiting, slotSales); err != nil {
			return out, err
		}
	}

	for i := range out.Sales {
		sr := &out.Sales[i]
		if sr.Extra == "" {
			sr.Ask = asks.estimate(sr.Date, sr.Meal, sr.Mess, sr.Diet)
		}
		if (sr.State == "sold" || sr.State == "sending") && sr.Date >= out.Month.Start && sr.Date <= out.Today {
			out.Month.Earned += sr.Amount
			if sr.Extra != "" {
				out.Month.ExtrasSold++
				out.Month.ExtrasEarned += sr.Amount
			} else {
				out.Month.Sold++
			}
		}
	}
	return out, nil
}

// BuildMealExtras verifies and merges registered extras for one (date, meal).
func (s *Server) BuildMealExtras(ctx context.Context, cache *RegCache, u *accounts.User, date, meal string, refresh bool) (MealExtrasResp, error) {
	if cache == nil {
		cache = s.RegCache()
	}
	date = strings.TrimSpace(date)
	meal = strings.TrimSpace(meal)
	liveCfg := s.cfg.Live()
	loc := liveCfg.Location()
	day, err := time.ParseInLocation(time.DateOnly, date, loc)
	if err != nil {
		return MealExtrasResp{}, errors.New("date must be YYYY-MM-DD")
	}
	validMeal := false
	for _, m := range liveCfg.Meals {
		if m.Name == meal {
			validMeal = true
			break
		}
	}
	if !validMeal {
		return MealExtrasResp{}, errors.New("meal must name a configured meal")
	}
	var mealEnd time.Time
	for _, win := range meals.New(liveCfg).Windows(day) {
		if win.Meal == meal {
			mealEnd = win.End
			break
		}
	}
	now := s.Now()
	var uid int64
	if u != nil {
		uid = u.ID
	}
	owner := s.Scoped() || (u != nil && u.IsAdmin())
	rows, fetchedAt, perr := cache.Extras(ctx, uid, date, meal, refresh)
	verifiedAt := now.Unix()
	if !fetchedAt.IsZero() {
		verifiedAt = fetchedAt.Unix()
	}
	resp := MealExtrasResp{Date: date, Meal: meal, Extras: []CellExtra{}, VerifiedAt: verifiedAt}
	if perr != nil {
		resp.Error = perr.Error()
	}
	var delivs []extraDelivRec
	var tasks []extraTaskRec
	var scheds []extraSchedRec
	if owner {
		running := map[string]*CellTask{}
		views, verr := s.SaleViews(ctx)
		if verr != nil {
			return MealExtrasResp{}, verr
		}
		for _, v := range views {
			if v.State != store.TaskActive || v.Date != date || store.BaseMeal(v.Meal) != meal {
				continue
			}
			if v.Extra == "" && !store.IsExtraSlot(v.Meal) {
				continue
			}
			t := &CellTask{ID: v.ID, Min: v.Min, Max: v.Max, Buyers: []TaskBuyer{}, Autopilot: v.Autopilot}
			for _, b := range v.Buyers {
				price := b.Agreed
				if price == 0 {
					price = b.Asked
				}
				if price == 0 {
					price = b.Offer
				}
				t.Buyers = append(t.Buyers, TaskBuyer{Key: b.Key, Name: b.Name, Phone: b.Phone, State: b.State, Price: price, Muted: b.Muted})
			}
			running[v.Meal] = t
			tasks = append(tasks, extraTaskRec{slot: v.Meal, extra: v.Extra, mess: v.Mess, task: t})
		}
		scs, serr := s.SellSchedules(ctx)
		if serr != nil {
			return MealExtrasResp{}, serr
		}
		for _, sc := range scs {
			if sc.Date != date || store.BaseMeal(sc.Meal) != meal || (sc.State != store.ScheduleWaiting && sc.State != store.ScheduleStarting) {
				continue
			}
			if sc.Extra == "" && !store.IsExtraSlot(sc.Meal) {
				continue
			}
			cs := &CellSchedule{
				ID: sc.ID, RuleID: sc.RuleID, Overridden: sc.Overridden, Revision: sc.Revision,
				State: sc.State, Detail: sc.Detail, RetryAt: unix(sc.RetryAt),
				At: s.ScheduledAt(sc).Unix(), Min: float64(sc.MinPaise) / 100, Max: float64(sc.MaxPaise) / 100,
				Autopilot: sc.Autopilot, IgnoreUnregistered: sc.IgnoreUnregistered,
			}
			scheds = append(scheds, extraSchedRec{slot: sc.Meal, extra: sc.Extra, sched: cs})
		}
		ds, derr := s.Deliveries(ctx)
		if derr != nil {
			return MealExtrasResp{}, derr
		}
		for _, d := range ds {
			if d.Date != date || store.BaseMeal(d.Meal) != meal || (!store.IsExtraSlot(d.Meal) && d.Extra == "") {
				continue
			}
			var state string
			switch {
			case d.State == "sent":
				state = "sold"
			case d.State == "sending":
				state = "sending"
			case d.State == "handed_off":
				state = "handoff"
			case d.State == "armed" && !mealEnd.IsZero() && !now.Before(mealEnd):
				state = "lapsed"
			case d.State == "armed":
				state = "armed"
			default:
				continue
			}
			amount, _ := strconv.ParseFloat(d.Amount, 64)
			buyer := firstOf(d.BuyerName, phoneFromJID(d.Peer), phoneFromJID(d.PeerAlt), d.Peer)
			var sentAt time.Time
			if d.State == "sent" {
				sentAt = d.SentAt
			}
			delivs = append(delivs, extraDelivRec{
				slot: d.Meal, extra: firstOf(d.Extra, "Extra"), mess: d.Mess,
				state: state, amount: amount, buyer: buyer, task: running[d.Meal], sentAt: sentAt,
			})
		}
	}
	resp.Extras = buildCellExtras(rows, delivs, tasks, scheds, "", loc)
	return resp, nil
}

// WeeklyRecapsFromState derives completed Monday-to-Sunday week recaps from st,
// newest first.
func WeeklyRecapsFromState(st SalesState) []WeekRecap {
	out := []WeekRecap{}
	if !st.Owner || len(st.Days) == 0 {
		return out
	}
	today, err := time.Parse(time.DateOnly, st.Today)
	if err != nil {
		return out
	}
	days := make(map[string]SalesDay, len(st.Days))
	var mondays []time.Time
	seenMon := map[string]bool{}
	for _, d := range st.Days {
		days[d.Date] = d
		t, err := time.Parse(time.DateOnly, d.Date)
		if err != nil || t.Weekday() != time.Monday || seenMon[d.Date] {
			continue
		}
		seenMon[d.Date] = true
		mondays = append(mondays, t)
	}
	var complete []time.Time
	for _, mon := range mondays {
		sun := mon.AddDate(0, 0, 6)
		if !sun.Before(today) {
			continue
		}
		full := true
		for i := range 7 {
			if _, ok := days[mon.AddDate(0, 0, i).Format(time.DateOnly)]; !ok {
				full = false
				break
			}
		}
		if full {
			complete = append(complete, mon)
		}
	}
	if len(complete) == 0 {
		return out
	}
	slices.SortFunc(complete, func(a, b time.Time) int { return b.Compare(a) })

	type buyerInfo struct {
		name, nameDate   string
		phone, phoneDate string
		allTime          int
	}
	buyers := map[string]*buyerInfo{}
	for _, s := range st.Sales {
		if s.Buyer == "" {
			continue
		}
		b := buyers[s.Buyer]
		if b == nil {
			b = &buyerInfo{}
			buyers[s.Buyer] = b
		}
		if s.Name != "" && s.Date >= b.nameDate {
			b.name = s.Name
			b.nameDate = s.Date
		}
		if s.Phone != "" && s.Date >= b.phoneDate {
			b.phone = s.Phone
			b.phoneDate = s.Date
		}
		if s.State == "sold" || s.State == "sending" {
			b.allTime++
		}
	}

	var windowOrder []string
	windowSeen := map[string]bool{}
	for _, w := range st.Windows {
		if w.Meal != "" && !windowSeen[w.Meal] {
			windowSeen[w.Meal] = true
			windowOrder = append(windowOrder, w.Meal)
		}
	}

	for _, mon := range complete {
		start := mon.Format(time.DateOnly)
		end := mon.AddDate(0, 0, 6).Format(time.DateOnly)
		rec := WeekRecap{Start: start, End: end, ByMeal: []RecapMeal{}}

		mealSpare := map[string]int{}
		mealSold := map[string]int{}
		for i := range 7 {
			d := days[mon.AddDate(0, 0, i).Format(time.DateOnly)]
			for _, c := range d.Cells {
				switch c.State {
				case "sold", "sending":
					rec.Spare++
					rec.Sold++
					mealSpare[c.Meal]++
					mealSold[c.Meal]++
				case "handoff":
					rec.Spare++
					mealSpare[c.Meal]++
				case "wasted":
					rec.Spare++
					rec.Wasted++
					mealSpare[c.Meal]++
				case "unknown":
					rec.Unknown++
				}
			}
		}

		for _, m := range windowOrder {
			if mealSpare[m] > 0 {
				rec.ByMeal = append(rec.ByMeal, RecapMeal{Meal: m, Spare: mealSpare[m], Sold: mealSold[m]})
			}
		}
		var otherMeals []string
		for m, sp := range mealSpare {
			if sp > 0 && !windowSeen[m] {
				otherMeals = append(otherMeals, m)
			}
		}
		slices.Sort(otherMeals)
		for _, m := range otherMeals {
			rec.ByMeal = append(rec.ByMeal, RecapMeal{Meal: m, Spare: mealSpare[m], Sold: mealSold[m]})
		}

		type weekBuyer struct {
			count int
			spent float64
		}
		weekBuyers := map[string]*weekBuyer{}
		var diffSum float64
		var diffN int
		for _, s := range st.Sales {
			if s.Date < start || s.Date > end || (s.State != "sold" && s.State != "sending") {
				continue
			}
			rec.Earned += s.Amount
			if s.Extra != "" {
				rec.ExtrasSold++
			} else if s.Ask != nil {
				diffSum += s.Amount - *s.Ask
				diffN++
			}
			if s.Buyer != "" {
				wb := weekBuyers[s.Buyer]
				if wb == nil {
					wb = &weekBuyer{}
					weekBuyers[s.Buyer] = wb
				}
				wb.count++
				wb.spent += s.Amount
			}
		}
		if diffN > 0 {
			avg := math.Round((diffSum/float64(diffN))*10) / 10
			if avg == 0 {
				avg = 0 // no "-0" in the JSON
			}
			rec.VsMarket = &avg
			rec.VsMarketN = diffN
		}

		var bestKey string
		var best weekBuyer
		for k, wb := range weekBuyers {
			if bestKey == "" || wb.count > best.count ||
				(wb.count == best.count && wb.spent > best.spent) ||
				(wb.count == best.count && wb.spent == best.spent && k < bestKey) {
				bestKey = k
				best = *wb
			}
		}
		if bestKey != "" {
			info := buyers[bestKey]
			rec.TopBuyer = &RecapBuyer{
				Key:     bestKey,
				Name:    info.name,
				Phone:   info.phone,
				Week:    best.count,
				AllTime: info.allTime,
			}
		}
		out = append(out, rec)
	}
	return out
}

// ---- internal helpers ----

type extraTaskRec struct {
	slot, extra, mess string
	task              *CellTask
}

type extraSchedRec struct {
	slot, extra string
	sched       *CellSchedule
}

type extraDelivRec struct {
	slot, extra, mess, state, buyer string
	amount                          float64
	task                            *CellTask
	sentAt                          time.Time
}

func keysOfMap[V any](m map[string]V) map[string]struct{} {
	out := make(map[string]struct{}, len(m))
	for k := range m {
		out[k] = struct{}{}
	}
	return out
}

func extraSlotNum(slot string) int {
	_, suffix, ok := strings.Cut(slot, store.ExtraSlotPrefix)
	if !ok {
		return 0
	}
	n, _ := strconv.Atoi(suffix)
	return n
}

func buildCellExtras(rows []portal.ExtraRegistration, delivs []extraDelivRec, tasks []extraTaskRec, scheds []extraSchedRec, defaultMess string, loc *time.Location) []CellExtra {
	byKey := map[string]*CellExtra{}
	var order []string
	ensure := func(name, mess string) *CellExtra {
		name = portal.NormalizeExtraName(name)
		if name == "" {
			name = "Extra"
		}
		k := strings.ToLower(name)
		ce, ok := byKey[k]
		if !ok {
			ce = &CellExtra{Name: name, Mess: firstOf(mess, defaultMess)}
			byKey[k] = ce
			order = append(order, k)
		} else if ce.Mess == "" {
			ce.Mess = firstOf(mess, defaultMess)
		}
		return ce
	}
	for _, sum := range portal.SummarizeExtras(rows) {
		ce := ensure(sum.Name, sum.Mess)
		ce.Total = sum.Total
		ce.Availed = sum.Availed
		ce.Unavailed = sum.Unavailed
		if sum.RatePaise > 0 {
			ce.Rate = float64(sum.RatePaise) / 100
		}
	}
	delivSlots := map[string]bool{}
	soldSentAt := map[string][]time.Time{}
	for _, d := range delivs {
		if d.state == "lapsed" {
			continue
		}
		ce := ensure(d.extra, d.mess)
		k := strings.ToLower(ce.Name)
		delivSlots[d.slot] = true
		if d.state == "armed" {
			ce.Selling++
		} else {
			ce.Sold++
			soldSentAt[k] = append(soldSentAt[k], d.sentAt)
			if d.state == "sold" || d.state == "sending" {
				ce.Earned += d.amount
			}
		}
		ce.Slots = append(ce.Slots, ExtraSlot{
			Slot: d.slot, State: d.state, Amount: d.amount, Buyer: d.buyer, Task: d.task,
		})
	}
	taskSlots := map[string]bool{}
	for _, t := range tasks {
		if delivSlots[t.slot] {
			continue
		}
		taskSlots[t.slot] = true
		ce := ensure(t.extra, t.mess)
		ce.Selling++
		ce.Slots = append(ce.Slots, ExtraSlot{Slot: t.slot, State: "selling", Task: t.task})
	}
	for _, sc := range scheds {
		if delivSlots[sc.slot] || taskSlots[sc.slot] {
			continue
		}
		ce := ensure(sc.extra, "")
		ce.Scheduled++
		ce.Slots = append(ce.Slots, ExtraSlot{Slot: sc.slot, State: "scheduled", Schedule: sc.sched})
	}
	out := make([]CellExtra, 0, len(order))
	for _, k := range order {
		ce := byKey[k]
		_, _, _, avail := portal.AvailableExtras(rows, ce.Name, soldSentAt[k], ce.Selling+ce.Scheduled, loc)
		ce.Available = avail
		sort.SliceStable(ce.Slots, func(i, j int) bool {
			ni, nj := extraSlotNum(ce.Slots[i].Slot), extraSlotNum(ce.Slots[j].Slot)
			if ni != nj {
				return ni < nj
			}
			return ce.Slots[i].Slot < ce.Slots[j].Slot
		})
		out = append(out, *ce)
	}
	return out
}

func (s *Server) fillFriendMeals(ctx context.Context, sched *meals.Schedule, asks *asksCalc, out *SalesState, from string, now time.Time, loc *time.Location,
	running map[string]*CellTask, waiting map[string]*CellSchedule, sales map[string]store.DeliveryRecord) error {
	for _, w := range sched.Windows(now) {
		if now.Before(w.End) {
			out.FriendSlots = append(out.FriendSlots, toSlotOut(&w))
		}
	}
	if sc := s.Schedule(); sc.Next != nil && sc.Next.Date != out.Today {
		out.FriendSlots = append(out.FriendSlots, toSlotOut(sc.Next))
	}
	fms, err := s.FriendMeals(ctx, from)
	if err != nil {
		return err
	}
	tasks, err := s.SellTasksSince(ctx, now.AddDate(0, 0, -SalesDays-1))
	if err != nil {
		return err
	}
	last := map[string]store.SellTask{}
	for _, t := range tasks {
		k := t.Date + "|" + t.Meal
		if cur, ok := last[k]; !ok || t.CreatedAt.After(cur.CreatedAt) {
			last[k] = t
		}
	}
	for _, m := range fms {
		if s.cfg.Live().HiddenMeal(m.Slot) {
			continue
		}
		k := m.Date + "|" + m.Slot
		base, _, _ := strings.Cut(m.Slot, "#")
		f := FriendMealView{Date: m.Date, Meal: base, Slot: m.Slot, Friend: m.Friend, Extras: m.Extras, State: "ended", Task: running[k]}
		f.Opens, f.OpensAfter = s.opensAt(m.Date, base)
		f.Mess, f.Diet = (portal.Registration{Mess: m.Mess}).MessDiet()
		f.Ask = asks.estimate(m.Date, base, f.Mess, f.Diet)
		if day, err := time.ParseInLocation(time.DateOnly, m.Date, loc); err == nil {
			for _, w := range sched.Windows(day) {
				if w.Meal == base {
					f.Start, f.End = w.Start.Unix(), w.End.Unix()
				}
			}
		}
		if t, ok := last[k]; ok {
			f.Detail = t.Detail
			if t.State == store.TaskActive {
				f.State = "selling"
			}
		}
		if f.Schedule = waiting[k]; f.Schedule != nil && f.State == "ended" {
			f.State = "scheduled"
		}
		if d, ok := sales[k]; ok {
			f.State = map[string]string{"sent": "sold", "sending": "sending", "armed": "armed", "handed_off": "handoff"}[d.State]
			if f.State == "armed" && f.End > 0 && now.Unix() >= f.End {
				f.State = "ended"
			}
			f.Amount, _ = strconv.ParseFloat(d.Amount, 64)
			f.Buyer = d.BuyerName
			if f.Buyer == "" {
				f.Buyer = phoneFromJID(d.Peer)
			}
		}
		out.Friends = append(out.Friends, f)
	}
	return nil
}

func (s *Server) opensAt(date, meal string) (int64, string) {
	prev, ok := s.PrevMeal(date, meal)
	if !ok {
		return 0, ""
	}
	return prev.End.Unix(), prev.Meal
}

func anyAvailed(rs []portal.Registration) bool {
	for _, r := range rs {
		if r.Availed() {
			return true
		}
	}
	return false
}

func isExtraDelivery(d store.DeliveryRecord) bool {
	return store.IsExtraSlot(d.Meal) || d.Extra != ""
}

func isFriendDelivery(d store.DeliveryRecord) bool {
	return !isExtraDelivery(d) && strings.Contains(d.Meal, "#")
}

func saleTimestamp(d store.DeliveryRecord) int64 {
	if !d.PaidAt.IsZero() {
		return d.PaidAt.Unix()
	}
	if !d.SentAt.IsZero() {
		return d.SentAt.Unix()
	}
	if !d.ArmedAt.IsZero() {
		return d.ArmedAt.Unix()
	}
	return 0
}

func phoneFromJID(jid string) string {
	user, server, ok := strings.Cut(jid, "@")
	if !ok || server != "s.whatsapp.net" {
		return ""
	}
	user, _, _ = strings.Cut(user, ":")
	if user == "" || strings.Trim(user, "0123456789") != "" {
		return ""
	}
	return "+" + user
}

type asksCalc struct {
	serving map[string][]int
	pooled  map[string][]int
	recent  map[string][]int
}

func newAsks(ps []store.ServingPrices, recentFrom string) *asksCalc {
	a := &asksCalc{serving: map[string][]int{}, pooled: map[string][]int{}, recent: map[string][]int{}}
	for _, p := range ps {
		for _, d := range []string{p.Diet, ""} {
			a.serving[p.Date+"|"+p.Meal+"|"+p.Mess+"|"+d] = append(a.serving[p.Date+"|"+p.Meal+"|"+p.Mess+"|"+d], p.Prices...)
			a.pooled[p.Date+"|"+p.Meal+"|"+d] = append(a.pooled[p.Date+"|"+p.Meal+"|"+d], p.Prices...)
			if p.Date >= recentFrom && !p.Gala {
				a.recent[p.Meal+"|"+d] = append(a.recent[p.Meal+"|"+d], p.Prices...)
			}
		}
	}
	return a
}

func (a *asksCalc) estimate(date, meal, mess, diet string) *float64 {
	if diet != "" {
		if v := a.estimateIn(date, meal, mess, store.PriceDiet(diet)); v != nil {
			return v
		}
	}
	return a.estimateIn(date, meal, mess, "")
}

func (a *asksCalc) estimateIn(date, meal, mess, diet string) *float64 {
	for _, xs := range [][]int{a.serving[date+"|"+meal+"|"+mess+"|"+diet], a.pooled[date+"|"+meal+"|"+diet]} {
		if len(xs) >= minAsks {
			v := marketask.Quantile(xs, .5)
			return &v
		}
	}
	if xs := a.recent[meal+"|"+diet]; len(xs) > 0 {
		v := marketask.Quantile(xs, .5)
		return &v
	}
	return nil
}

func (a *asksCalc) market(meal, diet string) (MealMarket, bool) {
	xs := a.recent[meal+"|"+diet]
	if len(xs) == 0 {
		return MealMarket{}, false
	}
	return MealMarket{
		Meal: meal, Diet: diet,
		Q1: marketask.Quantile(xs, .25), Median: marketask.Quantile(xs, .5), Q3: marketask.Quantile(xs, .75),
		N: len(xs),
	}, true
}

// suppress unused config import check if needed
var _ = (*config.Config)(nil)
