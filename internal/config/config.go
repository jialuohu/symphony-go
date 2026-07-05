package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jialuohu/symphony-go/internal/domain"
)

type ServiceConfig struct {
	Tracker   TrackerConfig
	Polling   PollingConfig
	Workspace WorkspaceConfig
	Hooks     HooksConfig
	Agent     AgentConfig
	Codex     CodexConfig
	Server    ServerConfig
	Worker    WorkerConfig
	Handoff   HandoffConfig
}

type TrackerConfig struct {
	Kind           string
	Endpoint       string
	APIKey         string
	ProjectSlug    string
	TeamKey        string
	RequiredLabels []string
	ActiveStates   []string
	TerminalStates []string
	MemoryIssues   []domain.Issue
}

type PollingConfig struct {
	Interval time.Duration
}

type WorkspaceConfig struct {
	Root string
}

type HooksConfig struct {
	AfterCreate  string
	BeforeRun    string
	AfterRun     string
	BeforeRemove string
	Timeout      time.Duration
}

type AgentConfig struct {
	MaxConcurrentAgents        int
	MaxTurns                   int
	MaxRetryBackoff            time.Duration
	MaxConcurrentAgentsByState map[string]int
}

type CodexConfig struct {
	Command           string
	ApprovalPolicy    any
	ThreadSandbox     string
	TurnSandboxPolicy map[string]any
	TurnTimeout       time.Duration
	ReadTimeout       time.Duration
	StallTimeout      time.Duration
}

type ServerConfig struct {
	Port int
}

type WorkerConfig struct {
	SSHHosts                   []string
	MaxConcurrentAgentsPerHost int
}

type HandoffConfig struct {
	Mode       string
	TargetRoot string
	Include    []string
	All        bool
	GitHub     GitHubHandoffConfig
	Linear     LinearHandoffConfig
}

type GitHubHandoffConfig struct {
	BaseBranch   string
	BranchPrefix string
	Draft        bool
}

type LinearHandoffConfig struct {
	ReviewState string
}

func Resolve(raw map[string]any, workflowPath string) (ServiceConfig, error) {
	cfg := defaults(workflowPath)
	tracker := asMap(raw["tracker"])
	if v := asString(tracker["kind"]); v != "" {
		cfg.Tracker.Kind = strings.ToLower(v)
	}
	if cfg.Tracker.Kind == "" {
		cfg.Tracker.Kind = "linear"
	}
	if cfg.Tracker.Kind != "linear" && cfg.Tracker.Kind != "memory" {
		return ServiceConfig{}, fmt.Errorf("unsupported_tracker_kind: %s", cfg.Tracker.Kind)
	}
	if v := asString(tracker["endpoint"]); v != "" {
		cfg.Tracker.Endpoint = v
	}
	if v := asString(tracker["api_key"]); v != "" {
		cfg.Tracker.APIKey = resolveEnv(v)
	} else {
		cfg.Tracker.APIKey = os.Getenv("LINEAR_API_KEY")
	}
	if v := asString(tracker["project_slug"]); v != "" {
		cfg.Tracker.ProjectSlug = v
	}
	if v := asString(tracker["team_key"]); v != "" {
		cfg.Tracker.TeamKey = strings.TrimSpace(v)
	}
	if labels := asStringSlice(tracker["required_labels"]); labels != nil {
		cfg.Tracker.RequiredLabels = normalizeStrings(labels)
	}
	if states := asStringSlice(tracker["active_states"]); states != nil {
		cfg.Tracker.ActiveStates = states
	}
	if states := asStringSlice(tracker["terminal_states"]); states != nil {
		cfg.Tracker.TerminalStates = states
	}
	if issues := asIssueSlice(tracker["issues"]); issues != nil {
		cfg.Tracker.MemoryIssues = issues
	}

	polling := asMap(raw["polling"])
	if ms := asInt(polling["interval_ms"]); ms > 0 {
		cfg.Polling.Interval = time.Duration(ms) * time.Millisecond
	}

	workspace := asMap(raw["workspace"])
	if root := asString(workspace["root"]); root != "" {
		cfg.Workspace.Root = resolvePath(resolveEnv(root), filepath.Dir(workflowPath))
	}

	hooks := asMap(raw["hooks"])
	cfg.Hooks.AfterCreate = asString(hooks["after_create"])
	cfg.Hooks.BeforeRun = asString(hooks["before_run"])
	cfg.Hooks.AfterRun = asString(hooks["after_run"])
	cfg.Hooks.BeforeRemove = asString(hooks["before_remove"])
	if ms := asInt(hooks["timeout_ms"]); ms > 0 {
		cfg.Hooks.Timeout = time.Duration(ms) * time.Millisecond
	}

	agent := asMap(raw["agent"])
	if v := asInt(agent["max_concurrent_agents"]); v > 0 {
		cfg.Agent.MaxConcurrentAgents = v
	}
	if v := asInt(agent["max_turns"]); v > 0 {
		cfg.Agent.MaxTurns = v
	}
	if v := asInt(agent["max_retry_backoff_ms"]); v > 0 {
		cfg.Agent.MaxRetryBackoff = time.Duration(v) * time.Millisecond
	}
	if byState := asMap(agent["max_concurrent_agents_by_state"]); byState != nil {
		cfg.Agent.MaxConcurrentAgentsByState = map[string]int{}
		for k, v := range byState {
			if n := asInt(v); n > 0 {
				cfg.Agent.MaxConcurrentAgentsByState[strings.ToLower(strings.TrimSpace(k))] = n
			}
		}
	}

	codex := asMap(raw["codex"])
	if v := asString(codex["command"]); v != "" {
		cfg.Codex.Command = v
	}
	if v, ok := codex["approval_policy"]; ok {
		cfg.Codex.ApprovalPolicy = v
	}
	if v := asString(codex["thread_sandbox"]); v != "" {
		cfg.Codex.ThreadSandbox = v
	}
	if v := asMap(codex["turn_sandbox_policy"]); v != nil {
		cfg.Codex.TurnSandboxPolicy = v
	}
	if ms := asInt(codex["turn_timeout_ms"]); ms > 0 {
		cfg.Codex.TurnTimeout = time.Duration(ms) * time.Millisecond
	}
	if ms := asInt(codex["read_timeout_ms"]); ms > 0 {
		cfg.Codex.ReadTimeout = time.Duration(ms) * time.Millisecond
	}
	if ms := asInt(codex["stall_timeout_ms"]); ms != 0 {
		cfg.Codex.StallTimeout = time.Duration(ms) * time.Millisecond
	}

	server := asMap(raw["server"])
	if port := asInt(server["port"]); port >= 0 {
		cfg.Server.Port = port
	}

	worker := asMap(raw["worker"])
	if hosts := asStringSlice(worker["ssh_hosts"]); hosts != nil {
		cfg.Worker.SSHHosts = hosts
	}
	if n := asInt(worker["max_concurrent_agents_per_host"]); n > 0 {
		cfg.Worker.MaxConcurrentAgentsPerHost = n
	}

	handoff := asMap(raw["handoff"])
	if v := asString(handoff["mode"]); v != "" {
		cfg.Handoff.Mode = strings.ToLower(strings.TrimSpace(v))
	}
	if cfg.Handoff.Mode != "manual" && cfg.Handoff.Mode != "github_pr" {
		return ServiceConfig{}, fmt.Errorf("unsupported_handoff_mode: %s", cfg.Handoff.Mode)
	}
	targetRootConfigured := false
	if root := asString(handoff["target_root"]); root != "" {
		targetRootConfigured = true
		cfg.Handoff.TargetRoot = resolvePath(resolveEnv(root), filepath.Dir(workflowPath))
	}
	if includes := asStringSlice(handoff["include"]); includes != nil {
		cfg.Handoff.Include = includes
	}
	if all, ok := asBool(handoff["all"]); ok {
		cfg.Handoff.All = all
	}
	github := asMap(handoff["github"])
	if v := asString(github["base_branch"]); v != "" {
		cfg.Handoff.GitHub.BaseBranch = v
	}
	if v := asString(github["branch_prefix"]); v != "" {
		cfg.Handoff.GitHub.BranchPrefix = v
	}
	if draft, ok := asBool(github["draft"]); ok {
		cfg.Handoff.GitHub.Draft = draft
	}
	linear := asMap(handoff["linear"])
	if v := asString(linear["review_state"]); v != "" {
		cfg.Handoff.Linear.ReviewState = v
	}
	if cfg.Handoff.Mode == "github_pr" && !cfg.Handoff.All && len(cfg.Handoff.Include) == 0 {
		return ServiceConfig{}, fmt.Errorf("handoff_selection_required: pass handoff.include or handoff.all")
	}
	if cfg.Handoff.Mode == "github_pr" && !targetRootConfigured {
		return ServiceConfig{}, fmt.Errorf("handoff_target_root_required: set handoff.target_root")
	}
	return cfg, nil
}

func defaults(workflowPath string) ServiceConfig {
	workspaceRoot := filepath.Join(os.TempDir(), "symphony_workspaces")
	return ServiceConfig{
		Tracker: TrackerConfig{
			Kind:           "linear",
			Endpoint:       "https://api.linear.app/graphql",
			ActiveStates:   []string{"Todo", "In Progress"},
			TerminalStates: []string{"Closed", "Cancelled", "Canceled", "Duplicate", "Done"},
		},
		Polling:   PollingConfig{Interval: 30 * time.Second},
		Workspace: WorkspaceConfig{Root: resolvePath(workspaceRoot, filepath.Dir(workflowPath))},
		Hooks:     HooksConfig{Timeout: 60 * time.Second},
		Agent: AgentConfig{
			MaxConcurrentAgents:        10,
			MaxTurns:                   20,
			MaxRetryBackoff:            5 * time.Minute,
			MaxConcurrentAgentsByState: map[string]int{},
		},
		Codex: CodexConfig{
			Command:        "codex app-server",
			ApprovalPolicy: "never",
			ThreadSandbox:  "workspace-write",
			TurnSandboxPolicy: map[string]any{
				"type":          "workspaceWrite",
				"networkAccess": true,
			},
			TurnTimeout:  1 * time.Hour,
			ReadTimeout:  5 * time.Second,
			StallTimeout: 5 * time.Minute,
		},
		Worker: WorkerConfig{MaxConcurrentAgentsPerHost: 1},
		Handoff: HandoffConfig{
			Mode:       "manual",
			TargetRoot: ".",
			GitHub: GitHubHandoffConfig{
				BaseBranch:   "main",
				BranchPrefix: "symphony",
				Draft:        true,
			},
			Linear: LinearHandoffConfig{ReviewState: "In Review"},
		},
	}
}

func resolveEnv(value string) string {
	if strings.HasPrefix(value, "$") && len(value) > 1 {
		return os.Getenv(strings.TrimPrefix(value, "$"))
	}
	return value
}

func resolvePath(value, base string) string {
	if strings.HasPrefix(value, "~") {
		home, err := os.UserHomeDir()
		if err == nil {
			value = filepath.Join(home, strings.TrimPrefix(value, "~"))
		}
	}
	if !filepath.IsAbs(value) {
		value = filepath.Join(base, value)
	}
	return filepath.Clean(value)
}

func asMap(value any) map[string]any {
	switch typed := value.(type) {
	case map[string]any:
		return typed
	case nil:
		return nil
	default:
		return nil
	}
}

func asString(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	default:
		return ""
	}
}

func asInt(value any) int {
	switch typed := value.(type) {
	case int:
		return typed
	case int64:
		return int(typed)
	case float64:
		return int(typed)
	case string:
		n, _ := strconv.Atoi(typed)
		return n
	default:
		return 0
	}
}

func asBool(value any) (bool, bool) {
	switch typed := value.(type) {
	case bool:
		return typed, true
	case string:
		switch strings.ToLower(strings.TrimSpace(typed)) {
		case "true":
			return true, true
		case "false":
			return false, true
		default:
			return false, false
		}
	default:
		return false, false
	}
}

func asStringSlice(value any) []string {
	switch typed := value.(type) {
	case []string:
		return typed
	case []any:
		out := []string{}
		for _, item := range typed {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func asIssueSlice(value any) []domain.Issue {
	items, ok := value.([]any)
	if !ok {
		return nil
	}
	issues := make([]domain.Issue, 0, len(items))
	for i, item := range items {
		m := asMap(item)
		if m == nil {
			continue
		}
		id := asString(m["id"])
		identifier := asString(m["identifier"])
		if id == "" {
			id = identifier
		}
		if id == "" {
			id = fmt.Sprintf("memory-%d", i+1)
		}
		if identifier == "" {
			identifier = id
		}
		issue := domain.Issue{
			ID:          id,
			Identifier:  identifier,
			Title:       asString(m["title"]),
			Description: asString(m["description"]),
			State:       asString(m["state"]),
			BranchName:  asString(m["branch_name"]),
			URL:         asString(m["url"]),
			Labels:      normalizeStrings(asStringSlice(m["labels"])),
			BlockedBy:   asBlockers(m["blocked_by"]),
		}
		if priority, ok := optionalInt(m["priority"]); ok {
			issue.Priority = &priority
		}
		issue.CreatedAt = optionalTime(m["created_at"])
		issue.UpdatedAt = optionalTime(m["updated_at"])
		issues = append(issues, issue)
	}
	return issues
}

func asBlockers(value any) []domain.BlockerRef {
	items, ok := value.([]any)
	if !ok {
		return nil
	}
	blockers := make([]domain.BlockerRef, 0, len(items))
	for _, item := range items {
		m := asMap(item)
		if m == nil {
			continue
		}
		id := asString(m["id"])
		identifier := asString(m["identifier"])
		if id == "" {
			id = identifier
		}
		blockers = append(blockers, domain.BlockerRef{
			ID:         id,
			Identifier: identifier,
			State:      asString(m["state"]),
		})
	}
	return blockers
}

func optionalInt(value any) (int, bool) {
	switch typed := value.(type) {
	case int:
		return typed, true
	case int64:
		return int(typed), true
	case float64:
		return int(typed), true
	case string:
		n, err := strconv.Atoi(typed)
		return n, err == nil
	default:
		return 0, false
	}
}

func optionalTime(value any) *time.Time {
	text := strings.TrimSpace(asString(value))
	if text == "" {
		return nil
	}
	if parsed, err := time.Parse(time.RFC3339, text); err == nil {
		return &parsed
	}
	if parsed, err := time.Parse("2006-01-02", text); err == nil {
		return &parsed
	}
	return nil
}

func normalizeStrings(values []string) []string {
	out := make([]string, 0, len(values))
	for _, v := range values {
		trimmed := strings.ToLower(strings.TrimSpace(v))
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}
