package mcpserver

import (
	"context"
	"fmt"
	"sync"
	"time"

	"messwa/internal/accounts"
	"messwa/internal/portal"
)

const (
	regCacheTTL     = time.Minute
	regFetchTimeout = 30 * time.Second
)

// RegCache keeps each user's recent portal reads in memory for one minute so
// dashboard and MCP read views share portal quota without stalling each other.
// Mutexes are never held across portal HTTP calls. Sell-start verification
// always bypasses this cache and hits the portal live.
type RegCache struct {
	acc *accounts.Accounts

	// Test hooks; nil uses acc.Portal.
	ReadRegistrations func(ctx context.Context, userID int64, from, to string) ([]portal.Registration, error)
	ReadBill          func(ctx context.Context, userID int64, year, month int) (portal.Bill, error)
	ReadExtras        func(ctx context.Context, userID int64, date, meal string) ([]portal.ExtraRegistration, error)

	mu        sync.Mutex
	accGen    uint64
	gen       map[int64]uint64
	users     map[int64]*regEntry
	bills     map[int64]*billEntry
	extras    map[int64]map[string]*extrasEntry
	inflightR map[string]*inflightCall[[]portal.Registration]
	inflightB map[string]*inflightCall[portal.Bill]
	inflightE map[string]*inflightCall[[]portal.ExtraRegistration]
}

type regEntry struct {
	key  string
	at   time.Time
	rows []portal.Registration
	err  error
}

type billEntry struct {
	year, month int
	at          time.Time
	bill        portal.Bill
	err         error
}

type extrasEntry struct {
	at   time.Time
	rows []portal.ExtraRegistration
	err  error
}

type inflightCall[T any] struct {
	done chan struct{}
	val  T
	at   time.Time
	err  error
}

func NewRegCache(acc *accounts.Accounts) *RegCache {
	c := &RegCache{
		acc:       acc,
		gen:       map[int64]uint64{},
		users:     map[int64]*regEntry{},
		bills:     map[int64]*billEntry{},
		extras:    map[int64]map[string]*extrasEntry{},
		inflightR: map[string]*inflightCall[[]portal.Registration]{},
		inflightB: map[string]*inflightCall[portal.Bill]{},
		inflightE: map[string]*inflightCall[[]portal.ExtraRegistration]{},
	}
	if acc != nil {
		acc.OnMessKeyChange(c.Forget)
	}
	return c
}

func (c *RegCache) SetAccounts(acc *accounts.Accounts) {
	c.mu.Lock()
	changed := c.acc != acc
	if changed {
		c.acc = acc
		c.accGen++
		clear(c.users)
		clear(c.bills)
		clear(c.extras)
	}
	c.mu.Unlock()
	if changed && acc != nil {
		acc.OnMessKeyChange(c.Forget)
	}
}

func (c *RegCache) SetHooks(
	reg func(ctx context.Context, userID int64, from, to string) ([]portal.Registration, error),
	bill func(ctx context.Context, userID int64, year, month int) (portal.Bill, error),
	extras func(ctx context.Context, userID int64, date, meal string) ([]portal.ExtraRegistration, error),
) {
	c.mu.Lock()
	c.ReadRegistrations = reg
	c.ReadBill = bill
	c.ReadExtras = extras
	c.mu.Unlock()
}

func (c *RegCache) Forget(userID int64) {
	c.mu.Lock()
	c.gen[userID]++
	delete(c.users, userID)
	delete(c.bills, userID)
	delete(c.extras, userID)
	c.mu.Unlock()
}

// splitRegistrationRanges breaks [from, to] into contiguous YYYY-MM-DD ranges
// each within the portal's two-calendar-month limit (end <= start.AddDate(0, 2, 0)).
func splitRegistrationRanges(from, to string) [][2]string {
	start, err1 := time.Parse(time.DateOnly, from)
	end, err2 := time.Parse(time.DateOnly, to)
	if err1 != nil || err2 != nil || !end.After(start.AddDate(0, 2, 0)) {
		return [][2]string{{from, to}}
	}
	var ranges [][2]string
	for cur := start; !cur.After(end); {
		chunkEnd := cur.AddDate(0, 2, 0)
		if chunkEnd.After(end) {
			chunkEnd = end
		}
		ranges = append(ranges, [2]string{cur.Format(time.DateOnly), chunkEnd.Format(time.DateOnly)})
		cur = chunkEnd.AddDate(0, 0, 1)
	}
	return ranges
}

func (c *RegCache) Registrations(ctx context.Context, userID int64, from, to string) ([]portal.Registration, error) {
	key := from + ".." + to

	c.mu.Lock()
	startAccGen, startUserGen := c.accGen, c.gen[userID]
	flightKey := fmt.Sprintf("%d|%d|%d|%s", userID, startAccGen, startUserGen, key)
	if e := c.users[userID]; e != nil && e.key == key && time.Since(e.at) < regCacheTTL {
		rows, err := e.rows, e.err
		c.mu.Unlock()
		return rows, err
	}
	if call, ok := c.inflightR[flightKey]; ok {
		c.mu.Unlock()
		select {
		case <-call.done:
			return call.val, call.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	call := &inflightCall[[]portal.Registration]{done: make(chan struct{})}
	c.inflightR[flightKey] = call
	readReg, acc := c.ReadRegistrations, c.acc
	c.mu.Unlock()

	// Decouple the shared portal call from the leader's cancellation so
	// waiting followers are not aborted if the leader disconnects.
	fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), regFetchTimeout)
	defer cancel()

	ranges := splitRegistrationRanges(from, to)
	var rows []portal.Registration
	var err error
	if readReg != nil {
		for _, rg := range ranges {
			var part []portal.Registration
			part, err = readReg(fetchCtx, userID, rg[0], rg[1])
			if err != nil {
				rows = nil
				break
			}
			rows = append(rows, part...)
		}
	} else if acc == nil {
		err = portal.ErrNoKey
	} else {
		var p *portal.Client
		p, err = acc.Portal(fetchCtx, userID)
		if err == nil {
			for _, rg := range ranges {
				var part []portal.Registration
				part, err = p.Registrations(fetchCtx, rg[0], rg[1])
				if err != nil {
					rows = nil
					break
				}
				rows = append(rows, part...)
			}
		}
	}
	now := time.Now()
	call.val, call.at, call.err = rows, now, err
	close(call.done)

	c.mu.Lock()
	delete(c.inflightR, flightKey)
	if fetchCtx.Err() == nil && c.accGen == startAccGen && c.gen[userID] == startUserGen {
		c.users[userID] = &regEntry{key: key, at: now, rows: rows, err: err}
	}
	c.mu.Unlock()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return rows, err
}

func (c *RegCache) Bill(ctx context.Context, userID int64, year, month int) (portal.Bill, error) {
	c.mu.Lock()
	startAccGen, startUserGen := c.accGen, c.gen[userID]
	flightKey := fmt.Sprintf("%d|%d|%d|%d-%d", userID, startAccGen, startUserGen, year, month)
	if e := c.bills[userID]; e != nil && e.year == year && e.month == month && time.Since(e.at) < regCacheTTL {
		b, err := e.bill, e.err
		c.mu.Unlock()
		return b, err
	}
	if call, ok := c.inflightB[flightKey]; ok {
		c.mu.Unlock()
		select {
		case <-call.done:
			return call.val, call.err
		case <-ctx.Done():
			return portal.Bill{}, ctx.Err()
		}
	}
	call := &inflightCall[portal.Bill]{done: make(chan struct{})}
	c.inflightB[flightKey] = call
	readBillFn, acc := c.ReadBill, c.acc
	c.mu.Unlock()

	fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), regFetchTimeout)
	defer cancel()

	var b portal.Bill
	var err error
	if readBillFn != nil {
		b, err = readBillFn(fetchCtx, userID, year, month)
	} else if acc == nil {
		err = portal.ErrNoKey
	} else {
		var p *portal.Client
		p, err = acc.Portal(fetchCtx, userID)
		if err == nil {
			b, err = p.Bill(fetchCtx, year, month)
		}
	}
	now := time.Now()
	call.val, call.at, call.err = b, now, err
	close(call.done)

	c.mu.Lock()
	delete(c.inflightB, flightKey)
	if fetchCtx.Err() == nil && c.accGen == startAccGen && c.gen[userID] == startUserGen {
		c.bills[userID] = &billEntry{year: year, month: month, at: now, bill: b, err: err}
	}
	c.mu.Unlock()
	if ctx.Err() != nil {
		return portal.Bill{}, ctx.Err()
	}
	return b, err
}

func (c *RegCache) Extras(ctx context.Context, userID int64, date, meal string, refresh bool) ([]portal.ExtraRegistration, time.Time, error) {
	key := date + "|" + meal

	c.mu.Lock()
	startAccGen, startUserGen := c.accGen, c.gen[userID]
	flightKey := fmt.Sprintf("%d|%d|%d|%s", userID, startAccGen, startUserGen, key)
	startedAt := time.Now()
	if !refresh {
		if m := c.extras[userID]; m != nil {
			if e := m[key]; e != nil && time.Since(e.at) < regCacheTTL {
				rows, at, err := e.rows, e.at, e.err
				c.mu.Unlock()
				return rows, at, err
			}
		}
		if call, ok := c.inflightE[flightKey]; ok {
			c.mu.Unlock()
			select {
			case <-call.done:
				return call.val, call.at, call.err
			case <-ctx.Done():
				return nil, time.Time{}, ctx.Err()
			}
		}
	}
	call := &inflightCall[[]portal.ExtraRegistration]{done: make(chan struct{})}
	if !refresh {
		c.inflightE[flightKey] = call
	}
	readExtrasFn, acc := c.ReadExtras, c.acc
	c.mu.Unlock()

	fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), regFetchTimeout)
	defer cancel()

	var rows []portal.ExtraRegistration
	var err error
	if readExtrasFn != nil {
		rows, err = readExtrasFn(fetchCtx, userID, date, meal)
	} else if acc == nil {
		err = portal.ErrNoKey
	} else {
		var p *portal.Client
		p, err = acc.Portal(fetchCtx, userID)
		if err == nil {
			rows, err = p.ExtraRegistrations(fetchCtx, date, meal)
		}
	}
	now := time.Now()
	call.val, call.at, call.err = rows, now, err
	close(call.done)

	c.mu.Lock()
	if !refresh {
		delete(c.inflightE, flightKey)
	}
	if fetchCtx.Err() == nil && c.accGen == startAccGen && c.gen[userID] == startUserGen {
		if c.extras[userID] == nil {
			c.extras[userID] = map[string]*extrasEntry{}
		}
		// Never overwrite a fresher refresh result with an older in-flight fetch.
		if prev := c.extras[userID][key]; prev == nil || !prev.at.After(startedAt) {
			c.extras[userID][key] = &extrasEntry{at: now, rows: rows, err: err}
		}
	}
	c.mu.Unlock()
	if ctx.Err() != nil {
		return nil, time.Time{}, ctx.Err()
	}
	return rows, now, err
}
