package front

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"onionmail/internal/olang"
)

func TestWebmailBlockedRegistry(t *testing.T) {
	s := &Server{Registry: filepath.Join(t.TempDir(), "registry.json")}
	user := "webtest-block"

	if s.webmailBlocked(user) {
		t.Fatal("new user is blocked")
	}
	s.setWebmailBlocked(user, true)
	if !s.webmailBlocked(user) {
		t.Fatal("user is not blocked after set")
	}
	if !s.webmailBlocked(" WebTest-Block ") {
		t.Fatal("lookup is not case/space insensitive")
	}
	if got := s.loadRegistry().Users[user]["webmail_blocked"]; got != true {
		t.Fatalf("registry flag = %v", got)
	}
	s.setWebmailBlocked(user, false)
	if s.webmailBlocked(user) {
		t.Fatal("user is still blocked after unset")
	}
	if _, ok := s.loadRegistry().Users[user]["webmail_blocked"]; ok {
		t.Fatal("registry flag was not removed")
	}
}

func TestRegisterPostStoresWebmailBlock(t *testing.T) {
	var posted string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		posted = string(b)
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, "Subscription complete\nSMTP Password: smtppass123\nPOP3 Password: pop3pass456\n")
	}))
	defer up.Close()

	dir := t.TempDir()
	b, err := olang.Load(filepath.Join("..", "..", "languages.json"))
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(dir, "registry.key")
	if err := os.WriteFile(keyPath, []byte(strings.Repeat("k", 32)), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &Server{
		Upstream:    strings.TrimPrefix(up.URL, "http://"),
		Registry:    filepath.Join(dir, "registry.json"),
		RegistryKey: keyPath,
		Client:      up.Client(),
		Bundle:      b,
		Log:         io.Discard,
	}
	ctx := &reqCtx{s: s, lang: "en", theme: "light", path: "/register.html"}
	r := httptest.NewRequest(http.MethodPost, "/register.html", strings.NewReader("om-localpart=webtestblock&om-noweb=1&om-pass=secret&om-pass2=secret"))
	w := httptest.NewRecorder()
	s.registerPost(ctx, w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	if strings.Contains(posted, "om-noweb") {
		t.Fatal("om-noweb was forwarded upstream")
	}
	if !s.webmailBlocked("webtestblock") {
		t.Fatal("registration did not store the webmail block")
	}
	entry := s.loadRegistry().Users["webtestblock"]
	if entry["smtp"] != nil || entry["pop3"] != nil {
		t.Fatalf("plaintext credentials stored: %#v", entry)
	}
	if got := s.entryCredential(entry, "smtp"); got != "smtppass123" {
		t.Fatalf("smtp credential = %q", got)
	}
	if got := s.entryCredential(entry, "pop3"); got != "pop3pass456" {
		t.Fatalf("pop3 credential = %q", got)
	}
}

func TestCharsetReaderCP1252(t *testing.T) {
	// 0x80 = euro sign, 0x93/0x94 = curly quotes, 0x96 = en dash,
	// 0x41 = plain ASCII; latin1 would decode these incorrectly.
	in := "\x80\x93hi\x94\x96A"
	r, err := charsetReader("windows-1252", strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(b); got != "\u20AC\u201Chi\u201D\u2013A" {
		t.Fatalf("cp1252 decode = %q, want %q", got, "\u20AC\u201Chi\u201D\u2013A")
	}
	// latin1 must keep the old byte-wise behaviour.
	r, err = charsetReader("iso-8859-1", strings.NewReader("\x80A"))
	if err != nil {
		t.Fatal(err)
	}
	b, _ = io.ReadAll(r)
	if got := string(b); got != "\u0080A" {
		t.Fatalf("latin1 decode = %q", got)
	}
}

func TestSpamMatches(t *testing.T) {
	cases := []struct {
		entry, from string
		want        bool
	}{
		{"user@some.onion", "user@some.onion", true},
		{"user@some.onion", "User@Some.Onion", true},
		{"*@spam000.onion", "anyone@spam000.onion", true},
		{"spam000.onion", "anyone@spam000.onion", true},
		{"user@some.onion", "other@some.onion", false},
		{"*@other.onion", "user@some.onion", false},
		{"", "user@some.onion", false},
		{"user@some.onion", "plain", false},
	}
	for _, c := range cases {
		if got := spamMatches(c.entry, c.from); got != c.want {
			t.Fatalf("spamMatches(%q, %q) = %v, want %v", c.entry, c.from, got, c.want)
		}
	}
}

func TestSpamRecognized(t *testing.T) {
	entries := []string{"user@some.onion", "*@spam000.onion"}
	items := []map[string]any{
		{"n": 1, "from": "User <user@some.onion>"},
		{"n": 2, "from": "friend@ok.onion"},
		{"n": 3, "from": "bot@spam000.onion"},
	}
	got := spamRecognized(entries, items)
	if len(got) != 2 || fmt.Sprint(got[0]["n"]) != "1" || fmt.Sprint(got[1]["n"]) != "3" {
		t.Fatalf("spamRecognized = %#v", got)
	}
}

func TestSpamEntries(t *testing.T) {
	got := spamEntries([]string{"+OK Current SPAM list:", "1 = user@some.onion", "2 = domain.tld", "."})
	if len(got) != 2 || got[0] != "user@some.onion" || got[1] != "domain.tld" {
		t.Fatalf("spamEntries = %#v", got)
	}
	got = spamEntries([]string{"+OK EMPTY SPAM LIST", "."})
	if len(got) != 0 {
		t.Fatalf("empty list parsed as %#v", got)
	}
	got = spamEntries([]string{"+OK", "user@some.onion", ""})
	if len(got) != 1 || got[0] != "user@some.onion" {
		t.Fatalf("plain reply parsed as %#v", got)
	}
}
