package mcpserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"messwa/internal/config"
	"messwa/internal/store"
	"messwa/internal/upi"
)

// ---- list_sell_schedules ----

type ListSchedulesIn struct {
	Hours int `json:"hours,omitempty" jsonschema:"include finished/failed schedules from the last N hours in addition to all waiting schedules (default 24, max 168)"`
}

type SellScheduleOut struct {
	ID                 int64  `json:"id"`
	Revision           int64  `json:"revision"`
	Date               string `json:"date"`
	Meal               string `json:"meal"`
	Extra              string `json:"extra,omitempty"`
	ForFriend          bool   `json:"for_friend,omitempty"`
	Friend             string `json:"friend,omitempty"`
	State              string `json:"state"`
	Detail             string `json:"detail,omitempty"`
	Attempts           int64  `json:"attempts,omitempty"`
	RetryAt            string `json:"retry_at,omitempty"`
	ScheduledFor       string `json:"scheduled_for"`
	Ends               string `json:"ends"`
	MinPrice           string `json:"min_price"`
	MaxPrice           string `json:"max_price"`
	Autopilot          bool   `json:"autopilot,omitempty"`
	IgnoreUnregistered bool   `json:"ignore_unregistered"`
	RuleID             int64  `json:"rule_id,omitempty"`
	Overridden         bool   `json:"overridden,omitempty"`
	TaskID             int64  `json:"task_id,omitempty"`
	Opens              string `json:"opens,omitempty"`
	OpensAfter         string `json:"opens_after,omitempty"`
}

type ListSchedulesOut struct {
	Now       string            `json:"now"`
	Schedules []SellScheduleOut `json:"schedules"`
}

func (s *Server) listSellSchedules(ctx context.Context, req *mcp.CallToolRequest, in ListSchedulesIn) (*mcp.CallToolResult, ListSchedulesOut, error) {
	if _, _, _, err := s.readPrivate(ctx, req); err != nil {
		return nil, ListSchedulesOut{}, err
	}
	now := s.now()
	hours := clamp(in.Hours, 24, 168)
	scs, err := s.st.SellSchedules(ctx, now.Add(-time.Duration(hours)*time.Hour))
	if err != nil {
		return nil, ListSchedulesOut{}, mapError(err)
	}
	var friends []store.FriendMeal
	friendsLoaded := false
	out := ListSchedulesOut{Now: s.fmt(now), Schedules: make([]SellScheduleOut, 0, len(scs))}
	for _, sc := range scs {
		item := SellScheduleOut{
			ID:                 sc.ID,
			Revision:           sc.Revision,
			Date:               sc.Date,
			Meal:               sc.Meal,
			Extra:              sc.Extra,
			State:              sc.State,
			Detail:             sc.Detail,
			Attempts:           sc.Attempts,
			RetryAt:            s.fmt(sc.RetryAt),
			ScheduledFor:       s.fmt(s.ScheduledAt(sc)),
			Ends:               s.fmt(sc.EndsAt),
			MinPrice:           store.FormatPaise(sc.MinPaise),
			MaxPrice:           store.FormatPaise(sc.MaxPaise),
			Autopilot:          sc.Autopilot,
			IgnoreUnregistered: sc.IgnoreUnregistered,
			RuleID:             sc.RuleID,
			Overridden:         sc.Overridden,
			TaskID:             sc.TaskID,
		}
		if prev, ok := s.PrevMeal(sc.Date, sc.Meal); ok {
			item.Opens = s.fmt(prev.End)
			item.OpensAfter = prev.Meal
		}
		if store.IsFriendSlot(sc.Meal) {
			item.ForFriend = true
			if !friendsLoaded {
				friendsLoaded = true
				friends, _ = s.FriendMeals(ctx, now.Add(-time.Duration(hours+24)*time.Hour).Format(time.DateOnly))
			}
			for _, f := range friends {
				if f.Date == sc.Date && f.Slot == sc.Meal {
					item.Friend = f.Friend
					break
				}
			}
		}
		out.Schedules = append(out.Schedules, item)
	}
	return nil, out, nil
}

// ---- plan_sell_schedule ----

type PlanScheduleIn struct {
	ID                 int64  `json:"id,omitempty" jsonschema:"existing waiting schedule id to edit; omit or 0 to create a new schedule"`
	Revision           int64  `json:"revision,omitempty" jsonschema:"required when editing an existing schedule (from list_sell_schedules)"`
	Date               string `json:"date" jsonschema:"meal date, YYYY-MM-DD"`
	Meal               string `json:"meal" jsonschema:"meal slot, e.g. lunch or dinner"`
	MinPrice           int    `json:"min_price" jsonschema:"lowest price in whole rupees"`
	MaxPrice           int    `json:"max_price" jsonschema:"opening price in whole rupees"`
	At                 string `json:"at,omitempty" jsonschema:"optional explicit posting time ('YYYY-MM-DD HH:MM', 'HH:MM', or RFC 3339 in configured timezone)"`
	StartNow           bool   `json:"start_now,omitempty" jsonschema:"start immediately if the previous meal has ended, else schedule for when it ends (cannot be combined with id > 0)"`
	Autopilot          bool   `json:"autopilot,omitempty" jsonschema:"skip buyers who would need you"`
	IgnoreUnregistered *bool  `json:"ignore_unregistered,omitempty" jsonschema:"skip quietly if the meal is unregistered or cancelled when the schedule fires (default true on create; preserves existing setting when omitted on edit)"`
}

type PlanScheduleOut struct {
	TaskID       int64  `json:"task_id,omitempty"`
	ScheduleID   int64  `json:"schedule_id,omitempty"`
	Revision     int64  `json:"revision,omitempty"`
	ScheduledFor string `json:"scheduled_for,omitempty"`
	StartedNow   bool   `json:"started_now"`
}

func (s *Server) planSellSchedule(ctx context.Context, req *mcp.CallToolRequest, in PlanScheduleIn) (*mcp.CallToolResult, PlanScheduleOut, error) {
	start := time.Now()
	u, _, tokID, err := s.sellGate(ctx, req, true)
	if err != nil {
		return nil, PlanScheduleOut{}, err
	}
	if in.ID > 0 && in.StartNow {
		err = mcpErr(ErrCodeInvalidInput, "start_now cannot be combined with editing an existing schedule id", false, "Pass start_now=true with id=0, or pass an explicit future 'at' time when editing.", nil)
		s.auditLog(u.ID, tokID, "plan_sell_schedule", start, err)
		return nil, PlanScheduleOut{}, err
	}
	if in.StartNow && strings.TrimSpace(in.At) != "" {
		err = mcpErr(ErrCodeInvalidInput, "start_now cannot be combined with an explicit 'at' posting time", false, "Pass either start_now=true or 'at', not both.", nil)
		s.auditLog(u.ID, tokID, "plan_sell_schedule", start, err)
		return nil, PlanScheduleOut{}, err
	}
	if s.Scoped() && !config.PicksGroups(s.cfg.Live()) {
		err = mcpErr(ErrCodeNeedsGroups, "pick the groups to post in first", false, "Call get_settings to list joined groups, then set sell.groups or sell.group_count via update_settings (requires account scope).", nil)
		s.auditLog(u.ID, tokID, "plan_sell_schedule", start, err)
		return nil, PlanScheduleOut{}, err
	}
	var at time.Time
	if strings.TrimSpace(in.At) != "" {
		at, err = s.parseWhen(in.At, s.now())
		if err != nil {
			err = mcpErr(ErrCodeInvalidInput, "at: "+err.Error(), false, "Use 'YYYY-MM-DD HH:MM', 'HH:MM', or RFC 3339.", nil)
			s.auditLog(u.ID, tokID, "plan_sell_schedule", start, err)
			return nil, PlanScheduleOut{}, err
		}
	}
	ignoreUnreg := true
	if in.IgnoreUnregistered != nil {
		ignoreUnreg = *in.IgnoreUnregistered
	} else if in.ID > 0 {
		if existing, gerr := s.st.GetSellSchedule(ctx, in.ID); gerr == nil && existing != nil {
			ignoreUnreg = existing.IgnoreUnregistered
		}
	}
	var id int64
	var schedAt time.Time
	if in.StartNow {
		sc, serr := s.SellScheduler()
		if serr != nil {
			err = mapError(serr)
		} else {
			id, schedAt, err = sc.StartNow(ctx, u.ID, in.Date, in.Meal, in.MinPrice, in.MaxPrice, in.Autopilot, ignoreUnreg)
		}
	} else {
		planner, perr := s.SchedulePlanner()
		if perr != nil {
			err = mapError(perr)
		} else {
			id, schedAt, err = planner.PlanSchedule(ctx, u.ID, in.ID, in.Revision, in.Date, in.Meal, in.MinPrice, in.MaxPrice, at, in.Autopilot, ignoreUnreg)
		}
	}
	if err != nil {
		if errors.Is(err, store.ErrConflictRevision) && in.ID > 0 {
			details := map[string]any{"id": in.ID}
			if cur, gerr := s.st.GetSellSchedule(ctx, in.ID); gerr == nil && cur != nil {
				details["current_revision"] = cur.Revision
				details["current_state"] = cur.State
			}
			err = mcpErr(ErrCodeConflictRevision, err.Error(), true, "Check list_sell_schedules and retry with the latest revision.", details)
		} else {
			err = mapError(err)
		}
		s.auditLog(u.ID, tokID, "plan_sell_schedule", start, err)
		return nil, PlanScheduleOut{}, err
	}
	out := PlanScheduleOut{StartedNow: schedAt.IsZero()}
	if schedAt.IsZero() {
		out.TaskID = id
	} else {
		out.ScheduleID = id
		out.ScheduledFor = s.fmt(schedAt)
		if cur, gerr := s.st.GetSellSchedule(ctx, id); gerr == nil && cur != nil {
			out.Revision = cur.Revision
		}
	}
	s.auditLog(u.ID, tokID, "plan_sell_schedule", start, nil)
	return nil, out, nil
}

// ---- cancel_sell_schedule ----

type CancelScheduleIn struct {
	ID       int64 `json:"id" jsonschema:"waiting schedule id from list_sell_schedules"`
	Revision int64 `json:"revision" jsonschema:"current revision from list_sell_schedules for optimistic concurrency"`
}

type CancelScheduleOut struct {
	Cancelled bool  `json:"cancelled"`
	ID        int64 `json:"id"`
	Kept      bool  `json:"kept" jsonschema:"true: cancelling a waiting schedule records its slot as kept in planner_kept until allow_recurring_meal is called"`
}

func (s *Server) cancelSellSchedule(ctx context.Context, req *mcp.CallToolRequest, in CancelScheduleIn) (*mcp.CallToolResult, CancelScheduleOut, error) {
	start := time.Now()
	// DB-only cleanup: allowed even when mcp.sell_tasks is off.
	u, _, tokID, err := s.sellGate(ctx, req, false)
	if err != nil {
		return nil, CancelScheduleOut{}, err
	}
	if in.ID <= 0 {
		err = mcpErr(ErrCodeInvalidInput, "id must be a positive schedule id", false, "", nil)
		s.auditLog(u.ID, tokID, "cancel_sell_schedule", start, err)
		return nil, CancelScheduleOut{}, err
	}
	existing, gerr := s.st.GetSellSchedule(ctx, in.ID)
	if gerr != nil {
		gerr = mapError(gerr)
		s.auditLog(u.ID, tokID, "cancel_sell_schedule", start, gerr)
		return nil, CancelScheduleOut{}, gerr
	}
	if existing == nil || (s.boundUser != 0 && existing.UserID != s.boundUser) {
		err = mcpErr(ErrCodeNotFound, fmt.Sprintf("schedule %d not found", in.ID), false, "Call list_sell_schedules.", nil)
		s.auditLog(u.ID, tokID, "cancel_sell_schedule", start, err)
		return nil, CancelScheduleOut{}, err
	}
	if p, ok := s.sell.(SchedulePlanner); ok {
		err = p.CancelPlannedSchedule(ctx, in.ID, in.Revision)
	} else {
		var ok bool
		ok, err = s.st.CancelPlannedSchedule(ctx, in.ID, in.Revision)
		if err == nil && !ok {
			err = fmt.Errorf("%w: schedule changed or started; refresh and review this meal", store.ErrConflictRevision)
		}
	}
	if err != nil {
		if errors.Is(err, store.ErrConflictRevision) {
			details := map[string]any{"id": in.ID}
			if cur, gerr := s.st.GetSellSchedule(ctx, in.ID); gerr == nil && cur != nil {
				details["current_revision"] = cur.Revision
				details["current_state"] = cur.State
			}
			err = mcpErr(ErrCodeConflictRevision, err.Error(), true, "Check list_sell_schedules and retry with the latest revision.", details)
		} else {
			err = mapError(err)
		}
		s.auditLog(u.ID, tokID, "cancel_sell_schedule", start, err)
		return nil, CancelScheduleOut{}, err
	}
	s.auditLog(u.ID, tokID, "cancel_sell_schedule", start, nil)
	return nil, CancelScheduleOut{Cancelled: true, ID: in.ID, Kept: true}, nil
}

// ---- delete_sale ----

type DeleteSaleIn struct {
	Date string `json:"date" jsonschema:"meal date, YYYY-MM-DD"`
	Meal string `json:"meal" jsonschema:"meal slot, e.g. lunch, dinner, or dinner#e1"`
}

type DeleteSaleOut struct {
	Deleted       bool   `json:"deleted"`
	Date          string `json:"date"`
	Meal          string `json:"meal"`
	PreviousState string `json:"previous_state"`
	Warning       string `json:"warning"`
}

func (s *Server) deleteSaleTool(ctx context.Context, req *mcp.CallToolRequest, in DeleteSaleIn) (*mcp.CallToolResult, DeleteSaleOut, error) {
	start := time.Now()
	// DB-only cleanup: allowed even when mcp.sell_tasks is off.
	u, _, tokID, err := s.sellGate(ctx, req, false)
	if err != nil {
		return nil, DeleteSaleOut{}, err
	}
	prev, err := s.DeleteSale(ctx, strings.TrimSpace(in.Date), strings.TrimSpace(in.Meal))
	if err != nil {
		err = mapError(err)
		s.auditLog(u.ID, tokID, "delete_sale", start, err)
		return nil, DeleteSaleOut{}, err
	}
	s.auditLog(u.ID, tokID, "delete_sale", start, nil)
	return nil, DeleteSaleOut{
		Deleted:       true,
		Date:          strings.TrimSpace(in.Date),
		Meal:          strings.TrimSpace(in.Meal),
		PreviousState: prev,
		Warning:       "Only the database record was removed. Any buyer who already received a QR still holds it.",
	}, nil
}

// ---- sell_friend_meal ----

type SellFriendMealIn struct {
	Date       string   `json:"date" jsonschema:"meal date, YYYY-MM-DD"`
	Meal       string   `json:"meal" jsonschema:"base meal name, e.g. lunch or dinner"`
	Mess       string   `json:"mess" jsonschema:"configured mess name, e.g. kadamba, palash, yuktahar"`
	Diet       string   `json:"diet,omitempty" jsonschema:"veg, nonveg, or egg (forced to veg for veg-only messes)"`
	Friend     string   `json:"friend,omitempty" jsonschema:"optional friend's name (at most 60 characters)"`
	Extras     []string `json:"extras,omitempty" jsonschema:"optional extras included with the friend's meal (at most 10)"`
	MinPrice   int      `json:"min_price" jsonschema:"lowest price in whole rupees"`
	MaxPrice   int      `json:"max_price" jsonschema:"opening price in whole rupees"`
	At         string   `json:"at,omitempty" jsonschema:"optional explicit posting time ('YYYY-MM-DD HH:MM', 'HH:MM', or RFC 3339)"`
	StartNow   bool     `json:"start_now,omitempty" jsonschema:"start immediately if previous meal ended, else schedule at opens"`
	Autopilot  bool     `json:"autopilot,omitempty" jsonschema:"skip buyers who would need you"`
	QRUploadID string   `json:"qr_upload_id,omitempty" jsonschema:"upload_id from POST /mcp/uploads (mutually exclusive with qr_text and qr_base64)"`
	QRText     string   `json:"qr_text,omitempty" jsonschema:"raw decoded meal QR text to encode as a clean PNG (mutually exclusive with qr_upload_id and qr_base64)"`
	QRBase64   string   `json:"qr_base64,omitempty" jsonschema:"base64-encoded PNG or JPEG meal QR image (mutually exclusive with qr_upload_id and qr_text)"`
}

type SellFriendMealOut struct {
	Slot         string `json:"slot"`
	TaskID       int64  `json:"task_id,omitempty"`
	ScheduleID   int64  `json:"schedule_id,omitempty"`
	ScheduledFor string `json:"scheduled_for,omitempty"`
}

func (s *Server) sellFriendMeal(ctx context.Context, req *mcp.CallToolRequest, in SellFriendMealIn) (*mcp.CallToolResult, SellFriendMealOut, error) {
	start := time.Now()
	u, _, tokID, err := s.sellGate(ctx, req, true)
	if err != nil {
		return nil, SellFriendMealOut{}, err
	}
	if s.Scoped() && !config.PicksGroups(s.cfg.Live()) {
		err = mcpErr(ErrCodeNeedsGroups, "pick the groups to post in first", false, "Call get_settings to list joined groups, then set sell.groups or sell.group_count via update_settings (requires account scope).", nil)
		s.auditLog(u.ID, tokID, "sell_friend_meal", start, err)
		return nil, SellFriendMealOut{}, err
	}

	// Exactly one QR source must be provided.
	qrCount := 0
	if strings.TrimSpace(in.QRUploadID) != "" {
		qrCount++
	}
	if strings.TrimSpace(in.QRText) != "" {
		qrCount++
	}
	if strings.TrimSpace(in.QRBase64) != "" {
		qrCount++
	}
	if qrCount != 1 {
		err = mcpErr(ErrCodeInvalidInput, "provide exactly one of qr_upload_id, qr_text, or qr_base64", false, "", nil)
		s.auditLog(u.ID, tokID, "sell_friend_meal", start, err)
		return nil, SellFriendMealOut{}, err
	}

	mess := strings.ToLower(strings.TrimSpace(in.Mess))
	known := false
	for _, x := range s.cfg.Messes {
		if x.Name == mess {
			known = true
			break
		}
	}
	if !known {
		err = mcpErr(ErrCodeInvalidInput, "mess must match one of the configured messes", false, "Check get_settings for valid mess names.", nil)
		s.auditLog(u.ID, tokID, "sell_friend_meal", start, err)
		return nil, SellFriendMealOut{}, err
	}
	diet := strings.ToLower(strings.TrimSpace(in.Diet))
	switch {
	case s.cfg.VegOnly(mess):
		diet = "veg"
	case diet != "veg" && diet != "nonveg" && diet != "egg":
		err = mcpErr(ErrCodeInvalidInput, "diet must be veg, nonveg, or egg", false, "", nil)
		s.auditLog(u.ID, tokID, "sell_friend_meal", start, err)
		return nil, SellFriendMealOut{}, err
	}
	var extras []string
	for _, e := range in.Extras {
		if e = strings.TrimSpace(e); e != "" {
			extras = append(extras, e)
		}
	}
	if len(extras) > 10 {
		err = mcpErr(ErrCodeInvalidInput, "at most 10 extras allowed", false, "", nil)
		s.auditLog(u.ID, tokID, "sell_friend_meal", start, err)
		return nil, SellFriendMealOut{}, err
	}
	friend := strings.TrimSpace(in.Friend)
	if runes := []rune(friend); len(runes) > 60 {
		friend = string(runes[:60])
	}

	if in.StartNow && strings.TrimSpace(in.At) != "" {
		err = mcpErr(ErrCodeInvalidInput, "start_now cannot be combined with an explicit 'at' posting time", false, "Pass either start_now=true or 'at', not both.", nil)
		s.auditLog(u.ID, tokID, "sell_friend_meal", start, err)
		return nil, SellFriendMealOut{}, err
	}
	var at time.Time
	if strings.TrimSpace(in.At) != "" {
		at, err = s.parseWhen(in.At, s.now())
		if err != nil {
			err = mcpErr(ErrCodeInvalidInput, "at: "+err.Error(), false, "Use 'YYYY-MM-DD HH:MM', 'HH:MM', or RFC 3339.", nil)
			s.auditLog(u.ID, tokID, "sell_friend_meal", start, err)
			return nil, SellFriendMealOut{}, err
		}
	}

	var qrBytes []byte
	switch {
	case strings.TrimSpace(in.QRUploadID) != "":
		data, _, cerr := s.uploads().Consume(u.ID, strings.TrimSpace(in.QRUploadID))
		if cerr != nil {
			s.auditLog(u.ID, tokID, "sell_friend_meal", start, cerr)
			return nil, SellFriendMealOut{}, cerr
		}
		payload, derr := upi.DecodeQRPayload(data)
		if derr != nil {
			err = mcpErr(ErrCodeQRInvalid, derr.Error(), false, "Upload a clear PNG/JPEG of the friend's meal QR code.", nil)
			s.auditLog(u.ID, tokID, "sell_friend_meal", start, err)
			return nil, SellFriendMealOut{}, err
		}
		if verr := upi.ValidateFriendQRPayload(payload); verr != nil {
			err = mcpErr(ErrCodeQRInvalid, verr.Error(), false, "Provide the friend's meal QR code, not a UPI or web link.", nil)
			s.auditLog(u.ID, tokID, "sell_friend_meal", start, err)
			return nil, SellFriendMealOut{}, err
		}
		qrBytes = data
	case strings.TrimSpace(in.QRBase64) != "":
		raw := strings.TrimSpace(in.QRBase64)
		if idx := strings.Index(raw, ","); idx >= 0 && strings.HasPrefix(raw, "data:") {
			raw = raw[idx+1:]
		}
		if base64.StdEncoding.DecodedLen(len(raw)) > upi.MaxQR+64 {
			err = mcpErr(ErrCodeQRInvalid, "the QR image is over 5 MB", false, "", nil)
			s.auditLog(u.ID, tokID, "sell_friend_meal", start, err)
			return nil, SellFriendMealOut{}, err
		}
		data, berr := base64.StdEncoding.DecodeString(raw)
		if berr != nil {
			err = mcpErr(ErrCodeQRInvalid, "invalid base64 QR image", false, "", nil)
			s.auditLog(u.ID, tokID, "sell_friend_meal", start, err)
			return nil, SellFriendMealOut{}, err
		}
		payload, derr := upi.DecodeQRPayload(data)
		if derr != nil {
			err = mcpErr(ErrCodeQRInvalid, derr.Error(), false, "Provide a valid PNG/JPEG of the friend's meal QR code.", nil)
			s.auditLog(u.ID, tokID, "sell_friend_meal", start, err)
			return nil, SellFriendMealOut{}, err
		}
		if verr := upi.ValidateFriendQRPayload(payload); verr != nil {
			err = mcpErr(ErrCodeQRInvalid, verr.Error(), false, "Provide the friend's meal QR code, not a UPI or web link.", nil)
			s.auditLog(u.ID, tokID, "sell_friend_meal", start, err)
			return nil, SellFriendMealOut{}, err
		}
		qrBytes = data
	default:
		text := strings.TrimSpace(in.QRText)
		if verr := upi.ValidateFriendQRPayload(text); verr != nil {
			err = mcpErr(ErrCodeQRInvalid, verr.Error(), false, "", nil)
			s.auditLog(u.ID, tokID, "sell_friend_meal", start, err)
			return nil, SellFriendMealOut{}, err
		}
		qrBytes, err = upi.EncodeQR(text)
		if err != nil {
			err = mcpErr(ErrCodeQRInvalid, err.Error(), false, "", nil)
			s.auditLog(u.ID, tokID, "sell_friend_meal", start, err)
			return nil, SellFriendMealOut{}, err
		}
	}

	fm := store.FriendMeal{
		Date:   strings.TrimSpace(in.Date),
		Slot:   strings.TrimSpace(in.Meal),
		Mess:   mess + "-" + diet,
		Friend: friend,
		Extras: extras,
		QR:     qrBytes,
	}
	id, slot, schedAt, err := s.StartFriendSaleWithOptions(ctx, u.ID, fm, in.MinPrice, in.MaxPrice, at, in.StartNow, in.Autopilot)
	if err != nil {
		err = mapError(err)
		s.auditLog(u.ID, tokID, "sell_friend_meal", start, err)
		return nil, SellFriendMealOut{}, err
	}
	out := SellFriendMealOut{Slot: slot}
	if schedAt.IsZero() {
		out.TaskID = id
	} else {
		out.ScheduleID = id
		out.ScheduledFor = s.fmt(schedAt)
	}
	s.auditLog(u.ID, tokID, "sell_friend_meal", start, nil)
	return nil, out, nil
}

// ---- Recurring rules tools ----

type ListRecurringIn struct{}

type ListRecurringOut struct {
	Rules     []store.RecurringRule `json:"rules"`
	KeptMeals []string              `json:"kept_meals"`
}

func (s *Server) listRecurringRules(ctx context.Context, req *mcp.CallToolRequest, _ ListRecurringIn) (*mcp.CallToolResult, ListRecurringOut, error) {
	u, _, _, err := s.readPrivate(ctx, req)
	if err != nil {
		return nil, ListRecurringOut{}, err
	}
	rules, err := s.RecurringRules(ctx, u.ID)
	if err != nil {
		return nil, ListRecurringOut{}, mapError(err)
	}
	keptMap, err := s.KeptMeals(ctx, u.ID)
	if err != nil {
		return nil, ListRecurringOut{}, mapError(err)
	}
	kept := make([]string, 0, len(keptMap))
	for k, v := range keptMap {
		if v {
			kept = append(kept, k)
		}
	}
	slices.Sort(kept)
	return nil, ListRecurringOut{Rules: rules, KeptMeals: kept}, nil
}

type SaveRecurringIn struct {
	Rule         store.RecurringRule `json:"rule" jsonschema:"recurring rule definition; omit id to create, pass id and revision to update"`
	ApplyWaiting bool                `json:"apply_waiting,omitempty" jsonschema:"also update existing waiting schedules owned by this rule"`
	DryRun       bool                `json:"dry_run,omitempty" jsonschema:"preview what this rule would schedule without saving"`
}

type SaveRecurringOut struct {
	DryRun  bool                    `json:"dry_run"`
	Rule    *store.RecurringRule    `json:"rule,omitempty"`
	Preview *store.RecurringPreview `json:"preview,omitempty"`
}

func (s *Server) saveRecurringRule(ctx context.Context, req *mcp.CallToolRequest, in SaveRecurringIn) (*mcp.CallToolResult, SaveRecurringOut, error) {
	start := time.Now()
	if req != nil && req.Params != nil && len(req.Params.Arguments) > 0 {
		var raw struct {
			Rule map[string]json.RawMessage `json:"rule"`
		}
		if json.Unmarshal(req.Params.Arguments, &raw) == nil && raw.Rule != nil {
			if _, ok := raw.Rule["ignore_unregistered"]; !ok {
				in.Rule.IgnoreUnregistered = true
			}
		}
	}
	// Enabling a rule requires live selling; dry-run previews and disabling an
	// existing rule work even when mcp.sell_tasks is off.
	requireLive := in.Rule.Enabled && !in.DryRun
	u, _, tokID, err := s.sellGate(ctx, req, requireLive)
	if err != nil {
		return nil, SaveRecurringOut{}, err
	}
	control, err := s.RecurringControl()
	if err != nil {
		err = mapError(err)
		s.auditLog(u.ID, tokID, "save_recurring_rule", start, err)
		return nil, SaveRecurringOut{}, err
	}
	if in.DryRun {
		prev, perr := control.PreviewRecurringRule(ctx, u.ID, in.Rule, in.ApplyWaiting)
		if perr != nil {
			perr = mapError(perr)
			s.auditLog(u.ID, tokID, "save_recurring_rule", start, perr)
			return nil, SaveRecurringOut{}, perr
		}
		s.auditLog(u.ID, tokID, "save_recurring_rule", start, nil)
		return nil, SaveRecurringOut{DryRun: true, Preview: &prev}, nil
	}
	saved, err := control.SaveRecurringRule(ctx, u.ID, in.Rule, in.ApplyWaiting)
	if err != nil {
		if errors.Is(err, store.ErrConflictRevision) && in.Rule.ID > 0 {
			details := map[string]any{"id": in.Rule.ID}
			if rules, rerr := s.RecurringRules(ctx, u.ID); rerr == nil {
				for _, r := range rules {
					if r.ID == in.Rule.ID {
						details["current_revision"] = r.Revision
						break
					}
				}
			}
			err = mcpErr(ErrCodeConflictRevision, err.Error(), true, "Call list_recurring_rules and retry with the latest revision.", details)
		} else {
			err = mapError(err)
		}
		s.auditLog(u.ID, tokID, "save_recurring_rule", start, err)
		return nil, SaveRecurringOut{}, err
	}
	s.auditLog(u.ID, tokID, "save_recurring_rule", start, nil)
	return nil, SaveRecurringOut{DryRun: false, Rule: &saved}, nil
}

type DeleteRecurringIn struct {
	ID            int64 `json:"id" jsonschema:"recurring rule id"`
	Revision      int64 `json:"revision" jsonschema:"current revision from list_recurring_rules"`
	CancelWaiting bool  `json:"cancel_waiting,omitempty" jsonschema:"also cancel waiting schedules created by this rule"`
}

type DeleteRecurringOut struct {
	Deleted bool  `json:"deleted"`
	ID      int64 `json:"id"`
}

func (s *Server) deleteRecurringRule(ctx context.Context, req *mcp.CallToolRequest, in DeleteRecurringIn) (*mcp.CallToolResult, DeleteRecurringOut, error) {
	start := time.Now()
	// DB-only cleanup: allowed even when mcp.sell_tasks is off.
	u, _, tokID, err := s.sellGate(ctx, req, false)
	if err != nil {
		return nil, DeleteRecurringOut{}, err
	}
	control, err := s.RecurringControl()
	if err != nil {
		err = mapError(err)
		s.auditLog(u.ID, tokID, "delete_recurring_rule", start, err)
		return nil, DeleteRecurringOut{}, err
	}
	if err := control.DeleteRecurringRule(ctx, u.ID, in.ID, in.Revision, in.CancelWaiting); err != nil {
		if errors.Is(err, store.ErrConflictRevision) {
			details := map[string]any{"id": in.ID}
			if rules, rerr := s.RecurringRules(ctx, u.ID); rerr == nil {
				for _, r := range rules {
					if r.ID == in.ID {
						details["current_revision"] = r.Revision
						break
					}
				}
			}
			err = mcpErr(ErrCodeConflictRevision, err.Error(), true, "Call list_recurring_rules and retry with the latest revision.", details)
		} else {
			err = mapError(err)
		}
		s.auditLog(u.ID, tokID, "delete_recurring_rule", start, err)
		return nil, DeleteRecurringOut{}, err
	}
	s.auditLog(u.ID, tokID, "delete_recurring_rule", start, nil)
	return nil, DeleteRecurringOut{Deleted: true, ID: in.ID}, nil
}

type AllowRecurringIn struct {
	Date string `json:"date" jsonschema:"meal date, YYYY-MM-DD"`
	Meal string `json:"meal" jsonschema:"base meal name, e.g. lunch"`
}

type AllowRecurringOut struct {
	Allowed bool   `json:"allowed"`
	Date    string `json:"date"`
	Meal    string `json:"meal"`
}

func (s *Server) allowRecurringMeal(ctx context.Context, req *mcp.CallToolRequest, in AllowRecurringIn) (*mcp.CallToolResult, AllowRecurringOut, error) {
	start := time.Now()
	u, _, tokID, err := s.sellGate(ctx, req, true)
	if err != nil {
		return nil, AllowRecurringOut{}, err
	}
	control, err := s.RecurringControl()
	if err != nil {
		err = mapError(err)
		s.auditLog(u.ID, tokID, "allow_recurring_meal", start, err)
		return nil, AllowRecurringOut{}, err
	}
	if err := control.AllowRecurringMeal(ctx, u.ID, strings.TrimSpace(in.Date), strings.TrimSpace(in.Meal)); err != nil {
		err = mapError(err)
		s.auditLog(u.ID, tokID, "allow_recurring_meal", start, err)
		return nil, AllowRecurringOut{}, err
	}
	s.auditLog(u.ID, tokID, "allow_recurring_meal", start, nil)
	return nil, AllowRecurringOut{Allowed: true, Date: strings.TrimSpace(in.Date), Meal: strings.TrimSpace(in.Meal)}, nil
}
