package sshworker

import "testing"

func TestPoolAssignsHostsUpToCapacity(t *testing.T) {
	pool := NewPool([]string{"h1", "h2"}, 1)
	h1, ok := pool.Acquire("")
	if !ok || h1 == "" {
		t.Fatalf("expected first host, got %q %v", h1, ok)
	}
	h2, ok := pool.Acquire("")
	if !ok || h2 == "" || h2 == h1 {
		t.Fatalf("expected second distinct host, got %q %v", h2, ok)
	}
	if _, ok := pool.Acquire(""); ok {
		t.Fatal("expected saturation to refuse dispatch")
	}
	pool.Release(h1)
	if h3, ok := pool.Acquire(h1); !ok || h3 != h1 {
		t.Fatalf("expected preferred released host, got %q %v", h3, ok)
	}
}

func TestPoolDoesNotFallbackWhenPreferredHostIsBusy(t *testing.T) {
	pool := NewPool([]string{"h1", "h2"}, 1)
	h1, ok := pool.Acquire("h1")
	if !ok || h1 != "h1" {
		t.Fatalf("expected preferred host h1, got %q %v", h1, ok)
	}
	if host, ok := pool.Acquire("h1"); ok {
		t.Fatalf("expected busy preferred host to block, got %q", host)
	}
}

func TestPoolLocalWhenNoHostsConfigured(t *testing.T) {
	pool := NewPool(nil, 1)
	host, ok := pool.Acquire("")
	if !ok || host != "" {
		t.Fatalf("expected local host assignment, got %q %v", host, ok)
	}
}

func TestRemoteCodexCommandChangesDirectoryBeforeAppServer(t *testing.T) {
	got := RemoteCodexCommand("root@127.0.0.1:2200", "/tmp/ABC-1", "codex app-server", "")
	wantParts := []string{"ssh", "-T", "-p", "2200", "root@127.0.0.1", "bash -lc", "cd", "/tmp/ABC-1", "codex app-server"}
	for _, part := range wantParts {
		if !contains(got, part) {
			t.Fatalf("command %q missing %q", got, part)
		}
	}
}

func contains(s, part string) bool {
	for i := 0; i+len(part) <= len(s); i++ {
		if s[i:i+len(part)] == part {
			return true
		}
	}
	return false
}
