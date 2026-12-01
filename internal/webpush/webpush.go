// Package webpush encrypts and sends Web Push notifications to a user's
// subscribed browsers using VAPID.
package webpush

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	wp "github.com/SherClockHolmes/webpush-go"

	"messwa/internal/config"
	"messwa/internal/store"
)

const (
	// DefaultTTL is how long push services retain an undelivered notification.
	DefaultTTL = 12 * time.Hour
	// DefaultTimeout caps each push service HTTP request.
	DefaultTimeout = 10 * time.Second
	// DefaultMaxConcurrency bounds parallel push deliveries during fan-out.
	DefaultMaxConcurrency = 8
)

// HTTPClient sends Web Push HTTP requests (satisfied by *http.Client).
type HTTPClient = wp.HTTPClient

// Store is the subset of store.Store needed to load VAPID keys and manage
// push subscriptions.
type Store interface {
	VAPID(ctx context.Context) (store.VAPIDKeys, error)
	SaveVAPID(ctx context.Context, k store.VAPIDKeys, now time.Time) (store.VAPIDKeys, error)
	PushSubscriptions(ctx context.Context, userID int64) ([]store.PushSubscription, error)
	CountPushSubscriptions(ctx context.Context, userID int64) (int, error)
	PrunePushSubscription(ctx context.Context, endpoint string) error
	MarkPushSubscriptionOK(ctx context.Context, endpoint string, at time.Time) error
}

// Message is the JSON payload encrypted and delivered to the service worker.
// Kind is used for the Web Push Urgency header and omitted from the JSON.
type Message struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	Tag   string `json:"tag"`
	URL   string `json:"url"`
	Badge int    `json:"badge"`
	ID    string `json:"id"`
	// Silent redraws the notification with the same tag without sound or
	// vibration.
	Silent bool `json:"silent,omitempty"`
	// Topic, when non-empty, sets the RFC 8030 Topic header so push services
	// collapse pending notifications for the same card instead of delivering
	// stale steps after a newer one. Sanitized to URL-safe base64 (max 32 bytes).
	Topic string `json:"-"`
	Kind  string `json:"-"`
}

// Result summarizes one fan-out send to a user's registered devices.
type Result struct {
	Total  int
	Sent   int
	Pruned int
	Failed int
}

// IsRedKind reports whether an attention-item kind warrants high push urgency.
func IsRedKind(kind string) bool {
	switch kind {
	case "refund", "blocked", "schedule", "whatsapp":
		return true
	}
	return false
}

// LoadVAPID returns the VAPID key pair from cfg if configured, otherwise loads
// or generates and persists a P-256 pair in st. Both keys are unpadded base64url.
func LoadVAPID(ctx context.Context, cfg config.Push, st Store) (store.VAPIDKeys, error) {
	pub := strings.TrimSpace(cfg.VAPIDPublic)
	priv := strings.TrimSpace(cfg.VAPIDPrivate)
	if (pub == "") != (priv == "") {
		return store.VAPIDKeys{}, errors.New("webpush: both vapid_public and vapid_private must be set")
	}
	if pub != "" {
		var err error
		if pub, err = normalizeBase64URL(pub); err != nil {
			return store.VAPIDKeys{}, fmt.Errorf("webpush: vapid_public: %w", err)
		}
		if priv, err = normalizeBase64URL(priv); err != nil {
			return store.VAPIDKeys{}, fmt.Errorf("webpush: vapid_private: %w", err)
		}
		return store.VAPIDKeys{Public: pub, Private: priv}, nil
	}
	if st == nil {
		return store.VAPIDKeys{}, errors.New("webpush: store required when VAPID keys are not configured")
	}
	k, err := st.VAPID(ctx)
	if err != nil {
		return store.VAPIDKeys{}, err
	}
	if k.Public != "" && k.Private != "" {
		k.Public, _ = normalizeBase64URL(k.Public)
		k.Private, _ = normalizeBase64URL(k.Private)
		return k, nil
	}
	genPriv, genPub, err := wp.GenerateVAPIDKeys()
	if err != nil {
		return store.VAPIDKeys{}, fmt.Errorf("webpush: generate VAPID keys: %w", err)
	}
	return st.SaveVAPID(ctx, store.VAPIDKeys{Public: genPub, Private: genPriv}, time.Now())
}

// VAPIDDiffersFromStore reports whether cfg configures a VAPID key pair that
// differs from a key pair already stored in st.
func VAPIDDiffersFromStore(ctx context.Context, cfg config.Push, st Store) bool {
	if st == nil || strings.TrimSpace(cfg.VAPIDPublic) == "" || strings.TrimSpace(cfg.VAPIDPrivate) == "" {
		return false
	}
	cfgKeys, err := LoadVAPID(ctx, cfg, nil)
	if err != nil {
		return false
	}
	stored, err := st.VAPID(ctx)
	if err != nil || (stored.Public == "" && stored.Private == "") {
		return false
	}
	if normPub, err := normalizeBase64URL(stored.Public); err == nil {
		stored.Public = normPub
	}
	if normPriv, err := normalizeBase64URL(stored.Private); err == nil {
		stored.Private = normPriv
	}
	return stored.Public != cfgKeys.Public || stored.Private != cfgKeys.Private
}

// Sender encrypts and delivers Web Push messages to a user's subscriptions.
type Sender struct {
	keys       store.VAPIDKeys
	subscriber string
	st         Store
	client     HTTPClient
	ttl        time.Duration
	timeout    time.Duration
	maxConc    int
	now        func() time.Time
	log        *slog.Logger
}

func defaultHTTPClient() *http.Client {
	return &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// New loads or generates VAPID keys and returns a ready Sender.
func New(ctx context.Context, cfg config.Push, st Store) (*Sender, error) {
	keys, err := LoadVAPID(ctx, cfg, st)
	if err != nil {
		return nil, err
	}
	return &Sender{
		keys:       keys,
		subscriber: webpushSubscriber(cfg.Subject),
		st:         st,
		client:     defaultHTTPClient(),
		ttl:        DefaultTTL,
		timeout:    DefaultTimeout,
		maxConc:    DefaultMaxConcurrency,
		now:        time.Now,
	}, nil
}

// SetLogger sets the logger used for non-fatal delivery warnings.
func (s *Sender) SetLogger(l *slog.Logger) {
	s.log = l
}

func (s *Sender) logger() *slog.Logger {
	if s.log != nil {
		return s.log
	}
	return slog.Default()
}

// PublicKey returns the VAPID public key as unpadded base64url.
func (s *Sender) PublicKey() string { return s.keys.Public }

// SetHTTPClient replaces the HTTP client used for push requests.
func (s *Sender) SetHTTPClient(c HTTPClient) {
	if c != nil {
		s.client = c
	}
}

// SetTimeout replaces the per-request HTTP timeout.
func (s *Sender) SetTimeout(d time.Duration) {
	if d > 0 {
		s.timeout = d
	}
}

// SetMaxConcurrency replaces the fan-out concurrency limit.
func (s *Sender) SetMaxConcurrency(n int) {
	if n > 0 {
		s.maxConc = n
	}
}

// SetClock replaces the clock used to stamp last_ok_at.
func (s *Sender) SetClock(now func() time.Time) {
	if now != nil {
		s.now = now
	}
}

// CountSubscriptions returns how many push subscriptions userID has.
func (s *Sender) CountSubscriptions(ctx context.Context, userID int64) (int, error) {
	if s.st == nil {
		return 0, nil
	}
	return s.st.CountPushSubscriptions(ctx, userID)
}

// ErrNoDevices means no device got the push: the user has none left, or
// every one was gone (404/410) and has been pruned.
var ErrNoDevices = errors.New("webpush: no devices got the push")

// Send encrypts and sends msg to every subscription of userID.
// Dead subscriptions (404/410) are pruned. If at least one device receives
// the push, remaining per-device failures are logged and Send returns nil so
// callers do not retry and duplicate on devices that already got it. If none
// did and nothing else failed, Send returns ErrNoDevices.
func (s *Sender) Send(ctx context.Context, userID int64, msg Message) error {
	res, err := s.SendToUser(ctx, userID, msg)
	if err != nil && res.Sent > 0 {
		s.logger().Warn("web push partial delivery failure",
			"user", userID, "sent", res.Sent, "failed", res.Failed, "pruned", res.Pruned, "err", err)
		return nil
	}
	if err == nil && res.Sent == 0 {
		return ErrNoDevices
	}
	return err
}

// SendToUser encrypts and sends msg to every subscription of userID, returning
// delivery counts along with any non-pruned send errors.
func (s *Sender) SendToUser(ctx context.Context, userID int64, msg Message) (Result, error) {
	if s.st == nil {
		return Result{}, errors.New("webpush: store unavailable")
	}
	subs, err := s.st.PushSubscriptions(ctx, userID)
	if err != nil {
		return Result{}, err
	}
	res := Result{Total: len(subs)}
	if len(subs) == 0 {
		return res, nil
	}
	payload, err := json.Marshal(msg)
	if err != nil {
		return res, err
	}
	urgency := wp.UrgencyNormal
	if IsRedKind(msg.Kind) {
		urgency = wp.UrgencyHigh
	}
	topic := sanitizeTopic(msg.Topic)
	conc := s.maxConc
	if conc <= 0 {
		conc = DefaultMaxConcurrency
	}
	if conc > len(subs) {
		conc = len(subs)
	}
	sem := make(chan struct{}, conc)
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		errs []error
	)
	for _, sub := range subs {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			mu.Lock()
			res.Failed++
			errs = append(errs, ctx.Err())
			mu.Unlock()
			continue
		}
		wg.Add(1)
		go func(sub store.PushSubscription) {
			defer wg.Done()
			defer func() { <-sem }()
			status, sendErr := s.sendOne(ctx, sub, payload, urgency, topic)
			mu.Lock()
			defer mu.Unlock()
			switch status {
			case statusSent:
				res.Sent++
			case statusPruned:
				res.Pruned++
			default:
				res.Failed++
				if sendErr != nil {
					errs = append(errs, sendErr)
				}
			}
		}(sub)
	}
	wg.Wait()
	return res, errors.Join(errs...)
}

// sanitizeTopic maps raw onto the RFC 8030 Topic alphabet ([A-Za-z0-9_-],
// max 32 octets) so push services accept it. Returns "" when raw is empty or
// has no alphanumeric characters.
func sanitizeTopic(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	var b strings.Builder
	hasAlnum := false
	for i := 0; i < len(raw) && b.Len() < 32; i++ {
		c := raw[i]
		switch {
		case (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9'):
			hasAlnum = true
			b.WriteByte(c)
		case c == '-' || c == '_':
			b.WriteByte(c)
		default:
			b.WriteByte('-')
		}
	}
	if !hasAlnum {
		return ""
	}
	return b.String()
}

type sendStatus int

const (
	statusFailed sendStatus = iota
	statusSent
	statusPruned
)

func (s *Sender) sendOne(ctx context.Context, sub store.PushSubscription, payload []byte, urgency wp.Urgency, topic string) (sendStatus, error) {
	reqCtx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()

	// Clone payload per send: webpush-go v1.4.0 wraps message with
	// bytes.NewBuffer(message) and writes padding into its spare capacity.
	resp, err := wp.SendNotificationWithContext(reqCtx, bytes.Clone(payload), &wp.Subscription{
		Endpoint: sub.Endpoint,
		Keys: wp.Keys{
			P256dh: sub.P256dh,
			Auth:   sub.Auth,
		},
	}, &wp.Options{
		HTTPClient:      s.client,
		Subscriber:      s.subscriber,
		Topic:           topic,
		TTL:             int(s.ttl.Seconds()),
		Urgency:         urgency,
		VAPIDPublicKey:  s.keys.Public,
		VAPIDPrivateKey: s.keys.Private,
	})
	if err != nil {
		return statusFailed, err
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	resp.Body.Close()

	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		if err := s.st.MarkPushSubscriptionOK(ctx, sub.Endpoint, s.now()); err != nil {
			return statusSent, err
		}
		return statusSent, nil
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
		_ = s.st.PrunePushSubscription(ctx, sub.Endpoint)
		return statusPruned, nil
	default:
		msg := strings.TrimSpace(string(body))
		if msg != "" {
			return statusFailed, fmt.Errorf("push service HTTP %d: %s", resp.StatusCode, msg)
		}
		return statusFailed, fmt.Errorf("push service HTTP %d", resp.StatusCode)
	}
}

// webpushSubscriber adapts a config subject ("mailto:..." or "https://...") for
// webpush-go, which prepends "mailto:" to any Subscriber not starting with "https:".
func webpushSubscriber(subject string) string {
	subject = strings.TrimSpace(subject)
	if subject == "" {
		subject = config.DefaultPushSubject
	}
	if strings.HasPrefix(subject, "https:") {
		return subject
	}
	return strings.TrimPrefix(subject, "mailto:")
}

func normalizeBase64URL(s string) (string, error) {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		b, err = base64.URLEncoding.DecodeString(s)
		if err != nil {
			return "", err
		}
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
