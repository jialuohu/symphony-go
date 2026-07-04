package domain

import "time"

type BlockerRef struct {
	ID         string
	Identifier string
	State      string
}

type Issue struct {
	ID          string
	Identifier  string
	Title       string
	Description string
	Priority    *int
	State       string
	BranchName  string
	URL         string
	Labels      []string
	BlockedBy   []BlockerRef
	CreatedAt   *time.Time
	UpdatedAt   *time.Time
}

type WorkflowDefinition struct {
	Config         map[string]any
	PromptTemplate string
}

type RetryEntry struct {
	IssueID    string    `json:"issue_id"`
	Identifier string    `json:"identifier"`
	Attempt    int       `json:"attempt"`
	DueAt      time.Time `json:"due_at"`
	Error      string    `json:"error,omitempty"`
}

type RunningEntry struct {
	Issue       Issue     `json:"issue"`
	SessionID   string    `json:"session_id,omitempty"`
	ThreadID    string    `json:"thread_id,omitempty"`
	TurnID      string    `json:"turn_id,omitempty"`
	Host        string    `json:"host,omitempty"`
	Workspace   string    `json:"workspace"`
	State       string    `json:"state"`
	TurnCount   int       `json:"turn_count"`
	StartedAt   time.Time `json:"started_at"`
	LastEventAt time.Time `json:"last_event_at"`
}

type TokenTotals struct {
	InputTokens    int64 `json:"input_tokens"`
	OutputTokens   int64 `json:"output_tokens"`
	TotalTokens    int64 `json:"total_tokens"`
	SecondsRunning int64 `json:"seconds_running"`
}
