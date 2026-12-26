package dashboard

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/hkdf"

	"messwa/internal/accounts"
	"messwa/internal/config"
	"messwa/internal/mcpserver"
	"messwa/internal/store"
	"messwa/internal/webpush"
)

func testSubKeys(t *testing.T) (p256dh, auth string) {
	t.Helper()
	_, p256dh, _, auth = testSubKeyMaterial(t)
	return p256dh, auth
}

func testSubKeyMaterial(t *testing.T) (priv *ecdh.PrivateKey, p256dh string, rawAuth []byte, auth string) {
	t.Helper()
	var err error
	priv, err = ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	rawAuth = make([]byte, 16)
	if _, err := rand.Read(rawAuth); err != nil {
		t.Fatal(err)
	}
	return priv,
		base64.RawURLEncoding.EncodeToString(priv.PublicKey().Bytes()),
		rawAuth,
		base64.RawURLEncoding.EncodeToString(rawAuth)
}

func decryptPushBody(t *testing.T, priv *ecdh.PrivateKey, auth, body []byte) []byte {
	t.Helper()
	salt := body[:16]
	_ = binary.BigEndian.Uint32(body[16:20])
	idLen := int(body[20])
	senderPubBytes := body[21 : 21+idLen]
	senderPub, err := ecdh.P256().NewPublicKey(senderPubBytes)
	if err != nil {
		t.Fatal(err)
	}
	shared, err := priv.ECDH(senderPub)
	if err != nil {
		t.Fatal(err)
	}
	info := append([]byte("WebPush: info\x00"), priv.PublicKey().Bytes()...)
	info = append(info, senderPubBytes...)
	ikm := make([]byte, 32)
	io.ReadFull(hkdf.New(sha256.New, shared, auth, info), ikm)
	cek := make([]byte, 16)
	io.ReadFull(hkdf.New(sha256.New, ikm, salt, []byte("Content-Encoding: aes128gcm\x00")), cek)
	nonce := make([]byte, 12)
	io.ReadFull(hkdf.New(sha256.New, ikm, salt, []byte("Content-Encoding: nonce\x00")), nonce)
	block, _ := aes.NewCipher(cek)
	gcm, _ := cipher.NewGCM(block)
	plain, err := gcm.Open(nil, nonce, body[21+idLen:], nil)
	if err != nil {
		t.Fatal(err)
	}
	plain = []byte(strings.TrimRight(string(plain), "\x00"))
	return plain[:len(plain)-1]
}

func TestPushAuthAndCSRF(t *testing.T) {
	cfg := config.Default()
	st := newTestStore(t)
	d := startDashboard(t, cfg, st, mcpserver.New(cfg, st, nil), NewHub())

	// Anonymous requests are rejected with 401 and Cache-Control: no-store.
	anon := &http.Client{}
	for _, tc := range []struct{ method, path string }{
		{"GET", "/api/push"},
		{"POST", "/api/push"},
		{"DELETE", "/api/push"},
		{"POST", "/api/push/check"},
		{"POST", "/api/push/test"},
	} {
		req, _ := http.NewRequest(tc.method, d.URL+tc.path, strings.NewReader(`{}`))
		if tc.method != "GET" {
			req.Header.Set("Origin", d.URL)
		}
		res, err := anon.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusUnauthorized {
			t.Errorf("anon %s %s: %d, want 401", tc.method, tc.path, res.StatusCode)
		}
		if cc := res.Header.Get("Cache-Control"); cc != "no-store" {
			t.Errorf("anon %s %s Cache-Control = %q, want no-store", tc.method, tc.path, cc)
		}
	}

	// Unapproved (pending) account gets 403.
	jar, _ := cookiejar.New(nil)
	pending := &testClient{Client: &http.Client{Jar: jar}, d: d}
	res := pending.send(t, "POST", "/api/signup", map[string]string{"name": "pendinguser", "password": "password"})
	var me struct{ CSRF string }
	json.NewDecoder(res.Body).Decode(&me)
	res.Body.Close()
	pending.csrf = me.CSRF
	if r := pending.get(t, "/api/push", nil); r.StatusCode != http.StatusForbidden {
		t.Errorf("pending GET /api/push: %d, want 403", r.StatusCode)
	}
	res = pending.send(t, "POST", "/api/push/check", map[string]string{"endpoint": "https://fcm.googleapis.com/fcm/send/pending"})
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Errorf("pending POST /api/push/check: %d, want 403", res.StatusCode)
	}

	// Mutating endpoints enforce CSRF token and same-origin.
	member := d.as(t, accounts.Member)
	csrf := member.csrf
	for _, tc := range []struct{ method, path string }{
		{"POST", "/api/push"},
		{"DELETE", "/api/push"},
		{"POST", "/api/push/check"},
		{"POST", "/api/push/test"},
	} {
		member.csrf = ""
		res := member.send(t, tc.method, tc.path, map[string]any{})
		res.Body.Close()
		if res.StatusCode != http.StatusForbidden {
			t.Errorf("missing CSRF %s %s: %d, want 403", tc.method, tc.path, res.StatusCode)
		}
		member.csrf = csrf

		req, _ := http.NewRequest(tc.method, d.URL+tc.path, strings.NewReader(`{}`))
		req.Header.Set("Origin", "https://evil.example")
		req.Header.Set("X-CSRF-Token", csrf)
		res, err := member.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusForbidden {
			t.Errorf("cross-origin %s %s: %d, want 403", tc.method, tc.path, res.StatusCode)
		}
	}
}

func TestValidatePushEndpoint(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		ok   bool
	}{
		{"fcm", "https://fcm.googleapis.com/fcm/send/abc", true},
		{"fcm explicit 443", "https://fcm.googleapis.com:443/fcm/send/abc", true},
		{"fcm uppercase", "https://FCM.GOOGLEAPIS.COM/fcm/send/abc", true},
		{"android googleapis", "https://android.googleapis.com/gcm/send/abc", true},
		{"mozilla updates", "https://updates.push.services.mozilla.com/wpush/v2/abc", true},
		{"mozilla subdomain", "https://autopush.push.services.mozilla.com/wpush/v2/abc", true},
		{"apple web push", "https://web.push.apple.com/Q123", true},
		{"apple subdomain", "https://api.push.apple.com/3/device/abc", true},
		{"windows notify", "https://wns2-bl2p.notify.windows.com/w/?token=abc", true},
		{"windows wns", "https://db5.wns.windows.com/w/?token=abc", true},
		{"chrome jmt fcm", "https://jmt17.google.com/fcm/send/abc:APA91b", true},
		{"google host off the fcm path", "https://jmt17.google.com/search?q=x", false},
		{"bare google.com fcm path", "https://google.com/fcm/send/abc", false},
		{"google suffix trick", "https://jmt17.google.com.evil.test/fcm/send/abc", false},
		{"google encoded path trick", "https://jmt17.google.com/%2Ffcm/send/abc", false},
		{"google dotdot traversal", "https://jmt17.google.com/fcm/../search", false},
		{"google dot segment", "https://jmt17.google.com/fcm/./send/abc", false},
		{"google encoded dotdot", "https://jmt17.google.com/fcm/%2e%2e/search", false},
		{"google encoded dotdot upper", "https://jmt17.google.com/fcm/%2E%2E/search", false},
		{"google encoded slash in path", "https://jmt17.google.com/fcm/send%2fabc", false},
		{"google double slash", "https://jmt17.google.com/fcm//send/abc", false},
		{"google trailing slash on fcm", "https://jmt17.google.com/fcm/", false},
		{"google trailing slash on fcm send", "https://jmt17.google.com/fcm/send/", false},

		// SSRF and malformed tricks.
		{"empty", "", false},
		{"http scheme", "http://fcm.googleapis.com/fcm/send/abc", false},
		{"arbitrary googleapis subdomain", "https://www.googleapis.com/storage/v1/b", false},
		{"fcm subdomain", "https://sub.fcm.googleapis.com/fcm/send/abc", false},
		{"fcm dotdot segment", "https://fcm.googleapis.com/fcm/../other", false},
		{"fcm dot segment", "https://fcm.googleapis.com/fcm/./send/abc", false},
		{"fcm encoded dot", "https://fcm.googleapis.com/fcm/%2e%2e/other", false},
		{"fcm encoded slash", "https://fcm.googleapis.com/fcm/send%2fother", false},
		{"apple dot segment", "https://web.push.apple.com/./Q123", false},
		{"mozilla dotdot segment", "https://updates.push.services.mozilla.com/wpush/../secret", false},
		{"wns dotdot segment", "https://wns2-bl2p.notify.windows.com/w/../x/", false},
		{"backslash in path", "https://fcm.googleapis.com/fcm/send\\abc", false},
		{"encoded backslash", "https://fcm.googleapis.com/fcm/send%5cabc", false},
		{"suffix trick", "https://fcm.googleapis.com.evil.test/", false},
		{"query trick", "https://evil.test/?x=fcm.googleapis.com", false},
		{"userinfo trick", "https://user@fcm.googleapis.com/", false},
		{"empty userinfo trick", "https://@fcm.googleapis.com/", false},
		{"non-443 port", "https://fcm.googleapis.com:8443/", false},
		{"trailing colon port", "https://fcm.googleapis.com:/fcm/send/abc", false},
		{"bare mozilla suffix", "https://push.services.mozilla.com/wpush/v2/abc", false},
		{"bare apple suffix", "https://push.apple.com/abc", false},
		{"no dot apple trick", "https://evilpush.apple.com/abc", false},
		{"double dot apple trick", "https://a..push.apple.com/abc", false},
		{"bare windows notify suffix", "https://notify.windows.com/abc", false},
		{"bare windows wns suffix", "https://wns.windows.com/abc", false},
		{"loopback ip", "https://127.0.0.1/push", false},
		{"private ip", "https://169.254.169.254/latest/meta-data/", false},
		{"whitespace", "https://fcm.googleapis.com/fcm/send/a b", false},
		{"opaque url", "https:fcm.googleapis.com/abc", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := validatePushEndpoint(tc.raw)
			if tc.ok && err != nil {
				t.Fatalf("validatePushEndpoint(%q) unexpected error: %v", tc.raw, err)
			}
			if !tc.ok && err == nil {
				t.Fatalf("validatePushEndpoint(%q) = %q, want error", tc.raw, got)
			}
		})
	}
}

func TestPushValidation(t *testing.T) {
	cfg := config.Default()
	st := newTestStore(t)
	d := startDashboard(t, cfg, st, mcpserver.New(cfg, st, nil), NewHub())
	c := d.as(t, accounts.Member)

	p256, auth := testSubKeys(t)
	badPoint := make([]byte, 65)
	badPoint[0] = 0x04
	badPoint64 := base64.RawURLEncoding.EncodeToString(badPoint)
	shortKey := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	shortAuth := base64.RawURLEncoding.EncodeToString(make([]byte, 15))
	longAuth := base64.RawURLEncoding.EncodeToString(make([]byte, 17))
	validEP := "https://fcm.googleapis.com/fcm/send/test-1"
	cases := map[string]struct {
		body    any
		wantErr string
	}{
		"empty endpoint":  {map[string]any{"endpoint": "", "keys": map[string]string{"p256dh": p256, "auth": auth}}, "Endpoint is required"},
		"http endpoint":   {map[string]any{"endpoint": "http://fcm.googleapis.com/1", "keys": map[string]string{"p256dh": p256, "auth": auth}}, "Endpoint must be a push service URL"},
		"unknown host":    {map[string]any{"endpoint": "https://push.example/1", "keys": map[string]string{"p256dh": p256, "auth": auth}}, "Endpoint must be a push service URL"},
		"ssrf suffix":     {map[string]any{"endpoint": "https://fcm.googleapis.com.evil.test/", "keys": map[string]string{"p256dh": p256, "auth": auth}}, "Endpoint must be a push service URL"},
		"ssrf port":       {map[string]any{"endpoint": "https://fcm.googleapis.com:8443/", "keys": map[string]string{"p256dh": p256, "auth": auth}}, "Endpoint must be a push service URL"},
		"ssrf userinfo":   {map[string]any{"endpoint": "https://user@fcm.googleapis.com/", "keys": map[string]string{"p256dh": p256, "auth": auth}}, "Endpoint must be a push service URL"},
		"missing host":    {map[string]any{"endpoint": "https:///path", "keys": map[string]string{"p256dh": p256, "auth": auth}}, "Endpoint must be a push service URL"},
		"long endpoint":   {map[string]any{"endpoint": "https://fcm.googleapis.com/" + strings.Repeat("a", maxPushEndpoint), "keys": map[string]string{"p256dh": p256, "auth": auth}}, "Endpoint is too long"},
		"empty p256dh":    {map[string]any{"endpoint": validEP, "keys": map[string]string{"p256dh": "", "auth": auth}}, "Push subscription keys are required"},
		"empty auth":      {map[string]any{"endpoint": validEP, "keys": map[string]string{"p256dh": p256, "auth": ""}}, "Push subscription keys are required"},
		"long p256dh":     {map[string]any{"endpoint": validEP, "keys": map[string]string{"p256dh": strings.Repeat("x", maxPushKey+1), "auth": auth}}, "Invalid push subscription keys"},
		"long auth":       {map[string]any{"endpoint": validEP, "keys": map[string]string{"p256dh": p256, "auth": strings.Repeat("x", maxPushKey+1)}}, "Invalid push subscription keys"},
		"whitespace keys": {map[string]any{"endpoint": validEP, "keys": map[string]string{"p256dh": "a b", "auth": auth}}, "Invalid push subscription keys"},
		"bad b64 p256dh":  {map[string]any{"endpoint": validEP, "keys": map[string]string{"p256dh": "!!!not-base64!!!", "auth": auth}}, "Invalid push subscription keys"},
		"short p256dh":    {map[string]any{"endpoint": validEP, "keys": map[string]string{"p256dh": shortKey, "auth": auth}}, "Invalid push subscription keys"},
		"off-curve p256":  {map[string]any{"endpoint": validEP, "keys": map[string]string{"p256dh": badPoint64, "auth": auth}}, "Invalid push subscription keys"},
		"short auth":      {map[string]any{"endpoint": validEP, "keys": map[string]string{"p256dh": p256, "auth": shortAuth}}, "Invalid push subscription keys"},
		"long auth bytes": {map[string]any{"endpoint": validEP, "keys": map[string]string{"p256dh": p256, "auth": longAuth}}, "Invalid push subscription keys"},
		"bad b64 auth":    {map[string]any{"endpoint": validEP, "keys": map[string]string{"p256dh": p256, "auth": "!!!"}}, "Invalid push subscription keys"},
	}
	for name, tc := range cases {
		res := c.send(t, "POST", "/api/push", tc.body)
		var errResp map[string]string
		json.NewDecoder(res.Body).Decode(&errResp)
		res.Body.Close()
		if res.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: got %d, want 400", name, res.StatusCode)
		}
		if errResp["error"] != tc.wantErr {
			t.Errorf("%s: error = %q, want %q", name, errResp["error"], tc.wantErr)
		}
		if cc := res.Header.Get("Cache-Control"); cc != "no-store" {
			t.Errorf("%s: Cache-Control = %q, want no-store", name, cc)
		}
	}

	// Padded base64url keys are accepted and normalized.
	p256Padded := p256 + strings.Repeat("=", (4-len(p256)%4)%4)
	authPadded := auth + strings.Repeat("=", (4-len(auth)%4)%4)
	res := c.send(t, "POST", "/api/push", map[string]any{
		"endpoint": validEP,
		"keys":     map[string]string{"p256dh": p256Padded, "auth": authPadded},
	})
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("padded base64url keys rejected: %d", res.StatusCode)
	}

	res = c.send(t, "DELETE", "/api/push", map[string]string{"endpoint": ""})
	var delErr map[string]string
	json.NewDecoder(res.Body).Decode(&delErr)
	res.Body.Close()
	if res.StatusCode != http.StatusBadRequest || delErr["error"] != "Endpoint is required" {
		t.Errorf("DELETE empty endpoint: %d %v, want 400 Endpoint is required", res.StatusCode, delErr)
	}
}

func TestPushLifecycleAndUserScoping(t *testing.T) {
	cfg := config.Default()
	st := newTestStore(t)
	d := startDashboard(t, cfg, st, mcpserver.New(cfg, st, nil), NewHub())
	u1 := d.as(t, accounts.Member)
	u2 := d.as(t, accounts.Admin)

	var state pushStateResp
	res := u1.get(t, "/api/push", &state)
	if res.StatusCode != 200 || res.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("GET /api/push: %d %q", res.StatusCode, res.Header.Get("Cache-Control"))
	}
	if state.Devices != 0 || state.Key == "" || strings.Contains(state.Key, "=") {
		t.Fatalf("bad initial push state: %+v", state)
	}
	if b, err := base64.RawURLEncoding.DecodeString(state.Key); err != nil || len(b) != 65 {
		t.Fatalf("VAPID public key invalid: len=%d err=%v", len(b), err)
	}

	// Register subscription for u1 with a custom User-Agent.
	p256, auth := testSubKeys(t)
	ep := "https://fcm.googleapis.com/fcm/send/shared-device"
	req, _ := http.NewRequest("POST", d.URL+"/api/push", strings.NewReader(`{"endpoint":"`+ep+`","keys":{"p256dh":"`+p256+`","auth":"`+auth+`"}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", d.URL)
	req.Header.Set("X-CSRF-Token", u1.csrf)
	req.Header.Set("User-Agent", "MesswaBrowser/1.0")
	res, err := u1.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var dev pushDevicesResp
	json.NewDecoder(res.Body).Decode(&dev)
	res.Body.Close()
	if res.StatusCode != 200 || dev.Devices != 1 || res.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("POST /api/push: %d %+v cc=%q", res.StatusCode, dev, res.Header.Get("Cache-Control"))
	}
	subs, _ := st.PushSubscriptions(context.Background(), u1.user.ID)
	if len(subs) != 1 || subs[0].UserAgent != "MesswaBrowser/1.0" {
		t.Fatalf("stored sub = %+v", subs)
	}

	// u2 cannot delete u1's endpoint.
	res = u2.send(t, "DELETE", "/api/push", map[string]string{"endpoint": ep})
	json.NewDecoder(res.Body).Decode(&dev)
	res.Body.Close()
	if res.StatusCode != 200 || dev.Devices != 0 {
		t.Fatalf("u2 delete: %d %+v", res.StatusCode, dev)
	}
	u1.get(t, "/api/push", &state)
	if state.Devices != 1 {
		t.Fatalf("u2 deleted u1's subscription: u1 devices=%d", state.Devices)
	}

	// u2 re-subscribing the same endpoint moves ownership from u1 to u2 (one row, one owner).
	res = u2.send(t, "POST", "/api/push", map[string]any{
		"endpoint": ep,
		"keys":     map[string]string{"p256dh": p256, "auth": auth},
	})
	json.NewDecoder(res.Body).Decode(&dev)
	res.Body.Close()
	if res.StatusCode != 200 || dev.Devices != 1 {
		t.Fatalf("u2 claim: %d %+v", res.StatusCode, dev)
	}
	u1.get(t, "/api/push", &state)
	if state.Devices != 0 {
		t.Fatalf("u1 still has moved device: %d", state.Devices)
	}
	u1Subs, err := st.PushSubscriptions(context.Background(), u1.user.ID)
	if err != nil || len(u1Subs) != 0 {
		t.Fatalf("u1 subs after move = %+v, %v; want empty", u1Subs, err)
	}
	u2Subs, err := st.PushSubscriptions(context.Background(), u2.user.ID)
	if err != nil || len(u2Subs) != 1 || u2Subs[0].Endpoint != ep || u2Subs[0].UserID != u2.user.ID {
		t.Fatalf("u2 subs after move = %+v, %v; want single sub owned by u2", u2Subs, err)
	}

	// u2 deletes their own endpoint.
	res = u2.send(t, "DELETE", "/api/push", map[string]string{"endpoint": ep})
	json.NewDecoder(res.Body).Decode(&dev)
	res.Body.Close()
	if res.StatusCode != 200 || dev.Devices != 0 || res.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("u2 delete own: %d %+v cc=%q", res.StatusCode, dev, res.Header.Get("Cache-Control"))
	}
}

func TestPushTestEndpoint(t *testing.T) {
	cfg := config.Default()
	st := newTestStore(t)
	ms := mcpserver.New(cfg, st, nil)

	// Create one failed sell task so the admin has 1 open attention item.
	now := time.Now()
	taskID, err := st.CreateSellTask(context.Background(), store.SellTask{
		Date:      now.Format("2006-01-02"),
		Meal:      "lunch",
		MinPaise:  1000,
		MaxPaise:  4000,
		CreatedAt: now,
		EndsAt:    now.Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.EndSellTask(context.Background(), taskID, store.TaskFailed, "no groups", now); err != nil {
		t.Fatal(err)
	}

	var (
		mu     sync.Mutex
		hits   = map[string]int{}
		okBody []byte
	)
	pushSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		hits[r.URL.Path]++
		if r.URL.Path == "/ok" {
			okBody = b
		}
		mu.Unlock()
		if r.URL.Path == "/gone" {
			w.WriteHeader(http.StatusGone)
			return
		}
		w.WriteHeader(http.StatusCreated)
	}))
	defer pushSrv.Close()

	savedClient := pushHTTPClient
	pushHTTPClient = pushSrv.Client()
	t.Cleanup(func() { pushHTTPClient = savedClient })

	pushSrvURL, err := url.Parse(pushSrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	savedAllowHost := allowPushHost
	allowPushHost = func(hostPort string) bool { return hostPort == pushSrvURL.Host }
	t.Cleanup(func() { allowPushHost = savedAllowHost })

	d := startDashboard(t, cfg, st, ms, NewHub())
	admin := d.as(t, accounts.Admin)

	// With no devices, POST /api/push/test returns a JSON error.
	res := admin.send(t, "POST", "/api/push/test", nil)
	var errResp map[string]string
	json.NewDecoder(res.Body).Decode(&errResp)
	res.Body.Close()
	if res.StatusCode != http.StatusBadRequest || errResp["error"] != "No devices have push turned on" || res.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("test push without devices: %d %v cc=%q", res.StatusCode, errResp, res.Header.Get("Cache-Control"))
	}

	// Register two HTTPS devices: one succeeds (201), one is gone (410).
	okPriv, okP256, okRawAuth, okAuth := testSubKeyMaterial(t)
	goneP256, goneAuth := testSubKeys(t)
	for _, sub := range []struct{ path, p256, auth string }{
		{"/ok", okP256, okAuth},
		{"/gone", goneP256, goneAuth},
	} {
		res = admin.send(t, "POST", "/api/push", map[string]any{
			"endpoint": pushSrv.URL + sub.path,
			"keys":     map[string]string{"p256dh": sub.p256, "auth": sub.auth},
		})
		res.Body.Close()
		if res.StatusCode != 200 {
			t.Fatalf("subscribe %s: %d", sub.path, res.StatusCode)
		}
	}

	res = admin.send(t, "POST", "/api/push/test", nil)
	var testResp pushTestResp
	json.NewDecoder(res.Body).Decode(&testResp)
	res.Body.Close()
	if res.StatusCode != 200 || testResp.Sent != 1 || testResp.Pruned != 1 || res.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("POST /api/push/test = %d %+v cc=%q", res.StatusCode, testResp, res.Header.Get("Cache-Control"))
	}

	// Verify decrypted test payload matches the required contract including badge.
	mu.Lock()
	gotBody := okBody
	okHits, goneHits := hits["/ok"], hits["/gone"]
	mu.Unlock()
	if okHits != 1 || goneHits != 1 {
		t.Fatalf("push hits: ok=%d gone=%d", okHits, goneHits)
	}
	plain := decryptPushBody(t, okPriv, okRawAuth, gotBody)
	var gotMsg webpush.Message
	if err := json.Unmarshal(plain, &gotMsg); err != nil {
		t.Fatalf("decode test payload %q: %v", plain, err)
	}
	wantMsg := webpush.Message{
		Title: "Test alert",
		Body:  "Push works on this device.",
		Tag:   "messwa-test",
		URL:   "settings.html#notify",
		Badge: 1,
		ID:    "test",
	}
	if gotMsg != wantMsg {
		t.Fatalf("test push payload = %+v, want %+v", gotMsg, wantMsg)
	}

	// /gone was pruned so only 1 device remains.
	var state pushStateResp
	admin.get(t, "/api/push", &state)
	if state.Devices != 1 {
		t.Fatalf("devices after prune = %d, want 1", state.Devices)
	}
}

func TestPushMultiAccountSharedVAPIDAndBrowser(t *testing.T) {
	accounts.CheapHashing()
	dir := t.TempDir()
	cfg := config.Default()
	root, err := store.Open(filepath.Join(dir, "root.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	acc, err := accounts.New(root, testSecret)
	if err != nil {
		t.Fatal(err)
	}
	rootSrv := mcpserver.New(cfg, root, nil)
	rootSrv.SetAccounts(acc)
	servers := map[int64]*mcpserver.Server{}
	lookup := func(_ context.Context, id int64) (*mcpserver.Server, error) { return servers[id], nil }
	d := &testDash{acc: acc}
	d.Server = httptest.NewServer(AccountHandler(cfg, rootSrv, NewHub(), acc, lookup, false))
	defer d.Close()

	admin := d.as(t, accounts.Admin)
	member := d.as(t, accounts.Member)
	for _, client := range []*testClient{admin, member} {
		st, err := store.OpenPrivate(filepath.Join(dir, client.user.Name+".db"), root)
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		srv := mcpserver.New(config.Default(), st, nil)
		srv.SetAccounts(acc)
		srv.BindAccount(client.user.ID, &testDevice{name: client.user.Name})
		servers[client.user.ID] = srv
	}

	var sAdmin, sMember pushStateResp
	admin.get(t, "/api/push", &sAdmin)
	member.get(t, "/api/push", &sMember)
	if sAdmin.Key == "" || sAdmin.Key != sMember.Key {
		t.Fatalf("VAPID keys differ across accounts: admin=%q member=%q", sAdmin.Key, sMember.Key)
	}

	p256, auth := testSubKeys(t)
	ep := "https://fcm.googleapis.com/fcm/send/multi-account-browser"
	res := admin.send(t, "POST", "/api/push", map[string]any{
		"endpoint": ep,
		"keys":     map[string]string{"p256dh": p256, "auth": auth},
	})
	res.Body.Close()
	res = member.send(t, "POST", "/api/push", map[string]any{
		"endpoint": ep,
		"keys":     map[string]string{"p256dh": p256, "auth": auth},
	})
	res.Body.Close()

	admin.get(t, "/api/push", &sAdmin)
	member.get(t, "/api/push", &sMember)
	if sAdmin.Devices != 0 || sMember.Devices != 1 {
		t.Fatalf("shared browser switch across accounts: admin=%d member=%d", sAdmin.Devices, sMember.Devices)
	}
}

func TestPushTestHidesUpstreamBody(t *testing.T) {
	cfg := config.Default()
	st := newTestStore(t)
	ms := mcpserver.New(cfg, st, nil)

	pushSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "secret-upstream-token-xyz", http.StatusBadGateway)
	}))
	defer pushSrv.Close()

	savedClient := pushHTTPClient
	pushHTTPClient = pushSrv.Client()
	t.Cleanup(func() { pushHTTPClient = savedClient })

	pushSrvURL, _ := url.Parse(pushSrv.URL)
	savedAllowHost := allowPushHost
	allowPushHost = func(hostPort string) bool { return hostPort == pushSrvURL.Host }
	t.Cleanup(func() { allowPushHost = savedAllowHost })

	d := startDashboard(t, cfg, st, ms, NewHub())
	member := d.as(t, accounts.Member)
	p256, auth := testSubKeys(t)
	res := member.send(t, "POST", "/api/push", map[string]any{
		"endpoint": pushSrv.URL + "/fail",
		"keys":     map[string]string{"p256dh": p256, "auth": auth},
	})
	res.Body.Close()

	res = member.send(t, "POST", "/api/push/test", nil)
	raw, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502; body=%s", res.StatusCode, raw)
	}
	if strings.Contains(string(raw), "secret-upstream-token-xyz") {
		t.Fatalf("upstream response body leaked to browser: %s", raw)
	}
	var errResp map[string]string
	json.Unmarshal(raw, &errResp)
	if errResp["error"] != "Couldn't reach the push service" {
		t.Fatalf("error = %q, want generic message", errResp["error"])
	}
}

func TestPushNilStoreGuard(t *testing.T) {
	cfg := config.Default()
	// Configure VAPID keys so webpush.New would otherwise succeed with a nil store.
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Push.VAPIDPublic = base64.RawURLEncoding.EncodeToString(priv.PublicKey().Bytes())
	cfg.Push.VAPIDPrivate = base64.RawURLEncoding.EncodeToString(priv.Bytes())

	st := newTestStore(t)
	// Server with nil store; auth still uses st via startDashboard.
	d := startDashboard(t, cfg, st, mcpserver.New(cfg, nil, nil), NewHub())
	c := d.as(t, accounts.Member)

	for _, tc := range []struct {
		method string
		path   string
		body   any
	}{
		{"GET", "/api/push", nil},
		{"POST", "/api/push", map[string]any{}},
		{"DELETE", "/api/push", map[string]any{}},
		{"POST", "/api/push/check", map[string]any{}},
		{"POST", "/api/push/test", nil},
	} {
		var res *http.Response
		if tc.method == "GET" {
			var err error
			res, err = c.Get(d.URL + tc.path)
			if err != nil {
				t.Fatal(err)
			}
		} else {
			res = c.send(t, tc.method, tc.path, tc.body)
		}
		var errResp map[string]string
		json.NewDecoder(res.Body).Decode(&errResp)
		res.Body.Close()
		if res.StatusCode != http.StatusInternalServerError || errResp["error"] != "Push notifications are unavailable" {
			t.Errorf("%s %s with nil store = %d %v, want 500 Push notifications are unavailable", tc.method, tc.path, res.StatusCode, errResp)
		}
	}
}

type pushNotifyDevice struct {
	testDevice
	subscribed int
}

func (d *pushNotifyDevice) PushSubscribed() { d.subscribed++ }

func TestPushSubscribeCallsPushNotifier(t *testing.T) {
	cfg := config.Default()
	st := newTestStore(t)
	ms := mcpserver.New(cfg, st, nil)
	dev := &pushNotifyDevice{testDevice: testDevice{name: "dev"}}
	d := startDashboard(t, cfg, st, ms, NewHub())
	c := d.as(t, accounts.Member)
	ms.BindAccount(c.user.ID, dev)

	p256, auth := testSubKeys(t)
	res := c.send(t, "POST", "/api/push", map[string]any{
		"endpoint": "https://fcm.googleapis.com/fcm/send/notify-hook",
		"keys":     map[string]string{"p256dh": p256, "auth": auth},
	})
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/push = %d, want 200", res.StatusCode)
	}
	if dev.subscribed != 1 {
		t.Fatalf("PushSubscribed calls = %d, want 1", dev.subscribed)
	}
}

func TestPushCheckValidation(t *testing.T) {
	cfg := config.Default()
	st := newTestStore(t)
	d := startDashboard(t, cfg, st, mcpserver.New(cfg, st, nil), NewHub())
	c := d.as(t, accounts.Member)

	cases := map[string]struct {
		endpoint string
		wantErr  string
	}{
		"empty endpoint": {"", "Endpoint is required"},
		"http endpoint":  {"http://fcm.googleapis.com/fcm/send/1", "Endpoint must be a push service URL"},
		"unknown host":   {"https://push.example/1", "Endpoint must be a push service URL"},
		"ssrf suffix":    {"https://fcm.googleapis.com.evil.test/", "Endpoint must be a push service URL"},
		"ssrf port":      {"https://fcm.googleapis.com:8443/", "Endpoint must be a push service URL"},
		"ssrf userinfo":  {"https://user@fcm.googleapis.com/", "Endpoint must be a push service URL"},
		"long endpoint":  {"https://fcm.googleapis.com/" + strings.Repeat("a", maxPushEndpoint), "Endpoint is too long"},
	}
	for name, tc := range cases {
		res := c.send(t, "POST", "/api/push/check", map[string]string{"endpoint": tc.endpoint})
		var errResp map[string]string
		json.NewDecoder(res.Body).Decode(&errResp)
		res.Body.Close()
		if res.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400", name, res.StatusCode)
		}
		if errResp["error"] != tc.wantErr {
			t.Errorf("%s: error = %q, want %q", name, errResp["error"], tc.wantErr)
		}
		if cc := res.Header.Get("Cache-Control"); cc != "no-store" {
			t.Errorf("%s: Cache-Control = %q, want no-store", name, cc)
		}
	}
}

func TestPushCheckOwnershipAndPrivacy(t *testing.T) {
	cfg := config.Default()
	st := newTestStore(t)
	ms := mcpserver.New(cfg, st, nil)

	var (
		mu   sync.Mutex
		hits = map[string]int{}
	)
	pushSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits[r.URL.Path]++
		mu.Unlock()
		w.WriteHeader(http.StatusCreated)
	}))
	defer pushSrv.Close()

	savedClient := pushHTTPClient
	pushHTTPClient = pushSrv.Client()
	t.Cleanup(func() { pushHTTPClient = savedClient })

	pushSrvURL, err := url.Parse(pushSrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	savedAllowHost := allowPushHost
	allowPushHost = func(hostPort string) bool { return hostPort == pushSrvURL.Host }
	t.Cleanup(func() { allowPushHost = savedAllowHost })

	d := startDashboard(t, cfg, st, ms, NewHub())
	userA := d.as(t, accounts.Member)
	userB := d.as(t, accounts.Admin)

	epA := pushSrv.URL + "/ep-a"
	epB := pushSrv.URL + "/ep-b"
	p256A, authA := testSubKeys(t)
	p256B, authB := testSubKeys(t)

	// A subscribes endpoint E (/ep-a); B has their own separate device (/ep-b).
	res := userA.send(t, "POST", "/api/push", map[string]any{
		"endpoint": epA,
		"keys":     map[string]string{"p256dh": p256A, "auth": authA},
	})
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("userA subscribe: %d", res.StatusCode)
	}
	res = userB.send(t, "POST", "/api/push", map[string]any{
		"endpoint": epB,
		"keys":     map[string]string{"p256dh": p256B, "auth": authB},
	})
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("userB subscribe: %d", res.StatusCode)
	}

	// A checks own endpoint E -> subscribed true, row kept.
	res = userA.send(t, "POST", "/api/push/check", map[string]string{"endpoint": epA})
	var chk pushCheckResp
	json.NewDecoder(res.Body).Decode(&chk)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || !chk.Subscribed || chk.Devices != 1 || res.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("userA check own = %d %+v cc=%q", res.StatusCode, chk, res.Header.Get("Cache-Control"))
	}
	if subs, err := st.PushSubscriptions(context.Background(), userA.user.ID); err != nil || len(subs) != 1 {
		t.Fatalf("userA subs after own check = %+v, %v", subs, err)
	}

	// Unknown endpoint -> subscribed false, nothing changes.
	res = userB.send(t, "POST", "/api/push/check", map[string]string{"endpoint": pushSrv.URL + "/unknown"})
	chk = pushCheckResp{}
	json.NewDecoder(res.Body).Decode(&chk)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || chk.Subscribed || chk.Devices != 1 {
		t.Fatalf("userB check unknown = %d %+v", res.StatusCode, chk)
	}
	if n, _ := st.CountPushSubscriptions(context.Background(), userA.user.ID); n != 1 {
		t.Fatalf("userA count after unknown check = %d, want 1", n)
	}
	if n, _ := st.CountPushSubscriptions(context.Background(), userB.user.ID); n != 1 {
		t.Fatalf("userB count after unknown check = %d, want 1", n)
	}

	// B checks A's endpoint E -> subscribed false, A's row is gone, B's count unchanged.
	res = userB.send(t, "POST", "/api/push/check", map[string]string{"endpoint": epA})
	chk = pushCheckResp{}
	json.NewDecoder(res.Body).Decode(&chk)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || chk.Subscribed || chk.Devices != 1 || res.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("userB check A's endpoint = %d %+v cc=%q", res.StatusCode, chk, res.Header.Get("Cache-Control"))
	}
	if subs, err := st.PushSubscriptions(context.Background(), userA.user.ID); err != nil || len(subs) != 0 {
		t.Fatalf("userA subs after userB check = %+v, %v; want empty", subs, err)
	}
	if subs, err := st.PushSubscriptions(context.Background(), userB.user.ID); err != nil || len(subs) != 1 || subs[0].Endpoint != epB {
		t.Fatalf("userB subs after foreign check = %+v, %v; want only [%s]", subs, err, epB)
	}

	// Sending an alert to A does not hit E (A has 0 subscriptions).
	sender, err := webpush.New(context.Background(), cfg.Push, st)
	if err != nil {
		t.Fatal(err)
	}
	sender.SetHTTPClient(pushSrv.Client())
	sendRes, err := sender.SendToUser(context.Background(), userA.user.ID, webpush.Message{
		Title: "Refund due",
		Body:  "Buyer Alice",
		Tag:   "messwa-refund",
		URL:   "sales.html",
		ID:    "refund-1",
	})
	if err != nil {
		t.Fatalf("SendToUser(userA): %v", err)
	}
	if sendRes.Total != 0 || sendRes.Sent != 0 {
		t.Fatalf("SendToUser(userA) = %+v, want Total=0 Sent=0", sendRes)
	}
	mu.Lock()
	epAHits := hits["/ep-a"]
	mu.Unlock()
	if epAHits != 0 {
		t.Fatalf("push service received %d hits for revoked endpoint /ep-a, want 0", epAHits)
	}
}
