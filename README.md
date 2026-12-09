# agent-swarm

[中文文档](README.zh-CN.md)

A universal, runtime-aware multi-agent swarm skill and cross-platform single-binary Go orchestrator (`swarmctl`) — replicating Google Antigravity's `/swarm` shared-board collaboration model and extending it to **heterogeneous multi-agent teams** across **T3 Code**, **Rex Terminal**, **tmux**, and **standalone** environments.

![Swarm Board Preview](design/board-preview.png)

---

## Highlights

- **Runtime Auto-Detection**: `swarmctl env --json` detects `t3`, `rex`, `tmux`, or `standalone` automatically, exposes the absolute `swarmctl_path` plus `.t3.push_channel` / `.t3.t3_cli` / `.t3.can_push`, and loads only the matching runtime execution template (`references/runtime-*.md`).
- **Heterogeneous Multi-Agent Roster**: Mix providers and models by role strength (e.g., Claude for design, Codex for adversarial code review, Devin/Codex for implementation, Gemini for docs, Pi/DeepSeek for tests) with a **Cross-Family Verifier** default policy.
- **Single-Binary Cross-Platform Board (`swarmctl`)**: Pure Go (`CGO_ENABLED=0`) binary embedding:
  - **Live Web Board (`swarmctl serve`)**: Embedded zero-CDN responsive SPA (Overview, Board, Role-Grouped Roster, Interactive SVG Mention Graph with timeline replay, Dark/Light themes) rendered in **T3 Code's side panel** via `preview_open` with real-time SSE + `Last-Event-ID` reconnect.
  - **Native Terminal TUI (`swarmctl tui`)**: Bubble Tea + Lipgloss live console sharing the exact same state & palette, built for **Rex right-hand split panes**, tmux, SSH hosts, and Windows.
- **Role-Grouped Rex Layout**:
  - **Tab 1**: Main Coordinator session (left, keeps focus) + Live Board TUI (right, 45%).
  - **Tab 2..N**: One tab per `role_group` (`role:implementer`, `role:verifier`, `role:explorer`, …); multiple instances of the same role split cleanly inside that same tab (`right` / `below` alternating) with native **OSC 7501** tab status indicators.
- **T3 Dual-Mode Execution**:
  - **Default `wave` mode**: Async `delegate_task` waves with `orchestrator_capabilities` discovery and T3-managed `isolation: "worktree"`.
  - **Opt-in `persistent` mode**: Explicit `t3_thread_launch` + `t3_thread_send` + `t3_thread_wait` + `t3_thread_organize(archive)` when interactive per-role top-level threads are requested.
  - T3 inline `html_render` is reserved for Coordinator result charts/reports — never overloaded as a polling board.
- **Bidirectional Broadcast & Wake Router**:
  - Coordinator → `@all` / `@role` sticky broadcasts.
  - Human in Board UI (T3 sidebar Web or Rex right-pane TUI) → Main Session push (complete ACP `acp-mcp-call` first in T3, otherwise automatic `t3 thread send` CLI fallback; coalesced readiness-checked `rex send` in Rex).
- **Hardened Local Security**: `127.0.0.1`-only binding, 32-byte crypto-random per-run token, strict RFC 6454 Same-Origin & effective-port validation, `X-Swarm-Token` header required on all mutations, `sessionStorage` reload persistence with URL token scrubbing, `0600` / Windows protected owner-only ACLs (`D:P(A;;GA;;;<SID>)`), terminal control-sequence sanitization, automatic board-post secret redaction (`[REDACTED]` + `meta.redacted`), optional opt-in worker `--scrub-env` / `--keep-env A,B` with segmented secret-name matching, automatic `SWARMCTL` + `PATH` injection, ownership-verified pane cleanup in `worktree remove` with narrow lock retry, and non-destructive `landing-check` auditing before worktree cleanup.

---

## Architecture

```text
                       ┌──────────────────────────────────────┐
                       │     Coordinator (Main Session)       │
                       │  Any Agent: Claude / Codex / AGY / Pi│
                       │  • swarmctl env --json (auto-detect) │
                       │  • Split work & assign mixed models  │
                       │  • Drive waves / review / landing    │
                       └──────────┬────────────────▲──────────┘
                                  │                │
         ┌────────────────────────┼────────────────┴────────────────────────┐
         ▼ (T3 Code Runtime)      │                                         ▼ (Rex Runtime)
┌────────────────────────────┐    │                              ┌─────────────────────────────┐
│ T3 Side Panel: Web Board   │    │                              │ Tab 1: Coord (55%) | TUI 45%│
│ preview_open -> 127.0.0.1  │    │                              │ Tab 2: role:implementer     │
│ Dual-Mode:                 │    │                              │   [@impl-1 | @impl-2/@impl-3│
│  • wave (delegate_task)    │    │                              │ Tab 3: role:verifier        │
│  • persistent (opt-in)     │    │                              │ OSC 7501 + coalesced wake   │
└─────────────┬──────────────┘    │                              └──────────────┬──────────────┘
              └───────────────────┼────────────────┬────────────────────────────┘
                                  ▼                ▼
                 ┌──────────────────────────────────────────────────┐
                 │  ~/.agent-swarm/runs/<project-slug>/<run-id>/    │
                 │  plan.json · roster.json · board.jsonl · server  │
                 │  (Never dirties project git status or .git/)     │
                 └──────────────────────────────────────────────────┘
```

---

## Quick Start

### Prerequisites
- **Go 1.24+** (for building `swarmctl` from source; cross-compiles with `CGO_ENABLED=0`)
- **Git** (for worktree isolation & `landing-check`)
- One or more agent runtimes: **T3 Code**, **Rex Terminal** (`rex`), **tmux**, or local agent CLIs (`claude`, `codex`, `agy`, `grok`, `pi`, `dsh`)

### Install (One Command)

```bash
git clone https://github.com/ClickPM/agent-swarm.git
cd agent-swarm
./scripts/install.sh
```

`scripts/install.sh` will:
1. Verify all target global skill directories have no conflicting non-symlink `agent-swarm` directories before touching anything.
2. Build pure-Go `swarmctl` and atomically install it to `~/.local/bin/swarmctl`.
3. Symlink this repository into `~/.agents/skills/agent-swarm`, `~/.claude/skills/agent-swarm`, and any detected harness skill directories (`~/.gemini/config/skills/agent-swarm` for Antigravity `agy` & T3 Antigravity, `~/.grok/skills/agent-swarm`, `~/.cursor/skills/agent-swarm`) so every agent discovers `/agent-swarm` globally across all projects.

Ensure `~/.local/bin` is on your `PATH`:

```bash
export PATH="$HOME/.local/bin:$PATH"
```

### Use in T3 Code

In any project thread, invoke the skill naturally or via `/agent-swarm`:

```text
/agent-swarm Build the payment retry module and webhook verifier in parallel:
use Codex for implementation, Claude Opus as cross-model verifier, and Pi for integration tests.
```

The Coordinator will:
1. Run `swarmctl env --json` → detect `t3` and load [`references/runtime-t3.md`](references/runtime-t3.md).
2. Call `orchestrator_capabilities` to resolve live providers/models (never hardcoded).
3. Start `swarmctl serve --detach` and open the live Web Board in the T3 side panel via `preview_open`; tell the user to click **Take Control** in the preview sidebar (agent-controlled previews use a fixed `1280×800` emulated viewport and `preview_resize` does not reach the page). The board supports `layout=auto|portrait|landscape` (default `auto`) plus a header layout toggle.
4. Dispatch parallel async `delegate_task` waves (`isolation: "worktree"` for concurrent code edits), run cross-family verification (`max_rounds: 2` circuit breaker), and close cleanly.

To use persistent interactive top-level threads per role instead of default waves, explicitly ask for **persistent thread mode**.

### Use in Rex Terminal

Inside a Rex pane, invoke `/agent-swarm` (or run `swarmctl` directly):

```text
Tab 1: Main Console (Coordinator keeps focus)
┌──────────────────────────────┬────────────────────────┐
│  Coordinator Session (55%)   │  Swarm Board TUI (45%) │
│  $REX_BLOCK [focused]        │  swarmctl tui --run ID │
└──────────────────────────────┴────────────────────────┘

Tab 2: role:implementer (same-role instances split inside one tab)
┌────────────────────────┬────────────────────────┐
│  @impl-1 (codex)       │  @impl-2 (claude)      │
│                        ├────────────────────────┤
│                        │  @impl-3 (agy)         │
└────────────────────────┴────────────────────────┘

Tab 3: role:verifier
┌───────────────────────────────┐
│  @verifier-1 (claude)         │
└───────────────────────────────┘
```

**Board TUI keybindings**: `Tab` switch panes · `j/k` move · `Enter`/`Space` expand · `f` follow · `p` filter by member · `g` mention graph · `b` broadcast (`@all` / `@coordinator`) · `m` direct steer · `o` jump to selected worker's Rex tab · `q` quit.

**Optional Rex Lua integration**:
- **0-token crash/status watchdog** (run in a dedicated pane):
  ```bash
  rex split -b "$REX_BLOCK" --split=below --ratio 15 --focus=false --label "Swarm Watch" \
    -- rex do ~/.agents/skills/agent-swarm/rex/swarm-watch.lua run_id="<RUN_ID>"
  ```
- **Global Rex keybindings**: add to `~/.config/rex/init.lua`:
  ```lua
  dofile(os.getenv("HOME") .. "/.agents/skills/agent-swarm/rex/init-snippet.lua")
  ```

---

## `swarmctl` CLI Reference

| Command | Description |
|---|---|
| `swarmctl env [--runtime ...] [--json]` | Detect runtime (`t3` / `rex` / `tmux` / `standalone`) & available CLIs; JSON includes `swarmctl_path` and `.t3.push_channel` |
| `swarmctl init --project DIR --title TITLE [...] [--json]` | Initialize run dir, `plan.json`, `roster.json`, and `#1 [plan]` |
| `swarmctl plan get\|set --run ID [...] [--json]` | Read or update goal, outcome threads, and file ownership |
| `swarmctl roster add\|update\|list --run ID [...] [--json]` | Manage member metadata, models, branches, and statuses |
| `swarmctl post --run ID --from M [--to A,B] [--tag T] [...] [MSG]` | Atomically append `#seq` to `board.jsonl` and trigger wake router |
| `swarmctl broadcast --run ID --from M [--to all\|coordinator\|@role] [MSG]` | Append sticky `[broadcast]` and push to main session / workers |
| `swarmctl read --run ID [--since N] [--to M] [--tag T] [--tail N] [--json]` | Query board messages; `--since N` returns `seq > N` (exclusive of `#N`) |
| `swarmctl digest --run ID --for M [--since N] [--max-chars 6000] [--json]` | Priority-first incremental context digest (unread broadcasts pinned first); `--since N` includes `seq > N` (exclusive of `#N`) |
| `swarmctl rex-layout --run ID [--coord-block B] [--ratio 45] [--json]` | Open Tab 1 right-hand TUI Board split (`--focus=false`) + shared delivery daemon |
| `swarmctl rex-spawn --run ID --id M --role-group G --agent CLI [...] [--scrub-env] [--keep-env A,B] [--json]` | Spawn worker in role-grouped Rex tab (new tab for 1st, split for 2nd+); injects `SWARMCTL` + `PATH` |
| `swarmctl worker-wrap --run ID --id M --agent CLI [--model M] [--brief-file F] [--scrub-env] [--keep-env A,B]` | Emit OSC 7501 status, inject `SWARMCTL` + `PATH`, run interactive CLI, update roster on exit |
| `swarmctl worktree create\|list\|landing-check\|remove --run ID [...] [--keep-pane] [--json]` | Manage isolated git worktrees (Rex/tmux/standalone) & fail-closed landing audit; remove closes live worker panes unless `--keep-pane` and retries transient locks |
| `swarmctl serve --run ID [--port 0] [--detach] [--idle-timeout 2h] [--no-t3-push] [--json]` | Start localhost HTTP+SSE Web Board & delivery daemon |
| `swarmctl tui --run ID` | Open interactive terminal TUI Board |
| `swarmctl stop --run ID [--close-rex-panes] [--json]` | Gracefully shut down daemon (verified PID/instance), mark run completed |

---

## Repository Structure

```text
agent-swarm/
├── SKILL.md                    # Global skill entrypoint (progressive disclosure)
├── README.md / README.zh-CN.md # Bilingual documentation
├── LICENSE                     # MIT License
├── design/
│   ├── SPEC.md                 # Canonical CLI, schema, layout & security contract
│   ├── board-mockup.html       # Standalone Web Board UI (Claude Artifact source)
│   ├── board-preview.png       # Dark wide + light narrow visual preview
│   ├── design-tokens.md        # Web CSS & Bubble Tea / Lipgloss color tokens
│   └── artifact-meta.json      # Artifact provenance & verification metadata
├── references/                 # Runtime templates & routing/brief contracts
│   ├── runtime-t3.md
│   ├── runtime-rex.md
│   ├── runtime-tmux.md
│   ├── role-routing.md
│   └── brief-contract.md
├── rex/                        # Optional Rex Lua watchdog & init.lua actions
│   ├── swarm-watch.lua
│   └── init-snippet.lua
├── scripts/
│   ├── build.sh                # Current-arch or `--all` 5-platform CGO_ENABLED=0 build
│   ├── install.sh              # Build, install ~/.local/bin/swarmctl & global symlinks
│   └── smoke-test.sh           # 7-stage isolated end-to-end verification
└── src/swarmctl/               # Self-contained pure-Go source + race-tested unit suite
    ├── cmd/swarmctl/
    └── internal/{store,envdetect,router,server,web,worktree,tui}/
```

---

## Development & Testing

```bash
# Vet + full race-detector test suite across all 8 Go packages
cd src/swarmctl && go vet ./... && go test -count=1 -race ./...

# Isolated 7-stage end-to-end smoke test (temporary SWARM_HOME & git repo)
bash scripts/smoke-test.sh

# Cross-compile all 5 targets (darwin/linux/windows, arm64/amd64) with CGO_ENABLED=0
bash scripts/build.sh --all
```

---

## License

[MIT](LICENSE)
