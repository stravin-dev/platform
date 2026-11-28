package review

import (
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestNonNilStringSliceForRepositoryTopics(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		in   []string
		want string
	}{
		{name: "nil topics", in: nil, want: "{}"},
		{name: "empty topics", in: []string{}, want: "{}"},
		{name: "populated topics", in: []string{"git", "stravin"}, want: "{git,stravin}"},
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
}
