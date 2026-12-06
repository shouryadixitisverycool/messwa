package mcpserver

import (
	"context"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"messwa/internal/accounts"
	"messwa/internal/config"
	"messwa/internal/store"
)

// ---- get_overview ----

type OverviewIn struct {
	IncludeListings bool `json:"include_listings,omitempty" jsonschema:"include current available listings (default false, returns market summary counts)"`
	Hours           int  `json:"hours,omitempty" jsonschema:"hours of listings to summarize (default 2, max 48)"`
	MarkVisited     bool `json:"mark_visited,omitempty" jsonschema:"advance your last-visit timestamp so future home_visit counts start from now (default false)"`
}

type AccountReadiness struct {
	WhatsAppAvailable bool `json:"whatsapp_available"`
	WhatsAppLinked    bool `json:"whatsapp_linked"`
	WhatsAppConnected bool `json:"whatsapp_connected"`
	WhatsAppPairing   bool `json:"whatsapp_pairing"`
	MessKeyConfigured bool `json:"mess_key_configured"`
	GroupsPicked      bool `json:"groups_picked"`
	UPIConfigured     bool `json:"upi_configured"`
	SellTasksEnabled  bool `json:"sell_tasks_enabled"`
}

type MarketPulse struct {
	AvailableCount int            `json:"available_count"`
	ByMeal         map[string]int `json:"by_meal"`
	ByMess         map[string]int `json:"by_mess"`
}

type OverviewOut struct {
	Now              string            `json:"now"`
	Schedule         ScheduleOut       `json:"schedule"`
	Owner            bool              `json:"owner"`
	Readiness        AccountReadiness  `json:"readiness"`
	MarketPulse      MarketPulse       `json:"market_pulse"`
	Listings         []ListingOut      `json:"listings,omitempty"`
	HomeVisit        *HomeVisit        `json:"home_visit,omitempty"`
	ActiveSales      []SaleView        `json:"active_sales,omitempty"`
	WaitingSchedules []ScheduledSale   `json:"waiting_schedules,omitempty"`
	AttentionCount   int               `json:"attention_count"`
	Attention        *AttentionSummary `json:"attention,omitempty"`
}

func (s *Server) accountReadiness(u *accounts.User) AccountReadiness {
	live := s.cfg.Live()
	r := AccountReadiness{
		MessKeyConfigured: u != nil && u.HasMessKey,
		GroupsPicked:      config.PicksGroups(live),
		UPIConfigured:     strings.TrimSpace(live.Sell.UPI) != "",
		SellTasksEnabled:  s.sellEnabled(),
	}
	if s.Device != nil {
		r.WhatsAppAvailable = true
		r.WhatsAppLinked = s.Device.Linked()
		if st, ok := s.Device.Status().(map[string]any); ok {
			r.WhatsAppConnected, _ = st["connected"].(bool)
			r.WhatsAppPairing, _ = st["pairing"].(bool)
		}
	}
	return r
}

func (s *Server) getOverview(ctx context.Context, req *mcp.CallToolRequest, in OverviewIn) (*mcp.CallToolResult, OverviewOut, error) {
	u, _, _, err := s.requireScope(ctx, req, accounts.ScopeRead)
	if err != nil {
		return nil, OverviewOut{}, err
	}
	now := s.now()
	hours := clamp(in.Hours, 2, 48)
	listOut, err := s.listListingsCore(ctx, ListIn{Kind: "sell", Status: "available", Hours: hours, Limit: 200})
	if err != nil {
		return nil, OverviewOut{}, mapError(err)
	}
	pulse := MarketPulse{
		AvailableCount: len(listOut.Listings),
		ByMeal:         map[string]int{},
		ByMess:         map[string]int{},
	}
	for _, l := range listOut.Listings {
		if l.Meal != "" {
			pulse.ByMeal[l.Meal]++
		}
		if l.Mess != "" {
			pulse.ByMess[l.Mess]++
		}
	}
	owner := s.Scoped() || u.IsAdmin()
	out := OverviewOut{
		Now:         s.fmt(now),
		Schedule:    s.mealScheduleCore(),
		Owner:       owner,
		Readiness:   s.accountReadiness(u),
		MarketPulse: pulse,
	}
	if in.IncludeListings {
		out.Listings = listOut.Listings
	}
	if owner {
		hv, err := s.BuildHomeVisit(ctx, u.ID, in.MarkVisited)
		if err != nil {
			return nil, OverviewOut{}, mapError(err)
		}
		out.HomeVisit = &hv
		sales, err := s.SaleViews(ctx)
		if err != nil {
			return nil, OverviewOut{}, mapError(err)
		}
		out.ActiveSales = sales
		scheds, err := s.ScheduledSales(ctx)
		if err != nil {
			return nil, OverviewOut{}, mapError(err)
		}
		out.WaitingSchedules = scheds
		att, err := s.BuildAttentionSummary(ctx, u.ID)
		if err != nil {
			return nil, OverviewOut{}, mapError(err)
		}
		out.AttentionCount = len(att.Items)
		out.Attention = &att
	}
	return nil, out, nil
}

// ---- get_sales_ledger ----

type SalesLedgerIn struct {
	PastDays        int   `json:"past_days,omitempty" jsonschema:"number of past days to include (default 7, max 35)"`
	UpcomingDays    int   `json:"upcoming_days,omitempty" jsonschema:"number of upcoming days to include (default 7, max 28)"`
	IncludeUpcoming *bool `json:"include_upcoming,omitempty" jsonschema:"include upcoming days (default true)"`
	IncludeFriends  *bool `json:"include_friends,omitempty" jsonschema:"include friends' meals (default true)"`
	IncludeSales    *bool `json:"include_sales,omitempty" jsonschema:"include individual sale records (default true)"`
	IncludeMarket   *bool `json:"include_market,omitempty" jsonschema:"include 4-week market ask quartiles (default true)"`
	IncludeBill     *bool `json:"include_bill,omitempty" jsonschema:"include portal monthly bill lookup (default true)"`
}

func (s *Server) getSalesLedger(ctx context.Context, req *mcp.CallToolRequest, in SalesLedgerIn) (*mcp.CallToolResult, SalesState, error) {
	u, _, _, err := s.requireScope(ctx, req, accounts.ScopeRead)
	if err != nil {
		return nil, SalesState{}, err
	}
	skipBill := in.IncludeBill != nil && !*in.IncludeBill
	skipUpcoming := in.IncludeUpcoming != nil && !*in.IncludeUpcoming
	pastDays := clamp(in.PastDays, 7, 35)
	st, err := s.BuildSales(ctx, s.RegCache(), u, SalesOpts{SkipBill: skipBill, SkipUpcoming: skipUpcoming, PastDays: pastDays})
	if err != nil {
		return nil, SalesState{}, mapError(err)
	}
	if pastDays < len(st.Days) {
		st.Days = st.Days[len(st.Days)-pastDays:]
	}
	if skipUpcoming {
		st.Upcoming = nil
	} else {
		upDays := clamp(in.UpcomingDays, 7, 28)
		if upDays < len(st.Upcoming) {
			st.Upcoming = st.Upcoming[:upDays]
		}
	}
	if in.IncludeFriends != nil && !*in.IncludeFriends {
		st.Friends = nil
	}
	if in.IncludeSales != nil && !*in.IncludeSales {
		st.Sales = nil
	}
	if in.IncludeMarket != nil && !*in.IncludeMarket {
		st.Market = nil
	}
	return nil, st, nil
}

// ---- get_weekly_recap ----

type WeeklyRecapIn struct {
	Weeks int `json:"weeks,omitempty" jsonschema:"max completed weeks to return (default 4, max 12)"`
}

type WeeklyRecapOut struct {
	Owner bool        `json:"owner"`
	Weeks []WeekRecap `json:"weeks"`
}

func (s *Server) getWeeklyRecap(ctx context.Context, req *mcp.CallToolRequest, in WeeklyRecapIn) (*mcp.CallToolResult, WeeklyRecapOut, error) {
	u, _, _, err := s.readPrivate(ctx, req)
	if err != nil {
		return nil, WeeklyRecapOut{}, err
	}
	limit := clamp(in.Weeks, 4, 12)
	local := s.Now().In(s.cfg.Location())
	// Days elapsed in the current Mon-Sun week (Mon=0 .. Sun=6). Include
	// limit complete Mon-Sun weeks strictly before this week's Monday.
	daysSinceMon := (int(local.Weekday()) + 6) % 7
	pastDays := limit*7 + daysSinceMon + 1
	st, err := s.BuildSales(ctx, s.RegCache(), u, SalesOpts{
		SkipBill:     true,
		SkipUpcoming: true,
		PastDays:     pastDays,
		ExtrasFilter: map[string]bool{},
	})
	if err != nil {
		return nil, WeeklyRecapOut{}, mapError(err)
	}
	weeks := WeeklyRecapsFromState(st)
	if len(weeks) > limit {
		weeks = weeks[:limit]
	}
	return nil, WeeklyRecapOut{Owner: st.Owner, Weeks: weeks}, nil
}

// ---- get_meal_extras ----

type MealExtrasIn struct {
	Date    string `json:"date" jsonschema:"meal date, YYYY-MM-DD"`
	Meal    string `json:"meal" jsonschema:"configured meal name, e.g. dinner"`
	Refresh bool   `json:"refresh,omitempty" jsonschema:"bypass the 1-minute cache and verify live against the mess portal"`
}

func (s *Server) getMealExtras(ctx context.Context, req *mcp.CallToolRequest, in MealExtrasIn) (*mcp.CallToolResult, MealExtrasResp, error) {
	u, _, _, err := s.requireScope(ctx, req, accounts.ScopeRead)
	if err != nil {
		return nil, MealExtrasResp{}, err
	}
	resp, err := s.BuildMealExtras(ctx, s.RegCache(), u, in.Date, in.Meal, in.Refresh)
	if err != nil {
		return nil, MealExtrasResp{}, mapError(err)
	}
	return nil, resp, nil
}

// ---- get_attention & resolve_attention ----

type AttentionIn struct{}

func (s *Server) getAttention(ctx context.Context, req *mcp.CallToolRequest, _ AttentionIn) (*mcp.CallToolResult, AttentionSummary, error) {
	u, _, _, err := s.readPrivate(ctx, req)
	if err != nil {
		return nil, AttentionSummary{}, err
	}
	out, err := s.BuildAttentionSummary(ctx, u.ID)
	if err != nil {
		return nil, AttentionSummary{}, mapError(err)
	}
	return nil, out, nil
}

type ResolveAttentionIn struct {
	ID string `json:"id" jsonschema:"attention item id from get_attention"`
}

type ResolveAttentionOut struct {
	Resolved bool   `json:"resolved"`
	ID       string `json:"id"`
	Kind     string `json:"kind"`
}

func (s *Server) resolveAttentionTool(ctx context.Context, req *mcp.CallToolRequest, in ResolveAttentionIn) (*mcp.CallToolResult, ResolveAttentionOut, error) {
	start := time.Now()
	// DB-only cleanup: allowed even when mcp.sell_tasks is disabled.
	u, _, tokID, err := s.sellGate(ctx, req, false)
	if err != nil {
		return nil, ResolveAttentionOut{}, err
	}
	id := strings.TrimSpace(in.ID)
	if id == "" {
		err = mcpErr(ErrCodeInvalidInput, "id is required", false, "Pass an attention item id from get_attention.", nil)
		s.auditLog(u.ID, tokID, "resolve_attention", start, err)
		return nil, ResolveAttentionOut{}, err
	}
	items, err := s.Attention(ctx, u.ID)
	if err != nil {
		err = mapError(err)
		s.auditLog(u.ID, tokID, "resolve_attention", start, err)
		return nil, ResolveAttentionOut{}, err
	}
	for _, it := range items {
		if it.ID == id {
			if !it.Resolvable {
				err = mcpErr(ErrCodeInvalidInput, "this attention item cannot be dismissed directly", false, suggestedActionFor(it), map[string]any{"kind": it.Kind})
				s.auditLog(u.ID, tokID, "resolve_attention", start, err)
				return nil, ResolveAttentionOut{}, err
			}
			if err := s.ResolveAttention(ctx, u.ID, id, it.Kind); err != nil {
				err = mapError(err)
				s.auditLog(u.ID, tokID, "resolve_attention", start, err)
				return nil, ResolveAttentionOut{}, err
			}
			s.auditLog(u.ID, tokID, "resolve_attention", start, nil)
			return nil, ResolveAttentionOut{Resolved: true, ID: id, Kind: it.Kind}, nil
		}
	}
	summary, _ := s.BuildAttentionSummary(ctx, u.ID)
	err = mcpErr(ErrCodeConflictRevision, "attention item changed or was already resolved", true, "Inspect details.attention and retry with the current item id.", map[string]any{"items": items, "attention": summary})
	s.auditLog(u.ID, tokID, "resolve_attention", start, err)
	return nil, ResolveAttentionOut{}, err
}

// ---- get_sale_conversation & get_sale_message_media ----

type SaleConversationIn struct {
	TaskID int64  `json:"task_id" jsonschema:"sell task id"`
	Buyer  string `json:"buyer" jsonschema:"buyer key from sell_task_status or get_attention (phone number like +91..., or WhatsApp JID)"`
}

type SaleMessageOut struct {
	ID       string `json:"id"`
	From     string `json:"from" jsonschema:"me or them"`
	Time     string `json:"time"`
	Kind     string `json:"kind"`
	Text     string `json:"text,omitempty"`
	Checking string `json:"checking,omitempty"`
	HasMedia bool   `json:"has_media,omitempty"`
}

type SaleConversationOut struct {
	TaskID   int64            `json:"task_id"`
	Buyer    string           `json:"buyer"`
	Messages []SaleMessageOut `json:"messages"`
}

func (s *Server) getSaleConversation(ctx context.Context, req *mcp.CallToolRequest, in SaleConversationIn) (*mcp.CallToolResult, SaleConversationOut, error) {
	if _, _, _, err := s.readPrivate(ctx, req); err != nil {
		return nil, SaleConversationOut{}, err
	}
	msgs, err := s.SaleConversation(ctx, in.TaskID, strings.TrimSpace(in.Buyer))
	if err != nil {
		return nil, SaleConversationOut{}, mapError(err)
	}
	out := SaleConversationOut{
		TaskID:   in.TaskID,
		Buyer:    strings.TrimSpace(in.Buyer),
		Messages: make([]SaleMessageOut, 0, len(msgs)),
	}
	for _, m := range msgs {
		from := "them"
		if m.FromMe {
			from = "me"
		}
		var at string
		if m.At > 0 {
			at = s.fmt(time.Unix(m.At, 0))
		}
		out.Messages = append(out.Messages, SaleMessageOut{
			ID:       m.ID,
			From:     from,
			Time:     at,
			Kind:     m.Kind,
			Text:     m.Text,
			Checking: m.Checking,
			HasMedia: m.Media,
		})
	}
	return nil, out, nil
}

type SaleMediaIn struct {
	TaskID    int64  `json:"task_id" jsonschema:"sell task id"`
	Buyer     string `json:"buyer" jsonschema:"buyer key from sell_task_status or get_sale_conversation"`
	MessageID string `json:"message_id" jsonschema:"message id from get_sale_conversation where has_media is true"`
}

func (s *Server) getSaleMessageMedia(ctx context.Context, req *mcp.CallToolRequest, in SaleMediaIn) (*mcp.CallToolResult, any, error) {
	if _, _, _, err := s.readPrivate(ctx, req); err != nil {
		return nil, nil, err
	}
	data, mime, err := s.ConversationMedia(ctx, in.TaskID, strings.TrimSpace(in.Buyer), strings.TrimSpace(in.MessageID))
	if err != nil {
		return nil, nil, mapError(err)
	}
	if len(data) == 0 {
		return nil, nil, mcpErr(ErrCodeNotFound, "image unavailable", false, "", nil)
	}
	if mime != "image/png" && mime != "image/jpeg" && mime != "image/webp" {
		mime = "image/jpeg"
	}
	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.ImageContent{MIMEType: mime, Data: data}},
	}, nil, nil
}

// ---- get_account_status ----

type AccountStatusIn struct{}

type WhatsAppStatusOut struct {
	Available bool   `json:"available"`
	Linked    bool   `json:"linked"`
	Connected bool   `json:"connected"`
	Pairing   bool   `json:"pairing"`
	Phone     string `json:"phone,omitempty"`
	Code      string `json:"code,omitempty"`
	QR        string `json:"qr,omitempty"`
	Error     string `json:"error,omitempty"`
}

type SetupChecklistOut struct {
	WhatsAppLinked    bool `json:"whatsapp_linked"`
	MessKeyConfigured bool `json:"mess_key_configured"`
	GroupsPicked      bool `json:"groups_picked"`
	UPIConfigured     bool `json:"upi_configured"`
	SellTasksEnabled  bool `json:"sell_tasks_enabled"`
}

type AccountStatusOut struct {
	Name                 string            `json:"name"`
	Role                 string            `json:"role"`
	Status               string            `json:"status"`
	WhatsApp             WhatsAppStatusOut `json:"whatsapp"`
	MessKeyConfigured    bool              `json:"mess_key_configured"`
	CanStoreMessKey      bool              `json:"can_store_mess_key"`
	GroupsPicked         bool              `json:"groups_picked"`
	UPIConfigured        bool              `json:"upi_configured"`
	SellTasksEnabled     bool              `json:"sell_tasks_enabled"`
	ReadsScreenshots     bool              `json:"reads_screenshots"`
	AcceptsPaymentImages bool              `json:"accepts_payment_images"`
	PushDevices          int               `json:"push_devices"`
	SetupChecklist       SetupChecklistOut `json:"setup_checklist"`
	TokenScopes          []string          `json:"token_scopes"`
}

func (s *Server) getAccountStatus(ctx context.Context, req *mcp.CallToolRequest, _ AccountStatusIn) (*mcp.CallToolResult, AccountStatusOut, error) {
	u, scopes, _, err := s.requireScope(ctx, req, accounts.ScopeRead)
	if err != nil {
		return nil, AccountStatusOut{}, err
	}
	live := s.cfg.Live()
	wa := WhatsAppStatusOut{}
	if s.Device != nil {
		wa.Available = true
		wa.Linked = s.Device.Linked()
		if st, ok := s.Device.Status().(map[string]any); ok {
			wa.Connected, _ = st["connected"].(bool)
			wa.Pairing, _ = st["pairing"].(bool)
			wa.Error, _ = st["error"].(string)
			// Pairing credentials (phone, code, qr) are stripped unless caller
			// holds the account scope.
			if hasScopeList(scopes, accounts.ScopeAccount) {
				wa.Phone, _ = st["phone"].(string)
				wa.Code, _ = st["code"].(string)
				wa.QR, _ = st["qr"].(string)
			}
		}
	}
	canStore := false
	if s.acc != nil {
		canStore = s.acc.CanStoreKeys()
	}
	pushDevices := 0
	if s.st != nil {
		if n, perr := s.st.CountPushSubscriptions(ctx, u.ID); perr == nil {
			pushDevices = n
		}
	}
	groupsPicked := config.PicksGroups(live)
	upiConfigured := strings.TrimSpace(live.Sell.UPI) != ""
	sellOn := s.sellEnabled()
	return nil, AccountStatusOut{
		Name:                 u.Name,
		Role:                 string(u.Role),
		Status:               string(u.Status),
		WhatsApp:             wa,
		MessKeyConfigured:    u.HasMessKey,
		CanStoreMessKey:      canStore,
		GroupsPicked:         groupsPicked,
		UPIConfigured:        upiConfigured,
		SellTasksEnabled:     sellOn,
		ReadsScreenshots:     s.ReadsScreenshots,
		AcceptsPaymentImages: live.Sell.AcceptPaymentImages,
		PushDevices:          pushDevices,
		SetupChecklist: SetupChecklistOut{
			WhatsAppLinked:    wa.Linked,
			MessKeyConfigured: u.HasMessKey,
			GroupsPicked:      groupsPicked,
			UPIConfigured:     upiConfigured,
			SellTasksEnabled:  sellOn,
		},
		TokenScopes: scopes,
	}, nil
}

// Keep store import referenced cleanly.
var _ = (*store.SaleMessage)(nil)
