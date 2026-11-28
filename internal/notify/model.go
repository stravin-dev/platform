// Package notify implements stravin-notify: human-facing notifications running in parallel
// to stravin-webhooks, with per-user preferences, quiet hours, digest batching, RBAC
// leak-prevention via stravin-auth, live in-app inbox + SSE push, and pluggable ChannelAdapters.
package notify

import (
	"errors"
	"time"
)

// Sentinel errors for stravin-notify.
var (
	ErrNotFound         = errors.New("notification resource not found")
	ErrInvalidArgument  = errors.New("invalid notification argument")
	ErrMissingPrincipal = errors.New("principal_id is required")
	ErrTenantMismatch   = errors.New("tenant_id mismatch")
)

// PrincipalHeaderName is the HTTP header carrying the authenticated principal identifier.
const PrincipalHeaderName = "X-Stravin-Principal-ID"

// NotificationLevel controls a user's subscription threshold.
type NotificationLevel string

const (
	NotificationLevelWatch         NotificationLevel = "watch"
	NotificationLevelParticipating NotificationLevel = "participating"
	NotificationLevelMention       NotificationLevel = "mention"
	NotificationLevelMute          NotificationLevel = "mute"
)

// DigestCadence controls instant vs batched external delivery.
type DigestCadence string

const (
	DigestCadenceInstant DigestCadence = "instant"
	DigestCadenceHourly  DigestCadence = "hourly"
	DigestCadenceDaily   DigestCadence = "daily"
)

// InboxItemState represents the read/unread/archived state of an in-app notification.
type InboxItemState string

const (
	InboxItemStateUnread   InboxItemState = "unread"
	InboxItemStateRead     InboxItemState = "read"
	InboxItemStateArchived InboxItemState = "archived"
)

// ChannelKind identifies a pluggable notification delivery channel.
type ChannelKind string

const (
	ChannelInApp   ChannelKind = "in_app"
	ChannelEmail   ChannelKind = "email"
	ChannelWebPush ChannelKind = "web_push"
	ChannelSlack   ChannelKind = "slack"
	ChannelTeams   ChannelKind = "teams"
	ChannelDiscord ChannelKind = "discord"
)

// ChannelDeliveryStatus represents the delivery outcome on a channel.
type ChannelDeliveryStatus string

const (
	ChannelDeliveryStatusPending        ChannelDeliveryStatus = "pending"
	ChannelDeliveryStatusDelivered      ChannelDeliveryStatus = "delivered"
	ChannelDeliveryStatusHeldQuietHours ChannelDeliveryStatus = "held_quiet_hours"
	ChannelDeliveryStatusDroppedRBAC    ChannelDeliveryStatus = "dropped_rbac"
	ChannelDeliveryStatusFailed         ChannelDeliveryStatus = "failed"
	ChannelDeliveryStatusDeadLettered   ChannelDeliveryStatus = "dead_lettered"
)

// QuietHours defines a user's local quiet window.
type QuietHours struct {
	Enabled             bool   `json:"enabled"`
	StartLocal          string `json:"start_local"`
	EndLocal            string `json:"end_local"`
	Timezone            string `json:"timezone"`
	AllowSecurityAlerts bool   `json:"allow_security_alerts"`
}

// Preferences holds per-user (and optional per-repo) notification settings.
type Preferences struct {
	ID            string               `json:"id"`
	TenantID      string               `json:"tenant_id"`
	PrincipalID   string               `json:"principal_id"`
	RepoID        string               `json:"repo_id,omitempty"`
	DefaultLevel  NotificationLevel    `json:"default_level"`
	QuietHours    QuietHours           `json:"quiet_hours"`
	DigestCadence DigestCadence        `json:"digest_cadence"`
	Channels      map[ChannelKind]bool `json:"channels"`
	CreatedAt     time.Time            `json:"created_at"`
	UpdatedAt     time.Time            `json:"updated_at"`
}

// InboxItem is a persisted human-facing notification in a user's in-app inbox.
type InboxItem struct {
	ID          string         `json:"notification_id"`
	TenantID    string         `json:"tenant_id"`
	PrincipalID string         `json:"principal_id"`
	RepoID      string         `json:"repo_id,omitempty"`
	EventID     string         `json:"event_id"`
	ThreadKey   string         `json:"thread_key"`
	TriggerType string         `json:"trigger_type"`
	Title       string         `json:"title"`
	BodySnippet string         `json:"body_snippet,omitempty"`
	DeepLinkURL string         `json:"deep_link_url,omitempty"`
	State       InboxItemState `json:"state"`
	CreatedAt   time.Time      `json:"created_at"`
	ReadAt      *time.Time     `json:"read_at,omitempty"`
	ArchivedAt  *time.Time     `json:"archived_at,omitempty"`
}

// ChannelDelivery tracks delivery status of an InboxItem across an individual channel.
type ChannelDelivery struct {
	ID                string                `json:"id"`
	TenantID          string                `json:"tenant_id"`
	InboxItemID       string                `json:"inbox_item_id"`
	PrincipalID       string                `json:"principal_id"`
	Channel           ChannelKind           `json:"channel"`
	Status            ChannelDeliveryStatus `json:"status"`
	ProviderMessageID string                `json:"provider_message_id,omitempty"`
	AttemptCount      int                   `json:"attempt_count"`
	ErrorMessage      string                `json:"error_message,omitempty"`
	CreatedAt         time.Time             `json:"created_at"`
	DeliveredAt       *time.Time            `json:"delivered_at,omitempty"`
}

// RenderedNotification is the channel-agnostic notification payload handed to ChannelAdapters.
type RenderedNotification struct {
	NotificationID string            `json:"notification_id"`
	TenantID       string            `json:"tenant_id"`
	PrincipalID    string            `json:"principal_id"`
	RepoID         string            `json:"repo_id,omitempty"`
	EventID        string            `json:"event_id"`
	ThreadKey      string            `json:"thread_key"`
	TriggerType    string            `json:"trigger_type"`
	Title          string            `json:"title"`
	BodySnippet    string            `json:"body_snippet,omitempty"`
	DeepLinkURL    string            `json:"deep_link_url,omitempty"`
	Silent         bool              `json:"silent,omitempty"`
	Metadata       map[string]string `json:"metadata,omitempty"`
	OccurredAt     time.Time         `json:"occurred_at"`
}

// DeliveryReceipt is returned by a ChannelAdapter upon successful delivery.
type DeliveryReceipt struct {
	Channel           ChannelKind `json:"channel"`
	ProviderMessageID string      `json:"provider_message_id"`
	DeliveredAt       time.Time   `json:"delivered_at"`
}

// NotificationEvent represents an inbound platform trigger event targeting candidate principals.
type NotificationEvent struct {
	EventID             string    `json:"event_id"`
	TenantID            string    `json:"tenant_id"`
	RepoID              string    `json:"repo_id,omitempty"`
	ThreadKey           string    `json:"thread_key"`
	TriggerType         string    `json:"trigger_type"`
	Title               string    `json:"title"`
	BodySnippet         string    `json:"body_snippet,omitempty"`
	DeepLinkURL         string    `json:"deep_link_url,omitempty"`
	CandidatePrincipals []string  `json:"candidate_principals"`
	MentionedPrincipals []string  `json:"mentioned_principals,omitempty"`
	RevokedPrincipalID  string    `json:"revoked_principal_id,omitempty"`
	OccurredAt          time.Time `json:"occurred_at"`
}

// DigestItem represents a notification held during quiet hours or buffered for digest batching.
type DigestItem struct {
	TenantID     string               `json:"tenant_id"`
	PrincipalID  string               `json:"principal_id"`
	RepoID       string               `json:"repo_id"`
	InboxItemID  string               `json:"inbox_item_id"`
	Channel      ChannelKind          `json:"channel"`
	Notification RenderedNotification `json:"notification"`
	QueuedAt     time.Time            `json:"queued_at"`
}

// OrgInviteEvent carries the payload of an auth.org.invite_created JetStream event.
// Token is sensitive and must never be emitted to structured logs.
type OrgInviteEvent struct {
	EventID        string    `json:"event_id"`
	TenantID       string    `json:"tenant_id"`
	OrgID          string    `json:"org_id"`
	OrgSlug        string    `json:"org_slug"`
	OrgDisplayName string    `json:"org_display_name"`
	InviteID       string    `json:"invite_id"`
	Email          string    `json:"email"`
	Role           string    `json:"role"`
	InvitedBy      string    `json:"invited_by"`
	Token          string    `json:"token"`
	ExpiresAt      time.Time `json:"expires_at"`
	OccurredAt     time.Time `json:"occurred_at"`
}
