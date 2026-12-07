package main

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestParseControlKVAddUsr(t *testing.T) {
	lines := []string{
		"+OK New user created",
		"Mail=test@abcdefghij2345.onion",
		"User=test",
		"SMTPPasswd=smtp-secret-123",
		"POP3Passwd=pop3-secret-123",
		"Server=abcdefghij2345.onion",
		"Exit=Y",
		"Inet=exit.example.org",
	}
	kv := parseControlKV(lines)
	want := map[string]string{
		"mail":       "test@abcdefghij2345.onion",
		"user":       "test",
		"smtppasswd": "smtp-secret-123",
		"pop3passwd": "pop3-secret-123",
		"server":     "abcdefghij2345.onion",
		"exit":       "Y",
		"inet":       "exit.example.org",
	}
	if !reflect.DeepEqual(kv, want) {
		t.Fatalf("parseControlKV = %#v, want %#v", kv, want)
	}
}

func TestParseControlKVVMAT(t *testing.T) {
	lines := []string{
		"+OK VMAT",
		"vmat: 1",
		"vmatmail: test@exit.example.org",
		"vmatpass: vmat-secret-123",
	}
	kv := parseControlKV(lines)
	want := map[string]string{
		"vmat":     "1",
		"vmatmail": "test@exit.example.org",
		"vmatpass": "vmat-secret-123",
	}
	if !reflect.DeepEqual(kv, want) {
		t.Fatalf("parseControlKV = %#v, want %#v", kv, want)
	}
}

func TestValidateMailName(t *testing.T) {
	ok := []string{"test", "abc", "a.b-c_d2", "user1"}
	for _, n := range ok {
		if err := validateMailName(n); err != nil {
			t.Fatalf("validateMailName(%q) = %v, want nil", n, err)
		}
	}
	bad := []string{
		"", "ab", "verylongname123456", "User", "user@x", "server",
		".user", "user.", "u..ser", "sysop1", "a.onion", "a.op", "a.list",
		"a.sys", "a.sysop", "a.o", "a.app", "user name",
	}
	for _, n := range bad {
		if err := validateMailName(n); err == nil {
			t.Fatalf("validateMailName(%q) = nil, want error", n)
		}
	}
}

func TestValidateExitName(t *testing.T) {
	ok := []string{"alias", "exit-name", "a.b_c1", "hidden-mail-2"}
	for _, n := range ok {
		if err := validateExitName(n); err != nil {
			t.Fatalf("validateExitName(%q) = %v, want nil", n, err)
		}
	}
	bad := []string{
		"", "ab", "no@at", "server", "x..y", ".dot", "dot.", "a.onion",
		"a.sys", "a.op", "a.list", "Way To Long Exit Name Over 32 Chars!!",
	}
	for _, n := range bad {
		if err := validateExitName(n); err == nil {
			t.Fatalf("validateExitName(%q) = nil, want error", n)
		}
	}
}

func TestParseBestExit(t *testing.T) {
	domain, flags, err := parseBestExit("+OK exit.example.org: abcdefghij2345.onion:25 VMT 92%")
	if err != nil {
		t.Fatalf("parseBestExit: %v", err)
	}
	if domain != "exit.example.org" || flags != "VMT" {
		t.Fatalf("parseBestExit = %q, %q", domain, flags)
	}
	if _, _, err := parseBestExit("-ERR No exit"); err == nil {
		t.Fatal("parseBestExit(-ERR) = nil error")
	}
	if _, _, err := parseBestExit("+OK"); err == nil {
		t.Fatal("parseBestExit(+OK empty) = nil error")
	}
}

func TestValidateExitServer(t *testing.T) {
	ok := []string{"exit.example.org", "ab.cd", "exit-1.example.org"}
	for _, n := range ok {
		if err := validateExitServer(n); err != nil {
			t.Fatalf("validateExitServer(%q) = %v, want nil", n, err)
		}
	}
	bad := []string{
		"", "abc", "no space", "-bad.example.org", "bad-.example.org",
		"a..b", "example.org:25", "https://example.org", "EXAMPLE.org",
		".example.org", "example.org.",
	}
	for _, n := range bad {
		if err := validateExitServer(n); err == nil {
			t.Fatalf("validateExitServer(%q) = nil, want error", n)
		}
	}
}

func TestRegistryCredential(t *testing.T) {
	dir := t.TempDir()
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i)
	}
	keyPath := filepath.Join(dir, "registry.key")
	if err := os.WriteFile(keyPath, key, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ONIONMAIL_REGISTRY_KEY_FILE", keyPath)

	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	nonce := make([]byte, gcm.NonceSize())
	sealed := gcm.Seal(nonce, nonce, []byte("pop3-secret"), nil)
	enc := "v1:" + base64.StdEncoding.EncodeToString(sealed)
	entry := map[string]any{"pop3_enc": enc}
	if got := registryCredential(entry, "pop3"); got != "pop3-secret" {
		t.Fatalf("registryCredential(enc) = %q", got)
	}
	entry = map[string]any{"pop3": "plain-secret"}
	if got := registryCredential(entry, "pop3"); got != "plain-secret" {
		t.Fatalf("registryCredential(plain) = %q", got)
	}
	entry = map[string]any{"pop3_enc": "v1:bogus"}
	if got := registryCredential(entry, "pop3"); got != "" {
		t.Fatalf("registryCredential(bogus) = %q, want empty", got)
	}
}

func TestRemoveRegistryEntryAndSentStore(t *testing.T) {
	dir := t.TempDir()
	oldReg, oldSent := webmailRegistryPath, webmailSentDir
	webmailRegistryPath = filepath.Join(dir, "registry.json")
	webmailSentDir = dir
	defer func() { webmailRegistryPath, webmailSentDir = oldReg, oldSent }()

	reg := map[string]any{"users": map[string]any{
		"alice": map[string]any{"created": 1},
		"bob":   map[string]any{"created": 2},
	}}
	b, _ := json.Marshal(reg)
	if err := os.WriteFile(webmailRegistryPath, b, 0o600); err != nil {
		t.Fatal(err)
	}
	sentPath := filepath.Join(webmailSentDir, "alice.json")
	if err := os.WriteFile(sentPath, []byte(`[{"to":"x"}]`), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := removeRegistryEntry("alice"); err != nil {
		t.Fatalf("removeRegistryEntry: %v", err)
	}
	b, _ = os.ReadFile(webmailRegistryPath)
	var got map[string]any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	users := got["users"].(map[string]any)
	if _, ok := users["alice"]; ok {
		t.Fatal("alice still in registry")
	}
	if _, ok := users["bob"]; !ok {
		t.Fatal("bob must stay in registry")
	}
	if fi, err := os.Stat(webmailRegistryPath); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("registry permissions: %v %v", fi, err)
	}

	if path, removed := removeSentStore("alice"); !removed {
		t.Fatalf("removeSentStore(%q) = removed=%v", path, removed)
	}
	if _, removed := removeSentStore("bob"); removed {
		t.Fatal("removeSentStore(bob) must report not removed")
	}
}

func TestSentMailStats(t *testing.T) {
	dir := t.TempDir()
	oldSent := webmailSentDir
	webmailSentDir = dir
	defer func() { webmailSentDir = oldSent }()

	data := `[{"a":1},{"b":2}]`
	if err := os.WriteFile(filepath.Join(dir, "alice.json"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	n, total := sentMailStats("alice")
	if n != 2 {
		t.Fatalf("sentMailStats count = %d, want 2", n)
	}
	var raw []json.RawMessage
	if json.Unmarshal([]byte(data), &raw) != nil {
		t.Fatal("unmarshal test fixture")
	}
	want := 0
	for _, it := range raw {
		want += len(it)
	}
	if int(total) != want {
		t.Fatalf("sentMailStats bytes = %d, want %d", total, want)
	}
	if n, total := sentMailStats("nobody"); n != 0 || total != 0 {
		t.Fatalf("sentMailStats(nobody) = %d, %d", n, total)
	}
}
