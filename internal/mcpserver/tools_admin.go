package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"messwa/internal/accounts"
	"messwa/internal/config"
	marketask "messwa/internal/market"
	"messwa/internal/meals"
	"messwa/internal/store"
)

// ---- admin_get_settings & admin_update_settings ----

type AdminGetSettingsIn struct{}

type AdminSettingsOut struct {
	Version            int64                      `json:"version"`
	Values             map[string]any             `json:"values"`
	Defaults           map[string]any             `json:"defaults"`
	Saved              []string                   `json:"saved"`
	RestartRequired    []string                   `json:"restart_required"`
	MealsTimes         map[string]config.MealTime `json:"meals_times"`
	MealsTimesDefaults map[string]config.MealTime `json:"meals_times_defaults"`
	MealsTimesSaved    bool                       `json:"meals_times_saved"`
	Meals              []string                   `json:"meals"`
	Messes             []string                   `json:"messes"`
}

func (s *Server) buildAdminSettingsState(ctx context.Context) (AdminSettingsOut, error) {
	root := s.RootServer()
	rootCfg := root.Config()
	saved, ver, err := root.SettingsWithVersion(ctx)
	if err != nil {
		return AdminSettingsOut{}, err
	}
	live := rootCfg.Live()
	out := AdminSettingsOut{
		Version:            ver,
		Values:             filterMapByKey(config.IsSharedSetting, live.Values()),
		Defaults:           filterMapByKey(config.IsSharedSetting, rootCfg.File().Values()),
		Saved:              []string{},
		RestartRequired:    []string{},
		MealsTimes:         mealTimesMap(meals.Times(rootCfg)),
		MealsTimesDefaults: mealTimesMap(rootCfg.Meals),
		MealsTimesSaved:    meals.Shared() != nil,
		Meals:              []string{},
		Messes:             []string{},
	}
	for _, k := range config.SettingKeys() {
		if !config.IsSharedSetting(k) {
			continue
		}
		if _, ok := saved[k]; ok {
			out.Saved = append(out.Saved, k)
		}
		if config.NeedsRestart(k) && !config.SameValue(k, rootCfg, live) {
			out.RestartRequired = append(out.RestartRequired, k)
		}
	}
	for _, m := range rootCfg.Meals {
		out.Meals = append(out.Meals, m.Name)
	}
	for _, m := range rootCfg.Messes {
		out.Messes = append(out.Messes, m.Name)
	}
	return out, nil
}

func (s *Server) adminGetSettings(ctx context.Context, req *mcp.CallToolRequest, _ AdminGetSettingsIn) (*mcp.CallToolResult, AdminSettingsOut, error) {
	if _, _, _, err := s.adminGate(ctx, req); err != nil {
		return nil, AdminSettingsOut{}, err
	}
	out, err := s.buildAdminSettingsState(ctx)
	if err != nil {
		return nil, AdminSettingsOut{}, mapError(err)
	}
	return nil, out, nil
}

type AdminUpdateSettingsIn struct {
	Set             map[string]any             `json:"set,omitempty" jsonschema:"map of shared app setting keys to new values (PATCH semantics)"`
	Reset           []string                   `json:"reset,omitempty" jsonschema:"shared setting keys to reset to config.toml defaults"`
	MealsTimes      map[string]config.MealTime `json:"meals_times,omitempty" jsonschema:"optional live override of meal serving windows (applies without restart)"`
	ResetMealsTimes bool                       `json:"reset_meals_times,omitempty" jsonschema:"reset meal windows back to config.toml defaults"`
	IfVersion       *int64                     `json:"if_version,omitempty" jsonschema:"optional optimistic-concurrency version from admin_get_settings (0 on fresh DB)"`
}

func (s *Server) adminUpdateSettings(ctx context.Context, req *mcp.CallToolRequest, in AdminUpdateSettingsIn) (*mcp.CallToolResult, AdminSettingsOut, error) {
	start := time.Now()
	u, _, tokID, err := s.adminGate(ctx, req)
	if err != nil {
		return nil, AdminSettingsOut{}, err
	}
	root := s.RootServer()
	rootCfg := root.Config()

	rawSet := make(config.Settings, len(in.Set))
	for k, v := range in.Set {
		if !config.IsSharedSetting(k) {
			err = mcpErr(ErrCodeInvalidInput, fmt.Sprintf("%q is a per-user setting; use update_settings", k), false, "", nil)
			s.auditLog(u.ID, tokID, "admin_update_settings", start, err)
			return nil, AdminSettingsOut{}, err
		}
		b, merr := json.Marshal(v)
		if merr != nil {
			err = mcpErr(ErrCodeInvalidInput, fmt.Sprintf("%s: %v", k, merr), false, "", nil)
			s.auditLog(u.ID, tokID, "admin_update_settings", start, err)
			return nil, AdminSettingsOut{}, err
		}
		rawSet[k] = b
	}
	for _, k := range in.Reset {
		if !config.IsSharedSetting(k) {
			err = mcpErr(ErrCodeInvalidInput, fmt.Sprintf("%q is a per-user setting; use update_settings", k), false, "", nil)
			s.auditLog(u.ID, tokID, "admin_update_settings", start, err)
			return nil, AdminSettingsOut{}, err
		}
	}
	if len(in.MealsTimes) > 0 && in.ResetMealsTimes {
		err = mcpErr(ErrCodeInvalidInput, "set meals_times or reset_meals_times, not both", false, "", nil)
		s.auditLog(u.ID, tokID, "admin_update_settings", start, err)
		return nil, AdminSettingsOut{}, err
	}
	if len(in.MealsTimes) > 0 {
		if merr := meals.Check(rootCfg, in.MealsTimes); merr != nil {
			err = mcpErr(ErrCodeInvalidInput, "meals_times: "+merr.Error(), false, "", nil)
			s.auditLog(u.ID, tokID, "admin_update_settings", start, err)
			return nil, AdminSettingsOut{}, err
		}
	}

	if len(rawSet) > 0 || len(in.Reset) > 0 {
		ver, perr := root.PatchSettings(ctx, rawSet, in.Reset, config.IsSharedSetting, u.ID, in.IfVersion)
		if perr != nil {
			if errors.Is(perr, store.ErrConflictRevision) {
				err = mcpErr(ErrCodeConflictRevision, perr.Error(), true, "Call admin_get_settings and retry with the latest version.", map[string]any{"current_version": ver})
			} else {
				err = mapError(perr)
			}
			s.auditLog(u.ID, tokID, "admin_update_settings", start, err)
			return nil, AdminSettingsOut{}, err
		}
	} else if in.IfVersion != nil {
		_, curVer, verr := root.SettingsWithVersion(ctx)
		if verr != nil {
			err = mapError(verr)
			s.auditLog(u.ID, tokID, "admin_update_settings", start, err)
			return nil, AdminSettingsOut{}, err
		}
		if curVer != *in.IfVersion {
			err = mcpErr(ErrCodeConflictRevision, fmt.Sprintf("settings changed (version is %d, expected %d)", curVer, *in.IfVersion), true, "Call admin_get_settings and retry with the latest version.", map[string]any{"current_version": curVer})
			s.auditLog(u.ID, tokID, "admin_update_settings", start, err)
			return nil, AdminSettingsOut{}, err
		}
	}
	if len(in.MealsTimes) > 0 {
		if serr := meals.Save(in.MealsTimes); serr != nil {
			err = mcpErr(ErrCodeInternal, "meals_times: "+serr.Error(), false, "", nil)
			s.auditLog(u.ID, tokID, "admin_update_settings", start, err)
			return nil, AdminSettingsOut{}, err
		}
	} else if in.ResetMealsTimes {
		if serr := meals.Save(nil); serr != nil {
			err = mcpErr(ErrCodeInternal, "meals_times: "+serr.Error(), false, "", nil)
			s.auditLog(u.ID, tokID, "admin_update_settings", start, err)
			return nil, AdminSettingsOut{}, err
		}
	}

	out, serr := s.buildAdminSettingsState(ctx)
	if serr != nil {
		serr = mapError(serr)
		s.auditLog(u.ID, tokID, "admin_update_settings", start, serr)
		return nil, AdminSettingsOut{}, serr
	}
	s.auditLog(u.ID, tokID, "admin_update_settings", start, nil)
	return nil, out, nil
}

// ---- admin_insights & admin_set_gala_dinner ----

type AdminInsightsIn struct {
	Season      string `json:"season,omitempty" jsonschema:"season key, 'all', or omit for current season"`
	Weeks       int    `json:"weeks,omitempty" jsonschema:"optional limit to the last N weeks of the selected season"`
	Mess        string `json:"mess,omitempty" jsonschema:"optional mess filter"`
	Meal        string `json:"meal,omitempty" jsonschema:"optional meal filter"`
	Diet        string `json:"diet,omitempty" jsonschema:"optional diet filter (veg, nonveg, egg)"`
	IncludeGala *bool  `json:"include_gala,omitempty" jsonschema:"include separate gala dinner summary (default true)"`
}

type InsightsAggregate struct {
	Offers            int      `json:"offers"`
	Sold              int      `json:"sold"`
	Closed            int      `json:"closed"`
	BuyPosts          int      `json:"buy_posts"`
	SellThroughPct    float64  `json:"sell_through_pct"`
	Q1Ask             *float64 `json:"q1_ask,omitempty"`
	MedianAsk         *float64 `json:"median_ask,omitempty"`
	Q3Ask             *float64 `json:"q3_ask,omitempty"`
	MedianTimeToSellS *int64   `json:"median_time_to_sell_sec,omitempty"`
}

type InsightsBreakdownRow struct {
	Mess           string   `json:"mess"`
	Meal           string   `json:"meal"`
	Diet           string   `json:"diet,omitempty"`
	Offers         int      `json:"offers"`
	Sold           int      `json:"sold"`
	SellThroughPct float64  `json:"sell_through_pct"`
	MedianAsk      *float64 `json:"median_ask,omitempty"`
}

type InsightsSeasonStat struct {
	Key    string   `json:"key"`
	Label  string   `json:"label"`
	From   string   `json:"from"`
	To     string   `json:"to"`
	Days   int      `json:"days"`
	Offers int      `json:"offers"`
	Sold   int      `json:"sold"`
	Wanted int      `json:"wanted"`
	AvgAsk *float64 `json:"avg_ask,omitempty"`
}

type AdminInsightsOut struct {
	Today       string                 `json:"today"`
	Season      string                 `json:"season"`
	Current     string                 `json:"current_season"`
	From        string                 `json:"from"`
	To          string                 `json:"to"`
	First       string                 `json:"first,omitempty"`
	GalaDinners []string               `json:"gala_dinners"`
	Summary     InsightsAggregate      `json:"summary"`
	GalaSummary *InsightsAggregate     `json:"gala_summary,omitempty"`
	Breakdown   []InsightsBreakdownRow `json:"breakdown"`
	Seasons     []InsightsSeasonStat   `json:"seasons"`
}

func summarizeFacts(facts []store.Fact, messF, mealF, dietF string) (InsightsAggregate, []InsightsBreakdownRow) {
	var agg InsightsAggregate
	var asks []int
	var tts []int64
	type bkKey struct{ mess, meal, diet string }
	type bkAcc struct {
		offers, sold int
		asks         []int
	}
	bk := map[bkKey]*bkAcc{}
	for _, f := range facts {
		if f.Deleted {
			continue
		}
		if messF != "" && f.Mess != messF {
			continue
		}
		if mealF != "" && f.Meal != mealF {
			continue
		}
		if dietF != "" && f.Diet != dietF {
			continue
		}
		if f.Kind == "buy" {
			agg.BuyPosts++
			continue
		}
		agg.Offers++
		k := bkKey{f.Mess, f.Meal, f.Diet}
		a := bk[k]
		if a == nil {
			a = &bkAcc{}
			bk[k] = a
		}
		a.offers++
		if !f.SoldAt.IsZero() {
			agg.Sold++
			a.sold++
			if d := f.SoldAt.Unix() - f.FirstSeen.Unix(); d >= 0 {
				tts = append(tts, d)
			}
		}
		if f.Closed {
			agg.Closed++
		}
		if f.Price > 0 {
			asks = append(asks, f.Price)
			a.asks = append(a.asks, f.Price)
		}
	}
	if agg.Offers > 0 {
		agg.SellThroughPct = math.Round(float64(agg.Sold)*1000/float64(agg.Offers)) / 10
	}
	if len(asks) > 0 {
		q1 := marketask.Quantile(asks, .25)
		med := marketask.Quantile(asks, .5)
		q3 := marketask.Quantile(asks, .75)
		agg.Q1Ask, agg.MedianAsk, agg.Q3Ask = &q1, &med, &q3
	}
	if len(tts) > 0 {
		slices.Sort(tts)
		m := tts[len(tts)/2]
		agg.MedianTimeToSellS = &m
	}
	rows := make([]InsightsBreakdownRow, 0, len(bk))
	for k, a := range bk {
		r := InsightsBreakdownRow{
			Mess: k.mess, Meal: k.meal, Diet: k.diet,
			Offers: a.offers, Sold: a.sold,
		}
		if a.offers > 0 {
			r.SellThroughPct = math.Round(float64(a.sold)*1000/float64(a.offers)) / 10
		}
		if len(a.asks) > 0 {
			med := marketask.Quantile(a.asks, .5)
			r.MedianAsk = &med
		}
		rows = append(rows, r)
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Offers != rows[j].Offers {
			return rows[i].Offers > rows[j].Offers
		}
		if rows[i].Mess != rows[j].Mess {
			return rows[i].Mess < rows[j].Mess
		}
		return rows[i].Meal < rows[j].Meal
	})
	return agg, rows
}

func (s *Server) adminInsights(ctx context.Context, req *mcp.CallToolRequest, in AdminInsightsIn) (*mcp.CallToolResult, AdminInsightsOut, error) {
	if _, _, _, err := s.adminGate(ctx, req); err != nil {
		return nil, AdminInsightsOut{}, err
	}
	root := s.RootServer()
	cfg := root.Config()
	now := root.Now()
	today := now.In(cfg.Location()).Format(time.DateOnly)
	first, err := root.FirstFactDate(ctx)
	if err != nil {
		return nil, AdminInsightsOut{}, mapError(err)
	}
	live := cfg.Live()
	cur, err := live.SeasonOf(today)
	if err != nil {
		return nil, AdminInsightsOut{}, mapError(err)
	}
	spans := []config.SeasonSpan{cur}
	if first != "" && first <= today {
		if spans, err = live.SeasonSpans(first, today); err != nil {
			return nil, AdminInsightsOut{}, mapError(err)
		}
	}
	chosen := cur
	seasonKey := strings.TrimSpace(in.Season)
	from, to := chosen.From, min(chosen.To, today)
	if seasonKey == "all" {
		if first != "" {
			from = first
		}
		to = today
	} else {
		for _, sp := range spans {
			if sp.Key == seasonKey {
				chosen = sp
				from, to = sp.From, min(sp.To, today)
				break
			}
		}
		seasonKey = chosen.Key
	}
	if in.Weeks > 0 {
		if t, perr := time.Parse(time.DateOnly, to); perr == nil {
			wFrom := t.AddDate(0, 0, -(in.Weeks*7 - 1)).Format(time.DateOnly)
			if wFrom > from {
				from = wFrom
			}
		}
	}

	gala, err := root.GalaDinners(ctx)
	if err != nil {
		return nil, AdminInsightsOut{}, mapError(err)
	}
	facts, err := root.Facts(ctx, from, to)
	if err != nil {
		return nil, AdminInsightsOut{}, mapError(err)
	}
	galaFacts, err := root.GalaFacts(ctx)
	if err != nil {
		return nil, AdminInsightsOut{}, mapError(err)
	}
	totals, err := root.FactTotals(ctx, today)
	if err != nil {
		return nil, AdminInsightsOut{}, mapError(err)
	}

	messF := strings.ToLower(strings.TrimSpace(in.Mess))
	mealF := strings.ToLower(strings.TrimSpace(in.Meal))
	dietF := strings.ToLower(strings.TrimSpace(in.Diet))

	summary, breakdown := summarizeFacts(facts, messF, mealF, dietF)
	var galaSummaryPtr *InsightsAggregate
	if in.IncludeGala == nil || *in.IncludeGala {
		gs, _ := summarizeFacts(galaFacts, messF, mealF, dietF)
		galaSummaryPtr = &gs
	}

	seasonStats := make([]InsightsSeasonStat, len(spans))
	daySets := make([]map[string]bool, len(spans))
	askSums := make([]int64, len(spans))
	askCounts := make([]int, len(spans))
	for i, sp := range spans {
		seasonStats[i] = InsightsSeasonStat{Key: sp.Key, Label: sp.Name, From: sp.From, To: sp.To}
		daySets[i] = map[string]bool{}
	}
	for _, ft := range totals {
		for i, sp := range spans {
			if ft.Date >= sp.From && ft.Date <= sp.To {
				daySets[i][ft.Date] = true
				seasonStats[i].Offers += ft.Offers
				seasonStats[i].Sold += ft.Sold
				seasonStats[i].Wanted += ft.Wanted
				askSums[i] += int64(ft.AskSum)
				askCounts[i] += ft.Asks
				break
			}
		}
	}
	for i := range seasonStats {
		seasonStats[i].Days = len(daySets[i])
		if askCounts[i] > 0 {
			avg := math.Round(float64(askSums[i])*10/float64(askCounts[i])) / 10
			seasonStats[i].AvgAsk = &avg
		}
	}

	return nil, AdminInsightsOut{
		Today:       today,
		Season:      seasonKey,
		Current:     cur.Key,
		From:        from,
		To:          to,
		First:       first,
		GalaDinners: gala,
		Summary:     summary,
		GalaSummary: galaSummaryPtr,
		Breakdown:   breakdown,
		Seasons:     seasonStats,
	}, nil
}

type AdminSetGalaIn struct {
	Date string `json:"date" jsonschema:"meal date, YYYY-MM-DD"`
	Gala bool   `json:"gala" jsonschema:"true to mark as gala dinner, false to unmark"`
}

type AdminSetGalaOut struct {
	Date        string   `json:"date"`
	Gala        bool     `json:"gala"`
	GalaDinners []string `json:"gala_dinners"`
}

func (s *Server) adminSetGalaDinner(ctx context.Context, req *mcp.CallToolRequest, in AdminSetGalaIn) (*mcp.CallToolResult, AdminSetGalaOut, error) {
	start := time.Now()
	u, _, tokID, err := s.adminGate(ctx, req)
	if err != nil {
		return nil, AdminSetGalaOut{}, err
	}
	date := strings.TrimSpace(in.Date)
	if _, perr := time.Parse(time.DateOnly, date); perr != nil {
		err = mcpErr(ErrCodeInvalidInput, "date must be YYYY-MM-DD", false, "", nil)
		s.auditLog(u.ID, tokID, "admin_set_gala_dinner", start, err)
		return nil, AdminSetGalaOut{}, err
	}
	root := s.RootServer()
	if err := root.SetGalaDinner(ctx, date, in.Gala); err != nil {
		err = mapError(err)
		s.auditLog(u.ID, tokID, "admin_set_gala_dinner", start, err)
		return nil, AdminSetGalaOut{}, err
	}
	list, err := root.GalaDinners(ctx)
	if err != nil {
		err = mapError(err)
		s.auditLog(u.ID, tokID, "admin_set_gala_dinner", start, err)
		return nil, AdminSetGalaOut{}, err
	}
	s.auditLog(u.ID, tokID, "admin_set_gala_dinner", start, nil)
	return nil, AdminSetGalaOut{Date: date, Gala: in.Gala, GalaDinners: list}, nil
}

// ---- admin_usage (summary | live | signups) & admin_decide_signup ----

type AdminSignupRow struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	MessKeySet bool   `json:"mess_key_set"`
	SignedUp   string `json:"signed_up"`
	Since      string `json:"since,omitempty"`
}

type AdminUsageUserRow struct {
	Name        string  `json:"name"`
	Role        string  `json:"role"`
	Status      string  `json:"status"`
	Disabled    bool    `json:"disabled,omitempty"`
	MessKey     bool    `json:"mess_key"`
	Linked      bool    `json:"linked"`
	Connected   bool    `json:"connected"`
	EverTask    bool    `json:"ever_task"`
	EverSold    bool    `json:"ever_sold"`
	LastActive  string  `json:"last_active,omitempty"`
	Error       string  `json:"error,omitempty"`
	PortalError string  `json:"portal_error,omitempty"`
	Fee         float64 `json:"fee,omitempty"`
	Sold        int     `json:"sold"`
	Wasted      int     `json:"wasted"`
	Earned      float64 `json:"earned"`
	Missed      float64 `json:"missed,omitempty"`
	RecentTasks int     `json:"recent_tasks"`
}

type AdminUsageSummary struct {
	Now           string              `json:"now"`
	From          string              `json:"from"`
	Today         string              `json:"today"`
	WaitingCount  int                 `json:"waiting_signups"`
	TotalListings int                 `json:"total_listings"`
	Users         []AdminUsageUserRow `json:"users"`
}

type AdminLiveTaskRow struct {
	User      string         `json:"user"`
	Linked    bool           `json:"linked"`
	Connected bool           `json:"connected"`
	Date      string         `json:"date"`
	Meal      string         `json:"meal"`
	Mess      string         `json:"mess,omitempty"`
	Diet      string         `json:"diet,omitempty"`
	Min       float64        `json:"min"`
	Max       float64        `json:"max"`
	Handoff   string         `json:"handoff"`
	Created   string         `json:"created"`
	Ends      string         `json:"ends"`
	Groups    int            `json:"groups"`
	Failed    int            `json:"failed"`
	InLine    int            `json:"in_line"`
	Paying    int            `json:"paying"`
	Queue     *QueueStanding `json:"queue,omitempty"`
}

type AdminUsageLive struct {
	Now   string             `json:"now"`
	Tasks []AdminLiveTaskRow `json:"tasks"`
}

type adminUsageCache struct {
	mu       sync.Mutex
	gen      uint64
	at       time.Time
	val      *AdminUsageSummary
	inflight *inflightCall[*AdminUsageSummary]
}

type adminLiveCache struct {
	mu       sync.Mutex
	at       time.Time
	val      *AdminUsageLive
	inflight *inflightCall[*AdminUsageLive]
}

func (s *Server) getUsageCache() *adminUsageCache {
	root := s.RootServer()
	root.sharedMu.Lock()
	defer root.sharedMu.Unlock()
	if root.usageCache == nil {
		root.usageCache = &adminUsageCache{}
	}
	return root.usageCache
}

func (s *Server) getLiveCache() *adminLiveCache {
	root := s.RootServer()
	root.sharedMu.Lock()
	defer root.sharedMu.Unlock()
	if root.liveCache == nil {
		root.liveCache = &adminLiveCache{}
	}
	return root.liveCache
}

type AdminUsageIn struct {
	View string `json:"view,omitempty" jsonschema:"summary (default), live, or signups"`
}

type AdminUsageOut struct {
	View    string             `json:"view"`
	Summary *AdminUsageSummary `json:"summary,omitempty"`
	Live    *AdminUsageLive    `json:"live,omitempty"`
	Signups []AdminSignupRow   `json:"signups,omitempty"`
}

func (s *Server) adminUsage(ctx context.Context, req *mcp.CallToolRequest, in AdminUsageIn) (*mcp.CallToolResult, AdminUsageOut, error) {
	if _, _, _, err := s.adminGate(ctx, req); err != nil {
		return nil, AdminUsageOut{}, err
	}
	if s.acc == nil {
		return nil, AdminUsageOut{}, mcpErr(ErrCodeInvalidInput, "accounts are not configured", false, "", nil)
	}
	view := strings.ToLower(strings.TrimSpace(in.View))
	if view == "" {
		view = "summary"
	}
	root := s.RootServer()
	lookup := root.AccountServer
	if lookup == nil {
		lookup = s.AccountServer
	}

	switch view {
	case "signups":
		us, err := s.acc.Waiting(ctx)
		if err != nil {
			return nil, AdminUsageOut{}, mapError(err)
		}
		rows := make([]AdminSignupRow, 0, len(us))
		for _, u := range us {
			rows = append(rows, AdminSignupRow{
				Name:       u.Name,
				Status:     string(u.Status),
				MessKeySet: u.HasMessKey,
				SignedUp:   s.fmt(u.CreatedAt),
				Since:      s.fmt(u.StatusAt),
			})
		}
		return nil, AdminUsageOut{View: "signups", Signups: rows}, nil

	case "live":
		lc := s.getLiveCache()
		lc.mu.Lock()
		if lc.val != nil && time.Since(lc.at) < time.Second {
			val := lc.val
			lc.mu.Unlock()
			return nil, AdminUsageOut{View: "live", Live: val}, nil
		}
		if call := lc.inflight; call != nil {
			lc.mu.Unlock()
			select {
			case <-call.done:
				if call.err != nil {
					return nil, AdminUsageOut{}, mapError(call.err)
				}
				return nil, AdminUsageOut{View: "live", Live: call.val}, nil
			case <-ctx.Done():
				return nil, AdminUsageOut{}, mapError(ctx.Err())
			}
		}
		call := &inflightCall[*AdminUsageLive]{done: make(chan struct{})}
		lc.inflight = call
		lc.mu.Unlock()

		fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), regFetchTimeout)
		defer cancel()
		out, err := s.buildAdminUsageLive(fetchCtx, root, lookup)
		nowDone := time.Now()
		call.val, call.at, call.err = out, nowDone, err
		close(call.done)

		lc.mu.Lock()
		lc.inflight = nil
		if err == nil {
			lc.val, lc.at = out, nowDone
		}
		lc.mu.Unlock()
		if err != nil {
			return nil, AdminUsageOut{}, mapError(err)
		}
		return nil, AdminUsageOut{View: "live", Live: out}, nil

	case "summary":
		uc := s.getUsageCache()
		uc.mu.Lock()
		startGen := uc.gen
		if uc.val != nil && time.Since(uc.at) < 2*time.Minute {
			val := uc.val
			uc.mu.Unlock()
			return nil, AdminUsageOut{View: "summary", Summary: val}, nil
		}
		if call := uc.inflight; call != nil {
			uc.mu.Unlock()
			select {
			case <-call.done:
				if call.err != nil {
					return nil, AdminUsageOut{}, mapError(call.err)
				}
				return nil, AdminUsageOut{View: "summary", Summary: call.val}, nil
			case <-ctx.Done():
				return nil, AdminUsageOut{}, mapError(ctx.Err())
			}
		}
		call := &inflightCall[*AdminUsageSummary]{done: make(chan struct{})}
		uc.inflight = call
		uc.mu.Unlock()

		fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), regFetchTimeout)
		defer cancel()
		summary, err := s.buildAdminUsageSummary(fetchCtx, root, lookup)
		nowDone := time.Now()
		call.val, call.at, call.err = summary, nowDone, err
		close(call.done)

		uc.mu.Lock()
		uc.inflight = nil
		if err == nil && uc.gen == startGen {
			uc.val, uc.at = summary, nowDone
		}
		uc.mu.Unlock()
		if err != nil {
			return nil, AdminUsageOut{}, mapError(err)
		}
		return nil, AdminUsageOut{View: "summary", Summary: summary}, nil

	default:
		return nil, AdminUsageOut{}, mcpErr(ErrCodeInvalidInput, "view must be 'summary', 'live', or 'signups'", false, "", nil)
	}
}

func (s *Server) buildAdminUsageLive(ctx context.Context, root *Server, lookup func(context.Context, int64) (*Server, error)) (*AdminUsageLive, error) {
	now := root.Now()
	users, err := s.acc.List(ctx)
	if err != nil {
		return nil, err
	}
	out := &AdminUsageLive{Now: root.fmt(now), Tasks: []AdminLiveTaskRow{}}
	for i := range users {
		us := &users[i]
		if us.Disabled || us.Status != accounts.Active {
			continue
		}
		asrv := root
		if lookup != nil {
			var lerr error
			asrv, lerr = lookup(ctx, us.ID)
			if lerr != nil {
				continue
			}
		}
		tasks, terr := asrv.SellTasksSince(ctx, now)
		if terr != nil {
			continue
		}
		var linked, connected bool
		if asrv.Device != nil {
			linked = asrv.Device.Linked()
			if st, ok := asrv.Device.Status().(map[string]any); ok {
				connected, _ = st["connected"].(bool)
			}
		}
		for _, t := range tasks {
			if t.State != store.TaskActive {
				continue
			}
			lt := AdminLiveTaskRow{
				User: us.Name, Linked: linked, Connected: connected,
				Date: t.Date, Meal: t.Meal, Mess: t.Mess, Diet: t.Diet,
				Min: float64(t.MinPaise) / 100, Max: float64(t.MaxPaise) / 100,
				Handoff: t.Handoff, Created: root.fmt(t.CreatedAt), Ends: root.fmt(t.EndsAt),
			}
			if offers, oerr := asrv.SellTaskOffers(ctx, t.ID); oerr == nil {
				posted, failed := map[string]bool{}, map[string]bool{}
				for _, o := range offers {
					if o.State == store.OfferPosted {
						posted[o.Group] = true
					} else if o.State == store.OfferFailed {
						failed[o.Group] = true
					}
				}
				lt.Groups = len(posted)
				for g := range failed {
					if !posted[g] {
						lt.Failed++
					}
				}
			}
			if buyers, berr := asrv.SellTaskBuyers(ctx, t.ID); berr == nil {
				for _, b := range buyers {
					switch b.State {
					case store.BuyerQueued, store.BuyerNegotiating, store.BuyerAgreed:
						lt.InLine++
					case store.BuyerOffered:
						lt.Paying++
					}
				}
			}
			if q, ok := asrv.QueueStanding(t.ID); ok {
				lt.Queue = &q
			}
			out.Tasks = append(out.Tasks, lt)
		}
	}
	return out, nil
}

func (s *Server) buildAdminUsageSummary(ctx context.Context, root *Server, lookup func(context.Context, int64) (*Server, error)) (*AdminUsageSummary, error) {
	now := root.Now()
	loc := root.Config().Location()
	local := now.In(loc)
	today := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
	recent := today.AddDate(0, 0, 1-SalesDays)
	monthStart := time.Date(local.Year(), local.Month(), 1, 0, 0, 0, 0, loc)
	from := recent
	if monthStart.Before(from) {
		from = monthStart
	}
	ymd := func(t time.Time) string { return t.Format(time.DateOnly) }
	facts, err := root.Facts(ctx, ymd(from), ymd(today))
	if err != nil {
		return nil, err
	}
	totalListings := 0
	for _, f := range facts {
		if f.Kind != "buy" && !f.Deleted {
			totalListings++
		}
	}
	users, err := s.acc.List(ctx)
	if err != nil {
		return nil, err
	}
	waiting := 0
	for _, u := range users {
		if u.Status == accounts.Requested {
			waiting++
		}
	}
	rows := make([]AdminUsageUserRow, len(users))
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	fromDay := ymd(from)
	rc := root.RegCache()
	for i := range users {
		wg.Add(1)
		sem <- struct{}{}
		go func(idx int) {
			defer func() { <-sem; wg.Done() }()
			us := &users[idx]
			row := AdminUsageUserRow{
				Name: us.Name, Role: string(us.Role), Status: string(us.Status),
				Disabled: us.Disabled, MessKey: us.HasMessKey,
			}
			if us.Disabled {
				rows[idx] = row
				return
			}
			asrv := root
			if lookup != nil {
				var lerr error
				asrv, lerr = lookup(ctx, us.ID)
				if lerr != nil {
					row.Error = lerr.Error()
					rows[idx] = row
					return
				}
			}
			if asrv.Device != nil {
				row.Linked = asrv.Device.Linked()
				if st, ok := asrv.Device.Status().(map[string]any); ok {
					row.Connected, _ = st["connected"].(bool)
				}
			}
			var lastActive int64
			if tasks, terr := asrv.SellTasksSince(ctx, time.Unix(0, 0)); terr == nil {
				row.EverTask = len(tasks) > 0
				for _, t := range tasks {
					lastActive = max(lastActive, unix(t.CreatedAt))
					if t.Date >= fromDay {
						row.RecentTasks++
					}
				}
			}
			if ds, derr := asrv.Deliveries(ctx); derr == nil {
				for _, d := range ds {
					if d.State == "sent" {
						row.EverSold = true
					}
					lastActive = max(lastActive, unix(d.ArmedAt), unix(d.PaidAt))
				}
			}
			if lastActive > 0 {
				row.LastActive = root.fmt(time.Unix(lastActive, 0))
			}
			if us.IsActive() {
				sales, serr := asrv.BuildSales(ctx, rc, us, SalesOpts{})
				if serr != nil {
					row.Error = serr.Error()
				} else {
					row.PortalError = sales.Portal
					row.Fee = sales.Month.Fee
					row.Earned = sales.Month.Earned
					for _, d := range sales.Days {
						for _, c := range d.Cells {
							switch c.State {
							case "sold", "sending":
								row.Sold++
							case "wasted":
								row.Wasted++
								if c.Ask != nil {
									row.Missed += *c.Ask
								}
							}
						}
					}
				}
			}
			rows[idx] = row
		}(i)
	}
	wg.Wait()
	return &AdminUsageSummary{
		Now:           root.fmt(now),
		From:          fromDay,
		Today:         ymd(today),
		WaitingCount:  waiting,
		TotalListings: totalListings,
		Users:         rows,
	}, nil
}

type AdminDecideSignupIn struct {
	Name     string `json:"name" jsonschema:"username of the waiting signup"`
	Decision string `json:"decision" jsonschema:"approve or decline"`
}

type AdminDecideSignupOut struct {
	Name     string `json:"name"`
	Decision string `json:"decision"`
	Status   string `json:"status"`
}

func (s *Server) adminDecideSignup(ctx context.Context, req *mcp.CallToolRequest, in AdminDecideSignupIn) (*mcp.CallToolResult, AdminDecideSignupOut, error) {
	start := time.Now()
	u, _, tokID, err := s.adminGate(ctx, req)
	if err != nil {
		return nil, AdminDecideSignupOut{}, err
	}
	if s.acc == nil {
		err = mcpErr(ErrCodeInvalidInput, "accounts are not configured", false, "", nil)
		s.auditLog(u.ID, tokID, "admin_decide_signup", start, err)
		return nil, AdminDecideSignupOut{}, err
	}
	target, err := s.acc.ByName(ctx, strings.TrimSpace(in.Name))
	if err != nil {
		err = mcpErr(ErrCodeNotFound, err.Error(), false, "Check admin_usage(view='signups') for pending usernames.", nil)
		s.auditLog(u.ID, tokID, "admin_decide_signup", start, err)
		return nil, AdminDecideSignupOut{}, err
	}
	decision := strings.ToLower(strings.TrimSpace(in.Decision))
	switch decision {
	case "approve":
		err = s.acc.Approve(ctx, target.ID)
	case "decline":
		err = s.acc.Decline(ctx, target.ID)
	default:
		err = mcpErr(ErrCodeInvalidInput, "decision must be 'approve' or 'decline'", false, "", nil)
		s.auditLog(u.ID, tokID, "admin_decide_signup", start, err)
		return nil, AdminDecideSignupOut{}, err
	}
	if err != nil {
		err = mcpErr(ErrCodeConflictRevision, err.Error(), false, "Check admin_usage(view='signups') for current status.", nil)
		s.auditLog(u.ID, tokID, "admin_decide_signup", start, err)
		return nil, AdminDecideSignupOut{}, err
	}
	// Invalidate cached usage summary so waiting_signups reflects the decision.
	uc := s.getUsageCache()
	uc.mu.Lock()
	uc.gen++
	uc.val = nil
	uc.mu.Unlock()

	updated, _ := s.acc.User(ctx, target.ID)
	status := decision
	if updated != nil {
		status = string(updated.Status)
	}
	s.auditLog(u.ID, tokID, "admin_decide_signup", start, nil)
	return nil, AdminDecideSignupOut{Name: target.Name, Decision: decision, Status: status}, nil
}
