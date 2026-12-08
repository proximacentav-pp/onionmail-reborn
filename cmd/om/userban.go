package main

import (
	"bufio"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"onionmail/internal/omcore"
)

// `om user ban` restricts a mailbox across selected channels, revokes the
// active sessions in those channels and notifies the user with a
// machine-readable email. The command is idempotent, auditable and
// reversible via `om user unban`.
//
// Enforcement model in this fork: the Go front (internal/front) is the
// enforcement point the CLI can reach across processes. The ban policy is
// persisted in the "bans" key of the shared state file (/etc/onionmail/
// om.json); the front re-reads that file on every request (mtime-cached),
// keeps webmail sign-in and mailbox reading available for any banned user
// and blocks sending when smtp/web-mail-out are in scope. Channels that
// terminate inside the unmodified upstream Java backend (direct POP3
// logins, direct SMTP AUTH, inbound SMTP) cannot be intercepted without
// violating the AGENT.md invariant "the Java backend is never forked or
// modified": their reject rules are recorded in the ban policy and in the
// audit log, and per_scope_result marks them "recorded" instead of
// "revoked". A real enforcement failure (policy could not be persisted)
// marks every channel "failed" and exits 1 while the ban stays active.

// Canonical ban scope values in report order. --scope accepts the aliases
// "web-mail" (in + out) and "all"; the stored policy always uses the four
// canonical values below.
const (
	banScopePop3       = "pop3"
	banScopeSMTP       = "smtp"
	banScopeWebMailIn  = "web-mail-in"
	banScopeWebMailOut = "web-mail-out"
)

var banScopeAll = []string{banScopePop3, banScopeSMTP, banScopeWebMailIn, banScopeWebMailOut}

// Every ban/unban action is performed by the sysop administrator account:
// the CLI has no other actor identity, so banActor is fixed by design.
const banActor = "sysop"

// Service/system accounts the safety guards refuse to ban without --force.
// "sysop" is both the invoking administrator and the last remaining admin
// of the server; "server" is the built-in service mailbox.
var banServiceAccounts = map[string]bool{
	"server": true,
	"sysop":  true,
}

// Hooks and paths overridden by tests; the defaults are the production
// values. banNotifyDelay implements the mandatory 3 second window between
// the notification email and the activation of the ban.
var (
	banNotifyDelay = 3 * time.Second
	banAuditPath   = "/var/lib/onionmail/ban-audit.jsonl"
	banSendMail    = deliverBanEmail
	banNow         = time.Now
)

// banSMTPAddr is the loopback SMTP listener of the upstream server; the
// notification email is submitted there like the web front does.
const banSMTPAddr = "127.0.0.1:20025"

const banISOUTC = "2006-01-02T15:04:05Z"

// banTargetRe accepts the structural part of a mailbox name (the reserved
// name check of validateMailName is intentionally NOT applied here: the
// system accounts "server" and "sysop" exist on the server and must reach
// the safety guards, which print an explicit refusal reason).
var banTargetRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{1,14}[a-z0-9]$`)

var banDurationRe = regexp.MustCompile(`^([0-9]+)([dhmy])$`)
var banNegativeDurationRe = regexp.MustCompile(`^-[0-9]+[dhmy]$`)

// banDurationMaxN keeps the duration arithmetic inside safe bounds.
const banDurationMaxN = 1000000

// banTarget is the resolved subject of a ban or unban.
type banTarget struct {
	login   string   // canonical mailbox login (local part)
	address string   // login@<onion>, the canonical onion address
	aliases []string // exit/VMAT logins mapped to this mailbox
	vmat    string   // canonical VMAT address (exit login @ exit domain)
}

// parseBanDuration implements the --duration grammar:
// <N><d|h|m|y> with N > 0, plus the forever tokens -1, inf, infinity and
// forever (case-insensitive). 0, negative values with a unit (-1y, -2d)
// and malformed strings are rejected with a clear error. Forever bans
// carry no expiry (expires_at = null); a year is applied with AddDate so
// huge year counts never overflow time.Duration.
func parseBanDuration(spec string) (d time.Duration, years int, forever bool, err error) {
	s := strings.ToLower(strings.TrimSpace(spec))
	if s == "" {
		return 0, 0, false, errors.New("duration is required")
	}
	switch s {
	case "-1", "inf", "infinity", "forever":
		return 0, 0, true, nil
	}
	if banNegativeDurationRe.MatchString(s) {
		return 0, 0, false, fmt.Errorf("negative durations are not supported: %s", spec)
	}
	if s == "0" || s == "-0" {
		return 0, 0, false, errors.New("duration must be greater than zero")
	}
	m := banDurationRe.FindStringSubmatch(s)
	if m == nil {
		return 0, 0, false, fmt.Errorf("malformed duration %q: use <N>d|h|m|y with N > 0, or -1|inf|infinity|forever", spec)
	}
	n, cerr := strconv.Atoi(m[1])
	if cerr != nil || n > banDurationMaxN {
		return 0, 0, false, fmt.Errorf("duration value out of range: %s (1..%d)", m[1], banDurationMaxN)
	}
	if n == 0 {
		return 0, 0, false, errors.New("duration must be greater than zero")
	}
	switch m[2] {
	case "m":
		d = time.Duration(n) * time.Minute
	case "h":
		d = time.Duration(n) * time.Hour
	case "d":
		d = time.Duration(n) * 24 * time.Hour
	case "y":
		years = n
	}
	return d, years, false, nil
}

// resolveBanScope turns a --scope list into the canonical scope values,
// expanding "web-mail" to web-mail-in + web-mail-out and "all" to every
// channel. Channels NOT listed stay fully available. The result keeps the
// canonical report order; duplicates are collapsed.
func resolveBanScope(list string) ([]string, error) {
	want := map[string]bool{}
	for _, p := range strings.Split(list, ",") {
		switch p = strings.ToLower(strings.TrimSpace(p)); p {
		case "":
			continue
		case "all":
			for _, v := range banScopeAll {
				want[v] = true
			}
		case "web-mail":
			want[banScopeWebMailIn] = true
			want[banScopeWebMailOut] = true
		case banScopePop3, banScopeSMTP, banScopeWebMailIn, banScopeWebMailOut:
			want[p] = true
		default:
			return nil, fmt.Errorf("unknown scope value %q (allowed: pop3, smtp, web-mail, web-mail-in, web-mail-out, all)", p)
		}
	}
	if len(want) == 0 {
		return nil, errors.New("empty scope: list at least one channel (pop3, smtp, web-mail, web-mail-in, web-mail-out, all)")
	}
	out := make([]string, 0, len(want))
	for _, v := range banScopeAll {
		if want[v] {
			out = append(out, v)
		}
	}
	return out, nil
}

// normalizeBanTarget accepts a bare username (the part before @) as well
// as a full address: user@<onion> is the canonical form, user@<exit
// domain> resolves to the main login through the alias lookup, and any
// other domain is refused. The returned login keeps only the structural
// mailbox-name rules; reserved names reach the safety guards.
func normalizeBanTarget(arg, onion string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(arg))
	if s == "" {
		return "", errors.New("username is required")
	}
	if i := strings.IndexByte(s, '@'); i >= 0 {
		local, domain := s[:i], s[i+1:]
		switch {
		case domain == omcore.ExitDomain:
			// An exit (VMAT) address: the login is resolved to the main
			// mailbox by resolveBanTarget.
			s = local
		case onion != "" && domain == onion:
			s = local
		case onion != "":
			return "", fmt.Errorf("unknown domain %q: this server is %s", domain, onion)
		default:
			return "", fmt.Errorf("unknown domain %q", domain)
		}
	}
	if !banTargetRe.MatchString(s) {
		return "", errors.New("invalid username: 3-16 chars, Latin letters/digits/._-, no @")
	}
	return s, nil
}

// resolveExitLogin maps an exit (alias) login to its main mailbox: the
// webmail registry is the first source, the control port "alias" command
// the fallback for aliases registered outside the registry.
func resolveExitLogin(arg string) string {
	users := registryUsers()
	if users != nil {
		if _, ok := users[arg]; ok {
			return arg
		}
		for login, entry := range users {
			if registryStr(entry, "exit") == arg {
				return login
			}
		}
	}
	line, err := omcore.ControlCommand("alias "+arg, 30*time.Second)
	if err == nil && strings.HasPrefix(line, "+OK ") {
		if main := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(line, "+OK "))); omUserRe.MatchString(main) {
			return main
		}
	}
	return ""
}

// resolveBanTarget resolves the command line subject into the canonical
// login, address, alias list and VMAT address, verifying the mailbox with
// the control port "vrfy" command.
func resolveBanTarget(arg string) (banTarget, error) {
	st := omcore.LoadState()
	onion := strings.TrimSpace(omcore.Str(st, "onion"))
	login, err := normalizeBanTarget(arg, onion)
	if err != nil {
		return banTarget{}, err
	}
	if resolved := resolveExitLogin(login); resolved != "" {
		login = resolved
	}
	// The server itself is the source of truth: unknown users exit 2.
	line, err := omcore.ControlCommand("vrfy "+login, 30*time.Second)
	if err != nil {
		return banTarget{}, err
	}
	if !strings.HasPrefix(line, "+OK") {
		return banTarget{}, fmt.Errorf("user %s not found", login)
	}
	t := banTarget{login: login}
	if onion != "" {
		t.address = login + "@" + onion
	} else {
		t.address = login
	}
	if entry := registryEntry(login); entry != nil {
		if exit := strings.ToLower(registryStr(entry, "exit")); exit != "" && exit != login {
			t.aliases = []string{exit}
			t.vmat = exit + "@" + omcore.ExitDomain
		}
	}
	if t.vmat == "" {
		t.vmat = t.address
	}
	return t, nil
}

// banGuardReasons returns the explicit refusal reasons of the safety
// guards for the given target. An empty slice means the ban may proceed.
func banGuardReasons(login string) []string {
	var out []string
	if login == banActor {
		out = append(out, banActor+" is the invoking administrator and the last remaining admin of this server")
	}
	if banServiceAccounts[login] {
		out = append(out, login+" is a service/system account")
	}
	return out
}

// newBanID returns a fresh RFC 4122 version 4 UUID: the sole correlation
// key between the notification email, the state and the audit log.
func newBanID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand never fails on Linux; a hard failure must not
		// silently reuse IDs.
		panic("om user ban: cannot generate ban_id: " + err.Error())
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// banExpiry computes the absolute expiry time for the parsed duration.
func banExpiry(now time.Time, forever bool, d time.Duration, years int) *time.Time {
	if forever {
		return nil
	}
	var t time.Time
	if years > 0 {
		t = now.AddDate(years, 0, 0)
	} else {
		t = now.Add(d)
	}
	return &t
}

// banEmailBody renders the machine-readable notification body: key=value,
// one per line, ISO 8601 UTC timestamps. restricted contains exactly the
// resolved scope values, comma-separated without spaces; expires="never"
// for forever bans; reason="no-reason" when omitted.
func banEmailBody(onion, banID string, when time.Time, reason string, expires *time.Time, scope []string, address, vmat string) string {
	exp := "never"
	if expires != nil {
		exp = expires.UTC().Format(banISOUTC)
	}
	lines := []string{
		`server_onion_domain="` + onion + `"`,
		`ban_id="` + banID + `"`,
		`time="` + when.UTC().Format(banISOUTC) + `"`,
		`reason="` + reason + `"`,
		`expires="` + exp + `"`,
		`restricted="` + strings.Join(scope, ",") + `"`,
		`user_name="` + address + `"`,
		`user_name_vmat="` + vmat + `"`,
		`banned_by="` + banActor + `"`,
	}
	return strings.Join(lines, "\r\n") + "\r\n"
}

// banAuditEntry is one append-only audit record; every state transition
// writes exactly one entry.
type banAuditEntry struct {
	Event          string            `json:"event"`
	BanID          string            `json:"ban_id"`
	Actor          string            `json:"actor"`
	Target         string            `json:"target"`
	Aliases        []string          `json:"aliases"`
	Reason         string            `json:"reason"`
	Scope          []string          `json:"scope"`
	Duration       string            `json:"duration"`
	ExpiresAt      *string           `json:"expires_at"`
	RequestedAt    string            `json:"requested_at"`
	NotifiedAt     *string           `json:"notified_at"`
	AppliedAt      *string           `json:"applied_at"`
	DeliveryResult string            `json:"delivery_result"`
	State          string            `json:"state"`
	PerScopeResult map[string]string `json:"per_scope_result"`
}

// appendBanAudit appends one JSON line to the audit log. Entries are
// append-only: existing lines are never rewritten.
func appendBanAudit(e banAuditEntry) error {
	if err := os.MkdirAll(filepath.Dir(banAuditPath), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(banAuditPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	return err
}

// banResult is the stable JSON shape of both ban and unban results.
type banResult struct {
	Command        string            `json:"command"`
	User           string            `json:"user"`
	UserNameVMAT   string            `json:"user_name_vmat"`
	Aliases        []string          `json:"aliases"`
	Scope          []string          `json:"scope"`
	Duration       string            `json:"duration"`
	ExpiresAt      *string           `json:"expires_at"`
	BanID          string            `json:"ban_id"`
	State          string            `json:"state"`
	DeliveryResult string            `json:"delivery_result"`
	PerScopeResult map[string]string `json:"per_scope_result"`
	RequestedAt    string            `json:"requested_at"`
	NotifiedAt     string            `json:"notified_at,omitempty"`
	AppliedAt      string            `json:"applied_at,omitempty"`
	AlreadyBanned  bool              `json:"already_banned"`
	DryRun         bool              `json:"dry_run"`
}

// banScopeStatus returns the per-channel result map of a fresh ban:
// "revoked" for channels the Go front enforces, "recorded" for channels
// terminating in the unmodifiable upstream Java backend (policy is
// persisted and audited, enforcement follows when upstream grows the
// needed hooks).
func banScopeStatus(scope []string) map[string]string {
	out := make(map[string]string, len(scope))
	for _, ch := range scope {
		switch ch {
		case banScopeSMTP, banScopeWebMailOut:
			out[ch] = "revoked"
		default:
			out[ch] = "recorded"
		}
	}
	return out
}

// banRecord builds the persisted policy record for one ban.
func banRecord(login string, t banTarget, scope []string, reason, duration string, expires *time.Time, banID string, requested, notified time.Time, delivery string, perScope map[string]string) map[string]any {
	rec := map[string]any{
		"login":            login,
		"target":           t.address,
		"aliases":          t.aliases,
		"scope":            scope,
		"reason":           reason,
		"duration":         duration,
		"state":            "active",
		"ban_id":           banID,
		"actor":            banActor,
		"requested_at":     requested.UTC().Format(banISOUTC),
		"notified_at":      notified.UTC().Format(banISOUTC),
		"delivery_result":  delivery,
		"per_scope_result": perScope,
	}
	if expires != nil {
		rec["expires_at"] = expires.UTC().Format(banISOUTC)
	} else {
		rec["expires_at"] = nil
	}
	return rec
}

// saveBanRecord persists one ban record into the "bans" key of the shared
// state file. The front re-reads that file on every request, so the policy
// becomes effective immediately, without restarting anything.
func saveBanRecord(rec map[string]any) error {
	login, _ := rec["login"].(string)
	if login == "" {
		return errors.New("ban record has no login")
	}
	return omcore.UpdateState(func(st omcore.State) error {
		bans, _ := st["bans"].(map[string]any)
		if bans == nil {
			bans = map[string]any{}
		}
		bans[login] = rec
		st["bans"] = bans
		return nil
	})
}

// matchBanLogin reports whether one ban record covers the given login:
// the canonical login or (when aliases are included) one of its aliases.
func matchBanLogin(rec map[string]any, login string) bool {
	if l, _ := rec["login"].(string); l == login {
		return true
	}
	return containsStr(banRecordAliases(rec), login)
}

// banNotExpired reports whether a record is still inside its validity
// window: an empty or null expires_at is a forever ban.
func banNotExpired(rec map[string]any, now time.Time) bool {
	exp, _ := rec["expires_at"].(string)
	if exp == "" {
		return true
	}
	t, err := time.Parse(time.RFC3339, exp)
	if err != nil {
		return true
	}
	return now.Before(t)
}

// activeBanRecord returns the active ban covering login, if any.
func activeBanRecord(bans map[string]any, login string, now time.Time) (map[string]any, bool) {
	for _, v := range bans {
		rec, ok := v.(map[string]any)
		if !ok {
			continue
		}
		if st, _ := rec["state"].(string); st != "active" {
			continue
		}
		if !banNotExpired(rec, now) {
			continue
		}
		if matchBanLogin(rec, login) {
			return rec, true
		}
	}
	return nil, false
}

// loadBans returns the persisted ban policy map (empty when none yet).
func loadBans() map[string]any {
	st := omcore.LoadState()
	bans, _ := st["bans"].(map[string]any)
	if bans == nil {
		return map[string]any{}
	}
	return bans
}

// banMailerCredentials picks the SMTP credentials used to submit the
// notification email: the service mailbox when the web front stores its
// credentials, otherwise the target's own credentials - delivery happens
// before the ban becomes active, so they still authenticate.
func banMailerCredentials(targetLogin string) (user, pass string, ok bool) {
	if e := registryEntry("server"); e != nil {
		if p := registryCredential(e, "smtp"); p != "" {
			return "server", p, true
		}
	}
	if e := registryEntry(targetLogin); e != nil {
		if p := registryCredential(e, "smtp"); p != "" {
			return targetLogin, p, true
		}
	}
	return "", "", false
}

// banSMTPConn is a minimal loopback SMTP submission client mirroring the
// web front's client: EHLO, STARTTLS, EHLO, AUTH, message, QUIT.
type banSMTPConn struct {
	c net.Conn
	r *bufio.Reader
	w *bufio.Writer
}

func banSMTPResponse(r *bufio.Reader) (string, error) {
	var out strings.Builder
	for {
		line, err := r.ReadString('\n')
		out.WriteString(line)
		if err != nil || len(line) < 4 || line[3] != '-' {
			break
		}
	}
	text := out.String()
	code := ""
	if len(text) >= 3 {
		code = text[:3]
	}
	if !strings.HasPrefix(code, "2") && !strings.HasPrefix(code, "3") {
		return text, errors.New(strings.TrimSpace(text))
	}
	return text, nil
}

func (s *banSMTPConn) cmd(cmd string) error {
	if _, err := s.w.WriteString(cmd + "\r\n"); err != nil {
		return err
	}
	if err := s.w.Flush(); err != nil {
		return err
	}
	_, err := banSMTPResponse(s.r)
	return err
}

func (s *banSMTPConn) ehlo() (map[string]bool, error) {
	if _, err := s.w.WriteString("EHLO localhost\r\n"); err != nil {
		return nil, err
	}
	if err := s.w.Flush(); err != nil {
		return nil, err
	}
	text, err := banSMTPResponse(s.r)
	if err != nil {
		return nil, err
	}
	caps := map[string]bool{}
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimSpace(l)
		if len(l) > 4 {
			l = l[4:]
		}
		if i := strings.IndexByte(strings.ToUpper(l), ' '); i >= 0 {
			l = l[:i]
		}
		if l != "" {
			caps[strings.ToUpper(l)] = true
		}
	}
	return caps, nil
}

func (s *banSMTPConn) auth(user, pass string, caps map[string]bool) error {
	if caps["PLAIN"] || !caps["LOGIN"] {
		token := base64.StdEncoding.EncodeToString([]byte("\x00" + user + "\x00" + pass))
		if _, err := s.w.WriteString("AUTH PLAIN " + token + "\r\n"); err == nil {
			if err = s.w.Flush(); err == nil {
				if _, e := banSMTPResponse(s.r); e == nil {
					return nil
				}
			}
		}
	}
	if err := s.cmd("AUTH LOGIN"); err != nil {
		return err
	}
	if err := s.cmd(base64.StdEncoding.EncodeToString([]byte(user))); err != nil {
		return err
	}
	return s.cmd(base64.StdEncoding.EncodeToString([]byte(pass)))
}

func (s *banSMTPConn) close() { _ = s.c.Close() }

// deliverBanEmail submits the notification email to the local SMTP
// listener of the upstream server (STARTTLS, like the web front).
func deliverBanEmail(from, to, subject, body string) error {
	user, pass, ok := banMailerCredentials(targetLoginOf(to))
	if !ok {
		return errors.New("no SMTP credentials available for the notification")
	}
	c, err := net.DialTimeout("tcp", banSMTPAddr, 30*time.Second)
	if err != nil {
		return err
	}
	s := &banSMTPConn{c: c, r: bufio.NewReader(c), w: bufio.NewWriter(c)}
	defer s.close()
	_ = c.SetDeadline(time.Now().Add(60 * time.Second))
	if _, err := banSMTPResponse(s.r); err != nil {
		return err
	}
	if _, err := s.ehlo(); err != nil {
		return err
	}
	if err := s.cmd("STARTTLS"); err != nil {
		return err
	}
	tc := tls.Client(c, &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12})
	if err := tc.Handshake(); err != nil {
		return err
	}
	s.c, s.r, s.w = tc, bufio.NewReader(tc), bufio.NewWriter(tc)
	caps, err := s.ehlo()
	if err != nil {
		return err
	}
	if err := s.auth(user, pass, caps); err != nil {
		return err
	}
	if err := s.cmd("MAIL FROM:<" + from + ">"); err != nil {
		return err
	}
	if err := s.cmd("RCPT TO:<" + to + ">"); err != nil {
		return err
	}
	if err := s.cmd("DATA"); err != nil {
		return err
	}
	msg := "From: " + from + "\r\n" +
		"To: " + to + "\r\n" +
		"Subject: " + subject + "\r\n" +
		"Date: " + banNow().Format(time.RFC1123Z) + "\r\n" +
		"Message-ID: <" + newBanID() + "@" + from[strings.IndexByte(from, '@')+1:] + ">\r\n" +
		"MIME-Version: 1.0\r\n" +
		"Content-Type: text/plain; charset=utf-8\r\n" +
		"Content-Transfer-Encoding: 8bit\r\n" +
		"\r\n" + body
	if _, err := s.w.WriteString(msg); err != nil {
		return err
	}
	if err := s.w.Flush(); err != nil {
		return err
	}
	if err := s.cmd("."); err != nil {
		return err
	}
	_, _ = s.w.WriteString("QUIT\r\n")
	_ = s.w.Flush()
	return nil
}

// targetLoginOf extracts the mailbox login from a local address.
func targetLoginOf(address string) string {
	if i := strings.IndexByte(address, '@'); i >= 0 {
		return address[:i]
	}
	return address
}

// userBanCmd implements "om user ban".
func userBanCmd(args []string) int {
	target := ""
	reason := "no-reason"
	duration := "forever"
	scopeStr := "all"
	includeAliases := true
	dryRun, yes, jsonOut, force := false, false, false, false
	next := func(i *int) (string, bool) {
		if *i+1 >= len(args) {
			return "", false
		}
		*i++
		return args[*i], true
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case target == "" && !strings.HasPrefix(a, "-"):
			target = a
		case a == "--reason" || strings.HasPrefix(a, "--reason="):
			v := strings.TrimPrefix(a, "--reason=")
			if a == "--reason" {
				var ok bool
				if v, ok = next(&i); !ok {
					fmt.Fprintln(os.Stderr, "om user ban: --reason requires a value")
					return 1
				}
			}
			reason = strings.TrimSpace(v)
		case a == "--duration" || strings.HasPrefix(a, "--duration="):
			v := strings.TrimPrefix(a, "--duration=")
			if a == "--duration" {
				var ok bool
				if v, ok = next(&i); !ok {
					fmt.Fprintln(os.Stderr, "om user ban: --duration requires a value")
					return 1
				}
			}
			duration = strings.TrimSpace(v)
		case a == "--scope" || strings.HasPrefix(a, "--scope="):
			v := strings.TrimPrefix(a, "--scope=")
			if a == "--scope" {
				var ok bool
				if v, ok = next(&i); !ok {
					fmt.Fprintln(os.Stderr, "om user ban: --scope requires a value")
					return 1
				}
			}
			scopeStr = v
		case a == "--include-aliases":
			includeAliases = true
		case a == "--no-include-aliases":
			includeAliases = false
		case a == "--dry-run":
			dryRun = true
		case a == "--yes":
			yes = true
		case a == "--json":
			jsonOut = true
		case a == "--force":
			force = true
		case a == "-h" || a == "--help":
			userUsage()
			return 0
		default:
			fmt.Fprintf(os.Stderr, "om user ban: unknown argument %s\n", a)
			userUsage()
			return 1
		}
	}
	if target == "" {
		fmt.Fprintln(os.Stderr, "om user ban: username is required")
		userUsage()
		return 1
	}
	if reason == "" {
		reason = "no-reason"
	}
	if err := validateBanInput(duration, scopeStr); err != nil {
		fmt.Fprintln(os.Stderr, "om user ban: "+err.Error())
		return 2
	}
	if os.Geteuid() != 0 {
		fmt.Fprintln(os.Stderr, "om user ban: root privileges required")
		return 2
	}

	// 1. Validate arguments, permissions and safety guards; 2. resolve the
	// user, the canonical address and the aliases.
	t, err := resolveBanTarget(target)
	if err != nil {
		fmt.Fprintln(os.Stderr, "om user ban: "+err.Error())
		return 2
	}
	if !includeAliases {
		t.aliases = nil
	}
	if reasons := banGuardReasons(t.login); len(reasons) > 0 && !force {
		for _, r := range reasons {
			fmt.Fprintln(os.Stderr, "om user ban: refusing to ban "+t.login+": "+r+" (use --force to override)")
		}
		writeBanAuditSafe(banAuditEntry{
			Event: "user.ban.denied", BanID: newBanID(), Actor: banActor,
			Target: t.address, Aliases: t.aliases, Reason: reason,
			Scope: nil, Duration: duration, State: "refused",
			PerScopeResult: map[string]string{},
		})
		return 2
	}
	scope, err := resolveBanScope(scopeStr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "om user ban: "+err.Error())
		return 2
	}
	now := banNow()
	bans := loadBans()
	existing, banned := activeBanRecord(bans, t.login, now)
	if banned && !force {
		// Idempotency: keep the existing state unchanged.
		existingID, _ := existing["ban_id"].(string)
		if jsonOut {
			res := banResult{
				Command: "user ban", User: t.address, UserNameVMAT: t.vmat,
				Aliases: t.aliases, Scope: banRecordScope(existing),
				Duration:  banRecordStr(existing, "duration"),
				ExpiresAt: banRecordExpires(existing), BanID: existingID,
				State:          banRecordStr(existing, "state"),
				DeliveryResult: banRecordStr(existing, "delivery_result"),
				PerScopeResult: banRecordPerScope(existing),
				AlreadyBanned:  true,
			}
			printJSON(res)
		} else {
			fmt.Printf("already banned: %s (ban_id %s, state unchanged)\n", t.address, existingID)
		}
		return 2
	}

	dur, years, forever, err := parseBanDuration(duration)
	if err != nil {
		fmt.Fprintln(os.Stderr, "om user ban: "+err.Error())
		return 2
	}
	expires := banExpiry(now, forever, dur, years)
	banID := newBanID()
	onion := ""
	if i := strings.LastIndexByte(t.address, '@'); i >= 0 {
		onion = t.address[i+1:]
	}
	delivery := "ok"

	if dryRun {
		res := banResult{
			Command: "user ban", User: t.address, UserNameVMAT: t.vmat,
			Aliases: t.aliases, Scope: scope, Duration: duration,
			ExpiresAt: expiresPtrStr(expires), BanID: banID,
			State: "planned", DeliveryResult: "planned",
			PerScopeResult: banScopeStatus(scope),
			RequestedAt:    now.UTC().Format(banISOUTC),
			DryRun:         true,
		}
		if jsonOut {
			printJSON(res)
			return 0
		}
		printBanPlan(res, onion)
		return 0
	}

	// Confirmation prompt unless --yes.
	if !yes {
		fmt.Printf("Ban user %s (scope: %s, expiry: %s)? Y/N: ", t.address,
			strings.Join(scope, ","), expiresLabel(expiresPtrStr(expires)))
		if !readYesNo() {
			fmt.Println("Aborted. Nothing was changed.")
			return 0
		}
	}

	// 3. Audit entry: state=pending.
	if err := appendBanAudit(banAuditEntry{
		Event: "user.ban.pending", BanID: banID, Actor: banActor,
		Target: t.address, Aliases: t.aliases, Reason: reason,
		Scope: scope, Duration: duration, ExpiresAt: expiresPtrStr(expires),
		RequestedAt: now.UTC().Format(banISOUTC), State: "pending",
		PerScopeResult: map[string]string{},
	}); err != nil {
		fmt.Fprintln(os.Stderr, "om user ban: warning: audit entry not written: "+err.Error())
	}

	// 4. Send the notification email immediately: the user must find it in
	// the mailbox when the ban becomes active. Delivery failure never
	// blocks or rolls back the ban.
	notified := banNow()
	body := banEmailBody(onion, banID, notified, reason, expires, scope, t.address, t.vmat)
	subject := t.address + " has been banned"
	if err := banSendMail("server@"+onion, t.address, subject, body); err != nil {
		delivery = "failed"
		fmt.Fprintln(os.Stderr, "om user ban: warning: notification delivery failed (ban proceeds): "+err.Error())
	}

	// 5. Exactly 3 seconds so the notification lands before the inbound
	// policy starts rejecting mail for this user.
	time.Sleep(banNotifyDelay)

	// 6. Apply the ban: persist state=active; the front revokes the
	// sessions in the blocked channels when it re-reads the policy.
	perScope := banScopeStatus(scope)
	rec := banRecord(t.login, t, scope, reason, duration, expires, banID, now, notified, delivery, perScope)
	applied := banNow()
	if err := saveBanRecord(rec); err != nil {
		fmt.Fprintln(os.Stderr, "om user ban: "+err.Error())
		for ch := range perScope {
			perScope[ch] = "failed"
		}
		rec["per_scope_result"] = perScope
		_ = appendBanAudit(banAuditEntry{
			Event: "user.ban.failed", BanID: banID, Actor: banActor,
			Target: t.address, Aliases: t.aliases, Reason: reason,
			Scope: scope, Duration: duration, ExpiresAt: expiresPtrStr(expires),
			RequestedAt:    now.UTC().Format(banISOUTC),
			NotifiedAt:     ptrStr(notified.UTC().Format(banISOUTC)),
			DeliveryResult: delivery, State: "persist_failed",
			PerScopeResult: perScope,
		})
		return 1
	}

	// 7. Audit entry: state=active.
	if err := appendBanAudit(banAuditEntry{
		Event: "user.ban.active", BanID: banID, Actor: banActor,
		Target: t.address, Aliases: t.aliases, Reason: reason,
		Scope: scope, Duration: duration, ExpiresAt: expiresPtrStr(expires),
		RequestedAt:    now.UTC().Format(banISOUTC),
		NotifiedAt:     ptrStr(notified.UTC().Format(banISOUTC)),
		AppliedAt:      ptrStr(applied.UTC().Format(banISOUTC)),
		DeliveryResult: delivery, State: "active",
		PerScopeResult: perScope,
	}); err != nil {
		fmt.Fprintln(os.Stderr, "om user ban: warning: audit entry not written: "+err.Error())
	}

	// 8. Print the result.
	res := banResult{
		Command: "user ban", User: t.address, UserNameVMAT: t.vmat,
		Aliases: t.aliases, Scope: scope, Duration: duration,
		ExpiresAt: expiresPtrStr(expires), BanID: banID, State: "active",
		DeliveryResult: delivery, PerScopeResult: perScope,
		RequestedAt: now.UTC().Format(banISOUTC),
		NotifiedAt:  notified.UTC().Format(banISOUTC),
		AppliedAt:   applied.UTC().Format(banISOUTC),
	}
	if jsonOut {
		printJSON(res)
		return 0
	}
	printBanResult(res)
	return 0
}

// validateBanInput validates --duration and --scope before anything else
// touches the system: invalid values exit 2 without an audit entry.
func validateBanInput(duration, scopeStr string) error {
	if _, _, _, err := parseBanDuration(duration); err != nil {
		return err
	}
	if _, err := resolveBanScope(scopeStr); err != nil {
		return err
	}
	return nil
}

func banRecordStr(rec map[string]any, key string) string {
	s, _ := rec[key].(string)
	return s
}

func banRecordScope(rec map[string]any) []string {
	var list []any
	switch v := rec["scope"].(type) {
	case []any:
		list = v
	case []string:
		list = make([]any, len(v))
		for i, s := range v {
			list[i] = s
		}
	}
	out := make([]string, 0, len(list))
	for _, v := range list {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func banRecordExpires(rec map[string]any) *string {
	switch v := rec["expires_at"].(type) {
	case string:
		if v != "" {
			return &v
		}
	case nil:
	}
	return nil
}

func banRecordPerScope(rec map[string]any) map[string]string {
	out := map[string]string{}
	if m, ok := rec["per_scope_result"].(map[string]any); ok {
		for k, v := range m {
			if s, ok := v.(string); ok {
				out[k] = s
			}
		}
	}
	return out
}

func expiresPtrStr(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := t.UTC().Format(banISOUTC)
	return &s
}

func ptrStr(s string) *string { return &s }

func expiresLabel(t *string) string {
	if t == nil || *t == "" {
		return "never"
	}
	return *t
}

func printJSON(v any) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		fmt.Fprintln(os.Stderr, "om: cannot encode JSON output: "+err.Error())
		return
	}
	fmt.Println(string(b))
}

func printBanPlan(res banResult, onion string) {
	fmt.Println("dry-run: nothing will be changed")
	fmt.Println("user: " + res.User)
	if len(res.Aliases) > 0 {
		fmt.Println("aliases: " + strings.Join(res.Aliases, ", "))
	} else {
		fmt.Println("aliases: none")
	}
	fmt.Println("vmat: " + res.UserNameVMAT)
	fmt.Println("scope: " + strings.Join(res.Scope, ","))
	fmt.Println("duration: " + res.Duration)
	fmt.Println("expires: " + expiresLabel(res.ExpiresAt))
	fmt.Println("ban_id: " + res.BanID)
	fmt.Printf("notification: From server@%s To %s Subject %q\n", onion, res.User, res.User+" has been banned")
	fmt.Println("steps: audit pending -> notify -> wait 3s -> revoke sessions -> audit active")
	fmt.Println("per-channel: " + perScopeLabel(res.PerScopeResult))
}

func perScopeLabel(m map[string]string) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sortStrings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+m[k])
	}
	return strings.Join(parts, ", ")
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

func printBanResult(res banResult) {
	fmt.Println("user: " + res.User)
	if len(res.Aliases) > 0 {
		fmt.Println("aliases: " + strings.Join(res.Aliases, ", "))
	} else {
		fmt.Println("aliases: none")
	}
	fmt.Println("scope: " + strings.Join(res.Scope, ","))
	fmt.Println("duration: " + res.Duration)
	fmt.Println("expires: " + expiresLabel(res.ExpiresAt))
	fmt.Println("ban_id: " + res.BanID)
	fmt.Println("delivery: " + res.DeliveryResult)
	fmt.Println("per-channel: " + perScopeLabel(res.PerScopeResult))
	fmt.Println("state: " + res.State)
}

// writeBanAuditSafe writes an audit entry and reports failures as a
// warning; audit problems never override the command result.
func writeBanAuditSafe(e banAuditEntry) {
	if err := appendBanAudit(e); err != nil {
		fmt.Fprintln(os.Stderr, "om user: warning: audit entry not written: "+err.Error())
	}
}

// userUnbanCmd implements "om user unban": removes the matching
// restriction, restores the channels, clears the pending expiry and
// writes the audit entry.
func userUnbanCmd(args []string) int {
	target := ""
	scopeStr := "all"
	jsonOut, force := false, false
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case target == "" && !strings.HasPrefix(a, "-"):
			target = a
		case a == "--scope" || strings.HasPrefix(a, "--scope="):
			v := strings.TrimPrefix(a, "--scope=")
			if a == "--scope" {
				if i+1 >= len(args) {
					fmt.Fprintln(os.Stderr, "om user unban: --scope requires a value")
					return 1
				}
				i++
				v = args[i]
			}
			scopeStr = v
		case a == "--force":
			force = true
		case a == "--json":
			jsonOut = true
		case a == "-h" || a == "--help":
			userUsage()
			return 0
		default:
			fmt.Fprintf(os.Stderr, "om user unban: unknown argument %s\n", a)
			userUsage()
			return 1
		}
	}
	if target == "" {
		fmt.Fprintln(os.Stderr, "om user unban: username is required")
		userUsage()
		return 1
	}
	if os.Geteuid() != 0 {
		fmt.Fprintln(os.Stderr, "om user unban: root privileges required")
		return 2
	}
	login, err := normalizeBanTarget(target, strings.TrimSpace(omcore.Str(omcore.DeriveState(), "onion")))
	if err != nil {
		fmt.Fprintln(os.Stderr, "om user unban: "+err.Error())
		return 2
	}
	now := banNow()
	bans := loadBans()
	rec, banned := activeBanRecord(bans, login, now)
	if !banned {
		writeBanAuditSafe(banAuditEntry{
			Event: "user.unban.denied", BanID: newBanID(), Actor: banActor,
			Target: login, State: "not_banned", PerScopeResult: map[string]string{},
		})
		if jsonOut {
			printJSON(banResult{
				Command: "user unban", User: login, State: "not_banned",
				Scope: []string{}, Duration: "-", PerScopeResult: map[string]string{},
			})
		} else {
			fmt.Printf("not banned: %s\n", login)
		}
		return 2
	}
	remove, err := resolveBanScope(scopeStr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "om user unban: "+err.Error())
		return 2
	}
	current := banRecordScope(rec)
	keep := make([]string, 0, len(current))
	for _, ch := range current {
		if !containsStr(remove, ch) {
			keep = append(keep, ch)
		}
	}
	removed := make([]string, 0, len(current))
	for _, ch := range current {
		if containsStr(remove, ch) {
			removed = append(removed, ch)
		}
	}
	banID := banRecordStr(rec, "ban_id")
	if len(removed) == 0 && !force {
		fmt.Fprintf(os.Stderr, "om user unban: none of the requested channels is banned for %s (banned: %s)\n",
			login, strings.Join(current, ","))
		return 2
	}
	applied := banNow()
	perScope := map[string]string{}
	for _, ch := range removed {
		perScope[ch] = "restored"
	}
	state := "removed"
	if len(keep) > 0 {
		// Partial unban: the remaining channels keep their original expiry.
		state = "partial"
		rec["scope"] = keep
		rec["applied_at"] = applied.UTC().Format(banISOUTC)
		rec["per_scope_result"] = banScopeStatus(keep)
	} else {
		rec["scope"] = []string{}
		rec["state"] = "removed"
		rec["expires_at"] = nil
		rec["per_scope_result"] = perScope
	}
	if err := omcore.UpdateState(func(st omcore.State) error {
		b, _ := st["bans"].(map[string]any)
		if b == nil {
			b = map[string]any{}
		}
		if len(keep) > 0 {
			b[rec["login"].(string)] = rec
		} else {
			delete(b, rec["login"].(string))
		}
		st["bans"] = b
		return nil
	}); err != nil {
		fmt.Fprintln(os.Stderr, "om user unban: "+err.Error())
		return 1
	}
	writeBanAuditSafe(banAuditEntry{
		Event: "user.unban.active", BanID: banID, Actor: banActor,
		Target: banRecordStr(rec, "target"), Aliases: banRecordAliases(rec),
		Reason: banRecordStr(rec, "reason"),
		Scope:  removed, Duration: banRecordStr(rec, "duration"),
		ExpiresAt:      banRecordExpires(rec),
		RequestedAt:    banRecordStr(rec, "requested_at"),
		AppliedAt:      ptrStr(applied.UTC().Format(banISOUTC)),
		DeliveryResult: banRecordStr(rec, "delivery_result"),
		State:          state, PerScopeResult: perScope,
	})
	res := banResult{
		Command: "user unban", User: banRecordStr(rec, "target"),
		UserNameVMAT: banRecordStr(rec, "target"),
		Aliases:      banRecordAliases(rec), Scope: removed,
		Duration:  banRecordStr(rec, "duration"),
		ExpiresAt: banRecordExpires(rec), BanID: banID, State: state,
		DeliveryResult: banRecordStr(rec, "delivery_result"),
		PerScopeResult: perScope,
		RequestedAt:    banRecordStr(rec, "requested_at"),
		AppliedAt:      applied.UTC().Format(banISOUTC),
	}
	if jsonOut {
		printJSON(res)
		return 0
	}
	fmt.Println("user: " + res.User)
	fmt.Println("unbanned scope: " + strings.Join(removed, ","))
	if len(keep) > 0 {
		fmt.Println("still banned: " + strings.Join(keep, ","))
	}
	fmt.Println("ban_id: " + banID)
	fmt.Println("per-channel: " + perScopeLabel(perScope))
	fmt.Println("state: " + state)
	return 0
}

func containsStr(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func banRecordAliases(rec map[string]any) []string {
	var out []string
	switch list := rec["aliases"].(type) {
	case []any:
		out = make([]string, 0, len(list))
		for _, v := range list {
			if s, ok := v.(string); ok {
				out = append(out, s)
			}
		}
	case []string:
		out = append([]string{}, list...)
	}
	return out
}
