package front

// Minimal IMAP4rev1 (beta) server for OnionMail Reborn.
//
// The Java backend only speaks SMTP and POP3, so om-front implements a
// small read-only IMAP layer on top of the POP3 backend session:
//
//   - authentication: in password mode "pop3" the user logs in with the
//     same credentials as POP3 (the backend validates them itself); in
//     mode "separate" the per-user IMAP password issued through the
//     webmail is compared in constant time and the mailbox content is
//     opened with the stored POP3 password;
//   - mailbox: a single INBOX folder, read-only (beta);
//   - FETCH uses RETR/TOP of the POP3 backend, UIDL provides stable
//     message identifiers.
//
// The listener is managed by imapSupervisor: `om setup` writes om.json
// and om-front starts or stops the listener within imapPollInterval,
// without a container restart.

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"hash/fnv"
	"html"
	"io"
	"net"
	"net/mail"
	"os"
	"strconv"
	"strings"
	"time"

	"onionmail/internal/omcore"
)

const (
	imapIdleTimeout = 15 * time.Minute
	imapMaxCommand  = 64 * 1024
	// imapMaxLiteral caps LOGIN/FETCH literals; it also bounds every
	// message body the IMAP layer will buffer.
	imapMaxLiteral   = 32 << 20
	imapMaxHeaderGet = 1 << 20
	imapPollInterval = 5 * time.Second
)

const imapCapabilities = "IMAP4rev1 AUTH=PLAIN LITERAL+"

// imapBind returns the address the beta IMAP listener binds to. The
// default loopback address mirrors SMTP/POP3: Tor forwards the hidden
// service port to it.
func imapBind() string {
	if b := strings.TrimSpace(os.Getenv("IMAP_BIND")); b != "" {
		return b
	}
	return "127.0.0.1"
}

// imapSupervisor keeps the IMAP listener in sync with om.json.
func (s *Server) imapSupervisor() {
	for {
		enabled, port, mode := omcore.IMAPFromState(omcore.State(s.omState()))
		s.imapApply(enabled, port, mode)
		time.Sleep(imapPollInterval)
	}
}

func (s *Server) imapApply(enabled bool, port int, mode string) {
	s.imapMu.Lock()
	defer s.imapMu.Unlock()
	if !enabled {
		if s.imapLn != nil {
			_ = s.imapLn.Close()
			s.imapLn = nil
			s.logf("imap: listener stopped (disabled in om.json)")
		}
		return
	}
	if s.imapLn != nil {
		if s.imapPort == port {
			s.imapMode = mode
			return
		}
		_ = s.imapLn.Close()
		s.imapLn = nil
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(imapBind(), strconv.Itoa(port)))
	if err != nil {
		s.logf("imap: cannot listen on %s:%d: %v", imapBind(), port, err)
		return
	}
	s.imapLn = ln
	s.imapPort = port
	s.imapMode = mode
	s.logf("imap (beta) listening on %s (user password mode: %s)", ln.Addr(), mode)
	go s.imapAccept(ln)
}

func (s *Server) imapAccept(ln net.Listener) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go s.imapSession(c)
	}
}

// imapNoteHTML shows the user their IMAP (beta) credentials when the
// service is enabled: the issued password in separate mode, or a hint
// that the POP3 password works, so every user knows what to enter in a
// mail client.
func (s *Server) imapNoteHTML(ctx *reqCtx, login string) string {
	enabled, port, mode := omcore.IMAPFromState(omcore.State(s.omState()))
	if !enabled {
		return ""
	}
	var text string
	if mode == "separate" {
		pass, ok := s.imapIssuePassword(login)
		if !ok {
			return ""
		}
		text = ctx.tf("IMAP (beta) is enabled: server {onion}, port {port}, IMAP password {pass}. The beta INBOX is read-only.",
			map[string]string{"onion": s.Onion, "port": strconv.Itoa(port), "pass": pass})
	} else {
		text = ctx.tf("IMAP (beta) is enabled: server {onion}, port {port}. Log in with your POP3 password. The beta INBOX is read-only.",
			map[string]string{"onion": s.Onion, "port": strconv.Itoa(port)})
	}
	return `<div class="om-note">` + html.EscapeString(text) + `</div>`
}

// imapPassword generates a user-issued IMAP password (separate mode).
// Ambiguous characters are excluded so users can transcribe it safely.
func imapPassword() string {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789"
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		for i := range b {
			b[i] = alphabet[i%len(alphabet)]
		}
		return string(b)
	}
	for i := range b {
		b[i] = alphabet[int(b[i])%len(alphabet)]
	}
	return string(b)
}

// imapIssuePassword returns the IMAP password of a mailbox, generating it
// on first use when the separate password mode is active. It reports
// ok=false when IMAP is disabled, the password mode is "pop3" or the
// mailbox is unknown to the webmail registry.
func (s *Server) imapIssuePassword(login string) (string, bool) {
	login = strings.ToLower(strings.TrimSpace(login))
	if !userRe.MatchString(login) {
		return "", false
	}
	enabled, _, mode := omcore.IMAPFromState(omcore.State(s.omState()))
	if !enabled || mode != "separate" {
		return "", false
	}
	s.regMu.Lock()
	defer s.regMu.Unlock()
	data := s.loadRegistry()
	entry := data.Users[login]
	if entry == nil {
		return "", false
	}
	if pass := s.entryCredential(entry, "imap"); pass != "" {
		return pass, true
	}
	pass := imapPassword()
	if !s.storeCredential(entry, "imap", pass) {
		return "", false
	}
	data.Users[login] = entry
	if err := s.saveRegistry(data); err != nil {
		return "", false
	}
	return pass, true
}

// imapSession serves one IMAP connection from start to finish.
func (s *Server) imapSession(c net.Conn) {
	ss := &imapSession{
		s:    s,
		c:    c,
		r:    bufio.NewReaderSize(c, 8192),
		w:    bufio.NewWriterSize(c, 8192),
		seen: map[int]bool{},
	}
	ss.serve()
}

type imapSession struct {
	s    *Server
	c    net.Conn
	r    *bufio.Reader
	w    *bufio.Writer
	user string
	pop  *pop3Conn
	mb   *imapMailbox
	seen map[int]bool
}

type imapMailbox struct {
	msgs        []imapMsg
	uidValidity uint32
	uidNext     uint32
}

type imapMsg struct {
	seq  int
	uid  uint32
	size int
	uidl string
}

func (ss *imapSession) flush() { _ = ss.w.Flush() }

func (ss *imapSession) writeLine(line string) {
	_, _ = ss.w.WriteString(line + "\r\n")
}

// readLine reads a command line with a hard length limit so a hostile
// client cannot exhaust memory with one endless line.
func (ss *imapSession) readLine() (string, error) {
	var buf []byte
	for {
		chunk, err := ss.r.ReadSlice('\n')
		if err == bufio.ErrBufferFull {
			buf = append(buf, chunk...)
			if len(buf) > imapMaxCommand {
				return "", errors.New("IMAP command line too long")
			}
			continue
		}
		if err != nil {
			return "", err
		}
		buf = append(buf, chunk...)
		if len(buf) > imapMaxCommand {
			return "", errors.New("IMAP command line too long")
		}
		return strings.TrimRight(string(buf), "\r\n"), nil
	}
}

func (ss *imapSession) readLiteral(n int) ([]byte, error) {
	if n < 0 || n > imapMaxLiteral {
		return nil, errors.New("literal too large")
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(ss.r, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

func (ss *imapSession) serve() {
	defer func() {
		_ = ss.c.Close()
		if ss.pop != nil {
			ss.pop.quit()
		}
	}()
	ss.writeLine("* OK [CAPABILITY " + imapCapabilities + "] OnionMail IMAP (beta) ready")
	ss.flush()
	for {
		_ = ss.c.SetDeadline(time.Now().Add(imapIdleTimeout))
		line, err := ss.readLine()
		if err != nil {
			return
		}
		fields := strings.SplitN(line, " ", 3)
		if len(fields) < 2 {
			ss.writeLine("* BAD empty command")
			ss.flush()
			continue
		}
		tag := fields[0]
		cmd := strings.ToUpper(fields[1])
		args := ""
		if len(fields) == 3 {
			args = fields[2]
		}
		ss.dispatch(tag, cmd, args)
		if cmd == "LOGOUT" {
			return
		}
	}
}

func (ss *imapSession) dispatch(tag, cmd, args string) {
	defer func() {
		if r := recover(); r != nil {
			ss.writeLine(tag + " BAD internal error")
			ss.flush()
		}
	}()
	switch cmd {
	case "CAPABILITY":
		ss.writeLine("* CAPABILITY " + imapCapabilities)
		ss.writeLine(tag + " OK CAPABILITY completed")
	case "NOOP":
		ss.writeLine(tag + " OK NOOP completed")
	case "LOGOUT":
		ss.writeLine("* BYE OnionMail IMAP (beta) closing")
		ss.writeLine(tag + " OK LOGOUT completed")
	case "LOGIN":
		ss.cmdLogin(tag, args)
	case "AUTHENTICATE":
		ss.cmdAuthenticate(tag, args)
	case "IDLE":
		if ss.user == "" {
			ss.writeLine(tag + " NO Please authenticate first")
			break
		}
		ss.writeLine("+ idling")
		ss.flush()
		_, _ = ss.readLine() // the client sends "DONE"
		ss.writeLine(tag + " OK IDLE terminated")
	case "LIST", "LSUB":
		if ss.user == "" {
			ss.writeLine(tag + " NO Please authenticate first")
			break
		}
		ss.writeLine(`* ` + cmd + ` (\HasNoChildren) "/" "INBOX"`)
		ss.writeLine(tag + " OK " + cmd + " completed")
	case "STATUS":
		ss.cmdStatus(tag, args)
	case "SELECT", "EXAMINE":
		ss.cmdSelect(tag, cmd, args)
	case "FETCH", "UID":
		ss.cmdFetch(tag, cmd, args)
	case "SEARCH":
		ss.cmdSearch(tag, args)
	case "CLOSE":
		ss.mb = nil
		ss.writeLine(tag + " OK CLOSE completed")
	case "UNSELECT":
		ss.mb = nil
		ss.writeLine(tag + " OK UNSELECT completed")
	case "CHECK":
		ss.writeLine(tag + " OK CHECK completed")
	case "EXPUNGE":
		// Beta is read-only: messages are never deleted through IMAP.
		ss.writeLine(tag + " OK EXPUNGE completed")
	case "CREATE", "DELETE", "RENAME", "SUBSCRIBE", "UNSUBSCRIBE", "APPEND", "COPY", "STORE", "MOVE":
		ss.writeLine(tag + " NO IMAP (beta) supports a read-only INBOX only")
	default:
		ss.writeLine(tag + " BAD unknown command")
	}
	ss.flush()
}

// imapLoginArgs parses two astrings (user, password) supporting atoms,
// quoted strings and literals.
func (ss *imapSession) imapLoginArgs(args string) (user, pass string, err error) {
	p := &imapParser{ss: ss, b: args}
	if user, err = p.astring(); err != nil {
		return "", "", err
	}
	p.skipSpace()
	if pass, err = p.astring(); err != nil {
		return "", "", err
	}
	return user, pass, nil
}

func (ss *imapSession) cmdLogin(tag, args string) {
	if ss.user != "" {
		ss.writeLine(tag + " NO Already authenticated")
		return
	}
	user, pass, err := ss.imapLoginArgs(args)
	if err != nil {
		ss.writeLine(tag + " BAD LOGIN: invalid arguments")
		return
	}
	ss.login(tag, user, pass)
}

func (ss *imapSession) cmdAuthenticate(tag, args string) {
	if ss.user != "" {
		ss.writeLine(tag + " NO Already authenticated")
		return
	}
	parts := strings.Fields(args)
	if len(parts) < 2 || !strings.EqualFold(parts[0], "PLAIN") {
		ss.writeLine(tag + " NO Only AUTHENTICATE PLAIN is supported")
		return
	}
	b64 := ""
	if len(parts) >= 2 {
		b64 = parts[1]
	}
	if b64 == "" {
		ss.writeLine("+ ")
		ss.flush()
		line, err := ss.readLine()
		if err != nil {
			return
		}
		if strings.TrimSpace(line) == "*" {
			ss.writeLine(tag + " BAD Authentication cancelled")
			return
		}
		b64 = strings.TrimSpace(line)
	}
	decoded, err := base64Decode(b64)
	if err != nil {
		ss.writeLine(tag + " BAD AUTHENTICATE: invalid base64")
		return
	}
	parts2 := strings.Split(string(decoded), "\x00")
	if len(parts2) != 3 {
		ss.writeLine(tag + " BAD AUTHENTICATE: invalid PLAIN response")
		return
	}
	ss.login(tag, parts2[1], parts2[2])
}

func (ss *imapSession) login(tag, user, pass string) {
	user = strings.ToLower(strings.TrimSpace(user))
	if !userRe.MatchString(user) || strings.ContainsAny(pass, "\r\n\x00") {
		ss.writeLine(tag + " NO [AUTHENTICATIONFAILED] Invalid login or password")
		return
	}
	_, _, mode := omcore.IMAPFromState(omcore.State(ss.s.omState()))
	var (
		p   *pop3Conn
		err error
	)
	if mode == "separate" {
		p, err = ss.s.imapAuthSeparate(user, pass)
	} else {
		p, err = dialPOP3(user, pass, 15*time.Second)
	}
	if err != nil {
		ss.s.logf("imap: login failed for %s: %v", user, err)
		ss.writeLine(tag + " NO [AUTHENTICATIONFAILED] Invalid login or password")
		return
	}
	ss.user = user
	ss.pop = p
	ss.writeLine(tag + " OK [CAPABILITY " + imapCapabilities + "] LOGIN completed")
}

// imapAuthSeparate validates the issued IMAP password (constant-time) and
// opens the backend POP3 session with the stored POP3 password so mailbox
// content is served exactly like POP3 serves it.
func (s *Server) imapAuthSeparate(user, pass string) (*pop3Conn, error) {
	s.regMu.Lock()
	data := s.loadRegistry()
	entry := data.Users[user]
	imapPass := ""
	popPass := ""
	if entry != nil {
		imapPass = s.entryCredential(entry, "imap")
		popPass = s.entryCredential(entry, "pop3")
	}
	s.regMu.Unlock()
	if entry == nil || imapPass == "" {
		return nil, errors.New("no IMAP password issued for this mailbox")
	}
	if subtle.ConstantTimeCompare([]byte(pass), []byte(imapPass)) != 1 {
		return nil, errors.New("authentication failed")
	}
	if popPass == "" {
		return nil, errors.New("POP3 password is not stored for this mailbox")
	}
	return dialPOP3(user, popPass, 15*time.Second)
}

func (ss *imapSession) cmdStatus(tag, args string) {
	if ss.user == "" {
		ss.writeLine(tag + " NO Please authenticate first")
		return
	}
	p := &imapParser{ss: ss, b: args}
	mbox, _ := p.astring()
	if !strings.EqualFold(strings.Trim(mbox, "\""), "INBOX") {
		ss.writeLine(tag + " NO STATUS: only INBOX exists in IMAP (beta)")
		return
	}
	n, _, err := ss.pop.stat()
	if err != nil {
		ss.writeLine(tag + " NO STATUS failed: " + err.Error())
		return
	}
	mb, err := ss.buildMailbox()
	if err != nil {
		ss.writeLine(tag + " NO STATUS failed: " + err.Error())
		return
	}
	ss.writeLine(fmt.Sprintf(`* STATUS "INBOX" (MESSAGES %d UIDNEXT %d UIDVALIDITY %d UNSEEN %d)`,
		n, mb.uidNext, mb.uidValidity, n))
	ss.writeLine(tag + " OK STATUS completed")
}

func (ss *imapSession) cmdSelect(tag, cmd, args string) {
	if ss.user == "" {
		ss.writeLine(tag + " NO Please authenticate first")
		return
	}
	mbox := strings.Trim(strings.TrimSpace(args), "\"")
	if !strings.EqualFold(mbox, "INBOX") {
		ss.writeLine(tag + " NO SELECT: only INBOX exists in IMAP (beta)")
		return
	}
	mb, err := ss.buildMailbox()
	if err != nil {
		ss.writeLine(tag + " NO SELECT failed: " + err.Error())
		return
	}
	ss.mb = mb
	ss.writeLine("* FLAGS (\\Answered \\Flagged \\Deleted \\Seen \\Draft)")
	ss.writeLine(fmt.Sprintf("* %d EXISTS", len(mb.msgs)))
	ss.writeLine("* 0 RECENT")
	ss.writeLine(fmt.Sprintf("* OK [UIDVALIDITY %d] UIDs valid", mb.uidValidity))
	ss.writeLine(fmt.Sprintf("* OK [UIDNEXT %d] Predicted next UID", mb.uidNext))
	ss.writeLine("* OK [PERMANENTFLAGS (\\Seen)] Limited flags (beta)")
	verb := "READ-WRITE"
	if cmd == "EXAMINE" {
		verb = "READ-ONLY"
	}
	ss.writeLine(tag + " OK [" + verb + "] " + cmd + " completed")
}

// buildMailbox mirrors the backend POP3 mailbox: UIDL gives stable
// identifiers, LIST gives sizes. UIDVALIDITY covers the whole UIDL list,
// so any change to the mailbox forces clients to re-sync cleanly.
func (ss *imapSession) buildMailbox() (*imapMailbox, error) {
	if ss.pop == nil {
		return nil, errors.New("no backend session")
	}
	n, _, err := ss.pop.stat()
	if err != nil {
		return nil, err
	}
	uidls, err := ss.pop.multi("UIDL")
	if err != nil {
		return nil, err
	}
	sizes, err := ss.pop.multi("LIST")
	if err != nil {
		return nil, err
	}
	sizeOf := map[int]int{}
	for _, l := range sizes {
		f := strings.Fields(l)
		if len(f) >= 2 {
			i, _ := strconv.Atoi(f[0])
			sz, _ := strconv.Atoi(f[1])
			sizeOf[i] = sz
		}
	}
	mb := &imapMailbox{}
	h := fnv.New32a()
	for i := 1; i <= n; i++ {
		uidl := ""
		if i-1 < len(uidls) {
			if f := strings.Fields(uidls[i-1]); len(f) >= 2 {
				uidl = f[1]
			}
		}
		h.Write([]byte(uidl))
		h.Write([]byte{0})
		mb.msgs = append(mb.msgs, imapMsg{seq: i, size: sizeOf[i], uidl: uidl})
	}
	mb.uidValidity = h.Sum32()
	if mb.uidValidity == 0 {
		mb.uidValidity = 1
	}
	used := map[uint32]bool{}
	next := uint32(1)
	for i := range mb.msgs {
		h2 := fnv.New32a()
		h2.Write([]byte(mb.msgs[i].uidl))
		uid := h2.Sum32()
		for uid == 0 || used[uid] {
			uid++
		}
		used[uid] = true
		mb.msgs[i].uid = uid
		if uid >= next {
			next = uid + 1
		}
	}
	mb.uidNext = next
	return mb, nil
}

func (ss *imapSession) msgBySeq(seq int) *imapMsg {
	if ss.mb == nil {
		return nil
	}
	if seq < 1 || seq > len(ss.mb.msgs) {
		return nil
	}
	return &ss.mb.msgs[seq-1]
}

func (ss *imapSession) msgByUID(uid uint32) *imapMsg {
	if ss.mb == nil {
		return nil
	}
	for i := range ss.mb.msgs {
		if ss.mb.msgs[i].uid == uid {
			return &ss.mb.msgs[i]
		}
	}
	return nil
}

// headers returns the raw header block of a message via POP3 TOP.
func (ss *imapSession) headers(seq int) ([]byte, error) {
	lines, err := ss.pop.multiLimited(fmt.Sprintf("TOP %d 0", seq), imapMaxHeaderGet)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	for _, l := range lines {
		b.WriteString(l)
		b.WriteString("\r\n")
	}
	return b.Bytes(), nil
}

// full returns the complete raw message via POP3 RETR.
func (ss *imapSession) full(seq int) ([]byte, error) {
	lines, err := ss.pop.multiLimited(fmt.Sprintf("RETR %d", seq), imapMaxLiteral)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	for _, l := range lines {
		b.WriteString(l)
		b.WriteString("\r\n")
	}
	return b.Bytes(), nil
}

// bodyText returns everything after the header block.
func (ss *imapSession) bodyText(seq int) ([]byte, error) {
	raw, err := ss.full(seq)
	if err != nil {
		return nil, err
	}
	if i := bytes.Index(raw, []byte("\r\n\r\n")); i >= 0 {
		return raw[i+4:], nil
	}
	if i := bytes.Index(raw, []byte("\n\n")); i >= 0 {
		return raw[i+2:], nil
	}
	return nil, nil
}

// filterHeaders keeps (or drops, when not) the requested header fields.
func filterHeaders(raw []byte, fields []string, keep bool) []byte {
	var b bytes.Buffer
	lines := strings.Split(string(raw), "\n")
	name := ""
	for _, l := range lines {
		l = strings.TrimRight(l, "\r")
		if l == "" {
			break
		}
		if strings.HasPrefix(l, " ") || strings.HasPrefix(l, "\t") {
			if name != "" && keep {
				b.WriteString(l + "\r\n")
			}
			continue
		}
		name = ""
		if i := strings.IndexByte(l, ':'); i > 0 {
			name = strings.ToLower(strings.TrimSpace(l[:i]))
		}
		match := false
		for _, f := range fields {
			if strings.EqualFold(f, name) {
				match = true
				break
			}
		}
		if match == keep {
			b.WriteString(l + "\r\n")
		}
	}
	return b.Bytes()
}

type seqRange struct{ lo, hi int }

// parseSeqSet accepts "2,4:7,9,*" style sets. max is the largest allowed
// message number (0 = UID star meaning "largest known value").
func parseSeqSet(v string, max int) []seqRange {
	var out []seqRange
	if max <= 0 {
		max = 1 << 30
	}
	for _, part := range strings.Split(v, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		lo, hi := 0, 0
		if i := strings.IndexByte(part, ':'); i >= 0 {
			lo = seqNum(part[:i], max)
			hi = seqNum(part[i+1:], max)
		} else {
			lo = seqNum(part, max)
			hi = lo
		}
		if lo > hi {
			lo, hi = hi, lo
		}
		out = append(out, seqRange{lo, hi})
	}
	return out
}

func seqNum(v string, max int) int {
	v = strings.TrimSpace(v)
	if v == "*" {
		return max
	}
	n, _ := strconv.Atoi(v)
	return n
}

func inSeqSet(ranges []seqRange, n int) bool {
	for _, r := range ranges {
		if n >= r.lo && n <= r.hi {
			return true
		}
	}
	return false
}

func base64Decode(s string) ([]byte, error) {
	return base64.StdEncoding.DecodeString(strings.TrimSpace(s))
}

type fetchItem struct {
	kind    string // UID FLAGS INTERNALDATE RFC822SIZE RFC822 RFC822HEADER RFC822TEXT BODY BODYSTRUCTURE ENVELOPE
	section string // BODY[...] section: "", HEADER, TEXT, HEADER.FIELDS, HEADER.FIELDS.NOT
	fields  []string
	peek    bool
}

func (ss *imapSession) cmdFetch(tag, cmd, args string) {
	if ss.user == "" {
		ss.writeLine(tag + " NO Please authenticate first")
		return
	}
	if ss.mb == nil {
		ss.writeLine(tag + " NO No mailbox selected")
		return
	}
	uidMode := cmd == "UID"
	p := &imapParser{ss: ss, b: args}
	set, err := p.astring()
	if err != nil {
		ss.writeLine(tag + " BAD FETCH: invalid sequence set")
		return
	}
	p.skipSpace()
	items, err := p.fetchItems()
	if err != nil || len(items) == 0 {
		ss.writeLine(tag + " BAD FETCH: invalid fetch items")
		return
	}
	max := len(ss.mb.msgs)
	if uidMode && len(ss.mb.msgs) > 0 {
		// "*" in UID mode means the largest known UID.
		max = int(ss.mb.msgs[len(ss.mb.msgs)-1].uid)
	}
	ranges := parseSeqSet(set, max)
	for i := range ss.mb.msgs {
		m := &ss.mb.msgs[i]
		n := m.seq
		if uidMode {
			n = int(m.uid)
		}
		if !inSeqSet(ranges, n) {
			continue
		}
		ss.writeFetch(m, items)
	}
	ss.writeLine(tag + " OK " + cmd + " FETCH completed")
}

func (ss *imapSession) writeFetch(m *imapMsg, items []fetchItem) {
	var b bytes.Buffer
	b.WriteString(fmt.Sprintf("* %d FETCH (", m.seq))
	first := true
	comma := func() {
		if !first {
			b.WriteString(" ")
		}
		first = false
	}
	seen := false
	for _, it := range items {
		switch it.kind {
		case "UID":
			comma()
			fmt.Fprintf(&b, "UID %d", m.uid)
		case "FLAGS":
			comma()
			if ss.seen[m.seq] {
				b.WriteString(`FLAGS (\Seen)`)
			} else {
				b.WriteString("FLAGS ()")
			}
		case "INTERNALDATE":
			comma()
			b.WriteString(`INTERNALDATE "01-Jan-1970 00:00:00 +0000"`)
		case "RFC822SIZE":
			comma()
			fmt.Fprintf(&b, "RFC822.SIZE %d", m.size)
		case "ENVELOPE":
			comma()
			raw, err := ss.headers(m.seq)
			b.WriteString("ENVELOPE ")
			if err != nil {
				b.WriteString("NIL")
			} else {
				b.WriteString(imapEnvelope(raw))
			}
		case "RFC822":
			comma()
			data, err := ss.full(m.seq)
			seen = seen || err == nil
			writeLiteral(&b, "RFC822", data, err)
		case "RFC822HEADER":
			comma()
			data, err := ss.headers(m.seq)
			writeLiteral(&b, "RFC822.HEADER", data, err)
		case "RFC822TEXT":
			comma()
			data, err := ss.bodyText(m.seq)
			seen = seen || err == nil
			writeLiteral(&b, "RFC822.TEXT", data, err)
		case "BODYSTRUCTURE":
			comma()
			fmt.Fprintf(&b, `BODYSTRUCTURE ("TEXT" "PLAIN" ("CHARSET" "US-ASCII") NIL NIL "7BIT" %d 0)`, m.size)
		case "BODY":
			comma()
			fmt.Fprintf(&b, `BODY ("TEXT" "PLAIN" ("CHARSET" "US-ASCII") NIL NIL "7BIT" %d 0)`, m.size)
		case "SECTION":
			comma()
			data, err := ss.sectionData(m.seq, it)
			if !it.peek && err == nil {
				seen = true
			}
			name := "BODY[" + it.section + "]"
			if len(it.fields) > 0 && it.section == "HEADER.FIELDS" {
				name = "BODY[HEADER.FIELDS (" + strings.Join(it.fields, " ") + ")]"
			} else if len(it.fields) > 0 {
				name = "BODY[HEADER.FIELDS.NOT (" + strings.Join(it.fields, " ") + ")]"
			}
			writeLiteral(&b, name, data, err)
		}
	}
	b.WriteString(")\r\n")
	_, _ = ss.w.Write(b.Bytes())
	if seen {
		ss.seen[m.seq] = true
	}
}

func writeLiteral(b *bytes.Buffer, name string, data []byte, err error) {
	if err != nil {
		b.WriteString(name + " NIL")
		return
	}
	fmt.Fprintf(b, "%s {%d}\r\n", name, len(data))
	b.Write(data)
}

func (ss *imapSession) sectionData(seq int, it fetchItem) ([]byte, error) {
	switch it.section {
	case "":
		return ss.full(seq)
	case "HEADER":
		return ss.headers(seq)
	case "TEXT":
		return ss.bodyText(seq)
	case "HEADER.FIELDS":
		raw, err := ss.headers(seq)
		if err != nil {
			return nil, err
		}
		return filterHeaders(raw, it.fields, true), nil
	case "HEADER.FIELDS.NOT":
		raw, err := ss.headers(seq)
		if err != nil {
			return nil, err
		}
		return filterHeaders(raw, it.fields, false), nil
	default:
		// MIME part selectors are not supported in the beta.
		return []byte{}, nil
	}
}

func (ss *imapSession) cmdSearch(tag, args string) {
	if ss.user == "" {
		ss.writeLine(tag + " NO Please authenticate first")
		return
	}
	if ss.mb == nil {
		ss.writeLine(tag + " NO No mailbox selected")
		return
	}
	p := &imapParser{ss: ss, b: args}
	var ranges []seqRange
	unseen := false
	onlySeen := false
	all := false
	for !p.eof() {
		p.skipSpace()
		if p.eof() {
			break
		}
		key := strings.ToUpper(p.atom())
		switch key {
		case "CHARSET":
			p.skipSpace()
			_, _ = p.astring()
		case "ALL":
			all = true
		case "SEEN":
			onlySeen = true
		case "UNSEEN":
			unseen = true
		case "UID":
			p.skipSpace()
			v := p.atom()
			ranges = append(ranges, parseSeqSet(v, int(ss.mb.msgs[len(ss.mb.msgs)-1].uid))...)
		default:
			// Unknown search keys are ignored in the beta.
		}
	}
	var out []string
	for i := range ss.mb.msgs {
		m := &ss.mb.msgs[i]
		ok := true
		if len(ranges) > 0 {
			ok = inSeqSet(ranges, int(m.uid))
		}
		if unseen && ss.seen[m.seq] {
			ok = false
		}
		if onlySeen && !ss.seen[m.seq] {
			ok = false
		}
		if !all && len(ranges) == 0 && !unseen && !onlySeen {
			ok = false
		}
		if ok {
			out = append(out, strconv.Itoa(m.seq))
		}
	}
	if len(out) == 0 {
		ss.writeLine("* SEARCH")
	} else {
		ss.writeLine("* SEARCH " + strings.Join(out, " "))
	}
	ss.writeLine(tag + " OK SEARCH completed")
}

// imapEnvelope builds an ENVELOPE structure from the raw headers.
func imapEnvelope(raw []byte) string {
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	h := msg.Header
	if err != nil {
		h = mail.Header{}
	}
	get := func(name string) string {
		return strings.TrimSpace(h.Get(name))
	}
	addr := func(v string) string {
		if v == "" {
			return "NIL"
		}
		list, err := mail.ParseAddressList(v)
		if err != nil || len(list) == 0 {
			a, err2 := mail.ParseAddress(v)
			if err2 != nil {
				return "NIL"
			}
			list = []*mail.Address{a}
		}
		var b strings.Builder
		b.WriteString("(")
		for i, a := range list {
			if i > 0 {
				b.WriteString(" ")
			}
			n := "NIL"
			if a.Name != "" {
				n = imapQuoted(a.Name)
			}
			local, host := "", ""
			if j := strings.LastIndexByte(a.Address, '@'); j >= 0 {
				local, host = a.Address[:j], a.Address[j+1:]
			} else {
				local = a.Address
			}
			b.WriteString("((" + n + " NIL " + imapQuoted(local) + " " + imapQuoted(host) + "))")
		}
		b.WriteString(")")
		return b.String()
	}
	str := func(v string) string {
		if v == "" {
			return "NIL"
		}
		return imapQuoted(v)
	}
	from := get("From")
	sender := get("Sender")
	if sender == "" {
		sender = from
	}
	replyTo := get("Reply-To")
	if replyTo == "" {
		replyTo = from
	}
	return "(" + str(get("Date")) + " " + str(get("Subject")) + " " +
		addr(from) + " " + addr(sender) + " " + addr(replyTo) + " " +
		addr(get("To")) + " " + addr(get("Bcc")) + " " + addr(get("Cc")) + " " +
		str(get("In-Reply-To")) + " " + str(get("Message-ID")) + ")"
}

// imapQuoted quotes a string as an IMAP quoted string when possible,
// falling back to a literal block for 8-bit or control content.
func imapQuoted(v string) string {
	if !strings.ContainsAny(v, "\r\n\x00") && isASCII(v) && len(v) < 512 {
		var b strings.Builder
		b.WriteByte('"')
		for _, r := range v {
			if r == '"' || r == '\\' {
				b.WriteByte('\\')
			}
			b.WriteRune(r)
		}
		b.WriteByte('"')
		return b.String()
	}
	return "{" + strconv.Itoa(len(v)) + "}\r\n" + v
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

// imapParser is a small IMAP argument tokenizer: atoms, quoted strings,
// literals ({n}\r\n data), parenthesised lists and raw remainders.
type imapParser struct {
	ss *imapSession
	b  string
	i  int
}

func (p *imapParser) eof() bool { return p.i >= len(p.b) }

func (p *imapParser) skipSpace() {
	for p.i < len(p.b) && (p.b[p.i] == ' ' || p.b[p.i] == '\t') {
		p.i++
	}
}

func (p *imapParser) atom() string {
	start := p.i
	for p.i < len(p.b) && !strings.ContainsRune(" ()[]\"{", rune(p.b[p.i])) {
		p.i++
	}
	return p.b[start:p.i]
}

func (p *imapParser) quoted() (string, error) {
	// p.b[p.i] == '"'
	var b strings.Builder
	p.i++
	for p.i < len(p.b) {
		ch := p.b[p.i]
		if ch == '\\' && p.i+1 < len(p.b) {
			b.WriteByte(p.b[p.i+1])
			p.i += 2
			continue
		}
		if ch == '"' {
			p.i++
			return b.String(), nil
		}
		b.WriteByte(ch)
		p.i++
	}
	return "", errors.New("unterminated quoted string")
}

func (p *imapParser) astring() (string, error) {
	p.skipSpace()
	if p.eof() {
		return "", errors.New("missing argument")
	}
	switch p.b[p.i] {
	case '"':
		return p.quoted()
	case '{':
		// {n}\r\n or {n+}\r\n literal; the octets follow on the socket,
		// which buffered them inside ss.r already if the client sent
		// them in the same TCP segment. Synchronised literals arrive
		// after the continuation round-trip handled by readLiteral.
		end := strings.IndexByte(p.b[p.i:], '}')
		if end < 0 {
			return "", errors.New("bad literal")
		}
		numStr := p.b[p.i+1 : p.i+end]
		numStr = strings.TrimSuffix(numStr, "+")
		n, err := strconv.Atoi(numStr)
		if err != nil {
			return "", errors.New("bad literal size")
		}
		// Skip the literal text from the command buffer if it was
		// sent as part of the same stream: readLine already captured
		// everything up to the first newline, so the octets are read
		// from the socket directly.
		data, err := p.ss.readLiteral(n)
		if err != nil {
			return "", err
		}
		p.i += end + 1
		// If the client sent the literal plus the rest of the command
		// line in one write, the remainder of the line was already
		// consumed by the previous readLine call; nothing more to do.
		return string(data), nil
	default:
		return p.atom(), nil
	}
}

// fetchItems parses the FETCH item list, expanding ALL/FAST/FULL macros
// and mapping BODY[...] sections to SECTION items.
func (p *imapParser) fetchItems() ([]fetchItem, error) {
	p.skipSpace()
	if p.eof() {
		return nil, errors.New("missing fetch items")
	}
	var out []fetchItem
	if p.b[p.i] != '(' {
		// A single item or macro without parentheses.
		items, err := p.fetchItemList(true)
		return items, err
	}
	p.i++ // consume '('
	for {
		p.skipSpace()
		if p.eof() {
			return nil, errors.New("unterminated fetch list")
		}
		if p.b[p.i] == ')' {
			p.i++
			return out, nil
		}
		items, err := p.fetchItemList(false)
		if err != nil {
			return nil, err
		}
		out = append(out, items...)
	}
}

func (p *imapParser) fetchItemList(single bool) ([]fetchItem, error) {
	var out []fetchItem
	add := func(it fetchItem) {
		out = append(out, it)
	}
	for {
		p.skipSpace()
		if p.eof() {
			if single {
				return out, nil
			}
			return out, errors.New("unterminated fetch list")
		}
		if !single && p.b[p.i] == ')' {
			return out, nil
		}
		name := strings.ToUpper(p.atom())
		switch name {
		case "ALL":
			add(fetchItem{kind: "FLAGS"})
			add(fetchItem{kind: "INTERNALDATE"})
			add(fetchItem{kind: "RFC822SIZE"})
			add(fetchItem{kind: "ENVELOPE"})
		case "FAST":
			add(fetchItem{kind: "FLAGS"})
			add(fetchItem{kind: "INTERNALDATE"})
			add(fetchItem{kind: "RFC822SIZE"})
		case "FULL":
			add(fetchItem{kind: "FLAGS"})
			add(fetchItem{kind: "INTERNALDATE"})
			add(fetchItem{kind: "RFC822SIZE"})
			add(fetchItem{kind: "ENVELOPE"})
			add(fetchItem{kind: "BODY"})
		case "UID", "FLAGS", "INTERNALDATE", "RFC822.SIZE", "RFC822", "RFC822.HEADER", "RFC822.TEXT", "ENVELOPE":
			k := strings.ReplaceAll(name, ".", "")
			if name == "RFC822.SIZE" {
				k = "RFC822SIZE"
			}
			add(fetchItem{kind: k})
		case "BODY", "BODY.PEEK", "BODYSTRUCTURE":
			if name == "BODYSTRUCTURE" {
				add(fetchItem{kind: "BODYSTRUCTURE"})
				continue
			}
			if p.i < len(p.b) && p.b[p.i] == '[' {
				it, err := p.section(name == "BODY.PEEK")
				if err != nil {
					return nil, err
				}
				add(it)
				continue
			}
			add(fetchItem{kind: "BODY"})
		default:
			// Unknown item: skip it, keep the response valid.
			if p.i < len(p.b) && p.b[p.i] == '[' {
				if _, err := p.section(false); err != nil {
					return nil, err
				}
			}
		}
		if single {
			return out, nil
		}
	}
}

func (p *imapParser) section(peek bool) (fetchItem, error) {
	// p.b[p.i] == '['
	start := p.i + 1
	depth := 0
	i := p.i
	for i < len(p.b) {
		switch p.b[i] {
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 {
				inner := p.b[start:i]
				p.i = i + 1
				return parseSection(inner, peek)
			}
		}
		i++
	}
	return fetchItem{}, errors.New("unterminated BODY section")
}

func parseSection(inner string, peek bool) (fetchItem, error) {
	inner = strings.TrimSpace(inner)
	// Drop any partial request suffix like <0.100>.
	if j := strings.IndexByte(inner, '<'); j >= 0 {
		inner = strings.TrimSpace(inner[:j])
	}
	upper := strings.ToUpper(inner)
	switch {
	case upper == "":
		return fetchItem{kind: "SECTION", section: "", peek: peek}, nil
	case upper == "HEADER":
		return fetchItem{kind: "SECTION", section: "HEADER", peek: peek}, nil
	case upper == "TEXT":
		return fetchItem{kind: "SECTION", section: "TEXT", peek: peek}, nil
	case strings.HasPrefix(upper, "HEADER.FIELDS.NOT"):
		fields, err := parseFieldList(strings.TrimSpace(inner[len("HEADER.FIELDS.NOT"):]))
		return fetchItem{kind: "SECTION", section: "HEADER.FIELDS.NOT", fields: fields, peek: peek}, err
	case strings.HasPrefix(upper, "HEADER.FIELDS"):
		fields, err := parseFieldList(strings.TrimSpace(inner[len("HEADER.FIELDS"):]))
		return fetchItem{kind: "SECTION", section: "HEADER.FIELDS", fields: fields, peek: peek}, err
	case len(inner) > 0 && inner[0] >= '0' && inner[0] <= '9':
		// MIME part selectors are not supported in the beta.
		return fetchItem{kind: "SECTION", section: "MIME-PART", peek: peek}, nil
	default:
		return fetchItem{kind: "SECTION", section: upper, peek: peek}, nil
	}
}

func parseFieldList(v string) ([]string, error) {
	v = strings.TrimSpace(v)
	if !strings.HasPrefix(v, "(") || !strings.HasSuffix(v, ")") {
		return nil, errors.New("bad header field list")
	}
	v = strings.TrimSpace(v[1 : len(v)-1])
	if v == "" {
		return []string{}, nil
	}
	return strings.Fields(v), nil
}
