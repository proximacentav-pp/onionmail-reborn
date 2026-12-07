package main

import (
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
