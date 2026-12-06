// Command messwa merges WhatsApp mess buy/sell groups into one deduplicated
// stream and serves it, plus limited DM metadata, over MCP.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	_ "time/tzdata"

	"go.mau.fi/whatsmeow/types/events"

	"messwa/internal/accounts"
	"messwa/internal/config"
	"messwa/internal/dashboard"
	"messwa/internal/ingest"
	"messwa/internal/logfile"
	"messwa/internal/mcpserver"
	"messwa/internal/notify"
	"messwa/internal/store"
	"messwa/internal/wa"
	"messwa/internal/webpush"
)

const usage = `usage: messwa [-config config.toml] <command>

commands:
  login --user NAME [-phone 91XXXXXXXXXX]   link as a WhatsApp companion device (QR, or pairing code with -phone)
  user <add|list|passwd|role|disable|enable|remove|mess-key|token|tokens|revoke> ...
                                manage dashboard accounts and MCP tokens (messwa user help)
  groups                        list your groups and their JIDs, to fill in config.toml
  import-history [-keep]        load the group history saved by login (configured groups only)
  run                           ingest messages and serve MCP over HTTP (and sell tasks, if they are turned on)
  inspect-payment -peer JID     inspect live incoming payment fields from one DM (stop run first)
  registrations [-user NAME] [-from DATE] [-to DATE]
                                read your meal registrations from the mess portal
  bill [-user NAME] [-month YYYY-MM]
                                read a month's mess bill from the portal
  fetch-qr [-user NAME] [-out IMAGE]
                                fetch the current portal QR into a private PNG file
  offer-group -group NAME_OR_JID -offer-text TEXT -reply-text TEXT [-wait 10m]
                                post once and answer the first private text reply to that post
  deliver-qr -date DATE -meal MEAL (-peer JID | [-group NAME_OR_JID ... | -group-count N]) -amount INR
             [-offer-text TEXT] [-qr IMAGE | -portal-qr [-user NAME]]
             [-show-price=false] [-mention-extras] [-post-gap 3s] [-handoff never|on_reply]
             [-buyers anyone|unsaved_only]
                                arm one meal's QR delivery after a matching payment message;
                                without -peer it posts an offer to the [sell] groups
  release-handoff -date DATE -meal MEAL [-unpaid]
                                free a meal handed to you by -handoff on_reply so it can be offered again;
                                -unpaid also frees one armed for a buyer who never paid
  mark-sold -date DATE -meal MEAL -peer PHONE_OR_JID -amount INR [-name NAME]
            [-paid-by whatsapp|image|other] [-at HH:MM] [-user NAME] [-force] [-react=false]
                                record a sale finished by hand in the ledger, then react ✅ to the meal's offer posts

inspection (read the database only, safe while run is up):
  chat [-hours 48]              the merged group stream, each post annotated with its listing
  listings [-hours 48]          deduplicated listings with tags and status
  rebuild                       re-derive all listings from the stored group log
  dashboard [-listen addr] [-at time]
                                serve the dashboard alone (run serves it too)

development:
  read-payment [-upi ID] [-name NAME] [-models M,...] (IMAGE... | -serve [-listen ADDR,...])
                                read UPI payment screenshots with Gemini (needs GEMINI_API_KEY)
                                and print the amount, payee and UTR it sees; -serve gives an upload page
  mockchat [-listen addr] [-upi ID]
                                chat with the bot as pretend buyers in a WhatsApp-like page;
                                real sell tasks, fake WhatsApp, a throwaway database
`

func main() {
	cfgPath := flag.String("config", "config.toml", "config file")
	flag.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	flag.Parse()
	if flag.NArg() < 1 {
		flag.Usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// read-payment needs no config, state or log, so it runs anywhere.
	if flag.Arg(0) == "read-payment" {
		if err := readPayment(ctx, os.Stdout, flag.Args()[1:]); err != nil {
			fatal(err)
		}
		return
	}

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		fatal(err)
	}
	if err := config.EnsureDir(cfg.StateDir); err != nil {
		fatal(err)
	}
	log, logFile := openLog(cfg)
	defer logFile.Close()
	if err := applySavedSettings(ctx, cfg, log); err != nil {
		fatal(err)
	}
	args := flag.Args()[1:]
	switch flag.Arg(0) {
	case "groups", "inspect-payment", "offer-group", "release-handoff":
		name := ""
		for i := 0; i < len(args); i++ {
			if args[i] == "--user" || args[i] == "-user" {
				if i+1 >= len(args) {
					fatal(errors.New("--user needs a name"))
				}
				name = args[i+1]
				args = append(args[:i], args[i+2:]...)
				break
			}
		}
		cfg, err = scopeCLI(ctx, cfg, name)
		if err != nil {
			fatal(err)
		}
	}
	switch flag.Arg(0) {
	case "login":
		err = login(ctx, cfg, log, args)
	case "user":
		err = userCmd(ctx, cfg, args)
	case "groups":
		err = groups(ctx, cfg, log)
	case "run":
		err = run(ctx, cfg, log)
	case "inspect-payment":
		err = inspectPayment(ctx, cfg, log, args)
	case "registrations":
		err = registrations(ctx, cfg, args)
	case "bill":
		err = bill(ctx, cfg, args)
	case "fetch-qr":
		err = fetchPortalQR(ctx, cfg, args)
	case "offer-group":
		err = offerGroup(ctx, cfg, log, args)
	case "deliver-qr":
		err = deliverQR(ctx, cfg, log, args)
	case "release-handoff":
		err = releaseHandoff(ctx, cfg, os.Stdout, args)
	case "mark-sold":
		err = markSold(ctx, cfg, log, args)
	case "import-history":
		err = importHistory(ctx, cfg, args)
	case "chat":
		err = chat(ctx, cfg, args)
	case "listings":
		err = listings(ctx, cfg, args)
	case "rebuild":
		err = rebuild(ctx, cfg)
	case "dashboard":
		err = dashboardCmd(ctx, cfg, log, args)
	case "mockchat":
		err = mockChatCmd(ctx, cfg, log, args)
	default:
		flag.Usage()
		os.Exit(2)
	}
	if err != nil && !errors.Is(err, context.Canceled) {
		// stderr gets the plain message below; the file gets a line too,
		// so a run that dies leaves its reason next to the rest of its log.
		if logFile != nil {
			slog.New(slog.NewTextHandler(logFile, nil)).Error("messwa exited", "command", flag.Arg(0), "err", err)
		}
		fatal(err)
	}
}

// logDays is how many daily log files stay in <state_dir>/logs.
const logDays = 14

// openLog logs to stderr and to a daily file under the state directory,
// which outlives container restarts and docker logs. Without the file it
// still logs to stderr, and the returned file is nil. messwa logs at info.
// MESSWA_WA_LOG=debug lowers the level for whatsmeow's lines and messwa's
// few debug ones.
func openLog(cfg *config.Config) (*slog.Logger, *logfile.Writer) {
	opts := &slog.HandlerOptions{Level: min(slog.LevelInfo, wa.LogLevel())}
	f, err := logfile.Open(filepath.Join(cfg.StateDir, "logs"), logDays)
	if err != nil {
		log := slog.New(slog.NewTextHandler(os.Stderr, opts))
		log.Warn("logging to stderr only", "err", err)
		return log, nil
	}
	return slog.New(slog.NewTextHandler(io.MultiWriter(os.Stderr, f), opts)), f
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "messwa:", err)
	os.Exit(1)
}

func login(ctx context.Context, cfg *config.Config, log *slog.Logger, args []string) error {
	fs := flag.NewFlagSet("login", flag.ExitOnError)
	user := fs.String("user", "", "messwa user to link")
	phone := fs.String("phone", "", "link with a pairing code for this number instead of a QR code")
	fs.Parse(args)
	if *user == "" {
		return errors.New("login requires --user NAME")
	}
	var err error
	cfg, err = scopeCLI(ctx, cfg, *user)
	if err != nil {
		return err
	}
	c, err := wa.Open(ctx, cfg, log)
	if err != nil {
		return err
	}
	if c.LoggedIn() {
		return fmt.Errorf("already linked as %s; to relink, remove the device in WhatsApp and delete %s", c.WA.Store.ID, cfg.SessionDB())
	}
	if *phone == "" && fs.NFlag() == 0 {
		*phone = askPhone()
	}

	// The history sync after pairing is the only backlog WhatsApp sends.
	// Save group conversations (never DMs) so import-history can load the
	// market groups once they're configured.
	f, err := os.OpenFile(historyFile(cfg), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	var mu sync.Mutex
	var last time.Time
	saved := 0
	enc := json.NewEncoder(f)
	c.WA.AddEventHandler(func(evt any) {
		hs, ok := evt.(*events.HistorySync)
		if !ok {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		for _, conv := range hs.Data.GetConversations() {
			allowed := false
			for _, g := range cfg.Groups {
				if g == conv.GetID() {
					allowed = true
					break
				}
			}
			if !allowed {
				continue
			}
			for _, e := range c.HistoryGroupEntries(ctx, conv) {
				if err := enc.Encode(e); err == nil {
					saved++
				}
			}
		}
		last = time.Now()
	})

	if err := c.Login(ctx, *phone); err != nil {
		return err
	}
	defer c.WA.Disconnect()
	fmt.Println("Linked. Waiting for WhatsApp's history sync (keep the phone online)...")
	start := time.Now()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Second):
		}
		mu.Lock()
		quiet, n := time.Since(last), saved
		mu.Unlock()
		elapsed := time.Since(start)
		fmt.Printf("\r  %d group messages saved, %s elapsed   ", n, elapsed.Round(time.Second))
		if (n > 0 && quiet > 90*time.Second) || elapsed > 4*time.Minute && quiet > 90*time.Second || elapsed > 15*time.Minute {
			break
		}
	}
	fmt.Printf("\nSaved %d group messages to %s. Next: messwa groups\n", saved, historyFile(cfg))
	return nil
}

// askPhone asks how to link. A number means pairing code, blank means QR.
func askPhone() string {
	fmt.Println("Link messwa to WhatsApp.")
	fmt.Println("  - To link with a code, enter your number with country code, digits only (e.g. 91XXXXXXXXXX).")
	fmt.Println("  - To scan a QR code instead, just press Enter.")
	fmt.Print("Number: ")
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	var digits strings.Builder
	for _, r := range line {
		if r >= '0' && r <= '9' {
			digits.WriteRune(r)
		}
	}
	return digits.String()
}

func historyFile(cfg *config.Config) string { return cfg.StateDir + "/history-groups.jsonl" }

func importHistory(ctx context.Context, cfg *config.Config, args []string) error {
	fs := flag.NewFlagSet("import-history", flag.ExitOnError)
	keep := fs.Bool("keep", false, "keep the history file afterwards (it holds every group's messages)")
	fs.Parse(args)
	if len(cfg.Groups) == 0 {
		return errors.New("no groups in config yet")
	}
	data, err := os.ReadFile(historyFile(cfg))
	if err != nil {
		return err
	}
	var entries []store.LogEntry
	for _, line := range bytes.Split(data, []byte("\n")) {
		var e store.LogEntry
		if len(line) > 0 && json.Unmarshal(line, &e) == nil {
			entries = append(entries, e)
		}
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].TS.Before(entries[j].TS) })
	st, err := store.Open(cfg.DataDB())
	if err != nil {
		return err
	}
	defer st.Close()
	in := ingest.New(cfg, st)
	per := map[string]int{}
	for _, e := range entries {
		if !in.IsMarketGroup(e.Chat) {
			continue
		}
		if err := in.Handle(ctx, e); err != nil {
			return err
		}
		per[e.Chat]++
	}
	for _, g := range cfg.Groups {
		fmt.Printf("%-40s %5d events\n", g, per[g])
	}
	if !*keep {
		return os.Remove(historyFile(cfg))
	}
	return nil
}

func groups(ctx context.Context, cfg *config.Config, log *slog.Logger) error {
	c, err := wa.Open(ctx, cfg, log)
	if err != nil {
		return err
	}
	if !c.LoggedIn() {
		return errors.New("not linked; run messwa login first")
	}
	if err := c.WA.Connect(); err != nil {
		return err
	}
	defer c.WA.Disconnect()
	gs, err := c.Groups(ctx)
	if err != nil {
		return err
	}
	for _, g := range gs {
		fmt.Printf("%-40s %4d members  %s\n", g.JID, g.Participants, g.Name)
	}
	fmt.Println("\nCopy the mess groups' JIDs into `groups = [...]` in config.toml.")
	return nil
}

func run(ctx context.Context, cfg *config.Config, log *slog.Logger) error {
	if len(cfg.Groups) == 0 {
		log.Info("no market groups configured; link an account on the dashboard, then configure the allowed groups")
	}
	token := ""
	if cfg.MCP.TokenEnv != "" {
		token = os.Getenv(cfg.MCP.TokenEnv)
	}
	if cfg.Dash.Listen != "" {
		if err := privateAddr(cfg.Dash.Listen); err != nil {
			return fmt.Errorf("dashboard.listen: %w", err)
		}
	}

	// Bind first so a port clash fails before touching WhatsApp.
	ln, err := net.Listen("tcp", cfg.MCP.Listen)
	if err != nil {
		return err
	}
	var dashLn net.Listener
	if cfg.Dash.Listen != "" {
		if dashLn, err = net.Listen("tcp", cfg.Dash.Listen); err != nil {
			return fmt.Errorf("dashboard: %w", err)
		}
	}
	st, err := store.Open(cfg.DataDB())
	if err != nil {
		return err
	}
	defer st.Close()
	acc, err := openAccounts(ctx, st, log)
	if err != nil {
		return err
	}

	watchMealTimes(ctx, cfg, log)
	hub := dashboard.NewHub()
	coord := newPostCoordinator(st, log, cfg.Location())
	coord.OnChange(hub.Notify)
	readsSS := screenshotReader() != nil
	ms := mcpserver.New(cfg, st, nil)
	ms.ReadsScreenshots = readsSS
	ms.SetAccounts(acc)
	manager := &deviceAccounts{ctx: ctx, cfg: cfg, log: log, st: st, acc: acc, hub: hub, coord: coord, root: ms, readsScreenshots: readsSS, users: map[int64]*deviceAccount{}}
	defer manager.close()
	ms.AccountServer = manager.server
	ms.ApplySharedSettings = manager.applySharedSettings
	registerWebPushChannel(ctx, cfg, st, log, manager)
	acc.OnDecision(manager.decided)
	users, err := acc.List(ctx)
	if err != nil {
		return err
	}
	for _, u := range users {
		if !u.Disabled {
			if _, err := manager.server(ctx, u.ID); err != nil {
				log.Error("open user's WhatsApp", "user", u.ID, "err", err)
			}
		}
	}

	go func() {
		for t := time.NewTicker(time.Hour); ; {
			now := time.Now()
			// Save asking prices before pruning, while every listing of the
			// last 12 days is still there. Older servings are already saved.
			if err := st.SnapshotPrices(ctx, now.In(cfg.Location()).AddDate(0, 0, -12).Format("2006-01-02")); err != nil {
				log.Error("snapshot prices", "err", err)
			}
			// Same for the permanent row per ended listing.
			if err := st.SnapshotFacts(ctx, soldRule(cfg), now); err != nil {
				log.Error("snapshot facts", "err", err)
			}
			if err := st.Prune(ctx, now.Add(-cfg.Live().DMs.Retention.Duration), now.Add(-14*24*time.Hour)); err != nil {
				log.Error("prune", "err", err)
			}
			manager.prune(ctx, now)
			select {
			case <-ctx.Done():
				t.Stop()
				return
			case <-t.C:
			}
		}
	}()

	go reloadSettings(ctx, log, ms)
	if dashLn != nil {
		go serve(ctx, log, dashLn, dashboard.AccountHandler(cfg, ms, hub, acc, manager.server, readsSS))
		log.Info("serving dashboard", "url", "http://"+cfg.Dash.Listen+"/")
	}
	// Tokenless requests act as the owner, as before accounts, but only on
	// loopback and only while no shared token is set.
	anonymous := token == "" && loopback(cfg.MCP.Listen)
	h, err := ms.HTTPHandler(token, anonymous)
	if err != nil {
		return err
	}
	uh, err := ms.UploadHandler(token, anonymous)
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.Handle("/mcp", h)
	mux.Handle("/mcp/uploads", uh)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintln(w, "ok")
	})
	hs := &http.Server{Addr: cfg.MCP.Listen, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		hs.Shutdown(sctx)
	}()
	log.Info("serving MCP", "url", "http://"+cfg.MCP.Listen+"/mcp", "tokenless", anonymous, "shared_token", token != "")
	if err := hs.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// registerWebPushChannel builds one shared Web Push sender from the root store
// and registers a per-account channel factory on manager. Bad push config is
// logged so startup continues without Web Push.
func registerWebPushChannel(ctx context.Context, cfg *config.Config, st *store.Store, log *slog.Logger, manager *deviceAccounts) {
	sender, err := webpush.New(ctx, cfg.Push, st)
	if err != nil {
		log.Warn("web push disabled; bad push config", "err", err)
		return
	}
	sender.SetLogger(log)
	if webpush.VAPIDDiffersFromStore(ctx, cfg.Push, st) {
		log.Warn("configured [push] VAPID keys differ from the pair stored in the database; using the configured keys. Browsers subscribed with the old key sign up again when they open settings")
	}
	manager.extraChannels = append(manager.extraChannels, webPushChannelFactory(manager, sender))
}

func webPushChannelFactory(manager *deviceAccounts, sender notify.WebPushSender) func(userID int64, cfg *config.Config, st *store.Store) notify.Channel {
	return func(userID int64, _ *config.Config, _ *store.Store) notify.Channel {
		return notify.NewWebPushChannel(sender, func(ctx context.Context) int {
			return manager.attentionCount(ctx, userID)
		})
	}
}

// serve runs an HTTP server on ln until ctx ends.
func serve(ctx context.Context, log *slog.Logger, ln net.Listener, h http.Handler) error {
	// Requests inherit ctx so open event streams end when we shut down.
	hs := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second, BaseContext: func(net.Listener) context.Context { return ctx }}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		hs.Shutdown(sctx)
	}()
	if err := hs.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		log.Error("http", "addr", ln.Addr().String(), "err", err)
		return err
	}
	return nil
}

// dashboardCmd serves the dashboard from the database alone, without
// connecting to WhatsApp. Names come from posts, not your contacts.
func dashboardCmd(ctx context.Context, cfg *config.Config, log *slog.Logger, args []string) error {
	fs := flag.NewFlagSet("dashboard", flag.ExitOnError)
	listen := fs.String("listen", "127.0.0.1:8768", "address to serve on")
	at := fs.String("at", "", `show the market as it was at this time, "2006-01-02 15:04" local`)
	fs.Parse(args)
	st, err := store.Open(cfg.DataDB())
	if err != nil {
		return err
	}
	defer st.Close()
	if err := privateAddr(*listen); err != nil {
		return fmt.Errorf("-listen: %w", err)
	}
	acc, err := openAccounts(ctx, st, log)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	// run keeps listing_facts current; catch up here for the insights page.
	if err := st.SnapshotFacts(ctx, soldRule(cfg), time.Now()); err != nil {
		return fmt.Errorf("snapshot facts: %w", err)
	}
	readsSS := screenshotReader() != nil
	ms := mcpserver.New(cfg, st, contactsFromDB(cfg))
	ms.ReadsScreenshots = readsSS
	ms.SetAccounts(acc)
	if *at != "" {
		t, err := time.ParseInLocation("2006-01-02 15:04", *at, cfg.Location())
		if err != nil {
			return fmt.Errorf("-at: %w", err)
		}
		offset := time.Until(t)
		ms.SetClock(func() time.Time { return time.Now().Add(offset) })
	}
	fmt.Printf("dashboard on http://%s/\n", *listen)
	watchMealTimes(ctx, cfg, log)
	hub := dashboard.NewHub()
	manager := &deviceAccounts{ctx: ctx, cfg: cfg, log: log, st: st, acc: acc, hub: hub, root: ms, readsScreenshots: readsSS, users: map[int64]*deviceAccount{}, readOnly: true, clock: ms.Now}
	defer manager.close()
	ms.AccountServer = manager.server
	ms.ApplySharedSettings = manager.applySharedSettings
	return serve(ctx, log, ln, dashboard.AccountHandler(cfg, ms, hub, acc, manager.server, readsSS))
}

// openAccounts opens the account service and moves MESS_API_KEY onto the
// first admin if it's still in the environment.
func openAccounts(ctx context.Context, st *store.Store, log *slog.Logger) (*accounts.Accounts, error) {
	acc, err := accounts.FromEnv(st)
	if err != nil {
		return nil, err
	}
	// A failed move only leaves the key in the environment, where the
	// owner's portal reads still find it, so it doesn't stop the service.
	moved, warning, err := acc.MigrateEnvKey(ctx)
	if err != nil {
		log.Error("could not move "+accounts.LegacyKeyEnv+" onto an account", "err", err)
	}
	if moved != "" {
		log.Warn("moved "+accounts.LegacyKeyEnv+" onto an account; remove it from .env", "user", moved)
	}
	if warning != "" {
		log.Warn(warning)
	}
	if admin, err := acc.FirstAdmin(ctx); err == nil && admin == nil {
		log.Warn("no admin account yet; the dashboard needs one to sign in. Run: messwa user add -admin NAME")
	}
	return acc, nil
}

// tailnet is Tailscale's address range (CGNAT space).
var tailnet = &net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}

// privateAddr refuses listen addresses reachable from the internet. The
// dashboard has sign-in, but it shows every seller's number, so it stays on
// loopback, a LAN, or a VPN such as Tailscale as well.
func privateAddr(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	if host == "localhost" {
		return nil
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return fmt.Errorf("%q is not an IP address; use a loopback, LAN or VPN IP", host)
	}
	if ip.IsLoopback() || ip.IsPrivate() || tailnet.Contains(ip) {
		return nil
	}
	return fmt.Errorf("%s is not a private address; use a loopback, LAN or VPN (Tailscale) IP, not all interfaces or a public one", host)
}

// applySavedSettings puts the settings admins saved on the dashboard over
// config.toml, so every command sees them. A saved key that no longer fits
// the file is skipped with a warning.
func applySavedSettings(ctx context.Context, cfg *config.Config, log *slog.Logger) error {
	st, err := store.Open(cfg.DataDB())
	if err != nil {
		return err
	}
	defer st.Close()
	saved, _, err := st.Settings(ctx)
	if err != nil {
		return fmt.Errorf("read saved settings: %w", err)
	}
	for k, err := range cfg.ApplySaved(saved) {
		log.Warn("ignoring a setting saved on the dashboard; it no longer fits config.toml", "key", k, "err", err)
	}
	return nil
}

// reloadSettings picks up settings saved by another process, such as
// messwa dashboard, until ctx ends. Saves made through run's own dashboard
// apply at once.
func reloadSettings(ctx context.Context, log *slog.Logger, ms *mcpserver.Server) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if err := ms.ReloadSettings(ctx); err != nil {
			log.Error("reload settings", "err", err)
		}
	}
}

func soldRule(cfg *config.Config) store.SoldRule {
	s := cfg.Live().Sold
	return store.SoldRule{Emojis: s.Emojis, ClosedEmojis: s.ClosedEmojis, AdminsCount: s.AdminsCount}
}

func loopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
