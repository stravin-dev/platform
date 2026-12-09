package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"stravin.dev/platform/pkg/id"
)

const pgUniqueViolation = "23505"

// PostgresStore implements Store against Geo-Ready PostgreSQL (auth schema).
// Every query filters by tenant_id in its WHERE clause.
type PostgresStore struct {
	pool *pgxpool.Pool
}

var _ Store = (*PostgresStore)(nil)

// NewPostgresStore wraps an initialized pgxpool.Pool.
func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore {
	return &PostgresStore{pool: pool}
}

// EnsureSchema applies idempotent additive column upgrades for existing local Postgres volumes.
func (s *PostgresStore) EnsureSchema(ctx context.Context) error {
	const ddl = `
ALTER TABLE auth.user_profiles ADD COLUMN IF NOT EXISTS settings_json JSONB NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE auth.organizations ADD COLUMN IF NOT EXISTS settings_json JSONB NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE auth.org_teams ADD COLUMN IF NOT EXISTS settings_json JSONB NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE auth.org_team_members ADD COLUMN IF NOT EXISTS role TEXT NOT NULL DEFAULT 'member';
ALTER TABLE auth.principals ADD COLUMN IF NOT EXISTS actor_kind TEXT NOT NULL DEFAULT 'human';`
	if _, err := s.pool.Exec(ctx, ddl); err != nil {
		return fmt.Errorf("ensure auth schema: %w", err)
	}
	return nil
}

func marshalSettingsJSON(m map[string]any) (string, error) {
	if len(m) == 0 {
		return "{}", nil
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func unmarshalSettingsJSON(raw []byte) map[string]any {
	if len(raw) == 0 {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil || len(out) == 0 {
		return nil
	}
	return out
}

func mapPGError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == pgUniqueViolation {
		return ErrConflict
	}
	return err
}

func (s *PostgresStore) CreatePrincipal(ctx context.Context, p Principal) error {
	actorKind := inferActorKind(p.ID, p.ActorKind)
	_, err := s.pool.Exec(ctx, `
		INSERT INTO auth.principals
			(tenant_id, id, username, email, email_verified, actor_kind, password_hash, active, rev_epoch, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
		p.TenantID, p.ID, p.Username, p.Email, p.EmailVerified, string(actorKind), p.PasswordHash, p.Active, p.RevEpoch, p.CreatedAt, p.UpdatedAt,
	)
	return mapPGError(err)
}

func (s *PostgresStore) GetPrincipalByID(ctx context.Context, tenantID, principalID string) (Principal, error) {
	var p Principal
	var pwHash *string
	var actorKind string
	err := s.pool.QueryRow(ctx, `
		SELECT tenant_id, id, username, email, email_verified, actor_kind, password_hash, active, rev_epoch, created_at, updated_at
		FROM auth.principals
		WHERE tenant_id = $1 AND id = $2`,
		tenantID, principalID,
	).Scan(&p.TenantID, &p.ID, &p.Username, &p.Email, &p.EmailVerified, &actorKind, &pwHash, &p.Active, &p.RevEpoch, &p.CreatedAt, &p.UpdatedAt)
	if err != nil {
		return Principal{}, mapPGError(err)
	}
	p.ActorKind = inferActorKind(p.ID, ActorKind(actorKind))
	if pwHash != nil {
		p.PasswordHash = *pwHash
	}
	return p, nil
}

func (s *PostgresStore) GetPrincipalByUsername(ctx context.Context, tenantID, username string) (Principal, error) {
	var p Principal
	var pwHash *string
	var actorKind string
	err := s.pool.QueryRow(ctx, `
		SELECT tenant_id, id, username, email, email_verified, actor_kind, password_hash, active, rev_epoch, created_at, updated_at
		FROM auth.principals
		WHERE tenant_id = $1 AND username = $2`,
		tenantID, username,
	).Scan(&p.TenantID, &p.ID, &p.Username, &p.Email, &p.EmailVerified, &actorKind, &pwHash, &p.Active, &p.RevEpoch, &p.CreatedAt, &p.UpdatedAt)
	if err != nil {
		return Principal{}, mapPGError(err)
	}
	p.ActorKind = inferActorKind(p.ID, ActorKind(actorKind))
	if pwHash != nil {
		p.PasswordHash = *pwHash
	}
	return p, nil
}

func (s *PostgresStore) GetPrincipalByEmail(ctx context.Context, tenantID, email string) (Principal, error) {
	var p Principal
	var pwHash *string
	var actorKind string
	err := s.pool.QueryRow(ctx, `
		SELECT tenant_id, id, username, email, email_verified, actor_kind, password_hash, active, rev_epoch, created_at, updated_at
		FROM auth.principals
		WHERE tenant_id = $1 AND email = $2`,
		tenantID, email,
	).Scan(&p.TenantID, &p.ID, &p.Username, &p.Email, &p.EmailVerified, &actorKind, &pwHash, &p.Active, &p.RevEpoch, &p.CreatedAt, &p.UpdatedAt)
	if err != nil {
		return Principal{}, mapPGError(err)
	}
	p.ActorKind = inferActorKind(p.ID, ActorKind(actorKind))
	if pwHash != nil {
		p.PasswordHash = *pwHash
	}
	return p, nil
}

func (s *PostgresStore) UpdatePrincipal(ctx context.Context, p Principal) error {
	actorKind := inferActorKind(p.ID, p.ActorKind)
	tag, err := s.pool.Exec(ctx, `
		UPDATE auth.principals
		SET username = $3, email = $4, email_verified = $5, actor_kind = $6, active = $7, updated_at = $8
		WHERE tenant_id = $1 AND id = $2`,
		p.TenantID, p.ID, p.Username, p.Email, p.EmailVerified, string(actorKind), p.Active, p.UpdatedAt,
	)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) ListPrincipals(ctx context.Context, tenantID string) ([]Principal, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT tenant_id, id, username, email, email_verified, actor_kind, password_hash, active, rev_epoch, created_at, updated_at
		FROM auth.principals
		WHERE tenant_id = $1
		ORDER BY created_at ASC`,
		tenantID,
	)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	var out []Principal
	for rows.Next() {
		var p Principal
		var pwHash *string
		var actorKind string
		if err := rows.Scan(&p.TenantID, &p.ID, &p.Username, &p.Email, &p.EmailVerified, &actorKind, &pwHash, &p.Active, &p.RevEpoch, &p.CreatedAt, &p.UpdatedAt); err != nil {
			return nil, err
		}
		p.ActorKind = inferActorKind(p.ID, ActorKind(actorKind))
		if pwHash != nil {
			p.PasswordHash = *pwHash
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *PostgresStore) IncrementRevEpoch(ctx context.Context, tenantID, principalID string, deactivate bool) (int64, error) {
	var epoch int64
	err := s.pool.QueryRow(ctx, `
		UPDATE auth.principals
		SET rev_epoch = rev_epoch + 1,
		    active = CASE WHEN $3 THEN FALSE ELSE active END,
		    updated_at = NOW()
		WHERE tenant_id = $1 AND id = $2
		RETURNING rev_epoch`,
		tenantID, principalID, deactivate,
	).Scan(&epoch)
	if err != nil {
		return 0, mapPGError(err)
	}
	return epoch, nil
}

func (s *PostgresStore) CreateSession(ctx context.Context, sess Session) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO auth.sessions (tenant_id, id, principal_id, token_hash, expires_at, revoked_at, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		sess.TenantID, sess.ID, sess.PrincipalID, sess.TokenHash, sess.ExpiresAt, sess.RevokedAt, sess.CreatedAt,
	)
	return mapPGError(err)
}

func (s *PostgresStore) GetSessionByHash(ctx context.Context, tenantID, tokenHash string) (Session, error) {
	var sess Session
	err := s.pool.QueryRow(ctx, `
		SELECT tenant_id, id, principal_id, token_hash, expires_at, revoked_at, created_at
		FROM auth.sessions
		WHERE tenant_id = $1 AND token_hash = $2`,
		tenantID, tokenHash,
	).Scan(&sess.TenantID, &sess.ID, &sess.PrincipalID, &sess.TokenHash, &sess.ExpiresAt, &sess.RevokedAt, &sess.CreatedAt)
	if err != nil {
		return Session{}, mapPGError(err)
	}
	return sess, nil
}

func (s *PostgresStore) RevokeSession(ctx context.Context, tenantID, sessionID string, revokedAt time.Time) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE auth.sessions
		SET revoked_at = $3
		WHERE tenant_id = $1 AND id = $2`,
		tenantID, sessionID, revokedAt,
	)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) RevokeAllPrincipalSessions(ctx context.Context, tenantID, principalID string, revokedAt time.Time) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE auth.sessions
		SET revoked_at = $3
		WHERE tenant_id = $1 AND principal_id = $2 AND revoked_at IS NULL`,
		tenantID, principalID, revokedAt,
	)
	return mapPGError(err)
}

func (s *PostgresStore) CreatePasskeyChallenge(ctx context.Context, c PasskeyChallenge) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO auth.passkey_challenges (tenant_id, id, principal_id, challenge, kind, expires_at, used_at, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		c.TenantID, c.ID, c.PrincipalID, c.Challenge, string(c.Kind), c.ExpiresAt, c.UsedAt, c.CreatedAt,
	)
	return mapPGError(err)
}

func (s *PostgresStore) ConsumePasskeyChallenge(ctx context.Context, tenantID, challenge string, kind PasskeyChallengeKind, now time.Time) (PasskeyChallenge, error) {
	var c PasskeyChallenge
	var kindStr string
	err := s.pool.QueryRow(ctx, `
		UPDATE auth.passkey_challenges
		SET used_at = $4
		WHERE tenant_id = $1 AND challenge = $2 AND kind = $3 AND used_at IS NULL AND expires_at > $4
		RETURNING tenant_id, id, principal_id, challenge, kind, expires_at, used_at, created_at`,
		tenantID, challenge, string(kind), now,
	).Scan(&c.TenantID, &c.ID, &c.PrincipalID, &c.Challenge, &kindStr, &c.ExpiresAt, &c.UsedAt, &c.CreatedAt)
	if err != nil {
		return PasskeyChallenge{}, mapPGError(err)
	}
	c.Kind = PasskeyChallengeKind(kindStr)
	return c, nil
}

func (s *PostgresStore) CreatePasskeyCredential(ctx context.Context, cred PasskeyCredential) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO auth.passkey_credentials
			(tenant_id, id, principal_id, credential_id, public_key_cose, sign_count, name, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		cred.TenantID, cred.ID, cred.PrincipalID, cred.CredentialID, cred.PublicKeyCOSE, int64(cred.SignCount), cred.Name, cred.CreatedAt,
	)
	return mapPGError(err)
}

func (s *PostgresStore) GetPasskeyCredentialByCredID(ctx context.Context, tenantID, credentialID string) (PasskeyCredential, error) {
	var cred PasskeyCredential
	var count int64
	err := s.pool.QueryRow(ctx, `
		SELECT tenant_id, id, principal_id, credential_id, public_key_cose, sign_count, name, created_at
		FROM auth.passkey_credentials
		WHERE tenant_id = $1 AND credential_id = $2`,
		tenantID, credentialID,
	).Scan(&cred.TenantID, &cred.ID, &cred.PrincipalID, &cred.CredentialID, &cred.PublicKeyCOSE, &count, &cred.Name, &cred.CreatedAt)
	if err != nil {
		return PasskeyCredential{}, mapPGError(err)
	}
	cred.SignCount = uint32(count)
	return cred, nil
}

func (s *PostgresStore) ListPasskeyCredentials(ctx context.Context, tenantID, principalID string) ([]PasskeyCredential, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT tenant_id, id, principal_id, credential_id, public_key_cose, sign_count, name, created_at
		FROM auth.passkey_credentials
		WHERE tenant_id = $1 AND principal_id = $2
		ORDER BY created_at ASC`,
		tenantID, principalID,
	)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	var out []PasskeyCredential
	for rows.Next() {
		var cred PasskeyCredential
		var count int64
		if err := rows.Scan(&cred.TenantID, &cred.ID, &cred.PrincipalID, &cred.CredentialID, &cred.PublicKeyCOSE, &count, &cred.Name, &cred.CreatedAt); err != nil {
			return nil, err
		}
		cred.SignCount = uint32(count)
		out = append(out, cred)
	}
	return out, rows.Err()
}

func (s *PostgresStore) UpdatePasskeySignCount(ctx context.Context, tenantID, credID string, signCount uint32) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE auth.passkey_credentials
		SET sign_count = $3
		WHERE tenant_id = $1 AND id = $2`,
		tenantID, credID, int64(signCount),
	)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) CreateSSHKey(ctx context.Context, k SSHPublicKey) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO auth.public_keys
			(tenant_id, id, principal_id, title, algorithm, fingerprint, public_key_material, signing_enabled, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		k.TenantID, k.ID, k.PrincipalID, k.Title, k.Algorithm, k.Fingerprint, k.PublicKeyMaterial, k.SigningEnabled, k.CreatedAt,
	)
	return mapPGError(err)
}

func (s *PostgresStore) ListSSHKeys(ctx context.Context, tenantID, principalID string) ([]SSHPublicKey, error) {
	var (
		rows pgx.Rows
		err  error
	)
	if principalID != "" {
		rows, err = s.pool.Query(ctx, `
			SELECT tenant_id, id, principal_id, title, algorithm, fingerprint, public_key_material, signing_enabled, created_at
			FROM auth.public_keys
			WHERE tenant_id = $1 AND principal_id = $2
			ORDER BY created_at ASC`,
			tenantID, principalID,
		)
	} else {
		rows, err = s.pool.Query(ctx, `
			SELECT tenant_id, id, principal_id, title, algorithm, fingerprint, public_key_material, signing_enabled, created_at
			FROM auth.public_keys
			WHERE tenant_id = $1
			ORDER BY created_at ASC`,
			tenantID,
		)
	}
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	var out []SSHPublicKey
	for rows.Next() {
		var k SSHPublicKey
		if err := rows.Scan(&k.TenantID, &k.ID, &k.PrincipalID, &k.Title, &k.Algorithm, &k.Fingerprint, &k.PublicKeyMaterial, &k.SigningEnabled, &k.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func (s *PostgresStore) GetSSHKeyByID(ctx context.Context, tenantID, keyID string) (SSHPublicKey, error) {
	var k SSHPublicKey
	err := s.pool.QueryRow(ctx, `
		SELECT tenant_id, id, principal_id, title, algorithm, fingerprint, public_key_material, signing_enabled, created_at
		FROM auth.public_keys
		WHERE tenant_id = $1 AND id = $2`,
		tenantID, keyID,
	).Scan(&k.TenantID, &k.ID, &k.PrincipalID, &k.Title, &k.Algorithm, &k.Fingerprint, &k.PublicKeyMaterial, &k.SigningEnabled, &k.CreatedAt)
	if err != nil {
		return SSHPublicKey{}, mapPGError(err)
	}
	return k, nil
}

func (s *PostgresStore) GetSSHKeyByFingerprint(ctx context.Context, tenantID, fingerprint string) (SSHPublicKey, error) {
	var k SSHPublicKey
	err := s.pool.QueryRow(ctx, `
		SELECT tenant_id, id, principal_id, title, algorithm, fingerprint, public_key_material, signing_enabled, created_at
		FROM auth.public_keys
		WHERE tenant_id = $1 AND fingerprint = $2`,
		tenantID, fingerprint,
	).Scan(&k.TenantID, &k.ID, &k.PrincipalID, &k.Title, &k.Algorithm, &k.Fingerprint, &k.PublicKeyMaterial, &k.SigningEnabled, &k.CreatedAt)
	if err != nil {
		return SSHPublicKey{}, mapPGError(err)
	}
	return k, nil
}

func (s *PostgresStore) DeleteSSHKey(ctx context.Context, tenantID, keyID string) error {
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM auth.public_keys
		WHERE tenant_id = $1 AND id = $2`,
		tenantID, keyID,
	)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) CreateDeployKey(ctx context.Context, k DeployKey) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO auth.deploy_keys
			(tenant_id, id, repo_id, title, algorithm, fingerprint, public_key_material, read_only, created_by, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		k.TenantID, k.ID, k.RepoID, k.Title, k.Algorithm, k.Fingerprint, k.PublicKeyMaterial, k.ReadOnly, k.CreatedBy, k.CreatedAt,
	)
	return mapPGError(err)
}

func (s *PostgresStore) ListDeployKeys(ctx context.Context, tenantID, repoID string) ([]DeployKey, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT tenant_id, id, repo_id, title, algorithm, fingerprint, public_key_material, read_only, created_by, created_at
		FROM auth.deploy_keys
		WHERE tenant_id = $1 AND LOWER(repo_id) = LOWER($2)
		ORDER BY created_at DESC`,
		tenantID, repoID,
	)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	out := make([]DeployKey, 0)
	for rows.Next() {
		var k DeployKey
		if err := rows.Scan(&k.TenantID, &k.ID, &k.RepoID, &k.Title, &k.Algorithm, &k.Fingerprint, &k.PublicKeyMaterial, &k.ReadOnly, &k.CreatedBy, &k.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func (s *PostgresStore) GetDeployKeyByID(ctx context.Context, tenantID, repoID, keyID string) (DeployKey, error) {
	var k DeployKey
	err := s.pool.QueryRow(ctx, `
		SELECT tenant_id, id, repo_id, title, algorithm, fingerprint, public_key_material, read_only, created_by, created_at
		FROM auth.deploy_keys
		WHERE tenant_id = $1 AND LOWER(repo_id) = LOWER($2) AND id = $3`,
		tenantID, repoID, keyID,
	).Scan(&k.TenantID, &k.ID, &k.RepoID, &k.Title, &k.Algorithm, &k.Fingerprint, &k.PublicKeyMaterial, &k.ReadOnly, &k.CreatedBy, &k.CreatedAt)
	if err != nil {
		return DeployKey{}, mapPGError(err)
	}
	return k, nil
}

func (s *PostgresStore) DeleteDeployKey(ctx context.Context, tenantID, repoID, keyID string) error {
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM auth.deploy_keys
		WHERE tenant_id = $1 AND LOWER(repo_id) = LOWER($2) AND id = $3`,
		tenantID, repoID, keyID,
	)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) CreateGPGKey(ctx context.Context, k GPGPublicKey) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO auth.gpg_keys
			(tenant_id, id, principal_id, key_id, fingerprint, algorithm, emails, armored_key, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		k.TenantID,
		k.ID,
		k.PrincipalID,
		strings.ToUpper(strings.TrimSpace(k.KeyID)),
		strings.ToUpper(strings.TrimSpace(k.Fingerprint)),
		k.Algorithm,
		nonNilStringSlice(k.Emails),
		k.ArmoredKey,
		k.CreatedAt,
	)
	return mapPGError(err)
}

func (s *PostgresStore) ListGPGKeys(ctx context.Context, tenantID, principalID string) ([]GPGPublicKey, error) {
	var (
		rows pgx.Rows
		err  error
	)
	if principalID != "" {
		rows, err = s.pool.Query(ctx, `
			SELECT tenant_id, id, principal_id, key_id, fingerprint, algorithm, emails, armored_key, created_at
			FROM auth.gpg_keys
			WHERE tenant_id = $1 AND principal_id = $2
			ORDER BY created_at ASC`,
			tenantID, principalID,
		)
	} else {
		rows, err = s.pool.Query(ctx, `
			SELECT tenant_id, id, principal_id, key_id, fingerprint, algorithm, emails, armored_key, created_at
			FROM auth.gpg_keys
			WHERE tenant_id = $1
			ORDER BY created_at ASC`,
			tenantID,
		)
	}
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	var out []GPGPublicKey
	for rows.Next() {
		var k GPGPublicKey
		if err := rows.Scan(&k.TenantID, &k.ID, &k.PrincipalID, &k.KeyID, &k.Fingerprint, &k.Algorithm, &k.Emails, &k.ArmoredKey, &k.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func (s *PostgresStore) GetGPGKeyByID(ctx context.Context, tenantID, keyID string) (GPGPublicKey, error) {
	var k GPGPublicKey
	err := s.pool.QueryRow(ctx, `
		SELECT tenant_id, id, principal_id, key_id, fingerprint, algorithm, emails, armored_key, created_at
		FROM auth.gpg_keys
		WHERE tenant_id = $1 AND id = $2`,
		tenantID, keyID,
	).Scan(&k.TenantID, &k.ID, &k.PrincipalID, &k.KeyID, &k.Fingerprint, &k.Algorithm, &k.Emails, &k.ArmoredKey, &k.CreatedAt)
	if err != nil {
		return GPGPublicKey{}, mapPGError(err)
	}
	return k, nil
}

func (s *PostgresStore) DeleteGPGKey(ctx context.Context, tenantID, keyID string) error {
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM auth.gpg_keys
		WHERE tenant_id = $1 AND id = $2`,
		tenantID, keyID,
	)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) CreatePAT(ctx context.Context, t PersonalAccessToken) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO auth.personal_access_tokens
			(tenant_id, id, principal_id, name, token_prefix, token_hash, scopes, expires_at, revoked_at, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		t.TenantID, t.ID, t.PrincipalID, t.Name, t.TokenPrefix, t.TokenHash, nonNilStringSlice(t.Scopes), t.ExpiresAt, t.RevokedAt, t.CreatedAt,
	)
	return mapPGError(err)
}

func (s *PostgresStore) ListPATs(ctx context.Context, tenantID, principalID string) ([]PersonalAccessToken, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT tenant_id, id, principal_id, name, token_prefix, token_hash, scopes, expires_at, revoked_at, created_at
		FROM auth.personal_access_tokens
		WHERE tenant_id = $1 AND principal_id = $2
		ORDER BY created_at ASC`,
		tenantID, principalID,
	)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	var out []PersonalAccessToken
	for rows.Next() {
		var t PersonalAccessToken
		if err := rows.Scan(&t.TenantID, &t.ID, &t.PrincipalID, &t.Name, &t.TokenPrefix, &t.TokenHash, &t.Scopes, &t.ExpiresAt, &t.RevokedAt, &t.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *PostgresStore) GetPATByID(ctx context.Context, tenantID, tokenID string) (PersonalAccessToken, error) {
	var t PersonalAccessToken
	err := s.pool.QueryRow(ctx, `
		SELECT tenant_id, id, principal_id, name, token_prefix, token_hash, scopes, expires_at, revoked_at, created_at
		FROM auth.personal_access_tokens
		WHERE tenant_id = $1 AND id = $2`,
		tenantID, tokenID,
	).Scan(&t.TenantID, &t.ID, &t.PrincipalID, &t.Name, &t.TokenPrefix, &t.TokenHash, &t.Scopes, &t.ExpiresAt, &t.RevokedAt, &t.CreatedAt)
	if err != nil {
		return PersonalAccessToken{}, mapPGError(err)
	}
	return t, nil
}

func (s *PostgresStore) GetPATByHash(ctx context.Context, tenantID, tokenHash string) (PersonalAccessToken, error) {
	var t PersonalAccessToken
	err := s.pool.QueryRow(ctx, `
		SELECT tenant_id, id, principal_id, name, token_prefix, token_hash, scopes, expires_at, revoked_at, created_at
		FROM auth.personal_access_tokens
		WHERE tenant_id = $1 AND token_hash = $2`,
		tenantID, tokenHash,
	).Scan(&t.TenantID, &t.ID, &t.PrincipalID, &t.Name, &t.TokenPrefix, &t.TokenHash, &t.Scopes, &t.ExpiresAt, &t.RevokedAt, &t.CreatedAt)
	if err != nil {
		return PersonalAccessToken{}, mapPGError(err)
	}
	return t, nil
}

func (s *PostgresStore) RevokePAT(ctx context.Context, tenantID, tokenID string, revokedAt time.Time) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE auth.personal_access_tokens
		SET revoked_at = $3
		WHERE tenant_id = $1 AND id = $2`,
		tenantID, tokenID, revokedAt,
	)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) RevokeAllPrincipalPATs(ctx context.Context, tenantID, principalID string, revokedAt time.Time) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE auth.personal_access_tokens
		SET revoked_at = $3
		WHERE tenant_id = $1 AND principal_id = $2 AND revoked_at IS NULL`,
		tenantID, principalID, revokedAt,
	)
	return mapPGError(err)
}

func (s *PostgresStore) UpsertRoleBinding(ctx context.Context, b RoleBinding) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO auth.role_bindings (tenant_id, id, principal_id, repo_id, role, created_at)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (tenant_id, principal_id, repo_id)
		DO UPDATE SET role = EXCLUDED.role`,
		b.TenantID, b.ID, b.PrincipalID, b.RepoID, string(b.Role), b.CreatedAt,
	)
	return mapPGError(err)
}

func (s *PostgresStore) DeleteRoleBinding(ctx context.Context, tenantID, principalID, repoID string) error {
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM auth.role_bindings
		WHERE tenant_id = $1 AND principal_id = $2 AND repo_id = $3`,
		tenantID, principalID, repoID,
	)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) ListRoleBindingsByRepo(ctx context.Context, tenantID, repoID string) ([]RoleBinding, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT tenant_id, id, principal_id, repo_id, role, created_at
		FROM auth.role_bindings
		WHERE tenant_id = $1 AND LOWER(repo_id) = LOWER($2)
		ORDER BY created_at ASC`,
		tenantID, repoID,
	)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	out := make([]RoleBinding, 0)
	for rows.Next() {
		var b RoleBinding
		var roleStr string
		if err := rows.Scan(&b.TenantID, &b.ID, &b.PrincipalID, &b.RepoID, &roleStr, &b.CreatedAt); err != nil {
			return nil, err
		}
		b.Role = Role(roleStr)
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *PostgresStore) GetEffectiveRole(ctx context.Context, tenantID, principalID, repoID string) (Role, error) {
	trimmed := strings.TrimSpace(repoID)
	lowerTarget := strings.ToLower(trimmed)
	orgPrefix, _ := extractRepoOrgPath(trimmed)

	var maxRank int
	err := s.pool.QueryRow(ctx, `
		WITH target_orgs AS (
			SELECT id, full_path, ancestor_ids
			FROM auth.organizations
			WHERE tenant_id = $1
			  AND (($5 <> '' AND LOWER(full_path) = $5) OR LOWER(full_path) = $6 OR id = $3)
		),
		grants AS (
			SELECT role
			FROM auth.role_bindings
			WHERE tenant_id = $1 AND principal_id = $2
			  AND (LOWER(repo_id) = $6 OR repo_id = $4)
			UNION ALL
			SELECT m.role
			FROM auth.org_memberships m
			INNER JOIN target_orgs o
				ON (o.id = m.org_id OR m.org_id = ANY(o.ancestor_ids))
			WHERE m.tenant_id = $1 AND m.principal_id = $2
			UNION ALL
			SELECT b.role
			FROM auth.team_role_bindings b
			INNER JOIN auth.org_team_members tm
				ON tm.tenant_id = b.tenant_id AND tm.team_id = b.team_id
			INNER JOIN auth.org_teams t
				ON t.tenant_id = b.tenant_id AND t.id = b.team_id
			INNER JOIN target_orgs o
				ON ($5 <> '' AND LOWER(o.full_path) = $5 AND (o.id = t.org_id OR t.org_id = ANY(o.ancestor_ids)))
			WHERE b.tenant_id = $1 AND tm.principal_id = $2
			  AND b.target_type = 'repo' AND b.target_id <> $4 AND LOWER(b.target_id) = $6
			UNION ALL
			SELECT b.role
			FROM auth.team_role_bindings b
			INNER JOIN auth.org_team_members tm
				ON tm.tenant_id = b.tenant_id AND tm.team_id = b.team_id
			INNER JOIN auth.org_teams t
				ON t.tenant_id = b.tenant_id AND t.id = b.team_id
			INNER JOIN auth.organizations bound_org
				ON bound_org.tenant_id = b.tenant_id
			   AND (b.target_id = bound_org.id OR LOWER(b.target_id) = LOWER(bound_org.full_path))
			   AND (bound_org.id = t.org_id OR t.org_id = ANY(bound_org.ancestor_ids))
			INNER JOIN target_orgs o
				ON (o.id = bound_org.id OR bound_org.id = ANY(o.ancestor_ids))
			   AND (o.id = t.org_id OR t.org_id = ANY(o.ancestor_ids))
			WHERE b.tenant_id = $1 AND tm.principal_id = $2
			  AND b.target_type = 'org' AND b.target_id <> $4
		)
		SELECT COALESCE(MAX(
			CASE LOWER(role)
				WHEN 'owner' THEN 5
				WHEN 'admin' THEN 4
				WHEN 'maintainer' THEN 3
				WHEN 'write' THEN 2
				WHEN 'read' THEN 1
				ELSE 0
			END
		), 0)
		FROM grants`,
		tenantID, principalID, trimmed, OrgWildcardRepo, orgPrefix, lowerTarget,
	).Scan(&maxRank)
	if err != nil {
		return RoleNone, fmt.Errorf("query effective role: %w", mapPGError(err))
	}
	return roleFromRank(maxRank), nil
}

func (s *PostgresStore) GetEffectiveRolesBatch(ctx context.Context, tenantID string, principalIDs []string, repoID string) (map[string]Role, error) {
	out := make(map[string]Role, len(principalIDs))
	if len(principalIDs) == 0 {
		return out, nil
	}
	trimmed := strings.TrimSpace(repoID)
	lowerTarget := strings.ToLower(trimmed)
	orgPrefix, _ := extractRepoOrgPath(trimmed)

	rows, err := s.pool.Query(ctx, `
		WITH target_orgs AS (
			SELECT id, full_path, ancestor_ids
			FROM auth.organizations
			WHERE tenant_id = $1
			  AND (($5 <> '' AND LOWER(full_path) = $5) OR LOWER(full_path) = $6 OR id = $3)
		),
		grants AS (
			SELECT principal_id, role
			FROM auth.role_bindings
			WHERE tenant_id = $1 AND principal_id = ANY($2)
			  AND (LOWER(repo_id) = $6 OR repo_id = $4)
			UNION ALL
			SELECT m.principal_id, m.role
			FROM auth.org_memberships m
			INNER JOIN target_orgs o
				ON (o.id = m.org_id OR m.org_id = ANY(o.ancestor_ids))
			WHERE m.tenant_id = $1 AND m.principal_id = ANY($2)
			UNION ALL
			SELECT tm.principal_id, b.role
			FROM auth.team_role_bindings b
			INNER JOIN auth.org_team_members tm
				ON tm.tenant_id = b.tenant_id AND tm.team_id = b.team_id
			INNER JOIN auth.org_teams t
				ON t.tenant_id = b.tenant_id AND t.id = b.team_id
			INNER JOIN target_orgs o
				ON ($5 <> '' AND LOWER(o.full_path) = $5 AND (o.id = t.org_id OR t.org_id = ANY(o.ancestor_ids)))
			WHERE b.tenant_id = $1 AND tm.principal_id = ANY($2)
			  AND b.target_type = 'repo' AND b.target_id <> $4 AND LOWER(b.target_id) = $6
			UNION ALL
			SELECT tm.principal_id, b.role
			FROM auth.team_role_bindings b
			INNER JOIN auth.org_team_members tm
				ON tm.tenant_id = b.tenant_id AND tm.team_id = b.team_id
			INNER JOIN auth.org_teams t
				ON t.tenant_id = b.tenant_id AND t.id = b.team_id
			INNER JOIN auth.organizations bound_org
				ON bound_org.tenant_id = b.tenant_id
			   AND (b.target_id = bound_org.id OR LOWER(b.target_id) = LOWER(bound_org.full_path))
			   AND (bound_org.id = t.org_id OR t.org_id = ANY(bound_org.ancestor_ids))
			INNER JOIN target_orgs o
				ON (o.id = bound_org.id OR bound_org.id = ANY(o.ancestor_ids))
			   AND (o.id = t.org_id OR t.org_id = ANY(o.ancestor_ids))
			WHERE b.tenant_id = $1 AND tm.principal_id = ANY($2)
			  AND b.target_type = 'org' AND b.target_id <> $4
		)
		SELECT g.principal_id,
		       COALESCE(MAX(
		           CASE LOWER(g.role)
		               WHEN 'owner' THEN 5
		               WHEN 'admin' THEN 4
		               WHEN 'maintainer' THEN 3
		               WHEN 'write' THEN 2
		               WHEN 'read' THEN 1
		               ELSE 0
		           END
		       ), 0)
		FROM grants g
		INNER JOIN auth.principals p
			ON p.tenant_id = $1 AND p.id = g.principal_id AND p.active = TRUE
		GROUP BY g.principal_id`,
		tenantID, principalIDs, trimmed, OrgWildcardRepo, orgPrefix, lowerTarget,
	)
	if err != nil {
		return nil, fmt.Errorf("query effective roles batch: %w", mapPGError(err))
	}
	defer rows.Close()

	for rows.Next() {
		var pid string
		var rank int
		if err := rows.Scan(&pid, &rank); err != nil {
			return nil, err
		}
		out[pid] = roleFromRank(rank)
	}
	return out, rows.Err()
}

func (s *PostgresStore) GetPermissionProvenance(ctx context.Context, tenantID, principalID, target string) (PermissionProvenance, error) {
	trimmed := strings.TrimSpace(target)
	lowerTarget := strings.ToLower(trimmed)
	orgPrefix, _ := extractRepoOrgPath(trimmed)

	rows, err := s.pool.Query(ctx, `
		WITH target_orgs AS (
			SELECT id, full_path, ancestor_ids
			FROM auth.organizations
			WHERE tenant_id = $1
			  AND (($5 <> '' AND LOWER(full_path) = $5) OR LOWER(full_path) = $6 OR id = $3)
		)
		SELECT CASE WHEN repo_id = $4 THEN 'wildcard' ELSE 'direct_repo' END AS source,
		       role,
		       '' AS org_id,
		       '' AS org_full_path,
		       '' AS team_id,
		       '' AS team_name
		FROM auth.role_bindings
		WHERE tenant_id = $1 AND principal_id = $2
		  AND (LOWER(repo_id) = $6 OR repo_id = $4)
		UNION ALL
		SELECT CASE WHEN m.org_id = o.id THEN 'direct_org' ELSE 'inherited_org' END AS source,
		       m.role,
		       src_org.id AS org_id,
		       src_org.full_path AS org_full_path,
		       '' AS team_id,
		       '' AS team_name
		FROM auth.org_memberships m
		INNER JOIN target_orgs o
			ON (o.id = m.org_id OR m.org_id = ANY(o.ancestor_ids))
		INNER JOIN auth.organizations src_org
			ON src_org.tenant_id = m.tenant_id AND src_org.id = m.org_id
		WHERE m.tenant_id = $1 AND m.principal_id = $2
		UNION ALL
		SELECT 'team_overlay' AS source,
		       b.role,
		       '' AS org_id,
		       '' AS org_full_path,
		       t.id AS team_id,
		       t.name AS team_name
		FROM auth.team_role_bindings b
		INNER JOIN auth.org_team_members tm
			ON tm.tenant_id = b.tenant_id AND tm.team_id = b.team_id
		INNER JOIN auth.org_teams t
			ON t.tenant_id = b.tenant_id AND t.id = b.team_id
		INNER JOIN target_orgs o
			ON ($5 <> '' AND LOWER(o.full_path) = $5 AND (o.id = t.org_id OR t.org_id = ANY(o.ancestor_ids)))
		WHERE b.tenant_id = $1 AND tm.principal_id = $2
		  AND b.target_type = 'repo' AND b.target_id <> $4 AND LOWER(b.target_id) = $6
		UNION ALL
		SELECT 'team_overlay' AS source,
		       b.role,
		       '' AS org_id,
		       '' AS org_full_path,
		       t.id AS team_id,
		       t.name AS team_name
		FROM auth.team_role_bindings b
		INNER JOIN auth.org_team_members tm
			ON tm.tenant_id = b.tenant_id AND tm.team_id = b.team_id
		INNER JOIN auth.org_teams t
			ON t.tenant_id = b.tenant_id AND t.id = b.team_id
		INNER JOIN auth.organizations bound_org
			ON bound_org.tenant_id = b.tenant_id
		   AND (b.target_id = bound_org.id OR LOWER(b.target_id) = LOWER(bound_org.full_path))
		   AND (bound_org.id = t.org_id OR t.org_id = ANY(bound_org.ancestor_ids))
		INNER JOIN target_orgs o
			ON (o.id = bound_org.id OR bound_org.id = ANY(o.ancestor_ids))
		   AND (o.id = t.org_id OR t.org_id = ANY(o.ancestor_ids))
		WHERE b.tenant_id = $1 AND tm.principal_id = $2
		  AND b.target_type = 'org' AND b.target_id <> $4`,
		tenantID, principalID, trimmed, OrgWildcardRepo, orgPrefix, lowerTarget,
	)
	if err != nil {
		return PermissionProvenance{}, fmt.Errorf("query permission provenance: %w", mapPGError(err))
	}
	defer rows.Close()

	prov := PermissionProvenance{
		PrincipalID: principalID,
		Target:      trimmed,
		Entries:     []PermissionProvenanceEntry{},
	}
	seen := make(map[string]struct{})
	for rows.Next() {
		var source, rawRole, orgID, orgPath, teamID, teamName string
		if err := rows.Scan(&source, &rawRole, &orgID, &orgPath, &teamID, &teamName); err != nil {
			return PermissionProvenance{}, err
		}
		r, err := ParseRole(rawRole)
		if err != nil {
			continue
		}
		prov.EffectiveRole = HigherRole(prov.EffectiveRole, r)
		var label string
		switch source {
		case "wildcard":
			label = "Direct tenant-wide role"
		case "direct_repo":
			label = "Direct repo role"
		case "direct_org":
			label = "Direct org role"
		case "inherited_org":
			label = "Inherited from " + orgPath
		case "team_overlay":
			label = "Via team " + teamName
		}
		dedupKey := source + "|" + string(r) + "|" + orgID + "|" + teamID
		if _, dup := seen[dedupKey]; dup {
			continue
		}
		seen[dedupKey] = struct{}{}
		prov.Entries = append(prov.Entries, PermissionProvenanceEntry{
			Source:      source,
			Role:        r,
			Label:       label,
			OrgID:       orgID,
			OrgFullPath: orgPath,
			TeamID:      teamID,
			TeamName:    teamName,
		})
	}
	if err := rows.Err(); err != nil {
		return PermissionProvenance{}, err
	}
	sort.Slice(prov.Entries, func(i, j int) bool {
		if roleRank[prov.Entries[i].Role] != roleRank[prov.Entries[j].Role] {
			return roleRank[prov.Entries[i].Role] > roleRank[prov.Entries[j].Role]
		}
		return prov.Entries[i].Label < prov.Entries[j].Label
	})
	return prov, nil
}

func (s *PostgresStore) UpsertSSOProvider(ctx context.Context, p SSOProvider) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO auth.sso_providers (
			tenant_id, id, protocol, display_name, issuer_url, client_id, client_secret,
			redirect_uri, scopes, hosted_domain, workos_connection_id, workos_organization_id,
			workos_api_base_url, workos_webhook_secret, auto_provision, enabled, created_at, updated_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18)
		ON CONFLICT (tenant_id, id) DO UPDATE SET
			protocol = EXCLUDED.protocol,
			display_name = EXCLUDED.display_name,
			issuer_url = EXCLUDED.issuer_url,
			client_id = EXCLUDED.client_id,
			client_secret = CASE WHEN EXCLUDED.client_secret <> '' THEN EXCLUDED.client_secret ELSE auth.sso_providers.client_secret END,
			redirect_uri = EXCLUDED.redirect_uri,
			scopes = EXCLUDED.scopes,
			hosted_domain = EXCLUDED.hosted_domain,
			workos_connection_id = EXCLUDED.workos_connection_id,
			workos_organization_id = EXCLUDED.workos_organization_id,
			workos_api_base_url = EXCLUDED.workos_api_base_url,
			workos_webhook_secret = CASE WHEN EXCLUDED.workos_webhook_secret <> '' THEN EXCLUDED.workos_webhook_secret ELSE auth.sso_providers.workos_webhook_secret END,
			auto_provision = EXCLUDED.auto_provision,
			enabled = EXCLUDED.enabled,
			updated_at = EXCLUDED.updated_at`,
		p.TenantID, p.ID, p.Protocol, p.DisplayName, p.IssuerURL, p.ClientID, p.ClientSecret,
		p.RedirectURI, nonNilStringSlice(p.Scopes), p.HostedDomain, p.WorkOSConnectionID, p.WorkOSOrganizationID,
		p.WorkOSAPIBaseURL, p.WorkOSWebhookSecret, p.AutoProvision, p.Enabled, p.CreatedAt, p.UpdatedAt,
	)
	return mapPGError(err)
}

func (s *PostgresStore) GetSSOProvider(ctx context.Context, tenantID, providerID string) (SSOProvider, error) {
	var p SSOProvider
	err := s.pool.QueryRow(ctx, `
		SELECT tenant_id, id, protocol, display_name, issuer_url, client_id, client_secret,
		       redirect_uri, scopes, hosted_domain, workos_connection_id, workos_organization_id,
		       workos_api_base_url, workos_webhook_secret, auto_provision, enabled, created_at, updated_at
		FROM auth.sso_providers
		WHERE tenant_id = $1 AND id = $2`,
		tenantID, providerID,
	).Scan(
		&p.TenantID, &p.ID, &p.Protocol, &p.DisplayName, &p.IssuerURL, &p.ClientID, &p.ClientSecret,
		&p.RedirectURI, &p.Scopes, &p.HostedDomain, &p.WorkOSConnectionID, &p.WorkOSOrganizationID,
		&p.WorkOSAPIBaseURL, &p.WorkOSWebhookSecret, &p.AutoProvision, &p.Enabled, &p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		return SSOProvider{}, mapPGError(err)
	}
	return p, nil
}

func (s *PostgresStore) ListSSOProviders(ctx context.Context, tenantID string) ([]SSOProvider, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT tenant_id, id, protocol, display_name, issuer_url, client_id, client_secret,
		       redirect_uri, scopes, hosted_domain, workos_connection_id, workos_organization_id,
		       workos_api_base_url, workos_webhook_secret, auto_provision, enabled, created_at, updated_at
		FROM auth.sso_providers
		WHERE tenant_id = $1
		ORDER BY created_at ASC`,
		tenantID,
	)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	var out []SSOProvider
	for rows.Next() {
		var p SSOProvider
		if err := rows.Scan(
			&p.TenantID, &p.ID, &p.Protocol, &p.DisplayName, &p.IssuerURL, &p.ClientID, &p.ClientSecret,
			&p.RedirectURI, &p.Scopes, &p.HostedDomain, &p.WorkOSConnectionID, &p.WorkOSOrganizationID,
			&p.WorkOSAPIBaseURL, &p.WorkOSWebhookSecret, &p.AutoProvision, &p.Enabled, &p.CreatedAt, &p.UpdatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *PostgresStore) DeleteSSOProvider(ctx context.Context, tenantID, providerID string) error {
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM auth.sso_providers
		WHERE tenant_id = $1 AND id = $2`,
		tenantID, providerID,
	)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) CreateSSOAuthState(ctx context.Context, st SSOAuthState) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO auth.sso_auth_states
			(tenant_id, id, provider_id, state, nonce, pkce_verifier, redirect_uri, expires_at, used_at, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`,
		st.TenantID, st.ID, st.ProviderID, st.State, st.Nonce, st.PKCEVerifier, st.RedirectURI, st.ExpiresAt, st.UsedAt, st.CreatedAt,
	)
	return mapPGError(err)
}

func (s *PostgresStore) ConsumeSSOAuthState(ctx context.Context, tenantID, state string, now time.Time) (SSOAuthState, error) {
	var st SSOAuthState
	err := s.pool.QueryRow(ctx, `
		UPDATE auth.sso_auth_states
		SET used_at = $3
		WHERE tenant_id = $1 AND state = $2 AND used_at IS NULL AND expires_at > $3
		RETURNING tenant_id, id, provider_id, state, nonce, pkce_verifier, redirect_uri, expires_at, used_at, created_at`,
		tenantID, state, now,
	).Scan(&st.TenantID, &st.ID, &st.ProviderID, &st.State, &st.Nonce, &st.PKCEVerifier, &st.RedirectURI, &st.ExpiresAt, &st.UsedAt, &st.CreatedAt)
	if err != nil {
		return SSOAuthState{}, mapPGError(err)
	}
	return st, nil
}

func (s *PostgresStore) UpsertExternalIdentity(ctx context.Context, ext ExternalIdentity) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO auth.external_identities
			(tenant_id, id, idp_id, external_sub, principal_id, email, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
		ON CONFLICT (tenant_id, idp_id, external_sub) DO UPDATE SET
			principal_id = EXCLUDED.principal_id,
			email = EXCLUDED.email,
			updated_at = EXCLUDED.updated_at`,
		ext.TenantID, ext.ID, ext.IdPID, ext.ExternalSub, ext.PrincipalID, ext.Email, ext.CreatedAt, ext.UpdatedAt,
	)
	return mapPGError(err)
}

func (s *PostgresStore) GetExternalIdentityBySub(ctx context.Context, tenantID, idpID, externalSub string) (ExternalIdentity, error) {
	var ext ExternalIdentity
	err := s.pool.QueryRow(ctx, `
		SELECT tenant_id, id, idp_id, external_sub, principal_id, email, created_at, updated_at
		FROM auth.external_identities
		WHERE tenant_id = $1 AND idp_id = $2 AND external_sub = $3`,
		tenantID, idpID, externalSub,
	).Scan(&ext.TenantID, &ext.ID, &ext.IdPID, &ext.ExternalSub, &ext.PrincipalID, &ext.Email, &ext.CreatedAt, &ext.UpdatedAt)
	if err != nil {
		return ExternalIdentity{}, mapPGError(err)
	}
	return ext, nil
}

func (s *PostgresStore) CreateSCIMToken(ctx context.Context, t SCIMToken) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO auth.scim_tokens
			(tenant_id, id, idp_id, name, token_prefix, token_hash, revoked_at, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`,
		t.TenantID, t.ID, t.IdPID, t.Name, t.TokenPrefix, t.TokenHash, t.RevokedAt, t.CreatedAt,
	)
	return mapPGError(err)
}

func (s *PostgresStore) ListSCIMTokens(ctx context.Context, tenantID string) ([]SCIMToken, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT tenant_id, id, idp_id, name, token_prefix, token_hash, revoked_at, created_at
		FROM auth.scim_tokens
		WHERE tenant_id = $1
		ORDER BY created_at ASC`,
		tenantID,
	)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	var out []SCIMToken
	for rows.Next() {
		var t SCIMToken
		if err := rows.Scan(&t.TenantID, &t.ID, &t.IdPID, &t.Name, &t.TokenPrefix, &t.TokenHash, &t.RevokedAt, &t.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *PostgresStore) GetSCIMTokenByHash(ctx context.Context, tenantID, tokenHash string) (SCIMToken, error) {
	var t SCIMToken
	err := s.pool.QueryRow(ctx, `
		SELECT tenant_id, id, idp_id, name, token_prefix, token_hash, revoked_at, created_at
		FROM auth.scim_tokens
		WHERE tenant_id = $1 AND token_hash = $2`,
		tenantID, tokenHash,
	).Scan(&t.TenantID, &t.ID, &t.IdPID, &t.Name, &t.TokenPrefix, &t.TokenHash, &t.RevokedAt, &t.CreatedAt)
	if err != nil {
		return SCIMToken{}, mapPGError(err)
	}
	return t, nil
}

func (s *PostgresStore) RevokeSCIMToken(ctx context.Context, tenantID, tokenID string, revokedAt time.Time) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE auth.scim_tokens
		SET revoked_at = $3
		WHERE tenant_id = $1 AND id = $2`,
		tenantID, tokenID, revokedAt,
	)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) UpsertDirectoryGroup(ctx context.Context, g DirectoryGroup) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO auth.directory_groups
			(tenant_id, id, idp_id, external_group_id, display_name, mapped_repo_id, mapped_role, member_principal_ids, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
		ON CONFLICT (tenant_id, idp_id, external_group_id) DO UPDATE SET
			display_name = EXCLUDED.display_name,
			mapped_repo_id = EXCLUDED.mapped_repo_id,
			mapped_role = EXCLUDED.mapped_role,
			member_principal_ids = EXCLUDED.member_principal_ids,
			updated_at = EXCLUDED.updated_at`,
		g.TenantID, g.ID, g.IdPID, g.ExternalGroupID, g.DisplayName, g.MappedRepoID, string(g.MappedRole), nonNilStringSlice(g.MemberPrincipalIDs), g.CreatedAt, g.UpdatedAt,
	)
	return mapPGError(err)
}

func (s *PostgresStore) GetDirectoryGroupByID(ctx context.Context, tenantID, groupID string) (DirectoryGroup, error) {
	var g DirectoryGroup
	var roleStr string
	err := s.pool.QueryRow(ctx, `
		SELECT tenant_id, id, idp_id, external_group_id, display_name, mapped_repo_id, mapped_role, member_principal_ids, created_at, updated_at
		FROM auth.directory_groups
		WHERE tenant_id = $1 AND id = $2`,
		tenantID, groupID,
	).Scan(&g.TenantID, &g.ID, &g.IdPID, &g.ExternalGroupID, &g.DisplayName, &g.MappedRepoID, &roleStr, &g.MemberPrincipalIDs, &g.CreatedAt, &g.UpdatedAt)
	if err != nil {
		return DirectoryGroup{}, mapPGError(err)
	}
	g.MappedRole = Role(roleStr)
	return g, nil
}

func (s *PostgresStore) GetDirectoryGroupByExternalID(ctx context.Context, tenantID, idpID, externalGroupID string) (DirectoryGroup, error) {
	var g DirectoryGroup
	var roleStr string
	err := s.pool.QueryRow(ctx, `
		SELECT tenant_id, id, idp_id, external_group_id, display_name, mapped_repo_id, mapped_role, member_principal_ids, created_at, updated_at
		FROM auth.directory_groups
		WHERE tenant_id = $1 AND idp_id = $2 AND external_group_id = $3`,
		tenantID, idpID, externalGroupID,
	).Scan(&g.TenantID, &g.ID, &g.IdPID, &g.ExternalGroupID, &g.DisplayName, &g.MappedRepoID, &roleStr, &g.MemberPrincipalIDs, &g.CreatedAt, &g.UpdatedAt)
	if err != nil {
		return DirectoryGroup{}, mapPGError(err)
	}
	g.MappedRole = Role(roleStr)
	return g, nil
}

func (s *PostgresStore) ListDirectoryGroups(ctx context.Context, tenantID string) ([]DirectoryGroup, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT tenant_id, id, idp_id, external_group_id, display_name, mapped_repo_id, mapped_role, member_principal_ids, created_at, updated_at
		FROM auth.directory_groups
		WHERE tenant_id = $1
		ORDER BY created_at ASC`,
		tenantID,
	)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	var out []DirectoryGroup
	for rows.Next() {
		var g DirectoryGroup
		var roleStr string
		if err := rows.Scan(&g.TenantID, &g.ID, &g.IdPID, &g.ExternalGroupID, &g.DisplayName, &g.MappedRepoID, &roleStr, &g.MemberPrincipalIDs, &g.CreatedAt, &g.UpdatedAt); err != nil {
			return nil, err
		}
		g.MappedRole = Role(roleStr)
		out = append(out, g)
	}
	return out, rows.Err()
}

func (s *PostgresStore) DeleteDirectoryGroup(ctx context.Context, tenantID, groupID string) error {
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM auth.directory_groups
		WHERE tenant_id = $1 AND id = $2`,
		tenantID, groupID,
	)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// --- User Profiles & Follows ---

func (s *PostgresStore) UpsertUserProfile(ctx context.Context, p UserProfile) error {
	pinned := nonNilStringSlice(p.PinnedRepoIDs)
	settingsRaw, err := marshalSettingsJSON(p.Settings)
	if err != nil {
		return fmt.Errorf("marshal user settings_json: %w", err)
	}
	_, err = s.pool.Exec(ctx, `
		INSERT INTO auth.user_profiles
			(tenant_id, id, principal_id, display_name, bio, company, location, website_url, avatar_url, pinned_repo_ids, settings_json, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11::jsonb,$12)
		ON CONFLICT (tenant_id, principal_id) DO UPDATE SET
			display_name = EXCLUDED.display_name,
			bio = EXCLUDED.bio,
			company = EXCLUDED.company,
			location = EXCLUDED.location,
			website_url = EXCLUDED.website_url,
			avatar_url = EXCLUDED.avatar_url,
			pinned_repo_ids = EXCLUDED.pinned_repo_ids,
			settings_json = EXCLUDED.settings_json,
			updated_at = EXCLUDED.updated_at`,
		p.TenantID, p.ID, p.PrincipalID, p.DisplayName, p.Bio, p.Company, p.Location, p.WebsiteURL, p.AvatarURL, pinned, settingsRaw, p.UpdatedAt,
	)
	return mapPGError(err)
}

func (s *PostgresStore) GetUserProfile(ctx context.Context, tenantID, principalID string) (UserProfile, error) {
	var p UserProfile
	var settingsRaw []byte
	err := s.pool.QueryRow(ctx, `
		SELECT tenant_id, id, principal_id, display_name, bio, company, location, website_url, avatar_url, pinned_repo_ids, COALESCE(settings_json, '{}'::jsonb), updated_at
		FROM auth.user_profiles
		WHERE tenant_id = $1 AND principal_id = $2`,
		tenantID, principalID,
	).Scan(&p.TenantID, &p.ID, &p.PrincipalID, &p.DisplayName, &p.Bio, &p.Company, &p.Location, &p.WebsiteURL, &p.AvatarURL, &p.PinnedRepoIDs, &settingsRaw, &p.UpdatedAt)
	if err != nil {
		return UserProfile{}, mapPGError(err)
	}
	p.Settings = unmarshalSettingsJSON(settingsRaw)
	return p, nil
}

func (s *PostgresStore) CreateUserFollow(ctx context.Context, f UserFollow) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO auth.user_follows (tenant_id, id, follower_id, following_id, created_at)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (tenant_id, follower_id, following_id) DO NOTHING`,
		f.TenantID, f.ID, f.FollowerID, f.FollowingID, f.CreatedAt,
	)
	return mapPGError(err)
}

func (s *PostgresStore) DeleteUserFollow(ctx context.Context, tenantID, followerID, followingID string) error {
	_, err := s.pool.Exec(ctx, `
		DELETE FROM auth.user_follows
		WHERE tenant_id = $1 AND follower_id = $2 AND following_id = $3`,
		tenantID, followerID, followingID,
	)
	return mapPGError(err)
}

func (s *PostgresStore) IsFollowing(ctx context.Context, tenantID, followerID, followingID string) (bool, error) {
	var exists bool
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM auth.user_follows
			WHERE tenant_id = $1 AND follower_id = $2 AND following_id = $3
		)`,
		tenantID, followerID, followingID,
	).Scan(&exists)
	if err != nil {
		return false, mapPGError(err)
	}
	return exists, nil
}

func (s *PostgresStore) CountFollowers(ctx context.Context, tenantID, principalID string) (int64, error) {
	var n int64
	err := s.pool.QueryRow(ctx, `
		SELECT COUNT(*)
		FROM auth.user_follows
		WHERE tenant_id = $1 AND following_id = $2`,
		tenantID, principalID,
	).Scan(&n)
	if err != nil {
		return 0, mapPGError(err)
	}
	return n, nil
}

func (s *PostgresStore) CountFollowing(ctx context.Context, tenantID, principalID string) (int64, error) {
	var n int64
	err := s.pool.QueryRow(ctx, `
		SELECT COUNT(*)
		FROM auth.user_follows
		WHERE tenant_id = $1 AND follower_id = $2`,
		tenantID, principalID,
	).Scan(&n)
	if err != nil {
		return 0, mapPGError(err)
	}
	return n, nil
}

// --- Organizations, Memberships & Teams ---

func nullableText(s string) any {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return s
}

const orgSelectColumns = `tenant_id, id, COALESCE(parent_id, ''), depth, full_path, ancestor_ids, slug, display_name, description, verified_domain, domain_verified, location, website_url, avatar_url, pinned_repo_ids, COALESCE(settings_json, '{}'::jsonb), is_personal, created_at, updated_at`

func scanOrganization(row pgx.Row) (Organization, error) {
	var org Organization
	var settingsRaw []byte
	err := row.Scan(
		&org.TenantID, &org.ID, &org.ParentID, &org.Depth, &org.FullPath, &org.AncestorIDs,
		&org.Slug, &org.DisplayName, &org.Description, &org.VerifiedDomain, &org.DomainVerified,
		&org.Location, &org.WebsiteURL, &org.AvatarURL, &org.PinnedRepoIDs, &settingsRaw, &org.IsPersonal,
		&org.CreatedAt, &org.UpdatedAt,
	)
	if err != nil {
		return Organization{}, mapPGError(err)
	}
	org.Settings = unmarshalSettingsJSON(settingsRaw)
	if org.FullPath == "" {
		org.FullPath = org.Slug
	}
	if org.AncestorIDs == nil {
		org.AncestorIDs = []string{}
	}
	if org.PinnedRepoIDs == nil {
		org.PinnedRepoIDs = []string{}
	}
	return org, nil
}

func (s *PostgresStore) CreateOrganization(ctx context.Context, org Organization) error {
	org = cloneOrg(org)
	settingsRaw, err := marshalSettingsJSON(org.Settings)
	if err != nil {
		return fmt.Errorf("marshal org settings_json: %w", err)
	}
	_, err = s.pool.Exec(ctx, `
		INSERT INTO auth.organizations
			(tenant_id, id, parent_id, depth, full_path, ancestor_ids, slug, display_name, description, verified_domain, domain_verified, location, website_url, avatar_url, pinned_repo_ids, settings_json, is_personal, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16::jsonb,$17,$18,$19)`,
		org.TenantID, org.ID, nullableText(org.ParentID), org.Depth, org.FullPath, nonNilStringSlice(org.AncestorIDs),
		org.Slug, org.DisplayName, org.Description, org.VerifiedDomain, org.DomainVerified,
		org.Location, org.WebsiteURL, org.AvatarURL, nonNilStringSlice(org.PinnedRepoIDs), settingsRaw, org.IsPersonal, org.CreatedAt, org.UpdatedAt,
	)
	if err != nil {
		return mapPGError(err)
	}
	_, _ = s.pool.Exec(ctx, `DELETE FROM auth.org_redirect_aliases WHERE tenant_id = $1 AND old_full_path = $2`, org.TenantID, strings.ToLower(org.FullPath))
	return nil
}

func (s *PostgresStore) CreateOrganizationWithOwner(ctx context.Context, org Organization, owner OrgMembership) error {
	org = cloneOrg(org)
	settingsRaw, err := marshalSettingsJSON(org.Settings)
	if err != nil {
		return fmt.Errorf("marshal org settings_json: %w", err)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return mapPGError(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `
		INSERT INTO auth.organizations
			(tenant_id, id, parent_id, depth, full_path, ancestor_ids, slug, display_name, description, verified_domain, domain_verified, location, website_url, avatar_url, pinned_repo_ids, settings_json, is_personal, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16::jsonb,$17,$18,$19)`,
		org.TenantID, org.ID, nullableText(org.ParentID), org.Depth, org.FullPath, nonNilStringSlice(org.AncestorIDs),
		org.Slug, org.DisplayName, org.Description, org.VerifiedDomain, org.DomainVerified,
		org.Location, org.WebsiteURL, org.AvatarURL, nonNilStringSlice(org.PinnedRepoIDs), settingsRaw, org.IsPersonal, org.CreatedAt, org.UpdatedAt,
	); err != nil {
		return mapPGError(err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO auth.org_memberships (tenant_id, id, org_id, principal_id, role, visibility, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		owner.TenantID, owner.ID, owner.OrgID, owner.PrincipalID, string(owner.Role), string(owner.Visibility), owner.CreatedAt,
	); err != nil {
		return mapPGError(err)
	}
	_, _ = tx.Exec(ctx, `DELETE FROM auth.org_redirect_aliases WHERE tenant_id = $1 AND old_full_path = $2`, org.TenantID, strings.ToLower(org.FullPath))
	return mapPGError(tx.Commit(ctx))
}

func (s *PostgresStore) GetOrganizationBySlug(ctx context.Context, tenantID, slug string) (Organization, error) {
	org, err := scanOrganization(s.pool.QueryRow(ctx, `
		SELECT `+orgSelectColumns+`
		FROM auth.organizations
		WHERE tenant_id = $1 AND LOWER(full_path) = LOWER($2)`,
		tenantID, slug,
	))
	if err == nil || !errors.Is(err, ErrNotFound) {
		return org, err
	}
	return scanOrganization(s.pool.QueryRow(ctx, `
		SELECT `+orgSelectColumns+`
		FROM auth.organizations
		WHERE tenant_id = $1 AND parent_id IS NULL AND LOWER(slug) = LOWER($2)`,
		tenantID, slug,
	))
}

func (s *PostgresStore) GetOrganizationByFullPath(ctx context.Context, tenantID, fullPath string) (Organization, error) {
	return scanOrganization(s.pool.QueryRow(ctx, `
		SELECT `+orgSelectColumns+`
		FROM auth.organizations
		WHERE tenant_id = $1 AND LOWER(full_path) = LOWER($2)`,
		tenantID, fullPath,
	))
}

func (s *PostgresStore) GetOrganizationByID(ctx context.Context, tenantID, orgID string) (Organization, error) {
	return scanOrganization(s.pool.QueryRow(ctx, `
		SELECT `+orgSelectColumns+`
		FROM auth.organizations
		WHERE tenant_id = $1 AND id = $2`,
		tenantID, orgID,
	))
}

func (s *PostgresStore) ListChildOrganizations(ctx context.Context, tenantID, parentID string) ([]Organization, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+orgSelectColumns+`
		FROM auth.organizations
		WHERE tenant_id = $1 AND parent_id = $2
		ORDER BY full_path ASC`,
		tenantID, parentID,
	)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()
	var out []Organization
	for rows.Next() {
		org, err := scanOrganization(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, org)
	}
	return out, rows.Err()
}

func (s *PostgresStore) ListDescendantOrganizations(ctx context.Context, tenantID, orgID string) ([]Organization, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+orgSelectColumns+`
		FROM auth.organizations
		WHERE tenant_id = $1 AND $2 = ANY(ancestor_ids)
		ORDER BY depth ASC, full_path ASC`,
		tenantID, orgID,
	)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()
	var out []Organization
	for rows.Next() {
		org, err := scanOrganization(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, org)
	}
	return out, rows.Err()
}

func (s *PostgresStore) ListPublicOrganizations(ctx context.Context, tenantID string, limit int) ([]Organization, error) {
	if limit <= 0 {
		limit = 30
	}
	rows, err := s.pool.Query(ctx, `
		SELECT `+orgSelectColumns+`
		FROM auth.organizations
		WHERE tenant_id = $1 AND is_personal = FALSE
		ORDER BY updated_at DESC, full_path ASC
		LIMIT $2`,
		tenantID, limit,
	)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()
	out := make([]Organization, 0)
	for rows.Next() {
		org, scanErr := scanOrganization(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, org)
	}
	return out, rows.Err()
}

func (s *PostgresStore) ListPublicUsers(ctx context.Context, tenantID string, limit int) ([]PublicUserSummary, error) {
	if limit <= 0 {
		limit = 30
	}
	rows, err := s.pool.Query(ctx, `
		SELECT
			p.username,
			COALESCE(NULLIF(up.display_name, ''), p.username),
			COALESCE(up.bio, ''),
			COALESCE(up.avatar_url, '')
		FROM auth.principals p
		LEFT JOIN auth.user_profiles up
		  ON up.tenant_id = p.tenant_id AND up.principal_id = p.id
		WHERE p.tenant_id = $1 AND p.active = TRUE
		ORDER BY GREATEST(p.updated_at, COALESCE(up.updated_at, p.updated_at)) DESC, p.username ASC
		LIMIT $2`,
		tenantID, limit,
	)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()
	out := make([]PublicUserSummary, 0)
	for rows.Next() {
		var u PublicUserSummary
		if scanErr := rows.Scan(&u.Username, &u.DisplayName, &u.Bio, &u.AvatarURL); scanErr != nil {
			return nil, mapPGError(scanErr)
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (s *PostgresStore) DeleteOrganization(ctx context.Context, tenantID, orgID string) error {
	_, err := s.DeleteOrganizationCascade(ctx, tenantID, orgID)
	return err
}

func (s *PostgresStore) DeleteOrganizationCascade(ctx context.Context, tenantID, orgID string) ([]Organization, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rows, err := tx.Query(ctx, `
		SELECT `+orgSelectColumns+`
		FROM auth.organizations
		WHERE tenant_id = $1 AND (id = $2 OR $2 = ANY(ancestor_ids))
		ORDER BY depth ASC, full_path ASC
		FOR UPDATE`,
		tenantID, orgID,
	)
	if err != nil {
		return nil, mapPGError(err)
	}
	var affected []Organization
	for rows.Next() {
		org, err := scanOrganization(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		affected = append(affected, org)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(affected) == 0 {
		return nil, ErrNotFound
	}

	deletedIDs := make([]string, 0, len(affected))
	for _, o := range affected {
		deletedIDs = append(deletedIDs, o.ID)
	}
	if _, err := tx.Exec(ctx, `
		DELETE FROM auth.team_role_bindings
		WHERE tenant_id = $1 AND target_type = 'org' AND target_id = ANY($2)`,
		tenantID, deletedIDs,
	); err != nil {
		return nil, mapPGError(err)
	}
	if _, err := tx.Exec(ctx, `
		DELETE FROM auth.organizations
		WHERE tenant_id = $1 AND id = $2`,
		tenantID, orgID,
	); err != nil {
		return nil, mapPGError(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, mapPGError(err)
	}
	return affected, nil
}

func (s *PostgresStore) MoveOrganizationAtomic(
	ctx context.Context,
	tenantID, orgID, newParentID, newSlug string,
	maxDepth int,
	now time.Time,
) (Organization, []Organization, []OrgRedirectAlias, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Organization{}, nil, nil, mapPGError(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	org, err := scanOrganization(tx.QueryRow(ctx, `
		SELECT `+orgSelectColumns+`
		FROM auth.organizations
		WHERE tenant_id = $1 AND id = $2
		FOR UPDATE`,
		tenantID, orgID,
	))
	if err != nil {
		return Organization{}, nil, nil, err
	}
	if org.IsPersonal {
		return Organization{}, nil, nil, ErrPersonalOrgProtected
	}

	var (
		newDepth     int
		newAncestors = []string{}
		parentPath   string
	)
	if newParentID != "" {
		if newParentID == org.ID {
			return Organization{}, nil, nil, ErrOrgCycle
		}
		parent, err := scanOrganization(tx.QueryRow(ctx, `
			SELECT `+orgSelectColumns+`
			FROM auth.organizations
			WHERE tenant_id = $1 AND id = $2
			FOR UPDATE`,
			tenantID, newParentID,
		))
		if err != nil {
			return Organization{}, nil, nil, err
		}
		if parent.IsPersonal {
			return Organization{}, nil, nil, ErrPersonalOrgProtected
		}
		if slices.Contains(parent.AncestorIDs, org.ID) {
			return Organization{}, nil, nil, ErrOrgCycle
		}
		newDepth = parent.Depth + 1
		newAncestors = append(append([]string(nil), parent.AncestorIDs...), parent.ID)
		parentPath = parent.FullPath
	}

	descRows, err := tx.Query(ctx, `
		SELECT `+orgSelectColumns+`
		FROM auth.organizations
		WHERE tenant_id = $1 AND $2 = ANY(ancestor_ids)
		ORDER BY depth ASC, full_path ASC
		FOR UPDATE`,
		tenantID, org.ID,
	)
	if err != nil {
		return Organization{}, nil, nil, mapPGError(err)
	}
	var descendants []Organization
	maxDescOffset := 0
	for descRows.Next() {
		d, err := scanOrganization(descRows)
		if err != nil {
			descRows.Close()
			return Organization{}, nil, nil, err
		}
		if offset := d.Depth - org.Depth; offset > maxDescOffset {
			maxDescOffset = offset
		}
		descendants = append(descendants, d)
	}
	descRows.Close()
	if err := descRows.Err(); err != nil {
		return Organization{}, nil, nil, err
	}
	if newDepth+maxDescOffset > maxDepth {
		return Organization{}, nil, nil, ErrMaxDepthExceeded
	}

	slug := org.Slug
	if newSlug != "" {
		slug = newSlug
	}
	newFullPath := slug
	if parentPath != "" {
		newFullPath = parentPath + "/" + slug
	}

	oldRootPath := org.FullPath
	depthDelta := newDepth - org.Depth
	updatedRoot := org
	updatedRoot.ParentID = newParentID
	updatedRoot.Slug = slug
	updatedRoot.Depth = newDepth
	updatedRoot.FullPath = newFullPath
	updatedRoot.AncestorIDs = newAncestors
	updatedRoot.UpdatedAt = now.UTC()

	if _, err := tx.Exec(ctx, `
		UPDATE auth.organizations
		SET parent_id = $3, slug = $4, depth = $5, full_path = $6, ancestor_ids = $7, updated_at = $8
		WHERE tenant_id = $1 AND id = $2`,
		tenantID, updatedRoot.ID, nullableText(updatedRoot.ParentID), updatedRoot.Slug,
		updatedRoot.Depth, updatedRoot.FullPath, nonNilStringSlice(updatedRoot.AncestorIDs), updatedRoot.UpdatedAt,
	); err != nil {
		return Organization{}, nil, nil, mapPGError(err)
	}

	var aliases []OrgRedirectAlias
	if !strings.EqualFold(oldRootPath, updatedRoot.FullPath) {
		rawID, err := id.NewID()
		if err != nil {
			return Organization{}, nil, nil, err
		}
		alias := OrgRedirectAlias{
			ID:          "ora_" + rawID,
			TenantID:    tenantID,
			OldFullPath: strings.ToLower(oldRootPath),
			OrgID:       updatedRoot.ID,
			CreatedAt:   now.UTC(),
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO auth.org_redirect_aliases (tenant_id, id, old_full_path, org_id, created_at)
			VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (tenant_id, old_full_path) DO UPDATE SET org_id = EXCLUDED.org_id, created_at = EXCLUDED.created_at`,
			alias.TenantID, alias.ID, alias.OldFullPath, alias.OrgID, alias.CreatedAt,
		); err != nil {
			return Organization{}, nil, nil, mapPGError(err)
		}
		_, _ = tx.Exec(ctx, `DELETE FROM auth.org_redirect_aliases WHERE tenant_id = $1 AND old_full_path = $2`, tenantID, strings.ToLower(updatedRoot.FullPath))
		aliases = append(aliases, alias)
	}

	updatedDesc := make([]Organization, 0, len(descendants))
	for _, d := range descendants {
		oldDPath := d.FullPath
		suffix := strings.TrimPrefix(d.FullPath, oldRootPath+"/")
		d.FullPath = newFullPath + "/" + suffix
		d.Depth += depthDelta
		idx := slices.Index(d.AncestorIDs, org.ID)
		var dAnc []string
		dAnc = append(dAnc, newAncestors...)
		if idx >= 0 {
			dAnc = append(dAnc, d.AncestorIDs[idx:]...)
		} else {
			dAnc = append(dAnc, org.ID)
		}
		d.AncestorIDs = dAnc
		d.UpdatedAt = now.UTC()
		if _, err := tx.Exec(ctx, `
			UPDATE auth.organizations
			SET depth = $3, full_path = $4, ancestor_ids = $5, updated_at = $6
			WHERE tenant_id = $1 AND id = $2`,
			tenantID, d.ID, d.Depth, d.FullPath, nonNilStringSlice(d.AncestorIDs), d.UpdatedAt,
		); err != nil {
			return Organization{}, nil, nil, mapPGError(err)
		}
		if !strings.EqualFold(oldDPath, d.FullPath) {
			rawID, err := id.NewID()
			if err != nil {
				return Organization{}, nil, nil, err
			}
			alias := OrgRedirectAlias{
				ID:          "ora_" + rawID,
				TenantID:    tenantID,
				OldFullPath: strings.ToLower(oldDPath),
				OrgID:       d.ID,
				CreatedAt:   now.UTC(),
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO auth.org_redirect_aliases (tenant_id, id, old_full_path, org_id, created_at)
				VALUES ($1, $2, $3, $4, $5)
				ON CONFLICT (tenant_id, old_full_path) DO UPDATE SET org_id = EXCLUDED.org_id, created_at = EXCLUDED.created_at`,
				alias.TenantID, alias.ID, alias.OldFullPath, alias.OrgID, alias.CreatedAt,
			); err != nil {
				return Organization{}, nil, nil, mapPGError(err)
			}
			_, _ = tx.Exec(ctx, `DELETE FROM auth.org_redirect_aliases WHERE tenant_id = $1 AND old_full_path = $2`, tenantID, strings.ToLower(d.FullPath))
			aliases = append(aliases, alias)
		}
		updatedDesc = append(updatedDesc, d)
	}

	if err := tx.Commit(ctx); err != nil {
		return Organization{}, nil, nil, mapPGError(err)
	}
	return updatedRoot, updatedDesc, aliases, nil
}

func (s *PostgresStore) UpsertOrgRedirectAlias(ctx context.Context, alias OrgRedirectAlias) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO auth.org_redirect_aliases (tenant_id, id, old_full_path, org_id, created_at)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (tenant_id, old_full_path) DO UPDATE SET org_id = EXCLUDED.org_id, created_at = EXCLUDED.created_at`,
		alias.TenantID, alias.ID, strings.ToLower(strings.TrimSpace(alias.OldFullPath)), alias.OrgID, alias.CreatedAt,
	)
	return mapPGError(err)
}

func (s *PostgresStore) GetOrgRedirectAlias(ctx context.Context, tenantID, oldFullPath string) (OrgRedirectAlias, error) {
	var alias OrgRedirectAlias
	err := s.pool.QueryRow(ctx, `
		SELECT tenant_id, id, old_full_path, org_id, created_at
		FROM auth.org_redirect_aliases
		WHERE tenant_id = $1 AND old_full_path = $2`,
		tenantID, strings.ToLower(strings.TrimSpace(oldFullPath)),
	).Scan(&alias.TenantID, &alias.ID, &alias.OldFullPath, &alias.OrgID, &alias.CreatedAt)
	if err != nil {
		return OrgRedirectAlias{}, mapPGError(err)
	}
	return alias, nil
}

func (s *PostgresStore) DeleteOrgRedirectAliasByPath(ctx context.Context, tenantID, oldFullPath string) error {
	_, err := s.pool.Exec(ctx, `
		DELETE FROM auth.org_redirect_aliases
		WHERE tenant_id = $1 AND old_full_path = $2`,
		tenantID, strings.ToLower(strings.TrimSpace(oldFullPath)),
	)
	return mapPGError(err)
}

func (s *PostgresStore) UpdateOrganization(ctx context.Context, org Organization) error {
	pinned := nonNilStringSlice(org.PinnedRepoIDs)
	settingsRaw, err := marshalSettingsJSON(org.Settings)
	if err != nil {
		return fmt.Errorf("marshal org settings_json: %w", err)
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE auth.organizations
		SET display_name = $3, description = $4, verified_domain = $5, domain_verified = $6,
		    location = $7, website_url = $8, avatar_url = $9, pinned_repo_ids = $10, settings_json = $11::jsonb, updated_at = $12
		WHERE tenant_id = $1 AND id = $2`,
		org.TenantID, org.ID, org.DisplayName, org.Description, org.VerifiedDomain, org.DomainVerified,
		org.Location, org.WebsiteURL, org.AvatarURL, pinned, settingsRaw, org.UpdatedAt,
	)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) UpsertOrgMembership(ctx context.Context, m OrgMembership) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO auth.org_memberships (tenant_id, id, org_id, principal_id, role, visibility, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (tenant_id, org_id, principal_id) DO UPDATE SET
			role = EXCLUDED.role,
			visibility = EXCLUDED.visibility`,
		m.TenantID, m.ID, m.OrgID, m.PrincipalID, string(m.Role), string(m.Visibility), m.CreatedAt,
	)
	return mapPGError(err)
}

func (s *PostgresStore) DeleteOrgMembership(ctx context.Context, tenantID, orgID, principalID string) error {
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM auth.org_memberships
		WHERE tenant_id = $1 AND org_id = $2 AND principal_id = $3`,
		tenantID, orgID, principalID,
	)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) lockOrgOwnerCount(ctx context.Context, tx pgx.Tx, tenantID, orgID string) (int, error) {
	rows, err := tx.Query(ctx, `
		SELECT principal_id
		FROM auth.org_memberships
		WHERE tenant_id = $1 AND org_id = $2 AND role = 'owner'
		FOR UPDATE`,
		tenantID, orgID,
	)
	if err != nil {
		return 0, mapPGError(err)
	}
	defer rows.Close()
	owners := 0
	for rows.Next() {
		var pid string
		if err := rows.Scan(&pid); err != nil {
			return 0, err
		}
		owners++
	}
	return owners, rows.Err()
}

func (s *PostgresStore) UpdateOrgMembershipAtomic(
	ctx context.Context,
	tenantID, orgID, principalID string,
	newRole Role,
	visibility *MembershipVisibility,
) (OrgMembership, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return OrgMembership{}, mapPGError(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	ownerCount, err := s.lockOrgOwnerCount(ctx, tx, tenantID, orgID)
	if err != nil {
		return OrgMembership{}, err
	}

	var m OrgMembership
	var roleStr, visStr string
	err = tx.QueryRow(ctx, `
		SELECT tenant_id, id, org_id, principal_id, role, visibility, created_at
		FROM auth.org_memberships
		WHERE tenant_id = $1 AND org_id = $2 AND principal_id = $3
		FOR UPDATE`,
		tenantID, orgID, principalID,
	).Scan(&m.TenantID, &m.ID, &m.OrgID, &m.PrincipalID, &roleStr, &visStr, &m.CreatedAt)
	if err != nil {
		return OrgMembership{}, mapPGError(err)
	}
	m.Role = Role(roleStr)
	m.Visibility = MembershipVisibility(visStr)

	if m.Role == RoleOwner && newRole != RoleOwner && ownerCount <= 1 {
		return OrgMembership{}, ErrLastOwnerProtected
	}
	m.Role = newRole
	if visibility != nil {
		m.Visibility = *visibility
	}
	if _, err := tx.Exec(ctx, `
		UPDATE auth.org_memberships
		SET role = $4, visibility = $5
		WHERE tenant_id = $1 AND org_id = $2 AND principal_id = $3`,
		tenantID, orgID, principalID, string(m.Role), string(m.Visibility),
	); err != nil {
		return OrgMembership{}, mapPGError(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return OrgMembership{}, mapPGError(err)
	}
	return m, nil
}

func (s *PostgresStore) RemoveOrgMembershipAtomic(ctx context.Context, tenantID, orgID, principalID string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return mapPGError(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	ownerCount, err := s.lockOrgOwnerCount(ctx, tx, tenantID, orgID)
	if err != nil {
		return err
	}

	var roleStr string
	err = tx.QueryRow(ctx, `
		SELECT role
		FROM auth.org_memberships
		WHERE tenant_id = $1 AND org_id = $2 AND principal_id = $3
		FOR UPDATE`,
		tenantID, orgID, principalID,
	).Scan(&roleStr)
	if err != nil {
		return mapPGError(err)
	}
	if Role(roleStr) == RoleOwner && ownerCount <= 1 {
		return ErrLastOwnerProtected
	}
	if _, err := tx.Exec(ctx, `
		DELETE FROM auth.org_memberships
		WHERE tenant_id = $1 AND org_id = $2 AND principal_id = $3`,
		tenantID, orgID, principalID,
	); err != nil {
		return mapPGError(err)
	}
	return mapPGError(tx.Commit(ctx))
}

// --- Organization Invitations ---

func (s *PostgresStore) CreateOrgInvitation(ctx context.Context, inv OrgInvitation) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO auth.org_invitations
			(tenant_id, id, org_id, email, role, token_hash, invited_by, status, expires_at, created_at, accepted_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`,
		inv.TenantID, inv.ID, inv.OrgID, inv.Email, string(inv.Role), inv.TokenHash,
		inv.InvitedBy, string(inv.Status), inv.ExpiresAt, inv.CreatedAt, inv.AcceptedAt,
	)
	return mapPGError(err)
}

func (s *PostgresStore) GetOrgInvitationByID(ctx context.Context, tenantID, inviteID string) (OrgInvitation, error) {
	var inv OrgInvitation
	var roleStr, statusStr string
	err := s.pool.QueryRow(ctx, `
		SELECT tenant_id, id, org_id, email, role, token_hash, invited_by, status, expires_at, created_at, accepted_at
		FROM auth.org_invitations
		WHERE tenant_id = $1 AND id = $2`,
		tenantID, inviteID,
	).Scan(
		&inv.TenantID, &inv.ID, &inv.OrgID, &inv.Email, &roleStr, &inv.TokenHash,
		&inv.InvitedBy, &statusStr, &inv.ExpiresAt, &inv.CreatedAt, &inv.AcceptedAt,
	)
	if err != nil {
		return OrgInvitation{}, mapPGError(err)
	}
	inv.Role = Role(roleStr)
	inv.Status = OrgInvitationStatus(statusStr)
	return inv, nil
}

func (s *PostgresStore) GetOrgInvitationByTokenHash(ctx context.Context, tenantID, tokenHash string) (OrgInvitation, error) {
	var inv OrgInvitation
	var roleStr, statusStr string
	err := s.pool.QueryRow(ctx, `
		SELECT tenant_id, id, org_id, email, role, token_hash, invited_by, status, expires_at, created_at, accepted_at
		FROM auth.org_invitations
		WHERE tenant_id = $1 AND token_hash = $2`,
		tenantID, tokenHash,
	).Scan(
		&inv.TenantID, &inv.ID, &inv.OrgID, &inv.Email, &roleStr, &inv.TokenHash,
		&inv.InvitedBy, &statusStr, &inv.ExpiresAt, &inv.CreatedAt, &inv.AcceptedAt,
	)
	if err != nil {
		return OrgInvitation{}, mapPGError(err)
	}
	inv.Role = Role(roleStr)
	inv.Status = OrgInvitationStatus(statusStr)
	return inv, nil
}

func (s *PostgresStore) ListPendingOrgInvitations(ctx context.Context, tenantID, orgID string, now time.Time) ([]OrgInvitation, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT tenant_id, id, org_id, email, role, token_hash, invited_by, status, expires_at, created_at, accepted_at
		FROM auth.org_invitations
		WHERE tenant_id = $1 AND org_id = $2 AND status = 'pending' AND expires_at > $3
		ORDER BY created_at ASC`,
		tenantID, orgID, now.UTC(),
	)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	var out []OrgInvitation
	for rows.Next() {
		var inv OrgInvitation
		var roleStr, statusStr string
		if err := rows.Scan(
			&inv.TenantID, &inv.ID, &inv.OrgID, &inv.Email, &roleStr, &inv.TokenHash,
			&inv.InvitedBy, &statusStr, &inv.ExpiresAt, &inv.CreatedAt, &inv.AcceptedAt,
		); err != nil {
			return nil, err
		}
		inv.Role = Role(roleStr)
		inv.Status = OrgInvitationStatus(statusStr)
		out = append(out, inv)
	}
	return out, rows.Err()
}

func (s *PostgresStore) RevokeOrgInvitation(ctx context.Context, tenantID, orgID, inviteID string) error {
	var statusStr string
	err := s.pool.QueryRow(ctx, `
		SELECT status
		FROM auth.org_invitations
		WHERE tenant_id = $1 AND org_id = $2 AND id = $3`,
		tenantID, orgID, inviteID,
	).Scan(&statusStr)
	if err != nil {
		return mapPGError(err)
	}
	if OrgInvitationStatus(statusStr) != OrgInvitationStatusPending {
		return ErrInvitationGone
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE auth.org_invitations
		SET status = 'revoked'
		WHERE tenant_id = $1 AND org_id = $2 AND id = $3 AND status = 'pending'`,
		tenantID, orgID, inviteID,
	)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrInvitationGone
	}
	return nil
}

func (s *PostgresStore) AcceptOrgInvitationAtomic(
	ctx context.Context,
	tenantID, tokenHash, principalID, principalEmail, membershipID string,
	now time.Time,
) (OrgInvitation, OrgMembership, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return OrgInvitation{}, OrgMembership{}, mapPGError(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var inv OrgInvitation
	var roleStr, statusStr string
	err = tx.QueryRow(ctx, `
		SELECT tenant_id, id, org_id, email, role, token_hash, invited_by, status, expires_at, created_at, accepted_at
		FROM auth.org_invitations
		WHERE tenant_id = $1 AND token_hash = $2
		FOR UPDATE`,
		tenantID, tokenHash,
	).Scan(
		&inv.TenantID, &inv.ID, &inv.OrgID, &inv.Email, &roleStr, &inv.TokenHash,
		&inv.InvitedBy, &statusStr, &inv.ExpiresAt, &inv.CreatedAt, &inv.AcceptedAt,
	)
	if err != nil {
		return OrgInvitation{}, OrgMembership{}, mapPGError(err)
	}
	inv.Role = Role(roleStr)
	inv.Status = OrgInvitationStatus(statusStr)

	if inv.Status != OrgInvitationStatusPending {
		return OrgInvitation{}, OrgMembership{}, ErrInvitationGone
	}
	if !now.Before(inv.ExpiresAt) {
		_, _ = tx.Exec(ctx, `
			UPDATE auth.org_invitations SET status = 'expired'
			WHERE tenant_id = $1 AND id = $2`,
			tenantID, inv.ID,
		)
		_ = tx.Commit(ctx)
		return OrgInvitation{}, OrgMembership{}, ErrInvitationGone
	}
	if !strings.EqualFold(strings.TrimSpace(principalEmail), strings.TrimSpace(inv.Email)) {
		return OrgInvitation{}, OrgMembership{}, ErrForbidden
	}

	acceptedAt := now.UTC()
	if _, err := tx.Exec(ctx, `
		UPDATE auth.org_invitations
		SET status = 'accepted', accepted_at = $3
		WHERE tenant_id = $1 AND id = $2`,
		tenantID, inv.ID, acceptedAt,
	); err != nil {
		return OrgInvitation{}, OrgMembership{}, mapPGError(err)
	}
	inv.Status = OrgInvitationStatusAccepted
	inv.AcceptedAt = &acceptedAt

	var m OrgMembership
	var mRole, mVis string
	err = tx.QueryRow(ctx, `
		INSERT INTO auth.org_memberships (tenant_id, id, org_id, principal_id, role, visibility, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (tenant_id, org_id, principal_id) DO UPDATE SET
			role = EXCLUDED.role
		RETURNING tenant_id, id, org_id, principal_id, role, visibility, created_at`,
		tenantID, membershipID, inv.OrgID, principalID, string(inv.Role), string(MembershipVisibilityPrivate), acceptedAt,
	).Scan(&m.TenantID, &m.ID, &m.OrgID, &m.PrincipalID, &mRole, &mVis, &m.CreatedAt)
	if err != nil {
		return OrgInvitation{}, OrgMembership{}, mapPGError(err)
	}
	m.Role = Role(mRole)
	m.Visibility = MembershipVisibility(mVis)

	if err := tx.Commit(ctx); err != nil {
		return OrgInvitation{}, OrgMembership{}, mapPGError(err)
	}
	return inv, m, nil
}

func (s *PostgresStore) GetOrgMembership(ctx context.Context, tenantID, orgID, principalID string) (OrgMembership, error) {
	var m OrgMembership
	var roleStr, visStr string
	err := s.pool.QueryRow(ctx, `
		SELECT tenant_id, id, org_id, principal_id, role, visibility, created_at
		FROM auth.org_memberships
		WHERE tenant_id = $1 AND org_id = $2 AND principal_id = $3`,
		tenantID, orgID, principalID,
	).Scan(&m.TenantID, &m.ID, &m.OrgID, &m.PrincipalID, &roleStr, &visStr, &m.CreatedAt)
	if err != nil {
		return OrgMembership{}, mapPGError(err)
	}
	m.Role = Role(roleStr)
	m.Visibility = MembershipVisibility(visStr)
	return m, nil
}

func (s *PostgresStore) ListOrgMembershipsByOrg(ctx context.Context, tenantID, orgID string) ([]OrgMembership, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT tenant_id, id, org_id, principal_id, role, visibility, created_at
		FROM auth.org_memberships
		WHERE tenant_id = $1 AND org_id = $2
		ORDER BY created_at ASC`,
		tenantID, orgID,
	)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	var out []OrgMembership
	for rows.Next() {
		var m OrgMembership
		var roleStr, visStr string
		if err := rows.Scan(&m.TenantID, &m.ID, &m.OrgID, &m.PrincipalID, &roleStr, &visStr, &m.CreatedAt); err != nil {
			return nil, err
		}
		m.Role = Role(roleStr)
		m.Visibility = MembershipVisibility(visStr)
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *PostgresStore) ListOrgMembershipsByPrincipal(ctx context.Context, tenantID, principalID string) ([]OrgMembership, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT tenant_id, id, org_id, principal_id, role, visibility, created_at
		FROM auth.org_memberships
		WHERE tenant_id = $1 AND principal_id = $2
		ORDER BY created_at ASC`,
		tenantID, principalID,
	)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	var out []OrgMembership
	for rows.Next() {
		var m OrgMembership
		var roleStr, visStr string
		if err := rows.Scan(&m.TenantID, &m.ID, &m.OrgID, &m.PrincipalID, &roleStr, &visStr, &m.CreatedAt); err != nil {
			return nil, err
		}
		m.Role = Role(roleStr)
		m.Visibility = MembershipVisibility(visStr)
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *PostgresStore) CreateOrgTeam(ctx context.Context, team OrgTeam) error {
	settingsRaw, err := marshalSettingsJSON(team.Settings)
	if err != nil {
		return fmt.Errorf("marshal team settings_json: %w", err)
	}
	_, err = s.pool.Exec(ctx, `
		INSERT INTO auth.org_teams (tenant_id, id, org_id, slug, name, description, settings_json, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb, $8)`,
		team.TenantID, team.ID, team.OrgID, team.Slug, team.Name, team.Description, settingsRaw, team.CreatedAt,
	)
	return mapPGError(err)
}

func (s *PostgresStore) UpdateOrgTeam(ctx context.Context, team OrgTeam) error {
	settingsRaw, err := marshalSettingsJSON(team.Settings)
	if err != nil {
		return fmt.Errorf("marshal team settings_json: %w", err)
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE auth.org_teams
		SET name = $3, description = $4, settings_json = $5::jsonb
		WHERE tenant_id = $1 AND id = $2`,
		team.TenantID, team.ID, team.Name, team.Description, settingsRaw,
	)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) DeleteOrgTeam(ctx context.Context, tenantID, orgID, teamID string) error {
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM auth.org_teams
		WHERE tenant_id = $1 AND org_id = $2 AND id = $3`,
		tenantID, orgID, teamID,
	)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) GetOrgTeamByID(ctx context.Context, tenantID, teamID string) (OrgTeam, error) {
	var team OrgTeam
	var settingsRaw []byte
	err := s.pool.QueryRow(ctx, `
		SELECT tenant_id, id, org_id, slug, name, description, COALESCE(settings_json, '{}'::jsonb), created_at
		FROM auth.org_teams
		WHERE tenant_id = $1 AND id = $2`,
		tenantID, teamID,
	).Scan(&team.TenantID, &team.ID, &team.OrgID, &team.Slug, &team.Name, &team.Description, &settingsRaw, &team.CreatedAt)
	if err != nil {
		return OrgTeam{}, mapPGError(err)
	}
	team.Settings = unmarshalSettingsJSON(settingsRaw)
	return team, nil
}

func (s *PostgresStore) GetOrgTeamBySlug(ctx context.Context, tenantID, orgID, slug string) (OrgTeam, error) {
	var team OrgTeam
	var settingsRaw []byte
	err := s.pool.QueryRow(ctx, `
		SELECT tenant_id, id, org_id, slug, name, description, COALESCE(settings_json, '{}'::jsonb), created_at
		FROM auth.org_teams
		WHERE tenant_id = $1 AND org_id = $2 AND slug = $3`,
		tenantID, orgID, slug,
	).Scan(&team.TenantID, &team.ID, &team.OrgID, &team.Slug, &team.Name, &team.Description, &settingsRaw, &team.CreatedAt)
	if err != nil {
		return OrgTeam{}, mapPGError(err)
	}
	team.Settings = unmarshalSettingsJSON(settingsRaw)
	return team, nil
}

func (s *PostgresStore) ListOrgTeams(ctx context.Context, tenantID, orgID string) ([]OrgTeam, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT tenant_id, id, org_id, slug, name, description, COALESCE(settings_json, '{}'::jsonb), created_at
		FROM auth.org_teams
		WHERE tenant_id = $1 AND org_id = $2
		ORDER BY created_at ASC`,
		tenantID, orgID,
	)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	var out []OrgTeam
	for rows.Next() {
		var team OrgTeam
		var settingsRaw []byte
		if err := rows.Scan(&team.TenantID, &team.ID, &team.OrgID, &team.Slug, &team.Name, &team.Description, &settingsRaw, &team.CreatedAt); err != nil {
			return nil, err
		}
		team.Settings = unmarshalSettingsJSON(settingsRaw)
		out = append(out, team)
	}
	return out, rows.Err()
}

func (s *PostgresStore) AddOrgTeamMember(ctx context.Context, tm OrgTeamMember) error {
	role := strings.TrimSpace(tm.Role)
	if role == "" {
		role = "member"
	}
	_, err := s.pool.Exec(ctx, `
		INSERT INTO auth.org_team_members (tenant_id, id, team_id, principal_id, role, created_at)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (tenant_id, team_id, principal_id) DO UPDATE SET role = EXCLUDED.role`,
		tm.TenantID, tm.ID, tm.TeamID, tm.PrincipalID, role, tm.CreatedAt,
	)
	return mapPGError(err)
}

func (s *PostgresStore) RemoveOrgTeamMember(ctx context.Context, tenantID, teamID, principalID string) error {
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM auth.org_team_members
		WHERE tenant_id = $1 AND team_id = $2 AND principal_id = $3`,
		tenantID, teamID, principalID,
	)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) UpsertTeamRoleBinding(ctx context.Context, b TeamRoleBinding) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO auth.team_role_bindings (tenant_id, id, team_id, target_type, target_id, role, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (tenant_id, team_id, target_type, target_id)
		DO UPDATE SET role = EXCLUDED.role`,
		b.TenantID, b.ID, b.TeamID, string(b.TargetType), b.TargetID, string(b.Role), b.CreatedAt,
	)
	return mapPGError(err)
}

func (s *PostgresStore) ListTeamRoleBindings(ctx context.Context, tenantID, teamID string) ([]TeamRoleBinding, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT tenant_id, id, team_id, target_type, target_id, role, created_at
		FROM auth.team_role_bindings
		WHERE tenant_id = $1 AND team_id = $2
		ORDER BY created_at ASC`,
		tenantID, teamID,
	)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	var out []TeamRoleBinding
	for rows.Next() {
		var b TeamRoleBinding
		var targetType, roleStr string
		if err := rows.Scan(&b.TenantID, &b.ID, &b.TeamID, &targetType, &b.TargetID, &roleStr, &b.CreatedAt); err != nil {
			return nil, err
		}
		b.TargetType = TeamTargetType(targetType)
		b.Role = Role(roleStr)
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *PostgresStore) ListTeamRoleBindingsByRepo(ctx context.Context, tenantID, repoID string) ([]TeamRoleBinding, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT tenant_id, id, team_id, target_type, target_id, role, created_at
		FROM auth.team_role_bindings
		WHERE tenant_id = $1 AND target_type = 'repo' AND LOWER(target_id) = LOWER($2)
		ORDER BY created_at ASC`,
		tenantID, repoID,
	)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	out := make([]TeamRoleBinding, 0)
	for rows.Next() {
		var b TeamRoleBinding
		var targetType, roleStr string
		if err := rows.Scan(&b.TenantID, &b.ID, &b.TeamID, &targetType, &b.TargetID, &roleStr, &b.CreatedAt); err != nil {
			return nil, err
		}
		b.TargetType = TeamTargetType(targetType)
		b.Role = Role(roleStr)
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *PostgresStore) DeleteTeamRoleBinding(ctx context.Context, tenantID, teamID, bindingID string) error {
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM auth.team_role_bindings
		WHERE tenant_id = $1 AND team_id = $2 AND id = $3`,
		tenantID, teamID, bindingID,
	)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) ListOrgTeamMembers(ctx context.Context, tenantID, teamID string) ([]OrgTeamMember, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT tenant_id, id, team_id, principal_id, COALESCE(NULLIF(role, ''), 'member'), created_at
		FROM auth.org_team_members
		WHERE tenant_id = $1 AND team_id = $2
		ORDER BY created_at ASC`,
		tenantID, teamID,
	)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	var out []OrgTeamMember
	for rows.Next() {
		var tm OrgTeamMember
		if err := rows.Scan(&tm.TenantID, &tm.ID, &tm.TeamID, &tm.PrincipalID, &tm.Role, &tm.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, tm)
	}
	return out, rows.Err()
}

// --- Daily Contributions ---

func (s *PostgresStore) UpsertContributionDaily(ctx context.Context, c ContributionDaily) error {
	dayUTC := time.Date(c.Day.Year(), c.Day.Month(), c.Day.Day(), 0, 0, 0, 0, time.UTC)
	_, err := s.pool.Exec(ctx, `
		INSERT INTO auth.contribution_daily
			(tenant_id, id, principal_id, day, repo_id, visibility, commit_count, pr_count, review_count, merge_count)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
		ON CONFLICT (tenant_id, principal_id, day, repo_id) DO UPDATE SET
			visibility = EXCLUDED.visibility,
			commit_count = auth.contribution_daily.commit_count + EXCLUDED.commit_count,
			pr_count = auth.contribution_daily.pr_count + EXCLUDED.pr_count,
			review_count = auth.contribution_daily.review_count + EXCLUDED.review_count,
			merge_count = auth.contribution_daily.merge_count + EXCLUDED.merge_count`,
		c.TenantID, c.ID, c.PrincipalID, dayUTC, c.RepoID, string(c.Visibility),
		c.CommitCount, c.PRCount, c.ReviewCount, c.MergeCount,
	)
	return mapPGError(err)
}

func (s *PostgresStore) ListContributionsDaily(ctx context.Context, tenantID, principalID string, since, until time.Time) ([]ContributionDaily, error) {
	sinceDay := time.Date(since.Year(), since.Month(), since.Day(), 0, 0, 0, 0, time.UTC)
	untilDay := time.Date(until.Year(), until.Month(), until.Day(), 0, 0, 0, 0, time.UTC)
	rows, err := s.pool.Query(ctx, `
		SELECT tenant_id, id, principal_id, day, repo_id, visibility, commit_count, pr_count, review_count, merge_count
		FROM auth.contribution_daily
		WHERE tenant_id = $1 AND principal_id = $2 AND day >= $3 AND day <= $4
		ORDER BY day ASC`,
		tenantID, principalID, sinceDay, untilDay,
	)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	var out []ContributionDaily
	for rows.Next() {
		var c ContributionDaily
		var visStr string
		if err := rows.Scan(&c.TenantID, &c.ID, &c.PrincipalID, &c.Day, &c.RepoID, &visStr, &c.CommitCount, &c.PRCount, &c.ReviewCount, &c.MergeCount); err != nil {
			return nil, err
		}
		c.Visibility = ContributionVisibility(visStr)
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *PostgresStore) resolveOrgByIDOrFullPathPG(ctx context.Context, tenantID, ref string) (Organization, bool, error) {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" || trimmed == OrgWildcardRepo {
		return Organization{}, false, nil
	}
	org, err := scanOrganization(s.pool.QueryRow(ctx, `
		SELECT `+orgSelectColumns+`
		FROM auth.organizations
		WHERE tenant_id = $1 AND (id = $2 OR LOWER(full_path) = LOWER($2))
		LIMIT 1`,
		tenantID, trimmed,
	))
	if errors.Is(err, ErrNotFound) {
		return Organization{}, false, nil
	}
	if err != nil {
		return Organization{}, false, err
	}
	return org, true, nil
}

// ResolvePrincipalsForRepo computes per-scope effective_org_role (for each ancestor org only),
// repo_role, bounded ancestor-owned team_ids (capped at MaxClaimTeamIDs), actor_kind, and
// audit_view_scopes per ADR-0007 / platform-auth.md §4.10.
func (s *PostgresStore) ResolvePrincipalsForRepo(ctx context.Context, tenantID, repoID string, principalIDs []string) ([]string, []ResolvedPrincipalForRepo, error) {
	trimmedRepo := strings.TrimSpace(repoID)
	orgAncestorIDs := []string{}
	if orgPrefix, ok := extractRepoOrgPath(trimmedRepo); ok {
		directOrg, found, err := s.resolveOrgByIDOrFullPathPG(ctx, tenantID, orgPrefix)
		if err != nil {
			return nil, nil, err
		}
		if found {
			orgAncestorIDs = make([]string, 0, len(directOrg.AncestorIDs)+1)
			orgAncestorIDs = append(orgAncestorIDs, directOrg.AncestorIDs...)
			orgAncestorIDs = append(orgAncestorIDs, directOrg.ID)
		}
	}
	return s.resolvePrincipalsForScopePG(ctx, tenantID, trimmedRepo, orgAncestorIDs, principalIDs)
}

// ResolvePrincipalsForOrg resolves per-scope effective_org_role, ancestor-owned team_ids,
// actor_kind, and audit_view_scopes directly for an organization (by ID, slug, or full_path)
// without requiring a repository under that organization.
func (s *PostgresStore) ResolvePrincipalsForOrg(ctx context.Context, tenantID, orgID string, principalIDs []string) ([]string, []ResolvedPrincipalForRepo, error) {
	orgAncestorIDs := []string{}
	directOrg, found, err := s.resolveOrgByIDOrFullPathPG(ctx, tenantID, orgID)
	if err != nil {
		return nil, nil, err
	}
	if found {
		orgAncestorIDs = make([]string, 0, len(directOrg.AncestorIDs)+1)
		orgAncestorIDs = append(orgAncestorIDs, directOrg.AncestorIDs...)
		orgAncestorIDs = append(orgAncestorIDs, directOrg.ID)
	}
	return s.resolvePrincipalsForScopePG(ctx, tenantID, "", orgAncestorIDs, principalIDs)
}

func (s *PostgresStore) resolvePrincipalsForScopePG(ctx context.Context, tenantID, trimmedRepo string, orgAncestorIDs []string, principalIDs []string) ([]string, []ResolvedPrincipalForRepo, error) {
	ancestorSet := make(map[string]struct{}, len(orgAncestorIDs))
	for _, id := range orgAncestorIDs {
		ancestorSet[id] = struct{}{}
	}

	if len(principalIDs) == 0 {
		return orgAncestorIDs, []ResolvedPrincipalForRepo{}, nil
	}

	trimmedPIDs := make([]string, 0, len(principalIDs))
	uniquePIDs := make([]string, 0, len(principalIDs))
	seenPID := make(map[string]struct{}, len(principalIDs))
	for _, rawPID := range principalIDs {
		pid := strings.TrimSpace(rawPID)
		trimmedPIDs = append(trimmedPIDs, pid)
		if pid != "" {
			if _, ok := seenPID[pid]; !ok {
				seenPID[pid] = struct{}{}
				uniquePIDs = append(uniquePIDs, pid)
			}
		}
	}

	principalsByID, err := s.getPrincipalsByIDsPG(ctx, tenantID, uniquePIDs)
	if err != nil {
		return nil, nil, err
	}

	activePIDs := make([]string, 0, len(uniquePIDs))
	for _, pid := range uniquePIDs {
		if p, ok := principalsByID[pid]; ok && p.Active {
			activePIDs = append(activePIDs, p.ID)
		}
	}

	repoRoles := make(map[string]Role, len(activePIDs))
	orgRolesByPrincipal := make(map[string][]OrgScopeRole, len(activePIDs))
	teamIDsByPrincipal := make(map[string][]string, len(activePIDs))
	truncatedByPrincipal := make(map[string]bool, len(activePIDs))
	memberTeamsByPrincipal := make(map[string]map[string]OrgTeam, len(activePIDs))

	if len(activePIDs) > 0 {
		if trimmedRepo != "" {
			repoRoles, err = s.GetEffectiveRolesBatch(ctx, tenantID, activePIDs, trimmedRepo)
			if err != nil {
				return nil, nil, err
			}
		}
		if len(orgAncestorIDs) > 0 {
			orgRolesByPrincipal, err = s.resolveOrgScopeRolesBatchPG(ctx, tenantID, activePIDs, orgAncestorIDs)
			if err != nil {
				return nil, nil, err
			}
			teamIDsByPrincipal, truncatedByPrincipal, memberTeamsByPrincipal, err = s.resolveAncestorTeamsBatchPG(ctx, tenantID, activePIDs, orgAncestorIDs)
			if err != nil {
				return nil, nil, err
			}
		}
	}

	out := make([]ResolvedPrincipalForRepo, 0, len(trimmedPIDs))
	for _, pid := range trimmedPIDs {
		p, exists := principalsByID[pid]
		if !exists {
			out = append(out, ResolvedPrincipalForRepo{
				PrincipalID:     pid,
				ActorKind:       inferActorKind(pid, ""),
				RepoRole:        RoleNone,
				OrgRoles:        []OrgScopeRole{},
				TeamIDs:         []string{},
				AuditViewScopes: []string{},
			})
			continue
		}
		if !p.Active {
			out = append(out, ResolvedPrincipalForRepo{
				PrincipalID:     p.ID,
				ActorKind:       inferActorKind(p.ID, p.ActorKind),
				RepoRole:        RoleNone,
				OrgRoles:        []OrgScopeRole{},
				TeamIDs:         []string{},
				AuditViewScopes: []string{},
			})
			continue
		}

		orgRoles := orgRolesByPrincipal[p.ID]
		if orgRoles == nil {
			orgRoles = []OrgScopeRole{}
		}
		teamIDs := teamIDsByPrincipal[p.ID]
		if teamIDs == nil {
			teamIDs = []string{}
		}
		memberTeams := memberTeamsByPrincipal[p.ID]
		repoRole := repoRoles[p.ID]
		auditScopes := computeAuditViewScopes(orgRoles, repoRole, trimmedRepo, memberTeams, ancestorSet)

		out = append(out, ResolvedPrincipalForRepo{
			PrincipalID:      p.ID,
			ActorKind:        inferActorKind(p.ID, p.ActorKind),
			RepoRole:         repoRole,
			OrgRoles:         orgRoles,
			TeamIDs:          teamIDs,
			TeamIDsTruncated: truncatedByPrincipal[p.ID],
			AuditViewScopes:  auditScopes,
		})
	}
	return orgAncestorIDs, out, nil
}

func (s *PostgresStore) getPrincipalsByIDsPG(ctx context.Context, tenantID string, principalIDs []string) (map[string]Principal, error) {
	out := make(map[string]Principal, len(principalIDs))
	if len(principalIDs) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id, actor_kind, active
		FROM auth.principals
		WHERE tenant_id = $1 AND id = ANY($2)`,
		tenantID, nonNilStringSlice(principalIDs),
	)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	for rows.Next() {
		var p Principal
		var actorKind string
		if err := rows.Scan(&p.ID, &actorKind, &p.Active); err != nil {
			return nil, err
		}
		p.TenantID = tenantID
		p.ActorKind = inferActorKind(p.ID, ActorKind(actorKind))
		out[p.ID] = p
	}
	return out, rows.Err()
}

func (s *PostgresStore) resolveOrgScopeRolesBatchPG(ctx context.Context, tenantID string, principalIDs []string, orgAncestorIDs []string) (map[string][]OrgScopeRole, error) {
	out := make(map[string][]OrgScopeRole, len(principalIDs))
	if len(principalIDs) == 0 || len(orgAncestorIDs) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `
		WITH ancestors AS (
			SELECT org_id, ord
			FROM UNNEST($3::text[]) WITH ORDINALITY AS a(org_id, ord)
		),
		grants AS (
			SELECT m.principal_id, a.ord AS grant_ord, m.role
			FROM auth.org_memberships m
			INNER JOIN ancestors a ON a.org_id = m.org_id
			WHERE m.tenant_id = $1 AND m.principal_id = ANY($2)
			UNION ALL
			SELECT tm.principal_id, GREATEST(ta.ord, ba.ord) AS grant_ord, b.role
			FROM auth.team_role_bindings b
			INNER JOIN auth.org_team_members tm
				ON tm.tenant_id = b.tenant_id AND tm.team_id = b.team_id
			INNER JOIN auth.org_teams t
				ON t.tenant_id = b.tenant_id AND t.id = b.team_id
			INNER JOIN ancestors ta ON ta.org_id = t.org_id
			INNER JOIN auth.organizations bound_org
				ON bound_org.tenant_id = b.tenant_id
			   AND (b.target_id = bound_org.id OR LOWER(b.target_id) = LOWER(bound_org.full_path))
			   AND (bound_org.id = t.org_id OR t.org_id = ANY(bound_org.ancestor_ids))
			INNER JOIN ancestors ba ON ba.org_id = bound_org.id
			WHERE b.tenant_id = $1 AND tm.principal_id = ANY($2)
			  AND b.target_type = 'org' AND b.target_id <> $4
		)
		SELECT g.principal_id, scope.org_id, scope.ord,
		       MAX(
		           CASE LOWER(g.role)
		               WHEN 'owner' THEN 5
		               WHEN 'admin' THEN 4
		               WHEN 'maintainer' THEN 3
		               WHEN 'write' THEN 2
		               WHEN 'read' THEN 1
		               ELSE 0
		           END
		       ) AS max_rank
		FROM ancestors scope
		INNER JOIN grants g ON g.grant_ord <= scope.ord
		GROUP BY g.principal_id, scope.org_id, scope.ord
		ORDER BY g.principal_id ASC, scope.ord ASC`,
		tenantID, nonNilStringSlice(principalIDs), nonNilStringSlice(orgAncestorIDs), OrgWildcardRepo,
	)
	if err != nil {
		return nil, fmt.Errorf("resolve org scope roles batch: %w", mapPGError(err))
	}
	defer rows.Close()

	for rows.Next() {
		var pid, scopeOrgID string
		var ord int64
		var maxRank int
		if err := rows.Scan(&pid, &scopeOrgID, &ord, &maxRank); err != nil {
			return nil, err
		}
		if r := roleFromRank(maxRank); r != RoleNone {
			out[pid] = append(out[pid], OrgScopeRole{OrgID: scopeOrgID, Role: r})
		}
	}
	return out, rows.Err()
}

func (s *PostgresStore) resolveAncestorTeamsBatchPG(
	ctx context.Context,
	tenantID string,
	principalIDs []string,
	orgAncestorIDs []string,
) (map[string][]string, map[string]bool, map[string]map[string]OrgTeam, error) {
	teamIDsByPrincipal := make(map[string][]string, len(principalIDs))
	truncatedByPrincipal := make(map[string]bool, len(principalIDs))
	memberTeamsByPrincipal := make(map[string]map[string]OrgTeam, len(principalIDs))
	if len(principalIDs) == 0 || len(orgAncestorIDs) == 0 {
		return teamIDsByPrincipal, truncatedByPrincipal, memberTeamsByPrincipal, nil
	}

	rows, err := s.pool.Query(ctx, `
		SELECT tm.principal_id, t.id, t.org_id, t.slug, t.name, t.settings_json
		FROM auth.org_team_members tm
		INNER JOIN auth.org_teams t
			ON t.tenant_id = tm.tenant_id AND t.id = tm.team_id
		WHERE tm.tenant_id = $1 AND tm.principal_id = ANY($2)
		  AND t.org_id = ANY($3)
		ORDER BY tm.principal_id ASC, t.id ASC`,
		tenantID, nonNilStringSlice(principalIDs), nonNilStringSlice(orgAncestorIDs),
	)
	if err != nil {
		return nil, nil, nil, mapPGError(err)
	}
	defer rows.Close()

	for rows.Next() {
		var pid string
		var t OrgTeam
		var settingsRaw []byte
		if err := rows.Scan(&pid, &t.ID, &t.OrgID, &t.Slug, &t.Name, &settingsRaw); err != nil {
			return nil, nil, nil, err
		}
		t.TenantID = tenantID
		t.Settings = unmarshalSettingsJSON(settingsRaw)
		if memberTeamsByPrincipal[pid] == nil {
			memberTeamsByPrincipal[pid] = make(map[string]OrgTeam)
		}
		memberTeamsByPrincipal[pid][t.ID] = t
		teamIDsByPrincipal[pid] = append(teamIDsByPrincipal[pid], t.ID)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, nil, err
	}
	for pid, ids := range teamIDsByPrincipal {
		if len(ids) > MaxClaimTeamIDs {
			teamIDsByPrincipal[pid] = ids[:MaxClaimTeamIDs]
			truncatedByPrincipal[pid] = true
		}
	}
	return teamIDsByPrincipal, truncatedByPrincipal, memberTeamsByPrincipal, nil
}

// ExpandTeamMembers resolves each team reference (team ID or "@org/team-slug") and returns
// its current active members with actor_kind for CODEOWNERS and allowed_team_ids evaluation.
func (s *PostgresStore) ExpandTeamMembers(ctx context.Context, tenantID string, teamIDs []string) ([]ExpandedTeam, error) {
	orderedTeams, err := s.resolveTeamRefsBatchPG(ctx, tenantID, teamIDs)
	if err != nil {
		return nil, err
	}
	if len(orderedTeams) == 0 {
		return []ExpandedTeam{}, nil
	}

	resolvedIDs := make([]string, len(orderedTeams))
	for i, team := range orderedTeams {
		resolvedIDs[i] = team.ID
	}

	membersByTeam, err := s.listActiveTeamMembersBatchPG(ctx, tenantID, resolvedIDs)
	if err != nil {
		return nil, err
	}

	out := make([]ExpandedTeam, 0, len(orderedTeams))
	for _, team := range orderedTeams {
		members := membersByTeam[team.ID]
		if members == nil {
			members = []ExpandedTeamMember{}
		}
		out = append(out, ExpandedTeam{
			TeamID:  team.ID,
			OrgID:   team.OrgID,
			Slug:    team.Slug,
			Members: members,
		})
	}
	return out, nil
}

func parseTeamSlugRef(ref string) (orgPath, teamSlug string, ok bool) {
	clean := strings.TrimPrefix(ref, "@")
	idx := strings.LastIndex(clean, "/")
	if idx <= 0 || idx >= len(clean)-1 {
		return "", "", false
	}
	orgPath = strings.ToLower(strings.TrimSpace(clean[:idx]))
	teamSlug = strings.ToLower(strings.TrimSpace(clean[idx+1:]))
	if orgPath == "" || teamSlug == "" {
		return "", "", false
	}
	return orgPath, teamSlug, true
}

func (s *PostgresStore) resolveTeamRefsBatchPG(ctx context.Context, tenantID string, teamRefs []string) ([]OrgTeam, error) {
	trimmedRefs := make([]string, 0, len(teamRefs))
	idCandidates := make([]string, 0, len(teamRefs))
	orgPaths := make([]string, 0, len(teamRefs))
	teamSlugs := make([]string, 0, len(teamRefs))

	for _, rawRef := range teamRefs {
		ref := strings.TrimSpace(rawRef)
		if ref == "" {
			continue
		}
		trimmedRefs = append(trimmedRefs, ref)
		idCandidates = append(idCandidates, ref)
		if orgPath, slug, ok := parseTeamSlugRef(ref); ok {
			orgPaths = append(orgPaths, orgPath)
			teamSlugs = append(teamSlugs, slug)
		}
	}
	if len(trimmedRefs) == 0 {
		return []OrgTeam{}, nil
	}

	rows, err := s.pool.Query(ctx, `
		SELECT t.id, t.org_id, t.slug, t.name, LOWER(o.full_path)
		FROM auth.org_teams t
		INNER JOIN auth.organizations o
			ON o.tenant_id = t.tenant_id AND o.id = t.org_id
		WHERE t.tenant_id = $1
		  AND (
		      t.id = ANY($2)
		      OR EXISTS (
		          SELECT 1
		          FROM UNNEST($3::text[], $4::text[]) AS r(org_path, team_slug)
		          WHERE LOWER(o.full_path) = r.org_path AND LOWER(t.slug) = r.team_slug
		      )
		  )`,
		tenantID, nonNilStringSlice(idCandidates), nonNilStringSlice(orgPaths), nonNilStringSlice(teamSlugs),
	)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	byID := make(map[string]OrgTeam)
	byPathSlug := make(map[string]OrgTeam)
	for rows.Next() {
		var t OrgTeam
		var orgFullPathLower string
		if err := rows.Scan(&t.ID, &t.OrgID, &t.Slug, &t.Name, &orgFullPathLower); err != nil {
			return nil, err
		}
		t.TenantID = tenantID
		byID[t.ID] = t
		byPathSlug[orgFullPathLower+"\x00"+strings.ToLower(t.Slug)] = t
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	ordered := make([]OrgTeam, 0, len(trimmedRefs))
	seen := make(map[string]struct{}, len(trimmedRefs))
	for _, ref := range trimmedRefs {
		team, found := byID[ref]
		if !found {
			if orgPath, slug, ok := parseTeamSlugRef(ref); ok {
				team, found = byPathSlug[orgPath+"\x00"+slug]
			}
		}
		if !found {
			continue
		}
		if _, dup := seen[team.ID]; dup {
			continue
		}
		seen[team.ID] = struct{}{}
		ordered = append(ordered, team)
	}
	return ordered, nil
}

func (s *PostgresStore) listActiveTeamMembersBatchPG(ctx context.Context, tenantID string, teamIDs []string) (map[string][]ExpandedTeamMember, error) {
	out := make(map[string][]ExpandedTeamMember, len(teamIDs))
	if len(teamIDs) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `
		SELECT tm.team_id, p.id, p.username, p.email, p.actor_kind, tm.role
		FROM auth.org_team_members tm
		INNER JOIN auth.principals p
			ON p.tenant_id = tm.tenant_id AND p.id = tm.principal_id AND p.active = TRUE
		WHERE tm.tenant_id = $1 AND tm.team_id = ANY($2)
		ORDER BY tm.team_id ASC, p.id ASC`,
		tenantID, nonNilStringSlice(teamIDs),
	)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	for rows.Next() {
		var teamID, actorKind string
		var m ExpandedTeamMember
		if err := rows.Scan(&teamID, &m.PrincipalID, &m.Username, &m.Email, &actorKind, &m.TeamRole); err != nil {
			return nil, err
		}
		m.ActorKind = inferActorKind(m.PrincipalID, ActorKind(actorKind))
		if m.TeamRole == "" {
			m.TeamRole = "member"
		}
		out[teamID] = append(out[teamID], m)
	}
	return out, rows.Err()
}

// ResolveSigningKeys finds active principals' GPG keys and signing-enabled SSH keys
// matching fingerprint, email, and/or principal_id.
func (s *PostgresStore) ResolveSigningKeys(ctx context.Context, tenantID string, req ResolveSigningKeysRequest) ([]ResolvedSigningKey, error) {
	fp := strings.TrimSpace(req.Fingerprint)
	fpUpper := strings.ToUpper(fp)
	email := strings.ToLower(strings.TrimSpace(req.Email))
	pid := strings.TrimSpace(req.PrincipalID)

	keys := make([]ResolvedSigningKey, 0)

	gpgRows, err := s.pool.Query(ctx, `
		SELECT k.id, k.principal_id, p.actor_kind, k.fingerprint, k.key_id, k.algorithm, k.emails, k.armored_key, p.rev_epoch, k.created_at
		FROM auth.gpg_keys k
		INNER JOIN auth.principals p
			ON p.tenant_id = k.tenant_id AND p.id = k.principal_id AND p.active = TRUE
		WHERE k.tenant_id = $1
		  AND ($2 = '' OR k.principal_id = $2)
		  AND ($3 = '' OR k.fingerprint = $3 OR k.key_id = $3)
		  AND ($4 = '' OR LOWER(p.email) = $4 OR $4 = ANY(k.emails))
		ORDER BY k.id ASC`,
		tenantID, pid, fpUpper, email,
	)
	if err != nil {
		return nil, mapPGError(err)
	}
	for gpgRows.Next() {
		var k ResolvedSigningKey
		var actorKind string
		if err := gpgRows.Scan(&k.ID, &k.PrincipalID, &actorKind, &k.Fingerprint, &k.GPGKeyID, &k.Algorithm, &k.Emails, &k.PublicKeyMaterial, &k.KeyRevEpoch, &k.CreatedAt); err != nil {
			gpgRows.Close()
			return nil, err
		}
		k.Kind = "gpg"
		k.ActorKind = inferActorKind(k.PrincipalID, ActorKind(actorKind))
		keys = append(keys, k)
	}
	if err := gpgRows.Err(); err != nil {
		gpgRows.Close()
		return nil, err
	}
	gpgRows.Close()

	sshRows, err := s.pool.Query(ctx, `
		SELECT k.id, k.principal_id, p.actor_kind, k.fingerprint, k.algorithm, p.email, k.public_key_material, p.rev_epoch, k.created_at
		FROM auth.public_keys k
		INNER JOIN auth.principals p
			ON p.tenant_id = k.tenant_id AND p.id = k.principal_id AND p.active = TRUE
		WHERE k.tenant_id = $1
		  AND k.signing_enabled = TRUE
		  AND ($2 = '' OR k.principal_id = $2)
		  AND ($3 = '' OR k.fingerprint = $3)
		  AND ($4 = '' OR LOWER(p.email) = $4)
		ORDER BY k.id ASC`,
		tenantID, pid, fp, email,
	)
	if err != nil {
		return nil, mapPGError(err)
	}
	for sshRows.Next() {
		var k ResolvedSigningKey
		var actorKind, pEmail string
		if err := sshRows.Scan(&k.ID, &k.PrincipalID, &actorKind, &k.Fingerprint, &k.Algorithm, &pEmail, &k.PublicKeyMaterial, &k.KeyRevEpoch, &k.CreatedAt); err != nil {
			sshRows.Close()
			return nil, err
		}
		k.Kind = "ssh"
		k.ActorKind = inferActorKind(k.PrincipalID, ActorKind(actorKind))
		if pEmail != "" {
			k.Emails = []string{pEmail}
		}
		keys = append(keys, k)
	}
	if err := sshRows.Err(); err != nil {
		sshRows.Close()
		return nil, err
	}
	sshRows.Close()

	return keys, nil
}
