package dashboard

import (
	"context"
	"net/http"

	"messwa/internal/accounts"
	"messwa/internal/config"
	"messwa/internal/mcpserver"
)

type (
	WeekRecap  = mcpserver.WeekRecap
	RecapBuyer = mcpserver.RecapBuyer
	RecapMeal  = mcpserver.RecapMeal
)

type recapResp struct {
	Owner bool        `json:"owner"`
	Weeks []WeekRecap `json:"weeks"`
}

func recapHandler(cfg *config.Config, srv *mcpserver.Server, cache *regCache) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		st, err := buildSales(r.Context(), cfg, srv, cache, accounts.UserFrom(r.Context()))
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, r, recapResp{Owner: st.Owner, Weeks: weeklyRecaps(st)})
	}
}

// WeeklyRecaps is user u's completed Monday-to-Sunday weeks, newest first,
// as the Money tab's recap shows them.
func WeeklyRecaps(ctx context.Context, cfg *config.Config, srv *mcpserver.Server, acc *accounts.Accounts, u *accounts.User) ([]WeekRecap, error) {
	st, err := buildSales(ctx, cfg, srv, wrapRegCache(srv.RegCache(), acc), u)
	if err != nil {
		return nil, err
	}
	return weeklyRecaps(st), nil
}

func weeklyRecaps(st salesState) []WeekRecap {
	return mcpserver.WeeklyRecapsFromState(st)
}
