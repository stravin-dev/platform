package webhooks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PostgresStore implements Store against Geo-Ready PostgreSQL tables in schema webhooks.
type PostgresStore struct {
	pool *pgxpool.Pool
}

// NewPostgresStore constructs a PostgresStore backed by pool.
func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore {
	return &PostgresStore{pool: pool}
}

func (p *PostgresStore) CreateEndpoint(ctx context.Context, ep Endpoint) error {
	eventsJSON, err := json.Marshal(ep.Events)
	if err != nil {
		return fmt.Errorf("marshal events: %w", err)
	}
	globsJSON, err := json.Marshal(ep.RefGlobs)
	if err != nil {
		return fmt.Errorf("marshal ref_globs: %w", err)
	}
	_, err = p.pool.Exec(ctx, `
		INSERT INTO webhooks.endpoints (
			tenant_id, id, repo_id, url, events_json, ref_globs_json,
			signing_secret_ciphertext, previous_secret_ciphertext, secret_rotated_at,
			active, max_deliveries_per_second, circuit_state, consecutive_failures,
			circuit_opened_at, created_at, updated_at
		) VALUES (
			$1, $2, $3, $4, $5, $6,
			$7, $8, $9,
			$10, $11, $12, $13,
			$14, $15, $16
		)`,
		ep.TenantID, ep.ID, ep.RepoID, ep.URL, eventsJSON, globsJSON,
		ep.SigningSecretCiphertext, ep.PreviousSecretCiphertext, ep.SecretRotatedAt,
		ep.Active, ep.MaxDeliveriesPerSecond, string(ep.CircuitState), ep.ConsecutiveFailures,
		ep.CircuitOpenedAt, ep.CreatedAt, ep.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("insert webhook endpoint: %w", err)
	}
	return nil
}

func scanEndpoint(row pgx.Row) (Endpoint, error) {
	var (
		ep         Endpoint
		eventsJSON []byte
		globsJSON  []byte
		circState  string
	)
	err := row.Scan(
		&ep.TenantID, &ep.ID, &ep.RepoID, &ep.URL, &eventsJSON, &globsJSON,
		&ep.SigningSecretCiphertext, &ep.PreviousSecretCiphertext, &ep.SecretRotatedAt,
		&ep.Active, &ep.MaxDeliveriesPerSecond, &circState, &ep.ConsecutiveFailures,
		&ep.CircuitOpenedAt, &ep.CreatedAt, &ep.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Endpoint{}, ErrNotFound
		}
		return Endpoint{}, fmt.Errorf("scan webhook endpoint: %w", err)
	}
	ep.CircuitState = CircuitState(circState)
	_ = json.Unmarshal(eventsJSON, &ep.Events)
	_ = json.Unmarshal(globsJSON, &ep.RefGlobs)
	return ep, nil
}

func (p *PostgresStore) GetEndpoint(ctx context.Context, tenantID, endpointID string) (Endpoint, error) {
	row := p.pool.QueryRow(ctx, `
		SELECT tenant_id, id, repo_id, url, events_json, ref_globs_json,
		       signing_secret_ciphertext, previous_secret_ciphertext, secret_rotated_at,
		       active, max_deliveries_per_second, circuit_state, consecutive_failures,
		       circuit_opened_at, created_at, updated_at
		FROM webhooks.endpoints
		WHERE tenant_id = $1 AND id = $2`, tenantID, endpointID)
	return scanEndpoint(row)
}

func (p *PostgresStore) ListEndpoints(ctx context.Context, tenantID, repoID string) ([]Endpoint, error) {
	var (
		rows pgx.Rows
		err  error
	)
	if repoID != "" {
		rows, err = p.pool.Query(ctx, `
			SELECT tenant_id, id, repo_id, url, events_json, ref_globs_json,
			       signing_secret_ciphertext, previous_secret_ciphertext, secret_rotated_at,
			       active, max_deliveries_per_second, circuit_state, consecutive_failures,
			       circuit_opened_at, created_at, updated_at
			FROM webhooks.endpoints
			WHERE tenant_id = $1 AND (repo_id = $2 OR repo_id = '*')
			ORDER BY created_at ASC`, tenantID, repoID)
	} else {
		rows, err = p.pool.Query(ctx, `
			SELECT tenant_id, id, repo_id, url, events_json, ref_globs_json,
			       signing_secret_ciphertext, previous_secret_ciphertext, secret_rotated_at,
			       active, max_deliveries_per_second, circuit_state, consecutive_failures,
			       circuit_opened_at, created_at, updated_at
			FROM webhooks.endpoints
			WHERE tenant_id = $1
			ORDER BY created_at ASC`, tenantID)
	}
	if err != nil {
		return nil, fmt.Errorf("list webhook endpoints: %w", err)
	}
	defer rows.Close()

	var out []Endpoint
	for rows.Next() {
		ep, scanErr := scanEndpoint(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, ep)
	}
	return out, rows.Err()
}

func (p *PostgresStore) UpdateEndpoint(ctx context.Context, ep Endpoint) error {
	eventsJSON, err := json.Marshal(ep.Events)
	if err != nil {
		return fmt.Errorf("marshal events: %w", err)
	}
	globsJSON, err := json.Marshal(ep.RefGlobs)
	if err != nil {
		return fmt.Errorf("marshal ref_globs: %w", err)
	}
	tag, err := p.pool.Exec(ctx, `
		UPDATE webhooks.endpoints
		SET url = $3, events_json = $4, ref_globs_json = $5,
		    signing_secret_ciphertext = $6, previous_secret_ciphertext = $7,
		    secret_rotated_at = $8, active = $9, max_deliveries_per_second = $10,
		    circuit_state = $11, consecutive_failures = $12, circuit_opened_at = $13,
		    updated_at = $14
		WHERE tenant_id = $1 AND id = $2`,
		ep.TenantID, ep.ID, ep.URL, eventsJSON, globsJSON,
		ep.SigningSecretCiphertext, ep.PreviousSecretCiphertext,
		ep.SecretRotatedAt, ep.Active, ep.MaxDeliveriesPerSecond,
		string(ep.CircuitState), ep.ConsecutiveFailures, ep.CircuitOpenedAt,
		ep.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("update webhook endpoint: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *PostgresStore) DeleteEndpoint(ctx context.Context, tenantID, endpointID string) error {
	tag, err := p.pool.Exec(ctx, `
		DELETE FROM webhooks.endpoints
		WHERE tenant_id = $1 AND id = $2`, tenantID, endpointID)
	if err != nil {
		return fmt.Errorf("delete webhook endpoint: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *PostgresStore) MatchEndpoints(ctx context.Context, tenantID, repoID, eventType string) ([]Endpoint, error) {
	endpoints, err := p.ListEndpoints(ctx, tenantID, repoID)
	if err != nil {
		return nil, err
	}
	var matched []Endpoint
	for _, ep := range endpoints {
		if !ep.Active {
			continue
		}
		if matchesEventType(ep.Events, eventType) {
			matched = append(matched, ep)
		}
	}
	return matched, nil
}

func (p *PostgresStore) SaveDelivery(ctx context.Context, d Delivery) error {
	headersJSON, err := json.Marshal(d.RequestHeaders)
	if err != nil {
		return fmt.Errorf("marshal request headers: %w", err)
	}
	_, err = p.pool.Exec(ctx, `
		INSERT INTO webhooks.deliveries (
			tenant_id, id, endpoint_id, event_id, event_type, status,
			attempt_count, http_status_code, latency_ms, error_class,
			error_message, request_headers_json, response_body_snippet,
			trace_id, created_at, completed_at
		) VALUES (
			$1, $2, $3, $4, $5, $6,
			$7, $8, $9, $10,
			$11, $12, $13,
			$14, $15, $16
		)
		ON CONFLICT (tenant_id, id) DO UPDATE SET
			status = EXCLUDED.status,
			attempt_count = EXCLUDED.attempt_count,
			http_status_code = EXCLUDED.http_status_code,
			latency_ms = EXCLUDED.latency_ms,
			error_class = EXCLUDED.error_class,
			error_message = EXCLUDED.error_message,
			request_headers_json = EXCLUDED.request_headers_json,
			response_body_snippet = EXCLUDED.response_body_snippet,
			completed_at = EXCLUDED.completed_at`,
		d.TenantID, d.ID, d.EndpointID, d.EventID, d.EventType, string(d.Status),
		d.AttemptCount, d.HTTPStatusCode, d.LatencyMS, d.ErrorClass,
		d.ErrorMessage, headersJSON, d.ResponseBodySnippet,
		d.TraceID, d.CreatedAt, d.CompletedAt,
	)
	if err != nil {
		return fmt.Errorf("save webhook delivery: %w", err)
	}
	return nil
}

func scanDelivery(row pgx.Row) (Delivery, error) {
	var (
		d           Delivery
		status      string
		headersJSON []byte
	)
	err := row.Scan(
		&d.TenantID, &d.ID, &d.EndpointID, &d.EventID, &d.EventType, &status,
		&d.AttemptCount, &d.HTTPStatusCode, &d.LatencyMS, &d.ErrorClass,
		&d.ErrorMessage, &headersJSON, &d.ResponseBodySnippet,
		&d.TraceID, &d.CreatedAt, &d.CompletedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Delivery{}, ErrNotFound
		}
		return Delivery{}, fmt.Errorf("scan webhook delivery: %w", err)
	}
	d.Status = DeliveryStatus(status)
	_ = json.Unmarshal(headersJSON, &d.RequestHeaders)
	return d, nil
}

func (p *PostgresStore) GetDelivery(ctx context.Context, tenantID, deliveryID string) (Delivery, error) {
	row := p.pool.QueryRow(ctx, `
		SELECT tenant_id, id, endpoint_id, event_id, event_type, status,
		       attempt_count, http_status_code, latency_ms, error_class,
		       error_message, request_headers_json, response_body_snippet,
		       trace_id, created_at, completed_at
		FROM webhooks.deliveries
		WHERE tenant_id = $1 AND id = $2`, tenantID, deliveryID)
	return scanDelivery(row)
}

func (p *PostgresStore) ListDeliveries(ctx context.Context, tenantID, endpointID string, status DeliveryStatus, limit int) ([]Delivery, error) {
	if limit <= 0 {
		limit = 50
	}
	var (
		rows pgx.Rows
		err  error
	)
	if status != "" {
		rows, err = p.pool.Query(ctx, `
			SELECT tenant_id, id, endpoint_id, event_id, event_type, status,
			       attempt_count, http_status_code, latency_ms, error_class,
			       error_message, request_headers_json, response_body_snippet,
			       trace_id, created_at, completed_at
			FROM webhooks.deliveries
			WHERE tenant_id = $1 AND endpoint_id = $2 AND status = $3
			ORDER BY created_at DESC LIMIT $4`, tenantID, endpointID, string(status), limit)
	} else {
		rows, err = p.pool.Query(ctx, `
			SELECT tenant_id, id, endpoint_id, event_id, event_type, status,
			       attempt_count, http_status_code, latency_ms, error_class,
			       error_message, request_headers_json, response_body_snippet,
			       trace_id, created_at, completed_at
			FROM webhooks.deliveries
			WHERE tenant_id = $1 AND endpoint_id = $2
			ORDER BY created_at DESC LIMIT $3`, tenantID, endpointID, limit)
	}
	if err != nil {
		return nil, fmt.Errorf("list webhook deliveries: %w", err)
	}
	defer rows.Close()

	var out []Delivery
	for rows.Next() {
		d, scanErr := scanDelivery(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (p *PostgresStore) SaveDLQEntry(ctx context.Context, e DLQEntry) error {
	_, err := p.pool.Exec(ctx, `
		INSERT INTO webhooks.dlq_entries (
			tenant_id, id, endpoint_id, delivery_id, event_id, event_type,
			payload_json, failure_reason, attempt_count, dead_lettered_at, replayed_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
		e.TenantID, e.ID, e.EndpointID, e.DeliveryID, e.EventID, e.EventType,
		[]byte(e.PayloadJSON), e.FailureReason, e.AttemptCount, e.DeadLetteredAt, e.ReplayedAt,
	)
	if err != nil {
		return fmt.Errorf("insert webhook dlq entry: %w", err)
	}
	return nil
}

func scanDLQ(row pgx.Row) (DLQEntry, error) {
	var (
		e       DLQEntry
		payload []byte
	)
	err := row.Scan(
		&e.TenantID, &e.ID, &e.EndpointID, &e.DeliveryID, &e.EventID, &e.EventType,
		&payload, &e.FailureReason, &e.AttemptCount, &e.DeadLetteredAt, &e.ReplayedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return DLQEntry{}, ErrNotFound
		}
		return DLQEntry{}, fmt.Errorf("scan webhook dlq entry: %w", err)
	}
	e.PayloadJSON = json.RawMessage(payload)
	return e, nil
}

func (p *PostgresStore) GetDLQEntry(ctx context.Context, tenantID, dlqID string) (DLQEntry, error) {
	row := p.pool.QueryRow(ctx, `
		SELECT tenant_id, id, endpoint_id, delivery_id, event_id, event_type,
		       payload_json, failure_reason, attempt_count, dead_lettered_at, replayed_at
		FROM webhooks.dlq_entries
		WHERE tenant_id = $1 AND id = $2`, tenantID, dlqID)
	return scanDLQ(row)
}

func (p *PostgresStore) GetDLQEntryByDeliveryID(ctx context.Context, tenantID, deliveryID string) (DLQEntry, error) {
	row := p.pool.QueryRow(ctx, `
		SELECT tenant_id, id, endpoint_id, delivery_id, event_id, event_type,
		       payload_json, failure_reason, attempt_count, dead_lettered_at, replayed_at
		FROM webhooks.dlq_entries
		WHERE tenant_id = $1 AND delivery_id = $2
		ORDER BY dead_lettered_at DESC LIMIT 1`, tenantID, deliveryID)
	return scanDLQ(row)
}

func (p *PostgresStore) ListDLQEntries(ctx context.Context, tenantID, repoID, endpointID string, limit int) ([]DLQEntry, error) {
	repoID = strings.TrimSpace(repoID)
	endpointID = strings.TrimSpace(endpointID)
	if repoID == "" {
		return nil, ErrInvalidArgument
	}
	if limit <= 0 {
		limit = 50
	}
	var (
		rows pgx.Rows
		err  error
	)
	switch {
	case repoID == "*" && endpointID != "":
		rows, err = p.pool.Query(ctx, `
			SELECT tenant_id, id, endpoint_id, delivery_id, event_id, event_type,
			       payload_json, failure_reason, attempt_count, dead_lettered_at, replayed_at
			FROM webhooks.dlq_entries
			WHERE tenant_id = $1 AND endpoint_id = $2
			ORDER BY dead_lettered_at DESC LIMIT $3`, tenantID, endpointID, limit)
	case repoID == "*":
		rows, err = p.pool.Query(ctx, `
			SELECT tenant_id, id, endpoint_id, delivery_id, event_id, event_type,
			       payload_json, failure_reason, attempt_count, dead_lettered_at, replayed_at
			FROM webhooks.dlq_entries
			WHERE tenant_id = $1
			ORDER BY dead_lettered_at DESC LIMIT $2`, tenantID, limit)
	case endpointID != "":
		rows, err = p.pool.Query(ctx, `
			SELECT d.tenant_id, d.id, d.endpoint_id, d.delivery_id, d.event_id, d.event_type,
			       d.payload_json, d.failure_reason, d.attempt_count, d.dead_lettered_at, d.replayed_at
			FROM webhooks.dlq_entries d
			INNER JOIN webhooks.endpoints e
			        ON e.tenant_id = d.tenant_id AND e.id = d.endpoint_id
			WHERE d.tenant_id = $1 AND e.repo_id = $2 AND d.endpoint_id = $3
			ORDER BY d.dead_lettered_at DESC LIMIT $4`, tenantID, repoID, endpointID, limit)
	default:
		rows, err = p.pool.Query(ctx, `
			SELECT d.tenant_id, d.id, d.endpoint_id, d.delivery_id, d.event_id, d.event_type,
			       d.payload_json, d.failure_reason, d.attempt_count, d.dead_lettered_at, d.replayed_at
			FROM webhooks.dlq_entries d
			INNER JOIN webhooks.endpoints e
			        ON e.tenant_id = d.tenant_id AND e.id = d.endpoint_id
			WHERE d.tenant_id = $1 AND e.repo_id = $2
			ORDER BY d.dead_lettered_at DESC LIMIT $3`, tenantID, repoID, limit)
	}
	if err != nil {
		return nil, fmt.Errorf("list webhook dlq entries: %w", err)
	}
	defer rows.Close()

	var out []DLQEntry
	for rows.Next() {
		e, scanErr := scanDLQ(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (p *PostgresStore) MarkDLQReplayed(ctx context.Context, tenantID, dlqID string, replayedAt time.Time) error {
	tag, err := p.pool.Exec(ctx, `
		UPDATE webhooks.dlq_entries
		SET replayed_at = $3
		WHERE tenant_id = $1 AND id = $2`, tenantID, dlqID, replayedAt)
	if err != nil {
		return fmt.Errorf("mark webhook dlq replayed: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
