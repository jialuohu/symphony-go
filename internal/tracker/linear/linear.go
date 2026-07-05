package linear

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/jialuohu/symphony-go/internal/config"
	"github.com/jialuohu/symphony-go/internal/domain"
	"github.com/jialuohu/symphony-go/internal/tracker"
)

type Client struct {
	cfg        config.TrackerConfig
	httpClient *http.Client
}

type GraphQLResult struct {
	Success bool
	Body    map[string]any
}

func New(cfg config.TrackerConfig) *Client {
	return &Client{
		cfg:        cfg,
		httpClient: &http.Client{Timeout: 30 * time.Second},
	}
}

func (c *Client) FetchCandidateIssues(ctx context.Context) ([]domain.Issue, error) {
	return c.fetchPaged(ctx, candidateQuery, map[string]any{
		"projectSlug": c.cfg.ProjectSlug,
		"states":      c.cfg.ActiveStates,
		"after":       nil,
	})
}

func (c *Client) FetchIssuesByStates(ctx context.Context, states []string) ([]domain.Issue, error) {
	if len(states) == 0 {
		return []domain.Issue{}, nil
	}
	return c.fetchPaged(ctx, statesQuery, map[string]any{
		"projectSlug": c.cfg.ProjectSlug,
		"states":      states,
		"after":       nil,
	})
}

func (c *Client) FetchIssueStatesByIDs(ctx context.Context, ids []string) ([]domain.Issue, error) {
	if len(ids) == 0 {
		return []domain.Issue{}, nil
	}
	return c.fetchPaged(ctx, issueStatesQuery, map[string]any{"ids": ids, "after": nil})
}

func (c *Client) ExecuteGraphQL(ctx context.Context, query string, variables map[string]any) (GraphQLResult, error) {
	var body map[string]any
	err := c.do(ctx, query, variables, &body)
	if err != nil {
		return GraphQLResult{}, err
	}
	_, hasErrors := body["errors"]
	return GraphQLResult{Success: !hasErrors, Body: body}, nil
}

func (c *Client) AddComment(ctx context.Context, issueID, body string) error {
	var resp struct {
		Data struct {
			CommentCreate struct {
				Success bool `json:"success"`
			} `json:"commentCreate"`
		} `json:"data"`
		Errors []any `json:"errors,omitempty"`
	}
	if err := c.do(ctx, commentCreateMutation, map[string]any{"issueId": issueID, "body": body}, &resp); err != nil {
		return err
	}
	if len(resp.Errors) > 0 {
		return fmt.Errorf("linear_graphql_errors: %v", resp.Errors)
	}
	if !resp.Data.CommentCreate.Success {
		return fmt.Errorf("linear_comment_create_failed")
	}
	return nil
}

func (c *Client) MoveIssueToState(ctx context.Context, issueID, stateName string) error {
	stateID, err := c.issueTeamStateID(ctx, issueID, stateName)
	if err != nil {
		return err
	}
	var resp struct {
		Data struct {
			IssueUpdate struct {
				Success bool `json:"success"`
			} `json:"issueUpdate"`
		} `json:"data"`
		Errors []any `json:"errors,omitempty"`
	}
	if err := c.do(ctx, issueUpdateStateMutation, map[string]any{"issueId": issueID, "stateId": stateID}, &resp); err != nil {
		return err
	}
	if len(resp.Errors) > 0 {
		return fmt.Errorf("linear_graphql_errors: %v", resp.Errors)
	}
	if !resp.Data.IssueUpdate.Success {
		return fmt.Errorf("linear_issue_update_failed")
	}
	return nil
}

func (c *Client) ResolveIssue(ctx context.Context, issueRef string) (domain.Issue, error) {
	issueRef = strings.TrimSpace(issueRef)
	if issueRef == "" {
		return domain.Issue{}, fmt.Errorf("linear_issue_required")
	}
	var resp struct {
		Data struct {
			Issue map[string]any `json:"issue"`
		} `json:"data"`
		Errors []any `json:"errors,omitempty"`
	}
	if err := c.do(ctx, issueByIDQuery, map[string]any{"id": issueRef}, &resp); err != nil {
		return domain.Issue{}, err
	}
	if len(resp.Errors) > 0 {
		return domain.Issue{}, fmt.Errorf("linear_graphql_errors: %v", resp.Errors)
	}
	issue := normalizeIssue(resp.Data.Issue)
	if issue.ID == "" {
		return domain.Issue{}, fmt.Errorf("linear_issue_not_found: %s", issueRef)
	}
	return issue, nil
}

func (c *Client) CreateIssue(ctx context.Context, input tracker.IssueCreateInput) (domain.Issue, error) {
	title := strings.TrimSpace(input.Title)
	if title == "" {
		return domain.Issue{}, fmt.Errorf("linear_issue_title_required")
	}
	teamKey := strings.TrimSpace(input.TeamKey)
	if teamKey == "" {
		teamKey = c.cfg.TeamKey
	}
	state := strings.TrimSpace(input.State)
	if state == "" {
		state = firstNonEmpty(c.cfg.ActiveStates, "Todo")
	}
	labelNames := issueCreateLabels(c.cfg.RequiredLabels, input.Labels)
	defaults, err := c.issueCreateDefaults(ctx, state, labelNames)
	if err != nil {
		return domain.Issue{}, err
	}
	team, err := defaults.team(teamKey)
	if err != nil {
		return domain.Issue{}, err
	}
	stateID, ok := team.stateID(state)
	if !ok {
		return domain.Issue{}, fmt.Errorf("linear_issue_state_not_found: %s", state)
	}
	labelIDs := make([]any, 0, len(labelNames))
	for _, label := range labelNames {
		id, ok := team.labelID(label)
		if !ok {
			return domain.Issue{}, fmt.Errorf("linear_issue_label_not_found: %s", label)
		}
		labelIDs = append(labelIDs, id)
	}
	createInput := map[string]any{
		"teamId":      team.ID,
		"projectId":   defaults.ProjectID,
		"stateId":     stateID,
		"title":       title,
		"description": input.Description,
	}
	if len(labelIDs) > 0 {
		createInput["labelIds"] = labelIDs
	}
	var resp struct {
		Data struct {
			IssueCreate struct {
				Success bool           `json:"success"`
				Issue   map[string]any `json:"issue"`
			} `json:"issueCreate"`
		} `json:"data"`
		Errors []any `json:"errors,omitempty"`
	}
	if err := c.do(ctx, issueCreateMutation, map[string]any{"input": createInput}, &resp); err != nil {
		return domain.Issue{}, err
	}
	if len(resp.Errors) > 0 {
		return domain.Issue{}, fmt.Errorf("linear_graphql_errors: %v", resp.Errors)
	}
	if !resp.Data.IssueCreate.Success {
		return domain.Issue{}, fmt.Errorf("linear_issue_create_failed")
	}
	issue := normalizeIssue(resp.Data.IssueCreate.Issue)
	if issue.ID == "" {
		return domain.Issue{}, fmt.Errorf("linear_unknown_payload: missing created issue")
	}
	return issue, nil
}

func (c *Client) issueTeamStateID(ctx context.Context, issueID, stateName string) (string, error) {
	var resp struct {
		Data struct {
			Issue struct {
				Team struct {
					States connection `json:"states"`
				} `json:"team"`
			} `json:"issue"`
		} `json:"data"`
		Errors []any `json:"errors,omitempty"`
	}
	if err := c.do(ctx, issueTeamStatesQuery, map[string]any{"issueId": issueID, "stateName": stateName}, &resp); err != nil {
		return "", err
	}
	if len(resp.Errors) > 0 {
		return "", fmt.Errorf("linear_graphql_errors: %v", resp.Errors)
	}
	for _, node := range resp.Data.Issue.Team.States.Nodes {
		if strings.EqualFold(strings.TrimSpace(stringValue(node["name"])), strings.TrimSpace(stateName)) {
			id := stringValue(node["id"])
			if id != "" {
				return id, nil
			}
		}
	}
	return "", fmt.Errorf("linear_review_state_not_found: %s", stateName)
}

func (c *Client) issueCreateDefaults(ctx context.Context, state string, labels []string) (issueCreateDefaults, error) {
	if strings.TrimSpace(c.cfg.ProjectSlug) == "" {
		return issueCreateDefaults{}, fmt.Errorf("linear_project_slug_required")
	}
	var resp struct {
		Data struct {
			Projects connection `json:"projects"`
		} `json:"data"`
		Errors []any `json:"errors,omitempty"`
	}
	if err := c.do(ctx, issueCreateDefaultsQuery, map[string]any{
		"projectSlug": c.cfg.ProjectSlug,
		"stateName":   state,
		"labelNames":  labels,
	}, &resp); err != nil {
		return issueCreateDefaults{}, err
	}
	if len(resp.Errors) > 0 {
		return issueCreateDefaults{}, fmt.Errorf("linear_graphql_errors: %v", resp.Errors)
	}
	if len(resp.Data.Projects.Nodes) == 0 {
		return issueCreateDefaults{}, fmt.Errorf("linear_project_not_found: %s", c.cfg.ProjectSlug)
	}
	project := resp.Data.Projects.Nodes[0]
	defaults := issueCreateDefaults{
		ProjectID: stringValue(project["id"]),
		Teams:     []issueCreateTeam{},
	}
	if defaults.ProjectID == "" {
		return issueCreateDefaults{}, fmt.Errorf("linear_unknown_payload: missing project id")
	}
	for _, rawTeam := range nodes(project["teams"]) {
		team := issueCreateTeam{
			ID:     stringValue(rawTeam["id"]),
			Key:    stringValue(rawTeam["key"]),
			States: map[string]string{},
			Labels: map[string]string{},
		}
		if team.ID == "" {
			continue
		}
		for _, state := range nodes(rawTeam["states"]) {
			name := normalizeName(stringValue(state["name"]))
			id := stringValue(state["id"])
			if name != "" && id != "" {
				team.States[name] = id
			}
		}
		for _, label := range nodes(rawTeam["labels"]) {
			name := normalizeName(stringValue(label["name"]))
			id := stringValue(label["id"])
			if name != "" && id != "" {
				team.Labels[name] = id
			}
		}
		defaults.Teams = append(defaults.Teams, team)
	}
	return defaults, nil
}

func (c *Client) fetchPaged(ctx context.Context, query string, variables map[string]any) ([]domain.Issue, error) {
	var out []domain.Issue
	for {
		var resp struct {
			Data   map[string]connection `json:"data"`
			Errors []any                 `json:"errors,omitempty"`
		}
		if err := c.do(ctx, query, variables, &resp); err != nil {
			return nil, err
		}
		if len(resp.Errors) > 0 {
			return nil, fmt.Errorf("linear_graphql_errors: %v", resp.Errors)
		}
		conn, ok := resp.Data["issues"]
		if !ok {
			return nil, fmt.Errorf("linear_unknown_payload: missing issues")
		}
		for _, raw := range conn.Nodes {
			out = append(out, normalizeIssue(raw))
		}
		if !conn.PageInfo.HasNextPage {
			return out, nil
		}
		if conn.PageInfo.EndCursor == "" {
			return nil, fmt.Errorf("linear_missing_end_cursor")
		}
		variables["after"] = conn.PageInfo.EndCursor
	}
}

type issueCreateDefaults struct {
	ProjectID string
	Teams     []issueCreateTeam
}

func (d issueCreateDefaults) team(teamKey string) (issueCreateTeam, error) {
	teamKey = strings.ToLower(strings.TrimSpace(teamKey))
	if teamKey == "" {
		if len(d.Teams) == 1 {
			return d.Teams[0], nil
		}
		return issueCreateTeam{}, fmt.Errorf("linear_team_key_required")
	}
	for _, team := range d.Teams {
		if strings.ToLower(strings.TrimSpace(team.Key)) == teamKey {
			return team, nil
		}
	}
	return issueCreateTeam{}, fmt.Errorf("linear_team_not_found: %s", teamKey)
}

type issueCreateTeam struct {
	ID     string
	Key    string
	States map[string]string
	Labels map[string]string
}

func (t issueCreateTeam) stateID(name string) (string, bool) {
	id, ok := t.States[normalizeName(name)]
	return id, ok
}

func (t issueCreateTeam) labelID(name string) (string, bool) {
	id, ok := t.Labels[normalizeName(name)]
	return id, ok
}

func issueCreateLabels(required, extra []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, label := range append(required, extra...) {
		trimmed := strings.TrimSpace(label)
		key := normalizeName(trimmed)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, trimmed)
	}
	return out
}

func normalizeName(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

func firstNonEmpty(values []string, fallback string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return fallback
}

func (c *Client) do(ctx context.Context, query string, variables map[string]any, dest any) error {
	if c.cfg.APIKey == "" {
		return fmt.Errorf("missing_tracker_api_key")
	}
	reqBody, err := json.Marshal(map[string]any{"query": query, "variables": variables})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.Endpoint, bytes.NewReader(reqBody))
	if err != nil {
		return fmt.Errorf("linear_api_request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", c.cfg.APIKey)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("linear_api_request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if trimmed := strings.TrimSpace(string(body)); trimmed != "" {
			return fmt.Errorf("linear_api_status: %d: %s", resp.StatusCode, trimmed)
		}
		return fmt.Errorf("linear_api_status: %d", resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(dest); err != nil {
		return fmt.Errorf("linear_unknown_payload: %w", err)
	}
	return nil
}

type connection struct {
	Nodes    []map[string]any `json:"nodes"`
	PageInfo struct {
		HasNextPage bool   `json:"hasNextPage"`
		EndCursor   string `json:"endCursor"`
	} `json:"pageInfo"`
}

func normalizeIssue(raw map[string]any) domain.Issue {
	state := nestedString(raw, "state", "name")
	priority, hasPriority := intPtr(raw["priority"])
	issue := domain.Issue{
		ID:          stringValue(raw["id"]),
		Identifier:  stringValue(raw["identifier"]),
		Title:       stringValue(raw["title"]),
		Description: stringValue(raw["description"]),
		State:       state,
		BranchName:  stringValue(raw["branchName"]),
		URL:         stringValue(raw["url"]),
		Labels:      normalizeLabels(raw["labels"]),
		BlockedBy:   normalizeBlockers(raw["inverseRelations"]),
	}
	if hasPriority {
		issue.Priority = priority
	}
	if t := parseTime(stringValue(raw["createdAt"])); t != nil {
		issue.CreatedAt = t
	}
	if t := parseTime(stringValue(raw["updatedAt"])); t != nil {
		issue.UpdatedAt = t
	}
	return issue
}

func normalizeLabels(value any) []string {
	nodes := nodes(value)
	out := []string{}
	for _, node := range nodes {
		label := strings.ToLower(strings.TrimSpace(stringValue(node["name"])))
		if label != "" {
			out = append(out, label)
		}
	}
	return out
}

func normalizeBlockers(value any) []domain.BlockerRef {
	out := []domain.BlockerRef{}
	for _, node := range nodes(value) {
		if stringValue(node["type"]) != "blocks" {
			continue
		}
		related, _ := node["relatedIssue"].(map[string]any)
		out = append(out, domain.BlockerRef{
			ID:         stringValue(related["id"]),
			Identifier: stringValue(related["identifier"]),
			State:      nestedString(related, "state", "name"),
		})
	}
	return out
}

func nodes(value any) []map[string]any {
	obj, _ := value.(map[string]any)
	rawNodes, _ := obj["nodes"].([]any)
	out := []map[string]any{}
	for _, raw := range rawNodes {
		if node, ok := raw.(map[string]any); ok {
			out = append(out, node)
		}
	}
	return out
}

func stringValue(value any) string {
	if s, ok := value.(string); ok {
		return s
	}
	return ""
}

func nestedString(raw map[string]any, keys ...string) string {
	var cur any = raw
	for _, key := range keys {
		obj, ok := cur.(map[string]any)
		if !ok {
			return ""
		}
		cur = obj[key]
	}
	return stringValue(cur)
}

func intPtr(value any) (*int, bool) {
	switch v := value.(type) {
	case float64:
		n := int(v)
		return &n, true
	case int:
		return &v, true
	default:
		return nil, false
	}
}

func parseTime(value string) *time.Time {
	if value == "" {
		return nil
	}
	t, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return nil
	}
	return &t
}

const issueFields = `
id
identifier
title
description
priority
branchName
url
createdAt
updatedAt
state { name }
labels { nodes { name } }
inverseRelations { nodes { type relatedIssue { id identifier state { name } } } }
`

const candidateQuery = `
query CandidateIssues($projectSlug: String!, $states: [String!], $after: String) {
  issues(first: 50, after: $after, filter: { project: { slugId: { eq: $projectSlug } }, state: { name: { in: $states } } }) {
    nodes { ` + issueFields + ` }
    pageInfo { hasNextPage endCursor }
  }
}`

const statesQuery = `
query IssuesByStates($projectSlug: String!, $states: [String!], $after: String) {
  issues(first: 50, after: $after, filter: { project: { slugId: { eq: $projectSlug } }, state: { name: { in: $states } } }) {
    nodes { ` + issueFields + ` }
    pageInfo { hasNextPage endCursor }
  }
}`

const issueStatesQuery = `
query IssueStates($ids: [ID!], $after: String) {
  issues(first: 50, after: $after, filter: { id: { in: $ids } }) {
    nodes { ` + issueFields + ` }
    pageInfo { hasNextPage endCursor }
  }
}`

const commentCreateMutation = `
mutation CommentCreate($issueId: String!, $body: String!) {
  commentCreate(input: { issueId: $issueId, body: $body }) {
    success
  }
}`

const issueTeamStatesQuery = `
query IssueTeamStates($issueId: String!, $stateName: String!) {
  issue(id: $issueId) {
    team {
      states(first: 50, filter: { name: { eq: $stateName } }) {
        nodes { id name }
        pageInfo { hasNextPage endCursor }
      }
    }
  }
}`

const issueByIDQuery = `
query IssueByID($id: String!) {
  issue(id: $id) {
    ` + issueFields + `
  }
}`

const issueUpdateStateMutation = `
mutation IssueUpdateState($issueId: String!, $stateId: String!) {
  issueUpdate(id: $issueId, input: { stateId: $stateId }) {
    success
  }
}`

const issueCreateDefaultsQuery = `
query IssueCreateDefaults($projectSlug: String!, $stateName: String!, $labelNames: [String!]) {
  projects(first: 1, filter: { slugId: { eq: $projectSlug } }) {
    nodes {
      id
      name
      slugId
      teams(first: 20) {
        nodes {
          id
          key
          name
          states(first: 10, filter: { name: { eq: $stateName } }) {
            nodes { id name }
          }
          labels(first: 20, filter: { name: { in: $labelNames } }) {
            nodes { id name }
          }
        }
      }
    }
  }
}`

const issueCreateMutation = `
mutation IssueCreate($input: IssueCreateInput!) {
  issueCreate(input: $input) {
    success
    issue { ` + issueFields + ` }
  }
}`
