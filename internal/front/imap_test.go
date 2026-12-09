package front

// Tests for the IMAP (beta) layer: a fake TLS-POP3 backend stands in for
// the Java daemon, then a real IMAP conversation runs against the
// listener started by imapApply.

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// startFakePOP3 runs a minimal POP3 backend that validates one login and
// serves two messages, upgrading to TLS on STLS exactly like the daemon.
func startFakePOP3(t *testing.T, user, pass string) (addr string, stop func()) {
	t.Helper()
	cert := tlsCertificate(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go serveFakePOP3(c, cert, user, pass)
		}
	}()
	return ln.Addr().String(), func() {
		_ = ln.Close()
		<-done
	}
}

func serveFakePOP3(c net.Conn, cert tls.Certificate, user, pass string) {
	defer c.Close()
	w := bufio.NewWriter(c)
	r := bufio.NewReader(c)
	w.WriteString("+OK fake pop3 ready\r\n")
	w.Flush()
	line, err := r.ReadString('\n')
	if err != nil || !strings.HasPrefix(strings.ToUpper(strings.TrimSpace(line)), "STLS") {
		return
	}
	w.WriteString("+OK begin tls\r\n")
	w.Flush()
	tc := tls.Server(c, &tls.Config{Certificates: []tls.Certificate{cert}})
	if err := tc.Handshake(); err != nil {
		return
	}
	r = bufio.NewReader(tc)
	w = bufio.NewWriter(tc)
	authed := false
	sawUser := ""
	for {
		tc.SetDeadline(time.Now().Add(10 * time.Second))
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		cmd := strings.TrimSpace(line)
		upper := strings.ToUpper(cmd)
		switch {
		case strings.HasPrefix(upper, "USER "):
			sawUser = strings.TrimSpace(cmd[5:])
			w.WriteString("+OK user\r\n")
		case strings.HasPrefix(upper, "PASS "):
			if sawUser == user && strings.TrimSpace(cmd[5:]) == pass {
				authed = true
				w.WriteString("+OK logged in\r\n")
			} else {
				w.WriteString("-ERR invalid credentials\r\n")
			}
		case upper == "STAT":
			if !authed {
				w.WriteString("-ERR not authenticated\r\n")
			} else {
				w.WriteString("+OK 2 120\r\n")
			}
		case upper == "UIDL":
			if !authed {
				w.WriteString("-ERR not authenticated\r\n")
			} else {
				w.WriteString("+OK\r\n1 uid-aaa\r\n2 uid-bbb\r\n.\r\n")
			}
		case upper == "LIST":
			if !authed {
				w.WriteString("-ERR not authenticated\r\n")
			} else {
				w.WriteString("+OK\r\n1 70\r\n2 50\r\n.\r\n")
			}
		case strings.HasPrefix(upper, "TOP "):
			if !authed {
				w.WriteString("-ERR not authenticated\r\n")
			} else {
				w.WriteString("+OK\r\nFrom: sender@example.onion\r\nTo: " + user + "\r\nSubject: hello " + strings.TrimSpace(cmd[4:]) + "\r\n\r\nfake body\r\n.\r\n")
			}
		case strings.HasPrefix(upper, "RETR "):
			if !authed {
				w.WriteString("-ERR not authenticated\r\n")
			} else {
				w.WriteString("+OK\r\nFrom: sender@example.onion\r\nTo: " + user + "\r\nSubject: hello " + strings.TrimSpace(cmd[5:]) + "\r\n\r\nfake body\r\n.\r\n")
			}
		case upper == "QUIT":
			w.WriteString("+OK bye\r\n")
			w.Flush()
			return
		default:
			w.WriteString("-ERR unknown\r\n")
		}
		w.Flush()
	}
}

func tlsCertificate(t *testing.T) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "fake-pop3"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, &tpl, &tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// startIMAPListener starts the beta listener on a free loopback port.
func startIMAPListener(t *testing.T, s *Server, mode string) (addr string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	s.imapApply(true, port, mode)
	if s.imapLn == nil {
		t.Fatal("imap listener did not start")
	}
	return fmt.Sprintf("127.0.0.1:%d", port)
}

func imapConversation(t *testing.T, addr string) *bufio.Reader {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("dial imap: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	r := bufio.NewReader(c)
	w := bufio.NewWriter(c)
	imapSend := func(cmd string) string {
		w.WriteString(cmd + "\r\n")
		w.Flush()
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatalf("read after %q: %v", cmd, err)
		}
		return strings.TrimRight(line, "\r\n")
	}
	greet := imapSend("")
	_ = greet
	if !strings.HasPrefix(greet, "* OK") {
		t.Fatalf("bad greeting: %q", greet)
	}
	t.Cleanup(func() {})
	_ = w
	// Run the standard conversation.
	say := func(cmd string) string {
		w.WriteString(cmd + "\r\n")
		w.Flush()
		return readTagged(t, r)
	}
	if got := say("a1 CAPABILITY"); !strings.Contains(got, "OK") {
		t.Fatalf("CAPABILITY: %q", got)
	}
	if got := say("a2 LOGIN user password"); !strings.Contains(got, "a2 OK") {
		t.Fatalf("LOGIN: %q", got)
	}
	sel := say("a3 SELECT INBOX")
	if !strings.Contains(sel, "a3 OK") {
		t.Fatalf("SELECT: %q", sel)
	}
	fetch := imapSend("a4 FETCH 1 (UID FLAGS RFC822.SIZE BODY.PEEK[HEADER.FIELDS (Subject)])")
	for !strings.Contains(fetch, "a4 OK") {
		fetch += "\n" + imapSend("")
	}
	if !strings.Contains(fetch, "Subject: hello 1") {
		t.Fatalf("FETCH header literal missing: %q", fetch)
	}
	full := imapSend("a5 FETCH 2 (BODY[])")
	for !strings.Contains(full, "a5 OK") {
		full += "\n" + imapSend("")
	}
	if !strings.Contains(full, "fake body") {
		t.Fatalf("FETCH BODY[] missing: %q", full)
	}
	if got := say("a6 LOGOUT"); !strings.Contains(got, "a6 OK") {
		t.Fatalf("LOGOUT: %q", got)
	}
	return r
}

// readTagged reads lines until a tagged (non-"*") response arrives.
func readTagged(t *testing.T, r *bufio.Reader) string {
	t.Helper()
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		line = strings.TrimRight(line, "\r\n")
		if !strings.HasPrefix(line, "*") && !strings.HasPrefix(line, "+") {
			return line
		}
	}
}

func TestIMAPPop3ModeSession(t *testing.T) {
	oldPort := pop3Port
	defer func() { pop3Port = oldPort }()
	popAddr, stop := startFakePOP3(t, "user", "password")
	pop3Port = mustPort(popAddr)
	defer stop()

	s := &Server{Log: os.Stderr}
	addr := startIMAPListener(t, s, "pop3")
	defer s.imapApply(false, 0, "")

	imapConversation(t, addr)
}

func TestIMAPWrongPasswordRejected(t *testing.T) {
	oldPort := pop3Port
	defer func() { pop3Port = oldPort }()
	popAddr, stop := startFakePOP3(t, "user", "password")
	pop3Port = mustPort(popAddr)
	defer stop()

	s := &Server{Log: os.Stderr}
	addr := startIMAPListener(t, s, "pop3")
	defer s.imapApply(false, 0, "")

	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	r := bufio.NewReader(c)
	w := bufio.NewWriter(c)
	w.WriteString("x1 LOGIN user wrongpass\r\n")
	w.Flush()
	if got := readTagged(t, r); !strings.Contains(got, "x1 NO") {
		t.Fatalf("expected NO for wrong password, got %q", got)
	}
}

func TestIMAPSeparateModeAuth(t *testing.T) {
	oldPort := pop3Port
	defer func() { pop3Port = oldPort }()
	popAddr, stop := startFakePOP3(t, "user", "popsecret")
	pop3Port = mustPort(popAddr)
	defer stop()

	dir := t.TempDir()
	keyPath := filepath.Join(dir, "registry.key")
	if err := os.WriteFile(keyPath, []byte("0123456789abcdef0123456789abcdef"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &Server{
		Log:         os.Stderr,
		Registry:    filepath.Join(dir, "registry.json"),
		RegistryKey: keyPath,
	}
	// Issue an IMAP password for the user, as the webmail does.
	if _, ok := s.imapIssuePassword("user"); ok {
		t.Fatal("imapIssuePassword must refuse while IMAP is disabled in state")
	}
	s.regMu.Lock()
	data := s.loadRegistry()
	entry := data.Users["user"]
	if entry == nil {
		entry = map[string]any{}
	}
	imapPass := imapPassword()
	if !s.storeCredential(entry, "imap", imapPass) {
		t.Fatal("store imap credential")
	}
	if !s.storeCredential(entry, "pop3", "popsecret") {
		t.Fatal("store pop3 credential")
	}
	data.Users["user"] = entry
	if err := s.saveRegistry(data); err != nil {
		t.Fatal(err)
	}
	s.regMu.Unlock()

	if got, err := s.imapAuthSeparate("user", imapPass); err != nil || got == nil {
		t.Fatalf("imapAuthSeparate with correct password failed: %v", err)
	} else {
		got.quit()
	}
	if got, err := s.imapAuthSeparate("user", "wrong"); got != nil || err == nil {
		t.Fatalf("imapAuthSeparate accepted a wrong password")
	}
}

func TestIMAPHelpers(t *testing.T) {
	if got := parseSeqSet("1,3:5,7", 10); len(got) != 3 {
		t.Fatalf("parseSeqSet = %v", got)
	}
	if !inSeqSet(parseSeqSet("2:4,*", 10), 10) || inSeqSet(parseSeqSet("2:4", 10), 5) {
		t.Fatal("inSeqSet mismatch")
	}
	raw := []byte("From: a@b\r\nSubject: s\r\nX-Keep: 1\r\n\r\nbody")
	kept := string(filterHeaders(raw, []string{"Subject", "X-Keep"}, true))
	if !strings.Contains(kept, "Subject: s") || strings.Contains(kept, "From: a@b") {
		t.Fatalf("filterHeaders keep = %q", kept)
	}
	dropped := string(filterHeaders(raw, []string{"Subject"}, false))
	if strings.Contains(dropped, "Subject: s") || !strings.Contains(dropped, "X-Keep: 1") {
		t.Fatalf("filterHeaders not = %q", dropped)
	}
	if len(imapPassword()) != 24 {
		t.Fatal("imapPassword length")
	}
	if q := imapQuoted("simple"); q != `"simple"` {
		t.Fatalf("imapQuoted = %q", q)
	}
	env := imapEnvelope([]byte("From: Alice <alice@example.onion>\r\nSubject: hi\r\nDate: Mon, 1 Jan 2024 00:00:00 +0000\r\n\r\n"))
	if !strings.Contains(env, `"hi"`) || !strings.Contains(env, "alice") {
		t.Fatalf("imapEnvelope = %q", env)
	}
}

func mustPort(addr string) int {
	_, port, _ := net.SplitHostPort(addr)
	n, _ := net.ResolveTCPAddr("tcp", "127.0.0.1:"+port)
	return n.Port
}
