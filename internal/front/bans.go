package front

import (
	"time"
)

// Ban policy enforcement. `om user ban` persists the ban policy in the
// "bans" key of the shared state file (/etc/onionmail/om.json); this front
// re-reads that file on every request (omState is mtime-cached), so bans
// become effective immediately without restarting anything.
//
// Scope semantics implemented here:
//   - webmail sign-in is NEVER blocked: a banned user can always sign in
//     and read the existing messages (read-only);
//   - "smtp" and "web-mail-out" block sending from webmail (the front's
//     SMTP submission is the only send path in this fork);
//   - any active ban makes the mailbox read-only (no send, no delete, no
//     settings changes);
//   - "pop3" and "web-mail-in" terminate inside the upstream Java backend
//     (direct POP3 logins, inbound SMTP) and are enforced there when
//     upstream grows the needed hooks; the policy record carries them for
//     the audit trail. The front keeps its POP3 reads working so a banned
//     user never loses read access.

// banFromState returns the resolved scope set of the active ban covering
// login (nil when the user is not banned). The record matches the
// canonical login or one of its aliases when the ban included aliases.
// An expired record no longer bans; a forever ban has no expires_at.
func banFromState(state map[string]any, login string, now time.Time) map[string]bool {
	bans, _ := state["bans"].(map[string]any)
	if bans == nil {
		return nil
	}
	for _, v := range bans {
		rec, ok := v.(map[string]any)
		if !ok {
			continue
		}
		if st, _ := rec["state"].(string); st != "active" {
			continue
		}
		if exp, _ := rec["expires_at"].(string); exp != "" {
			if t, err := time.Parse(time.RFC3339, exp); err == nil && !now.Before(t) {
				continue // expired: the restriction lifted itself
			}
		}
		if !banRecordCovers(rec, login) {
			continue
		}
		scope := map[string]bool{}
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
		for _, sv := range list {
			if s, ok := sv.(string); ok {
				scope[s] = true
			}
		}
		if len(scope) == 0 {
			continue // malformed record without channels: do not block
		}
		return scope
	}
	return nil
}

// banRecordCovers reports whether one ban record targets the login
// directly or through an alias included with --include-aliases.
func banRecordCovers(rec map[string]any, login string) bool {
	if l, _ := rec["login"].(string); l == login {
		return true
	}
	switch list := rec["aliases"].(type) {
	case []any:
		for _, v := range list {
			if s, _ := v.(string); s == login {
				return true
			}
		}
	case []string:
		for _, s := range list {
			if s == login {
				return true
			}
		}
	}
	return false
}

// banScopeFor returns the active ban scope of a session user.
func (s *Server) banScopeFor(login string) map[string]bool {
	return banFromState(s.omState(), login, time.Now())
}

// banReadonly reports whether the mailbox is under an active ban: the
// session stays usable read-only, every mutating action is refused.
func (s *Server) banReadonly(login string) bool {
	return s.banScopeFor(login) != nil
}

// banBlocksSend reports whether the active ban blocks sending from
// webmail: "smtp" (SMTP AUTH + outbound submission) or "web-mail-out".
func (s *Server) banBlocksSend(login string) bool {
	sc := s.banScopeFor(login)
	return sc["smtp"] || sc["web-mail-out"]
}
