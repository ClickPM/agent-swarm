# Rex Terminal 运行时执行模板 (`runtime: "rex"`)

> 当 `swarmctl env --json` 返回 `"runtime": "rex"`（检测到 `REX_BLOCK` 非空，或 `--runtime rex` 且 `rex` CLI 可达）时加载本模板。

## 目录

1. [Rex 视觉布局契约](#1-rex-视觉布局契约)
2. [步骤一：初始化 Tab 1 主控台与右侧 TUI 看板](#2-步骤一初始化-tab-1-主控台与右侧-tui-看板)
3. [步骤二：Worktree 隔离与角色分组 Tab 派生](#3-步骤二worktree-隔离与角色分组-tab-派生)
4. [OSC 7501 状态灯与可选 0-Token 看门狗](#4-osc-7501-状态灯与可选-0-token-看门狗)
5. [双向广播、防乱码唤醒与快捷键](#5-双向广播防乱码唤醒与快捷键)
6. [落盘强检与收尾清理](#6-落盘强检与收尾清理)

---

## 1. Rex 视觉布局契约

Rex 模式下遵循严格的「**Tab 1 主控台左右分屏 + Tab 2..N 按角色分组 Tab、同角色 Tab 内分屏**」拓扑，让用户既能在主控台一眼看到全局进度，又能按职责快速切换观察同类 Worker，而不被十几个零散 Tab 淹没：

```text
Tab 1: Main Console（当前 Tab，Coordinator 始终保持焦点）
┌──────────────────────────────┬────────────────────────┐
│  Coordinator 主会话 (55%)     │  Swarm Board TUI (45%) │
│  $REX_BLOCK [保留焦点]        │  swarmctl tui --run ID │
└──────────────────────────────┴────────────────────────┘

Tab 2: role:implementer（同角色多实例在同一个 Tab 内交替 right/below 分屏）
┌────────────────────────┬────────────────────────┐
│  @impl-1               │  @impl-2               │
│  (1st: rex window new) │  (2nd: split right)    │
│                        ├────────────────────────┤
│                        │  @impl-3               │
│                        │  (3rd: split below)    │
└────────────────────────┴────────────────────────┘

Tab 3: role:verifier                  Tab 4: role:explorer
┌───────────────────────────────┐     ┌───────────────────────────────┐
│  @verifier-1                  │     │  @explorer-1                  │
└───────────────────────────────┘     └───────────────────────────────┘
```

关键约定：
- **绝不抢夺焦点**：所有布局与派生命令一律携带 `--focus=false`，让用户在 Tab 1 左侧安心与 Coordinator 对话。
- **Tab 命名**：每个角色组对应一个 `role:<role_group>` Tab（如 `role:implementer`、`role:verifier`、`role:explorer`、`role:designer`、`role:tester`）；每个 pane 的 `--label` 标注为 `@<member-id>`。

---

## 2. 步骤一：初始化 Tab 1 主控台与右侧 TUI 看板

在完成 `swarmctl init` 与 `swarmctl plan set` 后，一步拉起右侧实时看板：

```bash
swarmctl rex-layout --run "<RUN_ID>" --coord-block "$REX_BLOCK" --ratio 45 --json
```

底层执行等价于：
```bash
rex split -b "$REX_BLOCK" --split=right --ratio 45 --label "Swarm Board" --focus=false --json \
  -- swarmctl tui --run "<RUN_ID>"
```

- `swarmctl rex-layout` 会自动把 `coord_block_id` 和 `board_block_id` 写回 `plan.json`，供后续路由器和收尾清理使用。
- **右侧 TUI 看板快捷键**：
  - `b`：向 `@all` 或 `@coordinator` 发送人类广播（立即唤醒主控台/Worker）
  - `m`：向单个成员定向发纠偏消息（steer）
  - `o`：一键跳转到选中 Worker 所在的 Rex Tab / Block
  - `g`：切换关系拓扑视图（Graph）
  - `f`：切换自动跟随最新消息（Follow）
  - `p`：按成员过滤看板（Filter）
- **可选 Web 看板**：如果用户更偏好在浏览器查看，可额外运行 `swarmctl serve --run "<RUN_ID>" --detach --json`。Rex 环境下 Web 看板支持 `POST /api/rex/focus`（调用 `rex focus <window_id>` / `rex focus <block_id>`），在网页里点击成员也能直接切回对应 Rex 终端窗格。

---

## 3. 步骤二：Worktree 隔离与角色分组 Tab 派生

### 3.1 决定隔离策略

- **只读角色**（`explorer`、`verifier`、文档审阅）：直接使用项目主目录作为 `--cwd`。
- **并行可写角色**（多个 `implementer`、`tester`）：先用 `swarmctl worktree create` 创建仓库外隔离工作树（位于 `~/.agent-swarm/worktrees/<project-slug>/<run-id>/<member-id>/`），既隔离编辑与构建产物，又不弄脏主工作区：

```bash
# 为可写成员创建隔离 worktree（完整子参数以 swarmctl worktree create --help 为准）
swarmctl worktree create --run "<RUN_ID>" ... --json
```

### 3.2 准备 Brief 文件并调用 `swarmctl rex-spawn`

把按 `references/brief-contract.md` 写好的 Brief 存到临时文件（如 `~/.agent-swarm/runs/<project-slug>/<run-id>/brief-impl-1.md`），然后派生 Worker：

```bash
# 1st 实例：role_group="implementer" 尚无 Tab -> 自动执行 rex window new "role:implementer" ... --focus=false
swarmctl rex-spawn --run "<RUN_ID>" \
  --id "impl-1" \
  --role-group "implementer" \
  --agent "codex" \
  --cwd "<WORKTREE_DIR_1>" \
  --brief-file "<BRIEF_1_PATH>" \
  --json

# 2nd 实例：同为 role_group="implementer" -> 自动锚定该组已有 block，在同一 Tab 内 --split=right 分屏
swarmctl rex-spawn --run "<RUN_ID>" \
  --id "impl-2" \
  --role-group "implementer" \
  --agent "claude" \
  --cwd "<WORKTREE_DIR_2>" \
  --brief-file "<BRIEF_2_PATH>" \
  --json

# 3rd 实例：同组第 3 个 -> 自动在同 Tab 内交替 --split=below 分屏形成整齐网格
swarmctl rex-spawn --run "<RUN_ID>" \
  --id "impl-3" \
  --role-group "implementer" \
  --agent "agy" \
  --cwd "<WORKTREE_DIR_3>" \
  --brief-file "<BRIEF_3_PATH>" \
  --json
```

如需要指定具体模型，追加 `--model "<MODEL>"`（仅对支持模型参数的交互 CLI 生效；`dsh` 需本机已配置交互式终端 profile 如 `tui` 且不静默忽略 `--model`）。`swarmctl rex-spawn` 底层通过 `swarmctl worker-wrap` 启动本地交互式 CLI（`claude`、`codex`、`agy`、`grok`、`pi`、`dsh`），自动注入 `SWARMCTL` 绝对路径并把该目录置于 `PATH` 最前（保证 Worker 能可靠调用 `"${SWARMCTL:-swarmctl}"`），并把 `rex_window_id` 与 `rex_block_id` 回填到 `roster.json`。对不可信或低可信模型，建议追加 `--scrub-env`（必要时配合 `--keep-env A,B`，例如 `--scrub-env --keep-env OPENAI_API_KEY`）仅保留业务必需秘密。`--scrub-env` 默认为关（opt-in），采用分段式秘密名匹配（按 `_`/`-`/`.` 与驼峰边界切词），因此 `OPENAI_MAX_TOKENS`、`LLM_TOKENS_LIMIT` 等限额变量与 `SSH_AUTH_SOCK` 这类凭据套接字不会被误 scrub（是否保留 `SSH_AUTH_SOCK` 由你显式决定）；需要保留的 CLI 鉴权变量必须显式列入 `--keep-env`（Unix 精确大小写，Windows 不区分大小写）。

---

## 4. OSC 7501 状态灯与可选 0-Token 看门狗

- **原生 Tab 状态指示（OSC 7501）**：
  `swarmctl worker-wrap` 在 Worker 启动、执行、正常完成与异常退出时自动向终端输出 **OSC 7501** 转义序列（`working` / `done` / `error`），并在进程退出时回写 `roster.json`（`blocked` 状态由 Worker 自身在遇阻时通过 OSC 7501 或 `swarmctl post --tag blocker` 主动上报）。Rex 会在未聚焦的 `role:*` Tab 标题栏直接展示运行状态图标，无需切 Tab 轮询。
- **可选 0-Token 看门狗（Lua）**：
  对于长时间运行的蜂群，可在独立后台窗格运行自带的 Rex Lua 脚本（显式绑定本次 `run_id`，全程消耗 **0 LLM Token**）监听 `child_exited` 与 OSC 7501 状态跃迁：
  ```bash
  rex split -b "$REX_BLOCK" --split=below --ratio 15 --focus=false --label "Swarm Watch" \
    -- rex do ~/.agents/skills/agent-swarm/rex/swarm-watch.lua run_id="<RUN_ID>"
  ```
- **可选 Rex 快捷键集成**：
  用户若希望在 Rex 全局绑定快捷操作（如一键聚焦看板、通过 `rex.ui.input` 发起广播），需在 `~/.config/rex/init.lua` 中加载 `~/.agents/skills/agent-swarm/rex/init-snippet.lua`（例如 `dofile(...)`），**不要**用 `rex do` 一次性执行该配置片段。

---

## 5. 双向广播、防乱码唤醒与快捷键

Rex 路由器内置**按目标 `block_id` 串行化 + 2 秒防抖合并（coalescing）**机制：短时间内连续多条通知会合并为单行提示再执行 `rex send` + 短暂停顿 + `rex send-key enter`，彻底避免并发向终端灌入文本导致的输入错乱或粘连。

1. **Coordinator → Workers（广播纠偏）**：
   ```bash
   swarmctl broadcast --run "<RUN_ID>" --from coordinator --to all "接口签名已改为 V2，请先跑 swarmctl digest" --json
   ```
   路由器写入置顶 `#seq [broadcast]`，并向所有匹配的存活 `rex_block_id` 投递单行唤醒通知。
2. **人类在右侧 TUI 看板 → Coordinator / `@all`**：
   在右侧 TUI 按 `b` 发送广播，写入 `from: "human"` 的 `[broadcast]`，路由器自动向 `coordinator.rex_block_id`（以及 `to` 包含 `all` 时的全部 Worker block）注入单行唤醒提示。
3. **Worker → Coordinator / 同伴（如 `@verifier`）**：
   Worker 完成任务或遇到阻塞时执行：
   ```bash
   swarmctl post --run "<RUN_ID>" --from impl-1 --to @coordinator --tag result "已完成模块 X，测试全绿" --json
   ```
   路由器以 2 秒防抖唤醒目标 block，Coordinator 无需定时轮询即可及时推进下一阶段。

---

## 6. 落盘强检与收尾清理

在合入代码、删除 worktree 或关闭窗格之前，**必须**通过 `landing-check` 审计全部隔离工作树：

```bash
# 1. 审计所有 worktree（检查未提交脏文件、未追踪临时文件、分支提交状态）
swarmctl worktree landing-check --run "<RUN_ID>" --json
```

若任一工作树不干净，先让对应 Worker 或 Coordinator 补齐提交/清理无用产物，直到 `landing-check` 全部通过。

```bash
# 2. 按需合入各分支后，先关闭 Worker 窗格（或统一执行
#    swarmctl stop --run "<RUN_ID>" --close-rex-panes --json），再清理对应 worktree。
#    尤其在 Windows 上，占用目录的终端会导致 git worktree remove 锁定失败。
swarmctl worktree remove --run "<RUN_ID>" ... --json

# 3. 写入终态总结帖并优雅停机
swarmctl post --run "<RUN_ID>" --from coordinator --to all --tag done "<最终总结>" --json
swarmctl stop --run "<RUN_ID>" --json
```

> 若用户希望收尾时一并关闭本次 Run 创建的看板分屏与 Worker 窗格，追加 `--close-rex-panes`：`swarmctl stop --run "<RUN_ID>" --close-rex-panes --json`。默认保留窗格以便用户事后复盘终端输出。`worktree remove` 仅在所有权被实证时关闭 Worker Rex block：花名册内引用唯一、不是 Coordinator/Board/调用者 block，且 `rex block inspect`/`call` 元数据匹配 worktree cwd 或 `swarm:<run>:<member>` 属主标记（Worker 启动时会通过 `SWARM_OWNER` 环境变量与终端标题写入该标记）；任何无法证实的情况一律保留窗格并向 stderr 发出提示（除非传 `--keep-pane`；Coordinator/Board block 永不自动关闭）。文件锁重试仅限明确的占用/锁定错误（如 `being used by another process`、`resource busy`、Windows 针对 worktree 内路径的 `unable to unlink ... Access is denied`），其余错误立即失败。

> ⚠️ 已知局限：归属判定是启发式的（cwd / 标题 / 属主标记），尚未改为「创建时登记、只关登记过的窗格」。若你曾在 Worker 的 worktree 目录内手动开过 block，请传 `--keep-pane` 并手动关闭 Worker block。Windows 上 worktree 内的永久 `Access is denied`（ACL）仍可能被当作占用重试，最多多等约 4.5 秒后返回原错误。
