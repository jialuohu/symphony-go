# Operations

## Planner-Side Linear Issue Creation

Use `symphony issue create` when Codex intentionally routes a decomposed task batch to
Symphony. Do not ask workers to create additional Linear issues from inside an issue workspace.

1. Confirm the work belongs on the Symphony lane: at least three independent, testable tasks or a
   durable unattended batch.
2. Confirm `WORKFLOW.md` has the intended `tracker.project_slug`, `tracker.team_key`,
   `tracker.required_labels`, and first runnable `tracker.active_states` value.
3. Dry-run the issue payload:

   ```bash
   source $HOME/.config/symphony/env
   symphony issue create \
     --workflow $HOME/codes/symphony-go/WORKFLOW.md \
     --title "Pilot: document focused orchestration task" \
     --acceptance "Update only docs/operations.md with the requested checklist" \
     --verify "go test ./..." \
     --dry-run
   ```

4. If the payload has clear acceptance criteria and the right labels/state, rerun without
   `--dry-run` to create the Linear issue.
5. Start the Symphony daemon only after all intended issues are created and reviewed for scope.

## Pilot run

Use low-risk Linear issues for local pilot runs before widening the scope.

1. Choose one or two issues with clear acceptance criteria, non-overlapping file scope, and a
   verification command.
2. Add only the labels and active state configured in `WORKFLOW.md`, such as `codex-ready`,
   `symphony`, and `Todo`.
3. Confirm `agent.max_concurrent_agents` is `2`, `agent.max_concurrent_agents_by_state.Todo`
   is `2`, `agent.max_concurrent_agents_by_state.In Progress` is `2`, and the workspace hooks
   copy only this repo.
4. Start the local worker from the repository root:

   ```bash
   export LINEAR_API_KEY="<your-linear-api-key>"
   go run ./cmd/symphony --port 4000 ./WORKFLOW.md
   ```

5. Check the loopback dashboard at `http://127.0.0.1:4000/` and the JSON state at
   `http://127.0.0.1:4000/api/v1/state` while the issue runs.
6. Stop after that issue reports its change summary and verification result.

## Manual State API Checklist

During a manual pilot, refresh `http://127.0.0.1:4000/api/v1/state` and check:

1. `counts.running` matches the number of active worker sessions you expect.
2. Each `running` row has the expected `issue.identifier`.
3. Each running row's `phase` is one of `starting`, `running`, or `finalizing`, and matches the
   worker's observed progress.
4. Each running row has the expected isolated `workspace` path, such as
   `$HOME/symphony-workspaces/<issue-key>`.
5. `retrying` is empty unless a retry is expected; if present, each row has the issue identifier,
   attempt, due time, and error needed to decide whether to wait or intervene.
6. After the worker finishes, refresh again and confirm `counts.running` drops and no stale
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

## Crash/Restart Recovery Pilot Checklist

Symphony stores scheduler state at `<logs-root>/orchestrator-state.json`; `--logs-root` defaults to
`./log`. Use the same workflow file and logs root for the whole pilot.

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

## Linear Board Verification

Before a Symphony pilot, verify the Linear control-plane view without creating or editing Linear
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

Use live PR handoff only for a pilot issue with explicit file scope and a clear verification command.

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

SSH worker tests can use Docker-based disposable workers or real hosts through
`SYMPHONY_LIVE_SSH_WORKER_HOSTS`.

## SSH Worker Readiness

Keep SSH workers disabled unless a live worker route is available.

1. Prefer a disposable Docker SSH worker for local e2e validation.
2. If Docker is unavailable, set `SYMPHONY_LIVE_SSH_WORKER_HOSTS` to one or more real hosts that can
   run `bash`, `ssh -T`, and the configured `codex.command` without interactive authentication.
3. Run the SSH unit coverage before any live pilot:

   ```bash
   GOCACHE=/private/tmp/symphony-go-build-cache go test -count=1 ./internal/sshworker ./internal/agent
   ```

4. Use a temporary workflow with `worker.ssh_hosts` and
   `worker.max_concurrent_agents_per_host: 1`.
5. Confirm the worker uses the SSH command path, the remote workspace path is correct, saturated
   hosts do not silently fall back to local execution, and unavailable SSH exits with a structured
   capacity or connection error.

## Codex App-Server Schema Drift

Run the schema drift check before live pilots after upgrading the local Codex CLI:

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
- Tracker writes cover planner-side issue creation plus PR handoff comments and review-state
  transitions; broader Linear mutations are still left to explicit operator action or
  `linear_graphql`.
- The dashboard is intentionally minimal and observability-only.
- PR handoff is opt-in, draft-only, and intentionally does not auto-merge or auto-close issues.
