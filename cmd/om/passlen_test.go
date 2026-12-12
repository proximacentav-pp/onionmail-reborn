package main

import (
	"os"
	"path/filepath"
	"testing"
)

// The backend (Config.PasswordSize, default 24) is the real minimum for
// addusr passwords; the CLI must follow the configured value instead of
// its own floor, otherwise om user new --passwd fails with "password too
// short" for a password the operator sized after the shipped default of 8.
func TestBackendPasswordMinLenFromConf(t *testing.T) {
	dir := t.TempDir()
	if got := backendPasswordMinLenFrom(dir); got != omPassMinLen {
		t.Fatalf("empty conf dir: got %d, want default %d", got, omPassMinLen)
	}
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("filesystem.conf", "# comment\nPasswordSize 39\t\t# Password size in charatters.\n")
	if got := backendPasswordMinLenFrom(dir); got != 39 {
		t.Fatalf("filesystem.conf: got %d, want 39", got)
	}
	// A later file wins, matching the way the backend concatenates .conf.
	write("zz-last.conf", "PASSWORDSIZE 15\n")
	if got := backendPasswordMinLenFrom(dir); got != 15 {
		t.Fatalf("last occurrence: got %d, want 15", got)
	}
	// Values are clamped to the range the backend parser accepts (7..256).
	write("zz2.conf", "PasswordSize 3\n")
	if got := backendPasswordMinLenFrom(dir); got != 7 {
		t.Fatalf("clamp low: got %d, want 7", got)
	}
	write("zz2.conf", "PasswordSize 999\n")
	if got := backendPasswordMinLenFrom(dir); got != 256 {
		t.Fatalf("clamp high: got %d, want 256", got)
	}
}
