package linear

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jialuohu/symphony-go/internal/config"
	"github.com/jialuohu/symphony-go/internal/tracker"
)

func TestFetchCandidateIssuesUsesSlugIDAndPaginates(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if got := r.Header.Get("Authorization"); got != "lin_test" {
			t.Fatalf("bad auth header: %q", got)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		query := body["query"].(string)
		if !strings.Contains(query, "slugId") {
			t.Fatalf("query missing slugId filter: %s", query)
		}
		if calls == 1 {
			writeGraphQL(w, map[string]any{"issues": page([]any{issuePayload("id1", "ABC-1", "Todo", []string{"Codex-Ready"}, []any{})}, true, "cursor1")})
			return
		}
		writeGraphQL(w, map[string]any{"issues": page([]any{issuePayload("id2", "ABC-2", "In Progress", []string{"SYMPHONY"}, []any{
			map[string]any{"type": "blocks", "relatedIssue": map[string]any{"id": "id0", "identifier": "ABC-0", "state": map[string]any{"name": "Done"}}},
		})}, false, "")})
	}))
	defer server.Close()

	client := New(config.TrackerConfig{
		Endpoint:       server.URL,
		APIKey:         "lin_test",
		ProjectSlug:    "project-slug",
		ActiveStates:   []string{"Todo", "In Progress"},
		RequiredLabels: []string{"codex-ready"},
	})
	got, err := client.FetchCandidateIssues(context.Background())
	if err != nil {
		t.Fatalf("FetchCandidateIssues returned error: %v", err)
	}
	if calls != 2 {
		t.Fatalf("expected pagination calls, got %d", calls)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 issues, got %#v", got)
	}
	if got[0].Labels[0] != "codex-ready" {
		t.Fatalf("label not normalized: %#v", got[0].Labels)
	}
	if len(got[1].BlockedBy) != 1 || got[1].BlockedBy[0].Identifier != "ABC-0" {
		t.Fatalf("blocker not normalized: %#v", got[1].BlockedBy)
	}
}

func TestFetchIssuesByStatesEmptySkipsAPI(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("server should not be called")
	}))
	defer server.Close()
	client := New(config.TrackerConfig{Endpoint: server.URL, APIKey: "lin_test", ProjectSlug: "project-slug"})
	got, err := client.FetchIssuesByStates(context.Background(), nil)
	if err != nil {
		t.Fatalf("FetchIssuesByStates returned error: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("expected empty result, got %#v", got)
	}
}

func TestFetchIssueStatesByIDsUsesGraphQLIDList(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		query := body["query"].(string)
		if !strings.Contains(query, "[ID!]") {
			t.Fatalf("query missing [ID!] typing: %s", query)
		}
		writeGraphQL(w, map[string]any{"issues": page([]any{issuePayload("id1", "ABC-1", "Done", nil, nil)}, false, "")})
	}))
	defer server.Close()
	client := New(config.TrackerConfig{Endpoint: server.URL, APIKey: "lin_test", ProjectSlug: "project-slug"})
	got, err := client.FetchIssueStatesByIDs(context.Background(), []string{"id1"})
	if err != nil {
		t.Fatalf("FetchIssueStatesByIDs returned error: %v", err)
	}
	if got[0].State != "Done" {
		t.Fatalf("bad state: %#v", got[0])
	}
}

func TestExecuteGraphQLPreservesTopLevelErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeGraphQL(w, map[string]any{"ok": false}, map[string]any{"message": "bad query"})
	}))
	defer server.Close()
	client := New(config.TrackerConfig{Endpoint: server.URL, APIKey: "lin_test", ProjectSlug: "project-slug"})
	result, err := client.ExecuteGraphQL(context.Background(), "query { viewer { id } }", nil)
	if err != nil {
		t.Fatalf("ExecuteGraphQL transport error: %v", err)
	}
	if result.Success {
		t.Fatalf("expected GraphQL error result, got %#v", result)
	}
}

func TestExecuteGraphQLIncludesNonOKResponseBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"errors":[{"message":"bad field"}]}`, http.StatusBadRequest)
	}))
	defer server.Close()
	client := New(config.TrackerConfig{Endpoint: server.URL, APIKey: "lin_test"})
	_, err := client.ExecuteGraphQL(context.Background(), "query { bad }", nil)
	if err == nil || !strings.Contains(err.Error(), "linear_api_status: 400") || !strings.Contains(err.Error(), "bad field") {
		t.Fatalf("expected status body in error, got %v", err)
	}
}

func TestAddCommentUsesCommentCreateMutation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		query := body["query"].(string)
		if !strings.Contains(query, "commentCreate") {
			t.Fatalf("query missing commentCreate mutation: %s", query)
		}
		vars := body["variables"].(map[string]any)
		if vars["issueId"] != "issue-1" || vars["body"] != "PR: https://github.com/example/repo/pull/1" {
			t.Fatalf("bad variables: %#v", vars)
		}
		writeGraphQL(w, map[string]any{"commentCreate": map[string]any{"success": true}})
	}))
	defer server.Close()
	client := New(config.TrackerConfig{Endpoint: server.URL, APIKey: "lin_test"})
	if err := client.AddComment(context.Background(), "issue-1", "PR: https://github.com/example/repo/pull/1"); err != nil {
		t.Fatalf("AddComment returned error: %v", err)
	}
}

func TestMoveIssueToStateResolvesTeamStateAndUpdatesIssue(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		query := body["query"].(string)
		vars := body["variables"].(map[string]any)
		switch calls {
		case 1:
			if !strings.Contains(query, "states") || vars["issueId"] != "issue-1" || vars["stateName"] != "In Review" {
				t.Fatalf("bad state lookup query=%s variables=%#v", query, vars)
			}
			writeGraphQL(w, map[string]any{"issue": map[string]any{"team": map[string]any{"states": page([]any{
				map[string]any{"id": "state-review", "name": "In Review"},
			}, false, "")}}})
		case 2:
			if !strings.Contains(query, "issueUpdate") || vars["issueId"] != "issue-1" || vars["stateId"] != "state-review" {
				t.Fatalf("bad issue update query=%s variables=%#v", query, vars)
			}
			writeGraphQL(w, map[string]any{"issueUpdate": map[string]any{"success": true}})
		default:
			t.Fatalf("unexpected call %d", calls)
		}
	}))
	defer server.Close()
	client := New(config.TrackerConfig{Endpoint: server.URL, APIKey: "lin_test"})
	if err := client.MoveIssueToState(context.Background(), "issue-1", "In Review"); err != nil {
		t.Fatalf("MoveIssueToState returned error: %v", err)
	}
	if calls != 2 {
		t.Fatalf("expected 2 calls, got %d", calls)
	}
}

func TestResolveIssueAcceptsIdentifierOrUUID(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		query := body["query"].(string)
		vars := body["variables"].(map[string]any)
		if !strings.Contains(query, "issue(id:") || vars["id"] != "ABC-27" {
			t.Fatalf("bad issue resolve query=%s variables=%#v", query, vars)
		}
		writeGraphQL(w, map[string]any{"issue": map[string]any{
			"id":               "issue-27",
			"identifier":       "ABC-27",
			"title":            "Closeout candidate",
			"description":      "Ready for closeout",
			"state":            map[string]any{"name": "In Review"},
			"labels":           map[string]any{"nodes": []any{map[string]any{"name": "symphony"}}},
			"inverseRelations": map[string]any{"nodes": []any{}},
		}})
	}))
	defer server.Close()
	client := New(config.TrackerConfig{Endpoint: server.URL, APIKey: "lin_test"})

	issue, err := client.ResolveIssue(context.Background(), "ABC-27")
	if err != nil {
		t.Fatalf("ResolveIssue returned error: %v", err)
	}
	if issue.ID != "issue-27" || issue.Identifier != "ABC-27" || issue.State != "In Review" {
		t.Fatalf("bad resolved issue: %#v", issue)
	}
	if calls != 1 {
		t.Fatalf("expected 1 call, got %d", calls)
	}
}

func TestCreateIssueResolvesProjectTeamStateLabelsAndCreatesIssue(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		query := body["query"].(string)
		vars := body["variables"].(map[string]any)
		switch calls {
		case 1:
			if !strings.Contains(query, "projects") || !strings.Contains(query, "slugId") || vars["projectSlug"] != "pilot-slug" {
				t.Fatalf("bad defaults query=%s variables=%#v", query, vars)
			}
			if vars["stateName"] != "Todo" {
				t.Fatalf("bad state lookup variable: %#v", vars)
			}
			labelVars := vars["labelNames"].([]any)
			if len(labelVars) != 2 || labelVars[0] != "codex-ready" || labelVars[1] != "symphony" {
				t.Fatalf("bad label lookup variables: %#v", vars)
			}
			writeGraphQL(w, map[string]any{"projects": page([]any{
				map[string]any{
					"id":     "project-1",
					"name":   "Symphony Pilot",
					"slugId": "pilot-slug",
					"teams": page([]any{
						map[string]any{
							"id":   "team-1",
							"key":  "ABC",
							"name": "Codex Orchestration",
							"states": page([]any{
								map[string]any{"id": "state-todo", "name": "Todo"},
								map[string]any{"id": "state-review", "name": "In Review"},
							}, false, ""),
							"labels": page([]any{
								map[string]any{"id": "label-ready", "name": "codex-ready"},
								map[string]any{"id": "label-symphony", "name": "symphony"},
							}, false, ""),
						},
					}, false, ""),
				},
			}, false, "")})
		case 2:
			if !strings.Contains(query, "issueCreate") {
				t.Fatalf("query missing issueCreate mutation: %s", query)
			}
			input := vars["input"].(map[string]any)
			if input["teamId"] != "team-1" || input["projectId"] != "project-1" || input["stateId"] != "state-todo" {
				t.Fatalf("bad create ids: %#v", input)
			}
			labels := input["labelIds"].([]any)
			if len(labels) != 2 || labels[0] != "label-ready" || labels[1] != "label-symphony" {
				t.Fatalf("bad label ids: %#v", labels)
			}
			if input["title"] != "Pilot: create issues safely" || !strings.Contains(input["description"].(string), "Acceptance criteria") {
				t.Fatalf("bad issue text: %#v", input)
			}
			writeGraphQL(w, map[string]any{"issueCreate": map[string]any{
				"success": true,
				"issue":   issuePayload("issue-23", "ABC-23", "Todo", []string{"codex-ready", "symphony"}, nil),
			}})
		default:
			t.Fatalf("unexpected call %d", calls)
		}
	}))
	defer server.Close()
	client := New(config.TrackerConfig{
		Endpoint:       server.URL,
		APIKey:         "lin_test",
		ProjectSlug:    "pilot-slug",
		TeamKey:        "ABC",
		RequiredLabels: []string{"codex-ready", "symphony"},
		ActiveStates:   []string{"Todo", "In Progress"},
	})
	issue, err := client.CreateIssue(context.Background(), tracker.IssueCreateInput{
		Title:       "Pilot: create issues safely",
		Description: "Acceptance criteria:\n- Create one issue\n\nVerification:\n- go test ./...",
	})
	if err != nil {
		t.Fatalf("CreateIssue returned error: %v", err)
	}
	if issue.Identifier != "ABC-23" || issue.State != "Todo" {
		t.Fatalf("bad created issue: %#v", issue)
	}
	if calls != 2 {
		t.Fatalf("expected 2 calls, got %d", calls)
	}
}

func TestCreateIssueRequiresKnownLabel(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeGraphQL(w, map[string]any{"projects": page([]any{
			map[string]any{
				"id":     "project-1",
				"slugId": "pilot-slug",
				"teams": page([]any{
					map[string]any{
						"id":     "team-1",
						"key":    "ABC",
						"states": page([]any{map[string]any{"id": "state-todo", "name": "Todo"}}, false, ""),
						"labels": page([]any{}, false, ""),
					},
				}, false, ""),
			},
		}, false, "")})
	}))
	defer server.Close()
	client := New(config.TrackerConfig{
		Endpoint:       server.URL,
		APIKey:         "lin_test",
		ProjectSlug:    "pilot-slug",
		TeamKey:        "ABC",
		RequiredLabels: []string{"codex-ready"},
		ActiveStates:   []string{"Todo"},
	})
	_, err := client.CreateIssue(context.Background(), tracker.IssueCreateInput{Title: "Missing label"})
	if err == nil || !strings.Contains(err.Error(), "linear_issue_label_not_found: codex-ready") {
		t.Fatalf("expected missing label error, got %v", err)
	}
}

func page(nodes []any, hasNext bool, cursor string) map[string]any {
	return map[string]any{
		"nodes":    nodes,
		"pageInfo": map[string]any{"hasNextPage": hasNext, "endCursor": cursor},
	}
}

func issuePayload(id, identifier, state string, labels []string, inverseRelations []any) map[string]any {
	labelNodes := make([]any, 0, len(labels))
	for _, label := range labels {
		labelNodes = append(labelNodes, map[string]any{"name": label})
	}
	return map[string]any{
		"id":               id,
		"identifier":       identifier,
		"title":            "Title " + identifier,
		"description":      "Body",
		"priority":         1,
		"state":            map[string]any{"name": state},
		"branchName":       "branch-" + identifier,
		"url":              "https://linear.app/issue/" + identifier,
		"labels":           map[string]any{"nodes": labelNodes},
		"inverseRelations": map[string]any{"nodes": inverseRelations},
		"createdAt":        "2026-01-02T03:04:05Z",
		"updatedAt":        "2026-01-03T03:04:05Z",
	}
}

func writeGraphQL(w http.ResponseWriter, data map[string]any, errors ...map[string]any) {
	w.Header().Set("Content-Type", "application/json")
	resp := map[string]any{"data": data}
	if len(errors) > 0 {
		errs := make([]any, len(errors))
		for i, e := range errors {
			errs[i] = e
		}
		resp["errors"] = errs
	}
	_ = json.NewEncoder(w).Encode(resp)
}
