# tmux 与 standalone 回退执行模板 (`runtime: "tmux" | "standalone"`)

> 当 `swarmctl env --json` 返回 `"runtime": "tmux"`（检测到 `TMUX` 非空）或 `"runtime": "standalone"`（无 T3、无 Rex、无 tmux 的纯终端 / SSH / CI 环境）时加载本模板。

## 目录

1. [环境边界与共用原则](#1-环境边界与共用原则)
2. [`tmux` 模式：镜像 Rex 的角色分组布局](#2-tmux-模式镜像-rex-的角色分组布局)
3. [`standalone` 模式：无复用器回退方案](#3-standalone-模式无复用器回退方案)
4. [Worktree 隔离、广播与落盘收尾](#4-worktree-隔离广播与落盘收尾)

---

## 1. 环境边界与共用原则

无论是 `tmux` 还是 `standalone`，底层状态机与协议与 T3 / Rex 完全一致：
- **状态零污染**：所有 Run 数据保存在 `~/.agent-swarm/runs/<project-slug>/<run-id>/`。
- **工作树隔离**：并行编辑角色统一使用 `swarmctl worktree create`，创建于 `~/.agent-swarm/worktrees/<project-slug>/<run-id>/<member-id>/`。
- **本地 CLI 发现**：仅从 `swarmctl env --json` 返回的 `available_clis`（如 `claude`、`codex`、`agy`、`grok`、`pi`、`dsh`）中挑选执行器，参考 `references/role-routing.md` 保持异构与跨家族验收。

---

## 2. `tmux` 模式：镜像 Rex 的角色分组布局

在 `tmux` 环境下复用与 Rex 相同的视觉心智模型——**当前窗口右侧挂 TUI 看板，每个 `role_group` 独立一个 tmux window，同组多实例在同 window 内分屏**，且一律用 `-d` 保持 Coordinator 焦点不漂移。

### 2.1 启动主控台右侧 TUI 看板

```bash
# 当前窗口右侧分出 45% 窗格运行 TUI 看板，-d 保持焦点留在左侧 Coordinator
tmux split-window -h -p 45 -d "swarmctl tui --run '<RUN_ID>'"
```

TUI 看板同样支持 `b`（广播）、`m`（定向纠偏）、`g`（拓扑图）、`f`（跟随）、`p`（过滤）等全部交互操作（`o` 跳转键仅在 Rex 下触发 `rex focus`）。

### 2.2 按 `role_group` 创建窗口与分屏派生 Worker

先为需要并行修改代码的成员创建隔离 worktree，并把 Brief 写入 Run 目录中的临时文件，再通过 `swarmctl worker-wrap` 启动交互 CLI：

```bash
# 1. 可写角色先建 worktree（只读角色直接传主项目目录；子参数以 swarmctl worktree create --help 为准）
swarmctl worktree create --run "<RUN_ID>" ... --json

# 2. 同 role_group 第 1 个实例：新建独立窗口 role:<group>（-d 不切焦点）
tmux new-window -d -n "role:implementer" -c "<WORKTREE_DIR_1>" \
  "swarmctl worker-wrap --run '<RUN_ID>' --id 'impl-1' --agent 'codex' --brief-file '<BRIEF_1>'"

# 3. 同 role_group 第 2+ 个实例：在同一个 role:<group> 窗口内分屏并自动平铺
tmux split-window -d -t "role:implementer" -c "<WORKTREE_DIR_2>" \
  "swarmctl worker-wrap --run '<RUN_ID>' --id 'impl-2' --agent 'claude' --brief-file '<BRIEF_2>'"
tmux select-layout -t "role:implementer" tiled
```

> 建议把新建 pane 的 ID（可通过 `-P -F "#{pane_id}"` 捕获）记入 `roster.json`（`swarmctl roster update`），方便后续精准唤醒或排查。`worker-wrap` 会自动注入 `SWARMCTL` 绝对路径并把其目录置于 `PATH` 最前，并向当前 pane 写入 `@swarm_owner=swarm:<run>:<member>` 标记（同时设置终端标题）；对不可信模型建议在 `worker-wrap` 命令中追加 `--scrub-env`（可选 `--keep-env A,B`）仅保留业务必需秘密。`--scrub-env` 默认关闭（opt-in），采用分段式秘密名匹配，不会误 scrub `*_MAX_TOKENS`、`*_TOKENS_LIMIT` 或 `SSH_AUTH_SOCK`；`--keep-env` 在 Unix 上精确大小写、Windows 上不区分大小写。

### 2.3 `tmux` 下的消息传递与唤醒

- `swarmctl post` 与 `swarmctl broadcast` 同样把消息原子写入 `board.jsonl`。
- 若需要向指定 tmux pane 投递单行唤醒提示，路由层通过 `tmux send-keys` 发送简短提醒（避免长文本粘连，让 Worker 自行读取 `swarmctl digest --run <RUN_ID> --for <MEMBER_ID>`）。

---

## 3. `standalone` 模式：无复用器回退方案

当终端未运行在 T3、Rex 或 tmux 中（例如普通 macOS Terminal、SSH 会话或自动化环境）时，仍可完整运行多 Agent 蜂群：

### 3.1 启动看板观测（二选一）

- **方式 A（推荐，浏览器 Web 看板）**：
  ```bash
  swarmctl serve --run "<RUN_ID>" --detach --json
  ```
  将返回的 `url`（形如 `http://127.0.0.1:<port>/?run=<RUN_ID>&token=<TOK>`）直接展示给用户，在本地任意浏览器即可打开实时 SSE 看板并发送广播。
- **方式 B（第二终端 TUI 看板）**：
  提示用户在另一个终端窗口运行 `swarmctl tui --run "<RUN_ID>"`。

### 3.2 派生与推进 Worker

- 若本地存在多个无头/非交互模式 CLI（如 `claude -p`、`codex exec` 等），可在隔离 worktree 中以后台子进程并行运行一波 Worker，并在 Brief 中要求它们结束前调用 `swarmctl post --run <RUN_ID> --from <MEMBER> --to @coordinator --tag result "..."`。
- 若环境限制后台并发，则按「Explorer → Implementer → Cross-Family Verifier」的串行波次依次运行，每次衔接都通过 `swarmctl digest --run <RUN_ID> --for <NEXT_MEMBER>` 传递精炼增量上下文。
- 收到用户在 Web 看板发出的广播时，因无 T3/Rex 主动推送通道，Coordinator 在每个波次间隙主动执行 `swarmctl read --run <RUN_ID> --tag broadcast --since <LAST_SEQ> --json` 检查人类新指令（Web UI 也会提供一键 Copy command 按钮）。

---

## 4. Worktree 隔离、广播与落盘收尾

`tmux` 与 `standalone` 收尾流程与 Rex 一致，**清理工作树前必须先过 `landing-check`**：

```bash
# 1. 核查所有 worktree 干净度与分支状态
swarmctl worktree landing-check --run "<RUN_ID>" --json

# 2. 合入确认无误后，先关闭占用这些目录的 Worker tmux pane，再清理 worktree。
#    `worktree remove` 仅在所有权被实证时关闭 roster 中已登记的 tmux pane：
#    `#{pane_current_path}`/`#{pane_start_path}` 位于 worktree 内，或 `@swarm_owner`/`#{pane_title}`
#    等于 `swarm:<run>:<member>`；否则保留 pane 并输出提示（除非传 --keep-pane），
#    文件锁重试仅限明确的占用/锁定错误，其余错误立即失败。
#    ⚠️ 已知局限：tmux 的 pane ID 在 tmux 服务重启后可能被复用，当前实现仅凭「目录位于 worktree 内」也会判定归属；
#    若你在 Worker 的 worktree 目录里手动开过 pane，请传 --keep-pane 并自行关闭 Worker pane。
swarmctl worktree remove --run "<RUN_ID>" ... --json

# 3. 写入终态总结帖并停止守护进程
swarmctl post --run "<RUN_ID>" --from coordinator --to all --tag done "<最终总结>" --json
swarmctl stop --run "<RUN_ID>" --json
```

如在 `tmux` 下希望关闭蜂群期间新建的 `role:*` 窗口，在确认所有输出已复盘后手工关闭对应 tmux window 即可。
