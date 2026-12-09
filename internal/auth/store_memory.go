package auth

import (
	"context"
	"encoding/json"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"stravin.dev/platform/pkg/id"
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
	deployKeys         map[tenantKey]DeployKey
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
	teamRoleBindings   map[tenantKey]TeamRoleBinding   // key = bindingID
	orgRedirectAliases map[tenantKey]OrgRedirectAlias  // key = lower(oldFullPath)
	orgInvitations     map[tenantKey]OrgInvitation     // key = inviteID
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
		deployKeys:         make(map[tenantKey]DeployKey),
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
		teamRoleBindings:   make(map[tenantKey]TeamRoleBinding),
		orgRedirectAliases: make(map[tenantKey]OrgRedirectAlias),
		orgInvitations:     make(map[tenantKey]OrgInvitation),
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

func (s *MemoryStore) GetSSHKeyByID(_ context.Context, tenantID, keyID string) (SSHPublicKey, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	k, ok := s.sshKeys[tenantKey{tenantID, keyID}]
	if !ok {
		return SSHPublicKey{}, ErrNotFound
	}
	return k, nil
}

func (s *MemoryStore) CreateDeployKey(_ context.Context, k DeployKey) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for tk, existing := range s.deployKeys {
		if tk.tenantID == k.TenantID && strings.EqualFold(existing.RepoID, k.RepoID) && existing.Fingerprint == k.Fingerprint {
			return ErrConflict
		}
	}
	s.deployKeys[tenantKey{k.TenantID, k.ID}] = k
	return nil
}

func (s *MemoryStore) ListDeployKeys(_ context.Context, tenantID, repoID string) ([]DeployKey, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]DeployKey, 0)
	for tk, k := range s.deployKeys {
		if tk.tenantID == tenantID && strings.EqualFold(k.RepoID, repoID) {
			out = append(out, k)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

func (s *MemoryStore) GetDeployKeyByID(_ context.Context, tenantID, repoID, keyID string) (DeployKey, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	k, ok := s.deployKeys[tenantKey{tenantID, keyID}]
	if !ok || !strings.EqualFold(k.RepoID, repoID) {
		return DeployKey{}, ErrNotFound
	}
	return k, nil
}

func (s *MemoryStore) DeleteDeployKey(_ context.Context, tenantID, repoID, keyID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tk := tenantKey{tenantID, keyID}
	k, ok := s.deployKeys[tk]
	if !ok || !strings.EqualFold(k.RepoID, repoID) {
		return ErrNotFound
	}
	delete(s.deployKeys, tk)
	return nil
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

func (s *MemoryStore) GetGPGKeyByID(_ context.Context, tenantID, keyID string) (GPGPublicKey, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	k, ok := s.gpgKeys[tenantKey{tenantID, keyID}]
	if !ok {
		return GPGPublicKey{}, ErrNotFound
	}
	k.Emails = append([]string(nil), k.Emails...)
	return k, nil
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

func (s *MemoryStore) GetPATByID(_ context.Context, tenantID, tokenID string) (PersonalAccessToken, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	t, ok := s.pats[tenantKey{tenantID, tokenID}]
	if !ok {
		return PersonalAccessToken{}, ErrNotFound
	}
	t.Scopes = append([]string(nil), t.Scopes...)
	return t, nil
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

func (s *MemoryStore) ListRoleBindingsByRepo(_ context.Context, tenantID, repoID string) ([]RoleBinding, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]RoleBinding, 0)
	for tk, b := range s.roleBindings {
		if tk.tenantID == tenantID && strings.EqualFold(b.RepoID, repoID) {
			out = append(out, b)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

func (s *MemoryStore) GetEffectiveRole(_ context.Context, tenantID, principalID, repoID string) (Role, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	prov := s.evaluateProvenanceLocked(tenantID, principalID, repoID)
	return prov.EffectiveRole, nil
}

func (s *MemoryStore) GetEffectiveRolesBatch(_ context.Context, tenantID string, principalIDs []string, repoID string) (map[string]Role, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string]Role, len(principalIDs))
	for _, pid := range principalIDs {
		p, ok := s.principals[tenantKey{tenantID, pid}]
		if !ok || !p.Active {
			out[pid] = RoleNone
			continue
		}
		prov := s.evaluateProvenanceLocked(tenantID, pid, repoID)
		out[pid] = prov.EffectiveRole
	}
	return out, nil
}

func (s *MemoryStore) GetPermissionProvenance(_ context.Context, tenantID, principalID, target string) (PermissionProvenance, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.evaluateProvenanceLocked(tenantID, principalID, target), nil
}

func (s *MemoryStore) resolveOrgByIDOrPathLocked(tenantID, ref string) (Organization, bool) {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" || trimmed == OrgWildcardRepo {
		return Organization{}, false
	}
	if org, ok := s.organizations[tenantKey{tenantID, trimmed}]; ok {
		return cloneOrg(org), true
	}
	lower := strings.ToLower(trimmed)
	for tk, org := range s.organizations {
		if tk.tenantID == tenantID && strings.ToLower(orgFullPath(org)) == lower {
			return cloneOrg(org), true
		}
	}
	return Organization{}, false
}

func (s *MemoryStore) resolveTargetOrgsLocked(tenantID, target string) []Organization {
	trimmed := strings.TrimSpace(target)
	lowerTarget := strings.ToLower(trimmed)
	orgPrefix, hasPrefix := extractRepoOrgPath(trimmed)

	var matched []Organization
	seen := make(map[string]struct{})
	for tk, org := range s.organizations {
		if tk.tenantID != tenantID {
			continue
		}
		fp := strings.ToLower(orgFullPath(org))
		if (hasPrefix && fp == orgPrefix) || fp == lowerTarget || org.ID == trimmed {
			if _, ok := seen[org.ID]; !ok {
				seen[org.ID] = struct{}{}
				matched = append(matched, cloneOrg(org))
			}
		}
	}
	return matched
}

func (s *MemoryStore) evaluateProvenanceLocked(tenantID, principalID, target string) PermissionProvenance {
	trimmedTarget := strings.TrimSpace(target)
	prov := PermissionProvenance{
		PrincipalID: principalID,
		Target:      trimmedTarget,
		Entries:     []PermissionProvenanceEntry{},
	}

	if orgB, ok := s.roleBindings[tenantKey{tenantID, principalID + ":" + OrgWildcardRepo}]; ok {
		if r, err := ParseRole(string(orgB.Role)); err == nil {
			prov.EffectiveRole = HigherRole(prov.EffectiveRole, r)
			prov.Entries = append(prov.Entries, PermissionProvenanceEntry{
				Source: "wildcard",
				Role:   r,
				Label:  "Direct tenant-wide role",
			})
		}
	}

	if trimmedTarget != "" && trimmedTarget != OrgWildcardRepo {
		for tk, b := range s.roleBindings {
			if tk.tenantID == tenantID && b.PrincipalID == principalID && strings.EqualFold(b.RepoID, trimmedTarget) {
				if r, err := ParseRole(string(b.Role)); err == nil {
					prov.EffectiveRole = HigherRole(prov.EffectiveRole, r)
					prov.Entries = append(prov.Entries, PermissionProvenanceEntry{
						Source: "direct_repo",
						Role:   r,
						Label:  "Direct repo role",
					})
				}
				break
			}
		}
	}

	targetOrgs := s.resolveTargetOrgsLocked(tenantID, trimmedTarget)
	seenOrgGrant := make(map[string]struct{})

	for _, targetOrg := range targetOrgs {
		if _, already := seenOrgGrant[targetOrg.ID]; !already {
			seenOrgGrant[targetOrg.ID] = struct{}{}
			if mem, ok := s.orgMemberships[tenantKey{tenantID, targetOrg.ID + ":" + principalID}]; ok {
				if r, err := ParseRole(string(mem.Role)); err == nil {
					prov.EffectiveRole = HigherRole(prov.EffectiveRole, r)
					prov.Entries = append(prov.Entries, PermissionProvenanceEntry{
						Source:      "direct_org",
						Role:        r,
						Label:       "Direct org role",
						OrgID:       targetOrg.ID,
						OrgFullPath: orgFullPath(targetOrg),
					})
				}
			}
		}
		for _, ancID := range targetOrg.AncestorIDs {
			ancOrg, ancExists := s.organizations[tenantKey{tenantID, ancID}]
			if _, already := seenOrgGrant[ancID]; already {
				continue
			}
			seenOrgGrant[ancID] = struct{}{}
			if mem, ok := s.orgMemberships[tenantKey{tenantID, ancID + ":" + principalID}]; ok {
				if r, err := ParseRole(string(mem.Role)); err == nil {
					ancPath := ancID
					if ancExists {
						ancPath = orgFullPath(ancOrg)
					}
					prov.EffectiveRole = HigherRole(prov.EffectiveRole, r)
					prov.Entries = append(prov.Entries, PermissionProvenanceEntry{
						Source:      "inherited_org",
						Role:        r,
						Label:       "Inherited from " + ancPath,
						OrgID:       ancID,
						OrgFullPath: ancPath,
					})
				}
			}
		}
	}

	// Evaluate team_role_bindings constrained strictly to the team's owning organization hierarchy.
	memberTeams := make(map[string]OrgTeam)
	for tk, tm := range s.orgTeamMembers {
		if tk.tenantID == tenantID && tm.PrincipalID == principalID {
			if team, ok := s.orgTeams[tenantKey{tenantID, tm.TeamID}]; ok {
				memberTeams[team.ID] = team
			}
		}
	}
	if len(memberTeams) > 0 && len(targetOrgs) > 0 && trimmedTarget != "" && trimmedTarget != OrgWildcardRepo {
		orgPrefix, hasRepoPrefix := extractRepoOrgPath(trimmedTarget)
		for tk, b := range s.teamRoleBindings {
			if tk.tenantID != tenantID || b.TargetID == "" || b.TargetID == OrgWildcardRepo {
				continue
			}
			team, isMember := memberTeams[b.TeamID]
			if !isMember {
				continue
			}
			matched := false
			switch b.TargetType {
			case TeamTargetTypeRepo:
				if hasRepoPrefix && strings.EqualFold(b.TargetID, trimmedTarget) {
					for _, targetOrg := range targetOrgs {
						if strings.EqualFold(orgFullPath(targetOrg), orgPrefix) && isOrgWithinHierarchy(targetOrg, team.OrgID) {
							matched = true
							break
						}
					}
				}
			case TeamTargetTypeOrg:
				if boundOrg, ok := s.resolveOrgByIDOrPathLocked(tenantID, b.TargetID); ok && isOrgWithinHierarchy(boundOrg, team.OrgID) {
					for _, targetOrg := range targetOrgs {
						if isOrgWithinHierarchy(targetOrg, team.OrgID) && isOrgWithinHierarchy(targetOrg, boundOrg.ID) {
							matched = true
							break
						}
					}
				}
			}
			if !matched {
				continue
			}
			if r, err := ParseRole(string(b.Role)); err == nil {
				prov.EffectiveRole = HigherRole(prov.EffectiveRole, r)
				prov.Entries = append(prov.Entries, PermissionProvenanceEntry{
					Source:   "team_overlay",
					Role:     r,
					Label:    "Via team " + team.Name,
					TeamID:   team.ID,
					TeamName: team.Name,
				})
			}
		}
	}

	sort.Slice(prov.Entries, func(i, j int) bool {
		if roleRank[prov.Entries[i].Role] != roleRank[prov.Entries[j].Role] {
			return roleRank[prov.Entries[i].Role] > roleRank[prov.Entries[j].Role]
		}
		return prov.Entries[i].Label < prov.Entries[j].Label
	})
	return prov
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
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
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

func cloneSettingsMap(in map[string]any) map[string]any {
	if len(in) == 0 {
		return nil
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil
	}
	return out
}

func cloneTeam(t OrgTeam) OrgTeam {
	t.Settings = cloneSettingsMap(t.Settings)
	return t
}

func (s *MemoryStore) UpsertUserProfile(_ context.Context, p UserProfile) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tk := tenantKey{p.TenantID, p.PrincipalID}
	if existing, ok := s.userProfiles[tk]; ok && existing.ID != "" {
		p.ID = existing.ID
	}
	p.PinnedRepoIDs = append([]string(nil), p.PinnedRepoIDs...)
	p.Settings = cloneSettingsMap(p.Settings)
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
	p.Settings = cloneSettingsMap(p.Settings)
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

func orgFullPath(org Organization) string {
	if org.FullPath != "" {
		return org.FullPath
	}
	return org.Slug
}

func nonNilStringSlice(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

func cloneOrg(org Organization) Organization {
	org.FullPath = orgFullPath(org)
	org.PinnedRepoIDs = nonNilStringSlice(org.PinnedRepoIDs)
	org.AncestorIDs = nonNilStringSlice(org.AncestorIDs)
	org.Settings = cloneSettingsMap(org.Settings)
	return org
}

func (s *MemoryStore) CreateOrganization(_ context.Context, org Organization) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	org = cloneOrg(org)
	if org.IsPersonal && (org.ParentID != "" || org.Depth != 0 || len(org.AncestorIDs) > 0) {
		return ErrPersonalOrgProtected
	}
	for tk, existing := range s.organizations {
		if tk.tenantID == org.TenantID && strings.EqualFold(orgFullPath(existing), org.FullPath) {
			return ErrConflict
		}
	}
	s.organizations[tenantKey{org.TenantID, org.ID}] = org
	delete(s.orgRedirectAliases, tenantKey{org.TenantID, strings.ToLower(org.FullPath)})
	return nil
}

func (s *MemoryStore) CreateOrganizationWithOwner(_ context.Context, org Organization, owner OrgMembership) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	org = cloneOrg(org)
	if org.IsPersonal && (org.ParentID != "" || org.Depth != 0 || len(org.AncestorIDs) > 0) {
		return ErrPersonalOrgProtected
	}
	for tk, existing := range s.organizations {
		if tk.tenantID == org.TenantID && strings.EqualFold(orgFullPath(existing), org.FullPath) {
			return ErrConflict
		}
	}
	s.organizations[tenantKey{org.TenantID, org.ID}] = org
	s.orgMemberships[tenantKey{owner.TenantID, owner.OrgID + ":" + owner.PrincipalID}] = owner
	delete(s.orgRedirectAliases, tenantKey{org.TenantID, strings.ToLower(org.FullPath)})
	return nil
}

func (s *MemoryStore) DeleteOrganization(ctx context.Context, tenantID, orgID string) error {
	_, err := s.DeleteOrganizationCascade(ctx, tenantID, orgID)
	return err
}

func (s *MemoryStore) DeleteOrganizationCascade(_ context.Context, tenantID, orgID string) ([]Organization, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tk := tenantKey{tenantID, orgID}
	rootOrg, ok := s.organizations[tk]
	if !ok {
		return nil, ErrNotFound
	}
	affected := []Organization{cloneOrg(rootOrg)}
	deletedIDs := map[string]struct{}{orgID: {}}
	for k, candidate := range s.organizations {
		if k.tenantID == tenantID && candidate.ID != orgID && slices.Contains(candidate.AncestorIDs, orgID) {
			affected = append(affected, cloneOrg(candidate))
			deletedIDs[candidate.ID] = struct{}{}
		}
	}
	sort.Slice(affected, func(i, j int) bool {
		if affected[i].Depth != affected[j].Depth {
			return affected[i].Depth < affected[j].Depth
		}
		return affected[i].FullPath < affected[j].FullPath
	})

	for delID := range deletedIDs {
		delete(s.organizations, tenantKey{tenantID, delID})
	}
	for k, m := range s.orgMemberships {
		if k.tenantID == tenantID {
			if _, del := deletedIDs[m.OrgID]; del {
				delete(s.orgMemberships, k)
			}
		}
	}
	deletedTeams := make(map[string]struct{})
	for k, t := range s.orgTeams {
		if k.tenantID == tenantID {
			if _, del := deletedIDs[t.OrgID]; del {
				deletedTeams[t.ID] = struct{}{}
				delete(s.orgTeams, k)
			}
		}
	}
	for k, tm := range s.orgTeamMembers {
		if k.tenantID == tenantID {
			if _, del := deletedTeams[tm.TeamID]; del {
				delete(s.orgTeamMembers, k)
			}
		}
	}
	for k, b := range s.teamRoleBindings {
		if k.tenantID != tenantID {
			continue
		}
		if _, del := deletedTeams[b.TeamID]; del {
			delete(s.teamRoleBindings, k)
			continue
		}
		if b.TargetType == TeamTargetTypeOrg {
			if _, del := deletedIDs[b.TargetID]; del {
				delete(s.teamRoleBindings, k)
			}
		}
	}
	for k, inv := range s.orgInvitations {
		if k.tenantID == tenantID {
			if _, del := deletedIDs[inv.OrgID]; del {
				delete(s.orgInvitations, k)
			}
		}
	}
	for k, alias := range s.orgRedirectAliases {
		if k.tenantID == tenantID {
			if _, del := deletedIDs[alias.OrgID]; del {
				delete(s.orgRedirectAliases, k)
			}
		}
	}
	return affected, nil
}

func (s *MemoryStore) GetOrganizationBySlug(_ context.Context, tenantID, slug string) (Organization, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for tk, org := range s.organizations {
		if tk.tenantID == tenantID && strings.EqualFold(orgFullPath(org), slug) {
			return cloneOrg(org), nil
		}
	}
	for tk, org := range s.organizations {
		if tk.tenantID == tenantID && org.ParentID == "" && strings.EqualFold(org.Slug, slug) {
			return cloneOrg(org), nil
		}
	}
	return Organization{}, ErrNotFound
}

func (s *MemoryStore) GetOrganizationByFullPath(_ context.Context, tenantID, fullPath string) (Organization, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for tk, org := range s.organizations {
		if tk.tenantID == tenantID && strings.EqualFold(orgFullPath(org), fullPath) {
			return cloneOrg(org), nil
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
	return cloneOrg(org), nil
}

func (s *MemoryStore) ListChildOrganizations(_ context.Context, tenantID, parentID string) ([]Organization, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []Organization
	for tk, org := range s.organizations {
		if tk.tenantID == tenantID && org.ParentID == parentID {
			out = append(out, cloneOrg(org))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].FullPath < out[j].FullPath })
	return out, nil
}

func (s *MemoryStore) ListDescendantOrganizations(_ context.Context, tenantID, orgID string) ([]Organization, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []Organization
	for tk, org := range s.organizations {
		if tk.tenantID == tenantID && slices.Contains(org.AncestorIDs, orgID) {
			out = append(out, cloneOrg(org))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Depth != out[j].Depth {
			return out[i].Depth < out[j].Depth
		}
		return out[i].FullPath < out[j].FullPath
	})
	return out, nil
}

func (s *MemoryStore) ListPublicOrganizations(_ context.Context, tenantID string, limit int) ([]Organization, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Organization, 0)
	for tk, org := range s.organizations {
		if tk.tenantID != tenantID || org.IsPersonal {
			continue
		}
		out = append(out, cloneOrg(org))
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].UpdatedAt.After(out[j].UpdatedAt)
		}
		return out[i].FullPath < out[j].FullPath
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (s *MemoryStore) ListPublicUsers(_ context.Context, tenantID string, limit int) ([]PublicUserSummary, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	type userRow struct {
		summary   PublicUserSummary
		updatedAt time.Time
	}
	rows := make([]userRow, 0)
	for tk, p := range s.principals {
		if tk.tenantID != tenantID || !p.Active {
			continue
		}
		displayName := p.Username
		bio := ""
		avatarURL := ""
		updatedAt := p.UpdatedAt
		if prof, ok := s.userProfiles[tenantKey{tenantID, p.ID}]; ok {
			if strings.TrimSpace(prof.DisplayName) != "" {
				displayName = prof.DisplayName
			}
			bio = prof.Bio
			avatarURL = prof.AvatarURL
			if prof.UpdatedAt.After(updatedAt) {
				updatedAt = prof.UpdatedAt
			}
		}
		rows = append(rows, userRow{
			summary: PublicUserSummary{
				Username:    p.Username,
				DisplayName: displayName,
				Bio:         bio,
				AvatarURL:   avatarURL,
			},
			updatedAt: updatedAt,
		})
	}
	sort.Slice(rows, func(i, j int) bool {
		if !rows[i].updatedAt.Equal(rows[j].updatedAt) {
			return rows[i].updatedAt.After(rows[j].updatedAt)
		}
		return rows[i].summary.Username < rows[j].summary.Username
	})
	if limit > 0 && len(rows) > limit {
		rows = rows[:limit]
	}
	out := make([]PublicUserSummary, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.summary)
	}
	return out, nil
}

func (s *MemoryStore) UpdateOrganization(_ context.Context, org Organization) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tk := tenantKey{org.TenantID, org.ID}
	if _, ok := s.organizations[tk]; !ok {
		return ErrNotFound
	}
	org = cloneOrg(org)
	for k, existing := range s.organizations {
		if k.tenantID == org.TenantID && existing.ID != org.ID && strings.EqualFold(orgFullPath(existing), org.FullPath) {
			return ErrConflict
		}
	}
	s.organizations[tk] = org
	return nil
}

func (s *MemoryStore) MoveOrganizationAtomic(
	_ context.Context,
	tenantID, orgID, newParentID, newSlug string,
	maxDepth int,
	now time.Time,
) (Organization, []Organization, []OrgRedirectAlias, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	org, ok := s.organizations[tenantKey{tenantID, orgID}]
	if !ok {
		return Organization{}, nil, nil, ErrNotFound
	}
	org = cloneOrg(org)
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
		parent, pOK := s.organizations[tenantKey{tenantID, newParentID}]
		if !pOK {
			return Organization{}, nil, nil, ErrNotFound
		}
		parent = cloneOrg(parent)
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

	slug := org.Slug
	if newSlug != "" {
		slug = newSlug
	}
	newFullPath := slug
	if parentPath != "" {
		newFullPath = parentPath + "/" + slug
	}

	// Collect descendants and check depth overflow.
	var descendants []Organization
	movingIDs := map[string]struct{}{org.ID: {}}
	maxDescOffset := 0
	for k, candidate := range s.organizations {
		if k.tenantID == tenantID && slices.Contains(candidate.AncestorIDs, org.ID) {
			c := cloneOrg(candidate)
			if offset := c.Depth - org.Depth; offset > maxDescOffset {
				maxDescOffset = offset
			}
			descendants = append(descendants, c)
			movingIDs[c.ID] = struct{}{}
		}
	}
	if newDepth+maxDescOffset > maxDepth {
		return Organization{}, nil, nil, ErrMaxDepthExceeded
	}

	// Prepare updated root + descendants and verify path uniqueness.
	oldRootPath := org.FullPath
	depthDelta := newDepth - org.Depth
	updatedRoot := org
	updatedRoot.ParentID = newParentID
	updatedRoot.Slug = slug
	updatedRoot.Depth = newDepth
	updatedRoot.FullPath = newFullPath
	updatedRoot.AncestorIDs = newAncestors
	updatedRoot.UpdatedAt = now.UTC()

	updatedDesc := make([]Organization, 0, len(descendants))
	newPaths := map[string]string{strings.ToLower(updatedRoot.FullPath): updatedRoot.ID}

	for _, d := range descendants {
		suffix := strings.TrimPrefix(d.FullPath, oldRootPath+"/")
		dNewPath := newFullPath + "/" + suffix
		idx := slices.Index(d.AncestorIDs, org.ID)
		var dAnc []string
		dAnc = append(dAnc, newAncestors...)
		if idx >= 0 {
			dAnc = append(dAnc, d.AncestorIDs[idx:]...)
		} else {
			dAnc = append(dAnc, org.ID)
		}
		d.FullPath = dNewPath
		d.Depth += depthDelta
		d.AncestorIDs = dAnc
		d.UpdatedAt = now.UTC()
		updatedDesc = append(updatedDesc, d)
		newPaths[strings.ToLower(d.FullPath)] = d.ID
	}

	for k, existing := range s.organizations {
		if k.tenantID != tenantID {
			continue
		}
		if _, isMoving := movingIDs[existing.ID]; isMoving {
			continue
		}
		if _, collides := newPaths[strings.ToLower(orgFullPath(existing))]; collides {
			return Organization{}, nil, nil, ErrConflict
		}
	}

	// Commit updates and record redirect aliases for changed paths.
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
		s.orgRedirectAliases[tenantKey{tenantID, alias.OldFullPath}] = alias
		aliases = append(aliases, alias)
		delete(s.orgRedirectAliases, tenantKey{tenantID, strings.ToLower(updatedRoot.FullPath)})
	}
	s.organizations[tenantKey{tenantID, updatedRoot.ID}] = updatedRoot

	for i, d := range updatedDesc {
		oldDPath := descendants[i].FullPath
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
			s.orgRedirectAliases[tenantKey{tenantID, alias.OldFullPath}] = alias
			aliases = append(aliases, alias)
			delete(s.orgRedirectAliases, tenantKey{tenantID, strings.ToLower(d.FullPath)})
		}
		s.organizations[tenantKey{tenantID, d.ID}] = d
	}

	sort.Slice(updatedDesc, func(i, j int) bool {
		if updatedDesc[i].Depth != updatedDesc[j].Depth {
			return updatedDesc[i].Depth < updatedDesc[j].Depth
		}
		return updatedDesc[i].FullPath < updatedDesc[j].FullPath
	})
	return updatedRoot, updatedDesc, aliases, nil
}

func (s *MemoryStore) UpsertOrgRedirectAlias(_ context.Context, alias OrgRedirectAlias) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	alias.OldFullPath = strings.ToLower(strings.TrimSpace(alias.OldFullPath))
	s.orgRedirectAliases[tenantKey{alias.TenantID, alias.OldFullPath}] = alias
	return nil
}

func (s *MemoryStore) GetOrgRedirectAlias(_ context.Context, tenantID, oldFullPath string) (OrgRedirectAlias, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	alias, ok := s.orgRedirectAliases[tenantKey{tenantID, strings.ToLower(strings.TrimSpace(oldFullPath))}]
	if !ok {
		return OrgRedirectAlias{}, ErrNotFound
	}
	return alias, nil
}

func (s *MemoryStore) DeleteOrgRedirectAliasByPath(_ context.Context, tenantID, oldFullPath string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.orgRedirectAliases, tenantKey{tenantID, strings.ToLower(strings.TrimSpace(oldFullPath))})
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

func (s *MemoryStore) countOrgOwnersLocked(tenantID, orgID string) int {
	owners := 0
	for k, m := range s.orgMemberships {
		if k.tenantID == tenantID && m.OrgID == orgID && m.Role == RoleOwner {
			owners++
		}
	}
	return owners
}

func (s *MemoryStore) UpdateOrgMembershipAtomic(
	_ context.Context,
	tenantID, orgID, principalID string,
	newRole Role,
	visibility *MembershipVisibility,
) (OrgMembership, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tk := tenantKey{tenantID, orgID + ":" + principalID}
	m, ok := s.orgMemberships[tk]
	if !ok {
		return OrgMembership{}, ErrNotFound
	}
	if m.Role == RoleOwner && newRole != RoleOwner {
		if s.countOrgOwnersLocked(tenantID, orgID) <= 1 {
			return OrgMembership{}, ErrLastOwnerProtected
		}
	}
	m.Role = newRole
	if visibility != nil {
		m.Visibility = *visibility
	}
	s.orgMemberships[tk] = m
	return m, nil
}

func (s *MemoryStore) RemoveOrgMembershipAtomic(_ context.Context, tenantID, orgID, principalID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tk := tenantKey{tenantID, orgID + ":" + principalID}
	m, ok := s.orgMemberships[tk]
	if !ok {
		return ErrNotFound
	}
	if m.Role == RoleOwner {
		if s.countOrgOwnersLocked(tenantID, orgID) <= 1 {
			return ErrLastOwnerProtected
		}
	}
	delete(s.orgMemberships, tk)
	return nil
}

func (s *MemoryStore) CreateOrgInvitation(_ context.Context, inv OrgInvitation) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, existing := range s.orgInvitations {
		if k.tenantID == inv.TenantID && existing.TokenHash == inv.TokenHash {
			return ErrConflict
		}
	}
	s.orgInvitations[tenantKey{inv.TenantID, inv.ID}] = inv
	return nil
}

func (s *MemoryStore) GetOrgInvitationByID(_ context.Context, tenantID, inviteID string) (OrgInvitation, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	inv, ok := s.orgInvitations[tenantKey{tenantID, inviteID}]
	if !ok {
		return OrgInvitation{}, ErrNotFound
	}
	return inv, nil
}

func (s *MemoryStore) GetOrgInvitationByTokenHash(_ context.Context, tenantID, tokenHash string) (OrgInvitation, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for k, inv := range s.orgInvitations {
		if k.tenantID == tenantID && inv.TokenHash == tokenHash {
			return inv, nil
		}
	}
	return OrgInvitation{}, ErrNotFound
}

func (s *MemoryStore) ListPendingOrgInvitations(_ context.Context, tenantID, orgID string, now time.Time) ([]OrgInvitation, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []OrgInvitation
	for k, inv := range s.orgInvitations {
		if k.tenantID == tenantID && inv.OrgID == orgID && inv.Status == OrgInvitationStatusPending && now.Before(inv.ExpiresAt) {
			out = append(out, inv)
		}
	}
	return out, nil
}

func (s *MemoryStore) RevokeOrgInvitation(_ context.Context, tenantID, orgID, inviteID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tk := tenantKey{tenantID, inviteID}
	inv, ok := s.orgInvitations[tk]
	if !ok || inv.OrgID != orgID {
		return ErrNotFound
	}
	if inv.Status != OrgInvitationStatusPending {
		return ErrInvitationGone
	}
	inv.Status = OrgInvitationStatusRevoked
	s.orgInvitations[tk] = inv
	return nil
}

func (s *MemoryStore) AcceptOrgInvitationAtomic(
	_ context.Context,
	tenantID, tokenHash, principalID, principalEmail, membershipID string,
	now time.Time,
) (OrgInvitation, OrgMembership, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var foundKey tenantKey
	var inv OrgInvitation
	found := false
	for k, candidate := range s.orgInvitations {
		if k.tenantID == tenantID && candidate.TokenHash == tokenHash {
			foundKey = k
			inv = candidate
			found = true
			break
		}
	}
	if !found {
		return OrgInvitation{}, OrgMembership{}, ErrNotFound
	}
	if inv.Status != OrgInvitationStatusPending {
		return OrgInvitation{}, OrgMembership{}, ErrInvitationGone
	}
	if !now.Before(inv.ExpiresAt) {
		inv.Status = OrgInvitationStatusExpired
		s.orgInvitations[foundKey] = inv
		return OrgInvitation{}, OrgMembership{}, ErrInvitationGone
	}
	if !strings.EqualFold(strings.TrimSpace(principalEmail), strings.TrimSpace(inv.Email)) {
		return OrgInvitation{}, OrgMembership{}, ErrForbidden
	}
	acceptedAt := now.UTC()
	inv.Status = OrgInvitationStatusAccepted
	inv.AcceptedAt = &acceptedAt
	s.orgInvitations[foundKey] = inv

	memKey := tenantKey{tenantID, inv.OrgID + ":" + principalID}
	m := OrgMembership{
		ID:          membershipID,
		TenantID:    tenantID,
		OrgID:       inv.OrgID,
		PrincipalID: principalID,
		Role:        inv.Role,
		Visibility:  MembershipVisibilityPrivate,
		CreatedAt:   acceptedAt,
	}
	if existing, ok := s.orgMemberships[memKey]; ok {
		m.ID = existing.ID
		m.Visibility = existing.Visibility
		m.CreatedAt = existing.CreatedAt
	}
	s.orgMemberships[memKey] = m
	return inv, m, nil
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
	s.orgTeams[tenantKey{team.TenantID, team.ID}] = cloneTeam(team)
	return nil
}

func (s *MemoryStore) UpdateOrgTeam(_ context.Context, team OrgTeam) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tk := tenantKey{team.TenantID, team.ID}
	if _, ok := s.orgTeams[tk]; !ok {
		return ErrNotFound
	}
	s.orgTeams[tk] = cloneTeam(team)
	return nil
}

func (s *MemoryStore) DeleteOrgTeam(_ context.Context, tenantID, orgID, teamID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tk := tenantKey{tenantID, teamID}
	existing, ok := s.orgTeams[tk]
	if !ok || existing.OrgID != orgID {
		return ErrNotFound
	}
	delete(s.orgTeams, tk)
	for mk, tm := range s.orgTeamMembers {
		if mk.tenantID == tenantID && tm.TeamID == teamID {
			delete(s.orgTeamMembers, mk)
		}
	}
	for bk, b := range s.teamRoleBindings {
		if bk.tenantID == tenantID && b.TeamID == teamID {
			delete(s.teamRoleBindings, bk)
		}
	}
	return nil
}

func (s *MemoryStore) GetOrgTeamByID(_ context.Context, tenantID, teamID string) (OrgTeam, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	team, ok := s.orgTeams[tenantKey{tenantID, teamID}]
	if !ok {
		return OrgTeam{}, ErrNotFound
	}
	return cloneTeam(team), nil
}

func (s *MemoryStore) GetOrgTeamBySlug(_ context.Context, tenantID, orgID, slug string) (OrgTeam, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for tk, team := range s.orgTeams {
		if tk.tenantID == tenantID && team.OrgID == orgID && strings.EqualFold(team.Slug, slug) {
			return cloneTeam(team), nil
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
			out = append(out, cloneTeam(team))
		}
	}
	return out, nil
}

func (s *MemoryStore) AddOrgTeamMember(_ context.Context, tm OrgTeamMember) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.TrimSpace(tm.Role) == "" {
		tm.Role = "member"
	}
	tk := tenantKey{tm.TenantID, tm.TeamID + ":" + tm.PrincipalID}
	if existing, exists := s.orgTeamMembers[tk]; exists {
		existing.Role = tm.Role
		s.orgTeamMembers[tk] = existing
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

func (s *MemoryStore) UpsertTeamRoleBinding(_ context.Context, b TeamRoleBinding) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for tk, existing := range s.teamRoleBindings {
		if tk.tenantID == b.TenantID && existing.TeamID == b.TeamID && existing.TargetType == b.TargetType && strings.EqualFold(existing.TargetID, b.TargetID) {
			existing.Role = b.Role
			s.teamRoleBindings[tk] = existing
			return nil
		}
	}
	s.teamRoleBindings[tenantKey{b.TenantID, b.ID}] = b
	return nil
}

func (s *MemoryStore) ListTeamRoleBindings(_ context.Context, tenantID, teamID string) ([]TeamRoleBinding, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []TeamRoleBinding
	for tk, b := range s.teamRoleBindings {
		if tk.tenantID == tenantID && b.TeamID == teamID {
			out = append(out, b)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

func (s *MemoryStore) ListTeamRoleBindingsByRepo(_ context.Context, tenantID, repoID string) ([]TeamRoleBinding, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]TeamRoleBinding, 0)
	for tk, b := range s.teamRoleBindings {
		if tk.tenantID == tenantID && b.TargetType == TeamTargetTypeRepo && strings.EqualFold(b.TargetID, repoID) {
			out = append(out, b)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

func (s *MemoryStore) DeleteTeamRoleBinding(_ context.Context, tenantID, teamID, bindingID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tk := tenantKey{tenantID, bindingID}
	b, ok := s.teamRoleBindings[tk]
	if !ok || b.TeamID != teamID {
		return ErrNotFound
	}
	delete(s.teamRoleBindings, tk)
	return nil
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

// ResolvePrincipalsForRepo computes per-scope effective_org_role (for each ancestor org only),
// repo_role, bounded ancestor-owned team_ids (capped at MaxClaimTeamIDs), actor_kind, and
// audit_view_scopes per ADR-0007 / platform-auth.md §4.10.
func (s *MemoryStore) ResolvePrincipalsForRepo(_ context.Context, tenantID, repoID string, principalIDs []string) ([]string, []ResolvedPrincipalForRepo, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	trimmedRepo := strings.TrimSpace(repoID)
	var directOrg *Organization
	if orgPrefix, ok := extractRepoOrgPath(trimmedRepo); ok {
		if org, found := s.resolveOrgByIDOrPathLocked(tenantID, orgPrefix); found {
			directOrg = &org
		}
	}
	return s.resolvePrincipalsForScopeLocked(tenantID, trimmedRepo, directOrg, principalIDs)
}

// ResolvePrincipalsForOrg resolves per-scope effective_org_role, ancestor-owned team_ids,
// actor_kind, and audit_view_scopes directly for an organization (by ID, slug, or full_path)
// without requiring a repository under that organization.
func (s *MemoryStore) ResolvePrincipalsForOrg(_ context.Context, tenantID, orgID string, principalIDs []string) ([]string, []ResolvedPrincipalForRepo, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var directOrg *Organization
	if org, found := s.resolveOrgByIDOrPathLocked(tenantID, strings.TrimSpace(orgID)); found {
		directOrg = &org
	}
	return s.resolvePrincipalsForScopeLocked(tenantID, "", directOrg, principalIDs)
}

func (s *MemoryStore) resolvePrincipalsForScopeLocked(tenantID, trimmedRepo string, directOrg *Organization, principalIDs []string) ([]string, []ResolvedPrincipalForRepo, error) {
	orgAncestorIDs := []string{}
	ancestorSet := make(map[string]struct{})
	if directOrg != nil {
		orgAncestorIDs = make([]string, 0, len(directOrg.AncestorIDs)+1)
		orgAncestorIDs = append(orgAncestorIDs, directOrg.AncestorIDs...)
		orgAncestorIDs = append(orgAncestorIDs, directOrg.ID)
		for _, id := range orgAncestorIDs {
			ancestorSet[id] = struct{}{}
		}
	}

	out := make([]ResolvedPrincipalForRepo, 0, len(principalIDs))
	for _, rawPID := range principalIDs {
		pid := strings.TrimSpace(rawPID)
		p, exists := s.principals[tenantKey{tenantID, pid}]
		if !exists || !p.Active {
			out = append(out, ResolvedPrincipalForRepo{
				PrincipalID:     pid,
				ActorKind:       inferActorKind(pid, p.ActorKind),
				RepoRole:        RoleNone,
				OrgRoles:        []OrgScopeRole{},
				TeamIDs:         []string{},
				AuditViewScopes: []string{},
			})
			continue
		}

		repoRole := RoleNone
		if trimmedRepo != "" {
			repoRole = s.evaluateProvenanceLocked(tenantID, p.ID, trimmedRepo).EffectiveRole
		}

		memberTeams := make(map[string]OrgTeam)
		for tk, tm := range s.orgTeamMembers {
			if tk.tenantID == tenantID && tm.PrincipalID == p.ID {
				if team, ok := s.orgTeams[tenantKey{tenantID, tm.TeamID}]; ok {
					memberTeams[team.ID] = team
				}
			}
		}

		// Compute effective_org_role(principal, O) for each ancestor org O using ONLY
		// memberships and org-targeted team bindings on O or O's ancestors (never descendants or repo bindings).
		orgRoles := make([]OrgScopeRole, 0, len(orgAncestorIDs))
		for i, scopeOrgID := range orgAncestorIDs {
			allowed := make(map[string]struct{}, i+1)
			for _, ancID := range orgAncestorIDs[:i+1] {
				allowed[ancID] = struct{}{}
			}
			eff := RoleNone
			for ancID := range allowed {
				if mem, ok := s.orgMemberships[tenantKey{tenantID, ancID + ":" + p.ID}]; ok {
					if r, err := ParseRole(string(mem.Role)); err == nil {
						eff = HigherRole(eff, r)
					}
				}
			}
			for tk, b := range s.teamRoleBindings {
				if tk.tenantID != tenantID || b.TargetType != TeamTargetTypeOrg || b.TargetID == "" || b.TargetID == OrgWildcardRepo {
					continue
				}
				team, isMember := memberTeams[b.TeamID]
				if !isMember {
					continue
				}
				if _, teamInScope := allowed[team.OrgID]; !teamInScope {
					continue
				}
				boundOrg, ok := s.resolveOrgByIDOrPathLocked(tenantID, b.TargetID)
				if !ok {
					continue
				}
				if _, boundInScope := allowed[boundOrg.ID]; !boundInScope {
					continue
				}
				if !isOrgWithinHierarchy(boundOrg, team.OrgID) {
					continue
				}
				if r, err := ParseRole(string(b.Role)); err == nil {
					eff = HigherRole(eff, r)
				}
			}
			if eff != RoleNone {
				orgRoles = append(orgRoles, OrgScopeRole{OrgID: scopeOrgID, Role: eff})
			}
		}

		// Ancestor-owned team_ids[] only (teams owned by repo's direct org or its ancestors),
		// sorted deterministically and capped at MaxClaimTeamIDs (128).
		teamIDs := make([]string, 0)
		for _, team := range memberTeams {
			if _, ok := ancestorSet[team.OrgID]; ok {
				teamIDs = append(teamIDs, team.ID)
			}
		}
		sort.Strings(teamIDs)
		truncated := false
		if len(teamIDs) > MaxClaimTeamIDs {
			teamIDs = teamIDs[:MaxClaimTeamIDs]
			truncated = true
		}

		auditScopes := computeAuditViewScopes(orgRoles, repoRole, trimmedRepo, memberTeams, ancestorSet)

		out = append(out, ResolvedPrincipalForRepo{
			PrincipalID:      p.ID,
			ActorKind:        inferActorKind(p.ID, p.ActorKind),
			RepoRole:         repoRole,
			OrgRoles:         orgRoles,
			TeamIDs:          teamIDs,
			TeamIDsTruncated: truncated,
			AuditViewScopes:  auditScopes,
		})
	}

	return orgAncestorIDs, out, nil
}

func computeAuditViewScopes(
	orgRoles []OrgScopeRole,
	repoRole Role,
	repoID string,
	memberTeams map[string]OrgTeam,
	ancestorSet map[string]struct{},
) []string {
	seen := make(map[string]struct{})
	scopes := make([]string, 0)
	addScope := func(s string) {
		if s == "" {
			return
		}
		if _, ok := seen[s]; !ok {
			seen[s] = struct{}{}
			scopes = append(scopes, s)
		}
	}
	for _, or := range orgRoles {
		if or.Role.Satisfies(RoleAdmin) {
			addScope(or.OrgID)
		}
	}
	if repoRole.Satisfies(RoleAdmin) && repoID != "" {
		addScope(repoID)
	}
	for _, team := range memberTeams {
		if _, inAnc := ancestorSet[team.OrgID]; !inAnc {
			continue
		}
		if v, ok := team.Settings["audit_view"].(bool); ok && v {
			addScope(team.OrgID)
		}
	}
	return scopes
}

// ExpandTeamMembers resolves each team reference (team ID or "@org/team-slug") and returns
// its current active members with actor_kind for CODEOWNERS and allowed_team_ids evaluation.
func (s *MemoryStore) ExpandTeamMembers(_ context.Context, tenantID string, teamIDs []string) ([]ExpandedTeam, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]ExpandedTeam, 0, len(teamIDs))
	seenTeams := make(map[string]struct{}, len(teamIDs))
	for _, rawRef := range teamIDs {
		ref := strings.TrimSpace(rawRef)
		if ref == "" {
			continue
		}
		team, found := s.resolveTeamByIDOrSlugLocked(tenantID, ref)
		if !found {
			continue
		}
		if _, dup := seenTeams[team.ID]; dup {
			continue
		}
		seenTeams[team.ID] = struct{}{}

		members := make([]ExpandedTeamMember, 0)
		for tk, tm := range s.orgTeamMembers {
			if tk.tenantID != tenantID || tm.TeamID != team.ID {
				continue
			}
			p, ok := s.principals[tenantKey{tenantID, tm.PrincipalID}]
			if !ok || !p.Active {
				continue
			}
			role := tm.Role
			if role == "" {
				role = "member"
			}
			members = append(members, ExpandedTeamMember{
				PrincipalID: p.ID,
				Username:    p.Username,
				Email:       p.Email,
				ActorKind:   inferActorKind(p.ID, p.ActorKind),
				TeamRole:    role,
			})
		}
		sort.Slice(members, func(i, j int) bool {
			return members[i].PrincipalID < members[j].PrincipalID
		})
		out = append(out, ExpandedTeam{
			TeamID:  team.ID,
			OrgID:   team.OrgID,
			Slug:    team.Slug,
			Members: members,
		})
	}
	return out, nil
}

func (s *MemoryStore) resolveTeamByIDOrSlugLocked(tenantID, ref string) (OrgTeam, bool) {
	if team, ok := s.orgTeams[tenantKey{tenantID, ref}]; ok {
		return team, true
	}
	clean := strings.TrimPrefix(ref, "@")
	if idx := strings.LastIndex(clean, "/"); idx > 0 && idx < len(clean)-1 {
		orgPath := strings.ToLower(strings.TrimSpace(clean[:idx]))
		teamSlug := strings.ToLower(strings.TrimSpace(clean[idx+1:]))
		if org, ok := s.resolveOrgByIDOrPathLocked(tenantID, orgPath); ok {
			for tk, team := range s.orgTeams {
				if tk.tenantID == tenantID && team.OrgID == org.ID && strings.EqualFold(team.Slug, teamSlug) {
					return team, true
				}
			}
		}
	}
	return OrgTeam{}, false
}

// ResolveSigningKeys finds active principals' GPG keys and signing-enabled SSH keys
// matching fingerprint, email, and/or principal_id.
func (s *MemoryStore) ResolveSigningKeys(_ context.Context, tenantID string, req ResolveSigningKeysRequest) ([]ResolvedSigningKey, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	fp := strings.TrimSpace(req.Fingerprint)
	fpUpper := strings.ToUpper(fp)
	email := strings.ToLower(strings.TrimSpace(req.Email))
	pid := strings.TrimSpace(req.PrincipalID)

	keys := make([]ResolvedSigningKey, 0)

	for tk, k := range s.gpgKeys {
		if tk.tenantID != tenantID {
			continue
		}
		if pid != "" && k.PrincipalID != pid {
			continue
		}
		p, ok := s.principals[tenantKey{tenantID, k.PrincipalID}]
		if !ok || !p.Active {
			continue
		}
		if fp != "" && !strings.EqualFold(k.Fingerprint, fpUpper) && !strings.EqualFold(k.KeyID, fpUpper) {
			continue
		}
		if email != "" && !gpgKeyMatchesEmail(k, p, email) {
			continue
		}
		keys = append(keys, ResolvedSigningKey{
			ID:                k.ID,
			Kind:              "gpg",
			PrincipalID:       p.ID,
			ActorKind:         inferActorKind(p.ID, p.ActorKind),
			Fingerprint:       k.Fingerprint,
			GPGKeyID:          k.KeyID,
			Algorithm:         k.Algorithm,
			Emails:            append([]string(nil), k.Emails...),
			PublicKeyMaterial: k.ArmoredKey,
			KeyRevEpoch:       p.RevEpoch,
			CreatedAt:         k.CreatedAt,
		})
	}

	for tk, k := range s.sshKeys {
		if tk.tenantID != tenantID || !k.SigningEnabled {
			continue
		}
		if pid != "" && k.PrincipalID != pid {
			continue
		}
		p, ok := s.principals[tenantKey{tenantID, k.PrincipalID}]
		if !ok || !p.Active {
			continue
		}
		if fp != "" && k.Fingerprint != fp {
			continue
		}
		if email != "" && !strings.EqualFold(p.Email, email) {
			continue
		}
		var emails []string
		if p.Email != "" {
			emails = []string{p.Email}
		}
		keys = append(keys, ResolvedSigningKey{
			ID:                k.ID,
			Kind:              "ssh",
			PrincipalID:       p.ID,
			ActorKind:         inferActorKind(p.ID, p.ActorKind),
			Fingerprint:       k.Fingerprint,
			Algorithm:         k.Algorithm,
			Emails:            emails,
			PublicKeyMaterial: k.PublicKeyMaterial,
			KeyRevEpoch:       p.RevEpoch,
			CreatedAt:         k.CreatedAt,
		})
	}

	sort.Slice(keys, func(i, j int) bool {
		if keys[i].Kind != keys[j].Kind {
			return keys[i].Kind < keys[j].Kind
		}
		return keys[i].ID < keys[j].ID
	})
	return keys, nil
}

func gpgKeyMatchesEmail(k GPGPublicKey, p Principal, emailLower string) bool {
	for _, e := range k.Emails {
		if strings.EqualFold(strings.TrimSpace(e), emailLower) {
			return true
		}
	}
	return strings.EqualFold(strings.TrimSpace(p.Email), emailLower)
}
