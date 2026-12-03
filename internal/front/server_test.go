package front

import (
	"os"
	"path/filepath"
	"testing"
)

// Front-only mode: with no servers.d/<NICK>.conf on disk NewServer fails,
// and NewFrontOnly must step in so om-front keeps running (the entrypoint
// intentionally skips server generation while the .env is unconfigured).
func TestNewFrontOnlyWithoutServerConf(t *testing.T) {
	t.Setenv("ONIONMAIL_LANG_FILE", filepath.Join("..", "..", "languages.json"))
	t.Setenv("ONIONMAIL_NICK", "front-missing-conf-test")

	if _, err := NewServer(); err == nil {
		t.Fatal("NewServer unexpectedly succeeded without the server config")
	}
	s, err := NewFrontOnly()
	if err != nil {
		t.Fatalf("NewFrontOnly failed: %v", err)
	}
	if s.Onion != "" {
		t.Fatalf("Onion = %q, want empty", s.Onion)
	}
	if s.Nick != "front-missing-conf-test" {
		t.Fatalf("Nick = %q", s.Nick)
	}
	if s.Client == nil || s.Bundle == nil {
		t.Fatal("client or language bundle missing")
	}
}

// An existing config with an Onion line is still parsed as before.
func TestReadOnionFromExistingConf(t *testing.T) {
	dir := t.TempDir()
	conf := filepath.Join(dir, "1-test.conf")
	if err := os.WriteFile(conf, []byte("Nick\ttest\nOnion\tabcdefgh56.onion\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &Server{ServerDir: conf, Log: os.Stderr}
	onion, err := s.readOnion()
	if err != nil {
		t.Fatalf("readOnion: %v", err)
	}
	if onion != "abcdefgh56.onion" {
		t.Fatalf("Onion = %q", onion)
	}
}
