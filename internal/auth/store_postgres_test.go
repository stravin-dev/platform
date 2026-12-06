package auth

import (
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestCloneOrgPreservesNonNilEmptySlices(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		pinned    []string
		ancestors []string
		wantPin   int
		wantAnc   int
	}{
		{
			name:      "nil slices become non-nil empty",
			pinned:    nil,
			ancestors: nil,
			wantPin:   0,
			wantAnc:   0,
		},
		{
			name:      "empty non-nil slices stay non-nil empty",
			pinned:    []string{},
			ancestors: []string{},
			wantPin:   0,
			wantAnc:   0,
		},
		{
			name:      "populated slices are copied",
			pinned:    []string{"repo_1"},
			ancestors: []string{"org_root"},
			wantPin:   1,
			wantAnc:   1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			in := Organization{
				ID:            "org_1",
				Slug:          "acme",
				PinnedRepoIDs: tc.pinned,
				AncestorIDs:   tc.ancestors,
			}
			got := cloneOrg(in)

			if got.PinnedRepoIDs == nil {
				t.Fatalf("cloneOrg().PinnedRepoIDs is nil; pgx encodes nil []string as SQL NULL")
			}
			if got.AncestorIDs == nil {
				t.Fatalf("cloneOrg().AncestorIDs is nil; pgx encodes nil []string as SQL NULL")
			}
			if len(got.PinnedRepoIDs) != tc.wantPin {
				t.Fatalf("len(PinnedRepoIDs) = %d, want %d", len(got.PinnedRepoIDs), tc.wantPin)
			}
			if len(got.AncestorIDs) != tc.wantAnc {
				t.Fatalf("len(AncestorIDs) = %d, want %d", len(got.AncestorIDs), tc.wantAnc)
			}

			// Verify pgx encodes normalized slices as non-NULL '{}' rather than SQL NULL.
			m := pgtype.NewMap()
			for field, slice := range map[string][]string{
				"pinned_repo_ids": got.PinnedRepoIDs,
				"ancestor_ids":    got.AncestorIDs,
			} {
				buf, err := m.Encode(pgtype.TextArrayOID, pgtype.TextFormatCode, slice, nil)
				if err != nil {
					t.Fatalf("pgx encode %s failed: %v", field, err)
				}
				if buf == nil {
					t.Fatalf("pgx encoded %s as SQL NULL; want non-NULL text[]", field)
				}
			}
		})
	}
}

func TestNonNilStringSlice(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		in   []string
		want string
	}{
		{name: "nil slice", in: nil, want: "{}"},
		{name: "empty slice", in: []string{}, want: "{}"},
		{name: "populated slice", in: []string{"repo_a", "repo_b"}, want: "{repo_a,repo_b}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			m := pgtype.NewMap()
			got := nonNilStringSlice(tc.in)
			if got == nil {
				t.Fatalf("nonNilStringSlice(%#v) returned nil", tc.in)
			}
			buf, err := m.Encode(pgtype.TextArrayOID, pgtype.TextFormatCode, got, nil)
			if err != nil {
				t.Fatalf("pgx encode failed: %v", err)
			}
			if buf == nil {
				t.Fatalf("pgx encoded %#v as SQL NULL", got)
			}
			if string(buf) != tc.want {
				t.Fatalf("pgx encoded = %q, want %q", string(buf), tc.want)
			}
		})
	}

	// Ensure returned slice is isolated from caller mutation.
	src := []string{"a"}
	cloned := nonNilStringSlice(src)
	src[0] = "mutated"
	if cloned[0] != "a" {
		t.Fatalf("expected isolated copy, got %v", cloned)
	}
}

func TestParseTeamSlugRef(t *testing.T) {
	t.Parallel()

	cases := []struct {
		ref      string
		wantOrg  string
		wantSlug string
		wantOK   bool
	}{
		{"@acme/reviewers", "acme", "reviewers", true},
		{"@Acme/Eng/Core", "acme/eng", "core", true},
		{"acme/platform", "acme", "platform", true},
		{"tm_12345", "", "", false},
		{"@/reviewers", "", "", false},
		{"@acme/", "", "", false},
		{"", "", "", false},
	}

	for _, tc := range cases {
		orgPath, slug, ok := parseTeamSlugRef(tc.ref)
		if ok != tc.wantOK || orgPath != tc.wantOrg || slug != tc.wantSlug {
			t.Fatalf("parseTeamSlugRef(%q) = (%q, %q, %v), want (%q, %q, %v)",
				tc.ref, orgPath, slug, ok, tc.wantOrg, tc.wantSlug, tc.wantOK)
		}
	}
}
