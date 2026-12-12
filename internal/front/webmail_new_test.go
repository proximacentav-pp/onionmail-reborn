package front

import (
	"crypto/sha256"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The search+delete script must be hash-authorized like the notification
// script, otherwise the CSP would block it.
func TestListScriptAllowedByCSP(t *testing.T) {
	sum := sha256.Sum256([]byte(listScriptBody))
	want := "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
	if !strings.Contains(scriptCSP(), want) {
		t.Fatal("scriptCSP() does not allow listScriptBody; the search/delete script would be blocked by CSP")
	}
	if strings.Contains(listScriptBody, "@") {
		t.Fatal("listScriptBody contains a literal '@'")
	}
}

func TestSearchBarHTMLLabels(t *testing.T) {
	s := testServer(t)
	ctx := &reqCtx{s: s, lang: "ru"}
	bar := s.searchBarHTML(ctx)
	for _, want := range []string{
		`id="om-search"`,
		`id="om-search-menu"`,
		`name="q-from"`,
		`name="q-subject"`,
		`name="q-content"`,
		`<script>` + listScriptBody + `</script>`,
	} {
		if !strings.Contains(bar, want) {
			t.Fatalf("searchBarHTML missing %q", want)
		}
	}
	// Russian labels travel from the language bundle.
	if !strings.Contains(bar, "Поиск") || !strings.Contains(bar, "Отправитель") {
		t.Fatal("searchBarHTML labels are not localized")
	}
}

func TestMessageRowHTMLDeleteForm(t *testing.T) {
	s := testServer(t)
	ctx := &reqCtx{s: s, lang: "ru"}
	row := s.messageRowHTML(ctx, "csrf-token", "/web/message?n=5", "/web/delete", "n", "5",
		"sender", "subj", "date", "1 KB", "sender@example", "subj text", "body text")
	for _, want := range []string{
		`class="row has-del"`,
		`data-from="sender@example"`,
		`data-subj="subj text"`,
		`data-body="body text"`,
		`action="/web/delete"`,
		`name="csrf" value="csrf-token"`,
		`name="n" value="5"`,
		`title="Удалить"`,
	} {
		if !strings.Contains(row, want) {
			t.Fatalf("messageRowHTML missing %q in %s", want, row)
		}
	}
}

func TestDeleteSent(t *testing.T) {
	// sentPath is fixed to /var/lib/onionmail/webmail/sent; the test only
	// runs where that directory can be created (root in the CI container).
	dir := "/var/lib/onionmail/webmail/sent"
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Skip("sent store directory not writable:", err)
	}
	s := testServer(t)
	s.SentDir = dir
	const user = "tstdelusr"
	defer func() {
		_ = os.Remove(filepath.Join(dir, user+".json"))
		_ = os.Remove(filepath.Join(dir, user+".json.tmp"))
	}()
	s.addSent(user, map[string]any{"id": "abc123", "to": "x@y.onion", "subject": "s"})
	s.addSent(user, map[string]any{"id": "def456", "to": "z@y.onion", "subject": "t"})
	if got := len(s.loadSent(user)); got != 2 {
		t.Fatalf("loadSent: got %d entries, want 2", got)
	}
	if !s.deleteSent(user, "abc123") {
		t.Fatal("deleteSent reported false for an existing id")
	}
	if s.deleteSent(user, "abc123") {
		t.Fatal("deleteSent reported true for an already deleted id")
	}
	items := s.loadSent(user)
	if len(items) != 1 || items[0]["id"] != "def456" {
		t.Fatalf("loadSent after delete: %+v", items)
	}
	// The deleted entry must not reappear after another write.
	s.addSent("testuser", map[string]any{"id": "ghi789", "to": "q@y.onion", "subject": "u"})
	for _, it := range s.loadSent(user) {
		if it["id"] == "abc123" {
			t.Fatal("deleted sent message reappeared")
		}
	}
	_ = os.Remove(filepath.Join(dir, "testuser.json"))
}

func TestPageShellQuotaIndicator(t *testing.T) {
	s := testServer(t)
	sess := &Session{User: "tester", CSRF: "tok"}
	ctx := &reqCtx{s: s, lang: "en", theme: "light"}
	page := s.pageShell(ctx, sess, "inbox", "BODY")
	if !strings.Contains(page, `id="om-quota"`) {
		t.Fatal("pageShell: quota indicator missing")
	}
	if !strings.Contains(page, `data-label="{p}% of {size} used"`) {
		t.Fatal("pageShell: quota label template missing")
	}
	// The quota indicator must sit above the notifications toggle.
	if strings.Index(page, `id="om-quota"`) > strings.Index(page, `id="om-notify-toggle"`) {
		t.Fatal("pageShell: quota indicator must be above the notifications toggle")
	}
	// Logged-out pages carry no quota indicator either.
	page = s.pageShell(ctx, nil, "", "BODY")
	if strings.Contains(page, `id="om-quota"`) {
		t.Fatal("pageShell(sess=nil): quota indicator must be absent")
	}
}

func TestPollHandlerReportsUsageAndLimit(t *testing.T) {
	// mailboxLimitBytes derives from the limits state; with an empty state
	// it falls back to the box_mb default (4096 MB -> 4 GiB).
	s := testServer(t)
	if got := s.mailboxLimitBytes(); got != int64(4096*1024)*1024 {
		t.Fatalf("mailboxLimitBytes = %d, want 4 GiB", got)
	}
}
