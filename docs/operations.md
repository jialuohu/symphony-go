# Operations

## CLI-Created Linear Batch Runbook

Use `symphony issue create` when Codex intentionally turns a planned batch into Linear issues for
Symphony. This is planner-side control-plane work: workers must not create additional Linear issues
from inside an issue workspace.

### Scope the batch

1. Confirm the work belongs on the Symphony lane: at least three independent, testable tasks or a
   durable unattended batch.
2. Write one issue per independently reviewable change. Each issue needs explicit acceptance
   criteria, one verification command, non-overlapping file scope, and no credential or user-input
   dependency for the worker.
3. Confirm `WORKFLOW.md` has the intended `tracker.project_slug`, `tracker.team_key`,
   `tracker.required_labels`, first runnable `tracker.active_states` value, and concurrency caps.
4. Decide whether the new issues should be immediately runnable. Use the workflow's first active
   state for ready work; use `--state` with a non-active state only when intentionally parking a
   created issue for later review.
5. Stop before creation if labels, states, credentials, issue scope, or verification evidence are
   unclear.

### Dry-run every issue

Run a dry-run for each planned issue and review the JSON payload before any Linear mutation:

```bash
source $HOME/.config/symphony/env
symphony issue create \
  --workflow $HOME/codes/symphony-go/WORKFLOW.md \
  --title "Pilot: document focused orchestration task" \
  --acceptance "Update only docs/operations.md with the requested checklist" \
  --verify "go test ./..." \
  --dry-run
```

For longer issue bodies, prefer `--description-file` so acceptance criteria and verification stay
readable. The dry-run JSON must show the expected title, description, state, labels, team key, and
project slug. Keep the reviewed dry-run outputs in operator notes or terminal history as the batch
manifest; do not commit transient manifests.

### Create the reviewed batch

1. Rerun the reviewed commands without `--dry-run`, one issue at a time.
2. Capture each created issue's JSON output, especially `identifier`, `url`, `state`, `labels`, and
   `blocked_by`.
3. Confirm every created issue matches the batch manifest before creating the next one.
4. Do not start or restart the Symphony daemon until all intended issues are created and reviewed for
   scope.
5. If an issue is created with the wrong state, labels, scope, or verification command, stop the
   batch and fix the Linear control-plane state before creating more issues.

### Release and monitor

1. Confirm the Linear project contains only the intended runnable issues with the configured ready
   labels and active state.
2. Start the daemon from the repository root with the intended workflow and logs root.
3. Watch `http://127.0.0.1:4000/` and `http://127.0.0.1:4000/api/v1/state`.
4. Confirm `counts.running` never exceeds the configured global or per-state concurrency limits.
5. Confirm each running row maps to one expected issue identifier, session ID, and isolated
   workspace path.
6. Pause the batch before further handoff if a worker reports a blocker, changes files outside its
   issue scope, requests approval or user input, or leaves an unexpected retry row.

### Close out

1. Collect every worker report and compare it with the batch manifest.
2. Review and apply worker output one issue at a time with explicit `symphony handoff --include`
   paths.
3. Rerun that issue's verification command after each handoff.
4. After all handoffs are applied, run the batch-level verification command and check for unrelated
   changes before committing or moving issues to done.
5. Add a Linear comment to each issue with workspace path, changed file, verification output,
   commit hash, and push result, then move each issue to `Done`. Prefer the MCP closeout tools when
   they are visible: dry-run first, then call `symphony_add_linear_comment` or
   `symphony_move_linear_issue` with `dry_run: false` and `confirm: true`.

## MCP-First Reviewed Issue Creation Checklist

Use the Symphony MCP tools first when Codex is planning reviewed Linear issues for Symphony. The
MCP server is a planner/operator adapter; it is not the scheduler, and workers must not use it to
create follow-up Linear issues from inside an issue workspace.

1. Confirm each planned issue has a clear title, exact file scope, acceptance criteria, one
   verification command, and no credential or user-input dependency for the worker.
2. Use `symphony_create_issue_batch` for multi-issue plans, or `symphony_create_issue` for one
   issue, with the workflow path and default dry-run behavior.
3. Review every returned payload for project slug, team key, state, labels, title, body,
   acceptance criteria, verification command, and file-scope language.
4. Revise and dry-run again until the payload is the reviewed issue you intend to create.
5. Create live Linear issues only by rerunning the reviewed MCP call with `dry_run: false` and
   `confirm: true`.
6. Record each returned issue identifier and URL, then confirm the created issues match the reviewed
   dry-run payloads before refreshing or starting the scheduler.
7. Stop before any mutation if MCP tools or credentials are missing, issue scopes overlap, labels or
   states are unclear, or the verification command is not runnable.

Keep the CLI commands in this runbook as the fallback path. If the MCP server is not visible in the
current Codex thread, use the CLI directly rather than blocking the run on MCP setup.

## Production Run

Use scoped Linear issues with reviewed acceptance criteria before widening the runnable queue.

1. Choose the runnable issues with clear acceptance criteria, non-overlapping file scope, and a
   verification command.
2. Add only the labels and active state configured in `WORKFLOW.md`, such as `codex-ready`,
   `symphony`, and `Todo`.
3. Confirm `agent.max_concurrent_agents` is `4`, `agent.max_concurrent_agents_by_state.Todo`
   is `4`, `agent.max_concurrent_agents_by_state.In Progress` is `4`, and the workspace hooks
   copy only this repo.
4. Start the local worker from the repository root:

   ```bash
   export LINEAR_API_KEY="<your-linear-api-key>"
   go run ./cmd/symphony --port 4000 ./WORKFLOW.md
   ```

5. Check the loopback dashboard at `http://127.0.0.1:4000/` and the JSON state at
   `http://127.0.0.1:4000/api/v1/state` while the issue runs.
6. Continue until every expected worker reports its change summary and verification result, then
   review handoffs one issue at a time.

## Live Worker State API Checklist

During a live Symphony run, refresh `http://127.0.0.1:4000/api/v1/state` and check:

1. `counts.running` matches the number of active worker sessions you expect.
2. Each `running` row has the expected `issue.identifier`.
3. Each running row's `phase` is one of `starting`, `running`, or `finalizing`, and matches the
   worker's observed progress.
4. `seconds_running` increases with the worker runtime and is plausible for the issue's start time.
5. `seconds_since_last_event` stays within the expected idle window for the current phase.
6. `last_event` reflects recent worker activity; if it is stale or empty, inspect the worker logs.
7. `possibly_stalled` remains `false` for active workers; if it flips to `true`, pause handoff and
   inspect `last_event`, idle time, logs, and the issue workspace before intervening.
8. Each running row has the expected isolated `workspace` path, such as
   `$HOME/symphony-workspaces/<issue-key>`.
9. `retrying` is empty unless a retry is expected; if present, each row has the issue identifier,
   attempt, due time, and error needed to decide whether to wait or intervene.
10. After the worker finishes, refresh again and confirm `counts.running` drops and no stale
   workspace path remains in `running`.

## Parallel Dashboard State Checklist

During a parallel Symphony run, keep the loopback dashboard and JSON state open and check:

1. `Running` count matches the number of active worker sessions expected from the configured
   concurrency limit.
2. Each running issue has one row with the expected issue identifier, session ID, and isolated
   workspace path.
3. `Retrying` count and rows are empty unless a retry is expected; if present, each row has a clear
   attempt number, due time, and error.
4. `/api/v1/state` shows the same `counts`, `running`, and `retrying` state as the HTML dashboard.
5. Finished, blocked, or cancelled issues disappear from `running` after a refresh, and no stale
   workspace/session row remains for a completed worker.

## Crash/Restart Recovery Checklist

Symphony stores scheduler state at `<logs-root>/orchestrator-state.json`; `--logs-root` defaults to
`./log`. Use the same workflow file and logs root for the whole run.

1. Start one low-risk eligible issue and record `/api/v1/state` `running`, `retrying`, issue ID,
   attempt, session ID, and workspace path.
2. Stop the Symphony process while the worker is active, then restart it with the same workflow path
   and `--logs-root`.
3. Refresh `/api/v1/state` and confirm no stale `running` row remains for the interrupted session.
4. Confirm the interrupted issue becomes a due retry with the next attempt and
   `recovered_after_restart: previous worker interrupted`.
5. Confirm completed issue IDs from the same logs root are not dispatched again.
6. Confirm the interrupted workspace is still available for evidence unless the tracker has moved the
   issue to a terminal state and cleanup has removed it.

Recovery does not resume an old Codex process or app-server session. It reconciles tracker state and
starts a new worker attempt when the issue is still active and eligible.

## Always-On Daemon Checklist

Use the macOS per-user LaunchAgent for production operation only when the workflow will expose exactly the
intended runnable Linear issues.

1. Preflight the control plane: confirm `WORKFLOW.md` labels and active states match the run, and
   no unexpected issue is runnable.
2. Install the current binary and confirm port `4000` is not occupied by a non-Symphony process:

   ```bash
   make install-local
   lsof -nP -iTCP:4000 -sTCP:LISTEN
   ```

3. Install and start the LaunchAgent:

   ```bash
   symphony service install
   symphony service start
   symphony service status
   ```

4. Verify `http://127.0.0.1:4000/api/v1/state` or `symphony_state` returns the expected running,
   retrying, issue identifier, phase, and workspace rows.
5. During the run, refresh state after each worker transition and stop if an unexpected issue,
   stale running row, unexpected retry, approval request, or out-of-scope workspace appears.
6. Check logs under `~/.local/state/symphony` if launchd reports a failed start or state stops
   updating.
7. Stop or remove the LaunchAgent when production operation is complete or paused:

   ```bash
   symphony service stop
   symphony service uninstall
   ```

The plist lives at `~/Library/LaunchAgents/com.jialuohu.symphony.plist`, sources
`~/.config/symphony/env` at runtime, and does not embed secrets.

## Linear Board Verification

Before a Symphony run, verify the Linear control-plane view without creating or editing Linear
objects:

1. Open the Linear workspace `example-linear-workspace` and team `ABC`.
2. Confirm the project slug is still `replace-with-linear-project-slug`.
3. Confirm the project view renders as a Board.
4. Confirm board columns are grouped by Status.
5. Confirm board rows use No grouping.
6. Confirm completed issues are set to All.
7. Confirm empty columns are visible.

## Handoff

After a worker finishes, review the isolated workspace before copying anything back. Generate a
patch for specific files first:

```bash
go run ./cmd/symphony handoff \
  --workspace $HOME/symphony-workspaces/<issue-key> \
  --target $HOME/codes/symphony-go \
  --include docs/operations.md \
  --patch /tmp/<issue-key>.patch
```

Apply only reviewed files:

```bash
go run ./cmd/symphony handoff \
  --workspace $HOME/symphony-workspaces/<issue-key> \
  --target $HOME/codes/symphony-go \
  --include docs/operations.md \
  --apply
```

Use repeatable `--include` patterns for additional files. Use `--all` only after checking that the
workspace is not stale.

## Solo No-PR Handoff

Use this path when one maintainer is reviewing a finished worker and the issue does not need a
GitHub PR. The worker should report only the issue key, isolated workspace, changed files,
verification command, result, and blockers. It should not create branches, open PRs, push commits, or
modify Linear objects.

1. Confirm the worker report matches the issue scope and names the exact files expected for handoff.
2. Confirm the target repository has no unrelated local changes, or record why those changes are
   safe to keep while applying the worker output.
3. Generate one patch from the isolated workspace with explicit `--include` paths:

   ```bash
   go run ./cmd/symphony handoff \
     --workspace $HOME/symphony-workspaces/<issue-key> \
     --target $HOME/codes/symphony-go \
     --include docs/operations.md \
     --patch /tmp/<issue-key>.patch
   ```

4. Inspect the patch. Text changes use git-style `a/` and `b/` paths, so the patch can be checked
   from the target repository before applying anything:

   ```bash
   sed -n '1,220p' /tmp/<issue-key>.patch
   git apply --check /tmp/<issue-key>.patch
   ```

   Binary differences remain review-only summaries.

5. Apply the reviewed file through Symphony's scoped handoff command:

   ```bash
   go run ./cmd/symphony handoff \
     --workspace $HOME/symphony-workspaces/<issue-key> \
     --target $HOME/codes/symphony-go \
     --include docs/operations.md \
     --apply
   ```

6. Rerun the issue verification command from the target repository.
7. Review `git status --short` and `git diff --check`, then commit directly to the maintainer branch
   with a message that names the issue key and outcome.

If the patch contains unrelated files, fails to apply cleanly, or the target verification command
fails, stop and resolve the mismatch before committing. Do not switch to PR handoff unless the
maintainer intentionally changes the route.

## Five-Issue Scale Pilot Handoff Checklist

Use this checklist after a five-issue scale pilot finishes and before applying worker output to the
target repository.

1. Collect all five worker reports and confirm each report names the issue key, isolated workspace,
   changed files, verification command, result, and blockers.
2. Confirm each changed file is inside that issue's scope, then group reports by path to identify
   overlaps or ordering dependencies.
3. Stop before applying anything if a worker reports a blocker, an unexpected file, a failed
   verification command, or an overlapping edit without a clear review order.
4. Generate and inspect one patch per issue with explicit `--include` paths from the worker report.
5. From the target repository, run `git apply --check` for the reviewed patch, then apply that issue
   through `go run ./cmd/symphony handoff --apply` with the same explicit includes.
6. Rerun that issue's verification command after each apply and record the result before reviewing
   the next issue.
7. After all five handoffs are applied, run the pilot-level verification command, check
   `git status --short` and `git diff --check`, then commit or continue review manually.

## Live Draft PR Handoff Checklist

Use live PR handoff only for a scoped issue with explicit file scope and a clear verification command.

1. Confirm the workflow is intentionally running `handoff.mode: github_pr`, with `target_root`,
   `include` or `all`, `github.draft: true`, and `linear.review_state` set.
2. Confirm the worker reports the issue key, isolated workspace path, changed files, verification
   command, result, and any blockers.
3. Confirm the selected files match the issue scope before Symphony publishes the draft PR.
4. Confirm Linear receives the Symphony PR comment with the PR URL, branch, changed files, and
   Codex turn evidence.
5. Confirm the issue moves to the configured review state, then review and merge manually.

PR handoff uses deterministic branch names and reuses an existing open PR for that branch when one
exists. It does not auto-merge, auto-close, or move Linear issues to `Done`.

## Live Tests

Live Linear tests should be skipped unless `LINEAR_API_KEY` is present. Use isolated projects and
issues and keep cleanup explicit.

SSH worker tests can use localhost SSH, Docker-based disposable workers, or real hosts. The current
live test starts a disposable localhost `sshd` and writes temporary host/client keys, SSH config,
and `known_hosts`, so it does not mutate `~/.ssh`.

## SSH Worker Readiness

Keep SSH workers disabled unless a live worker route is available.

1. Run the SSH unit coverage before any live remote-worker run:

   ```bash
   GOCACHE=/private/tmp/symphony-go-build-cache go test -count=1 ./internal/sshworker ./internal/agent
   ```

2. Run the localhost live transport test when the Mac has unattended localhost SSH access:

   ```bash
   GOCACHE=/private/tmp/symphony-go-build-cache \
     go test -tags live -run TestLiveSSHWorkerLocalhost ./internal/live
   ```

3. Prefer a disposable Docker SSH worker or one real host for remote-pool e2e validation after
   localhost passes.
4. Use a temporary workflow with `worker.ssh_hosts` and
   `worker.max_concurrent_agents_per_host: 1`.
5. Confirm the worker uses the SSH command path, the remote workspace path is correct, saturated
   hosts do not silently fall back to local execution, and unavailable SSH exits with a structured
   capacity or connection error.

## Codex App-Server Schema Drift

Run the schema drift check before production worker runs after upgrading the local Codex CLI:

```bash
make codex-schema-check
```

The check runs `codex app-server generate-json-schema` into a temporary directory and compares the
result with `schemas/codex-app-server`. If it fails, review the schema diff before running workers;
either regenerate fixtures intentionally or update `internal/codex` for protocol changes.

## Known V1 Limits

- Scheduler state is local to one Symphony daemon's logs root; do not run multiple daemons against
  the same Linear scope as if this were distributed locking.
- Restart recovery does not resume an in-flight Codex process; interrupted active workers become
  retry candidates after tracker reconciliation.
- Tracker writes cover planner-side issue creation, MCP closeout comments, MCP state transitions,
  and PR handoff comments/review-state transitions; broader Linear editing remains explicit
  operator action or `linear_graphql`.
- The dashboard is intentionally minimal and observability-only.
- PR handoff is opt-in, draft-only, and intentionally does not auto-merge or auto-close issues.
