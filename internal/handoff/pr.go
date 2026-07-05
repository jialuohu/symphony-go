package handoff

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/jialuohu/symphony-go/internal/domain"
)

type CommandRunner interface {
	Run(context.Context, string, string, ...string) (string, error)
}

type ExecRunner struct{}

func (ExecRunner) Run(ctx context.Context, dir, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

type GitHubPROptions struct {
	TargetRoot    string
	WorkspaceRoot string
	Include       []string
	All           bool
	Issue         domain.Issue
	BaseBranch    string
	BranchPrefix  string
	Draft         bool
	TempRoot      string
	Runner        CommandRunner
	Evidence      string
}

type GitHubPRResult struct {
	Noop         bool
	PRURL        string
	Branch       string
	CheckoutRoot string
	ChangedFiles []string
}

func PublishGitHubPR(ctx context.Context, opts GitHubPROptions) (GitHubPRResult, error) {
	runner := opts.Runner
	if runner == nil {
		runner = ExecRunner{}
	}
	base := defaultString(opts.BaseBranch, "main")
	branch := BranchName(defaultString(opts.BranchPrefix, "symphony"), opts.Issue)
	targetRoot, err := filepath.Abs(opts.TargetRoot)
	if err != nil {
		return GitHubPRResult{}, err
	}
	remote, err := runner.Run(ctx, targetRoot, "git", "config", "--get", "remote.origin.url")
	if err != nil {
		return GitHubPRResult{}, err
	}
	checkoutRoot, err := makeCheckoutRoot(opts.TempRoot)
	if err != nil {
		return GitHubPRResult{}, err
	}
	if _, err := runner.Run(ctx, "", "git", "clone", "--branch", base, "--single-branch", strings.TrimSpace(remote), checkoutRoot); err != nil {
		return GitHubPRResult{}, err
	}
	remoteBranch, err := runner.Run(ctx, checkoutRoot, "git", "ls-remote", "--heads", "origin", branch)
	if err != nil {
		return GitHubPRResult{}, err
	}
	branchExists := firstLine(remoteBranch) != ""
	checkoutArgs := []string{"checkout", "-b", branch}
	if branchExists {
		checkoutArgs = []string{"checkout", "-B", branch, "origin/" + branch}
	}
	if _, err := runner.Run(ctx, checkoutRoot, "git", checkoutArgs...); err != nil {
		return GitHubPRResult{}, err
	}
	plan, err := BuildPlan(Options{
		TargetRoot:    checkoutRoot,
		WorkspaceRoot: opts.WorkspaceRoot,
		Include:       opts.Include,
		All:           opts.All,
	})
	if err != nil {
		return GitHubPRResult{}, err
	}
	changed := changedFiles(plan)
	if len(changed) == 0 {
		if branchExists {
			title := prTitle(opts.Issue)
			body := prBody(opts.Issue, branch, changed, opts.Evidence)
			url, err := findOrCreatePullRequest(ctx, runner, checkoutRoot, base, branch, title, body, opts.Draft)
			if err != nil {
				return GitHubPRResult{}, err
			}
			return GitHubPRResult{PRURL: url, Branch: branch, CheckoutRoot: checkoutRoot, ChangedFiles: changed}, nil
		}
		return GitHubPRResult{Noop: true, Branch: branch, CheckoutRoot: checkoutRoot, ChangedFiles: changed}, nil
	}
	title := prTitle(opts.Issue)
	body := prBody(opts.Issue, branch, changed, opts.Evidence)
	if err := ApplyTo(plan, checkoutRoot); err != nil {
		return GitHubPRResult{}, err
	}
	addArgs := append([]string{"add", "--"}, changed...)
	if _, err := runner.Run(ctx, checkoutRoot, "git", addArgs...); err != nil {
		return GitHubPRResult{}, err
	}
	if _, err := runner.Run(ctx, checkoutRoot, "git", "commit", "-m", title); err != nil {
		return GitHubPRResult{}, err
	}
	if _, err := runner.Run(ctx, checkoutRoot, "git", "push", "-u", "origin", branch); err != nil {
		return GitHubPRResult{}, err
	}
	url, err := findOrCreatePullRequest(ctx, runner, checkoutRoot, base, branch, title, body, opts.Draft)
	if err != nil {
		return GitHubPRResult{}, err
	}
	return GitHubPRResult{
		PRURL:        url,
		Branch:       branch,
		CheckoutRoot: checkoutRoot,
		ChangedFiles: changed,
	}, nil
}

func findOrCreatePullRequest(ctx context.Context, runner CommandRunner, dir, base, branch, title, body string, draft bool) (string, error) {
	existingPR, err := runner.Run(ctx, dir, "gh", "pr", "list", "--head", branch, "--state", "open", "--json", "url", "--jq", `.[0].url // ""`)
	if err != nil {
		return "", err
	}
	if url := firstLine(existingPR); url != "" {
		return url, nil
	}
	return createPullRequest(ctx, runner, dir, base, branch, title, body, draft)
}

func createPullRequest(ctx context.Context, runner CommandRunner, dir, base, branch, title, body string, draft bool) (string, error) {
	args := []string{"pr", "create", "--base", base, "--head", branch, "--title", title, "--body", body}
	if draft {
		args = append(args, "--draft")
	}
	out, err := runner.Run(ctx, dir, "gh", args...)
	if err != nil {
		return "", err
	}
	return firstLine(out), nil
}

func BranchName(prefix string, issue domain.Issue) string {
	prefix = strings.TrimSuffix(strings.TrimSpace(prefix), "/")
	if prefix == "" {
		prefix = "symphony"
	}
	parts := []string{slug(issue.Identifier), slug(issue.Title)}
	suffix := strings.Trim(strings.Join(nonEmpty(parts), "-"), "-")
	if suffix == "" {
		suffix = "worker-output"
	}
	return prefix + "/" + suffix
}

func changedFiles(plan Plan) []string {
	out := make([]string, len(plan.Changes))
	for i, change := range plan.Changes {
		out[i] = change.RelPath
	}
	return out
}

func makeCheckoutRoot(tempRoot string) (string, error) {
	if tempRoot == "" {
		return os.MkdirTemp("", "symphony-pr-*")
	}
	if err := os.MkdirAll(tempRoot, 0o755); err != nil {
		return "", err
	}
	return os.MkdirTemp(tempRoot, "checkout-*")
}

func prTitle(issue domain.Issue) string {
	title := strings.TrimSpace(issue.Title)
	if title == "" {
		title = "worker output"
	}
	if issue.Identifier == "" {
		return title
	}
	return issue.Identifier + ": " + title
}

func prBody(issue domain.Issue, branch string, changed []string, evidence string) string {
	var b strings.Builder
	if issue.URL != "" {
		b.WriteString("Linear issue: " + issue.URL + "\n\n")
	}
	b.WriteString("Branch: `" + branch + "`\n\n")
	b.WriteString("Changed files:\n")
	for _, file := range changed {
		b.WriteString("- `" + file + "`\n")
	}
	if strings.TrimSpace(evidence) != "" {
		b.WriteString("\nTest evidence:\n")
		b.WriteString(strings.TrimSpace(evidence) + "\n")
	}
	return b.String()
}

var slugPattern = regexp.MustCompile(`[^a-z0-9]+`)

func slug(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	value = slugPattern.ReplaceAllString(value, "-")
	return strings.Trim(value, "-")
}

func nonEmpty(values []string) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		if value != "" {
			out = append(out, value)
		}
	}
	return out
}

func defaultString(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

func firstLine(value string) string {
	value = strings.TrimSpace(value)
	if idx := strings.IndexByte(value, '\n'); idx >= 0 {
		return strings.TrimSpace(value[:idx])
	}
	return value
}
