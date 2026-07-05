---
tracker:
  kind: linear
  api_key: $LINEAR_API_KEY
  project_slug: "replace-with-linear-project-slug"
  team_key: ABC
  required_labels:
    - codex-ready
    - symphony
  active_states:
    - Todo
    - In Progress
  terminal_states:
    - Done
    - Closed
    - Cancelled
    - Canceled
    - Duplicate
polling:
  interval_ms: 30000
workspace:
  root: ~/symphony-workspaces
hooks:
  timeout_ms: 60000
  after_create: |
    rsync -a \
      --exclude .git \
      --exclude symphony \
      --exclude log \
      $HOME/codes/symphony-go/ .
  before_run: |
    git status --short || true
agent:
  max_concurrent_agents: 2
  max_concurrent_agents_by_state:
    Todo: 2
    In Progress: 2
  max_turns: 1
  max_retry_backoff_ms: 300000
codex:
  command: codex app-server
  approval_policy: never
  thread_sandbox: workspace-write
  turn_sandbox_policy:
    type: workspaceWrite
    networkAccess: true
  turn_timeout_ms: 900000
  read_timeout_ms: 5000
server:
  port: 4000
---
You are a Symphony worker running inside an isolated workspace for Linear issue {{ issue.identifier }}.

Title: {{ issue.title }}

Description:
{{ issue.description }}

Attempt: {{ attempt }}

Rules:
- Work only in the current issue workspace.
- This pilot is documentation-only unless the issue explicitly says otherwise.
- Do not create or modify additional Linear objects.
- If requirements are ambiguous, credentials are missing, or Codex asks for approval/user input, stop and report the blocker.
- Before finishing, run the smallest relevant verification command and report the result.
