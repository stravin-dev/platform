// Package webhooks implements stravin-webhooks: machine-to-machine outbound HTTP webhook
// subscriptions, KMS/AES-GCM secret encryption, HMAC-SHA256 signing, SSRF-safe dialing,
// exponential-backoff retries, DLQ replay, and JetStream platform event fan-out.
package webhooks

import (
	"encoding/json"
	"errors"
	"time"
)

// Sentinel errors for stravin-webhooks domain and security boundaries.
var (
	ErrNotFound        = errors.New("webhook resource not found")
	ErrInvalidArgument = errors.New("invalid webhook argument")
	ErrTenantMismatch  = errors.New("tenant_id mismatch")
	ErrSSRFBlocked     = errors.New("outbound target blocked by SSRF policy")
	ErrInsecureScheme  = errors.New("webhook URL must use https scheme")
)

// DeliveryStatus represents the lifecycle state of an outbound webhook delivery.
type DeliveryStatus string

const (
	DeliveryStatusPending      DeliveryStatus = "pending"
	DeliveryStatusSuccess      DeliveryStatus = "success"
	DeliveryStatusRetrying     DeliveryStatus = "retrying"
	DeliveryStatusFailed       DeliveryStatus = "failed"
	DeliveryStatusBlockedSSRF  DeliveryStatus = "blocked_ssrf"
	DeliveryStatusDeadLettered DeliveryStatus = "dead_lettered"
)

// CircuitState represents the per-endpoint circuit breaker state.
type CircuitState string

const (
	CircuitStateClosed   CircuitState = "closed"
	CircuitStateOpen     CircuitState = "open"
	CircuitStateHalfOpen CircuitState = "half_open"
)

// Endpoint represents a customer webhook subscription scoped to a tenant and optional repo.
type Endpoint struct {
	ID                       string       `json:"endpoint_id"`
	TenantID                 string       `json:"tenant_id"`
	RepoID                   string       `json:"repo_id"`
	URL                      string       `json:"url"`
	Events                   []string     `json:"events"`
	RefGlobs                 []string     `json:"ref_globs,omitempty"`
	SigningSecretCiphertext  []byte       `json:"-"`
	PreviousSecretCiphertext []byte       `json:"-"`
	SecretRotatedAt          *time.Time   `json:"secret_rotated_at,omitempty"`
	Active                   bool         `json:"active"`
	MaxDeliveriesPerSecond   int          `json:"max_deliveries_per_second"`
	CircuitState             CircuitState `json:"circuit_state"`
	ConsecutiveFailures      int          `json:"consecutive_failures"`
	CircuitOpenedAt          *time.Time   `json:"circuit_opened_at,omitempty"`
	CreatedAt                time.Time    `json:"created_at"`
	UpdatedAt                time.Time    `json:"updated_at"`
}

// CreateEndpointInput carries parameters for creating a webhook endpoint.
type CreateEndpointInput struct {
	RepoID                 string   `json:"repo_id"`
	URL                    string   `json:"url"`
	Events                 []string `json:"events"`
	RefGlobs               []string `json:"ref_globs,omitempty"`
	Active                 *bool    `json:"active,omitempty"`
	MaxDeliveriesPerSecond int      `json:"max_deliveries_per_second,omitempty"`
}

// CreateEndpointResult returns the created endpoint and one-time plaintext signing secret.
type CreateEndpointResult struct {
	Endpoint          Endpoint `json:"endpoint"`
	SigningSecretOnce string   `json:"signing_secret_once"`
}

// UpdateEndpointInput carries mutable fields for updating an existing webhook endpoint.
type UpdateEndpointInput struct {
	EndpointID             string   `json:"-"`
	URL                    string   `json:"url,omitempty"`
	Events                 []string `json:"events,omitempty"`
	RefGlobs               []string `json:"ref_globs,omitempty"`
	Active                 *bool    `json:"active,omitempty"`
	MaxDeliveriesPerSecond int      `json:"max_deliveries_per_second,omitempty"`
	RotateSecret           bool     `json:"rotate_secret,omitempty"`
}

// UpdateEndpointResult returns the updated endpoint and optional rotated secret.
type UpdateEndpointResult struct {
	Endpoint          Endpoint `json:"endpoint"`
	SigningSecretOnce string   `json:"signing_secret_once,omitempty"`
}

// Delivery records the outcome of an outbound webhook delivery attempt series.
type Delivery struct {
	ID                  string            `json:"delivery_id"`
	TenantID            string            `json:"tenant_id"`
	EndpointID          string            `json:"endpoint_id"`
	EventID             string            `json:"event_id"`
	EventType           string            `json:"event_type"`
	Status              DeliveryStatus    `json:"status"`
	AttemptCount        int               `json:"attempt_count"`
	HTTPStatusCode      int               `json:"http_status_code"`
	LatencyMS           int               `json:"latency_ms"`
	ErrorClass          string            `json:"error_class,omitempty"`
	ErrorMessage        string            `json:"error_message,omitempty"`
	RequestHeaders      map[string]string `json:"request_headers,omitempty"`
	ResponseBodySnippet string            `json:"response_body_snippet,omitempty"`
	TraceID             string            `json:"trace_id,omitempty"`
	CreatedAt           time.Time         `json:"created_at"`
	CompletedAt         *time.Time        `json:"completed_at,omitempty"`
}

// DLQEntry stores an exhausted or failed webhook delivery eligible for manual replay.
type DLQEntry struct {
	ID             string          `json:"id"`
	TenantID       string          `json:"tenant_id"`
	EndpointID     string          `json:"endpoint_id"`
	DeliveryID     string          `json:"delivery_id"`
	EventID        string          `json:"event_id"`
	EventType      string          `json:"event_type"`
	PayloadJSON    json.RawMessage `json:"payload_json"`
	FailureReason  string          `json:"failure_reason"`
	AttemptCount   int             `json:"attempt_count"`
	DeadLetteredAt time.Time       `json:"dead_lettered_at"`
	ReplayedAt     *time.Time      `json:"replayed_at,omitempty"`
}

// OutboundPayload is the public-safe JSON body signed and POSTed to customer webhook URLs.
type OutboundPayload struct {
	EventID       string          `json:"event_id"`
	EventType     string          `json:"event_type"`
	SchemaVersion string          `json:"schema_version"`
	OccurredAt    time.Time       `json:"occurred_at"`
	TenantID      string          `json:"tenant_id"`
	RepoID        string          `json:"repo_id,omitempty"`
	Truncated     bool            `json:"truncated,omitempty"`
	Data          json.RawMessage `json:"data"`
}
