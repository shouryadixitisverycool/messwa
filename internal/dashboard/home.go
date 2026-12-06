package dashboard

import (
	"context"
	"net/http"

	"messwa/internal/accounts"
	"messwa/internal/config"
	"messwa/internal/mcpserver"
)

type homeVisitResp = mcpserver.HomeVisit

func homeRoutes(mux *http.ServeMux, cfg *config.Config, srv *mcpserver.Server) {
	wrap := func(fn http.HandlerFunc) http.Handler {
		return requireRole(accounts.Member, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !srv.Scoped() && !accounts.UserFrom(r.Context()).IsAdmin() {
				jsonError(w, "admins only", 403)
				return
			}
			fn(w, r)
		}))
	}
	handle := func(ping bool) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			userID := accounts.UserFrom(r.Context()).ID
			resp, err := buildHomeVisit(r.Context(), cfg, srv, userID, ping)
			if err != nil {
				jsonError(w, "Could not load home summary", 500)
				return
			}
			writeJSON(w, r, resp)
		}
	}
	mux.Handle("POST /api/home/visit", wrap(handle(true)))
	mux.Handle("GET /api/home/visit", wrap(handle(false)))
}

func buildHomeVisit(ctx context.Context, _ *config.Config, srv *mcpserver.Server, userID int64, ping bool) (homeVisitResp, error) {
	return srv.BuildHomeVisit(ctx, userID, ping)
}
