package main

import (
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestParseBanDuration(t *testing.T) {
	// <N><d|h|m|y> with N > 0.
	if d, years, forever, err := parseBanDuration("30m"); err != nil || forever || years != 0 || d != 30*time.Minute {
		t.Fatalf("parseBanDuration(30m) = %v, %d, %v, %v", d, years, forever, err)
	}
	if d, _, _, err := parseBanDuration("2d"); err != nil || d != 48*time.Hour {
		t.Fatalf("parseBanDuration(2d) = %v, %v", d, err)
	}
	if d, _, _, err := parseBanDuration("5h"); err != nil || d != 5*time.Hour {
		t.Fatalf("parseBanDuration(5h) = %v, %v", d, err)
	}
	if _, years, _, err := parseBanDuration("1y"); err != nil || years != 1 {
		t.Fatalf("parseBanDuration(1y) years = %d, %v", years, err)
	}
	// Forever tokens.
	for _, tok := range []string{"-1", "inf", "infinity", "forever", "FOREVER", " Inf "} {
		_, _, forever, err := parseBanDuration(tok)
		if err != nil || !forever {
			t.Fatalf("parseBanDuration(%q) = forever=%v, %v", tok, forever, err)
		}
	}
	// Rejected values with distinct clear errors.
	bad := map[string]string{
		"0":             "greater than zero",
		"0d":            "greater than zero",
		"-1y":           "negative",
		"-2d":           "negative",
		"abc":           "malformed",
		"5":             "malformed",
		"12x":           "malformed",
		"1.5d":          "malformed",
		"":              "required",
		"100000000000y": "out of range",
	}
	for in, want := range bad {
		_, _, _, err := parseBanDuration(in)
		if err == nil {
			t.Fatalf("parseBanDuration(%q) = nil error", in)
		}
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("parseBanDuration(%q) = %q, want it to contain %q", in, err.Error(), want)
		}
	}
}

func TestResolveBanScope(t *testing.T) {
	if got, err := resolveBanScope("all"); err != nil || !reflect.DeepEqual(got, []string{"pop3", "smtp", "web-mail-in", "web-mail-out"}) {
		t.Fatalf("resolveBanScope(all) = %v, %v", got, err)
	}
	if got, err := resolveBanScope("pop3,smtp"); err != nil || !reflect.DeepEqual(got, []string{"pop3", "smtp"}) {
		t.Fatalf("resolveBanScope(pop3,smtp) = %v, %v", got, err)
	}
	// web-mail shorthand expands to in + out.
	if got, err := resolveBanScope("web-mail"); err != nil || !reflect.DeepEqual(got, []string{"web-mail-in", "web-mail-out"}) {
		t.Fatalf("resolveBanScope(web-mail) = %v, %v", got, err)
	}
	// Duplicates collapse, canonical order is kept, mixed forms work.
	if got, err := resolveBanScope("smtp,all,web-mail-out"); err != nil || !reflect.DeepEqual(got, []string{"pop3", "smtp", "web-mail-in", "web-mail-out"}) {
		t.Fatalf("resolveBanScope(smtp,all,web-mail-out) = %v, %v", got, err)
	}
	if got, err := resolveBanScope(" POP3 , smtp "); err != nil || !reflect.DeepEqual(got, []string{"pop3", "smtp"}) {
		t.Fatalf("resolveBanScope( POP3 , smtp ) = %v, %v", got, err)
	}
	if _, err := resolveBanScope("foo"); err == nil {
		t.Fatal("resolveBanScope(foo) = nil error")
	}
	if _, err := resolveBanScope(" , "); err == nil {
		t.Fatal("resolveBanScope( , ) = nil error")
	}
}

func TestNormalizeBanTarget(t *testing.T) {
	const onion = "abcdefghij2345.onion"
	// Bare username is accepted and resolves to the canonical address.
	login, err := normalizeBanTarget("alice", onion)
	if err != nil || login != "alice" {
		t.Fatalf("normalizeBanTarget(alice) = %q, %v", login, err)
	}
	// Full canonical address.
	if login, err = normalizeBanTarget("ALICE@"+onion, onion); err != nil || login != "alice" {
		t.Fatalf("normalizeBanTarget(ALICE@onion) = %q, %v", login, err)
	}
	// Exit (VMAT) domain resolves to the local part; the alias lookup
	// happens in resolveBanTarget.
	if login, err = normalizeBanTarget("exit1@onionmail.info", onion); err != nil || login != "exit1" {
		t.Fatalf("normalizeBanTarget(exit1@onionmail.info) = %q, %v", login, err)
	}
	// Unknown domains are refused with a clear error.
	if _, err = normalizeBanTarget("alice@other.example", onion); err == nil || !strings.Contains(err.Error(), "unknown domain") {
		t.Fatalf("normalizeBanTarget(alice@other.example) err = %v", err)
	}
	// Structural validation.
	bad := []string{"", "@onion", "ab", "verylongname123456", "user name", "user@x"}
	for _, in := range bad {
		if _, err := normalizeBanTarget(in, onion); err == nil {
			t.Fatalf("normalizeBanTarget(%q) = nil error", in)
		}
	}
}

func TestBanGuardReasons(t *testing.T) {
	if got := banGuardReasons("alice"); len(got) != 0 {
		t.Fatalf("banGuardReasons(alice) = %v", got)
	}
	// sysop: the invoking administrator and the last remaining admin.
	got := banGuardReasons("sysop")
	if len(got) == 0 || !strings.Contains(got[0], "invoking administrator") || !strings.Contains(got[0], "last remaining admin") {
		t.Fatalf("banGuardReasons(sysop) = %v", got)
	}
	// The service mailbox.
	got = banGuardReasons("server")
	if len(got) == 0 || !strings.Contains(strings.Join(got, "; "), "service/system account") {
		t.Fatalf("banGuardReasons(server) = %v", got)
	}
}

func TestNewBanID(t *testing.T) {
	var uuidRe = mustUUIDRe()
	id := newBanID()
	if !uuidRe.MatchString(id) {
		t.Fatalf("newBanID() = %q", id)
	}
	if other := newBanID(); other == id {
		t.Fatal("newBanID() returned the same id twice")
	}
}

func TestBanExpiry(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	if e := banExpiry(now, true, 0, 0); e != nil {
		t.Fatalf("banExpiry(forever) = %v, want nil", e)
	}
	if e := banExpiry(now, false, 30*time.Minute, 0); e == nil || !e.Equal(now.Add(30*time.Minute)) {
		t.Fatalf("banExpiry(30m) = %v", e)
	}
	if e := banExpiry(now, false, 0, 2); e == nil || !e.Equal(now.AddDate(2, 0, 0)) {
		t.Fatalf("banExpiry(2y) = %v", e)
	}
}

func TestBanEmailBody(t *testing.T) {
	const onion = "abcdefghij2345.onion"
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	exp := now.Add(30 * time.Minute)
	body := banEmailBody(onion, "11111111-2222-4333-8444-555555555555", now, "spam flood", &exp,
		[]string{"pop3", "smtp", "web-mail-in", "web-mail-out"}, "alice@"+onion, "alice@onionmail.info")
	want := []string{
		`server_onion_domain="` + onion + `"`,
		`ban_id="11111111-2222-4333-8444-555555555555"`,
		`time="2026-12-08T12:00:00Z"`,
		`reason="spam flood"`,
		`expires="2026-12-08T12:30:00Z"`,
		`restricted="pop3,smtp,web-mail-in,web-mail-out"`,
		`user_name="alice@` + onion + `"`,
		`user_name_vmat="alice@onionmail.info"`,
		`banned_by="sysop"`,
	}
	lines := strings.Split(strings.TrimRight(body, "\r\n"), "\r\n")
	if !reflect.DeepEqual(lines, want) {
		t.Fatalf("banEmailBody lines:\n%s", body)
	}
	// Forever ban: expires="never"; omitted reason becomes no-reason.
	body = banEmailBody(onion, "11111111-2222-4333-8444-555555555555", now, "no-reason", nil,
		[]string{"smtp"}, "alice@"+onion, "alice@"+onion)
	if !strings.Contains(body, `expires="never"`) {
		t.Fatalf("forever ban must report expires=never: %s", body)
	}
	if !strings.Contains(body, `restricted="smtp"`) {
		t.Fatalf("restricted must contain exactly the resolved scope: %s", body)
	}
}

func TestBanRecordRoundTrip(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	exp := now.Add(30 * time.Minute)
	tt := banTarget{login: "alice", address: "alice@x.onion", aliases: []string{"exit1"}, vmat: "exit1@onionmail.info"}
	perScope := map[string]string{"pop3": "recorded", "smtp": "revoked"}
	rec := banRecord("alice", tt, []string{"pop3", "smtp"}, "spam flood", "30m", &exp,
		"11111111-2222-4333-8444-555555555555", now, now, "ok", perScope)
	if rec["state"] != "active" || rec["actor"] != "sysop" {
		t.Fatalf("banRecord state/actor = %v / %v", rec["state"], rec["actor"])
	}
	if got := banRecordExpires(rec); got == nil || *got != "2026-12-08T12:30:00Z" {
		t.Fatalf("banRecordExpires = %v", got)
	}
	// The active record is found by login and by alias.
	bans := map[string]any{"alice": rec}
	if _, ok := activeBanRecord(bans, "alice", now); !ok {
		t.Fatal("activeBanRecord(alice) not found")
	}
	if _, ok := activeBanRecord(bans, "exit1", now); !ok {
		t.Fatal("activeBanRecord(exit1) via alias not found")
	}
	if _, ok := activeBanRecord(bans, "bob", now); ok {
		t.Fatal("activeBanRecord(bob) must not match")
	}
	// An expired record no longer bans.
	expired := banRecord("bob", banTarget{login: "bob", address: "bob@x.onion"}, nil, "no-reason", "30m",
		ptrTime("2026-12-08T11:00:00Z"), "11111111-2222-4333-8444-555555555555", now, now, "ok", perScope)
	bans["bob"] = expired
	if _, ok := activeBanRecord(bans, "bob", now); ok {
		t.Fatal("expired ban must not match")
	}
	// state != active never matches.
	expired["expires_at"] = nil
	expired["state"] = "removed"
	if _, ok := activeBanRecord(bans, "bob", now); ok {
		t.Fatal("removed ban must not match")
	}
}

func TestBanScopeStatus(t *testing.T) {
	got := banScopeStatus([]string{"pop3", "smtp", "web-mail-in", "web-mail-out"})
	if got["smtp"] != "revoked" || got["web-mail-out"] != "revoked" {
		t.Fatalf("front-enforced channels must be revoked: %v", got)
	}
	if got["pop3"] != "recorded" || got["web-mail-in"] != "recorded" {
		t.Fatalf("upstream channels must be recorded: %v", got)
	}
}

func TestBanMailerCredentialsFallback(t *testing.T) {
	dir := t.TempDir()
	oldReg := webmailRegistryPath
	webmailRegistryPath = dir + "/registry.json"
	defer func() { webmailRegistryPath = oldReg }()
	// No registry: no credentials, delivery is reported as failed and the
	// ban proceeds anyway.
	if u, p, ok := banMailerCredentials("alice"); ok {
		t.Fatalf("banMailerCredentials with empty registry = %q/%q, want !ok", u, p)
	}
}

func mustUUIDRe() *regexp.Regexp {
	return regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
}

func ptrTime(iso string) *time.Time {
	t, err := time.Parse(time.RFC3339, iso)
	if err != nil {
		panic(err)
	}
	return &t
}
