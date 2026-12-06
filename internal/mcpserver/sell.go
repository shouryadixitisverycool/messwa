package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"messwa/internal/config"
	"messwa/internal/market"
	"messwa/internal/repost"
	"messwa/internal/store"
)

// SellTasks starts and cancels sell tasks inside run. The rules a task
// follows (who it may message, the floor price, rate limits, the meal's end)
// are enforced there, not by these tools.
type SellTasks interface {
	Start(ctx context.Context, userID int64, date, meal string, minRupees, maxRupees int, handoff string) (int64, error)
	// Cancel stops a task. With revoke, the task's group posts are deleted
	// for everyone.
	Cancel(ctx context.Context, id int64, revoke bool) error
	// SetPrices changes an active task's price range in place.
	SetPrices(ctx context.Context, id int64, minRupees, maxRupees int) error
}

// SellStarterWithOptions is an optional SellTasks capability supporting
// explicit autopilot alongside handoff.
type SellStarterWithOptions interface {
	StartWithOptions(ctx context.Context, userID int64, date, meal string, minRupees, maxRupees int, handoff string, autopilot bool) (int64, error)
}

// SellScheduler starts a sell task now, or schedules it for [sell]
// list_at around a meal that hasn't started. The dashboard's sell buttons
// use it.
type SellScheduler interface {
	// StartOrSchedule returns a task id and a zero time when the task
	// started now, or a schedule id and when its task will start.
	// Autopilot carries to the task; see store.SellTask.Autopilot.
	StartOrSchedule(ctx context.Context, userID int64, date, meal string, minRupees, maxRupees int, autopilot bool) (int64, time.Time, error)
	// CancelSchedule drops a schedule that hasn't started its task.
	CancelSchedule(ctx context.Context, id int64) error
	// SetScheduleAutopilot turns autopilot on or off for a waiting
	// schedule: its task will skip buyers who would need you.
	SetScheduleAutopilot(ctx context.Context, id int64, on bool) error
	// SetScheduleIgnoreUnregistered turns ignoring unregistered meals on
	// or off for a waiting schedule: when on, firing against an
	// unregistered or cancelled meal skips quietly instead of warning.
	SetScheduleIgnoreUnregistered(ctx context.Context, id int64, on bool) error
	// StartNow starts a task straight away, on autopilot or not, and
	// returns a zero time. While the meal before is still served it
	// schedules the task for when that meal ends instead and returns the
	// schedule id and that time.
	StartNow(ctx context.Context, userID int64, date, meal string, minRupees, maxRupees int, autopilot, ignoreUnregistered bool) (int64, time.Time, error)
}

// SchedulePlanner adds optimistic edits and explicit posting times to the planner.
type SchedulePlanner interface {
	PlanSchedule(ctx context.Context, userID, id, revision int64, date, meal string, min, max int, at time.Time, autopilot, ignoreUnregistered bool) (int64, time.Time, error)
	CancelPlannedSchedule(ctx context.Context, id, revision int64) error
}

// ExtraSaleResult reports what StartExtras created and the live portal counts
// it verified against.
type ExtraSaleResult struct {
	IDs               []int64   `json:"ids"`
	Slots             []string  `json:"slots"`
	At                time.Time `json:"-"`
	Extra             string    `json:"extra"`
	Count             int       `json:"count"`
	VerifiedTotal     int       `json:"verified_total"`
	VerifiedUnavailed int       `json:"verified_unavailed"`
	VerifiedAvailable int       `json:"verified_available"`
}

// ExtraSeller sells registered meal extras (such as Kadamba dinner eggs)
// separately from the main meal, verifying registered counts against the mess
// portal API first.
type ExtraSeller interface {
	StartExtras(ctx context.Context, userID int64, date, meal, extraName string, count, minRupees, maxRupees int, at time.Time, startNow, autopilot, ignoreUnregistered bool) (ExtraSaleResult, error)
}

// ExtraSeller returns what sells registered extras separately while sell tasks are on.
func (s *Server) ExtraSeller() (ExtraSeller, error) {
	sell, err := s.SellControl()
	if err != nil {
		return nil, err
	}
	es, ok := sell.(ExtraSeller)
	if !ok {
		return nil, errors.New("this messwa can't sell extras separately")
	}
	return es, nil
}

// QueueReporter is an optional SellTasks capability that reports a task's
// cross-account posting queue position while waiting for its first group slot.
type QueueReporter interface {
	QueueStatus(id int64) (pos, total, waitPos int, nextAt time.Time, ok bool)
}

// QueueStanding is a task's place in the cross-account posting order for
// its meal, for the admin's live view.
type QueueStanding struct {
	Bucket   string
	Rank     int
	Total    int
	State    string
	LongShot bool
	WavePos  int
	Lead     float64
	Order    float64
	Groups   int
	Posted   int
	NextAt   time.Time
	// Pooled is set when the task shares the posts of another meal in its
	// pool, whose standing this is.
	Pooled bool
}

// StandingReporter is an optional SellTasks capability that reports where a
// task stands in the cross-account posting order.
type StandingReporter interface {
	QueueStanding(id int64) (QueueStanding, bool)
}

// QueueStanding reports active task id's place in the posting order, when
// this messwa coordinates posts across accounts.
func (s *Server) QueueStanding(id int64) (QueueStanding, bool) {
	r, ok := s.sell.(StandingReporter)
	if !ok {
		return QueueStanding{}, false
	}
	return r.QueueStanding(id)
}

// SetSellTasks adds the sell task tools while the sell_tasks setting is on.
func (s *Server) SetSellTasks(t SellTasks) { s.sell = t }

func (s *Server) sellEnabled() bool { return s.sell != nil && s.cfg.Live().MCP.SellTasks }

const sellInstructions = `

Sell tasks (your account only) sell one of your registered meals through WhatsApp. start_sell_task checks the registration and posts an offer in the mess groups set in messwa's settings. To sell registered meal extras (such as Kadamba dinner eggs) separately from the main meal, use start_extra_sell_task, which verifies registered/unavailed counts against the mess portal API and starts or schedules pooled extra slots. With [sell] accept_plain_dms in config.toml, people who DM about the offer without quoting it count as replies too. With [sell] message_buy_posts (on by default), the task also privately replies to open buy posts in the groups for the same meal, date, mess and diet (a post naming no mess or diet counts) and queues those people as buyers, at most 10 per task and never the same person twice. When config.toml sets [sell] buyers = "unsaved_only", replies from saved contacts are skipped and they get nothing. With max_price above min_price, the task negotiates with everyone who replies privately to a post, all at once: it opens at max_price and meets buyers anywhere down to min_price; with [sell] smart_haggle it holds at the meal's usual price and comes down toward min_price only in the meal's last 2 hours. It never quotes, agrees or accepts less than min_price. Buyers who agree pay one at a time; the first matching WhatsApp Pay payment gets the meal's QR, and the offer posts get a ✅. With [sell] accept_payment_images (on unless config.toml turns it off), an image the paying buyer sends after the payment prompt also counts as payment; sell_task_status marks it unverified. With it on, the pay message no longer rules out GPay or UPI, a buyer asking to pay by UPI counts as agreeing, a negotiating task tells a paying buyer who has no WhatsApp Pay to pay the number, and asks a buyer who says they paid but sent no image for the screenshot. With [sell] upi also set to the user's UPI ID, the pay message comes with a UPI QR for the exact agreed price and asks for the screenshot. Autopilot tasks count screenshots too. With [sell] accept_truncated_payments (on by default), and always on autopilot, a WhatsApp Pay message whose amount stays unreadable counts as payment of the agreed price (or the last ask, for a buyer who pays before agreeing); the sale is marked unverified and attention lists a payment check. With [sell] accept_unreadable_payments (off by default), a screenshot the bot couldn't read counts as payment of the agreed price, except on autopilot. With max_price equal to min_price it just asks that price. Buyers the bot can't handle (unreadable messages, still too low after its lowest price, asking twice to pay another way) are listed in needs_you, along with buyers whose payment it could not honour and the amount to refund. With handoff "on_reply" the task stops at the first private reply and sends that buyer nothing; with "on_agreement" it negotiates and hands over the first buyer who agrees, at the agreed price, then keeps posting and haggling: a buyer who agrees more takes the handoff, and the earlier buyer is told not to pay. Once the handed-off buyer pays the user, record it with mark_sell_task_sold, or a higher offer can still take the handoff. sell_task_status shows who to message. While the task is active it reposts the offer in a group once the last copy has dropped out of view (once enough messages, or other sellers' listings for the same meal and mess, came in after it; time alone never triggers one), up to max_reposts per group and never in the meal's last 15 minutes. Replies to any copy count. sell_task_status lists every copy and when each group gets its next one, and why. A task ends when the meal sells, when it hands off on reply, when it is cancelled, or when the meal ends. Check on it with sell_task_status and stop it with cancel_sell_task. sell_task_events lists what happened in a time window, to the second. To change an active task's prices, use set_sell_task_prices rather than cancelling and starting again: the posts, buyers and haggles carry on, and buyers mid-haggle get the new range on their next message. Prices the bot already quoted or agreed with a buyer stand even if the new floor is higher. Lowering the floor lists buyers whose last offer now meets it under needs_you; the bot doesn't message them. Change prices only when the user asked. Start a task only when the user asked you to sell that meal, at the prices they gave.`

func ptr[T any](v T) *T { return &v }

type StartSellIn struct {
	Date            string `json:"date" jsonschema:"meal date, YYYY-MM-DD"`
	Meal            string `json:"meal" jsonschema:"breakfast, lunch, snacks or dinner"`
	MinPrice        int    `json:"min_price" jsonschema:"lowest price in rupees to accept; never quoted or accepted below this"`
	MaxPrice        int    `json:"max_price" jsonschema:"price in rupees to open at; above min_price the task negotiates down from it"`
	Handoff         string `json:"handoff,omitempty" jsonschema:"never (default): the task runs the whole sale. on_reply: the first private reply ends the task and hands that buyer's chat to the user; the bot sends them nothing. on_agreement: the task negotiates, then hands over the first buyer who agrees, at the agreed price, without asking them to pay; it keeps selling, and a buyer who agrees more takes the handoff, until the meal is marked sold"`
	Autopilot       bool   `json:"autopilot,omitempty" jsonschema:"skip buyers who would need you; cannot be combined with handoff other than never"`
	ScheduleIfEarly bool   `json:"schedule_if_early,omitempty" jsonschema:"if the previous meal has not ended yet, schedule for when it ends instead of failing with TOO_EARLY_TO_POST (default false)"`
}

type StartExtraSellIn struct {
	Date               string `json:"date" jsonschema:"meal date, YYYY-MM-DD"`
	Meal               string `json:"meal" jsonschema:"breakfast, lunch, snacks or dinner"`
	Extra              string `json:"extra" jsonschema:"extra name as registered on the mess portal, e.g. Egg"`
	Count              int    `json:"count" jsonschema:"how many registered extras to sell (verified against the mess portal)"`
	MinPrice           int    `json:"min_price" jsonschema:"lowest price per extra in whole rupees"`
	MaxPrice           int    `json:"max_price" jsonschema:"opening price per extra in whole rupees"`
	At                 string `json:"at,omitempty" jsonschema:"optional explicit posting time ('YYYY-MM-DD HH:MM', 'HH:MM', or RFC 3339 in the configured timezone)"`
	StartNow           bool   `json:"start_now,omitempty" jsonschema:"post straight away if the previous meal has ended; otherwise follows list_at"`
	Autopilot          bool   `json:"autopilot,omitempty" jsonschema:"skip buyers who would need you"`
	IgnoreUnregistered *bool  `json:"ignore_unregistered,omitempty" jsonschema:"skip quietly if the meal is unregistered or cancelled when a schedule fires (default true)"`
}

type StartExtraSellOut struct {
	TaskIDs           []int64  `json:"task_ids,omitempty"`
	ScheduleIDs       []int64  `json:"schedule_ids,omitempty"`
	Slots             []string `json:"slots"`
	ScheduledFor      string   `json:"scheduled_for,omitempty"`
	Extra             string   `json:"extra"`
	Count             int      `json:"count"`
	VerifiedTotal     int      `json:"verified_total"`
	VerifiedUnavailed int      `json:"verified_unavailed"`
	VerifiedAvailable int      `json:"verified_available"`
}

type SellTaskIn struct {
	ID int64 `json:"id,omitempty" jsonschema:"task id; omit for every active and recent task"`
}

type CancelSellIn struct {
	ID        int64 `json:"id"`
	KeepPosts bool  `json:"keep_posts,omitempty" jsonschema:"leave the task's offer posts up in the groups; by default cancelling deletes them for everyone"`
}

type SetSellPricesIn struct {
	ID       int64 `json:"id"`
	MinPrice int   `json:"min_price" jsonschema:"new lowest price in rupees to accept"`
	MaxPrice int   `json:"max_price" jsonschema:"new price in rupees to open at; new buyers and reposts use it"`
}

// SellPriceChangeOut is one range edit on a task.
type SellPriceChangeOut struct {
	At       string `json:"at"`
	MinPrice string `json:"min_price"`
	MaxPrice string `json:"max_price"`
	WasMin   string `json:"was_min_price"`
	WasMax   string `json:"was_max_price"`
}

type SellOfferOut struct {
	Group       string `json:"group"`
	Copy        int    `json:"copy" jsonschema:"0 for the first copy in this group, then 1, 2... for each repost"`
	Current     bool   `json:"current,omitempty" jsonschema:"the group's latest copy, the one buyers see"`
	State       string `json:"state" jsonschema:"posting (sent, not confirmed), posted or failed"`
	PostedAt    string `json:"posted_at"`
	Error       string `json:"error,omitempty" jsonschema:"why a failed copy did not send"`
	Revoked     string `json:"revoked,omitempty" jsonschema:"when the copy was deleted for everyone after the task was cancelled"`
	RevokeError string `json:"revoke_error,omitempty"`
}

// SellRepostOut is when a group gets its next fresh copy of the offer.
type SellRepostOut struct {
	Group   string `json:"group"`
	Reposts int    `json:"reposts" jsonschema:"fresh copies posted in this group so far"`
	// Counted after the current copy, from the group log.
	MessagesAfter int    `json:"messages_after,omitempty" jsonschema:"messages that came in after the current copy"`
	ListingsAfter int    `json:"listings_after,omitempty" jsonschema:"other sellers' listings for this meal at this mess after the current copy"`
	Due           bool   `json:"due,omitempty" jsonschema:"a fresh copy goes out within the next half minute"`
	NextAt        string `json:"next_at,omitempty" jsonschema:"when the next copy goes out, once a message or listing count was reached; empty while the group waits for one"`
	Why           string `json:"why"`
	Stopped       bool   `json:"stopped,omitempty" jsonschema:"this group gets no more copies; why says why"`
}

type SellBuyerOut struct {
	Person
	State    string `json:"state" jsonschema:"queued, negotiating, agreed (waiting for their turn to pay), offered (asked to pay), passed, timed_out, bought, skipped, told_sold, parked (needs the user), or handed_off"`
	Asked    string `json:"asked,omitempty" jsonschema:"price asked in the payment prompt, INR"`
	PayUntil string `json:"pay_until,omitempty"`
	// Negotiation, for a task with a price range.
	Ask        string `json:"ask,omitempty" jsonschema:"the bot's latest price to this buyer, INR"`
	LastOffer  string `json:"last_offer,omitempty" jsonschema:"the buyer's latest offer, INR"`
	Rounds     int    `json:"rounds,omitempty" jsonschema:"counter-offers the bot made"`
	Agreed     string `json:"agreed,omitempty" jsonschema:"price agreed, INR"`
	QuietUntil string `json:"quiet_until,omitempty" jsonschema:"when a negotiating buyer times out if they stay quiet"`
	Note       string `json:"note,omitempty" jsonschema:"why the buyer needs the user"`
	Muted      bool   `json:"muted,omitempty" jsonschema:"the bot sends this buyer nothing for the task; see mute_sell_task_buyer"`
}

// SellNeedsYouOut is a buyer the bot stopped talking to.
type SellNeedsYouOut struct {
	Buyer     Person `json:"buyer"`
	ChatLink  string `json:"chat_link,omitempty" jsonschema:"wa.me link to the buyer's chat; empty when WhatsApp hides their number"`
	Why       string `json:"why"`
	Ask       string `json:"ask,omitempty" jsonschema:"the bot's latest price to them, INR"`
	LastOffer string `json:"last_offer,omitempty" jsonschema:"their latest offer, INR"`
	Refund    string `json:"refund,omitempty" jsonschema:"a payment the bot could not honour, INR, or unknown when WhatsApp didn't show the amount (check the UPI app); send it back unless they get the meal"`
}

type SellSaleOut struct {
	Buyer  string `json:"buyer"`
	Amount string `json:"amount"`
	State  string `json:"state" jsonschema:"armed (waiting for payment), sending (payment claimed, QR going out), sent, or handed_off"`
}

// SellHandoffOut is the buyer a task handed to the user.
type SellHandoffOut struct {
	Buyer    Person   `json:"buyer"`
	ChatLink string   `json:"chat_link,omitempty" jsonschema:"wa.me link to the buyer's chat; empty when WhatsApp hides their number"`
	Asked    string   `json:"asked" jsonschema:"price the offer asked, INR; with on_agreement, the price the buyer agreed"`
	Others   []Person `json:"also_replied" jsonschema:"other buyers who replied before the handoff, in reply order"`
	// Finish is what the user runs once they agree a price, with run stopped.
	Finish string `json:"finish" jsonschema:"how to finish or drop the sale from the command line"`
}

type SellTaskOut struct {
	ID          int64          `json:"id"`
	Date        string         `json:"date"`
	Meal        string         `json:"meal"`
	Extra       string         `json:"extra,omitempty"`
	ForFriend   bool           `json:"for_friend,omitempty"`
	Friend      string         `json:"friend,omitempty"`
	Mess        string         `json:"mess,omitempty"`
	Diet        string         `json:"diet,omitempty"`
	State       string         `json:"state" jsonschema:"active, sold, handed_off, cancelled, expired, or failed"`
	Autopilot   bool           `json:"autopilot,omitempty"`
	Detail      string         `json:"detail,omitempty"`
	MinPrice    string         `json:"min_price"`
	MaxPrice    string         `json:"max_price"`
	Target      string         `json:"target_price,omitempty" jsonschema:"the price a negotiation holds at until time runs short, from the meal's usual price"`
	LowestPrice string         `json:"lowest_price,omitempty" jsonschema:"the lowest price the bot accepts right now during negotiation"`
	Held        bool           `json:"held,omitempty" jsonschema:"true while competing buyers hold the negotiation at target_price"`
	SmartHaggle bool           `json:"smart_haggle,omitempty"`
	Handoff     string         `json:"handoff" jsonschema:"never, on_reply or on_agreement"`
	Started     string         `json:"started"`
	Ends        string         `json:"ends"`
	Ended       string         `json:"ended,omitempty"`
	Offers      []SellOfferOut `json:"offers"`
	// PriceChanges are set_sell_task_prices edits, oldest first.
	PriceChanges []SellPriceChangeOut `json:"price_changes,omitempty"`
	// Reposts, per group, while the task is active.
	Reposts []SellRepostOut `json:"reposts,omitempty"`
	Buyers  []SellBuyerOut  `json:"buyers"`
	Sale    *SellSaleOut    `json:"sale,omitempty"`
	// NeedsYou are buyers the bot handed to the user without ending the
	// task, and buyers who paid when the bot could not sell to them.
	NeedsYou []SellNeedsYouOut `json:"needs_you,omitempty"`
	// HandedOff is set once the task handed a buyer to the user.
	HandedOff *SellHandoffOut `json:"handed_off,omitempty"`
	// Queue is set while the task is waiting in the cross-account posting queue.
	Queue        *SellQueueOut `json:"queue,omitempty"`
	Scheduled    bool          `json:"scheduled,omitempty"`
	ScheduleID   int64         `json:"schedule_id,omitempty"`
	ScheduledFor string        `json:"scheduled_for,omitempty"`
}

// SellQueueOut describes a task's position in the cross-account posting queue.
type SellQueueOut struct {
	Position int    `json:"position"`
	Total    int    `json:"total"`
	WaitPos  int    `json:"wait_pos,omitempty"`
	NextAt   string `json:"next_at,omitempty"`
}

type SellTasksOut struct {
	Now   string        `json:"now"`
	Tasks []SellTaskOut `json:"tasks"`
}

func (s *Server) sellAdmin(ctx context.Context, req *mcp.CallToolRequest) (int64, error) {
	u, _, _, err := s.sellGate(ctx, req, true)
	if err != nil {
		return 0, err
	}
	return u.ID, nil
}

func (s *Server) startSellTask(ctx context.Context, req *mcp.CallToolRequest, in StartSellIn) (*mcp.CallToolResult, SellTaskOut, error) {
	start := time.Now()
	u, _, tokID, err := s.sellGate(ctx, req, true)
	if err != nil {
		return nil, SellTaskOut{}, err
	}
	if in.Autopilot && in.Handoff != "" && in.Handoff != "never" {
		err = mcpErr(ErrCodeInvalidInput, "autopilot cannot be combined with handoff", false, "Set autopilot=false or omit handoff.", nil)
		s.auditLog(u.ID, tokID, "start_sell_task", start, err)
		return nil, SellTaskOut{}, err
	}
	if s.Scoped() && !config.PicksGroups(s.cfg.Live()) {
		err = mcpErr(ErrCodeNeedsGroups, "pick the groups to post in first", false, "Call get_settings to list joined groups, then set sell.groups or sell.group_count via update_settings (requires account scope).", nil)
		s.auditLog(u.ID, tokID, "start_sell_task", start, err)
		return nil, SellTaskOut{}, err
	}
	if in.ScheduleIfEarly && in.Handoff != "" && in.Handoff != "never" {
		err = mcpErr(ErrCodeInvalidInput, "schedule_if_early is only supported with handoff='never'", false, "Use plan_sell_schedule or omit handoff.", nil)
		s.auditLog(u.ID, tokID, "start_sell_task", start, err)
		return nil, SellTaskOut{}, err
	}
	if in.ScheduleIfEarly {
		if opens := s.ListOpens(in.Date, in.Meal); !opens.IsZero() && s.now().Before(opens) {
			sc, serr := s.SellScheduler()
			if serr != nil {
				serr = mapError(serr)
				s.auditLog(u.ID, tokID, "start_sell_task", start, serr)
				return nil, SellTaskOut{}, serr
			}
			id, at, serr := sc.StartNow(ctx, u.ID, in.Date, in.Meal, in.MinPrice, in.MaxPrice, in.Autopilot, true)
			if serr != nil {
				serr = mapError(serr)
				s.auditLog(u.ID, tokID, "start_sell_task", start, serr)
				return nil, SellTaskOut{}, serr
			}
			if !at.IsZero() {
				out := SellTaskOut{
					Date:         in.Date,
					Meal:         in.Meal,
					State:        "scheduled",
					Autopilot:    in.Autopilot,
					MinPrice:     store.FormatPaise(int64(in.MinPrice) * 100),
					MaxPrice:     store.FormatPaise(int64(in.MaxPrice) * 100),
					Handoff:      "never",
					Scheduled:    true,
					ScheduleID:   id,
					ScheduledFor: s.fmt(at),
					Offers:       []SellOfferOut{},
					Buyers:       []SellBuyerOut{},
				}
				s.auditLog(u.ID, tokID, "start_sell_task", start, nil)
				return nil, out, nil
			}
			out, serr := s.sellTask(ctx, id)
			if serr != nil {
				serr = mapError(serr)
			}
			s.auditLog(u.ID, tokID, "start_sell_task", start, serr)
			return nil, out, serr
		}
	}
	var id int64
	if opt, ok := s.sell.(SellStarterWithOptions); ok {
		id, err = opt.StartWithOptions(ctx, u.ID, in.Date, in.Meal, in.MinPrice, in.MaxPrice, in.Handoff, in.Autopilot)
	} else {
		id, err = s.sell.Start(ctx, u.ID, in.Date, in.Meal, in.MinPrice, in.MaxPrice, in.Handoff)
	}
	if err != nil {
		err = mapError(err)
		s.auditLog(u.ID, tokID, "start_sell_task", start, err)
		return nil, SellTaskOut{}, err
	}
	out, err := s.sellTask(ctx, id)
	if err != nil {
		err = mapError(err)
	}
	s.auditLog(u.ID, tokID, "start_sell_task", start, err)
	return nil, out, err
}

func (s *Server) startExtraSellTask(ctx context.Context, req *mcp.CallToolRequest, in StartExtraSellIn) (*mcp.CallToolResult, StartExtraSellOut, error) {
	start := time.Now()
	u, _, tokID, err := s.sellGate(ctx, req, true)
	if err != nil {
		return nil, StartExtraSellOut{}, err
	}
	if s.Scoped() && !config.PicksGroups(s.cfg.Live()) {
		err = mcpErr(ErrCodeNeedsGroups, "pick the groups to post in first", false, "Call get_settings to list joined groups, then set sell.groups or sell.group_count via update_settings (requires account scope).", nil)
		s.auditLog(u.ID, tokID, "start_extra_sell_task", start, err)
		return nil, StartExtraSellOut{}, err
	}
	if in.StartNow && strings.TrimSpace(in.At) != "" {
		err = mcpErr(ErrCodeInvalidInput, "pass either start_now or at, not both", false, "Omit at when start_now is true.", nil)
		s.auditLog(u.ID, tokID, "start_extra_sell_task", start, err)
		return nil, StartExtraSellOut{}, err
	}
	var at time.Time
	if strings.TrimSpace(in.At) != "" {
		at, err = s.parseWhen(in.At, s.now())
		if err != nil {
			err = mcpErr(ErrCodeInvalidInput, "at: "+err.Error(), false, "Use 'YYYY-MM-DD HH:MM', 'HH:MM', or RFC 3339.", nil)
			s.auditLog(u.ID, tokID, "start_extra_sell_task", start, err)
			return nil, StartExtraSellOut{}, err
		}
	}
	es, err := s.ExtraSeller()
	if err != nil {
		err = mapError(err)
		s.auditLog(u.ID, tokID, "start_extra_sell_task", start, err)
		return nil, StartExtraSellOut{}, err
	}
	ignoreUnreg := in.IgnoreUnregistered == nil || *in.IgnoreUnregistered
	res, err := es.StartExtras(ctx, u.ID, in.Date, in.Meal, in.Extra, in.Count, in.MinPrice, in.MaxPrice, at, in.StartNow, in.Autopilot, ignoreUnreg)
	if err != nil {
		err = mapError(err)
		s.auditLog(u.ID, tokID, "start_extra_sell_task", start, err)
		return nil, StartExtraSellOut{}, err
	}
	out := StartExtraSellOut{
		Slots:             res.Slots,
		ScheduledFor:      s.fmt(res.At),
		Extra:             res.Extra,
		Count:             res.Count,
		VerifiedTotal:     res.VerifiedTotal,
		VerifiedUnavailed: res.VerifiedUnavailed,
		VerifiedAvailable: res.VerifiedAvailable,
	}
	if res.At.IsZero() {
		out.TaskIDs = res.IDs
	} else {
		out.ScheduleIDs = res.IDs
	}
	s.auditLog(u.ID, tokID, "start_extra_sell_task", start, nil)
	return nil, out, nil
}

func (s *Server) sellTaskStatus(ctx context.Context, req *mcp.CallToolRequest, in SellTaskIn) (*mcp.CallToolResult, SellTasksOut, error) {
	if _, _, _, err := s.readPrivate(ctx, req); err != nil {
		return nil, SellTasksOut{}, err
	}
	out := SellTasksOut{Now: s.fmt(s.now()), Tasks: []SellTaskOut{}}
	if in.ID != 0 {
		t, err := s.sellTask(ctx, in.ID)
		if err != nil {
			return nil, SellTasksOut{}, mapError(err)
		}
		out.Tasks = append(out.Tasks, t)
		return nil, out, nil
	}
	tasks, err := s.st.SellTasks(ctx, s.now().Add(-24*time.Hour))
	if err != nil {
		return nil, SellTasksOut{}, mapError(err)
	}
	for _, t := range tasks {
		if s.boundUser != 0 && t.UserID != s.boundUser {
			continue
		}
		o, err := s.sellTaskOut(ctx, t)
		if err != nil {
			return nil, SellTasksOut{}, mapError(err)
		}
		out.Tasks = append(out.Tasks, o)
	}
	return nil, out, nil
}

func (s *Server) cancelSellTask(ctx context.Context, req *mcp.CallToolRequest, in CancelSellIn) (*mcp.CallToolResult, SellTaskOut, error) {
	start := time.Now()
	u, _, tokID, err := s.sellGate(ctx, req, true)
	if err != nil {
		return nil, SellTaskOut{}, err
	}
	if s.boundUser != 0 {
		t, gerr := s.st.GetSellTask(ctx, in.ID)
		if gerr != nil {
			gerr = mapError(gerr)
			s.auditLog(u.ID, tokID, "cancel_sell_task", start, gerr)
			return nil, SellTaskOut{}, gerr
		}
		if t == nil || t.UserID != s.boundUser {
			err = mapError(fmt.Errorf("no sell task %d", in.ID))
			s.auditLog(u.ID, tokID, "cancel_sell_task", start, err)
			return nil, SellTaskOut{}, err
		}
	}
	if err := s.sell.Cancel(ctx, in.ID, !in.KeepPosts); err != nil {
		err = mapError(err)
		s.auditLog(u.ID, tokID, "cancel_sell_task", start, err)
		return nil, SellTaskOut{}, err
	}
	out, err := s.sellTask(ctx, in.ID)
	if err != nil {
		err = mapError(err)
	}
	s.auditLog(u.ID, tokID, "cancel_sell_task", start, err)
	return nil, out, err
}

func (s *Server) setSellTaskPrices(ctx context.Context, req *mcp.CallToolRequest, in SetSellPricesIn) (*mcp.CallToolResult, SellTaskOut, error) {
	start := time.Now()
	u, _, tokID, err := s.sellGate(ctx, req, true)
	if err != nil {
		return nil, SellTaskOut{}, err
	}
	if s.boundUser != 0 {
		t, gerr := s.st.GetSellTask(ctx, in.ID)
		if gerr != nil {
			gerr = mapError(gerr)
			s.auditLog(u.ID, tokID, "set_sell_task_prices", start, gerr)
			return nil, SellTaskOut{}, gerr
		}
		if t == nil || t.UserID != s.boundUser {
			err = mapError(fmt.Errorf("no sell task %d", in.ID))
			s.auditLog(u.ID, tokID, "set_sell_task_prices", start, err)
			return nil, SellTaskOut{}, err
		}
	}
	if err := s.sell.SetPrices(ctx, in.ID, in.MinPrice, in.MaxPrice); err != nil {
		err = mapError(err)
		s.auditLog(u.ID, tokID, "set_sell_task_prices", start, err)
		return nil, SellTaskOut{}, err
	}
	out, err := s.sellTask(ctx, in.ID)
	if err != nil {
		err = mapError(err)
	}
	s.auditLog(u.ID, tokID, "set_sell_task_prices", start, err)
	return nil, out, err
}

func (s *Server) sellTask(ctx context.Context, id int64) (SellTaskOut, error) {
	t, err := s.st.GetSellTask(ctx, id)
	if err != nil {
		return SellTaskOut{}, err
	}
	if t == nil || (s.boundUser != 0 && t.UserID != s.boundUser) {
		return SellTaskOut{}, fmt.Errorf("no sell task %d", id)
	}
	return s.sellTaskOut(ctx, *t)
}

// nextRepost is the same decision the running task makes about a group's
// copies, from the same group log.
func (s *Server) nextRepost(ctx context.Context, rules repost.Rules, group string, copies []repost.Copy, end time.Time) SellRepostOut {
	current := copies[0]
	for _, c := range copies {
		if c.Seq > current.Seq {
			current = c
		}
	}
	var act repost.Activity
	if current.State != repost.Failed {
		if a, known, err := s.st.After(ctx, current.Group, current.ID); err == nil {
			act = repost.Activity{Known: known, Messages: a.Messages, Listings: a.Listings}
		}
	}
	n := repost.Plan(rules, copies, act, s.now(), end)
	return SellRepostOut{Group: group, Reposts: n.Reposts, MessagesAfter: n.Messages, ListingsAfter: n.Listings,
		Due: n.Due, NextAt: s.fmt(n.At), Why: n.Why(rules), Stopped: n.Stopped != ""}
}

func (s *Server) sellTaskOut(ctx context.Context, t store.SellTask) (SellTaskOut, error) {
	out := SellTaskOut{
		ID: t.ID, Date: t.Date, Meal: t.Meal, Extra: t.Extra, Mess: t.Mess, Diet: t.Diet, State: t.State, Autopilot: t.Autopilot, Detail: t.Detail,
		MinPrice: store.FormatPaise(t.MinPaise), MaxPrice: store.FormatPaise(t.MaxPaise), Handoff: t.Handoff,
		Started: s.fmt(t.CreatedAt), Ends: s.fmt(t.EndsAt), Ended: s.fmt(t.EndedAt),
		Offers: []SellOfferOut{}, Buyers: []SellBuyerOut{},
	}
	if store.IsFriendSlot(t.Meal) {
		out.ForFriend = true
		if f, ferr := s.st.FriendMeal(ctx, t.Date, t.Meal); ferr == nil && f != nil {
			out.Friend = f.Friend
		}
	}
	smart := s.cfg.Live().Sell.SmartHaggle
	out.SmartHaggle = smart
	if t.TargetPaise > 0 && t.MaxPaise > t.MinPaise && smart {
		out.Target = store.FormatPaise(t.TargetPaise)
	}
	if t.State == store.TaskActive {
		if qr, ok := s.sell.(QueueReporter); ok {
			if pos, total, waitPos, nextAt, queued := qr.QueueStatus(t.ID); queued {
				out.Queue = &SellQueueOut{Position: pos, Total: total, WaitPos: waitPos, NextAt: s.fmt(nextAt)}
			}
		}
	}
	events, err := s.st.SellTaskEvents(ctx, t.ID)
	if err != nil {
		return out, err
	}
	for _, e := range events {
		if e.Kind != store.EventPrices {
			continue
		}
		c := SellPriceChangeOut{At: s.fmt(e.At)}
		// Text is "min-max was min-max".
		now, was, _ := strings.Cut(e.Text, " was ")
		c.MinPrice, c.MaxPrice, _ = strings.Cut(now, "-")
		c.WasMin, c.WasMax, _ = strings.Cut(was, "-")
		out.PriceChanges = append(out.PriceChanges, c)
	}
	offers, err := s.st.SellTaskOffers(ctx, t.ID)
	if err != nil {
		return out, err
	}
	names, _ := s.st.GroupNames(ctx)
	latest := map[string]int{}
	var order []string
	byGroup := map[string][]repost.Copy{}
	for _, o := range offers {
		if _, ok := latest[o.Group]; !ok {
			order = append(order, o.Group)
		}
		latest[o.Group] = max(latest[o.Group], o.Seq)
		byGroup[o.Group] = append(byGroup[o.Group], repost.Copy{Group: o.Group, Seq: o.Seq, ID: o.ID, At: o.PostedAt, State: o.State})
	}
	for _, o := range offers {
		out.Offers = append(out.Offers, SellOfferOut{Group: groupName(names, o.Group), Copy: o.Seq, Current: o.Seq == latest[o.Group],
			State: o.State, PostedAt: s.fmt(o.PostedAt), Error: o.Error, Revoked: s.fmt(o.RevokedAt), RevokeError: o.RevokeError})
	}
	if t.State == store.TaskActive {
		rules := repost.FromConfig(s.cfg.Live().Sell)
		for _, g := range order {
			out.Reposts = append(out.Reposts, s.nextRepost(ctx, rules, groupName(names, g), byGroup[g], t.EndsAt))
		}
	}
	buyers, err := s.st.SellTaskBuyers(ctx, t.ID)
	if err != nil {
		return out, err
	}
	inr := func(paise int64) string {
		if paise <= 0 {
			return ""
		}
		return store.FormatPaise(paise)
	}
	activeBuyers := 0
	for _, b := range buyers {
		p := s.person(ctx, b.Peer, b.Alt, b.Name)
		bo := SellBuyerOut{Person: p, State: b.State, Asked: b.Amount, PayUntil: s.fmt(b.PayUntil),
			Rounds: b.Rounds, Agreed: b.Agreed, Note: b.Note, LastOffer: inr(b.LastOffer), Muted: b.Muted}
		if b.BotMsgs > 0 {
			bo.Ask = inr(b.Ask)
		}
		if b.State == store.BuyerNegotiating {
			var bEvs []SaleEvent
			for _, e := range events {
				if e.Peer != "" && (e.Peer == b.Peer || e.Peer == b.Alt) {
					bEvs = append(bEvs, SaleEvent{At: e.At.Unix(), Kind: e.Kind})
				}
			}
			if q := quietUntil(bEvs, s.cfg.Live().Sell.NegotiationSilence.Duration); q > 0 {
				bo.QuietUntil = s.fmt(time.Unix(q, 0))
			}
		}
		switch b.State {
		case store.BuyerNegotiating, store.BuyerAgreed, store.BuyerOffered:
			activeBuyers++
		}
		out.Buyers = append(out.Buyers, bo)
		if b.Note != "" || b.Refund != "" {
			n := SellNeedsYouOut{Buyer: p, Why: b.Note, Ask: bo.Ask, LastOffer: bo.LastOffer, Refund: b.Refund}
			if p.Phone != "" {
				n.ChatLink = "https://wa.me/" + strings.TrimPrefix(p.Phone, "+")
			}
			out.NeedsYou = append(out.NeedsYou, n)
		}
	}
	if t.MaxPaise > t.MinPaise && t.Handoff != "on_reply" {
		maxR, minR := int(t.MaxPaise/100), int(t.MinPaise/100)
		if !smart {
			out.LowestPrice = store.FormatPaise(t.MinPaise)
		} else {
			target := maxR
			if t.TargetPaise > 0 {
				target = int(t.TargetPaise / 100)
			}
			unit := market.PriceUnit(maxR)
			now := s.now()
			lowest := market.Walk(minR, target, unit, t.EndsAt, now, market.Competing(activeBuyers))
			out.LowestPrice = store.FormatPaise(int64(lowest) * 100)
			out.Held = market.Competing(activeBuyers) && market.Walk(minR, target, unit, t.EndsAt, now, false) < target
		}
	}
	d, state, err := s.st.TaskDelivery(ctx, t.ID)
	if err != nil {
		return out, err
	}
	if d != nil {
		out.Sale = &SellSaleOut{Buyer: d.Peer, Amount: d.Amount, State: state}
	}
	if d != nil && state == "handed_off" {
		name, err := s.st.TaskBuyerName(ctx, t.ID)
		if err != nil {
			return out, err
		}
		h := &SellHandoffOut{Asked: d.Amount, Others: []Person{},
			Finish: fmt.Sprintf("Once the buyer pays, call mark_sell_task_sold (task id %d, buyer %s, price, optional send_qr=true) or from the CLI: messwa deliver-qr -date %s -meal %s -peer %s -amount PRICE -portal-qr. To drop the sale: cancel_sell_task or messwa release-handoff -date %s -meal %s.", t.ID, d.Peer, d.Date, d.Meal, d.Peer, d.Date, d.Meal)}
		for _, b := range buyers {
			switch {
			case b.Peer == d.Peer:
				h.Buyer = s.person(ctx, b.Peer, b.Alt, name)
			case b.State == store.BuyerQueued || b.State == store.BuyerNegotiating || b.State == store.BuyerAgreed:
				h.Others = append(h.Others, s.person(ctx, b.Peer, b.Alt, ""))
			}
		}
		if h.Buyer.JID == "" {
			h.Buyer = s.person(ctx, d.Peer, "", name)
		}
		if h.Buyer.Phone != "" {
			h.ChatLink = "https://wa.me/" + strings.TrimPrefix(h.Buyer.Phone, "+")
		}
		out.HandedOff = h
	}
	return out, nil
}
