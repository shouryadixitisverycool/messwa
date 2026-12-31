package dashboard

import (
	"context"
	"net/http"
	"strings"
	"time"

	"messwa/internal/accounts"
	"messwa/internal/config"
	marketask "messwa/internal/market"
	"messwa/internal/mcpserver"
	"messwa/internal/portal"
)

const salesDays = mcpserver.SalesDays

type (
	salesState     = mcpserver.SalesState
	friendMeal     = mcpserver.FriendMealView
	salesDay       = mcpserver.SalesDay
	cell           = mcpserver.SalesCell
	cellExtra      = mcpserver.CellExtra
	extraSlot      = mcpserver.ExtraSlot
	cellTask       = mcpserver.CellTask
	aheadCell      = mcpserver.AheadCell
	cellSchedule   = mcpserver.CellSchedule
	taskBuyer      = mcpserver.TaskBuyer
	sale           = mcpserver.SaleRecord
	mealMarket     = mcpserver.MealMarket
	month          = mcpserver.MonthSummary
	bill           = mcpserver.BillSummary
	mealExtrasResp = mcpserver.MealExtrasResp
	salesOpts      = mcpserver.SalesOpts
)

// readRegistrations reads the portal with that user's own mess API key.
// Tests replace it.
var readRegistrations = func(ctx context.Context, acc *accounts.Accounts, userID int64, from, to string) ([]portal.Registration, error) {
	c, err := acc.Portal(ctx, userID)
	if err != nil {
		return nil, err
	}
	return c.Registrations(ctx, from, to)
}

// readBill reads that user's mess bill for a month. Tests replace it.
var readBill = func(ctx context.Context, acc *accounts.Accounts, userID int64, year, month int) (portal.Bill, error) {
	c, err := acc.Portal(ctx, userID)
	if err != nil {
		return portal.Bill{}, err
	}
	return c.Bill(ctx, year, month)
}

// readExtras reads that user's registered extras for one meal. Tests replace it.
var readExtras = func(ctx context.Context, acc *accounts.Accounts, userID int64, date, meal string) ([]portal.ExtraRegistration, error) {
	if acc == nil {
		return nil, portal.ErrNoKey
	}
	c, err := acc.Portal(ctx, userID)
	if err != nil {
		return nil, err
	}
	return c.ExtraRegistrations(ctx, date, meal)
}

// regCache wraps mcpserver.RegCache so dashboard and MCP share one non-blocking
// portal cache while dashboard unit tests can still swap readRegistrations,
// readBill and readExtras.
type regCache struct {
	inner *mcpserver.RegCache
	acc   *accounts.Accounts
}

func newRegCache(acc *accounts.Accounts) *regCache {
	return wrapRegCache(mcpserver.NewRegCache(acc), acc)
}

func wrapRegCache(inner *mcpserver.RegCache, acc *accounts.Accounts) *regCache {
	inner.SetAccounts(acc)
	inner.SetHooks(
		func(ctx context.Context, userID int64, from, to string) ([]portal.Registration, error) {
			return readRegistrations(ctx, acc, userID, from, to)
		},
		func(ctx context.Context, userID int64, year, month int) (portal.Bill, error) {
			return readBill(ctx, acc, userID, year, month)
		},
		func(ctx context.Context, userID int64, date, meal string) ([]portal.ExtraRegistration, error) {
			return readExtras(ctx, acc, userID, date, meal)
		},
	)
	return &regCache{inner: inner, acc: acc}
}

func (c *regCache) get(ctx context.Context, userID int64, from, to string) ([]portal.Registration, error) {
	return c.inner.Registrations(ctx, userID, from, to)
}

func (c *regCache) bill(ctx context.Context, userID int64, year, month int) (portal.Bill, error) {
	return c.inner.Bill(ctx, userID, year, month)
}

func (c *regCache) getExtras(ctx context.Context, userID int64, date, meal string, refresh bool) ([]portal.ExtraRegistration, time.Time, error) {
	return c.inner.Extras(ctx, userID, date, meal, refresh)
}

func (c *regCache) forget(userID int64) { c.inner.Forget(userID) }

func salesHandler(cfg *config.Config, srv *mcpserver.Server, cache *regCache) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		st, err := buildSales(r.Context(), cfg, srv, cache, accounts.UserFrom(r.Context()))
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, r, st)
	}
}

func buildSales(ctx context.Context, cfg *config.Config, srv *mcpserver.Server, cache *regCache, u *accounts.User) (salesState, error) {
	return buildSalesWith(ctx, cfg, srv, cache, u, salesOpts{})
}

func buildSalesWith(ctx context.Context, _ *config.Config, srv *mcpserver.Server, cache *regCache, u *accounts.User, opts salesOpts) (salesState, error) {
	var rc *mcpserver.RegCache
	if cache != nil {
		rc = cache.inner
	}
	st, err := srv.BuildSales(ctx, rc, u, opts)
	if err == nil && st.SellOff != "" {
		st.SellOff = plainSellMsg(st.SellOff)
	}
	return st, err
}

func mealExtrasHandler(_ *config.Config, srv *mcpserver.Server, cache *regCache) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		date := strings.TrimSpace(r.URL.Query().Get("date"))
		meal := strings.TrimSpace(r.URL.Query().Get("meal"))
		refresh := r.URL.Query().Get("refresh") == "1"
		var rc *mcpserver.RegCache
		if cache != nil {
			rc = cache.inner
		}
		resp, err := srv.BuildMealExtras(r.Context(), rc, accounts.UserFrom(r.Context()), date, meal, refresh)
		if err != nil {
			code := http.StatusInternalServerError
			if strings.Contains(err.Error(), "must be") || strings.Contains(err.Error(), "must name") {
				code = http.StatusBadRequest
			}
			jsonError(w, err.Error(), code)
			return
		}
		writeJSON(w, r, resp)
	}
}

func unix(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

func phone(jid string) string {
	user, server, ok := strings.Cut(jid, "@")
	if !ok || server != "s.whatsapp.net" {
		return ""
	}
	user, _, _ = strings.Cut(user, ":")
	if user == "" || strings.Trim(user, "0123456789") != "" {
		return ""
	}
	return "+" + user
}

func quantile(xs []int, q float64) float64 { return marketask.Quantile(xs, q) }
