package memory

import (
	"context"
	"strings"

	"github.com/jialuohu/symphony-go/internal/domain"
)

type Client struct {
	issues []domain.Issue
}

func New(issues []domain.Issue) *Client {
	copied := make([]domain.Issue, len(issues))
	copy(copied, issues)
	return &Client{issues: copied}
}

func (c *Client) FetchCandidateIssues(context.Context) ([]domain.Issue, error) {
	return copyIssues(c.issues), nil
}

func (c *Client) FetchIssuesByStates(_ context.Context, states []string) ([]domain.Issue, error) {
	stateSet := normalizeSet(states)
	var out []domain.Issue
	for _, issue := range c.issues {
		if stateSet[normalize(issue.State)] {
			out = append(out, issue)
		}
	}
	return copyIssues(out), nil
}

func (c *Client) FetchIssueStatesByIDs(_ context.Context, ids []string) ([]domain.Issue, error) {
	idSet := normalizeSet(ids)
	var out []domain.Issue
	for _, issue := range c.issues {
		if idSet[normalize(issue.ID)] {
			out = append(out, domain.Issue{
				ID:         issue.ID,
				Identifier: issue.Identifier,
				State:      issue.State,
			})
		}
	}
	return out, nil
}

func copyIssues(in []domain.Issue) []domain.Issue {
	out := make([]domain.Issue, len(in))
	copy(out, in)
	for i := range out {
		out[i].Labels = append([]string(nil), out[i].Labels...)
		out[i].BlockedBy = append([]domain.BlockerRef(nil), out[i].BlockedBy...)
	}
	return out
}

func normalizeSet(values []string) map[string]bool {
	out := map[string]bool{}
	for _, value := range values {
		out[normalize(value)] = true
	}
	return out
}

func normalize(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}
