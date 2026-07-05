//go:build live

package live

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jialuohu/symphony-go/internal/service"
)

func TestLiveSSHWorkerLocalhost(t *testing.T) {
	requireCommand(t, "ssh")
	requireCommand(t, "ssh-keyscan")
	requireCommand(t, "ssh-keygen")
	requireCommand(t, "sshd")

	dir := t.TempDir()
	host, port, identity := startDisposableSSHD(t, dir)
	sshConfig := writeTempSSHConfig(t, dir, "symphony-localhost", host, port, identity)
	if out, err := exec.Command("ssh", "-F", sshConfig, "symphony-localhost", "true").CombinedOutput(); err != nil {
		t.Skipf("localhost SSH is not usable with the temporary config: %v: %s", err, strings.TrimSpace(string(out)))
	}
	t.Setenv("SYMPHONY_SSH_CONFIG", sshConfig)

	workspaceRoot := filepath.Join(dir, "workspaces")
	fakeAppServer := writeLiveFakeAppServer(t, dir)
	workflowPath := filepath.Join(dir, "WORKFLOW.md")
	body := fmt.Sprintf(`---
tracker:
  kind: memory
  required_labels:
    - codex-ready
    - symphony
  active_states:
    - Ready
  terminal_states:
    - Done
  issues:
    - id: issue-live-ssh
      identifier: SSH-1
      title: Live SSH worker
      description: Exercise localhost SSH worker transport.
      state: Ready
      labels:
        - codex-ready
        - symphony
workspace:
  root: %q
agent:
  max_concurrent_agents: 1
  max_turns: 1
codex:
  command: %q
  read_timeout_ms: 5000
  turn_timeout_ms: 10000
worker:
  ssh_hosts:
    - symphony-localhost
  max_concurrent_agents_per_host: 1
---
Work on {{ issue.identifier }} attempt {{ attempt }}.
`, workspaceRoot, "python3 "+shellQuote(fakeAppServer))
	if err := os.WriteFile(workflowPath, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	app, err := service.Build(service.Options{WorkflowPath: workflowPath, LogsRoot: filepath.Join(dir, "logs"), Port: -1})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	if err := app.Refresh(); err != nil {
		t.Fatalf("Refresh returned error: %v", err)
	}

	evidencePath := filepath.Join(workspaceRoot, "SSH-1", "symphony-ssh-live.txt")
	var evidence string
	eventually(t, 10*time.Second, func() bool {
		body, err := os.ReadFile(evidencePath)
		if err != nil {
			return false
		}
		evidence = string(body)
		return strings.Contains(evidence, "SSH_CONNECTION=") && !strings.Contains(evidence, "SSH_CONNECTION=\n")
	})
	if !strings.Contains(evidence, "prompt=Work on SSH-1 attempt 0.") {
		t.Fatalf("fake app-server did not receive prompt:\n%s", evidence)
	}
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		snapshot := app.Snapshot()
		if snapshot.Counts["running"] == 0 && snapshot.Counts["retrying"] == 0 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("worker did not return to idle; final snapshot: %#v", app.Snapshot())
}

func startDisposableSSHD(t *testing.T, dir string) (host, port, identity string) {
	t.Helper()
	host = "127.0.0.1"
	port = freeLocalPort(t)
	hostKey := filepath.Join(dir, "ssh_host_ed25519_key")
	clientKey := filepath.Join(dir, "client_ed25519_key")
	authorizedKeys := filepath.Join(dir, "authorized_keys")
	runCommand(t, "ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", hostKey)
	runCommand(t, "ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", clientKey)
	pub, err := os.ReadFile(clientKey + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(authorizedKeys, pub, 0o600); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(dir, "sshd_config")
	config := fmt.Sprintf(`Port %s
ListenAddress %s
HostKey %s
AuthorizedKeysFile %s
PidFile %s
PasswordAuthentication no
PubkeyAuthentication yes
StrictModes no
UsePAM no
AllowUsers %s
Subsystem sftp internal-sftp
LogLevel VERBOSE
`, port, host, hostKey, authorizedKeys, filepath.Join(dir, "sshd.pid"), currentUser(t))
	if err := os.WriteFile(configPath, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(dir, "sshd.log")
	logFile, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/usr/sbin/sshd", "-D", "-e", "-f", configPath)
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		t.Skipf("failed to start disposable sshd: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		_ = logFile.Close()
	})
	eventually(t, 5*time.Second, func() bool {
		conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, port), 100*time.Millisecond)
		if err != nil {
			return false
		}
		_ = conn.Close()
		return true
	})
	return host, port, clientKey
}

func writeTempSSHConfig(t *testing.T, dir, alias, host, port, identity string) string {
	t.Helper()
	knownHosts := filepath.Join(dir, "known_hosts")
	args := []string{"-T", "5"}
	if port != "" {
		args = append(args, "-p", port)
	}
	args = append(args, host)
	out, err := exec.Command("ssh-keyscan", args...).CombinedOutput()
	if err != nil {
		t.Skipf("ssh-keyscan failed for %s: %v: %s", host, err, strings.TrimSpace(string(out)))
	}
	if strings.TrimSpace(string(out)) == "" {
		t.Skipf("ssh-keyscan returned no host keys for %s", host)
	}
	if err := os.WriteFile(knownHosts, out, 0o600); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(dir, "ssh_config")
	config := fmt.Sprintf(`Host %s
  HostName %s
  Port %s
  IdentityFile %s
  UserKnownHostsFile %s
  StrictHostKeyChecking yes
  BatchMode yes
  ConnectTimeout 5
`, alias, host, port, identity, knownHosts)
	if err := os.WriteFile(configPath, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	return configPath
}

func writeLiveFakeAppServer(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "fake_appserver.py")
	source := `#!/usr/bin/env python3
import json
import os
import sys

for line in sys.stdin:
    msg = json.loads(line)
    method = msg.get("method")
    if method == "initialize":
        print(json.dumps({"id": msg["id"], "result": {"serverInfo": "fake-live-ssh"}}), flush=True)
    elif method == "initialized":
        pass
    elif method == "thread/start":
        print(json.dumps({"id": msg["id"], "result": {"thread": {"id": "thr_live_ssh"}, "cwd": os.getcwd(), "sandbox": {}}}), flush=True)
    elif method == "turn/start":
        prompt = msg["params"]["input"][0]["text"]
        with open("symphony-ssh-live.txt", "w", encoding="utf-8") as handle:
            handle.write("prompt=" + prompt + "\n")
            handle.write("SSH_CONNECTION=" + os.environ.get("SSH_CONNECTION", "") + "\n")
            handle.write("SSH_CLIENT=" + os.environ.get("SSH_CLIENT", "") + "\n")
        print(json.dumps({"id": msg["id"], "result": {"turn": {"id": "turn_live_ssh"}}}), flush=True)
        print(json.dumps({"method": "turn/completed", "params": {"turn": {"id": "turn_live_ssh"}, "status": "completed"}}), flush=True)
`
	if err := os.WriteFile(path, []byte(source), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func requireCommand(t *testing.T, name string) {
	t.Helper()
	if _, err := exec.LookPath(name); err != nil {
		t.Skipf("%s not found: %v", name, err)
	}
}

func runCommand(t *testing.T, name string, args ...string) {
	t.Helper()
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("%s failed: %v: %s", name, err, strings.TrimSpace(string(out)))
	}
}

func currentUser(t *testing.T) string {
	t.Helper()
	out, err := exec.Command("id", "-un").CombinedOutput()
	if err != nil {
		t.Fatalf("id -un failed: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out))
}

func freeLocalPort(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	_, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := strconv.Atoi(port); err != nil {
		t.Fatal(err)
	}
	return port
}

func eventually(t *testing.T, timeout time.Duration, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if check() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("condition was not met before timeout")
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}
