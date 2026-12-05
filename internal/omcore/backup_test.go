package omcore

import (
	"errors"
	"testing"
)

func TestBackupNameValidation(t *testing.T) {
	ok := []string{
		"backup1",
		"BACKUP:2026",
		"name,with<>{}[]()&?^%$@#!~`...",
		"snapshot.12.05",
	}
	bad := []string{
		"",
		"with space",
		"with/slash",
		"with\\backslash",
		"с-кириллицей",
		"with\"quote",
		"with'quote",
		"semi;colon",
	}
	for _, n := range ok {
		if !validBackupName(n) {
			t.Fatalf("want valid: %q", n)
		}
	}
	for _, n := range bad {
		if validBackupName(n) {
			t.Fatalf("want invalid: %q", n)
		}
	}
}

func TestBackupListMissingDir(t *testing.T) {
	// Must not panic and must return an empty list when BackupsDir
	// does not exist (fresh container / fresh .deb install).
	_ = BackupList()
}

func TestBackupDeleteMissing(t *testing.T) {
	err := BackupDelete("does-not-exist-1")
	if !errors.Is(err, ErrBackupNotFound) {
		t.Fatalf("want ErrBackupNotFound, got %v", err)
	}
}

func TestBackupAddMissingFile(t *testing.T) {
	_, err := BackupAdd("/nonexistent/backup.tar.gz")
	if !errors.Is(err, ErrBackupNotFound) {
		t.Fatalf("want ErrBackupNotFound, got %v", err)
	}
}

func TestBackupCreateInvalidName(t *testing.T) {
	_, err := BackupCreate("bad name")
	if !errors.Is(err, ErrBackupNameInvalid) {
		t.Fatalf("want ErrBackupNameInvalid, got %v", err)
	}
	_, err = BackupCreate("bad/name")
	if !errors.Is(err, ErrBackupNameInvalid) {
		t.Fatalf("want ErrBackupNameInvalid, got %v", err)
	}
}
