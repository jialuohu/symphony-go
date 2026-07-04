package workflow

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"text/template"

	"github.com/jialuohu/symphony-go/internal/domain"
	"gopkg.in/yaml.v3"
)

type IssueView struct {
	ID          string
	Identifier  string
	Title       string
	Description string
	Priority    *int
	State       string
	BranchName  string
	URL         string
	Labels      []string
	BlockedBy   []domain.BlockerRef
}

func Load(path string) (domain.WorkflowDefinition, error) {
	body, err := os.ReadFile(path)
	if err != nil {
		return domain.WorkflowDefinition{}, fmt.Errorf("missing_workflow_file: %w", err)
	}
	return Parse(body)
}

func Parse(body []byte) (domain.WorkflowDefinition, error) {
	text := string(body)
	if !strings.HasPrefix(text, "---") {
		return domain.WorkflowDefinition{Config: map[string]any{}, PromptTemplate: strings.TrimSpace(text)}, nil
	}

	lines := strings.Split(text, "\n")
	end := -1
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "---" {
			end = i
			break
		}
	}
	if end == -1 {
		return domain.WorkflowDefinition{}, fmt.Errorf("invalid_workflow_yaml: missing closing front matter")
	}

	rawYAML := strings.Join(lines[1:end], "\n")
	cfg := map[string]any{}
	if strings.TrimSpace(rawYAML) != "" {
		var decoded any
		if err := yaml.Unmarshal([]byte(rawYAML), &decoded); err != nil {
			return domain.WorkflowDefinition{}, fmt.Errorf("invalid_workflow_yaml: %w", err)
		}
		normalized, ok := normalizeMap(decoded).(map[string]any)
		if !ok {
			return domain.WorkflowDefinition{}, fmt.Errorf("invalid_workflow_yaml: front matter must be a map")
		}
		cfg = normalized
	}

	prompt := strings.TrimSpace(strings.Join(lines[end+1:], "\n"))
	return domain.WorkflowDefinition{Config: cfg, PromptTemplate: prompt}, nil
}

func Render(tmpl string, issue IssueView, attempt int) (string, error) {
	goTemplate := strings.NewReplacer(
		"{{ issue.", "{{ .Issue.",
		"{{issue.", "{{.Issue.",
		"{{ attempt }}", "{{ .Attempt }}",
		"{{attempt}}", "{{.Attempt}}",
	).Replace(tmpl)

	parsed, err := template.New("workflow").Option("missingkey=error").Parse(goTemplate)
	if err != nil {
		return "", fmt.Errorf("invalid_prompt_template: %w", err)
	}

	var out bytes.Buffer
	data := struct {
		Issue   map[string]any
		Attempt int
	}{Issue: issueMap(issue), Attempt: attempt}
	if err := parsed.Execute(&out, data); err != nil {
		return "", fmt.Errorf("render_prompt: %w", err)
	}
	return out.String(), nil
}

func issueMap(issue IssueView) map[string]any {
	return map[string]any{
		"id":          issue.ID,
		"identifier":  issue.Identifier,
		"title":       issue.Title,
		"description": issue.Description,
		"priority":    issue.Priority,
		"state":       issue.State,
		"branch_name": issue.BranchName,
		"url":         issue.URL,
		"labels":      issue.Labels,
		"blocked_by":  issue.BlockedBy,
	}
}

func normalizeMap(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for k, v := range typed {
			out[k] = normalizeMap(v)
		}
		return out
	case map[any]any:
		out := make(map[string]any, len(typed))
		for k, v := range typed {
			out[fmt.Sprint(k)] = normalizeMap(v)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, v := range typed {
			out[i] = normalizeMap(v)
		}
		return out
	default:
		return value
	}
}

func IssueToView(issue domain.Issue) IssueView {
	return IssueView{
		ID:          issue.ID,
		Identifier:  issue.Identifier,
		Title:       issue.Title,
		Description: issue.Description,
		Priority:    issue.Priority,
		State:       issue.State,
		BranchName:  issue.BranchName,
		URL:         issue.URL,
		Labels:      issue.Labels,
		BlockedBy:   issue.BlockedBy,
	}
}
