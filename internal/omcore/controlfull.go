package omcore

import (
	"bufio"
	"fmt"
	"io"
	"strings"
	"time"
)

// ControlCommandFull sends a control port command and returns the full reply.
// Commands answered with a multi-line "ReplyA" block (first line "+OK <msg>"
// followed by data lines terminated by a lone ".") must pass multiline=true:
// the returned slice then contains the first line plus every data line
// (addusr, vmatreg, ...). For plain single-line replies the slice has exactly
// one element. Multi-line reading only kicks in on a "+OK" first line; error
// replies ("-ERR ...") are always single-line.
func ControlCommandFull(cmd string, multiline bool, timeout time.Duration) ([]string, error) {
	st := LoadState()
	_, port := ControlFromState(st)
	return ControlAsFull(StrDef(st, "nick", "onionmail"), Read(ServicePass), port, cmd, multiline, timeout)
}

func ControlAsFull(nick, pass string, port int, cmd string, multiline bool, timeout time.Duration) ([]string, error) {
	if timeout <= 0 {
		timeout = 8 * time.Second
	}
	if strings.ContainsAny(cmd, "\r\n\x00") {
		return nil, fmt.Errorf("invalid control command")
	}
	c, err := DialControl(port, timeout)
	if err != nil {
		return nil, err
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
		return nil, err
	}
	if _, err := io.WriteString(c, "server "+nick+" "+pass+"\n"); err != nil {
		return nil, err
	}
	auth, err := readline()
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(auth, "+OK") {
		return nil, fmt.Errorf("control authentication failed: %s", auth)
	}
	if _, err := io.WriteString(c, cmd+"\n"); err != nil {
		return nil, err
	}
	line, err := readline()
	if err != nil {
		return nil, err
	}
	lines := []string{line}
	if multiline && strings.HasPrefix(line, "+OK") {
		for {
			line, err = readline()
			if err != nil {
				return nil, err
			}
			if line == "." {
				break
			}
			lines = append(lines, line)
		}
	}
	_, _ = io.WriteString(c, "quit\n")
	return lines, nil
}
