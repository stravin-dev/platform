package auth

import (
	"fmt"
	"strings"
)

// Role defines coarse organization and repository RBAC roles per ADR-0003.
type Role string

const (
	RoleNone       Role = ""
	RoleRead       Role = "read"
	RoleWrite      Role = "write"
	RoleMaintainer Role = "maintainer"
	RoleAdmin      Role = "admin"
	RoleOwner      Role = "owner"
)

// OrgWildcardRepo represents a tenant-wide org role binding applicable to every repo.
const OrgWildcardRepo = "*"

var roleRank = map[Role]int{
	RoleNone:       0,
	RoleRead:       1,
	RoleWrite:      2,
	RoleMaintainer: 3,
	RoleAdmin:      4,
	RoleOwner:      5,
}

// ParseRole validates and normalizes a coarse RBAC role name.
func ParseRole(raw string) (Role, error) {
	r := Role(strings.ToLower(strings.TrimSpace(raw)))
	if _, ok := roleRank[r]; !ok || r == RoleNone {
		return RoleNone, fmt.Errorf("%w: unsupported role %q", ErrInvalidInput, raw)
	}
	return r, nil
}

// Satisfies reports whether r meets or exceeds minimumRole in the role hierarchy.
func (r Role) Satisfies(minimumRole Role) bool {
	if minimumRole == RoleNone {
		return false
	}
	return roleRank[r] >= roleRank[minimumRole]
}

// HigherRole returns the higher-privilege role between a and b.
func HigherRole(a, b Role) Role {
	if roleRank[a] >= roleRank[b] {
		return a
	}
	return b
}

// extractRepoOrgSlug returns the lowercased, trimmed org slug prefix when repoID
// has the form "<orgSlug>/<repoName>" with a non-empty org slug.
func extractRepoOrgSlug(repoID string) (string, bool) {
	orgSlug, _, ok := strings.Cut(strings.TrimSpace(repoID), "/")
	if !ok {
		return "", false
	}
	orgSlug = strings.ToLower(strings.TrimSpace(orgSlug))
	if orgSlug == "" {
		return "", false
	}
	return orgSlug, true
}

// MinimumRoleForAction maps a canonical RBAC action string to the minimum required coarse role.
func MinimumRoleForAction(action string) (Role, error) {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "repo:read", "git:read", "review:read":
		return RoleRead, nil
	case "repo:write", "git:write", "review:write":
		return RoleWrite, nil
	case "repo:maintain", "repo:merge":
		return RoleMaintainer, nil
	case "repo:admin", "admin":
		return RoleAdmin, nil
	case "org:owner", "owner":
		return RoleOwner, nil
	default:
		return RoleNone, fmt.Errorf("%w: unsupported rbac action %q", ErrInvalidInput, action)
	}
}
