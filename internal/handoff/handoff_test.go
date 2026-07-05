package handoff

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestPlanCollectsOnlySelectedWorkspaceChanges(t *testing.T) {
	target := t.TempDir()
	workspace := t.TempDir()
	writeFile(t, target, "docs/operations.md", "old operations\n")
	writeFile(t, target, "internal/codex/appserver.go", "new protocol fix\n")
	writeFile(t, workspace, "docs/operations.md", "new operations\n")
	writeFile(t, workspace, "internal/codex/appserver.go", "stale protocol code\n")
	writeFile(t, workspace, "docs/pilot.md", "pilot notes\n")

	plan, err := BuildPlan(Options{
		TargetRoot:    target,
		WorkspaceRoot: workspace,
		Include:       []string{"docs/*.md"},
	})
	if err != nil {
		t.Fatalf("BuildPlan returned error: %v", err)
	}

	if got := changePaths(plan.Changes); strings.Join(got, ",") != "docs/operations.md,docs/pilot.md" {
		t.Fatalf("unexpected changes: %v", got)
	}
	patch := plan.Patch()
	if !strings.Contains(patch, "--- a/docs/operations.md") ||
		!strings.Contains(patch, "+++ b/docs/operations.md") ||
		!strings.Contains(patch, "-old operations") ||
		!strings.Contains(patch, "+new operations") ||
		!strings.Contains(patch, "--- /dev/null") ||
		!strings.Contains(patch, "+++ b/docs/pilot.md") {
		t.Fatalf("patch missing expected review content:\n%s", patch)
	}
	if strings.Contains(patch, "stale protocol code") {
		t.Fatalf("patch included unselected stale file:\n%s", patch)
	}
}

func TestPatchOutputPassesGitApplyCheckForTextChanges(t *testing.T) {
	target := t.TempDir()
	workspace := t.TempDir()
	writeFile(t, target, "docs/operations.md", "old operations\n")
	writeFile(t, workspace, "docs/operations.md", "new operations\n")
	writeFile(t, workspace, "docs/pilot.md", "pilot notes\n")

	plan, err := BuildPlan(Options{
		TargetRoot:    target,
		WorkspaceRoot: workspace,
		Include:       []string{"docs/*.md"},
	})
	if err != nil {
		t.Fatalf("BuildPlan returned error: %v", err)
	}
	patchPath := filepath.Join(t.TempDir(), "handoff.patch")
	if err := os.WriteFile(patchPath, []byte(plan.Patch()), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("git", "apply", "--check", patchPath)
	cmd.Dir = target
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git apply --check failed: %v\n%s\npatch:\n%s", err, output, plan.Patch())
	}
}

func TestApplyCopiesOnlySelectedChanges(t *testing.T) {
	target := t.TempDir()
	workspace := t.TempDir()
	writeFile(t, target, "docs/operations.md", "old operations\n")
	writeFile(t, target, "internal/codex/appserver.go", "new protocol fix\n")
	writeFile(t, workspace, "docs/operations.md", "new operations\n")
	writeFile(t, workspace, "internal/codex/appserver.go", "stale protocol code\n")

	plan, err := BuildPlan(Options{
		TargetRoot:    target,
		WorkspaceRoot: workspace,
		Include:       []string{"docs/operations.md"},
	})
	if err != nil {
		t.Fatalf("BuildPlan returned error: %v", err)
	}
	if err := Apply(plan); err != nil {
		t.Fatalf("Apply returned error: %v", err)
	}

	if got := readFile(t, target, "docs/operations.md"); got != "new operations\n" {
		t.Fatalf("selected file was not copied, got %q", got)
	}
	if got := readFile(t, target, "internal/codex/appserver.go"); got != "new protocol fix\n" {
		t.Fatalf("unselected stale file was copied back, got %q", got)
	}
}

func TestApplyRequiresExplicitSelection(t *testing.T) {
	_, err := BuildPlan(Options{
		TargetRoot:    t.TempDir(),
		WorkspaceRoot: t.TempDir(),
	})
	if err == nil || !strings.Contains(err.Error(), "handoff_selection_required") {
		t.Fatalf("expected selection error, got %v", err)
	}
}

func writeFile(t *testing.T, root, rel, body string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, root, rel string) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func changePaths(changes []Change) []string {
	out := make([]string, len(changes))
	for i, change := range changes {
		out[i] = change.RelPath
	}
	return out
}
