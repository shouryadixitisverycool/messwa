package mcpserver

import (
	"net/http"
	"time"

	mcpauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// HTTPHandler serves MCP over streamable HTTP. Every request needs a bearer
// token: a user's own MCP token, or legacy (MESSWA_MCP_TOKEN), which acts as
// the owner. With anonymous set, a request with no Authorization header also
// acts as the owner; run allows that only on loopback. Call SetAccounts
// first.
func (s *Server) HTTPHandler(legacy string, anonymous bool) (http.Handler, error) {
	mw, err := s.BearerMiddleware(legacy, anonymous)
	if err != nil {
		return nil, err
	}
	srv := s.MCP()
	h := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		if s.AccountServer == nil {
			return srv
		}
		info := mcpauth.TokenInfoFromContext(r.Context())
		uid, _, kind, err := parsePrincipal(info)
		if err != nil {
			return nil
		}
		if kind == ownerID {
			owner, oerr := s.acc.Owner(r.Context())
			if oerr != nil || owner == nil {
				return nil
			}
			uid = owner.ID
		}
		account, err := s.AccountServer(r.Context(), uid)
		if err != nil {
			return nil
		}
		return account.MCPServer()
	}, &mcp.StreamableHTTPOptions{
		SessionTimeout: 30 * time.Minute,
	})
	return mw(h), nil
}
