package gate

import (
	"errors"
	"strings"
	"testing"
)

func TestWildmatch(t *testing.T) {
	t.Parallel()

	cases := []struct {
		pattern string
		text    string
		want    bool
	}{
		{"refs/heads/main", "refs/heads/main", true},
		{"refs/heads/main", "refs/heads/dev", false},
		{"refs/heads/release/*", "refs/heads/release/v1", true},
		{"refs/heads/release/*", "refs/heads/release/v1/hotfix", false},
		{"refs/heads/release/**", "refs/heads/release/v1/hotfix", true},
		{"refs/heads/**/main", "refs/heads/main", true},
		{"refs/heads/**/main", "refs/heads/team/a/main", true},
		{"refs/heads/v?.0", "refs/heads/v1.0", true},
		{"refs/heads/v?.0", "refs/heads/v10.0", false},
		{"refs/heads/v?.0", "refs/heads/v/.0", false},
		{"refs/heads/v[0-9].*", "refs/heads/v3.2", true},
		{"refs/heads/v[!0-9].*", "refs/heads/v3.2", false},
		{"refs/heads/v[!0-9].*", "refs/heads/va.2", true},
		{"eng/*", "eng/payments", true},
		{"eng/*", "eng/payments/api", false},
		{"eng/**", "eng/payments/api", true},
	}

	for _, tc := range cases {
		if got := Wildmatch(tc.pattern, tc.text); got != tc.want {
			t.Errorf("Wildmatch(%q, %q) = %v, want %v", tc.pattern, tc.text, got, tc.want)
		}
	}
}

func TestValidateWildmatchPattern(t *testing.T) {
	t.Parallel()

	invalid := []string{
		"",
		"refs/heads/bad[abc",
		`refs/heads/trailing\`,
		"refs/heads/line\nbreak",
		strings.Repeat("a", maxWildmatchPatternLen+1),
	}
	for _, pat := range invalid {
		if err := ValidateWildmatchPattern(pat); !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("ValidateWildmatchPattern(%q) err = %v, want ErrInvalidArgument", pat, err)
		}
	}
}

func TestNormalizeRefPattern(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		cat     RulesetCategory
		raw     string
		want    string
		wantErr bool
	}{
		{"branch short form", RulesetCategoryBranch, "main", "refs/heads/main", false},
		{"branch glob", RulesetCategoryBranch, "release/*", "refs/heads/release/*", false},
		{"branch qualified", RulesetCategoryBranch, "refs/heads/release/**", "refs/heads/release/**", false},
		{"branch default selector", RulesetCategoryBranch, "~DEFAULT_BRANCH", "~DEFAULT_BRANCH", false},
		{"branch all selector", RulesetCategoryBranch, "~ALL", "~ALL", false},
		{"branch rejects tags", RulesetCategoryBranch, "refs/tags/v1", "", true},
		{"branch rejects dotdot", RulesetCategoryBranch, "release/../*", "", true},
		{"tag short form", RulesetCategoryTag, "v*", "refs/tags/v*", false},
		{"tag rejects default branch", RulesetCategoryTag, "~DEFAULT_BRANCH", "", true},
		{"tag rejects heads", RulesetCategoryTag, "refs/heads/main", "", true},
		{"push rejects patterns", RulesetCategoryPush, "main", "", true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := NormalizeRefPattern(tc.cat, tc.raw)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("NormalizeRefPattern(%q, %q) = %q, want error", tc.cat, tc.raw, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("NormalizeRefPattern(%q, %q) unexpected err: %v", tc.cat, tc.raw, err)
			}
			if got != tc.want {
				t.Fatalf("NormalizeRefPattern(%q, %q) = %q, want %q", tc.cat, tc.raw, got, tc.want)
			}
		})
	}
}

func TestRelativeRepoPath(t *testing.T) {
	t.Parallel()

	cases := []struct {
		org  string
		repo string
		want string
		ok   bool
	}{
		{"acme", "acme/eng/payments", "eng/payments", true},
		{"acme/eng", "acme/eng/payments", "payments", true},
		{"acme/sec", "acme/eng/payments", "", false},
		{"", "acme/eng/payments", "acme/eng/payments", true},
	}
	for _, tc := range cases {
		got, ok := RelativeRepoPath(tc.org, tc.repo)
		if ok != tc.ok || got != tc.want {
			t.Errorf("RelativeRepoPath(%q, %q) = (%q, %v), want (%q, %v)", tc.org, tc.repo, got, ok, tc.want, tc.ok)
		}
	}
}
