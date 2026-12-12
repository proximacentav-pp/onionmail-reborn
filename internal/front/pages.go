package front

import (
	"bytes"
	"crypto/subtle"
	"fmt"
	"html"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"onionmail/internal/omcore"
)

const regLoginRow = `<tr><td>Login:</td><td><input type="text" name="om-localpart" size="40"></td></tr>`

var voucherRe = regexp.MustCompile(`^[A-Za-z0-9._~+/=:@-]{1,128}$`)

// exitRowRe removes the Exit Server row from the registration page when exit
// registration is disabled; it is constant, so it compiles once.
var exitRowRe = regexp.MustCompile(`(?s)<tr><td>Exit Server:</td>.*?</tr>`)

// constEq compares secrets (CSRF/admin tokens) in constant time so token
// values cannot be recovered via timing side channels.
func constEq(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func (s *Server) regExitRow(ctx *reqCtx) string {
	hint := ctx.tf("Only for the @{domain} address. To sign in at /web use the main login (without @).", map[string]string{"domain": ExitDomain})
	return `<tr><td>` + html.EscapeString(ctx.t("Exit login")) + `:</td><td><input type="text" name="om-exitlogin" size="40" placeholder="for @` + ExitDomain + `"></td></tr>` +
		`<tr><td></td><td><label style="display:flex;gap:7px;align-items:center;font-size:12px;color:#5b6b7c"><input type="checkbox" name="om-noexit" value="1"> ` + html.EscapeString(ctx.t("No exit login (only the .onion address)")) + `</label></td></tr>` +
		`<tr><td></td><td><span style="font-size:12px;color:#748394">` + html.EscapeString(hint) + `</span></td></tr>`
}

func (s *Server) regWebBlockRow(ctx *reqCtx) string {
	return `<tr><td></td><td><label style="display:flex;gap:7px;align-items:center;font-size:12px;color:#5b6b7c"><input type="checkbox" name="om-noweb" value="1"> ` + html.EscapeString(ctx.t("Block webmail sign-in (/web)")) + `</label></td></tr>`
}

func (s *Server) smallPage(ctx *reqCtx, title, message string) string {
	return `<!doctype html><html lang="` + ctx.lang + `"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">` +
		`<title>` + html.EscapeString(title) + `</title><style>` + ctx.themeCSS(SMALL_CSS) + `</style></head><body><div class="b"><h1>` + html.EscapeString(title) +
		`</h1><div class="err">` + html.EscapeString(message) + `</div><p><a href="/register.html">` + html.EscapeString(ctx.t("Back")) + `</a></p></div></body></html>`
}

func (s *Server) registerPage(ctx *reqCtx, w http.ResponseWriter, r *http.Request) {
	status, headers, data, err := s.fetchUpstream(r, nil, "", http.MethodGet)
	if err != nil {
		s.logf("upstream error: %v", err)
		s.sendHTML(w, r, 502, "<h1>502</h1><p>OnionMail HTTP is not reachable.</p>", nil)
		return
	}
	reg := s.registration()
	if status == 200 {
		if bytes.Contains(data, []byte(regLoginRow)) {
			extra := "\n\t" + s.regWebBlockRow(ctx)
			if omcoreBoolDefault(reg, "exit_name_enabled", true) {
				extra += "\n\t" + s.regExitRow(ctx)
			}
			data = bytes.Replace(data, []byte(regLoginRow), []byte(regLoginRow+extra), 1)
		}
		if !omcoreBoolDefault(reg, "exit_enabled", true) {
			data = exitRowRe.ReplaceAll(data, nil)
		}
		if omcoreBoolDefault(reg, "voucher_required", false) {
			data = bytes.ReplaceAll(data, []byte("* = Not required."), []byte("* = Required: enter a valid voucher code."))
		}
		headers.Del("Content-Length")
	}
	s.relay(ctx, w, r, status, headers, data)
}

func omcoreBoolDefault(m map[string]any, key string, def bool) bool {
	if m == nil {
		return def
	}
	if v, ok := m[key]; ok {
		return omcoreBool(v, def)
	}
	return def
}

func omcoreBool(v any, def bool) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		return x == "yes" || x == "true" || x == "1"
	case float64:
		return x != 0
	}
	return def
}

func (s *Server) registerPost(ctx *reqCtx, w http.ResponseWriter, r *http.Request) {
	raw := s.readBody(r, 300_000)
	fields, _ := parseQuery(string(raw))
	login := strings.ToLower(strings.TrimSpace(firstVal(fields, "om-localpart")))
	if !userRe.MatchString(login) {
		s.sendHTML(w, r, 400, s.smallPage(ctx, ctx.t("Register"),
			ctx.t("Login: 3–16 characters, Latin letters/digits/._-, no @.")), nil)
		return
	}
	reg := s.registration()
	blockWeb := firstVal(fields, "om-noweb") != ""
	delete(fields, "om-noweb")
	if !omcoreBoolDefault(reg, "exit_name_enabled", true) {
		delete(fields, "om-exitlogin")
	}
	if !omcoreBoolDefault(reg, "exit_enabled", true) {
		delete(fields, "om-exit")
	}
	noExit := firstVal(fields, "om-noexit") != ""
	delete(fields, "om-noexit")
	exitlogin := strings.ToLower(strings.TrimSpace(firstVal(fields, "om-exitlogin")))
	delete(fields, "om-exitlogin")
	if noExit {
		delete(fields, "om-exit")
		exitlogin = ""
	}
	voucherCode := strings.TrimSpace(firstVal(fields, "om-voucher"))
	if omcoreBoolDefault(reg, "voucher_required", false) {
		if voucherCode == "" || !voucherRe.MatchString(voucherCode) {
			s.sendHTML(w, r, 400, s.smallPage(ctx, ctx.t("Voucher required"), ctx.t("Registration is available only with a valid voucher code.")), nil)
			return
		}
		reply, err := s.controlCommand("voucherchk "+voucherCode, 10*time.Second)
		if err != nil || !strings.HasPrefix(reply, "+OK") {
			s.sendHTML(w, r, 400, s.smallPage(ctx, ctx.t("Voucher required"), ctx.t("This voucher code is invalid or expired. Ask the administrator for a new code.")), nil)
			return
		}
	}
	if exitlogin != "" && exitlogin != login && !validExitLogin(exitlogin) {
		s.sendHTML(w, r, 400, s.smallPage(ctx, ctx.t("Invalid exit login"),
			ctx.t("Exit login must be 4–32 characters: Latin letters, digits, dot, hyphen or underscore, and must not end with .onion, .sys, .op, .list.")), nil)
		return
	}
	var pairs [][2]string
	for k, vs := range fields {
		for _, v := range vs {
			pairs = append(pairs, [2]string{k, v})
		}
	}
	body := []byte(formEncode(pairs))
	status, headers, data, err := s.fetchUpstream(r, body, "", http.MethodPost)
	if err != nil {
		s.logf("upstream error: %v", err)
		s.sendHTML(w, r, 502, "<h1>502</h1><p>OnionMail HTTP is not reachable.</p>", nil)
		return
	}
	success := status == 200 && bytes.Contains(data, []byte("Subscription complete"))
	if exitlogin != "" && exitlogin != login && success {
		aliasOK := false
		reply, err := s.controlCommand("addalias "+exitlogin+" "+login, 10*time.Second)
		if err == nil {
			aliasOK = strings.HasPrefix(reply, "+OK")
			s.logf("exit login %s -> %s: %s", exitlogin, login, reply)
		} else {
			s.logf("exit login %s -> %s failed: %v", exitlogin, login, err)
		}
		if aliasOK {
			data = bytes.ReplaceAll(data, []byte(login+"@"+ExitDomain), []byte(exitlogin+"@"+ExitDomain))
		} else {
			warnText := ctx.tf("Account created, but exit login {exit} was not added (it may already be taken). The onionmail.info address remains {login}@{domain}.",
				map[string]string{"exit": exitlogin, "login": login, "domain": ExitDomain})
			warn := []byte(`<div class="om-warn">` + html.EscapeString(warnText) + `</div>`)
			if bytes.Contains(data, []byte("</body>")) {
				data = bytes.Replace(data, []byte("</body>"), append(warn, []byte("</body>")...), 1)
			} else {
				data = append(data, warn...)
			}
		}
		if exitlogin != "" {
			noteText := ctx.tf("Webmail sign-in (/web): login {login} — without @, use the SMTP and POP3 passwords shown above. Exit login {exit}@{domain} is only for the address, not for signing in.",
				map[string]string{"login": login, "exit": exitlogin, "domain": ExitDomain})
			note := []byte(`<div class="om-note">` + html.EscapeString(noteText) + `</div>`)
			if bytes.Contains(data, []byte("</body>")) {
				data = bytes.Replace(data, []byte("</body>"), append(note, []byte("</body>")...), 1)
			} else {
				data = append(data, note...)
			}
		}
		headers.Del("Content-Length")
	}
	if success {
		if omcoreBoolDefault(reg, "voucher_required", false) && voucherCode != "" {
			if err := omcore.UpdateState(func(st omcore.State) error {
				arr, ok := st["vouchers"].([]any)
				if !ok {
					return nil
				}
				kept := make([]any, 0, len(arr))
				for _, v := range arr {
					if m, ok := v.(map[string]any); ok && fmt.Sprint(m["code"]) == voucherCode {
						continue
					}
					kept = append(kept, v)
				}
				st["vouchers"] = kept
				return nil
			}); err != nil {
				s.logf("voucher state update failed: %v", err)
			}
		}
		func() {
			defer func() {
				if rec := recover(); rec != nil {
					s.logf("registry registration update failed: %v", rec)
				}
			}()
			sm, po := parseSuccessCreds(string(data))
			if sm != "" && po != "" {
				s.registerUser(login, sm, po, exitlogin, 0)
			}
			if noExit {
				s.clearUserExit(login)
			}
			s.setWebmailBlocked(login, blockWeb)
		}()
		// IMAP (beta): in separate password mode every new mailbox gets
		// an IMAP password issued right away and shown together with the
		// SMTP/POP3 passwords the backend printed above.
		if imapPass, ok := s.imapIssuePassword(login); ok {
			_, imapPort, _ := omcore.IMAPFromState(omcore.State(s.omState()))
			noteText := ctx.tf("IMAP (beta) password for mail clients: {pass} (server {onion}, port {port}). The beta INBOX is read-only.",
				map[string]string{"pass": imapPass, "onion": s.Onion, "port": strconv.Itoa(imapPort)})
			note := []byte(`<div class="om-note">` + html.EscapeString(noteText) + `</div>`)
			if bytes.Contains(data, []byte("</body>")) {
				data = bytes.Replace(data, []byte("</body>"), append(note, []byte("</body>")...), 1)
			} else {
				data = append(data, note...)
			}
			headers.Del("Content-Length")
		}
	}
	s.relay(ctx, w, r, status, headers, data)
}

func firstVal(m map[string][]string, key string) string {
	if v, ok := m[key]; ok && len(v) > 0 {
		return v[0]
	}
	return ""
}

func (s *Server) loginPage(ctx *reqCtx, errMsg string) string {
	errHTML := ""
	if errMsg != "" {
		errHTML = `<div class="err">` + html.EscapeString(errMsg) + `</div>`
	}
	return `<!doctype html>
<html lang="` + ctx.lang + `"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="referrer" content="no-referrer">
<title>` + html.EscapeString(s.DisplayName) + ` — ` + html.EscapeString(ctx.t("Mail sign-in")) + `</title>
<style>` + ctx.themeCSS(CSS) + `</style></head><body>
` + s.smallLogoHTML() + `
<div class="login"><div class="card">
  ` + s.prefsSelector(ctx) + `
  <div class="brand"><b>` + html.EscapeString(s.DisplayName) + `</b><span>` + html.EscapeString(ctx.t("OnionMail webmail")) + `</span></div>
  <p>` + html.EscapeString(ctx.t("Sign in to your mailbox on this server.")) + `</p>
  ` + errHTML + `
  <form method="post" action="/web/login">
    <label for="u">` + html.EscapeString(ctx.t("Username (main login, no @)")) + `</label>
    <input id="u" name="username" type="text" autocomplete="username" spellcheck="false" placeholder="` + html.EscapeString(ctx.t("e.g. ivan")) + `" required>
    <label for="s">` + html.EscapeString(ctx.t("SMTP password")) + `</label>
    <input id="s" name="smtp" type="password" autocomplete="off" autocapitalize="none" autocorrect="off" spellcheck="false" required>
    <label for="p">` + html.EscapeString(ctx.t("POP3 password")) + `</label>
    <input id="p" name="pop3" type="password" autocomplete="off" autocapitalize="none" autocorrect="off" spellcheck="false" required>
    <div style="margin-top:18px"><button class="btn" type="submit">` + html.EscapeString(ctx.t("Sign in")) + `</button></div>
  </form>
  <p style="margin-top:10px">` + html.EscapeString(ctx.t("Your login is the mailbox name before @, not the exit login. SMTP and POP3 passwords are different (both are shown after registration). The Logon/admin page uses the POP3 password.")) + `</p>
  <p style="margin-top:14px"><a href="/register.html">` + html.EscapeString(ctx.t("No account? Register with a voucher code")) + `</a></p>
</div></div></body></html>`
}

func (s *Server) pageShell(ctx *reqCtx, sess *Session, active, body string) string {
	user, addr, csrf := "", "", ""
	if sess != nil {
		user = html.EscapeString(sess.User)
		addr = html.EscapeString(sess.User) + "@" + html.EscapeString(s.Onion)
		csrf = html.EscapeString(sess.CSRF)
	}
	on := func(name string) string {
		if active == name {
			return "on"
		}
		return ""
	}
	// New-message notification UI: the toggle sits in the sidebar above
	// the logout button, the polling script and its per-user data travel
	// with every logged-in page. Labels are localized server-side; the
	// script itself is the hash-authorized notifyScriptBody constant.
	notifyToggle := ""
	notifyData := ""
	quotaDiv := ""
	if sess != nil {
		quotaDiv = `<div id="om-quota" class="om-quota" hidden data-label="` +
			html.EscapeString(ctx.tf("{p}% of {size} used", nil)) + `"></div>`
		notifyToggle = `<button type="button" id="om-notify-toggle" class="om-notify-toggle">` +
			html.EscapeString(ctx.t("Disable notifications")) + `</button>`
		notifyData = `<div id="om-webmail" hidden data-addr="` + addr +
			`" data-on-label="` + html.EscapeString(ctx.t("Enable notifications")) +
			`" data-off-label="` + html.EscapeString(ctx.t("Disable notifications")) +
			`" data-from-label="` + html.EscapeString(ctx.t("From")) + `:"` +
			` data-to-label="` + html.EscapeString(ctx.t("To")) + `:"` +
			` data-close-label="` + html.EscapeString(ctx.t("Close")) + `"` +
			` data-new-label="` + html.EscapeString(ctx.t("New message")) + `"></div>` +
			`<script>` + notifyScriptBody + `</script>`
	}
	return `<!doctype html>
<html lang="` + ctx.lang + `"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="referrer" content="no-referrer">
<title>` + html.EscapeString(s.DisplayName) + `</title>
<style>` + ctx.themeCSS(CSS) + `</style></head><body>
` + s.smallLogoHTML() + `
<div class="shell">
<aside class="sb">
  ` + s.prefsSelector(ctx) + `
  <div class="brand"><b>` + html.EscapeString(s.DisplayName) + `</b><span>` + html.EscapeString(ctx.t("OnionMail webmail")) + `</span></div>
  <nav class="nav">
    <a class="` + on("inbox") + `" href="/web/inbox">` + html.EscapeString(ctx.t("Inbox")) + `</a>
    <a class="` + on("sent") + `" href="/web/sent">` + html.EscapeString(ctx.t("Sent")) + `</a>
    <a class="` + on("spam") + `" href="/web/spam">` + html.EscapeString(ctx.t("Spam")) + `</a>
    <a class="` + on("compose") + `" href="/web/compose">` + html.EscapeString(ctx.t("New message")) + `</a>
  </nav>
  <div class="acc">
    <div class="who">` + user + `<br><span>` + addr + `</span></div>
    ` + quotaDiv + notifyToggle + `
    <form method="post" action="/web/logout">
      <input type="hidden" name="csrf" value="` + csrf + `">
      <button type="submit">` + html.EscapeString(ctx.t("Log out")) + `</button>
    </form>
  </div>
</aside>
<main class="main">` + body + `</main>
</div>` + notifyData + `</body></html>`
}

// searchBarHTML renders the Inbox/Sent search control: a button that
// opens a menu with three fields (sender, subject, content) plus the
// labels the listScriptBody script needs. Filtering happens client-side
// over the data-* attributes of the message rows, so no extra requests
// are made.
func (s *Server) searchBarHTML(ctx *reqCtx) string {
	return `<div class="om-search" id="om-search"` +
		` data-empty-label="` + html.EscapeString(ctx.t("No messages match your search.")) + `"` +
		` data-confirm-label="` + html.EscapeString(ctx.t("Delete this message?")) + `">` +
		`<button type="button" id="om-search-btn" class="om-search-btn">` + html.EscapeString(ctx.t("Search")) + `</button>` +
		`<form id="om-search-menu" class="om-search-menu" hidden>` +
		`<label for="om-q-from">` + html.EscapeString(ctx.t("Sender")) + `</label>` +
		`<input id="om-q-from" name="q-from" type="text">` +
		`<label for="om-q-subject">` + html.EscapeString(ctx.t("Subject")) + `</label>` +
		`<input id="om-q-subject" name="q-subject" type="text">` +
		`<label for="om-q-content">` + html.EscapeString(ctx.t("Content")) + `</label>` +
		`<input id="om-q-content" name="q-content" type="text">` +
		`<div class="om-search-actions"><button class="btn small" type="submit">` + html.EscapeString(ctx.t("Find")) + `</button>` +
		`<button class="btn ghost small" type="button" id="om-search-clear">` + html.EscapeString(ctx.t("Clear")) + `</button></div>` +
		`</form>` +
		`<script>` + listScriptBody + `</script>` +
		`</div>`
}

// listNoteHTML renders the deleted/error note shown above the message
// list after a delete action redirects back.
func (s *Server) listNoteHTML(ctx *reqCtx, kind string) string {
	switch kind {
	case "deleted":
		return `<div class="ok">` + html.EscapeString(ctx.t("Message deleted.")) + `</div>`
	case "error":
		return `<div class="err">` + html.EscapeString(ctx.t("Could not delete the message.")) + `</div>`
	}
	return ""
}

// messageRowHTML renders one message card of the Inbox/Sent list: the
// card body is a link, the red delete button sits next to it and posts
// the delete action with the session CSRF token. data-from/data-subj/
// data-body feed the client-side search filter.
func (s *Server) messageRowHTML(ctx *reqCtx, csrf, href, delAction, delKey, delVal string, from, subjHTML, date, size, fromAttr, subjAttr, bodyAttr string) string {
	return fmt.Sprintf(`<div class="row has-del" data-from="%s" data-subj="%s" data-body="%s">
<a class="row-main" href="%s">
<div class="from">%s</div>
<div class="subj">%s</div>
<div class="date">%s</div>
<div class="size">%s</div></a>
<form class="row-del" method="post" action="%s">
<input type="hidden" name="csrf" value="%s"><input type="hidden" name="%s" value="%s">
<button type="submit" title="%s">&#10005;</button></form></div>`,
		html.EscapeString(fromAttr), html.EscapeString(subjAttr), html.EscapeString(bodyAttr),
		href, from, subjHTML, date, size,
		delAction, html.EscapeString(csrf), delKey, delVal,
		html.EscapeString(ctx.t("Delete")))
}

func (s *Server) inboxPage(ctx *reqCtx, sess *Session, note string) string {
	items, err := s.inboxItems(sess.User, sess.POP3, 300)
	if err != nil {
		body := `<div class="err">` + html.EscapeString(ctx.tf("Could not open mailbox: {err}", map[string]string{"err": err.Error()})) + `</div>`
		return s.pageShell(ctx, sess, "inbox", `<div class="top"><h1>`+html.EscapeString(ctx.t("Inbox"))+`</h1></div>`+body)
	}
	var rows strings.Builder
	if len(items) == 0 {
		rows.WriteString(`<div class="row"><div class="from">` + html.EscapeString(ctx.t("No messages")) + `</div><div class="subj"></div><div></div><div></div></div>`)
	} else {
		for _, it := range items {
			from := fmt.Sprint(it["from"])
			subject := fmt.Sprint(it["subject"])
			snippet := snippetHTML(it["snippet"])
			date := html.EscapeString(fmt.Sprint(it["date"]))
			size := humanSize(intVal(it["size"]))
			rows.WriteString(s.messageRowHTML(ctx, sess.CSRF, "/web/message?n="+strconv.Itoa(intVal(it["n"])), "/web/delete", "n", strconv.Itoa(intVal(it["n"])),
				html.EscapeString(from), html.EscapeString(subject)+pgpBadge(ctx, fmt.Sprint(it["pgp"]))+snippet, date, size,
				from, subject, fmt.Sprint(it["snippet"])))
		}
	}
	header := fmt.Sprintf(`<div class="top"><h1>%s</h1>
<span class="muted">%s</span>%s</div>`, html.EscapeString(ctx.t("Inbox")),
		html.EscapeString(ctx.tf("Messages: {n}", map[string]string{"n": strconv.Itoa(len(items))})),
		s.searchBarHTML(ctx))
	return s.pageShell(ctx, sess, "inbox", header+s.listNoteHTML(ctx, note)+s.imapNoteHTML(ctx, sess.User)+`<div class="list">`+rows.String()+`</div>`)
}

func pgpBadge(ctx *reqCtx, kind string) string {
	class, label := "", ""
	switch kind {
	case "keys":
		class, label = "pgp-keys", "Key exchange"
	case "encrypted":
		class, label = "pgp-encrypted", "Encrypted"
	case "signed":
		class, label = "pgp-signed", "Signed"
	default:
		return ""
	}
	return `<span class="pgp-badge ` + class + `">` + html.EscapeString(ctx.t(label)) + `</span>`
}

func intVal(v any) int {
	switch x := v.(type) {
	case int:
		return x
	case int64:
		return int(x)
	case float64:
		return int(x)
	}
	n, _ := strconv.Atoi(fmt.Sprint(v))
	return n
}

// avatarInitial returns the letter shown in the sender avatar.
func avatarInitial(from string) string {
	s := strings.TrimSpace(from)
	if i := strings.IndexAny(s, "<"); i >= 0 && i+1 < len(s) {
		s = s[i+1:]
	}
	s = strings.TrimSpace(s)
	for _, r := range s {
		if r >= 32 {
			return strings.ToUpper(string(r))
		}
	}
	return "?"
}

// messageBackLink returns the folder URL the message view points back to.
func (s *Server) messageBackLink(ctx *reqCtx, folder string) string {
	if folder == "spam" {
		return "/web/spam?ok=1"
	}
	return "/web/inbox"
}

// attachmentQuery parses the message number and attachment index from the
// query string of an attachment URL.
func attachmentQuery(r *http.Request) (int, int) {
	n, _ := strconv.Atoi(r.URL.Query().Get("n"))
	idx := 0
	if v := r.URL.Query().Get("i"); v != "" {
		idx, _ = strconv.Atoi(v)
	}
	return n, idx
}

// fetchAttachment loads a message and extracts one attachment by index.
func (s *Server) fetchAttachment(sess *Session, n, idx int) (emailAttachment, error) {
	raw, err := s.fetchRawMessage(sess.User, sess.POP3, n)
	if err != nil {
		return emailAttachment{}, err
	}
	return extractAttachment(raw, idx)
}

// sendInlineImage serves a previewable image attachment inline. SVG is
// served with a sandbox CSP so an uploaded file cannot execute scripts.
func (s *Server) sendInlineImage(w http.ResponseWriter, att emailAttachment) {
	mt := strings.ToLower(strings.TrimSpace(att.ContentType))
	switch mt {
	case "image/png", "image/jpeg", "image/svg+xml":
	default:
		ext := strings.ToLower(filepath.Ext(att.Name))
		switch ext {
		case ".png":
			mt = "image/png"
		case ".jpg", ".jpeg":
			mt = "image/jpeg"
		case ".svg":
			mt = "image/svg+xml"
		default:
			mt = "application/octet-stream"
		}
	}
	w.Header().Set("Content-Type", mt)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("inline", map[string]string{"filename": safeFilename(att.Name)}))
	w.Header().Set("Content-Length", strconv.Itoa(len(att.Data)))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(att.Data)
}

func (s *Server) messagePage(ctx *reqCtx, sess *Session, n int, folder string) string {
	m, err := s.fetchMessage(sess.User, sess.POP3, n, ctx.t("(empty message)"), ctx.t("[... truncated ...]"))
	if err != nil {
		return s.pageShell(ctx, sess, "inbox", `<div class="err">`+html.EscapeString(ctx.tf("Could not read message: {err}", map[string]string{"err": err.Error()}))+`</div>`)
	}
	atts, _ := m["attachments"].([]emailAttachment)
	from := fmt.Sprint(m["from"])
	subject := fmt.Sprint(m["subject"])
	body := `<a class="back" href="` + s.messageBackLink(ctx, folder) + `">&larr; ` + html.EscapeString(ctx.t("Back")) + `</a>
<div class="card msg-card">
<div class="msg-top"><h1 class="msg-subject">` + html.EscapeString(subject) + pgpBadge(ctx, fmt.Sprint(m["pgp"])) + `</h1>
<div class="msg-actions"><a class="btn ghost small" href="/web/message/download?n=` + strconv.Itoa(n) + `" download>` + html.EscapeString(ctx.t("Download message (.eml)")) + `</a></div></div>
<div class="msg-from"><span class="avatar">` + html.EscapeString(avatarInitial(from)) + `</span><div class="fromwrap"><div class="from-line">` + html.EscapeString(from) + `</div><div class="msg-date">` + html.EscapeString(fmt.Sprint(m["date"])) + `</div></div></div>
<details class="msg-details"><summary>` + html.EscapeString(ctx.t("Details")) + `</summary><div class="meta">` +
		html.EscapeString(ctx.t("From")) + `: ` + html.EscapeString(from) + `<br>` +
		html.EscapeString(ctx.t("To")) + `: ` + html.EscapeString(fmt.Sprint(m["to"])) + `<br>` +
		html.EscapeString(ctx.t("Date")) + `: ` + html.EscapeString(fmt.Sprint(m["date"])) + `</div></details>
<div class="msg-body"><pre class="body">` + html.EscapeString(fmt.Sprint(m["body"])) + `</pre></div>` +
		s.attachmentsHTML(ctx, n, atts) + `</div>`
	return s.pageShell(ctx, sess, "inbox", body)
}

// attachmentsHTML renders the attachment chips under a message: name,
// size, a Download button and, for previewable types, a Preview button
// next to it. Files above their preview limit get Download only.
func (s *Server) attachmentsHTML(ctx *reqCtx, n int, atts []emailAttachment) string {
	if len(atts) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(`<div class="att"><div class="att-title">` + html.EscapeString(ctx.t("Attachments")) + `</div><div class="attchips">`)
	for i, a := range atts {
		fmt.Fprintf(&b, `<div class="chip"><span class="chip-ext">%s</span><div class="chip-meta"><div class="chip-name" title="%s">%s</div><div class="chip-size">%s</div></div><div class="chip-actions"><a class="btn ghost small" href="/web/attachment?n=%d&i=%d" download>%s</a>`,
			html.EscapeString(attachmentExt(a.Name)),
			html.EscapeString(a.Name), html.EscapeString(a.Name), html.EscapeString(humanSize(int(a.Size))),
			n, i, html.EscapeString(ctx.t("Download")))
		if previewKind(a.Name, a.ContentType, a.Size) != "" {
			fmt.Fprintf(&b, `<a class="btn ghost small" href="/web/attachment/preview?n=%d&i=%d">%s</a>`, n, i, html.EscapeString(ctx.t("Preview")))
		}
		b.WriteString(`</div></div>`)
	}
	b.WriteString(`</div></div>`)
	return b.String()
}

// previewPage is the Gmail-like attachment viewer: a header bar with the
// file name, size, Download and a link back to the message, then the
// rendered preview (image or text/Markdown).
func (s *Server) previewPage(ctx *reqCtx, sess *Session, n, idx int, att emailAttachment, kind string) string {
	back := "/web/message?n=" + strconv.Itoa(n)
	dl := fmt.Sprintf("/web/attachment?n=%d&i=%d", n, idx)
	var content string
	if kind == "image" {
		content = `<div class="pv-stage"><img class="pv-img" src="` + fmt.Sprintf("/web/attachment/view?n=%d&i=%d", n, idx) + `" alt="` + html.EscapeString(att.Name) + `" loading="lazy"></div>`
	} else if isMarkdownAttachment(att.Name, att.ContentType) {
		content = `<div class="pv-text md">` + renderMarkdown(attachmentText(att)) + `</div>`
	} else {
		content = `<div class="pv-text"><pre>` + html.EscapeString(attachmentText(att)) + `</pre></div>`
	}
	body := `<div class="pv-bar"><div class="pv-meta"><div class="pv-name">` + html.EscapeString(att.Name) + `</div><div class="pv-size">` +
		html.EscapeString(humanSize(len(att.Data))) + `</div></div><div class="pv-actions"><a class="btn small" href="` + dl + `" download>` + html.EscapeString(ctx.t("Download")) + `</a><a class="btn ghost small" href="` + back + `">` + html.EscapeString(ctx.t("Back to message")) + `</a></div></div>` + content
	return s.pageShell(ctx, sess, "inbox", body)
}

// previewUnavailablePage explains why a preview cannot be shown and
// offers the download instead.
func (s *Server) previewUnavailablePage(ctx *reqCtx, sess *Session, n, idx int, att emailAttachment) string {
	msg := ctx.t("Preview is not available for this file.")
	if limit, ok := previewLimit(att.Name, att.ContentType); ok {
		msg = ctx.tf("File is too large for preview. Maximum size: {size}.", map[string]string{"size": humanSize(int(limit))})
	}
	size := int(att.Size)
	if len(att.Data) > size {
		size = len(att.Data)
	}
	body := `<div class="pv-bar"><div class="pv-meta"><div class="pv-name">` + html.EscapeString(att.Name) + `</div><div class="pv-size">` + html.EscapeString(humanSize(size)) + `</div></div><div class="pv-actions"><a class="btn small" href="` + fmt.Sprintf("/web/attachment?n=%d&i=%d", n, idx) + `" download>` + html.EscapeString(ctx.t("Download")) + `</a><a class="btn ghost small" href="/web/message?n=` + strconv.Itoa(n) + `">` + html.EscapeString(ctx.t("Back to message")) + `</a></div></div><div class="err">` + html.EscapeString(msg) + `</div>`
	return s.pageShell(ctx, sess, "inbox", body)
}

func (s *Server) sentPage(ctx *reqCtx, sess *Session, ok string) string {
	items := s.loadSent(sess.User)
	var rows strings.Builder
	if len(items) == 0 {
		rows.WriteString(`<div class="row"><div class="from">` + html.EscapeString(ctx.t("No sent messages")) + `</div><div class="subj"></div><div></div><div></div></div>`)
	} else {
		for _, it := range items {
			subj := fmt.Sprint(it["subject"])
			if subj == "" {
				subj = ctx.t("(no subject)")
			}
			toLabel := ctx.tf("To: {to}", map[string]string{"to": fmt.Sprint(it["to"])})
			body := fmt.Sprint(it["body"])
			rows.WriteString(s.messageRowHTML(ctx, sess.CSRF, "/web/sent/view?id="+html.EscapeString(fmt.Sprint(it["id"])), "/web/sent/delete", "id", fmt.Sprint(it["id"]),
				html.EscapeString(toLabel), html.EscapeString(subj)+snippetHTML(body), html.EscapeString(fmt.Sprint(it["date"])), "",
				toLabel, subj, body))
		}
	}
	var note string
	switch ok {
	case "1":
		note = `<div class="ok">` + html.EscapeString(ctx.t("Message sent.")) + `</div>`
	case "deleted":
		note = s.listNoteHTML(ctx, "deleted")
	case "error":
		note = s.listNoteHTML(ctx, "error")
	}
	header := fmt.Sprintf(`<div class="top"><h1>%s</h1>
<span class="muted">%s</span>%s</div>`, html.EscapeString(ctx.t("Sent")),
		html.EscapeString(ctx.tf("Messages: {n}", map[string]string{"n": strconv.Itoa(len(items))})),
		s.searchBarHTML(ctx))
	return s.pageShell(ctx, sess, "sent", header+note+`<div class="list">`+rows.String()+`</div>`)
}

func (s *Server) sentView(ctx *reqCtx, sess *Session, id string) string {
	for _, it := range s.loadSent(sess.User) {
		if fmt.Sprint(it["id"]) == id {
			subj := fmt.Sprint(it["subject"])
			if subj == "" {
				subj = ctx.t("(no subject)")
			}
			atts := ""
			if names, ok := it["attachments"].([]any); ok && len(names) > 0 {
				list := make([]string, 0, len(names))
				for _, nm := range names {
					if m, ok := nm.(map[string]any); ok {
						list = append(list, fmt.Sprint(m["name"]))
					}
				}
				if len(list) > 0 {
					atts = `<div class="att"><div class="att-title">` + html.EscapeString(ctx.tf("Attachments: {names}", map[string]string{"names": strings.Join(list, ", ")})) + `</div></div>`
				}
			}
			body := `<a class="back" href="/web/sent">&larr; ` + html.EscapeString(ctx.t("Back")) + `</a>
<div class="card msg-card">
<div class="msg-top"><h1 class="msg-subject">` + html.EscapeString(subj) + `</h1></div>
<div class="msg-from"><span class="avatar">` + html.EscapeString(avatarInitial(fmt.Sprint(it["to"]))) + `</span><div class="fromwrap"><div class="from-line">` + html.EscapeString(ctx.t("To")) + `: ` + html.EscapeString(fmt.Sprint(it["to"])) + `</div><div class="msg-date">` + html.EscapeString(fmt.Sprint(it["date"])) + `</div></div></div>
<div class="msg-body"><pre class="body">` + html.EscapeString(fmt.Sprint(it["body"])) + `</pre></div>` + atts + `</div>`
			return s.pageShell(ctx, sess, "sent", body)
		}
	}
	return s.pageShell(ctx, sess, "sent", `<div class="err">`+html.EscapeString(ctx.t("Message not found."))+`</div>`)
}

func (s *Server) composePage(ctx *reqCtx, sess *Session, ok, errMsg string) string {
	note := ""
	if ok != "" {
		note = `<div class="ok">` + html.EscapeString(ctx.t("Message sent.")) + `</div>`
	}
	if errMsg != "" {
		note += `<div class="err">` + html.EscapeString(errMsg) + `</div>`
	}
	limit := humanSize(int(s.maxAttachmentBytes()))
	body := `<div class="top"><h1>` + html.EscapeString(ctx.t("New message")) + `</h1></div>` + note + `
<div class="card"><form method="post" action="/web/send" enctype="multipart/form-data">
<input type="hidden" name="csrf" value="` + html.EscapeString(sess.CSRF) + `">
<label for="to">` + html.EscapeString(ctx.t("To")) + `</label><input id="to" type="text" name="to" placeholder="user@some.onion" required>
<label for="su">` + html.EscapeString(ctx.t("Subject")) + `</label><input id="su" type="text" name="subject" maxlength="200">
<label for="bo">` + html.EscapeString(ctx.t("Message")) + `</label><textarea id="bo" name="body" maxlength="100000"></textarea>
<label for="at">` + html.EscapeString(ctx.t("Attachment")) + `</label><input id="at" type="file" name="attachment">
<div class="muted">` + html.EscapeString(ctx.tf("Maximum attachment size: {size}.", map[string]string{"size": limit})) + `</div>
<div style="margin-top:16px"><button class="btn" type="submit">` + html.EscapeString(ctx.t("Send")) + `</button></div>
</form></div>`
	return s.pageShell(ctx, sess, "compose", body)
}

func (s *Server) webGet(ctx *reqCtx, w http.ResponseWriter, r *http.Request, path string) {
	_, sess := s.getSession(r)
	if sess == nil {
		s.sendHTML(w, r, 200, s.loginPage(ctx, ""), nil)
		return
	}
	switch path {
	case "/web/inbox":
		note := ""
		if r.URL.Query().Get("deleted") != "" {
			note = "deleted"
		} else if r.URL.Query().Get("error") != "" {
			note = "error"
		}
		s.sendHTML(w, r, 200, s.inboxPage(ctx, sess, note), nil)
	case "/web/message":
		n, _ := strconv.Atoi(r.URL.Query().Get("n"))
		if n <= 0 {
			s.redirect(w, r, "/web/inbox", nil)
			return
		}
		s.sendHTML(w, r, 200, s.messagePage(ctx, sess, n, r.URL.Query().Get("f")), nil)
	case "/web/message/download":
		n, _ := strconv.Atoi(r.URL.Query().Get("n"))
		if n <= 0 {
			s.sendHTML(w, r, 400, s.pageShell(ctx, sess, "", `<div class="err">`+html.EscapeString(ctx.t("Message not found."))+`</div>`), nil)
			return
		}
		raw, err := s.fetchRawMessage(sess.User, sess.POP3, n)
		if err != nil {
			s.sendHTML(w, r, 404, s.pageShell(ctx, sess, "", `<div class="err">`+html.EscapeString(ctx.tf("Could not read message: {err}", map[string]string{"err": err.Error()}))+`</div>`), nil)
			return
		}
		s.sendDownload(w, fmt.Sprintf("message-%d.eml", n), "message/rfc822", raw)
	case "/web/attachment":
		n, _ := strconv.Atoi(r.URL.Query().Get("n"))
		idx := 0
		if v := r.URL.Query().Get("i"); v != "" {
			idx, _ = strconv.Atoi(v)
		}
		if n <= 0 || idx < 0 {
			s.sendHTML(w, r, 400, s.pageShell(ctx, sess, "", `<div class="err">`+html.EscapeString(ctx.t("Message not found."))+`</div>`), nil)
			return
		}
		att, err := s.fetchAttachment(sess, n, idx)
		if err != nil {
			s.sendHTML(w, r, 404, s.pageShell(ctx, sess, "", `<div class="err">`+html.EscapeString(ctx.t("Attachment not found."))+`</div>`), nil)
			return
		}
		s.sendDownload(w, att.Name, att.ContentType, att.Data)
	case "/web/attachment/preview":
		n, idx := attachmentQuery(r)
		if n <= 0 || idx < 0 {
			s.sendHTML(w, r, 400, s.pageShell(ctx, sess, "", `<div class="err">`+html.EscapeString(ctx.t("Message not found."))+`</div>`), nil)
			return
		}
		att, err := s.fetchAttachment(sess, n, idx)
		if err != nil {
			s.sendHTML(w, r, 404, s.pageShell(ctx, sess, "", `<div class="err">`+html.EscapeString(ctx.t("Attachment not found."))+`</div>`), nil)
			return
		}
		if kind := previewKind(att.Name, att.ContentType, int64(len(att.Data))); kind != "" {
			s.sendHTML(w, r, 200, s.previewPage(ctx, sess, n, idx, att, kind), nil)
			return
		}
		s.sendHTML(w, r, 200, s.previewUnavailablePage(ctx, sess, n, idx, att), nil)
	case "/web/attachment/view":
		n, idx := attachmentQuery(r)
		if n <= 0 || idx < 0 {
			s.sendHTML(w, r, 400, s.pageShell(ctx, sess, "", `<div class="err">`+html.EscapeString(ctx.t("Message not found."))+`</div>`), nil)
			return
		}
		att, err := s.fetchAttachment(sess, n, idx)
		if err != nil || previewKind(att.Name, att.ContentType, int64(len(att.Data))) != "image" {
			s.sendHTML(w, r, 404, s.pageShell(ctx, sess, "", `<div class="err">`+html.EscapeString(ctx.t("Preview is not available for this file."))+`</div>`), nil)
			return
		}
		s.sendInlineImage(w, att)

	case "/web/sent":
		s.sendHTML(w, r, 200, s.sentPage(ctx, sess, r.URL.Query().Get("ok")), nil)
	case "/web/sent/view":
		s.sendHTML(w, r, 200, s.sentView(ctx, sess, r.URL.Query().Get("id")), nil)
	case "/web/compose":
		s.sendHTML(w, r, 200, s.composePage(ctx, sess, r.URL.Query().Get("ok"), ""), nil)
	case "/web/spam":
		s.sendHTML(w, r, 200, s.spamPage(ctx, sess, r.URL.Query().Get("ok") != ""), nil)
	case "/web/poll":
		s.pollHandler(ctx, w, r, sess)
	default:
		s.sendHTML(w, r, 404, s.pageShell(ctx, sess, "", `<div class="err">`+html.EscapeString(ctx.t("Not found."))+`</div>`), nil)
	}
}

func (s *Server) webPost(ctx *reqCtx, w http.ResponseWriter, r *http.Request, path string) {
	token, sess := s.getSession(r)
	if path == "/web/login" {
		f := s.form(r)
		user := strings.ToLower(strings.TrimSpace(firstVal(f, "username")))
		if i := strings.IndexByte(user, '@'); i >= 0 {
			user = user[:i]
		}
		smtp := firstVal(f, "smtp")
		pop3 := firstVal(f, "pop3")
		if !userRe.MatchString(user) || smtp == "" || pop3 == "" {
			s.sendHTML(w, r, 400, s.loginPage(ctx, ctx.t("Fill in all fields and check the username.")), nil)
			return
		}
		if s.webmailBlocked(user) {
			s.logf("web login blocked: user=%q", user)
			s.sendHTML(w, r, 403, s.loginPage(ctx, ctx.t("Webmail sign-in is disabled for this account.")), nil)
			return
		}
		clientKey, accountKey := loginKeys(user, s.clientID(w, r), requestSource(r))
		if s.loginBlocked(clientKey) {
			s.logf("web login rate limited: user=%q", user)
			s.sendHTML(w, r, 429, s.loginPage(ctx, ctx.t("Too many sign-in attempts. Try again in a few minutes.")), [][2]string{{"Retry-After", "600"}})
			return
		}
		time.Sleep(s.loginDelay(accountKey))
		p, popPass, popErr := dialPOP3Any(user, pop3)
		if popErr == nil {
			p.quit()
		}
		var smtpPass string
		var smtpErr error
		if popErr == nil {
			var sm *smtpConn
			sm, smtpPass, smtpErr = dialSMTPAny(user, smtp)
			if smtpErr == nil {
				sm.quit()
			}
		}
		if popErr != nil || smtpErr != nil {
			time.Sleep(time.Second)
			stage := "pop3"
			if popErr == nil {
				stage = "smtp"
			}
			s.logf("web login failed: user=%q stage=%s", user, stage)
			s.loginFailed(clientKey)
			s.loginFailed(accountKey)
			if popErr != nil {
				hint := ""
				if reply, e := s.controlCommand("alias "+user, 10*time.Second); e == nil && strings.HasPrefix(reply, "+OK ") {
					mainUser := strings.ToLower(strings.TrimSpace(reply[4:]))
					if userRe.MatchString(mainUser) {
						hint = " " + ctx.tf(`It looks like “{user}” is an exit login. The main login for signing in is “{main}”.`, map[string]string{"user": user, "main": mainUser})
					}
				}
				s.sendHTML(w, r, 403, s.loginPage(ctx,
					ctx.t("POP3 did not accept this login and password. In the “Username” field use the main mailbox name (localpart) without @ — not the exit login.")+hint), nil)
				return
			}
			msg := ctx.t("POP3 accepted the login, but the SMTP password was rejected. SMTP and POP3 passwords are different: enter the SMTP password in the first password field.")
			if smtp == pop3 {
				msg = ctx.t("The SMTP and POP3 fields contain the same password. Enter the SMTP password separately — it is different from the POP3 password.")
			}
			s.sendHTML(w, r, 403, s.loginPage(ctx, msg), nil)
			return
		}
		if popPass != "" {
			pop3 = popPass
		}
		if smtpPass != "" {
			smtp = smtpPass
		}
		s.loginSucceeded(clientKey)
		s.loginSucceeded(accountKey)
		func() {
			defer func() {
				if rec := recover(); rec != nil {
					s.logf("registry login update failed: %v", rec)
				}
			}()
			s.registerUser(user, smtp, pop3, "", time.Now().Unix())
		}()
		token = s.newSession(user, smtp, pop3)
		ck := sessionCookie(token, s.cookieSecure(r))
		s.redirect(w, r, "/web/inbox", [][2]string{{ck[0], ck[1]}})
		return
	}
	if sess == nil {
		s.redirect(w, r, "/web", nil)
		return
	}
	if path == "/web/delete" {
		f := s.form(r)
		if !constEq(firstVal(f, "csrf"), sess.CSRF) {
			s.sendHTML(w, r, 403, s.pageShell(ctx, sess, "inbox", `<div class="err">`+html.EscapeString(ctx.t("CSRF error."))+`</div>`), nil)
			return
		}
		n, _ := strconv.Atoi(strings.TrimSpace(firstVal(f, "n")))
		if n <= 0 {
			s.redirect(w, r, "/web/inbox", nil)
			return
		}
		if err := s.deletePOP3Message(sess.User, sess.POP3, n); err != nil {
			s.logf("webmail delete: user=%q n=%d: %v", sess.User, n, err)
			s.redirect(w, r, "/web/inbox?error=1", nil)
			return
		}
		s.redirect(w, r, "/web/inbox?deleted=1", nil)
		return
	}
	if path == "/web/sent/delete" {
		f := s.form(r)
		if !constEq(firstVal(f, "csrf"), sess.CSRF) {
			s.sendHTML(w, r, 403, s.pageShell(ctx, sess, "sent", `<div class="err">`+html.EscapeString(ctx.t("CSRF error."))+`</div>`), nil)
			return
		}
		id := strings.TrimSpace(firstVal(f, "id"))
		if !sentIDRe.MatchString(id) {
			s.redirect(w, r, "/web/sent", nil)
			return
		}
		s.deleteSent(sess.User, id)
		s.redirect(w, r, "/web/sent?ok=deleted", nil)
		return
	}
	if path == "/web/logout" {
		f := s.form(r)
		if !constEq(firstVal(f, "csrf"), sess.CSRF) {
			s.sendHTML(w, r, 403, s.pageShell(ctx, sess, "", `<div class="err">`+html.EscapeString(ctx.t("CSRF error."))+`</div>`), nil)
			return
		}
		s.dropSession(token)
		ck := clearCookie(s.cookieSecure(r))
		s.redirect(w, r, "/web", [][2]string{{ck[0], ck[1]}})
		return
	}
	if path == "/web/send" {
		// CSRF protection is the session-bound token checked below; the
		// Origin header cannot be trusted behind onion gateways and
		// host-rewriting proxies (see the POST gate in server.go).
		var f map[string][]string
		var att *outboundAttachment
		maxAtt := s.maxAttachmentBytes()
		if strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "multipart/form-data") {
			r.Body = http.MaxBytesReader(w, r.Body, maxAtt+2*1024*1024)
			mr, err := r.MultipartReader()
			if err != nil {
				s.sendHTML(w, r, 413, s.composePage(ctx, sess, "", ctx.tf("Attachment upload failed. Maximum size: {size}.", map[string]string{"size": humanSize(int(maxAtt))})), nil)
				return
			}
			f = map[string][]string{}
			csrfOK := false
			haveAttachment := false
			var tmp *os.File
			defer func() {
				if tmp != nil {
					name := tmp.Name()
					_ = tmp.Close()
					_ = os.Remove(name)
				}
			}()
			for {
				part, perr := mr.NextPart()
				if perr == io.EOF {
					break
				}
				if perr != nil {
					s.sendHTML(w, r, 413, s.composePage(ctx, sess, "", ctx.tf("Attachment upload failed. Maximum size: {size}.", map[string]string{"size": humanSize(int(maxAtt))})), nil)
					return
				}
				name := part.FormName()
				if name == "csrf" {
					b, _ := io.ReadAll(io.LimitReader(part, 512))
					_ = part.Close()
					// Store the token into the form map as well: the generic
					// POST check below compares firstVal(f, "csrf") for every
					// /web/send request, and skipping the multipart branch left
					// it empty, so every multipart send failed with 403.
					if constEq(strings.TrimSpace(string(b)), sess.CSRF) {
						csrfOK = true
						f["csrf"] = append(f["csrf"], strings.TrimSpace(string(b)))
						continue
					}
					break
				}
				if part.FileName() != "" {
					if !csrfOK {
						_ = part.Close()
						break
					}
					if haveAttachment {
						_ = part.Close()
						continue
					}
					tmpFile, terr := os.CreateTemp("", "omattach-*")
					if terr != nil {
						_ = part.Close()
						s.sendHTML(w, r, 500, s.composePage(ctx, sess, "", ctx.t("Attachment upload failed.")), nil)
						return
					}
					n, cerr := io.Copy(tmpFile, io.LimitReader(part, maxAtt+1))
					_ = part.Close()
					tmp = tmpFile
					if cerr != nil {
						s.sendHTML(w, r, 413, s.composePage(ctx, sess, "", ctx.tf("Attachment upload failed. Maximum size: {size}.", map[string]string{"size": humanSize(int(maxAtt))})), nil)
						return
					}
					if n > maxAtt {
						s.sendHTML(w, r, 413, s.composePage(ctx, sess, "", ctx.tf("Attachment is too large. Maximum size: {size}.", map[string]string{"size": humanSize(int(maxAtt))})), nil)
						return
					}
					if _, serr := tmpFile.Seek(0, io.SeekStart); serr != nil {
						s.sendHTML(w, r, 500, s.composePage(ctx, sess, "", ctx.t("Attachment upload failed.")), nil)
						return
					}
					att = &outboundAttachment{Name: part.FileName(), ContentType: part.Header.Get("Content-Type"), Reader: tmpFile}
					haveAttachment = true
					continue
				}
				b, _ := io.ReadAll(io.LimitReader(part, 300_000))
				_ = part.Close()
				f[name] = append(f[name], string(b))
			}
			if !csrfOK {
				s.sendHTML(w, r, 403, s.composePage(ctx, sess, "", ctx.t("CSRF error.")), nil)
				return
			}
		} else {
			f = s.form(r)
		}
		if !constEq(firstVal(f, "csrf"), sess.CSRF) {
			s.sendHTML(w, r, 403, s.composePage(ctx, sess, "", ctx.t("CSRF error.")), nil)
			return
		}
		// Ban enforcement (om user ban): smtp / web-mail-out block the
		// webmail send path; the mailbox itself stays readable.
		if s.banBlocksSend(sess.User) {
			s.logf("send blocked: mailbox banned: user=%q", sess.User)
			s.sendHTML(w, r, 403, s.composePage(ctx, sess, "", ctx.t("Sending is disabled: this mailbox is banned.")), nil)
			return
		}
		to := strings.TrimSpace(firstVal(f, "to"))
		subject := strings.TrimSpace(firstVal(f, "subject"))
		body := firstVal(f, "body")
		if to == "" || len(to) > 320 || strings.ContainsAny(to, "\r\n") {
			s.sendHTML(w, r, 400, s.composePage(ctx, sess, "", ctx.t("Specify a valid recipient.")), nil)
			return
		}
		if strings.ContainsAny(subject, "\r\n") {
			s.sendHTML(w, r, 400, s.composePage(ctx, sess, "", ctx.t("Invalid subject.")), nil)
			return
		}
		if len(body) > 100_000 {
			s.sendHTML(w, r, 400, s.composePage(ctx, sess, "", ctx.t("Message is too large.")), nil)
			return
		}
		if err := s.smtpSendAttachment(sess.User, sess.SMTP, sess.User+"@"+s.Onion, to, subject, body, att); err != nil {
			s.logf("send error: %v", err)
			s.sendHTML(w, r, 502, s.composePage(ctx, sess, "", ctx.tf("Could not send: {err}", map[string]string{"err": err.Error()})), nil)
			return
		}
		entry := map[string]any{
			"id": randomToken(12), "to": to, "subject": subject,
			"date": time.Now().Format("2006-01-02 15:04"), "body": body,
		}
		// Keep the sent attachment names so the Sent view can show what
		// was attached; the payload itself is not stored again.
		if att != nil {
			size := int64(-1)
			if f, ok := att.Reader.(*os.File); ok {
				if st, err := f.Stat(); err == nil {
					size = st.Size()
				}
			}
			entry["attachments"] = []map[string]any{{"name": att.Name, "type": att.ContentType, "size": size}}
		}
		s.addSent(sess.User, entry)
		s.redirect(w, r, "/web/sent?ok=1", nil)
		return
	}
	s.sendHTML(w, r, 404, s.pageShell(ctx, sess, "", `<div class="err">`+html.EscapeString(ctx.t("Not found."))+`</div>`), nil)
}

var spamIndexRe = regexp.MustCompile(`^\d+\s*=\s*`)

// sentIDRe guards the id of a sent-message delete request; ids are
// randomToken values (URL-safe base64).
var sentIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// spamMatches reports whether an entry of the backend spam list blocks the
// given sender address, following the vendor backend semantics: an exact
// address match or a whole-domain match ("*@domain", also accepted written
// as a bare domain).
func spamMatches(entry, from string) bool {
	entry = strings.ToLower(strings.TrimSpace(entry))
	from = strings.ToLower(strings.TrimSpace(from))
	if entry == "" || from == "" {
		return false
	}
	if entry == from {
		return true
	}
	at := strings.LastIndexByte(from, '@')
	if at < 0 {
		return false
	}
	domain := from[at+1:]
	return entry == "*@"+domain || entry == domain
}

// spamRecognized filters mailbox items down to the messages whose sender is
// on the backend spam list, i.e. the messages OnionMail treats as spam.
func spamRecognized(entries []string, items []map[string]any) []map[string]any {
	out := []map[string]any{}
	for _, it := range items {
		from := strings.ToLower(fmt.Sprint(it["from"]))
		if i := strings.IndexByte(from, '<'); i >= 0 {
			if j := strings.IndexByte(from[i:], '>'); j > 0 {
				from = from[i+1 : i+j]
			}
		}
		for _, e := range entries {
			if spamMatches(e, from) {
				out = append(out, it)
				break
			}
		}
	}
	return out
}

// spamEntries normalizes the raw "spam list" reply: skips the backend
// chatter ("+OK", "Current SPAM list:", "EMPTY SPAM LIST") and strips the
// optional "N = " index prefix from every entry.
func spamEntries(lines []string) []string {
	out := []string{}
	for _, l := range lines {
		l = strings.TrimSpace(l)
		if l == "" || l == "." {
			continue
		}
		if strings.HasPrefix(l, "+OK") || strings.HasPrefix(l, "-ERR") {
			l = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(l, "+OK"), "-ERR"))
			if l == "" {
				continue
			}
		}
		if strings.Contains(strings.ToLower(l), "spam list") {
			continue
		}
		l = strings.TrimSpace(spamIndexRe.ReplaceAllString(l, ""))
		if l == "" {
			continue
		}
		out = append(out, l)
	}
	return out
}

// spamPage renders the webmail Spam tab. The list itself is read-only:
// like in the original OnionMail the spam list is edited only through the
// ControlPort (telnet: "spam add <address>" / "spam del <entry>"). When ok
// is set the tab shows the mailbox messages recognized as spam (senders on
// the spam list); otherwise it shows the list itself plus the OK button.
func (s *Server) spamPage(ctx *reqCtx, sess *Session, msgs bool) string {
	entries := []string{}
	// A missing or unreadable list behaves like an empty one.
	if lines, err := s.controlListLines("spam list", 10*time.Second); err == nil {
		entries = spamEntries(lines)
	}
	listRows := strings.Builder{}
	if len(entries) == 0 {
		listRows.WriteString(`<div class="row"><div class="from">` + html.EscapeString(ctx.t("Spam list is empty.")) + `</div><div class="subj"></div><div></div><div></div></div>`)
	} else {
		for _, e := range entries {
			listRows.WriteString(`<div class="row">
<div class="from">` + html.EscapeString(e) + `</div>
<div class="subj"></div>
<div></div><div></div></div>`)
		}
	}
	listBlock := `<div class="list">` + listRows.String() + `</div>`
	okBtn := `<a class="btn" href="/web/spam?ok=1">` + html.EscapeString(ctx.t("OK")) + `</a>`

	var body string
	if !msgs {
		body = `<div class="top"><h1>` + html.EscapeString(ctx.t("Spam")) + `</h1>
<span class="muted">` + html.EscapeString(ctx.tf("Addresses: {n}", map[string]string{"n": strconv.Itoa(len(entries))})) + `</span></div>` + listBlock + `
<div style="margin-top:16px">` + okBtn + `</div>`
		return s.pageShell(ctx, sess, "spam", body)
	}

	// Messages view: mailbox messages recognized as spam, nothing else.
	// The spam list itself stays one click away on /web/spam.
	header := `<div class="top"><div><h1>` + html.EscapeString(ctx.t("Spam")) + `</h1>
<span class="muted">` + html.EscapeString(ctx.t("Recognized as spam")) + `</span></div>
<a class="btn ghost small" href="/web/spam">` + html.EscapeString(ctx.t("Spam list")) + `</a></div>`
	items, err := s.inboxItems(sess.User, sess.POP3, 300)
	if err != nil {
		header += `<div class="err">` + html.EscapeString(ctx.tf("Could not open mailbox: {err}", map[string]string{"err": err.Error()})) + `</div>`
		items = nil
	}
	spam := spamRecognized(entries, items)
	rows := strings.Builder{}
	if len(spam) == 0 {
		rows.WriteString(`<div class="row"><div class="from">` + html.EscapeString(ctx.t("No messages recognized as spam.")) + `</div><div class="subj"></div><div></div><div></div></div>`)
	} else {
		for _, it := range spam {
			n := it["n"]
			fmt.Fprintf(&rows, `<a class="row" href="/web/message?n=%v&amp;f=spam">
<div class="from">%s</div>
<div class="subj">%s%s%s</div>
<div class="date">%s</div>
<div class="size">%s</div></a>`, n, html.EscapeString(fmt.Sprint(it["from"])), html.EscapeString(fmt.Sprint(it["subject"])),
				pgpBadge(ctx, fmt.Sprint(it["pgp"])), snippetHTML(it["snippet"]),
				html.EscapeString(fmt.Sprint(it["date"])), humanSize(intVal(it["size"])))
		}
	}
	body = header + `
<div class="list">` + rows.String() + `</div>`
	return s.pageShell(ctx, sess, "spam", body)
}
