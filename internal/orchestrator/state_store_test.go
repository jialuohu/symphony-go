package orchestrator

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jialuohu/symphony-go/internal/domain"
)

func TestFileStateStoreRoundTrip(t *testing.T) {
	dir := t.TempDir()
	store := NewFileStateStore(filepath.Join(dir, "orchestrator-state.json"))
	now := time.Date(2026, 7, 5, 10, 0, 0, 0, time.UTC)
	state := PersistedState{
		Version:   persistedStateVersion,
		SavedAt:   now,
		Completed: []string{"issue-1"},
		Retrying: []PersistedRetry{{
			Entry: domain.RetryEntry{
				IssueID:    "issue-2",
				Identifier: "ABC-2",
				Attempt:    2,
				DueAt:      now.Add(time.Minute),
				Error:      "boom",
			},
			Issue: domain.Issue{ID: "issue-2", Identifier: "ABC-2", State: "Todo"},
		}},
		Running: []PersistedRun{{
			Issue:     domain.Issue{ID: "issue-3", Identifier: "ABC-3", State: "Todo"},
			Workspace: "/tmp/ABC-3",
			Attempt:   1,
			Phase:     "running",
			StartedAt: now.Add(-time.Minute),
		}},
	}

	if err := store.Save(context.Background(), state); err != nil {
		t.Fatalf("Save returned error: %v", err)
	}
	loaded, err := store.Load(context.Background())
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if loaded.Version != persistedStateVersion || !loaded.SavedAt.Equal(now) {
		t.Fatalf("bad loaded metadata: %#v", loaded)
	}
	if len(loaded.Completed) != 1 || loaded.Completed[0] != "issue-1" {
		t.Fatalf("bad completed ids: %#v", loaded.Completed)
	}
	if len(loaded.Retrying) != 1 || loaded.Retrying[0].Entry.Attempt != 2 || loaded.Retrying[0].Issue.Identifier != "ABC-2" {
		t.Fatalf("bad retry state: %#v", loaded.Retrying)
	}
	if len(loaded.Running) != 1 || loaded.Running[0].Attempt != 1 || loaded.Running[0].Phase != "running" {
		t.Fatalf("bad running state: %#v", loaded.Running)
	}
}

func TestFileStateStoreLoadsRunningWithoutActivityMetadataDefaults(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "orchestrator-state.json")
	body := []byte(`{
  "version": 1,
  "running": [
    {
      "issue": {"id": "issue-1", "identifier": "ABC-1", "state": "Todo", "labels": null, "blocked_by": null},
      "workspace": "/tmp/ABC-1",
      "attempt": 0,
      "phase": "running",
      "started_at": "2026-07-05T10:00:00Z"
    }
  ]
}`)
	if err := os.WriteFile(path, body, 0o644); err != nil {
		t.Fatal(err)
	}
	store := NewFileStateStore(path)

	loaded, err := store.Load(context.Background())
	if err != nil {
		t.Fatalf("Load returned error for legacy state: %v", err)
	}
	if len(loaded.Running) != 1 {
		t.Fatalf("expected one running entry, got %#v", loaded.Running)
	}
	lastEventAt, lastEvent := persistedRunActivityMetadata(loaded.Running[0])
	if !lastEventAt.IsZero() || lastEvent != "" {
		t.Fatalf("legacy activity metadata defaults = (%v, %q), want zero values", lastEventAt, lastEvent)
	}
}

func TestFileStateStoreAtomicSaveReplacesPriorState(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "orchestrator-state.json")
	store := NewFileStateStore(path)
	first := PersistedState{Version: persistedStateVersion, Completed: []string{"old"}}
	second := PersistedState{Version: persistedStateVersion, Completed: []string{"new"}}

	if err := store.Save(context.Background(), first); err != nil {
		t.Fatalf("first Save returned error: %v", err)
	}
	if err := store.Save(context.Background(), second); err != nil {
		t.Fatalf("second Save returned error: %v", err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "old") || !strings.Contains(string(body), "new") {
		t.Fatalf("state file was not replaced atomically: %s", body)
	}
	if matches, _ := filepath.Glob(path + ".*.tmp"); len(matches) != 0 {
		t.Fatalf("temporary state files left behind: %v", matches)
	}
}

func TestFileStateStoreCorruptJSONReturnsError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "orchestrator-state.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	store := NewFileStateStore(path)

	_, err := store.Load(context.Background())
	if err == nil || !strings.Contains(err.Error(), "orchestrator_state_load_failed") {
		t.Fatalf("expected structured corrupt state error, got %v", err)
	}
}
