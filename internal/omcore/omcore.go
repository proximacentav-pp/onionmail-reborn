package omcore

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	StatePath  = "/etc/onionmail/om.json"
	ServersDir = "/etc/onionmail/servers.d"
	// EnvFile is the .env snapshot written by the om setup environment
	// screen. It lives in /etc/onionmail (a persistent volume) so the
	// operator can copy it to the host .env used by docker compose.
	EnvFile     = "/etc/onionmail/.env"
	CoreConf    = "/etc/onionmail/core.conf"
	HTTPConf    = "/etc/onionmail/http.conf"
	POP3Conf    = "/etc/onionmail/pop3.conf"
	ControlConf = "/etc/onionmail/control.conf"
	Torrc       = "/etc/tor/torrc"
	TorLog      = "/var/log/onionmail/tor.log"
	ServicePass = "/etc/onionmail/.service_pass"
	WWWRoot     = "/var/lib/onionmail/wwwroot"

	// ExitDomain is the clearnet (VMAT) mail domain served by the exit
	// servers this fork registers mailboxes on: <exit-login>@<ExitDomain>.
	// Shared by the om CLI and the web front so both derive the canonical
	// VMAT address of a user the same way.
	ExitDomain       = "onionmail.info"
	DefaultLogo      = "/img/OM-BL.gif"
	DefaultSmallLogo = ""
	LogoMaxBytes     = 5 * 1024 * 1024

	// The upstream OnionMail control service listens on a private loopback
	// address.  The front owns the public loopback address and only proxies
	// there while ControlPort is enabled.
	ControlLocalIP     = "127.0.0.1"
	ControlUpstreamIP  = "127.0.0.2"
	DefaultControlPort = 9010

	// Optional SSH wrapper around the control port.  The SSH daemon binds
	// 127.0.0.1 only and allows forwarding solely to the control port.
	DefaultSSHPort     = 9011
	DefaultSSHUser     = "om"
	DefaultSSHAuth     = "password"
	DefaultSSHAlgo     = "ed25519"
	ControlSSHDir      = "/etc/onionmail/ssh"
	controlHostKey     = ControlSSHDir + "/control_host_ed25519_key"
	controlTUIKey      = ControlSSHDir + "/tui_ed25519"
	controlClientKey   = ControlSSHDir + "/client_authorized_key.pub"
	controlKnownHosts  = ControlSSHDir + "/tui_known_hosts"
	controlSSHDConf    = ControlSSHDir + "/sshd.conf"
	controlSSHHomeRoot = "/var/lib/onionmail/ssh-home"
	controlManagedUser = ControlSSHDir + "/managed_user"

	// IMAP (beta) is served by om-front on the loopback address next to
	// the POP3 backend.  Users either authenticate with their POP3
	// password (password_mode "pop3") or with a separate IMAP password
	// issued through the webmail (password_mode "separate").
	DefaultIMAPPort = 20143
)

type SSHAlgorithm struct {
	ID        string
	Label     string
	Kind      string
	Bits      int
	Supported bool
}

// ControlSSHAlgorithms lists the key types offered for encrypted telnet.
// OpenSSH only supports ed25519, RSA and NIST P-256/P-384/P-521 keys.
var ControlSSHAlgorithms = []SSHAlgorithm{
	{ID: "ed25519", Label: "ed25519", Kind: "ed25519", Supported: true},
	{ID: "rsa3072", Label: "RSA3072", Kind: "rsa", Bits: 3072, Supported: true},
	{ID: "rsa2048", Label: "RSA2048", Kind: "rsa", Bits: 2048, Supported: true},
	{ID: "rsa4096", Label: "RSA4096", Kind: "rsa", Bits: 4096, Supported: true},
	{ID: "ecdsa-secp256k1", Label: "ECDSA-secp256k1", Kind: "ecdsa", Bits: 256},
	{ID: "ecdsa-p256", Label: "ECDSA-P256", Kind: "ecdsa", Bits: 256, Supported: true},
	{ID: "ecdsa-p521", Label: "ECDSA-P521", Kind: "ecdsa", Bits: 521, Supported: true},
	{ID: "ecdsa-p384", Label: "ECDSA-P384", Kind: "ecdsa", Bits: 384, Supported: true},
	{ID: "ecdsa-p192", Label: "ECDSA-P192", Kind: "ecdsa", Bits: 192},
	{ID: "ecdsa-curve224", Label: "ECDSA-Curve224", Kind: "ecdsa", Bits: 224},
}

type State map[string]any

func Read(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(b)
}

func WriteKeep(path, text string, mode *os.FileMode) error {
	dir := filepath.Dir(path)
	if dir == "" {
		dir = "."
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	var oldMode os.FileMode
	var oldUID, oldGID int
	haveOld := false
	if st, err := os.Stat(path); err == nil {
		oldMode = st.Mode().Perm()
		if sys, ok := st.Sys().(*syscall.Stat_t); ok {
			oldUID, oldGID = int(sys.Uid), int(sys.Gid)
		}
		haveOld = true
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".omtmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.WriteString(text); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	m := os.FileMode(0o600)
	if mode != nil {
		m = *mode
	} else if haveOld {
		m = oldMode
	}
	if err := os.Chmod(tmpName, m); err != nil {
		return err
	}
	if haveOld {
		_ = os.Chown(tmpName, oldUID, oldGID)
	}
	return os.Rename(tmpName, path)
}

func StateLoad() State {
	b, err := os.ReadFile(StatePath)
	if err != nil {
		return nil
	}
	var st State
	if err := json.Unmarshal(b, &st); err != nil {
		return nil
	}
	return st
}

func lockStateFile() (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(StatePath), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(StatePath+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

func unlockStateFile(f *os.File) {
	if f == nil {
		return
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	_ = f.Close()
}

func StateSave(st State) error {
	f, err := lockStateFile()
	if err != nil {
		return err
	}
	defer unlockStateFile(f)
	return stateSaveLocked(st)
}

func UpdateState(fn func(State) error) error {
	f, err := lockStateFile()
	if err != nil {
		return err
	}
	defer unlockStateFile(f)
	st := StateLoad()
	if st == nil {
		st = State{}
	}
	if err := fn(st); err != nil {
		return err
	}
	return stateSaveLocked(st)
}

func stateSaveLocked(st State) error {
	st["updated"] = time.Now().Format("2006-01-02T15:04:05")
	if err := os.MkdirAll(filepath.Dir(StatePath), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	tmp, err := os.CreateTemp(filepath.Dir(StatePath), ".om.json.tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	mode := os.FileMode(0o600)
	if g, err := user.LookupGroup("debian-onionmail"); err == nil {
		gid, _ := strconv.Atoi(g.Gid)
		if err := os.Chown(tmpName, 0, gid); err == nil {
			mode = 0o640
		}
	}
	if err := os.Chmod(tmpName, mode); err != nil {
		return err
	}
	return os.Rename(tmpName, StatePath)
}

func FindServerConf(nick string) string {
	if nick != "" {
		p := filepath.Join(ServersDir, "1-"+nick+".conf")
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	if env := os.Getenv("ONIONMAIL_NICK"); env != "" {
		p := filepath.Join(ServersDir, "1-"+env+".conf")
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	files, _ := filepath.Glob(filepath.Join(ServersDir, "1-*.conf"))
	sort.Strings(files)
	if len(files) > 0 {
		return files[0]
	}
	return ""
}

func ParseKV(text, key string) string {
	re := regexp.MustCompile(`(?im)^\s*` + regexp.QuoteMeta(key) + `\s+([^\s#]+)`)
	m := re.FindStringSubmatch(text)
	if m == nil {
		return ""
	}
	return m[1]
}

func controlConfPort() int {
	v := ParseKV(Read(ControlConf), "ControlPort")
	n, err := strconv.Atoi(v)
	if err != nil || n < 1024 || n > 65535 {
		return DefaultControlPort
	}
	return n
}

func controlConfRootPass() string {
	for _, line := range strings.Split(Read(ControlConf), "\n") {
		f := strings.Fields(line)
		if len(f) >= 2 && strings.EqualFold(f[0], "RootPass") {
			return f[1]
		}
	}
	return ""
}

func ControlFromState(st State) (enabled bool, port int) {
	ctrl := Obj(st, "control")
	enabled = Bool(ctrl, "enabled", true)
	port = Int(ctrl, "port", 0)
	if port < 1024 || port > 65535 {
		port = controlConfPort()
	}
	return enabled, port
}

func ControlPort() int {
	_, port := ControlFromState(LoadState())
	return port
}

func ControlRootPass(st State) string {
	if p := Str(Obj(st, "control"), "root_password"); p != "" {
		return p
	}
	return controlConfRootPass()
}

func ControlSSHPass(st State) string {
	ctrl := Obj(st, "control")
	if p := Str(ctrl, "ssh_password"); len(p) >= 8 {
		return p
	}
	return ControlRootPass(st)
}

func EnsureSSHPassword() (string, error) {
	var out string
	err := UpdateState(func(st State) error {
		ctrl := Obj(st, "control")
		if p := Str(ctrl, "ssh_password"); len(p) >= 8 {
			out = p
			return nil
		}
		p := randomAlphaNum(24)
		if p == "" {
			return fmt.Errorf("cannot generate SSH password")
		}
		ctrl["ssh_password"] = p
		st["control"] = ctrl
		out = p
		return nil
	})
	return out, err
}

func randomAlphaNum(n int) string {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
	out := make([]byte, n)
	limit := 256 - 256%len(alphabet)
	buf := make([]byte, n)
	for i := 0; i < n; {
		if _, err := rand.Read(buf); err != nil {
			return ""
		}
		for _, b := range buf {
			if int(b) >= limit {
				continue
			}
			out[i] = alphabet[int(b)%len(alphabet)]
			i++
			if i == n {
				break
			}
		}
	}
	return string(out)
}

// ControlSSHFromState returns the optional encrypted control port settings.
func ControlSSHFromState(st State) (enabled bool, port int, user, mode string) {
	ctrl := Obj(st, "control")
	enabled = Bool(ctrl, "ssh_enabled", false)
	port = Int(ctrl, "ssh_port", 0)
	if port < 1024 || port > 65535 {
		port = DefaultSSHPort
	}
	user = StrDef(ctrl, "ssh_user", DefaultSSHUser)
	mode = StrDef(ctrl, "ssh_mode", "unactive")
	if mode != "sshtunnel" && mode != "unactive" {
		mode = "unactive"
	}
	if !enabled {
		mode = "unactive"
	}
	return enabled, port, user, mode
}

// IMAPFromState returns the IMAP (beta) service settings from om.json:
// whether the IMAP listener is enabled, the port it must listen on and
// the user password mode ("pop3" = POP3 password, "separate" = per-user
// IMAP password issued by the webmail).  Invalid or missing values fall
// back to the safe defaults (disabled, DefaultIMAPPort, POP3 mode).
func IMAPFromState(st State) (enabled bool, port int, passwordMode string) {
	imap := Obj(st, "imap")
	enabled = Bool(imap, "enabled", false)
	port = Int(imap, "port", DefaultIMAPPort)
	if port < 1024 || port > 65535 {
		port = DefaultIMAPPort
	}
	passwordMode = StrDef(imap, "password_mode", "pop3")
	if passwordMode != "pop3" && passwordMode != "separate" {
		passwordMode = "pop3"
	}
	return enabled, port, passwordMode
}

func ControlSSHPaths() (hostKey, clientKey, knownHosts, conf, authorizedDir, managedUser string) {
	return controlHostKey, controlTUIKey, controlKnownHosts, controlSSHDConf, controlSSHHomeRoot, controlManagedUser
}

func ControlSSHAuthFromState(st State) (auth, algo string) {
	ctrl := Obj(st, "control")
	auth = StrDef(ctrl, "ssh_auth", DefaultSSHAuth)
	if auth != "password" && auth != "key" {
		auth = DefaultSSHAuth
	}
	algo = StrDef(ctrl, "ssh_algo", DefaultSSHAlgo)
	if _, ok := SSHAlgoByID(algo); !ok {
		algo = DefaultSSHAlgo
	}
	return auth, algo
}

func SSHAlgoByID(id string) (SSHAlgorithm, bool) {
	for _, a := range ControlSSHAlgorithms {
		if a.ID == id {
			return a, true
		}
	}
	return SSHAlgorithm{}, false
}

func SSHAlgoLabel(id string) string {
	if a, ok := SSHAlgoByID(id); ok {
		return a.Label
	}
	return DefaultSSHAlgo
}

// ControlSSHClientKeyInfo returns the fingerprint of the optional client
// public key installed for encrypted telnet.
func ControlSSHClientKeyInfo() (string, bool) {
	if strings.TrimSpace(Read(controlClientKey)) == "" {
		return "", false
	}
	out, err := exec.Command("ssh-keygen", "-l", "-f", controlClientKey).CombinedOutput()
	if err != nil {
		return "invalid", true
	}
	fields := strings.Fields(string(out))
	if len(fields) < 2 {
		return "invalid", true
	}
	return fields[1], true
}

// ControlSSHAddClientKey installs one public key for encrypted telnet logins.
// The key must match the algorithm selected in the state.
func ControlSSHAddClientKey(st State, pub string) error {
	pub = strings.TrimSpace(pub)
	if pub == "" {
		return fmt.Errorf("public key is empty")
	}
	if strings.ContainsAny(pub, "\r\n") {
		return fmt.Errorf("public key must be a single line")
	}
	auth, algoID := ControlSSHAuthFromState(st)
	if auth != "key" {
		return fmt.Errorf("set encrypted telnet auth to key first")
	}
	algo, ok := SSHAlgoByID(algoID)
	if !ok {
		return fmt.Errorf("unknown key algorithm %q", algoID)
	}
	if !algo.Supported {
		return fmt.Errorf("OpenSSH does not support %s", algo.Label)
	}
	if err := validateSSHClientKey(pub, algo); err != nil {
		return err
	}
	if err := os.MkdirAll(ControlSSHDir, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(controlClientKey, []byte(pub+"\n"), 0o600); err != nil {
		return err
	}
	if Bool(Obj(st, "control"), "ssh_enabled", false) {
		if err := EnsureControlSSH(st); err != nil {
			return err
		}
	}
	return nil
}

func ControlSSHRemoveClientKey(st State) error {
	if err := os.Remove(controlClientKey); err != nil && !os.IsNotExist(err) {
		return err
	}
	if Bool(Obj(st, "control"), "ssh_enabled", false) {
		return EnsureControlSSH(st)
	}
	return nil
}

func validateSSHClientKey(pub string, algo SSHAlgorithm) error {
	switch algo.Kind {
	case "ed25519":
		if !strings.HasPrefix(pub, "ssh-ed25519 ") {
			return fmt.Errorf("%s public key required", algo.Label)
		}
	case "rsa":
		if !strings.HasPrefix(pub, "ssh-rsa ") {
			return fmt.Errorf("%s public key required", algo.Label)
		}
	case "ecdsa":
		if !strings.HasPrefix(pub, fmt.Sprintf("ecdsa-sha2-nistp%d ", algo.Bits)) {
			return fmt.Errorf("%s public key required", algo.Label)
		}
	default:
		return fmt.Errorf("unsupported key algorithm")
	}
	f, err := os.CreateTemp("", "om-sshkey-*.pub")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if _, err := f.WriteString(pub + "\n"); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	out, err := exec.Command("ssh-keygen", "-l", "-f", name).CombinedOutput()
	if err != nil {
		return fmt.Errorf("invalid public key: %s", strings.TrimSpace(string(out)))
	}
	re := regexp.MustCompile(`^\s*(\d+)\s+\S+\s+.*\(([A-Za-z0-9-]+)\)\s*$`)
	m := re.FindStringSubmatch(strings.TrimSpace(string(out)))
	if m == nil {
		return fmt.Errorf("invalid public key")
	}
	bits, _ := strconv.Atoi(m[1])
	kind := strings.ToUpper(m[2])
	switch algo.Kind {
	case "ed25519":
		if kind != "ED25519" {
			return fmt.Errorf("%s public key required", algo.Label)
		}
	case "rsa":
		if kind != "RSA" || bits != algo.Bits {
			return fmt.Errorf("%s public key required", algo.Label)
		}
	case "ecdsa":
		if kind != "ECDSA" || bits != algo.Bits {
			return fmt.Errorf("%s public key required", algo.Label)
		}
	}
	return nil
}

var sshUserRe = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)

var reservedSSHUsers = map[string]bool{
	"root": true, "daemon": true, "bin": true, "sys": true, "sync": true,
	"games": true, "man": true, "lp": true, "mail": true, "news": true,
	"uucp": true, "proxy": true, "www-data": true, "backup": true,
	"list": true, "irc": true, "_apt": true, "nobody": true, "sshd": true,
	"debian-tor": true, "debian-onionmail": true, "messagebus": true,
	"systemd-network": true, "systemd-timesync": true,
}

func sshUserExists(name string) bool {
	_, err := user.Lookup(name)
	return err == nil
}

func runSSHCmd(name string, args ...string) error {
	path, err := exec.LookPath(name)
	if err != nil {
		return err
	}
	out, err := exec.Command(path, args...).CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return fmt.Errorf("%s: %v: %s", name, err, msg)
		}
		return fmt.Errorf("%s: %v", name, err)
	}
	return nil
}

func setSSHPasswordHash(user, hash string) error {
	if strings.ContainsAny(user, ":\r\n") || strings.ContainsAny(hash, "\r\n") {
		return fmt.Errorf("invalid SSH credential")
	}
	path, err := exec.LookPath("chpasswd")
	if err != nil {
		return err
	}
	cmd := exec.Command(path, "-e")
	cmd.Stdin = strings.NewReader(user + ":" + hash + "\n")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("chpasswd: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func sshPasswordHash(pass string) (string, error) {
	path, err := exec.LookPath("openssl")
	if err != nil {
		return "", err
	}
	cmd := exec.Command(path, "passwd", "-6", "-stdin")
	cmd.Stdin = strings.NewReader(pass + "\n")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("openssl passwd: %v: %s", err, strings.TrimSpace(string(out)))
	}
	hash := strings.TrimSpace(string(out))
	if !strings.HasPrefix(hash, "$") {
		return "", fmt.Errorf("openssl passwd: unexpected output")
	}
	return hash, nil
}

func ensureSSHKey(path, comment string) error {
	if pathExists(path) {
		return nil
	}
	if err := runSSHCmd("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", comment, "-f", path); err != nil {
		return err
	}
	_ = os.Chmod(path, 0o600)
	return nil
}

// EnsureControlSSH creates the dedicated SSH account, host/client keys and
// sshd configuration.  It is called from ApplyState (which runs as root).
func EnsureControlSSH(st State) error {
	ctrl := Obj(st, "control")
	ctrlPort := Int(ctrl, "port", controlConfPort())
	if ctrlPort < 1024 || ctrlPort > 65535 {
		ctrlPort = DefaultControlPort
	}
	sshPort := Int(ctrl, "ssh_port", DefaultSSHPort)
	if sshPort < 1024 || sshPort > 65535 || sshPort == ctrlPort {
		sshPort = DefaultSSHPort
	}
	sshUser := StrDef(ctrl, "ssh_user", DefaultSSHUser)
	if !sshUserRe.MatchString(sshUser) || reservedSSHUsers[sshUser] {
		return fmt.Errorf("invalid SSH user %q", sshUser)
	}
	if err := os.MkdirAll(ControlSSHDir, 0o700); err != nil {
		return err
	}
	if err := os.MkdirAll(controlSSHHomeRoot, 0o755); err != nil {
		return err
	}
	if err := ensureSSHKey(controlHostKey, "onionmail-control-host"); err != nil {
		return err
	}
	if err := ensureSSHKey(controlTUIKey, "onionmail-control-tui"); err != nil {
		return err
	}
	hostPub := strings.TrimSpace(Read(controlHostKey + ".pub"))
	tuiPub := strings.TrimSpace(Read(controlTUIKey + ".pub"))
	if hostPub == "" || tuiPub == "" {
		return fmt.Errorf("SSH public key is missing")
	}

	home := filepath.Join(controlSSHHomeRoot, sshUser)
	sshDir := filepath.Join(home, ".ssh")
	managed := strings.TrimSpace(Read(controlManagedUser))
	if managed != "" && managed != sshUser {
		if sshUserRe.MatchString(managed) && !reservedSSHUsers[managed] {
			_ = runSSHCmd("userdel", managed)
		}
		_ = os.RemoveAll(filepath.Join(controlSSHHomeRoot, managed))
	}
	if sshUserExists(sshUser) {
		if managed != sshUser {
			return fmt.Errorf("user %q already exists", sshUser)
		}
	} else {
		if err := runSSHCmd("useradd", "-M", "-d", home, "-s", "/usr/sbin/nologin", sshUser); err != nil {
			return err
		}
	}
	if err := os.WriteFile(controlManagedUser, []byte(sshUser+"\n"), 0o600); err != nil {
		return err
	}
	auth, _ := ControlSSHAuthFromState(st)
	passwordAuth := "no"
	if auth == "password" {
		passwordAuth = "yes"
	}
	if pass := ControlSSHPass(st); pass != "" {
		hash, err := sshPasswordHash(pass)
		if err != nil {
			return err
		}
		if err := setSSHPasswordHash(sshUser, hash); err != nil {
			return err
		}
	}
	_ = runSSHCmd("usermod", "-e", "", sshUser)

	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		return err
	}
	opts := fmt.Sprintf(`no-agent-forwarding,no-X11-forwarding,no-pty,permitopen="127.0.0.1:%d",command="/bin/false"`, ctrlPort)
	authLines := []string{opts + " " + tuiPub}
	if auth == "key" {
		if clientPub := strings.TrimSpace(Read(controlClientKey)); clientPub != "" {
			if strings.ContainsAny(clientPub, "\r\n") {
				return fmt.Errorf("invalid client public key")
			}
			authLines = append(authLines, opts+" "+clientPub)
		}
	}
	if err := os.WriteFile(filepath.Join(sshDir, "authorized_keys"), []byte(strings.Join(authLines, "\n")+"\n"), 0o600); err != nil {
		return err
	}
	if err := runSSHCmd("chown", "-R", sshUser+":"+sshUser, home); err != nil {
		return err
	}
	known := fmt.Sprintf("[127.0.0.1]:%d %s\n", sshPort, hostPub)
	if err := os.WriteFile(controlKnownHosts, []byte(known), 0o600); err != nil {
		return err
	}
	conf := fmt.Sprintf(`Port %d
ListenAddress 127.0.0.1
HostKey %s
PidFile /run/sshd-control.pid
AuthorizedKeysFile %s
PasswordAuthentication %s
PubkeyAuthentication yes
KbdInteractiveAuthentication no
PermitRootLogin no
AllowUsers %s
AllowTcpForwarding yes
GatewayPorts no
PermitOpen 127.0.0.1:%d
PermitTTY no
X11Forwarding no
AllowAgentForwarding no
AllowStreamLocalForwarding no
UsePAM no
StrictModes yes
ForceCommand /bin/false
LogLevel VERBOSE
`, sshPort, controlHostKey, filepath.Join(controlSSHHomeRoot, sshUser, ".ssh", "authorized_keys"), passwordAuth, sshUser, ctrlPort)
	if err := os.WriteFile(controlSSHDConf, []byte(conf), 0o600); err != nil {
		return err
	}
	return nil
}

type Server struct {
	Text  string
	Nick  string
	Onion string
}

func ParseServer(path string) Server {
	text := Read(path)
	s := Server{Text: text}
	re := regexp.MustCompile(`(?im)^\s*SMTPServer\s+(\S+)\s*\{`)
	if m := re.FindStringSubmatch(text); m != nil {
		s.Nick = m[1]
	}
	s.Onion = ParseKV(text, "Onion")
	return s
}

var onionRe = regexp.MustCompile(`[a-z2-7]{16,56}\.onion`)

func ParseFriends(text string) []string {
	re := regexp.MustCompile(`(?is)\bFriends\s*\{(.*?)\}`)
	m := re.FindStringSubmatch(text)
	if m == nil {
		return nil
	}
	return onionRe.FindAllString(m[1], -1)
}

func Obj(m map[string]any, key string) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	if v, ok := m[key].(map[string]any); ok {
		return v
	}
	return map[string]any{}
}

func Arr(m map[string]any, key string) []any {
	if m == nil {
		return nil
	}
	if v, ok := m[key].([]any); ok {
		return v
	}
	return nil
}

func Str(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	if v, ok := m[key].(string); ok {
		return v
	}
	return ""
}

func StrDef(m map[string]any, key, def string) string {
	if m == nil {
		return def
	}
	if v, ok := m[key].(string); ok && v != "" {
		return v
	}
	return def
}

func IntVal(v any, def int) int {
	switch x := v.(type) {
	case int:
		return x
	case int64:
		return int(x)
	case float64:
		return int(x)
	case json.Number:
		if n, err := x.Int64(); err == nil {
			return int(n)
		}
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(x)); err == nil {
			return n
		}
	}
	return def
}

func Int(m map[string]any, key string, def int) int {
	if m == nil {
		return def
	}
	if v, ok := m[key]; ok {
		return IntVal(v, def)
	}
	return def
}

func BoolVal(v any, def bool) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		switch strings.ToLower(strings.TrimSpace(x)) {
		case "yes", "true", "y", "1":
			return true
		case "no", "false", "n", "0":
			return false
		}
	case float64:
		return x != 0
	case int:
		return x != 0
	}
	return def
}

func Bool(m map[string]any, key string, def bool) bool {
	if m == nil {
		return def
	}
	if v, ok := m[key]; ok {
		return BoolVal(v, def)
	}
	return def
}

func BoolStr(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "yes", "true", "y", "1":
		return true
	}
	return false
}

func onOff(v bool, on, off string) string {
	if v {
		return on
	}
	return off
}

func parseNum(s string, def, mult int) int {
	m := regexp.MustCompile(`^([0-9]+)\s*([MGK]?)`).FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return def
	}
	n, _ := strconv.Atoi(m[1])
	switch strings.ToUpper(m[2]) {
	case "G":
		n *= 1024
	case "K":
		n = max(1, n/1024)
	}
	return n * mult
}

func envMap() map[string]string {
	out := map[string]string{}
	b, err := os.ReadFile("/proc/1/environ")
	if err != nil {
		return out
	}
	for _, part := range strings.Split(string(b), "\x00") {
		if i := strings.IndexByte(part, '='); i >= 0 {
			out[part[:i]] = part[i+1:]
		}
	}
	return out
}

func DeriveState() State {
	conf := FindServerConf("")
	srv := Server{}
	if conf != "" {
		srv = ParseServer(conf)
	}
	nick := srv.Nick
	if nick == "" {
		nick = StrDef(map[string]any{"v": os.Getenv("ONIONMAIL_NICK")}, "v", "")
		if nick == "" {
			nick = "onionmail"
		}
	}
	http := Read(HTTPConf)
	display := ParseKV(http, "HTTPServerName")
	display = regexp.MustCompile(`(?i)\s+onionmail\s+server\s*$`).ReplaceAllString(display, "")
	if display == "" {
		display = StrDef(map[string]any{"v": os.Getenv("ONIONMAIL_DISPLAY_NAME")}, "v", "example")
	}
	text := srv.Text
	debug := BoolStr(ParseKV(Read(CoreConf), "Debug"))
	autodel := BoolStr(ParseKV(Read(POP3Conf), "AutoDeleteReaded"))
	srvtype := strings.ToLower(ParseKV(text, "ServerType"))
	relay := BoolStr(ParseKV(text, "CanRelay"))
	logv := ParseKV(text, "LogVoucherTo") != "" || (strings.Contains(text, "LogVoucherTo") && !regexp.MustCompile(`(?im)^\s*#\s*LogVoucherTo`).MatchString(text))
	cden := Read(filepath.Join(WWWRoot, "config.denied.conf"))
	captchaDisabled := strings.ToLower(ParseKV(cden, "captcha-disable")) == "yes"
	logo := ParseKV(cden, "mainlogo")
	if logo == "" {
		logo = DefaultLogo
	}
	em := envMap()
	hostTor := "1"
	if v, ok := em["USE_HOST_TOR"]; ok {
		hostTor = v
	} else if v := os.Getenv("USE_HOST_TOR"); v != "" {
		hostTor = v
	}
	core := Read(CoreConf)
	tip := ParseKV(core, "TorIP")
	if tip == "" {
		tip = "127.0.0.1"
	}
	tport := ParseKV(core, "TorPort")
	if tport == "" {
		tport = "9050"
	}
	tportN, err := strconv.Atoi(tport)
	if err != nil {
		tportN = 9050
	}
	locale := os.Getenv("LANG")
	if locale == "" {
		locale = "C.UTF-8"
	}
	friends := ParseFriends(Read("/etc/onionmail/feed.conf"))
	onion := srv.Onion
	if onion == "" {
		onion = em["ONION_ADDRESS"]
	}
	return State{
		"lang":           "ru",
		"server_name":    display,
		"onion":          onion,
		"nick":           nick,
		"locale":         locale,
		"relay":          relay,
		"admin_password": strings.TrimSpace(Read(ServicePass)),
		"admin_enabled":  true,
		"admin_captcha":  !captchaDisabled,
		"limits": map[string]any{
			"max_messages":   parseNum(ParseKV(text, "MaxMsgXuser"), 256, 1),
			"max_message_mb": parseNum(ParseKV(text, "MaxMsgSize"), 256, 1),
			"box_mb":         4096,
			"max_ml":         parseNum(ParseKV(text, "MaxMailingListSize"), 4096, 1),
			"max_rcpt":       parseNum(ParseKV(text, "MultiDeliverMaxRCPTTo"), 24, 1),
			"max_spam":       parseNum(ParseKV(text, "MaxSpamEntryXUser"), 196, 1),
			"debug":          debug,
			"autodelete":     autodel,
			"exit":           srvtype == "exit",
			"logvoucher":     logv,
		},
		"friends": []any(stringsToAny(friends)),
		"registration": map[string]any{
			"captcha":           !captchaDisabled,
			"voucher_required":  false,
			"exit_name_enabled": true,
			"exit_enabled":      true,
			"exit_name":         "",
		},
		"design": map[string]any{"theme": "light", "logo": logo, "small_logo": DefaultSmallLogo, "about_credit": true},
		"control": map[string]any{
			"enabled":       true,
			"port":          controlConfPort(),
			"root_password": controlConfRootPass(),
		},
		"tor": map[string]any{
			"mode":          map[bool]string{true: "external", false: "internal"}[hostTor == "1"],
			"ip":            tip,
			"port":          tportN,
			"internal_ip":   "127.0.0.1",
			"internal_port": 19050,
			"bridges":       false,
			"bridge_lines":  "",
		},
		"vouchers": []any{},
	}
}

func stringsToAny(in []string) []any {
	out := make([]any, len(in))
	for i, s := range in {
		out[i] = s
	}
	return out
}

func merge(a, b map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range a {
		out[k] = v
	}
	for k, v := range b {
		bm, bok := v.(map[string]any)
		om, ook := out[k].(map[string]any)
		if bok && ook {
			out[k] = merge(om, bm)
		} else {
			out[k] = v
		}
	}
	return out
}

func NormalizeState(st, base State) State {
	result := merge(base, st)
	design, ok := result["design"].(map[string]any)
	if !ok {
		design = map[string]any{}
	}
	theme, _ := design["theme"].(string)
	if theme != "light" && theme != "dark" {
		design["theme"] = "light"
	}
	logo, _ := design["logo"].(string)
	if strings.TrimSpace(logo) == "" || regexp.MustCompile(`\s`).MatchString(logo) {
		design["logo"] = DefaultLogo
	}
	small, _ := design["small_logo"].(string)
	small = strings.TrimSpace(small)
	if small != "" && regexp.MustCompile(`\s`).MatchString(small) {
		small = DefaultSmallLogo
	}
	design["small_logo"] = small
	result["design"] = design
	ctrl, ok := result["control"].(map[string]any)
	if !ok {
		ctrl = map[string]any{}
	}
	if _, ok := ctrl["enabled"].(bool); !ok {
		ctrl["enabled"] = true
	}
	port := IntVal(ctrl["port"], 0)
	if port < 1024 || port > 65535 {
		ctrl["port"] = controlConfPort()
	}
	if p, _ := ctrl["root_password"].(string); strings.TrimSpace(p) == "" {
		ctrl["root_password"] = controlConfRootPass()
	}
	if _, ok := ctrl["ssh_enabled"].(bool); !ok {
		ctrl["ssh_enabled"] = false
	}
	if p := IntVal(ctrl["ssh_port"], 0); p < 1024 || p > 65535 {
		ctrl["ssh_port"] = DefaultSSHPort
	}
	if u, _ := ctrl["ssh_user"].(string); !sshUserRe.MatchString(u) {
		ctrl["ssh_user"] = DefaultSSHUser
	}
	if p, _ := ctrl["ssh_password"].(string); len(p) < 8 {
		ctrl["ssh_password"] = randomAlphaNum(24)
	}
	mode, _ := ctrl["ssh_mode"].(string)
	if mode != "sshtunnel" && mode != "unactive" {
		mode = "unactive"
	}
	if !Bool(ctrl, "ssh_enabled", false) {
		mode = "unactive"
	}
	ctrl["ssh_mode"] = mode
	auth, _ := ctrl["ssh_auth"].(string)
	if auth != "password" && auth != "key" {
		auth = DefaultSSHAuth
	}
	ctrl["ssh_auth"] = auth
	algo, _ := ctrl["ssh_algo"].(string)
	if _, ok := SSHAlgoByID(algo); !ok {
		algo = DefaultSSHAlgo
	}
	ctrl["ssh_algo"] = algo
	result["control"] = ctrl
	return result
}

func LoadState() State {
	base := DeriveState()
	if st := StateLoad(); st != nil {
		base = NormalizeState(st, base)
	}
	return base
}

func replEscape(s string) string {
	return strings.ReplaceAll(s, "$", "$$")
}

func SetKeyFlat(text, key, value string) string {
	pat := regexp.MustCompile(`(?im)^(\s*` + regexp.QuoteMeta(key) + `\s+).*$`)
	if pat.MatchString(text) {
		return pat.ReplaceAllString(text, "${1}"+replEscape(value))
	}
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	return text + key + "\t" + value + "\n"
}

func SetKeyServer(text, key, value string) string {
	pat := regexp.MustCompile(`(?im)^(\s*` + regexp.QuoteMeta(key) + `\s+).*$`)
	if pat.MatchString(text) {
		return pat.ReplaceAllString(text, "${1}"+replEscape(value))
	}
	lines := strings.Split(text, "\n")
	idx := -1
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.HasPrefix(strings.TrimSpace(lines[i]), "}") {
			idx = i
			break
		}
	}
	ins := "\t" + key + "\t" + value
	if idx < 0 {
		lines = append(lines, ins)
	} else {
		lines = append(lines[:idx], append([]string{ins}, lines[idx:]...)...)
	}
	out := strings.Join(lines, "\n")
	if strings.HasSuffix(text, "\n") {
		out += "\n"
	}
	return out
}

var nickPathKeys = []string{
	"MailDir", "SMTPServer", "POP3Server", "HTTPRoot", "WWWRoot", "Onion",
	"HiddenServiceDir", "ServerName", "Domain", "KeyPath", "SpamDir",
	"LogDir", "TempDir", "DataDir",
}

func SetNickPaths(text, old, new string) string {
	if old == "" || old == new {
		return text
	}
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		trim := strings.TrimSpace(line)
		if trim == "" || strings.HasPrefix(trim, "#") {
			continue
		}
		fields := strings.Fields(trim)
		if len(fields) < 2 {
			continue
		}
		key := fields[0]
		replace := false
		for _, k := range nickPathKeys {
			if strings.EqualFold(key, k) {
				replace = true
				break
			}
		}
		if !replace {
			continue
		}
		idx := strings.Index(line, fields[1])
		if idx < 0 {
			continue
		}
		val := strings.TrimSpace(line[idx:])
		if !strings.Contains(val, old) {
			continue
		}
		newVal := replaceNickComponent(val, old, new)
		lines[i] = line[:idx] + newVal
	}
	return strings.Join(lines, "\n")
}

func replaceNickComponent(s, old, new string) string {
	quoted := strings.ContainsAny(s, `"'`)
	s = strings.Trim(s, `"'`)
	var out string
	if strings.Contains(s, string(os.PathSeparator)) {
		parts := strings.Split(s, string(os.PathSeparator))
		for i, p := range parts {
			if p == old {
				parts[i] = new
			}
		}
		out = strings.Join(parts, string(os.PathSeparator))
		if strings.HasPrefix(s, "/") {
			out = "/" + strings.TrimPrefix(out, "/")
		}
	} else {
		parts := strings.Split(s, ".")
		for i, p := range parts {
			if p == old {
				parts[i] = new
			}
		}
		out = strings.Join(parts, ".")
	}
	if quoted {
		out = `"` + out + `"`
	}
	return out
}

var nickRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,30}$`)

// validNick rejects nick values that could escape the servers.d/maildir
// paths (path traversal) or inject config lines. Used on every code path
// that builds file system paths from om.json, including the boot/apply
// paths that historically bypassed Validate().
func validNick(nick string) bool {
	return nickRe.MatchString(nick)
}

func MigrateNick(st State) {
	newNick := strings.TrimSpace(Str(st, "nick"))
	if newNick == "" {
		return
	}
	if !validNick(newNick) {
		// A tampered om.json must not drive os.Rename/paths outside
		// /etc/onionmail/servers.d and /var/onionmail.
		return
	}
	newconf := filepath.Join(ServersDir, "1-"+newNick+".conf")
	if _, err := os.Stat(newconf); err == nil {
		return
	}
	files, _ := filepath.Glob(filepath.Join(ServersDir, "1-*.conf"))
	var oldconf string
	for _, p := range files {
		if p != newconf {
			oldconf = p
			break
		}
	}
	if oldconf == "" {
		return
	}
	old := ParseServer(oldconf).Nick
	if old == "" || old == newNick {
		return
	}
	if err := os.Rename(oldconf, newconf); err != nil {
		return
	}
	text := Read(newconf)
	text = SetNickPaths(text, old, newNick)
	_ = WriteKeep(newconf, text, nil)
	oldmail := "/var/onionmail/" + old
	newmail := "/var/onionmail/" + newNick
	if isDir(oldmail) && !pathExists(newmail) {
		_ = os.Rename(oldmail, newmail)
	}
	oldhs := "/var/lib/onionmail/HiddenServiceDir-1-" + old
	newhs := "/var/lib/onionmail/HiddenServiceDir-1-" + newNick
	if isDir(oldhs) && !pathExists(newhs) {
		_ = os.Rename(oldhs, newhs)
	}
}

func pathExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func CaptchaDisableValue(st State) string {
	reg := Bool(Obj(st, "registration"), "captcha", true)
	adm := Bool(st, "admin_captcha", true)
	if reg || adm {
		return "no"
	}
	return "yes"
}

// AboutCreditValue renders the design.about_credit flag (show the
// onionmail-reborn banner on the About page) as the ABOUT_CREDIT env value
// consumed by entrypoint.sh. Default is "yes".
func AboutCreditValue(st State) string {
	if Bool(Obj(st, "design"), "about_credit", true) {
		return "yes"
	}
	return "no"
}

func logApplyError(path string, err error) {
	if err == nil {
		return
	}
	_ = os.MkdirAll("/var/log/onionmail", 0o755)
	f, ferr := os.OpenFile("/var/log/onionmail/apply.log", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o640)
	if ferr != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s %s: %v\n", time.Now().UTC().Format(time.RFC3339), path, err)
}

func applyWrite(path, text string, mode *os.FileMode) {
	if err := WriteKeep(path, text, mode); err != nil {
		logApplyError(path, err)
	}
}

// stateOnion returns the effective onion address. The state wins only when it
// holds a syntactically valid address; a leftover empty value or the stock
// placeholder ("your-onion-address.onion", invalid as an onion address) falls
// back to a valid ONION_ADDRESS from the environment. Without this, an
// `om __apply` during boot would overwrite the address that entrypoint.sh just
// generated or wrote into the server config with an empty/placeholder value:
// the Java server then exits, the web front answers 502 and the control port
// stays unreachable.
func stateOnion(st State) string {
	onion := strings.ToLower(strings.TrimSpace(Str(st, "onion")))
	if ValidOnion(onion) {
		return onion
	}
	if env := strings.ToLower(strings.TrimSpace(os.Getenv("ONION_ADDRESS"))); ValidOnion(env) {
		return env
	}
	return ""
}

func ApplyState(st State, doMigrate bool) string {
	if doMigrate {
		MigrateNick(st)
	}
	// Boot/apply paths run with om.json content that never passed Validate();
	// sanitize the values that end up in file system paths or config files.
	if !validNick(Str(st, "nick")) {
		st["nick"] = "onionmail"
	}
	if sn := Str(st, "server_name"); sn == "" || len(sn) > 48 || strings.ContainsAny(sn, "\r\n") {
		st["server_name"] = "example"
	}
	if !regexp.MustCompile(`^[A-Za-z0-9_.@-]{1,40}$`).MatchString(Str(st, "locale")) {
		st["locale"] = "C.UTF-8"
	}
	conf := FindServerConf(Str(st, "nick"))
	if conf == "" {
		conf = FindServerConf("")
	}
	lim := Obj(st, "limits")
	nick := StrDef(st, "nick", "onionmail")
	if conf != "" {
		text := Read(conf)
		// Only set Onion when an effective address is known: writing an
		// empty or placeholder value would break the server config (see
		// stateOnion). Without a valid address the existing value stays.
		if onion := stateOnion(st); onion != "" {
			text = SetKeyServer(text, "Onion", onion)
		}
		text = SetKeyServer(text, "MaxMsgXuser", strconv.Itoa(Int(lim, "max_messages", 256)))
		text = SetKeyServer(text, "MaxMsgSize", strconv.Itoa(Int(lim, "max_message_mb", 256))+"M")
		text = SetKeyServer(text, "MaxMailingListSize", strconv.Itoa(Int(lim, "max_ml", 4096)))
		text = SetKeyServer(text, "MultiDeliverMaxRCPTTo", strconv.Itoa(Int(lim, "max_rcpt", 24)))
		text = SetKeyServer(text, "MaxSpamEntryXUser", strconv.Itoa(Int(lim, "max_spam", 196)))
		text = SetKeyServer(text, "CanRelay", onOff(Bool(st, "relay", false), "yes", "no"))
		text = SetKeyServer(text, "ServerType", map[bool]string{true: "Exit", false: "normal"}[Bool(lim, "exit", false)])
		text = SetKeyServer(text, "CanPOP3Register", "no")
		vlog := "/var/log/onionmail/" + nick + "-vouchers.log"
		vlist := "/var/log/onionmail/" + nick + "-vouchers.lst"
		if Bool(lim, "logvoucher", false) {
			text = SetKeyServer(text, "LogVoucherTo", vlog)
		} else {
			text = regexp.MustCompile(`(?im)^(\s*)LogVoucherTo\s+.*$`).ReplaceAllString(text, "${1}#LogVoucherTo disabled")
		}
		text = SetKeyServer(text, "VoucherListTo", vlist)
		text = regexp.MustCompile(`(?m)^(\s*MailDir\s+).*$`).ReplaceAllString(text, "${1}/var/onionmail/"+nick)
		text = regexp.MustCompile(`(?m)^(\s*StatFile\s+).*$`).ReplaceAllString(text, "${1}/var/log/onionmail/"+nick+"-stats.csv")
		text = regexp.MustCompile(`(?m)^(\s*BinStatFile\s+).*$`).ReplaceAllString(text, "${1}/var/log/onionmail/"+nick+"-stats.dat")
		applyWrite(conf, text, nil)
	}
	core := Read(CoreConf)
	core = regexp.MustCompile(`(?im)^(\s*Debug\s+).*$`).ReplaceAllString(core, "${1}"+onOff(Bool(lim, "debug", false), "yes", "no"))
	applyWrite(CoreConf, core, nil)
	http := Read(HTTPConf)
	// replEscape: a '$' in server_name would otherwise be expanded as a
	// regexp group reference ($1, $&) and corrupt http.conf.
	http = regexp.MustCompile(`(?im)^(\s*HTTPServerName\s+).*$`).ReplaceAllString(http, "${1}"+replEscape(StrDef(st, "server_name", "example"))+" onionmail server")
	applyWrite(HTTPConf, http, nil)
	pop := Read(POP3Conf)
	pop = regexp.MustCompile(`(?im)^(\s*AutoDeleteReaded\s+).*$`).ReplaceAllString(pop, "${1}"+onOff(Bool(lim, "autodelete", false), "yes", "no"))
	applyWrite(POP3Conf, pop, nil)
	ctrl := Obj(st, "control")
	ctrlPort := Int(ctrl, "port", controlConfPort())
	if ctrlPort < 1024 || ctrlPort > 65535 {
		ctrlPort = DefaultControlPort
	}
	ctrlConf := Read(ControlConf)
	ctrlConf = SetKeyFlat(ctrlConf, "ControlIP", ControlUpstreamIP)
	ctrlConf = SetKeyFlat(ctrlConf, "ControlPort", strconv.Itoa(ctrlPort))
	if rootPass := Str(ctrl, "root_password"); rootPass != "" {
		ctrlConf = SetKeyFlat(ctrlConf, "RootPass", rootPass)
	}
	applyWrite(ControlConf, ctrlConf, nil)
	if Bool(ctrl, "ssh_enabled", false) {
		if err := EnsureControlSSH(st); err != nil {
			// Append (not truncate): repeated failures erase each
			// other's diagnostics with os.WriteFile.
			if f, ferr := os.OpenFile("/var/log/onionmail/ssh-setup.log", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o640); ferr == nil {
				fmt.Fprintf(f, "%s %v\n", time.Now().UTC().Format(time.RFC3339), err)
				_ = f.Close()
			}
		}
	}
	cden := filepath.Join(WWWRoot, "config.denied.conf")
	if pathExists(cden) {
		c := Read(cden)
		c = regexp.MustCompile(`(?im)^(\s*captcha-disable\s+).*$`).ReplaceAllString(c, "${1}"+CaptchaDisableValue(st))
		logo := Str(Obj(st, "design"), "logo")
		if logo == "" {
			logo = DefaultLogo
		}
		if regexp.MustCompile(`\s`).MatchString(logo) {
			logo = DefaultLogo
		}
		c = SetKeyFlat(c, "mainlogo", logo)
		applyWrite(cden, c, nil)
	}
	if p := Str(st, "admin_password"); p != "" {
		m := os.FileMode(0o600)
		applyWrite(ServicePass, p, &m)
		text := ""
		if conf != "" {
			text = Read(conf)
		}
		if text != "" {
			text = SetKeyServer(text, "PassWD", p)
			applyWrite(conf, text, nil)
		}
	}
	if st["friends"] != nil {
		text := ""
		if conf != "" {
			text = Read(conf)
		}
		if text != "" {
			text = regexp.MustCompile(`(?is)\n\s*Friends\s*\{.*?\}\s*`).ReplaceAllString(text, "\n")
			applyWrite(conf, text, nil)
		}
		feedPath := "/etc/onionmail/feed.conf"
		feed := Read(feedPath)
		var b strings.Builder
		b.WriteString("Friends {\n")
		for _, f := range friendsList(st) {
			b.WriteString("\t" + f + "\n")
		}
		b.WriteString("\t}")
		block := b.String()
		if regexp.MustCompile(`(?is)\bFriends\s*\{.*?\}`).MatchString(feed) {
			feed = regexp.MustCompile(`(?is)\bFriends\s*\{.*?\}`).ReplaceAllString(feed, block)
		} else {
			feed = strings.TrimRight(feed, "\n") + "\n\n" + block + "\n"
		}
		applyWrite(feedPath, feed, nil)
	}
	envPath := "/etc/environment"
	envText := Read(envPath)
	envText = regexp.MustCompile(`(?m)^LANG=.*\n?`).ReplaceAllString(envText, "")
	envText = strings.TrimRight(envText, "\n") + "\nLANG=" + StrDef(st, "locale", "C.UTF-8") + "\n"
	applyWrite(envPath, envText, nil)
	oldDisplay := Str(st, "brand_name")
	newDisplay := Str(st, "server_name")
	if oldDisplay != "" && newDisplay != "" && oldDisplay != newDisplay {
		BrandPages(oldDisplay, newDisplay)
	}
	st["brand_name"] = newDisplay
	if err := StateSave(st); err != nil {
		logApplyError(StatePath, err)
	}
	return conf
}

func friendsList(st State) []string {
	arr := Arr(st, "friends")
	out := make([]string, 0, len(arr))
	for _, v := range arr {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func FriendsList(st State) []string { return friendsList(st) }

func BrandPages(old, newName string) {
	if old == "" || newName == "" || old == newName {
		return
	}
	_ = filepath.Walk(WWWRoot, func(path string, info os.FileInfo, err error) error {
		if err != nil || info == nil || info.IsDir() || !strings.HasSuffix(path, ".html") {
			return nil
		}
		text := Read(path)
		if strings.Contains(text, old) {
			_ = WriteKeep(path, strings.ReplaceAll(text, old, newName), nil)
		}
		return nil
	})
}

func torrcText(st State) string {
	tor := Obj(st, "tor")
	nick := StrDef(st, "nick", "onionmail")
	ip := StrDef(tor, "internal_ip", "127.0.0.1")
	port := Int(tor, "internal_port", 19050)
	hsdir := "/var/lib/onionmail/HiddenServiceDir-1-" + nick
	lines := []string{
		"User debian-tor",
		fmt.Sprintf("SocksPort %s:%d", ip, port),
		"DataDirectory /var/lib/tor",
		"Log notice file " + TorLog,
		"HiddenServiceDir " + hsdir,
		"HiddenServiceVersion 3",
		"HiddenServicePort 25 127.0.0.1:20025",
		"HiddenServicePort 110 127.0.0.1:20110",
		"HiddenServicePort 80 127.0.0.1:18000",
	}
	imapEnabled, imapPort, _ := IMAPFromState(st)
	if imapEnabled {
		lines = append(lines, fmt.Sprintf("HiddenServicePort 143 127.0.0.1:%d", imapPort))
	}
	var bridges []string
	for _, x := range strings.Split(strings.ReplaceAll(Str(tor, "bridge_lines"), ",", "\n"), "\n") {
		if x = strings.TrimSpace(x); x != "" {
			bridges = append(bridges, x)
		}
	}
	if Bool(tor, "bridges", false) && len(bridges) > 0 {
		lines = append(lines, "UseBridges 1")
		hasObfs := false
		for _, b := range bridges {
			if strings.Contains(b, "obfs4") {
				hasObfs = true
			}
		}
		if hasObfs {
			lines = append(lines, "ClientTransportPlugin obfs4 exec /usr/bin/obfs4proxy")
		}
		for _, b := range bridges {
			if strings.HasPrefix(strings.ToLower(b), "bridge ") {
				lines = append(lines, b)
			} else {
				lines = append(lines, "Bridge "+b)
			}
		}
	}
	return strings.Join(lines, "\n") + "\n"
}

func WriteTorrc(st State) string {
	nick := StrDef(st, "nick", "onionmail")
	hsdir := "/var/lib/onionmail/HiddenServiceDir-1-" + nick
	mode := os.FileMode(0o644)
	_ = WriteKeep(Torrc, torrcText(st), &mode)
	_ = os.MkdirAll("/var/lib/tor", 0o755)
	_ = os.MkdirAll("/run/tor", 0o755)
	_ = os.MkdirAll(hsdir, 0o755)
	for _, d := range []string{"/var/lib/tor", "/run/tor", hsdir} {
		chownTor(d)
		_ = os.Chmod(d, 0o700)
	}
	logdir := filepath.Dir(TorLog)
	_ = os.MkdirAll(logdir, 0o755)
	chownTorGroup(logdir)
	_ = os.Chmod(logdir, 0o750)
	if f, err := os.OpenFile(TorLog, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o640); err == nil {
		f.Close()
		chownTor(TorLog)
		_ = os.Chmod(TorLog, 0o640)
	}
	return hsdir
}

func chownTor(path string) {
	if u, err := user.Lookup("debian-tor"); err == nil {
		uid, _ := strconv.Atoi(u.Uid)
		gid, _ := strconv.Atoi(u.Gid)
		_ = os.Chown(path, uid, gid)
	}
}

func chownTorGroup(path string) {
	if g, err := user.LookupGroup("debian-tor"); err == nil {
		gid, _ := strconv.Atoi(g.Gid)
		_ = os.Chown(path, -1, gid)
	}
}

func Run(cmd string, timeout time.Duration) (int, string) {
	return RunArgs([]string{"bash", "-c", cmd}, timeout)
}

func RunArgs(args []string, timeout time.Duration) (int, string) {
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	c := exec.CommandContext(ctx, args[0], args[1:]...)
	out, err := c.CombinedOutput()
	rc := 0
	if err != nil {
		rc = 1
		if ee, ok := err.(*exec.ExitError); ok {
			rc = ee.ExitCode()
		}
	}
	return rc, string(out)
}

func TorPIDs() []int {
	rc, out := Run("pgrep -x tor", 20*time.Second)
	if rc != 0 {
		return nil
	}
	var pids []int
	for _, f := range strings.Fields(out) {
		if n, err := strconv.Atoi(f); err == nil {
			pids = append(pids, n)
		}
	}
	return pids
}

func StopTor() {
	for _, pid := range TorPIDs() {
		_ = syscall.Kill(pid, syscall.SIGTERM)
	}
	time.Sleep(500 * time.Millisecond)
	for _, pid := range TorPIDs() {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
	_, _ = Run("service tor stop", 20*time.Second)
}

func StartTor(st State) bool {
	WriteTorrc(st)
	StopTor()
	_, _ = Run("service tor start", 20*time.Second)
	time.Sleep(time.Second)
	if len(TorPIDs()) == 0 {
		_ = os.MkdirAll(filepath.Dir(TorLog), 0o755)
		if logf, err := os.OpenFile(TorLog, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o640); err == nil {
			cmd := exec.Command("tor", "-f", Torrc)
			cmd.Stdout = logf
			cmd.Stderr = logf
			cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
			_ = cmd.Start()
			logf.Close()
			time.Sleep(time.Second)
		}
	}
	return len(TorPIDs()) > 0
}

func TorProgress() string {
	text := Read(TorLog)
	pcts := regexp.MustCompile(`Bootstrapped\s+(\d+)%`).FindAllStringSubmatch(text, -1)
	if len(pcts) > 0 {
		return pcts[len(pcts)-1][1] + "%"
	}
	if len(TorPIDs()) > 0 {
		return "starting"
	}
	if text != "" {
		lines := strings.Split(text, "\n")
		var nonempty []string
		for _, l := range lines {
			if strings.TrimSpace(l) != "" {
				nonempty = append(nonempty, l)
			}
		}
		if len(nonempty) > 0 {
			last := nonempty[len(nonempty)-1]
			if len(last) > 80 {
				last = last[len(last)-80:]
			}
			return last
		}
	}
	return "inactive"
}

func TorSocketOK(ip string, port int) bool {
	c, err := net.DialTimeout("tcp", net.JoinHostPort(ip, strconv.Itoa(port)), 2*time.Second)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

func GetOnion(st State) string {
	paths := []string{
		"/var/lib/onionmail/HiddenServiceDir-1-" + StrDef(st, "nick", "onionmail") + "/hostname",
		"/var/tor/onionmail/hostname",
	}
	re := regexp.MustCompile(`^[a-z2-7]{16,56}\.onion$`)
	for _, p := range paths {
		v := strings.TrimSpace(Read(p))
		if re.MatchString(v) {
			return v
		}
	}
	if conf := FindServerConf(""); conf != "" {
		if v := ParseServer(conf).Onion; v != "" {
			return v
		}
	}
	return ""
}

func ControlCommand(cmd string, timeout time.Duration) (string, error) {
	st := LoadState()
	_, port := ControlFromState(st)
	return ControlAs(StrDef(st, "nick", "onionmail"), Read(ServicePass), port, cmd, timeout)
}

func DialControl(port int, timeout time.Duration) (net.Conn, error) {
	var lastErr error
	for _, ip := range []string{ControlUpstreamIP, ControlLocalIP} {
		c, err := net.DialTimeout("tcp", net.JoinHostPort(ip, strconv.Itoa(port)), timeout)
		if err == nil {
			return c, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("control port unreachable")
	}
	return nil, lastErr
}

func ControlAs(nick, pass string, port int, cmd string, timeout time.Duration) (string, error) {
	if timeout <= 0 {
		timeout = 8 * time.Second
	}
	if strings.ContainsAny(cmd, "\r\n\x00") {
		return "", fmt.Errorf("invalid control command")
	}
	c, err := DialControl(port, timeout)
	if err != nil {
		return "", err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(timeout))
	r := bufio.NewReader(c)
	readline := func() (string, error) {
		line, err := r.ReadString('\n')
		if err != nil {
			return "", err
		}
		return strings.TrimRight(line, "\r\n"), nil
	}
	if _, err := readline(); err != nil {
		return "", err
	}
	if _, err := io.WriteString(c, "server "+nick+" "+pass+"\n"); err != nil {
		return "", err
	}
	auth, err := readline()
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(auth, "+OK") {
		return "", fmt.Errorf("control authentication failed: %s", auth)
	}
	if _, err := io.WriteString(c, cmd+"\n"); err != nil {
		return "", err
	}
	line, err := readline()
	if err != nil {
		return "", err
	}
	_, _ = io.WriteString(c, "quit\n")
	return line, nil
}

func Validate(st State) []string {
	var errs []string
	nick := Str(st, "nick")
	if !regexp.MustCompile(`^[a-z][a-z0-9_-]{0,30}$`).MatchString(nick) {
		errs = append(errs, "NICK: 1-31 chars, lowercase a-z, digits, _ or -")
	}
	name := strings.TrimSpace(Str(st, "server_name"))
	if name == "" || len(name) > 48 || strings.ContainsAny(name, "\r\n") {
		errs = append(errs, "server name: 1-48 chars, single line")
	}
	onion := strings.TrimSpace(Str(st, "onion"))
	if !regexp.MustCompile(`^(?:[a-z2-7]{16}|[a-z2-7]{56})\.onion$`).MatchString(onion) {
		errs = append(errs, "onion address: 16 or 56 base32 chars + .onion")
	}
	if !regexp.MustCompile(`^[A-Za-z0-9_.@-]{1,40}$`).MatchString(Str(st, "locale")) {
		errs = append(errs, "LANG: invalid")
	}
	if p := Str(st, "admin_password"); p != "" && !regexp.MustCompile(`^[!-~]{8,128}$`).MatchString(p) {
		errs = append(errs, "admin password: 8-128 printable chars, no spaces")
	}
	lim := Obj(st, "limits")
	ranges := [][3]any{
		{"max_messages", 1, 1000000},
		{"max_message_mb", 1, 2048},
		{"box_mb", 16, 1048576},
		{"max_ml", 1, 1000000},
		{"max_rcpt", 1, 10000},
		{"max_spam", 1, 1000000},
	}
	for _, r := range ranges {
		k := r[0].(string)
		lo, hi := r[1].(int), r[2].(int)
		v, ok := lim[k]
		if !ok {
			errs = append(errs, k+": number required")
			continue
		}
		n := IntVal(v, -1)
		if n < 0 {
			errs = append(errs, k+": number required")
		} else if n < lo || n > hi {
			errs = append(errs, fmt.Sprintf("%s: range %d..%d", k, lo, hi))
		}
	}
	for _, f := range FriendsList(st) {
		if !regexp.MustCompile(`^[a-z2-7]{16,56}\.onion$`).MatchString(f) {
			errs = append(errs, "friend: invalid onion "+f)
		}
	}
	reg := Obj(st, "registration")
	en := strings.TrimSpace(Str(reg, "exit_name"))
	if Bool(reg, "exit_name_enabled", true) && en != "" && !regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{2,30}[a-z0-9]$`).MatchString(en) {
		errs = append(errs, "exit name: 4-32 chars latin/digits/._-")
	}
	tor := Obj(st, "tor")
	mode := Str(tor, "mode")
	if mode != "external" && mode != "internal" && mode != "off" {
		errs = append(errs, "tor mode: invalid")
	}
	for _, key := range []string{"ip", "internal_ip"} {
		v := Str(tor, key)
		if v != "" && !regexp.MustCompile(`^[A-Za-z0-9_.:-]+$`).MatchString(v) {
			errs = append(errs, "tor address: invalid")
		}
	}
	for _, key := range []string{"port", "internal_port"} {
		v, ok := tor[key]
		if !ok {
			errs = append(errs, "tor port: number required")
			continue
		}
		n := IntVal(v, -1)
		if n < 1 || n > 65535 {
			errs = append(errs, "tor port: 1..65535")
		}
	}
	ctrl := Obj(st, "control")
	ctrlPort := Int(ctrl, "port", DefaultControlPort)
	if ctrlPort < 1024 || ctrlPort > 65535 {
		errs = append(errs, "control port: 1024..65535")
	}
	switch ctrlPort {
	case 9050, 18000, 18001, 19050, 20025, 20110:
		errs = append(errs, "control port: conflicts with a service port")
	}
	if p := Str(ctrl, "root_password"); p != "" && !regexp.MustCompile(`^[!-~]{8,128}$`).MatchString(p) {
		errs = append(errs, "root password: 8-128 printable chars, no spaces")
	}
	sshPort := Int(ctrl, "ssh_port", DefaultSSHPort)
	if sshPort < 1024 || sshPort > 65535 {
		errs = append(errs, "encrypted control port: 1024..65535")
	} else if sshPort == ctrlPort {
		errs = append(errs, "encrypted control port: must differ from the control port")
	} else {
		switch sshPort {
		case 9050, 18000, 18001, 19050, 20025, 20110:
			errs = append(errs, "encrypted control port: conflicts with a service port")
		}
	}
	sshUser := StrDef(ctrl, "ssh_user", DefaultSSHUser)
	if !sshUserRe.MatchString(sshUser) {
		errs = append(errs, "SSH user: 1-32 chars, lowercase a-z, digits, _ or -")
	} else if reservedSSHUsers[sshUser] {
		errs = append(errs, "SSH user: reserved system account")
	} else if Bool(ctrl, "ssh_enabled", false) {
		if managed := strings.TrimSpace(Read(controlManagedUser)); managed != sshUser && sshUserExists(sshUser) {
			errs = append(errs, "SSH user: account already exists")
		}
	}
	sshMode := StrDef(ctrl, "ssh_mode", "unactive")
	if sshMode != "sshtunnel" && sshMode != "unactive" {
		errs = append(errs, "encrypted telnet: invalid mode")
	}
	if sshMode == "sshtunnel" && !Bool(ctrl, "ssh_enabled", false) {
		errs = append(errs, "encrypted telnet: enable the encrypted control port first")
	}
	sshAuth := StrDef(ctrl, "ssh_auth", DefaultSSHAuth)
	if sshAuth != "password" && sshAuth != "key" {
		errs = append(errs, "encrypted telnet auth: must be password or key")
	}
	sshAlgo := StrDef(ctrl, "ssh_algo", DefaultSSHAlgo)
	if _, ok := SSHAlgoByID(sshAlgo); !ok {
		errs = append(errs, "encrypted telnet algorithm: invalid")
	}
	imapPort := Int(Obj(st, "imap"), "port", DefaultIMAPPort)
	if imapPort < 1024 || imapPort > 65535 {
		errs = append(errs, "IMAP port: 1024..65535")
	} else {
		switch imapPort {
		case 9050, 18000, 18001, 19050, 20025, 20110, ctrlPort, sshPort:
			errs = append(errs, "IMAP port: conflicts with a service port")
		}
	}
	imapMode := StrDef(Obj(st, "imap"), "password_mode", "pop3")
	if imapMode != "pop3" && imapMode != "separate" {
		errs = append(errs, "IMAP password mode: must be pop3 or separate")
	}
	logo := Str(Obj(st, "design"), "logo")
	if logo == "" || regexp.MustCompile(`\s`).MatchString(logo) {
		errs = append(errs, "logo: invalid path")
	}
	small := Str(Obj(st, "design"), "small_logo")
	if small != "" && regexp.MustCompile(`\s`).MatchString(small) {
		errs = append(errs, "small logo: invalid path")
	}
	return errs
}

func TorConfigErrors(st State) []string {
	tor := Obj(st, "tor")
	if Str(tor, "mode") != "internal" {
		return nil
	}
	if _, err := os.Stat("/usr/bin/tor"); err != nil {
		return nil
	}
	f, err := os.CreateTemp("", "om-torrc-check-*")
	if err != nil {
		return []string{"tor config: " + err.Error()}
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err := f.WriteString(torrcText(st)); err != nil {
		_ = f.Close()
		return []string{"tor config: " + err.Error()}
	}
	_ = f.Close()
	rc, out := RunArgs([]string{"tor", "--verify-config", "-f", tmp}, 20*time.Second)
	if rc == 0 {
		return nil
	}
	lines := []string{}
	for _, l := range strings.Split(out, "\n") {
		if strings.TrimSpace(l) != "" {
			lines = append(lines, strings.TrimSpace(l))
		}
	}
	var warns, errs []string
	for _, l := range lines {
		if strings.Contains(l, "[warn]") {
			warns = append(warns, l)
		}
		if strings.Contains(l, "[err]") {
			errs = append(errs, l)
		}
	}
	msg := "invalid"
	if len(warns) > 0 {
		msg = warns[len(warns)-1]
	} else if len(errs) > 0 {
		msg = errs[len(errs)-1]
	} else if len(lines) > 0 {
		msg = lines[len(lines)-1]
	}
	return []string{"tor config: " + msg}
}

func Save(st State, section string) (bool, []string) {
	if errs := Validate(st); len(errs) > 0 {
		return false, errs
	}
	// doMigrate=true so a changed NICK (admin login) is applied to the
	// server config, maildir and hidden service paths right away instead
	// of silently waiting for the next container start.
	ApplyState(st, true)
	if Bool(Obj(st, "control"), "ssh_enabled", false) {
		if err := EnsureControlSSH(st); err != nil {
			return false, []string{"encrypted control port: " + err.Error()}
		}
		// Start/reload sshd so the encrypted ControlPort works immediately;
		// previously it only came up after a full container restart.
		if err := StartControlSSH(); err != nil {
			return false, []string{"encrypted control port: " + err.Error()}
		}
	} else {
		StopControlSSH()
	}
	if section == "tor" {
		if Str(Obj(st, "tor"), "mode") == "internal" {
			if !StartTor(st) {
				return false, []string{"Tor did not start; see Tor log"}
			}
		} else {
			StopTor()
		}
	}
	return true, nil
}

func BootEnv() {
	st := LoadState()
	MigrateNick(st)
	func() {
		defer func() { _ = recover() }()
		ApplyState(st, false)
	}()
	tor := Obj(st, "tor")
	mode := StrDef(tor, "mode", "external")
	var tip string
	var tp int
	switch mode {
	case "internal":
		WriteTorrc(st)
		tip = StrDef(tor, "internal_ip", "127.0.0.1")
		tp = Int(tor, "internal_port", 19050)
	case "external":
		tip = StrDef(tor, "ip", "127.0.0.1")
		tp = Int(tor, "port", 9050)
	default:
		tip, tp = "127.0.0.1", 1
	}
	useHost := "0"
	if mode == "external" {
		useHost = "1"
	}
	ctrlEnabled, ctrlPort := ControlFromState(st)
	sshEnabled, sshPort, sshUser, sshMode := ControlSSHFromState(st)
	imapEnabled, imapPort, imapMode := IMAPFromState(st)
	vals := [][2]string{
		{"NICK", StrDef(st, "nick", "onionmail")},
		{"CONTROL_ENABLED", map[bool]string{true: "1", false: "0"}[ctrlEnabled]},
		{"CONTROL_PORT", strconv.Itoa(ctrlPort)},
		{"CONTROL_UPSTREAM_IP", ControlUpstreamIP},
		{"CONTROL_SSH_ENABLED", map[bool]string{true: "1", false: "0"}[sshEnabled]},
		{"CONTROL_SSH_PORT", strconv.Itoa(sshPort)},
		{"CONTROL_SSH_USER", sshUser},
		{"CONTROL_SSH_MODE", sshMode},
		{"DISPLAY_NAME", StrDef(st, "server_name", "example")},
		{"ONION", stateOnion(st)},
		{"LOCALE", StrDef(st, "locale", "C.UTF-8")},
		{"TOR_MODE", mode},
		{"TOR_IP", tip},
		{"TOR_PORT", strconv.Itoa(tp)},
		{"USE_HOST_TOR", useHost},
		{"CAPTCHA_DISABLE", CaptchaDisableValue(st)},
		{"DEFAULT_THEME", StrDef(Obj(st, "design"), "theme", "light")},
		{"ABOUT_CREDIT", AboutCreditValue(st)},
		{"WEB_BIND", StrDef(st, "web_bind", "127.0.0.1")},
		{"SYSOP_SMTP_PASSWORD", Str(st, "sysop_smtp_password")},
		{"SYSOP_POP3_PASSWORD", Str(st, "sysop_pop3_password")},
		{"IMAP_ENABLED", map[bool]string{true: "1", false: "0"}[imapEnabled]},
		{"IMAP_PORT", strconv.Itoa(imapPort)},
		{"IMAP_PASSWORD_MODE", imapMode},
	}
	raw := false
	for _, arg := range os.Args[2:] {
		if arg == "--raw" {
			raw = true
			break
		}
	}
	for _, kv := range vals {
		if raw {
			fmt.Printf("%s\x00%s\x00", kv[0], kv[1])
			continue
		}
		fmt.Printf("%s=%s\n", kv[0], ShellQuote(kv[1]))
	}
}

// onionAddressRe matches Tor onion service addresses (v2 16 chars, v3 56
// chars, lowercase base32 without padding).
var onionAddressRe = regexp.MustCompile(`^(?:[a-z2-7]{16}|[a-z2-7]{56})\.onion$`)

// onionPlaceholder is the stock value shipped in .env.example.
const onionPlaceholder = "your-onion-address.onion"

// ValidOnion reports whether s is a syntactically valid Tor onion address.
func ValidOnion(s string) bool {
	return onionAddressRe.MatchString(strings.ToLower(strings.TrimSpace(s)))
}

// EnvIsDefault reports whether the environment (.env) still looks
// unconfigured: no explicit setup was saved yet and the onion address is
// missing, the stock placeholder, or malformed. `om setup` opens the
// first-run environment screen only in that case.
func EnvIsDefault() bool {
	if st := StateLoad(); st != nil && Bool(st, "env_configured", false) {
		return false
	}
	addr := strings.TrimSpace(os.Getenv("ONION_ADDRESS"))
	if addr == "" || addr == onionPlaceholder {
		addr = Str(LoadState(), "onion")
	}
	return !ValidOnion(addr)
}

// SaveEnv validates and persists the environment values chosen in the om
// setup screen. The values are stored in om.json (they are re-exported by
// BootEnv on every container boot) and mirrored into EnvFile so they can be
// copied to the host .env used by docker compose.
func SaveEnv(v map[string]string) error {
	trim := func(k string) string { return strings.TrimSpace(v[k]) }
	nick := strings.ToLower(trim("ONIONMAIL_NICK"))
	if nick != "" && !regexp.MustCompile(`^[a-z][a-z0-9_-]{0,30}$`).MatchString(nick) {
		return fmt.Errorf("ONIONMAIL_NICK: 1-31 chars, lowercase a-z, digits, _ or -")
	}
	display := trim("ONIONMAIL_DISPLAY_NAME")
	if display == "" || len(display) > 48 || strings.ContainsAny(display, "\r\n") {
		return fmt.Errorf("ONIONMAIL_DISPLAY_NAME: 1-48 chars, single line")
	}
	onion := strings.ToLower(trim("ONION_ADDRESS"))
	if onion != "" && !ValidOnion(onion) {
		return fmt.Errorf("ONION_ADDRESS: 16 or 56 base32 chars + .onion")
	}
	mode := trim("TOR_MODE")
	if mode != "external" && mode != "internal" && mode != "off" {
		return fmt.Errorf("TOR_MODE: external, internal or off required")
	}
	if mode == "external" && onion == "" {
		return fmt.Errorf("ONION_ADDRESS: a valid .onion address is required in external Tor mode")
	}
	ip := trim("TOR_IP")
	if ip != "" && !regexp.MustCompile(`^[A-Za-z0-9_.:-]+$`).MatchString(ip) {
		return fmt.Errorf("TOR_IP: invalid address")
	}
	port := 9050
	if raw := trim("TOR_PORT"); raw != "" {
		p, err := strconv.Atoi(raw)
		if err != nil || p < 1 || p > 65535 {
			return fmt.Errorf("TOR_PORT: 1..65535")
		}
		port = p
	}
	webBind := trim("WEB_BIND")
	if webBind != "" && !regexp.MustCompile(`^[A-Za-z0-9_.:]+$`).MatchString(webBind) {
		return fmt.Errorf("WEB_BIND: invalid address")
	}
	captchaOff := trim("CAPTCHA_DISABLE") == "yes"
	theme := trim("DEFAULT_THEME")
	if theme != "dark" {
		theme = "light"
	}
	aboutCredit := trim("ABOUT_CREDIT")
	if aboutCredit != "no" {
		aboutCredit = "yes"
	}
	sysopSMTP := trim("SYSOP_SMTP_PASSWORD")
	sysopPOP3 := trim("SYSOP_POP3_PASSWORD")
	for name, p := range map[string]string{"SYSOP_SMTP_PASSWORD": sysopSMTP, "SYSOP_POP3_PASSWORD": sysopPOP3} {
		if p != "" && !regexp.MustCompile(`^[!-~]{8,128}$`).MatchString(p) {
			return fmt.Errorf(name + ": 8-128 printable chars, no spaces (leave empty for a random one)")
		}
	}
	imapOn := BoolStr(trim("IMAP_ENABLED"))
	imapPort := DefaultIMAPPort
	if raw := trim("IMAP_PORT"); raw != "" {
		p, err := strconv.Atoi(raw)
		if err != nil || p < 1024 || p > 65535 {
			return fmt.Errorf("IMAP_PORT: 1024..65535")
		}
		imapPort = p
	}
	imapMode := trim("IMAP_PASSWORD_MODE")
	if imapMode == "" {
		imapMode = "pop3"
	}
	if imapMode != "pop3" && imapMode != "separate" {
		return fmt.Errorf("IMAP_PASSWORD_MODE: pop3 or separate required")
	}
	err := UpdateState(func(st State) error {
		if nick != "" {
			st["nick"] = nick
		}
		st["server_name"] = display
		if onion != "" {
			st["onion"] = onion
		}
		tor := Obj(st, "tor")
		tor["mode"] = mode
		if ip != "" {
			tor["ip"] = ip
		}
		tor["port"] = port
		if webBind != "" {
			st["web_bind"] = webBind
		}
		Obj(st, "registration")["captcha"] = !captchaOff
		st["admin_captcha"] = !captchaOff
		Obj(st, "design")["theme"] = theme
		Obj(st, "design")["about_credit"] = aboutCredit != "no"
		if sysopSMTP != "" {
			st["sysop_smtp_password"] = sysopSMTP
		}
		if sysopPOP3 != "" {
			st["sysop_pop3_password"] = sysopPOP3
		}
		imap := Obj(st, "imap")
		imap["enabled"] = imapOn
		imap["port"] = imapPort
		imap["password_mode"] = imapMode
		st["env_configured"] = true
		return nil
	})
	if err != nil {
		return err
	}
	return WriteEnvFile()
}

// WriteEnvFile regenerates EnvFile from the current state.
func WriteEnvFile() error {
	st := LoadState()
	tor := Obj(st, "tor")
	mode := StrDef(tor, "mode", "external")
	useHost := map[bool]string{true: "1", false: "0"}[mode == "external"]
	captcha := "no"
	if Bool(Obj(st, "registration"), "captcha", true) || Bool(st, "admin_captcha", true) {
		captcha = "no"
	} else {
		captcha = "yes"
	}
	lines := []string{
		"# Generated by 'om setup' (environment screen) on " + time.Now().Format("2006-01-02 15:04"),
		"# Copy this file to the host as .env for docker compose if needed.",
		"ONIONMAIL_NICK=" + StrDef(st, "nick", "onionmail"),
		"ONIONMAIL_DISPLAY_NAME=" + StrDef(st, "server_name", "example"),
		"ONION_ADDRESS=" + Str(st, "onion"),
		"TOR_MODE=" + mode,
		"USE_HOST_TOR=" + useHost,
		"TOR_IP=" + StrDef(tor, "ip", "127.0.0.1"),
		"TOR_PORT=" + strconv.Itoa(Int(tor, "port", 9050)),
		"WEB_BIND=" + StrDef(st, "web_bind", "127.0.0.1"),
		"CAPTCHA_DISABLE=" + captcha,
		"DEFAULT_THEME=" + StrDef(Obj(st, "design"), "theme", "light"),
		"ABOUT_CREDIT=" + AboutCreditValue(st),
	}
	if p := Str(st, "sysop_smtp_password"); p != "" {
		lines = append(lines, "SYSOP_SMTP_PASSWORD="+p)
	}
	if p := Str(st, "sysop_pop3_password"); p != "" {
		lines = append(lines, "SYSOP_POP3_PASSWORD="+p)
	}
	imapEnabled, imapPort, imapMode := IMAPFromState(st)
	if imapEnabled {
		lines = append(lines,
			"IMAP_ENABLED=1",
			"IMAP_PORT="+strconv.Itoa(imapPort),
			"IMAP_PASSWORD_MODE="+imapMode,
		)
	}
	mode600 := os.FileMode(0o600)
	return WriteKeep(EnvFile, strings.Join(lines, "\n")+"\n", &mode600)
}

func ShellQuote(s string) string {
	if s == "" {
		return "''"
	}
	safe := true
	for _, r := range s {
		if !(r == '_' || r == '-' || r == '.' || r == '/' || r == ':' || r == '@' || r == '+' || r == '=' || r == ',' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			safe = false
			break
		}
	}
	if safe {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func InstallLogo(st State, path string, tr func(string) string) (bool, string) {
	return InstallBigLogo(st, path, tr)
}

func InstallBigLogo(st State, path string, tr func(string) string) (bool, string) {
	return installLogo(st, path, "om-custom-logo", "logo", DefaultLogo, tr)
}

func InstallSmallLogo(st State, path string, tr func(string) string) (bool, string) {
	return installLogo(st, path, "om-custom-small-logo", "small_logo", DefaultSmallLogo, tr)
}

func installLogo(st State, path, prefix, key, def string, tr func(string) string) (bool, string) {
	src := strings.TrimSpace(path)
	src = strings.Trim(src, `"'`)
	if strings.HasPrefix(src, "~") {
		if home, err := os.UserHomeDir(); err == nil {
			src = filepath.Join(home, src[1:])
		}
	}
	abs, _ := filepath.Abs(src)
	src = abs
	fi, err := os.Stat(src)
	if err != nil || fi.IsDir() {
		return false, tr("Image not found") + ": " + src
	}
	ext := strings.ToLower(filepath.Ext(src))
	if ext != ".png" && ext != ".jpg" && ext != ".jpeg" {
		return false, tr("Unsupported image format (PNG/JPG only).")
	}
	if fi.Size() <= 0 {
		return false, tr("Image not found") + ": " + src
	}
	if fi.Size() > LogoMaxBytes {
		return false, tr("Image is too large (max 5 MB).")
	}
	f, err := os.Open(src)
	if err != nil {
		return false, tr("Image not found") + ": " + src
	}
	head := make([]byte, 8)
	_, _ = io.ReadFull(f, head)
	f.Close()
	if ext == ".png" && !strings.HasPrefix(string(head), "\x89PNG\r\n\x1a\n") {
		return false, tr("Unsupported image format (PNG/JPG only).")
	}
	if (ext == ".jpg" || ext == ".jpeg") && !(head[0] == 0xff && head[1] == 0xd8 && head[2] == 0xff) {
		return false, tr("Unsupported image format (PNG/JPG only).")
	}
	imgdir := filepath.Join(WWWRoot, "img")
	dst := filepath.Join(imgdir, prefix+ext)
	if err := os.MkdirAll(imgdir, 0o755); err != nil {
		return false, err.Error()
	}
	if src != dst {
		tmp := dst + ".omtmp"
		data, err := os.ReadFile(src)
		if err != nil {
			return false, err.Error()
		}
		if err := os.WriteFile(tmp, data, 0o644); err != nil {
			return false, err.Error()
		}
		if u, err := user.Lookup("debian-onionmail"); err == nil {
			uid, _ := strconv.Atoi(u.Uid)
			gid, _ := strconv.Atoi(u.Gid)
			_ = os.Chown(tmp, uid, gid)
		}
		if err := os.Rename(tmp, dst); err != nil {
			return false, err.Error()
		}
	}
	matches, _ := filepath.Glob(filepath.Join(imgdir, prefix+".*"))
	for _, old := range matches {
		if old != dst {
			_ = os.Remove(old)
		}
	}
	if _, ok := st["design"]; !ok || st["design"] == nil {
		st["design"] = map[string]any{}
	}
	Obj(st, "design")[key] = "/img/" + filepath.Base(dst)
	if err := ApplySafe(st); err != nil {
		return false, err.Error()
	}
	return true, tr("Logo updated.")
}

func ResetLogo(st State, tr func(string) string) (bool, string) {
	return ResetBigLogo(st, tr)
}

func ResetBigLogo(st State, tr func(string) string) (bool, string) {
	return resetLogo(st, "om-custom-logo", "logo", DefaultLogo, tr)
}

func ResetSmallLogo(st State, tr func(string) string) (bool, string) {
	return resetLogo(st, "om-custom-small-logo", "small_logo", DefaultSmallLogo, tr)
}

func resetLogo(st State, prefix, key, def string, tr func(string) string) (bool, string) {
	matches, _ := filepath.Glob(filepath.Join(WWWRoot, "img", prefix+".*"))
	for _, old := range matches {
		_ = os.Remove(old)
	}
	if def == DefaultLogo {
		defaultFile := filepath.Join(WWWRoot, "img", "OM-BL.gif")
		seedFile := "/opt/seed/var-lib-onionmail/wwwroot/img/OM-BL.gif"
		if !pathExists(defaultFile) && pathExists(seedFile) {
			if data, err := os.ReadFile(seedFile); err == nil {
				_ = os.WriteFile(defaultFile, data, 0o644)
			}
		}
	}
	if _, ok := st["design"]; !ok || st["design"] == nil {
		st["design"] = map[string]any{}
	}
	Obj(st, "design")[key] = def
	if err := ApplySafe(st); err != nil {
		return false, err.Error()
	}
	return true, tr("Logo reset.")
}

func OnionmailPIDs() []int {
	var pids []int
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		n, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		b, err := os.ReadFile("/proc/" + e.Name() + "/cmdline")
		if err != nil {
			continue
		}
		cmd := strings.ReplaceAll(string(b), "\x00", " ")
		if strings.Contains(cmd, "java") && strings.Contains(cmd, "onionmail -M:server") {
			pids = append(pids, n)
		}
	}
	return pids
}

// inContainer reports whether the process runs inside a Docker container.
// `.dockerenv` is created by the Docker runtime; the PID 1 command line check
// also covers runtimes that do not create it (for example podman with a
// compatible setup).
func inContainer() bool {
	if _, err := os.Stat("/.dockerenv"); err == nil {
		return true
	}
	b, err := os.ReadFile("/proc/1/cmdline")
	if err != nil {
		return false
	}
	cmd := strings.ReplaceAll(string(b), "\x00", " ")
	return strings.Contains(cmd, "tini") || strings.Contains(cmd, "entrypoint.sh") || strings.Contains(cmd, "docker-init")
}

func systemdUnitExists(unit string) bool {
	if _, err := exec.LookPath("systemctl"); err != nil {
		return false
	}
	// Discard the output: `systemctl cat` prints the whole unit file to the
	// terminal, which polluted `om restart` output.
	cmd := exec.Command("systemctl", "cat", unit)
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	return cmd.Run() == nil
}

// Restart applies saved settings. Inside Docker the whole container must be
// restarted: the entrypoint owns the mail server (and the front), so killing
// only the Java process leaves the container running without a mail server and
// makes the web front answer 502 until a manual restart. With systemd (the
// .deb installation) restart the unit so it comes back with the stored config.
func Restart() int {
	if inContainer() {
		fmt.Println("Restarting the container to apply the settings...")
		if err := syscall.Kill(1, syscall.SIGTERM); err != nil {
			fmt.Fprintln(os.Stderr, "restart failed:", err)
			return 1
		}
		return 0
	}
	if systemdUnitExists("onionmail.service") {
		fmt.Println("Restarting onionmail.service to apply the settings...")
		out, err := exec.Command("systemctl", "restart", "onionmail.service").CombinedOutput()
		if err != nil {
			fmt.Fprintln(os.Stderr, "restart failed: "+strings.TrimSpace(string(out)))
			return 1
		}
		return 0
	}
	pids := OnionmailPIDs()
	if len(pids) == 0 {
		fmt.Println("OnionMail server is not running; nothing to restart")
		return 0
	}
	fmt.Println("OnionMail restart requested")
	for _, pid := range pids {
		_ = syscall.Kill(pid, syscall.SIGTERM)
	}
	return 0
}

func ApplySafe(st State) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("%v", r)
		}
	}()
	ApplyState(st, false)
	return nil
}
