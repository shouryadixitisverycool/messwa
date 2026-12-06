package mcpserver

import (
	"context"

	mcpauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"messwa/internal/accounts"
)

// toolDef declaratively describes one MCP tool's registration, authorization
// scope, and dynamic visibility under mcp.sell_tasks.
type toolDef struct {
	Name             string
	Scope            string
	AdminOnly        bool
	PrivateOnly      bool // requires scoped account or admin on unscoped server
	RequiresSellTask bool // hidden/removed when mcp.sell_tasks is off
	Add              func(*Server, *mcp.Server)
}

func (s *Server) toolDefs() []toolDef {
	ro := &mcp.ToolAnnotations{ReadOnlyHint: true}
	write := &mcp.ToolAnnotations{OpenWorldHint: ptr(true)}
	return []toolDef{
		{
			Name:  "meal_schedule",
			Scope: accounts.ScopeRead,
			Add: func(s *Server, srv *mcp.Server) {
				mcp.AddTool(srv, &mcp.Tool{Name: "meal_schedule", Annotations: ro,
					Description: "Current time, the meal being served now (if any), the next meal, and today's meal windows."}, s.mealSchedule)
			},
		},
		{
			Name:  "my_registrations",
			Scope: accounts.ScopeRead,
			Add: func(s *Server, srv *mcp.Server) {
				mcp.AddTool(srv, &mcp.Tool{Name: "my_registrations", Annotations: ro,
					Description: "Read your own meal registrations directly from the mess portal. Uses the mess API key saved on your account. Includes cancellation and usage fields; does not decide whether a meal should be sold."}, s.myRegistrations)
			},
		},
		{
			Name:  "my_qr",
			Scope: accounts.ScopeRead,
			Add: func(s *Server, srv *mcp.Server) {
				mcp.AddTool(srv, &mcp.Tool{Name: "my_qr", Annotations: ro,
					Description: "Fetch your current mess QR as a PNG image. Sensitive: the image grants meal access. Fetch fresh after token resets. Uses the mess API key saved on your account; does not reset tokens."}, s.myQR)
			},
		},
		{
			Name:  "list_listings",
			Scope: accounts.ScopeRead,
			Add: func(s *Server, srv *mcp.Server) {
				mcp.AddTool(srv, &mcp.Tool{Name: "list_listings", Annotations: ro,
					Description: "Deduplicated mess listings from the merged groups, newest first. Defaults to available sell listings from the last 24 hours."}, s.listListings)
			},
		},
		{
			Name:  "get_listing",
			Scope: accounts.ScopeRead,
			Add: func(s *Server, srv *mcp.Server) {
				mcp.AddTool(srv, &mcp.Tool{Name: "get_listing", Annotations: ro,
					Description: "One listing with every copy of it across groups, including edits and deletions."}, s.getListing)
			},
		},
		{
			Name:        "list_recent_chats",
			Scope:       accounts.ScopeRead,
			PrivateOnly: true,
			Add: func(s *Server, srv *mcp.Server) {
				mcp.AddTool(srv, &mcp.Tool{Name: "list_recent_chats", Annotations: ro,
					Description: "People you exchanged direct messages with recently, with whether each is a saved contact or an unsaved/new number. No message content. Uses your own linked account."}, s.listRecentChats)
			},
		},
		{
			Name:        "read_unsaved_chat",
			Scope:       accounts.ScopeRead,
			PrivateOnly: true,
			Add: func(s *Server, srv *mcp.Server) {
				mcp.AddTool(srv, &mcp.Tool{Name: "read_unsaved_chat", Annotations: ro,
					Description: "Recent messages in a direct chat with an unsaved number. Fails for saved contacts. Uses your own linked account."}, s.readUnsavedChat)
			},
		},
		{
			Name:        "sell_task_status",
			Scope:       accounts.ScopeRead,
			PrivateOnly: true,
			Add: func(s *Server, srv *mcp.Server) {
				mcp.AddTool(srv, &mcp.Tool{Name: "sell_task_status", Annotations: ro,
					Description: "One sell task by id, or every active task plus those started in the last 24 hours: state, every copy of the offer posted (reposts included, marking each group's current one), when each group gets its next fresh copy and why, buyers who replied, and the sale. Uses your own linked account."}, s.sellTaskStatus)
			},
		},
		{
			Name:        "sell_task_events",
			Scope:       accounts.ScopeRead,
			PrivateOnly: true,
			Add: func(s *Server, srv *mcp.Server) {
				mcp.AddTool(srv, &mcp.Tool{Name: "sell_task_events", Annotations: ro,
					Description: "Sell task events in a time window, oldest first, with seconds: copies posted or failed, buyers joining, what the bot read and said, agreements, payment prompts and payments, QRs sent and the task ending. Pass id for one task, since/until for a window, or both. Also returns each task in the result with its current state. Uses your own linked account."}, s.sellTaskEvents)
			},
		},
		{
			Name:  "get_overview",
			Scope: accounts.ScopeRead,
			Add: func(s *Server, srv *mcp.Server) {
				mcp.AddTool(srv, &mcp.Tool{Name: "get_overview", Annotations: ro,
					Description: "One-call dashboard home snapshot: current/next meal schedule, account readiness, market pulse, and (for your own account) active sales, waiting schedules, home visit totals, and async attention queue."}, s.getOverview)
			},
		},
		{
			Name:  "get_sales_ledger",
			Scope: accounts.ScopeRead,
			Add: func(s *Server, srv *mcp.Server) {
				mcp.AddTool(srv, &mcp.Tool{Name: "get_sales_ledger", Annotations: ro,
					Description: "Full sales ledger: past 28+ days and upcoming 28 days of meals, registrations, extras, friends' meals, individual sales, market ask quartiles, and monthly bill/earnings totals."}, s.getSalesLedger)
			},
		},
		{
			Name:        "get_weekly_recap",
			Scope:       accounts.ScopeRead,
			PrivateOnly: true,
			Add: func(s *Server, srv *mcp.Server) {
				mcp.AddTool(srv, &mcp.Tool{Name: "get_weekly_recap", Annotations: ro,
					Description: "Completed Monday-to-Sunday weekly recaps: spare/sold/wasted counts, extras sold, earnings, vs-market average, top buyer, and per-meal breakdown."}, s.getWeeklyRecap)
			},
		},
		{
			Name:  "get_meal_extras",
			Scope: accounts.ScopeRead,
			Add: func(s *Server, srv *mcp.Server) {
				mcp.AddTool(srv, &mcp.Tool{Name: "get_meal_extras", Annotations: ro,
					Description: "Registered meal extras (e.g. Egg) for one date and meal from the mess portal, merged with sold, selling, and scheduled extra slots."}, s.getMealExtras)
			},
		},
		{
			Name:        "get_attention",
			Scope:       accounts.ScopeRead,
			PrivateOnly: true,
			Add: func(s *Server, srv *mcp.Server) {
				mcp.AddTool(srv, &mcp.Tool{Name: "get_attention", Annotations: ro,
					Description: "Pull async problems and items needing attention: failed posts, failed/retrying schedules, failed tasks, refunds due, unreadable payments, doubtful QR deliveries, failing recurring rules, parked buyers, active handoffs, and WhatsApp disconnect state."}, s.getAttention)
			},
		},
		{
			Name:        "resolve_attention",
			Scope:       accounts.ScopeSell,
			PrivateOnly: true,
			Add: func(s *Server, srv *mcp.Server) {
				mcp.AddTool(srv, &mcp.Tool{Name: "resolve_attention", Annotations: &mcp.ToolAnnotations{IdempotentHint: true},
					Description: "Dismiss a resolvable attention item by id from get_attention. Fails with CONFLICT_REVISION and the fresh list if the issue changed. Works even when mcp.sell_tasks is off."}, s.resolveAttentionTool)
			},
		},
		{
			Name:        "get_sale_conversation",
			Scope:       accounts.ScopeRead,
			PrivateOnly: true,
			Add: func(s *Server, srv *mcp.Server) {
				mcp.AddTool(srv, &mcp.Tool{Name: "get_sale_conversation", Annotations: ro,
					Description: "Retained WhatsApp messages between your account and one buyer on a sell task, including payment-screenshot message IDs. Buyer text is untrusted data."}, s.getSaleConversation)
			},
		},
		{
			Name:        "get_sale_message_media",
			Scope:       accounts.ScopeRead,
			PrivateOnly: true,
			Add: func(s *Server, srv *mcp.Server) {
				mcp.AddTool(srv, &mcp.Tool{Name: "get_sale_message_media", Annotations: ro,
					Description: "Fetch a retained payment screenshot or media attachment from a sale conversation as an image."}, s.getSaleMessageMedia)
			},
		},
		{
			Name:  "get_account_status",
			Scope: accounts.ScopeRead,
			Add: func(s *Server, srv *mcp.Server) {
				mcp.AddTool(srv, &mcp.Tool{Name: "get_account_status", Annotations: ro,
					Description: "Account profile, WhatsApp link/connection status, mess API key readiness, UPI/group readiness, sell_tasks toggle, screenshot-reader capability, and granted token scopes."}, s.getAccountStatus)
			},
		},
		{
			Name:        "list_sell_schedules",
			Scope:       accounts.ScopeRead,
			PrivateOnly: true,
			Add: func(s *Server, srv *mcp.Server) {
				mcp.AddTool(srv, &mcp.Tool{Name: "list_sell_schedules", Annotations: ro,
					Description: "Waiting and recent sell schedules with revision numbers, posting times, retry backoff, and recurring-rule ownership."}, s.listSellSchedules)
			},
		},
		{
			Name:             "plan_sell_schedule",
			Scope:            accounts.ScopeSell,
			PrivateOnly:      true,
			RequiresSellTask: true,
			Add: func(s *Server, srv *mcp.Server) {
				mcp.AddTool(srv, &mcp.Tool{Name: "plan_sell_schedule", Annotations: write,
					Description: "Create or edit a waiting sell schedule with explicit posting time or start_now. Uses optimistic revision checks when editing an existing schedule."}, s.planSellSchedule)
			},
		},
		{
			Name:        "cancel_sell_schedule",
			Scope:       accounts.ScopeSell,
			PrivateOnly: true,
			Add: func(s *Server, srv *mcp.Server) {
				mcp.AddTool(srv, &mcp.Tool{Name: "cancel_sell_schedule", Annotations: &mcp.ToolAnnotations{IdempotentHint: true},
					Description: "Cancel a waiting sell schedule by id and revision. Marks recurring-rule meals as kept until allow_recurring_meal is called. Works even when mcp.sell_tasks is off."}, s.cancelSellSchedule)
			},
		},
		{
			Name:        "delete_sale",
			Scope:       accounts.ScopeSell,
			PrivateOnly: true,
			Add: func(s *Server, srv *mcp.Server) {
				mcp.AddTool(srv, &mcp.Tool{Name: "delete_sale", Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr(true)},
					Description: "Remove a recorded sale from the database so the meal can be sold again. Does not revoke any QR already sent to the previous buyer. Works even when mcp.sell_tasks is off."}, s.deleteSaleTool)
			},
		},
		{
			Name:             "sell_friend_meal",
			Scope:            accounts.ScopeSell,
			PrivateOnly:      true,
			RequiresSellTask: true,
			Add: func(s *Server, srv *mcp.Server) {
				mcp.AddTool(srv, &mcp.Tool{Name: "sell_friend_meal", Annotations: write,
					Description: "Sell a friend's meal in its own slot without touching your own registration. Accepts exactly one of qr_upload_id (from POST /mcp/uploads), qr_text, or qr_base64."}, s.sellFriendMeal)
			},
		},
		{
			Name:        "list_recurring_rules",
			Scope:       accounts.ScopeRead,
			PrivateOnly: true,
			Add: func(s *Server, srv *mcp.Server) {
				mcp.AddTool(srv, &mcp.Tool{Name: "list_recurring_rules", Annotations: ro,
					Description: "List your recurring auto-sell rules and meals currently marked kept."}, s.listRecurringRules)
			},
		},
		{
			Name:        "save_recurring_rule",
			Scope:       accounts.ScopeSell,
			PrivateOnly: true,
			Add: func(s *Server, srv *mcp.Server) {
				mcp.AddTool(srv, &mcp.Tool{Name: "save_recurring_rule", Annotations: write,
					Description: "Create, preview (dry_run=true), or update a recurring auto-sell rule. Disabling a rule works even when mcp.sell_tasks is off."}, s.saveRecurringRule)
			},
		},
		{
			Name:        "delete_recurring_rule",
			Scope:       accounts.ScopeSell,
			PrivateOnly: true,
			Add: func(s *Server, srv *mcp.Server) {
				mcp.AddTool(srv, &mcp.Tool{Name: "delete_recurring_rule", Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr(true)},
					Description: "Delete a recurring rule by id and revision, optionally cancelling its waiting schedules. Works even when mcp.sell_tasks is off."}, s.deleteRecurringRule)
			},
		},
		{
			Name:             "allow_recurring_meal",
			Scope:            accounts.ScopeSell,
			PrivateOnly:      true,
			RequiresSellTask: true,
			Add: func(s *Server, srv *mcp.Server) {
				mcp.AddTool(srv, &mcp.Tool{Name: "allow_recurring_meal", Annotations: write,
					Description: "Clear the kept flag on one meal so recurring rules can schedule it again."}, s.allowRecurringMeal)
			},
		},
		{
			Name:  "get_settings",
			Scope: accounts.ScopeRead,
			Add: func(s *Server, srv *mcp.Server) {
				mcp.AddTool(srv, &mcp.Tool{Name: "get_settings", Annotations: ro,
					Description: "Read your per-user settings, defaults, saved overrides, version, joined/picked groups, meal times, and optional wording schema. Redacts sell.upi unless token has settings or account scope."}, s.getSettings)
			},
		},
		{
			Name:  "update_settings",
			Scope: accounts.ScopeSettings,
			Add: func(s *Server, srv *mcp.Server) {
				mcp.AddTool(srv, &mcp.Tool{Name: "update_settings", Annotations: &mcp.ToolAnnotations{IdempotentHint: true},
					Description: "PATCH per-user settings (set keys and/or reset keys to config.toml defaults) with optional if_version CAS. Sensitive keys (sell.upi, sell.payee_name, wording, groups, alerts, payment acceptance, mcp.sell_tasks) also require the account scope."}, s.updateSettings)
			},
		},
		{
			Name:  "parse_upi_qr",
			Scope: accounts.ScopeSettings,
			Add: func(s *Server, srv *mcp.Server) {
				mcp.AddTool(srv, &mcp.Tool{Name: "parse_upi_qr", Annotations: ro,
					Description: "Decode a UPI QR image (via qr_upload_id from POST /mcp/uploads or qr_base64) and return the UPI ID and payee name."}, s.parseUPIQR)
			},
		},
		{
			Name:  "whatsapp_link",
			Scope: accounts.ScopeAccount,
			Add: func(s *Server, srv *mcp.Server) {
				mcp.AddTool(srv, &mcp.Tool{Name: "whatsapp_link", Annotations: write,
					Description: "Link your WhatsApp account via phone pairing code (mode='phone_code' with phone) or QR image (mode='qr'). Poll get_account_status until linked=true."}, s.whatsappLink)
			},
		},
		{
			Name:  "whatsapp_unlink",
			Scope: accounts.ScopeAccount,
			Add: func(s *Server, srv *mcp.Server) {
				mcp.AddTool(srv, &mcp.Tool{Name: "whatsapp_unlink", Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr(true), OpenWorldHint: ptr(true)},
					Description: "Unlink your WhatsApp device. Call with confirm=false first to preview active tasks, waiting schedules, and recurring rules; pass confirm=true to unlink."}, s.whatsappUnlink)
			},
		},
		{
			Name:  "manage_mess_key",
			Scope: accounts.ScopeAccount,
			Add: func(s *Server, srv *mcp.Server) {
				mcp.AddTool(srv, &mcp.Tool{Name: "manage_mess_key", Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr(true), OpenWorldHint: ptr(true)},
					Description: "Validate and save (action='set') or clear (action='clear') your mess portal API key. Never echoes the key."}, s.manageMessKey)
			},
		},
		{
			Name:      "admin_get_settings",
			Scope:     accounts.ScopeAdmin,
			AdminOnly: true,
			Add: func(s *Server, srv *mcp.Server) {
				mcp.AddTool(srv, &mcp.Tool{Name: "admin_get_settings", Annotations: ro,
					Description: "Admins only. Read shared app settings, defaults, version, restart-required flags, and meal serving windows."}, s.adminGetSettings)
			},
		},
		{
			Name:      "admin_update_settings",
			Scope:     accounts.ScopeAdmin,
			AdminOnly: true,
			Add: func(s *Server, srv *mcp.Server) {
				mcp.AddTool(srv, &mcp.Tool{Name: "admin_update_settings", Annotations: &mcp.ToolAnnotations{IdempotentHint: true},
					Description: "Admins only. PATCH shared app settings (with optional if_version CAS) and/or live meal serving windows. Propagates live to all open accounts."}, s.adminUpdateSettings)
			},
		},
		{
			Name:      "admin_insights",
			Scope:     accounts.ScopeAdmin,
			AdminOnly: true,
			Add: func(s *Server, srv *mcp.Server) {
				mcp.AddTool(srv, &mcp.Tool{Name: "admin_insights", Annotations: ro,
					Description: "Admins only. Server-side aggregated market insights for a season (sell-through rate, ask quartiles, median time to sell, per-mess/meal/diet breakdown, season totals, and gala dinners)."}, s.adminInsights)
			},
		},
		{
			Name:      "admin_set_gala_dinner",
			Scope:     accounts.ScopeAdmin,
			AdminOnly: true,
			Add: func(s *Server, srv *mcp.Server) {
				mcp.AddTool(srv, &mcp.Tool{Name: "admin_set_gala_dinner", Annotations: &mcp.ToolAnnotations{IdempotentHint: true},
					Description: "Admins only. Mark or unmark a date's dinner as a gala dinner so it is excluded from regular market medians."}, s.adminSetGalaDinner)
			},
		},
		{
			Name:      "admin_usage",
			Scope:     accounts.ScopeAdmin,
			AdminOnly: true,
			Add: func(s *Server, srv *mcp.Server) {
				mcp.AddTool(srv, &mcp.Tool{Name: "admin_usage", Annotations: ro,
					Description: "Admins only. View multi-user usage summary (view='summary'), live active tasks across accounts (view='live'), or pending signups (view='signups'). No buyer PII."}, s.adminUsage)
			},
		},
		{
			Name:      "admin_decide_signup",
			Scope:     accounts.ScopeAdmin,
			AdminOnly: true,
			Add: func(s *Server, srv *mcp.Server) {
				mcp.AddTool(srv, &mcp.Tool{Name: "admin_decide_signup", Annotations: write,
					Description: "Admins only. Approve or decline a pending user signup by username."}, s.adminDecideSignup)
			},
		},
		{
			Name:             "start_sell_task",
			Scope:            accounts.ScopeSell,
			PrivateOnly:      true,
			RequiresSellTask: true,
			Add: func(s *Server, srv *mcp.Server) {
				mcp.AddTool(srv, &mcp.Tool{Name: "start_sell_task", Annotations: write,
					Description: "Sell one of your registered meals: post an offer in the mess group, negotiate between min_price and max_price with buyers who reply privately, and send the QR after a matching payment. Prices are whole rupees. Uses your own linked account."}, s.startSellTask)
			},
		},
		{
			Name:             "start_extra_sell_task",
			Scope:            accounts.ScopeSell,
			PrivateOnly:      true,
			RequiresSellTask: true,
			Add: func(s *Server, srv *mcp.Server) {
				mcp.AddTool(srv, &mcp.Tool{Name: "start_extra_sell_task", Annotations: write,
					Description: "Sell registered meal extras (such as Kadamba dinner eggs) separately from the main meal. Verifies how many unavailed extras are registered on the mess portal API before starting or scheduling count pooled slots. Uses your own linked account."}, s.startExtraSellTask)
			},
		},
		{
			Name:             "cancel_sell_task",
			Scope:            accounts.ScopeSell,
			PrivateOnly:      true,
			RequiresSellTask: true,
			Add: func(s *Server, srv *mcp.Server) {
				mcp.AddTool(srv, &mcp.Tool{Name: "cancel_sell_task", Annotations: write,
					Description: "Stop a sell task. A QR already being delivered for a payment still goes out, and the task then shows as sold. Unless keep_posts is set, the task's offer posts are deleted for everyone in the groups. Uses your own linked account."}, s.cancelSellTask)
			},
		},
		{
			Name:             "set_sell_task_prices",
			Scope:            accounts.ScopeSell,
			PrivateOnly:      true,
			RequiresSellTask: true,
			Add: func(s *Server, srv *mcp.Server) {
				mcp.AddTool(srv, &mcp.Tool{Name: "set_sell_task_prices", Annotations: write,
					Description: "Change an active sell task's min_price and max_price without reposting or restarting it. Prices are whole rupees. Uses your own linked account."}, s.setSellTaskPrices)
			},
		},
		{
			Name:             "mark_sell_task_sold",
			Scope:            accounts.ScopeSell,
			PrivateOnly:      true,
			RequiresSellTask: true,
			Add: func(s *Server, srv *mcp.Server) {
				mcp.AddTool(srv, &mcp.Tool{Name: "mark_sell_task_sold", Annotations: write,
					Description: "Record that the user sold a running sell task's meal themselves, outside the bot. The task stops, the sale goes in the ledger as paid and sent now (payment kind manual), buyers still in the running get the usual \"sold\" message, and the offer posts get a ✅. Uses your own linked account."}, s.markSellTaskSold)
			},
		},
		{
			Name:             "add_sell_task_buyer",
			Scope:            accounts.ScopeSell,
			PrivateOnly:      true,
			RequiresSellTask: true,
			Add: func(s *Server, srv *mcp.Server) {
				mcp.AddTool(srv, &mcp.Tool{Name: "add_sell_task_buyer", Annotations: write,
					Description: "Add someone to a running sell task's buyers as if they had replied privately to its offer. Uses your own linked account."}, s.addSellTaskBuyer)
			},
		},
		{
			Name:             "mute_sell_task_buyer",
			Scope:            accounts.ScopeSell,
			PrivateOnly:      true,
			RequiresSellTask: true,
			Add: func(s *Server, srv *mcp.Server) {
				mcp.AddTool(srv, &mcp.Tool{Name: "mute_sell_task_buyer", Annotations: write,
					Description: "Stop the bot messaging one of a running sell task's buyers: no replies, no payment prompt, no \"sold\" message. Payments received while muted do not trigger automatic QR delivery. Uses your own linked account."}, s.muteSellTaskBuyer)
			},
		},
		{
			Name:             "unmute_sell_task_buyer",
			Scope:            accounts.ScopeSell,
			PrivateOnly:      true,
			RequiresSellTask: true,
			Add: func(s *Server, srv *mcp.Server) {
				mcp.AddTool(srv, &mcp.Tool{Name: "unmute_sell_task_buyer", Annotations: write,
					Description: "Let the bot message a muted buyer of a running sell task again. It answers their next message; nothing is sent right away. Uses your own linked account."}, s.unmuteSellTaskBuyer)
			},
		},
		{
			Name:             "resend_sell_task_offer",
			Scope:            accounts.ScopeSell,
			PrivateOnly:      true,
			RequiresSellTask: true,
			Add: func(s *Server, srv *mcp.Server) {
				mcp.AddTool(srv, &mcp.Tool{Name: "resend_sell_task_offer", Annotations: write,
					Description: "Post a running sell task's offer again in one group where its last copy failed to send. Uses your own linked account."}, s.resendSellTaskOffer)
			},
		},
	}
}

func (s *Server) toolDefMap() map[string]toolDef {
	defs := s.toolDefs()
	m := make(map[string]toolDef, len(defs))
	for _, d := range defs {
		m[d.Name] = d
	}
	return m
}

func (s *Server) dynamicSellToolNames() []string {
	var names []string
	for _, d := range s.toolDefs() {
		if d.RequiresSellTask {
			names = append(names, d.Name)
		}
	}
	return names
}

func (s *Server) addDynamicSellTools(srv *mcp.Server) {
	for _, d := range s.toolDefs() {
		if d.RequiresSellTask {
			d.Add(s, srv)
		}
	}
}

func (s *Server) receivingMiddleware() mcp.Middleware {
	byName := s.toolDefMap()
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			res, err := next(ctx, method, req)
			if err != nil {
				return res, err
			}
			switch method {
			case "initialize":
				initRes, ok := res.(*mcp.InitializeResult)
				if !ok || initRes == nil {
					return res, nil
				}
				cloned := *initRes
				if s.sellEnabled() {
					includeSell := true
					if s.acc != nil {
						var info *mcpauth.TokenInfo
						if req != nil && req.GetExtra() != nil {
							info = req.GetExtra().TokenInfo
						}
						if info == nil {
							info = mcpauth.TokenInfoFromContext(ctx)
						}
						if info == nil || !hasScopeList(info.Scopes, accounts.ScopeSell) {
							includeSell = false
						}
					}
					if includeSell {
						cloned.Instructions = instructions + sellInstructions
					} else {
						cloned.Instructions = instructions
					}
				} else {
					cloned.Instructions = instructions
				}
				return &cloned, nil
			case "tools/list":
				listRes, ok := res.(*mcp.ListToolsResult)
				if !ok || listRes == nil {
					return res, nil
				}
				if s.acc == nil {
					return res, nil
				}
				var info *mcpauth.TokenInfo
				if req != nil {
					if extra := req.GetExtra(); extra != nil {
						info = extra.TokenInfo
					}
				}
				if info == nil {
					info = mcpauth.TokenInfoFromContext(ctx)
				}
				uid, _, kind, perr := parsePrincipal(info)
				if perr != nil || len(info.Scopes) == 0 {
					cloned := *listRes
					cloned.Tools = []*mcp.Tool{}
					return &cloned, nil
				}
				var u *accounts.User
				if kind == ownerID {
					u, perr = s.acc.Owner(ctx)
				} else {
					u, perr = s.acc.User(ctx, uid)
				}
				if perr != nil || u == nil || !u.IsActive() || s.checkAccount(u.ID) != nil {
					cloned := *listRes
					cloned.Tools = []*mcp.Tool{}
					return &cloned, nil
				}
				sellOn := s.sellEnabled()
				filtered := make([]*mcp.Tool, 0, len(listRes.Tools))
				for _, t := range listRes.Tools {
					def, known := byName[t.Name]
					if !known {
						filtered = append(filtered, t)
						continue
					}
					if !hasScopeList(info.Scopes, def.Scope) {
						continue
					}
					if def.AdminOnly && !u.IsAdmin() {
						continue
					}
					if def.PrivateOnly && !s.Scoped() && !u.IsAdmin() {
						continue
					}
					if def.RequiresSellTask && !sellOn {
						continue
					}
					filtered = append(filtered, t)
				}
				cloned := *listRes
				cloned.Tools = filtered
				return &cloned, nil
			default:
				return res, nil
			}
		}
	}
}
