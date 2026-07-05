# Pilots

## Two-Worker Symphony Run Checklist

Use this checklist to validate a pilot that dispatches exactly two Symphony workers.

- Prepare two low-risk issues with `codex-ready` and `symphony` labels, clear acceptance criteria, and no credential or user-input dependencies.
- Confirm `WORKFLOW.md` is active and sets `agent.max_concurrent_agents: 2`.
- Start one run and record the observed running count, issue keys, states, and workspace paths.
- Verify both workers run through the normal `after_create`, `before_run`, and `codex app-server` path.
- Confirm each worker uses a separate workspace and changes only files allowed by its issue.
- Confirm each worker reports changed files, verification command, result, and blockers.
- Mark the pilot valid only after reviewing both worker reports and recording any dispatch, isolation, or verification failures.

## Parallel Worker Handoff Checklist

Use this checklist after a parallel Symphony run before applying worker output to the target repo.

- Confirm every finished worker reports its issue key, workspace path, changed files, and verification result.
- Review each workspace independently; do not apply output from stale, failed, or ambiguous workers.
- Generate a patch per worker with explicit `--include` paths for the files expected by that issue.
- Inspect each patch for unrelated changes, overlapping files, secrets, generated noise, and missing tests or docs.
- Resolve overlapping edits in the target repo deliberately before applying another worker's patch.
- Apply only reviewed patches, then rerun the target repo verification commands from the acceptance criteria.
- Record the applied workers, skipped workers, verification results, and any follow-up blockers in the pilot summary.
