package tracker

import (
	"context"

	"github.com/jialuohu/symphony-go/internal/domain"
)

type Client interface {
	FetchCandidateIssues(context.Context) ([]domain.Issue, error)
	FetchIssuesByStates(context.Context, []string) ([]domain.Issue, error)
	FetchIssueStatesByIDs(context.Context, []string) ([]domain.Issue, error)
}

type Writer interface {
	AddComment(context.Context, string, string) error
	MoveIssueToState(context.Context, string, string) error
}

type IssueCreateInput struct {
	Title       string
	Description string
	State       string
	Labels      []string
	TeamKey     string
}

type IssueCreator interface {
	CreateIssue(context.Context, IssueCreateInput) (domain.Issue, error)
}

type IssueResolver interface {
	ResolveIssue(context.Context, string) (domain.Issue, error)
}
