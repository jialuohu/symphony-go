package workflow

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseSplitsYAMLFrontMatterAndPrompt(t *testing.T) {
	got, err := Parse([]byte("---\ntracker:\n  kind: linear\n  required_labels: [codex-ready]\n---\nHello {{ issue.identifier }} attempt {{ attempt }}\n"))
	if err != nil {
		t.Fatalf("Parse returned error: %v", err)
	}
	if got.Config["tracker"] == nil {
		t.Fatalf("expected tracker config, got %#v", got.Config)
	}
	if got.PromptTemplate != "Hello {{ issue.identifier }} attempt {{ attempt }}" {
		t.Fatalf("unexpected prompt: %q", got.PromptTemplate)
	}
}

func TestParseRejectsNonMapFrontMatter(t *testing.T) {
	_, err := Parse([]byte("---\n- nope\n---\nBody"))
	if err == nil {
		t.Fatal("expected non-map YAML to fail")
	}
}

func TestRenderStrictPromptFailsOnUnknownVariable(t *testing.T) {
	issue := IssueView{Identifier: "ABC-123", Title: "Title", Description: "Body"}
	_, err := Render("Hello {{ issue.missing }}", issue, 1)
	if err == nil {
		t.Fatal("expected unknown variable to fail")
	}
}

func TestRenderStrictPromptIncludesIssueAndAttempt(t *testing.T) {
	issue := IssueView{Identifier: "ABC-123", Title: "Title", Description: "Body"}
	got, err := Render("{{ issue.identifier }}: {{ issue.title }} / {{ issue.description }} / {{ attempt }}", issue, 2)
	if err != nil {
		t.Fatalf("Render returned error: %v", err)
	}
	if got != "ABC-123: Title / Body / 2" {
		t.Fatalf("unexpected render: %q", got)
	}
}

func TestLoadUsesExplicitPath(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "WORKFLOW.md")
	if err := os.WriteFile(path, []byte("Prompt body"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if got.PromptTemplate != "Prompt body" {
		t.Fatalf("unexpected prompt: %q", got.PromptTemplate)
	}
}
