package omcore

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const controlSSHDPidFile = "/run/sshd-control.pid"
const controlSSHLog = "/var/log/onionmail/sshd-control.log"

// StartControlSSH validates the generated sshd config and (re)starts the
// encrypted ControlPort SSH server. Safe to call repeatedly: a running
// instance is stopped first, so changed ports/users apply without a
// container restart.
func StartControlSSH() error {
	if os.Geteuid() != 0 {
		return fmt.Errorf("encrypted ControlPort requires root privileges")
	}
	sshdPath, err := exec.LookPath("sshd")
	if err != nil {
		if _, statErr := os.Stat("/usr/sbin/sshd"); statErr != nil {
			return fmt.Errorf("sshd binary not found")
		}
		sshdPath = "/usr/sbin/sshd"
	}
	if _, err := os.Stat(controlSSHDConf); err != nil {
		return fmt.Errorf("sshd config is missing; enable encrypted ControlPort first")
	}
	_ = os.MkdirAll("/run/sshd", 0o755)
	if rc, out := RunArgs([]string{sshdPath, "-t", "-f", controlSSHDConf}, 10*time.Second); rc != 0 {
		return fmt.Errorf("sshd config check failed: %s", strings.TrimSpace(out))
	}
	StopControlSSH()
	cmd := exec.Command(sshdPath, "-f", controlSSHDConf, "-E", controlSSHLog)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("sshd start: %v", err)
	}
	return nil
}

// StopControlSSH stops the encrypted ControlPort SSH server if it is running.
// It is a no-op when the encrypted ControlPort was never started.
func StopControlSSH() {
	b, err := os.ReadFile(controlSSHDPidFile)
	if err != nil {
		return
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 1 {
		return
	}
	if p, err := os.FindProcess(pid); err == nil {
		_ = p.Signal(syscall.SIGTERM)
	}
	_ = os.Remove(controlSSHDPidFile)
}
