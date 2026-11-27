package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PostgresStore implements Store against Geo-Ready PostgreSQL tables in schema notify.
type PostgresStore struct {
	pool *pgxpool.Pool
}

// NewPostgresStore creates a PostgresStore backed by pool.
func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore {
	return &PostgresStore{pool: pool}
}

func (p *PostgresStore) GetPreferences(ctx context.Context, tenantID, principalID, repoID string) (Preferences, error) {
	var (
		prefs        Preferences
		level        string
		cadence      string
		channelsJSON []byte
	)
	err := p.pool.QueryRow(ctx, `
		SELECT tenant_id, id, principal_id, repo_id, default_level,
		       quiet_hours_enabled, quiet_hours_start_local, quiet_hours_end_local,
		       quiet_hours_timezone, quiet_hours_allow_security_alerts,
		       digest_cadence, channels_json, created_at, updated_at
		FROM notify.preferences
		WHERE tenant_id = $1 AND principal_id = $2 AND repo_id = $3`,
		tenantID, principalID, repoID,
	).Scan(
		&prefs.TenantID, &prefs.ID, &prefs.PrincipalID, &prefs.RepoID, &level,
		&prefs.QuietHours.Enabled, &prefs.QuietHours.StartLocal, &prefs.QuietHours.EndLocal,
		&prefs.QuietHours.Timezone, &prefs.QuietHours.AllowSecurityAlerts,
		&cadence, &channelsJSON, &prefs.CreatedAt, &prefs.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Preferences{}, ErrNotFound
		}
		return Preferences{}, fmt.Errorf("get notify preferences: %w", err)
	}
	prefs.DefaultLevel = NotificationLevel(level)
	prefs.DigestCadence = DigestCadence(cadence)
	prefs.Channels = make(map[ChannelKind]bool)
	_ = json.Unmarshal(channelsJSON, &prefs.Channels)
	return prefs, nil
}

func (p *PostgresStore) UpsertPreferences(ctx context.Context, prefs Preferences) error {
	channelsJSON, err := json.Marshal(prefs.Channels)
	if err != nil {
		return fmt.Errorf("marshal channels: %w", err)
	}
	_, err = p.pool.Exec(ctx, `
		INSERT INTO notify.preferences (
			tenant_id, id, principal_id, repo_id, default_level,
			quiet_hours_enabled, quiet_hours_start_local, quiet_hours_end_local,
			quiet_hours_timezone, quiet_hours_allow_security_alerts,
			digest_cadence, channels_json, created_at, updated_at
		) VALUES (
			$1, $2, $3, $4, $5,
			$6, $7, $8,
			$9, $10,
			$11, $12, $13, $14
		)
		ON CONFLICT (tenant_id, principal_id, repo_id) DO UPDATE SET
			default_level = EXCLUDED.default_level,
			quiet_hours_enabled = EXCLUDED.quiet_hours_enabled,
			quiet_hours_start_local = EXCLUDED.quiet_hours_start_local,
			quiet_hours_end_local = EXCLUDED.quiet_hours_end_local,
			quiet_hours_timezone = EXCLUDED.quiet_hours_timezone,
			quiet_hours_allow_security_alerts = EXCLUDED.quiet_hours_allow_security_alerts,
			digest_cadence = EXCLUDED.digest_cadence,
			channels_json = EXCLUDED.channels_json,
			updated_at = EXCLUDED.updated_at`,
		prefs.TenantID, prefs.ID, prefs.PrincipalID, prefs.RepoID, string(prefs.DefaultLevel),
		prefs.QuietHours.Enabled, prefs.QuietHours.StartLocal, prefs.QuietHours.EndLocal,
		prefs.QuietHours.Timezone, prefs.QuietHours.AllowSecurityAlerts,
		string(prefs.DigestCadence), channelsJSON, prefs.CreatedAt, prefs.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("upsert notify preferences: %w", err)
	}
	return nil
}

func (p *PostgresStore) CreateInboxItem(ctx context.Context, item InboxItem) (bool, error) {
	tag, err := p.pool.Exec(ctx, `
		INSERT INTO notify.inbox_items (
			tenant_id, id, principal_id, repo_id, event_id, thread_key,
			trigger_type, title, body_snippet, deep_link_url, state, created_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		ON CONFLICT (tenant_id, event_id, principal_id) DO NOTHING`,
		item.TenantID, item.ID, item.PrincipalID, item.RepoID, item.EventID, item.ThreadKey,
		item.TriggerType, item.Title, item.BodySnippet, item.DeepLinkURL, string(item.State), item.CreatedAt,
	)
	if err != nil {
		return false, fmt.Errorf("insert notify inbox item: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

func scanInboxItem(row pgx.Row) (InboxItem, error) {
	var (
		it    InboxItem
		state string
	)
	err := row.Scan(
		&it.TenantID, &it.ID, &it.PrincipalID, &it.RepoID, &it.EventID, &it.ThreadKey,
		&it.TriggerType, &it.Title, &it.BodySnippet, &it.DeepLinkURL, &state,
		&it.CreatedAt, &it.ReadAt, &it.ArchivedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return InboxItem{}, ErrNotFound
		}
		return InboxItem{}, fmt.Errorf("scan notify inbox item: %w", err)
	}
	it.State = InboxItemState(state)
	return it, nil
}

func (p *PostgresStore) ListInboxItems(ctx context.Context, tenantID, principalID string, state InboxItemState, limit int) ([]InboxItem, int, error) {
	if limit <= 0 {
		limit = 50
	}
	var unreadCount int
	if err := p.pool.QueryRow(ctx, `
		SELECT COUNT(*)
		FROM notify.inbox_items
		WHERE tenant_id = $1 AND principal_id = $2 AND state = 'unread'`,
		tenantID, principalID,
	).Scan(&unreadCount); err != nil {
		return nil, 0, fmt.Errorf("count unread inbox items: %w", err)
	}

	var (
		rows pgx.Rows
		err  error
	)
	if state != "" {
		rows, err = p.pool.Query(ctx, `
			SELECT tenant_id, id, principal_id, repo_id, event_id, thread_key,
			       trigger_type, title, body_snippet, deep_link_url, state,
			       created_at, read_at, archived_at
			FROM notify.inbox_items
			WHERE tenant_id = $1 AND principal_id = $2 AND state = $3
			ORDER BY created_at DESC LIMIT $4`, tenantID, principalID, string(state), limit)
	} else {
		rows, err = p.pool.Query(ctx, `
			SELECT tenant_id, id, principal_id, repo_id, event_id, thread_key,
			       trigger_type, title, body_snippet, deep_link_url, state,
			       created_at, read_at, archived_at
			FROM notify.inbox_items
			WHERE tenant_id = $1 AND principal_id = $2
			ORDER BY created_at DESC LIMIT $3`, tenantID, principalID, limit)
	}
	if err != nil {
		return nil, 0, fmt.Errorf("list notify inbox items: %w", err)
	}
	defer rows.Close()

	var out []InboxItem
	for rows.Next() {
		it, scanErr := scanInboxItem(rows)
		if scanErr != nil {
			return nil, 0, scanErr
		}
		out = append(out, it)
	}
	return out, unreadCount, rows.Err()
}

func (p *PostgresStore) MarkInboxItemRead(ctx context.Context, tenantID, principalID, itemID string, readAt time.Time) (InboxItem, error) {
	row := p.pool.QueryRow(ctx, `
		UPDATE notify.inbox_items
		SET state = 'read', read_at = $4
		WHERE tenant_id = $1 AND id = $2 AND principal_id = $3
		RETURNING tenant_id, id, principal_id, repo_id, event_id, thread_key,
		          trigger_type, title, body_snippet, deep_link_url, state,
		          created_at, read_at, archived_at`,
		tenantID, itemID, principalID, readAt)
	return scanInboxItem(row)
}

func (p *PostgresStore) MarkAllInboxRead(ctx context.Context, tenantID, principalID string, before time.Time) (int, error) {
	if before.IsZero() {
		before = time.Now().UTC()
	}
	tag, err := p.pool.Exec(ctx, `
		UPDATE notify.inbox_items
		SET state = 'read', read_at = NOW()
		WHERE tenant_id = $1 AND principal_id = $2 AND state = 'unread' AND created_at <= $3`,
		tenantID, principalID, before)
	if err != nil {
		return 0, fmt.Errorf("mark all inbox read: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

func (p *PostgresStore) ArchiveInboxItem(ctx context.Context, tenantID, principalID, itemID string, archivedAt time.Time) (InboxItem, error) {
	row := p.pool.QueryRow(ctx, `
		UPDATE notify.inbox_items
		SET state = 'archived', archived_at = $4
		WHERE tenant_id = $1 AND id = $2 AND principal_id = $3
		RETURNING tenant_id, id, principal_id, repo_id, event_id, thread_key,
		          trigger_type, title, body_snippet, deep_link_url, state,
		          created_at, read_at, archived_at`,
		tenantID, itemID, principalID, archivedAt)
	return scanInboxItem(row)
}

func (p *PostgresStore) SaveChannelDelivery(ctx context.Context, d ChannelDelivery) error {
	_, err := p.pool.Exec(ctx, `
		INSERT INTO notify.channel_deliveries (
			tenant_id, id, inbox_item_id, principal_id, channel, status,
			provider_message_id, attempt_count, error_message, created_at, delivered_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		ON CONFLICT (tenant_id, id) DO UPDATE SET
			status = EXCLUDED.status,
			provider_message_id = EXCLUDED.provider_message_id,
			attempt_count = EXCLUDED.attempt_count,
			error_message = EXCLUDED.error_message,
			delivered_at = EXCLUDED.delivered_at`,
		d.TenantID, d.ID, d.InboxItemID, d.PrincipalID, string(d.Channel), string(d.Status),
		d.ProviderMessageID, d.AttemptCount, d.ErrorMessage, d.CreatedAt, d.DeliveredAt,
	)
	if err != nil {
		return fmt.Errorf("save channel delivery: %w", err)
	}
	return nil
}

func (p *PostgresStore) ListChannelDeliveries(ctx context.Context, tenantID, inboxItemID string, limit int) ([]ChannelDelivery, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := p.pool.Query(ctx, `
		SELECT tenant_id, id, inbox_item_id, principal_id, channel, status,
		       provider_message_id, attempt_count, error_message, created_at, delivered_at
		FROM notify.channel_deliveries
		WHERE tenant_id = $1 AND inbox_item_id = $2
		ORDER BY created_at DESC LIMIT $3`, tenantID, inboxItemID, limit)
	if err != nil {
		return nil, fmt.Errorf("list channel deliveries: %w", err)
	}
	defer rows.Close()

	var out []ChannelDelivery
	for rows.Next() {
		var (
			d       ChannelDelivery
			channel string
			status  string
		)
		if scanErr := rows.Scan(
			&d.TenantID, &d.ID, &d.InboxItemID, &d.PrincipalID, &channel, &status,
			&d.ProviderMessageID, &d.AttemptCount, &d.ErrorMessage, &d.CreatedAt, &d.DeliveredAt,
		); scanErr != nil {
			return nil, fmt.Errorf("scan channel delivery: %w", scanErr)
		}
		d.Channel = ChannelKind(channel)
		d.Status = ChannelDeliveryStatus(status)
		out = append(out, d)
	}
	return out, rows.Err()
}
