package front

import (
	"testing"
	"time"
)

func banTestState(expires string, scope []string, aliases []string) map[string]any {
	ban := map[string]any{
		"login":      "alice",
		"target":     "alice@abcdefghij2345.onion",
		"scope":      scope,
		"state":      "active",
		"expires_at": expires,
	}
	if aliases != nil {
		ban["aliases"] = aliases
	}
	return map[string]any{"bans": map[string]any{"alice": ban}}
}

func TestBanFromStateActive(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	state := banTestState("", []string{"pop3", "smtp", "web-mail-in", "web-mail-out"}, nil)

	sc := banFromState(state, "alice", now)
	if sc == nil || !sc["smtp"] || !sc["web-mail-out"] || !sc["pop3"] || !sc["web-mail-in"] {
		t.Fatalf("banFromState(alice) = %v", sc)
	}
	// --include-aliases: the ban covers the exit login too.
	if sc = banFromState(state, "", now); sc != nil {
		t.Fatal("empty login must not match")
	}
	state["bans"].(map[string]any)["alice"].(map[string]any)["aliases"] = []any{"exit1"}
	if sc = banFromState(state, "exit1", now); sc == nil || !sc["smtp"] {
		t.Fatalf("banFromState(exit1) via alias = %v", sc)
	}
	if sc = banFromState(state, "bob", now); sc != nil {
		t.Fatalf("banFromState(bob) = %v, want nil", sc)
	}
	// No bans key at all.
	if sc = banFromState(map[string]any{}, "alice", now); sc != nil {
		t.Fatalf("banFromState(empty state) = %v", sc)
	}
}

func TestBanFromStateExpiryAndState(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	// Expired: the restriction lifted itself, webmail is fully usable again.
	state := banTestState("2026-12-08T11:59:59Z", []string{"smtp"}, nil)
	if sc := banFromState(state, "alice", now); sc != nil {
		t.Fatalf("expired ban still matches: %v", sc)
	}
	// Still inside the window.
	state = banTestState("2026-12-08T12:00:01Z", []string{"smtp"}, nil)
	if sc := banFromState(state, "alice", now); sc == nil {
		t.Fatal("active ban must match inside the window")
	}
	// Removed/pending records never ban.
	for _, st := range []string{"removed", "pending"} {
		state = banTestState("", []string{"smtp"}, nil)
		state["bans"].(map[string]any)["alice"].(map[string]any)["state"] = st
		if sc := banFromState(state, "alice", now); sc != nil {
			t.Fatalf("state=%s record still matches: %v", st, sc)
		}
	}
}

func TestBanBlocksSendScopes(t *testing.T) {
	s := &Server{}
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		scope []string
		send  bool
		ro    bool
	}{
		{[]string{"pop3", "web-mail-in"}, false, true},
		{[]string{"smtp"}, true, true},
		{[]string{"web-mail-out"}, true, true},
		{[]string{"pop3", "smtp", "web-mail-in", "web-mail-out"}, true, true},
	}
	for _, c := range cases {
		state := banTestState("", c.scope, nil)
		sc := banFromState(state, "alice", now)
		send := sc["smtp"] || sc["web-mail-out"]
		if send != c.send {
			t.Fatalf("scope %v: blocksSend = %v, want %v", c.scope, send, c.send)
		}
		if ro := sc != nil; ro != c.ro {
			t.Fatalf("scope %v: readonly = %v, want %v", c.scope, ro, c.ro)
		}
	}
	_ = s // the Server wrappers are thin: omState needs /etc/onionmail in tests
}
