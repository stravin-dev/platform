package webhooks

import (
	"context"
	"time"
)

// Store defines the Geo-Ready persistence contract for stravin-webhooks.
type Store interface {
	CreateEndpoint(ctx context.Context, ep Endpoint) error
	GetEndpoint(ctx context.Context, tenantID, endpointID string) (Endpoint, error)
	ListEndpoints(ctx context.Context, tenantID, repoID string) ([]Endpoint, error)
	UpdateEndpoint(ctx context.Context, ep Endpoint) error
	DeleteEndpoint(ctx context.Context, tenantID, endpointID string) error
	MatchEndpoints(ctx context.Context, tenantID, repoID, eventType string) ([]Endpoint, error)

	SaveDelivery(ctx context.Context, d Delivery) error
	GetDelivery(ctx context.Context, tenantID, deliveryID string) (Delivery, error)
	ListDeliveries(ctx context.Context, tenantID, endpointID string, status DeliveryStatus, limit int) ([]Delivery, error)

	SaveDLQEntry(ctx context.Context, entry DLQEntry) error
	GetDLQEntry(ctx context.Context, tenantID, dlqID string) (DLQEntry, error)
	GetDLQEntryByDeliveryID(ctx context.Context, tenantID, deliveryID string) (DLQEntry, error)
	ListDLQEntries(ctx context.Context, tenantID, repoID, endpointID string, limit int) ([]DLQEntry, error)
	MarkDLQReplayed(ctx context.Context, tenantID, dlqID string, replayedAt time.Time) error
}
