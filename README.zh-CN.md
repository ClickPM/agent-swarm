# agent-swarm

[English](README.md)

一个通用、可自动感知运行时的多 Agent 蜂群编排技能与跨平台单文件 Go 工具（`swarmctl`）——完整复刻 Google Antigravity `/swarm` 的共享看板协作模型，并扩展为面向 **T3 Code**、**Rex Terminal**、**tmux** 与 **standalone** 的**异构多模型团队协作引擎**。

![Swarm Board Preview](design/board-preview.png)

---

## 核心特性

- **运行时自动感知**：启动第一步运行 `swarmctl env --json`，按严格优先级自动识别 `t3` / `rex` / `tmux` / `standalone`，暴露绝对路径 `swarmctl_path` 与 `.t3.push_channel` / `.t3.t3_cli` / `.t3.can_push`，并仅按需加载对应的 1 份执行模板（`references/runtime-*.md`），节省上下文。
- **异构多模型角色编排**：按能力画像动态把不同角色路由给不同 Provider / CLI（如 Claude 做 UI 设计、Devin/Codex 编码、Gemini 写文档、Codex 做跨模型对抗审查、Pi/Step-5 写单测与脚本），默认强制 **Cross-Family Verifier（跨家族验收）**，绝不硬编码过期模型 ID。
- **单文件跨平台可视化 Board（`swarmctl`）**：纯 Go（`CGO_ENABLED=0`）单二进制同时内嵌两套对齐面板：
  - **实时 Web 看板（`swarmctl serve`）**：零 CDN 自包含单页应用（Overview / Board / 角色分组 Roster / 带时间轴回放的 SVG `@mention` 关系图 / 深浅双主题），在 **T3 Code 侧栏**通过 `preview_open` 直接实时 SSE 渲染并支持 `Last-Event-ID` 断线续传。
  - **原生终端 TUI（`swarmctl tui`）**：基于 Bubble Tea + Lipgloss，共享同一套状态源与配色映射，原生服务 **Rex 右侧分屏**、tmux、SSH 远端宿主机与 Windows 终端。
- **Rex 角色分组标签页布局**：
  - **Tab 1**：左侧主会话 Coordinator（保留焦点）+ 右侧 45% 实时 TUI 看板。
  - **Tab 2..N**：按 `role_group` 分配标签页（`role:implementer`、`role:verifier`、`role:explorer` 等）；**同角色多实例自动在同一个标签页内交替 `right`/`below` 分屏**，配合 **OSC 7501** 在未聚焦标签栏原生展示运行状态灯。
- **T3 双模执行与清晰的 HTML 职责边界**：
  - **默认 `wave` 波次模式**：基于 `delegate_task` 异步波次编排 + `orchestrator_capabilities` 实时发现 + T3 原生 `isolation: "worktree"`。
  - **按需 `persistent` 持久化线程模式**：仅在用户明确要求为角色开独立可对话线程时启用 `t3_thread_launch` + `t3_thread_send` + `t3_thread_wait` + `t3_thread_organize(archive)`。
  - T3 对话内联 `html_render` **不再承担蜂群看板职责**，完全开放给主会话用于最终结果图表与对比汇报。
- **双向主会话广播与防乱码唤醒**：
  - 主会话 → 全体/指定角色置顶广播（`swarmctl broadcast`）。
  - Board 面板（人类在 T3 侧栏 Web 或 Rex 右屏 TUI 输入）→ 主会话实时回推（T3 中完整 ACP `acp-mcp-call` 优先，否则自动回退至 `t3 thread send` CLI，支持 `--no-t3-push` 关闭；Rex 经共享守护进程 2s 防抖合批 + 就绪态校验的 `rex send` 投递）。
- **本地安全加固**：严格仅绑定 `127.0.0.1`、每轮 32 字节加密随机 Token、严格 RFC 6454 Same-Origin 与有效端口校验、全部 `POST` 写接口强制 `X-Swarm-Token` 请求头、前端 `sessionStorage` 刷新保活并擦除 URL Token、Unix `0600` / Windows 创建期受保护所有者 ACL（`D:P(A;;GA;;;<SID>)`）、终端控制序列清洗、看板帖子自动 Secrets 脱敏（`[REDACTED]` + `meta.redacted`）、Worker 可选 opt-in `--scrub-env` / `--keep-env A,B`（分段式秘密名匹配）、自动 `SWARMCTL` + `PATH` 注入、所有权实证后关闭窗格的 `worktree remove`（窄化锁重试），以及 `landing-check` 失败关闭式落盘审计。

---

## 系统架构

```text
                       ┌──────────────────────────────────────┐
                       │       Coordinator（主控会话）          │
                       │  任意 Agent：Claude / Codex / AGY / Pi│
                       │  • swarmctl env --json 自动识别环境   │
                       │  • 拆解互斥所有权 & 路由异构角色       │
                       │  • 驱动波次 / 交叉验收 / 落盘收尾      │
                       └──────────┬────────────────▲──────────┘
                                  │                │
         ┌────────────────────────┼────────────────┴────────────────────────┐
         ▼ (T3 Code 运行时)       │                                         ▼ (Rex 运行时)
┌────────────────────────────┐    │                              ┌─────────────────────────────┐
│ T3 侧栏：实时 Web 看板      │    │                              │ Tab 1：主会话(55%) | TUI(45%)│
│ preview_open -> 127.0.0.1  │    │                              │ Tab 2：role:implementer     │
│ 双执行模式：                │    │                              │   [@impl-1 | @impl-2/@impl-3│
│  • wave（默认）             │    │                              │ Tab 3：role:verifier        │
│  • persistent（显式启用）   │    │                              │ OSC 7501 状态灯 + 防抖广播   │
└─────────────┬──────────────┘    │                              └──────────────┬──────────────┘
              └───────────────────┼────────────────┬────────────────────────────┘
                                  ▼                ▼
                 ┌──────────────────────────────────────────────────┐
                 │  ~/.agent-swarm/runs/<project-slug>/<run-id>/    │
                 │  plan.json · roster.json · board.jsonl · server  │
                 │  （完全位于仓库外，绝不污染 git status 或 .git/）   │
                 └──────────────────────────────────────────────────┘
```

---

## 快速开始

### 前置依赖
- **Go 1.24+**（源码构建 `swarmctl`，支持 `CGO_ENABLED=0` 零依赖交叉编译）
- **Git**（用于 worktree 隔离与 `landing-check` 落盘审计）
- 至少一个宿主运行时：**T3 Code**、**Rex Terminal**（`rex`）、**tmux** 或本机 Agent CLI（`claude`、`codex`、`agy`、`grok`、`pi`、`dsh`）

### 一键安装

```bash
git clone https://github.com/ClickPM/agent-swarm.git
cd agent-swarm
./scripts/install.sh
```

`scripts/install.sh` 会自动完成：
1. 先检查所有目标全局技能目录不存在非软链的 `agent-swarm` 目录冲突（安全前置检查，拒绝误覆盖）。
2. 编译纯 Go 单文件 `swarmctl` 并原子替换安装到 `~/.local/bin/swarmctl`。
3. 将本仓库软链至 `~/.agents/skills/agent-swarm`、`~/.claude/skills/agent-swarm`，以及本机已安装引擎的专属目录（Antigravity `agy` / T3 Antigravity 的 `~/.gemini/config/skills/agent-swarm`、`~/.grok/skills/agent-swarm`、`~/.cursor/skills/agent-swarm`），确保所有 Agent 都能在任意项目中通过 `/agent-swarm` 发现此技能。

确认 `~/.local/bin` 已加入 `PATH`：

```bash
export PATH="$HOME/.local/bin:$PATH"
```

### 在 T3 Code 中使用

在任意项目主会话中直接用自然语言或 `/agent-swarm` 唤起：

```text
/agent-swarm 并行实现支付重试模块与 Webhook 验签：
编码交给 Codex，跨模型审查交给 Claude Opus，集成测试脚本交给 Pi。
```

Coordinator 将自动执行：
1. 运行 `swarmctl env --json` → 识别 `t3` 并仅加载 [`references/runtime-t3.md`](references/runtime-t3.md)。
2. 调用 `orchestrator_capabilities` 实时解析可用 Provider 与模型。
3. 执行 `swarmctl serve --detach` 并调用 `preview_open` 在 **T3 右侧侧栏**打开实时 SSE Web 看板；同时提醒用户点击 Preview 右上角 **“Take Control” /「接管控制」**（Agent 控制的 Preview 固定 `1280×800` 模拟视口，`preview_resize` 不会传播到页面）。看板支持 `layout=auto|portrait|landscape`（默认 `auto`）与页面头部布局切换按钮。
4. 按默认 **Wave 波次模式**并行派发 `delegate_task`（并行改代码自动使用 `isolation: "worktree"`）、执行跨家族 Verifier 实证验收（`max_rounds: 2` 熔断）并优雅收尾。

如需为每个角色开启独立可对话的顶级线程，直接说明**「使用持久化线程模式」**即可切换。

### 在 Rex Terminal 中使用

在 Rex 会话窗格中直接唤起 `/agent-swarm`，自动构建如下布局：

```text
Tab 1: Main Console（主控台，Coordinator 始终保持焦点）
┌──────────────────────────────┬────────────────────────┐
│  Coordinator 主会话 (55%)     │  Swarm Board TUI (45%) │
│  $REX_BLOCK [保留焦点]        │  swarmctl tui --run ID │
└──────────────────────────────┴────────────────────────┘

Tab 2: role:implementer（同角色多实例在同一个 Tab 内交替分屏）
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

**TUI 看板快捷键**：`Tab` 切换分栏 · `j/k` 移动 · `Enter`/`Space` 展开详情 · `f` 跟随最新 · `p` 按成员过滤 · `g` 提及关系图 · `b` 广播（`@all` / `@coordinator`）· `m` 定向插话 · `o` 跳到选中角色的 Rex 标签页 · `q` 退出。

**可选 Rex Lua 增强**：
- **0-Token 异常看门狗**（在独立分屏运行）：
  ```bash
  rex split -b "$REX_BLOCK" --split=below --ratio 15 --focus=false --label "Swarm Watch" \
    -- rex do ~/.agents/skills/agent-swarm/rex/swarm-watch.lua run_id="<RUN_ID>"
  ```
- **Rex 全局快捷键**：在 `~/.config/rex/init.lua` 中引入：
  ```lua
  dofile(os.getenv("HOME") .. "/.agents/skills/agent-swarm/rex/init-snippet.lua")
  ```

---

## `swarmctl` 核心命令速查

| 命令 | 用途 |
|---|---|
| `swarmctl env [--runtime ...] [--json]` | 探测运行时（`t3`/`rex`/`tmux`/`standalone`）与本机可用 CLI；JSON 含 `swarmctl_path` 与 `.t3.push_channel` |
| `swarmctl init --project DIR --title TITLE [...] [--json]` | 初始化 Run 目录、`plan.json`、`roster.json` 与 `#1 [plan]` |
| `swarmctl plan get\|set --run ID [...] [--json]` | 读取或更新目标、Outcome Threads 与互斥文件所有权 |
| `swarmctl roster add\|update\|list --run ID [...] [--json]` | 维护成员角色、模型、分支与运行状态 |
| `swarmctl post --run ID --from M [--to A,B] [--tag T] [...] [MSG]` | 原子追加 `#seq` 至 `board.jsonl` 并触发唤醒路由 |
| `swarmctl broadcast --run ID --from M [--to all\|coordinator\|@role] [MSG]` | 写入置顶 `[broadcast]` 并向主会话/成员路由广播 |
| `swarmctl read --run ID [--since N] [--to M] [--tag T] [--tail N] [--json]` | 查询看板消息；`--since N` 返回 `seq > N`（不含 `#N`） |
| `swarmctl digest --run ID --for M [--since N] [--max-chars 6000] [--json]` | 优先级预算增量摘要（未读广播强制置顶，严格不超字符上限）；`--since N` 包含 `seq > N`（不含 `#N`） |
| `swarmctl rex-layout --run ID [--coord-block B] [--ratio 45] [--json]` | Rex Tab 1 右侧分屏启动 TUI 看板（`--focus=false`）并拉起共享投递守护进程 |
| `swarmctl rex-spawn --run ID --id M --role-group G --agent CLI [...] [--scrub-env] [--keep-env A,B] [--json]` | 按 `role_group` 派生 Rex Worker（首实例新开 Tab，第 2+ 同 Tab 交替分屏）；自动注入 `SWARMCTL` + `PATH` |
| `swarmctl worker-wrap --run ID --id M --agent CLI [--model M] [--brief-file F] [--scrub-env] [--keep-env A,B]` | 输出 OSC 7501 状态灯、注入 `SWARMCTL` + `PATH`、拉起交互 CLI 并在退出时同步花名册 |
| `swarmctl worktree create\|list\|landing-check\|remove --run ID [...] [--keep-pane] [--json]` | 管理隔离 git worktree（Rex/tmux/standalone）与失败关闭式落盘强检；remove 默认关闭存活 Worker pane（可用 `--keep-pane` 保留）并重试瞬时锁 |
| `swarmctl serve --run ID [--port 0] [--detach] [--idle-timeout 2h] [--no-t3-push] [--json]` | 启动本地 HTTP+SSE Web 看板与投递守护进程 |
| `swarmctl tui --run ID` | 启动跨平台终端 TUI 看板 |
| `swarmctl stop --run ID [--close-rex-panes] [--json]` | 优雅停机（校验进程实例身份）、更新 Run 完成态并可选关闭 Rex 窗格 |

---

## 目录结构

```text
agent-swarm/
├── SKILL.md                    # 全局技能总入口（渐进式披露）
├── README.md / README.zh-CN.md # 中英双语文档
├── LICENSE                     # MIT 许可证
├── design/
│   ├── SPEC.md                 # 契约正本（CLI / Schema / 布局 / 安全护栏）
│   ├── board-mockup.html       # 自包含 Web 看板设计稿（源自 Claude Artifact）
│   ├── board-preview.png       # 暗色宽屏 + 浅色窄栏视觉预览图
│   ├── design-tokens.md        # Web CSS 与 Bubble Tea / Lipgloss 配色令牌
│   └── artifact-meta.json      # Artifact 来源与核验记录
├── references/                 # 按运行时按需加载的执行模板与协作规范
│   ├── runtime-t3.md
│   ├── runtime-rex.md
│   ├── runtime-tmux.md
│   ├── role-routing.md
│   └── brief-contract.md
├── rex/                        # 可选 Rex Lua 看门狗与 init.lua 快捷键片段
│   ├── swarm-watch.lua
│   └── init-snippet.lua
├── scripts/
│   ├── build.sh                # 当前平台或 `--all` 5 平台零 CGO 交叉构建
│   ├── install.sh              # 一键构建、安装 ~/.local/bin/swarmctl 与全局软链
│   └── smoke-test.sh           # 7 阶段隔离端到端冒烟验证
└── src/swarmctl/               # 自包含纯 Go 源码与竞态单测集
    ├── cmd/swarmctl/
    └── internal/{store,envdetect,router,server,web,worktree,tui}/
```

---

## 本地开发与验证

```bash
# 静态检查 + 全部 8 个 Go 包竞态单测
cd src/swarmctl && go vet ./... && go test -count=1 -race ./...

# 7 阶段全链路隔离冒烟测试（使用独立临时 SWARM_HOME 与临时 git 仓库）
bash scripts/smoke-test.sh

# 5 平台零 CGO 交叉编译（darwin/linux/windows，arm64/amd64）
bash scripts/build.sh --all
```

---

## 开源协议

[MIT](LICENSE)
