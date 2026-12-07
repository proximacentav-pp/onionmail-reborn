package main

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"onionmail/internal/omcore"
)

// Mailbox and exit-login validation mirrors the rules enforced by the Java
// server (ControlSession.SA_ADDUSR) and by the web front (userRe/aliasRe),
// so a name accepted here is never rejected later by the backend.
var (
	omUserRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{1,14}[a-z0-9]$`)
	omExitRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{2,30}[a-z0-9]$`)
)

const omPassMinLen = 8

func userCmd(args []string) int {
	if len(args) == 0 {
		userUsage()
		return 1
	}
	switch args[0] {
	case "new":
		return userNewCmd(args[1:])
	case "-h", "--help", "help":
		userUsage()
		return 0
	default:
		fmt.Fprintf(os.Stderr, "om user: unknown subcommand %s\n", args[0])
		userUsage()
		return 1
	}
}

func userUsage() {
	fmt.Fprintln(os.Stderr, "Usage: om user new --name NAME [--exit-name EXIT] [--passwd]")
	fmt.Fprintln(os.Stderr, "  --name NAME      mailbox name, the part before @<server>.onion")
	fmt.Fprintln(os.Stderr, "  --exit-name EXIT exit (clearnet) username, the part before @<exit-domain>;")
	fmt.Fprintln(os.Stderr, "                   without it the mailbox has no clearnet send/receive access")
	fmt.Fprintln(os.Stderr, "  --passwd         ask for the POP3 and SMTP passwords interactively (like passwd);")
	fmt.Fprintln(os.Stderr, "                   without it the server generates both passwords")
}

// validateMailName applies the upstream SA_ADDUSR rules on top of the front's
// userRe: reserved names, leading/trailing dots, "..", the "sysop" substring
// and reserved suffixes are rejected by the Java server.
func validateMailName(name string) error {
	if !omUserRe.MatchString(name) {
		return errors.New("3-16 chars, Latin letters/digits/._-, no @")
	}
	if name == "server" || strings.Contains(name, "sysop") ||
		strings.HasPrefix(name, ".") || strings.HasSuffix(name, ".") ||
		strings.Contains(name, "..") {
		return errors.New("reserved or malformed name")
	}
	for _, suf := range []string{".onion", ".o", ".list", ".sys", ".sysop", ".op", ".app"} {
		if strings.HasSuffix(name, suf) {
			return errors.New("must not end with " + suf)
		}
	}
	return nil
}

// validateExitName mirrors validExitLogin in the web front (upstream alias rules).
func validateExitName(name string) error {
	if !omExitRe.MatchString(name) {
		return errors.New("4-32 chars, Latin letters/digits/._-, no @")
	}
	if name == "server" || strings.Contains(name, "..") {
		return errors.New("reserved or malformed name")
	}
	for _, suf := range []string{".onion", ".sys", ".op", ".list"} {
		if strings.HasSuffix(name, suf) {
			return errors.New("must not end with " + suf)
		}
	}
	return nil
}

func userNewCmd(args []string) int {
	name := ""
	exitName := ""
	passwd := false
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
		case a == "--name" || strings.HasPrefix(a, "--name="):
			v := strings.TrimPrefix(a, "--name=")
			if a == "--name" {
				var ok bool
				if v, ok = next(&i); !ok {
					fmt.Fprintln(os.Stderr, "om user new: --name requires a value")
					return 1
				}
			}
			name = strings.ToLower(strings.TrimSpace(v))
		case a == "--exit-name" || strings.HasPrefix(a, "--exit-name="):
			v := strings.TrimPrefix(a, "--exit-name=")
			if a == "--exit-name" {
				var ok bool
				if v, ok = next(&i); !ok {
					fmt.Fprintln(os.Stderr, "om user new: --exit-name requires a value")
					return 1
				}
			}
			exitName = strings.ToLower(strings.TrimSpace(v))
		case a == "--passwd":
			passwd = true
		case a == "-h" || a == "--help":
			userUsage()
			return 0
		default:
			fmt.Fprintf(os.Stderr, "om user new: unknown argument %s\n", a)
			userUsage()
			return 1
		}
	}
	if name == "" {
		fmt.Fprintln(os.Stderr, "om user new: --name is required")
		userUsage()
		return 1
	}
	if err := validateMailName(name); err != nil {
		fmt.Fprintf(os.Stderr, "om user new: invalid --name: %v\n", err)
		return 1
	}
	if exitName != "" {
		if err := validateExitName(exitName); err != nil {
			fmt.Fprintf(os.Stderr, "om user new: invalid --exit-name: %v\n", err)
			return 1
		}
	}

	var pop3, smtp string
	if passwd {
		var err error
		if pop3, err = askMailPassword("POP3"); err != nil {
			fmt.Fprintln(os.Stderr, "om user new: "+err.Error())
			return 1
		}
		if smtp, err = askMailPassword("SMTP"); err != nil {
			fmt.Fprintln(os.Stderr, "om user new: "+err.Error())
			return 1
		}
	}

	// Create the mailbox. With --passwd the typed passwords are passed
	// explicitly (SA_ADDUSR order: user smtp pop3); otherwise both are
	// omitted and the Java server generates them, like the web form does.
	cmd := "addusr " + name
	if passwd {
		cmd += " " + smtp + " " + pop3
	}
	reply, err := omcore.ControlCommandFull(cmd, true, 30*time.Second)
	if err != nil {
		fmt.Fprintln(os.Stderr, "om user new: "+err.Error())
		return 1
	}
	if !strings.HasPrefix(reply[0], "+OK") {
		fmt.Fprintln(os.Stderr, "om user new: "+strings.TrimSpace(strings.TrimPrefix(reply[0], "-ERR")))
		return 1
	}
	kv := parseControlKV(reply)
	email := kv["mail"]
	pop3 = kv["pop3passwd"]
	smtp = kv["smtppasswd"]
	if email == "" {
		if onion := strings.TrimSpace(omcore.Str(omcore.DeriveState(), "onion")); onion != "" {
			email = name + "@" + onion
		}
	}
	if pop3 == "" || smtp == "" {
		fmt.Fprintln(os.Stderr, "om user new: server did not return the POP3/SMTP passwords")
		return 1
	}

	vmatMail := ""
	vmatPass := ""
	if exitName != "" {
		vmatMail, vmatPass = setupExitName(name, exitName)
	}

	// Report format requested by the operator; extra fields are appended.
	fmt.Println("username: " + name)
	if exitName != "" {
		fmt.Println("exit-username: " + exitName)
	}
	fmt.Println("POP3pass: " + pop3)
	fmt.Println("SMTPpass: " + smtp)
	fmt.Println("email: " + email)
	if vmatMail != "" {
		fmt.Println("email-VMAT: " + vmatMail)
	}
	if vmatPass != "" {
		fmt.Println("VMATpass: " + vmatPass)
	}
	return 0
}

// setupExitName registers the clearnet (VMAT) address exitName@<best-exit>
// for the new mailbox. When the exit username differs from the mailbox name
// an alias exitName -> name is created first, so mail arriving as
// exitName@<server>.onion still reaches the mailbox. It returns the
// registered VMAT address (empty when registration failed) and the VMAT
// password issued by the exit server.
func setupExitName(name, exitName string) (string, string) {
	domain, flags, err := bestExitDomain()
	if err != nil {
		fmt.Fprintln(os.Stderr, "om user new: warning: no exit server available, clearnet mail stays disabled: "+err.Error())
		return "", ""
	}
	if !strings.ContainsRune(flags, 'V') {
		fmt.Fprintln(os.Stderr, "om user new: warning: best exit ("+domain+") does not advertise VMAT support, trying anyway")
	}
	if exitName != name {
		line, err := omcore.ControlCommand("addalias "+exitName+" "+name, 30*time.Second)
		if err != nil || !strings.HasPrefix(line, "+OK") {
			detail := line
			if err != nil {
				detail = err.Error()
			}
			fmt.Fprintln(os.Stderr, "om user new: warning: exit login "+exitName+" was not added (it may already be taken): "+detail)
		}
	}
	reply, err := omcore.ControlCommandFull("vmatreg "+exitName+"@"+domain, true, 90*time.Second)
	if err != nil {
		fmt.Fprintln(os.Stderr, "om user new: warning: VMAT registration failed: "+err.Error())
		return "", ""
	}
	if !strings.HasPrefix(reply[0], "+OK") {
		fmt.Fprintln(os.Stderr, "om user new: warning: VMAT registration failed: "+strings.TrimSpace(strings.TrimPrefix(reply[0], "-ERR")))
		return "", ""
	}
	kv := parseControlKV(reply)
	if kv["vmat"] != "1" {
		fmt.Fprintln(os.Stderr, "om user new: warning: exit server did not confirm the VMAT registration")
		return "", ""
	}
	vmatMail := exitName + "@" + domain
	if m := kv["vmatmail"]; m != "" {
		vmatMail = m
	}
	return vmatMail, kv["vmatpass"]
}

// bestExitDomain asks the control port for the best exit server.
func bestExitDomain() (string, string, error) {
	line, err := omcore.ControlCommand("bestexit", 30*time.Second)
	if err != nil {
		return "", "", err
	}
	return parseBestExit(line)
}

// parseBestExit parses the single-line "bestexit" reply:
// "+OK <domain>: <onion>:<port> <flags> <p>%". Flags carry the exit
// capabilities; 'V' means VMAT support (canVMAT).
func parseBestExit(line string) (string, string, error) {
	if !strings.HasPrefix(line, "+OK") {
		return "", "", errors.New(strings.TrimSpace(strings.TrimPrefix(line, "-ERR")))
	}
	rest := strings.TrimSpace(strings.TrimPrefix(line, "+OK"))
	if rest == "" {
		return "", "", errors.New("empty reply")
	}
	fields := strings.Fields(rest)
	domain := strings.TrimSuffix(fields[0], ":")
	if domain == "" {
		return "", "", errors.New("cannot parse exit domain")
	}
	var flags string
	if len(fields) > 2 {
		flags = fields[2]
	}
	return domain, flags, nil
}

// parseControlKV turns "Key=value" (addusr) and "key: value" (vmatreg)
// reply lines into a lower-cased key map.
func parseControlKV(lines []string) map[string]string {
	kv := make(map[string]string)
	for _, l := range lines {
		var k, v string
		if i := strings.IndexByte(l, '='); i > 0 {
			k, v = l[:i], l[i+1:]
		} else if i := strings.Index(l, ": "); i > 0 && !strings.HasPrefix(l, "+OK") {
			k, v = l[:i], l[i+2:]
		} else {
			continue
		}
		if k = strings.ToLower(strings.TrimSpace(k)); k != "" {
			kv[k] = v
		}
	}
	return kv
}

// askMailPassword reads a password pair from the terminal the way passwd
// does: hidden input, confirmation, up to three attempts.
func askMailPassword(kind string) (string, error) {
	for attempt := 1; attempt <= 3; attempt++ {
		fmt.Printf("New %s password: ", kind)
		p1, err := readHiddenLine()
		if err != nil {
			return "", err
		}
		p1 = strings.TrimRight(p1, "\r\n")
		fmt.Printf("Retype new %s password: ", kind)
		p2, err := readHiddenLine()
		if err != nil {
			return "", err
		}
		p2 = strings.TrimRight(p2, "\r\n")
		if p1 != p2 {
			fmt.Println("Sorry, passwords do not match. Try again.")
			continue
		}
		if len(p1) < omPassMinLen {
			fmt.Printf("Password is too short: it must be at least %d characters.\n", omPassMinLen)
			continue
		}
		return p1, nil
	}
	return "", errors.New("password entry failed")
}
