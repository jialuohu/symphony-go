package domain

import "time"

type BlockerRef struct {
	ID         string `json:"id"`
	Identifier string `json:"identifier"`
	State      string `json:"state"`
}

type Issue struct {
	ID          string       `json:"id"`
	Identifier  string       `json:"identifier"`
	Title       string       `json:"title"`
	Description string       `json:"description,omitempty"`
	Priority    *int         `json:"priority,omitempty"`
	State       string       `json:"state"`
	BranchName  string       `json:"branch_name,omitempty"`
	URL         string       `json:"url,omitempty"`
	Labels      []string     `json:"labels"`
	BlockedBy   []BlockerRef `json:"blocked_by"`
	CreatedAt   *time.Time   `json:"created_at,omitempty"`
	UpdatedAt   *time.Time   `json:"updated_at,omitempty"`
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
	Issue                 Issue     `json:"issue"`
	SessionID             string    `json:"session_id,omitempty"`
	ThreadID              string    `json:"thread_id,omitempty"`
	TurnID                string    `json:"turn_id,omitempty"`
	Host                  string    `json:"host,omitempty"`
	Workspace             string    `json:"workspace"`
	State                 string    `json:"state"`
	Phase                 string    `json:"phase"`
	TurnCount             int       `json:"turn_count"`
	StartedAt             time.Time `json:"started_at"`
	LastEventAt           time.Time `json:"last_event_at"`
	SecondsRunning        int64     `json:"seconds_running"`
	SecondsSinceLastEvent int64     `json:"seconds_since_last_event"`
	LastEvent             string    `json:"last_event"`
	PossiblyStalled       bool      `json:"possibly_stalled"`
}

type TokenTotals struct {
	InputTokens    int64 `json:"input_tokens"`
	OutputTokens   int64 `json:"output_tokens"`
	TotalTokens    int64 `json:"total_tokens"`
	SecondsRunning int64 `json:"seconds_running"`
}
