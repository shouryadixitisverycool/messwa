package dashboard

import (
	"bytes"
	"encoding/json"
	"net/http"

	"messwa/internal/accounts"
	"messwa/internal/config"
	"messwa/internal/mcpserver"
	"messwa/internal/meals"
	"messwa/internal/wording"
)

type settingsGroup struct {
	JID  string `json:"jid"`
	Name string `json:"name"`
}

// settingsState is what the settings page shows. Values are the settings
// in use now and Defaults the ones config.toml gives; Saved lists the keys
// the page overrides. Restart lists keys saved with a value run won't use
// until it restarts.
type settingsState struct {
	Values               map[string]any  `json:"values"`
	Defaults             map[string]any  `json:"defaults"`
	Saved                []string        `json:"saved"`
	Restart              []string        `json:"restart"`
	Groups               []settingsGroup `json:"groups"`
	Meals                []string        `json:"meals"`
	Messes               []string        `json:"messes"`
	Wording              wordingInfo     `json:"wording"`
	ReadsScreenshots     bool            `json:"reads_screenshots"`
	AcceptsPaymentImages bool            `json:"accepts_payment_images"`
}

// mealTimesKey is the meal windows on the settings page. Unlike the keys
// in config.SettingKeys it isn't stored with one account's settings: the
// meals package keeps one copy for every account.
const mealTimesKey = "meals.times"

func mealTimes(ms []config.Meal) map[string]config.MealTime {
	out := map[string]config.MealTime{}
	for _, m := range ms {
		out[m.Name] = config.MealTime{Starts: m.Starts, Ends: m.Ends}
	}
	return out
}

// wordingInfo describes the bot's messages for the Messages tab: what each
// one is for, the variables, and the limits the server checks.
type wordingInfo struct {
	Slots       []wording.Slot `json:"slots"`
	Vars        []wording.Var  `json:"vars"`
	MaxVariants int            `json:"max_variants"`
	MaxParts    int            `json:"max_parts"`
	MaxLen      int            `json:"max_len"`
}

func newWordingInfo() wordingInfo {
	slots := make([]wording.Slot, len(wording.Slots))
	for i, s := range wording.Slots {
		// The page lists every variable a slot can use.
		s.Uses = s.Allowed()
		slots[i] = s
	}
	return wordingInfo{Slots: slots, Vars: wording.Vars, MaxVariants: wording.MaxVariants, MaxParts: wording.MaxParts, MaxLen: wording.MaxLen}
}

func sharedSetting(k string) bool { return config.IsSharedSetting(k) }

// settingsRoutes adds the per-user and admin settings APIs. srv and cfg
// belong to the signed-in user: /api/settings covers only their own
// per-user keys, while /api/admin/settings (admins only) covers the shared
// keys and meal times. Saving one side keeps the other's saved keys.
func settingsRoutes(mux *http.ServeMux, cfg *config.Config, srv *mcpserver.Server, readsScreenshots bool) {
	member := func(h http.HandlerFunc) http.Handler { return requireRole(accounts.Member, h) }
	admin := func(h http.HandlerFunc) http.Handler { return requireRole(accounts.Admin, h) }
	only := func(keep func(string) bool, m map[string]any) map[string]any {
		for k := range m {
			if !keep(k) {
				delete(m, k)
			}
		}
		return m
	}

	userState := func(w http.ResponseWriter, r *http.Request) {
		saved, err := srv.Settings(r.Context())
		if err != nil {
			jsonError(w, err.Error(), http.StatusInternalServerError)
			return
		}
		names, err := srv.GroupNames(r.Context())
		if err != nil {
			jsonError(w, err.Error(), http.StatusInternalServerError)
			return
		}
		live := cfg.Live()
		out := settingsState{
			Values:               only(perUserSetting, live.Values()),
			Defaults:             only(perUserSetting, cfg.File().Values()),
			Saved:                []string{},
			Restart:              []string{},
			Groups:               []settingsGroup{},
			Meals:                []string{},
			Messes:               []string{},
			Wording:              newWordingInfo(),
			ReadsScreenshots:     readsScreenshots,
			AcceptsPaymentImages: live.Sell.AcceptPaymentImages,
		}
		for _, k := range config.SettingKeys() {
			if !perUserSetting(k) {
				continue
			}
			if _, ok := saved[k]; ok {
				out.Saved = append(out.Saved, k)
			}
			// cfg is what run started with; live has every save since.
			if config.NeedsRestart(k) && !config.SameValue(k, cfg, live) {
				out.Restart = append(out.Restart, k)
			}
		}
		for _, g := range cfg.Groups {
			out.Groups = append(out.Groups, settingsGroup{JID: g, Name: names[g]})
		}
		for _, m := range cfg.Meals {
			out.Meals = append(out.Meals, m.Name)
		}
		for _, m := range cfg.Messes {
			out.Messes = append(out.Messes, m.Name)
		}
		writeJSON(w, r, out)
	}

	adminState := func(w http.ResponseWriter, r *http.Request) {
		root := srv.RootServer()
		rootCfg := root.Config()
		saved, err := root.Settings(r.Context())
		if err != nil {
			jsonError(w, err.Error(), http.StatusInternalServerError)
			return
		}
		live := rootCfg.Live()
		out := settingsState{
			Values:   only(sharedSetting, live.Values()),
			Defaults: only(sharedSetting, rootCfg.File().Values()),
			Saved:    []string{},
			Restart:  []string{},
			Groups:   []settingsGroup{},
			Meals:    []string{},
			Messes:   []string{},
		}
		for _, k := range config.SettingKeys() {
			if !sharedSetting(k) {
				continue
			}
			if _, ok := saved[k]; ok {
				out.Saved = append(out.Saved, k)
			}
			// rootCfg is what run started with; live has every save since.
			if config.NeedsRestart(k) && !config.SameValue(k, rootCfg, live) {
				out.Restart = append(out.Restart, k)
			}
		}
		for _, m := range rootCfg.Meals {
			out.Meals = append(out.Meals, m.Name)
		}
		for _, m := range rootCfg.Messes {
			out.Messes = append(out.Messes, m.Name)
		}
		out.Values[mealTimesKey] = mealTimes(meals.Times(rootCfg))
		out.Defaults[mealTimesKey] = mealTimes(rootCfg.Meals)
		if meals.Shared() != nil {
			out.Saved = append(out.Saved, mealTimesKey)
		}
		writeJSON(w, r, out)
	}

	mux.Handle("GET /api/settings", member(userState))

	// PUT replaces saved per-user settings and keeps saved shared keys.
	mux.Handle("PUT /api/settings", member(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Values map[string]json.RawMessage `json:"values"`
		}
		if !readJSON(w, r, &in) {
			return
		}
		if in.Values == nil {
			in.Values = map[string]json.RawMessage{}
		}
		for k := range in.Values {
			if !perUserSetting(k) {
				jsonError(w, "only admins change "+k, http.StatusForbidden)
				return
			}
		}
		if err := srv.SaveSettingsOnly(r.Context(), config.Settings(in.Values), perUserSetting, accounts.UserFrom(r.Context()).ID); err != nil {
			jsonError(w, err.Error(), http.StatusBadRequest)
			return
		}
		userState(w, r)
	}))

	mux.Handle("GET /api/admin/settings", admin(adminState))

	// PUT replaces saved shared settings and meal times, keeping saved per-user keys.
	mux.Handle("PUT /api/admin/settings", admin(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Values map[string]json.RawMessage `json:"values"`
		}
		if !readJSON(w, r, &in) {
			return
		}
		if in.Values == nil {
			in.Values = map[string]json.RawMessage{}
		}
		for k := range in.Values {
			if perUserSetting(k) {
				jsonError(w, k+" is a per-user setting", http.StatusBadRequest)
				return
			}
		}
		root := srv.RootServer()
		rootCfg := root.Config()
		var times map[string]config.MealTime
		if v, ok := in.Values[mealTimesKey]; ok {
			d := json.NewDecoder(bytes.NewReader(v))
			d.DisallowUnknownFields()
			if err := d.Decode(&times); err != nil {
				jsonError(w, "meal times: "+err.Error(), http.StatusBadRequest)
				return
			}
			if err := meals.Check(rootCfg, times); err != nil {
				jsonError(w, err.Error(), http.StatusBadRequest)
				return
			}
			delete(in.Values, mealTimesKey)
		}
		if err := root.SaveSettingsOnly(r.Context(), config.Settings(in.Values), sharedSetting, accounts.UserFrom(r.Context()).ID); err != nil {
			jsonError(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := meals.Save(times); err != nil {
			jsonError(w, "meal times: "+err.Error(), http.StatusInternalServerError)
			return
		}
		adminState(w, r)
	}))
}
