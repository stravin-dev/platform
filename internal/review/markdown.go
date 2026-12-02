package review

import (
	"bytes"
	"fmt"
	stdhtml "html"
	"net/url"
	"regexp"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

var (
	reCodeLang  = regexp.MustCompile(`^[a-z0-9_+-]{1,32}$`)
	reSafeID    = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
	reMDLink    = regexp.MustCompile(`\[([^\]]+)\]\(([^)\s]+)(?:\s+"([^"]*)")?\)`)
	reMDImage   = regexp.MustCompile(`!\[([^\]]*)\]\(([^)\s]+)(?:\s+"([^"]*)")?\)`)
	reMDBold    = regexp.MustCompile(`\*\*([^*]+)\*\*`)
	reMDItalic  = regexp.MustCompile(`\*([^*]+)\*`)
	reMDStrike  = regexp.MustCompile(`~~([^~]+)~~`)
	reMDCode    = regexp.MustCompile("`([^`]+)`")
	reOrderedLi = regexp.MustCompile(`^\d+\.\s+(.*)$`)
	reAlertType = regexp.MustCompile(`(?i)^\[!(NOTE|TIP|IMPORTANT|WARNING|CAUTION)\]$`)
)

// allowedAlertClasses restricts div class attributes in sanitized HTML to the 5 GFM alert callout types.
var allowedAlertClasses = map[string]bool{
	"markdown-alert markdown-alert-note":      true,
	"markdown-alert markdown-alert-tip":       true,
	"markdown-alert markdown-alert-important": true,
	"markdown-alert markdown-alert-warning":   true,
	"markdown-alert markdown-alert-caution":   true,
}

// allowedHTMLTags defines the strict allowlist of safe structural and inline tags for rendered Markdown.
var allowedHTMLTags = map[string]bool{
	"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"p": true, "br": true, "hr": true, "blockquote": true,
	"pre": true, "code": true,
	"ul": true, "ol": true, "li": true,
	"strong": true, "b": true, "em": true, "i": true, "del": true, "s": true,
	"a": true, "img": true,
	"table": true, "thead": true, "tbody": true, "tr": true, "th": true, "td": true,
	"dl": true, "dt": true, "dd": true,
	"details": true, "summary": true,
	"span": true, "div": true,
}

// dropSubtreeTags lists dangerous elements whose entire subtree must be removed, never unwrapped.
var dropSubtreeTags = map[string]bool{
	"script": true, "style": true, "iframe": true, "object": true, "embed": true,
	"applet": true, "svg": true, "math": true, "form": true, "input": true,
	"button": true, "textarea": true, "select": true, "meta": true, "link": true,
	"base": true, "noscript": true, "template": true, "frame": true, "frameset": true,
}

// RenderSanitizedMarkdown converts README Markdown into strictly allowlisted HTML with zero XSS sinks.
func RenderSanitizedMarkdown(md string) string {
	rawHTML := renderMarkdownBlocks(md)
	return SanitizeHTML(rawHTML)
}

// SanitizeHTML parses HTML using golang.org/x/net/html and emits only strictly allowlisted
// tags and attributes, dropping dangerous subtrees (<script>, <iframe>, <svg>, <style>, etc.),
// stripping all event handlers (on*) and inline styles, and rejecting javascript:/data:/vbscript: URLs.
func SanitizeHTML(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	ctx := &html.Node{
		Type:     html.ElementNode,
		DataAtom: atom.Div,
		Data:     "div",
	}
	nodes, err := html.ParseFragment(strings.NewReader(raw), ctx)
	if err != nil {
		return stdhtml.EscapeString(raw)
	}

	var buf bytes.Buffer
	for _, n := range nodes {
		writeSanitizedNode(&buf, n)
	}
	return strings.TrimSpace(buf.String())
}

func writeSanitizedNode(buf *bytes.Buffer, n *html.Node) {
	switch n.Type {
	case html.TextNode:
		buf.WriteString(stdhtml.EscapeString(n.Data))
	case html.ElementNode:
		tag := strings.ToLower(strings.TrimSpace(n.Data))
		if dropSubtreeTags[tag] {
			return
		}
		if !allowedHTMLTags[tag] {
			// Unwrap unknown non-dangerous tags by rendering their sanitized children only.
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				writeSanitizedNode(buf, c)
			}
			return
		}

		attrs := sanitizeAttributes(tag, n.Attr)
		buf.WriteByte('<')
		buf.WriteString(tag)
		for _, a := range attrs {
			buf.WriteByte(' ')
			buf.WriteString(a.Key)
			buf.WriteString(`="`)
			buf.WriteString(stdhtml.EscapeString(a.Val))
			buf.WriteByte('"')
		}
		if isVoidTag(tag) {
			buf.WriteString(" />")
			return
		}
		buf.WriteByte('>')
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			writeSanitizedNode(buf, c)
		}
		buf.WriteString("</")
		buf.WriteString(tag)
		buf.WriteByte('>')
	case html.DocumentNode:
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			writeSanitizedNode(buf, c)
		}
	default:
		// Drop comments, doctypes, and raw nodes.
	}
}

func isVoidTag(tag string) bool {
	return tag == "br" || tag == "hr" || tag == "img"
}

func sanitizeAttributes(tag string, rawAttrs []html.Attribute) []html.Attribute {
	out := make([]html.Attribute, 0, len(rawAttrs)+1)
	hasHref := false

	for _, a := range rawAttrs {
		if a.Namespace != "" {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(a.Key))
		if strings.HasPrefix(key, "on") || key == "style" || key == "srcdoc" || key == "formaction" {
			continue
		}
		val := strings.TrimSpace(a.Val)

		switch tag {
		case "a":
			switch key {
			case "href":
				if safeHref, ok := sanitizeURL(val, true); ok {
					out = append(out, html.Attribute{Key: "href", Val: safeHref})
					hasHref = true
				}
			case "title":
				if val != "" {
					out = append(out, html.Attribute{Key: "title", Val: val})
				}
			}
		case "img":
			switch key {
			case "src":
				if safeSrc, ok := sanitizeURL(val, false); ok {
					out = append(out, html.Attribute{Key: "src", Val: safeSrc})
				}
			case "alt":
				out = append(out, html.Attribute{Key: "alt", Val: val})
			case "title":
				if val != "" {
					out = append(out, html.Attribute{Key: "title", Val: val})
				}
			}
		case "code":
			if key == "class" && strings.HasPrefix(val, "language-") {
				lang := strings.ToLower(strings.TrimPrefix(val, "language-"))
				if reCodeLang.MatchString(lang) {
					out = append(out, html.Attribute{Key: "class", Val: "language-" + lang})
				}
			}
		case "th", "td":
			if key == "align" {
				switch strings.ToLower(val) {
				case "left", "center", "right":
					out = append(out, html.Attribute{Key: "align", Val: strings.ToLower(val)})
				}
			}
		case "div":
			if key == "class" {
				normalized := strings.ToLower(strings.Join(strings.Fields(val), " "))
				if allowedAlertClasses[normalized] {
					out = append(out, html.Attribute{Key: "class", Val: normalized})
				}
			}
		case "h1", "h2", "h3", "h4", "h5", "h6":
			if key == "id" && reSafeID.MatchString(val) {
				out = append(out, html.Attribute{Key: "id", Val: val})
			}
		}
	}

	if tag == "a" && hasHref {
		out = append(out, html.Attribute{Key: "rel", Val: "noopener noreferrer"})
	}
	return out
}

func sanitizeURL(raw string, allowMailtoAndAnchor bool) (string, bool) {
	// Strip ASCII control characters and whitespace that browsers ignore when parsing URL schemes.
	cleaned := strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, strings.TrimSpace(raw))
	if cleaned == "" {
		return "", false
	}

	if allowMailtoAndAnchor && strings.HasPrefix(cleaned, "#") {
		return cleaned, true
	}

	// Reject protocol-relative URLs (//evil.com).
	if strings.HasPrefix(cleaned, "//") {
		return "", false
	}

	parsed, err := url.Parse(cleaned)
	if err != nil {
		return "", false
	}

	scheme := strings.ToLower(parsed.Scheme)
	switch scheme {
	case "https", "http":
		if parsed.Host == "" {
			return "", false
		}
		return cleaned, true
	case "mailto":
		if !allowMailtoAndAnchor {
			return "", false
		}
		return cleaned, true
	case "":
		// Relative path only; reject if a colon appears before the first slash (obfuscated scheme).
		if idx := strings.IndexByte(cleaned, ':'); idx >= 0 {
			slashIdx := strings.IndexByte(cleaned, '/')
			if slashIdx < 0 || idx < slashIdx {
				return "", false
			}
		}
		return cleaned, true
	default:
		// Explicitly block javascript:, data:, vbscript:, file:, etc.
		return "", false
	}
}

const maxMarkdownBlockquoteDepth = 8

func stripQuotePrefix(line string) string {
	trimmed := strings.TrimLeft(line, " \t")
	if !strings.HasPrefix(trimmed, ">") {
		return line
	}
	after := trimmed[1:]
	return strings.TrimPrefix(after, " ")
}

func renderMarkdownBlocks(md string) string {
	return renderMarkdownBlocksWithDepth(md, 0)
}

func renderMarkdownBlocksWithDepth(md string, depth int) string {
	normalized := strings.ReplaceAll(md, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")

	var out strings.Builder
	var inFence bool
	var fenceLang string
	var fenceLines []string
	var listType string // "ul" or "ol"
	var paraLines []string
	var quoteLines []string

	flushPara := func() {
		if len(paraLines) == 0 {
			return
		}
		joined := strings.Join(paraLines, " ")
		out.WriteString("<p>")
		out.WriteString(renderInlineMarkdown(joined))
		out.WriteString("</p>\n")
		paraLines = nil
	}

	flushQuote := func() {
		if len(quoteLines) == 0 {
			return
		}
		firstIdx := -1
		for i, ql := range quoteLines {
			if strings.TrimSpace(ql) != "" {
				firstIdx = i
				break
			}
		}
		if firstIdx >= 0 {
			if m := reAlertType.FindStringSubmatch(strings.TrimSpace(quoteLines[firstIdx])); m != nil {
				alertType := strings.ToLower(m[1])
				bodyMD := strings.Join(quoteLines[firstIdx+1:], "\n")
				out.WriteString(`<div class="markdown-alert markdown-alert-`)
				out.WriteString(alertType)
				out.WriteString("\">\n")
				if depth < maxMarkdownBlockquoteDepth {
					out.WriteString(renderMarkdownBlocksWithDepth(bodyMD, depth+1))
				}
				out.WriteString("</div>\n")
				quoteLines = nil
				return
			}
		}
		out.WriteString("<blockquote>\n")
		if depth < maxMarkdownBlockquoteDepth {
			out.WriteString(renderMarkdownBlocksWithDepth(strings.Join(quoteLines, "\n"), depth+1))
		} else {
			out.WriteString("<p>")
			out.WriteString(renderInlineMarkdown(strings.Join(quoteLines, " ")))
			out.WriteString("</p>\n")
		}
		out.WriteString("</blockquote>\n")
		quoteLines = nil
	}

	closeList := func() {
		if listType != "" {
			out.WriteString("</")
			out.WriteString(listType)
			out.WriteString(">\n")
			listType = ""
		}
	}

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)

		if inFence {
			if strings.HasPrefix(trimmed, "```") {
				out.WriteString("<pre><code")
				if reCodeLang.MatchString(fenceLang) {
					out.WriteString(` class="language-`)
					out.WriteString(fenceLang)
					out.WriteByte('"')
				}
				out.WriteByte('>')
				out.WriteString(stdhtml.EscapeString(strings.Join(fenceLines, "\n")))
				out.WriteString("</code></pre>\n")
				inFence = false
				fenceLang = ""
				fenceLines = nil
				continue
			}
			fenceLines = append(fenceLines, line)
			continue
		}

		// Blockquote (collect consecutive lines so multi-paragraph quotes and GFM alerts stay grouped)
		if strings.HasPrefix(trimmed, ">") {
			flushPara()
			closeList()
			quoteLines = append(quoteLines, stripQuotePrefix(line))
			continue
		}
		flushQuote()

		if strings.HasPrefix(trimmed, "```") {
			flushPara()
			closeList()
			inFence = true
			fenceLang = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(trimmed, "```")))
			continue
		}

		if trimmed == "" {
			flushPara()
			closeList()
			continue
		}

		// Horizontal rule
		if trimmed == "---" || trimmed == "***" || trimmed == "___" {
			flushPara()
			closeList()
			out.WriteString("<hr />\n")
			continue
		}

		// Headings (# through ######)
		if level, text, ok := parseHeading(trimmed); ok {
			flushPara()
			closeList()
			fmt.Fprintf(&out, "<h%d>%s</h%d>\n", level, renderInlineMarkdown(text), level)
			continue
		}

		// Unordered list item
		if strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* ") {
			flushPara()
			if listType != "ul" {
				closeList()
				out.WriteString("<ul>\n")
				listType = "ul"
			}
			out.WriteString("<li>")
			out.WriteString(renderInlineMarkdown(strings.TrimSpace(trimmed[2:])))
			out.WriteString("</li>\n")
			continue
		}

		// Ordered list item
		if m := reOrderedLi.FindStringSubmatch(trimmed); m != nil {
			flushPara()
			if listType != "ol" {
				closeList()
				out.WriteString("<ol>\n")
				listType = "ol"
			}
			out.WriteString("<li>")
			out.WriteString(renderInlineMarkdown(strings.TrimSpace(m[1])))
			out.WriteString("</li>\n")
			continue
		}

		// If the line starts with raw HTML, flush paragraph and pass directly to SanitizeHTML.
		if strings.HasPrefix(trimmed, "<") {
			flushPara()
			closeList()
			out.WriteString(line)
			out.WriteByte('\n')
			continue
		}

		closeList()
		paraLines = append(paraLines, trimmed)
	}

	if inFence {
		out.WriteString("<pre><code>")
		out.WriteString(stdhtml.EscapeString(strings.Join(fenceLines, "\n")))
		out.WriteString("</code></pre>\n")
	}
	flushQuote()
	flushPara()
	closeList()
	return out.String()
}

func parseHeading(line string) (int, string, bool) {
	level := 0
	for level < len(line) && level < 6 && line[level] == '#' {
		level++
	}
	if level == 0 || level >= len(line) || line[level] != ' ' {
		return 0, "", false
	}
	return level, strings.TrimSpace(line[level+1:]), true
}

func renderInlineMarkdown(text string) string {
	// Extract inline code spans first so markdown syntax inside code is preserved literally.
	var placeholders []string
	replaced := reMDCode.ReplaceAllStringFunc(text, func(match string) string {
		m := reMDCode.FindStringSubmatch(match)
		idx := len(placeholders)
		placeholders = append(placeholders, "<code>"+stdhtml.EscapeString(m[1])+"</code>")
		return fmt.Sprintf("\x00CODE%d\x00", idx)
	})

	// Images before links so ![alt](src) isn't matched as a link.
	replaced = reMDImage.ReplaceAllStringFunc(replaced, func(match string) string {
		m := reMDImage.FindStringSubmatch(match)
		alt := stdhtml.EscapeString(m[1])
		src := stdhtml.EscapeString(m[2])
		if m[3] != "" {
			return fmt.Sprintf(`<img src="%s" alt="%s" title="%s" />`, src, alt, stdhtml.EscapeString(m[3]))
		}
		return fmt.Sprintf(`<img src="%s" alt="%s" />`, src, alt)
	})

	replaced = reMDLink.ReplaceAllStringFunc(replaced, func(match string) string {
		m := reMDLink.FindStringSubmatch(match)
		label := stdhtml.EscapeString(m[1])
		href := stdhtml.EscapeString(m[2])
		if m[3] != "" {
			return fmt.Sprintf(`<a href="%s" title="%s">%s</a>`, href, stdhtml.EscapeString(m[3]), label)
		}
		return fmt.Sprintf(`<a href="%s">%s</a>`, href, label)
	})

	replaced = reMDBold.ReplaceAllString(replaced, "<strong>$1</strong>")
	replaced = reMDItalic.ReplaceAllString(replaced, "<em>$1</em>")
	replaced = reMDStrike.ReplaceAllString(replaced, "<del>$1</del>")

	for i, codeHTML := range placeholders {
		replaced = strings.ReplaceAll(replaced, fmt.Sprintf("\x00CODE%d\x00", i), codeHTML)
	}
	return replaced
}
