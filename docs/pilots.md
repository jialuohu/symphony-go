# Pilot Evidence Checklists

These checklists preserve earlier validation patterns. Current production operation uses the
four-worker defaults in `WORKFLOW.md`; use these only when intentionally reproducing an older
limited-capacity validation.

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

## CLI-Created Linear Batch Pilot Checklist

Use this checklist to validate a Linear batch where Codex created the issues through `symphony issue create`.

- Prepare a small set of independent, low-risk tasks with one concrete acceptance criterion and one verification command each.
- Review the `symphony issue create --dry-run` payload for every task before creating live Linear issues.
- Create the issues only through the CLI, then record each issue key, URL, title, acceptance criterion, and verification command.
- Confirm each issue inherited the `WORKFLOW.md` team, project, labels, and initial active state with no extra Linear objects created.
- Dispatch only the CLI-created issue keys and confirm each worker starts in its own isolated workspace.
- Confirm each worker reports changed files, verification result, blockers, and no out-of-scope Linear mutations.
- Mark the pilot valid only after all created issues reach a reviewable terminal state and the batch summary lists any dispatch, isolation, or verification gaps.

## Three-Issue Queue Checklist

Use this checklist to validate a manual pilot where three ready issues are queued, two workers run immediately, and the third waits for capacity.

- Prepare three low-risk issues with `codex-ready` and `symphony` labels, clear acceptance criteria, and no credential or user-input dependencies.
- Confirm the run is limited to two concurrent workers before dispatching the three-issue queue.
- Observe `/api/v1/state` after dispatch and record `counts.running`, each active `issue.identifier`, and each worker `phase`.
- Confirm exactly two workers are running while the third issue remains queued or pending for capacity.
- Let one worker finish or fail, then confirm the waiting issue starts only after capacity is available.
- If the waiting issue does not start, record the observed `phase`, retry the queue dispatch or worker start, and capture the new `/api/v1/state` values.
- Mark the pilot valid only after recording the two-running/one-waiting behavior, the retrying outcome if needed, and each worker's final verification result.

## Five-Issue Scale Pilot Checklist

Use this checklist to validate dispatch and queue behavior when five ready issues are queued for a two-worker Symphony scale pilot.

- Prepare five low-risk issues with `codex-ready` and `symphony` labels, clear acceptance criteria, and no credential or user-input dependencies.
- Confirm the run is limited to two concurrent workers before dispatching the five-issue queue.
- Dispatch all five issues and record `/api/v1/state` with `counts.running`, active `issue.identifier` values, and each worker `phase`.
- Confirm exactly two workers run immediately and the remaining three issues stay out of `running` until capacity opens.
- After each worker finishes or fails, confirm one waiting issue starts only when capacity becomes available and total running workers never exceeds two.
- Record the observed start order, final state, verification result, and blockers for all five issues.
- Mark the pilot valid only after confirming all five issues reached a terminal worker state with no dispatch, queue, isolation, or verification gaps.
