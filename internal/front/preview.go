package front

import (
	"bytes"
	"html"
	"io"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Preview limits for the webmail attachment viewer. Images are capped
// lower than text because they are decoded by the browser.
const (
	maxPreviewImageBytes = 10 << 20
	maxPreviewTextBytes  = 8 << 20
)

// previewLimit reports the size limit for previewing an attachment.
// A false result means the type is never previewable (download only).
func previewLimit(name, ctype string) (int64, bool) {
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(name)))
	switch strings.ToLower(strings.TrimSpace(ctype)) {
	case "image/png", "image/jpeg", "image/svg+xml":
		return maxPreviewImageBytes, true
	case "text/plain", "text/markdown", "text/x-markdown":
		return maxPreviewTextBytes, true
	}
	switch ext {
	case ".png", ".jpg", ".jpeg", ".svg":
		return maxPreviewImageBytes, true
	case ".md", ".txt":
		return maxPreviewTextBytes, true
	}
	return 0, false
}

// previewKind reports whether an attachment can be previewed and in which
// mode ("image" or "text"). An empty result means download only: either
// an unsupported type or a file above its preview limit.
func previewKind(name, ctype string, size int64) string {
	limit, ok := previewLimit(name, ctype)
	if !ok || size > limit {
		return ""
	}
	if limit == maxPreviewImageBytes {
		return "image"
	}
	return "text"
}

func isMarkdownAttachment(name, ctype string) bool {
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(name)))
	if ext == ".md" {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(ctype)) {
	case "text/markdown", "text/x-markdown":
		return true
	}
	return false
}

// attachmentExt returns a short uppercase-friendly extension label for
// the attachment chip ("PNG", "MD"); the CSS uppercases it.
func attachmentExt(name string) string {
	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(strings.TrimSpace(name))), ".")
	if len(ext) > 4 {
		ext = ext[:4]
	}
	if ext == "" {
		return "file"
	}
	return ext
}

// attachmentText decodes the attachment payload into UTF-8 text using the
// declared character set, so a windows-1251 .txt file stays readable.
func attachmentText(att emailAttachment) string {
	data := att.Data
	if cs := strings.TrimSpace(att.Charset); cs != "" && !strings.EqualFold(cs, "utf-8") && !strings.EqualFold(cs, "utf8") {
		if r, err := charsetReader(cs, bytes.NewReader(data)); err == nil {
			if out, rerr := io.ReadAll(io.LimitReader(r, maxPreviewTextBytes+1)); rerr == nil {
				data = out
			}
		}
	}
	if !utf8.Valid(data) {
		data = bytes.ToValidUTF8(data, nil)
	}
	return string(data)
}

var mdInlineRe = regexp.MustCompile("`[^`]+`|\\*\\*[^*]+\\*\\*|\\*[^*\\s][^*]*\\*|\\[[^\\]]+\\]\\([^)\\s]+\\)")

var mdLinkRe = regexp.MustCompile(`^\[([^\]]+)\]\(([^)\s]+)\)$`)

// mdInline renders inline Markdown spans over an already HTML-escaped
// source. Every emitted piece is escaped first, so the generated markup
// contains only the tags produced here.
func mdInline(s string) string {
	var b strings.Builder
	last := 0
	for _, loc := range mdInlineRe.FindAllStringIndex(s, -1) {
		b.WriteString(html.EscapeString(s[last:loc[0]]))
		tok := s[loc[0]:loc[1]]
		last = loc[1]
		switch {
		case strings.HasPrefix(tok, "`"):
			b.WriteString("<code>" + html.EscapeString(strings.Trim(tok, "`")) + "</code>")
		case strings.HasPrefix(tok, "**"):
			b.WriteString("<b>" + html.EscapeString(strings.Trim(tok, "*")) + "</b>")
		case strings.HasPrefix(tok, "*"):
			b.WriteString("<i>" + html.EscapeString(strings.Trim(tok, "*")) + "</i>")
		case strings.HasPrefix(tok, "["):
			m := mdLinkRe.FindStringSubmatch(tok)
			if m != nil && safePreviewLink(m[2]) {
				b.WriteString(`<a href="` + html.EscapeString(m[2]) + `" rel="noopener noreferrer">` + html.EscapeString(m[1]) + `</a>`)
			} else {
				b.WriteString(html.EscapeString(tok))
			}
		default:
			b.WriteString(html.EscapeString(tok))
		}
	}
	b.WriteString(html.EscapeString(s[last:]))
	return b.String()
}

// safePreviewLink accepts only schemes that cannot execute code or leak
// session data; the page CSP additionally blocks remote loads.
func safePreviewLink(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "mailto":
		return true
	}
	return false
}

// renderMarkdown converts a Markdown attachment into a small, safe HTML
// subset for the preview page. It is a deliberate subset: headings,
// paragraphs, lists, blockquotes, fenced code, horizontal rules and the
// inline spans handled by mdInline. Unknown syntax is shown as plain text.
func renderMarkdown(src string) string {
	src = strings.ReplaceAll(src, "\r\n", "\n")
	lines := strings.Split(src, "\n")
	var b strings.Builder
	var para, list, quote []string
	listTag := ""
	flushPara := func() {
		if len(para) == 0 {
			return
		}
		b.WriteString("<p>" + joinInline(para) + "</p>")
		para = para[:0]
	}
	flushList := func() {
		if len(list) == 0 {
			return
		}
		b.WriteString("<" + listTag + ">")
		for _, it := range list {
			b.WriteString("<li>" + mdInline(it) + "</li>")
		}
		b.WriteString("</" + listTag + ">")
		list = list[:0]
		listTag = ""
	}
	flushQuote := func() {
		if len(quote) == 0 {
			return
		}
		b.WriteString("<blockquote><p>" + joinInline(quote) + "</p></blockquote>")
		quote = quote[:0]
	}
	inFence := false
	var fence []string
	for _, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			if inFence {
				b.WriteString("<pre><code>" + html.EscapeString(strings.Join(fence, "\n")) + "</code></pre>")
				fence = fence[:0]
				inFence = false
				continue
			}
			flushPara()
			flushList()
			flushQuote()
			inFence = true
			continue
		}
		if inFence {
			fence = append(fence, line)
			continue
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			flushPara()
			flushList()
			flushQuote()
			continue
		}
		if isHRule(trimmed) {
			flushPara()
			flushList()
			flushQuote()
			b.WriteString("<hr>")
			continue
		}
		if strings.HasPrefix(line, "#") {
			m := mdHeadingRe.FindStringSubmatch(line)
			if m != nil {
				flushPara()
				flushList()
				flushQuote()
				level := len(m[1])
				if level > 3 {
					level = 3
				}
				b.WriteString("<h" + string(rune('0'+level)) + ">" + mdInline(m[2]) + "</h" + string(rune('0'+level)) + ">")
				continue
			}
		}
		if strings.HasPrefix(trimmed, ">") {
			flushPara()
			flushList()
			text := strings.TrimSpace(strings.TrimPrefix(trimmed, ">"))
			if text != "" {
				quote = append(quote, text)
			}
			continue
		}
		if m := mdUlItemRe.FindStringSubmatch(line); m != nil {
			flushPara()
			flushQuote()
			if listTag != "ul" {
				flushList()
				listTag = "ul"
			}
			list = append(list, m[1])
			continue
		}
		if m := mdOlItemRe.FindStringSubmatch(line); m != nil {
			flushPara()
			flushQuote()
			if listTag != "ol" {
				flushList()
				listTag = "ol"
			}
			list = append(list, m[1])
			continue
		}
		flushList()
		flushQuote()
		para = append(para, line)
	}
	if inFence {
		b.WriteString("<pre><code>" + html.EscapeString(strings.Join(fence, "\n")) + "</code></pre>")
	}
	flushPara()
	flushList()
	flushQuote()
	return b.String()
}

var mdHeadingRe = regexp.MustCompile(`^(#{1,6})\s+(.*)$`)
var mdUlItemRe = regexp.MustCompile(`^\s*[-*+]\s+(.*)$`)
var mdOlItemRe = regexp.MustCompile(`^\s*\d+[.)]\s+(.*)$`)

// joinInline renders a group of paragraph/quote lines, keeping the
// original line breaks (the CSS uses white-space:pre-wrap).
func joinInline(lines []string) string {
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		out = append(out, mdInline(l))
	}
	return strings.Join(out, "\n")
}

func isHRule(s string) bool {
	if len(s) < 3 {
		return false
	}
	if strings.Trim(s, "-") == "" || strings.Trim(s, "*") == "" || strings.Trim(s, "_") == "" {
		return true
	}
	return false
}

// snippetHTML renders the grey one-line preview shown under the subject in
// the message lists.
func snippetHTML(v any) string {
	s, _ := v.(string)
	s = textSnippet(s, 160)
	if s == "" {
		return ""
	}
	return `<div class="snip">` + html.EscapeString(s) + `</div>`
}

// textSnippet collapses whitespace and cuts a body fragment to max runes.
func textSnippet(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	runes := []rune(s)
	return strings.TrimSpace(string(runes[:max])) + "…"
}
