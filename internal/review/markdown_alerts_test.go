package review

import (
	"strings"
	"testing"
)

func TestRenderSanitizedMarkdown_GitHubAlerts(t *testing.T) {
	cases := []struct {
		name      string
		input     string
		wantClass string
		wantBody  string
	}{
		{
			name:      "NOTE uppercase",
			input:     "> [!NOTE]\n> Useful info for users.",
			wantClass: `class="markdown-alert markdown-alert-note"`,
			wantBody:  "<p>Useful info for users.</p>",
		},
		{
			name:      "TIP lowercase",
			input:     "> [!tip]\n> Helpful advice with **bold** and `code`.",
			wantClass: `class="markdown-alert markdown-alert-tip"`,
			wantBody:  "<p>Helpful advice with <strong>bold</strong> and <code>code</code>.</p>",
		},
		{
			name:      "IMPORTANT mixed case multi-paragraph",
			input:     "> [!ImPoRtAnT]\n> First paragraph.\n>\n> Second paragraph.",
			wantClass: `class="markdown-alert markdown-alert-important"`,
			wantBody:  "<p>First paragraph.</p>\n<p>Second paragraph.</p>",
		},
		{
			name:      "WARNING",
			input:     "> [!WARNING]\n> Urgent attention needed.",
			wantClass: `class="markdown-alert markdown-alert-warning"`,
			wantBody:  "<p>Urgent attention needed.</p>",
		},
		{
			name:      "CAUTION",
			input:     "> [!CAUTION]\n> Destructive action ahead.",
			wantClass: `class="markdown-alert markdown-alert-caution"`,
			wantBody:  "<p>Destructive action ahead.</p>",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := RenderSanitizedMarkdown(tc.input)
			if !strings.Contains(got, tc.wantClass) {
				t.Fatalf("expected alert class %q in %q", tc.wantClass, got)
			}
			if !strings.Contains(got, tc.wantBody) {
				t.Fatalf("expected body %q in %q", tc.wantBody, got)
			}
			if strings.Contains(got, "<blockquote") {
				t.Fatalf("expected alert not to render as blockquote, got %q", got)
			}
		})
	}
}

func TestRenderSanitizedMarkdown_NormalAndUnknownBlockquotesUnchanged(t *testing.T) {
	md := "> Regular quote line 1\n> Regular quote line 2\n\n> [!UNKNOWN]\n> Remains blockquote."
	got := RenderSanitizedMarkdown(md)

	if strings.Contains(got, "markdown-alert") {
		t.Fatalf("unexpected alert class in normal/unknown blockquote: %q", got)
	}
	if strings.Count(got, "<blockquote>") != 2 {
		t.Fatalf("expected 2 blockquotes, got %q", got)
	}
	if !strings.Contains(got, "[!UNKNOWN]") {
		t.Fatalf("expected unknown marker preserved, got %q", got)
	}
}

func TestSanitizeHTML_AlertClassAllowlistAndXSSSafety(t *testing.T) {
	md := strings.Join([]string{
		"> [!CAUTION]",
		"> <script>alert(1)</script><img src=x onerror=alert(2)>",
		"> [bad](javascript:alert(3)) Safe body",
	}, "\n")
	got := RenderSanitizedMarkdown(md)

	if !strings.Contains(got, `class="markdown-alert markdown-alert-caution"`) {
		t.Fatalf("expected caution alert wrapper, got %q", got)
	}
	for _, forbidden := range []string{"<script", "onerror", "javascript:"} {
		if strings.Contains(strings.ToLower(got), forbidden) {
			t.Fatalf("XSS vector %q survived alert sanitization: %q", forbidden, got)
		}
	}

	// Arbitrary div classes must still be stripped.
	arbitrary := SanitizeHTML(`<div class="evil-class markdown-alert-note"><p>hi</p></div>`)
	if strings.Contains(arbitrary, "evil-class") || strings.Contains(arbitrary, "class=") {
		t.Fatalf("expected arbitrary div class stripped, got %q", arbitrary)
	}
}
