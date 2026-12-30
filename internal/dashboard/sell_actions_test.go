package dashboard

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	pngenc "image/png"
	"mime/multipart"
	"net/http"
	"testing"
	"time"

	"messwa/internal/accounts"
	"messwa/internal/config"
	"messwa/internal/mcpserver"
	"messwa/internal/store"
)

type operatorCall struct {
	id                int64
	buyer, name, note string
	group             string
	price             int
	muted, sendQR     bool
}
type dashboardOperator struct {
	calls []operatorCall
	tasks []string // start, prices and cancel calls, as text
	// failStart makes Start fail.
	failStart error
	// scheduleAt makes StartOrSchedule schedule for then instead of
	// starting.
	scheduleAt time.Time
}

func (o *dashboardOperator) PlanSchedule(_ context.Context, user, id, revision int64, date, meal string, min, max int, at time.Time, auto, ignoreUnreg bool) (int64, time.Time, error) {
	if o.failStart != nil {
		return 0, time.Time{}, o.failStart
	}
	o.tasks = append(o.tasks, fmt.Sprintf("plan %d %d %d %s %s %d-%d %d %v %v", user, id, revision, date, meal, min, max, at.Unix(), auto, ignoreUnreg))
	return 4, at, nil
}
func (o *dashboardOperator) CancelPlannedSchedule(_ context.Context, id, revision int64) error {
	if o.failStart != nil {
		return o.failStart
	}
	o.tasks = append(o.tasks, fmt.Sprintf("unplan %d %d", id, revision))
	return nil
}

func TestPlannerActionsAPI(t *testing.T) {
	cfg := config.Default()
	cfg.MCP.SellTasks = true
	cfg.Groups = []string{"a@g.us"}
	cfg.Sell.GroupCount = 1
	st := newTestStore(t)
	srv := mcpserver.New(cfg, st, nil)
	op := &dashboardOperator{}
	srv.SetSellTasks(op)
	d := startDashboard(t, cfg, st, srv, NewHub())
	admin, member := d.as(t, accounts.Admin), d.as(t, accounts.Member)
	in := map[string]any{"action": "plan", "id": 4, "revision": 2, "date": "2026-11-16", "meal": "lunch", "min": 30, "max": 60, "at": 1794890700, "autopilot": true}
	if res := member.send(t, "POST", "/api/sell-action", in); res.StatusCode != 403 {
		t.Fatalf("member plan %d", res.StatusCode)
	}
	saved := admin.csrf
	admin.csrf = ""
	if res := admin.send(t, "POST", "/api/sell-action", in); res.StatusCode != 403 {
		t.Fatalf("missing CSRF %d", res.StatusCode)
	}
	admin.csrf = saved
	if res := admin.send(t, "POST", "/api/sell-action", in); res.StatusCode != 200 {
		t.Fatalf("plan %d", res.StatusCode)
	}
	if len(op.tasks) != 1 || op.tasks[0] != fmt.Sprintf("plan %d 4 2 2026-11-16 lunch 30-60 1794890700 true true", admin.user.ID) {
		t.Fatalf("plan arguments %+v", op.tasks)
	}
	in["ignore_unregistered"] = false
	if res := admin.send(t, "POST", "/api/sell-action", in); res.StatusCode != 200 {
		t.Fatalf("plan false %d", res.StatusCode)
	}
	if len(op.tasks) != 2 || op.tasks[1] != fmt.Sprintf("plan %d 4 2 2026-11-16 lunch 30-60 1794890700 true false", admin.user.ID) {
		t.Fatalf("plan false arguments %+v", op.tasks)
	}
	if res := admin.send(t, "POST", "/api/sell-action", map[string]any{"action": "ignore-unregistered", "id": 4, "ignore_unregistered": false}); res.StatusCode != 200 {
		t.Fatalf("ignore-unregistered %d", res.StatusCode)
	}
	if len(op.tasks) != 3 || op.tasks[2] != "ignore-unregistered 4 false" {
		t.Fatalf("ignore-unregistered call %+v", op.tasks)
	}
	if res := admin.send(t, "POST", "/api/sell-action", map[string]any{"action": "ignore-unregistered", "id": 4}); res.StatusCode != 400 {
		t.Fatalf("ignore-unregistered missing bool = %d, want 400", res.StatusCode)
	}
	// Editing an existing schedule without sending ignore_unregistered preserves its stored value.
	now := time.Now()
	savedID, err := st.CreateSellSchedule(t.Context(), store.SellSchedule{
		Date: "2026-11-17", Meal: "dinner", UserID: admin.user.ID,
		MinPaise: 3000, MaxPaise: 6000, StartsAt: now.Add(time.Hour), EndsAt: now.Add(2 * time.Hour),
		CreatedAt: now, IgnoreUnregistered: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res := admin.send(t, "POST", "/api/sell-action", map[string]any{
		"action": "plan", "id": savedID, "revision": 1, "date": "2026-11-17", "meal": "dinner", "min": 35, "max": 65, "at": 1794890700,
	}); res.StatusCode != 200 {
		t.Fatalf("plan preserve false %d", res.StatusCode)
	}
	if got := op.tasks[len(op.tasks)-1]; got != fmt.Sprintf("plan %d %d 1 2026-11-17 dinner 35-65 1794890700 false false", admin.user.ID, savedID) {
		t.Fatalf("plan omitted ignore_unregistered clobbered stored false: %q", got)
	}
	op.failStart = errors.New("schedule changed in another tab")
	if res := admin.send(t, "POST", "/api/sell-action", map[string]any{"action": "unplan", "id": 4, "revision": 2}); res.StatusCode != 409 {
		t.Fatalf("stale cancellation %d", res.StatusCode)
	}
}

func (o *dashboardOperator) StartOrSchedule(ctx context.Context, user int64, date, meal string, min, max int, _ bool) (int64, time.Time, error) {
	if o.scheduleAt.IsZero() {
		id, err := o.Start(ctx, user, date, meal, min, max, "")
		return id, time.Time{}, err
	}
	o.tasks = append(o.tasks, fmt.Sprintf("schedule %d %s %s %d-%d", user, date, meal, min, max))
	return 4, o.scheduleAt, nil
}
func (o *dashboardOperator) StartNow(ctx context.Context, user int64, date, meal string, min, max int, autopilot, _ bool) (int64, time.Time, error) {
	if autopilot {
		o.tasks = append(o.tasks, fmt.Sprintf("autopilot start %d %s %s %d-%d", user, date, meal, min, max))
		return 9, time.Time{}, nil
	}
	id, err := o.Start(ctx, user, date, meal, min, max, "")
	return id, time.Time{}, err
}
func (o *dashboardOperator) SetScheduleAutopilot(_ context.Context, id int64, on bool) error {
	o.tasks = append(o.tasks, fmt.Sprintf("autopilot %d %v", id, on))
	return nil
}
func (o *dashboardOperator) SetScheduleIgnoreUnregistered(_ context.Context, id int64, on bool) error {
	o.tasks = append(o.tasks, fmt.Sprintf("ignore-unregistered %d %v", id, on))
	return nil
}
func (o *dashboardOperator) CancelSchedule(_ context.Context, id int64) error {
	o.tasks = append(o.tasks, fmt.Sprintf("unschedule %d", id))
	return nil
}

func (o *dashboardOperator) Start(_ context.Context, user int64, date, meal string, min, max int, handoff string) (int64, error) {
	if o.failStart != nil {
		return 0, o.failStart
	}
	o.tasks = append(o.tasks, fmt.Sprintf("start %d %s %s %d-%d %q", user, date, meal, min, max, handoff))
	return 9, nil
}
func (o *dashboardOperator) Cancel(_ context.Context, id int64, revoke bool) error {
	o.tasks = append(o.tasks, fmt.Sprintf("cancel %d %v", id, revoke))
	return nil
}
func (o *dashboardOperator) SetPrices(_ context.Context, id int64, min, max int) error {
	o.tasks = append(o.tasks, fmt.Sprintf("prices %d %d-%d", id, min, max))
	return nil
}
func (o *dashboardOperator) MarkSold(_ context.Context, id int64, buyer, name string, price int, note string, sendQR bool) error {
	o.calls = append(o.calls, operatorCall{id: id, buyer: buyer, name: name, price: price, note: note, sendQR: sendQR})
	return nil
}
func (o *dashboardOperator) AddBuyer(_ context.Context, id int64, buyer, name string) error {
	o.calls = append(o.calls, operatorCall{id: id, buyer: buyer, name: name})
	return nil
}
func (o *dashboardOperator) MuteBuyer(_ context.Context, id int64, buyer string, muted bool) error {
	o.calls = append(o.calls, operatorCall{id: id, buyer: buyer, muted: muted})
	return nil
}

func (o *dashboardOperator) ResendOffer(_ context.Context, id int64, group string) error {
	o.calls = append(o.calls, operatorCall{id: id, buyer: "+911111111111", group: group})
	return nil
}

func TestSellActionsAPI(t *testing.T) {
	cfg := config.Default()
	cfg.MCP.SellTasks = true
	st := newTestStore(t)
	srv := mcpserver.New(cfg, st, nil)
	op := &dashboardOperator{}
	srv.SetSellTasks(op)
	d := startDashboard(t, cfg, st, srv, NewHub())
	admin, member := d.as(t, accounts.Admin), d.as(t, accounts.Member)
	for _, action := range []string{"sold", "add", "mute", "unmute", "resend"} {
		in := map[string]any{"action": action, "id": 7, "buyer": "+911111111111", "name": "Friend", "price": 55, "note": "cash", "group": "1@g.us"}
		if res := member.send(t, "POST", "/api/sell-action", in); res.StatusCode != 403 {
			t.Fatalf("member %s = %d", action, res.StatusCode)
		}
		old := admin.csrf
		admin.csrf = ""
		if res := admin.send(t, "POST", "/api/sell-action", in); res.StatusCode != 403 {
			t.Fatalf("no CSRF %s = %d", action, res.StatusCode)
		}
		admin.csrf = old
		if res := admin.send(t, "POST", "/api/sell-action", in); res.StatusCode != 200 {
			t.Fatalf("admin %s = %d", action, res.StatusCode)
		}
	}
	if len(op.calls) != 5 || op.calls[0].price != 55 || op.calls[0].note != "cash" || op.calls[1].name != "Friend" || !op.calls[2].muted || op.calls[3].muted || op.calls[4].group != "1@g.us" {
		t.Fatalf("calls = %+v", op.calls)
	}
	for _, c := range op.calls {
		if c.id != 7 || c.buyer != "+911111111111" {
			t.Fatalf("call = %+v", c)
		}
	}
	if res := admin.send(t, "POST", "/api/sell-action", map[string]any{"action": "sold", "id": 7, "buyer": "+911111111111", "price": 40, "send_qr": true}); res.StatusCode != 200 {
		t.Fatalf("sold with QR = %d", res.StatusCode)
	}
	if c := op.calls[len(op.calls)-1]; !c.sendQR || op.calls[0].sendQR {
		t.Fatalf("send_qr not passed on: %+v", op.calls)
	}
	if res := admin.send(t, "POST", "/api/sell-action", map[string]any{"action": "bad"}); res.StatusCode != 400 {
		t.Fatalf("bad action = %d", res.StatusCode)
	}
	// A start with no groups picked would post nowhere useful.
	cfg.Groups = []string{"a@g.us"}
	if res := admin.send(t, "POST", "/api/sell-action", map[string]any{"action": "start", "date": "2026-11-03", "meal": "dinner", "min": 50, "max": 80}); res.StatusCode != 400 {
		t.Fatalf("start without groups = %d, want 400", res.StatusCode)
	}
	cfg.Sell.GroupCount = 1
	// The ledger starts, reprices and stops tasks as the signed-in user.
	for _, in := range []map[string]any{
		{"action": "start", "date": "2026-11-03", "meal": "dinner", "min": 50, "max": 80},
		{"action": "prices", "id": 9, "min": 45, "max": 75},
		{"action": "cancel", "id": 9},
	} {
		if res := member.send(t, "POST", "/api/sell-action", in); res.StatusCode != 403 {
			t.Fatalf("member %s = %d", in["action"], res.StatusCode)
		}
		res := admin.send(t, "POST", "/api/sell-action", in)
		if res.StatusCode != 200 {
			t.Fatalf("admin %s = %d", in["action"], res.StatusCode)
		}
		if in["action"] == "start" {
			var out struct{ ID int64 }
			json.NewDecoder(res.Body).Decode(&out)
			if out.ID != 9 {
				t.Errorf("start returned task %d", out.ID)
			}
		}
		res.Body.Close()
	}
	want := []string{fmt.Sprintf("start %d 2026-11-03 dinner 50-80 \"\"", admin.user.ID), "prices 9 45-75", "cancel 9 true"}
	if fmt.Sprint(op.tasks) != fmt.Sprint(want) {
		t.Fatalf("task calls %q, want %q", op.tasks, want)
	}

	// A meal that hasn't started is scheduled, unless the click says now.
	op.tasks = nil
	op.scheduleAt = time.Unix(1_800_000_000, 0)
	for _, c := range []struct {
		in     map[string]any
		id, at int64
	}{
		{map[string]any{"action": "start", "date": "2026-11-03", "meal": "dinner", "min": 50, "max": 80}, 4, 1_800_000_000},
		{map[string]any{"action": "start", "date": "2026-11-03", "meal": "dinner", "min": 50, "max": 80, "now": true}, 9, 0},
		{map[string]any{"action": "autopilot", "id": 4, "autopilot": true}, 0, 0},
		{map[string]any{"action": "start", "date": "2026-11-03", "meal": "dinner", "min": 50, "max": 80, "now": true, "autopilot": true}, 9, 0},
		{map[string]any{"action": "unschedule", "id": 4}, 0, 0},
	} {
		if res := member.send(t, "POST", "/api/sell-action", c.in); res.StatusCode != 403 {
			t.Fatalf("member %v = %d", c.in, res.StatusCode)
		}
		res := admin.send(t, "POST", "/api/sell-action", c.in)
		if res.StatusCode != 200 {
			t.Fatalf("admin %v = %d", c.in, res.StatusCode)
		}
		var out struct{ ID, At int64 }
		json.NewDecoder(res.Body).Decode(&out)
		res.Body.Close()
		if out.ID != c.id || out.At != c.at {
			t.Errorf("%v answered %+v, want id %d at %d", c.in, out, c.id, c.at)
		}
	}
	want = []string{fmt.Sprintf("schedule %d 2026-11-03 dinner 50-80", admin.user.ID), fmt.Sprintf("start %d 2026-11-03 dinner 50-80 \"\"", admin.user.ID),
		"autopilot 4 true", fmt.Sprintf("autopilot start %d 2026-11-03 dinner 50-80", admin.user.ID), "unschedule 4"}
	if fmt.Sprint(op.tasks) != fmt.Sprint(want) {
		t.Fatalf("task calls %q, want %q", op.tasks, want)
	}
	op.scheduleAt = time.Time{}

	cfg.MCP.SellTasks = false
	// Live config without saved settings reads the config itself.
	if res := admin.send(t, "POST", "/api/sell-action", map[string]any{"action": "add"}); res.StatusCode != 400 {
		t.Fatalf("disabled = %d", res.StatusCode)
	}
}

func TestFriendSaleAPI(t *testing.T) {
	cfg := config.Default()
	cfg.Groups = []string{"a@g.us"}
	cfg.Sell.GroupCount = 1
	cfg.MCP.SellTasks = true
	st := newTestStore(t)
	srv := mcpserver.New(cfg, st, nil)
	op := &dashboardOperator{}
	srv.SetSellTasks(op)
	d := startDashboard(t, cfg, st, srv, NewHub())
	admin, member := d.as(t, accounts.Admin), d.as(t, accounts.Member)

	var png bytes.Buffer
	if err := pngenc.Encode(&png, image.NewGray(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	post := func(c *testClient, fields map[string]string, qr []byte) *http.Response {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		for k, v := range fields {
			mw.WriteField(k, v)
		}
		if qr != nil {
			fw, _ := mw.CreateFormFile("qr", "qr.png")
			fw.Write(qr)
		}
		mw.Close()
		req, _ := http.NewRequest("POST", d.URL+"/api/friend-sale", &body)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req.Header.Set("Origin", d.URL)
		req.Header.Set("X-CSRF-Token", c.csrf)
		res, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	mess := cfg.Messes[0].Name
	form := map[string]string{"date": "2026-11-13", "meal": "dinner", "mess": mess, "diet": "nonveg", "friend": "Ravi", "extras": "2 omelette, lassi", "min": "50", "max": "80"}
	if res := post(member, form, png.Bytes()); res.StatusCode != 403 {
		t.Fatalf("member = %d", res.StatusCode)
	}
	for name, bad := range map[string]func(map[string]string) ([]byte, map[string]string){
		"no qr":      func(f map[string]string) ([]byte, map[string]string) { return nil, f },
		"not image":  func(f map[string]string) ([]byte, map[string]string) { return []byte("hello"), f },
		"bad mess":   func(f map[string]string) ([]byte, map[string]string) { f["mess"] = "nowhere"; return png.Bytes(), f },
		"bad diet":   func(f map[string]string) ([]byte, map[string]string) { f["diet"] = "vegan"; return png.Bytes(), f },
		"bad prices": func(f map[string]string) ([]byte, map[string]string) { f["min"] = "x"; return png.Bytes(), f },
	} {
		f := map[string]string{}
		for k, v := range form {
			f[k] = v
		}
		qr, f := bad(f)
		if res := post(admin, f, qr); res.StatusCode != 400 {
			t.Errorf("%s = %d", name, res.StatusCode)
		}
	}
	if len(op.tasks) != 0 {
		t.Fatalf("bad forms started tasks: %q", op.tasks)
	}

	res := post(admin, form, png.Bytes())
	if res.StatusCode != 200 {
		t.Fatalf("admin = %d", res.StatusCode)
	}
	var out struct {
		ID   int64
		Slot string
	}
	json.NewDecoder(res.Body).Decode(&out)
	res.Body.Close()
	if out.ID != 9 || out.Slot != "dinner#f1" {
		t.Fatalf("out %+v", out)
	}
	want := fmt.Sprintf("start %d 2026-11-13 dinner#f1 50-80 \"\"", admin.user.ID)
	if len(op.tasks) != 1 || op.tasks[0] != want {
		t.Fatalf("tasks %q, want %q", op.tasks, want)
	}
	m, err := st.FriendMeal(context.Background(), "2026-11-13", "dinner#f1")
	if err != nil || m == nil || m.Mess != mess+"-nonveg" || m.Friend != "Ravi" || len(m.Extras) != 2 || m.Extras[1] != "lassi" || !bytes.Equal(m.QR, png.Bytes()) {
		t.Fatalf("saved %+v %v", m, err)
	}

	// A task that fails to start leaves nothing saved.
	op.failStart = errors.New("meal has already ended")
	if res := post(admin, form, png.Bytes()); res.StatusCode != 400 {
		t.Fatalf("failed start = %d", res.StatusCode)
	}
	if m, _ := st.FriendMeal(context.Background(), "2026-11-13", "dinner#f2"); m != nil {
		t.Fatal("a friend's meal stayed saved after its task failed to start")
	}
}

func TestPlainSellErr(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"no sell task 42", "that sale wasn't found"},
		{"sell task 42 is not active", "this sale is no longer active"},
		{"sell task 42 is sold, not active", "this sale is no longer active"},
		{"sell tasks are turned off; an admin can turn them on in the dashboard's settings", "selling is turned off; an admin can turn it on in Settings"},
		{"sell tasks are turned off in settings", "selling is turned off; an admin can turn it on in Settings"},
		{"a sell task for this meal is already running", "this meal is already on sale"},
		{"sell schedule 7 is not waiting; it may have started already", "this scheduled sale is no longer waiting; it may have started already"},
		{"could not record your sale: sell task 42 is sold", "this sale has already ended"},
		{"price must be between 1 and 10000 rupees", "price must be between 1 and 10000 rupees"},
	}
	for _, tc := range cases {
		if got := plainSellErr(errors.New(tc.in)); got != tc.want {
			t.Errorf("plainSellErr(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
