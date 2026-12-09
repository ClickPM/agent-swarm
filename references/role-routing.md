# 异构角色路由与蜂群预设 (`role-routing`)

> 本规范适用于所有运行时（T3 / Rex / tmux / standalone）。核心原则：**按能力动态路由、跨家族交叉验收、绝不硬编码过期模型 ID**。

## 目录

1. [运行时能力发现（禁止硬编码模型 ID）](#1-运行时能力发现禁止硬编码模型-id)
2. [角色能力画像与跨运行时映射](#2-角色能力画像与跨运行时映射)
3. [跨家族 Verifier 原则（Cross-Family Policy）](#3-跨家族-verifier-原则cross-family-policy)
4. [四套即用型蜂群预设（Presets）](#4-四套即用型蜂群预设presets)
5. [用户自然语言按角色覆写](#5-用户自然语言按角色覆写)

---

## 1. 运行时能力发现（禁止硬编码模型 ID）

模型目录和本机 CLI 安装情况随时变化，硬编码旧模型名只会导致调用失败或绕过用户环境配置。Coordinator 必须在每次蜂群组建前基于**实时发现结果**做路由：

- **T3 Code 运行时**：
  - 首次派发前调用一次 `orchestrator_capabilities`，获取当前可用的 `providerInstanceId`（常见涵盖 `antigravity`、`claudeAgent`、`codex`、`devin`、`cursor`、`dsh-acp-interactive`、`pi`）及其实际支持的模型与参数（`options`）。
  - 仅从实时返回列表中选择；若用户点名的 Provider 或模型当前不可用，直接向用户说明，**绝不静默替换为其他 Provider**。
- **Rex / tmux / standalone 运行时**：
  - 直接读取 Step 0 中 `swarmctl env --json` 返回的 `available_clis`（如 `claude`、`codex`、`agy`、`grok`、`pi`、`dsh`；其中 `dsh` 需本机存在已配置的 profile 才会就绪）。
  - 仅派发本机已就绪的 CLI，必要时通过 `--model` 传递用户指定的模型。

---

## 2. 角色能力画像与跨运行时映射

按任务所需的认知特征挑选角色，优先把「强架构 / 强代码 / 强审查 / 强文档 / 强脚本」分配给各自擅长的异构执行器：

| 角色 (`role_group`) | 核心能力特征 | 隔离策略 | T3 推荐 Provider 候选（按实时可用择优） | Rex / tmux 推荐 CLI 候选 |
|---|---|---|---|---|
| `coordinator` | 全局规划、契约裁决、冲突协调、最小改动直修 | `shared` | 当前主会话所在 Provider | 当前主控台 CLI |
| `explorer` | 只读代码库/文档快速广度扫描、证据溯源、复现定位 | `shared`（只读） | `antigravity` / `claudeAgent` / `dsh-acp-interactive` / `pi` | `agy` / `claude` / `grok` / `dsh` / `pi` |
| `architect` / `designer` | 系统架构、接口契约、UI/交互设计、设计规范 | `shared` | `claudeAgent` / `antigravity` | `claude` / `agy` |
| `implementer` | 核心功能编码、重构、并发/系统实现、严格按契约交付 | `worktree`（并行写必隔离） | `codex` / `devin` / `claudeAgent` / `cursor` | `codex` / `claude` / `agy` |
| `writer` | 技术规范、PRD、Skill 文档、结构化中文/双语撰写 | 互不重叠可 `shared`，否则 `worktree` | `antigravity` / `claudeAgent` | `agy` / `claude` |
| `tester` | 脚本工程、集成/冒烟测试、边界用例、CI 验证 | `worktree`（改测试时）或 `shared` | `pi` / `codex` / `devin` / `dsh-acp-interactive` | `pi` / `codex` / `dsh` |
| `verifier` | 独立代码审查、规范对账、命令实证、安全与回归把关 | `shared`（只读审阅） | **必须与 `implementer` 跨家族**（见第 3 节） | **必须与 `implementer` 跨家族** |

> 以上候选顺序仅为能力偏好提示，实际选型始终以实时 `orchestrator_capabilities` / `available_clis` 与用户指令为准。

---

## 3. 跨家族 Verifier 原则（Cross-Family Policy）

**为什么必须跨家族？** 同一模型家族往往共享相似的假设、代码品味和盲区——让同一个家族既写实现又做验收，极易放过隐蔽的边界条件、契约漂移或伪通过测试。

- **默认强制规则**：`verifier` 选择的 Provider / 模型家族**必须不同于** `implementer` 的主家族。
  - 例：`implementer` 用 `codex`（OpenAI）或 `devin` → `verifier` 选 `claudeAgent`（Anthropic）或 `antigravity`（Gemini）。
  - 例：`implementer` 用 `claudeAgent`（Anthropic）→ `verifier` 选 `codex`（OpenAI）或 `antigravity`（Gemini）。
  - 例：多 `implementer` 混合（如 `devin` + `antigravity`）→ `verifier` 选未参与实现的第三家族（如 `codex` 或 `claudeAgent`）。
- **单家族环境回退**：如果当前环境确实仅安装了 1 个可用 Provider / CLI，仍必须启动**独立的新鲜上下文 Verifier 实例**（不复用实现者上下文），套用对抗性检查清单执行实证验收，并在 `roster.json` 的 `note` 中显式标注 `single-family fallback`。

---

## 4. 四套即用型蜂群预设（Presets）

遇到常见工程或产品场景时，直接按以下预设快速建组（可随时按任务规模增减人数）：

### Preset 1：`code-build`（功能开发 / 模块重构）
- **适用**：从 0 到 1 交付新功能、跨模块架构改造、CLI/服务开发。
- **典型编排**：
  1. `explorer`（可选，只读）：快速摸清现有代码边界与依赖，产出契约建议。
  2. `implementer-1..N`（`worktree` 隔离，文件所有权互斥）：按模块并行编码与单测。
  3. `tester`（可选）：编写集成测试 / 冒烟脚本并执行端到端验证。
  4. `verifier`（跨家族，只读）：逐条核对需求契约、文件边界与真实命令输出，出具 `PASS` / `CHANGES_REQUESTED`。

### Preset 2：`deep-investigate`（深度排查 / 多角度调研）
- **适用**：复杂线上故障定位、疑难性能瓶颈、技术方案调研与竞品分析。
- **典型编排**：
  1. `explorer-1..3`（全部 `shared` 只读，按调查维度切分）：例如「日志与监控证据」「代码主路径与边界条件」「历史变更与文档口径」。
  2. `verifier`（跨家族，交叉核验）：专门挑刺与证伪各路假设，核实关键证据是否可复现。
  3. Coordinator 综合各路证据输出根因结论与行动方案。

### Preset 3：`doc-critic`（PRD / 架构设计 / 方案评审）
- **适用**：重要 PRD、技术 RFC、Skill 文档、专利/汇报材料的多视角打磨。
- **典型编排**：
  1. `writer`（可选，若尚无初稿）：基于需求起草结构化正文。
  2. `critic-1..3`（不同模型家族，全只读）：分别从「架构/边界漏洞」「用户体验/清晰度」「安全/运维/落地风险」并行给出带行号的批注。
  3. Coordinator 去重合并分歧，决定采纳项并收口终稿。

### Preset 4：`mass-fix`（批量修复 / 迁移 / Lint 清理）
- **适用**：跨数十个文件的 API 升级、类型补全、批量单测修复、规范统一。
- **典型编排**：
  1. Coordinator 先按目录或文件 glob 切分出严格互斥的分片（Shard）。
  2. `implementer-1..N`（按分片并行，`worktree` 隔离或严格不重叠 `shared`）：各自修复所属分片并跑局部校验。
  3. `verifier`（跨家族）：执行全量构建 / 测试 / Lint 回归，并抽查跨分片一致性。

---

## 5. 用户自然语言按角色覆写

用户用自然语言指定的角色映射优先级**高于**预设默认推荐。Coordinator 解析后写入 `roster.json`，并在启动前简明复述分工表让用户一眼看清：

- **中文示例**：
  - 「用 `code-build` 开蜂群，让 codex 写 Go、claude 做跨模型 review、agy 写文档、pi 写冒烟脚本」
    → `implementer=codex`，`verifier=claudeAgent/claude`，`writer=antigravity/agy`，`tester=pi`。
  - 「给 implementer 开 3 个并发，分别负责 auth、billing、ui，验收用 claude」
    → `role_group="implementer"` 下派生 `@impl-1` / `@impl-2` / `@impl-3`（Rex 下自动同 Tab 分屏），`verifier=claude`。
- **英文示例**：
  - `"Run deep-investigate with 2 explorers (antigravity + codex) and a claudeAgent verifier"`
    → `@explorer-1=antigravity`，`@explorer-2=codex`，`@verifier-1=claudeAgent`。
  - `"Override verifier to codex with high reasoning; keep everything else default"`
    → 仅覆写 `verifier` 对应 Provider 及 `options`（如通过 `orchestrator_capabilities` 确认支持对应选项）。

> **冲突提醒**：若用户的手动指定会导致 `implementer` 与 `verifier` 落入同一模型家族，简短提示一次风险并尊重用户最终决定；若指定的 Provider/模型当前不可用，明确报错并询问备选，绝不私自替补。
