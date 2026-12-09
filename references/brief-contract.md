# 公开 Brief、看板通信与验收熔断契约 (`brief-contract`)

> 本规范定义了 Coordinator 与所有 Worker 之间的消息协议、标准 Brief 模板、沙箱回退机制、Verifier 实证验收标准，以及熔断、额度热切换与落盘强检护栏。

## 目录

1. [看板通信协议 (`board.jsonl`)](#1-看板通信协议-boardjsonl)
2. [标准化公开 Brief 模板（直接套用）](#2-标准化公开-brief-模板直接套用)
3. [沙箱回退协议 (`BOARD_POST` 代码块)](#3-沙箱回退协议-board_post-代码块)
4. [Verifier 交叉验收协议 (`PASS` vs `CHANGES_REQUESTED`)](#4-verifier-交叉验收协议-pass-vs-changes_requested)
5. [熔断机制、额度热切换与强制落盘检查](#5-熔断机制额度热切换与强制落盘检查)

---

## 1. 看板通信协议 (`board.jsonl`)

看板是整个蜂群的唯一共享事实源，每条记录为一行紧凑 JSON，带严格单调递增序号 `#seq`。

- **允许的 `tag` 枚举（共 10 个，严禁自造标签）**：
  - `plan`：初始目标与分工计划（`#1 [plan]`）
  - `brief`：派发给成员的公开任务书
  - `result`：成员阶段性或最终交付汇报
  - `review`：Verifier 的实证验收结论
  - `broadcast`：高优先级置顶指令（`meta.sticky: true`，Coordinator 或人类发出）
  - `blocker`：阻塞求援（缺依赖、契约歧义、权限/环境受阻）
  - `monitor`：看门狗或状态巡检事件
  - `escalate`：触发熔断或无法自决时向人类升级
  - `done`：Run 最终完成汇总
  - `note`：一般性补充说明或纠偏备注
- **增量上下文拉取（省 Token 且防漏广播）**：
  在派发第 2+ 波次或修复轮次前，Coordinator 先为目标成员生成增量摘要：
  ```bash
  swarmctl digest --run "<RUN_ID>" --for "<MEMBER_ID>" --since "<LAST_READ_SEQ>" --max-chars 6000 --json
  ```
  `digest` 会自动把所有**未读置顶广播（`[broadcast]`）固定在最顶部**，随后按相关性压缩近期帖子，既省 Token 又确保 Worker 绝不会漏掉人类或 Coordinator 的中途转向。
  - **`--since N` 语义（`read` 与 `digest` 相同）**：返回 `seq > N` 的帖子（**不包含 `#N`**）；若要包含 `#N` 请传 `N-1`，若要从头读取请传 `0`。
  - **自动 Secrets 脱敏**：`swarmctl post` / `broadcast` 写入 `board.jsonl` 前会自动将常见密钥、Token、私钥块与授权头替换为 `[REDACTED]`，并在 `meta.redacted` 记录替换次数；这是**尽力而为**的纵深防御（基于格式匹配，无法覆盖所有凭证形态，例如参数式 `Authorization: Digest ...` 的 `response` 值目前不会被遮盖），不构成在消息中粘贴密钥的许可；真正的防线是下方的 Secrets Hygiene 硬规则与 `--scrub-env`。

---

## 2. 标准化公开 Brief 模板（直接套用）

Worker 默认从干净上下文启动，看不到主会话历史。每份 Brief 都应公开、自包含、无歧义，并在派发前同步记录到看板（`--tag brief`）：

```markdown
# Swarm Assignment — @<MEMBER_ID> (`role_group: <ROLE_GROUP>`)

## Run Context
- `RUN_ID`: `<RUN_ID>`
- `MEMBER_ID`: `<MEMBER_ID>`
- `ROLE_GROUP`: `<ROLE_GROUP>` (Round `<ROUND>` / max 2)
- `WORKSPACE`: `<CWD_OR_ISOLATION_MODE>`

## Active Broadcasts & Incremental Digest
<粘贴 `swarmctl digest --run <RUN_ID> --for <MEMBER_ID>` 输出；首波若无广播写 "None">

## Required Reading (Single Source of Truth)
1. `<绝对路径或项目相对路径，如 SPEC.md / 关键代码文件>`

## Exclusive File Ownership (ONLY touch these)
- `<glob 或精确文件路径 1>`
- `<glob 或精确文件路径 2>`

## Forbidden Files (Owned by Peers — Do NOT Edit)
- `<同伴负责的目录或文件>`

## Task & Done Criteria
1. <具体交付目标 1>
2. <具体交付目标 2>
3. 必须实际运行以下验证命令并汇报真实退出码与关键输出；验证命令必须使用项目配置的解释器 / 工具链（例如 `.venv/bin/python`），不得凭系统默认环境侥幸通过：
   - `<verification command, e.g. go test ./... / npm test / bash scripts/smoke-test.sh>`
4. 若宿主机 hook / 护栏拦截某条命令，必须如实报告拦截事实与原始错误，使用宿主认可的替代命令继续验证；严禁绕过或禁用安全护栏。

## Secrets Hygiene（硬规则）
- 严禁打印环境变量清单或批量导出：`env`、`printenv`、`set`、`export -p`、PowerShell `Get-ChildItem Env:` 均在禁止之列。
- 严禁读取、回显或复制凭据文件、Token、私钥、Cookie 或等价秘密材料；禁止把真实密钥写入代码、提交、日志、看板帖子或测试夹具。
- 只允许做存在性检查，例如：`[ -n "${VAR:-}" ] && echo set`（输出不得包含变量值）。
- `--scrub-env` 默认为关（opt-in）；开启后按分段式秘密名匹配 scrub（`*_MAX_TOKENS`、`*_TOKENS_LIMIT` 等限额变量不受影响），需要用到的 CLI 鉴权变量必须显式 `--keep-env`（Unix 精确大小写、Windows 不区分大小写）；`SSH_AUTH_SOCK` 等凭据套接字不会被 scrub，是否保留自行显式决策。

## Reporting Protocol
- **常规回报**（完成后或遇到阻塞时立即执行）：
  ```bash
  "${SWARMCTL:-swarmctl}" post --run "<RUN_ID>" --from "<MEMBER_ID>" --to @coordinator --tag result "<简明结论 + 改动文件 + 实测命令结果>"
  ```
  遇到阻塞无法推进时立即改用 `--tag blocker` 汇报，不要死磕空转。
- **沙箱受限回退**：如果当前运行环境的沙箱禁止访问或写入 `~/.agent-swarm/runs/...`，请在最终回复末尾输出一个标准 `BOARD_POST` JSON 代码块（见下方格式），由 Coordinator 代为落盘。

> `swarmctl` 派生的 Worker（`rex-spawn` / `worker-wrap`）会自动注入 `SWARMCTL` 绝对路径并把其目录置于 `PATH` 最前，因此 `"${SWARMCTL:-swarmctl}"` 总是可用；但 T3 `delegate_task` 并非由 `swarmctl` 派生，Coordinator 必须把 `swarmctl env --json` 中 `.swarmctl_path` 的绝对路径显式写进 Brief（例如 `export SWARMCTL=<swarmctl_path>` 或直接替换命令前缀）。
```

---

## 3. 沙箱回退协议 (`BOARD_POST` 代码块)

当 Worker 运行在受限沙箱（例如部分 T3 Provider 禁止写入工作树之外的 `~/.agent-swarm/`）无法直接调用 `swarmctl post` 时，Worker 在最终回复末尾附上**精确格式的 `BOARD_POST` 围栏块**：

````markdown
```BOARD_POST
{
  "from": "impl-1",
  "to": ["coordinator"],
  "channel": "main",
  "tag": "result",
  "body": "Implemented store + flock + digest. Ran `go test ./...` (exit 0, 18 passed). Touched: internal/store/*.go."
}
```
````

Coordinator 收到包含 `BOARD_POST` 的回复后，校验 `tag` 在 10 个合法值内，并立即代为权威落盘（加 `--no-deliver` 避免重复触发自身唤醒）：

```bash
swarmctl post --run "<RUN_ID>" \
  --from "impl-1" --to "coordinator" --channel "main" --tag "result" --no-deliver \
  "Implemented store + flock + digest. Ran \`go test ./...\` (exit 0, 18 passed). Touched: internal/store/*.go." --json
```

---

## 4. Verifier 交叉验收协议 (`PASS` vs `CHANGES_REQUESTED`)

Verifier 的核心价值是**用证据把关**，而不是礼貌性夸奖。严禁接受没有命令实证或行级核对的「看起来没问题」。

### Verifier 必查清单
1. **契约一致性**：逐项对照需求 / `SPEC.md` 检查接口、字段、CLI 参数与边界行为。
2. **文件所有权边界**：确认 `git diff --name-only` 未越权修改同伴文件，无误提交的临时文件或密钥。
3. **真实命令验证**：亲自运行测试 / 构建 / 冒烟脚本，附带真实退出码与关键输出片段。
4. **并发、安全与回归风险**：重点检查锁、竞态、路径校验、错误处理与既有功能回归。
5. **Secrets 泄露检查**：确认代码、提交、日志、看板帖子与测试夹具中没有真实 API Key、Token、私钥或凭据文件内容。

### 标准结论格式（写入 `--tag review --to @coordinator`）

- **验收通过**：
  ```markdown
  VERDICT: PASS
  Checked Commands:
  - `go test -race ./...` -> exit 0 (24/24 passed)
  - `bash scripts/smoke-test.sh` -> exit 0
  Audit Summary:
  - Spec & schema parity verified against `design/SPEC.md`.
  - File ownership clean; no stray artifacts.
  Minor Non-Blocking Notes: (optional)
  ```

- **要求修改**：
  ```markdown
  VERDICT: CHANGES_REQUESTED
  Findings:
  1. [P0-blocker] `src/swarmctl/internal/server/auth.go:48` — `Origin` header check allows prefix match instead of exact localhost origin.
     - Evidence: `curl -H "Origin: http://127.0.0.1.evil.com" ...` returned HTTP 200 instead of 403.
     - Expected: Parse URL host strictly and allow only `127.0.0.1` / `localhost`.
  2. [P1-major] `scripts/install.sh:22` — Fails when `~/.local/bin` does not exist yet.
     - Evidence: `bash scripts/install.sh` -> exit 1 (`No such file or directory`).
     - Expected: `mkdir -p "$HOME/.local/bin"` before copy.
  ```

> Coordinator 收到 `CHANGES_REQUESTED` 后：仅剩 `P2-minor` 或极小单行改动可直接由 Coordinator 顺手修完并复跑验证；存在 `P0`/`P1` 问题则按运行时的规范发起第 2 轮修复与复检。

---

## 5. 熔断机制、额度热切换与强制落盘检查

### 5.1 修复轮次熔断 (`max_rounds: 2`)

同一个 Implementer ↔ Verifier 闭环**最多允许 2 轮**（`round: 1` 初版交付 + 验收 → `round: 2` 针对性修复 + 复检）。

- 若第 2 轮复检仍然出现 `CHANGES_REQUESTED`，**立即熔断**，绝不陷入死循环烧 Token：
  1. Coordinator 发布升级帖：
     ```bash
     swarmctl post --run "<RUN_ID>" --from coordinator --to all --tag escalate \
       "熔断触发（已达 max_rounds=2）：<未收敛的 P0/P1 问题 + 已尝试方案 + 2~3 个备选决策>" --json
     ```
  2. 将花名册对应成员状态标为 `blocked`，向用户简明汇报现状并等待人类拍板。

### 5.2 Provider 额度 / 容量异常热切换（Hot-Swap）

当某个 Worker 遭遇额度耗尽、限流、认证失效或服务不可用时：
1. 更新 `roster.json` 中原成员状态为 `error` 并在 `note` 记录报错原因（不要抹去审计痕迹）。
2. 依据 `references/role-routing.md` 从实时可用清单中挑选替补 Provider / CLI：
   - **保持跨家族原则**：替补后 `verifier` 仍应与 `implementer` 分属不同模型家族。
   - **尊重用户指定**：在 T3 中如果原 Provider 是用户显式点名的，先向用户说明不可用并确认替补人选，不要静默改换。
3. 将替补成员写入 `roster.json`，用 `swarmctl digest` 注入最新上下文与当前工作树进度后继续派发（原工作树上的已有干净提交可无缝承接）。

### 5.3 强制落盘检查（Mandatory `landing-check`）

在清理任何 worktree、归档线程或发送 `[done]` 之前，**必须**执行落盘检查，防止未提交代码随工作树删除而永久丢失：

- **Rex / tmux / standalone**：
  ```bash
  swarmctl worktree landing-check --run "<RUN_ID>" --json
  ```
  必须确认每个可写成员均满足：无未提交脏改动、无遗漏的未追踪有效文件、目标分支包含预期提交且可干净合入。确认通过并完成合入后，才可执行 `swarmctl worktree remove` 与 `swarmctl stop`。
- **T3 Code**：
  逐一核对每个 `isolation: "worktree"` delegate（或 `workspaceStrategy` 持久化线程）的提交记录与工作树状态，确认全部预期改动已合入目标分支或按用户要求完整保留后，再执行 `t3_thread_organize(action: "archive")`（如启用了 Persistent 模式）与 `swarmctl stop --run "<RUN_ID>" --json`。
