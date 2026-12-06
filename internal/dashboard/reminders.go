package dashboard

import (
	"context"
	"errors"
	"time"

	"messwa/internal/accounts"
	"messwa/internal/config"
	"messwa/internal/mcpserver"
	"messwa/internal/notify"
	"messwa/internal/portal"
)

// SellReminders finds the meals to remind you to sell, from the same sales
// ledger the board's sell nudge reads.
type SellReminders struct {
	cfg   *config.Config
	srv   *mcpserver.Server
	cache *regCache
}

// NewSellReminders reads one account's ledger through srv. It keeps its own
// one-minute cache of portal reads.
func NewSellReminders(cfg *config.Config, srv *mcpserver.Server, acc *accounts.Accounts) *SellReminders {
	return &SellReminders{cfg: cfg, srv: srv, cache: wrapRegCache(srv.RegCache(), acc)}
}

// Find lists today's meals that haven't ended and tomorrow's first one, when
// the ledger has it, that are registered and that nobody is selling,
// scheduling or keeping. A meal that is selling can still bring up its
// unsold extras. When due is non-nil, portal extras are fetched only for
// those "date|meal" keys. It returns nil, nil when the user has no portal
// key or can't start a sale, and returns an error on transient portal errors.
func (r *SellReminders) Find(ctx context.Context, u *accounts.User, due map[string]bool) ([]notify.Reminder, error) {
	if u == nil || !(r.srv.Scoped() || u.IsAdmin()) {
		return nil, nil
	}
	if _, err := r.srv.SellControl(); err != nil {
		return nil, nil
	}
	st, err := buildSalesWith(ctx, r.cfg, r.srv, r.cache, u, salesOpts{
		SkipBill:     true,
		OnlyDates:    true,
		ExtrasFilter: due,
	})
	if err != nil {
		return nil, err
	}
	if !st.Owner || st.SellOff != "" {
		return nil, nil
	}
	if st.PortalErr != nil {
		if errors.Is(st.PortalErr, portal.ErrNoKey) {
			return nil, nil
		}
		return nil, st.PortalErr
	}
	var cells []aheadCell
	if n := len(st.Days); n > 0 && st.Days[n-1].Date == st.Today {
		for _, c := range st.Days[n-1].Cells {
			cells = append(cells, aheadCell{Date: st.Today, Cell: c})
		}
	}
	if st.Ahead != nil {
		cells = append(cells, *st.Ahead)
	}
	loc := r.cfg.Location()
	now := time.Unix(st.Now, 0).In(loc)
	var out []notify.Reminder
	for _, ac := range cells {
		c := ac.Cell
		end := time.Unix(c.End, 0).In(loc)
		if !now.Before(end) || c.Kept {
			continue
		}
		base := notify.Reminder{Date: ac.Date, Meal: c.Meal, Mess: c.Mess, Start: time.Unix(c.Start, 0).In(loc), End: end}
		var extras []cellExtra
		for _, e := range c.Extras {
			if e.Available > 0 {
				extras = append(extras, e)
			}
		}
		if c.State == "open" {
			m := base
			if c.Ask != nil {
				m.Ask = *c.Ask
			}
			for _, e := range extras {
				m.Extras = append(m.Extras, e.Name)
			}
			out = append(out, m)
			continue
		}
		// The meal itself is selling, sold, eaten or not registered; its
		// extras can still go on their own.
		if c.State == "wasted" || c.State == "unknown" {
			continue
		}
		for _, e := range extras {
			x := base
			x.Extra = e.Name
			x.Ask = e.Rate
			out = append(out, x)
		}
	}
	return out, nil
}
