package gate

import (
	"errors"
	"testing"
)

func TestValidateVerdictBinding_SixTupleAndPoolIsolation(t *testing.T) {
	policy := &BranchPolicy{
		TenantID:      "acme",
		RepoID:        "monorepo",
		BranchPattern: "main",
		RequiredChecks: []RequiredCheck{
			{CheckName: "go-test", AppID: RunSourceID},
			{CheckName: "ext-lint", AppID: "app_ext_ci"},
		},
		AllowedAppIDs: []string{RunSourceID, "app_ext_ci"},
	}
	if err := NormalizeAndValidatePolicy(policy); err != nil {
		t.Fatalf("NormalizeAndValidatePolicy error: %v", err)
	}

	expected := VerdictBinding{
		TenantID:      "acme",
		RepoID:        "monorepo",
		TreeOID:       "tree_111",
		CommitOID:     "commit_111",
		PolicyVersion: policy.PolicyVersion,
	}

	valid := func() *GateVerdict {
		return &GateVerdict{
			TenantID:      "acme",
			RepoID:        "monorepo",
			TreeOID:       "tree_111",
			CommitOID:     "commit_111",
			PolicyVersion: policy.PolicyVersion,
			AppID:         RunSourceID,
			Source:        RunSourceID,
			RunnerPool:    DefaultGatePool,
			CheckName:     "go-test",
			Conclusion:    VerdictPassed,
		}
	}

	if err := ValidateVerdictBinding(policy, expected, valid()); err != nil {
		t.Fatalf("expected valid 6-tuple verdict to pass, got %v", err)
	}

	cases := []struct {
		name    string
		mutate  func(*GateVerdict)
		wantErr error
	}{
		{
			name:    "mismatched tenant_id",
			mutate:  func(v *GateVerdict) { v.TenantID = "evil-tenant" },
			wantErr: ErrTenantMismatch,
		},
		{
			name:    "mismatched repo_id",
			mutate:  func(v *GateVerdict) { v.RepoID = "other-repo" },
			wantErr: ErrVerdictRejected,
		},
		{
			name:    "mismatched tree_oid",
			mutate:  func(v *GateVerdict) { v.TreeOID = "tree_wrong" },
			wantErr: ErrVerdictRejected,
		},
		{
			name:    "mismatched commit_oid",
			mutate:  func(v *GateVerdict) { v.CommitOID = "commit_stale" },
			wantErr: ErrVerdictRejected,
		},
		{
			name:    "wrong policy_version",
			mutate:  func(v *GateVerdict) { v.PolicyVersion = "pol_old" },
			wantErr: ErrVerdictRejected,
		},
		{
			name:    "mismatched app_id for check",
			mutate:  func(v *GateVerdict) { v.AppID = "app_ext_ci" }, // go-test requires stravin-run
			wantErr: ErrVerdictRejected,
		},
		{
			name:    "unlisted app_id",
			mutate:  func(v *GateVerdict) { v.AppID = "app_unknown" },
			wantErr: ErrVerdictRejected,
		},
		{
			name:    "untrusted-pr runner pool rejected",
			mutate:  func(v *GateVerdict) { v.RunnerPool = UntrustedPRPool },
			wantErr: ErrVerdictRejected,
		},
		{
			name:    "empty runner pool rejected",
			mutate:  func(v *GateVerdict) { v.RunnerPool = "" },
			wantErr: ErrVerdictRejected,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := valid()
			tc.mutate(v)
			err := ValidateVerdictBinding(policy, expected, v)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("expected error %v, got %v", tc.wantErr, err)
			}
		})
	}
}

func TestNormalizeConclusion_RunOnlyInfraErrorBoundary(t *testing.T) {
	if got := NormalizeConclusion(RunSourceID, RunSourceID, VerdictInfraError); got != VerdictInfraError {
		t.Fatalf("expected stravin-run INFRA_ERROR preserved, got %s", got)
	}
	if got := NormalizeConclusion("external-checks-api", "app_buildkite", VerdictInfraError); got != VerdictExternalInfraError {
		t.Fatalf("expected external INFRA_ERROR mapped to EXTERNAL_INFRA_ERROR, got %s", got)
	}
	if got := NormalizeConclusion("external-checks-api", RunSourceID, VerdictInfraError); got != VerdictExternalInfraError {
		t.Fatalf("expected spoofed app_id with non-run source mapped to EXTERNAL_INFRA_ERROR, got %s", got)
	}
	if got := NormalizeConclusion(RunSourceID, "app_buildkite", VerdictInfraError); got != VerdictExternalInfraError {
		t.Fatalf("expected non-run app_id mapped to EXTERNAL_INFRA_ERROR, got %s", got)
	}
	if got := NormalizeConclusion("external-checks-api", "app_buildkite", VerdictPassed); got != VerdictPassed {
		t.Fatalf("expected PASSED unchanged, got %s", got)
	}
}
