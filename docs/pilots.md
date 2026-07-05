# Pilots

## Normal Workflow Two-Worker Validation

Use this checklist to validate a two-worker dispatch through the normal `WORKFLOW.md` path.

- Confirm `WORKFLOW.md` is the active workflow file and still sets `agent.max_concurrent_agents: 2`.
- Start from two small `codex-ready` and `symphony` issues that can run without credentials or extra user input.
- Confirm each worker receives an isolated workspace under the configured `workspace.root`.
- Confirm both workers run through the normal `after_create`, `before_run`, and `codex app-server` path.
- Confirm each worker reports its issue key, changed files, verification command, result, and blockers.
- Treat the pilot as valid only after reviewing both worker reports and recording any dispatch, isolation, or verification failures.

## Parallel Worker Handoff Checklist

Use this checklist after a parallel Symphony run before applying worker output to the target repo.

- Confirm every finished worker reports its issue key, workspace path, changed files, and verification result.
- Review each workspace independently; do not apply output from stale, failed, or ambiguous workers.
- Generate a patch per worker with explicit `--include` paths for the files expected by that issue.
- Inspect each patch for unrelated changes, overlapping files, secrets, generated noise, and missing tests or docs.
- Resolve overlapping edits in the target repo deliberately before applying another worker's patch.
- Apply only reviewed patches, then rerun the target repo verification commands from the acceptance criteria.
- Record the applied workers, skipped workers, verification results, and any follow-up blockers in the pilot summary.
