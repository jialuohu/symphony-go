package handoff

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/jialuohu/symphony-go/internal/domain"
)

func TestPublishGitHubPRCreatesDraftPRFromSelectedChanges(t *testing.T) {
	target := t.TempDir()
	workspace := t.TempDir()
	tempRoot := t.TempDir()
	writeFile(t, target, "docs/operations.md", "old operations\n")
	writeFile(t, workspace, "docs/operations.md", "new operations\n")
	writeFile(t, workspace, "internal/stale.go", "package stale\n")
	runner := &fakeCommandRunner{t: t, remote: "https://github.com/jialuohu/symphony-go.git", prURL: "https://github.com/jialuohu/symphony-go/pull/12"}

	result, err := PublishGitHubPR(context.Background(), GitHubPROptions{
		TargetRoot:    target,
		WorkspaceRoot: workspace,
		Include:       []string{"docs/operations.md"},
		Issue:         domain.Issue{Identifier: "ABC-11", Title: "Document PR handoff", URL: "https://linear.app/example-linear-workspace/issue/ABC-11"},
		BaseBranch:    "main",
		BranchPrefix:  "symphony",
		Draft:         true,
		TempRoot:      tempRoot,
		Runner:        runner,
		Evidence:      "Codex turn completed: session=sess thread=thr turn=turn",
	})
	if err != nil {
		t.Fatalf("PublishGitHubPR returned error: %v", err)
	}
	if result.Noop {
		t.Fatalf("expected PR result, got no-op")
	}
	if result.PRURL != "https://github.com/jialuohu/symphony-go/pull/12" {
		t.Fatalf("bad PR URL: %#v", result)
	}
	if result.Branch != "symphony/abc-11-document-pr-handoff" {
		t.Fatalf("bad branch: %#v", result)
	}
	if strings.Join(result.ChangedFiles, ",") != "docs/operations.md" {
		t.Fatalf("bad changed files: %#v", result.ChangedFiles)
	}
	got := strings.Join(runner.calls, "\n")
	for _, want := range []string{
		"git|" + target + "|config --get remote.origin.url",
		"git||clone --branch main --single-branch https://github.com/jialuohu/symphony-go.git ",
		"git|" + result.CheckoutRoot + "|ls-remote --heads origin symphony/abc-11-document-pr-handoff",
		"git|" + result.CheckoutRoot + "|checkout -b symphony/abc-11-document-pr-handoff",
		"git|" + result.CheckoutRoot + "|add -- docs/operations.md",
		"git|" + result.CheckoutRoot + "|commit -m ABC-11: Document PR handoff",
		"git|" + result.CheckoutRoot + "|push -u origin symphony/abc-11-document-pr-handoff",
		"gh|" + result.CheckoutRoot + "|pr list --head symphony/abc-11-document-pr-handoff --state open --json url --jq .[0].url // \"\"",
		"gh|" + result.CheckoutRoot + "|pr create --base main --head symphony/abc-11-document-pr-handoff --title ABC-11: Document PR handoff --body ",
		"--draft",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("command log missing %q:\n%s", want, got)
		}
	}
	if got := readFile(t, result.CheckoutRoot, "docs/operations.md"); got != "new operations\n" {
		t.Fatalf("selected worker change was not copied into checkout: %q", got)
	}
}

func TestPublishGitHubPRDiffsAgainstFreshBaseCheckout(t *testing.T) {
	target := t.TempDir()
	workspace := t.TempDir()
	tempRoot := t.TempDir()
	writeFile(t, target, "docs/operations.md", "already changed locally\n")
	writeFile(t, workspace, "docs/operations.md", "new\n")
	runner := &fakeCommandRunner{
		t:          t,
		remote:     "https://github.com/jialuohu/symphony-go.git",
		prURL:      "https://github.com/jialuohu/symphony-go/pull/10",
		cloneFiles: map[string]string{"docs/operations.md": "base\n"},
	}

	result, err := PublishGitHubPR(context.Background(), GitHubPROptions{
		TargetRoot:    target,
		WorkspaceRoot: workspace,
		Include:       []string{"docs/operations.md"},
		Issue:         domain.Issue{Identifier: "ABC-10", Title: "Fresh base diff"},
		BaseBranch:    "main",
		BranchPrefix:  "symphony",
		TempRoot:      tempRoot,
		Runner:        runner,
	})
	if err != nil {
		t.Fatalf("PublishGitHubPR returned error: %v", err)
	}
	if result.PRURL != "https://github.com/jialuohu/symphony-go/pull/10" {
		t.Fatalf("bad PR result: %#v", result)
	}
	if got := readFile(t, result.CheckoutRoot, "docs/operations.md"); got != "new\n" {
		t.Fatalf("worker change was not applied to fresh checkout: %q", got)
	}
}

func TestPublishGitHubPRUpdatesExistingRemoteBranchBeforeCreatingPR(t *testing.T) {
	target := t.TempDir()
	workspace := t.TempDir()
	writeFile(t, target, "docs/operations.md", "old\n")
	writeFile(t, workspace, "docs/operations.md", "new\n")
	runner := &fakeCommandRunner{t: t, remote: "https://github.com/jialuohu/symphony-go.git", prURL: "https://github.com/jialuohu/symphony-go/pull/10", remoteBranch: true}

	result, err := PublishGitHubPR(context.Background(), GitHubPROptions{
		TargetRoot:    target,
		WorkspaceRoot: workspace,
		Include:       []string{"docs/operations.md"},
		Issue:         domain.Issue{Identifier: "ABC-10", Title: "Reuse pushed branch"},
		BaseBranch:    "main",
		BranchPrefix:  "symphony",
		Runner:        runner,
	})
	if err != nil {
		t.Fatalf("PublishGitHubPR returned error: %v", err)
	}
	if result.PRURL != "https://github.com/jialuohu/symphony-go/pull/10" {
		t.Fatalf("bad PR result: %#v", result)
	}
	got := strings.Join(runner.calls, "\n")
	if !strings.Contains(got, "checkout -B symphony/abc-10-reuse-pushed-branch origin/symphony/abc-10-reuse-pushed-branch") ||
		!strings.Contains(got, "push -u origin symphony/abc-10-reuse-pushed-branch") {
		t.Fatalf("existing remote branch should be checked out, updated, and pushed:\n%s", got)
	}
	if !strings.Contains(got, "gh|"+result.CheckoutRoot+"|pr create --base main --head symphony/abc-10-reuse-pushed-branch") {
		t.Fatalf("expected PR create from updated checkout context:\n%s", got)
	}
}

func TestPublishGitHubPRUpdatesBranchAndReusesExistingOpenPR(t *testing.T) {
	target := t.TempDir()
	workspace := t.TempDir()
	writeFile(t, target, "docs/operations.md", "old\n")
	writeFile(t, workspace, "docs/operations.md", "new\n")
	runner := &fakeCommandRunner{t: t, remote: "https://github.com/jialuohu/symphony-go.git", existingPRURL: "https://github.com/jialuohu/symphony-go/pull/9", remoteBranch: true}

	result, err := PublishGitHubPR(context.Background(), GitHubPROptions{
		TargetRoot:    target,
		WorkspaceRoot: workspace,
		Include:       []string{"docs/operations.md"},
		Issue:         domain.Issue{Identifier: "ABC-9", Title: "Retry PR sync"},
		BaseBranch:    "main",
		BranchPrefix:  "symphony",
		Runner:        runner,
	})
	if err != nil {
		t.Fatalf("PublishGitHubPR returned error: %v", err)
	}
	if result.PRURL != "https://github.com/jialuohu/symphony-go/pull/9" || result.CheckoutRoot == "" {
		t.Fatalf("expected existing PR result, got %#v", result)
	}
	got := strings.Join(runner.calls, "\n")
	if !strings.Contains(got, "git||clone") || !strings.Contains(got, "push -u origin symphony/abc-9-retry-pr-sync") || strings.Contains(got, "pr create") {
		t.Fatalf("existing PR should update branch without creating another PR:\n%s", got)
	}
}

func TestPublishGitHubPRReusesExistingOpenPRWhenBranchAlreadyMatchesWorkspace(t *testing.T) {
	target := t.TempDir()
	workspace := t.TempDir()
	writeFile(t, target, "docs/operations.md", "base\n")
	writeFile(t, workspace, "docs/operations.md", "new\n")
	runner := &fakeCommandRunner{
		t:             t,
		remote:        "https://github.com/jialuohu/symphony-go.git",
		existingPRURL: "https://github.com/jialuohu/symphony-go/pull/9",
		remoteBranch:  true,
		cloneFiles:    map[string]string{"docs/operations.md": "new\n"},
	}

	result, err := PublishGitHubPR(context.Background(), GitHubPROptions{
		TargetRoot:    target,
		WorkspaceRoot: workspace,
		Include:       []string{"docs/operations.md"},
		Issue:         domain.Issue{Identifier: "ABC-9", Title: "Retry PR sync"},
		BaseBranch:    "main",
		BranchPrefix:  "symphony",
		Runner:        runner,
	})
	if err != nil {
		t.Fatalf("PublishGitHubPR returned error: %v", err)
	}
	if result.Noop || result.PRURL != "https://github.com/jialuohu/symphony-go/pull/9" {
		t.Fatalf("expected existing PR reuse without no-op, got %#v", result)
	}
	got := strings.Join(runner.calls, "\n")
	if strings.Contains(got, "git commit") || strings.Contains(got, "git push") || strings.Contains(got, "pr create") {
		t.Fatalf("matching existing PR branch should not commit, push, or create another PR:\n%s", got)
	}
}

func TestPublishGitHubPRNoopWhenNoSelectedChangesAgainstFreshBase(t *testing.T) {
	target := t.TempDir()
	workspace := t.TempDir()
	writeFile(t, target, "docs/operations.md", "same\n")
	writeFile(t, workspace, "docs/operations.md", "same\n")
	runner := &fakeCommandRunner{t: t, remote: "https://github.com/jialuohu/symphony-go.git", cloneFiles: map[string]string{"docs/operations.md": "same\n"}}

	result, err := PublishGitHubPR(context.Background(), GitHubPROptions{
		TargetRoot:    target,
		WorkspaceRoot: workspace,
		Include:       []string{"docs/operations.md"},
		Issue:         domain.Issue{Identifier: "ABC-12", Title: "No change"},
		BaseBranch:    "main",
		BranchPrefix:  "symphony",
		Runner:        runner,
	})
	if err != nil {
		t.Fatalf("PublishGitHubPR returned error: %v", err)
	}
	if !result.Noop {
		t.Fatalf("expected no-op result: %#v", result)
	}
	got := strings.Join(runner.calls, "\n")
	if strings.Contains(got, "git commit") || strings.Contains(got, "gh pr create") || strings.Contains(got, "git push") {
		t.Fatalf("no-op should not commit, push, or create PR: %v", runner.calls)
	}
}

type fakeCommandRunner struct {
	t             *testing.T
	remote        string
	prURL         string
	existingPRURL string
	remoteBranch  bool
	cloneFiles    map[string]string
	calls         []string
}

func (r *fakeCommandRunner) Run(_ context.Context, dir, name string, args ...string) (string, error) {
	r.calls = append(r.calls, name+"|"+dir+"|"+strings.Join(args, " "))
	if name == "git" && len(args) >= 3 && args[0] == "config" {
		return r.remote, nil
	}
	if name == "git" && len(args) >= 5 && args[0] == "clone" {
		checkout := args[len(args)-1]
		if err := os.MkdirAll(checkout, 0o755); err != nil {
			r.t.Fatal(err)
		}
		for rel, body := range r.cloneFiles {
			writeFile(r.t, checkout, rel, body)
		}
		return "", nil
	}
	if name == "git" && len(args) >= 1 && args[0] == "ls-remote" {
		if r.remoteBranch {
			return "abc123\trefs/heads/" + args[len(args)-1] + "\n", nil
		}
		return "", nil
	}
	if name == "gh" && len(args) >= 2 && args[0] == "pr" && args[1] == "list" {
		return r.existingPRURL + "\n", nil
	}
	if name == "gh" && len(args) >= 2 && args[0] == "pr" && args[1] == "create" {
		return r.prURL + "\n", nil
	}
	return "", nil
}

func TestBranchNameSanitizesIssueAndTitle(t *testing.T) {
	got := BranchName("Symphony/", domain.Issue{Identifier: "ABC 13", Title: "Fix: PR handoff!"})
	if got != "Symphony/abc-13-fix-pr-handoff" {
		t.Fatalf("bad branch name: %q", got)
	}
}
