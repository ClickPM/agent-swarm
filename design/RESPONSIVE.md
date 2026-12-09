# Swarm Board 响应式布局规范（Responsive v2）

> 适用范围：`src/swarmctl/internal/web/index.html`（Web 看板）与 `src/swarmctl/internal/tui/tui.go`（TUI 看板）。
> 视觉语言、token、组件沿用 `design-tokens.md` 和 `board-mockup.html`，本文件**只改布局**，不新增颜色或字体。
> 参考实现：`design/board-mockup-responsive.html`。它基于当前 `index.html` 复制而来，已经完整实现本文的判定、切换、成员条和图谱适配，可以逐段对照移植。

## 0. 一句话规则

**用「实际可用区域」的宽度和宽高比共同判定布局：宽度 < 520 为 `compact`；宽度 ≥ 900 且宽高比 ≥ 1.10 为 `landscape`；其余都是 `portrait`。退出阈值留有滞回（compact 在 ≥ 544 时才退出，landscape 在宽度 < 860 或宽高比 < 0.95 时才退出）。页头提供 Auto / 竖向 / 横向 三档覆盖，优先级为 URL `?layout=` > `localStorage` > Auto。强制竖向时，整个应用收进左对齐的 680px 列。**

| 文件 | 内容 |
|---|---|
| `design/RESPONSIVE.md` | 本规范（判定算法、各布局规则、TUI、实现清单、验收矩阵） |
| `design/board-mockup-responsive.html` | 自包含 mockup，`file://` 直接打开即为示例数据；支持 `?layout=auto\|portrait\|landscape`、`?col=<px>`、`?strip=1`、`?debug=layout`、`#board\|#overview\|#graph` |
| `design/responsive-portrait.png` | 640×1040，Auto → portrait，Board |
| `design/responsive-portrait-overview.png` / `-graph.png` / `-drawer.png` | 640×1040 下的 Overview、Graph，以及成员抽屉展开态 |
| `design/responsive-landscape.png` | 1280×800，Auto → landscape |
| `design/responsive-ultrawide.png` | 1707×1067，Auto → landscape，正文列限宽 |
| `design/responsive-compact.png` | 390×844，Auto → compact |
| `design/responsive-forced-portrait.png` | 1707×1067 + `?layout=portrait`，内容收在 680px 左列 |

---

## 1. 布局判定算法

### 1.1 状态与 DOM 约定

写在 `<html>` 上：

| 属性 | 取值 | 含义 |
|---|---|---|
| `data-layout` | `landscape` \| `portrait` \| `compact` | **实际生效的布局**。所有布局 CSS 只挂在这个属性上 |
| `data-layout-mode` | `auto` \| `portrait` \| `landscape` | 用户选择的模式。强制竖向的列宽规则挂在 `[data-layout-mode=portrait]` 上 |
| `style="--pcol:680px"` | 360–1200 | 强制竖向时的列宽，来自 `?col=`，默认 680 |

没有 `data-layout` 属性时（JS 尚未运行或被禁用），CSS 默认按 portrait 渲染，另外有一段 media-query 兜底（见 §1.7）。

### 1.2 测量

```js
W = document.documentElement.clientWidth  || innerWidth;   // 布局视口（CSS px，已扣除滚动条）
H = document.documentElement.clientHeight || innerHeight;
```

- **不使用 `visualViewport.width` 作为尺寸来源**，否则双指缩放会触发重新布局。`visualViewport` 的 `resize` 只用作触发信号。
- `W` 或 `H` 为 0 时（宿主隐藏了 iframe 或标签页）**保留上一次的布局**，不做切换。
- 强制竖向时，compact 判定读的是列宽 `min(W, pcol)`，不是 `W`。

### 1.3 阈值（常量集中放在 `SwarmLayout.T`）

| 常量 | 值 | 作用 |
|---|---|---|
| `compactIn` | 520 | 宽度 < 520 → 进入 compact |
| `compactOut` | 544 | 已处于 compact 时，宽度 ≥ 544 才退出（24px 滞回） |
| `landInW` / `landInR` | 900 / 1.10 | 宽度 ≥ 900 **且** 宽高比 ≥ 1.10 → 进入 landscape |
| `landOutW` / `landOutR` | 860 / 0.95 | 已处于 landscape 时，宽度 ≥ 860 **且** 宽高比 ≥ 0.95 就保持（宽度 40px、比例 0.15 的滞回） |
| `debounce` | 90ms | resize 连发时的尾部防抖 |
| `flapN` / `flapWin` / `flapHold` | 3 / 1500ms / 800ms | 1.5 秒内切换 ≥ 3 次就冻结 0.8 秒（防抖动保险丝） |

为什么选 1.10，而不是 1.0：T3 侧栏拖宽时常停在接近正方形的区域（例如 1000×980）。这种尺寸下左栏 300px 加正文太挤，竖向更好读。宽高比要明显大于 1 才算横屏。
为什么同时要求宽度 ≥ 900：1.10 比例的 700×600 小窗口也不该出现左栏，因为左栏 260px 加正文少于 640px，正文会被挤坏。

### 1.4 判定函数（照抄）

```js
function resolve(prev) {                       // prev = 当前 data-layout；强制切换时传 null
  if (!W || !H) return prev || 'portrait';
  const r = W / H;
  if (mode === 'landscape') return 'landscape';                 // 用户强制横向：无条件
  if (mode === 'portrait') {                                    // 用户强制竖向：只区分 portrait / compact
    const cw = Math.min(W, pcol);
    return cw < (prev === 'compact' ? T.compactOut : T.compactIn) ? 'compact' : 'portrait';
  }
  const land = prev === 'landscape'
    ? (W >= T.landOutW && r >= T.landOutR)                      // 留在横向的条件更宽松
    : (W >= T.landInW  && r >= T.landInR);                      // 进入横向的条件更严格
  if (land) return 'landscape';
  if (W < (prev === 'compact' ? T.compactOut : T.compactIn)) return 'compact';
  return 'portrait';
}
```

### 1.5 触发与时序

1. **首帧同步判定**：引擎是 `<head>` 里一段内联 `<script>`，放在 `<style>` 之后、`<body>` 之前。它同步执行一次 `apply(true)`，所以首次绘制时 `data-layout` 已经存在，不会先画双栏再跳回单栏。完整代码见 mockup L427–L537，可以原样复制。
2. 触发源，统一进入 `schedule()`（90ms 尾部防抖）：
   - `new ResizeObserver(schedule).observe(document.documentElement)`
   - `window.resize`
   - `visualViewport.resize`
   - `orientationchange`：延迟 180ms，因为 iOS 上报尺寸偏晚
   - `DOMContentLoaded`：补跑一次
3. 布局变化时派发 `window` 事件 `swarm:layout`，`detail = {layout, mode, source, w, h, ratio, pcol}`。主脚本监听它：重画 Graph、刷新布局控件状态、在 Follow 开启时把 feed 滚到底。**CSS 负责布局本身，JS 只处理画布和滚动位置。**
4. 冻结期内（flap guard），如果判定结果不同，就推迟到冻结结束后再判一次，不直接丢弃。

### 1.6 手动覆盖：页头布局开关（宿主视口误报的逃生口）

- **控件**：`.lay` 是三段式按钮组，放在 `.conn` 和主题按钮之间，从左到右为 Auto（双框图标，处于 Auto 时右上角有 accent 小点）、竖向（竖长框）、横向（带分栏线的横框）。每个按钮 26×22，选中态是 `--bg-1` 底加 `--line-2` 描边。Auto 按钮的 `title` 实时显示 `Layout: Auto → portrait (640×1040)`，方便用户和排查时看到宿主上报的视口。
- **compact 下**只显示当前档位的按钮，点击按 Auto → 竖向 → 横向 循环。
- **优先级**：URL `?layout=` > `localStorage['swarm.layout']` > `auto`。
  - URL 参数只影响本次加载，不写入存储。
  - 用户点击开关后写入 `localStorage`（选 `auto` 时执行 `removeItem`）。同时用 `history.replaceState` 从地址栏删掉 `layout` 参数，否则刷新后 URL 会盖掉用户刚做的选择。
  - 所有 `localStorage` 读写都包在 try/catch 里（隐私窗口或被禁用存储时静默失败，退回 Auto）。
- **强制竖向的列宽收拢（重点）**：
  ```css
  :root[data-layout-mode=portrait] body{background:var(--bg-2)}
  :root[data-layout-mode=portrait] .app{max-width:var(--pcol,680px);border-right:1px solid var(--line)}
  ```
  - 宿主把视口误报成 1280×800 或 1707×1067 时，整个应用（页头、成员条、视图、输入框）收进宽 `--pcol` 的列，**列左对齐**，右侧露出 `--bg-2` 底色。
  - 选左对齐而不是居中，是因为截图里的误报表现是**右侧被裁切**：可见区域永远从左边开始，左对齐能保证这一列完整落在可见区域里。
  - 列宽可以用 `?col=600` 调整，夹在 360–1200 之间。
  - 页头用容器查询（`.top{container-type:inline-size}`）而不是 media query 来隐藏 run id 和 runtime 徽章。原因是强制竖向时视口很宽，但页头只有 680px，按视口判断会判错。
- **诊断**：`?debug=layout` 会在右下角显示一个徽章，内容为 `W×H r比值 · mode→layout · no-x-overflow|XOVF …`，其中包含横向溢出自检（§7 的验收脚本就读这个）。

### 1.7 无 JS 兜底

默认 CSS 就是 portrait。另外有两段 media query，**只对没有 `data-layout` 的 `<html>` 生效**：

```css
@media (min-width:900px) and (min-aspect-ratio:11/10){ :root:not([data-layout]) … 横向关键规则（左栏、隐藏成员条、所有权矩阵） }
@media (max-width:519px){ :root:not([data-layout]) … compact 关键规则 }
```

JS 一旦写入 `data-layout`，兜底规则就全部失效，不会和 JS 判定打架。

---

## 2. 竖向（portrait）布局（本次重点，目标 600–700 × 1000–1100）

结构从上到下（`.app` 显式四行网格：`auto auto minmax(0,1fr) auto`）：

```
┌ header .top ─────────── 48px ──── logo · 标题(…) · [run id] · rt · conn · [A|▯|▭] · ☾ ┐
├ member strip .strip ─── 40px ──── › 9 agents ●4 ●1 ○2 ●2 │ ▌● @coordinator R2·#21 │ ▌● @designer … ⟶ 横滑
│   (drawer .drawer 展开时 ≤ min(46vh,440px)，内部滚动，网格卡片 = 原 Roster 详细行)
├ tabs ─────────────────── 40px ──── Board 24 · Overview · Graph          （没有 Roster 标签）
├ view ───────────────── 1fr ─────── 各视图在自己内部滚动
└ composer .comp ──────── 常驻 ───── [@all ▾] [textarea……] [→ Send ⌘↵]  / 投递状态行
```

### 2.1 成员状态条 `.strip`（替代 Roster 标签页）

- **左侧汇总按钮** `.ssum`（`aria-expanded` 控制抽屉，固定不随条目滚动）：显示 `›` 折叠箭头、总数 `9`、灰色 `agents`，然后按 working / blocked / error / waiting / done 顺序列出「状态点 + 数量」，数量为 0 的项不显示。展开后箭头旋转 90°。
- **成员格** `.mcell`（每个成员一格，高 28px，单行，等宽字体 12px）：
  - 左内侧是 2.5px 宽的**角色组色条**（`--c: hue(role_group)`）；
  - 然后依次是状态点（复用 `.st.st-*`，working 有脉冲，waiting 是空心圈）、`@id`（600 字重，超过 16ch 显示省略号）、灰色 `R{round}·#{last_seq}`；
  - `blocked` / `error` 用 warn / bad 的 8% 底色加 45% 描边，在一整排里一眼就能看到；
  - 当前过滤对象（`S.fMember`）显示 accent 描边；
  - 点击调用 `setFilter(id)`，与左栏行为一致；`title` 写明完整信息：`@id · role · status — note`。
- **排序与分组**：沿用 `groups()` 的角色顺序。不同角色组之间插入 1px×18px 的竖线 `.sgap`。
- **滚动**：`.scells` 横向滚动，隐藏滚动条。右端加 28px 渐隐遮罩，提示后面还有内容。设置 `overscroll-behavior-x:contain`，防止横滑时带动宿主侧栏。
- **抽屉** `.drawer`：直接复用 `rosterTree(false)`，即原 Roster 标签页的分组卡片（显示模型、分支、note，note 最多两行）。布局为 `grid-template-columns:repeat(auto-fill,minmax(min(100%,270px),1fr))`，640px 宽时两列。最大高度 `min(46vh,440px)`，超出在内部滚动。展开状态存在 `localStorage['swarm.strip']`（try/catch）。
- **兼容旧链接**：`#roster` 会打开抽屉并切到 Board。

### 2.2 Board

- **工具条** `.tbar`：搜索框（flex:1）和 Follow 按钮放在同一行。
- **过滤 pills**：保持**单行横滑**（`overflow-x:auto; scrollbar-width:none`），不换行。
- **置顶广播** `.pin`：正文最多 2 行（`-webkit-line-clamp:2`），头部那一行 `flex-wrap`，`+N earlier` 放不下时自动换行。
- **帖子** `.post`：头部那一行 `flex-wrap`（seq、from、→、to、tag 依次排列，`time` 用 `margin-left:auto` 靠右）。`.chip` 加 `overflow:hidden;text-overflow:ellipsis`，避免超长 id 撑破这一行。
- **正文**：`overflow-wrap:anywhere`。行内 `code`（长路径）加 `overflow-wrap:anywhere; word-break:break-word`，**在块内折行**。`<pre>` 代码块和 diff 设 `max-width:100%; overflow-x:auto`，**只在块内横向滚动**。
- **兜底**：`.feed, .view { overflow-x:hidden }`。

### 2.3 Overview

- **指标卡** `.stats`：portrait 和 landscape 固定 4 列（`repeat(4,minmax(0,1fr))`），compact 为 2×2。
- **Threads** `.thr`：`repeat(auto-fit,minmax(min(100%,250px),1fr))`。640px 宽时两列，420px 宽时一列。`min(100%,…)` 保证再窄也不会溢出。
- **File ownership**：在 portrait 和 compact 下**改用列表** `.olist`，不再用矩阵表格：
  - 每行左边是路径（等宽字体，`flex:1 1 220px; overflow-wrap:anywhere`），右边是所有者 chip（可换行）；
  - 有冲突的行（所有者 > 1）用 bad 色 6% 底色，路径显示为 bad 色；
  - 矩阵表格 `.own-matrix` 只在 landscape 显示，所有者多于 8 个时仍在自己的 `.scroll` 里横滑；
  - **两种 DOM 都渲染，由 CSS 切换显示**。这样布局切换时不需要重新渲染 Overview。

### 2.4 Graph（必须适配宽度，节点不能出画布）

在 `layout()` 和 `drawGraph()` 中实现（mockup L1279–L1318）：

1. 尺寸来自 `#gfig` 的 `clientWidth/clientHeight`，`min-height:260px`。
2. **预留边距**：`padX = max(最宽标签半宽, NODE_MAX) + 8`，`padY = NODE_MAX + 22 + 6`。其中 `NODE_MAX = 24 + 8`（核心半径上限 + 广播虚线环），标签宽按 `字符数 × 6.95px` 估算（等宽 11.5px）。
3. **椭圆半径**：`rx = max(50, W/2 − padX)`，`ry = max(50, H/2 − padY)`，再约束 `ry ≤ 1.25·rx`（竖长画布不拉成细长椭圆）和 `rx ≤ 1.7·ry`（横宽画布不压扁）。
4. **标签朝外**：上半圈（`sin t < −0.2`）的标签放在节点上方（`y = −(r+10)`），其余放在下方（`y = r+18`）。这样和指向中心的边交叉最少。
5. **标签截断**：画布宽度 < 420 时最多 13 个字符，否则最多 18 个字符，超出显示省略号。完整 `@id` 放在 `<title>` 里。
6. **最终 bbox 校验** `fitViewBox()`：遍历节点，计算「节点 + 环 + 标签」的包围盒，与 `0 0 W H` 取并集后写入 `viewBox`，并设置 `preserveAspectRatio="xMidYMid meet"`。**只允许缩小，不允许放大**。即使估算出错，也只会整体等比缩小，不会裁切。
7. `ResizeObserver(#gfig)`（现有 L1110）和 `swarm:layout` 事件都会触发重画。

### 2.5 Composer（常驻）

- 显式放在 `.app` 的第 4 行（`.comp{grid-row:4}`），**不受成员条显示或隐藏影响**（见 §8 第 1 条）。
- 目标下拉框 `.tsel` 最大宽度 40%（compact 下 30%）。`textarea` 用 flex:1。

---

## 3. 横向（landscape）布局

- 判定条件见 §1.3。左栏 `.rail` 宽度为 `clamp(260px, 24vw, 330px)`，**不再写死 300px**。正文区为 `minmax(0,1fr)`。成员条 `.strip` 隐藏，因为左栏已经提供同样的信息。
- 边距：`.post/.tbar/.pills/.ginfo/.scrub/.cur` 左右 18px，`.pin` 外边距 18px，`.wrap` 为 `22px 26px 32px`（与旧版 ≥900 规则一致）。
- **超宽（视口 ≥ 1600）**：`--readw:1080px`。
  - `.tbar/.pills/.post/.crow/.cmeta/.cmd` 设 `max-width:var(--readw)`，`.pin` 设 `max-width:calc(var(--readw) − 36px)`，`.wrap` 设 `max-width:calc(var(--readw) + 52px)`。
  - 输入框左内边距等于左栏宽度 + 18px，与正文列对齐（`responsive-ultrawide.png`）。
  - 正文列**紧贴左栏、左对齐**，理由同 §1.6：宿主裁切永远发生在右侧。
- Graph：同样走 §2.4 的适配算法（1100×700 下椭圆被 `rx ≤ 1.7·ry` 约束）。

## 4. compact（< 520px）

在 portrait 的基础上：

- **页头**：隐藏 run id、`.rt`、`/` 快捷键提示；布局开关折叠成单个循环按钮；间距 8px。
- **成员条**：成员格只显示 色条 + 状态点 + `@id`，隐藏 `R·#seq`；汇总只显示总数 + working / blocked / error，隐藏 `agents` 文字、waiting 和 done。
- **Board**：Follow 只显示圆点（文字放进 `title`）；帖子头部自然换行（tag 可能掉到第二行，可以接受）。
- **Overview**：指标卡 2×2，标题字号降到 19px，Threads 一列，所有权用列表。
- **Graph**：标签字号 10.5px、最多 13 个字符，画布最小高度 260px。
- **Composer**：Send 只显示箭头图标，`.tsel` 最大宽度 30%。
- 360px 是最小保证宽度：任何视图在 360–700px 下都**不得出现页面级横向滚动**（§7 自检覆盖）。

---

## 5. TUI（`tui.go` L415–L470）

### 5.1 判定

终端字符格的宽高比约为 1:2，所以「视觉上的宽高比」≈ `cols / (2.2 × rows)`。

```go
// model 新增字段: stacked bool（上一次的结果，用于滞回）
func (m model) isStacked() bool {
    w, h := m.width, m.height
    if m.layoutOverride == "stacked" { return true }   // 可选：按键 L 循环 auto/stacked/split
    if m.layoutOverride == "split"   { return false }
    if m.stacked {                                       // 已经是堆叠：退出条件更严
        return !(w >= 96 && float64(w) >= 2.4*float64(h))
    }
    return w < 90 || float64(w) < 2.2*float64(h)         // 进入堆叠
}
```

在 `Update` 处理 `tea.WindowSizeMsg` 时计算 `m.stacked = m.isStacked()`。`View()` 里的 `wide := m.width >= 90`（L419）改成 `wide := !m.stacked`。
例子：Rex 右侧 45% 窗格约 88×50 → 堆叠；120×40 → 120 ≥ 88 → 左右分栏；100×50 → 100 < 110 → 堆叠。

### 5.2 堆叠时的花名册：每个成员一行，不再输出组标题行

- 花名册高度预算：`rosterH = min(len(members)+1, max(3, bodyH/3))`。剩余高度全部给帖子（不再固定对半分，L462–L464）。
- 每个成员一行，组名用角色色块 `▌` 表示，不再单独占一行：
  ```
  ▌● @coordinator   r2 #21  working
  ▌● @impl-1        r2 #16  ⎇ swarm/impl-1-store
  ▌○ @impl-3        r1 #20
  ```
  其中 `▌` 用 `groupHue(role_group)` 着色，`●/○` 用 `statusDot` 着色，`@id` 左对齐填充到 `min(14, maxIDLen)`；分支只在还有剩余宽度时追加，最后统一 `truncateOneLine(line, width)`。
- **多列打包**：成员数 > `rosterH − 1` 时，把成员打成网格。单元格宽 24 列，格式为 `▌● @id(≤14) #seq`，列数 = `max(1, width/24)`，按行填充。`blocked/error` 始终排在最前面，保证不会被截掉。
- 分栏模式（`!stacked`）保持现状：左侧 30 列花名册 + 右侧帖子。
- 页头那一行在堆叠时把 `http://host:port` 移到 footer，或者直接截断，不要让页头折成两行。

---

## 6. 实现清单（impl-ui，按 `index.html` 现有行号）

### 6.1 `<head>`

1. L16：把头部注释里的 LAYOUT 说明改成 `data-layout` 版本（见 mockup L16–L18）。
2. **新增** 内联布局引擎脚本，放在 `</style>` 之后、`</head>` 之前，直接复制 mockup L427–L537（`window.SwarmLayout`）。

### 6.2 CSS

3. L67 `.app`：改为 `grid-template-rows:auto auto minmax(0,1fr) auto; grid-template-columns:minmax(0,1fr); width:100%; background:var(--bg)`。**并新增** `.top{grid-row:1}.strip{grid-row:2}.body{grid-row:3}.comp{grid-row:4}`。
4. L68 `.top`：新增 `container-type:inline-size; container-name:top`，加上 `@container top (max-width:720px){.ttl .run{display:none}}` 和 `(max-width:600px){.rt{display:none}}`。`.ttl .run` 加 `overflow:hidden;text-overflow:ellipsis`。
5. **删除** L278–L281（`@media (max-width:520px)`）和 L282–L290（`@media (min-width:900px)`），换成 mockup L286–L425 的整段 `data-layout` 规则（布局开关、成员条、防横向溢出、Overview 列表与矩阵、LANDSCAPE / 超宽 / 强制竖向 / COMPACT / 无 JS 兜底）。
6. L136 `.chip`：在新段里补 `overflow:hidden;text-overflow:ellipsis`（已含在第 5 条的整段里）。
7. L146 `.txt code`、L149 `pre`、L95 `.view`、L125 `.feed`：防溢出规则（已含在第 5 条的整段里）。
8. L195 `.stats`、L201 `.thr`：新的列定义（已含在第 5 条的整段里）。
9. L221 `.gfig`：`min-height:260px`（原为 300）。

### 6.3 DOM

10. L302 之后（`.conn` 与 `#themeBtn` 之间）：插入 `.lay#lay`，三个按钮 `data-mode=auto|portrait|landscape`，SVG 照抄 mockup L547–L551。
11. L307 `</header>` 之后：插入 `.strip#strip`，包含 `.srow > button.ssum#stripTog > span#ssumTx` 和 `.scells#scells`，再加上 `.drawer#drawer[hidden]`（mockup L558–L564）。
12. **删除** L315 Roster 标签按钮和 L332 `#v-roster` section。
13. L323 Follow 按钮：文字包进 `<span>`，并加 class `follow-tx`（compact 下隐藏文字用）。

### 6.4 JS

14. L755 `setFilter`：改成 `if (S.view !== 'board') setView('board');`（去掉 roster/wide 分支）。
15. L864–L869 `renderRoster`：替换为 mockup L1121–L1151 的 `memberCell / renderStrip / setDrawer / renderRoster`。删除对 `nRoster`、`rosterView` 的引用；新增 `#stripTog` 的点击处理和初始展开态读取（`localStorage['swarm.strip']`）。
16. L905–L920 Overview 所有权：在 `.scroll` 表格之前**加入** `.olist` 列表，表格容器加 class `own-matrix`（mockup L1194–L1200）。
17. L990–L1003 `layout()`：替换为 mockup 的 `LABEL_CH / NODE_MAX / labelText / layout / fitViewBox`（L1279–L1318）。
18. L1017：`svg.setAttribute('viewBox', fitViewBox(pos, R, W, H)); svg.setAttribute('preserveAspectRatio','xMidYMid meet');`
19. L1053 节点标签：`y: P.up ? -(r+10) : r+18`，`text: labelText(id, W)`，内含 `<title>@id</title>`。
20. L1206–L1218：删除 `mqWide`；`wide()` 改为 `SwarmLayout.layout === 'landscape'`；`VIEWS = ['board','overview','graph']`；`setView('roster')` 改为打开抽屉并切到 Board；新增布局开关的事件处理（compact 下循环）、`renderLay()`，以及 `swarm:layout` 监听（重画 Graph、刷新开关、Follow 时滚到底），见 mockup L1520–L1556。
21. L1236–L1242 `render(first)` 和 `hashchange`：允许的 hash 改为 `VIEWS` 加 `roster`。

### 6.5 TUI

22. `tui.go`：按 §5 新增 `stacked` 字段、`isStacked()`、堆叠花名册的渲染函数 `rosterCompact(width, height)`，并修改 L419 和 L461–L465。

---

## 7. 验收矩阵

自检方法：在 URL 上加 `?debug=layout`（live 模式下也有效），读右下角徽章；headless 环境下用 `--dump-dom` 抓 `#vpdbg[data-ovf]`。所有用例都要求 `data-ovf="0"` 且徽章显示 `no-x-overflow`。**每个视口都要分别检查 `#board`、`#overview`、`#graph` 三个视图。**

| # | 视口 | URL | 期望 `mode→layout` | 检查点 |
|---|---|---|---|---|
| 1 | 640×1040 | — | `auto→portrait` | 成员条可见且可横滑，汇总显示 `9 agents`；没有 Roster 标签、没有左栏；pills 单行横滑；置顶广播最多 2 行；Overview 指标 4 列、Threads 2 列、所有权为列表；Graph 节点和标签全部在画布内；输入框贴底可见 |
| 2 | 420×900 | — | `auto→compact` | 页头没有 run id 和 rt；布局开关只剩一个按钮，点击循环；成员格隐藏 `R·#seq`；Send 只有图标；指标 2×2；Threads 1 列；长路径在块内折行 |
| 3 | 360×800 | — | `auto→compact` | 同 #2；页头标题有省略号，不挤掉 conn 和主题按钮；Graph 标签 ≤ 13 字符且不出画布；没有横向页面滚动 |
| 4 | 900×1200 | — | `auto→portrait` | 宽度虽然 ≥ 900，但比例 0.75，**不得出现左栏**；抽屉展开后网格为 3 列 |
| 5 | 1100×700 | — | `auto→landscape` | 左栏宽 264px（24vw）；成员条隐藏；所有权为矩阵；**输入框贴底可见**（回归 §8 第 1 条） |
| 6 | 1280×800 | — | `auto→landscape` | 左栏 307px；正文不限宽；Graph 椭圆受 `rx ≤ 1.7·ry` 约束 |
| 7 | 1707×1067 | — | `auto→landscape` | 视口 ≥ 1600 时正文列 ≤ 1080px，左对齐紧贴左栏；输入框与正文列左边对齐 |
| 8 | 1707×1067 | `?layout=portrait` | `portrait→portrait` | 整个应用收进 680px 左列（右侧露出 `--bg-2`）；页头因容器查询隐藏 run id；成员条、Board、Graph 都在列内，没有任何内容超出 680px |
| 9 | 任意 | `?layout=landscape` 后点击 Auto | `auto→…` | 地址栏里的 `layout` 参数被删除；刷新后保持 Auto；`localStorage['swarm.layout']` 不存在 |
| 10 | 任意 | 选「竖向」后刷新 | `portrait→…` | 刷新后仍是竖向（来自 localStorage）；隐私窗口下也不报错（try/catch） |
| 11 | 拖动宽度 880↔920，高 800 | — | 无闪烁 | 在 860–900 之间来回拖不会反复切换（滞回）；若 1.5 秒内仍发生第 3 次切换，则冻结 0.8 秒 |
| 12 | `#roster` | — | Board 加抽屉 | 旧链接打开抽屉并切到 Board；landscape 下只切到 Board |

1–8 号用例已在 mockup 上用 headless Chrome 全部跑过（3 个视图 × 9 个视口，包括 390×844），结果都是 `no-x-overflow`。命令如下：

```bash
CH="${CHROME:-chrome-headless-shell}"   # any headless Chrome/Chromium binary
U="file://$(pwd)/design/board-mockup-responsive.html"   # run from the repo root
"$CH" --headless --disable-gpu --virtual-time-budget=2000 --window-size=640,1040 --dump-dom "$U?debug=layout#graph" | grep -o 'data-ovf="[01]">[^<]*'
```

实现完成后，把 `$U` 换成 `http://127.0.0.1:<port>/?sample=1&debug=layout` 再跑同一组用例。

---

## 8. 最容易踩的坑

1. **隐藏网格子元素会让后面的元素上移一行**：`.strip` 在 landscape 下 `display:none` 后，如果 `.app` 子元素没有显式写 `grid-row`，composer 会落进 `1fr` 那一行，出现「输入框悬在半屏」或「输入框被挤出屏幕」（mockup 第一版就踩过：1100×700 下看不到输入框）。**必须给四个区块写显式 `grid-row`。**
2. **判定必须在首帧前完成**：如果把引擎放在 body 末尾的主脚本里，首帧会先按无属性兜底渲染，然后再跳一次。引擎必须放在 `<head>` 里同步执行。
3. **强制竖向不能用 media query 判断页头**：误报场景下视口宽 1707，`@media (max-width:…)` 永远不会命中。页头和列内的密度要靠容器查询，或者 `data-layout` 加 `data-layout-mode`。
4. **`replaceChildren(...arr)` 不会过滤 `null`**：会直接渲染出字符串 "null"（mockup 第一版的成员汇总就出现了 `1null`）。传入前先 `.filter(Boolean)`，或者改用 `h()`。
5. **Graph 只能缩小，不能放大**：`viewBox` 必须与 `0 0 W H` 取并集。否则节点少时 meet 会把图放大，字号跟着变大，和其他视图不一致。
6. **URL 参数与 localStorage 的优先级**：用户点了开关之后必须删掉 URL 里的 `layout`，否则 T3 预览刷新时会被 URL 覆盖，看起来就像「开关不生效」。
7. **不要用 `visualViewport.width` 做判定**：双指缩放会让布局在 portrait 和 compact 之间来回跳。
8. **`localStorage` 在 `file://`、隐私窗口、沙箱 iframe 里可能直接抛异常**：每次读写都要 try/catch。现有的 `store.get/set` 已经包好了，引擎脚本里需要单独包一层（mockup 已处理）。
