package mcpserver

import (
	"context"
	"crypto/sha256"
	"fmt"
	"messwa/internal/store"
	"sort"
	"strings"
	"time"
)

// AttentionItem is one problem the seller has to act on. Kind is one of
// delivery, payment, refund, blocked, schedule, post, rule or whatsapp, so the dashboard
// can tag and colour it without matching on Title.
type AttentionItem struct {
	ID         string `json:"id"`
	Kind       string `json:"kind"`
	Title      string `json:"title"`
	Detail     string `json:"detail"`
	Date       string `json:"date,omitempty"`
	Meal       string `json:"meal,omitempty"`
	Task       int64  `json:"task,omitempty"`
	Account    bool   `json:"account,omitempty"`
	Resolvable bool   `json:"resolvable"`
	// Rule is the recurring rule a rule item is about.
	Rule int64 `json:"rule,omitempty"`
	// Buyer is the key of the buyer a refund or payment item is about, as the sale
	// view's buyers carry it, so the dashboard opens that buyer's sheet.
	Buyer string `json:"buyer,omitempty"`
	// Group and GroupName identify the group a failed post item was for.
	Group     string `json:"group,omitempty"`
	GroupName string `json:"group_name,omitempty"`
	// Amount is the refund due in rupees on a refund item, or the price
	// assumed on a payment item.
	Amount float64 `json:"amount,omitempty"`
	// Phone is the buyer's phone on a refund or payment item, when known.
	Phone string `json:"phone,omitempty"`
}

func (s *Server) Attention(ctx context.Context, user int64) ([]AttentionItem, error) {
	resolved, err := s.st.AttentionResolved(ctx, user)
	if err != nil {
		return nil, err
	}
	out := []AttentionItem{}
	addID := func(id, kind, title, detail, date, meal string, task int64, account, resolvable bool) {
		if !resolved[id] {
			out = append(out, AttentionItem{ID: id, Kind: kind, Title: title, Detail: detail, Date: date, Meal: meal, Task: task, Account: account, Resolvable: resolvable})
		}
	}
	add := func(kind, key, title, detail, date, meal string, task int64, account, resolvable bool) {
		addID(fmt.Sprintf("%x", sha256.Sum256([]byte(key+"|"+detail))), kind, title, detail, date, meal, task, account, resolvable)
	}
	ds, err := s.Deliveries(ctx)
	if err != nil {
		return nil, err
	}
	for _, d := range ds {
		if d.State == "sending" {
			detail := "They paid, but the QR may not have reached them. Ask before you resend it."
			if d.PaymentKind == store.PaidUnreadable {
				detail = "The QR may not have reached them, and WhatsApp didn't show how much they paid. Check your UPI app, then ask before you resend it."
			}
			add("delivery", "delivery:"+d.Date+d.Meal, "Check QR delivery", detail, d.Date, d.Meal, d.TaskID, false, true)
		}
		// The QR went out for a WhatsApp Pay message with no amount; only
		// your UPI app can say whether the money came.
		// A send still in doubt has the delivery item above instead, so one
		// sale raises one alert.
		if d.PaymentKind == store.PaidUnreadable && d.State == "sent" {
			p := s.person(ctx, d.Peer, d.PeerAlt, d.BuyerName)
			who := firstOf(p.Name, p.Phone, d.Peer)
			// The ID leaves out the detail, which names the buyer: a name
			// that changes later must not bring back a dismissed check.
			id := fmt.Sprintf("%x", sha256.Sum256([]byte("payment:"+d.Date+"|"+d.Meal+"|"+d.Peer+"|"+d.Amount)))
			n := len(out)
			addID(id, "payment", "Check payment",
				fmt.Sprintf("%s got the QR for ₹%s, but WhatsApp didn't show how much they paid. Check your UPI app.", who, strings.TrimSuffix(d.Amount, ".00")),
				d.Date, d.Meal, d.TaskID, false, true)
			if len(out) > n {
				out[n].Buyer = firstOf(p.Phone, d.Peer)
				out[n].Amount = rupeesStr(d.Amount)
				out[n].Phone = p.Phone
			}
		}
	}
	window := s.now().AddDate(0, 0, -30)
	tasks, err := s.st.SellTasksForAttention(ctx, window)
	if err != nil {
		return nil, err
	}
	var groupNames map[string]string
	groupNamesLoaded := false
	active := false
	for _, t := range tasks {
		if t.State == store.TaskActive {
			active = true
		}
		bs, err := s.st.SellTaskBuyers(ctx, t.ID)
		if err != nil {
			return nil, err
		}
		for _, b := range bs {
			if b.Refund == store.RefundUnknown {
				n := len(out)
				// The ID leaves out the detail, which names the buyer, so a
				// rename doesn't bring back a dismissed refund.
				key := fmt.Sprintf("refund:%d:%s|unknown", t.ID, b.Peer)
				addID(fmt.Sprintf("%x", sha256.Sum256([]byte(key))), "refund", "Refund due", fmt.Sprintf("Send what they paid back to %s, unless they got the meal. WhatsApp didn't show the amount; check your UPI app.", s.attentionWho(ctx, b)), t.Date, t.Meal, t.ID, false, true)
				if len(out) > n {
					p := s.person(ctx, b.Peer, b.Alt, "")
					out[n].Buyer = firstOf(p.Phone, b.Peer)
					out[n].Phone = p.Phone
				}
			}
			if amt := rupeesStr(b.Refund); amt > 0 {
				n := len(out)
				add("refund", fmt.Sprintf("refund:%d:%s", t.ID, b.Peer), "Refund due", fmt.Sprintf("Send ₹%s back to %s, unless they got the meal.", b.Refund, s.attentionWho(ctx, b)), t.Date, t.Meal, t.ID, false, true)
				if len(out) > n {
					p := s.person(ctx, b.Peer, b.Alt, "")
					out[n].Buyer = firstOf(p.Phone, b.Peer)
					out[n].Amount = amt
					out[n].Phone = p.Phone
				}
			}
		}
		if t.State == store.TaskFailed {
			add("blocked", fmt.Sprintf("task:%d", t.ID), "Sale blocked", t.Detail, t.Date, t.Meal, t.ID, false, true)
		}
		if t.State == store.TaskActive {
			posts, err := s.st.SellTaskOffers(ctx, t.ID)
			if err != nil {
				return nil, err
			}
			latest := map[string]store.SellOffer{}
			for _, p := range posts {
				if old, ok := latest[p.Group]; !ok || p.Seq > old.Seq {
					latest[p.Group] = p
				}
			}
			// In group order, so cards don't shuffle between refreshes.
			groups := make([]string, 0, len(latest))
			for g := range latest {
				groups = append(groups, g)
			}
			sort.Strings(groups)
			for _, group := range groups {
				p := latest[group]
				if p.State == store.OfferFailed {
					n := len(out)
					add("post", fmt.Sprintf("post:%d:%s:%d", t.ID, group, p.Seq), "Offer didn't post", p.Error, t.Date, t.Meal, t.ID, false, false)
					if len(out) > n {
						if !groupNamesLoaded {
							groupNames, _ = s.st.GroupNames(ctx)
							groupNamesLoaded = true
						}
						out[n].Group = group
						out[n].GroupName = groupNames[group]
					}
				}
			}
		}
	}
	schedules, err := s.st.SellSchedules(ctx, window)
	if err != nil {
		return nil, err
	}
	for _, sc := range schedules {
		if sc.State == store.ScheduleWaiting {
			active = true
		}
		if sc.State == store.ScheduleFailed {
			add("schedule", fmt.Sprintf("schedule:%d", sc.ID), "Schedule failed", sc.Detail, sc.Date, sc.Meal, 0, false, true)
		}
	}
	rules, err := s.RecurringRules(ctx, user)
	if err != nil {
		return nil, err
	}
	for _, r := range rules {
		if !r.Enabled || r.LastError == "" {
			continue
		}
		key := fmt.Sprintf("rule:%d:%d|%s", r.ID, r.Revision, r.LastError)
		id := fmt.Sprintf("%x", sha256.Sum256([]byte(key)))
		if !resolved[id] {
			out = append(out, AttentionItem{ID: id, Kind: "rule", Rule: r.ID, Title: "Recurring rule needs a look", Detail: r.Name + ": " + r.LastError, Resolvable: true})
		}
	}
	if active && s.Device != nil {
		if status, ok := s.Device.Status().(map[string]any); ok && status["connected"] == false {
			add("whatsapp", "whatsapp", "WhatsApp disconnected", "", "", "", 0, true, false)
		}
	}
	return out, nil
}

// attentionWho names a buyer the way the sale sheet does: the name you gave
// them, then their contact or push name, then their number.
func (s *Server) attentionWho(ctx context.Context, b store.SellBuyer) string {
	if b.Name != "" {
		return b.Name
	}
	p := s.person(ctx, b.Peer, b.Alt, "")
	if p.Name != "" {
		return p.Name
	}
	if p.Phone != "" {
		return p.Phone
	}
	return b.Peer
}

func (s *Server) ResolveAttention(ctx context.Context, user int64, id, kind string) error {
	return s.st.ResolveAttention(ctx, user, id, kind, s.now())
}
func (s *Server) ResolvedAttentionCount(ctx context.Context, user int64, kind string, since int64) (int, error) {
	return s.st.ResolvedAttentionCount(ctx, user, kind, since)
}
func (s *Server) PingHomeVisit(ctx context.Context, user int64) (int64, error) {
	return s.st.PingHomeVisit(ctx, user, s.now())
}
func (s *Server) HomeVisitSince(ctx context.Context, user int64) (int64, error) {
	return s.st.HomeVisitSince(ctx, user)
}
func (s *Server) AttentionSale(ctx context.Context, id int64) (*SaleView, error) {
	t, err := s.st.GetSellTask(ctx, id)
	if err != nil || t == nil {
		return nil, err
	}
	if s.boundUser != 0 && t.UserID != s.boundUser {
		return nil, nil
	}
	v, err := s.saleView(ctx, *t, s.now())
	return &v, err
}

// AttentionItemOut wraps AttentionItem with a concrete suggested next MCP call.
type AttentionItemOut struct {
	AttentionItem
	SuggestedAction string `json:"suggested_action,omitempty"`
}

// ParkedBuyerOut is a buyer on an active sell task who needs seller action.
type ParkedBuyerOut struct {
	TaskID    int64  `json:"task_id"`
	Date      string `json:"date"`
	Meal      string `json:"meal"`
	Buyer     string `json:"buyer"`
	Name      string `json:"name,omitempty"`
	Phone     string `json:"phone,omitempty"`
	Why       string `json:"why"`
	Ask       string `json:"ask,omitempty"`
	LastOffer string `json:"last_offer,omitempty"`
	Suggested string `json:"suggested_action,omitempty"`
}

// ActiveHandoffOut is a sale currently handed off to the seller.
type ActiveHandoffOut struct {
	TaskID    int64  `json:"task_id"`
	Date      string `json:"date"`
	Meal      string `json:"meal"`
	Buyer     string `json:"buyer"`
	Name      string `json:"name,omitempty"`
	Phone     string `json:"phone,omitempty"`
	Asked     string `json:"asked"`
	Suggested string `json:"suggested_action,omitempty"`
}

// RetryingScheduleOut is a waiting schedule that already failed at least once
// and is backing off until retry_at.
type RetryingScheduleOut struct {
	ID        int64  `json:"id"`
	Revision  int64  `json:"revision"`
	Date      string `json:"date"`
	Meal      string `json:"meal"`
	Extra     string `json:"extra,omitempty"`
	Attempts  int64  `json:"attempts"`
	RetryAt   string `json:"retry_at"`
	Detail    string `json:"detail,omitempty"`
	Suggested string `json:"suggested_action,omitempty"`
}

// AttentionSummary is the complete pull-based async error & action queue
// returned by get_attention and embedded in get_overview.
type AttentionSummary struct {
	Items                []AttentionItemOut    `json:"items"`
	Parked               []ParkedBuyerOut      `json:"parked"`
	Handoffs             []ActiveHandoffOut    `json:"handoffs"`
	RetryingSchedules    []RetryingScheduleOut `json:"retrying_schedules"`
	WhatsAppDisconnected bool                  `json:"whatsapp_disconnected"`
	SellTasksEnabled     bool                  `json:"sell_tasks_enabled"`
}

func suggestedActionFor(it AttentionItem) string {
	switch it.Kind {
	case "post":
		return "Call resend_sell_task_offer for this task_id and group, or cancel_sell_task."
	case "refund":
		return "Verify payment in your UPI app, refund if they did not receive the meal, then call resolve_attention with this id."
	case "payment":
		return "Check your UPI app (or inspect screenshot via get_sale_conversation / get_sale_message_media), then call resolve_attention with this id."
	case "delivery":
		return "Check get_sale_conversation and confirm with the buyer before resending the QR, then call resolve_attention with this id."
	case "blocked":
		return "Inspect the task with sell_task_status, fix the underlying issue, and call resolve_attention with this id."
	case "schedule":
		return "Check list_sell_schedules or re-plan with plan_sell_schedule, then call resolve_attention with this id."
	case "rule":
		return "Inspect the rule with list_recurring_rules and update or disable it with save_recurring_rule, then call resolve_attention with this id."
	case "whatsapp":
		return "Check get_account_status; relink with whatsapp_link (requires account scope) if logged out."
	default:
		return ""
	}
}

// BuildAttentionSummary aggregates Attention() items plus active parked buyers,
// active handoffs, retrying schedules, and WhatsApp/selling readiness flags.
func (s *Server) BuildAttentionSummary(ctx context.Context, userID int64) (AttentionSummary, error) {
	items, err := s.Attention(ctx, userID)
	if err != nil {
		return AttentionSummary{}, err
	}
	out := AttentionSummary{
		Items:             make([]AttentionItemOut, 0, len(items)),
		Parked:            []ParkedBuyerOut{},
		Handoffs:          []ActiveHandoffOut{},
		RetryingSchedules: []RetryingScheduleOut{},
		SellTasksEnabled:  s.sellEnabled(),
	}
	for _, it := range items {
		out.Items = append(out.Items, AttentionItemOut{
			AttentionItem:   it,
			SuggestedAction: suggestedActionFor(it),
		})
	}
	if s.Device != nil {
		if status, ok := s.Device.Status().(map[string]any); ok {
			if linked, _ := status["linked"].(bool); linked {
				if conn, _ := status["connected"].(bool); !conn {
					out.WhatsAppDisconnected = true
				}
			}
		}
	}

	// Active tasks: collect parked buyers (not already covered by a refund item)
	// and active handoffs.
	activeTasks, err := s.st.SellTasks(ctx, s.now().Add(-24*time.Hour))
	if err != nil {
		return out, err
	}
	for _, t := range activeTasks {
		if t.State == store.TaskActive {
			bs, berr := s.st.SellTaskBuyers(ctx, t.ID)
			if berr != nil {
				return out, berr
			}
			for _, b := range bs {
				if b.State == store.BuyerParked && b.Refund == "" {
					p := s.person(ctx, b.Peer, b.Alt, b.Name)
					var ask, offer string
					if b.BotMsgs > 0 && b.Ask > 0 {
						ask = store.FormatPaise(b.Ask)
					}
					if b.LastOffer > 0 {
						offer = store.FormatPaise(b.LastOffer)
					}
					out.Parked = append(out.Parked, ParkedBuyerOut{
						TaskID: t.ID, Date: t.Date, Meal: t.Meal,
						Buyer: firstOf(p.Phone, b.Peer), Name: p.Name, Phone: p.Phone,
						Why: b.Note, Ask: ask, LastOffer: offer,
						Suggested: "Inspect messages with get_sale_conversation, then either mark_sell_task_sold, set_sell_task_prices, or mute_sell_task_buyer.",
					})
				}
			}
		}
		d, dstate, derr := s.st.TaskDelivery(ctx, t.ID)
		if derr != nil {
			return out, derr
		}
		if d != nil && dstate == "handed_off" {
			name, _ := s.st.TaskBuyerName(ctx, t.ID)
			p := s.person(ctx, d.Peer, "", name)
			out.Handoffs = append(out.Handoffs, ActiveHandoffOut{
				TaskID: t.ID, Date: t.Date, Meal: t.Meal,
				Buyer: firstOf(p.Phone, d.Peer), Name: p.Name, Phone: p.Phone,
				Asked:     d.Amount,
				Suggested: "Inspect messages with get_sale_conversation; once paid call mark_sell_task_sold, or cancel_sell_task to drop.",
			})
		}
	}

	// Waiting schedules that are retrying after an error.
	scs, err := s.st.SellSchedules(ctx, s.now().Add(-24*time.Hour))
	if err != nil {
		return out, err
	}
	for _, sc := range scs {
		if sc.State == store.ScheduleWaiting && sc.Attempts > 0 && !sc.RetryAt.IsZero() {
			out.RetryingSchedules = append(out.RetryingSchedules, RetryingScheduleOut{
				ID: sc.ID, Revision: sc.Revision, Date: sc.Date, Meal: sc.Meal, Extra: sc.Extra,
				Attempts: sc.Attempts, RetryAt: s.fmt(sc.RetryAt), Detail: sc.Detail,
				Suggested: "Review the error detail; adjust or cancel via plan_sell_schedule or cancel_sell_schedule.",
			})
		}
	}
	return out, nil
}
