package front

import (
	"net/http"
	"os"
	"strings"
	"time"

	"onionmail/internal/olang"
)

// NewFrontOnly builds a Server for front-only mode: the OnionMail server is
// not configured or not generated yet, so servers.d/<NICK>.conf does not
// exist and NewServer fails. Exiting there made om-front die right after the
// entrypoint printed "ready: front only" and restart-looped the container.
// NewFrontOnly returns a working Server with an empty Onion address instead:
// mail flows stay unusable until the operator configures the server, but the
// web front keeps serving.
func NewFrontOnly() (*Server, error) {
	b, err := olang.Load("")
	if err != nil {
		return nil, err
	}
	nick := os.Getenv("ONIONMAIL_NICK")
	if nick == "" {
		nick = "onionmail"
	}
	display := strings.TrimSpace(os.Getenv("ONIONMAIL_DISPLAY_NAME"))
	if display == "" {
		display = "example"
	}
	bind := strings.TrimSpace(os.Getenv("WEB_BIND"))
	if bind == "" {
		bind = "127.0.0.1"
	}
	port := os.Getenv("WEB_PORT")
	if port == "" {
		port = "18000"
	}
	theme := strings.ToLower(strings.TrimSpace(os.Getenv("ONIONMAIL_THEME")))
	if theme == "" {
		theme = "light"
	}
	return &Server{
		Nick: nick, DisplayName: display, Bind: bind, Port: port, Upstream: "127.0.0.1:18001",
		SMTPPort: 20025, POP3Port: 20110,
		ServerDir:    "/etc/onionmail/servers.d/1-" + nick + ".conf",
		SentDir:      "/var/lib/onionmail/webmail/sent",
		MailDir:      "/var/onionmail/" + nick,
		Registry:     "/var/lib/onionmail/webmail/registry.json",
		RegistryKey:  defaultRegistryKeyPath,
		ThemeDir:     envOr("ONIONMAIL_THEME_DIR", "/usr/local/share/onionmail/theme"),
		DefaultTheme: theme, Bundle: b,
		AdminToken: randomToken(24),
		Client: &http.Client{
			Timeout: 240 * time.Second,
			Transport: &http.Transport{
				DisableCompression: true,
				DisableKeepAlives:  true,
			},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		Log:      os.Stdout,
		sessions: map[string]*Session{},

		loginFailures: map[string][]time.Time{},
		pop3Cache:     map[string]pop3CacheEntry{},
	}, nil
}
