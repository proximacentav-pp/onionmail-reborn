package front

import (
	"strings"
	"testing"
)

func TestPreviewKindLimits(t *testing.T) {
	cases := []struct {
		name  string
		ctype string
		size  int64
		want  string
	}{
		{"photo.png", "image/png", 10 << 20, "image"},
		{"photo.png", "image/png", (10 << 20) + 1, ""},
		{"photo.jpg", "application/octet-stream", 1024, "image"},
		{"diagram.svg", "image/svg+xml", 2048, "image"},
		{"notes.txt", "text/plain", 8 << 20, "text"},
		{"notes.txt", "text/plain", (8 << 20) + 1, ""},
		{"readme.md", "application/octet-stream", 4096, "text"},
		{"archive.zip", "application/zip", 10, ""},
		{"big.png", "image/png", 11 << 20, ""},
	}
	for _, c := range cases {
		if got := previewKind(c.name, c.ctype, c.size); got != c.want {
			t.Errorf("previewKind(%q, %q, %d) = %q, want %q", c.name, c.ctype, c.size, got, c.want)
		}
	}
}

func TestAttachmentExt(t *testing.T) {
	cases := map[string]string{
		"photo.png":       "png",
		"notes.markdown":  "mark",
		"noext":           "file",
		"archive.tar.gz":  "gz",
		"weird..jpeg":     "jpeg",
		"  spaced.txt   ": "txt",
	}
	for name, want := range cases {
		if got := attachmentExt(name); got != want {
			t.Errorf("attachmentExt(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestRenderMarkdownEscapesHTML(t *testing.T) {
	src := "# Title\n\nHello <script>alert(1)</script> **bold** `code`\n\n[bad](javascript:alert(1)) [good](https://example.com)\n\n- item1\n- item2\n"
	out := renderMarkdown(src)
	if strings.Contains(out, "<script>") {
		t.Fatalf("script tag was not escaped: %s", out)
	}
	if strings.Contains(strings.ToLower(out), `href="javascript:`) {
		t.Fatalf("javascript: link was not rejected: %s", out)
	}
	if !strings.Contains(out, "<h1>Title</h1>") {
		t.Errorf("missing heading: %s", out)
	}
	if !strings.Contains(out, "<b>bold</b>") || !strings.Contains(out, "<code>code</code>") {
		t.Errorf("missing inline formatting: %s", out)
	}
	if !strings.Contains(out, `<a href="https://example.com"`) {
		t.Errorf("missing safe link: %s", out)
	}
	if !strings.Contains(out, "<ul><li>item1</li><li>item2</li></ul>") {
		t.Errorf("missing list: %s", out)
	}
}

func TestRenderMarkdownFencedCode(t *testing.T) {
	out := renderMarkdown("```go\nx := `<b>`\n```\n")
	if !strings.Contains(out, "<pre><code>") {
		t.Fatalf("missing fenced code block: %s", out)
	}
	if strings.Contains(out, "<b>") {
		t.Fatalf("fenced code content was not escaped: %s", out)
	}
}

func TestTextSnippet(t *testing.T) {
	if got := textSnippet("  a\n\nb   c  ", 160); got != "a b c" {
		t.Errorf("textSnippet collapse = %q", got)
	}
	if got := textSnippet(strings.Repeat("ab", 100), 10); got != "ababababab…" {
		t.Errorf("textSnippet cut = %q", got)
	}
	if got := textSnippet("   ", 10); got != "" {
		t.Errorf("textSnippet blank = %q", got)
	}
}
