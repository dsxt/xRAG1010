# 06 · TUI 与交互

> 源码根：`C:\xProject\pi`。引用带 `文件:行号`；只写本次在源码里读到的内容。
> 相关：[01-包结构与运行形态](01-包结构与运行形态.md)、[04-工具与权限](04-工具与权限.md)、[07-Chord与Durable](07-Chord与Durable.md)、[08-环境守护进程](08-环境守护进程.md)

## 结论（三条）

1. **TUI 是独立包 `@earendil-works/pi-tui`，不是 coding-agent 的私有层**：`tui/README.md:1-20` 定位为「极简终端 UI 框架，差分渲染 + 同步输出」；`coding-agent` 的交互模式在它之上，`apps/p2` 的 TUI 也用它（`p2-tui-port.md`，见 08）。
2. **渲染器可换、接口统一**：共享 `TUI` 接口 + `TuiMainScreen`（主屏，保留 scrollback）与 `TuiAltScreen`（备用屏，应用自管滚动）两种实现；差分渲染只更新变化的行/视口行，用 CSI 2026 同步输出避免闪烁（`tui/README.md:5-16`、`src/tui.ts:1-4`）。
3. **键位是分层的，且不允许硬编码**：`packages/tui` 的 `TUI_KEYBINDINGS` 是底层键位，`coding-agent` 的 `APP_KEYBINDINGS` 是应用键位，用户配置可覆盖；根 `AGENTS.md:31` 明确「Never hardcode key checks — add defaults to `TUI_KEYBINDINGS` or `APP_KEYBINDINGS` so they stay configurable」。

## 索引

| 问题 | 一句话答案 | 落点 |
| --- | --- | --- |
| TUI 是哪个包？ | `packages/tui`（`@earendil-works/pi-tui`），minimal terminal UI framework | `packages/tui/README.md:1-20` |
| 两种渲染器？ | `TuiMainScreen`（主屏 + scrollback）与备用屏（应用自管滚动，支持鼠标/触控板/键盘） | `tui/README.md:5-16`、`src/tui-main-screen.ts`、`src/tui-alt-screen.ts` |
| 怎么避免闪烁？ | 差分渲染只更新变化行/视口行 + 同步输出 CSI 2026 | `tui/README.md:8-10` |
| 大段粘贴？ | Bracketed Paste Mode，>10 行粘贴带标记 | `tui/README.md:11` |
| 组件模型？ | 简单 `Component` 接口带 `render()`；内置 Text、Editor、Markdown、SelectList、SettingsList、Image、ScrollView 等 | `tui/README.md:12-20` |
| 图片？ | 支持 Kitty / iTerm2 图形协议的终端内联图片 | `tui/README.md:19`、`src/terminal-image.ts` |
| 补全？ | 文件路径与斜杠命令自动补全 | `tui/README.md:20`、`src/autocomplete.ts` |
| 键位怎么分层？ | `TUI_KEYBINDINGS`（tui 包）+ `APP_KEYBINDINGS`（coding-agent）+ 用户配置覆盖 | `core/keybindings.ts:1-30`、`AGENTS.md:31` |
| 交互模式的入口？ | `modes/interactive/interactive-mode.ts`：负责任 TUI 渲染与用户交互，业务逻辑委托给 `AgentSession` | `interactive-mode.ts:1-6` |
| 怎么处理原生修饰键？ | `src/native-modifiers.ts` + `native/` 下各平台预编译模块（darwin/linux/win32） | `packages/tui/package.json:10-29` |
| TUI 里改了 `tui_gateway`？ | 那是 Hermes 的目标；pi 这边是 Chord 的 tui surface（07） | `07-Chord与Durable` |

## 定位

本篇讲「界面这一层」：TUI 库提供什么、coding-agent 的交互模式怎么用它、键位为什么必须可配置。流式输出与中断在界面上的表现本次只读到接口层，没有逐条追事件。

## 文件地图

```
packages/tui/
├── README.md                 # 特性、Quick Start、Core API
├── package.json              # 构建、native 预编译、files 清单
├── src/
│   ├── tui.ts                # TUI 接口与核心（差分渲染）
│   ├── tui-main-screen.ts / tui-alt-screen.ts
│   ├── terminal.ts / terminal-colors.ts / terminal-image.ts / native-modifiers.ts / native-module-path.ts / native-platform.ts
│   ├── keybindings.ts / keys.ts
│   ├── editor-component.ts / input / autocomplete / undo-stack / kill-ring / word-navigation / stdin-buffer / wheel-scroll
│   ├── layout.ts / layout-node.ts
│   ├── markdown 渲染（marked 依赖）/ latex.ts / colors.ts / oklab.ts
│   ├── program-resume.ts / program-status.ts
│   └── components/
└── native/                   # darwin / linux / win32 的 N-API 模块（剪贴板、修饰键等）

packages/coding-agent/src/
├── core/keybindings.ts       # APP_KEYBINDINGS 默认值 + 用户配置校验加载
├── core/keybindings-schema.ts / key-id-schema.ts
├── modes/interactive/
│   ├── interactive-mode.ts   # 交互模式主入口
│   ├── tui-renderer.ts / chat-viewport.ts / components/ / theme/
│   ├── model-catalog-refresh.ts / model-search.ts
│   └── bug-report.ts / session-share.ts / external-editor.ts
├── modes/print-mode.ts / json-event.ts / rpc/
└── utils/terminal-question.ts / clipboard*.ts
```

## 一、pi-tui：差分渲染 + 可换渲染器

`packages/tui/README.md:1-20` 的声明：

- **可互换渲染器**：共享 `TUI` 接口，主屏与备用屏两种实现；构造应用时才选具体渲染器。`tui-main-screen.ts` 渲染进主终端缓冲并保留终端 scrollback；备用屏视口由应用拥有滚动（鼠标、触控板、键盘）。`alt-screen-search.ts` 是备用屏搜索。
- **差分渲染**：只更新变化的行或视口行。
- **同步输出**：CSI 2026 原子更新，不闪。
- **Bracketed Paste**：大粘贴正确带标记（>10 行）。
- **组件**：`Component` 只有一个 `render()`；内置 Text、TruncatedText、Input、Editor、Markdown、Loader、SelectList、SettingsList、MouseRegion、Spacer、Image、Box、Container、VStack、HStack、ScrollView。
- **主题**：组件接受 theme 接口。
- **图片**：Kitty / iTerm2 图形协议。
- **补全**：路径与斜杠命令。

`src/tui.ts:1-4` 开头就写「Minimal TUI implementation with differential rendering」。它 import 了 `keys.ts` 的 `matchesKey` / `isKeyRelease`、终端颜色查询响应解析、终端能力与图片行度量——这套能力查询（如 cell 尺寸、颜色方案）是差分渲染与图片布局的基础。

原生模块：`native/darwin`、`native/linux`、`native/win32` 各有预编译与源码（`package.json:10-29` 的 `files` 包含 `.h`、`.node`、`.c`、`.m`）；提供剪贴板与原生修饰键之类的能力（细节未读）。

## 二、键位：两层默认值 + 用户覆盖

根 `AGENTS.md:31`：

> Never hardcode key checks (e.g. `matchesKey(keyData, "ctrl+x")`). Add defaults to `TUI_KEYBINDINGS` (`packages/tui`) or `APP_KEYBINDINGS` (`packages/coding-agent`) so they stay configurable.

`core/keybindings.ts:1-35`：

- 从 `@earendil-works/pi-tui` 引入 `TUI_KEYBINDINGS`、`KeybindingsManager as TuiKeybindingsManager`、`KeyId`、`Keybinding` 等。
- `APP_KEYBINDINGS` 定义应用级动作与默认键，例如：
  - `app.interrupt` → `escape`（取消/中断）
  - `app.clear` → `ctrl+c`（清空编辑器）
  - `app.exit` → `ctrl+d`（编辑器空时退出）
  - `app.suspend` → `ctrl+z`（平台不是 win32 时；Windows 空）
  - `app.thinking.cycle` → `shift+tab`（循环思考档）
  - `app.thinking.save` → `ctrl+s`
- 用户配置用 `typebox/compile` 校验（`KeybindingValueSchema`），从 `getAgentDir()` 读；`useWindowsKeybindings()` 判断 `win32` 或 WSL，Windows 的默认键和别处不同。

这解释了为什么 pi 的键位不能写死在组件里：TUI 库把默认值放 `TUI_KEYBINDINGS`，coding-agent 放 `APP_KEYBINDINGS`，用户配置在 `~/.pi/agent` 覆盖，三者走一个 manager。

## 三、交互模式

`modes/interactive/interactive-mode.ts:1-6`：

> Interactive mode for the coding agent. Handles TUI rendering and user interaction, delegating business logic to AgentSession.

也就是说交互模式只做两件事：用 pi-tui 渲染、把用户输入转成对 `AgentSession` 的操作。`modes/` 下还有 `print-mode.ts`、`json-event.ts`、`rpc/`——四种运行形态（interactive / print / json / rpc）共用 `AgentSession`（03），只在 I/O 层不同。

`interactive/` 目录里和界面直接相关的文件：

- `tui-renderer.ts`：把 `AgentSession` 的事件渲染到 TUI。
- `chat-viewport.ts`：对话视口。
- `components/`、`theme/`：交互模式专用组件与主题。
- `model-search.ts`、`model-catalog-refresh.ts`：模型选择器与目录刷新（02）。
- `session-share.ts`：分享会话（`badlogic/pi-share-hf` 相关，根 `README.md` 提到）。
- `bug-report.ts`、`external-editor.ts`、`program-resume-reporter.ts`、`program-status-reporter.ts`。

`utils/` 里有 `clipboard.ts`、`clipboard-image.ts`、`clipboard-command.ts`、`terminal-question.ts`（终端提问）、`ansi.ts`、`syntax-highlight.ts`、`highlight-js.d.ts`。

## 四、与 Hermes 的对照（可选）

| 维度 | pi | Hermes |
| --- | --- | --- |
| 界面层 | 独立 `pi-tui` 包，组件 + 差分渲染 | `ui-tui`（Ink）+ `tui_gateway` JSON-RPC 后端 |
| 如何接核心 | 交互模式直接调用 `AgentSession`（同进程） | Ink 通过 WebSocket 附着到 profile 的共享 gateway owner |
| 键位 | `TUI_KEYBINDINGS` / `APP_KEYBINDINGS` + 用户配置 | 未读 |
| 其他形态 | print / json / rpc 与 SDK | CLI / TUI / Desktop / Web / ACP / 消息网关 |

## 事件怎么落到界面上

`subscribeToAgent`（`interactive-mode.ts:3656-3659`）把 `session.subscribe` 交给 `handleEvent`。和排障有关的几支：

- `agent_start` 清掉待处理工具。
- `turn_start` 按设置打开终端进度，并显示 working 指示。
- `message_end` 对用户消息直接跳过；助手消息若是 `aborted`，把错误写成 `Operation aborted`（有重试次数就带上次数），然后更新正在流式显示的组件。
- `agent_end` 关掉终端进度、拿掉流式组件、清掉待处理工具。
- `entry_appended` 里类型是 `compaction` 且它是当前上下文第一条时，清空聊天再按分支重画。

同一 switch 里还有 `message_start`、`message_update`、工具执行的 start/update/end、`compaction_start` / `compaction_end`、自动重试和摘要重试。那些分支的组件细节没逐行抄。

排障时常用的默认键在 `core/keybindings.ts` 的 `APP_KEYBINDINGS`，不在 `TUI_KEYBINDINGS` 全表里：Escape 取消，Ctrl+C 清编辑器，Ctrl+D 在编辑器为空时退出，Ctrl+Z 挂起（`win32` 上这个默认是空），Shift+Tab 切换思考档，Ctrl+P 下一个模型，Ctrl+L 打开模型选择，Ctrl+O 展开工具输出，Ctrl+T 切换思考块，Ctrl+G 外部编辑器，Ctrl+X 复制。排队的下一条在 Windows 和 WSL 上是 Ctrl+Q，其它平台是 Alt+Enter；把队列取回来在 Windows 和 WSL 上是 Alt+Q，其它平台是 Alt+Up。`TUI_KEYBINDINGS` 来自 `@earendil-works/pi-tui`，完整默认表没抄。

## 坑与不变量

1. **键位不硬编码。** 默认值进 `TUI_KEYBINDINGS` 或 `APP_KEYBINDINGS`。
2. **渲染器二选一在构造时决定。** 主屏保留 scrollback，备用屏应用自管滚动。
3. **差分渲染靠同步输出收尾**，漏发同步序列会闪。
4. **交互模式不碰业务逻辑**，交给 `AgentSession`。
5. **交互模式不是唯一形态**：print/json/rpc 共用同一会话。

## 这次没在源码里确认

- `interactive-mode.ts` 里 `message_update`、工具执行和压缩分支的组件细节。订阅入口、中断时的 `message_end` 和 `agent_end` 已写入上一节。
- `tui-renderer.ts`、`chat-viewport.ts` 如何把 `AgentSession` 事件映射到行。
- `packages/tui/src/tui.ts` 的差分算法与 `layout.ts` 的布局规则。
- 原生模块（darwin/linux/win32）具体导出了哪些 N-API 函数。
- `TUI_KEYBINDINGS` 的完整默认表。排障相关的 `APP_KEYBINDINGS` 已写入上一节。
- `session-share.ts` 与 Hugging Face 发布流程。

## 自检问题

1. 这个键位属于 `TUI_KEYBINDINGS` 还是 `APP_KEYBINDINGS`？用户能覆盖吗？
2. 这个界面走主屏还是备用屏？滚动归谁管？
3. 这次重绘是全量还是差分？同步输出包住了吗？
4. 这块逻辑是不是应该放 `AgentSession` 而不是交互模式里？
5. 这个能力在 print/json/rpc 模式下也在吗？

## 60 秒口述

pi 的 TUI 是独立包 `pi-tui`，极简框架加差分渲染和 CSI 2026 同步输出，共享 `TUI` 接口、主屏和备用屏两种渲染器（主屏保留 scrollback、备用屏应用自管滚动），内置组件、主题、内联图片和路径/斜杠补全；大粘贴用 bracketed paste。键位分两层默认值——tui 包的 `TUI_KEYBINDINGS` 和 coding-agent 的 `APP_KEYBINDINGS`，再加用户配置覆盖，规则明令禁止在代码里硬编码键检查。coding-agent 的交互模式只负责 TUI 渲染和把用户输入转成对 `AgentSession` 的操作，业务逻辑全在会话层；print、json、rpc 三种形态与它共用同一个 `AgentSession`，区别只在 I/O。
