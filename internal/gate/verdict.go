package gate

import (
	"fmt"
	"slices"
	"strings"

	"stravin.dev/platform/pkg/tenant"
)

// VerdictBinding holds the expected 5-element target context; app_id is verified against policy rules
// to complete the mandatory ADR-0002 6-tuple: (tenant_id, repo_id, tree_oid, commit_oid, policy_version, app_id).
type VerdictBinding struct {
	TenantID      string
	RepoID        string
	TreeOID       string
	CommitOID     string
	PolicyVersion string
}

// IsTrustedRunnerPool reports whether pool is eligible to produce Gate verdicts.
// untrusted-pr pools and empty pools are strictly rejected.
func IsTrustedRunnerPool(pool string) bool {
	switch strings.TrimSpace(pool) {
	case DefaultGatePool, "protected":
		return true
	default:
		return false
	}
}

// NormalizeConclusion enforces the ADR-0002 Run-only INFRA_ERROR security boundary.
// Only verdicts originated by stravin-run (source == "stravin-run" && app_id == "stravin-run")
// may assert INFRA_ERROR to trigger automated non-blame requeue or queue pause.
// External Phase 2 Checks API callers attempting INFRA_ERROR are mapped to non-retrying EXTERNAL_INFRA_ERROR.
func NormalizeConclusion(source, appID string, conclusion VerdictConclusion) VerdictConclusion {
	if conclusion == VerdictInfraError {
		if strings.TrimSpace(source) == RunSourceID && strings.TrimSpace(appID) == RunSourceID {
			return VerdictInfraError
		}
		return VerdictExternalInfraError
	}
	return conclusion
}

// IsRunOriginatedInfraError reports whether v is an authentic Run-originated INFRA_ERROR.
func IsRunOriginatedInfraError(v *GateVerdict) bool {
	return v != nil &&
		v.Conclusion == VerdictInfraError &&
		strings.TrimSpace(v.Source) == RunSourceID &&
		strings.TrimSpace(v.AppID) == RunSourceID
}

// ValidateVerdictBinding enforces ADR-0002 6-tuple verdict binding and runner pool isolation.
func ValidateVerdictBinding(policy *BranchPolicy, expected VerdictBinding, v *GateVerdict) error {
	if policy == nil || v == nil {
		return fmt.Errorf("%w: policy and verdict are required", ErrVerdictRejected)
	}
	if !tenant.Match(expected.TenantID, v.TenantID) {
		return fmt.Errorf("%w: tenant_id mismatch", ErrTenantMismatch)
	}
	if v.RepoID != expected.RepoID {
		return fmt.Errorf("%w: repo_id %q does not match expected %q", ErrVerdictRejected, v.RepoID, expected.RepoID)
	}
	if v.CommitOID == "" || v.CommitOID != expected.CommitOID {
		return fmt.Errorf("%w: commit_oid %q does not match expected %q", ErrVerdictRejected, v.CommitOID, expected.CommitOID)
	}
	if v.TreeOID == "" || v.TreeOID != expected.TreeOID {
		return fmt.Errorf("%w: tree_oid %q does not match expected %q", ErrVerdictRejected, v.TreeOID, expected.TreeOID)
	}
	if v.PolicyVersion == "" || v.PolicyVersion != expected.PolicyVersion {
		return fmt.Errorf("%w: policy_version %q does not match active %q", ErrVerdictRejected, v.PolicyVersion, expected.PolicyVersion)
	}
	if !IsTrustedRunnerPool(v.RunnerPool) {
		return fmt.Errorf("%w: runner_pool %q is not trusted for gate verdicts", ErrVerdictRejected, v.RunnerPool)
	}
	if strings.TrimSpace(v.AppID) == "" {
		return fmt.Errorf("%w: app_id is required", ErrVerdictRejected)
	}
	if !slices.Contains(policy.AllowedAppIDs, v.AppID) {
		return fmt.Errorf("%w: app_id %q is not in policy allowed_app_ids", ErrVerdictRejected, v.AppID)
	}

	// If this check_name is declared in required_checks, verify explicit (check_name, app_id) binding.
	checkDeclared := false
	appMatchesCheck := false
	for _, rc := range policy.RequiredChecks {
		if rc.CheckName == v.CheckName {
			checkDeclared = true
			if rc.AppID == v.AppID {
				appMatchesCheck = true
				break
			}
		}
	}
	if checkDeclared && !appMatchesCheck {
		return fmt.Errorf("%w: check %q rejected for mismatched app_id %q", ErrVerdictRejected, v.CheckName, v.AppID)
	}
	return nil
}
