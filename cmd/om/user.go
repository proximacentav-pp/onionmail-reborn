package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"onionmail/internal/omcore"
)

// Mailbox and exit-login validation mirrors the rules enforced by the Java
// server (ControlSession.SA_ADDUSR) and by the web front (userRe/aliasRe),
// so a name accepted here is never rejected later by the backend.
var (
	omUserRe       = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{1,14}[a-z0-9]$`)
	omExitRe       = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{2,30}[a-z0-9]$`)
	omExitServerRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)
)

// omPassMinLen is the floor used when the backend configuration cannot
// be read; the Java backend default (Config.PasswordSize) is 24.
const omPassMinLen = 24

// backendPasswordMinLen returns the minimum password length the backend
// enforces on addusr (Config.PasswordSize). The directive is read from
// the server configuration files in /etc/onionmail (the shipped
// filesystem.conf sets 39); the last occurrence wins, matching how the
// Java backend concatenates the .conf files. Values below 7 are
// impossible (the backend parser clamps PasswordSize to 7..256), so 7
// is the floor for a value read from the configuration.
func backendPasswordMinLen() int {
	return backendPasswordMinLenFrom("/etc/onionmail")
}

// backendPasswordMinLenFrom is backendPasswordMinLen with an injectable
// configuration directory so tests can point it at a temp dir.
func backendPasswordMinLenFrom(dir string) int {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return omPassMinLen
	}
	var names []string
	for _, e := range ents {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".conf") {
			names = append(names, filepath.Join(dir, e.Name()))
		}
	}
	sort.Strings(names)
	n := 0
	for _, f := range names {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(b), "\n") {
			fields := strings.Fields(strings.TrimSpace(strings.ToLower(line)))
			if len(fields) >= 2 && fields[0] == "passwordsize" {
				if v, err := strconv.Atoi(fields[1]); err == nil {
					n = v
				}
			}
		}
	}
	if n == 0 {
		return omPassMinLen
	}
	if n < 7 {
		return 7
	}
	if n > 256 {
		return 256
	}
	return n
}

// userRmInput buffers stdin for the Y/N confirmation; a dedicated reader so
// the password prompt code and the confirmation never fight over the buffer.
var userRmInput = bufio.NewReader(os.Stdin)

func userCmd(args []string) int {
	if len(args) == 0 {
		userUsage()
		return 1
	}
	switch args[0] {
	case "new":
		return userNewCmd(args[1:])
	case "rm":
		return userRmCmd(args[1:])
	case "stat":
		return userStatCmd(args[1:])
	case "ban":
		return userBanCmd(args[1:])
	case "unban":
		return userUnbanCmd(args[1:])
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
	fmt.Fprintln(os.Stderr, "Usage:")
	fmt.Fprintln(os.Stderr, "  om user new --name NAME [--exit-name EXIT] [--exit-server SERVER] [--passwd]")
	fmt.Fprintln(os.Stderr, "    --name NAME         mailbox name, the part before @<server>.onion")
	fmt.Fprintln(os.Stderr, "    --exit-name EXIT    exit (clearnet) username, the part before @<exit-domain>;")
	fmt.Fprintln(os.Stderr, "                        without it the mailbox has no clearnet send/receive access")
	fmt.Fprintln(os.Stderr, "    --exit-server SRV   exit server domain used for the clearnet address;")
	fmt.Fprintln(os.Stderr, "                        without it the best exit server is picked automatically")
	fmt.Fprintln(os.Stderr, "    --passwd            ask for the POP3 and SMTP passwords interactively (like passwd);")
	fmt.Fprintln(os.Stderr, "                        when stdin is not a terminal (pipe or docker exec -i) two")
	fmt.Fprintln(os.Stderr, "                        plain lines are read instead, POP3 first, then SMTP;")
	fmt.Fprintln(os.Stderr, "                        the minimum length is set by the server (PasswordSize,")
	fmt.Fprintln(os.Stderr, "                        see /etc/onionmail/filesystem.conf; default 24);")
	fmt.Fprintln(os.Stderr, "                        without it the server generates both passwords")
	fmt.Fprintln(os.Stderr, "  om user rm NAME")
	fmt.Fprintln(os.Stderr, "    ask Y/N and, when answered Y, delete the mailbox and all the user's data:")
	fmt.Fprintln(os.Stderr, "    the server-side mailbox (deluser), its exit alias, the webmail sent")
	fmt.Fprintln(os.Stderr, "    messages and the local registry entry; N (or anything else) aborts")
	fmt.Fprintln(os.Stderr, "  om user stat [NAME] [--max N]")
	fmt.Fprintln(os.Stderr, "    show how much disk space the user's mail takes, split into incoming")
	fmt.Fprintln(os.Stderr, "    (POP3 mailbox) and outgoing (webmail sent store) bytes; without NAME")
	fmt.Fprintln(os.Stderr, "    the TOP of the biggest mailboxes is printed (10 positions by default)")
	fmt.Fprintln(os.Stderr, "    --max N  limit the TOP to N positions (1..99999); -1 means no limit")
	fmt.Fprintln(os.Stderr, "  om user ban <user@domain.onion> [options]")
	fmt.Fprintln(os.Stderr, "    restrict a mailbox across channels, revoke the sessions in them and")
	fmt.Fprintln(os.Stderr, "    notify the user; webmail sign-in and reading stay available (read-only)")
	fmt.Fprintln(os.Stderr, "    --reason TEXT            free-text reason, default \"no-reason\"")
	fmt.Fprintln(os.Stderr, "    --duration SPEC          <N>d|h|m|y (N > 0) or forever|-1|inf|infinity,")
	fmt.Fprintln(os.Stderr, "                             default \"forever\"")
	fmt.Fprintln(os.Stderr, "    --scope LIST             channels to BLOCK, comma-separated: pop3, smtp,")
	fmt.Fprintln(os.Stderr, "                             web-mail, web-mail-in, web-mail-out, all;")
	fmt.Fprintln(os.Stderr, "                             default \"all\"; unlisted channels stay usable")
	fmt.Fprintln(os.Stderr, "    --include-aliases        ban the exit/VMAT logins too (default)")
	fmt.Fprintln(os.Stderr, "    --no-include-aliases     do not extend the ban to the aliases")
	fmt.Fprintln(os.Stderr, "    --dry-run                validate and print the plan, change nothing")
	fmt.Fprintln(os.Stderr, "    --yes                    skip the confirmation prompt")
	fmt.Fprintln(os.Stderr, "    --json                   machine-readable output")
	fmt.Fprintln(os.Stderr, "    --force                  allow re-ban, banning sysop/service accounts")
	fmt.Fprintln(os.Stderr, "  om user unban <user@domain.onion> [--scope LIST] [--force] [--json]")
	fmt.Fprintln(os.Stderr, "    remove the matching restriction, restore the channels, clear the")
	fmt.Fprintln(os.Stderr, "    pending expiry and write the audit entry")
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

// validateExitServer checks an explicit --exit-server domain: a plain
// DNS-like name, lower case, no scheme, no port.
func validateExitServer(domain string) error {
	if len(domain) < 4 || len(domain) > 255 {
		return errors.New("4-255 chars")
	}
	if strings.Contains(domain, "..") {
		return errors.New("empty label between dots")
	}
	if !omExitServerRe.MatchString(domain) {
		return errors.New("must be a domain name like exit.example.org")
	}
	return nil
}

func userNewCmd(args []string) int {
	name := ""
	exitName := ""
	exitServer := ""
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
		case a == "--exit-server" || strings.HasPrefix(a, "--exit-server="):
			v := strings.TrimPrefix(a, "--exit-server=")
			if a == "--exit-server" {
				var ok bool
				if v, ok = next(&i); !ok {
					fmt.Fprintln(os.Stderr, "om user new: --exit-server requires a value")
					return 1
				}
			}
			exitServer = strings.ToLower(strings.TrimSpace(v))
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
	if exitServer != "" {
		if err := validateExitServer(exitServer); err != nil {
			fmt.Fprintf(os.Stderr, "om user new: invalid --exit-server: %v\n", err)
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
	exitDomain := ""
	if exitName != "" {
		vmatMail, vmatPass, exitDomain = setupExitName(name, exitName, exitServer)
	}

	// Report format requested by the operator; extra fields are appended.
	fmt.Println("username: " + name)
	if exitName != "" {
		fmt.Println("exit-username: " + exitName)
		if exitDomain != "" {
			fmt.Println("exit_name: " + exitName + "@" + exitDomain)
		}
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

// setupExitName registers the clearnet (VMAT) address exitName@<exit>
// for the new mailbox. The exit server is taken from the --exit-server
// flag when given; otherwise the best exit server reported by the control
// port is used. When the exit username differs from the mailbox name
// an alias exitName -> name is created first, so mail arriving as
// exitName@<server>.onion still reaches the mailbox. It returns the
// registered VMAT address (empty when registration failed), the VMAT
// password issued by the exit server and the exit domain that was chosen
// (empty when no exit server was available), so the caller can print the
// full exit_name address even when the registration itself failed.
func setupExitName(name, exitName, exitServer string) (string, string, string) {
	domain := exitServer
	var flags string
	if domain == "" {
		var err error
		domain, flags, err = bestExitDomain()
		if err != nil {
			fmt.Fprintln(os.Stderr, "om user new: warning: no exit server available, clearnet mail stays disabled: "+err.Error())
			return "", "", ""
		}
	}
	if flags != "" && !strings.ContainsRune(flags, 'V') {
		fmt.Fprintln(os.Stderr, "om user new: warning: exit server "+domain+" does not advertise VMAT support, trying anyway")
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
		return "", "", domain
	}
	if !strings.HasPrefix(reply[0], "+OK") {
		fmt.Fprintln(os.Stderr, "om user new: warning: VMAT registration failed: "+strings.TrimSpace(strings.TrimPrefix(reply[0], "-ERR")))
		return "", "", domain
	}
	kv := parseControlKV(reply)
	if kv["vmat"] != "1" {
		fmt.Fprintln(os.Stderr, "om user new: warning: exit server did not confirm the VMAT registration")
		return "", "", domain
	}
	vmatMail := exitName + "@" + domain
	if m := kv["vmatmail"]; m != "" {
		vmatMail = m
	}
	return vmatMail, kv["vmatpass"], domain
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

// userRmCmd deletes a mailbox together with all the data belonging to
// that user. It first asks for confirmation: only y/Y (or "yes"/"да")
// proceeds, any other answer - including EOF on a non-interactive stdin -
// aborts without touching anything.
func userRmCmd(args []string) int {
	name := ""
	for _, a := range args {
		switch {
		case a == "-h" || a == "--help":
			userUsage()
			return 0
		case strings.HasPrefix(a, "-"):
			fmt.Fprintf(os.Stderr, "om user rm: unknown argument %s\n", a)
			userUsage()
			return 1
		case name != "":
			fmt.Fprintln(os.Stderr, "om user rm: only one username is allowed")
			userUsage()
			return 1
		default:
			name = strings.ToLower(strings.TrimSpace(a))
		}
	}
	if name == "" {
		fmt.Fprintln(os.Stderr, "om user rm: username is required")
		userUsage()
		return 1
	}
	if err := validateMailName(name); err != nil {
		fmt.Fprintf(os.Stderr, "om user rm: invalid username: %v\n", err)
		return 1
	}
	// Check the mailbox before asking, so a typo does not lead into a
	// destructive confirmation dialog.
	line, err := omcore.ControlCommand("vrfy "+name, 30*time.Second)
	if err != nil {
		fmt.Fprintln(os.Stderr, "om user rm: "+err.Error())
		return 1
	}
	if !strings.HasPrefix(line, "+OK") {
		fmt.Fprintf(os.Stderr, "om user rm: user %s not found\n", name)
		return 1
	}

	fmt.Printf("Delete user %s and ALL their data (mailbox, passwords, alias, webmail sent mail)? This cannot be undone. Y/N: ", name)
	if !readYesNo() {
		fmt.Println("Aborted. Nothing was deleted.")
		return 0
	}

	// The exit (VMAT) login registered for this mailbox, if any: the
	// registry keeps it as "exit". Deleting the alias frees the clearnet
	// name; failures are warnings because deluser still must run.
	entry := registryEntry(name)
	exitLogin := strings.ToLower(strings.TrimSpace(registryStr(entry, "exit")))
	if exitLogin != "" && exitLogin != name {
		if line, err := omcore.ControlCommand("delalias "+exitLogin, 30*time.Second); err != nil || !strings.HasPrefix(line, "+OK") {
			detail := line
			if err != nil {
				detail = err.Error()
			}
			fmt.Fprintln(os.Stderr, "om user rm: warning: exit alias "+exitLogin+" was not removed: "+strings.TrimSpace(detail))
		} else {
			fmt.Println("alias removed: " + exitLogin)
		}
	}

	// deluser wipes every server-side trace of the user: the encrypted
	// mailbox database, its index, the property file and the spam list
	// (SrvIdentity.usrDestroy).
	line, err = omcore.ControlCommand("deluser "+name, 60*time.Second)
	if err != nil {
		fmt.Fprintln(os.Stderr, "om user rm: "+err.Error())
		return 1
	}
	if !strings.HasPrefix(line, "+OK") {
		fmt.Fprintln(os.Stderr, "om user rm: "+strings.TrimSpace(strings.TrimPrefix(line, "-ERR")))
		return 1
	}
	fmt.Println("mailbox destroyed: " + name)

	// Webmail data owned by the user: the sent-message store and the
	// registry entry with its credentials.
	if path, n := removeSentStore(name); n {
		fmt.Println("webmail sent removed: " + path)
	}
	if err := removeRegistryEntry(name); err != nil {
		fmt.Fprintln(os.Stderr, "om user rm: warning: registry entry not removed: "+err.Error())
	} else {
		fmt.Println("registry entry removed")
	}
	fmt.Println("User " + name + " deleted.")
	return 0
}

// readYesNo reads a single answer line and accepts only y/Y/yes/д/да.
// EOF or any other input counts as "no": a non-interactive caller can
// never confirm a destructive action by accident.
func readYesNo() bool {
	line, err := userRmInput.ReadString('\n')
	if err != nil && line == "" {
		fmt.Println("N")
		return false
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes", "д", "да":
		return true
	}
	return false
}

// askMailPassword reads a password pair from the terminal the way passwd
// does: hidden input, confirmation, up to three attempts. When stdin is
// not an interactive terminal (a pipe, or docker exec without -it) the
// password is read as a single plain line instead; a closed stdin produces
// a hint about the missing terminal instead of the bare "EOF" error.
func askMailPassword(kind string) (string, error) {
	if !stdinTerminal() {
		return readPlainPassword(kind)
	}
	minLen := backendPasswordMinLen()
	for attempt := 1; attempt <= 3; attempt++ {
		fmt.Printf("New %s password (at least %d characters): ", kind, minLen)
		p1, err := readHiddenLine()
		if err != nil {
			return "", eofHint(err)
		}
		p1 = strings.TrimRight(p1, "\r\n")
		fmt.Printf("Retype new %s password: ", kind)
		p2, err := readHiddenLine()
		if err != nil {
			return "", eofHint(err)
		}
		p2 = strings.TrimRight(p2, "\r\n")
		if p1 != p2 {
			fmt.Println("Sorry, passwords do not match. Try again.")
			continue
		}
		if len(p1) < minLen {
			fmt.Printf("Password is too short: this server requires at least %d characters (PasswordSize in /etc/onionmail/filesystem.conf).\n", minLen)
			continue
		}
		return p1, nil
	}
	return "", errors.New("password entry failed")
}

// eofHint turns a bare io.EOF from the password prompt into a message
// that explains what happened and how to run the command interactively.
func eofHint(err error) error {
	if errors.Is(err, io.EOF) {
		return errors.New("no password entered (EOF): stdin is closed or ended; " +
			"run with a terminal, e.g. docker exec -it <container> om user new --passwd, " +
			"or pipe the POP3 and SMTP passwords on two lines")
	}
	return err
}

// readPlainPassword reads one password line from non-terminal stdin: echo
// cannot be disabled there, so the input stays visible and no retype
// confirmation is asked. Order is preserved: POP3 first, then SMTP.
// Works with "docker exec -i" (type one password per prompt) and with
// piped input (printf 'pop3pass\nsmtppass\n' | om user new ...).
func readPlainPassword(kind string) (string, error) {
	fmt.Printf("New %s password (stdin is not a terminal, input is visible): ", kind)
	line, err := apInput.ReadString('\n')
	p := strings.TrimRight(line, "\r\n")
	if err != nil && p == "" {
		return "", eofHint(err)
	}
	if min := backendPasswordMinLen(); len(p) < min {
		return "", fmt.Errorf("password is too short: this server requires at least %d characters (PasswordSize in /etc/onionmail/filesystem.conf)", min)
	}
	return p, nil
}
