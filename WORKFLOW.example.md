---
tracker:
  kind: linear
  api_key: $LINEAR_API_KEY
  project_slug: "replace-with-linear-project-slug"
  # Used by planner-side issue creation commands. Dispatch can still read existing issues without it.
  team_key: "ABC"
  # Safety: Symphony should only pick up explicitly labeled ready issues.
  # Keep these labels narrow and apply them intentionally.
  required_labels:
    - codex-ready
    - symphony
  # Eligible states should represent work that is ready for a Symphony worker.
  # The required labels above still gate every selected issue.
  active_states:
    - Ready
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
    git clone "$SOURCE_REPO_URL" .
  before_run: |
    git status --short
agent:
  max_concurrent_agents: 2
  max_concurrent_agents_by_state:
    Ready: 1
    In Progress: 1
  max_turns: 20
  max_retry_backoff_ms: 300000
codex:
  command: codex app-server
  approval_policy: never
  thread_sandbox: workspace-write
  turn_sandbox_policy:
    mode: workspace-write
    networkAccess: true
handoff:
  mode: manual
  # Switch to github_pr only for a pilot with explicit include/all selection.
  # mode: github_pr
  # target_root: $HOME/codes/symphony-go
  # include:
  #   - docs/*.md
  # github:
  #   base_branch: main
  #   branch_prefix: symphony
  #   draft: true
  # linear:
  #   review_state: In Review
server:
  port: 4000
---
You are working on Linear issue {{ issue.identifier }}.

Title: {{ issue.title }}

Description:
{{ issue.description }}

Attempt: {{ attempt }}

Rules:
- Work only in the current issue workspace.
- Implement the requested issue and verify with the repo's relevant tests.
- Only run issues that are explicitly labeled and in a configured ready state.
- Use Linear comments and PR links as review evidence when tools are available.
- If requirements are ambiguous or blocked by missing credentials/approvals, stop and report the blocker.
