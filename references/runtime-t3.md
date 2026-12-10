# T3 Code 运行时执行模板 (`runtime: "t3"`)

> 当 `swarmctl env --json` 返回 `"runtime": "t3"`（检测到 `T3CODE_THREAD_ID`、`T3_ACP_MCP_NODE` 或 `T3_ACP_MCP_CALL`）时加载本模板。

## 目录

1. [T3 运行时边界与不可违背的规则](#1-t3-运行时边界与不可违背的规则)
2. [实时看板与内联 HTML 的职责边界](#2-实时看板与内联-html-的职责边界)
3. [默认模式：Wave 并行编排 (`t3_mode: "wave"`)](#3-默认模式wave-并行编排-t3_mode-wave)
4. [按需模式：持久化线程 (`t3_mode: "persistent"`)](#4-按需模式持久化线程-t3_mode-persistent)
5. [双向广播与主会话自动回推 (`t3_push`)](#5-双向广播与主会话自动回推-t3_push)
6. [沙箱限制处理与优雅收尾](#6-沙箱限制处理与优雅收尾)

---

## 1. T3 运行时边界与不可违背的规则

T3 Code 原生接管了多 Provider 调度、线程生命周期与 git worktree 绑定。遵循以下边界，可以避免死锁、孤儿工作树和无效模型调用：

1. **先查能力再选型（每线程仅调用一次）**：在首次 `delegate_task` 之前，必须先调用 `orchestrator_capabilities`。之后仅在发生 Provider 错误或用户要求切换 Provider 时再次调用。严禁硬编码过期模型 ID；若用户指定的 Provider 或模型不在实时清单中，如实告知用户，绝不静默降级或私自换模型。
2. **禁止 Shell 手建子工作树**：在 T3 模式下**不要**运行 `swarmctl worktree create` 或手工 `git worktree add`。隔离编辑统一通过 `delegate_task(isolation: "worktree")`（Wave 模式）或 `t3_thread_launch(workspaceStrategy)`（Persistent 模式）交给 T3 绑定，否则 T3 无法正确追踪子工作树并易残留脏目录。
3. **禁止轮询等待**：发起异步 `delegate_task` 后，遵守其返回的 `next` 指引，直接结束当前回合等待系统事件唤醒——**绝不**循环调用 `task_status`、`sleep`、watcher 或定时器轮询。
4. **禁止对子线程发 `t3_thread_send` 做复检**：在 Wave 模式下，每一轮新的审查、复检或二轮修复都必须发起全新的 `delegate_task`（附带最新 Brief、问题清单与 `swarmctl digest`），不要往 `childThreadId` 上追发消息。
5. **正确取消任务**：需要中止过时或多余的 delegate 时，统一调用 `task_cancel`，绝不对 `childThreadId` 调用 `t3_thread_interrupt`。
6. **小改动随手修**：Verifier 报出的微小改动（如拼写、单行配置、注释修正）由 Coordinator 直接修复，不必再起一轮 delegate。
7. **跨仓库路径显式化**：T3 本地 `delegate_task` 只在当前线程的项目目录中运行；跨仓库协作时 Brief 必须全部使用绝对路径，并明确提醒 Worker 在执行 shell 命令前先 `cd <target-repo-abs-path>`，不得误改默认仓库。

---

## 2. 实时看板与内联 HTML 的职责边界

T3 环境下同时存在「侧栏 Preview 面板」与「对话内联 `html_render`」，两者职责必须严格分离：

- **Live Swarm Board（独占 T3 侧栏 Preview）**：
  - 看板是随 SSE 实时刷新的交互控制台（支持查看状态图、过滤消息、向主会话或 `@all` 发广播），必须运行在本地 HTTP+SSE 守护进程并通过 T3 侧栏打开。
- **内联 `html_render`（明确不是蜂群看板）**：
  - **禁止**把 `html_render` 当作蜂群看板反复刷屏。
  - 将 `html_preview` + `html_render` 保留给 Coordinator 在蜂群收尾时，按需展示最终产出的数据对比图表、性能趋势或可视化分析报告。

### 启动并打开侧栏看板

```bash
# 1. 启动后台 HTTP+SSE 看板（仅绑定 127.0.0.1，自动生成 32-byte hex token，默认 2h 空闲回收）
swarmctl serve --run "<RUN_ID>" --detach --json
```

返回值（同时持久化在 `~/.agent-swarm/runs/<project-slug>/<run-id>/server.json`）包含 `port`、`token`、`url` 和 `t3_push_enabled`。随后通过 T3 侧栏打开看板（如 `preview_open` 为延迟加载工具，先用 `tool_search` 获取 schema 再经 `tool_call` 调用）：

```json
{
  "name": "preview_open",
  "arguments": {
    "target": {
      "kind": "environment-port",
      "port": 43120,
      "path": "/?run=<RUN_ID>&token=<TOKEN>"
    },
    "open": true
  }
}
```

> **保持开启**：蜂群运行期间**不要关闭**这个侧栏看板标签页，用户需要持续用它观测进度与发送广播。
>
> **务必提醒用户接管 Preview（像素级清晰渲染）**：`preview_open` 打开侧栏看板后，立即明确告诉用户点击 Preview 侧栏右上角的 **“Take Control” /「接管控制」**。当面板仍处于 **「智能体在操作」** 状态时，T3 Preview 通过有损压缩截屏流（CDP screencast）回传画面，文字与细节会明显发糊，且视口可能固定在模拟尺寸（`preview_resize` 不会传播到页面本身，不要反复调用）。点击 **「接管控制」** 后会立即切换为原生高分交互渲染并自适应面板宽度；若经由跨机 Linked Environment 远程查看，也可直接在本地浏览器打开看板 URL 获得原生 2× Retina 清晰度。看板 URL 支持 `layout=auto|portrait|landscape` 查询参数（默认 `auto`），页面头部也提供布局切换按钮。

---

## 3. 默认模式：Wave 并行编排 (`t3_mode: "wave"`)

绝大多数任务使用默认的 **Wave 模式**（`plan.json` 中 `"t3_mode": "wave"`）：每一波（Wave）并行派发一组职责清晰、文件互斥的异步 `delegate_task`，等待全部返回后汇总并进入下一波（如交叉验收或修复）。

### 标准编排步骤

1. **探测能力与初始化**：
   - 调用 `orchestrator_capabilities` 获取当前可用 `providerInstanceId` 与模型列表。
   - 执行 `swarmctl init`、`swarmctl plan set`、`swarmctl roster add`，并在 `roster.json` 中记录每个成员的 `provider`、`model`、`options` 与 `isolation`。
   - 启动侧栏看板（`swarmctl serve --detach` + `preview_open`）。
2. **派发 Wave 1（探索 / 实现）**：
   - 跨仓库任务再次检查 Brief：`delegate_task` 只在当前线程项目目录中执行，因此 Brief 必须使用绝对路径，并明确要求 Worker 先 `cd <target-repo-abs-path>` 再运行 shell 命令、不要修改默认仓库。
   - 只读调研、代码审查、架构分析、互不重叠文档写作 → `isolation: "shared"`。
   - 会并行修改源码或存在依赖安装/编译产物的实现角色 → `isolation: "worktree"`（保证工作树隔离）。
   - 在同一回合中并行发出多个 `delegate_task`：
     ```json
     {
       "task": "<按 references/brief-contract.md 组装的公开 Brief>",
       "target": {
         "providerInstanceId": "<来自 orchestrator_capabilities>",
         "model": "<实时可用模型>",
         "options": {}
       },
       "isolation": "worktree",
       "mode": "async",
       "clientRequestId": "<run_id>-impl-1-r1"
     }
     ```
   - 派发完成后将返回的 `taskId` / `childThreadId` 更新到 `roster.json`（`swarmctl roster update`），随后停止调用工具，等待唤醒。
3. **汇总 Wave 1 并派发 Wave 2（跨家族 Verifier 验收）**：
   - 收到完成通知后，检查看板新帖（`swarmctl read --run <RUN_ID> --since <N> --json`）；若某些沙箱受限的 delegate 输出了 `BOARD_POST` JSON 块，由 Coordinator 补录进 `board.jsonl`。
   - 使用 `swarmctl digest --run <RUN_ID> --for verifier --json` 生成增量摘要，向**不同模型家族**的 Provider 派发全新的 `delegate_task` 执行实证验收。
4. **修复闭环（受 `max_rounds: 2` 熔断保护）**：
   - 若 Verifier 返回 `CHANGES_REQUESTED`：微小问题由 Coordinator 直接修；实质问题发起全新的 `delegate_task`（携带 `digest` 与 `file:line` 缺陷清单，绝不用 `t3_thread_send`），完成后再发起新 Verifier `delegate_task` 复检。超过 2 轮仍未收敛则发 `[escalate]` 交由用户决策。

---

## 4. 按需模式：持久化线程 (`t3_mode: "persistent"`)

**仅当用户明确要求**为角色创建可交互、可持续对话的独立 T3 线程（如「给每个角色开持久化线程」「我想自己进角色线程插话」）时，才启用 `t3_mode: "persistent"`。不要在普通「并行 / 蜂群 / subagent」请求下擅自创建顶级线程。

### 工具链路

1. **创建角色线程**：使用 `t3_thread_launch` 为每个角色开启顶级线程：
   - 需要隔离编辑时设置 `workspaceStrategy`（独立任务用默认远端分支 `remote/branch` 且 `startFromOrigin: true`；依赖未推送提交时用本地基线）。
   - 共享项目根目录时省略 `workspaceStrategy`。
   - 在 `roster.json` 中记录每个成员的 `t3_thread_id`。
2. **持续引导与等待**：
   - 派发任务、同步广播或补充上下文：`t3_thread_send(threadId, message, mode: "steer"|"queue")`。
   - 等待指定线程完成当前回合：`t3_thread_wait`。
3. **向用户提及线程**：在回复中引用任意 T3 线程时，**原样使用其 `link`**，不要只写纯标题或裸 UUID。
4. **收尾归档**：合入并确认所有工作树改动后，调用 `t3_thread_organize(action: "archive")` 归档角色线程，保持工作区整洁。

---

## 5. 双向广播与主会话自动回推 (`t3_push`)

### 方向 A：看板 Web UI（人类） → 主会话 / `@all`

当 `swarmctl serve` 在 T3 环境下启动，且检测到任意完整 T3 推送通道时，`server.json` 默认启用 `"t3_push_enabled": true`（如需禁用，启动时传 `--no-t3-push`）。通道优先级为：完整 ACP `acp-mcp-call`（`T3_ACP_MCP_ENDPOINT` + `T3_ACP_MCP_AUTHORIZATION` + `T3_ACP_MCP_NODE`/`T3_ACP_MCP_CALL`）优先；否则自动回退到 `t3` CLI（`t3 thread send --json <threadId> -`，按 `SWARM_T3_CLI` → `PATH` → `$HOME/.local/bin/t3` 解析），因此 Claude/Codex 等非 Antigravity T3 会话同样可获得 `t3_push_enabled: true`。CLI 回退会校验 thread id（禁止前导 `-`，字符集 `[A-Za-z0-9._:%-]`，长度 1–256），并要求 `t3 thread send --json` 输出为无错误字段的 JSON 对象；Windows 上优先使用原生 `t3.exe`（在 `.cmd`/`.bat` 包装下拒绝 cmd.exe 元字符）。可用 `swarmctl env --json` 自检 `.t3.push_channel`、`.t3.t3_cli` 与 `.t3.can_push`。

用户在侧栏 Web 看板发送广播时，触发 `POST /api/broadcast`：
1. 服务端原子追加 `#seq [broadcast]`（`from: "human"`，`to: ["coordinator"]` 或 `["all"]`，`meta.sticky: true`）到 `board.jsonl`，并通过 SSE 实时广播给前端。
2. 当 `t3_push_enabled: true` 时，服务端优先通过完整 ACP 通道将广播推送到主会话；缺少完整 ACP 配置但存在 `t3` CLI 时，自动改用 `t3 thread send --json <threadId> -`（消息原文走 stdin）：
   ```bash
   acp-mcp-call t3_thread_send '{"threadId":"<coord_thread_id>","message":"[Swarm Broadcast #seq] ...","mode":"queue"}'
   # 或 CLI 回退：printf '%s' '<message>' | t3 thread send --json <threadId> -
   ```
3. **安全护栏（`swarmctl serve` 内置）**：
   - 仅监听 `127.0.0.1:<port>`，绝不绑定 `0.0.0.0`。
   - 每次 Run 生成 32 字节加密随机 hex `token`；所有 `/api/*` 接口（含全部 `POST` 写接口）要求 `X-Swarm-Token` 请求头，`?token=` 仅限 `GET /` 引导与 `GET /api/events`（SSE `EventSource`）。
   - 校验 `Host` 为 `127.0.0.1` / `localhost` 且有效端口与监听端口一致（无端口 `Host` 按 HTTP 默认端口 `80` 处理），并在存在 `Origin` 头时校验精确 `http` 同源主机与有效端口。
   - 若 `--no-t3-push` 关闭了自动推送或推送失败，Web UI 自动展示一键 **"Copy command"** 回退按钮，方便用户直接粘贴到主会话。

### 方向 B：Coordinator → Workers

```bash
swarmctl broadcast --run "<RUN_ID>" --from coordinator --to all "暂停修改旧 schema，改用 v2 字段" --json
```

- **Wave 模式**：该指令在 `board.jsonl` 中标记为 `sticky: true`。若某运行中的 delegate 已明显基于过时前提工作，立即调用 `task_cancel` 终止它；之后每个新派发的 delegate 通过 `swarmctl digest --run <RUN_ID> --for <member>` 自动将未读广播置顶在 Brief 最前方。
- **Persistent 模式**：除写入看板外，同时对目标角色线程调用 `t3_thread_send(mode: "steer"|"queue")` 实时纠偏。

---

## 6. 沙箱限制处理与优雅收尾

- **沙箱写入受限回退**：部分 T3 Provider 的沙箱禁止 delegate 写入项目工作树以外的 `~/.agent-swarm/runs/...`。在 Brief 中明确告知 Worker：若 `swarmctl post` 报权限或沙箱错误，改为在最终回复末尾输出标准 `BOARD_POST` 代码块（格式见 `references/brief-contract.md`），由 Coordinator 代为落盘：
  ```bash
  swarmctl post --run "<RUN_ID>" --from "<MEMBER>" --to coordinator --tag result --no-deliver "<SUMMARY>" --json
  ```
- **收尾清单**：
  1. 逐一检查所有 `worktree` 产出的提交、diff 与验证输出，完成合入或明确移交路径。
  2. Persistent 模式下执行 `t3_thread_organize(action: "archive")`。
  3. 写入终态帖并停止看板守护进程：
     ```bash
     swarmctl post --run "<RUN_ID>" --from coordinator --to all --tag done "<最终结论>" --json
     swarmctl stop --run "<RUN_ID>" --json
     ```
  4. 向用户汇报最终结论；如任务涉及量化对比或可视化结果，此时可使用 `html_preview` + `html_render` 呈现独立的结果图表。
