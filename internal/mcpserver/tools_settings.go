package mcpserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"messwa/internal/accounts"
	"messwa/internal/config"
	"messwa/internal/meals"
	"messwa/internal/store"
	"messwa/internal/upi"
	"messwa/internal/wording"
)

type SettingsGroupOut struct {
	JID    string `json:"jid"`
	Name   string `json:"name"`
	Joined bool   `json:"joined"`
	Picked bool   `json:"picked"`
	Order  int    `json:"order,omitempty"`
}

type WordingSchemaOut struct {
	Slots       []wording.Slot `json:"slots"`
	Vars        []wording.Var  `json:"vars"`
	MaxVariants int            `json:"max_variants"`
	MaxParts    int            `json:"max_parts"`
	MaxLen      int            `json:"max_len"`
}

func buildWordingSchema() *WordingSchemaOut {
	slots := make([]wording.Slot, len(wording.Slots))
	for i, sl := range wording.Slots {
		sl.Uses = sl.Allowed()
		slots[i] = sl
	}
	return &WordingSchemaOut{
		Slots:       slots,
		Vars:        wording.Vars,
		MaxVariants: wording.MaxVariants,
		MaxParts:    wording.MaxParts,
		MaxLen:      wording.MaxLen,
	}
}

func filterMapByKey(keep func(string) bool, m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		if keep(k) {
			out[k] = v
		}
	}
	return out
}

func mealTimesMap(ms []config.Meal) map[string]config.MealTime {
	out := make(map[string]config.MealTime, len(ms))
	for _, m := range ms {
		out[m.Name] = config.MealTime{Starts: m.Starts, Ends: m.Ends}
	}
	return out
}

// ---- get_settings ----

type GetSettingsIn struct {
	IncludeWordingSchema bool `json:"include_wording_schema,omitempty" jsonschema:"include the custom wording slots, template variables, and length limits"`
}

type GetSettingsOut struct {
	Version              int64                      `json:"version"`
	Values               map[string]any             `json:"values"`
	Defaults             map[string]any             `json:"defaults"`
	Saved                []string                   `json:"saved"`
	RestartRequired      []string                   `json:"restart_required"`
	ReadsScreenshots     bool                       `json:"reads_screenshots"`
	AcceptsPaymentImages bool                       `json:"accepts_payment_images"`
	MealsTimes           map[string]config.MealTime `json:"meals_times"`
	Groups               []SettingsGroupOut         `json:"groups"`
	GroupsChecked        bool                       `json:"groups_checked"`
	GroupsConnecting     bool                       `json:"groups_connecting,omitempty"`
	GroupsError          string                     `json:"groups_error,omitempty"`
	Meals                []string                   `json:"meals"`
	Messes               []string                   `json:"messes"`
	Wording              *WordingSchemaOut          `json:"wording,omitempty"`
}

func (s *Server) buildUserSettingsState(ctx context.Context, scopes []string, includeWording bool) (GetSettingsOut, error) {
	saved, ver, err := s.SettingsWithVersion(ctx)
	if err != nil {
		return GetSettingsOut{}, err
	}
	names, err := s.GroupNames(ctx)
	if err != nil {
		return GetSettingsOut{}, err
	}
	live := s.cfg.Live()
	values := filterMapByKey(config.IsPerUserSetting, live.Values())
	defaults := filterMapByKey(config.IsPerUserSetting, s.cfg.File().Values())

	// Redact sell.upi unless the caller has settings or account scope.
	if !hasScopeList(scopes, accounts.ScopeSettings) && !hasScopeList(scopes, accounts.ScopeAccount) {
		if v, ok := values["sell.upi"].(string); ok && strings.TrimSpace(v) != "" {
			values["sell.upi"] = "[configured]"
		}
		if v, ok := defaults["sell.upi"].(string); ok && strings.TrimSpace(v) != "" {
			defaults["sell.upi"] = "[configured]"
		}
	}

	out := GetSettingsOut{
		Version:              ver,
		Values:               values,
		Defaults:             defaults,
		Saved:                []string{},
		RestartRequired:      []string{},
		ReadsScreenshots:     s.ReadsScreenshots,
		AcceptsPaymentImages: live.Sell.AcceptPaymentImages,
		MealsTimes:           mealTimesMap(meals.Times(s.cfg)),
		Groups:               []SettingsGroupOut{},
		Meals:                []string{},
		Messes:               []string{},
	}
	for _, k := range config.SettingKeys() {
		if !config.IsPerUserSetting(k) {
			continue
		}
		if _, ok := saved[k]; ok {
			out.Saved = append(out.Saved, k)
		}
		if config.NeedsRestart(k) && !config.SameValue(k, s.cfg, live) {
			out.RestartRequired = append(out.RestartRequired, k)
		}
	}

	var joined map[string]string
	if gl, ok := s.Device.(GroupLister); ok && s.Device.Linked() {
		j, jerr := gl.JoinedGroups(ctx)
		switch {
		case errors.Is(jerr, ErrConnecting):
			out.GroupsConnecting = true
		case jerr != nil:
			out.GroupsError = jerr.Error()
		default:
			out.GroupsChecked = true
			joined = j
		}
	}

	pickedOrder := map[string]int{}
	if len(live.Sell.Groups) > 0 {
		for i, g := range live.Sell.Groups {
			pickedOrder[g] = i + 1
		}
	} else if live.Sell.GroupCount > 0 {
		for i, g := range s.cfg.Groups {
			if i >= live.Sell.GroupCount {
				break
			}
			pickedOrder[g] = i + 1
		}
	}
	for _, g := range s.cfg.Groups {
		name := names[g]
		if jn := joined[g]; jn != "" {
			name = jn
		}
		ord := pickedOrder[g]
		_, isJoined := joined[g]
		out.Groups = append(out.Groups, SettingsGroupOut{
			JID:    g,
			Name:   name,
			Joined: isJoined,
			Picked: ord > 0,
			Order:  ord,
		})
	}
	for _, m := range s.cfg.Meals {
		out.Meals = append(out.Meals, m.Name)
	}
	for _, m := range s.cfg.Messes {
		out.Messes = append(out.Messes, m.Name)
	}
	if includeWording {
		out.Wording = buildWordingSchema()
	}
	return out, nil
}

func (s *Server) getSettings(ctx context.Context, req *mcp.CallToolRequest, in GetSettingsIn) (*mcp.CallToolResult, GetSettingsOut, error) {
	_, scopes, _, err := s.requireScope(ctx, req, accounts.ScopeRead)
	if err != nil {
		return nil, GetSettingsOut{}, err
	}
	out, err := s.buildUserSettingsState(ctx, scopes, in.IncludeWordingSchema)
	if err != nil {
		return nil, GetSettingsOut{}, mapError(err)
	}
	return nil, out, nil
}

// ---- update_settings ----

type UpdateSettingsIn struct {
	Set       map[string]any `json:"set,omitempty" jsonschema:"map of per-user setting keys to new values (PATCH semantics: omitted keys stay unchanged)"`
	Reset     []string       `json:"reset,omitempty" jsonschema:"per-user setting keys to reset back to config.toml defaults"`
	IfVersion *int64         `json:"if_version,omitempty" jsonschema:"optional optimistic-concurrency version from get_settings (pass 0 on a fresh database)"`
}

func (s *Server) updateSettings(ctx context.Context, req *mcp.CallToolRequest, in UpdateSettingsIn) (*mcp.CallToolResult, GetSettingsOut, error) {
	start := time.Now()
	u, scopes, tokID, err := s.requireScope(ctx, req, accounts.ScopeSettings)
	if err != nil {
		return nil, GetSettingsOut{}, err
	}
	rawSet := make(config.Settings, len(in.Set))
	needsAccount := false
	for k, v := range in.Set {
		if !config.IsPerUserSetting(k) {
			err = mcpErr(ErrCodeForbiddenAdmin, fmt.Sprintf("only admins can change shared setting %q (use admin_update_settings)", k), false, "", nil)
			s.auditLog(u.ID, tokID, "update_settings", start, err)
			return nil, GetSettingsOut{}, err
		}
		if config.IsSensitiveSetting(k) {
			needsAccount = true
		}
		b, merr := json.Marshal(v)
		if merr != nil {
			err = mcpErr(ErrCodeInvalidInput, fmt.Sprintf("%s: %v", k, merr), false, "", nil)
			s.auditLog(u.ID, tokID, "update_settings", start, err)
			return nil, GetSettingsOut{}, err
		}
		rawSet[k] = b
	}
	for _, k := range in.Reset {
		if !config.IsPerUserSetting(k) {
			err = mcpErr(ErrCodeForbiddenAdmin, fmt.Sprintf("only admins can reset shared setting %q (use admin_update_settings)", k), false, "", nil)
			s.auditLog(u.ID, tokID, "update_settings", start, err)
			return nil, GetSettingsOut{}, err
		}
		if config.IsSensitiveSetting(k) {
			needsAccount = true
		}
	}
	if needsAccount && !hasScopeList(scopes, accounts.ScopeAccount) {
		err = mcpErr(ErrCodeInsufficientScope,
			"changing money, payment-acceptance, wording, group-targeting, alert, or mcp.sell_tasks settings requires the \"account\" MCP scope",
			false,
			"Create an MCP token with the \"account\" scope on the Account page or via messwa user token -scopes.",
			map[string]any{"required_scope": accounts.ScopeAccount, "token_scopes": scopes})
		s.auditLog(u.ID, tokID, "update_settings", start, err)
		return nil, GetSettingsOut{}, err
	}
	ver, err := s.PatchSettings(ctx, rawSet, in.Reset, config.IsPerUserSetting, u.ID, in.IfVersion)
	if err != nil {
		if errors.Is(err, store.ErrConflictRevision) {
			err = mcpErr(ErrCodeConflictRevision, err.Error(), true, "Call get_settings and retry with the latest version.", map[string]any{"current_version": ver})
		} else {
			err = mapError(err)
		}
		s.auditLog(u.ID, tokID, "update_settings", start, err)
		return nil, GetSettingsOut{}, err
	}
	st, serr := s.buildUserSettingsState(ctx, scopes, false)
	if serr != nil {
		serr = mapError(serr)
		s.auditLog(u.ID, tokID, "update_settings", start, serr)
		return nil, GetSettingsOut{}, serr
	}
	s.auditLog(u.ID, tokID, "update_settings", start, nil)
	return nil, st, nil
}

// ---- parse_upi_qr ----

type ParseUPIQRIn struct {
	QRUploadID string `json:"qr_upload_id,omitempty" jsonschema:"upload_id from POST /mcp/uploads (mutually exclusive with qr_base64)"`
	QRBase64   string `json:"qr_base64,omitempty" jsonschema:"base64-encoded PNG or JPEG UPI QR image (mutually exclusive with qr_upload_id)"`
}

type ParseUPIQROut struct {
	UPI       string `json:"upi"`
	PayeeName string `json:"payee_name,omitempty"`
}

func (s *Server) parseUPIQR(ctx context.Context, req *mcp.CallToolRequest, in ParseUPIQRIn) (*mcp.CallToolResult, ParseUPIQROut, error) {
	u, _, _, err := s.requireScope(ctx, req, accounts.ScopeSettings)
	if err != nil {
		return nil, ParseUPIQROut{}, err
	}
	hasUpload := strings.TrimSpace(in.QRUploadID) != ""
	hasBase64 := strings.TrimSpace(in.QRBase64) != ""
	if hasUpload == hasBase64 {
		return nil, ParseUPIQROut{}, mcpErr(ErrCodeInvalidInput, "provide exactly one of qr_upload_id or qr_base64", false, "", nil)
	}
	var data []byte
	if hasUpload {
		data, _, err = s.uploads().Consume(u.ID, strings.TrimSpace(in.QRUploadID))
		if err != nil {
			return nil, ParseUPIQROut{}, err
		}
	} else {
		raw := strings.TrimSpace(in.QRBase64)
		if idx := strings.Index(raw, ","); idx >= 0 && strings.HasPrefix(raw, "data:") {
			raw = raw[idx+1:]
		}
		if base64.StdEncoding.DecodedLen(len(raw)) > upi.MaxQR+64 {
			return nil, ParseUPIQROut{}, mcpErr(ErrCodeQRInvalid, "the QR image is over 5 MB", false, "", nil)
		}
		data, err = base64.StdEncoding.DecodeString(raw)
		if err != nil {
			return nil, ParseUPIQROut{}, mcpErr(ErrCodeQRInvalid, "invalid base64 image", false, "", nil)
		}
	}
	payload, err := upi.DecodeQRPayload(data)
	if err != nil {
		return nil, ParseUPIQROut{}, mcpErr(ErrCodeQRInvalid, err.Error(), false, "Upload a clear UPI QR code image from your payment app.", nil)
	}
	id, err := config.ParseUPI(payload)
	if err != nil {
		return nil, ParseUPIQROut{}, mcpErr(ErrCodeQRInvalid, err.Error(), false, "Upload a UPI QR code image from your payment app.", nil)
	}
	var name string
	if u, uerr := url.Parse(strings.TrimSpace(payload)); uerr == nil && strings.EqualFold(u.Scheme, "upi") {
		name = strings.TrimSpace(u.Query().Get("pn"))
	}
	return nil, ParseUPIQROut{UPI: id, PayeeName: name}, nil
}
