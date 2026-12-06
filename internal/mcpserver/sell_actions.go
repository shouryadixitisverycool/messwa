package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"messwa/internal/store"
)

// SellOperator is what you can do to a running sell task by hand. The
// dashboard's MY SALE box offers the same actions.
type SellOperator interface {
	// MarkSold records that you sold the meal yourself, to who (a phone
	// number or JID) or name, for priceRupees. sendQR also sends who the
	// meal QR.
	MarkSold(ctx context.Context, id int64, who, name string, priceRupees int, note string, sendQR bool) error
	// AddBuyer queues who as if they had replied privately to the offer.
	AddBuyer(ctx context.Context, id int64, who, name string) error
	// MuteBuyer stops or restarts the bot messaging one of the task's buyers.
	MuteBuyer(ctx context.Context, id int64, who string, muted bool) error
	// ResendOffer posts a fresh copy of the offer in group (its JID or
	// name) when the last copy there failed to send.
	ResendOffer(ctx context.Context, id int64, group string) error
}

// SellControl returns what starts, reprices and cancels sell tasks, while
// sell tasks are on and this account's WhatsApp is linked. The dashboard's
// sales ledger uses it to sell a meal from its slot.
func (s *Server) SellControl() (SellTasks, error) {
	if s.Scoped() && (s.Device == nil || !s.Device.Linked()) {
		return nil, errors.New("link your WhatsApp account first")
	}
	if !s.sellEnabled() {
		return nil, errors.New("sell tasks are turned off; an admin can turn them on in the dashboard's settings")
	}
	return s.sell, nil
}

// SellScheduler returns what schedules sell tasks while sell tasks are on.
func (s *Server) SellScheduler() (SellScheduler, error) {
	sell, err := s.SellControl()
	if err != nil {
		return nil, err
	}
	sc, ok := sell.(SellScheduler)
	if !ok {
		return nil, errors.New("this messwa can't schedule sell tasks")
	}
	return sc, nil
}

// SellSchedules lists waiting schedules and those made in the last day.
func (s *Server) SellSchedules(ctx context.Context) ([]store.SellSchedule, error) {
	return s.st.SellSchedules(ctx, s.now().Add(-24*time.Hour))
}

// SellOperator returns the sell task actions while sell tasks are on.
func (s *Server) SellOperator() (SellOperator, error) {
	sell, err := s.SellControl()
	if err != nil {
		return nil, err
	}
	op, ok := sell.(SellOperator)
	if !ok {
		return nil, errors.New("this messwa can't change running sell tasks")
	}
	return op, nil
}

type MarkSoldIn struct {
	ID     int64  `json:"id" jsonschema:"sell task id"`
	Buyer  string `json:"buyer,omitempty" jsonschema:"the buyer's phone number with country code, or WhatsApp JID; one of the task's buyers or anyone else. Omit to give only a name"`
	Name   string `json:"name,omitempty" jsonschema:"the buyer's name; required when buyer is omitted"`
	Price  int    `json:"price" jsonschema:"price in whole rupees"`
	Note   string `json:"note,omitempty" jsonschema:"anything worth keeping, like how they paid"`
	SendQR bool   `json:"send_qr,omitempty" jsonschema:"send the buyer the meal QR; needs buyer"`
}

type AddBuyerIn struct {
	ID    int64  `json:"id" jsonschema:"sell task id"`
	Buyer string `json:"buyer" jsonschema:"phone number with country code, or WhatsApp JID"`
	Name  string `json:"name,omitempty"`
}

type MuteBuyerIn struct {
	ID    int64  `json:"id" jsonschema:"sell task id"`
	Buyer string `json:"buyer" jsonschema:"one of the task's buyers: phone number with country code, or WhatsApp JID, as sell_task_status lists them"`
}

type ResendOfferIn struct {
	ID    int64  `json:"id" jsonschema:"sell task id"`
	Group string `json:"group" jsonschema:"the group's name or JID, as sell_task_status lists its posts"`
}

func (s *Server) sellAction(ctx context.Context, req *mcp.CallToolRequest, toolName string, id int64, do func(SellOperator) error) (*mcp.CallToolResult, SellTaskOut, error) {
	start := time.Now()
	u, _, tokID, err := s.sellGate(ctx, req, true)
	if err != nil {
		return nil, SellTaskOut{}, err
	}
	op, err := s.SellOperator()
	if err != nil {
		err = mapError(err)
		s.auditLog(u.ID, tokID, toolName, start, err)
		return nil, SellTaskOut{}, err
	}
	if s.boundUser != 0 {
		t, gerr := s.st.GetSellTask(ctx, id)
		if gerr != nil {
			gerr = mapError(gerr)
			s.auditLog(u.ID, tokID, toolName, start, gerr)
			return nil, SellTaskOut{}, gerr
		}
		if t == nil || t.UserID != s.boundUser {
			err = mapError(fmt.Errorf("no sell task %d", id))
			s.auditLog(u.ID, tokID, toolName, start, err)
			return nil, SellTaskOut{}, err
		}
	}
	if err := do(op); err != nil {
		err = mapError(err)
		s.auditLog(u.ID, tokID, toolName, start, err)
		return nil, SellTaskOut{}, err
	}
	out, err := s.sellTask(ctx, id)
	if err != nil {
		err = mapError(err)
	}
	s.auditLog(u.ID, tokID, toolName, start, err)
	return nil, out, err
}

func (s *Server) markSellTaskSold(ctx context.Context, req *mcp.CallToolRequest, in MarkSoldIn) (*mcp.CallToolResult, SellTaskOut, error) {
	return s.sellAction(ctx, req, "mark_sell_task_sold", in.ID, func(op SellOperator) error {
		return op.MarkSold(ctx, in.ID, in.Buyer, in.Name, in.Price, in.Note, in.SendQR)
	})
}

func (s *Server) addSellTaskBuyer(ctx context.Context, req *mcp.CallToolRequest, in AddBuyerIn) (*mcp.CallToolResult, SellTaskOut, error) {
	return s.sellAction(ctx, req, "add_sell_task_buyer", in.ID, func(op SellOperator) error { return op.AddBuyer(ctx, in.ID, in.Buyer, in.Name) })
}

func (s *Server) muteSellTaskBuyer(ctx context.Context, req *mcp.CallToolRequest, in MuteBuyerIn) (*mcp.CallToolResult, SellTaskOut, error) {
	return s.sellAction(ctx, req, "mute_sell_task_buyer", in.ID, func(op SellOperator) error { return op.MuteBuyer(ctx, in.ID, in.Buyer, true) })
}

func (s *Server) unmuteSellTaskBuyer(ctx context.Context, req *mcp.CallToolRequest, in MuteBuyerIn) (*mcp.CallToolResult, SellTaskOut, error) {
	return s.sellAction(ctx, req, "unmute_sell_task_buyer", in.ID, func(op SellOperator) error { return op.MuteBuyer(ctx, in.ID, in.Buyer, false) })
}

func (s *Server) resendSellTaskOffer(ctx context.Context, req *mcp.CallToolRequest, in ResendOfferIn) (*mcp.CallToolResult, SellTaskOut, error) {
	return s.sellAction(ctx, req, "resend_sell_task_offer", in.ID, func(op SellOperator) error { return op.ResendOffer(ctx, in.ID, in.Group) })
}

// StartFriendSale saves a friend's meal and starts a sell task for it as
// userID, or schedules one when the meal hasn't started (see
// SellScheduler). m.Slot names the meal ("dinner"); the meal gets its own
// slot so it never touches your own registration. Nothing stays saved when
// the task can't start or be scheduled. It returns the task or schedule
// id, the slot, and when a scheduled task starts (zero when it started).
func (s *Server) StartFriendSale(ctx context.Context, userID int64, m store.FriendMeal, minRupees, maxRupees int) (int64, string, time.Time, error) {
	return s.StartFriendSaleWithOptions(ctx, userID, m, minRupees, maxRupees, time.Time{}, false, false)
}

// StartFriendSaleWithOptions saves a friend's meal and starts or schedules a
// sell task for it with optional explicit posting time, startNow, and autopilot.
// On error the friend meal row is rolled back so nothing stays orphaned.
func (s *Server) StartFriendSaleWithOptions(ctx context.Context, userID int64, m store.FriendMeal, minRupees, maxRupees int, at time.Time, startNow, autopilot bool) (int64, string, time.Time, error) {
	sell, err := s.SellScheduler()
	if err != nil {
		return 0, "", time.Time{}, err
	}
	if err := s.checkAccount(userID); err != nil {
		return 0, "", time.Time{}, err
	}
	m.CreatedAt = s.now()
	slot, err := s.st.AddFriendMeal(ctx, m)
	if err != nil {
		return 0, "", time.Time{}, err
	}
	var id int64
	var scheduledAt time.Time
	switch {
	case startNow:
		id, scheduledAt, err = sell.StartNow(ctx, userID, m.Date, slot, minRupees, maxRupees, autopilot, false)
	case !at.IsZero():
		planner, perr := s.SchedulePlanner()
		if perr != nil {
			err = perr
		} else {
			id, scheduledAt, err = planner.PlanSchedule(ctx, userID, 0, 0, m.Date, slot, minRupees, maxRupees, at, autopilot, false)
		}
	default:
		id, scheduledAt, err = sell.StartOrSchedule(ctx, userID, m.Date, slot, minRupees, maxRupees, autopilot)
	}
	if err != nil {
		if derr := s.st.DeleteFriendMeal(context.WithoutCancel(ctx), m.Date, slot); derr != nil {
			err = errors.Join(err, derr)
		}
		return 0, "", time.Time{}, err
	}
	return id, slot, scheduledAt, nil
}

// FriendMeals lists friends' meals from the date from, without QR images.
func (s *Server) FriendMeals(ctx context.Context, from string) ([]store.FriendMeal, error) {
	return s.st.FriendMeals(ctx, from)
}

func (s *Server) SchedulePlanner() (SchedulePlanner, error) {
	control, err := s.SellControl()
	if err != nil {
		return nil, err
	}
	p, ok := control.(SchedulePlanner)
	if !ok {
		return nil, errors.New("this server does not support the meal planner")
	}
	return p, nil
}
