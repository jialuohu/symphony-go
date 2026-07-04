package sshworker

import (
	"strings"
	"testing"
)

func TestParseTargetSplitsHostPort(t *testing.T) {
	got := ParseTarget("root@127.0.0.1:2200")
	if got.Destination != "root@127.0.0.1" || got.Port != "2200" {
		t.Fatalf("bad parse: %#v", got)
	}
}

func TestParseTargetKeepsUnbracketedIPv6Intact(t *testing.T) {
	got := ParseTarget("::1:2200")
	if got.Destination != "::1:2200" || got.Port != "" {
		t.Fatalf("bad parse: %#v", got)
	}
}

func TestRemoteShellCommandEscapesSingleQuotes(t *testing.T) {
	got := RemoteShellCommand("printf 'hello'")
	want := "bash -lc 'printf '\"'\"'hello'\"'\"''"
	if got != want {
		t.Fatalf("want %q, got %q", want, got)
	}
}

func TestArgsUsesConfigAndPort(t *testing.T) {
	got := Args("localhost:2222", "echo ready", "/tmp/ssh-config")
	joined := strings.Join(got, " ")
	for _, part := range []string{"-F /tmp/ssh-config", "-T", "-p 2222", "localhost", "bash -lc"} {
		if !strings.Contains(joined, part) {
			t.Fatalf("args %q missing %q", joined, part)
		}
	}
}
