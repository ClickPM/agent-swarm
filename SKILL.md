---
name: agent-swarm
description: Cross-runtime multi-agent swarm orchestrator (T3 Code, Rex terminal, tmux, standalone) backed by `swarmctl` with a live Board (T3 side-panel Web UI or Rex right-pane TUI), bidirectional broadcast, heterogeneous model/CLI role routing, git worktree isolation, and cross-family verification. Use proactively whenever a task splits into 2+ parallel workstreams, needs specialized roles (explorer, implementer, designer, doc-writer, tester, cross-model verifier), or benefits from independent multi-model cross-checking — including parallel coding, multi-module refactoring, deep investigation, PRD/design/doc critique, and mass fixes. Triggers on `/agent-swarm`, `agent-swarm`, `swarm`, `multi-agent`, `parallel agents`, `cross-model review`, `开蜂群`, `拉蜂群`, `多Agent协作`, `多模型协同`, `异构编排`, `跨模型交叉审查`, `并行开发`, `并行排查`, `多角色评审`.
---

# Agent Swarm — 跨运行时异构多 Agent 蜂群编排

本技能以 **Coordinator-First（主控编排）** 模式驱动异构多 Agent 协作，底层由自包含 Go 工具 `swarmctl` 提供跨运行时统一的看板状态、双向广播与工作区管理。所有运行状态严格写入仓库外部 `~/.agent-swarm/runs/<project-slug>/<run-id>/`，永不污染项目的 `git status` 或 `.git/`。

---

## Step 0：环境自检与按需加载（每次启动必先执行）

在启动任何蜂群之前，先确认 `swarmctl` 可用并执行运行时探测。不要靠猜测决定当前环境，也不要一次把所有运行时模板全部读进上下文——**只加载当前运行时对应的 1 份模板**，以保持上下文精炼。

```bash
# 1. 检查 swarmctl 是否已安装（安装位置：~/.local/bin/swarmctl）
command -v swarmctl || ~/.agents/skills/agent-swarm/scripts/install.sh

# 2. 探测当前运行时、本地可用 CLI 与推荐模板（可用 --runtime 手动覆写）
swarmctl env --json
```

`swarmctl env --json` 按严格优先级探测运行时：
1. `t3`：`T3CODE_THREAD_ID`、`T3_ACP_MCP_NODE` 或 `T3_ACP_MCP_CALL` 任一非空。
2. `rex`：`REX_BLOCK` 非空（或 `--runtime rex` 且 `rex` CLI 可达）。
3. `tmux`：`TMUX` 非空。
4. `standalone`：回退模式（纯终端 / SSH / 无复用器）。

根据输出中的 `runtime`（或 `recommended_template`），**仅读取**对应 1 份运行时模板，外加 2 份共享规范：

| `runtime` 值 | 必读运行时模板（三选一） | 必读共享规范 |
|---|---|---|
| `t3` | `references/runtime-t3.md` | `references/role-routing.md` + `references/brief-contract.md` |
| `rex` | `references/runtime-rex.md` | `references/role-routing.md` + `references/brief-contract.md` |
| `tmux` / `standalone` | `references/runtime-tmux.md` | `references/role-routing.md` + `references/brief-contract.md` |

> 文件根目录为 `~/.agents/skills/agent-swarm/`（例如读取 `~/.agents/skills/agent-swarm/references/runtime-t3.md`）。

---

## Step 1：拆解目标、规划分工与初始化 Run

1. **界定并行边界与互斥文件所有权**：
   - 明确每个子任务的目标、输入契约和**独占文件所有权（`ownership`）**；禁止两个可写 Worker 同时编辑同一文件，避免无谓的合并冲突。
   - 规模控制：默认 2–5 个角色；只有单一目标且无交叉验收需求的小任务，直接单兵完成，不要强开蜂群。
2. **动态路由异构角色**（详见 `references/role-routing.md`）：
   - 按任务类型套用 4 套预设之一（`code-build`、`deep-investigate`、`doc-critic`、`mass-fix`），或响应用户的自然语言角色指定。
   - **跨家族验收原则**：默认让 `verifier` 使用与 `implementer` 不同的模型/供应商家族，避免同源盲区。
   - 在 T3 中**必须先调用一次 `orchestrator_capabilities`** 获取实时可用 Provider/Model，严禁硬编码过期模型 ID；在 Rex/tmux 中以 `swarmctl env --json` 返回的 `available_clis` 为准。
3. **初始化看板与花名册**：

```bash
# 创建 Run 目录、plan.json、roster.json 与 #1 [plan]
swarmctl init --project "<PROJECT_DIR>" --title "<RUN_TITLE>" --json

# 写入目标、子线程与文件所有权（详细可选参数见 swarmctl plan set --help）
swarmctl plan set --run "<RUN_ID>" ... --json

# 更新 init 已自动注册的 coordinator，并登记各 Worker（详细可选参数见 swarmctl roster --help）
swarmctl roster update --run "<RUN_ID>" --id coordinator ... --json
swarmctl roster add --run "<RUN_ID>" ... --json
```

---

## Step 2：启动实时看板与派生 Worker（按运行时分支）

严格遵循 Step 0 读入的 `references/runtime-*.md`，核心差异速览：

- **T3 Code (`references/runtime-t3.md`)**：
  - 看板：`swarmctl serve --run <RUN_ID> --detach --json` 启动本地 HTTP+SSE 看板（绑定 `127.0.0.1` + 32 字节随机 `token` + `Host`/`Origin` 校验），并用 `preview_open({ target: { kind: "environment-port", port, path: "/?run=<RUN_ID>&token=<TOK>" }, open: true })` 在 T3 侧栏打开并保持开启。打开后明确提醒用户点击 Preview 右上角 **“Take Control” /「接管控制」**（处于「智能体在操作」状态时 T3 Preview 使用压缩截屏流会导致画面发糊，点击接管后恢复原生高分渲染并自适应面板宽度；不要循环调用 `preview_resize`）。看板支持 `layout=auto|portrait|landscape` URL 参数（默认 `auto`）与页面头部布局切换按钮。**内联 `html_render` 不是蜂群看板**，留给 Coordinator 在需要时渲染最终结果图表。
  - 执行模式：默认 **Wave 模式**（`delegate_task(mode: "async", isolation: "shared"|"worktree")`）；**仅当用户明确要求**给角色开持久化/可交互线程时，才启用 **Persistent 模式**（`t3_thread_launch` + `t3_thread_send` + `t3_thread_wait`）。
  - **T3 严禁手工执行 `swarmctl worktree`**——子工作树统一交由 T3 原生 `isolation: "worktree"` 或 `workspaceStrategy` 管理。跨仓库任务注意：本地 `delegate_task` 只在当前线程项目目录运行，Brief 必须使用绝对路径并明确提醒 Worker 先 `cd <target-repo-abs-path>` 再执行 shell 命令，不得误改默认仓库。
- **Rex Terminal (`references/runtime-rex.md`)**：
  - 看板（Tab 1 右侧 45%）：`swarmctl rex-layout --run <RUN_ID> --json` 在当前 `$REX_BLOCK` 右侧分屏运行 `swarmctl tui --run <RUN_ID>`（`--focus=false`，Coordinator 留在左侧保留焦点）。
  - 角色分组 Tab（Tab 2..N）：用 `swarmctl rex-spawn` 按 `role_group` 分组——同组第 1 个实例新建 `role:<group>` Tab，同组第 2+ 个实例在**同一个角色 Tab 内**交替 `right`/`below` 分屏，绝不为同角色狂开散乱 Tab。
  - 并行写隔离：可写 Worker 先通过 `swarmctl worktree create` 分配 `~/.agent-swarm/worktrees/<project-slug>/<run-id>/<member-id>/`，再作为 `--cwd` 传入 `rex-spawn`；`worker-wrap` 自动输出 OSC 7501 状态指示灯，可选启用 `rex do ~/.agents/skills/agent-swarm/rex/swarm-watch.lua` 0-token 看门狗。
- **tmux / standalone (`references/runtime-tmux.md`)**：
  - `tmux` 复用相同“主控台分屏 + 角色分组窗口”模型与 `swarmctl worktree`；`standalone` 通过 `swarmctl serve` Web 看板或独立终端 `swarmctl tui` 观测，配合非交互 CLI 执行。

---

## Step 3：下发标准 Brief、协同推进与交叉验收

详细模板与验收规则见 `references/brief-contract.md`，Coordinator 在运行期遵守 4 条护栏：

1. **公开且自包含的 Brief**：每个 Worker 启动时没有主会话记忆，Brief 必须写清 `RUN_ID`、`MEMBER_ID`、独占文件、禁改文件、验收标准、以及回报方式（`swarmctl post` 或沙箱受限时的 `BOARD_POST` JSON 块回退）。后续波次先执行 `swarmctl digest --run <RUN_ID> --for <MEMBER_ID>` 注入增量上下文与置顶广播，避免重复塞全量历史。
2. **双向广播无缝同步**：
   - Coordinator 变更决策或紧急纠偏时，使用 `swarmctl broadcast --run <RUN_ID> --from coordinator --to all "<指令>"` 写入置顶 `[broadcast]`（Rex 自动 2s 防抖唤醒对应 pane；T3 Wave 取消过时 delegate 并通过 `digest` 置顶透传）。
   - 用户在看板 UI（T3 侧栏 Web 或 Rex 右侧 TUI）发出的广播会写入 `from: "human"` 的 `[broadcast]`，并自动回推主会话（T3 中完整 ACP `acp-mcp-call` 优先，否则自动回退至 `t3 thread send` CLI；可用 `swarmctl env --json` 查看 `.t3.push_channel` 自检，或用 `--no-t3-push` 关闭；Rex 经 `rex send` 唤醒主 pane）。收到人类广播后立即暂停重排或响应。
3. **跨家族 Verifier 实证验收**：验收必须给 `PASS` 或带 `file:line` 与真实命令输出的 `CHANGES_REQUESTED`；小问题 Coordinator 直接随手修，不必为两行改动重拉 Worker。
4. **熔断与热切换**：同一修复闭环最多 **2 轮（`max_rounds: 2`）**，超限立刻发 `[escalate]` 向用户升级决策；遇到 Provider 额度/容量报错时，按 `role-routing.md` 热切换备用 Provider（保留跨家族原则；若切换用户点名的 Provider 需先告知），并在 `roster.json` 记录原因。

---

## Step 4：落盘强检、合入与优雅收尾

在向用户宣告完成或清理任何工作区之前，**必须执行落盘检查（Landing Check）**：

1. **验收工作区状态**：
   - Rex / tmux / standalone：运行 `swarmctl worktree landing-check --run <RUN_ID> --json`，确认所有分支干净、无遗漏未提交改动、合并无冲突后，先关闭占用该目录的 Worker 窗格（或统一执行 `swarmctl stop --run <RUN_ID> --close-rex-panes`），再执行 `swarmctl worktree remove`（不自动关窗格，遇瞬时目录占锁会短重试并给出提示）。
   - T3：确认所有 `worktree` delegate 的提交/改动已审阅并妥善合入或移交；若使用了 Persistent 模式，收尾时用 `t3_thread_organize(action: "archive")` 归档角色线程。
2. **发终态帖并停机**：
   ```bash
   swarmctl post --run "<RUN_ID>" --from coordinator --to all --tag done "<最终汇总>" --json
   swarmctl stop --run "<RUN_ID>" --json   # Rex 下如需一并关闭看板/Worker 窗格可加 --close-rex-panes
   ```
3. **向用户交付结果**：输出简洁的最终报告（改动路径、验证命令与结果、遗留风险）。在 T3 中，若产出包含多维数据对比或指标趋势，可再用 `html_preview` + `html_render` 展示结果图表。

---

## `swarmctl` 核心命令速查

| 命令 | 用途 |
|---|---|
| `swarmctl env [--json]` | 探测运行时与本机 CLI；JSON 含 `swarmctl_path`、`.t3.push_channel` / `.t3.t3_cli` / `.t3.can_push`（支持 `--runtime` 覆写） |
| `swarmctl init --project DIR --title TITLE [...] [--json]` | 初始化 Run 目录、`plan.json`、`roster.json` 与 `#1 [plan]` |
| `swarmctl runs [--status active\|completed\|all] [--limit N] [--json]` | 列出活跃或历史 Run 概览及成员状态计数 |
| `swarmctl plan get\|set --run ID [...] [--json]` | 读取或更新 `plan.json` |
| `swarmctl roster add\|update\|list --run ID [...] [--json]` | 增改查 `roster.json` 成员与状态 |
| `swarmctl post --run ID --from M [--to A,B] [--tag T] [--channel C] [--body-file F] [--no-deliver] [--json] [MSG]` | 追加 `#seq` 到 `board.jsonl` 并触发唤醒路由 |
| `swarmctl broadcast --run ID --from M [--to all\|coordinator\|@role] [--body-file F] [--json] [MSG]` | 广播置顶指令并推送至主会话 / Workers |
| `swarmctl read --run ID [--since N] [--to M] [--from M] [--tag T] [--tail N] [--json]` | 查询看板消息；`--since N` 返回 `seq > N`（不含 `#N`） |
| `swarmctl digest --run ID --for M [--since N] [--max-chars 6000] [--json]` | 生成省 Token 增量摘要（未读广播置顶）；`--since N` 包含 `seq > N`（不含 `#N`） |
| `swarmctl rex install\|uninstall\|status [--json]` | 一键安装/卸载/查看内置 Rex 插件（命令面板 Actions + 浮层看板 + 远端 Host 支持 + 自动校验重载） |
| `swarmctl rex-layout --run ID [--coord-block B] [--ratio 45] [--json]` | Rex Tab 1 右侧分屏运行 TUI 看板（`--focus=false`） |
| `swarmctl rex-spawn --run ID --id M --role-group G --agent CLI [--model M] [--cwd DIR] [--brief-file F] [--scrub-env] [--keep-env A,B] [--json]` | Rex 角色分组 Tab 派生 Worker（首实例建 Tab，2+ 同 Tab 分屏；自动注入 `SWARMCTL`+`PATH`） |
| `swarmctl worker-wrap --run ID --id M --agent CLI [--model M] [--brief-file F] [--scrub-env] [--keep-env A,B]` | 输出 OSC 7501 状态灯、运行交互 CLI、注入 `SWARMCTL`+`PATH` 并在退出时更新花名册 |
| `swarmctl worktree create\|list\|landing-check\|remove --run ID [...] [--json]` | 管理隔离 git worktree（仅 Rex/tmux/standalone）与落盘审计；remove 不自动关窗格，遇瞬时锁短重试并提示关闭占用终端 |
| `swarmctl serve --run ID [--port 0] [--detach] [--idle-timeout 2h] [--no-t3-push] [--json]` | 启动本地 HTTP+SSE Web 看板与投递守护进程 |
| `swarmctl tui --run ID` | 启动终端 TUI 看板（`b` 广播、`m` 纠偏、`o` 跳转 Rex Tab、`g` 拓扑、`f` 跟随、`p` 过滤） |
| `swarmctl stop --run ID [--close-rex-panes] [--json]` | 优雅停止守护进程并标记 Run 完成 |

---

## 参考文档索引（按需加载）

- `references/runtime-t3.md` — T3 Code 执行模板（Wave 默认模式 + Persistent 持久线程模式 + 侧栏看板 + `t3_push` 广播回推）
- `references/runtime-rex.md` — Rex Terminal 执行模板（Tab 1 分屏 + Tab 2..N 角色分组 Tab 内分屏 + OSC 7501 + 看门狗）
- `references/runtime-tmux.md` — tmux 与 standalone 回退执行模板
- `references/role-routing.md` — 异构能力路由、跨家族 Verifier 原则、4 套预设与自然语言角色覆写
- `references/brief-contract.md` — 标准公开 Brief 模板、看板标签、`BOARD_POST` 沙箱回退、Verifier 验收协议、熔断与落盘检查
