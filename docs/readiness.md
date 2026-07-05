# Readiness

## Status

Symphony Go is V1-ready for trusted solo local use when the checks below are green. It is not a
distributed service and should not be run as multiple competing daemons against the same Linear
scope.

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
| Workspace isolation | Yes | Yes | Yes | Per-issue workspaces, sanitized issue paths, hooks, and cleanup safety are covered. |
| Codex app-server stdio client | Yes | Yes | Yes | Uses JSONL/JSON-RPC over stdio and blocks unexpected approval/user-input stalls. |
| `linear_graphql` client-side tool | Yes | Yes | Pilot-proven | Uses configured Linear auth and returns structured failures. |
| Global and per-state concurrency | Yes | Yes | Yes | Live pilots have covered two-worker and three-issue queue behavior. |
| Retry and reconciliation | Yes | Yes | Yes | Includes finalizing handoff race fix and retry cleanup. |
| Restart recovery | Yes | Yes | Pending | Needs one crash/restart live pilot before marking live-proven. |
| Manual handoff | Yes | Yes | Yes | Default for solo-maintainer operation. |
| GitHub draft PR handoff | Yes | Yes | Yes | Opt-in only; draft PR, Linear comment, and review-state transition are covered. |
| HTTP observability | Yes | Yes | Yes | Loopback dashboard and `/api/v1/state` expose snake_case issue fields and worker phases. |
| SSH workers | Yes | Yes | Pending | Needs disposable Docker or real SSH e2e proof before production use. |
| CI gates | No | N/A | N/A | Add GitHub Actions before final readiness. |
| Local packaging/install | Partial | N/A | N/A | Add repeatable `make verify` and `make install-local`. |
| Codex protocol drift check | Partial | N/A | N/A | Schema fixtures exist; add an explicit check/runbook. |

## V1 Limits

- Scheduler state is local to one logs root and is not distributed locking.
- Restart recovery retries interrupted active workers; it does not resume old Codex processes.
- The dashboard is observability-only.
- PR handoff is draft-only and does not auto-merge or move issues to `Done`.
- SSH workers should remain pilot-only until e2e evidence is recorded here.
