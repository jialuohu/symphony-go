package observability

import (
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"strings"

	"github.com/jialuohu/symphony-go/internal/orchestrator"
)

type Provider interface {
	Snapshot() orchestrator.Snapshot
	Refresh() error
}

func NewHandler(provider Provider) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		renderDashboard(w, provider.Snapshot())
	})
	mux.HandleFunc("/api/v1/state", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, provider.Snapshot())
	})
	mux.HandleFunc("/api/v1/refresh", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost && r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if err := provider.Refresh(); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{"ok": true})
	})
	mux.HandleFunc("/api/v1/", func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimPrefix(r.URL.Path, "/api/v1/")
		snap := provider.Snapshot()
		for _, row := range snap.Running {
			if row.Issue.Identifier == id {
				writeJSON(w, row)
				return
			}
		}
		for _, row := range snap.Retrying {
			if row.Identifier == id {
				writeJSON(w, row)
				return
			}
		}
		http.NotFound(w, r)
	})
	return mux
}

func writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

func renderDashboard(w http.ResponseWriter, snap orchestrator.Snapshot) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = dashboardTemplate.Execute(w, snap)
}

var dashboardTemplate = template.Must(template.New("dashboard").Parse(`<!doctype html>
<html>
<head>
  <meta charset="utf-8">
  <title>Symphony</title>
  <style>
    body { font: 14px/1.4 -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif; margin: 32px; color: #17202a; }
    table { border-collapse: collapse; width: 100%; margin-top: 16px; }
    th, td { border-bottom: 1px solid #d8dee4; padding: 8px; text-align: left; }
    code { background: #f6f8fa; padding: 2px 4px; border-radius: 4px; }
  </style>
</head>
<body>
  <h1>Symphony</h1>
  <p>Running: {{ index .Counts "running" }} · Retrying: {{ index .Counts "retrying" }}</p>
  <h2>Running</h2>
  <table><thead><tr><th>Issue</th><th>Phase</th><th>Runtime</th><th>Idle</th><th>Last event</th><th>Stale</th><th>Session</th><th>Workspace</th></tr></thead><tbody>
  {{ range .Running }}<tr><td>{{ if .Issue.URL }}<a href="{{ .Issue.URL }}">{{ .Issue.Identifier }}</a>{{ else }}{{ .Issue.Identifier }}{{ end }}</td><td>{{ .Phase }}</td><td>{{ .SecondsRunning }}s</td><td>{{ .SecondsSinceLastEvent }}s</td><td>{{ .LastEvent }}</td><td>{{ if .PossiblyStalled }}stale{{ else }}active{{ end }}</td><td><code>{{ .SessionID }}</code></td><td><code>{{ .Workspace }}</code></td></tr>{{ end }}
  </tbody></table>
  <h2>Retrying</h2>
  <table><thead><tr><th>Issue</th><th>Attempt</th><th>Due</th><th>Error</th></tr></thead><tbody>
  {{ range .Retrying }}<tr><td>{{ .Identifier }}</td><td>{{ .Attempt }}</td><td>{{ .DueAt }}</td><td>{{ .Error }}</td></tr>{{ end }}
  </tbody></table>
  <p>JSON: <a href="/api/v1/state">/api/v1/state</a></p>
</body>
</html>`))

func ListenAddr(port int) string {
	return fmt.Sprintf("127.0.0.1:%d", port)
}
