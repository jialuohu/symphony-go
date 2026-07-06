package service

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/jialuohu/symphony-go/internal/config"
	"github.com/jialuohu/symphony-go/internal/domain"
	"github.com/jialuohu/symphony-go/internal/handoff"
	"github.com/jialuohu/symphony-go/internal/mcpserver"
	"github.com/jialuohu/symphony-go/internal/tracker"
)

func runMCP(args []string) int {
	fs := flag.NewFlagSet("symphony mcp", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "symphony mcp does not accept positional arguments")
		return 2
	}
	if err := newMCPServer().Serve(os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

func newMCPServer() *mcpserver.Server {
	return mcpserver.New(mcpserver.ServerInfo{Name: "symphony-go", Version: "0.1.0"}, []mcpserver.Tool{
		{
			Name:        "symphony_create_issue",
			Description: "Create or dry-run one Symphony-ready Linear issue from a workflow. Defaults to dry_run=true; live creation requires dry_run=false and confirm=true.",
			InputSchema: objectSchema(map[string]any{
				"workflow":         stringSchema("Workflow file path. Defaults to WORKFLOW.md."),
				"title":            stringSchema("Linear issue title."),
				"description":      stringSchema("Optional issue description."),
				"description_file": stringSchema("Optional file containing the issue description."),
				"acceptance":       arraySchema(stringSchema("Acceptance criterion.")),
				"verify":           stringSchema("Verification command for the issue."),
				"state":            stringSchema("Initial Linear state. Defaults to first active state."),
				"labels":           arraySchema(stringSchema("Extra Linear label.")),
				"team_key":         stringSchema("Linear team key override."),
				"dry_run":          boolSchema("Print payload without creating. Defaults to true."),
				"confirm":          boolSchema("Required with dry_run=false for live creation."),
			}, []string{"title"}),
			Handler: mcpCreateIssue,
		},
		{
			Name:        "symphony_create_issue_batch",
			Description: "Create or dry-run several Symphony-ready Linear issues from a workflow. Defaults to dry_run=true; live creation requires dry_run=false and confirm=true.",
			InputSchema: objectSchema(map[string]any{
				"workflow": stringSchema("Workflow file path. Defaults to WORKFLOW.md."),
				"issues": map[string]any{
					"type":        "array",
					"description": "Issue payloads using title, description, acceptance, verify, state, labels, and team_key.",
					"items":       map[string]any{"type": "object"},
				},
				"dry_run": boolSchema("Print payloads without creating. Defaults to true."),
				"confirm": boolSchema("Required with dry_run=false for live creation."),
			}, []string{"issues"}),
			Handler: mcpCreateIssueBatch,
		},
		{
			Name:        "symphony_workflow_init",
			Description: "Create or dry-run a project-specific Symphony WORKFLOW.md. Defaults to dry_run=true; live file writes require dry_run=false and confirm=true.",
			InputSchema: objectSchema(map[string]any{
				"target_root":  stringSchema("Repository root to copy into worker workspaces."),
				"output":       stringSchema("Workflow file path to write."),
				"project_slug": stringSchema("Linear project slug."),
				"team_key":     stringSchema("Linear team key. Defaults to ABC."),
				"port":         numberSchema("Loopback HTTP observability port. Defaults to 4000."),
				"concurrency":  numberSchema("Global and per-active-state worker concurrency. Defaults to 4."),
				"dry_run":      boolSchema("Render workflow without writing. Defaults to true."),
				"confirm":      boolSchema("Required with dry_run=false for live file writes."),
			}, []string{"target_root", "output", "project_slug"}),
			Handler: mcpWorkflowInit,
		},
		{
			Name:        "symphony_state",
			Description: "Read the running Symphony daemon state API, or one issue row by identifier.",
			InputSchema: objectSchema(map[string]any{
				"base_url":         stringSchema("Daemon base URL. Defaults to SYMPHONY_BASE_URL or http://127.0.0.1:4000."),
				"issue_identifier": stringSchema("Optional issue identifier such as ABC-24."),
			}, nil),
			Handler: mcpState,
		},
		{
			Name:        "symphony_refresh",
			Description: "Trigger one Symphony daemon refresh tick through the HTTP API.",
			InputSchema: objectSchema(map[string]any{
				"base_url": stringSchema("Daemon base URL. Defaults to SYMPHONY_BASE_URL or http://127.0.0.1:4000."),
			}, nil),
			Handler: mcpRefresh,
		},
		{
			Name:        "symphony_handoff_summary",
			Description: "Summarize selected worker workspace changes for manual review before applying handoff.",
			InputSchema: objectSchema(map[string]any{
				"workspace":     stringSchema("Worker workspace path."),
				"target":        stringSchema("Target repository path. Defaults to current directory."),
				"include":       arraySchema(stringSchema("Relative file or glob to include.")),
				"all":           boolSchema("Include all changed or added files."),
				"include_patch": boolSchema("Include git-style text patch in the result."),
			}, []string{"workspace"}),
			Handler: mcpHandoffSummary,
		},
		{
			Name:        "symphony_add_linear_comment",
			Description: "Add or dry-run a Linear comment for a Symphony issue. Defaults to dry_run=true; live mutation requires dry_run=false and confirm=true.",
			InputSchema: objectSchema(map[string]any{
				"workflow": stringSchema("Workflow file path. Defaults to WORKFLOW.md."),
				"issue":    stringSchema("Linear issue UUID or key such as ABC-27."),
				"body":     stringSchema("Comment body to add to Linear."),
				"dry_run":  boolSchema("Print payload without mutating Linear. Defaults to true."),
				"confirm":  boolSchema("Required with dry_run=false for live mutation."),
			}, []string{"issue", "body"}),
			Handler: mcpAddLinearComment,
		},
		{
			Name:        "symphony_move_linear_issue",
			Description: "Move or dry-run a Linear issue state transition for a Symphony issue. Defaults to dry_run=true; live mutation requires dry_run=false and confirm=true.",
			InputSchema: objectSchema(map[string]any{
				"workflow": stringSchema("Workflow file path. Defaults to WORKFLOW.md."),
				"issue":    stringSchema("Linear issue UUID or key such as ABC-27."),
				"state":    stringSchema("Target Linear state name, for example Done."),
				"dry_run":  boolSchema("Print payload without mutating Linear. Defaults to true."),
				"confirm":  boolSchema("Required with dry_run=false for live mutation."),
			}, []string{"issue", "state"}),
			Handler: mcpMoveLinearIssue,
		},
	})
}

func mcpCreateIssue(args map[string]any) (any, error) {
	workflowPath := stringArg(args, "workflow", "WORKFLOW.md")
	cfg, err := loadConfig(workflowPath)
	if err != nil {
		return nil, err
	}
	input, err := buildIssueCreateInput(cfg, mcpIssueFlags(args))
	if err != nil {
		return nil, err
	}
	dryRun := boolArg(args, "dry_run", true)
	if dryRun {
		return map[string]any{"dry_run": true, "payload": issueCreatePayload(cfg, input)}, nil
	}
	if !boolArg(args, "confirm", false) {
		return map[string]any{"dry_run": false, "error": "confirm_required"}, nil
	}
	issue, err := createIssue(context.Background(), cfg, input)
	if err != nil {
		return nil, err
	}
	return map[string]any{"dry_run": false, "issue": issue}, nil
}

func mcpCreateIssueBatch(args map[string]any) (any, error) {
	workflowPath := stringArg(args, "workflow", "WORKFLOW.md")
	cfg, err := loadConfig(workflowPath)
	if err != nil {
		return nil, err
	}
	items, ok := args["issues"].([]any)
	if !ok || len(items) == 0 {
		return nil, fmt.Errorf("missing issues")
	}
	inputs := make([]tracker.IssueCreateInput, 0, len(items))
	payloads := make([]map[string]any, 0, len(items))
	for i, raw := range items {
		item, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("issues[%d]_not_object", i)
		}
		input, err := buildIssueCreateInput(cfg, mcpIssueFlags(item))
		if err != nil {
			return nil, fmt.Errorf("issues[%d]: %w", i, err)
		}
		inputs = append(inputs, input)
		payloads = append(payloads, issueCreatePayload(cfg, input))
	}
	dryRun := boolArg(args, "dry_run", true)
	if dryRun {
		return map[string]any{"dry_run": true, "count": len(payloads), "payloads": payloads}, nil
	}
	if !boolArg(args, "confirm", false) {
		return map[string]any{"dry_run": false, "error": "confirm_required", "count": len(payloads), "payloads": payloads}, nil
	}
	created := make([]domain.Issue, 0, len(inputs))
	for _, input := range inputs {
		issue, err := createIssue(context.Background(), cfg, input)
		if err != nil {
			return nil, err
		}
		created = append(created, issue)
	}
	return map[string]any{"dry_run": false, "count": len(created), "issues": created}, nil
}

func mcpWorkflowInit(args map[string]any) (any, error) {
	opts := workflowInitOptions{
		TargetRoot:  stringArg(args, "target_root", ""),
		Output:      stringArg(args, "output", ""),
		ProjectSlug: stringArg(args, "project_slug", ""),
		TeamKey:     stringArg(args, "team_key", "ABC"),
		Port:        intArg(args, "port", 4000),
		Concurrency: intArg(args, "concurrency", defaultWorkflowConcurrency),
	}
	workflowText, err := renderWorkflowInit(opts)
	if err != nil {
		return map[string]any{"dry_run": boolArg(args, "dry_run", true), "error": workflowInitErrorCode(err)}, nil
	}
	normalizedTargetRoot, normalizedOutput, _, _, _, _, err := normalizeWorkflowInitOptions(opts)
	if err != nil {
		return map[string]any{"dry_run": boolArg(args, "dry_run", true), "error": workflowInitErrorCode(err)}, nil
	}
	dryRun := boolArg(args, "dry_run", true)
	if dryRun {
		return map[string]any{
			"dry_run":      true,
			"target_root":  normalizedTargetRoot,
			"output":       normalizedOutput,
			"workflow":     workflowText,
			"project_slug": opts.ProjectSlug,
			"team_key":     firstNonEmptyString(opts.TeamKey, "ABC"),
			"port":         opts.Port,
			"concurrency":  opts.Concurrency,
		}, nil
	}
	if !boolArg(args, "confirm", false) {
		return map[string]any{"dry_run": false, "error": "confirm_required", "target_root": normalizedTargetRoot, "output": normalizedOutput}, nil
	}
	if err := writeWorkflowInit(normalizedOutput, workflowText); err != nil {
		return nil, err
	}
	return map[string]any{
		"dry_run":      false,
		"written":      true,
		"target_root":  normalizedTargetRoot,
		"output":       normalizedOutput,
		"project_slug": opts.ProjectSlug,
		"team_key":     firstNonEmptyString(opts.TeamKey, "ABC"),
		"port":         opts.Port,
		"concurrency":  opts.Concurrency,
	}, nil
}

func workflowInitErrorCode(err error) string {
	text := err.Error()
	if i := strings.Index(text, ":"); i >= 0 {
		return strings.TrimSpace(text[:i])
	}
	return text
}

func mcpIssueFlags(args map[string]any) issueCreateFlags {
	return issueCreateFlags{
		Title:           stringArg(args, "title", ""),
		Description:     stringArg(args, "description", ""),
		DescriptionFile: stringArg(args, "description_file", ""),
		Acceptance:      stringSliceArg(args, "acceptance"),
		Verify:          stringArg(args, "verify", ""),
		State:           stringArg(args, "state", ""),
		Labels:          stringSliceArg(args, "labels"),
		TeamKey:         stringArg(args, "team_key", ""),
	}
}

func createIssue(ctx context.Context, cfg config.ServiceConfig, input tracker.IssueCreateInput) (domain.Issue, error) {
	trackerClient, _, _, err := buildTracker(cfg)
	if err != nil {
		return domain.Issue{}, err
	}
	creator, ok := trackerClient.(tracker.IssueCreator)
	if !ok {
		return domain.Issue{}, fmt.Errorf("tracker_does_not_support_issue_create: %s", cfg.Tracker.Kind)
	}
	return creator.CreateIssue(ctx, input)
}

func issueCreatePayload(cfg config.ServiceConfig, input tracker.IssueCreateInput) map[string]any {
	return map[string]any{
		"title":        input.Title,
		"description":  input.Description,
		"state":        input.State,
		"labels":       input.Labels,
		"team_key":     input.TeamKey,
		"project_slug": cfg.Tracker.ProjectSlug,
	}
}

func mcpState(args map[string]any) (any, error) {
	baseURL := symphonyBaseURL(args)
	path := "/api/v1/state"
	if issueID := strings.TrimSpace(stringArg(args, "issue_identifier", "")); issueID != "" {
		path = "/api/v1/" + url.PathEscape(issueID)
	}
	return fetchJSON(http.MethodGet, baseURL+path)
}

func mcpRefresh(args map[string]any) (any, error) {
	baseURL := symphonyBaseURL(args)
	return fetchJSON(http.MethodPost, baseURL+"/api/v1/refresh")
}

func mcpHandoffSummary(args map[string]any) (any, error) {
	workspaceRoot := strings.TrimSpace(stringArg(args, "workspace", ""))
	if workspaceRoot == "" {
		return nil, fmt.Errorf("missing workspace")
	}
	targetRoot := stringArg(args, "target", ".")
	plan, err := handoff.BuildPlan(handoff.Options{
		TargetRoot:    targetRoot,
		WorkspaceRoot: workspaceRoot,
		Include:       stringSliceArg(args, "include"),
		All:           boolArg(args, "all", false),
	})
	if err != nil {
		return nil, err
	}
	changes := make([]map[string]any, 0, len(plan.Changes))
	for _, change := range plan.Changes {
		changes = append(changes, map[string]any{
			"path":           change.RelPath,
			"type":           change.Type,
			"target_path":    change.TargetPath,
			"workspace_path": change.WorkspacePath,
		})
	}
	result := map[string]any{"change_count": len(changes), "changes": changes}
	if boolArg(args, "include_patch", false) {
		result["patch"] = plan.Patch()
	}
	return result, nil
}

func mcpAddLinearComment(args map[string]any) (any, error) {
	issueRef := strings.TrimSpace(stringArg(args, "issue", ""))
	body := strings.TrimSpace(stringArg(args, "body", ""))
	if issueRef == "" {
		return nil, fmt.Errorf("missing issue")
	}
	if body == "" {
		return nil, fmt.Errorf("missing body")
	}
	dryRun := boolArg(args, "dry_run", true)
	if dryRun {
		return map[string]any{"dry_run": true, "issue": issueRef, "body": body}, nil
	}
	if !boolArg(args, "confirm", false) {
		return map[string]any{"dry_run": false, "error": "confirm_required", "issue": issueRef, "body": body}, nil
	}
	resolver, writer, err := linearCloseoutClients(stringArg(args, "workflow", "WORKFLOW.md"))
	if err != nil {
		return nil, err
	}
	issue, err := resolver.ResolveIssue(context.Background(), issueRef)
	if err != nil {
		return nil, err
	}
	if err := writer.AddComment(context.Background(), issue.ID, body); err != nil {
		return nil, err
	}
	return map[string]any{"dry_run": false, "commented": true, "issue": issue}, nil
}

func mcpMoveLinearIssue(args map[string]any) (any, error) {
	issueRef := strings.TrimSpace(stringArg(args, "issue", ""))
	state := strings.TrimSpace(stringArg(args, "state", ""))
	if issueRef == "" {
		return nil, fmt.Errorf("missing issue")
	}
	if state == "" {
		return nil, fmt.Errorf("missing state")
	}
	dryRun := boolArg(args, "dry_run", true)
	if dryRun {
		return map[string]any{"dry_run": true, "issue": issueRef, "state": state}, nil
	}
	if !boolArg(args, "confirm", false) {
		return map[string]any{"dry_run": false, "error": "confirm_required", "issue": issueRef, "state": state}, nil
	}
	resolver, writer, err := linearCloseoutClients(stringArg(args, "workflow", "WORKFLOW.md"))
	if err != nil {
		return nil, err
	}
	issue, err := resolver.ResolveIssue(context.Background(), issueRef)
	if err != nil {
		return nil, err
	}
	if err := writer.MoveIssueToState(context.Background(), issue.ID, state); err != nil {
		return nil, err
	}
	return map[string]any{"dry_run": false, "moved": true, "issue": issue, "state": state}, nil
}

func linearCloseoutClients(workflowPath string) (tracker.IssueResolver, tracker.Writer, error) {
	cfg, err := loadConfig(workflowPath)
	if err != nil {
		return nil, nil, err
	}
	trackerClient, _, writer, err := buildTracker(cfg)
	if err != nil {
		return nil, nil, err
	}
	resolver, ok := trackerClient.(tracker.IssueResolver)
	if !ok {
		return nil, nil, fmt.Errorf("tracker_does_not_support_issue_resolve: %s", cfg.Tracker.Kind)
	}
	if writer == nil {
		return nil, nil, fmt.Errorf("tracker_does_not_support_linear_closeout: %s", cfg.Tracker.Kind)
	}
	return resolver, writer, nil
}

func symphonyBaseURL(args map[string]any) string {
	if value := strings.TrimRight(strings.TrimSpace(stringArg(args, "base_url", "")), "/"); value != "" {
		return value
	}
	if value := strings.TrimRight(strings.TrimSpace(os.Getenv("SYMPHONY_BASE_URL")), "/"); value != "" {
		return value
	}
	return "http://127.0.0.1:4000"
}

func fetchJSON(method, endpoint string) (any, error) {
	req, err := http.NewRequest(method, endpoint, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("symphony_api_status: %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var value any
	if err := json.Unmarshal(body, &value); err != nil {
		return nil, fmt.Errorf("decode_symphony_api_response: %w", err)
	}
	return value, nil
}

func stringArg(args map[string]any, key, fallback string) string {
	value, ok := args[key].(string)
	if !ok {
		return fallback
	}
	return value
}

func boolArg(args map[string]any, key string, fallback bool) bool {
	value, ok := args[key].(bool)
	if !ok {
		return fallback
	}
	return value
}

func intArg(args map[string]any, key string, fallback int) int {
	value, ok := args[key]
	if !ok {
		return fallback
	}
	switch n := value.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	case json.Number:
		parsed, err := n.Int64()
		if err == nil {
			return int(parsed)
		}
	}
	return fallback
}

func numberSchema(description string) map[string]any {
	return map[string]any{"type": "number", "description": description}
}

func stringSliceArg(args map[string]any, key string) []string {
	raw, ok := args[key]
	if !ok || raw == nil {
		return nil
	}
	switch values := raw.(type) {
	case []string:
		return values
	case []any:
		out := make([]string, 0, len(values))
		for _, value := range values {
			if text, ok := value.(string); ok {
				out = append(out, text)
			}
		}
		return out
	default:
		return nil
	}
}

func objectSchema(properties map[string]any, required []string) map[string]any {
	schema := map[string]any{
		"type":                 "object",
		"properties":           properties,
		"additionalProperties": false,
	}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

func stringSchema(description string) map[string]any {
	return map[string]any{"type": "string", "description": description}
}

func boolSchema(description string) map[string]any {
	return map[string]any{"type": "boolean", "description": description}
}

func arraySchema(items map[string]any) map[string]any {
	return map[string]any{"type": "array", "items": items}
}
