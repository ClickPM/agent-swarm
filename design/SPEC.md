# `agent-swarm` + `swarmctl` Shared Architecture & Contract Specification

> Single Source of Truth for Design (Claude), Skill Docs (Agy Neon High), Go Implementation (Devin Fusion), Scripts & Tests (Pi Step-5 Max), and Code Review (Codex 6.2 Sol Max).

---

## 1. Scope & File Layout (Global User-Level Skill, Self-Contained Source)

- **Global Skill Root**: `~/.agents/skills/agent-swarm/`
- **Claude Mirror Symlink**: `~/.claude/skills/agent-swarm` → `~/.agents/skills/agent-swarm`
- **Installed Binary**: `~/.local/bin/swarmctl`
- **Run State Root** (outside any git repo, never dirties `git status` or `.git/`):
  `~/.agent-swarm/runs/<project-slug>/<run-id>/`
  - `plan.json`
  - `roster.json`
  - `board.jsonl` (append-only, locked)
  - `server.json` (daemon runtime metadata: pid, port, token, url, t3_push_enabled)
- **Worktrees Root** (used ONLY in `rex` / `tmux` / `standalone` modes; in `t3` mode ALWAYS use T3 `delegate_task(isolation: "worktree")` or `t3_thread_launch(workspaceStrategy)`):
  `~/.agent-swarm/worktrees/<project-slug>/<run-id>/<member-id>/`

```text
~/.agents/skills/agent-swarm/
├── SKILL.md                          # Unified entrypoint (<320 lines): env detect -> runtime template -> shared protocol
├── design/
│   ├── SPEC.md                       # This contract
│   ├── board-mockup.html             # Exported from Claude Artifact Studio
│   ├── board-preview.png             # Visual preview exported/screenshotted from Artifact Studio
│   ├── design-tokens.md              # Palette, typography, spacing, narrow/wide responsive rules
│   ├── artifact-meta.json            # Artifact Studio ID, version, export metadata
│   ├── RESPONSIVE.md                 # Responsive v2 layout contract (landscape/portrait/compact, TUI stacking)
│   ├── board-mockup-responsive.html  # Self-contained responsive mockup (?layout=auto|portrait|landscape)
│   └── responsive-*.png              # Reference screenshots per viewport
├── references/
│   ├── runtime-t3.md                 # T3 Code execution template (dual-mode: default wave + opt-in persistent threads)
│   ├── runtime-rex.md                # Rex execution template (Tab 1 split + role-grouped tabs with same-role splits)
│   ├── runtime-tmux.md               # tmux fallback template
│   ├── role-routing.md               # Heterogeneous role presets, cross-family verifier policy, T3/Rex CLI mapping
│   └── brief-contract.md             # Standardized Brief, Board protocol (#seq/tags/@mention), fallback BOARD_POST block
├── rex/
│   ├── swarm-watch.lua               # Optional Rex Lua script (`rex do`): child_exited & OSC 7501 watchdog
│   └── init-snippet.lua              # Optional Rex `init.lua` keybindings snippet
├── scripts/
│   ├── build.sh                      # Build current platform or `--all` (darwin/linux/windows amd64/arm64)
│   ├── install.sh                    # Build, install `~/.local/bin/swarmctl`, ensure global skill symlink
│   └── smoke-test.sh                 # End-to-end CLI + HTTP/SSE + auth + broadcast smoke test
└── src/swarmctl/                     # Self-contained Go source (module: agent-swarm/swarmctl)
    ├── go.mod
    ├── go.sum
    ├── cmd/swarmctl/main.go
    └── internal/
        ├── store/                    # Atomic file store + flock + JSONL board + digest
        ├── envdetect/                # Deterministic runtime & local agent CLI detector
        ├── worktree/                 # Git worktree manager & landing-check
        ├── router/                   # Broadcast & wake router (Rex coalesced send, T3 acp-mcp-call / `t3 thread send` CLI, tmux, OSC 7501)
        ├── server/                   # Localhost HTTP + SSE server with per-run token + Origin guard + idle TTL
        ├── web/                      # //go:embed Web Board SPA wired to live SSE/REST APIs
        └── tui/                      # Cross-platform Bubble Tea TUI Board
```

---

## 2. Core Functional Requirements

### 2.1 Environment Detection (`swarmctl env --json`)
Detect runtime in strict priority order (overridable via `--runtime`):
1. `t3`: `T3CODE_THREAD_ID` is non-empty OR `T3_ACP_MCP_NODE` is non-empty OR `T3_ACP_MCP_CALL` is non-empty.
2. `rex`: `REX_BLOCK` is non-empty (or `--runtime rex` and `rex` CLI reachable).
3. `tmux`: `TMUX` is non-empty.
4. `standalone`: fallback.

Output JSON fields:
```json
{
  "runtime": "t3|rex|tmux|standalone",
  "os": "darwin|linux|windows",
  "arch": "arm64|amd64",
  "t3": { "detected": true, "thread_id": "...", "acp_node": "...", "acp_entrypoint": "...", "can_push": true },
  "rex": { "detected": false, "block_id": "", "session_id": "", "cli_path": "/usr/local/bin/rex" },
  "tmux": { "detected": false, "pane": "" },
  "available_clis": ["claude", "codex", "agy", "grok", "pi", "dsh", "rex", "leaf", "git"],
  "recommended_template": "references/runtime-t3.md"
}
```

### 2.2 Rex Layout Policy (Exact User Spec)
- **Tab 1 (Main Console Tab)**:
  - Left pane (55%): Coordinator main session (`$REX_BLOCK`, **keeps focus**!).
  - Right pane (45%): `swarmctl tui --run <id>` (`rex split -b "$REX_BLOCK" --split=right --ratio 45 --label "Swarm Board" --focus=false --json`).
- **Tab 2..N (Role-Grouped Worker Tabs)**:
  - **One Rex Tab per `role_group`** (e.g., `implementer`, `verifier`, `explorer`, `designer`, `tester`).
  - **First instance** of a `role_group` (e.g., `@impl-1` with `role_group="implementer"`):
    `rex window new "role:implementer" -c <cwd> --focus=false --json -- swarmctl worker-wrap ...` (followed by `rex block rename <block_id> "@impl-1"`, since Rex v1.0.1 `window new` takes positional window title without `--label`).
  - **2nd+ instances** of the SAME `role_group` (e.g., `@impl-2`, `@impl-3`):
    **Split inside that same role tab** rather than opening another tab!
    Anchor to the existing block in that `role_group` (`rex split -b <anchor_block_id> --split=<right|below> --focus=false --label "@impl-2" --json -- swarmctl worker-wrap ...`), alternating `right` / `below` for clean grid ergonomics.
  - Every `worker-wrap` emits **OSC 7501** (`ESC ] 7501 ; state=... ESC \`) so Rex unfocused tab headers natively show working spinner / done / blocked / error icons!

### 2.3 T3 Code Execution Policy (Dual-Mode + Clear HTML Boundaries)
- **Default Mode (`wave`)**: Uses T3 `delegate_task(mode: "async", isolation: "shared"|"worktree", target: {...})`.
  - Respects all T3 rules: call `orchestrator_capabilities` once before first `delegate_task`; never `t3_thread_send` to child threads for re-reviews (spawn fresh `delegate_task`); never poll `task_status` in loops; cancel with `task_cancel`; never create child git worktrees in shell.
- **Opt-In Persistent Thread Mode (`persistent`)**: Activated ONLY when user explicitly asks for persistent/interactive threads per role.
  - Uses `t3_thread_launch` (with `workspaceStrategy`) + `t3_thread_send(mode: "steer"|"queue")` + `t3_thread_wait`, and archives threads on close via `t3_thread_organize`.
- **Board vs Inline HTML Responsibility**:
  - **Live Board** lives exclusively in T3's side panel via `swarmctl serve --run <id> --detach` + `preview_open({ target: { kind: "environment-port", port, path: "/?run=<id>&token=<tok>" }, open: true })`.
  - **T3 inline `html_render`** does **NOT** act as the Swarm Board; it remains free for the Coordinator to render final result charts/comparisons/report visuals when the task warrants it.

### 2.4 Bidirectional Broadcast Policy
1. **Coordinator → Workers (`@all` / `@group` / `@role`)**:
   - Appends `#seq [broadcast]` to `board.jsonl`.
   - **Rex**: Router delivers a single-line wake notice to each matching live `rex_block_id` (`rex send` + short pause + `rex send-key enter`), serialized per `block_id` with coalescing (2s window) to prevent garbled input.
   - **T3 Wave**: Marks sticky broadcast in `board.jsonl`; Coordinator cancels stale delegates via `task_cancel` when needed and `swarmctl digest` pins unread broadcasts at the top of every subsequent brief.
   - **T3 Persistent**: Coordinator sends via `t3_thread_send(mode: "steer"|"queue")`.
2. **Board UI (Human in T3 Sidebar Web or Rex Right-Pane TUI) → Main Session / `@all`**:
   - Appends `#seq [broadcast]` with `from: "human"` and `to: ["coordinator"]` or `["all"]`.
   - **Rex**: Router injects a single-line wake notice into `coordinator.rex_block_id` (and all worker blocks if `to` includes `all`).
   - **T3 (Recommended Default Strategy)**: When `server.json` has `t3_push_enabled: true` (default in T3 when a coordinator thread id resolves — `plan.coord_thread_id` first, then `T3CODE_THREAD_ID` — and a push channel exists; disableable via `--no-t3-push`), the server pushes the broadcast into the T3 Main Session. Channel priority (`swarmctl env --json` → `.t3.push_channel`):
     1. `acp-node` — `T3_ACP_MCP_NODE` (+ `T3_ACP_MCP_ENDPOINT`/`T3_ACP_MCP_AUTHORIZATION`): `acp-mcp-call t3_thread_send` with `{"threadId":"...","message":"...","mode":"queue"}` on stdin.
     2. `acp-call` — `T3_ACP_MCP_CALL` (+ same credentials): same payload.
     3. `t3-cli` — the official `t3` CLI (`SWARM_T3_CLI` → `PATH` → `~/.local/bin/t3`): `t3 thread send --json <threadId> -` with the message on stdin (a busy thread receives it as its next turn). This is the channel for T3 Claude/Codex sessions, which carry no `T3_ACP_MCP_*` variables.
     The thread id is validated (no leading `-`, no whitespace/control characters) before any channel is used.
   - Security guardrails for HTTP server:
     - Bind strictly to `127.0.0.1:<port>` (never `0.0.0.0`).
     - Generate cryptographic 32-byte hex `token` per run; require `X-Swarm-Token` header (or `?token=` for initial page load & SSE EventSource).
     - Validate `Host` is `127.0.0.1` / `localhost` with effective HTTP port matching the listener port (a portless `Host` defaults to port `80`), and `Origin` (when present) matches exact `http` same-origin host and effective port.
     - Always provide a 1-click "Copy command" fallback in the Web UI when `t3_push_enabled` is false or push fails.
3. **Worker → Coordinator / Peer (`@coordinator` / `@verifier`)**:
   - Worker runs `swarmctl post --run <id> --from <member> --to @coordinator --tag result "..."`.
   - In Rex, Router debounces (2s per target block) and wakes `@coordinator` (or peer `@verifier`) via `rex send`.
   - In T3, SSE immediately pushes the post to the side-panel Web Board; if a sandbox blocks writing outside worktree, Worker outputs a fenced `BOARD_POST` JSON block in its final reply and Coordinator commits it canonically.

---

## 3. Data Schemas (Canonical JSON)

### 3.1 `plan.json`
```json
{
  "run_id": "20261208-153500-ab12",
  "project_slug": "agent-swarm",
  "project_dir": "/abs/path",
  "runtime": "t3",
  "t3_mode": "wave",
  "coord_thread_id": "00000000-0000-4000-8000-000000000001",
  "coord_block_id": "",
  "board_block_id": "",
  "created_at": "2026-12-08T15:35:00Z",
  "status": "active",
  "goal": {
    "title": "Build agent-swarm universal skill",
    "line": "Cross-runtime T3 + Rex swarm with Go board and broadcast."
  },
  "threads": [
    {
      "id": "t-design",
      "title": "Board UI & Skill Docs",
      "goal": "Produce Board design and universal Skill docs",
      "members": ["designer", "doc-writer"]
    }
  ],
  "ownership": {
    "designer": ["design/board-mockup.html"],
    "coder": ["src/swarmctl/**"]
  }
}
```

### 3.2 `roster.json`
```json
{
  "updated_at": "2026-12-08T15:35:00Z",
  "members": [
    {
      "id": "coordinator",
      "role_group": "coordinator",
      "instance_index": 1,
      "agent": "antigravity",
      "provider": "antigravity",
      "model": "gemini-4-neon",
      "options": {"thought_level": "xhigh"},
      "isolation": "shared",
      "branch": "",
      "worktree_path": "",
      "rex_window_id": "",
      "rex_block_id": "",
      "t3_thread_id": "00000000-0000-4000-8000-000000000001",
      "t3_task_id": "",
      "status": "working",
      "round": 1,
      "last_seq": 1,
      "read_seq": 1,
      "note": "Orchestrating Wave 1",
      "updated_at": "2026-12-08T15:35:00Z"
    }
  ]
}
```

### 3.3 `board.jsonl` (one compact JSON object per line)
```json
{"seq":1,"ts":"2026-12-08T15:35:00Z","from":"coordinator","to":["all"],"channel":"main","tag":"plan","body":"Swarm initialized...","meta":{"sticky":false}}
```
- Every append (CLI `post`/`broadcast`, `/api/post`, `/api/broadcast`, Coordinator-recorded `BOARD_POST`) passes through `store.AppendPost`, which redacts secret-shaped content in `body` before it is written (known token formats, PEM private-key blocks, `NAME=value` / `"NAME": "value"` / `Authorization:` pairs whose name looks like a credential). Matches become `[REDACTED]` and `meta.redacted` records the count. Posts written before this change are not rewritten.
Allowed `tag` values: `plan`, `brief`, `result`, `review`, `broadcast`, `blocker`, `monitor`, `escalate`, `done`, `note`.

### 3.4 HTTP & SSE API (`swarmctl serve`)
All `/api/*` endpoints require valid `X-Swarm-Token` header; `?token=` query param is reserved strictly for `GET /` bootstrap and `GET /api/events` (SSE `EventSource`) and is rejected (`401`) on `POST` mutations.
- `GET /` — Serves embedded Board Web SPA (`index.html`, injects run_id/token cleanly from URL params).
  Layout is responsive per `design/RESPONSIVE.md`: `<html data-layout="landscape|portrait|compact">` is chosen from the available width *and* aspect ratio (with hysteresis), and can be overridden by `?layout=auto|portrait|landscape` (URL › localStorage › auto) or the header toggle. Forced portrait keeps the app in a 680px left column so a host that misreports a wide viewport (e.g. an agent-controlled T3 preview tab) cannot clip it. URL rewrites never re-add `token`.
- `GET /api/health` — `{"ok":true,"run_id":"...","runtime":"...","t3_push_enabled":true}`
- `GET /api/state` — Full snapshot: `{"plan":...,"roster":...,"posts":[...],"graph":{"nodes":[...],"edges":[...]},"server":{"runtime":"...","t3_push_enabled":true,"url":"..."}}`
- `GET /api/events` — `text/event-stream` SSE streaming `event: update` (incremental new posts + updated roster/plan/graph) and `event: heartbeat` every 15s.
- `POST /api/post` — Body `{"from":"human","to":["@impl-1"],"channel":"main","tag":"note","body":"..."}` → appends post + triggers delivery router → returns `{"seq":N,"post":...,"delivery":...}` (top-level `seq` equals `post.seq`). `to` accepts a string array or a comma-separated string (`"coordinator"`, `"@impl-1,@impl-2"`); a missing/empty `to` means `all`, while invalid elements (`null`, non-strings, empty or malformed ids) are rejected with `400` rather than widened to `all`.
- `POST /api/broadcast` — Body `{"from":"human","to":["all"],"body":"..."}` (or `to: ["coordinator"]`) → appends `[broadcast]` post + triggers Rex send / T3 `acp-mcp-call` push → returns `{"seq":N,"post":...,"delivery":{"mode":"t3_push|rex_send|board_only","ok":true,"targets":[...],"error":""}}`. Same `to` rules as `/api/post`.
- `POST /api/roster` — Update member status/note.
- `POST /api/rex/focus` — (Rex runtime only) Body `{"member_id":"impl-1"}` → runs `rex focus <window_id>` / `rex focus <block_id>` so even Web UI users in Rex can click to focus a worker tab!

---

## 4. CLI Command Summary (`swarmctl`)

| Command | Purpose |
|---|---|
| `swarmctl env [--json]` | Detect runtime (`t3`/`rex`/`tmux`/`standalone`) & local CLIs |
| `swarmctl init --project DIR --title TITLE [...] [--json]` | Create run dir, `plan.json`, `roster.json`, `#1 [plan]` |
| `swarmctl plan get\|set --run ID [...] [--json]` | Read or update `plan.json` |
| `swarmctl roster add\|update\|list --run ID [...] [--json]` | Manage swarm members and state |
| `swarmctl post --run ID --from M [--to A,B] [--tag T] [--channel C] [--body-file F] [--no-deliver] [--json] [MSG]` | Append `#seq` to board and trigger wake router; `--json` returns `{"seq":N,"post":...,"delivery":...}` |
| `swarmctl broadcast --run ID --from M [--to all\|coordinator\|@role] [--body-file F] [--json] [MSG]` | Broadcast sticky directive + deliver to main session / workers |
| `swarmctl read --run ID [--since N] [--to M] [--from M] [--tag T] [--tail N] [--json]` | Read board posts; `--since N` returns posts with `seq > N` (exclusive) |
| `swarmctl digest --run ID --for M [--since N] [--max-chars 6000] [--json]` | Generate token-efficient incremental brief digest (broadcasts pinned first; `--since N` is exclusive, `seq > N`) |
| `swarmctl rex-layout --run ID [--coord-block B] [--ratio 45] [--json]` | Create Tab 1 right split running `swarmctl tui --run ID` (`--focus=false`) |
| `swarmctl rex-spawn --run ID --id M --role-group G --agent CLI [--model M] [--cwd DIR] [--brief-file F] [--json]` | Spawn worker in role-group Tab (new tab for 1st instance, split inside same tab for 2nd+) |
| `swarmctl worker-wrap --run ID --id M --agent CLI [--model M] [--brief-file F]` | Emit OSC 7501 status, run interactive CLI, update roster on exit |
| `swarmctl worktree create\|list\|landing-check\|remove --run ID [...] [--json]` | Manage isolated git worktrees (Rex/tmux) & audit branch cleanliness |
| `swarmctl serve --run ID [--port 0] [--detach] [--idle-timeout 2h] [--no-t3-push] [--json]` | Run localhost HTTP+SSE Web Board & delivery daemon |
| `swarmctl tui --run ID` | Launch cross-platform terminal TUI Board (`b` broadcast, `m` steer, `o` jump Rex tab, `g` graph, `f` follow, `p` filter, `L` cycle layout auto/stacked/split) |
| `swarmctl stop --run ID [--close-rex-panes] [--json]` | Stop daemon cleanly and mark run completed |
