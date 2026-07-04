package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jialuohu/symphony-go/internal/config"
	"github.com/jialuohu/symphony-go/internal/domain"
)

func TestEnsureCreatesDeterministicSanitizedWorkspace(t *testing.T) {
	root := t.TempDir()
	manager := NewManager(config.WorkspaceConfig{Root: root}, config.HooksConfig{Timeout: time.Second})
	got, err := manager.Ensure(domain.Issue{Identifier: "ABC/123:bad"})
	if err != nil {
		t.Fatalf("Ensure returned error: %v", err)
	}
	if got.Path != filepath.Join(root, "ABC_123_bad") {
		t.Fatalf("bad path: %q", got.Path)
	}
	if !got.CreatedNow {
		t.Fatal("expected first ensure to mark created")
	}
	got2, err := manager.Ensure(domain.Issue{Identifier: "ABC/123:bad"})
	if err != nil {
		t.Fatalf("second Ensure returned error: %v", err)
	}
	if got2.CreatedNow {
		t.Fatal("expected reuse to mark CreatedNow=false")
	}
}

func TestEnsureFailsWhenWorkspacePathIsFile(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "ABC-1"), []byte("file"), 0o644); err != nil {
		t.Fatal(err)
	}
	manager := NewManager(config.WorkspaceConfig{Root: root}, config.HooksConfig{Timeout: time.Second})
	_, err := manager.Ensure(domain.Issue{Identifier: "ABC-1"})
	if err == nil {
		t.Fatal("expected non-directory workspace path to fail")
	}
}

func TestHooksRunWithWorkspaceEnvironment(t *testing.T) {
	root := t.TempDir()
	manager := NewManager(config.WorkspaceConfig{Root: root}, config.HooksConfig{
		Timeout:     time.Second,
		AfterCreate: "printf created > hook.txt",
		BeforeRun:   "printf before >> hook.txt",
		AfterRun:    "printf after >> hook.txt",
	})
	ws, err := manager.Ensure(domain.Issue{Identifier: "ABC-1"})
	if err != nil {
		t.Fatalf("Ensure returned error: %v", err)
	}
	if err := manager.BeforeRun(ws); err != nil {
		t.Fatalf("BeforeRun returned error: %v", err)
	}
	if err := manager.AfterRun(ws); err != nil {
		t.Fatalf("AfterRun returned error: %v", err)
	}
	body, err := os.ReadFile(filepath.Join(ws.Path, "hook.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "createdbeforeafter") {
		t.Fatalf("hooks did not run in order: %q", string(body))
	}
}

func TestCleanupRunsBeforeRemoveAndRemovesWorkspace(t *testing.T) {
	root := t.TempDir()
	marker := filepath.Join(root, "marker.txt")
	manager := NewManager(config.WorkspaceConfig{Root: root}, config.HooksConfig{
		Timeout:      time.Second,
		BeforeRemove: "printf removed > ../marker.txt",
	})
	ws, err := manager.Ensure(domain.Issue{Identifier: "ABC-1"})
	if err != nil {
		t.Fatalf("Ensure returned error: %v", err)
	}
	if err := manager.Cleanup(ws); err != nil {
		t.Fatalf("Cleanup returned error: %v", err)
	}
	if _, err := os.Stat(ws.Path); !os.IsNotExist(err) {
		t.Fatalf("workspace still exists or unexpected stat error: %v", err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("before_remove hook did not run: %v", err)
	}
}
