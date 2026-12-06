package mcpserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"messwa/internal/accounts"
	"messwa/internal/portal"
	"messwa/internal/store"
)

// ---- whatsapp_link ----

type WhatsAppLinkIn struct {
	Mode  string `json:"mode" jsonschema:"phone_code (recommended for chat bots) or qr"`
	Phone string `json:"phone,omitempty" jsonschema:"phone number with country code (required when mode is phone_code), e.g. +919876543210"`
}

func (s *Server) whatsappLink(ctx context.Context, req *mcp.CallToolRequest, in WhatsAppLinkIn) (*mcp.CallToolResult, any, error) {
	start := time.Now()
	u, _, tokID, err := s.requireScope(ctx, req, accounts.ScopeAccount)
	if err != nil {
		return nil, nil, err
	}
	if s.Device == nil {
		err = mcpErr(ErrCodeWhatsAppNotLinked, "WhatsApp linking requires the live run service", false, "", nil)
		s.auditLog(u.ID, tokID, "whatsapp_link", start, err)
		return nil, nil, err
	}
	if s.Device.Linked() {
		err = mcpErr(ErrCodeAlreadyExists, "WhatsApp is already linked", false, "Check get_account_status or call whatsapp_unlink before relinking.", nil)
		s.auditLog(u.ID, tokID, "whatsapp_link", start, err)
		return nil, nil, err
	}

	mode := strings.ToLower(strings.TrimSpace(in.Mode))
	switch mode {
	case "phone_code":
		if strings.TrimSpace(in.Phone) == "" {
			err = mcpErr(ErrCodeInvalidInput, "phone is required when mode is phone_code", false, "Pass your WhatsApp phone number with country code, e.g. +919876543210.", nil)
			s.auditLog(u.ID, tokID, "whatsapp_link", start, err)
			return nil, nil, err
		}
		code, lerr := s.Device.LinkCode(ctx, in.Phone)
		if lerr != nil {
			lerr = mapError(lerr)
			s.auditLog(u.ID, tokID, "whatsapp_link", start, lerr)
			return nil, nil, lerr
		}
		payload, _ := json.Marshal(map[string]any{
			"mode":         "phone_code",
			"code":         code,
			"instructions": "Open WhatsApp > Linked Devices > Link a Device > Link with phone number instead, and enter this code. Poll get_account_status until whatsapp.linked is true.",
		})
		s.auditLog(u.ID, tokID, "whatsapp_link", start, nil)
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: string(payload)}},
		}, nil, nil

	case "qr":
		if lerr := s.Device.Link(ctx); lerr != nil {
			lerr = mapError(lerr)
			s.auditLog(u.ID, tokID, "whatsapp_link", start, lerr)
			return nil, nil, lerr
		}
		// Device.Link starts pairing asynchronously; wait up to 20s for the
		// first QR frame while respecting ctx cancellation.
		deadline := time.Now().Add(20 * time.Second)
		for {
			if s.Device.Linked() {
				payload, _ := json.Marshal(map[string]any{
					"mode":   "qr",
					"linked": true,
				})
				s.auditLog(u.ID, tokID, "whatsapp_link", start, nil)
				return &mcp.CallToolResult{
					Content: []mcp.Content{&mcp.TextContent{Text: string(payload)}},
				}, nil, nil
			}
			var qrDataURI, statusErr string
			var pairing bool
			if st, ok := s.Device.Status().(map[string]any); ok {
				qrDataURI, _ = st["qr"].(string)
				statusErr, _ = st["error"].(string)
				pairing, _ = st["pairing"].(bool)
			}
			if qrDataURI != "" {
				raw := qrDataURI
				if idx := strings.Index(raw, ","); idx >= 0 && strings.HasPrefix(raw, "data:") {
					raw = raw[idx+1:]
				}
				pngBytes, derr := base64.StdEncoding.DecodeString(raw)
				if derr != nil {
					err = mcpErr(ErrCodeInternal, "failed to decode pairing QR image", true, "Retry whatsapp_link.", nil)
					s.auditLog(u.ID, tokID, "whatsapp_link", start, err)
					return nil, nil, err
				}
				meta, _ := json.Marshal(map[string]any{
					"mode":         "qr",
					"instructions": "Scan this QR code in WhatsApp > Linked Devices > Link a Device. Poll get_account_status until whatsapp.linked is true.",
				})
				s.auditLog(u.ID, tokID, "whatsapp_link", start, nil)
				return &mcp.CallToolResult{
					Content: []mcp.Content{
						&mcp.ImageContent{MIMEType: "image/png", Data: pngBytes},
						&mcp.TextContent{Text: string(meta)},
					},
				}, nil, nil
			}
			if !pairing {
				msg := statusErr
				if msg == "" {
					msg = "couldn't reach WhatsApp to get a QR code; try again"
				}
				err = mcpErr(ErrCodeWhatsAppDisconnected, msg, true, "Retry whatsapp_link.", nil)
				s.auditLog(u.ID, tokID, "whatsapp_link", start, err)
				return nil, nil, err
			}
			if time.Now().After(deadline) {
				err = mcpErr(ErrCodeWhatsAppDisconnected, "timed out waiting for WhatsApp QR code; try again", true, "Retry whatsapp_link or try mode='phone_code'.", nil)
				s.auditLog(u.ID, tokID, "whatsapp_link", start, err)
				return nil, nil, err
			}
			select {
			case <-time.After(200 * time.Millisecond):
			case <-ctx.Done():
				err = mcpErr(ErrCodeWhatsAppDisconnected, ctx.Err().Error(), true, "", nil)
				s.auditLog(u.ID, tokID, "whatsapp_link", start, err)
				return nil, nil, err
			}
		}

	default:
		err = mcpErr(ErrCodeInvalidInput, "mode must be 'phone_code' or 'qr'", false, "", nil)
		s.auditLog(u.ID, tokID, "whatsapp_link", start, err)
		return nil, nil, err
	}
}

// ---- whatsapp_unlink ----

type WhatsAppUnlinkIn struct {
	Confirm         bool `json:"confirm,omitempty" jsonschema:"must be true to unlink; omit or false to preview active tasks, schedules, and recurring rules that would be affected"`
	CancelSchedules bool `json:"cancel_schedules,omitempty" jsonschema:"also cancel all waiting sell schedules when unlinking"`
}

type WhatsAppUnlinkOut struct {
	Unlinked              bool   `json:"unlinked"`
	ConfirmRequired       bool   `json:"confirm_required,omitempty"`
	ActiveTasks           int    `json:"active_tasks"`
	WaitingSchedules      int    `json:"waiting_schedules"`
	CancelledSchedules    int    `json:"cancelled_schedules,omitempty"`
	EnabledRecurringRules int    `json:"enabled_recurring_rules"`
	Warning               string `json:"warning,omitempty"`
}

func (s *Server) whatsappUnlink(ctx context.Context, req *mcp.CallToolRequest, in WhatsAppUnlinkIn) (*mcp.CallToolResult, WhatsAppUnlinkOut, error) {
	start := time.Now()
	u, _, tokID, err := s.requireScope(ctx, req, accounts.ScopeAccount)
	if err != nil {
		return nil, WhatsAppUnlinkOut{}, err
	}
	if s.Device == nil {
		err = mcpErr(ErrCodeWhatsAppNotLinked, "WhatsApp unlinking requires the live run service", false, "", nil)
		s.auditLog(u.ID, tokID, "whatsapp_unlink", start, err)
		return nil, WhatsAppUnlinkOut{}, err
	}
	if st, ok := s.Device.Status().(map[string]any); ok {
		if pairing, _ := st["pairing"].(bool); pairing {
			err = mcpErr(ErrCodeInvalidInput, "wait for pairing to finish before unlinking", true, "", nil)
			s.auditLog(u.ID, tokID, "whatsapp_unlink", start, err)
			return nil, WhatsAppUnlinkOut{}, err
		}
	}

	activeTasks := 0
	if tasks, terr := s.st.SellTasks(ctx, s.now()); terr == nil {
		for _, t := range tasks {
			if t.State == store.TaskActive {
				activeTasks++
			}
		}
	}
	var waiting []store.SellSchedule
	if scs, serr := s.st.SellSchedules(ctx, s.now()); serr == nil {
		for _, sc := range scs {
			if sc.State == store.ScheduleWaiting {
				waiting = append(waiting, sc)
			}
		}
	}
	enabledRules := 0
	if rules, rerr := s.RecurringRules(ctx, u.ID); rerr == nil {
		for _, r := range rules {
			if r.Enabled {
				enabledRules++
			}
		}
	}

	if !in.Confirm {
		return nil, WhatsAppUnlinkOut{
			Unlinked:              false,
			ConfirmRequired:       true,
			ActiveTasks:           activeTasks,
			WaitingSchedules:      len(waiting),
			EnabledRecurringRules: enabledRules,
			Warning:               "Call whatsapp_unlink with confirm=true to proceed. Active tasks will be cancelled without deleting group posts; waiting schedules remain unless cancel_schedules=true.",
		}, nil
	}

	if err := s.Device.Unlink(ctx); err != nil {
		err = mapError(err)
		s.auditLog(u.ID, tokID, "whatsapp_unlink", start, err)
		return nil, WhatsAppUnlinkOut{}, err
	}
	cancelled := 0
	if in.CancelSchedules {
		planner, hasPlanner := s.sell.(SchedulePlanner)
		for _, sc := range waiting {
			if hasPlanner {
				if planner.CancelPlannedSchedule(ctx, sc.ID, sc.Revision) == nil {
					cancelled++
				}
			} else if ok, cerr := s.st.CancelPlannedSchedule(ctx, sc.ID, sc.Revision); cerr == nil && ok {
				cancelled++
			}
		}
	}
	s.auditLog(u.ID, tokID, "whatsapp_unlink", start, nil)
	return nil, WhatsAppUnlinkOut{
		Unlinked:              true,
		ActiveTasks:           activeTasks,
		WaitingSchedules:      len(waiting) - cancelled,
		CancelledSchedules:    cancelled,
		EnabledRecurringRules: enabledRules,
		Warning:               "Unlinked. Any active tasks were cancelled without deleting their group posts.",
	}, nil
}

// ---- manage_mess_key ----

type ManageMessKeyIn struct {
	Action string `json:"action" jsonschema:"set or clear"`
	Key    string `json:"key,omitempty" jsonschema:"mess portal API key (required when action is set; never echoed or logged)"`
}

type ManageMessKeyOut struct {
	Action            string `json:"action"`
	MessKeyConfigured bool   `json:"mess_key_configured"`
}

func (s *Server) validateMessKey(ctx context.Context, key string) error {
	if s.CheckMessKey != nil {
		return s.CheckMessKey(ctx, key)
	}
	if root := s.RootServer(); root != s && root.CheckMessKey != nil {
		return root.CheckMessKey(ctx, key)
	}
	c, err := portal.New(strings.TrimSpace(key))
	if err != nil {
		return err
	}
	today := s.now().In(s.cfg.Location()).Format(time.DateOnly)
	_, err = c.Registrations(ctx, today, today)
	return err
}

func (s *Server) manageMessKey(ctx context.Context, req *mcp.CallToolRequest, in ManageMessKeyIn) (*mcp.CallToolResult, ManageMessKeyOut, error) {
	start := time.Now()
	u, _, tokID, err := s.requireScope(ctx, req, accounts.ScopeAccount)
	if err != nil {
		return nil, ManageMessKeyOut{}, err
	}
	if s.acc == nil {
		err = mcpErr(ErrCodeInvalidInput, "accounts are not configured on this server", false, "", nil)
		s.auditLog(u.ID, tokID, "manage_mess_key", start, err)
		return nil, ManageMessKeyOut{}, err
	}
	action := strings.ToLower(strings.TrimSpace(in.Action))
	switch action {
	case "set":
		if !s.acc.CanStoreKeys() {
			err = mcpErr(ErrCodeInvalidInput, accounts.ErrNoSecret.Error(), false, "Configure MESSWA_SECRET on the server before storing mess API keys.", nil)
			s.auditLog(u.ID, tokID, "manage_mess_key", start, err)
			return nil, ManageMessKeyOut{}, err
		}
		key := strings.TrimSpace(in.Key)
		if key == "" {
			err = mcpErr(ErrCodeInvalidInput, "key is required when action is set", false, "", nil)
			s.auditLog(u.ID, tokID, "manage_mess_key", start, err)
			return nil, ManageMessKeyOut{}, err
		}
		if verr := s.validateMessKey(ctx, key); verr != nil {
			err = mcpErr(ErrCodeMessKeyInvalid, "the mess portal didn't accept that key: "+verr.Error(), false, "Check the key in your mess portal and retry.", nil)
			s.auditLog(u.ID, tokID, "manage_mess_key", start, err)
			return nil, ManageMessKeyOut{}, err
		}
		if serr := s.acc.SetMessKey(ctx, u.ID, key); serr != nil {
			err = mapError(serr)
			s.auditLog(u.ID, tokID, "manage_mess_key", start, err)
			return nil, ManageMessKeyOut{}, err
		}
		s.RegCache().Forget(u.ID)
		s.auditLog(u.ID, tokID, "manage_mess_key", start, nil)
		return nil, ManageMessKeyOut{Action: "set", MessKeyConfigured: true}, nil

	case "clear":
		if cerr := s.acc.ClearMessKey(ctx, u.ID); cerr != nil {
			err = mapError(cerr)
			s.auditLog(u.ID, tokID, "manage_mess_key", start, err)
			return nil, ManageMessKeyOut{}, err
		}
		s.RegCache().Forget(u.ID)
		s.auditLog(u.ID, tokID, "manage_mess_key", start, nil)
		return nil, ManageMessKeyOut{Action: "clear", MessKeyConfigured: false}, nil

	default:
		err = mcpErr(ErrCodeInvalidInput, "action must be 'set' or 'clear'", false, "", nil)
		s.auditLog(u.ID, tokID, "manage_mess_key", start, err)
		return nil, ManageMessKeyOut{}, err
	}
}
