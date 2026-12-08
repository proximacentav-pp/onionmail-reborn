package main

import (
        "bufio"
        "crypto/aes"
        "crypto/cipher"
        "crypto/sha256"
        "crypto/tls"
        "encoding/base64"
        "encoding/json"
        "fmt"
        "net"
        "os"
        "path/filepath"
        "sort"
        "strconv"
        "strings"
        "time"
)

// Local webmail state shared with the web front: the registry keeps one
// entry per mailbox (credentials, exit login, first seen) and the sent
// store keeps the outgoing messages as <login>.json files. The paths and
// the secret format are identical to the front's (internal/front).
// The paths are variables so tests can point them at a temp directory.
var (
        webmailRegistryPath = "/var/lib/onionmail/webmail/registry.json"
        webmailSentDir      = "/var/lib/onionmail/webmail/sent"
)

const (
        registryKeyPath   = "/etc/onionmail/registry.key"
        registryEncPrefix = "v1:"

        pop3Addr = "127.0.0.1:20110" // same port the web front dials
        pop3TO   = 8 * time.Second
)

// registryUsers loads the webmail registry and returns its users map
// (nil when the file is missing or unreadable).
func registryUsers() map[string]map[string]any {
        b, err := os.ReadFile(webmailRegistryPath)
        if err != nil {
                return nil
        }
        var data struct {
                Users map[string]map[string]any `json:"users"`
        }
        if json.Unmarshal(b, &data) != nil || data.Users == nil {
                return nil
        }
        return data.Users
}

// registryEntry returns the registry entry of one user (nil when unknown).
func registryEntry(login string) map[string]any {
        users := registryUsers()
        if users == nil {
                return nil
        }
        return users[login]
}

// registryStr reads a string field from a registry entry.
func registryStr(entry map[string]any, field string) string {
        if entry == nil {
                return ""
        }
        v, _ := entry[field].(string)
        return v
}

// removeRegistryEntry deletes the user from the webmail registry using the
// same atomic write (tmp + rename, 0600) as the web front.
func removeRegistryEntry(login string) error {
        b, err := os.ReadFile(webmailRegistryPath)
        if err != nil {
                if os.IsNotExist(err) {
                        return nil
                }
                return err
        }
        var data map[string]any
        if err := json.Unmarshal(b, &data); err != nil {
                return err
        }
        users, _ := data["users"].(map[string]any)
        if users == nil {
                return nil
        }
        if _, ok := users[login]; !ok {
                return nil
        }
        delete(users, login)
        out, err := json.MarshalIndent(data, "", "  ")
        if err != nil {
                return err
        }
        tmp := webmailRegistryPath + ".tmp"
        if err := os.WriteFile(tmp, out, 0o600); err != nil {
                return err
        }
        return os.Rename(tmp, webmailRegistryPath)
}

// removeSentStore deletes the user's webmail sent-message file. It returns
// the path and whether a file was actually removed.
func removeSentStore(login string) (string, bool) {
        path := filepath.Join(webmailSentDir, login+".json")
        if err := os.Remove(path); err != nil {
                return path, false
        }
        return path, true
}

// registryCredential returns the "field" credential of a registry entry.
// Newer registries keep secrets encrypted (field_enc, AES-GCM with the key
// from registryKeyPath) - the same scheme internal/front uses.
func registryCredential(entry map[string]any, field string) string {
        if entry == nil {
                return ""
        }
        if enc, ok := entry[field+"_enc"].(string); ok && enc != "" {
                if v, err := decryptRegistrySecret(enc); err == nil {
                        return v
                }
                return ""
        }
        return registryStr(entry, field)
}

// registryKey reads the registry encryption key: 32 raw bytes are used as
// is, anything else is hashed (mirrors front.registry_crypto.go).
func registryKey() ([]byte, error) {
        path := os.Getenv("ONIONMAIL_REGISTRY_KEY_FILE")
        if path == "" {
                path = registryKeyPath
        }
        b, err := os.ReadFile(path)
        if err != nil {
                return nil, err
        }
        switch {
        case len(b) == 32:
                return append([]byte(nil), b...), nil
        case len(b) > 0:
                sum := sha256.Sum256(b)
                return sum[:], nil
        }
        return nil, fmt.Errorf("registry key is empty")
}

func decryptRegistrySecret(enc string) (string, error) {
        if !strings.HasPrefix(enc, registryEncPrefix) {
                return "", fmt.Errorf("unsupported registry secret format")
        }
        key, err := registryKey()
        if err != nil {
                return "", err
        }
        raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(enc, registryEncPrefix))
        if err != nil {
                return "", err
        }
        block, err := aes.NewCipher(key)
        if err != nil {
                return "", err
        }
        gcm, err := cipher.NewGCM(block)
        if err != nil {
                return "", err
        }
        if len(raw) < gcm.NonceSize() {
                return "", fmt.Errorf("short registry secret")
        }
        nonce, ct := raw[:gcm.NonceSize()], raw[gcm.NonceSize():]
        plain, err := gcm.Open(nil, nonce, ct, nil)
        if err != nil {
                return "", err
        }
        return string(plain), nil
}

// pop3MailStats logs into the local POP3 server (STLS, like the web front)
// and returns the STAT counters: message count and total size in octets.
func pop3MailStats(login, password string) (int, int64, error) {
        if strings.ContainsAny(login, "\r\n\x00") || strings.ContainsAny(password, "\r\n\x00") {
                return 0, 0, fmt.Errorf("invalid POP3 credentials")
        }
        c, err := net.DialTimeout("tcp", pop3Addr, pop3TO)
        if err != nil {
                return 0, 0, err
        }
        defer c.Close()
        _ = c.SetDeadline(time.Now().Add(pop3TO))
        r := bufio.NewReader(c)
        if _, err := r.ReadString('\n'); err != nil { // greeting
                return 0, 0, err
        }
        if _, err := pop3Cmd(c, r, "STLS"); err != nil {
                return 0, 0, err
        }
        tc := tls.Client(c, &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12})
        if err := tc.Handshake(); err != nil {
                return 0, 0, err
        }
        tr := bufio.NewReader(tc)
        defer tc.Close()
        if _, err := pop3Cmd(tc, tr, "USER "+login); err != nil {
                return 0, 0, err
        }
        if _, err := pop3Cmd(tc, tr, "PASS "+password); err != nil {
                return 0, 0, err
        }
        line, err := pop3Cmd(tc, tr, "STAT")
        if err != nil {
                return 0, 0, err
        }
        _, _ = pop3Cmd(tc, tr, "QUIT")
        fields := strings.Fields(strings.TrimPrefix(line, "+OK"))
        if len(fields) < 2 {
                return 0, 0, fmt.Errorf("cannot parse STAT reply: %s", line)
        }
        n, err := strconv.Atoi(fields[0])
        if err != nil {
                return 0, 0, fmt.Errorf("cannot parse STAT reply: %s", line)
        }
        b, err := strconv.ParseInt(fields[1], 10, 64)
        if err != nil {
                return 0, 0, fmt.Errorf("cannot parse STAT reply: %s", line)
        }
        return n, b, nil
}

// pop3Cmd sends one command and requires a +OK reply; the reply line is
// returned together with the error state.
func pop3Cmd(c net.Conn, r *bufio.Reader, cmd string) (string, error) {
        if _, err := fmt.Fprintf(c, "%s\r\n", cmd); err != nil {
                return "", err
        }
        line, err := r.ReadString('\n')
        if err != nil {
                return "", err
        }
        line = strings.TrimRight(line, "\r\n")
        if !strings.HasPrefix(line, "+OK") {
                return line, fmt.Errorf("%s", line)
        }
        return line, nil
}

// sentMailStats measures the outgoing mail of one user from the webmail
// sent store: number of messages and their JSON size on disk, the same
// accounting the admin dashboard uses.
func sentMailStats(login string) (int, int64) {
        b, err := os.ReadFile(filepath.Join(webmailSentDir, login+".json"))
        if err != nil {
                return 0, 0
        }
        var items []json.RawMessage
        if json.Unmarshal(b, &items) != nil {
                return 0, 0
        }
        var total int64
        for _, it := range items {
                total += int64(len(it))
        }
        return len(items), total
}

// userRow is one line of the mailbox size report.
type userRow struct {
        login      string
        exit       string
        inCount    int
        inBytes    int64
        outCount   int
        outBytes   int64
        inMeasured bool // POP3 STAT succeeded (a stored password was needed)
}

func (r userRow) total() int64 {
        t := r.outBytes
        if r.inMeasured {
                t += r.inBytes
        }
        return t
}

// collectUserRow measures one user; the incoming side needs the POP3
// password kept in the registry (the mailbox database itself is encrypted
// and its files are addressed by hashes, so POP3 STAT is the same source
// of truth the web dashboard uses).
func collectUserRow(login string, entry map[string]any) userRow {
        row := userRow{login: login, exit: registryStr(entry, "exit")}
        if n, b := sentMailStats(login); n > 0 {
                row.outCount, row.outBytes = n, b
        }
        if pass := registryCredential(entry, "pop3"); pass != "" {
                if n, b, err := pop3MailStats(login, pass); err == nil {
                        row.inCount, row.inBytes, row.inMeasured = n, b, true
                }
        }
        return row
}

// userStatCmd implements "om user stat": with NAME it prints the mail
// volume of that user; without NAME the TOP of the biggest mailboxes.
// --max limits the TOP length (1..99999), -1 removes the limit, the
// default without NAME is 10.
func userStatCmd(args []string) int {
        name := ""
        maxSet := false
        limit := 0
        for i := 0; i < len(args); i++ {
                a := args[i]
                switch {
                case a == "-h" || a == "--help":
                        userUsage()
                        return 0
                case a == "--max" || strings.HasPrefix(a, "--max="):
                        v := strings.TrimPrefix(a, "--max=")
                        if a == "--max" {
                                if i+1 >= len(args) {
                                        fmt.Fprintln(os.Stderr, "om user stat: --max requires a value")
                                        return 1
                                }
                                i++
                                v = args[i]
                        }
                        n, err := strconv.Atoi(strings.TrimSpace(v))
                        if err != nil || (n != -1 && (n < 1 || n > 99999)) {
                                fmt.Fprintln(os.Stderr, "om user stat: --max must be 1..99999, or -1 for no limit")
                                return 1
                        }
                        limit, maxSet = n, true
                case strings.HasPrefix(a, "-"):
                        fmt.Fprintf(os.Stderr, "om user stat: unknown argument %s\n", a)
                        userUsage()
                        return 1
                case name != "":
                        fmt.Fprintln(os.Stderr, "om user stat: only one username is allowed")
                        userUsage()
                        return 1
                default:
                        name = strings.ToLower(strings.TrimSpace(a))
                }
        }
        if name != "" {
                if err := validateMailName(name); err != nil {
                        fmt.Fprintf(os.Stderr, "om user stat: invalid username: %v\n", err)
                        return 1
                }
                return userStatOne(name)
        }
        if !maxSet {
                limit = 10
        }
        return userStatTop(limit)
}

// userStatOne prints the incoming/outgoing mail volume of a single user.
func userStatOne(name string) int {
        row := collectUserRow(name, registryEntry(name))
        fmt.Println("username: " + name)
        if row.exit != "" {
                fmt.Println("exit-username: " + row.exit)
        }
        if row.inMeasured {
                fmt.Printf("incoming: %d message(s), %s\n", row.inCount, apSize(row.inBytes))
        } else {
                fmt.Printf("incoming: n/a (no usable POP3 password in %s)\n", webmailRegistryPath)
        }
        fmt.Printf("outgoing: %d message(s), %s\n", row.outCount, apSize(row.outBytes))
        fmt.Println("total:    " + apSize(row.total()))
        return 0
}

// userStatTop prints the TOP of the biggest mailboxes sorted by incoming +
// outgoing bytes; limit == -1 means "all users".
func userStatTop(limit int) int {
        users := registryUsers()
        if len(users) == 0 {
                fmt.Println("No mailboxes in the registry yet (" + webmailRegistryPath + ").")
                return 0
        }
        rows := make([]userRow, 0, len(users))
        for login, entry := range users {
                if !omUserRe.MatchString(login) {
                        continue
                }
                rows = append(rows, collectUserRow(login, entry))
        }
        sort.SliceStable(rows, func(i, j int) bool {
                return rows[i].total() > rows[j].total()
        })
        if limit >= 0 && len(rows) > limit {
                rows = rows[:limit]
        }
        fmt.Printf("TOP %d mailboxes by mail volume (incoming + outgoing):\n", len(rows))
        fmt.Printf("%3s  %-16s  %-16s  %-16s  %s\n", "#", "LOGIN", "INCOMING", "OUTGOING", "TOTAL")
        for i, r := range rows {
                inS := "n/a"
                if r.inMeasured {
                        inS = fmt.Sprintf("%d msg, %s", r.inCount, apSize(r.inBytes))
                }
                outS := fmt.Sprintf("%d msg, %s", r.outCount, apSize(r.outBytes))
                fmt.Printf("%3d  %-16s  %-16s  %-16s  %s\n", i+1, r.login, inS, outS, apSize(r.total()))
        }
        return 0
}
