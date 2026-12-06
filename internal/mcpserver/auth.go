package mcpserver

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	mcpauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"messwa/internal/accounts"
)

// parsePrincipal parses TokenInfo.UserID produced by BearerVerifier:
//   - "owner" -> (0, 0, "owner", nil) for single-server / pre-admin mode
//   - "<uid>:tok:<tid>" -> (uid, tid, "token", nil)
//   - "<uid>:legacy" -> (uid, 0, "legacy", nil)
//   - "<uid>:loopback" -> (uid, 0, "loopback", nil)
//   - "<uid>" -> (uid, 0, "user", nil) for legacy test callers
func parsePrincipal(info *mcpauth.TokenInfo) (userID, tokenID int64, kind string, err error) {
	if info == nil || info.UserID == "" {
		return 0, 0, "", errors.New("not signed in")
	}
	raw := info.UserID
	if raw == ownerID {
		return 0, 0, ownerID, nil
	}
	if uidStr, rest, ok := strings.Cut(raw, ":"); ok {
		uid, err := strconv.ParseInt(uidStr, 10, 64)
		if err != nil {
			return 0, 0, "", errors.New("not signed in")
		}
		if rest == "legacy" || rest == "loopback" {
			return uid, 0, rest, nil
		}
		if tidStr, ok := strings.CutPrefix(rest, "tok:"); ok {
			tid, err := strconv.ParseInt(tidStr, 10, 64)
			if err != nil {
				return 0, 0, "", errors.New("not signed in")
			}
			return uid, tid, "token", nil
		}
		return 0, 0, "", errors.New("not signed in")
	}
	uid, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, 0, "", errors.New("not signed in")
	}
	return uid, 0, "user", nil
}

func (s *Server) ownerScopes() []string {
	cfg := s.cfg.Live()
	if len(cfg.MCP.OwnerScopes) > 0 {
		if sc, err := accounts.ParseScopes(cfg.MCP.OwnerScopes, true); err == nil && len(sc) > 0 {
			return sc
		}
	}
	return append([]string(nil), accounts.DefaultScopes...)
}

// BearerMiddleware builds the shared HTTP Bearer auth wrapper used by both
// /mcp and /mcp/uploads so every MCP surface shares one token verifier and
// principal encoding.
func (s *Server) BearerMiddleware(legacy string, anonymous bool) (func(http.Handler) http.Handler, error) {
	if s.acc == nil {
		return nil, errors.New("mcpserver: BearerMiddleware needs SetAccounts")
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	internal := "internal_" + hex.EncodeToString(b)
	same := func(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

	verify := func(ctx context.Context, token string, _ *http.Request) (*mcpauth.TokenInfo, error) {
		isLoopback := anonymous && same(token, internal)
		isLegacy := legacy != "" && same(token, legacy)
		if isLoopback || isLegacy {
			u, err := s.acc.Owner(ctx)
			if err != nil {
				return nil, err
			}
			kind := "legacy"
			if isLoopback {
				kind = "loopback"
			}
			scopes := s.ownerScopes()
			if s.AccountServer == nil {
				return &mcpauth.TokenInfo{UserID: ownerID, Scopes: scopes, Extra: map[string]any{"kind": kind}}, nil
			}
			return &mcpauth.TokenInfo{
				UserID: fmt.Sprintf("%d:%s", u.ID, kind),
				Scopes: scopes,
				Extra:  map[string]any{"kind": kind},
			}, nil
		}
		u, tokID, scopes, err := s.acc.VerifyTokenAuth(ctx, token)
		if err != nil {
			return nil, err
		}
		if u == nil {
			return nil, fmt.Errorf("%w: unknown or revoked token", mcpauth.ErrInvalidToken)
		}
		return &mcpauth.TokenInfo{
			UserID: fmt.Sprintf("%d:tok:%d", u.ID, tokID),
			Scopes: scopes,
			Extra:  map[string]any{"token_id": tokID, "kind": "token"},
		}, nil
	}
	reqBearer := mcpauth.RequireBearerToken(verify, &mcpauth.RequireBearerTokenOptions{AllowMissingExpiration: true})
	return func(next http.Handler) http.Handler {
		authed := reqBearer(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if anonymous && r.Header.Get("Authorization") == "" {
				r = r.Clone(r.Context())
				r.Header.Set("Authorization", "Bearer "+internal)
			}
			authed.ServeHTTP(w, r)
		})
	}, nil
}

func tokenInfoFromReq(ctx context.Context, req *mcp.CallToolRequest) *mcpauth.TokenInfo {
	if req != nil && req.Extra != nil && req.Extra.TokenInfo != nil {
		return req.Extra.TokenInfo
	}
	return mcpauth.TokenInfoFromContext(ctx)
}

func hasScopeList(scopes []string, need string) bool {
	return slices.Contains(scopes, need)
}

// callerAuth returns the active user, granted scopes, and token ID (0 for
// local/legacy/loopback). Local single-user tests (s.acc == nil) get full scopes.
func (s *Server) callerAuth(ctx context.Context, req *mcp.CallToolRequest) (*accounts.User, []string, int64, error) {
	if s.acc == nil {
		return &accounts.User{Name: "local", Role: accounts.Admin, Status: accounts.Active},
			[]string{accounts.ScopeRead, accounts.ScopeSell, accounts.ScopeSettings, accounts.ScopeAccount, accounts.ScopeAdmin}, 0, nil
	}
	info := tokenInfoFromReq(ctx, req)
	uid, tokID, kind, err := parsePrincipal(info)
	if err != nil {
		return nil, nil, 0, mcpErr(ErrCodeUnauthenticated, "not signed in", false, "Provide a valid Authorization: Bearer token.", nil)
	}
	var u *accounts.User
	if kind == ownerID {
		u, err = s.acc.Owner(ctx)
	} else {
		u, err = s.acc.User(ctx, uid)
	}
	if err != nil {
		return nil, nil, 0, mapError(err)
	}
	if !u.IsActive() {
		return nil, nil, 0, mcpErr(ErrCodeAccountDisabled, "this account no longer exists, is blocked, or isn't approved yet", false, "", nil)
	}
	if err := s.checkAccount(u.ID); err != nil {
		return nil, nil, 0, mcpErr(ErrCodeForbiddenAdmin, err.Error(), false, "", nil)
	}
	scopes := info.Scopes
	if len(scopes) == 0 {
		// Fail closed for tokens with empty scopes.
		return nil, nil, 0, mcpErr(ErrCodeInsufficientScope, "token has no scopes", false, "Mint a new MCP token with scopes on the Account page or via CLI.", nil)
	}
	return u, scopes, tokID, nil
}

func (s *Server) requireScope(ctx context.Context, req *mcp.CallToolRequest, scope string) (*accounts.User, []string, int64, error) {
	u, scopes, tokID, err := s.callerAuth(ctx, req)
	if err != nil {
		return nil, nil, 0, err
	}
	if !hasScopeList(scopes, scope) {
		return nil, nil, 0, mcpErr(ErrCodeInsufficientScope,
			fmt.Sprintf("this tool requires the %q MCP scope", scope),
			false,
			fmt.Sprintf("Create an MCP token with the %q scope on the Account page or via messwa user token -scopes.", scope),
			map[string]any{"required_scope": scope, "token_scopes": scopes})
	}
	return u, scopes, tokID, nil
}

// readPrivate authorizes reading private account data (sales, DMs, attention,
// schedules, recurring rules). It never requires mcp.sell_tasks or linked WA.
func (s *Server) readPrivate(ctx context.Context, req *mcp.CallToolRequest) (*accounts.User, []string, int64, error) {
	u, scopes, tokID, err := s.requireScope(ctx, req, accounts.ScopeRead)
	if err != nil {
		return nil, nil, 0, err
	}
	if !s.Scoped() && !u.IsAdmin() {
		return nil, nil, 0, mcpErr(ErrCodeForbiddenAdmin, "only admins can read the linked WhatsApp account's private data", false, "", nil)
	}
	return u, scopes, tokID, nil
}

// sellGate authorizes sell-scoped mutations. When requireLive is true, it also
// requires mcp.sell_tasks enabled and a linked WhatsApp device; cleanup/DB-only
// ops pass requireLive=false so they continue working while selling is paused.
func (s *Server) sellGate(ctx context.Context, req *mcp.CallToolRequest, requireLive bool) (*accounts.User, []string, int64, error) {
	u, scopes, tokID, err := s.requireScope(ctx, req, accounts.ScopeSell)
	if err != nil {
		return nil, nil, 0, err
	}
	if !s.Scoped() && !u.IsAdmin() {
		return nil, nil, 0, mcpErr(ErrCodeForbiddenAdmin, "only admins can run sell actions for the linked WhatsApp account", false, "", nil)
	}
	if requireLive {
		if s.Scoped() && (s.Device == nil || !s.Device.Linked()) {
			return nil, nil, 0, mcpErr(ErrCodeWhatsAppNotLinked, "link your WhatsApp account first", false, "Call whatsapp_link (requires account scope) or link on the Account page.", nil)
		}
		if !s.sellEnabled() {
			return nil, nil, 0, mcpErr(ErrCodeSellTasksDisabled, "sell tasks are turned off; an admin or account-scoped token can turn them on in settings", false, "Enable mcp.sell_tasks via update_settings (requires account scope) or Settings > Advanced.", nil)
		}
	}
	return u, scopes, tokID, nil
}

// adminGate authorizes admin tools: requires BOTH admin scope AND u.IsAdmin()
// at call time.
func (s *Server) adminGate(ctx context.Context, req *mcp.CallToolRequest) (*accounts.User, []string, int64, error) {
	u, scopes, tokID, err := s.requireScope(ctx, req, accounts.ScopeAdmin)
	if err != nil {
		return nil, nil, 0, err
	}
	if !u.IsAdmin() {
		return nil, nil, 0, mcpErr(ErrCodeForbiddenAdmin, "admins only", false, "", nil)
	}
	return u, scopes, tokID, nil
}

// auditLog records a structured slog line for every mutating MCP tool call,
// intentionally omitting argument values so secrets/QRs/UPIs are never logged.
func (s *Server) auditLog(userID, tokenID int64, tool string, start time.Time, err error) {
	outcome := "ok"
	code := ""
	if err != nil {
		outcome = "error"
		code = errCodeOf(err)
	}
	slog.Info("mcp mutation",
		"user_id", userID,
		"token_id", tokenID,
		"tool", tool,
		"outcome", outcome,
		"error_code", code,
		"duration_ms", time.Since(start).Milliseconds(),
	)
}
