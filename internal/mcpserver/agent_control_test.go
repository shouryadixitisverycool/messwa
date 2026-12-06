package mcpserver

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"messwa/internal/accounts"
	"messwa/internal/config"
	"messwa/internal/meals"
	"messwa/internal/portal"
	"messwa/internal/store"
	"messwa/internal/upi"
)

func decodeErrEnvelope(t *testing.T, res *mcp.CallToolResult) MCPError {
	t.Helper()
	if !res.IsError {
		t.Fatalf("expected IsError=true, got ok: %+v", res)
	}
	if len(res.Content) == 0 {
		t.Fatal("empty error content")
	}
	tc, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("error content is %T, want TextContent", res.Content[0])
	}
	var env errorEnvelope
	if err := json.Unmarshal([]byte(tc.Text), &env); err != nil || env.Error == nil {
		t.Fatalf("error text is not valid MCPError JSON envelope: %q (%v)", tc.Text, err)
	}
	return *env.Error
}

func decodeStructured[T any](t *testing.T, res *mcp.CallToolResult) T {
	t.Helper()
	if res.IsError {
		t.Fatalf("unexpected tool error: %+v", res.Content)
	}
	var out T
	b, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatalf("marshal structured: %v", err)
	}
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("unmarshal structured into %T: %v (raw=%s)", out, err, string(b))
	}
	return out
}

type mockDevice struct {
	mu       sync.Mutex
	linked   bool
	conn     bool
	pairing  bool
	qr       string
	code     string
	phone    string
	groups   map[string]string
	unlinked int
}

func (d *mockDevice) Linked() bool { d.mu.Lock(); defer d.mu.Unlock(); return d.linked }
func (d *mockDevice) Status() any {
	d.mu.Lock()
	defer d.mu.Unlock()
	return map[string]any{
		"linked": d.linked, "connected": d.conn, "pairing": d.pairing,
		"qr": d.qr, "code": d.code, "phone": d.phone, "error": "",
	}
}
func (d *mockDevice) Link(_ context.Context) error {
	d.mu.Lock()
	d.pairing = true
	d.mu.Unlock()
	go func() {
		time.Sleep(80 * time.Millisecond)
		png, _ := upi.EncodeQR("wa-pair-qr-test")
		d.mu.Lock()
		d.qr = "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
		d.mu.Unlock()
	}()
	return nil
}
func (d *mockDevice) LinkCode(_ context.Context, phone string) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.phone = phone
	d.code = "ABCD-1234"
	return d.code, nil
}
func (d *mockDevice) Unlink(_ context.Context) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.linked = false
	d.conn = false
	d.unlinked++
	return nil
}
func (d *mockDevice) JoinedGroups(_ context.Context) (map[string]string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.groups, nil
}

type fullFakeSell struct {
	st         *store.Store
	failStart  error
	lastStart  string
	plannedID  int64
	cancelled  []int64
	allowed    []string
	rulesSaved []store.RecurringRule
}

func (f *fullFakeSell) Start(ctx context.Context, userID int64, date, meal string, minR, maxR int, handoff string) (int64, error) {
	return f.StartWithOptions(ctx, userID, date, meal, minR, maxR, handoff, false)
}
func (f *fullFakeSell) StartWithOptions(ctx context.Context, userID int64, date, meal string, minR, maxR int, handoff string, autopilot bool) (int64, error) {
	if f.failStart != nil {
		return 0, f.failStart
	}
	f.lastStart = fmt.Sprintf("%s|%s|%d-%d|ap=%v", date, meal, minR, maxR, autopilot)
	return f.st.CreateSellTask(ctx, store.SellTask{
		Date: date, Meal: meal, UserID: userID, MinPaise: int64(minR) * 100, MaxPaise: int64(maxR) * 100,
		Handoff: handoff, Autopilot: autopilot, CreatedAt: time.Now(), EndsAt: time.Now().Add(time.Hour),
	})
}
func (f *fullFakeSell) Cancel(ctx context.Context, id int64, _ bool) error {
	ok, err := f.st.EndSellTask(ctx, id, store.TaskCancelled, "cancelled", time.Now())
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("sell task %d is not active", id)
	}
	return nil
}
func (f *fullFakeSell) SetPrices(ctx context.Context, id int64, minR, maxR int) error {
	_, err := f.st.SetSellTaskPrices(ctx, id, int64(minR)*100, int64(maxR)*100)
	return err
}
func (f *fullFakeSell) StartOrSchedule(ctx context.Context, userID int64, date, meal string, minR, maxR int, autopilot bool) (int64, time.Time, error) {
	if f.failStart != nil {
		return 0, time.Time{}, f.failStart
	}
	at := time.Now().Add(2 * time.Hour)
	id, err := f.st.CreateSellSchedule(ctx, store.SellSchedule{
		Date: date, Meal: meal, UserID: userID, MinPaise: int64(minR) * 100, MaxPaise: int64(maxR) * 100,
		StartsAt: at, EndsAt: at.Add(time.Hour), CreatedAt: time.Now(), Autopilot: autopilot,
	})
	return id, at, err
}
func (f *fullFakeSell) CancelSchedule(ctx context.Context, id int64) error {
	sc, _ := f.st.GetSellSchedule(ctx, id)
	if sc == nil {
		return errors.New("not found")
	}
	return f.CancelPlannedSchedule(ctx, id, sc.Revision)
}
func (f *fullFakeSell) SetScheduleAutopilot(ctx context.Context, id int64, on bool) error {
	_, err := f.st.SetSellScheduleAutopilot(ctx, id, on)
	return err
}
func (f *fullFakeSell) SetScheduleIgnoreUnregistered(ctx context.Context, id int64, on bool) error {
	_, err := f.st.SetSellScheduleIgnoreUnregistered(ctx, id, on)
	return err
}
func (f *fullFakeSell) StartNow(ctx context.Context, userID int64, date, meal string, minR, maxR int, autopilot, _ bool) (int64, time.Time, error) {
	return f.StartOrSchedule(ctx, userID, date, meal, minR, maxR, autopilot)
}
func (f *fullFakeSell) PlanSchedule(ctx context.Context, userID, id, revision int64, date, meal string, minR, maxR int, at time.Time, autopilot, ignoreUnreg bool) (int64, time.Time, error) {
	if at.IsZero() {
		at = time.Now().Add(2 * time.Hour)
	}
	if id > 0 {
		ok, err := f.st.UpdateSellSchedule(ctx, store.SellSchedule{
			ID: id, Revision: revision, Date: date, Meal: meal, UserID: userID,
			MinPaise: int64(minR) * 100, MaxPaise: int64(maxR) * 100, StartsAt: at, EndsAt: at.Add(time.Hour),
			Autopilot: autopilot, IgnoreUnregistered: ignoreUnreg,
		})
		if err != nil {
			return 0, time.Time{}, err
		}
		if !ok {
			return 0, time.Time{}, fmt.Errorf("%w: stale schedule revision", store.ErrConflictRevision)
		}
		return id, at, nil
	}
	sid, err := f.st.CreateSellSchedule(ctx, store.SellSchedule{
		Date: date, Meal: meal, UserID: userID, MinPaise: int64(minR) * 100, MaxPaise: int64(maxR) * 100,
		StartsAt: at, EndsAt: at.Add(time.Hour), CreatedAt: time.Now(), Autopilot: autopilot, IgnoreUnregistered: ignoreUnreg,
	})
	f.plannedID = sid
	return sid, at, err
}
func (f *fullFakeSell) CancelPlannedSchedule(ctx context.Context, id, revision int64) error {
	ok, err := f.st.CancelPlannedSchedule(ctx, id, revision)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%w: stale schedule revision", store.ErrConflictRevision)
	}
	f.cancelled = append(f.cancelled, id)
	return nil
}
func (f *fullFakeSell) PreviewRecurringRule(_ context.Context, _ int64, _ store.RecurringRule, _ bool) (store.RecurringPreview, error) {
	return store.RecurringPreview{New: 3}, nil
}
func (f *fullFakeSell) SaveRecurringRule(ctx context.Context, user int64, r store.RecurringRule, _ bool) (store.RecurringRule, error) {
	r.UserID = user
	saved, err := f.st.SaveRecurringRule(ctx, r)
	if err == nil {
		f.rulesSaved = append(f.rulesSaved, saved)
	}
	return saved, err
}
func (f *fullFakeSell) DeleteRecurringRule(ctx context.Context, user, id, revision int64, cancelWaiting bool) error {
	rules, _ := f.st.RecurringRules(ctx)
	for _, r := range rules {
		if r.ID == id && r.UserID == user && r.Revision == revision {
			_, err := f.st.DeleteRecurringRule(ctx, user, id, revision, cancelWaiting)
			return err
		}
	}
	return fmt.Errorf("%w: stale rule", store.ErrConflictRevision)
}
func (f *fullFakeSell) AllowRecurringMeal(_ context.Context, _ int64, date, meal string) error {
	f.allowed = append(f.allowed, date+"|"+meal)
	return nil
}

func connectMCP(t *testing.T, url, token string) *mcp.ClientSession {
	t.Helper()
	tr := &mcp.StreamableClientTransport{
		Endpoint:             url,
		HTTPClient:           &http.Client{Transport: headerRT{"Bearer " + token}},
		MaxRetries:           -1,
		DisableStandaloneSSE: true,
	}
	sess, err := mcp.NewClient(&mcp.Implementation{Name: "test-agent"}, nil).Connect(t.Context(), tr, nil)
	if err != nil {
		t.Fatalf("connect MCP: %v", err)
	}
	t.Cleanup(func() { sess.Close() })
	return sess
}

func TestTokenScopesFilteringSessionIsolationAndSyncSellTools(t *testing.T) {
	ctx := t.Context()
	accounts.CheapHashing()
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	acc, err := accounts.New(st, strings.Repeat("ab", 32))
	if err != nil {
		t.Fatal(err)
	}
	admin, err := acc.Add(ctx, "boss", "long enough pw", accounts.Admin)
	if err != nil {
		t.Fatal(err)
	}
	member, err := acc.Add(ctx, "asha", "long enough pw", accounts.Member)
	if err != nil {
		t.Fatal(err)
	}

	// Non-admin cannot mint admin-scoped token.
	if _, _, err := acc.CreateTokenWithScopes(ctx, member.ID, "bad", []string{accounts.ScopeRead, accounts.ScopeAdmin}); err == nil {
		t.Fatal("member minted admin-scoped token")
	}

	readTok, _, err := acc.CreateTokenWithScopes(ctx, admin.ID, "reader", []string{accounts.ScopeRead})
	if err != nil {
		t.Fatal(err)
	}
	sellTok, _, err := acc.CreateTokenWithScopes(ctx, admin.ID, "seller", []string{accounts.ScopeRead, accounts.ScopeSell})
	if err != nil {
		t.Fatal(err)
	}
	fullTok, _, err := acc.CreateTokenWithScopes(ctx, admin.ID, "full", []string{accounts.ScopeRead, accounts.ScopeSell, accounts.ScopeSettings, accounts.ScopeAccount, accounts.ScopeAdmin})
	if err != nil {
		t.Fatal(err)
	}

	cfg := config.Default()
	cfg.Groups = []string{"g1@g.us"}
	cfg.Sell.Groups = []string{"g1@g.us"}
	cfg.MCP.SellTasks = true
	cfg.ApplySaved(nil)

	s := New(cfg, st, nil)
	s.SetAccounts(acc)
	s.SetSellTasks(&fullFakeSell{st: st})
	h, err := s.HTTPHandler("", false)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()

	// 1. Read-only token only sees read tools and gets INSUFFICIENT_SCOPE on sell/settings/admin tools.
	readSess := connectMCP(t, srv.URL, readTok)
	listRes, err := readSess.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var readNames []string
	for _, tl := range listRes.Tools {
		readNames = append(readNames, tl.Name)
	}
	for _, want := range []string{"get_overview", "get_attention", "get_settings", "get_account_status", "sell_task_status", "sell_task_events"} {
		if !slices.Contains(readNames, want) {
			t.Errorf("read token missing %s in %v", want, readNames)
		}
	}
	for _, forbid := range []string{"start_sell_task", "cancel_sell_schedule", "update_settings", "whatsapp_link", "admin_get_settings"} {
		if slices.Contains(readNames, forbid) {
			t.Errorf("read token should not see %s", forbid)
		}
	}
	res, err := readSess.CallTool(ctx, &mcp.CallToolParams{Name: "update_settings", Arguments: map[string]any{"set": map[string]any{"hide_snacks": true}}})
	if err != nil {
		t.Fatal(err)
	}
	me := decodeErrEnvelope(t, res)
	if me.Code != ErrCodeInsufficientScope {
		t.Fatalf("read token calling update_settings got %q, want %q", me.Code, ErrCodeInsufficientScope)
	}

	// 2. Token-bound session isolation: session created with sellTok cannot be used with readTok of the SAME user.
	initBody := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`
	req1, _ := http.NewRequest("POST", srv.URL, strings.NewReader(initBody))
	req1.Header.Set("Authorization", "Bearer "+sellTok)
	req1.Header.Set("Content-Type", "application/json")
	req1.Header.Set("Accept", "application/json, text/event-stream")
	resp1, err := http.DefaultClient.Do(req1)
	if err != nil {
		t.Fatal(err)
	}
	sessID := resp1.Header.Get("Mcp-Session-Id")
	resp1.Body.Close()
	if sessID == "" {
		t.Fatal("missing Mcp-Session-Id header")
	}
	listBody := `{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`
	req2, _ := http.NewRequest("POST", srv.URL, strings.NewReader(listBody))
	req2.Header.Set("Authorization", "Bearer "+readTok)
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("Accept", "application/json, text/event-stream")
	req2.Header.Set("Mcp-Session-Id", sessID)
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	if resp2.StatusCode == http.StatusOK {
		t.Fatalf("different token of same user reused Mcp-Session-Id: status=%d", resp2.StatusCode)
	}

	// 3. Toggling mcp.sell_tasks off removes ALL live sell tools while keeping cleanup & read tools.
	fullSess := connectMCP(t, srv.URL, fullTok)
	if err := s.SaveSettings(ctx, config.Settings{"mcp.sell_tasks": json.RawMessage(`false`)}, admin.ID); err != nil {
		t.Fatal(err)
	}
	afterOff, err := fullSess.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var offNames []string
	for _, tl := range afterOff.Tools {
		offNames = append(offNames, tl.Name)
	}
	for _, removed := range []string{"start_sell_task", "start_extra_sell_task", "mark_sell_task_sold", "plan_sell_schedule", "sell_friend_meal", "allow_recurring_meal"} {
		if slices.Contains(offNames, removed) {
			t.Errorf("live sell tool %s remained after mcp.sell_tasks=false", removed)
		}
	}
	for _, kept := range []string{"sell_task_status", "sell_task_events", "cancel_sell_schedule", "delete_sale", "delete_recurring_rule", "resolve_attention", "save_recurring_rule"} {
		if !slices.Contains(offNames, kept) {
			t.Errorf("cleanup/read tool %s missing when mcp.sell_tasks=false", kept)
		}
	}
}

func TestSettingsCASFreshDBRedactionAndParseUPI(t *testing.T) {
	ctx := t.Context()
	accounts.CheapHashing()
	st, err := store.Open(filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	acc, err := accounts.New(st, strings.Repeat("ab", 32))
	if err != nil {
		t.Fatal(err)
	}
	admin, _ := acc.Add(ctx, "boss", "long enough pw", accounts.Admin)
	readTok, _, _ := acc.CreateTokenWithScopes(ctx, admin.ID, "r", []string{accounts.ScopeRead})
	settingsTok, _, _ := acc.CreateTokenWithScopes(ctx, admin.ID, "s", []string{accounts.ScopeRead, accounts.ScopeSettings})
	acctTok, _, _ := acc.CreateTokenWithScopes(ctx, admin.ID, "a", []string{accounts.ScopeRead, accounts.ScopeSettings, accounts.ScopeAccount})

	cfg := config.Default()
	cfg.Groups = []string{"g1@g.us", "g2@g.us"}
	cfg.Sell.UPI = "alice@okicici"
	cfg.ApplySaved(nil)

	dev := &mockDevice{linked: true, conn: true, groups: map[string]string{"g1@g.us": "Mess One"}}
	s := New(cfg, st, nil)
	s.SetAccounts(acc)
	s.BindAccount(admin.ID, dev)
	h, _ := s.HTTPHandler("", false)
	srv := httptest.NewServer(h)
	defer srv.Close()

	// Redaction: read-only sees [configured] for sell.upi; settings sees real value.
	rSess := connectMCP(t, srv.URL, readTok)
	rRes, _ := rSess.CallTool(ctx, &mcp.CallToolParams{Name: "get_settings"})
	rSettings := decodeStructured[GetSettingsOut](t, rRes)
	if rSettings.Version != 0 {
		t.Fatalf("fresh DB version = %d, want 0", rSettings.Version)
	}
	if rSettings.Values["sell.upi"] != "[configured]" {
		t.Fatalf("read token saw sell.upi = %v, want [configured]", rSettings.Values["sell.upi"])
	}
	if !rSettings.GroupsChecked || len(rSettings.Groups) != 2 || !rSettings.Groups[0].Joined {
		t.Fatalf("groups not joined: %+v", rSettings.Groups)
	}

	sSess := connectMCP(t, srv.URL, settingsTok)
	sRes, _ := sSess.CallTool(ctx, &mcp.CallToolParams{Name: "get_settings"})
	sSettings := decodeStructured[GetSettingsOut](t, sRes)
	if sSettings.Values["sell.upi"] != "alice@okicici" {
		t.Fatalf("settings token saw sell.upi = %v", sSettings.Values["sell.upi"])
	}

	// Sensitive keys (sell.upi and sell.accept_payment_images) rejected without account scope.
	for _, sensitive := range []map[string]any{
		{"sell.upi": "bob@upi"},
		{"sell.accept_payment_images": false},
	} {
		badRes, _ := sSess.CallTool(ctx, &mcp.CallToolParams{
			Name:      "update_settings",
			Arguments: map[string]any{"set": sensitive},
		})
		if got := decodeErrEnvelope(t, badRes); got.Code != ErrCodeInsufficientScope {
			t.Fatalf("sensitive setting %v without account scope: %+v", sensitive, got)
		}
	}

	// Fresh DB CAS: if_version=0 succeeds and bumps to 1, returning full GetSettingsOut.
	okRes, _ := sSess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "update_settings",
		Arguments: map[string]any{"set": map[string]any{"hide_snacks": true}, "if_version": 0},
	})
	upd := decodeStructured[GetSettingsOut](t, okRes)
	if upd.Version != 1 || upd.Values["hide_snacks"] != true || len(upd.Groups) != 2 {
		t.Fatalf("fresh DB CAS update = %+v", upd)
	}

	// Stale if_version=0 fails with CONFLICT_REVISION and current_version=1.
	staleRes, _ := sSess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "update_settings",
		Arguments: map[string]any{"set": map[string]any{"hide_snacks": false}, "if_version": 0},
	})
	staleErr := decodeErrEnvelope(t, staleRes)
	if staleErr.Code != ErrCodeConflictRevision || staleErr.Details["current_version"] != float64(1) {
		t.Fatalf("stale CAS err = %+v", staleErr)
	}

	// Account-scoped token can update sell.groups (auto-clearing sell.group_count).
	aSess := connectMCP(t, srv.URL, acctTok)
	grpRes, _ := aSess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "update_settings",
		Arguments: map[string]any{"set": map[string]any{"sell.groups": []string{"g1@g.us"}}, "if_version": 1},
	})
	grpUpd := decodeStructured[GetSettingsOut](t, grpRes)
	if grpUpd.Version != 2 {
		t.Fatalf("group update version = %d", grpUpd.Version)
	}

	// parse_upi_qr works via qr_base64.
	upiPNG, _ := upi.EncodeQR("upi://pay?pa=charlie@okaxis&pn=Charlie")
	qrRes, _ := sSess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "parse_upi_qr",
		Arguments: map[string]any{"qr_base64": base64.StdEncoding.EncodeToString(upiPNG)},
	})
	parsed := decodeStructured[ParseUPIQROut](t, qrRes)
	if parsed.UPI != "charlie@okaxis" || parsed.PayeeName != "Charlie" {
		t.Fatalf("parse_upi_qr = %+v", parsed)
	}
}

func TestUploadsFriendMealSchedulesAttentionAndCleanup(t *testing.T) {
	ctx := t.Context()
	accounts.CheapHashing()
	st, err := store.Open(filepath.Join(t.TempDir(), "u.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	acc, err := accounts.New(st, strings.Repeat("ab", 32))
	if err != nil {
		t.Fatal(err)
	}
	u1, _ := acc.Add(ctx, "alice", "long enough pw", accounts.Admin)
	u2, _ := acc.Add(ctx, "bob", "long enough pw", accounts.Member)
	readTok, _, _ := acc.CreateTokenWithScopes(ctx, u1.ID, "r", []string{accounts.ScopeRead})
	sellTok, _, _ := acc.CreateTokenWithScopes(ctx, u1.ID, "s", []string{accounts.ScopeRead, accounts.ScopeSell})
	bobSellTok, _, _ := acc.CreateTokenWithScopes(ctx, u2.ID, "bs", []string{accounts.ScopeRead, accounts.ScopeSell})

	cfg := config.Default()
	cfg.Groups = []string{"g1@g.us"}
	cfg.Sell.Groups = []string{"g1@g.us"}
	cfg.MCP.SellTasks = true
	cfg.ApplySaved(nil)

	fake := &fullFakeSell{st: st}
	s := New(cfg, st, nil)
	s.SetAccounts(acc)
	s.SetSellTasks(fake)
	s.BindAccount(u1.ID, &mockDevice{linked: true, conn: true})

	mcpH, _ := s.HTTPHandler("", false)
	upH, _ := s.UploadHandler("", false)
	mux := http.NewServeMux()
	mux.Handle("/mcp", mcpH)
	mux.Handle("/mcp/uploads", upH)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	friendPNG, _ := upi.EncodeQR("MESS-FRIEND-QR-12345")
	evilUPIPNG, _ := upi.EncodeQR("upi://pay?pa=scammer@upi")

	upload := func(tok string, data []byte) (int, UploadMeta) {
		req, _ := http.NewRequest("POST", srv.URL+"/mcp/uploads", bytes.NewReader(data))
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Content-Type", "image/png")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var meta UploadMeta
		body, _ := io.ReadAll(resp.Body)
		_ = json.Unmarshal(body, &meta)
		return resp.StatusCode, meta
	}

	// Read-only token rejected on /mcp/uploads.
	if code, _ := upload(readTok, friendPNG); code != http.StatusForbidden {
		t.Fatalf("read-only upload status = %d, want 403", code)
	}
	// Garbage rejected.
	if code, _ := upload(sellTok, []byte("not-a-png")); code != http.StatusBadRequest {
		t.Fatalf("garbage upload status = %d, want 400", code)
	}
	// Valid upload succeeds; user-binding blocks another user from consuming it.
	code, meta := upload(sellTok, friendPNG)
	if code != http.StatusOK || meta.UploadID == "" {
		t.Fatalf("valid upload: code=%d meta=%+v", code, meta)
	}
	if _, _, err := s.uploads().Consume(u2.ID, meta.UploadID); err == nil {
		t.Fatal("user 2 consumed user 1's upload")
	}

	// Friend meal via qr_upload_id succeeds (single-use).
	sess := connectMCP(t, srv.URL+"/mcp", sellTok)
	fmRes, _ := sess.CallTool(ctx, &mcp.CallToolParams{
		Name: "sell_friend_meal",
		Arguments: map[string]any{
			"date": "2026-11-12", "meal": "dinner", "mess": "kadamba", "diet": "veg",
			"friend": "Priya", "min_price": 40, "max_price": 60, "qr_upload_id": meta.UploadID,
		},
	})
	fmOut := decodeStructured[SellFriendMealOut](t, fmRes)
	if fmOut.Slot == "" || fmOut.ScheduleID == 0 {
		t.Fatalf("sell_friend_meal = %+v", fmOut)
	}
	// Reusing the same upload_id fails with NOT_FOUND.
	reuseRes, _ := sess.CallTool(ctx, &mcp.CallToolParams{
		Name: "sell_friend_meal",
		Arguments: map[string]any{
			"date": "2026-11-12", "meal": "dinner", "mess": "kadamba", "diet": "veg",
			"min_price": 40, "max_price": 60, "qr_upload_id": meta.UploadID,
		},
	})
	if e := decodeErrEnvelope(t, reuseRes); e.Code != ErrCodeNotFound {
		t.Fatalf("reuse upload err = %+v", e)
	}

	// UPI QR uploaded as friend meal is rejected with QR_INVALID.
	_, evilMeta := upload(sellTok, evilUPIPNG)
	evilRes, _ := sess.CallTool(ctx, &mcp.CallToolParams{
		Name: "sell_friend_meal",
		Arguments: map[string]any{
			"date": "2026-11-12", "meal": "dinner", "mess": "kadamba", "diet": "veg",
			"min_price": 40, "max_price": 60, "qr_upload_id": evilMeta.UploadID,
		},
	})
	if e := decodeErrEnvelope(t, evilRes); e.Code != ErrCodeQRInvalid {
		t.Fatalf("UPI QR as friend meal err = %+v", e)
	}
	// Suppress unused bobSellTok check by testing bob's upload works too.
	if bCode, _ := upload(bobSellTok, friendPNG); bCode != http.StatusOK {
		t.Fatalf("bob upload status = %d", bCode)
	}

	// Rollback: when scheduler fails, friend meal row is not left behind.
	fake.failStart = errors.New("boom")
	beforeFMs, _ := st.FriendMeals(ctx, "2026-11-01")
	failRes, _ := sess.CallTool(ctx, &mcp.CallToolParams{
		Name: "sell_friend_meal",
		Arguments: map[string]any{
			"date": "2026-11-12", "meal": "lunch", "mess": "palash",
			"min_price": 40, "max_price": 60, "qr_text": "FRIEND-MEAL-ROLLBACK",
		},
	})
	_ = decodeErrEnvelope(t, failRes)
	afterFMs, _ := st.FriendMeals(ctx, "2026-11-01")
	if len(afterFMs) != len(beforeFMs) {
		t.Fatalf("friend meal not rolled back: before=%d after=%d", len(beforeFMs), len(afterFMs))
	}
	fake.failStart = nil

	// Schedule planning, revision conflict, and cancel while mcp.sell_tasks is OFF.
	planRes, _ := sess.CallTool(ctx, &mcp.CallToolParams{
		Name: "plan_sell_schedule",
		Arguments: map[string]any{
			"date": "2026-11-13", "meal": "lunch", "min_price": 30, "max_price": 50,
		},
	})
	planOut := decodeStructured[PlanScheduleOut](t, planRes)
	if planOut.ScheduleID == 0 || planOut.Revision == 0 {
		t.Fatalf("plan_sell_schedule = %+v", planOut)
	}
	// Editing with id>0 && start_now=true rejected.
	badPlan, _ := sess.CallTool(ctx, &mcp.CallToolParams{
		Name: "plan_sell_schedule",
		Arguments: map[string]any{
			"id": planOut.ScheduleID, "revision": planOut.Revision, "date": "2026-11-13", "meal": "lunch",
			"min_price": 30, "max_price": 50, "start_now": true,
		},
	})
	if e := decodeErrEnvelope(t, badPlan); e.Code != ErrCodeInvalidInput {
		t.Fatalf("id>0 + start_now err = %+v", e)
	}

	// Turn mcp.sell_tasks OFF: cancel_sell_schedule and resolve_attention MUST still work.
	if err := s.SaveSettings(ctx, config.Settings{"mcp.sell_tasks": json.RawMessage(`false`)}, u1.ID); err != nil {
		t.Fatal(err)
	}
	// Stale revision fails with CONFLICT_REVISION and current_revision.
	staleCancel, _ := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "cancel_sell_schedule",
		Arguments: map[string]any{"id": planOut.ScheduleID, "revision": planOut.Revision + 99},
	})
	if e := decodeErrEnvelope(t, staleCancel); e.Code != ErrCodeConflictRevision || e.Details["current_revision"] != float64(planOut.Revision) {
		t.Fatalf("stale cancel err = %+v", e)
	}
	cancelRes, _ := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "cancel_sell_schedule",
		Arguments: map[string]any{"id": planOut.ScheduleID, "revision": planOut.Revision},
	})
	cancelOut := decodeStructured[CancelScheduleOut](t, cancelRes)
	if !cancelOut.Cancelled || !cancelOut.Kept {
		t.Fatalf("cancel_sell_schedule = %+v", cancelOut)
	}
	// Cancelling a friend-slot schedule also records kept=true (store.CancelPlannedSchedule).
	fmCancelRes, _ := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "cancel_sell_schedule",
		Arguments: map[string]any{"id": fmOut.ScheduleID, "revision": 1},
	})
	fmCancelOut := decodeStructured[CancelScheduleOut](t, fmCancelRes)
	if !fmCancelOut.Cancelled || !fmCancelOut.Kept {
		t.Fatalf("cancel friend schedule = %+v", fmCancelOut)
	}

	// get_sales_ledger(past_days: 35) actually returns all 35 past days.
	ledgerRes, _ := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "get_sales_ledger",
		Arguments: map[string]any{"past_days": 35, "include_bill": false, "include_upcoming": false},
	})
	ledgerOut := decodeStructured[SalesState](t, ledgerRes)
	if len(ledgerOut.Days) != 35 {
		t.Fatalf("get_sales_ledger(past_days: 35) returned %d days, want 35", len(ledgerOut.Days))
	}

	// Attention: old refund (>30 days ago) still surfaces and resolves while mcp.sell_tasks is off!
	veryOld := time.Now().AddDate(0, -3, 0)
	oldTid, _ := st.CreateSellTask(ctx, store.SellTask{
		Date: "2026-08-01", Meal: "dinner", UserID: u1.ID, MinPaise: 3000, MaxPaise: 5000,
		CreatedAt: veryOld, EndsAt: veryOld.Add(time.Hour),
	})
	_, _ = st.AddSellTaskBuyer(ctx, oldTid, "919999888877@s.whatsapp.net", "", veryOld)
	_ = st.RefundSellTaskBuyer(ctx, oldTid, "919999888877@s.whatsapp.net", "45.00", "late payment")
	_, _ = st.EndSellTask(ctx, oldTid, store.TaskCancelled, "cancelled", veryOld)

	attRes, _ := sess.CallTool(ctx, &mcp.CallToolParams{Name: "get_attention"})
	att := decodeStructured[AttentionSummary](t, attRes)
	if len(att.Items) != 1 || att.Items[0].Kind != "refund" || att.Items[0].SuggestedAction == "" {
		t.Fatalf("old refund missing from get_attention: %+v", att)
	}
	// Resolving wrong ID returns CONFLICT_REVISION with fresh items.
	badAtt, _ := sess.CallTool(ctx, &mcp.CallToolParams{Name: "resolve_attention", Arguments: map[string]any{"id": "wrong-id"}})
	if e := decodeErrEnvelope(t, badAtt); e.Code != ErrCodeConflictRevision || e.Details["items"] == nil {
		t.Fatalf("stale resolve_attention = %+v", e)
	}
	okAtt, _ := sess.CallTool(ctx, &mcp.CallToolParams{Name: "resolve_attention", Arguments: map[string]any{"id": att.Items[0].ID}})
	okAttOut := decodeStructured[ResolveAttentionOut](t, okAtt)
	if !okAttOut.Resolved {
		t.Fatalf("resolve_attention = %+v", okAttOut)
	}
}

func TestAccountStatusDeviceMessKeyAndAdminFanOut(t *testing.T) {
	ctx := t.Context()
	accounts.CheapHashing()
	dir := t.TempDir()
	rootSt, err := store.Open(filepath.Join(dir, "root.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer rootSt.Close()
	acc, err := accounts.New(rootSt, strings.Repeat("ab", 32))
	if err != nil {
		t.Fatal(err)
	}
	owner, _ := acc.Add(ctx, "owner", "long enough pw", accounts.Admin)
	admin2, _ := acc.Add(ctx, "admin2", "long enough pw", accounts.Admin)
	member, _ := acc.Add(ctx, "member", "long enough pw", accounts.Member)
	waiting, _ := acc.SignUp(ctx, "newbie", "long enough pw", "127.0.0.1")
	_ = acc.RequestApproval(ctx, waiting.ID, true)

	// Open private stores for admin2 and member.
	admin2St, _ := store.OpenPrivate(filepath.Join(dir, "admin2.db"), rootSt)
	defer admin2St.Close()
	memberSt, _ := store.OpenPrivate(filepath.Join(dir, "member.db"), rootSt)
	defer memberSt.Close()

	rootCfg := config.Default()
	rootCfg.ApplySaved(nil)
	rootSrv := New(rootCfg, rootSt, nil)
	rootSrv.SetAccounts(acc)

	admin2Cfg := config.Default()
	admin2Cfg.ApplySaved(nil)
	admin2Dev := &mockDevice{linked: false, conn: false, phone: "+919876543210", code: "PAIR-9999", qr: "data:image/png;base64,AAAA"}
	admin2Srv := New(admin2Cfg, admin2St, nil)
	admin2Srv.Root = rootSrv
	admin2Srv.SetAccounts(acc)
	admin2Srv.BindAccount(admin2.ID, admin2Dev)
	admin2Srv.CheckMessKey = func(_ context.Context, key string) error {
		if key != "valid-key-123" {
			return errors.New("401 unauthorized")
		}
		return nil
	}

	memberCfg := config.Default()
	memberCfg.ApplySaved(nil)
	memberSrv := New(memberCfg, memberSt, nil)
	memberSrv.Root = rootSrv
	memberSrv.SetAccounts(acc)
	memberSrv.BindAccount(member.ID, &mockDevice{linked: true, conn: true})

	rootSrv.ApplySharedSettings = func(shared config.Settings) {
		admin2Srv.ApplyRootShared(ctx, shared)
		memberSrv.ApplyRootShared(ctx, shared)
	}
	servers := map[int64]*Server{owner.ID: rootSrv, admin2.ID: admin2Srv, member.ID: memberSrv}
	rootSrv.AccountServer = func(_ context.Context, id int64) (*Server, error) {
		if s := servers[id]; s != nil {
			return s, nil
		}
		return rootSrv, nil
	}

	readTok, _, _ := acc.CreateTokenWithScopes(ctx, admin2.ID, "r", []string{accounts.ScopeRead})
	acctAdminTok, _, _ := acc.CreateTokenWithScopes(ctx, admin2.ID, "aa", []string{accounts.ScopeRead, accounts.ScopeAccount, accounts.ScopeAdmin})

	h, _ := rootSrv.HTTPHandler("", false)
	srv := httptest.NewServer(h)
	defer srv.Close()

	// get_account_status redacts phone/code/qr for read-only token, exposes them for account token.
	rSess := connectMCP(t, srv.URL, readTok)
	stRes, _ := rSess.CallTool(ctx, &mcp.CallToolParams{Name: "get_account_status"})
	rStatus := decodeStructured[AccountStatusOut](t, stRes)
	if rStatus.WhatsApp.Phone != "" || rStatus.WhatsApp.Code != "" || rStatus.WhatsApp.QR != "" {
		t.Fatalf("read token saw pairing creds: %+v", rStatus.WhatsApp)
	}

	aSess := connectMCP(t, srv.URL, acctAdminTok)
	stRes2, _ := aSess.CallTool(ctx, &mcp.CallToolParams{Name: "get_account_status"})
	aStatus := decodeStructured[AccountStatusOut](t, stRes2)
	if aStatus.WhatsApp.Phone != "+919876543210" || aStatus.WhatsApp.Code != "PAIR-9999" || aStatus.WhatsApp.QR != "data:image/png;base64,AAAA" {
		t.Fatalf("account token whatsapp status = %+v", aStatus.WhatsApp)
	}
	admin2Dev.mu.Lock()
	admin2Dev.qr = ""
	admin2Dev.code = ""
	admin2Dev.mu.Unlock()

	// whatsapp_link QR mode waits for async QR frame and returns ImageContent.
	qrLinkRes, err := aSess.CallTool(ctx, &mcp.CallToolParams{Name: "whatsapp_link", Arguments: map[string]any{"mode": "qr"}})
	if err != nil || qrLinkRes.IsError {
		t.Fatalf("whatsapp_link qr failed: %v %+v", err, qrLinkRes)
	}
	if len(qrLinkRes.Content) < 2 {
		t.Fatalf("expected ImageContent + TextContent, got %d items", len(qrLinkRes.Content))
	}
	if img, ok := qrLinkRes.Content[0].(*mcp.ImageContent); !ok || img.MIMEType != "image/png" || len(img.Data) == 0 {
		t.Fatalf("first content not PNG ImageContent: %T", qrLinkRes.Content[0])
	}

	// whatsapp_unlink preview vs confirm.
	admin2Dev.mu.Lock()
	admin2Dev.pairing = false
	admin2Dev.linked = true
	admin2Dev.mu.Unlock()
	prevRes, _ := aSess.CallTool(ctx, &mcp.CallToolParams{Name: "whatsapp_unlink", Arguments: map[string]any{"confirm": false}})
	prevOut := decodeStructured[WhatsAppUnlinkOut](t, prevRes)
	if prevOut.Unlinked || !prevOut.ConfirmRequired || admin2Dev.unlinked != 0 {
		t.Fatalf("unlink preview mutated state: %+v unlinked=%d", prevOut, admin2Dev.unlinked)
	}
	confRes, _ := aSess.CallTool(ctx, &mcp.CallToolParams{Name: "whatsapp_unlink", Arguments: map[string]any{"confirm": true}})
	confOut := decodeStructured[WhatsAppUnlinkOut](t, confRes)
	if !confOut.Unlinked || admin2Dev.unlinked != 1 {
		t.Fatalf("unlink confirm failed: %+v", confOut)
	}

	// manage_mess_key validates live before storing and never echoes key.
	badKeyRes, _ := aSess.CallTool(ctx, &mcp.CallToolParams{Name: "manage_mess_key", Arguments: map[string]any{"action": "set", "key": "wrong-key"}})
	if e := decodeErrEnvelope(t, badKeyRes); e.Code != ErrCodeMessKeyInvalid {
		t.Fatalf("bad mess key err = %+v", e)
	}
	okKeyRes, _ := aSess.CallTool(ctx, &mcp.CallToolParams{Name: "manage_mess_key", Arguments: map[string]any{"action": "set", "key": "valid-key-123"}})
	okKeyOut := decodeStructured[ManageMessKeyOut](t, okKeyRes)
	if !okKeyOut.MessKeyConfigured {
		t.Fatalf("set mess key = %+v", okKeyOut)
	}
	clrRes, _ := aSess.CallTool(ctx, &mcp.CallToolParams{Name: "manage_mess_key", Arguments: map[string]any{"action": "clear"}})
	clrOut := decodeStructured[ManageMessKeyOut](t, clrRes)
	if clrOut.MessKeyConfigured {
		t.Fatalf("clear mess key = %+v", clrOut)
	}

	// Non-owner admin updating shared settings writes to RootServer and fans out to memberSrv!
	admRes, _ := aSess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "admin_update_settings",
		Arguments: map[string]any{"set": map[string]any{"dedupe.window": 7200}, "if_version": 0},
	})
	admOut := decodeStructured[AdminSettingsOut](t, admRes)
	if admOut.Version != 1 || admOut.Values["dedupe.window"] != float64(7200) {
		t.Fatalf("admin_update_settings = %+v", admOut)
	}
	if memberCfg.Live().Dedupe.Window.Duration != 2*time.Hour {
		t.Fatalf("shared setting did not fan out to non-owner member: got %v, want 2h", memberCfg.Live().Dedupe.Window.Duration)
	}
	// Verify admin2's private DB did NOT store the shared key!
	privSaved, _ := admin2Srv.Settings(ctx)
	if _, ok := privSaved["dedupe.window"]; ok {
		t.Fatalf("shared key leaked into non-owner admin private DB: %v", privSaved)
	}

	// admin_usage(signups) + admin_decide_signup(approve).
	sigRes, _ := aSess.CallTool(ctx, &mcp.CallToolParams{Name: "admin_usage", Arguments: map[string]any{"view": "signups"}})
	sigOut := decodeStructured[AdminUsageOut](t, sigRes)
	if len(sigOut.Signups) != 1 || sigOut.Signups[0].Name != "newbie" {
		t.Fatalf("admin_usage signups = %+v", sigOut)
	}
	decRes, _ := aSess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "admin_decide_signup",
		Arguments: map[string]any{"name": "newbie", "decision": "approve"},
	})
	decOut := decodeStructured[AdminDecideSignupOut](t, decRes)
	if decOut.Status != string(accounts.Active) {
		t.Fatalf("admin_decide_signup = %+v", decOut)
	}

	// admin_set_gala_dinner + admin_insights.
	galaRes, _ := aSess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "admin_set_gala_dinner",
		Arguments: map[string]any{"date": "2026-11-15", "gala": true},
	})
	galaOut := decodeStructured[AdminSetGalaOut](t, galaRes)
	if !slices.Contains(galaOut.GalaDinners, "2026-11-15") {
		t.Fatalf("gala dinner not saved: %+v", galaOut)
	}
	insRes, _ := aSess.CallTool(ctx, &mcp.CallToolParams{Name: "admin_insights"})
	insOut := decodeStructured[AdminInsightsOut](t, insRes)
	if !slices.Contains(insOut.GalaDinners, "2026-11-15") {
		t.Fatalf("admin_insights missing gala dinner: %+v", insOut)
	}

	// Keep portal import used cleanly.
	_ = portal.Registration{}
}

func TestRegCacheLeaderCancelAndForgetGeneration(t *testing.T) {
	rc := NewRegCache(nil)
	started := make(chan struct{})
	release := make(chan struct{})
	var calls int
	var mu sync.Mutex
	rc.ReadRegistrations = func(ctx context.Context, _ int64, _, _ string) ([]portal.Registration, error) {
		mu.Lock()
		calls++
		n := calls
		mu.Unlock()
		if n == 1 {
			close(started)
			<-release
			return []portal.Registration{{Date: "2026-11-01", Meal: "lunch"}}, nil
		}
		return []portal.Registration{{Date: "2026-11-02", Meal: "dinner"}}, nil
	}

	// Leader cancels its ctx; follower must still succeed from the shared fetch.
	leaderCtx, cancelLeader := context.WithCancel(t.Context())
	leaderErrCh := make(chan error, 1)
	go func() {
		_, err := rc.Registrations(leaderCtx, 7, "2026-11-01", "2026-11-02")
		leaderErrCh <- err
	}()
	<-started

	followerResCh := make(chan []portal.Registration, 1)
	followerErrCh := make(chan error, 1)
	go func() {
		rows, err := rc.Registrations(t.Context(), 7, "2026-11-01", "2026-11-02")
		followerResCh <- rows
		followerErrCh <- err
	}()
	time.Sleep(30 * time.Millisecond)
	cancelLeader()
	// Also call Forget while the first call is still in-flight so it must not
	// populate the cache or capture post-Forget callers in its stale flight.
	rc.Forget(7)
	postForgetCh := make(chan []portal.Registration, 1)
	postForgetErrCh := make(chan error, 1)
	go func() {
		rows, err := rc.Registrations(t.Context(), 7, "2026-11-01", "2026-11-02")
		postForgetCh <- rows
		postForgetErrCh <- err
	}()
	// Post-Forget caller finishes immediately with fetch #2 even before fetch #1 releases!
	if err := <-postForgetErrCh; err != nil {
		t.Fatalf("post-Forget in-flight caller err = %v", err)
	}
	if rows := <-postForgetCh; len(rows) != 1 || rows[0].Date != "2026-11-02" {
		t.Fatalf("post-Forget in-flight caller rows = %+v, want fresh 2026-11-02", rows)
	}
	close(release)

	if err := <-leaderErrCh; !errors.Is(err, context.Canceled) {
		t.Fatalf("leader err = %v, want context.Canceled", err)
	}
	if err := <-followerErrCh; err != nil {
		t.Fatalf("follower err = %v, want nil", err)
	}
	if rows := <-followerResCh; len(rows) != 1 || rows[0].Date != "2026-11-01" {
		t.Fatalf("follower rows = %+v", rows)
	}
	// Cache now holds the fresh post-Forget result, not the stale flight #1 result.
	rows2, err := rc.Registrations(t.Context(), 7, "2026-11-01", "2026-11-02")
	if err != nil || len(rows2) != 1 || rows2[0].Date != "2026-11-02" {
		t.Fatalf("cached post-Forget fetch = %+v %v, want fresh 2026-11-02", rows2, err)
	}
}

func TestApplyRootSharedIgnoresOutOfOrderFanOut(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	rootSt, err := store.Open(filepath.Join(dir, "root.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer rootSt.Close()
	memberSt, err := store.OpenPrivate(filepath.Join(dir, "member.db"), rootSt)
	if err != nil {
		t.Fatal(err)
	}
	defer memberSt.Close()

	rootCfg := config.Default()
	rootCfg.ApplySaved(nil)
	rootSrv := New(rootCfg, rootSt, nil)

	memberCfg := config.Default()
	memberCfg.ApplySaved(nil)
	memberSrv := New(memberCfg, memberSt, nil)
	memberSrv.Root = rootSrv

	// Save A commits v1 (2h), then Save B commits v2 (3h).
	staleV1 := config.Settings{"dedupe.window": json.RawMessage(`7200`)}
	newerV2 := config.Settings{"dedupe.window": json.RawMessage(`10800`)}
	if _, err := rootSrv.PatchSettings(ctx, staleV1, nil, config.IsSharedSetting, 1, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := rootSrv.PatchSettings(ctx, newerV2, nil, config.IsSharedSetting, 1, nil); err != nil {
		t.Fatal(err)
	}

	// Simulate out-of-order fan-out: B delivers v2 first, then delayed A delivers stale v1.
	memberSrv.ApplyRootShared(ctx, newerV2)
	memberSrv.ApplyRootShared(ctx, staleV1)

	if got := memberCfg.Live().Dedupe.Window.Duration; got != 3*time.Hour {
		t.Fatalf("out-of-order fan-out rolled back dedupe.window to %v, want 3h", got)
	}
}

func TestAdminUpdateMealTimesVersionCAS(t *testing.T) {
	ctx := t.Context()
	accounts.CheapHashing()
	prevMeals := meals.Shared()
	t.Cleanup(func() { meals.SetShared(prevMeals) })
	meals.SetShared(nil)

	st, err := store.Open(filepath.Join(t.TempDir(), "meals.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	acc, err := accounts.New(st, strings.Repeat("cd", 32))
	if err != nil {
		t.Fatal(err)
	}
	admin, _ := acc.Add(ctx, "admin", "long enough pw", accounts.Admin)
	tok, _, _ := acc.CreateTokenWithScopes(ctx, admin.ID, "a", []string{accounts.ScopeRead, accounts.ScopeAdmin})

	cfg := config.Default()
	cfg.ApplySaved(nil)
	s := New(cfg, st, nil)
	s.SetAccounts(acc)
	h, _ := s.HTTPHandler("", false)
	srv := httptest.NewServer(h)
	defer srv.Close()

	sess := connectMCP(t, srv.URL, tok)
	// First meal-time-only update with if_version=0 succeeds and bumps version to 1.
	res1, _ := sess.CallTool(ctx, &mcp.CallToolParams{
		Name: "admin_update_settings",
		Arguments: map[string]any{
			"meals_times": map[string]any{"lunch": map[string]any{"starts": "12:00", "ends": "14:45"}},
			"if_version":  0,
		},
	})
	out1 := decodeStructured[AdminSettingsOut](t, res1)
	if out1.Version != 1 || out1.MealsTimes["lunch"].Ends != "14:45" {
		t.Fatalf("first meal-time update = %+v", out1)
	}

	// Second concurrent meal-time-only update with stale if_version=0 must fail with CONFLICT_REVISION
	// and preserve the first update's meal window.
	res2, _ := sess.CallTool(ctx, &mcp.CallToolParams{
		Name: "admin_update_settings",
		Arguments: map[string]any{
			"meals_times": map[string]any{"lunch": map[string]any{"starts": "12:15", "ends": "15:00"}},
			"if_version":  0,
		},
	})
	e := decodeErrEnvelope(t, res2)
	if e.Code != ErrCodeConflictRevision || e.Details["current_version"] != float64(1) {
		t.Fatalf("stale meal-time update err = %+v", e)
	}
	if got := meals.Shared()["lunch"].Ends; got != "14:45" {
		t.Fatalf("stale meal-time update overwrote window: got %q, want 14:45", got)
	}
}

func TestUploadInflightLimitAndReadDeadline(t *testing.T) {
	ctx := t.Context()
	accounts.CheapHashing()
	st, err := store.Open(filepath.Join(t.TempDir(), "up.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	acc, err := accounts.New(st, strings.Repeat("ef", 32))
	if err != nil {
		t.Fatal(err)
	}
	u1, _ := acc.Add(ctx, "alice", "long enough pw", accounts.Admin)
	u2, _ := acc.Add(ctx, "bob", "long enough pw", accounts.Member)
	tok1, _, _ := acc.CreateTokenWithScopes(ctx, u1.ID, "s1", []string{accounts.ScopeRead, accounts.ScopeSell})
	tok2, _, _ := acc.CreateTokenWithScopes(ctx, u2.ID, "s2", []string{accounts.ScopeRead, accounts.ScopeSell})

	// Per-user in-flight limit caps one user at maxInflightUploadsPerUser without blocking user 2.
	us := NewUploadStore()
	var held []*uploadReservation
	for i := 0; i < maxInflightUploadsPerUser; i++ {
		r, err := us.Reserve(u1.ID, maxUploadBytes)
		if err != nil {
			t.Fatalf("reserve %d for u1: %v", i, err)
		}
		held = append(held, r)
	}
	if _, err := us.Reserve(u1.ID, maxUploadBytes); !errors.Is(err, errTooManyUserUploads) {
		t.Fatalf("3rd concurrent reserve for u1 = %v, want errTooManyUserUploads", err)
	}
	r2, err := us.Reserve(u2.ID, maxUploadBytes)
	if err != nil {
		t.Fatalf("u2 blocked by u1 in-flight uploads: %v", err)
	}
	r2.Release()
	for _, r := range held {
		r.Release()
	}

	// Real HTTP slow-body upload hits uploadReadTimeout and releases its reservation.
	origTimeout := uploadReadTimeout
	uploadReadTimeout = 150 * time.Millisecond
	t.Cleanup(func() { uploadReadTimeout = origTimeout })

	cfg := config.Default()
	cfg.ApplySaved(nil)
	s := New(cfg, st, nil)
	s.SetAccounts(acc)
	uh, err := s.UploadHandler("", false)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(uh)
	defer srv.Close()

	pr, pw := io.Pipe()
	defer pw.Close()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL, pr)
	req.Header.Set("Authorization", "Bearer "+tok1)
	req.Header.Set("Content-Type", "image/png")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("slow upload request err: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusRequestTimeout {
		t.Fatalf("slow upload status = %d, want 408", resp.StatusCode)
	}

	// After timeout released u1's slot, both u1 and u2 can upload cleanly.
	qrPNG, _ := upi.EncodeQR("MESS-QR-AFTER-TIMEOUT")
	for _, tok := range []string{tok1, tok2} {
		req2, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL, bytes.NewReader(qrPNG))
		req2.Header.Set("Authorization", "Bearer "+tok)
		req2.Header.Set("Content-Type", "image/png")
		r, err := http.DefaultClient.Do(req2)
		if err != nil {
			t.Fatalf("post-timeout upload err: %v", err)
		}
		r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Fatalf("post-timeout upload status = %d, want 200", r.StatusCode)
		}
	}
}

func TestSalesLedgerAndWeeklyRecapSplitPortalRanges(t *testing.T) {
	ctx := t.Context()
	accounts.CheapHashing()
	st, err := store.Open(filepath.Join(t.TempDir(), "ranges.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	acc, err := accounts.New(st, strings.Repeat("12", 32))
	if err != nil {
		t.Fatal(err)
	}
	owner, _ := acc.Add(ctx, "owner", "long enough pw", accounts.Admin)
	readTok, _, _ := acc.CreateTokenWithScopes(ctx, owner.ID, "r", []string{accounts.ScopeRead})

	cfg := config.Default()
	cfg.ApplySaved(nil)
	loc := cfg.Location()

	var mu sync.Mutex
	var calls [][2]string
	s := New(cfg, st, nil)
	s.SetAccounts(acc)
	s.RegCache().ReadRegistrations = func(_ context.Context, _ int64, from, to string) ([]portal.Registration, error) {
		start, err1 := time.Parse(time.DateOnly, from)
		end, err2 := time.Parse(time.DateOnly, to)
		if err1 != nil || err2 != nil || end.Before(start) || end.After(start.AddDate(0, 2, 0)) {
			return nil, errors.New("registration range must be ordered and no longer than two months")
		}
		mu.Lock()
		calls = append(calls, [2]string{from, to})
		mu.Unlock()
		var rows []portal.Registration
		for d := start; !d.After(end); d = d.AddDate(0, 0, 1) {
			rows = append(rows, portal.Registration{
				Date: d.Format(time.DateOnly),
				Meal: "lunch",
				Mess: "kadamba-veg",
			})
		}
		return rows, nil
	}

	h, _ := s.HTTPHandler("", false)
	srv := httptest.NewServer(h)
	defer srv.Close()
	sess := connectMCP(t, srv.URL, readTok)

	// 1. On 2026-03-20, past_days=35 + upcoming_days=28 spans 2026-02-14..2026-04-16 (> 2 months).
	// RegCache must split into <=2-month portal calls and merge all registrations.
	s.SetClock(func() time.Time { return time.Date(2026, 3, 20, 12, 0, 0, 0, loc) })
	ledRes, _ := sess.CallTool(ctx, &mcp.CallToolParams{
		Name: "get_sales_ledger",
		Arguments: map[string]any{
			"past_days":     35,
			"upcoming_days": 28,
			"include_bill":  false,
		},
	})
	led := decodeStructured[SalesState](t, ledRes)
	if led.Portal != "" {
		t.Fatalf("get_sales_ledger portal error = %q", led.Portal)
	}
	if len(led.Days) != 35 || led.Days[0].Date != "2026-02-14" {
		t.Fatalf("days len=%d first=%v, want 35 starting 2026-02-14", len(led.Days), led.Days[0].Date)
	}
	if len(led.Upcoming) != 28 || led.Upcoming[len(led.Upcoming)-1].Date != "2026-04-16" {
		t.Fatalf("upcoming len=%d last=%v, want 28 ending 2026-04-16", len(led.Upcoming), led.Upcoming[len(led.Upcoming)-1].Date)
	}
	// Verify registrations from both chunks populated cells (not "unknown" or "none").
	findLunch := func(d SalesDay) string {
		for _, c := range d.Cells {
			if c.Meal == "lunch" {
				return c.State
			}
		}
		return ""
	}
	if stFeb := findLunch(led.Days[0]); stFeb != "wasted" {
		t.Fatalf("2026-02-14 lunch state = %q, want wasted", stFeb)
	}
	if stApr := findLunch(led.Upcoming[len(led.Upcoming)-1]); stApr != "open" {
		t.Fatalf("2026-04-16 lunch state = %q, want open", stApr)
	}
	mu.Lock()
	gotCalls := append([][2]string(nil), calls...)
	calls = nil
	mu.Unlock()
	wantCalls := [][2]string{{"2026-02-14", "2026-04-14"}, {"2026-04-15", "2026-04-16"}}
	if !slices.Equal(gotCalls, wantCalls) {
		t.Fatalf("portal split calls = %v, want %v", gotCalls, wantCalls)
	}

	// 2. On Wednesday 2026-03-25, default get_weekly_recap returns 4 full completed weeks,
	// and weeks=8 returns 8 full completed weeks (split cleanly within 2-month portal limit).
	s.SetClock(func() time.Time { return time.Date(2026, 3, 25, 12, 0, 0, 0, loc) })
	rec4Res, _ := sess.CallTool(ctx, &mcp.CallToolParams{Name: "get_weekly_recap"})
	rec4 := decodeStructured[WeeklyRecapOut](t, rec4Res)
	if len(rec4.Weeks) != 4 {
		t.Fatalf("default get_weekly_recap returned %d weeks, want 4 (%+v)", len(rec4.Weeks), rec4.Weeks)
	}
	if rec4.Weeks[0].Start != "2026-03-16" || rec4.Weeks[3].Start != "2026-02-23" {
		t.Fatalf("default 4 weeks starts = %q..%q", rec4.Weeks[0].Start, rec4.Weeks[3].Start)
	}

	rec8Res, _ := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "get_weekly_recap",
		Arguments: map[string]any{"weeks": 8},
	})
	rec8 := decodeStructured[WeeklyRecapOut](t, rec8Res)
	if len(rec8.Weeks) != 8 {
		t.Fatalf("get_weekly_recap(weeks=8) returned %d weeks, want 8", len(rec8.Weeks))
	}
	if rec8.Weeks[0].Start != "2026-03-16" || rec8.Weeks[7].Start != "2026-01-26" {
		t.Fatalf("8 weeks starts = %q..%q, want 2026-03-16..2026-01-26", rec8.Weeks[0].Start, rec8.Weeks[7].Start)
	}
	for _, w := range rec8.Weeks {
		if w.Unknown != 0 || w.Wasted != 7 {
			t.Fatalf("week %s has unknown=%d wasted=%d, want unknown=0 wasted=7", w.Start, w.Unknown, w.Wasted)
		}
	}
}
