package notify

import (
	"context"
	"time"
)

// Store defines the Geo-Ready persistence contract for stravin-notify.
type Store interface {
	GetPreferences(ctx context.Context, tenantID, principalID, repoID string) (Preferences, error)
	UpsertPreferences(ctx context.Context, prefs Preferences) error

	CreateInboxItem(ctx context.Context, item InboxItem) (created bool, err error)
	ListInboxItems(ctx context.Context, tenantID, principalID string, state InboxItemState, limit int) (items []InboxItem, unreadCount int, err error)
	MarkInboxItemRead(ctx context.Context, tenantID, principalID, itemID string, readAt time.Time) (InboxItem, error)
	MarkAllInboxRead(ctx context.Context, tenantID, principalID string, before time.Time) (int, error)
	ArchiveInboxItem(ctx context.Context, tenantID, principalID, itemID string, archivedAt time.Time) (InboxItem, error)

	SaveChannelDelivery(ctx context.Context, d ChannelDelivery) error
	ListChannelDeliveries(ctx context.Context, tenantID, inboxItemID string, limit int) ([]ChannelDelivery, error)
}
