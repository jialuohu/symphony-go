# Operations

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

## Draft PR Handoff

Use PR handoff only for a pilot issue with explicit file scope. Keep `WORKFLOW.md` in manual mode
unless the run is intentionally testing `handoff.mode: github_pr`.

1. Set `handoff.mode: github_pr` in a temporary workflow or controlled branch.
2. Set `handoff.target_root` to the local source repo and use `handoff.include` or `handoff.all`.
3. Keep `handoff.github.draft: true` and `handoff.linear.review_state: In Review`.
4. Start Symphony and let the final successful worker turn publish the draft PR.
5. Confirm Linear receives a Symphony comment with the PR URL, branch, changed files, and Codex
   turn evidence.
6. Confirm the issue moves to `In Review`, then review and merge the PR manually.

To publish an already completed workspace manually:

```bash
go run ./cmd/symphony handoff \
  --workspace $HOME/symphony-workspaces/<issue-key> \
  --target $HOME/codes/symphony-go \
  --include docs/operations.md \
  --pr \
  --issue-key <issue-key> \
  --issue-title "Issue title"
```

PR handoff uses deterministic branch names and reuses an existing open PR for that branch when one
exists. It does not auto-merge, auto-close, or move Linear issues to `Done`.

## Live Tests

Live Linear tests should be skipped unless `LINEAR_API_KEY` is present. Use isolated projects and
issues and keep cleanup explicit.

SSH worker tests can use Docker-based disposable workers or real hosts through
`SYMPHONY_LIVE_SSH_WORKER_HOSTS`.

## Known V1 Limits

- Retry/session state is in memory and reconstructed only from tracker/filesystem state after restart.
- Tracker writes are typed only for PR handoff comments and review-state transitions; other writes
  are still left to Codex through `linear_graphql` and workflow prompts.
- The dashboard is intentionally minimal and observability-only.
- PR handoff is opt-in, draft-only, and intentionally does not auto-merge or auto-close issues.
