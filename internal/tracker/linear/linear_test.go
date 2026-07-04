package linear

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jialuohu/symphony-go/internal/config"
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
