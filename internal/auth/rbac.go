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

// roleFromRank maps a numeric monotonic role rank (0..5) back to its canonical Role.
func roleFromRank(rank int) Role {
	switch rank {
	case 1:
		return RoleRead
	case 2:
		return RoleWrite
	case 3:
		return RoleMaintainer
	case 4:
		return RoleAdmin
	case 5:
		return RoleOwner
	default:
		return RoleNone
	}
}

// ParseTeamTargetType validates a cross-cutting team role binding target type ("repo" or "org").
func ParseTeamTargetType(raw string) (TeamTargetType, error) {
	switch TeamTargetType(strings.ToLower(strings.TrimSpace(raw))) {
	case TeamTargetTypeRepo:
		return TeamTargetTypeRepo, nil
	case TeamTargetTypeOrg:
		return TeamTargetTypeOrg, nil
	default:
		return "", fmt.Errorf("%w: target_type must be repo or org", ErrInvalidInput)
	}
}

// extractRepoOrgPath returns the lowercased, trimmed org full_path prefix when target
// has the form "<org_full_path>/<repo_name>" (e.g. "acme/eng/payments/ledger" -> "acme/eng/payments").
func extractRepoOrgPath(target string) (string, bool) {
	trimmed := strings.TrimSpace(target)
	idx := strings.LastIndex(trimmed, "/")
	if idx <= 0 {
		return "", false
	}
	orgPath := strings.ToLower(strings.TrimSpace(trimmed[:idx]))
	if orgPath == "" {
		return "", false
	}
	return orgPath, true
}

// NormalizeOrgPath normalizes a slash-delimited organization path (e.g. "Acme/Eng/Payments" -> "acme/eng/payments")
// and rejects path traversal, empty segments, control characters, or reserved "-" segments.
func NormalizeOrgPath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	trimmed = strings.Trim(trimmed, "/")
	if trimmed == "" {
		return "", fmt.Errorf("%w: organization path is required", ErrInvalidInput)
	}
	if strings.Contains(trimmed, "\\") {
		return "", fmt.Errorf("%w: invalid organization path %q", ErrInvalidInput, raw)
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] < 0x20 || trimmed[i] == 0x7f {
			return "", fmt.Errorf("%w: invalid control character in organization path", ErrInvalidInput)
		}
	}
	parts := strings.Split(trimmed, "/")
	if len(parts) > MaxConfigurableOrgDepth+1 {
		return "", fmt.Errorf("%w: organization path exceeds maximum nesting depth", ErrMaxDepthExceeded)
	}
	clean := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "" || p == "." || p == ".." || p == "-" {
			return "", fmt.Errorf("%w: invalid organization path segment %q", ErrInvalidInput, p)
		}
		seg, err := validateSlug("org slug", p)
		if err != nil {
			return "", err
		}
		clean = append(clean, seg)
	}
	return strings.Join(clean, "/"), nil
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

// ParseActorKind validates and normalizes a principal actor kind.
// An empty string defaults to ActorKindHuman.
func ParseActorKind(raw string) (ActorKind, error) {
	switch ActorKind(strings.ToLower(strings.TrimSpace(raw))) {
	case "", ActorKindHuman:
		return ActorKindHuman, nil
	case ActorKindAgent:
		return ActorKindAgent, nil
	case ActorKindApp:
		return ActorKindApp, nil
	case ActorKindService:
		return ActorKindService, nil
	default:
		return "", fmt.Errorf("%w: unsupported actor_kind %q", ErrInvalidInput, raw)
	}
}

// inferActorKind returns the normalized ActorKind for a principal, falling back to
// canonical ID prefixes (agt_, app_, svc_) when kind is unset.
func inferActorKind(principalID string, kind ActorKind) ActorKind {
	if parsed, err := ParseActorKind(string(kind)); err == nil && kind != "" {
		return parsed
	}
	switch {
	case strings.HasPrefix(principalID, "agt_"):
		return ActorKindAgent
	case strings.HasPrefix(principalID, "app_"):
		return ActorKindApp
	case strings.HasPrefix(principalID, "svc_"):
		return ActorKindService
	default:
		return ActorKindHuman
	}
}

func principalIDPrefix(kind ActorKind) string {
	switch kind {
	case ActorKindAgent:
		return "agt_"
	case ActorKindApp:
		return "app_"
	case ActorKindService:
		return "svc_"
	default:
		return "usr_"
	}
}
