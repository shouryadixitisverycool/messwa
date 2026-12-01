package webpush

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	wp "github.com/SherClockHolmes/webpush-go"
	"golang.org/x/crypto/hkdf"

	"messwa/internal/config"
	"messwa/internal/store"
)

type browserKeys struct {
	priv   *ecdh.PrivateKey
	p256dh string
	auth   []byte
	auth64 string
}

func newBrowserKeys(t *testing.T) browserKeys {
	t.Helper()
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	auth := make([]byte, 16)
	if _, err := rand.Read(auth); err != nil {
		t.Fatal(err)
	}
	return browserKeys{
		priv:   priv,
		p256dh: base64.RawURLEncoding.EncodeToString(priv.PublicKey().Bytes()),
		auth:   auth,
		auth64: base64.RawURLEncoding.EncodeToString(auth),
	}
}

// decryptAES128GCM decrypts an RFC 8291 aes128gcm Web Push body using the
// test browser's private key and auth secret.
func decryptAES128GCM(t *testing.T, bk browserKeys, body []byte) []byte {
	t.Helper()
	if len(body) < 21 {
		t.Fatalf("ciphertext too short: %d", len(body))
	}
	salt := body[:16]
	rs := binary.BigEndian.Uint32(body[16:20])
	idLen := int(body[20])
	if idLen != 65 || len(body) < 21+idLen+16 || rs == 0 {
		t.Fatalf("bad aes128gcm header: rs=%d idLen=%d len=%d", rs, idLen, len(body))
	}
	senderPubBytes := body[21 : 21+idLen]
	ciphertext := body[21+idLen:]

	senderPub, err := ecdh.P256().NewPublicKey(senderPubBytes)
	if err != nil {
		t.Fatalf("parse sender pubkey: %v", err)
	}
	shared, err := bk.priv.ECDH(senderPub)
	if err != nil {
		t.Fatalf("ecdh: %v", err)
	}

	keyInfo := append([]byte("WebPush: info\x00"), bk.priv.PublicKey().Bytes()...)
	keyInfo = append(keyInfo, senderPubBytes...)
	ikm := make([]byte, 32)
	if _, err := io.ReadFull(hkdf.New(sha256.New, shared, bk.auth, keyInfo), ikm); err != nil {
		t.Fatal(err)
	}
	cek := make([]byte, 16)
	if _, err := io.ReadFull(hkdf.New(sha256.New, ikm, salt, []byte("Content-Encoding: aes128gcm\x00")), cek); err != nil {
		t.Fatal(err)
	}
	nonce := make([]byte, 12)
	if _, err := io.ReadFull(hkdf.New(sha256.New, ikm, salt, []byte("Content-Encoding: nonce\x00")), nonce); err != nil {
		t.Fatal(err)
	}
	block, err := aes.NewCipher(cek)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		t.Fatalf("decrypt payload: %v", err)
	}
	// Strip RFC 8188 trailing zero padding and 0x02 delimiter.
	plain = []byte(strings.TrimRight(string(plain), "\x00"))
	if len(plain) == 0 || plain[len(plain)-1] != 0x02 {
		t.Fatalf("missing padding delimiter: %x", plain)
	}
	return plain[:len(plain)-1]
}

func openTestStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "push.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func TestMessageJSONShape(t *testing.T) {
	b, err := json.Marshal(Message{
		Title: "Refund due",
		Body:  "Send ₹30 back",
		Tag:   "attn-1",
		URL:   "/#attn-1",
		Badge: 3,
		ID:    "1",
		Kind:  "refund",
	})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	wantKeys := []string{"title", "body", "tag", "url", "badge", "id"}
	if len(m) != len(wantKeys) {
		t.Fatalf("got keys %v, want exact %v", m, wantKeys)
	}
	for _, k := range wantKeys {
		if _, ok := m[k]; !ok {
			t.Errorf("missing key %q in %s", k, b)
		}
	}
}

func TestLoadVAPIDPersistAndConfigOverride(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	s1, err := New(ctx, config.Push{Subject: config.DefaultPushSubject}, st)
	if err != nil {
		t.Fatal(err)
	}
	if s1.PublicKey() == "" || strings.Contains(s1.PublicKey(), "=") {
		t.Fatalf("unexpected generated public key: %q", s1.PublicKey())
	}
	// Reloading from the same store reuses the persisted key pair.
	s2, err := New(ctx, config.Push{Subject: config.DefaultPushSubject}, st)
	if err != nil {
		t.Fatal(err)
	}
	if s2.PublicKey() != s1.PublicKey() {
		t.Fatalf("keys did not persist: %q != %q", s2.PublicKey(), s1.PublicKey())
	}

	// Config keys override store keys and normalize padded base64url.
	priv, pub, err := wp.GenerateVAPIDKeys()
	if err != nil {
		t.Fatal(err)
	}
	pubPadded := pub + strings.Repeat("=", (4-len(pub)%4)%4)
	s3, err := New(ctx, config.Push{
		VAPIDPublic:  pubPadded,
		VAPIDPrivate: priv,
		Subject:      "https://messwa.example.com",
	}, st)
	if err != nil {
		t.Fatal(err)
	}
	if s3.PublicKey() != pub {
		t.Fatalf("config override key = %q, want %q", s3.PublicKey(), pub)
	}
	// Stored key pair was left untouched.
	stored, err := st.VAPID(ctx)
	if err != nil || stored.Public != s1.PublicKey() {
		t.Fatalf("store VAPID changed: %+v, %v", stored, err)
	}
}

func TestSendDeliverPruneAndLastOK(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	bkOK := newBrowserKeys(t)
	bk404 := newBrowserKeys(t)
	bk410 := newBrowserKeys(t)
	bk500 := newBrowserKeys(t)
	bkOther := newBrowserKeys(t)

	type recorded struct {
		path    string
		headers http.Header
		body    []byte
	}
	var (
		mu   sync.Mutex
		reqs = map[string]recorded{}
	)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		reqs[r.URL.Path] = recorded{path: r.URL.Path, headers: r.Header.Clone(), body: b}
		mu.Unlock()
		switch r.URL.Path {
		case "/ok":
			w.WriteHeader(http.StatusCreated)
		case "/notfound":
			w.WriteHeader(http.StatusNotFound)
		case "/gone":
			w.WriteHeader(http.StatusGone)
		case "/err":
			http.Error(w, "temporary failure", http.StatusInternalServerError)
		default:
			w.WriteHeader(http.StatusCreated)
		}
	}))
	defer ts.Close()

	s, err := New(ctx, config.Push{Subject: "mailto:alerts@messwa.example"}, st)
	if err != nil {
		t.Fatal(err)
	}
	fixedNow := time.Unix(1750000000, 0)
	s.SetClock(func() time.Time { return fixedNow })

	for _, sub := range []store.PushSubscription{
		{UserID: 1, Endpoint: ts.URL + "/ok", P256dh: bkOK.p256dh, Auth: bkOK.auth64},
		{UserID: 1, Endpoint: ts.URL + "/notfound", P256dh: bk404.p256dh, Auth: bk404.auth64},
		{UserID: 1, Endpoint: ts.URL + "/gone", P256dh: bk410.p256dh, Auth: bk410.auth64},
		{UserID: 2, Endpoint: ts.URL + "/other", P256dh: bkOther.p256dh, Auth: bkOther.auth64},
	} {
		if err := st.UpsertPushSubscription(ctx, sub); err != nil {
			t.Fatal(err)
		}
	}

	msg := Message{
		Title: "Refund due",
		Body:  "Send ₹30 back to Asha.",
		Tag:   "attn-abc",
		URL:   "/#attn-abc",
		Badge: 2,
		ID:    "abc",
		Kind:  "refund",
	}
	res, err := s.SendToUser(ctx, 1, msg)
	if err != nil {
		t.Fatalf("SendToUser err: %v", err)
	}
	if res.Total != 3 || res.Sent != 1 || res.Pruned != 2 || res.Failed != 0 {
		t.Fatalf("unexpected result: %+v", res)
	}

	mu.Lock()
	_, hitOther := reqs["/other"]
	recOK := reqs["/ok"]
	mu.Unlock()
	if hitOther {
		t.Fatal("sent to another user's subscription")
	}

	// Verify Web Push headers and VAPID JWT sub claim (no duplicate mailto:).
	if got := recOK.headers.Get("Content-Encoding"); got != "aes128gcm" {
		t.Errorf("Content-Encoding = %q, want aes128gcm", got)
	}
	if got := recOK.headers.Get("TTL"); got != "43200" {
		t.Errorf("TTL = %q, want 43200", got)
	}
	if got := recOK.headers.Get("Urgency"); got != "high" {
		t.Errorf("Urgency = %q, want high for red kind", got)
	}
	authz := recOK.headers.Get("Authorization")
	if !strings.HasPrefix(authz, "vapid t=") || !strings.Contains(authz, ", k="+s.PublicKey()) {
		t.Fatalf("bad Authorization header: %q", authz)
	}
	jwtTok := strings.TrimPrefix(strings.Split(authz, ",")[0], "vapid t=")
	parts := strings.Split(jwtTok, ".")
	if len(parts) != 3 {
		t.Fatalf("bad JWT: %q", jwtTok)
	}
	claimsBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatalf("decode JWT claims: %v", err)
	}
	var claims map[string]any
	if err := json.Unmarshal(claimsBytes, &claims); err != nil {
		t.Fatal(err)
	}
	if claims["sub"] != "mailto:alerts@messwa.example" {
		t.Errorf("JWT sub = %v, want mailto:alerts@messwa.example", claims["sub"])
	}

	// Decrypt the body and verify exact payload JSON.
	plain := decryptAES128GCM(t, bkOK, recOK.body)
	var gotMsg Message
	if err := json.Unmarshal(plain, &gotMsg); err != nil {
		t.Fatalf("unmarshal decrypted payload %q: %v", plain, err)
	}
	wantMsg := msg
	wantMsg.Kind = ""
	if gotMsg != wantMsg {
		t.Errorf("decrypted payload = %+v, want %+v", gotMsg, wantMsg)
	}

	// Verify 404 and 410 were pruned, and 201 updated last_ok_at.
	subs, err := st.PushSubscriptions(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(subs) != 1 || subs[0].Endpoint != ts.URL+"/ok" {
		t.Fatalf("remaining subs = %+v, want only /ok", subs)
	}
	if !subs[0].LastOKAt.Equal(fixedNow) {
		t.Errorf("last_ok_at = %v, want %v", subs[0].LastOKAt, fixedNow)
	}

	// Non-red kind uses normal urgency.
	if err := s.Send(ctx, 1, Message{Title: "Check QR", Body: "Check", Tag: "t", URL: "/#attn-2", Badge: 1, ID: "2", Kind: "delivery"}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	urg := reqs["/ok"].headers.Get("Urgency")
	mu.Unlock()
	if urg != "normal" {
		t.Errorf("non-red Urgency = %q, want normal", urg)
	}

	// 500 error returns an error and does NOT prune the subscription.
	if err := st.UpsertPushSubscription(ctx, store.PushSubscription{UserID: 3, Endpoint: ts.URL + "/err", P256dh: bk500.p256dh, Auth: bk500.auth64}); err != nil {
		t.Fatal(err)
	}
	res500, err := s.SendToUser(ctx, 3, msg)
	if err == nil || res500.Failed != 1 || res500.Pruned != 0 {
		t.Fatalf("500 result = %+v, err=%v", res500, err)
	}
	if n, _ := st.CountPushSubscriptions(ctx, 3); n != 1 {
		t.Fatalf("500 pruned subscription unexpectedly")
	}
}

func TestSendConcurrencyAndTimeout(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	var inFlight, maxInFlight atomic.Int32
	done := make(chan struct{})
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := inFlight.Add(1)
		for {
			prev := maxInFlight.Load()
			if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
				break
			}
		}
		defer inFlight.Add(-1)
		if r.URL.Path == "/slow" {
			select {
			case <-done:
			case <-r.Context().Done():
			}
			return
		}
		time.Sleep(25 * time.Millisecond)
		w.WriteHeader(http.StatusCreated)
	}))
	defer ts.Close()
	defer close(done)

	s, err := New(ctx, config.Push{Subject: "https://messwa.example"}, st)
	if err != nil {
		t.Fatal(err)
	}
	s.SetMaxConcurrency(2)

	for i := range 6 {
		bk := newBrowserKeys(t)
		if err := st.UpsertPushSubscription(ctx, store.PushSubscription{
			UserID:   1,
			Endpoint: ts.URL + "/dev-" + string(rune('a'+i)),
			P256dh:   bk.p256dh,
			Auth:     bk.auth64,
		}); err != nil {
			t.Fatal(err)
		}
	}
	res, err := s.SendToUser(ctx, 1, Message{Title: "Hi", Body: "Test", Tag: "t", URL: "/", Badge: 0, ID: "1"})
	if err != nil || res.Sent != 6 {
		t.Fatalf("fan-out = %+v, %v", res, err)
	}
	if got := maxInFlight.Load(); got > 2 {
		t.Errorf("max concurrency = %d, want <= 2", got)
	}

	// Verify per-request timeout aborts slow push endpoints.
	bkSlow := newBrowserKeys(t)
	if err := st.UpsertPushSubscription(ctx, store.PushSubscription{
		UserID:   2,
		Endpoint: ts.URL + "/slow",
		P256dh:   bkSlow.p256dh,
		Auth:     bkSlow.auth64,
	}); err != nil {
		t.Fatal(err)
	}
	s.SetTimeout(60 * time.Millisecond)
	start := time.Now()
	if err := s.Send(ctx, 2, Message{Title: "Slow", Body: "Timeout", Tag: "t", URL: "./", ID: "s"}); err == nil {
		t.Fatal("expected timeout error")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("timeout took too long: %v", elapsed)
	}
}

func TestSendConcurrentPayloadNoRaceAndDecrypts(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	var (
		mu     sync.Mutex
		bodies = map[string][]byte{}
	)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies[r.URL.Path] = b
		mu.Unlock()
		w.WriteHeader(http.StatusCreated)
	}))
	defer ts.Close()

	s, err := New(ctx, config.Push{Subject: config.DefaultPushSubject}, st)
	if err != nil {
		t.Fatal(err)
	}
	s.SetMaxConcurrency(8)

	keys := map[string]browserKeys{}
	for i := range 8 {
		path := "/dev-" + string(rune('a'+i))
		bk := newBrowserKeys(t)
		keys[path] = bk
		if err := st.UpsertPushSubscription(ctx, store.PushSubscription{
			UserID:   1,
			Endpoint: ts.URL + path,
			P256dh:   bk.p256dh,
			Auth:     bk.auth64,
		}); err != nil {
			t.Fatal(err)
		}
	}

	want := Message{Title: "Refund due", Body: "Send ₹30 back.", Tag: "attn-1", URL: "#attn-1", Badge: 2, ID: "1"}
	res, err := s.SendToUser(ctx, 1, want)
	if err != nil || res.Sent != 8 {
		t.Fatalf("concurrent send = %+v, %v", res, err)
	}
	mu.Lock()
	defer mu.Unlock()
	for path, bk := range keys {
		plain := decryptAES128GCM(t, bk, bodies[path])
		var got Message
		if err := json.Unmarshal(plain, &got); err != nil {
			t.Fatalf("%s decrypt unmarshal %q: %v", path, plain, err)
		}
		if got != want {
			t.Fatalf("%s got %+v, want %+v", path, got, want)
		}
	}
}

func TestSendDoesNotFollowRedirects(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	var secretHits atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/secret" {
			secretHits.Add(1)
			w.WriteHeader(http.StatusOK)
			return
		}
		http.Redirect(w, r, "/secret", http.StatusFound)
	}))
	defer ts.Close()

	s, err := New(ctx, config.Push{Subject: config.DefaultPushSubject}, st)
	if err != nil {
		t.Fatal(err)
	}
	bk := newBrowserKeys(t)
	if err := st.UpsertPushSubscription(ctx, store.PushSubscription{
		UserID:   1,
		Endpoint: ts.URL + "/redir",
		P256dh:   bk.p256dh,
		Auth:     bk.auth64,
	}); err != nil {
		t.Fatal(err)
	}

	res, err := s.SendToUser(ctx, 1, Message{Title: "Test", Body: "Body", Tag: "t", URL: "./", ID: "1"})
	if err == nil || res.Failed != 1 || res.Sent != 0 {
		t.Fatalf("redirect send = %+v, err=%v; want Failed=1 and error", res, err)
	}
	if !strings.Contains(err.Error(), "302") {
		t.Fatalf("expected 302 in error, got %v", err)
	}
	if secretHits.Load() != 0 {
		t.Fatalf("redirect was followed: /secret hit %d times", secretHits.Load())
	}
}

func TestSendPartialDeviceFailureAndNoPruneOn401Or403(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			w.WriteHeader(http.StatusCreated)
		case "/err500":
			http.Error(w, "upstream boom", http.StatusInternalServerError)
		case "/err401":
			w.WriteHeader(http.StatusUnauthorized)
		case "/err403":
			w.WriteHeader(http.StatusForbidden)
		}
	}))
	defer ts.Close()

	var logBuf bytes.Buffer
	s, err := New(ctx, config.Push{Subject: config.DefaultPushSubject}, st)
	if err != nil {
		t.Fatal(err)
	}
	s.SetLogger(slog.New(slog.NewTextHandler(&logBuf, nil)))

	for _, path := range []string{"/ok", "/err500"} {
		bk := newBrowserKeys(t)
		if err := st.UpsertPushSubscription(ctx, store.PushSubscription{
			UserID:   1,
			Endpoint: ts.URL + path,
			P256dh:   bk.p256dh,
			Auth:     bk.auth64,
		}); err != nil {
			t.Fatal(err)
		}
	}

	// SendToUser reports both the success and the failure.
	res, err := s.SendToUser(ctx, 1, Message{Title: "Hi", Body: "Test", Tag: "t", URL: "./", ID: "1"})
	if err == nil || res.Sent != 1 || res.Failed != 1 {
		t.Fatalf("SendToUser partial = %+v, %v; want Sent=1 Failed=1 err!=nil", res, err)
	}
	// Send returns nil when at least one device succeeded and logs the failure.
	if err := s.Send(ctx, 1, Message{Title: "Hi", Body: "Test", Tag: "t", URL: "./", ID: "1"}); err != nil {
		t.Fatalf("Send partial returned error: %v", err)
	}
	if !strings.Contains(logBuf.String(), "partial delivery failure") {
		t.Fatalf("expected partial failure warning in log, got %q", logBuf.String())
	}

	// 401 and 403 must NOT prune subscriptions.
	for _, path := range []string{"/err401", "/err403"} {
		bk := newBrowserKeys(t)
		if err := st.UpsertPushSubscription(ctx, store.PushSubscription{
			UserID:   2,
			Endpoint: ts.URL + path,
			P256dh:   bk.p256dh,
			Auth:     bk.auth64,
		}); err != nil {
			t.Fatal(err)
		}
	}
	resAuth, err := s.SendToUser(ctx, 2, Message{Title: "Hi", Body: "Test", Tag: "t", URL: "./", ID: "2"})
	if err == nil || resAuth.Failed != 2 || resAuth.Pruned != 0 {
		t.Fatalf("401/403 result = %+v, err=%v", resAuth, err)
	}
	if n, _ := st.CountPushSubscriptions(ctx, 2); n != 2 {
		t.Fatalf("401/403 pruned subscriptions: remaining=%d, want 2", n)
	}
}

func TestVAPIDDiffersFromStore(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	priv1, pub1, err := wp.GenerateVAPIDKeys()
	if err != nil {
		t.Fatal(err)
	}
	priv2, pub2, err := wp.GenerateVAPIDKeys()
	if err != nil {
		t.Fatal(err)
	}
	// Nothing stored yet -> no mismatch.
	if VAPIDDiffersFromStore(ctx, config.Push{VAPIDPublic: pub1, VAPIDPrivate: priv1}, st) {
		t.Fatal("expected false when store has no VAPID keys")
	}
	if _, err := st.SaveVAPID(ctx, store.VAPIDKeys{Public: pub1, Private: priv1}, time.Now()); err != nil {
		t.Fatal(err)
	}
	// Unconfigured [push] -> no mismatch.
	if VAPIDDiffersFromStore(ctx, config.Push{}, st) {
		t.Fatal("expected false when config has no VAPID keys")
	}
	// Same keys (even with padding) -> no mismatch.
	pub1Padded := pub1 + strings.Repeat("=", (4-len(pub1)%4)%4)
	if VAPIDDiffersFromStore(ctx, config.Push{VAPIDPublic: pub1Padded, VAPIDPrivate: priv1}, st) {
		t.Fatal("expected false when configured keys match stored keys")
	}
	// Different keys -> mismatch.
	if !VAPIDDiffersFromStore(ctx, config.Push{VAPIDPublic: pub2, VAPIDPrivate: priv2}, st) {
		t.Fatal("expected true when configured keys differ from stored keys")
	}
}

func TestSendAllGoneReturnsErrNoDevices(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusGone)
	}))
	defer ts.Close()
	s, err := New(ctx, config.Push{Subject: "mailto:alerts@messwa.example"}, st)
	if err != nil {
		t.Fatal(err)
	}
	bk := newBrowserKeys(t)
	if err := st.UpsertPushSubscription(ctx, store.PushSubscription{UserID: 1, Endpoint: ts.URL + "/gone", P256dh: bk.p256dh, Auth: bk.auth64}); err != nil {
		t.Fatal(err)
	}
	if err := s.Send(ctx, 1, Message{Title: "Refund due"}); !errors.Is(err, ErrNoDevices) {
		t.Fatalf("all gone: err = %v, want ErrNoDevices", err)
	}
	if n, _ := st.CountPushSubscriptions(ctx, 1); n != 0 {
		t.Fatalf("subscriptions after 410 = %d, want 0", n)
	}
	// Nothing left at all is the same answer.
	if err := s.Send(ctx, 1, Message{Title: "Refund due"}); !errors.Is(err, ErrNoDevices) {
		t.Fatalf("none left: err = %v, want ErrNoDevices", err)
	}
}

func TestSendTopicHeader(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	var topics []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		topics = append(topics, r.Header.Get("Topic"))
		w.WriteHeader(http.StatusCreated)
	}))
	defer ts.Close()
	s, err := New(ctx, config.Push{Subject: "mailto:alerts@messwa.example"}, st)
	if err != nil {
		t.Fatal(err)
	}
	bk := newBrowserKeys(t)
	if err := st.UpsertPushSubscription(ctx, store.PushSubscription{UserID: 1, Endpoint: ts.URL + "/sub", P256dh: bk.p256dh, Auth: bk.auth64}); err != nil {
		t.Fatal(err)
	}
	if err := s.Send(ctx, 1, Message{Title: "No topic", Tag: "n1"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Send(ctx, 1, Message{Title: "Live step", Tag: "sale:7", Topic: "sale:7"}); err != nil {
		t.Fatal(err)
	}
	if len(topics) != 2 || topics[0] != "" || topics[1] != "sale-7" {
		t.Fatalf("topics = %q, want [\"\" \"sale-7\"]", topics)
	}
	if got := sanitizeTopic(strings.Repeat("a", 40)); len(got) != 32 {
		t.Fatalf("long topic len = %d, want 32", len(got))
	}
	if got := sanitizeTopic(":::"); got != "" {
		t.Fatalf("non-alnum topic = %q, want empty", got)
	}
}
