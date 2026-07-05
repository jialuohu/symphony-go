# Readiness

## Status

Symphony Go is V1-ready for trusted solo local use as of July 5, 2026. It is not a distributed
service and should not be run as multiple competing daemons against the same Linear scope.

The ready path is local execution with Linear as the control plane and manual handoff by default.
SSH workers remain pilot-only until a disposable Docker worker or real SSH host is available for
e2e validation.

## Evidence Levels

- Implemented: code exists for the behavior.
- Unit-tested: automated tests cover expected success and failure cases.
- Live-proven: behavior has been exercised against real Linear, Codex, GitHub, or SSH
  infrastructure.
- Known limit: intentionally not part of V1.

## Readiness Matrix

| Area | Implemented | Unit-tested | Live-proven | Notes |
| --- | --- | --- | --- | --- |
| Workflow parsing and prompt rendering | Yes | Yes | Yes | `WORKFLOW.md` and examples parse YAML front matter and strict prompt templates. |
| Linear tracker reads | Yes | Yes | Yes | Candidate fetch, refresh, pagination, labels, blockers, and GraphQL errors are covered. |
| Linear tracker writes | Partial | Yes | Yes | Typed writes currently cover PR handoff comments and review-state transitions. |
| Linear issue creation | Yes | Yes | Yes | `symphony issue create` uses workflow project/team/label/state defaults; live-proven by `ABC-23`. |
| Workspace isolation | Yes | Yes | Yes | Per-issue workspaces, sanitized issue paths, hooks, and cleanup safety are covered. |
| Codex app-server stdio client | Yes | Yes | Yes | Uses JSONL/JSON-RPC over stdio and blocks unexpected approval/user-input stalls. |
| `linear_graphql` client-side tool | Yes | Yes | Pilot-proven | Uses configured Linear auth and returns structured failures. |
| Global and per-state concurrency | Yes | Yes | Yes | Live pilots have covered two-worker and three-issue queue behavior. |
| Retry and reconciliation | Yes | Yes | Yes | Includes finalizing handoff race fix and retry cleanup. |
| Restart recovery | Yes | Yes | Yes | Live-proven by `ABC-17`; interrupted active worker recovered as attempt 1 and completed without stale running or retry rows. |
| Manual handoff | Yes | Yes | Yes | Default for solo-maintainer operation. |
| GitHub draft PR handoff | Yes | Yes | Yes | Opt-in only; draft PR, Linear comment, and review-state transition are covered. |
| HTTP observability | Yes | Yes | Yes | Loopback dashboard and `/api/v1/state` expose snake_case issue fields and worker phases. |
| Codex MCP adapter | Yes | Yes | No | Optional stdio MCP server exposes issue creation, daemon state/refresh, and handoff summary tools; live Codex MCP visibility still needs a local install smoke. |
| SSH workers | Yes | Yes | No | Pilot-only until disposable Docker or real-host e2e is available; local execution remains the default ready path. |
| CI gates | Yes | N/A | Yes | GitHub Actions `CI` runs `make verify` on pushes to `main` and pull requests. |
| Local packaging/install | Yes | N/A | Yes | `make verify`, `make install-local`, and installed CLI help smoke are verified locally. |
| Codex protocol drift check | Yes | N/A | Yes | `make codex-schema-check` compares canonical generated schemas with committed fixtures. |

## Final Readiness Audit

Before declaring V1 ready, confirm:

- Every non-limit row in the readiness matrix has current implementation, test, and live evidence.
- Any row without live evidence is called out as a V1 limit or pilot-only capability.
- `go test ./...`, `make verify`, and `make codex-schema-check` pass from a clean local run.
- At least one live Linear-to-Codex-to-handoff pilot completes without unexpected approval or
  user-input stalls.
- Restart recovery has current evidence showing no stale running or retrying workers after recovery.
- Manual handoff and opt-in draft PR handoff evidence are current; no auto-merge or automatic
  `Done` transition is enabled.
- CLI-created batch orchestration has evidence for the full loop before it is used for a larger
  Linear batch: reviewed issue payloads, live issue keys, daemon pickup, worker isolation, scoped
  handoff, final verification, and clean terminal scheduler state.
- Codex MCP adapter has local install and in-thread visibility evidence before it replaces CLI
  commands in a live pilot.
- Operational limits are explicit: one daemon per Linear scope/logs root, observability-only
  dashboard, and SSH workers pilot-only until e2e evidence exists.

## V1 Limits

- Scheduler state is local to one logs root and is not distributed locking.
- Restart recovery retries interrupted active workers; it does not resume old Codex processes.
- The dashboard is observability-only.
- Planner-side issue creation is a controlled CLI path, not worker autonomy.
- MCP is a thin planner/operator adapter over the existing CLI/backend; it is not a distributed
  scheduler or worker runtime.
- PR handoff is draft-only and does not auto-merge or move issues to `Done`.
- SSH workers remain pilot-only until e2e evidence is recorded here.

## Live Pilot Evidence

### Restart Recovery

- Issue: `ABC-17` (`Pilot: verify restart recovery workflow`)
- Logs root: `/private/tmp/symphony-restart-pilot-log`
- Workspace: `$HOME/symphony-workspaces/ABC-17`
- State file: `/private/tmp/symphony-restart-pilot-log/orchestrator-state.json`
- Evidence:
  - Before interruption, `/api/v1/state` showed one running row for `ABC-17` with phase `running`.
  - The persisted state file recorded `ABC-17` as a running worker with attempt `0`.
  - After daemon restart with the same logs root, the persisted state recorded `ABC-17` as a new
    running attempt `1`.
  - The worker completed and `/api/v1/state` returned `counts.running == 0` and
    `counts.retrying == 0`.
  - The final state file recorded the issue ID in `completed`.
- Accepted output commit: `47feda2 ABC-17: document restart recovery pilot`

### Five-Issue Scale Pilot

- Issues:
  - `ABC-18` (`docs/pilots.md`)
  - `ABC-19` (`docs/operations.md`)
  - `ABC-20` (`docs/readiness.md`)
  - `ABC-21` (`WORKFLOW.example.md`)
  - `ABC-22` (`README.md`)
- Logs root: `/private/tmp/symphony-scale-pilot-log`
- Workspaces: `$HOME/symphony-workspaces/ABC-18` through
  `$HOME/symphony-workspaces/ABC-22`
- Evidence:
  - Initial `/api/v1/state` showed exactly two running workers: `ABC-18` and `ABC-19`.
  - `ABC-20`, then `ABC-21`, then `ABC-22` started as prior workers finished and capacity opened.
  - `counts.running` never exceeded `2`.
  - `counts.retrying` stayed `0` throughout the run.
  - Final `/api/v1/state` returned `counts.running == 0` and `counts.retrying == 0`.
  - The final state file recorded all five issue IDs in `completed`.
- Accepted output commit: `2136dcf docs: record five-issue scale pilot workflow`

### Planner-Side Issue Creation

- Issue: `ABC-23` (`Pilot: verify Symphony issue creation CLI`)
- Evidence:
  - `symphony issue create` created the issue through `WORKFLOW.md` defaults for project slug
    `replace-with-linear-project-slug`, team `ABC`, labels `codex-ready` and `symphony`, and state `In Review`.
  - The live issue was intentionally created in a non-active state so no worker could pick it up.
  - A Linear comment recorded the creation evidence, then the issue was moved to `Done`.

### CLI-Created Batch Orchestration Criteria

Treat a CLI-created batch as live-proven only when the recorded evidence covers the full
planner-to-worker-to-handoff loop:

- The reviewed `symphony issue create --dry-run` payload or final create command for each issue,
  including workflow path, team, project, labels, active state, acceptance criteria, and
  verification command.
- The resulting Linear issue keys, titles, states, and labels before starting or refreshing the
  daemon.
- `/api/v1/state` observations showing that Symphony picked up only the intended ready issues,
  respected the configured global and per-state concurrency, and assigned isolated workspace paths.
- Each worker report, including issue key, workspace path, changed files, verification command,
  verification result, and any blocker.
- Scoped handoff evidence for each worker output, including reviewed include paths, patch or apply
  command, and any `git apply --check` or equivalent target-repo check used before applying.
- Final target-repo verification after all accepted handoffs, using the pilot-level command from
  the issue acceptance criteria.
- Final scheduler state showing no stale `running` rows, no unexpected `retrying` rows, and no
  worker-created follow-up Linear issues.

### Local Packaging And Install

- Verification:
  - `GOCACHE=/private/tmp/symphony-go-build-cache make verify` passed.
  - `GOCACHE=/private/tmp/symphony-go-build-cache make install-local` installed
    `$HOME/.local/bin/symphony`.
  - `symphony handoff --help` printed usage and exited successfully.

### CI

- Workflow: `.github/workflows/ci.yml`
- Passing runs observed during readiness setup: `28730864706`, `28731179586`, `28731219767`.
- Evidence: the `verify` job completed `make verify` successfully on pushed `main` commits.
- Non-blocking annotations:
  - `actions/checkout@v4` and `actions/setup-go@v5` currently show a Node 20 deprecation warning
    while GitHub forces Node 24.
  - `macos-latest` has a runner-image migration notice.

### Codex App-Server Schema Drift

- Local Codex CLI: `codex-cli 0.142.5`
- Verification: `make codex-schema-check` passed.
- Evidence: the check regenerated app-server JSON schemas into a temporary directory and compared
  canonical JSON against `schemas/codex-app-server`.
- Note: Codex printed a non-blocking PATH-alias warning in the sandbox; schema generation and
  comparison still completed successfully.

### SSH Workers

- Unit verification: `GOCACHE=/private/tmp/symphony-go-build-cache go test -count=1 ./internal/sshworker ./internal/agent` passed.
- Live e2e status: not available on this Mac during readiness setup.
- Evidence:
  - Docker daemon/socket was unavailable at `$HOME/.docker/run/docker.sock`.
  - `SYMPHONY_LIVE_SSH_WORKER_HOSTS` was unset.
  - Localhost SSH was reachable only far enough to fail unattended authentication with
    `Permission denied (publickey,password,keyboard-interactive)`.
- Decision: SSH workers are implemented and unit-tested, but remain pilot-only until a disposable
  Docker worker or real configured SSH host is available.
