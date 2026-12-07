package omcore

import (
	"bufio"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"
)

// fakeControl emulates the upstream telnet control port: a greeting line,
// "server <nick> <pass>" authentication, one command and "quit".
type fakeControl struct {
	t        *testing.T
	authLine string
	cmdLine  string
	quitSeen bool
}

func (f *fakeControl) serve(ln net.Listener, reply func(cmd string) string) {
	c, err := ln.Accept()
	if err != nil {
		return
	}
	defer c.Close()
	r := bufio.NewReader(c)
	w := bufio.NewWriter(c)
	w.WriteString("+OK ControlPort 1.0 test\n")
	w.Flush()
	f.authLine, _ = r.ReadString('\n')
	w.WriteString("+OK\n")
	w.Flush()
	f.cmdLine, _ = r.ReadString('\n')
	w.WriteString(reply(strings.TrimSpace(f.cmdLine)))
	w.Flush()
	f.quitSeen = false
	if _, err := r.ReadString('\n'); err != nil {
		f.t.Logf("quit read: %v", err)
	}
	f.quitSeen = true
}

func controlTestListener(t *testing.T) (net.Listener, int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("loopback listen unavailable: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	port, _ := strconv.Atoi(strings.Split(ln.Addr().String(), ":")[1])
	return ln, port
}

func TestControlAsFullMultiline(t *testing.T) {
	ln, port := controlTestListener(t)
	fake := &fakeControl{t: t}
	go fake.serve(ln, func(cmd string) string {
		if !strings.HasPrefix(cmd, "addusr") {
			return "-ERR unknown command\r\n"
		}
		return "+OK New user created\r\n" +
			"Mail=test@abcdefghij2345.onion\r\n" +
			"User=test\r\n" +
			"SMTPPasswd=smtp-secret\r\n" +
			"POP3Passwd=pop3-secret\r\n" +
			".\r\n"
	})
	lines, err := ControlAsFull("nick", "pass", port, "addusr test", true, 5*time.Second)
	if err != nil {
		t.Fatalf("ControlAsFull: %v", err)
	}
	want := []string{
		"+OK New user created",
		"Mail=test@abcdefghij2345.onion",
		"User=test",
		"SMTPPasswd=smtp-secret",
		"POP3Passwd=pop3-secret",
	}
	if len(lines) != len(want) {
		t.Fatalf("lines = %#v, want %d lines", lines, len(want))
	}
	for i := range want {
		if lines[i] != want[i] {
			t.Fatalf("lines[%d] = %q, want %q", i, lines[i], want[i])
		}
	}
	if !strings.HasPrefix(fake.authLine, "server nick pass") {
		t.Fatalf("auth line = %q", fake.authLine)
	}
	if strings.TrimSpace(fake.cmdLine) != "addusr test" {
		t.Fatalf("cmd line = %q", fake.cmdLine)
	}
}

func TestControlAsFullSingleLine(t *testing.T) {
	ln, port := controlTestListener(t)
	fake := &fakeControl{t: t}
	go fake.serve(ln, func(cmd string) string {
		return "+OK exit.example.org: abcdefghij2345.onion:25 VMT 92%\r\n"
	})
	lines, err := ControlAsFull("nick", "pass", port, "bestexit", false, 5*time.Second)
	if err != nil {
		t.Fatalf("ControlAsFull: %v", err)
	}
	if len(lines) != 1 || lines[0] != "+OK exit.example.org: abcdefghij2345.onion:25 VMT 92%" {
		t.Fatalf("lines = %#v", lines)
	}
}

func TestControlAsFullErrorIsSingleLine(t *testing.T) {
	ln, port := controlTestListener(t)
	fake := &fakeControl{t: t}
	go fake.serve(ln, func(cmd string) string {
		return "-ERR User arleady exists\r\n"
	})
	lines, err := ControlAsFull("nick", "pass", port, "addusr test", true, 5*time.Second)
	if err != nil {
		t.Fatalf("ControlAsFull: %v", err)
	}
	if len(lines) != 1 || lines[0] != "-ERR User arleady exists" {
		t.Fatalf("lines = %#v", lines)
	}
}
