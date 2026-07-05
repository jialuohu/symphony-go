package handoff

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

type Options struct {
	TargetRoot    string
	WorkspaceRoot string
	Include       []string
	All           bool
}

type Plan struct {
	TargetRoot    string
	WorkspaceRoot string
	Changes       []Change
}

type Change struct {
	RelPath        string
	Type           ChangeType
	TargetPath     string
	WorkspacePath  string
	targetBytes    []byte
	workspaceBytes []byte
}

type ChangeType string

const (
	ChangeAdded    ChangeType = "added"
	ChangeModified ChangeType = "modified"
)

func BuildPlan(opts Options) (Plan, error) {
	if !opts.All && len(opts.Include) == 0 {
		return Plan{}, fmt.Errorf("handoff_selection_required: pass --include or --all")
	}
	targetRoot, err := filepath.Abs(opts.TargetRoot)
	if err != nil {
		return Plan{}, err
	}
	workspaceRoot, err := filepath.Abs(opts.WorkspaceRoot)
	if err != nil {
		return Plan{}, err
	}
	if err := requireDir(targetRoot, "target"); err != nil {
		return Plan{}, err
	}
	if err := requireDir(workspaceRoot, "workspace"); err != nil {
		return Plan{}, err
	}
	includes := normalizeIncludes(opts.Include)
	var changes []Change
	err = filepath.WalkDir(workspaceRoot, func(workspacePath string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			if entry.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(workspaceRoot, workspacePath)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if !opts.All && !matchesInclude(rel, includes) {
			return nil
		}
		targetPath := filepath.Join(targetRoot, filepath.FromSlash(rel))
		if err := ensureContained(targetRoot, targetPath); err != nil {
			return err
		}
		workspaceBytes, err := os.ReadFile(workspacePath)
		if err != nil {
			return err
		}
		targetBytes, err := os.ReadFile(targetPath)
		if err != nil {
			if os.IsNotExist(err) {
				changes = append(changes, Change{
					RelPath:        rel,
					Type:           ChangeAdded,
					TargetPath:     targetPath,
					WorkspacePath:  workspacePath,
					workspaceBytes: workspaceBytes,
				})
				return nil
			}
			return err
		}
		if !bytes.Equal(targetBytes, workspaceBytes) {
			changes = append(changes, Change{
				RelPath:        rel,
				Type:           ChangeModified,
				TargetPath:     targetPath,
				WorkspacePath:  workspacePath,
				targetBytes:    targetBytes,
				workspaceBytes: workspaceBytes,
			})
		}
		return nil
	})
	if err != nil {
		return Plan{}, err
	}
	sort.Slice(changes, func(i, j int) bool { return changes[i].RelPath < changes[j].RelPath })
	return Plan{TargetRoot: targetRoot, WorkspaceRoot: workspaceRoot, Changes: changes}, nil
}

func Apply(plan Plan) error {
	return ApplyTo(plan, plan.TargetRoot)
}

func ApplyTo(plan Plan, targetRoot string) error {
	targetRoot, err := filepath.Abs(targetRoot)
	if err != nil {
		return err
	}
	if err := requireDir(targetRoot, "target"); err != nil {
		return err
	}
	for _, change := range plan.Changes {
		if change.Type != ChangeAdded && change.Type != ChangeModified {
			continue
		}
		targetPath := filepath.Join(targetRoot, filepath.FromSlash(change.RelPath))
		if err := ensureContained(targetRoot, targetPath); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
			return err
		}
		in, err := os.Open(change.WorkspacePath)
		if err != nil {
			return err
		}
		err = copyFile(targetPath, in)
		closeErr := in.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return nil
}

func (p Plan) Patch() string {
	var out strings.Builder
	for _, change := range p.Changes {
		out.WriteString(change.patch())
	}
	return out.String()
}

func (c Change) patch() string {
	if !utf8.Valid(c.targetBytes) || !utf8.Valid(c.workspaceBytes) {
		return fmt.Sprintf("Binary files target/%s and workspace/%s differ\n", c.RelPath, c.RelPath)
	}
	oldText := string(c.targetBytes)
	newText := string(c.workspaceBytes)
	var out strings.Builder
	if c.Type == ChangeAdded {
		out.WriteString("--- /dev/null\n")
	} else {
		out.WriteString("--- target/" + c.RelPath + "\n")
	}
	out.WriteString("+++ workspace/" + c.RelPath + "\n")
	oldLines := splitLines(oldText)
	newLines := splitLines(newText)
	out.WriteString(fmt.Sprintf("@@ -1,%d +1,%d @@\n", len(oldLines), len(newLines)))
	for _, line := range oldLines {
		out.WriteString("-" + line)
	}
	for _, line := range newLines {
		out.WriteString("+" + line)
	}
	return out.String()
}

func copyFile(dst string, src io.Reader) error {
	tmp := dst + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, src)
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(tmp)
		return copyErr
	}
	if closeErr != nil {
		_ = os.Remove(tmp)
		return closeErr
	}
	return os.Rename(tmp, dst)
}

func splitLines(text string) []string {
	if text == "" {
		return nil
	}
	lines := strings.SplitAfter(text, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func requireDir(dir, name string) error {
	info, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("%s_root: %w", name, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("%s_root_not_directory: %s", name, dir)
	}
	return nil
}

func normalizeIncludes(includes []string) []string {
	out := make([]string, 0, len(includes))
	for _, include := range includes {
		include = filepath.ToSlash(filepath.Clean(include))
		include = strings.TrimPrefix(include, "./")
		if include != "." && include != "" {
			out = append(out, include)
		}
	}
	return out
}

func matchesInclude(rel string, includes []string) bool {
	for _, include := range includes {
		if rel == include {
			return true
		}
		matched, err := path.Match(include, rel)
		if err == nil && matched {
			return true
		}
	}
	return false
}

func ensureContained(root, candidate string) error {
	rel, err := filepath.Rel(root, candidate)
	if err != nil {
		return err
	}
	if rel == "." || rel == "" {
		return nil
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("path_outside_target: %s", candidate)
	}
	return nil
}
