package omcore

// Backups: create, list, add, delete and restore full server snapshots.
//
// A backup is a gzip-compressed tar archive that contains everything needed
// to bring an OnionMail server back to a previous state:
//
//	etc/onionmail        configuration, om.json, servers.d, SSH keys, .env
//	var/onionmail        the mail spool (user mailboxes)
//	var/lib/onionmail    wwwroot, custom logos, SSH homes
//	var/lib/tor          Tor state (hidden service keys, when present)
//	etc/tor/torrc        Tor configuration (when present)
//
// Archives live in BackupsDir (a persistent volume both in Docker and in
// the .deb installation) and are excluded from the archive itself, so a
// restore never destroys the backups. The backup list is derived from the
// directory contents, therefore a restored om.json can never make a stored
// backup invisible. The list of files is the single source of truth.

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"
)

// BackupsDir is where om setup stores backup archives. It lives under
// /var/lib/onionmail, which is a persistent Docker volume, so backups
// survive container restarts and restores.
const BackupsDir = "/var/lib/onionmail/backups"

const backupSuffix = ".tar.gz"

// backupMaxTimeout covers large mail spools; tar stops earlier on its own.
const backupMaxTimeout = 30 * time.Minute

// backupNameRe matches the characters allowed in a backup name:
// a-z A-Z 0-9 and :.,<>{}[]()&?^%$@#!~` (no space, no slash, no quotes).
const backupNameRe = "^[a-zA-Z0-9:.,<>{}\\[\\]()&?^%$@#!~\x60]+$"

var backupNameCompiled = regexp.MustCompile(backupNameRe)

var (
	ErrBackupNameInvalid = errors.New("invalid backup name")
	ErrBackupExists      = errors.New("backup name already in use")
	ErrBackupNotFound    = errors.New("backup file not found")
	ErrBackupInvalid     = errors.New("invalid backup archive")
)

// BackupInfo describes one stored backup archive.
type BackupInfo struct {
	Name    string    // archive name without the .tar.gz suffix
	Path    string    // full path of the archive file
	Size    int64     // archive size in bytes
	Created time.Time // archive modification time
}

func backupPath(name string) string {
	return filepath.Join(BackupsDir, name+backupSuffix)
}

func validBackupName(name string) bool {
	return backupNameCompiled.MatchString(name)
}

// BackupCreate makes a new backup archive named name and returns its path.
// The name may only contain the characters advertised by the setup UI.
func BackupCreate(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || !validBackupName(name) {
		return "", ErrBackupNameInvalid
	}
	if err := os.MkdirAll(BackupsDir, 0o700); err != nil {
		return "", err
	}
	out := backupPath(name)
	if _, err := os.Stat(out); err == nil {
		return "", ErrBackupExists
	}
	args := []string{"tar", "--numeric-owner",
		"--exclude", "var/lib/onionmail/backups",
		"-C", "/", "-czf", out}
	args = append(args, backupIncludes()...)
	code, outText := RunArgs(args, backupMaxTimeout)
	if code != 0 {
		_ = os.Remove(out)
		return "", fmt.Errorf("tar exited %d: %s", code, strings.TrimSpace(outText))
	}
	if err := os.Chmod(out, 0o600); err != nil {
		return "", err
	}
	return out, nil
}

// backupIncludes lists the absolute paths that go into every backup,
// skipping the optional ones that do not exist on this installation.
func backupIncludes() []string {
	includes := []string{"etc/onionmail", "var/onionmail", "var/lib/onionmail"}
	if pathExists("/etc/tor/torrc") {
		includes = append(includes, "etc/tor/torrc")
	}
	if pathExists("/var/lib/tor") {
		includes = append(includes, "var/lib/tor")
	}
	return includes
}

// BackupList returns the stored backups, newest first. The list is built
// from the files in BackupsDir, not from the state file: a backup must
// survive an om.json restore, and stray archives dropped into the directory
// (for example copied manually) show up automatically.
func BackupList() []BackupInfo {
	out := []BackupInfo{}
	entries, err := os.ReadDir(BackupsDir)
	if err != nil {
		return out
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), backupSuffix) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		name := strings.TrimSuffix(e.Name(), backupSuffix)
		out = append(out, BackupInfo{
			Name:    name,
			Path:    filepath.Join(BackupsDir, e.Name()),
			Size:    info.Size(),
			Created: info.ModTime(),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.After(out[j].Created) })
	return out
}

// BackupAdd registers an existing backup archive located at path. Archives
// that already live in BackupsDir are used in place; anything else is
// copied into BackupsDir so the backup survives on persistent storage.
func BackupAdd(path string) (string, error) {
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
		return "", ErrBackupNotFound
	}
	if err := verifyBackupFile(src); err != nil {
		return "", err
	}
	if err := os.MkdirAll(BackupsDir, 0o700); err != nil {
		return "", err
	}
	name := strings.TrimSuffix(filepath.Base(src), backupSuffix)
	dst := backupPath(name)
	if dst == src {
		return dst, nil
	}
	if _, err := os.Stat(dst); err == nil {
		return "", ErrBackupExists
	}
	in, err := os.Open(src)
	if err != nil {
		return "", err
	}
	defer in.Close()
	tmp := dst + ".omtmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return "", err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return dst, nil
}

// BackupDelete removes the backup archive with the given name.
func BackupDelete(name string) error {
	p := backupPath(name)
	if _, err := os.Stat(p); err != nil {
		return ErrBackupNotFound
	}
	if err := os.Remove(p); err != nil {
		return err
	}
	return nil
}

// BackupRestore stops the mail server and Tor, then extracts the archive
// over the current installation. The caller is expected to restart the
// server afterwards (om restart / container restart).
func BackupRestore(name string) error {
	p := backupPath(name)
	if _, err := os.Stat(p); err != nil {
		return ErrBackupNotFound
	}
	if err := verifyBackupFile(p); err != nil {
		return err
	}
	stopServerForRestore()
	code, outText := RunArgs([]string{
		"tar", "--numeric-owner", "--overwrite", "-C", "/", "-xzf", p,
	}, backupMaxTimeout)
	if code != 0 {
		return fmt.Errorf("tar exited %d: %s", code, strings.TrimSpace(outText))
	}
	return nil
}

// stopServerForRestore terminates the Java mail server and Tor so that the
// archive can be extracted while nothing holds the files open.
func stopServerForRestore() {
	for _, pid := range OnionmailPIDs() {
		_ = syscall.Kill(pid, syscall.SIGTERM)
	}
	StopTor()
	time.Sleep(2 * time.Second)
}

// verifyBackupFile checks the gzip magic and asks tar to list the archive,
// which rejects truncated or corrupted files.
func verifyBackupFile(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return ErrBackupNotFound
	}
	head := make([]byte, 2)
	_, err = io.ReadFull(f, head)
	_ = f.Close()
	if err != nil || head[0] != 0x1f || head[1] != 0x8b {
		return ErrBackupInvalid
	}
	code, outText := RunArgs([]string{"tar", "-tzf", path}, backupMaxTimeout)
	if code != 0 {
		return ErrBackupInvalid
	}
	if strings.TrimSpace(outText) == "" {
		return ErrBackupInvalid
	}
	return nil
}
