# Symphony Go

Standalone Go implementation of the OpenAI Symphony service specification.

Symphony Go is a long-running orchestrator that reads Linear issues, creates one workspace per
issue, and launches Codex app-server sessions to work on those issues. Linear remains the task
graph and dashboard. This project provides the scheduler, workspace/runtime isolation, status API,
and Codex/Linear glue.

## Status

This is a V1-ready implementation for trusted solo local use in controlled repositories. It follows
the upstream Symphony SPEC core and includes the optional HTTP status surface, `linear_graphql`
client-side tool, and SSH worker pool.

It is not a distributed scheduler or multi-tenant control plane. Run one daemon per Linear
scope/logs root, keep manual handoff as the default, and validate each new SSH worker pool route
before using it for unattended work.

See [docs/readiness.md](docs/readiness.md) for the V1 readiness matrix, live-pilot evidence, and
known limits.

## Requirements

- Go 1.26+
- `codex` CLI with `codex app-server`
- Linear personal API key for live runs
- Git and Bash for workspace hooks
- `jq` for Codex app-server schema drift checks
- OpenSSH for SSH workers
- Docker only for optional disposable SSH-worker integration tests

## Build

```bash
make verify
```

`make verify` runs formatting, module-tidiness, tests, race tests, vet, diff whitespace checks, and
a CLI build.

GitHub Actions runs the same `make verify` gate on pushes to `main` and pull requests. Live Linear
and SSH checks remain manual because they require external credentials and disposable resources.

Before live pilots after upgrading the local Codex CLI, check app-server protocol drift:

```bash
make codex-schema-check
```

This regenerates Codex app-server JSON schemas into a temporary directory and compares them with the
committed `schemas/codex-app-server` fixtures. It is intentionally not part of default CI because CI
does not install the pinned local Codex CLI.

## Local Install

```bash
make install-local
symphony handoff --help
```

`make install-local` installs `symphony` into `${HOME}/.local/bin` by default. Override the install
directory with `GOBIN=/path/to/bin make install-local`.

## Run

```bash
export LINEAR_API_KEY="<your-linear-api-key>"
go run ./cmd/symphony --port 4000 ./WORKFLOW.md
```

### Local Launch Quick Reference

For a manual local Symphony run:

```bash
source $HOME/.config/symphony/env
go run ./cmd/symphony --port 4000 ./WORKFLOW.md
```

Then open `http://127.0.0.1:4000/` to watch scheduler state, worker activity, and issue status.
Use `Ctrl-C` to stop the run. Worker output and persisted scheduler state stay under `./log` unless
`--logs-root` is set.

The dashboard and JSON API bind to loopback:

- `http://127.0.0.1:4000/`
- `http://127.0.0.1:4000/api/v1/state`
- `http://127.0.0.1:4000/api/v1/<issue_identifier>`
- `http://127.0.0.1:4000/api/v1/refresh`

Scheduler state is stored at `<logs-root>/orchestrator-state.json`; the default logs root is
`./log`, and it can be changed with `--logs-root`. On restart, Symphony restores completed issue
IDs and retry state, then reconciles interrupted running workers against the tracker before
dispatching again.

### macOS LaunchAgent

For an always-on per-user daemon on macOS, install the LaunchAgent after installing the local
binary:

```bash
make install-local
symphony service install
symphony service start
symphony service status
```

Defaults:

- Plist: `~/Library/LaunchAgents/com.jialuohu.symphony.plist`
- Env file sourced at runtime: `~/.config/symphony/env`
- Binary: `~/.local/bin/symphony`
- Workflow: `$HOME/codes/symphony-go/WORKFLOW.md`
- Logs root: `~/.local/state/symphony`
- Port: `4000`

The plist references the env file path and does not embed secrets. Use `symphony service stop` to
stop the daemon and `symphony service uninstall` to remove the LaunchAgent.

### Three-Issue Always-On Batch

For the pilot operator path, create three independent, low-risk Linear issues with the configured
ready labels, one verification command each, and non-overlapping file scope. Review each issue
payload before live creation, then let the always-on LaunchAgent drain the queue from the active
Linear state. With a two-worker cap, two issues should run immediately while the third waits for
capacity. Monitor the loopback dashboard or `/api/v1/state`, stop on blockers or unexpected worker
requests, and close out each issue through reviewed `symphony handoff` output plus its verification
command before moving Linear state.

### Daily Operating Loop

Use Linear as the source of truth for runnable work. Codex should prepare small issues with clear
file scope, acceptance criteria, and one verification command, then dry-run any Symphony issue
creation payload before a live Linear mutation.

Start or check the Symphony daemon, confirm the ready labels and active states match the intended
queue, and monitor the loopback dashboard or `/api/v1/state` while workers run. Treat unclear
requirements, missing credentials, unexpected approval prompts, or worker requests for user input as
blockers that stop the issue instead of expanding scope.

Review each completed workspace with `symphony handoff`, apply only the expected files to the target
repo, run the issue's verification command, and record the result before moving the Linear issue to
review or done. Workers should only complete their assigned issue; planner-side Codex handles any
new issue creation or Linear closeout after review.

## Safety Posture

Default worker posture is high-trust inside the per-issue workspace:

- Codex approval policy defaults to `never`.
- Thread sandbox defaults to `workspace-write`.
- Turn sandbox policy defaults to workspace-write with network access.
- Unexpected approval, MCP elicitation, or user-input requests do not stall indefinitely.

Do not point Symphony Go at broad Linear project scopes until the workflow labels and acceptance
criteria are tested on one low-risk issue.

## Linear Mapping

- Linear workspace = organization/account.
- Linear team = stable ownership area.
- Linear project = multi-issue outcome.
- Linear issue = one executable Symphony worker task.
- Required labels such as `codex-ready` and `symphony` determine what the daemon may run.

For planner-side issue creation, set `tracker.team_key` alongside `tracker.project_slug` in
`WORKFLOW.md`. The scheduler still reads existing issues by project, state, and labels; `team_key`
is used only when Symphony creates a new issue.

## Concurrency

`agent.max_concurrent_agents` sets the global worker cap. `agent.max_concurrent_agents_by_state`
adds optional per-state caps while still respecting the global cap:

```yaml
agent:
  max_concurrent_agents: 4
  max_concurrent_agents_by_state:
    Todo: 1
    In Progress: 2
```

State keys are matched case-insensitively after trimming whitespace. States without an explicit cap
use only the global cap.

## Linear Issue Creation

Codex should create Symphony-ready Linear issues through the controlled CLI instead of hand-writing
Linear GraphQL. The command loads `WORKFLOW.md`, uses `tracker.project_slug`, `tracker.team_key`,
`tracker.required_labels`, and the first `tracker.active_states` entry, then creates one issue.

Dry-run first:

```bash
source $HOME/.config/symphony/env
symphony issue create \
  --workflow $HOME/codes/symphony-go/WORKFLOW.md \
  --title "Pilot: document focused orchestration task" \
  --acceptance "Update only docs/operations.md with the requested checklist" \
  --verify "go test ./..." \
  --dry-run
```

Create the issue after reviewing the payload:

```bash
symphony issue create \
  --workflow $HOME/codes/symphony-go/WORKFLOW.md \
  --title "Pilot: document focused orchestration task" \
  --acceptance "Update only docs/operations.md with the requested checklist" \
  --verify "go test ./..."
```

Workers should not create Linear issues. Codex uses this command while planning a Symphony batch;
the daemon later picks up only issues that have the configured ready labels and active state.

## Project Workflow Initialization

The committed `WORKFLOW.md` in this repository is for Symphony Go itself. For unrelated app or
website projects, create a project-specific workflow before creating runnable Linear issues:

```bash
symphony workflow init \
  --target-root $HOME/codes/example-project \
  --output $HOME/codes/example-project/WORKFLOW.md \
  --project-slug replace-with-linear-project-slug \
  --team-key JH \
  --port 4001 \
  --concurrency 2 \
  --dry-run
```

Review the dry-run output first. The generated workflow copies only the selected target repo into
worker workspaces, uses manual handoff, and allows code changes within each Linear issue scope.

## Codex MCP Adapter

The MCP adapter is optional. It gives Codex typed tools for planner-side control operations while
keeping Symphony Go as the backend scheduler and Linear as the dashboard.

```bash
source $HOME/.config/symphony/env
symphony mcp
```

Exposed tools:

- `symphony_create_issue` dry-runs or creates one Symphony-ready Linear issue from a workflow.
- `symphony_create_issue_batch` dry-runs or creates several issues from one reviewed batch payload.
- `symphony_workflow_init` dry-runs or writes a project-specific Symphony workflow.
- `symphony_state` reads the loopback daemon state API or one issue row.
- `symphony_refresh` triggers one daemon refresh tick.
- `symphony_handoff_summary` summarizes selected workspace changes before manual handoff.
- `symphony_add_linear_comment` adds a Linear evidence comment after review.
- `symphony_move_linear_issue` moves a Linear issue to a named state after review.

Issue creation, workflow initialization, and closeout tools default to `dry_run: true`. Live Linear
mutation or workflow file writes require both `dry_run: false` and `confirm: true`, so the normal
flow remains review the payload first, then explicitly create, write, or close out. Workers should
not use the MCP adapter to create more Linear issues or mutate Linear state from inside their
workspaces.

A local Codex MCP entry can wrap the installed binary and secret file:

```toml
[mcp_servers.symphony]
command = "/bin/zsh"
args = ["-lc", "source $HOME/.config/symphony/env && $HOME/.local/bin/symphony mcp"]
```

## Local Smoke Tracker

For tests and disposable local smoke runs, set `tracker.kind: memory` and define explicit issues in
workflow front matter. Linear remains the default and intended production tracker.

```yaml
tracker:
  kind: memory
  required_labels: [codex-ready, symphony]
  active_states: [Ready]
  issues:
    - id: issue-1
      identifier: MEM-1
      title: Local smoke issue
      state: Ready
      labels: [codex-ready, symphony]
```

## Handoff

Worker changes stay inside the issue workspace until they are explicitly reviewed. Use
`symphony handoff` to generate a patch or copy selected files back to the target repo:

```bash
go run ./cmd/symphony handoff \
  --workspace $HOME/symphony-workspaces/<issue-key> \
  --target $HOME/codes/symphony-go \
  --include docs/operations.md \
  --patch /tmp/<issue-key>.patch
```

Add `--apply` to copy the selected files into the target repo after review. `--apply` requires
`--include` or explicit `--all`; this prevents stale worker workspaces from overwriting unrelated
target files. Text handoff patches use git-style `a/` and `b/` paths and can be checked from the
target repo with `git apply --check /tmp/<issue-key>.patch` before using scoped `--apply`; binary
differences remain review-only summaries.

### Draft PR Handoff

PR handoff is opt-in. In `handoff.mode: github_pr`, Symphony turns the selected worker changes into
a deterministic branch and draft GitHub PR, then comments the PR evidence back to Linear and moves
the issue to the configured review state.

```yaml
handoff:
  mode: github_pr
  target_root: $HOME/codes/symphony-go
  include:
    - docs/*.md
  github:
    base_branch: main
    branch_prefix: symphony
    draft: true
  linear:
    review_state: In Review
```

The branch name is based on the Linear issue key and title, such as
`symphony/abc-23-document-cli-pr-handoff`. If that branch already has an open PR, Symphony reuses it
instead of creating a duplicate. V1 does not auto-merge PRs or move issues to `Done`.

You can also publish an existing worker workspace manually:

```bash
go run ./cmd/symphony handoff \
  --workspace $HOME/symphony-workspaces/<issue-key> \
  --target $HOME/codes/symphony-go \
  --include docs/operations.md \
  --pr \
  --issue-key <issue-key> \
  --issue-title "Issue title"
```

## SSH Workers

Add SSH hosts in `WORKFLOW.md`:

```yaml
worker:
  ssh_hosts:
    - root@127.0.0.1:2200
  max_concurrent_agents_per_host: 1
```

When SSH workers are configured, `workspace.root` is interpreted on the remote host. If all SSH
hosts are saturated, dispatch waits; Symphony Go does not silently fall back to local execution.

The live SSH e2e test uses real `ssh -T ... bash -lc ...` transport against a disposable localhost
`sshd`, with temporary host/client keys, temporary SSH config, and temporary `known_hosts` file so
it does not modify `~/.ssh`:

```bash
GOCACHE=/private/tmp/symphony-go-build-cache \
  go test -tags live -run TestLiveSSHWorkerLocalhost ./internal/live
```

Use the same pattern for remote worker pool validation before adding real remote hosts to a
production workflow.

## Secrets

Use environment variables or local secret files outside the repo. Do not commit Linear or GitHub
tokens.

Suggested local file:

```bash
$HOME/.config/symphony/env
```

with:

```bash
export LINEAR_API_KEY="<your-linear-api-key>"
```
