package auth

import (
	"context"
	"strings"
	"sync"
	"time"
)

type tenantKey struct {
	tenantID string
	key      string
}

// MemoryStore is a concurrency-safe in-memory Store implementation for fast unit tests
// and standalone dev runs without Postgres.
type MemoryStore struct {
	mu                 sync.RWMutex
	principals         map[tenantKey]Principal
	sessions           map[tenantKey]Session
	challenges         map[tenantKey]PasskeyChallenge
	passkeys           map[tenantKey]PasskeyCredential
	sshKeys            map[tenantKey]SSHPublicKey
	gpgKeys            map[tenantKey]GPGPublicKey
	pats               map[tenantKey]PersonalAccessToken
	roleBindings       map[tenantKey]RoleBinding // key = principalID + ":" + repoID
	ssoProviders       map[tenantKey]SSOProvider
	ssoStates          map[tenantKey]SSOAuthState // key = state
	externalIdentities map[tenantKey]ExternalIdentity
	scimTokens         map[tenantKey]SCIMToken
	directoryGroups    map[tenantKey]DirectoryGroup
	userProfiles       map[tenantKey]UserProfile       // key = principalID
	userFollows        map[tenantKey]UserFollow        // key = followerID + ":" + followingID
	organizations      map[tenantKey]Organization      // key = orgID
	orgMemberships     map[tenantKey]OrgMembership     // key = orgID + ":" + principalID
	orgTeams           map[tenantKey]OrgTeam           // key = teamID
	orgTeamMembers     map[tenantKey]OrgTeamMember     // key = teamID + ":" + principalID
	contributions      map[tenantKey]ContributionDaily // key = principalID + ":" + YYYY-MM-DD + ":" + repoID
}

var _ Store = (*MemoryStore)(nil)

// NewMemoryStore constructs an empty MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		principals:         make(map[tenantKey]Principal),
		sessions:           make(map[tenantKey]Session),
		challenges:         make(map[tenantKey]PasskeyChallenge),
		passkeys:           make(map[tenantKey]PasskeyCredential),
		sshKeys:            make(map[tenantKey]SSHPublicKey),
		gpgKeys:            make(map[tenantKey]GPGPublicKey),
		pats:               make(map[tenantKey]PersonalAccessToken),
		roleBindings:       make(map[tenantKey]RoleBinding),
		ssoProviders:       make(map[tenantKey]SSOProvider),
		ssoStates:          make(map[tenantKey]SSOAuthState),
		externalIdentities: make(map[tenantKey]ExternalIdentity),
		scimTokens:         make(map[tenantKey]SCIMToken),
		directoryGroups:    make(map[tenantKey]DirectoryGroup),
		userProfiles:       make(map[tenantKey]UserProfile),
		userFollows:        make(map[tenantKey]UserFollow),
		organizations:      make(map[tenantKey]Organization),
		orgMemberships:     make(map[tenantKey]OrgMembership),
		orgTeams:           make(map[tenantKey]OrgTeam),
		orgTeamMembers:     make(map[tenantKey]OrgTeamMember),
		contributions:      make(map[tenantKey]ContributionDaily),
	}
}

func (s *MemoryStore) CreatePrincipal(_ context.Context, p Principal) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	for k, existing := range s.principals {
		if k.tenantID != p.TenantID {
			continue
		}
		if strings.EqualFold(existing.Username, p.Username) || strings.EqualFold(existing.Email, p.Email) {
			return ErrConflict
		}
	}
	s.principals[tenantKey{p.TenantID, p.ID}] = p
	return nil
}

func (s *MemoryStore) GetPrincipalByID(_ context.Context, tenantID, principalID string) (Principal, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	p, ok := s.principals[tenantKey{tenantID, principalID}]
	if !ok {
		return Principal{}, ErrNotFound
	}
	return p, nil
}

func (s *MemoryStore) GetPrincipalByUsername(_ context.Context, tenantID, username string) (Principal, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for k, p := range s.principals {
		if k.tenantID == tenantID && strings.EqualFold(p.Username, username) {
			return p, nil
		}
	}
	return Principal{}, ErrNotFound
}

func (s *MemoryStore) GetPrincipalByEmail(_ context.Context, tenantID, email string) (Principal, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for k, p := range s.principals {
		if k.tenantID == tenantID && strings.EqualFold(p.Email, email) {
			return p, nil
		}
	}
	return Principal{}, ErrNotFound
}

func (s *MemoryStore) UpdatePrincipal(_ context.Context, p Principal) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tk := tenantKey{p.TenantID, p.ID}
	if _, ok := s.principals[tk]; !ok {
		return ErrNotFound
	}
	for k, existing := range s.principals {
		if k.tenantID != p.TenantID || existing.ID == p.ID {
			continue
		}
		if strings.EqualFold(existing.Username, p.Username) || strings.EqualFold(existing.Email, p.Email) {
			return ErrConflict
		}
	}
	s.principals[tk] = p
	return nil
}

func (s *MemoryStore) ListPrincipals(_ context.Context, tenantID string) ([]Principal, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []Principal
	for k, p := range s.principals {
		if k.tenantID == tenantID {
			out = append(out, p)
		}
	}
	return out, nil
}

func (s *MemoryStore) IncrementRevEpoch(_ context.Context, tenantID, principalID string, deactivate bool) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tk := tenantKey{tenantID, principalID}
	p, ok := s.principals[tk]
	if !ok {
		return 0, ErrNotFound
	}
	p.RevEpoch++
	if deactivate {
		p.Active = false
	}
	p.UpdatedAt = time.Now().UTC()
	s.principals[tk] = p
	return p.RevEpoch, nil
}

func (s *MemoryStore) CreateSession(_ context.Context, sess Session) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessions[tenantKey{sess.TenantID, sess.ID}] = sess
	return nil
}

func (s *MemoryStore) GetSessionByHash(_ context.Context, tenantID, tokenHash string) (Session, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for k, sess := range s.sessions {
		if k.tenantID == tenantID && sess.TokenHash == tokenHash {
			return sess, nil
		}
	}
	return Session{}, ErrNotFound
}

func (s *MemoryStore) RevokeSession(_ context.Context, tenantID, sessionID string, revokedAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tk := tenantKey{tenantID, sessionID}
	sess, ok := s.sessions[tk]
	if !ok {
		return ErrNotFound
	}
	t := revokedAt.UTC()
	sess.RevokedAt = &t
	s.sessions[tk] = sess
	return nil
}

func (s *MemoryStore) RevokeAllPrincipalSessions(_ context.Context, tenantID, principalID string, revokedAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := revokedAt.UTC()
	for k, sess := range s.sessions {
		if k.tenantID == tenantID && sess.PrincipalID == principalID && sess.RevokedAt == nil {
			sess.RevokedAt = &t
			s.sessions[k] = sess
		}
	}
	return nil
}

func (s *MemoryStore) CreatePasskeyChallenge(_ context.Context, c PasskeyChallenge) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.challenges[tenantKey{c.TenantID, c.Challenge}] = c
	return nil
}

func (s *MemoryStore) ConsumePasskeyChallenge(_ context.Context, tenantID, challenge string, kind PasskeyChallengeKind, now time.Time) (PasskeyChallenge, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tk := tenantKey{tenantID, challenge}
	c, ok := s.challenges[tk]
	if !ok || c.Kind != kind {
		return PasskeyChallenge{}, ErrNotFound
	}
	if c.UsedAt != nil {
		return PasskeyChallenge{}, ErrUnauthorized
	}
	if !now.Before(c.ExpiresAt) {
		return PasskeyChallenge{}, ErrTokenExpired
	}
	t := now.UTC()
	c.UsedAt = &t
	s.challenges[tk] = c
	return c, nil
}

func (s *MemoryStore) CreatePasskeyCredential(_ context.Context, cred PasskeyCredential) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, existing := range s.passkeys {
		if k.tenantID == cred.TenantID && existing.CredentialID == cred.CredentialID {
			return ErrConflict
		}
	}
	cred.PublicKeyCOSE = append([]byte(nil), cred.PublicKeyCOSE...)
	s.passkeys[tenantKey{cred.TenantID, cred.ID}] = cred
	return nil
}

func (s *MemoryStore) GetPasskeyCredentialByCredID(_ context.Context, tenantID, credentialID string) (PasskeyCredential, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for k, cred := range s.passkeys {
		if k.tenantID == tenantID && cred.CredentialID == credentialID {
			cred.PublicKeyCOSE = append([]byte(nil), cred.PublicKeyCOSE...)
			return cred, nil
		}
	}
	return PasskeyCredential{}, ErrNotFound
}

func (s *MemoryStore) ListPasskeyCredentials(_ context.Context, tenantID, principalID string) ([]PasskeyCredential, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []PasskeyCredential
	for k, cred := range s.passkeys {
		if k.tenantID == tenantID && cred.PrincipalID == principalID {
			cred.PublicKeyCOSE = append([]byte(nil), cred.PublicKeyCOSE...)
			out = append(out, cred)
		}
	}
	return out, nil
}

func (s *MemoryStore) UpdatePasskeySignCount(_ context.Context, tenantID, id string, signCount uint32) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tk := tenantKey{tenantID, id}
	cred, ok := s.passkeys[tk]
	if !ok {
		return ErrNotFound
	}
	cred.SignCount = signCount
	s.passkeys[tk] = cred
	return nil
}

func (s *MemoryStore) CreateSSHKey(_ context.Context, k SSHPublicKey) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for tk, existing := range s.sshKeys {
		if tk.tenantID == k.TenantID && existing.Fingerprint == k.Fingerprint {
			return ErrConflict
		}
	}
	s.sshKeys[tenantKey{k.TenantID, k.ID}] = k
	return nil
}

func (s *MemoryStore) ListSSHKeys(_ context.Context, tenantID, principalID string) ([]SSHPublicKey, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []SSHPublicKey
	for tk, k := range s.sshKeys {
		if tk.tenantID == tenantID && (principalID == "" || k.PrincipalID == principalID) {
			out = append(out, k)
		}
	}
	return out, nil
}

func (s *MemoryStore) GetSSHKeyByFingerprint(_ context.Context, tenantID, fingerprint string) (SSHPublicKey, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for tk, k := range s.sshKeys {
		if tk.tenantID == tenantID && k.Fingerprint == fingerprint {
			return k, nil
		}
	}
	return SSHPublicKey{}, ErrNotFound
}

func (s *MemoryStore) DeleteSSHKey(_ context.Context, tenantID, keyID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tk := tenantKey{tenantID, keyID}
	if _, ok := s.sshKeys[tk]; !ok {
		return ErrNotFound
	}
	delete(s.sshKeys, tk)
	return nil
}

func (s *MemoryStore) CreateGPGKey(_ context.Context, k GPGPublicKey) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for tk, existing := range s.gpgKeys {
		if tk.tenantID == k.TenantID && existing.Fingerprint == k.Fingerprint {
			return ErrConflict
		}
	}
	k.Emails = append([]string(nil), k.Emails...)
	s.gpgKeys[tenantKey{k.TenantID, k.ID}] = k
	return nil
}

func (s *MemoryStore) ListGPGKeys(_ context.Context, tenantID, principalID string) ([]GPGPublicKey, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []GPGPublicKey
	for tk, k := range s.gpgKeys {
		if tk.tenantID == tenantID && (principalID == "" || k.PrincipalID == principalID) {
			k.Emails = append([]string(nil), k.Emails...)
			out = append(out, k)
		}
	}
	return out, nil
}

func (s *MemoryStore) DeleteGPGKey(_ context.Context, tenantID, keyID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tk := tenantKey{tenantID, keyID}
	if _, ok := s.gpgKeys[tk]; !ok {
		return ErrNotFound
	}
	delete(s.gpgKeys, tk)
	return nil
}

func (s *MemoryStore) CreatePAT(_ context.Context, t PersonalAccessToken) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for tk, existing := range s.pats {
		if tk.tenantID == t.TenantID && existing.TokenHash == t.TokenHash {
			return ErrConflict
		}
	}
	t.Scopes = append([]string(nil), t.Scopes...)
	s.pats[tenantKey{t.TenantID, t.ID}] = t
	return nil
}

func (s *MemoryStore) ListPATs(_ context.Context, tenantID, principalID string) ([]PersonalAccessToken, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []PersonalAccessToken
	for tk, t := range s.pats {
		if tk.tenantID == tenantID && t.PrincipalID == principalID {
			t.Scopes = append([]string(nil), t.Scopes...)
			out = append(out, t)
		}
	}
	return out, nil
}

func (s *MemoryStore) GetPATByHash(_ context.Context, tenantID, tokenHash string) (PersonalAccessToken, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for tk, t := range s.pats {
		if tk.tenantID == tenantID && t.TokenHash == tokenHash {
			t.Scopes = append([]string(nil), t.Scopes...)
			return t, nil
		}
	}
	return PersonalAccessToken{}, ErrNotFound
}

func (s *MemoryStore) RevokePAT(_ context.Context, tenantID, tokenID string, revokedAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tk := tenantKey{tenantID, tokenID}
	t, ok := s.pats[tk]
	if !ok {
		return ErrNotFound
	}
	rt := revokedAt.UTC()
	t.RevokedAt = &rt
	s.pats[tk] = t
	return nil
}

func (s *MemoryStore) RevokeAllPrincipalPATs(_ context.Context, tenantID, principalID string, revokedAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	rt := revokedAt.UTC()
	for tk, t := range s.pats {
		if tk.tenantID == tenantID && t.PrincipalID == principalID && t.RevokedAt == nil {
			t.RevokedAt = &rt
			s.pats[tk] = t
		}
	}
	return nil
}

func (s *MemoryStore) UpsertRoleBinding(_ context.Context, b RoleBinding) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.roleBindings[tenantKey{b.TenantID, b.PrincipalID + ":" + b.RepoID}] = b
	return nil
}

func (s *MemoryStore) DeleteRoleBinding(_ context.Context, tenantID, principalID, repoID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tk := tenantKey{tenantID, principalID + ":" + repoID}
	if _, ok := s.roleBindings[tk]; !ok {
		return ErrNotFound
	}
	delete(s.roleBindings, tk)
	return nil
}

func (s *MemoryStore) GetEffectiveRole(_ context.Context, tenantID, principalID, repoID string) (Role, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var effective Role
	if orgB, ok := s.roleBindings[tenantKey{tenantID, principalID + ":" + OrgWildcardRepo}]; ok {
		effective = HigherRole(effective, orgB.Role)
	}
	if repoID != "" && repoID != OrgWildcardRepo {
		if repoB, ok := s.roleBindings[tenantKey{tenantID, principalID + ":" + repoID}]; ok {
			effective = HigherRole(effective, repoB.Role)
		}
	}
	return effective, nil
}

func (s *MemoryStore) UpsertSSOProvider(_ context.Context, p SSOProvider) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p.Scopes = append([]string(nil), p.Scopes...)
	s.ssoProviders[tenantKey{p.TenantID, p.ID}] = p
	return nil
}

func (s *MemoryStore) GetSSOProvider(_ context.Context, tenantID, providerID string) (SSOProvider, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	p, ok := s.ssoProviders[tenantKey{tenantID, providerID}]
	if !ok {
		return SSOProvider{}, ErrNotFound
	}
	p.Scopes = append([]string(nil), p.Scopes...)
	return p, nil
}

func (s *MemoryStore) ListSSOProviders(_ context.Context, tenantID string) ([]SSOProvider, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []SSOProvider
	for tk, p := range s.ssoProviders {
		if tk.tenantID == tenantID {
			p.Scopes = append([]string(nil), p.Scopes...)
			out = append(out, p)
		}
	}
	return out, nil
}

func (s *MemoryStore) DeleteSSOProvider(_ context.Context, tenantID, providerID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tk := tenantKey{tenantID, providerID}
	if _, ok := s.ssoProviders[tk]; !ok {
		return ErrNotFound
	}
	delete(s.ssoProviders, tk)
	return nil
}

func (s *MemoryStore) CreateSSOAuthState(_ context.Context, st SSOAuthState) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tk := tenantKey{st.TenantID, st.State}
	if _, exists := s.ssoStates[tk]; exists {
		return ErrConflict
	}
	s.ssoStates[tk] = st
	return nil
}

func (s *MemoryStore) ConsumeSSOAuthState(_ context.Context, tenantID, state string, now time.Time) (SSOAuthState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tk := tenantKey{tenantID, state}
	st, ok := s.ssoStates[tk]
	if !ok {
		return SSOAuthState{}, ErrNotFound
	}
	if st.UsedAt != nil {
		return SSOAuthState{}, ErrUnauthorized
	}
	if !now.Before(st.ExpiresAt) {
		return SSOAuthState{}, ErrTokenExpired
	}
	t := now.UTC()
	st.UsedAt = &t
	s.ssoStates[tk] = st
	return st, nil
}

func (s *MemoryStore) UpsertExternalIdentity(_ context.Context, ext ExternalIdentity) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.externalIdentities[tenantKey{ext.TenantID, ext.IdPID + ":" + ext.ExternalSub}] = ext
	return nil
}

func (s *MemoryStore) GetExternalIdentityBySub(_ context.Context, tenantID, idpID, externalSub string) (ExternalIdentity, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ext, ok := s.externalIdentities[tenantKey{tenantID, idpID + ":" + externalSub}]
	if !ok {
		return ExternalIdentity{}, ErrNotFound
	}
	return ext, nil
}

func (s *MemoryStore) CreateSCIMToken(_ context.Context, t SCIMToken) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for tk, existing := range s.scimTokens {
		if tk.tenantID == t.TenantID && existing.TokenHash == t.TokenHash {
			return ErrConflict
		}
	}
	s.scimTokens[tenantKey{t.TenantID, t.ID}] = t
	return nil
}

func (s *MemoryStore) ListSCIMTokens(_ context.Context, tenantID string) ([]SCIMToken, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []SCIMToken
	for tk, t := range s.scimTokens {
		if tk.tenantID == tenantID {
			out = append(out, t)
		}
	}
	return out, nil
}

func (s *MemoryStore) GetSCIMTokenByHash(_ context.Context, tenantID, tokenHash string) (SCIMToken, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for tk, t := range s.scimTokens {
		if tk.tenantID == tenantID && t.TokenHash == tokenHash {
			return t, nil
		}
	}
	return SCIMToken{}, ErrNotFound
}

func (s *MemoryStore) RevokeSCIMToken(_ context.Context, tenantID, tokenID string, revokedAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tk := tenantKey{tenantID, tokenID}
	t, ok := s.scimTokens[tk]
	if !ok {
		return ErrNotFound
	}
	rt := revokedAt.UTC()
	t.RevokedAt = &rt
	s.scimTokens[tk] = t
	return nil
}

func (s *MemoryStore) UpsertDirectoryGroup(_ context.Context, g DirectoryGroup) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	g.MemberPrincipalIDs = append([]string(nil), g.MemberPrincipalIDs...)
	for tk, existing := range s.directoryGroups {
		if tk.tenantID == g.TenantID && existing.IdPID == g.IdPID && existing.ExternalGroupID == g.ExternalGroupID && existing.ID != g.ID {
			g.ID = existing.ID
			g.CreatedAt = existing.CreatedAt
			delete(s.directoryGroups, tk)
			break
		}
	}
	s.directoryGroups[tenantKey{g.TenantID, g.ID}] = g
	return nil
}

func (s *MemoryStore) GetDirectoryGroupByID(_ context.Context, tenantID, groupID string) (DirectoryGroup, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	g, ok := s.directoryGroups[tenantKey{tenantID, groupID}]
	if !ok {
		return DirectoryGroup{}, ErrNotFound
	}
	g.MemberPrincipalIDs = append([]string(nil), g.MemberPrincipalIDs...)
	return g, nil
}

func (s *MemoryStore) GetDirectoryGroupByExternalID(_ context.Context, tenantID, idpID, externalGroupID string) (DirectoryGroup, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for tk, g := range s.directoryGroups {
		if tk.tenantID == tenantID && g.IdPID == idpID && g.ExternalGroupID == externalGroupID {
			g.MemberPrincipalIDs = append([]string(nil), g.MemberPrincipalIDs...)
			return g, nil
		}
	}
	return DirectoryGroup{}, ErrNotFound
}

func (s *MemoryStore) ListDirectoryGroups(_ context.Context, tenantID string) ([]DirectoryGroup, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []DirectoryGroup
	for tk, g := range s.directoryGroups {
		if tk.tenantID == tenantID {
			g.MemberPrincipalIDs = append([]string(nil), g.MemberPrincipalIDs...)
			out = append(out, g)
		}
	}
	return out, nil
}

func (s *MemoryStore) DeleteDirectoryGroup(_ context.Context, tenantID, groupID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tk := tenantKey{tenantID, groupID}
	if _, ok := s.directoryGroups[tk]; !ok {
		return ErrNotFound
	}
	delete(s.directoryGroups, tk)
	return nil
}

// --- User Profiles & Follows ---

func (s *MemoryStore) UpsertUserProfile(_ context.Context, p UserProfile) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tk := tenantKey{p.TenantID, p.PrincipalID}
	if existing, ok := s.userProfiles[tk]; ok && existing.ID != "" {
		p.ID = existing.ID
	}
	p.PinnedRepoIDs = append([]string(nil), p.PinnedRepoIDs...)
	s.userProfiles[tk] = p
	return nil
}

func (s *MemoryStore) GetUserProfile(_ context.Context, tenantID, principalID string) (UserProfile, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	p, ok := s.userProfiles[tenantKey{tenantID, principalID}]
	if !ok {
		return UserProfile{}, ErrNotFound
	}
	p.PinnedRepoIDs = append([]string(nil), p.PinnedRepoIDs...)
	return p, nil
}

func (s *MemoryStore) CreateUserFollow(_ context.Context, f UserFollow) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tk := tenantKey{f.TenantID, f.FollowerID + ":" + f.FollowingID}
	if _, exists := s.userFollows[tk]; exists {
		return nil
	}
	s.userFollows[tk] = f
	return nil
}

func (s *MemoryStore) DeleteUserFollow(_ context.Context, tenantID, followerID, followingID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.userFollows, tenantKey{tenantID, followerID + ":" + followingID})
	return nil
}

func (s *MemoryStore) IsFollowing(_ context.Context, tenantID, followerID, followingID string) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.userFollows[tenantKey{tenantID, followerID + ":" + followingID}]
	return ok, nil
}

func (s *MemoryStore) CountFollowers(_ context.Context, tenantID, principalID string) (int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var n int64
	for tk, f := range s.userFollows {
		if tk.tenantID == tenantID && f.FollowingID == principalID {
			n++
		}
	}
	return n, nil
}

func (s *MemoryStore) CountFollowing(_ context.Context, tenantID, principalID string) (int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var n int64
	for tk, f := range s.userFollows {
		if tk.tenantID == tenantID && f.FollowerID == principalID {
			n++
		}
	}
	return n, nil
}

// --- Organizations, Memberships & Teams ---

func (s *MemoryStore) CreateOrganization(_ context.Context, org Organization) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for tk, existing := range s.organizations {
		if tk.tenantID == org.TenantID && strings.EqualFold(existing.Slug, org.Slug) {
			return ErrConflict
		}
	}
	org.PinnedRepoIDs = append([]string(nil), org.PinnedRepoIDs...)
	s.organizations[tenantKey{org.TenantID, org.ID}] = org
	return nil
}

func (s *MemoryStore) GetOrganizationBySlug(_ context.Context, tenantID, slug string) (Organization, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for tk, org := range s.organizations {
		if tk.tenantID == tenantID && strings.EqualFold(org.Slug, slug) {
			org.PinnedRepoIDs = append([]string(nil), org.PinnedRepoIDs...)
			return org, nil
		}
	}
	return Organization{}, ErrNotFound
}

func (s *MemoryStore) GetOrganizationByID(_ context.Context, tenantID, orgID string) (Organization, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	org, ok := s.organizations[tenantKey{tenantID, orgID}]
	if !ok {
		return Organization{}, ErrNotFound
	}
	org.PinnedRepoIDs = append([]string(nil), org.PinnedRepoIDs...)
	return org, nil
}

func (s *MemoryStore) UpdateOrganization(_ context.Context, org Organization) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tk := tenantKey{org.TenantID, org.ID}
	if _, ok := s.organizations[tk]; !ok {
		return ErrNotFound
	}
	for k, existing := range s.organizations {
		if k.tenantID == org.TenantID && existing.ID != org.ID && strings.EqualFold(existing.Slug, org.Slug) {
			return ErrConflict
		}
	}
	org.PinnedRepoIDs = append([]string(nil), org.PinnedRepoIDs...)
	s.organizations[tk] = org
	return nil
}

func (s *MemoryStore) UpsertOrgMembership(_ context.Context, m OrgMembership) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tk := tenantKey{m.TenantID, m.OrgID + ":" + m.PrincipalID}
	if existing, ok := s.orgMemberships[tk]; ok && existing.ID != "" {
		m.ID = existing.ID
		m.CreatedAt = existing.CreatedAt
	}
	s.orgMemberships[tk] = m
	return nil
}

func (s *MemoryStore) DeleteOrgMembership(_ context.Context, tenantID, orgID, principalID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tk := tenantKey{tenantID, orgID + ":" + principalID}
	if _, ok := s.orgMemberships[tk]; !ok {
		return ErrNotFound
	}
	delete(s.orgMemberships, tk)
	return nil
}

func (s *MemoryStore) GetOrgMembership(_ context.Context, tenantID, orgID, principalID string) (OrgMembership, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	m, ok := s.orgMemberships[tenantKey{tenantID, orgID + ":" + principalID}]
	if !ok {
		return OrgMembership{}, ErrNotFound
	}
	return m, nil
}

func (s *MemoryStore) ListOrgMembershipsByOrg(_ context.Context, tenantID, orgID string) ([]OrgMembership, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []OrgMembership
	for tk, m := range s.orgMemberships {
		if tk.tenantID == tenantID && m.OrgID == orgID {
			out = append(out, m)
		}
	}
	return out, nil
}

func (s *MemoryStore) ListOrgMembershipsByPrincipal(_ context.Context, tenantID, principalID string) ([]OrgMembership, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []OrgMembership
	for tk, m := range s.orgMemberships {
		if tk.tenantID == tenantID && m.PrincipalID == principalID {
			out = append(out, m)
		}
	}
	return out, nil
}

func (s *MemoryStore) CreateOrgTeam(_ context.Context, team OrgTeam) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for tk, existing := range s.orgTeams {
		if tk.tenantID == team.TenantID && existing.OrgID == team.OrgID && strings.EqualFold(existing.Slug, team.Slug) {
			return ErrConflict
		}
	}
	s.orgTeams[tenantKey{team.TenantID, team.ID}] = team
	return nil
}

func (s *MemoryStore) GetOrgTeamBySlug(_ context.Context, tenantID, orgID, slug string) (OrgTeam, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for tk, team := range s.orgTeams {
		if tk.tenantID == tenantID && team.OrgID == orgID && strings.EqualFold(team.Slug, slug) {
			return team, nil
		}
	}
	return OrgTeam{}, ErrNotFound
}

func (s *MemoryStore) ListOrgTeams(_ context.Context, tenantID, orgID string) ([]OrgTeam, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []OrgTeam
	for tk, team := range s.orgTeams {
		if tk.tenantID == tenantID && team.OrgID == orgID {
			out = append(out, team)
		}
	}
	return out, nil
}

func (s *MemoryStore) AddOrgTeamMember(_ context.Context, tm OrgTeamMember) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tk := tenantKey{tm.TenantID, tm.TeamID + ":" + tm.PrincipalID}
	if _, exists := s.orgTeamMembers[tk]; exists {
		return nil
	}
	s.orgTeamMembers[tk] = tm
	return nil
}

func (s *MemoryStore) RemoveOrgTeamMember(_ context.Context, tenantID, teamID, principalID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tk := tenantKey{tenantID, teamID + ":" + principalID}
	if _, ok := s.orgTeamMembers[tk]; !ok {
		return ErrNotFound
	}
	delete(s.orgTeamMembers, tk)
	return nil
}

func (s *MemoryStore) ListOrgTeamMembers(_ context.Context, tenantID, teamID string) ([]OrgTeamMember, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []OrgTeamMember
	for tk, tm := range s.orgTeamMembers {
		if tk.tenantID == tenantID && tm.TeamID == teamID {
			out = append(out, tm)
		}
	}
	return out, nil
}

// --- Daily Contributions ---

func (s *MemoryStore) UpsertContributionDaily(_ context.Context, c ContributionDaily) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	dayUTC := time.Date(c.Day.Year(), c.Day.Month(), c.Day.Day(), 0, 0, 0, 0, time.UTC)
	c.Day = dayUTC
	key := c.PrincipalID + ":" + dayUTC.Format("2006-01-02") + ":" + c.RepoID
	tk := tenantKey{c.TenantID, key}
	if existing, ok := s.contributions[tk]; ok {
		c.ID = existing.ID
		c.CommitCount += existing.CommitCount
		c.PRCount += existing.PRCount
		c.ReviewCount += existing.ReviewCount
		c.MergeCount += existing.MergeCount
	}
	s.contributions[tk] = c
	return nil
}

func (s *MemoryStore) ListContributionsDaily(_ context.Context, tenantID, principalID string, since, until time.Time) ([]ContributionDaily, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	sinceDay := time.Date(since.Year(), since.Month(), since.Day(), 0, 0, 0, 0, time.UTC)
	untilDay := time.Date(until.Year(), until.Month(), until.Day(), 0, 0, 0, 0, time.UTC)
	var out []ContributionDaily
	for tk, c := range s.contributions {
		if tk.tenantID != tenantID || c.PrincipalID != principalID {
			continue
		}
		if c.Day.Before(sinceDay) || c.Day.After(untilDay) {
			continue
		}
		out = append(out, c)
	}
	return out, nil
}
