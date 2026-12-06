package webhooks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"stravin.dev/platform/pkg/events"
	"stravin.dev/platform/pkg/id"
	"stravin.dev/platform/pkg/tenant"
)

const (
	maxResponseSnippetBytes = 64 << 10 // 64 KiB max read per spec
	circuitFailureThreshold = 50
	defaultMaxDeliveriesSec = 25
	defaultDeliveryTimeout  = 10 * time.Second
)

// BackoffPolicy configures exponential retry backoff for transient delivery failures.
type BackoffPolicy struct {
	MaxAttempts int
	BaseDelay   time.Duration
	MaxDelay    time.Duration
	Sleep       func(ctx context.Context, d time.Duration) error
}

// DefaultBackoffPolicy returns production retry backoff settings.
func DefaultBackoffPolicy() BackoffPolicy {
	return BackoffPolicy{
		MaxAttempts: 5,
		BaseDelay:   1 * time.Second,
		MaxDelay:    2 * time.Minute,
		Sleep:       sleepWithContext,
	}
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (p BackoffPolicy) delayForAttempt(attempt int) time.Duration {
	base := p.BaseDelay
	if base <= 0 {
		base = time.Second
	}
	shift := attempt - 1
	if shift < 0 {
		shift = 0
	}
	if shift > 10 {
		shift = 10
	}
	d := base << shift
	if p.MaxDelay > 0 && d > p.MaxDelay {
		return p.MaxDelay
	}
	return d
}

// ServiceOption customizes a Service instance.
type ServiceOption func(*Service)

// WithSSRFConfig configures URL/socket SSRF policy and rebuilds the outbound HTTP client.
func WithSSRFConfig(cfg SSRFConfig) ServiceOption {
	return func(s *Service) {
		s.ssrfCfg = cfg
		s.httpClient = NewSafeHTTPClient(cfg, defaultDeliveryTimeout)
	}
}

// WithCipher configures the SecretCipher used to encrypt signing secrets at rest.
func WithCipher(c SecretCipher) ServiceOption {
	return func(s *Service) {
		if c != nil {
			s.cipher = c
		}
	}
}

// WithBackoff configures retry backoff behavior (useful for fast deterministic tests).
func WithBackoff(b BackoffPolicy) ServiceOption {
	return func(s *Service) {
		if b.MaxAttempts > 0 {
			s.backoff = b
		}
	}
}

// WithHTTPClient injects a custom HTTP client (e.g. for specialized transport testing).
func WithHTTPClient(c *http.Client) ServiceOption {
	return func(s *Service) {
		if c != nil {
			s.httpClient = c
		}
	}
}

// WithLogger sets the structured logger for delivery diagnostics.
func WithLogger(l *slog.Logger) ServiceOption {
	return func(s *Service) {
		if l != nil {
			s.logger = l
		}
	}
}

// Service implements webhook endpoint CRUD, HMAC-signed SSRF-safe delivery,
// per-endpoint delivery serialization, exponential backoff retries, and DLQ replay.
type Service struct {
	store      Store
	cipher     SecretCipher
	ssrfCfg    SSRFConfig
	httpClient *http.Client
	backoff    BackoffPolicy
	logger     *slog.Logger

	// endpointLocks serializes per-endpoint deliveries so each endpoint has an isolated queue
	// and slow customers never block other endpoints or tenants.
	endpointLocks sync.Map // map[string]*sync.Mutex
}

// NewService constructs a Service backed by store.
func NewService(store Store, opts ...ServiceOption) (*Service, error) {
	if store == nil {
		return nil, fmt.Errorf("%w: store is required", ErrInvalidArgument)
	}
	c, err := NewAESGCMCipher(nil)
	if err != nil {
		return nil, err
	}
	ssrfCfg := DefaultProductionSSRFConfig()
	svc := &Service{
		store:      store,
		cipher:     c,
		ssrfCfg:    ssrfCfg,
		httpClient: NewSafeHTTPClient(ssrfCfg, defaultDeliveryTimeout),
		backoff:    DefaultBackoffPolicy(),
		logger:     slog.Default(),
	}
	for _, opt := range opts {
		opt(svc)
	}
	if svc.backoff.Sleep == nil {
		svc.backoff.Sleep = sleepWithContext
	}
	return svc, nil
}

func (s *Service) endpointLock(tenantID, endpointID string) *sync.Mutex {
	key := compositeKey(tenantID, endpointID)
	val, _ := s.endpointLocks.LoadOrStore(key, &sync.Mutex{})
	return val.(*sync.Mutex)
}

// CreateEndpoint validates, encrypts a fresh signing secret, and persists a webhook endpoint.
func (s *Service) CreateEndpoint(ctx context.Context, in CreateEndpointInput) (CreateEndpointResult, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return CreateEndpointResult{}, err
	}
	if _, err := ValidateWebhookURL(in.URL, s.ssrfCfg); err != nil {
		return CreateEndpointResult{}, err
	}
	if len(in.Events) == 0 {
		return CreateEndpointResult{}, fmt.Errorf("%w: at least one subscribed event is required", ErrInvalidArgument)
	}

	rawID, err := id.NewID()
	if err != nil {
		return CreateEndpointResult{}, err
	}
	endpointID := "whep_" + rawID
	secret, err := GenerateSigningSecret()
	if err != nil {
		return CreateEndpointResult{}, err
	}
	ciphertext, err := s.cipher.Encrypt([]byte(secret), EndpointSecretAAD(tenantID, endpointID))
	if err != nil {
		return CreateEndpointResult{}, fmt.Errorf("encrypt signing secret: %w", err)
	}

	repoID := strings.TrimSpace(in.RepoID)
	if repoID == "" {
		repoID = "*"
	}
	active := true
	if in.Active != nil {
		active = *in.Active
	}
	maxDPS := in.MaxDeliveriesPerSecond
	if maxDPS <= 0 {
		maxDPS = defaultMaxDeliveriesSec
	}

	now := time.Now().UTC()
	ep := Endpoint{
		ID:                      endpointID,
		TenantID:                tenantID,
		RepoID:                  repoID,
		URL:                     strings.TrimSpace(in.URL),
		Events:                  in.Events,
		RefGlobs:                in.RefGlobs,
		SigningSecretCiphertext: ciphertext,
		Active:                  active,
		MaxDeliveriesPerSecond:  maxDPS,
		CircuitState:            CircuitStateClosed,
		CreatedAt:               now,
		UpdatedAt:               now,
	}
	if err := s.store.CreateEndpoint(ctx, ep); err != nil {
		return CreateEndpointResult{}, err
	}
	return CreateEndpointResult{
		Endpoint:          ep,
		SigningSecretOnce: secret,
	}, nil
}

// GetEndpoint retrieves an endpoint scoped to the caller's tenant.
func (s *Service) GetEndpoint(ctx context.Context, endpointID string) (Endpoint, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return Endpoint{}, err
	}
	return s.store.GetEndpoint(ctx, tenantID, endpointID)
}

// ListEndpoints returns endpoints for the caller's tenant (optionally filtered by repoID).
func (s *Service) ListEndpoints(ctx context.Context, repoID string) ([]Endpoint, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	return s.store.ListEndpoints(ctx, tenantID, repoID)
}

// UpdateEndpoint modifies an existing endpoint and optionally rotates its signing secret.
func (s *Service) UpdateEndpoint(ctx context.Context, in UpdateEndpointInput) (UpdateEndpointResult, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return UpdateEndpointResult{}, err
	}
	ep, err := s.store.GetEndpoint(ctx, tenantID, in.EndpointID)
	if err != nil {
		return UpdateEndpointResult{}, err
	}
	if in.URL != "" {
		if _, err := ValidateWebhookURL(in.URL, s.ssrfCfg); err != nil {
			return UpdateEndpointResult{}, err
		}
		ep.URL = strings.TrimSpace(in.URL)
	}
	if len(in.Events) > 0 {
		ep.Events = in.Events
	}
	if in.RefGlobs != nil {
		ep.RefGlobs = in.RefGlobs
	}
	if in.Active != nil {
		ep.Active = *in.Active
	}
	if in.MaxDeliveriesPerSecond > 0 {
		ep.MaxDeliveriesPerSecond = in.MaxDeliveriesPerSecond
	}

	var rotatedSecret string
	now := time.Now().UTC()
	if in.RotateSecret {
		rotatedSecret, err = GenerateSigningSecret()
		if err != nil {
			return UpdateEndpointResult{}, err
		}
		ciphertext, encErr := s.cipher.Encrypt([]byte(rotatedSecret), EndpointSecretAAD(ep.TenantID, ep.ID))
		if encErr != nil {
			return UpdateEndpointResult{}, fmt.Errorf("encrypt rotated secret: %w", encErr)
		}
		ep.PreviousSecretCiphertext = ep.SigningSecretCiphertext
		ep.SigningSecretCiphertext = ciphertext
		ep.SecretRotatedAt = &now
	}
	ep.UpdatedAt = now
	if err := s.store.UpdateEndpoint(ctx, ep); err != nil {
		return UpdateEndpointResult{}, err
	}
	return UpdateEndpointResult{
		Endpoint:          ep,
		SigningSecretOnce: rotatedSecret,
	}, nil
}

// DeleteEndpoint removes a webhook endpoint scoped to the caller's tenant.
func (s *Service) DeleteEndpoint(ctx context.Context, endpointID string) error {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return err
	}
	return s.store.DeleteEndpoint(ctx, tenantID, endpointID)
}

// PingEndpoint sends a synthetic webhooks.ping event to verify connectivity and HMAC signing.
func (s *Service) PingEndpoint(ctx context.Context, endpointID string) (Delivery, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return Delivery{}, err
	}
	ep, err := s.store.GetEndpoint(ctx, tenantID, endpointID)
	if err != nil {
		return Delivery{}, err
	}
	rawEventID, err := id.NewID()
	if err != nil {
		return Delivery{}, err
	}
	env := events.Envelope{
		EventID:    "evt_" + rawEventID,
		EventType:  "webhooks.ping",
		TenantID:   tenantID,
		RepoID:     ep.RepoID,
		OccurredAt: time.Now().UTC(),
		Payload:    json.RawMessage(`{"zen":"stravin-webhooks ping"}`),
	}
	return s.deliverToEndpoint(ctx, ep, env)
}

// FanOutEvent matches all active subscriptions for env and delivers concurrently across endpoints
// while preserving per-endpoint ordering via endpoint locks.
func (s *Service) FanOutEvent(ctx context.Context, env events.Envelope) ([]Delivery, error) {
	if strings.TrimSpace(env.TenantID) == "" || strings.TrimSpace(env.EventType) == "" {
		return nil, fmt.Errorf("%w: tenant_id and event_type are required", ErrInvalidArgument)
	}
	matchRepo := strings.TrimSpace(env.RepoID)
	if matchRepo == "" || matchRepo == "_" {
		matchRepo = "*"
	}
	endpoints, err := s.store.MatchEndpoints(ctx, env.TenantID, matchRepo, env.EventType)
	if err != nil {
		return nil, err
	}
	if len(endpoints) == 0 {
		return nil, nil
	}

	deliveries := make([]Delivery, len(endpoints))
	var wg sync.WaitGroup
	for i, ep := range endpoints {
		wg.Add(1)
		go func(idx int, target Endpoint) {
			defer wg.Done()
			d, delErr := s.deliverToEndpoint(ctx, target, env)
			if delErr != nil {
				s.logger.Warn("webhook delivery failed", "endpoint_id", target.ID, "event_id", env.EventID, "err", delErr)
			}
			deliveries[idx] = d
		}(i, ep)
	}
	wg.Wait()
	return deliveries, nil
}

// ListDeliveries returns delivery history for an endpoint within the caller's tenant.
func (s *Service) ListDeliveries(ctx context.Context, endpointID string, status DeliveryStatus, limit int) ([]Delivery, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	return s.store.ListDeliveries(ctx, tenantID, endpointID, status, limit)
}

// GetDLQEntry retrieves a dead-lettered webhook entry by DLQ ID or Delivery ID scoped to the caller's tenant.
func (s *Service) GetDLQEntry(ctx context.Context, dlqOrDeliveryID string) (DLQEntry, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return DLQEntry{}, err
	}
	entry, err := s.store.GetDLQEntry(ctx, tenantID, dlqOrDeliveryID)
	if errors.Is(err, ErrNotFound) {
		entry, err = s.store.GetDLQEntryByDeliveryID(ctx, tenantID, dlqOrDeliveryID)
	}
	if err != nil {
		return DLQEntry{}, err
	}
	return entry, nil
}

// ListDLQEntries lists dead-lettered webhook deliveries scoped to repoID within the caller's tenant.
// Pass repoID="*" only for tenant-wide org-admin queries. When endpointID is provided, it must belong to repoID.
func (s *Service) ListDLQEntries(ctx context.Context, repoID, endpointID string, limit int) ([]DLQEntry, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	repoID = strings.TrimSpace(repoID)
	endpointID = strings.TrimSpace(endpointID)
	if repoID == "" {
		return nil, fmt.Errorf("%w: repo_id is required", ErrInvalidArgument)
	}
	if endpointID != "" {
		ep, epErr := s.store.GetEndpoint(ctx, tenantID, endpointID)
		if epErr != nil {
			return nil, epErr
		}
		if repoID != "*" && ep.RepoID != repoID {
			return nil, ErrNotFound
		}
	}
	return s.store.ListDLQEntries(ctx, tenantID, repoID, endpointID, limit)
}

// ReplayDLQ re-enqueues and delivers a dead-lettered webhook entry by DLQ ID or Delivery ID,
// generating a fresh X-Stravin-Delivery ID while preserving the original event_id and payload.
func (s *Service) ReplayDLQ(ctx context.Context, dlqOrDeliveryID string) (Delivery, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return Delivery{}, err
	}
	entry, err := s.GetDLQEntry(ctx, dlqOrDeliveryID)
	if err != nil {
		return Delivery{}, err
	}
	ep, err := s.store.GetEndpoint(ctx, tenantID, entry.EndpointID)
	if err != nil {
		return Delivery{}, err
	}

	d, err := s.deliverRawPayload(ctx, ep, entry.EventID, entry.EventType, entry.PayloadJSON)
	if err == nil && d.Status == DeliveryStatusSuccess {
		_ = s.store.MarkDLQReplayed(ctx, tenantID, entry.ID, time.Now().UTC())
	}
	return d, err
}

func (s *Service) deliverToEndpoint(ctx context.Context, ep Endpoint, env events.Envelope) (Delivery, error) {
	if !tenant.Match(ep.TenantID, env.TenantID) {
		return Delivery{}, ErrTenantMismatch
	}
	sanitized, truncated := SanitizeEventData(env.Payload)
	occurred := env.OccurredAt
	if occurred.IsZero() {
		occurred = time.Now().UTC()
	}
	outbound := OutboundPayload{
		EventID:       env.EventID,
		EventType:     env.EventType,
		SchemaVersion: "1.0",
		OccurredAt:    occurred,
		TenantID:      env.TenantID,
		RepoID:        env.RepoID,
		Truncated:     truncated,
		Data:          sanitized,
	}
	body, err := json.Marshal(outbound)
	if err != nil {
		return Delivery{}, fmt.Errorf("marshal outbound payload: %w", err)
	}
	return s.deliverRawPayload(ctx, ep, env.EventID, env.EventType, body)
}

func (s *Service) deliverRawPayload(ctx context.Context, ep Endpoint, eventID, eventType string, body []byte) (Delivery, error) {
	mu := s.endpointLock(ep.TenantID, ep.ID)
	mu.Lock()
	defer mu.Unlock()

	rawDelID, err := id.NewID()
	if err != nil {
		return Delivery{}, err
	}
	deliveryID := "whdel_" + rawDelID
	secretBytes, err := s.cipher.Decrypt(ep.SigningSecretCiphertext, EndpointSecretAAD(ep.TenantID, ep.ID))
	if err != nil {
		return Delivery{}, fmt.Errorf("decrypt signing secret: %w", err)
	}
	secret := string(secretBytes)

	traceID := ""
	if sc := trace.SpanContextFromContext(ctx); sc.HasTraceID() {
		traceID = sc.TraceID().String()
	}

	now := time.Now().UTC()
	delivery := Delivery{
		ID:         deliveryID,
		TenantID:   ep.TenantID,
		EndpointID: ep.ID,
		EventID:    eventID,
		EventType:  eventType,
		Status:     DeliveryStatusPending,
		TraceID:    traceID,
		CreatedAt:  now,
	}

	maxAttempts := s.backoff.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = 1
	}

	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if attempt > 1 {
			delivery.Status = DeliveryStatusRetrying
			_ = s.store.SaveDelivery(ctx, delivery)
			if sleepErr := s.backoff.Sleep(ctx, s.backoff.delayForAttempt(attempt-1)); sleepErr != nil {
				lastErr = sleepErr
				break
			}
		}

		delivery.AttemptCount = attempt
		ts := strconv.FormatInt(time.Now().UTC().Unix(), 10)
		sig := SignPayload(secret, body)

		headers := map[string]string{
			"Content-Type":             "application/json",
			"User-Agent":               "Stravin-Webhooks/1.0",
			"X-Stravin-Event":          eventType,
			"X-Stravin-Event-ID":       eventID,
			"X-Stravin-Delivery":       deliveryID,
			"X-Stravin-Priority":       EventPriority(eventType),
			"X-Stravin-Timestamp":      ts,
			"X-Stravin-Schema-Version": "1.0",
			"X-Stravin-Signature-256":  sig,
		}
		delivery.RequestHeaders = redactHeaders(headers)

		if _, valErr := ValidateWebhookURL(ep.URL, s.ssrfCfg); valErr != nil {
			delivery.Status = DeliveryStatusBlockedSSRF
			delivery.ErrorClass = "ssrf_blocked"
			delivery.ErrorMessage = valErr.Error()
			done := time.Now().UTC()
			delivery.CompletedAt = &done
			_ = s.store.SaveDelivery(ctx, delivery)
			return delivery, valErr
		}

		req, reqErr := http.NewRequestWithContext(ctx, http.MethodPost, ep.URL, bytes.NewReader(body))
		if reqErr != nil {
			lastErr = reqErr
			delivery.ErrorClass = "request_build_error"
			delivery.ErrorMessage = reqErr.Error()
			break
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}

		start := time.Now()
		resp, doErr := s.httpClient.Do(req)
		delivery.LatencyMS = int(time.Since(start).Milliseconds())

		if doErr != nil {
			lastErr = doErr
			if errors.Is(doErr, ErrSSRFBlocked) || errors.Is(doErr, ErrInsecureScheme) {
				delivery.Status = DeliveryStatusBlockedSSRF
				delivery.ErrorClass = "ssrf_blocked"
				delivery.ErrorMessage = "outbound target blocked by SSRF policy"
				done := time.Now().UTC()
				delivery.CompletedAt = &done
				_ = s.store.SaveDelivery(ctx, delivery)
				return delivery, doErr
			}
			delivery.ErrorClass = "network_error"
			delivery.ErrorMessage = doErr.Error()
			continue
		}

		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, maxResponseSnippetBytes))
		_ = resp.Body.Close()

		delivery.HTTPStatusCode = resp.StatusCode
		delivery.ResponseBodySnippet = string(snippet)

		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			delivery.Status = DeliveryStatusSuccess
			delivery.ErrorClass = ""
			delivery.ErrorMessage = ""
			done := time.Now().UTC()
			delivery.CompletedAt = &done
			_ = s.store.SaveDelivery(ctx, delivery)
			s.recordEndpointSuccess(ctx, ep)
			recordWebhookDeliveryMetric(ctx, delivery.Status)
			return delivery, nil
		}

		lastErr = fmt.Errorf("webhook target returned HTTP %d", resp.StatusCode)
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			delivery.ErrorClass = fmt.Sprintf("http_%d", resp.StatusCode)
			delivery.ErrorMessage = lastErr.Error()
			continue
		}

		// Non-retryable 4xx client error.
		delivery.Status = DeliveryStatusFailed
		delivery.ErrorClass = fmt.Sprintf("http_%d", resp.StatusCode)
		delivery.ErrorMessage = lastErr.Error()
		break
	}

	// Exhausted retries or non-retryable failure: move to DLQ.
	done := time.Now().UTC()
	delivery.CompletedAt = &done
	if delivery.Status != DeliveryStatusFailed {
		delivery.Status = DeliveryStatusDeadLettered
	}
	_ = s.store.SaveDelivery(ctx, delivery)
	s.recordEndpointFailure(ctx, ep)
	recordWebhookDeliveryMetric(ctx, delivery.Status)

	dlqRawID, _ := id.NewID()
	reason := delivery.ErrorMessage
	if reason == "" && lastErr != nil {
		reason = lastErr.Error()
	}
	_ = s.store.SaveDLQEntry(ctx, DLQEntry{
		ID:             "whdlq_" + dlqRawID,
		TenantID:       ep.TenantID,
		EndpointID:     ep.ID,
		DeliveryID:     delivery.ID,
		EventID:        eventID,
		EventType:      eventType,
		PayloadJSON:    body,
		FailureReason:  reason,
		AttemptCount:   delivery.AttemptCount,
		DeadLetteredAt: done,
	})
	return delivery, lastErr
}

func recordWebhookDeliveryMetric(ctx context.Context, status DeliveryStatus) {
	if c, err := otel.Meter("stravin-webhooks").Int64Counter("stravin_webhooks_deliveries_total"); err == nil {
		c.Add(ctx, 1, metric.WithAttributes(attribute.String("status", string(status))))
	}
}

func (s *Service) recordEndpointSuccess(ctx context.Context, ep Endpoint) {
	if ep.ConsecutiveFailures == 0 && ep.CircuitState == CircuitStateClosed {
		return
	}
	ep.ConsecutiveFailures = 0
	ep.CircuitState = CircuitStateClosed
	ep.CircuitOpenedAt = nil
	ep.UpdatedAt = time.Now().UTC()
	_ = s.store.UpdateEndpoint(ctx, ep)
}

func (s *Service) recordEndpointFailure(ctx context.Context, ep Endpoint) {
	ep.ConsecutiveFailures++
	now := time.Now().UTC()
	if ep.ConsecutiveFailures >= circuitFailureThreshold && ep.CircuitState != CircuitStateOpen {
		ep.CircuitState = CircuitStateOpen
		ep.CircuitOpenedAt = &now
	}
	ep.UpdatedAt = now
	_ = s.store.UpdateEndpoint(ctx, ep)
}

func redactHeaders(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		if strings.EqualFold(k, "X-Stravin-Signature-256") {
			out[k] = "sha256=[redacted]"
			continue
		}
		out[k] = v
	}
	return out
}
