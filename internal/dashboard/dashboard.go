// Package dashboard serves a read-only web view of the merged listings,
// laid out like an auction house: messes down the left, listings in a grid,
// sort and filter buttons along the bottom.
//
// It shows sellers' names and phone numbers from the groups. From DMs it
// shows sellers their own sale buyers and retained sale conversations. People
// sign in with a messwa account; the only write endpoints are for their own
// account (password, mess API key, MCP tokens) and, for admins, settings
// and sell task operator actions.
package dashboard

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/andybalholm/brotli"

	"messwa/internal/accounts"
	"messwa/internal/config"
	"messwa/internal/mcpserver"
	"messwa/internal/meals"
	"messwa/internal/store"
)

//go:embed static
var static embed.FS

type mess struct {
	Name    string `json:"name"`
	VegOnly bool   `json:"veg_only"`
}

type slot struct {
	Meal  string `json:"meal"`
	Date  string `json:"date"`
	Start int64  `json:"start"`
	End   int64  `json:"end"`
}

type state struct {
	Now      int64                `json:"now"`
	TZ       string               `json:"tz"`
	Messes   []mess               `json:"messes"`
	Today    []slot               `json:"today"`
	Current  *slot                `json:"current,omitempty"`
	Next     *slot                `json:"next,omitempty"`
	Listings []mcpserver.FeedItem `json:"listings"`
	Market   market               `json:"market"`
	// Mine is today's meals you armed or sold with deliver-qr, for the coins
	// on the day track.
	Mine []mine `json:"mine"`
	// Sales are your running sell tasks, and ones that just ended, for the
	// "my sale" chest. Admins only, like the rest of the linked account.
	Sales []mcpserver.SaleView `json:"sales,omitempty"`
	// Scheduled are your sales waiting for their meal to start, so the
	// board shows them before anything is posted.
	Scheduled []scheduledSale `json:"scheduled,omitempty"`
	// NoGroups is true when your selling settings pick no group to post
	// offers in, so the board can say so before a sale goes nowhere.
	NoGroups bool `json:"no_groups,omitempty"`
	// NoUPI is true when you saved no UPI ID, so buyers get no QR to pay
	// on.
	NoUPI bool `json:"no_upi,omitempty"`
	// Nudge is true when the board should ask you to sell your next meal
	// ([sell] nudge).
	Nudge bool `json:"nudge,omitempty"`
	// Meals is every meal the board shows, in serving order. Settings can
	// hide snacks.
	Meals []string `json:"meals"`
}

// scheduledSale is a waiting sell schedule as the board's sale cards draw
// it. Prices are rupees, times unix seconds. Mess is known only for a
// friend's meal; for your own the page takes it from the sales ledger.
type scheduledSale struct {
	ID                 int64   `json:"id"`
	Date               string  `json:"date"`
	Meal               string  `json:"meal"`
	BaseMeal           string  `json:"base_meal"`
	Extra              string  `json:"extra,omitempty"`
	ForFriend          bool    `json:"for_friend,omitempty"`
	Friend             string  `json:"friend,omitempty"`
	Mess               string  `json:"mess,omitempty"`
	At                 int64   `json:"at"`
	Ends               int64   `json:"ends"`
	Min                float64 `json:"min"`
	Max                float64 `json:"max"`
	Autopilot          bool    `json:"autopilot,omitempty"`
	IgnoreUnregistered bool    `json:"ignore_unregistered"`
	// Opens is the earliest the offer may go up, when OpensAfter, the
	// meal before, ends: Start now waits for it.
	Opens      int64  `json:"opens,omitempty"`
	OpensAfter string `json:"opens_after,omitempty"`
}

func scheduledSales(ctx context.Context, srv *mcpserver.Server) ([]scheduledSale, error) {
	scs, err := srv.SellSchedules(ctx)
	if err != nil {
		return nil, err
	}
	var out []scheduledSale
	var friends []store.FriendMeal
	read := false
	for _, sc := range scs {
		if sc.State != store.ScheduleWaiting {
			continue
		}
		v := scheduledSale{ID: sc.ID, Date: sc.Date, Meal: sc.Meal, Extra: sc.Extra, At: srv.ScheduledAt(sc).Unix(), Ends: sc.EndsAt.Unix(),
			Min: float64(sc.MinPaise) / 100, Max: float64(sc.MaxPaise) / 100, Autopilot: sc.Autopilot, IgnoreUnregistered: sc.IgnoreUnregistered}
		v.Opens, v.OpensAfter = opensAt(srv, sc.Date, sc.Meal)
		v.BaseMeal, _, _ = strings.Cut(sc.Meal, "#")
		if store.IsFriendSlot(sc.Meal) {
			v.ForFriend = true
			if !read {
				read = true
				if friends, err = srv.FriendMeals(ctx, srv.Now().Add(-24*time.Hour).Format(time.DateOnly)); err != nil {
					return nil, err
				}
			}
			for _, f := range friends {
				if f.Date == sc.Date && f.Slot == sc.Meal {
					v.Friend, v.Mess = f.Friend, f.Mess
				}
			}
		}
		out = append(out, v)
	}
	// Soonest first.
	slices.SortFunc(out, func(a, b scheduledSale) int { return cmp.Compare(a.At, b.At) })
	return out, nil
}

type mine struct {
	Meal   string  `json:"meal"`
	State  string  `json:"state"` // sold, sending, armed, handoff
	Amount float64 `json:"amount"`
}

// marketSpan is how far back the stats panel looks.
const marketSpan = 2 * time.Hour

// market is raw activity for the stats panel. The page buckets and rates it,
// so the stats move with the clock between fetches.
type market struct {
	Since int64        `json:"since"`
	Posts []marketPost `json:"posts"`
	Sales []marketSale `json:"sales"`
}

type marketPost struct {
	T     int64  `json:"t"`
	ID    int64  `json:"id"`
	Mess  string `json:"mess"`
	Diet  string `json:"diet,omitempty"`
	Kind  string `json:"kind"`
	Price *int   `json:"price,omitempty"`
}

type marketSale struct {
	T     int64  `json:"t"`
	First int64  `json:"first"`
	ID    int64  `json:"id"`
	Mess  string `json:"mess"`
	Diet  string `json:"diet,omitempty"`
	Price *int   `json:"price,omitempty"`
}

// Handler serves the page at / and its data at /api/state and /api/listing.
// /api/events is a server-sent event stream that fires when hub does.
// Everything except the sign-in page needs a session from acc; see
// pageRoles and requireRole. readsScreenshots reports whether the server
// can read payment screenshots.
func Handler(cfg *config.Config, srv *mcpserver.Server, hub *Hub, acc *accounts.Accounts, readsScreenshots bool) http.Handler {
	mux := http.NewServeMux()
	files, _ := fs.Sub(static, "static")
	mux.Handle("GET /", pages(assets(files)))
	member := func(h http.HandlerFunc) http.Handler { return requireRole(accounts.Member, h) }
	regs := newRegCache(acc)
	authRoutes(mux, acc, srv, regs, "http://"+cfg.MCP.Listen+"/mcp")
	settingsRoutes(mux, cfg, srv, readsScreenshots)
	upiQRRoutes(mux)
	onboardingRoutes(mux, cfg, srv)
	setupUPIRoutes(mux, cfg, srv)
	deviceRoutes(mux, srv)
	sellActionRoutes(mux, cfg, srv)

	mux.Handle("GET /api/events", member(hub.events))

	mux.Handle("GET /api/state", member(func(w http.ResponseWriter, r *http.Request) {
		now := srv.Now()
		items, err := srv.Feed(r.Context(), now.Add(-30*time.Hour))
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		st := state{Now: now.Unix(), TZ: cfg.Timezone, Listings: items}
		if st.Market, err = marketState(r.Context(), cfg, srv, now.Add(-marketSpan)); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		for _, m := range cfg.Messes {
			st.Messes = append(st.Messes, mess{m.Name, m.VegOnly})
		}
		// Meals armed with deliver-qr belong to the linked WhatsApp account.
		st.Mine = []mine{}
		if srv.Scoped() || accounts.UserFrom(r.Context()).IsAdmin() {
			if st.Mine, err = mineToday(r.Context(), cfg, srv); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			if st.Sales, err = srv.SaleViews(r.Context()); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			if st.Scheduled, err = scheduledSales(r.Context(), srv); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			st.NoGroups = !picksGroups(cfg.Live())
			st.NoUPI = cfg.Live().Sell.UPI == ""
			st.Nudge = cfg.Live().Sell.Nudge
		}
		sc := srv.Schedule()
		st.Meals = []string{}
		for _, s := range sc.Today {
			st.Today = append(st.Today, toSlot(&s))
			st.Meals = append(st.Meals, s.Meal)
		}
		if sc.Current != nil {
			c := toSlot(sc.Current)
			st.Current = &c
		}
		if sc.Next != nil {
			n := toSlot(sc.Next)
			st.Next = &n
		}
		writeJSON(w, r, st)
	}))

	attentionRoutes(mux, srv)
	homeRoutes(mux, cfg, srv)
	pushRoutes(mux, cfg, srv)
	recurringRoutes(mux, srv)
	mux.Handle("GET /api/sales", member(salesHandler(cfg, srv, regs)))
	mux.Handle("GET /api/recap", member(recapHandler(cfg, srv, regs)))
	mux.Handle("GET /api/meal-extras", member(mealExtrasHandler(cfg, srv, regs)))
	mux.Handle("GET /api/insights", requireRole(accounts.Admin, insightsHandler(cfg, srv)))
	mux.Handle("PUT /api/insights/gala", requireRole(accounts.Admin, galaHandler(srv)))

	beeper := newBeeperIndex(cfg.Dash.BeeperDB)
	mux.Handle("GET /api/listing", member(func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.URL.Query().Get("id"), 10, 64)
		if err != nil {
			http.Error(w, "bad id", http.StatusBadRequest)
			return
		}
		out, err := srv.Get(r.Context(), id)
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		resp := listingResp{GetOut: out}
		// Only browsers set to Beeper ask for links, so WhatsApp users
		// never touch Beeper's database.
		if r.URL.Query().Get("beeper") == "1" && beeper != nil {
			posts := make([]beeperPost, len(out.Copies))
			for i, c := range out.Copies {
				posts[i] = beeperPost{Chat: c.Chat, TS: c.TS}
			}
			// A failed lookup only loses the links, so the listing
			// still goes out.
			if links, err := beeper.Links(r.Context(), posts, out.Senders); err == nil {
				resp.Beeper = make([]string, len(out.Copies))
				for i, l := range links {
					resp.Beeper[i] = l
				}
			} else {
				w.Header().Set("X-Beeper-Error", err.Error())
			}
		}
		writeJSON(w, r, resp)
	}))

	return headers(withSession(acc, mux))
}

// listingResp is /api/listing's answer. Beeper, when asked for, holds a
// beeper:// link per copy, in the same order, or "" for copies Beeper
// doesn't have.
type listingResp struct {
	mcpserver.GetOut
	Beeper []string `json:"beeper,omitempty"`
}

func mineToday(ctx context.Context, cfg *config.Config, srv *mcpserver.Server) ([]mine, error) {
	ds, err := srv.Deliveries(ctx)
	out := []mine{}
	if err != nil {
		return out, err
	}
	now := srv.Now()
	today := now.In(cfg.Location()).Format("2006-01-02")
	for _, d := range ds {
		// Friends' meals ("dinner#f1") aren't yours to track.
		if d.Date != today || strings.Contains(d.Meal, "#") {
			continue
		}
		state := map[string]string{"sent": "sold", "sending": "sending", "armed": "armed", "handed_off": "handoff"}[d.State]
		if state == "" {
			continue
		}
		amount, _ := strconv.ParseFloat(d.Amount, 64)
		out = append(out, mine{Meal: d.Meal, State: state, Amount: amount})
	}
	return out, nil
}

func marketState(ctx context.Context, cfg *config.Config, srv *mcpserver.Server, since time.Time) (market, error) {
	posts, sales, err := srv.Market(ctx, since)
	m := market{Since: since.Unix(), Posts: []marketPost{}, Sales: []marketSale{}}
	if err != nil {
		return m, err
	}
	// Veg-only messes serve nothing else, so their posts are veg even when
	// they don't say.
	diet := func(mess, d string) string {
		if d == "" && cfg.VegOnly(mess) {
			return "veg"
		}
		return d
	}
	for _, p := range posts {
		m.Posts = append(m.Posts, marketPost{T: p.TS.Unix(), ID: p.ListingID, Mess: p.Mess, Diet: diet(p.Mess, p.Diet), Kind: p.Kind, Price: price(p.Price)})
	}
	for _, s := range sales {
		m.Sales = append(m.Sales, marketSale{T: s.TS.Unix(), First: s.FirstSeen.Unix(), ID: s.ListingID, Mess: s.Mess, Diet: diet(s.Mess, s.Diet), Price: price(s.Price)})
	}
	return m, nil
}

func price(p int) *int {
	if p < 0 {
		return nil
	}
	return &p
}

func toSlot(s *meals.Slot) slot {
	return slot{Meal: s.Meal, Date: s.Date, Start: s.Start.Unix(), End: s.End.Unix()}
}

// writeJSON sends v uncached, since most answers change by the second and
// differ by user.
func writeJSON(w http.ResponseWriter, r *http.Request, v any) {
	w.Header().Set("Cache-Control", "no-store")
	sendJSON(w, r, encodeJSON(v))
}

// writeJSONRevalidate sends v with a tag the browser can send back, and
// answers a matching tag with an empty 304. For answers that stay the same
// across visits, like the insights facts between snapshots.
func writeJSONRevalidate(w http.ResponseWriter, r *http.Request, v any) {
	b := encodeJSON(v)
	sum := sha256.Sum256(b)
	tag := `"` + hex.EncodeToString(sum[:8]) + `"`
	w.Header().Set("Cache-Control", "private, no-cache")
	w.Header().Set("ETag", tag)
	w.Header().Set("Vary", "Cookie")
	if match(r.Header.Get("If-None-Match"), tag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	sendJSON(w, r, b)
}

func encodeJSON(v any) []byte {
	var buf bytes.Buffer
	json.NewEncoder(&buf).Encode(v)
	return buf.Bytes()
}

var (
	gzipPool   = sync.Pool{New: func() any { w, _ := gzip.NewWriterLevel(nil, gzip.DefaultCompression); return w }}
	brotliPool = sync.Pool{New: func() any { return brotli.NewWriterLevel(nil, 5) }}
)

// sendJSON writes b, compressed with brotli or gzip when the browser takes
// it and it's big enough to be worth it.
func sendJSON(w http.ResponseWriter, r *http.Request, b []byte) {
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Add("Vary", "Accept-Encoding")
	enc := r.Header.Get("Accept-Encoding")
	switch {
	case len(b) < 1024:
		w.Write(b)
	case accepts(enc, "br"):
		h.Set("Content-Encoding", "br")
		bw := brotliPool.Get().(*brotli.Writer)
		bw.Reset(w)
		bw.Write(b)
		bw.Close()
		brotliPool.Put(bw)
	case accepts(enc, "gzip"):
		h.Set("Content-Encoding", "gzip")
		gw := gzipPool.Get().(*gzip.Writer)
		gw.Reset(w)
		gw.Write(b)
		gw.Close()
		gzipPool.Put(gw)
	default:
		w.Write(b)
	}
}

// headers locks the page down: no framing, no third-party scripts, and
// nothing the posts contain can load or run code.
func headers(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self'; script-src 'self'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			h.Set("Speculation-Rules", `"/`+speculationRules+`"`)
		}
		next.ServeHTTP(w, r)
	})
}
