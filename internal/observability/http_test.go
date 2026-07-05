package observability

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jialuohu/symphony-go/internal/domain"
	"github.com/jialuohu/symphony-go/internal/orchestrator"
)

func TestStateEndpointReturnsSnapshot(t *testing.T) {
	server := httptest.NewServer(NewHandler(&fakeProvider{snapshot: sampleSnapshot()}))
	defer server.Close()

	resp, err := http.Get(server.URL + "/api/v1/state")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bad status: %d", resp.StatusCode)
	}
	var body orchestrator.Snapshot
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body.Counts["running"] != 1 {
		t.Fatalf("bad body: %#v", body)
	}
}

func TestStateEndpointUsesSnakeCaseIssueJSON(t *testing.T) {
	server := httptest.NewServer(NewHandler(&fakeProvider{snapshot: sampleSnapshot()}))
	defer server.Close()

	resp, err := http.Get(server.URL + "/api/v1/state")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	raw := string(body)
	if !strings.Contains(raw, `"identifier":"ABC-1"`) ||
		!strings.Contains(raw, `"blocked_by":[`) ||
		!strings.Contains(raw, `"created_at":"`) ||
		!strings.Contains(raw, `"phase":"running"`) ||
		!strings.Contains(raw, `"seconds_running":120`) ||
		!strings.Contains(raw, `"seconds_since_last_event":30`) ||
		!strings.Contains(raw, `"last_event":"item/completed"`) ||
		!strings.Contains(raw, `"possibly_stalled":true`) {
		t.Fatalf("state JSON missing expected snake_case fields:\n%s", raw)
	}
	if strings.Contains(raw, `"Identifier"`) ||
		strings.Contains(raw, `"BlockedBy"`) ||
		strings.Contains(raw, `"CreatedAt"`) {
		t.Fatalf("state JSON leaked Go field names:\n%s", raw)
	}
}

func TestDashboardShowsRunningActivityAgesAndStaleStatus(t *testing.T) {
	server := httptest.NewServer(NewHandler(&fakeProvider{snapshot: sampleSnapshot()}))
	defer server.Close()

	resp, err := http.Get(server.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	html := string(body)
	want := []string{
		"<th>Phase</th>",
		"<th>Runtime</th>",
		"<th>Idle</th>",
		"<th>Last event</th>",
		"<th>Stale</th>",
		"<td>running</td>",
		"<td>120s</td>",
		"<td>30s</td>",
		"<td>item/completed</td>",
		"<td>stale</td>",
	}
	for _, fragment := range want {
		if !strings.Contains(html, fragment) {
			t.Fatalf("dashboard missing %q:\n%s", fragment, html)
		}
	}
}

func TestIssueEndpointReturnsMatchingIssue(t *testing.T) {
	server := httptest.NewServer(NewHandler(&fakeProvider{snapshot: sampleSnapshot()}))
	defer server.Close()
	resp, err := http.Get(server.URL + "/api/v1/ABC-1")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bad status: %d", resp.StatusCode)
	}
}

func TestRefreshEndpointCallsProvider(t *testing.T) {
	provider := &fakeProvider{snapshot: sampleSnapshot()}
	server := httptest.NewServer(NewHandler(provider))
	defer server.Close()
	resp, err := http.Post(server.URL+"/api/v1/refresh", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if !provider.refreshed {
		t.Fatal("refresh was not called")
	}
}

type fakeProvider struct {
	snapshot  orchestrator.Snapshot
	refreshed bool
}

func (f *fakeProvider) Snapshot() orchestrator.Snapshot { return f.snapshot }
func (f *fakeProvider) Refresh() error {
	f.refreshed = true
	return nil
}

func sampleSnapshot() orchestrator.Snapshot {
	now := time.Now().UTC()
	return orchestrator.Snapshot{
		GeneratedAt: now,
		Counts:      map[string]int{"running": 1, "retrying": 0},
		Running: []domain.RunningEntry{{
			Issue: domain.Issue{
				ID:         "1",
				Identifier: "ABC-1",
				Title:      "Title",
				State:      "Todo",
				URL:        "https://linear.app/issue/ABC-1",
				Labels:     []string{"codex-ready", "symphony"},
				BlockedBy:  []domain.BlockerRef{{ID: "0", Identifier: "ABC-0", State: "Done"}},
				CreatedAt:  &now,
			},
			SessionID:             "s",
			Workspace:             "/tmp/ws",
			Phase:                 "running",
			StartedAt:             now.Add(-2 * time.Minute),
			LastEventAt:           now.Add(-30 * time.Second),
			SecondsRunning:        120,
			SecondsSinceLastEvent: 30,
			LastEvent:             "item/completed",
			PossiblyStalled:       true,
		}},
	}
}
