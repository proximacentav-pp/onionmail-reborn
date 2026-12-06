package front

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"onionmail/internal/olang"
)

// newSendTestServer builds a minimal Server for /web/send handler tests:
// no network listeners are needed, an SMTP dial failure later in the
// handler is expected and shows up as a 502.
func newSendTestServer(t *testing.T) (*Server, string, *Session) {
	t.Helper()
	t.Setenv("ONIONMAIL_LANG_FILE", filepath.Join("..", "..", "languages.json"))
	b, err := olang.Load("")
	if err != nil {
		t.Fatalf("language bundle: %v", err)
	}
	s := &Server{
		Bundle:        b,
		Log:           os.Stderr,
		sessions:      map[string]*Session{},
		Upstream:      "127.0.0.1:18001",
		Client:        &http.Client{Timeout: 2 * time.Second},
		loginFailures: map[string][]time.Time{},
		pop3Cache:     map[string]pop3CacheEntry{},
	}
	token := "session-token-1"
	sess := &Session{User: "tester", SMTP: "smtp-pass", POP3: "pop3-pass", CSRF: "csrf-token-1", Exp: time.Now().Add(time.Hour)}
	s.sessions[token] = sess
	return s, token, sess
}

func webSendRequest(t *testing.T, s *Server, token, csrf string, csrfFirst bool) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	writeField := func(name, value string) {
		if err := mw.WriteField(name, value); err != nil {
			t.Fatal(err)
		}
	}
	if csrfFirst {
		writeField("csrf", csrf)
	}
	writeField("to", "dest@example.onion")
	writeField("subject", "hello")
	writeField("body", "test body")
	part, err := mw.CreateFormFile("attachment", "note.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write([]byte("attachment payload")); err != nil {
		t.Fatal(err)
	}
	if !csrfFirst {
		writeField("csrf", csrf)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/web/send", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.AddCookie(&http.Cookie{Name: CookieName, Value: token})
	rec := httptest.NewRecorder()
	s.webPost(s.newCtx(req), rec, req, "/web/send")
	return rec
}

// A multipart /web/send POST (message with an attachment) carrying a valid
// session CSRF token must pass the CSRF gate: before the fix the token was
// consumed in the multipart loop but the shared check re-read it from the
// form map, compared an empty value and rejected every attachment upload
// with 403. After the CSRF gate the handler tries the SMTP dial and fails
// with 502 in the test environment (no mail server on loopback).
func TestWebSendMultipartValidCSRFNotRejected(t *testing.T) {
	s, token, sess := newSendTestServer(t)
	rec := webSendRequest(t, s, token, sess.CSRF, true)
	if rec.Code == http.StatusForbidden {
		t.Fatalf("multipart /web/send with a valid CSRF token was rejected with 403 (CSRF double-check bug)")
	}
	if rec.Code == http.StatusOK {
		t.Fatalf("multipart /web/send unexpectedly succeeded without an SMTP server")
	}
}

// A wrong CSRF token must still be rejected.
func TestWebSendMultipartInvalidCSRFRejected(t *testing.T) {
	s, token, _ := newSendTestServer(t)
	rec := webSendRequest(t, s, token, "wrong-token", true)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("multipart /web/send with a wrong CSRF token: code = %d, want 403", rec.Code)
	}
}
