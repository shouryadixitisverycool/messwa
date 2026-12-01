package notify

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"messwa/internal/config"
	"messwa/internal/webpush"
)

// ChannelWebPush is the registered channel name for Web Push alerts.
const ChannelWebPush = "web_push"

const (
	maxRecapLines = 3
	maxRecapRunes = 180
)

// WebPushSender delivers Web Push notifications and counts a user's active
// subscriptions. *webpush.Sender satisfies this interface.
type WebPushSender interface {
	Send(ctx context.Context, userID int64, msg webpush.Message) error
	CountSubscriptions(ctx context.Context, userID int64) (int, error)
}

// WebPushChannel delivers attention items and recaps via browser Web Push.
type WebPushChannel struct {
	sender     WebPushSender
	badgeCount func(ctx context.Context) int
}

var (
	_ Channel      = (*WebPushChannel)(nil)
	_ TextSender   = (*WebPushChannel)(nil)
	_ NoticeSender = (*WebPushChannel)(nil)
	_ NoticeReady  = (*WebPushChannel)(nil)
)

// NewWebPushChannel constructs a Web Push notification channel.
func NewWebPushChannel(sender WebPushSender, badgeCount func(ctx context.Context) int) *WebPushChannel {
	return &WebPushChannel{
		sender:     sender,
		badgeCount: badgeCount,
	}
}

func (c *WebPushChannel) Name() string { return ChannelWebPush }

// Enabled returns true because each device's push subscription is the opt-in.
func (c *WebPushChannel) Enabled(*config.Config) bool { return true }

// SupportsKind returns true for every kind, including "whatsapp", so push can
// warn the user when their WhatsApp link goes down.
func (c *WebPushChannel) SupportsKind(string) bool { return true }

func (c *WebPushChannel) Send(ctx context.Context, batch Batch) error {
	if c.sender == nil {
		return fmt.Errorf("%w: web push sender not configured", ErrChannelUnavailable)
	}
	entries := collapseEntries(batch.Items)
	if len(entries) == 0 {
		return nil
	}
	n, err := c.sender.CountSubscriptions(ctx, batch.UserID)
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("%w: no push devices", ErrChannelUnavailable)
	}

	badge := c.currentBadge(ctx)
	var msg webpush.Message
	if len(entries) == 1 {
		msg = pushEntryMessage(entries[0], badge)
	} else {
		msg = pushBatchMessage(entries, badge)
	}
	return noDevices(c.sender.Send(ctx, batch.UserID, msg))
}

// SendText implements TextSender for standalone notices like the weekly recap.
func (c *WebPushChannel) SendText(ctx context.Context, userID int64, text string) error {
	if c.sender == nil {
		return fmt.Errorf("%w: web push sender not configured", ErrChannelUnavailable)
	}
	body := recapBody(text)
	if body == "" {
		return nil
	}
	n, err := c.sender.CountSubscriptions(ctx, userID)
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("%w: no push devices", ErrChannelUnavailable)
	}
	return noDevices(c.sender.Send(ctx, userID, webpush.Message{
		Title: "messwa",
		Body:  body,
		Tag:   "messwa-recap",
		URL:   "./",
		Badge: c.currentBadge(ctx),
		ID:    "messwa-recap",
	}))
}

// NoticeReady implements NoticeReady so users without any subscribed push
// device do not trigger notice queries (such as mess portal reads).
func (c *WebPushChannel) NoticeReady(ctx context.Context, userID int64) (bool, error) {
	if c.sender == nil {
		return false, nil
	}
	n, err := c.sender.CountSubscriptions(ctx, userID)
	return n > 0, err
}

// SendNotice implements NoticeSender. The badge stays at the attention
// count, since a notice isn't something that needs you.
func (c *WebPushChannel) SendNotice(ctx context.Context, userID int64, n Notice) error {
	if c.sender == nil {
		return fmt.Errorf("%w: web push sender not configured", ErrChannelUnavailable)
	}
	cnt, err := c.sender.CountSubscriptions(ctx, userID)
	if err != nil {
		return err
	}
	if cnt == 0 {
		return fmt.Errorf("%w: no push devices", ErrChannelUnavailable)
	}
	url := n.URL
	if url == "" {
		url = "./"
	}
	tag := n.Tag
	if tag == "" {
		tag = n.ID
	}
	return noDevices(c.sender.Send(ctx, userID, webpush.Message{
		Title:  cleanLine(n.Title),
		Body:   cleanLine(n.Body),
		Tag:    tag,
		Topic:  n.Tag,
		Silent: n.Quiet,
		URL:    url,
		Badge:  c.currentBadge(ctx),
		ID:     n.ID,
		Kind:   n.Kind,
	}))
}

func (c *WebPushChannel) currentBadge(ctx context.Context) int {
	if c.badgeCount == nil {
		return 0
	}
	if b := c.badgeCount(ctx); b > 0 {
		return b
	}
	return 0
}

func pushEntryTitle(e formattedEntry) string {
	title := cleanDetail(e.item.Title)
	if title == "" {
		return "Alert"
	}
	return title
}

func pushEntryMessage(e formattedEntry, badge int) webpush.Message {
	return webpush.Message{
		Title: pushEntryTitle(e),
		Body:  pushEntryBody(e),
		Tag:   e.id,
		URL:   pushItemURL(e.id),
		Badge: badge,
		ID:    e.id,
		Kind:  e.item.Kind,
	}
}

func pushBatchMessage(entries []formattedEntry, badge int) webpush.Message {
	body := pushEntryTitle(entries[0]) + " · " + pushEntryTitle(entries[1])
	if extra := len(entries) - 2; extra > 0 {
		body += fmt.Sprintf(" +%d more", extra)
	}
	return webpush.Message{
		Title: fmt.Sprintf("%d things need you", len(entries)),
		Body:  body,
		Tag:   "messwa-batch",
		URL:   pushItemURL(entries[0].id),
		Badge: badge,
		ID:    "messwa-batch",
		Kind:  summaryKind(entries),
	}
}

func pushEntryBody(e formattedEntry) string {
	meal := capWord(baseMeal(e.item.Meal))
	detail := cleanDetail(e.item.Detail)
	if e.postCount > 1 {
		detail = fmt.Sprintf("Failed in %d groups", e.postCount)
	}
	switch {
	case meal != "" && detail != "":
		return meal + " · " + detail
	case meal != "":
		return meal
	default:
		return detail
	}
}

// noDevices marks a push that reached no device as the channel being
// unavailable, so the dispatcher records it offline and retries it once a
// browser subscribes again instead of counting it as sent.
func noDevices(err error) error {
	if errors.Is(err, webpush.ErrNoDevices) {
		return fmt.Errorf("%w: %w", ErrChannelUnavailable, err)
	}
	return err
}

func pushItemURL(id string) string {
	if id == "" {
		return "./"
	}
	return "#attn-" + url.PathEscape(id)
}

func summaryKind(entries []formattedEntry) string {
	for _, e := range entries {
		if webpush.IsRedKind(e.item.Kind) {
			return e.item.Kind
		}
	}
	return ""
}

func recapBody(text string) string {
	var lines []string
	for _, raw := range strings.Split(text, "\n") {
		line := cleanLine(raw)
		if line == "" {
			continue
		}
		lines = append(lines, line)
		if len(lines) >= maxRecapLines {
			break
		}
	}
	out := strings.Join(lines, "\n")
	rs := []rune(out)
	if len(rs) > maxRecapRunes {
		out = strings.TrimSpace(string(rs[:maxRecapRunes-3])) + "..."
	}
	return out
}

func cleanLine(s string) string {
	s = strings.ReplaceAll(s, "\u2014", " - ")
	s = strings.ReplaceAll(s, "\u2013", " - ")
	return strings.Join(strings.Fields(s), " ")
}
