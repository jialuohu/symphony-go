# Readiness

## Status

Symphony Go is production-ready for trusted solo local use in controlled repositories as of July 5,
2026. It is not a distributed service and should not be run as multiple competing daemons against
the same Linear scope.

The ready path is local execution with Linear as the control plane and manual handoff by default.
SSH workers are live-proven over localhost SSH and should still be validated per remote host pool
before unattended remote work.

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
| Linear tracker writes | Yes | Yes | Yes | Typed writes cover PR handoff comments, review-state transitions, MCP closeout comments, and MCP state moves. |
| Linear issue creation | Yes | Yes | Yes | `symphony issue create` uses workflow project/team/label/state defaults; live-proven by `ABC-23`. |
| Workspace isolation | Yes | Yes | Yes | Per-issue workspaces, sanitized issue paths, hooks, and cleanup safety are covered. |
| Codex app-server stdio client | Yes | Yes | Yes | Uses JSONL/JSON-RPC over stdio and blocks unexpected approval/user-input stalls. |
| `linear_graphql` client-side tool | Yes | Yes | Pilot-proven | Uses configured Linear auth and returns structured failures. |
| Global and per-state concurrency | Yes | Yes | Yes | Production default is four local workers; live runs have covered multi-worker queue behavior. |
| Retry and reconciliation | Yes | Yes | Yes | Includes finalizing handoff race fix and retry cleanup. |
| Restart recovery | Yes | Yes | Yes | Live-proven by `ABC-17`; interrupted active worker recovered as attempt 1 and completed without stale running or retry rows. |
| Manual handoff | Yes | Yes | Yes | Default for solo-maintainer operation. |
| GitHub draft PR handoff | Yes | Yes | Yes | Opt-in only; draft PR, Linear comment, and review-state transition are covered. |
| HTTP observability | Yes | Yes | Yes | Loopback dashboard and `/api/v1/state` expose snake_case issue fields and worker phases. |
| Codex MCP adapter | Yes | Yes | Yes | Optional stdio MCP server exposes issue creation, daemon state/refresh, handoff summary, and Linear closeout tools. |
| SSH workers | Yes | Yes | Yes | Live-proven over disposable localhost `sshd` using temporary keys, SSH config, and `known_hosts`; validate each remote host pool before unattended use. |
| macOS LaunchAgent daemon | Yes | Yes | Yes | `symphony service install/start/status` runs a per-user LaunchAgent on port `4000` without embedding secrets. |
| CI gates | Yes | N/A | Yes | GitHub Actions `CI` runs `make verify` on pushes to `main` and pull requests. |
| Local packaging/install | Yes | N/A | Yes | `make verify`, `make install-local`, and installed CLI help smoke are verified locally. |
| Codex protocol drift check | Yes | N/A | Yes | `make codex-schema-check` compares canonical generated schemas with committed fixtures. |

## Final Readiness Audit

Before widening production use, confirm:

- Every non-limit row in the readiness matrix has current implementation, test, and live evidence.
- Any row without live evidence is called out as a limit or separately validated capability.
- `go test ./...`, `make verify`, and `make codex-schema-check` pass from a clean local run.
- At least one live Linear-to-Codex-to-handoff run completes without unexpected approval or
  user-input stalls.
- Restart recovery has current evidence showing no stale running or retrying workers after recovery.
- Manual handoff and opt-in draft PR handoff evidence are current; no auto-merge or automatic
  `Done` transition is enabled.
- CLI-created batch orchestration has evidence for the full loop before it is used for a larger
  Linear batch: reviewed issue payloads, live issue keys, daemon pickup, worker isolation, scoped
  handoff, final verification, and clean terminal scheduler state.
- Codex MCP adapter has fresh-thread tool-list evidence, unit evidence for scoped handoff summaries,
  and live closeout evidence before it replaces CLI commands in production operation.
- Operational limits are explicit: one daemon per Linear scope/logs root, observability-only
  dashboard, and per-host SSH validation before remote worker pools.

## Symphony MCP Readiness Criteria

- Fresh-thread visibility: after install or setup changes, a new Codex thread can list
  `symphony_create_issue`, `symphony_create_issue_batch`, `symphony_state`, `symphony_refresh`,
  `symphony_handoff_summary`, `symphony_add_linear_comment`, and `symphony_move_linear_issue`.
- Handoff-summary readiness: unit coverage verifies selected worker workspace changes, excludes
  unselected files, and can include a git-style patch; applying changes remains a reviewed manual
  handoff step.
- Closeout-tool readiness: both closeout tools have dry-run evidence, live calls require
  `dry_run: false` and `confirm: true`, and read-only Linear evidence confirms the final comment
  or state change.
- Worker boundary: issue creation and closeout tools remain planner/operator tools; workers report
  evidence and blockers instead of creating follow-up Linear mutations from issue workspaces.

## V1 Limits

- Scheduler state is local to one logs root and is not distributed locking.
- Restart recovery retries interrupted active workers; it does not resume old Codex processes.
- The dashboard is observability-only.
- Planner-side issue creation is a controlled CLI path, not worker autonomy.
- MCP is a thin planner/operator adapter over the existing CLI/backend; it is not a distributed
  scheduler or worker runtime.
- PR handoff is draft-only and does not auto-merge or move issues to `Done`.
- SSH workers are not distributed locking; validate one route per remote worker pool before use.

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

### MCP Handoff Summary And Closeout Tools

- Issue: `ABC-28` (`Pilot: validate MCP closeout tools`)
- Evidence:
  - `symphony_handoff_summary` is unit-tested for selected workspace changes, change count, changed
    path reporting, and optional patch output before manual handoff.
  - Installed MCP `tools/list` exposed `symphony_add_linear_comment` and
    `symphony_move_linear_issue`.
  - `symphony_add_linear_comment` dry-run returned without calling Linear, then live comment
    creation succeeded with `dry_run: false` and `confirm: true`.
  - `symphony_move_linear_issue` dry-run returned without calling Linear, then live state transition
    to `Done` succeeded with `dry_run: false` and `confirm: true`.
  - A read-only Linear GraphQL query confirmed `ABC-28` state `Done` and the MCP-posted evidence
    comment.

### Three-Issue Always-On Batch And MCP Visibility

- Issues:
  - `ABC-29` (`docs/operations.md`)
  - `ABC-30` (`docs/readiness.md`)
  - `ABC-31` (`README.md`)
- Evidence:
  - Installed `symphony mcp` `tools/list` returned all eight Symphony tools, including
    `symphony_workflow_init`, `symphony_add_linear_comment`, and `symphony_move_linear_issue`.
  - The active Codex thread still exposed the older five-tool namespace; exact tool discovery for
    the closeout tools returned no results, so closeout used the installed MCP server fallback.
  - Fresh-thread verification could not be completed from this runtime because the app exposed a
    `create_thread` schema but returned `No handler registered for tool: create_thread`.
  - The always-on LaunchAgent picked up the three reviewed `Todo` issues, ran two workers first, then
    started the third when capacity opened.
  - Final daemon state returned `counts.running == 0` and `counts.retrying == 0`.

### Fresh-Thread MCP Visibility Recheck

- Date: 2026-07-05
- Evidence:
  - `codex-toolbox` setup refreshed `symphony-tools@jialuo-codex-toolbox` and confirmed there is no
    direct `[mcp_servers.symphony]` override in `$HOME/.codex/config.toml`.
  - `codex plugin list --marketplace jialuo-codex-toolbox --json` reported
    `symphony-tools` installed and enabled.
  - `codex mcp get symphony` reported the plugin-managed wrapper with prompt-gated mutating tools.
  - Installed `symphony mcp` `tools/list` returned all eight Symphony tools, including
    `symphony_workflow_init`, `symphony_add_linear_comment`, and `symphony_move_linear_issue`.
  - Installed `symphony mcp` dry-ran `symphony_create_issue` and produced the expected payload for
    project slug `replace-with-linear-project-slug`, team `ABC`, labels `codex-ready` and `symphony`, state `Todo`, and
    no Linear mutation.
  - The active Codex thread still discovered only the older five-tool namespace; exact tool
    discovery for `symphony_add_linear_comment` and `symphony_move_linear_issue` returned no tools.
  - Programmatic fresh-thread creation could not be completed from this runtime because
    `list_projects` and `create_thread` both returned `No handler registered for tool`.
- Follow-up after Codex restart:
  - `tool_search` exposed all eight plugin-provided Symphony tools in the active Codex thread,
    including `symphony_workflow_init`, `symphony_add_linear_comment`, and
    `symphony_move_linear_issue`.
  - `symphony_state` returned `counts.running == 0` and `counts.retrying == 0`.
  - `symphony_create_issue` dry-run produced the expected payload for project slug `replace-with-linear-project-slug`,
    team `ABC`, labels `codex-ready` and `symphony`, state `Todo`, and no Linear mutation.
- Decision: the installed MCP server, toolbox setup, and Codex in-thread MCP discovery are ready
  after a Codex restart. Use the plugin-provided MCP tools as the primary planner/operator path;
  keep the installed `symphony mcp` JSON-RPC path as a fallback for runtime discovery regressions.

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
- Live e2e verification:
  `GOCACHE=/private/tmp/symphony-go-build-cache go test -tags live -run TestLiveSSHWorkerLocalhost ./internal/live`
  passed.
- Evidence:
  - The live test started a disposable localhost `sshd`, generated temporary host/client keys, and
    generated a temporary SSH config plus temporary `known_hosts` from `ssh-keyscan` without
    modifying `~/.ssh`.
  - The worker launched a fake Codex app-server through the real `ssh -T ... bash -lc ...` command
    path.
  - The worker wrote an isolated workspace side effect containing `SSH_CONNECTION`, proving the
    fake app-server ran under SSH rather than local fallback.
  - Final scheduler state had no stale running or retrying rows.
- Decision: SSH workers are live-proven for localhost transport; validate each remote worker pool
  route before unattended remote execution.

### macOS LaunchAgent

- Plist: `$HOME/Library/LaunchAgents/com.jialuohu.symphony.plist`
- Logs root: `$HOME/.local/state/symphony`
- Workflow: `$HOME/codes/symphony-go/WORKFLOW.md`
- Evidence:
  - Preflight showed port `4000` free and zero runnable `Todo`/`In Progress` issues with
    `codex-ready` and `symphony` labels.
  - `symphony service install` wrote the per-user plist.
  - `symphony service start` succeeded.
  - `symphony service status` reported `state = running`.
  - `http://127.0.0.1:4000/api/v1/state` returned `counts.running == 0` and
    `counts.retrying == 0`.
  - LaunchAgent arguments source `$HOME/.config/symphony/env` at runtime and
    do not embed Linear secrets.
