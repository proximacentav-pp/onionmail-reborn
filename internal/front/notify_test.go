package front

import (
	"crypto/sha256"
	"encoding/base64"
	"path/filepath"
	"strings"
	"testing"

	"onionmail/internal/olang"
)

func TestPreviewBodyLines(t *testing.T) {
	got := previewBodyLines("line1\r\nline2\r\nline3\r\nline4\r\nline5", 4)
	want := "line1\nline2\nline3\nline4"
	if got != want {
		t.Fatalf("previewBodyLines = %q, want %q", got, want)
	}

	// Leading blank lines are skipped so the notification never opens
	// with an empty block.
	got = previewBodyLines("\n\n\nreal line", 4)
	if got != "real line" {
		t.Fatalf("previewBodyLines(leading blanks) = %q", got)
	}

	// Empty body stays empty.
	if got := previewBodyLines("", 4); got != "" {
		t.Fatalf("previewBodyLines(empty) = %q", got)
	}

	// The preview is capped so one huge line cannot blow up the UI.
	long := strings.Repeat("x", 5000)
	got = previewBodyLines(long, 4)
	if len([]rune(got)) > 610 || !strings.HasSuffix(got, "...") {
		t.Fatalf("previewBodyLines(long) not capped: %d runes", len([]rune(got)))
	}
}

func TestNotifyScriptAllowedByCSP(t *testing.T) {
	sum := sha256.Sum256([]byte(notifyScriptBody))
	want := "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
	if !strings.Contains(scriptCSP(), want) {
		t.Fatal("scriptCSP() does not allow notifyScriptBody; the notification script would be blocked by CSP")
	}
	// The script must never carry per-user data: those travel in data-*
	// attributes rendered by pageShell.
	if strings.Contains(notifyScriptBody, "@") {
		t.Fatal("notifyScriptBody contains a literal '@': per-user values must come from data attributes")
	}
}

func testServer(t *testing.T) *Server {
	t.Helper()
	t.Setenv("ONIONMAIL_LANG_FILE", filepath.Join("..", "..", "languages.json"))
	b, err := olang.Load("")
	if err != nil {
		t.Fatalf("language bundle: %v", err)
	}
	return &Server{Bundle: b, Onion: "abcdefgh56.onion", DisplayName: "example"}
}

func TestPageShellNotifyUI(t *testing.T) {
	s := testServer(t)
	sess := &Session{User: "tester", CSRF: "tok"}
	ctx := &reqCtx{s: s, lang: "en", theme: "light"}
	page := s.pageShell(ctx, sess, "inbox", "BODY")

	if !strings.Contains(page, `id="om-notify-toggle"`) {
		t.Fatal("pageShell: notification toggle button missing")
	}
	if !strings.Contains(page, `data-addr="tester@abcdefgh56.onion"`) {
		t.Fatal("pageShell: data-addr missing")
	}
	if !strings.Contains(page, "<script>"+notifyScriptBody+"</script>") {
		t.Fatal("pageShell: notification script missing")
	}
	// Localized labels come from the data attributes (ru).
	ctx.lang = "ru"
	page = s.pageShell(ctx, sess, "inbox", "BODY")
	for _, want := range []string{"Выключить уведомления", "Включить уведомления", `data-from-label="От:"`, `data-to-label="Кому:"`} {
		if !strings.Contains(page, want) {
			t.Fatalf("pageShell(ru): %q missing", want)
		}
	}
	// Logged-out pages carry no notification UI at all (the CSS rules and
	// the theme-swap script may still be present).
	ctx.lang = "en"
	page = s.pageShell(ctx, nil, "", "BODY")
	if strings.Contains(page, `id="om-notify-toggle"`) || strings.Contains(page, `id="om-webmail"`) ||
		strings.Contains(page, notifyScriptBody) {
		t.Fatal("pageShell(sess=nil): notification UI must be absent")
	}
}
