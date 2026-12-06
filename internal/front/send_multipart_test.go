package front

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"onionmail/internal/olang"
)

// Regression: the /web/send compose form is always multipart/form-data. The
// multipart branch verified the csrf part but never stored it into the form
// map, so the generic POST check below compared an empty value against the
// session CSRF token and every multipart send (with or without attachment)
// failed with 403 "CSRF error".
func TestWebSendMultipartCSRFStoredInFormMap(t *testing.T) {
	dir := t.TempDir()
	b, err := olang.Load(filepath.Join("..", "..", "languages.json"))
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{
		Bundle:        b,
		Log:           io.Discard,
		Registry:      filepath.Join(dir, "registry.json"),
		sessions:      map[string]*Session{},
		loginFailures: map[string][]time.Time{},
	}
	token := s.newSession("tester", "smtppass", "pop3pass")
	s.mu.Lock()
	sess := s.sessions[token]
	s.mu.Unlock()
	if sess == nil {
		t.Fatal("session was not created")
	}

	body := &bytes.Buffer{}
	mw := multipart.NewWriter(body)
	_ = mw.WriteField("csrf", sess.CSRF)
	_ = mw.WriteField("to", "dest@example.onion")
	_ = mw.WriteField("subject", "test")
	_ = mw.WriteField("body", "hello")
	_ = mw.Close()

	r := httptest.NewRequest(http.MethodPost, "/web/send", body)
	r.Host = "abc.onion"
	r.Header.Set("Origin", "http://abc.onion")
	r.Header.Set("Content-Type", mw.FormDataContentType())
	r.AddCookie(&http.Cookie{Name: CookieName, Value: token})
	w := httptest.NewRecorder()
	ctx := &reqCtx{s: s, lang: "en", theme: "light", path: "/web/send"}

	s.webPost(ctx, w, r, "/web/send")

	if w.Code == http.StatusForbidden && strings.Contains(w.Body.String(), "CSRF error") {
		t.Fatalf("multipart /web/send rejected by the generic CSRF check (status %d); token was not taken from the multipart form", w.Code)
	}
}

// The token must still be rejected when it does not match the session.
func TestWebSendMultipartCSRFWrongTokenStill403(t *testing.T) {
	dir := t.TempDir()
	b, err := olang.Load(filepath.Join("..", "..", "languages.json"))
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{
		Bundle:        b,
		Log:           io.Discard,
		Registry:      filepath.Join(dir, "registry.json"),
		sessions:      map[string]*Session{},
		loginFailures: map[string][]time.Time{},
	}
	token := s.newSession("tester2", "smtppass", "pop3pass")

	body := &bytes.Buffer{}
	mw := multipart.NewWriter(body)
	_ = mw.WriteField("csrf", "wrong-token")
	_ = mw.WriteField("to", "dest@example.onion")
	_ = mw.Close()

	r := httptest.NewRequest(http.MethodPost, "/web/send", body)
	r.Host = "abc.onion"
	r.Header.Set("Origin", "http://abc.onion")
	r.Header.Set("Content-Type", mw.FormDataContentType())
	r.AddCookie(&http.Cookie{Name: CookieName, Value: token})
	w := httptest.NewRecorder()
	ctx := &reqCtx{s: s, lang: "en", theme: "light", path: "/web/send"}

	s.webPost(ctx, w, r, "/web/send")

	if w.Code != http.StatusForbidden {
		t.Fatalf("wrong csrf token: status = %d, want 403", w.Code)
	}
}
