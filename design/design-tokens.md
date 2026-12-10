# Swarm Board — Design Tokens

Source of truth: `src/swarmctl/internal/web/index.html` (derived from the initial Claude Artifact design). Every value below is a CSS custom property on `:root`. Each one uses `light-dark(light, dark)`, so the theme switches when `color-scheme` changes.

## Theme switching

| State | How |
|---|---|
| Follow OS (default) | `:root{color-scheme:light dark}`, so `prefers-color-scheme` decides |
| Forced | `<html data-theme="dark|light">`, set by the header toggle, persisted in `localStorage['swarm.theme']` (wrapped in try/catch) |
| URL override | `?theme=dark` / `?theme=light` (handy for screenshots and TUI-paired previews) |
| JS helper attr | `data-eff="dark|light"` = resolved theme (only swaps the sun/moon icon) |

Requires `light-dark()` (Chromium 123+, Safari 17.5+). T3's Electron and Rex's WebKit pane both qualify.

## Palette

| Token | Light | Dark | Use |
|---|---|---|---|
| `--bg` | `#fbfbfc` | `#0c0d10` | page ground, textarea |
| `--bg-1` | `#ffffff` | `#13151a` | header, tabs, rail, cards, composer |
| `--bg-2` | `#f2f4f7` | `#1b1e25` | chips, group headers, member cells, hover |
| `--bg-3` | `#e6e9ef` | `#242832` | pressed pill, progress track |
| `--line` | `#dde1e8` | `#282d37` | crisp 1px hairlines |
| `--line-2` | `#c7cdd8` | `#39404f` | control borders, chip outlines, graph edges |
| `--fg` | `#111318` | `#eef0f4` | primary text |
| `--fg-2` | `#454c57` | `#b2bac7` | secondary text |
| `--fg-3` | `#626a76` | `#8790a0` | meta, `#seq`, timestamps (≥5:1 on `--bg`) |
| `--accent` | `#4c58d4` | `#8f9aff` | active tab, Follow, Send, `working`, graph highlight |
| `--accent-ink` | `#ffffff` | `#0c0d10` | text on accent |
| `--code` | `#f5f7fa` | `#0f1116` | `<pre>` ground |
| `--ok` | `#15803d` | `#4ade80` | `done`, diff `+`, Live, delivered |
| `--warn` | `#a15c00` | `#fbbf24` | `blocked`, broadcast banner, `@all` chip |
| `--bad` | `#c82828` | `#f87171` | `error`, `blocker`, diff `-`, ownership conflict |

### Role-group hues (`--hue-N`, graph node fill + chip dot)

| Group | Token | Light | Dark |
|---|---|---|---|
| (unknown/empty) | `--hue-0` | `#6b7280` | `#9ca3af` |
| coordinator | `--hue-1` | `#7c3aed` | `#b39dff` |
| implementer | `--hue-2` | `#0369a1` | `#5fb8f0` |
| verifier | `--hue-3` | `#047857` | `#45d19a` |
| explorer | `--hue-4` | `#b45309` | `#f5b453` |
| designer | `--hue-5` | `#be185d` | `#f48fbf` |
| writer | `--hue-6` | `#c2410c` | `#fb9a5b` |
| tester | `--hue-7` | `#4d7c0f` | `#a3d95b` |
| human | `--hue-8` | `#334155` | `#cbd5e1` |

Unlisted groups get a stable hash of the name, mapped to `--hue-1..7` (same function in web and TUI: `x = x*31 + charCode (uint32)`, `1 + x % 7`).

### Tags (`--t-<tag>`)

`plan`=accent · `brief`=hue-2 · `result`=ok · `review`=hue-1 · `broadcast`=warn · `blocker`=bad · `monitor`=hue-3 · `escalate`=hue-6 · `done`=ok · `note`=fg-3.
Badge = text in the tag colour, `12%` tint background, `24%` tint border (`color-mix`). `blocker`/`escalate` posts also get a 2px left rule; broadcast posts get a 5% warn wash.

### Member status

| Status | Dot | Motion |
|---|---|---|
| `working` | `--accent` filled | 1.8s pulse ring (graph: expanding halo) |
| `waiting` | hollow `--fg-3` ring | — |
| `done` | `--ok` | — |
| `blocked` | `--warn` | — |
| `error` | `--bad` | — |

All motion is disabled under `prefers-reduced-motion`.

## Typography

No web fonts; system stacks with explicit CJK crisp-hinting fallbacks only (zero network). All font sizes are locked to integer CSS pixels (`11/12/13/14px`) with `font-synthesis: none` and crisp grayscale font smoothing (`-webkit-font-smoothing: antialiased; -moz-osx-font-smoothing: grayscale`) so light-on-dark strokes stay true-weight without CoreText bloom. All inline SVG icons render at `1:1` viewBox-to-CSS pixel scale (`12×12`, `16×16`, `20×20`).

- `--sans`: `-apple-system, BlinkMacSystemFont, "SF Pro Text", "PingFang SC", "Hiragino Sans GB", "Segoe UI", "Microsoft YaHei UI", "Noto Sans CJK SC", ui-sans-serif, system-ui, Roboto, "Helvetica Neue", sans-serif`
- `--mono`: `"SF Mono", ui-monospace, SFMono-Regular, "JetBrains Mono", Menlo, Consolas, "PingFang SC", "Microsoft YaHei UI", "Liberation Mono", monospace`

| Role | Size / weight |
|---|---|
| Body, post text | 14px / 1.55 sans |
| Header title | 14px 600 |
| Overview goal | clamp(20px, 3.2vw, 26px) 650, -0.015em |
| Tabs, controls, inline code/mentions | 13px sans / mono |
| `@id`, model, `#seq`, time, tags, chips | 12px mono |
| Code / diff | 12px / 1.6 mono |
| Keyboard hints, compact graph labels | 11px mono |

Mono is reserved for machine identifiers (`@id`, `#seq`, branches, models, tags, timestamps, code); prose stays sans.

## Spacing & shape

`--gut` = `max(14px, safe-area-left)` (18px at wide) · `--r` 7px (inputs, banner) · cards 9px · chips 5px · tags 4px · pills 999px. Hairlines are 1px `--line`. No drop shadows except the "↓ N new" jump pill.

## Breakpoints

| Width | Layout |
|---|---|
| < 520px | hides run id, `/` hint, `⌘↵` hint, runtime badge; Send collapses |
| 380–899px (**narrow, T3 side panel**) | single column: header → scrollable tabs `Board · Roster · Overview · Graph` → view → sticky composer |
| ≥ 900px (**wide**) | `300px` roster rail + canvas; the Roster tab is hidden (the rail replaces it); composer spans full width |

Each view scrolls inside its own panel. The page never scrolls sideways; tabs, filter pills, `<pre>` and the ownership table scroll on their own.

## TUI colour mapping (Bubble Tea / lipgloss)

Use `lipgloss.AdaptiveColor{Light, Dark}` with the hex values above; the ANSI-256 fallbacks are for terminals without truecolor.

| Semantic | AdaptiveColor (Light / Dark) | ANSI-256 fallback |
|---|---|---|
| fg | `#16181c` / `#e7e9ec` | 252 |
| fg-2 (secondary) | `#4d545e` / `#a6adb8` | 248 |
| fg-3 (meta, #seq, time) | `#69707b` / `#7f8794` | 244 |
| line (borders) | `#e3e5e9` / `#30343b` | 237 |
| accent / working / selected | `#4f5bd5` / `#8b95ff` | 105 |
| ok / done / result | `#178a4c` / `#4ade80` | 78 |
| warn / blocked / broadcast | `#a85f00` / `#fbbf24` | 214 |
| bad / error / blocker | `#cc2b2b` / `#f87171` | 203 |
| hue-1 coordinator / review | `#7c3aed` / `#b39dff` | 141 |
| hue-2 implementer / brief | `#0369a1` / `#5fb8f0` | 75 |
| hue-3 verifier / monitor | `#047857` / `#45d19a` | 79 |
| hue-4 explorer | `#b45309` / `#f5b453` | 215 |
| hue-5 designer | `#be185d` / `#f48fbf` | 211 |
| hue-6 writer / escalate | `#c2410c` / `#fb9a5b` | 209 |
| hue-7 tester | `#4d7c0f` / `#a3d95b` | 149 |

TUI glyphs that mirror the web: status `●` (working, bold accent; blink optional), `○` waiting, `●` ok/warn/bad for done/blocked/error; worktree `⎇ branch`; arrow `→`; broadcast banner = warn-coloured top line `▌ #17 @coordinator → @all …`.
