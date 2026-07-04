package workspace

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"time"

	"github.com/jialuohu/symphony-go/internal/config"
	"github.com/jialuohu/symphony-go/internal/domain"
)

type Workspace struct {
	Path         string
	WorkspaceKey string
	CreatedNow   bool
}

type Manager struct {
	workspace config.WorkspaceConfig
	hooks     config.HooksConfig
}

var unsafeWorkspaceChar = regexp.MustCompile(`[^A-Za-z0-9._-]`)

func NewManager(workspace config.WorkspaceConfig, hooks config.HooksConfig) *Manager {
	return &Manager{workspace: workspace, hooks: hooks}
}

func (m *Manager) Ensure(issue domain.Issue) (Workspace, error) {
	key := unsafeWorkspaceChar.ReplaceAllString(issue.Identifier, "_")
	if key == "" {
		return Workspace{}, fmt.Errorf("invalid_workspace_key")
	}
	path := filepath.Join(m.workspace.Root, key)
	if err := ensureContained(m.workspace.Root, path); err != nil {
		return Workspace{}, err
	}
	info, err := os.Stat(path)
	if err == nil {
		if !info.IsDir() {
			return Workspace{}, fmt.Errorf("workspace_path_not_directory: %s", path)
		}
		return Workspace{Path: path, WorkspaceKey: key}, nil
	}
	if !os.IsNotExist(err) {
		return Workspace{}, err
	}
	if err := os.MkdirAll(path, 0o755); err != nil {
		return Workspace{}, err
	}
	ws := Workspace{Path: path, WorkspaceKey: key, CreatedNow: true}
	if err := m.runHook(ws, m.hooks.AfterCreate, true); err != nil {
		return Workspace{}, err
	}
	return ws, nil
}

func (m *Manager) BeforeRun(ws Workspace) error {
	return m.runHook(ws, m.hooks.BeforeRun, true)
}

func (m *Manager) AfterRun(ws Workspace) error {
	return m.runHook(ws, m.hooks.AfterRun, false)
}

func (m *Manager) Cleanup(ws Workspace) error {
	_ = m.runHook(ws, m.hooks.BeforeRemove, false)
	if err := ensureContained(m.workspace.Root, ws.Path); err != nil {
		return err
	}
	return os.RemoveAll(ws.Path)
}

func (m *Manager) runHook(ws Workspace, script string, failOnError bool) error {
	if script == "" {
		return nil
	}
	timeout := m.hooks.Timeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "bash", "-lc", script)
	cmd.Dir = ws.Path
	cmd.Env = append(os.Environ(),
		"SYMPHONY_WORKSPACE_PATH="+ws.Path,
		"SYMPHONY_WORKSPACE_KEY="+ws.WorkspaceKey,
	)
	out, err := cmd.CombinedOutput()
	if err != nil && failOnError {
		return fmt.Errorf("hook_failed: %w: %s", err, string(out))
	}
	return nil
}

func ensureContained(root, path string) error {
	cleanRoot, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	cleanPath, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(cleanRoot, cleanPath)
	if err != nil {
		return err
	}
	if rel == "." || rel == "" {
		return nil
	}
	if rel == ".." || len(rel) >= 3 && rel[:3] == "../" {
		return fmt.Errorf("workspace_outside_root: %s", path)
	}
	return nil
}
