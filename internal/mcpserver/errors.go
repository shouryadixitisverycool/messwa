package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"strings"

	"messwa/internal/portal"
	"messwa/internal/store"
)

// Standardized machine-readable MCP error codes.
const (
	ErrCodeUnauthenticated      = "UNAUTHENTICATED"
	ErrCodeAccountDisabled      = "ACCOUNT_DISABLED"
	ErrCodeForbiddenAdmin       = "FORBIDDEN_ADMIN"
	ErrCodeInsufficientScope    = "INSUFFICIENT_SCOPE"
	ErrCodeSellTasksDisabled    = "SELL_TASKS_DISABLED"
	ErrCodeWhatsAppNotLinked    = "WHATSAPP_NOT_LINKED"
	ErrCodeWhatsAppDisconnected = "WHATSAPP_DISCONNECTED"
	ErrCodeMessKeyMissing       = "MESS_KEY_MISSING"
	ErrCodeMessKeyInvalid       = "MESS_KEY_INVALID"
	ErrCodeNeedsGroups          = "NEEDS_GROUPS"
	ErrCodePortalUnavailable    = "PORTAL_UNAVAILABLE"
	ErrCodeInvalidInput         = "INVALID_INPUT"
	ErrCodeHiddenMeal           = "HIDDEN_MEAL"
	ErrCodeNotRegistered        = "NOT_REGISTERED"
	ErrCodeMealAlreadyAvailed   = "MEAL_ALREADY_AVAILED"
	ErrCodeTooEarlyToPost       = "TOO_EARLY_TO_POST"
	ErrCodeExtraUnavailable     = "EXTRA_UNAVAILABLE"
	ErrCodeSavedContactBlocked  = "SAVED_CONTACT_BLOCKED"
	ErrCodeQRInvalid            = "QR_INVALID"
	ErrCodeNotFound             = "NOT_FOUND"
	ErrCodeAlreadyExists        = "ALREADY_EXISTS"
	ErrCodeConflictRevision     = "CONFLICT_REVISION"
	ErrCodeTaskInactive         = "TASK_INACTIVE"
	ErrCodeScheduleNotWaiting   = "SCHEDULE_NOT_WAITING"
	ErrCodeRateLimited          = "RATE_LIMITED"
	ErrCodeInternal             = "INTERNAL_ERROR"
)

// MCPError implements error and serializes to deterministic JSON so go-sdk's
// typed tool handlers return CallToolResult{IsError: true, Content: [JSON]}
// while bypassing outputSchema validation.
type MCPError struct {
	Code      string         `json:"code"`
	Message   string         `json:"message"`
	Retryable bool           `json:"retryable"`
	Action    string         `json:"action,omitempty"`
	Details   map[string]any `json:"details,omitempty"`
}

type errorEnvelope struct {
	Error *MCPError `json:"error"`
}

func (e *MCPError) Error() string {
	b, err := json.Marshal(errorEnvelope{Error: e})
	if err != nil {
		return e.Message
	}
	return string(b)
}

func mcpErr(code, msg string, retryable bool, action string, details map[string]any) error {
	return &MCPError{
		Code:      code,
		Message:   msg,
		Retryable: retryable,
		Action:    action,
		Details:   details,
	}
}

func errCodeOf(err error) string {
	if err == nil {
		return ""
	}
	var me *MCPError
	if errors.As(err, &me) {
		return me.Code
	}
	return ErrCodeInternal
}

// mapError converts domain/store/portal errors into structured MCPError values
// without breaking existing error text cues.
func mapError(err error) error {
	if err == nil {
		return nil
	}
	var me *MCPError
	if errors.As(err, &me) {
		return me
	}
	msg := err.Error()
	lower := strings.ToLower(msg)
	var ne net.Error
	switch {
	case errors.Is(err, store.ErrConflictRevision):
		return mcpErr(ErrCodeConflictRevision, msg, true, "Reload the resource and retry with its latest revision.", nil)
	case errors.Is(err, store.ErrNotFound):
		return mcpErr(ErrCodeNotFound, msg, false, "", nil)
	case errors.Is(err, portal.ErrNoKey):
		return mcpErr(ErrCodeMessKeyMissing, msg, false, "Save a mess API key with manage_mess_key (requires account scope) or on the Account page.", nil)
	case errors.Is(err, context.DeadlineExceeded) || errors.As(err, &ne) || strings.Contains(lower, "portal") && (strings.Contains(lower, "status 5") || strings.Contains(lower, "timeout") || strings.Contains(lower, "connection refused") || strings.Contains(lower, "unreachable")):
		return mcpErr(ErrCodePortalUnavailable, msg, true, "Retry shortly; the upstream portal or network timed out.", nil)
	case strings.Contains(lower, "schedule it instead") || strings.Contains(lower, "can go up once"):
		return mcpErr(ErrCodeTooEarlyToPost, msg, false, "Use plan_sell_schedule or set schedule_if_early=true to schedule once the previous meal ends.", nil)
	case strings.Contains(lower, "turned off in your settings") || strings.Contains(lower, "hidden in settings"):
		return mcpErr(ErrCodeHiddenMeal, msg, false, "Turn hide_snacks off in settings if you want to use snacks.", nil)
	case strings.Contains(lower, "not active"):
		return mcpErr(ErrCodeTaskInactive, msg, false, "Inspect the task with sell_task_status.", nil)
	case strings.Contains(lower, "not waiting"):
		return mcpErr(ErrCodeScheduleNotWaiting, msg, false, "Check list_sell_schedules or sell_task_status for its current state.", nil)
	case strings.Contains(lower, "saved contact"):
		return mcpErr(ErrCodeSavedContactBlocked, msg, false, "Change sell.buyers to anyone if you want saved contacts included.", nil)
	case strings.Contains(lower, "already has a delivery") || strings.Contains(lower, "already running") || strings.Contains(lower, "already scheduled"):
		return mcpErr(ErrCodeAlreadyExists, msg, false, "Check get_overview, sell_task_status, or list_sell_schedules.", nil)
	case strings.Contains(lower, "expected exactly one active registration") || strings.Contains(lower, "cancelled, used or not a regular"):
		return mcpErr(ErrCodeNotRegistered, msg, false, "Check my_registrations or get_sales_ledger for this date and meal.", nil)
	case strings.Contains(lower, "unavailed") || strings.Contains(lower, "no ") && strings.Contains(lower, "registered for"):
		return mcpErr(ErrCodeExtraUnavailable, msg, false, "Check get_meal_extras with refresh=true for current availability.", nil)
	case strings.Contains(lower, "not found") || strings.Contains(lower, "no sell task") || strings.Contains(lower, "no listing") || strings.Contains(lower, "no direct chat"):
		return mcpErr(ErrCodeNotFound, msg, false, "", nil)
	case strings.Contains(lower, "changed or started") || strings.Contains(lower, "changed or was deleted"):
		return mcpErr(ErrCodeConflictRevision, msg, true, "Reload the resource and retry with its latest revision.", nil)
	case strings.Contains(lower, "must be") || strings.Contains(lower, "must name") || strings.Contains(lower, "invalid") || strings.Contains(lower, "unknown setting") || strings.Contains(lower, "choose "):
		return mcpErr(ErrCodeInvalidInput, msg, false, "", nil)
	default:
		return mcpErr(ErrCodeInternal, msg, true, "Retry shortly if transient, or check get_attention / server logs.", nil)
	}
}
