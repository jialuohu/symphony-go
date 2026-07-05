package orchestrator

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/jialuohu/symphony-go/internal/domain"
)

const persistedStateVersion = 1

type StateStore interface {
	Load(context.Context) (PersistedState, error)
	Save(context.Context, PersistedState) error
}

type PersistedState struct {
	Version   int              `json:"version"`
	SavedAt   time.Time        `json:"saved_at"`
	Completed []string         `json:"completed,omitempty"`
	Retrying  []PersistedRetry `json:"retrying,omitempty"`
	Running   []PersistedRun   `json:"running,omitempty"`
}

type PersistedRetry struct {
	Entry domain.RetryEntry `json:"entry"`
	Issue domain.Issue      `json:"issue"`
}

type PersistedRun struct {
	Issue       domain.Issue `json:"issue"`
	Workspace   string       `json:"workspace"`
	Attempt     int          `json:"attempt"`
	Phase       string       `json:"phase"`
	StartedAt   time.Time    `json:"started_at"`
	LastEventAt time.Time    `json:"last_event_at"`
	LastEvent   string       `json:"last_event"`
}

type FileStateStore struct {
	path string
}

func NewFileStateStore(path string) *FileStateStore {
	return &FileStateStore{path: path}
}

func (s *FileStateStore) Load(ctx context.Context) (PersistedState, error) {
	if err := ctx.Err(); err != nil {
		return PersistedState{}, err
	}
	body, err := os.ReadFile(s.path)
	if os.IsNotExist(err) {
		return PersistedState{Version: persistedStateVersion}, nil
	}
	if err != nil {
		return PersistedState{}, fmt.Errorf("orchestrator_state_load_failed: %w", err)
	}
	var state PersistedState
	if err := json.Unmarshal(body, &state); err != nil {
		return PersistedState{}, fmt.Errorf("orchestrator_state_load_failed: %w", err)
	}
	if state.Version == 0 {
		state.Version = persistedStateVersion
	}
	if state.Version != persistedStateVersion {
		return PersistedState{}, fmt.Errorf("orchestrator_state_load_failed: unsupported version %d", state.Version)
	}
	return state, nil
}

func (s *FileStateStore) Save(ctx context.Context, state PersistedState) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return fmt.Errorf("orchestrator_state_save_failed: %w", err)
	}
	body, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return fmt.Errorf("orchestrator_state_save_failed: %w", err)
	}
	body = append(body, '\n')
	tmp, err := os.CreateTemp(filepath.Dir(s.path), filepath.Base(s.path)+".*.tmp")
	if err != nil {
		return fmt.Errorf("orchestrator_state_save_failed: %w", err)
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, err := tmp.Write(body); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("orchestrator_state_save_failed: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("orchestrator_state_save_failed: %w", err)
	}
	if err := os.Rename(tmpPath, s.path); err != nil {
		return fmt.Errorf("orchestrator_state_save_failed: %w", err)
	}
	return nil
}

func sortedCompleted(completed map[string]bool) []string {
	ids := make([]string, 0, len(completed))
	for id := range completed {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}
