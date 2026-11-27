package auth

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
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
	_, err := s.pool.Exec(ctx, `
		INSERT INTO auth.principals
			(tenant_id, id, username, email, email_verified, password_hash, active, rev_epoch, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		p.TenantID, p.ID, p.Username, p.Email, p.EmailVerified, p.PasswordHash, p.Active, p.RevEpoch, p.CreatedAt, p.UpdatedAt,
	)
	return mapPGError(err)
}

func (s *PostgresStore) GetPrincipalByID(ctx context.Context, tenantID, principalID string) (Principal, error) {
	var p Principal
	var pwHash *string
	err := s.pool.QueryRow(ctx, `
		SELECT tenant_id, id, username, email, email_verified, password_hash, active, rev_epoch, created_at, updated_at
		FROM auth.principals
		WHERE tenant_id = $1 AND id = $2`,
		tenantID, principalID,
	).Scan(&p.TenantID, &p.ID, &p.Username, &p.Email, &p.EmailVerified, &pwHash, &p.Active, &p.RevEpoch, &p.CreatedAt, &p.UpdatedAt)
	if err != nil {
		return Principal{}, mapPGError(err)
	}
	if pwHash != nil {
		p.PasswordHash = *pwHash
	}
	return p, nil
}

func (s *PostgresStore) GetPrincipalByUsername(ctx context.Context, tenantID, username string) (Principal, error) {
	var p Principal
	var pwHash *string
	err := s.pool.QueryRow(ctx, `
		SELECT tenant_id, id, username, email, email_verified, password_hash, active, rev_epoch, created_at, updated_at
		FROM auth.principals
		WHERE tenant_id = $1 AND username = $2`,
		tenantID, username,
	).Scan(&p.TenantID, &p.ID, &p.Username, &p.Email, &p.EmailVerified, &pwHash, &p.Active, &p.RevEpoch, &p.CreatedAt, &p.UpdatedAt)
	if err != nil {
		return Principal{}, mapPGError(err)
	}
	if pwHash != nil {
		p.PasswordHash = *pwHash
	}
	return p, nil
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

func (s *PostgresStore) CreateGPGKey(ctx context.Context, k GPGPublicKey) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO auth.gpg_keys
			(tenant_id, id, principal_id, key_id, fingerprint, algorithm, emails, armored_key, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		k.TenantID, k.ID, k.PrincipalID, k.KeyID, k.Fingerprint, k.Algorithm, k.Emails, k.ArmoredKey, k.CreatedAt,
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
		t.TenantID, t.ID, t.PrincipalID, t.Name, t.TokenPrefix, t.TokenHash, t.Scopes, t.ExpiresAt, t.RevokedAt, t.CreatedAt,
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

func (s *PostgresStore) GetEffectiveRole(ctx context.Context, tenantID, principalID, repoID string) (Role, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT role
		FROM auth.role_bindings
		WHERE tenant_id = $1 AND principal_id = $2 AND (repo_id = $3 OR repo_id = $4)`,
		tenantID, principalID, repoID, OrgWildcardRepo,
	)
	if err != nil {
		return RoleNone, fmt.Errorf("query effective role: %w", mapPGError(err))
	}
	defer rows.Close()

	var effective Role
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return RoleNone, err
		}
		if r, err := ParseRole(raw); err == nil {
			effective = HigherRole(effective, r)
		}
	}
	return effective, rows.Err()
}
