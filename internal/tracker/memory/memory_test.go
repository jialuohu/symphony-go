package memory

import (
	"context"
	"testing"

	"github.com/jialuohu/symphony-go/internal/domain"
)

func TestFetchIssuesByStatesFiltersCaseInsensitively(t *testing.T) {
	client := New([]domain.Issue{
		{ID: "1", Identifier: "MEM-1", State: "Ready"},
		{ID: "2", Identifier: "MEM-2", State: "Done"},
	})
	got, err := client.FetchIssuesByStates(context.Background(), []string{"ready"})
	if err != nil {
		t.Fatalf("FetchIssuesByStates returned error: %v", err)
	}
	if len(got) != 1 || got[0].Identifier != "MEM-1" {
		t.Fatalf("bad filtered issues: %#v", got)
	}
}

func TestFetchIssueStatesByIDsReturnsStateShape(t *testing.T) {
	client := New([]domain.Issue{
		{ID: "1", Identifier: "MEM-1", Title: "full issue", State: "Ready"},
	})
	got, err := client.FetchIssueStatesByIDs(context.Background(), []string{"1"})
	if err != nil {
		t.Fatalf("FetchIssueStatesByIDs returned error: %v", err)
	}
	if len(got) != 1 || got[0].Title != "" || got[0].State != "Ready" {
		t.Fatalf("bad state result: %#v", got)
	}
}

func TestFetchCandidateIssuesReturnsCopy(t *testing.T) {
	client := New([]domain.Issue{{ID: "1", Identifier: "MEM-1", Labels: []string{"codex-ready"}}})
	got, err := client.FetchCandidateIssues(context.Background())
	if err != nil {
		t.Fatalf("FetchCandidateIssues returned error: %v", err)
	}
	got[0].Labels[0] = "mutated"
	again, err := client.FetchCandidateIssues(context.Background())
	if err != nil {
		t.Fatalf("FetchCandidateIssues returned error: %v", err)
	}
	if again[0].Labels[0] != "codex-ready" {
		t.Fatalf("client leaked mutable state: %#v", again)
	}
}
