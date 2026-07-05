# Pilots

## Parallel Worker Handoff Checklist

Use this checklist after a parallel Symphony run before applying worker output to the target repo.

- Confirm every finished worker reports its issue key, workspace path, changed files, and verification result.
- Review each workspace independently; do not apply output from stale, failed, or ambiguous workers.
- Generate a patch per worker with explicit `--include` paths for the files expected by that issue.
- Inspect each patch for unrelated changes, overlapping files, secrets, generated noise, and missing tests or docs.
- Resolve overlapping edits in the target repo deliberately before applying another worker's patch.
- Apply only reviewed patches, then rerun the target repo verification commands from the acceptance criteria.
- Record the applied workers, skipped workers, verification results, and any follow-up blockers in the pilot summary.
