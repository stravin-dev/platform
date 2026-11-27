package notify

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"stravin.dev/platform/internal/webhooks"
	"stravin.dev/platform/pkg/id"
)

// ChannelAdapter is the pluggable delivery seam implemented by every notification channel.
type ChannelAdapter interface {
	Channel() ChannelKind
	Deliver(ctx context.Context, msg RenderedNotification) (DeliveryReceipt, error)
}

// InAppAdapter fans out live toast/inbox notifications over SSEHub.
type InAppAdapter struct {
	hub *SSEHub
}

// NewInAppAdapter creates an InAppAdapter backed by hub.
func NewInAppAdapter(hub *SSEHub) *InAppAdapter {
	return &InAppAdapter{hub: hub}
}

// Channel returns ChannelInApp.
func (a *InAppAdapter) Channel() ChannelKind { return ChannelInApp }

// Deliver pushes an SSE event to active subscribers (unless msg.Silent is set during quiet hours).
func (a *InAppAdapter) Deliver(_ context.Context, msg RenderedNotification) (DeliveryReceipt, error) {
	now := time.Now().UTC()
	if !msg.Silent && a.hub != nil {
		raw, err := json.Marshal(msg)
		if err != nil {
			return DeliveryReceipt{}, fmt.Errorf("marshal in-app sse payload: %w", err)
		}
		a.hub.Publish(msg.TenantID, msg.PrincipalID, SSEEvent{
			ID:    msg.NotificationID,
			Event: "notification",
			Data:  raw,
		})
	}
	return DeliveryReceipt{
		Channel:           ChannelInApp,
		ProviderMessageID: msg.NotificationID,
		DeliveredAt:       now,
	}, nil
}

// EmailMessage represents an RFC 5322 threaded email ready for SMTP/SES/Postmark transport.
type EmailMessage struct {
	To          string
	Subject     string
	Body        string
	MessageID   string
	InReplyTo   string
	References  string
	DeepLinkURL string
}

// EmailSender abstracts the underlying SMTP/SES/Postmark transport.
type EmailSender interface {
	SendEmail(ctx context.Context, msg EmailMessage) (string, error)
}

// NoopEmailSender is a default EmailSender for local dev/tests when no relay is configured.
type NoopEmailSender struct{}

// SendEmail returns a deterministic local receipt without external network I/O.
func (NoopEmailSender) SendEmail(_ context.Context, msg EmailMessage) (string, error) {
	return "local-email:" + msg.MessageID, nil
}

// EmailAdapter delivers human notifications with deterministic RFC 5322 PR threading headers.
type EmailAdapter struct {
	domain string
	sender EmailSender
}

// NewEmailAdapter constructs an EmailAdapter with an RFC 5322 Message-ID domain and sender.
func NewEmailAdapter(domain string, sender EmailSender) *EmailAdapter {
	if strings.TrimSpace(domain) == "" {
		domain = "notify.stravin.dev"
	}
	if sender == nil {
		sender = NoopEmailSender{}
	}
	return &EmailAdapter{domain: domain, sender: sender}
}

// Channel returns ChannelEmail.
func (a *EmailAdapter) Channel() ChannelKind { return ChannelEmail }

// ThreadMessageID deterministically derives an RFC 5322 thread anchor from threadKey.
func (a *EmailAdapter) ThreadMessageID(threadKey string) string {
	sum := sha256.Sum256([]byte(threadKey))
	return fmt.Sprintf("<thread-%s@%s>", hex.EncodeToString(sum[:12]), a.domain)
}

// Deliver constructs an RFC 5322 threaded email and dispatches it via EmailSender.
func (a *EmailAdapter) Deliver(ctx context.Context, msg RenderedNotification) (DeliveryReceipt, error) {
	rawID, err := id.NewID()
	if err != nil {
		return DeliveryReceipt{}, err
	}
	threadAnchor := a.ThreadMessageID(msg.ThreadKey)
	emailMsg := EmailMessage{
		To:          msg.PrincipalID,
		Subject:     msg.Title,
		Body:        fmt.Sprintf("%s\n\n%s", msg.BodySnippet, msg.DeepLinkURL),
		MessageID:   fmt.Sprintf("<ntf-%s@%s>", rawID, a.domain),
		InReplyTo:   threadAnchor,
		References:  threadAnchor,
		DeepLinkURL: msg.DeepLinkURL,
	}
	providerID, err := a.sender.SendEmail(ctx, emailMsg)
	if err != nil {
		return DeliveryReceipt{}, fmt.Errorf("send email: %w", err)
	}
	return DeliveryReceipt{
		Channel:           ChannelEmail,
		ProviderMessageID: providerID,
		DeliveredAt:       time.Now().UTC(),
	}, nil
}

// SlackAdapter posts notifications to a Slack incoming webhook using an SSRF-safe HTTP client.
type SlackAdapter struct {
	webhookURL string
	ssrfCfg    webhooks.SSRFConfig
	client     *http.Client
}

// NewSlackAdapter creates a SlackAdapter with SSRF-safe dialing.
func NewSlackAdapter(webhookURL string, ssrfCfg webhooks.SSRFConfig) *SlackAdapter {
	return &SlackAdapter{
		webhookURL: strings.TrimSpace(webhookURL),
		ssrfCfg:    ssrfCfg,
		client:     webhooks.NewSafeHTTPClient(ssrfCfg, 10*time.Second),
	}
}

// Channel returns ChannelSlack.
func (a *SlackAdapter) Channel() ChannelKind { return ChannelSlack }

// Deliver sends a compact Slack payload via the SSRF-safe HTTP client.
func (a *SlackAdapter) Deliver(ctx context.Context, msg RenderedNotification) (DeliveryReceipt, error) {
	if a.webhookURL == "" {
		return DeliveryReceipt{}, fmt.Errorf("%w: slack webhook url not configured", ErrInvalidArgument)
	}
	if _, err := webhooks.ValidateWebhookURL(a.webhookURL, a.ssrfCfg); err != nil {
		return DeliveryReceipt{}, err
	}
	payload := map[string]any{
		"text": fmt.Sprintf("*%s*\n%s\n%s", msg.Title, msg.BodySnippet, msg.DeepLinkURL),
	}
	return postChatWebhook(ctx, a.client, a.webhookURL, ChannelSlack, payload)
}

// TeamsAdapter posts notifications to a Microsoft Teams webhook using an SSRF-safe HTTP client.
type TeamsAdapter struct {
	webhookURL string
	ssrfCfg    webhooks.SSRFConfig
	client     *http.Client
}

// NewTeamsAdapter creates a TeamsAdapter with SSRF-safe dialing.
func NewTeamsAdapter(webhookURL string, ssrfCfg webhooks.SSRFConfig) *TeamsAdapter {
	return &TeamsAdapter{
		webhookURL: strings.TrimSpace(webhookURL),
		ssrfCfg:    ssrfCfg,
		client:     webhooks.NewSafeHTTPClient(ssrfCfg, 10*time.Second),
	}
}

// Channel returns ChannelTeams.
func (a *TeamsAdapter) Channel() ChannelKind { return ChannelTeams }

// Deliver sends a Microsoft Teams card payload via the SSRF-safe HTTP client.
func (a *TeamsAdapter) Deliver(ctx context.Context, msg RenderedNotification) (DeliveryReceipt, error) {
	if a.webhookURL == "" {
		return DeliveryReceipt{}, fmt.Errorf("%w: teams webhook url not configured", ErrInvalidArgument)
	}
	if _, err := webhooks.ValidateWebhookURL(a.webhookURL, a.ssrfCfg); err != nil {
		return DeliveryReceipt{}, err
	}
	payload := map[string]any{
		"@type":   "MessageCard",
		"summary": msg.Title,
		"title":   msg.Title,
		"text":    fmt.Sprintf("%s\n\n%s", msg.BodySnippet, msg.DeepLinkURL),
	}
	return postChatWebhook(ctx, a.client, a.webhookURL, ChannelTeams, payload)
}

func postChatWebhook(
	ctx context.Context,
	client *http.Client,
	targetURL string,
	channel ChannelKind,
	payload map[string]any,
) (DeliveryReceipt, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return DeliveryReceipt{}, fmt.Errorf("marshal %s payload: %w", channel, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(body))
	if err != nil {
		return DeliveryReceipt{}, fmt.Errorf("build %s request: %w", channel, err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return DeliveryReceipt{}, fmt.Errorf("deliver %s webhook: %w", channel, err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return DeliveryReceipt{}, fmt.Errorf("%s webhook returned HTTP %d", channel, resp.StatusCode)
	}
	receiptID, _ := id.NewID()
	return DeliveryReceipt{
		Channel:           channel,
		ProviderMessageID: string(channel) + "_" + receiptID,
		DeliveredAt:       time.Now().UTC(),
	}, nil
}
