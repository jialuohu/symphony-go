package service

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLaunchAgentPlistIncludesExpectedCommand(t *testing.T) {
	dir := t.TempDir()
	opts := launchAgentOptions{
		Label:     "com.jialuohu.symphony",
		PlistPath: filepath.Join(dir, "com.jialuohu.symphony.plist"),
		Workflow:  filepath.Join(dir, "repo", "WORKFLOW.md"),
		LogsRoot:  filepath.Join(dir, "state"),
		Port:      4000,
		EnvFile:   filepath.Join(dir, "config", "symphony", "env"),
		Binary:    filepath.Join(dir, "bin", "symphony"),
	}

	plist := launchAgentPlist(opts)

	for _, want := range []string{
		"<key>Label</key>",
		"<string>com.jialuohu.symphony</string>",
		"<key>RunAtLoad</key>",
		"<true/>",
		"<key>KeepAlive</key>",
		"source '" + filepath.Join(dir, "config", "symphony", "env") + "'",
		"exec '" + filepath.Join(dir, "bin", "symphony") + "' --logs-root",
		"--port 4000 '" + filepath.Join(dir, "repo", "WORKFLOW.md") + "'",
		filepath.Join(dir, "state", "launchd.out.log"),
		filepath.Join(dir, "state", "launchd.err.log"),
		"<key>WorkingDirectory</key>",
		"<string>" + filepath.Join(dir, "repo") + "</string>",
	} {
		if !strings.Contains(plist, want) {
			t.Fatalf("plist missing %q:\n%s", want, plist)
		}
	}
	if strings.Contains(plist, "LINEAR_API_KEY=") || strings.Contains(plist, "lin_api_") {
		t.Fatalf("plist should reference env file, not embed secrets:\n%s", plist)
	}
}

func TestRunServiceInstallStartStopStatusAndUninstall(t *testing.T) {
	dir := t.TempDir()
	plistPath := filepath.Join(dir, "com.jialuohu.symphony.plist")
	runner := &fakeLaunchctlRunner{}
	var stdout bytes.Buffer

	code := runServiceWithRunner([]string{
		"install",
		"--plist", plistPath,
		"--workflow", "/tmp/WORKFLOW.md",
		"--logs-root", filepath.Join(dir, "state"),
		"--env-file", "/tmp/symphony.env",
		"--binary", "/tmp/symphony",
	}, runner, &stdout, &bytes.Buffer{})
	if code != 0 {
		t.Fatalf("install returned %d", code)
	}
	if _, err := os.Stat(plistPath); err != nil {
		t.Fatalf("expected plist to be written: %v", err)
	}

	for _, command := range []string{"start", "status", "stop"} {
		code = runServiceWithRunner([]string{command, "--plist", plistPath}, runner, &stdout, &bytes.Buffer{})
		if code != 0 {
			t.Fatalf("%s returned %d", command, code)
		}
	}

	code = runServiceWithRunner([]string{"uninstall", "--plist", plistPath}, runner, &stdout, &bytes.Buffer{})
	if code != 0 {
		t.Fatalf("uninstall returned %d", code)
	}
	if _, err := os.Stat(plistPath); !os.IsNotExist(err) {
		t.Fatalf("expected plist to be removed, stat err=%v", err)
	}

	got := strings.Join(runner.calls, "\n")
	for _, want := range []string{
		"bootstrap gui/",
		"print gui/",
		"bootout gui/",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("launchctl calls missing %q:\n%s", want, got)
		}
	}
}

type fakeLaunchctlRunner struct {
	calls []string
}

func (r *fakeLaunchctlRunner) Run(_ context.Context, name string, args ...string) (string, error) {
	r.calls = append(r.calls, name+" "+strings.Join(args, " "))
	return "", nil
}
