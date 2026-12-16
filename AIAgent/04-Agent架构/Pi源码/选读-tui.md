# 选读：pi-tui

> 口径：2026-12-16。源码行号按提交 `e8ec20291`（2026-11-10）阅读；对不上就按符号名搜。企业运行时怎么借用这些形状，见 `../06-运行时与Pi对照.md`。
> 文中「优秀设计」在 `00-地图与阅读顺序.md`。公开包版本以各包 `package.json` 的 `1.5.1` 为准。

> 这份与企业运行时无关，只在要读终端或实验运行时时打开。

## 深挖五：pi-tui（终端 UI）

`@earendil-works/pi-tui` 是没有内部依赖的终端组件库。差分更新和同步输出的动机见优秀设计 15。这一章展开它没写的分支：一帧在什么条件下全量重绘，焦点和 overlay 如何抢键盘，Kitty 序列和 bracketed paste 在进入组件之前怎样被拆开，以及 interactive 模式怎样在同一棵组件树上换主屏和备用屏。

读完应能改一个组件、换一条键、或在差分出错时判断该看 `previousLines`、视口顶，还是某行的可见宽度。

### 定位

库解决的问题是：组件只产生字符串行，渲染器决定这些行怎样变成终端字节。组件不持有 `process.stdout`。因此同一棵树可以交给 `TuiMainScreen` 或 `TuiAltScreen`，测试可以换成假终端。

边界：

- 它不管会话、模型、工具循环。`Editor.onSubmit` 交出的是已经展开 paste 标记的字符串。谁把它变成 `role: "user"` 是 coding-agent 的事。
- 它不持久化。编辑缓冲、`previousLines`、overlay 栈、Kitty 协议是否开启，全在进程内存里。关掉进程就没了。
- 它不把任何字段发给 LLM。Markdown 和 Image 只是把已经存在的文本或 base64 画出来。
- 主屏不接管鼠标，因为滚动缓冲区属于终端。备用屏才做命中测试、选区和滚轮。
- 布局语义（`VStack` / `HStack` / `ScrollView` 的有限视口）只在 `ViewportTUI` 上生效。主屏上直接 `render(width)` 得到的是一份不限高度的文档。

依赖与被依赖：

- 运行时依赖 `get-east-asian-width`、`marked`、`marked-cjk-friendly`（`packages/tui/package.json`）。原生修饰键和剪贴板在 `native/`，可选，加载失败就退回没有修饰键的路径。
- 测试开发依赖 `@xterm/headless`。`VirtualTerminal` 不打进发布的运行时。
- coding-agent 的 interactive 模式是最大的调用方。扩展通过 `ctx.ui` 拿已经建好的 `TUI`，文档要求不要再 new 第二个渲染器（`packages/coding-agent/docs/tui.md` 开头）。

两种模式的分工：

| 模式 | 类 | `mode` | 滚动 | 鼠标 | 退出时 |
|---|---|---|---|---|---|
| regular | `TuiMainScreen` | `"regular"` | 终端 scrollback | 不捕获 | 光标移到内容末尾再换行 |
| fullscreen | `TuiAltScreen` | `"fullscreen"` | 应用自己的 `ScrollView` | SGR 鼠标 | 离开备用屏，把整份文档打回主屏 |

`TuiMode` 就是这两个字符串（`packages/tui/src/tui.ts:463`）。`isViewportTUI` 看的是 `Symbol.for("@earendil-works/pi-tui/viewport")`，不是 `instanceof`，所以代理对象也能通过（`packages/tui/src/tui.ts:501-509`）。

### 文件地图

行数是物理行（含空行，文件末尾无换行则最后一行计入）。版本以当前工作树 `package.json` 为准：`@earendil-works/pi-tui` 为 `1.5.1`。

| 文件 | 行数 | 职责 |
|---|---:|---|
| `packages/tui/src/tui.ts` | 1551 | `Component`、`Container`、`TuiBase`：焦点、overlay、输入分发、调度、光标标记 |
| `packages/tui/src/tui-main-screen.ts` | 660 | 主屏差分：首帧、行级 diff、全量重绘、Kitty 图回收 |
| `packages/tui/src/tui-alt-screen.ts` | 1798 | 备用屏视口、鼠标、选区、搜索、行级覆盖 |
| `packages/tui/src/terminal.ts` | 639 | `Terminal`、`ProcessTerminal`：raw mode、Kitty 协商、bracketed paste |
| `packages/tui/src/stdin-buffer.ts` | 480 | 把半包转义序列和粘贴拼成完整事件 |
| `packages/tui/src/keys.ts` | 1511 | legacy / CSI-u / modifyOtherKeys 的 `matchesKey` |
| `packages/tui/src/keybindings.ts` | 339 | `tui.*` 动作表和 `KeybindingsManager` |
| `packages/tui/src/utils.ts` | 1469 | 可见宽度、ANSI 换行、按列切片 |
| `packages/tui/src/components/editor.ts` | 2483 | 多行编辑、折行、paste 标记、补全 |
| `packages/tui/src/components/markdown.ts` | 1161 | marked 分块渲染和流式块缓存 |
| `packages/tui/src/terminal-image.ts` | 786 | 能力探测、Kitty / iTerm2 编码、删图 |
| `packages/tui/src/components/image.ts` | 167 | 把一张图变成占位行 |
| `packages/tui/src/layout.ts` | 453 | 备用屏一帧的几何 |
| `packages/tui/test/virtual-terminal.ts` | 219 | `@xterm/headless` 假终端 |
| `packages/tui/test/tui-render.test.ts` | 1076 | 主屏差分和图片行 |
| `packages/coding-agent/src/modes/interactive/tui-renderer.ts` | 81 | 创建渲染器，以及换渲染器时的稳定代理 |
| `packages/coding-agent/src/modes/interactive/chat-viewport.ts` | 46 | 备用屏的转录 + 底栏布局 |
| `packages/coding-agent/src/modes/interactive/components/custom-editor.ts` | 158 | 在 `Editor` 之前拦截应用级按键 |
| `packages/coding-agent/src/modes/interactive/interactive-mode.ts` | 7302 | 组树、挂载、切换模式、overlay 对话框 |
| `packages/coding-agent/docs/tui.md` | 197 | 扩展作者怎么用组件 |
| `packages/coding-agent/docs/keybindings.md` | 195 | `keybindings.json` 的语法和默认表 |
| `packages/coding-agent/docs/themes.md` | 138 | `system` / `dark` / `light` 和终端取色 |

`interactive-mode.ts` 不要通读。这一章只走构造、`mountInteractiveTui`、`switchTuiMode`、提交和 overlay。消息气泡、slash、工具执行组件各自持有 `TUI` 并调用 `requestRender()`，模式与编辑器相同。

### 核心数据结构

#### Component 与容器

```ts
// packages/tui/src/tui.ts:117-147
export interface Component {
	render(width: number): string[];
	handleInput?(data: string): void;
	handleMouse?(event: TuiMouseEvent): TuiMouseEventResult | undefined;
	wantsKeyRelease?: boolean;
	capturesViewportInput?: boolean;
	invalidate(): void;
}
```

`render` 的契约是：返回的每一行，可见列数不得超过 `width`。主屏在差分写入时用 `visibleWidth` 检查，超宽会写崩溃日志并抛错（`packages/tui/src/tui-main-screen.ts:522-548`）。备用屏则把超宽行 `sliceByColumn` 截掉（`packages/tui/src/tui-alt-screen.ts:1712-1714`）。字符串的 `.length` 不能当列数：ANSI、全角、emoji、组合字符都会让两者不一致。

`invalidate()` 是必选的。没有缓存的组件留空函数。主题变化时 `TuiBase.invalidate` 会走到已挂载的根和每一个 overlay（`packages/tui/src/tui.ts:951-954`）。它不清渲染器的 `previousLines`。下一帧组件交出新字符串，差分靠字符串不相等发现变化。

`Container` 把子组件的行按顺序拼起来，并记下每个子树的高度，供鼠标命中。宽度没变时，命中测试复用上一帧高度，避免为了找孩子再 `render` 一次（`packages/tui/src/tui.ts:389-422`）。`Box` 在此之上加 padding 和背景，自己有渲染缓存。`VStack` / `HStack` 在直接 `render(width)` 时高度用 `Number.MAX_SAFE_INTEGER`，等于不限高文档（`packages/tui/src/components/v-stack.ts:11-12`）。真正的有限分配发生在备用屏的 `renderLayoutFrame`。

`TUI` 接口本身扩展 `Component`（`packages/tui/src/tui.ts:470-499`）。调用方依赖的是 `addChild`、`setFocus`、`showOverlay`、`requestRender`、`start` / `stop`，不是具体类。具体类只在构造时选定。

这些字段都是运行时的：

| 字段 | 所在 | 活多久 |
|---|---|---|
| `children` | `Container` | 直到 `removeChild` / `clear` |
| `focusedComponent`、`overlayStack` | `TuiBase` | 进程内；`stop` 不自动拆栈 |
| `previousLines`、`hardwareCursorRow`、`previousViewportTop` | `TuiMainScreen` | 两帧之间；`requestRender(true)` 清掉 |
| `Editor.state`、`pastes` | `Editor` | 直到提交或 `setText` |
| `_kittyProtocolActive` | `keys.ts` 模块全局 | `ProcessTerminal` 协商成功后为 true |

没有一份会被序列化进会话，也没有一份会放进模型上下文。

#### 焦点、光标标记、overlay

能显示文本光标的组件实现 `Focusable`，字段只有 `focused: boolean`（`packages/tui/src/tui.ts:186-189`）。`setFocus` 把旧组件的 `focused` 写成 false，新组件写成 true（`packages/tui/src/tui.ts:678-686`）。容器里嵌了 `Input` 或 `Editor` 时，容器自己的 setter 必须把值传给孩子，否则 IME 候选窗对不准。这是库的约定，渲染器不会自动向下找。

光标位置不用单独的坐标 API。获得焦点的组件在假光标前发出零宽 APC：

```ts
// packages/tui/src/tui.ts:202-212
export const CURSOR_MARKER = "\x1b_pi:c\x07";
export const FAKE_CURSOR_START = "\x1b_pi:fc\x07";
export const FAKE_CURSOR_END = "\x1b_pi:/fc\x07";

export function renderFakeCursor(text: string): string {
	return `${FAKE_CURSOR_START}${text}${FAKE_CURSOR_END}`;
}
```

`OverlayStackEntry` 保存组件、选项、打开前的焦点 `preFocus`、`hidden`、`focusOrder` 和上一帧的 `bounds`（`packages/tui/src/tui.ts:332-339`）。`focusOrder` 单调增加。视觉上后 focus 的盖住先 focus 的，和数组下标不是一回事。`nonCapturing: true` 的 overlay 不自动拿走键盘。`visible(termWidth, termHeight)` 每个布局周期重算，变窄时可以整块不画。

`OverlayHandle.hide()` 删的是这一条，`tui.hideOverlay()` 弹的是栈顶（`packages/tui/src/tui.ts:776-781` 与 `858-862`）。上面还有别的对话框时，必须用 handle，不能弹栈顶。

#### 主屏记住的上一帧

```ts
// packages/tui/src/tui-main-screen.ts:116-136
export interface TuiMainScreenRenderState {
	previousLines: string[];
	previousWidth: number;
	previousHeight: number;
	cursorRow: number;
	hardwareCursorRow: number;
	maxLinesRendered: number;
	previousViewportTop: number;
}
```

`previousLines` 是已经解析过假光标、贴过 overlay、剥掉光标标记、并在每行末尾加过重置的字符串。比较用的是 JavaScript 字符串相等，不是“看起来一样”。主题把同一句话换成另一种颜色，这一行就算变了。

`cursorRow` 是内容末行。`hardwareCursorRow` 是终端光标实际停在哪一行，下一帧的相对移动从这里算。`previousViewportTop` 是上一帧可见区域在文档中的起始行。`maxLinesRendered` 只增不减，除非全量清屏；`clearOnShrink` 用它判断内容缩了之后要不要把空行擦掉。

换到备用屏再换回来时，interactive 模式把这份状态 `capture` / `restore`。恢复时图片行被换成空串，`previousKittyImageIds` 清空（`packages/tui/src/tui-main-screen.ts:150-152`）。旧的 Kitty 图不会被这次恢复删掉，下一帧会把图重新编码写上去。

#### Editor 的文本状态

```ts
// packages/tui/src/components/editor.ts:219-236
interface EditorState {
	lines: string[];
	cursorLine: number;
	cursorCol: number;
}

interface EditorSnapshot {
	state: EditorState;
	pastes: Map<number, string>;
	pasteCounter: number;
}
```

`cursorCol` 是 JavaScript 字符串下标，不是终端列。宽字符和 paste 标记都靠 grapheme 段移动。`pastes` 把 `[paste #1 +50 lines]` 映射回原文。`getText()` 返回带标记的缓冲；`getExpandedText()` 和 `submitValue()` 才把标记换回原文（`packages/tui/src/components/editor.ts:1096-1114` 与 `1374-1376`）。撤销栈存的是 `EditorSnapshot`，所以撤销会把 paste 登记一起恢复。

历史记录是 `string[]` 加 `historyIndex`。`-1` 表示正在编辑草稿。第一次按上进入历史时，用 `structuredClone` 留下草稿（`packages/tui/src/components/editor.ts:468-473`）。

#### 键与能力

`KeyId` 是编译期的字符串联合，例如 `"ctrl+shift+p"`。`KeybindingsManager` 把动作 id 映到 `KeyId[]`。用户配置里出现的键会整表替换默认值；键不在用户配置里才用 `defaultKeys`。空数组表示这个动作没有键（`packages/tui/src/keybindings.ts:263-266`）。冲突只在用户自己把同一键绑到两个动作时记录，默认表之间的重叠（备用屏的 PageUp 和编辑器的 PageUp）不算冲突，由调用顺序决定谁先处理。

`TerminalCapabilities` 是 `{ images: "kitty" | "iterm2" | null, trueColor, hyperlinks }`。探测结果缓存在模块级 `cachedCapabilities`。`PI_IMAGE_PROTOCOL`、`PI_TRUE_COLOR`、`PI_HYPERLINKS` 可以覆盖（`packages/tui/src/terminal-image.ts:160-178`）。interactive 启动时还会用设置里的覆盖调用 `setCapabilityOverrides`。

### 关键流程

#### 调度：普通帧和按键帧

`requestRender()` 把多次请求收成一帧。已经有请求在排队就直接返回。`process.nextTick` 之后如果距上一帧不足 16 ms，就 `setTimeout` 补足（`packages/tui/src/tui.ts:524` 与 `1033-1084`）。流式输出、加载动画走这条路，避免每个 token 都刷屏。

键盘不走这条路。`handleTerminalInput` 在调用 `handleInput` 之后使用 `requestImmediateRender`（`packages/tui/src/tui.ts:1159-1161`）。注释写明原因：Windows 上即使 `setTimeout(0)` 也可能等到下一个 16 ms 滴答。立即渲染会取消已经排好的定时器，下一 tick 就 `doRender`。`force: true` 还会 `resetRenderState()`，主屏把 `previousWidth` 设成 `-1`，下一帧被当成宽度变化，清屏重画。

`start()` 的顺序是：登记 `exit` 恢复、`terminal.start`、藏光标、若开启则打开主题通知 `CSI ?2031`、查询单元格像素、请求第一帧（`packages/tui/src/tui.ts:956-971`）。`stop()` 先标记 `stopped`，取消定时器，显示光标，再停终端。`doRender` 看到 `stopped` 直接返回，所以停机过程中的 `requestRender` 不会再写屏幕。

进程没调用 `stop` 就 `exit` 时，`exit` 处理器写 `restoreOnExit`。硬杀和原生 abort 不会跑 JavaScript，覆盖不了（`packages/tui/src/tui.ts:580-590`）。

#### 主屏差分

`doRender` 先渲染组件，再处理光标和 overlay，最后才和 `previousLines` 比较。顺序不能倒：比较的是用户最终看见的行。

1. `this.render(width)` 得到文档。每行去掉行首的 OSC 133（`A` / `B` / `C`）。主屏把 `133;A` 留在输出里时，终端会把它当成新的 shell 提示，从而结束 OSC 7501 程序状态（`packages/tui/src/tui-main-screen.ts:267-269`）。
2. `resolveFakeCursors` 把假光标标记换成反色，或在硬件光标开启时删掉紧跟 `CURSOR_MARKER` 的那一个假光标。
3. 有 overlay 条目就 `compositeOverlays`。隐藏的条目不占栈长度判断；`hasOverlayEntries` 看的是栈是否非空，合成时再按 `visible` 过滤。
4. `extractCursorPosition` 只扫底部 `height` 行里的 `CURSOR_MARKER`，用标记前的 `visibleWidth` 当列，然后把标记从该行删掉。
5. `applyLineResets` 再剥掉残留标记，并对非图片行追加 `\x1b[0m\x1b]8;;\x07`。SGR 和 OSC 8 都不跨行。

然后进入分支。下面的 `fullRender(clear)` 都会把输出包进 `\x1b[?2026h` … `\x1b[?2026l`，并按 1 MiB 切块写出，避免一次拼出超过 V8 限制的字符串，切的时候不拆开代理对（`packages/tui/src/tui-main-screen.ts:11-19` 与 `282-307`）。

```mermaid
flowchart TD
  start[比较上一帧] --> first{previousLines 为空且宽高都没变}
  first -->|是| a[fullRender false: 不擦 scrollback]
  first -->|否| w{宽度变了}
  w -->|是| b["fullRender true: 2J + 3J"]
  w -->|否| h{高度变了且不是 Termux}
  h -->|是| b
  h -->|否| s{clearOnShrink 且内容短于历史高水位且没有 overlay}
  s -->|是| b
  s -->|否| d{有行不相等}
  d -->|否| cur[只挪硬件光标]
  d -->|是| above{第一处变化在视口之上}
  above -->|是| b
  above -->|否| diff[CSI 2026 内重写变化区间]
```

首帧（`packages/tui/src/tui-main-screen.ts:336-339`）：`previousLines.length === 0` 且宽高相对初值 0 没有“变化”。`fullRender(false)` 不发清屏。内容接在 shell 提示后面，用户原来的 scrollback 还在。这就是 regular 模式可以在 `start()` 之前 `console.log` 一行通知的原因。fullscreen 不行，那些字节会留在退出后的主屏里，interactive 把这类通知改画进页眉。

宽度变化（`343-346`）：折行全变，必须 `fullRender(true)`。清屏序列是 `\x1b[2J\x1b[H\x1b[3J`：清可见区、光标回原点、再清 scrollback。这一下会丢掉终端里 Pi 启动前的滚动记录。

高度变化（`349-356`）：一般同样全量重绘，好让可见窗口和文档底对齐。Termux 弹出软键盘也会改高度。那里若全量重绘，历史会在每次开关键盘时重放一遍，所以 `TERMUX_VERSION` 存在时跳过这条。

`clearOnShrink`（`358-364`）：默认 false。内容变短时，多出来的行留在工作区里，减少慢终端上的整屏刷新。设成 true 且当前没有 overlay 时，内容短于 `maxLinesRendered` 就整屏清掉再画。overlay 需要那些填充行来对齐屏幕坐标，所以有 overlay 时不做。

没有行变化：仍然 `positionHardwareCursor`。光标在同一文本里移动时，行字符串可能因为假光标位置不同而变化；若两帧字符串真的相同，就只挪硬件光标。

删除到视口上移、或要擦的行数大于终端高度：差分用相对移动够不着，退回全量（`412-426`）。

第一处变化的文档行号小于 `prevViewportTop`（`454-459`）：变化已经滚出可见区，进了 scrollback。相对光标移动只能改屏幕上的行，改不了滚出去的行。此时全量重绘。这是“只更新变化行”不成立的主要情况。

正常差分（`462-572`）：

1. 开始同步输出，删掉变化区间里旧的 Kitty 图 id。
2. 若新内容是纯追加，光标先移到旧内容最后一行；若目标在旧视口下面，先把光标拉到屏幕底，再写若干 `\r\n` 把视口滚下去。
3. 用 `CSI n B` / `CSI n A` 移到第一处变化，行首 `\r`，或追加时 `\r\n`。
4. 只写 `firstChanged` 到 `lastChanged`。每一行先 `\x1b[2K` 清行再写内容。中间若干行没变也会被重写，因为区间是连续的。测试里的 spinner 就是“只有中间一行变”，区间收成一行（`test/tui-render.test.ts` 的 spinner 用例）。
5. 新文档比旧文档短时，在末尾继续清行，再把光标移回新内容末行。
6. 结束同步输出，`flush`。
7. 更新 `cursorRow`、`hardwareCursorRow`、`maxLinesRendered`、`previousViewportTop`。
8. 在同步块之外再写一次光标定位。

Kitty 图会把差分区间撑大。一行 Kitty 序列可以声明 `r=` 行高，后面若干空行是预留行。变化落在这个块的任何一行，区间就扩到整块（`packages/tui/src/tui-main-screen.ts:213-233`）。画多行图时先向下清预留行，再光标上移，写序列，再下移，避免图把后面的文本顶出视口。预留行会让清屏滚动超出屏幕时，放弃这次差分，改全量重绘（`502-507`）。

`previousKittyImageIds` 是上一帧所有图的 id。全量重绘开始时用 `deleteKittyImage` 逐个删（`a=d,d=I`，连图像数据一起释放，`packages/tui/src/terminal-image.ts:286-291`）。普通差分只删变化区间里的旧 id。没变的图留在终端里，不重新上传。

#### 硬件光标和假光标

默认 `showHardwareCursor === false`。假光标是反色单元格，硬件光标藏起来，但仍然被挪到 `CURSOR_MARKER` 的列上。注释说明：有的 IME 会跟踪隐藏光标的位置；有的终端必须看见硬件光标才肯把候选窗放对。后者用构造参数或 `setShowHardwareCursor(true)`（`packages/tui/src/tui.ts:1507-1517`）。

解析规则：

- 硬件光标关闭：`FAKE_CURSOR_START` 变成 `\x1b[7m`，`FAKE_CURSOR_END` 变成 `\x1b[27m`。
- 硬件光标开启：紧跟在 `CURSOR_MARKER` 后面的那一对假光标标记被拿掉，留下标记和原字符，不再反色。没有 `CURSOR_MARKER` 的假光标（没焦点的输入框）保持反色。
- 截断如果把结束标记切掉，正则用 `$` 仍能匹配到行尾，避免反色泄到下一行。对应测试在 `tui-render.test.ts` 的 “omits the focused fake cursor when truncation dropped its end marker”。

`positionHardwareCursor` 在主屏上是同步块结束之后的另一次 `write`（`packages/tui/src/tui-main-screen.ts:628-658`）。它用相对行移动加 `CSI n G` 绝对列。没有标记、或文档为空时藏光标。列被夹在文档内，但列本身不按宽度再夹；标记前的 `visibleWidth` 已经是列。

备用屏把光标定位和 `\x1b[?25h` / `\x1b[?25l` 放进同一段同步输出，写在 `?2026l` 之前（`packages/tui/src/tui-alt-screen.ts:1784-1790`）。两边都由渲染器自己包 CSI 2026，调用方只调用 `requestRender`。

#### Overlay 怎么叠上去

`compositeOverlays` 在差分比较之前改写行，所以对话框的出现就是若干行的字符串变化。

布局每帧算两次宽度。第一次用高度 0 取出 `width` 和 `maxHeight`，因为这两项不依赖内容高度。然后 `component.render(width)`，超过 `maxHeight` 就丢掉下面的行。再用真实高度算 `row` / `col`（`packages/tui/src/tui.ts:1400-1413`）。

位置的优先级是：绝对 `row` / `col`，然后百分比，然后 `anchor`（默认 `center`）。`minWidth` 是宽度下限。`margin` 把结果夹在终端里面。百分比的 100% 表示贴着对边，overlay 自己的尺寸会先减掉，不会画出屏幕（`packages/tui/src/tui.ts:1292-1342`）。

文档会被垫到至少终端高度，再垫到能放下 overlay 的高度。注释特别写了不再使用 `maxLinesRendered`：历史高水位会自我膨胀，终端变宽时把内容推进 scrollback（`packages/tui/src/tui.ts:1427-1430`）。overlay 的 `row` 是屏幕坐标。贴进行数组时加上 `viewportStart = workingHeight - termHeight`，所以对话框跟着可见窗口，不跟着文档顶部。

叠到某一列时用 `compositeTuiLine`。图片行整行保留，不在图上挖洞（`packages/tui/src/tui.ts:439`）。普通行按列切开，overlay 前后各插一次 `SEGMENT_RESET`，避免底色和超链接漏进对话框，也避免对话框的样式漏回正文。`strict` 切片不会把一个宽字切成两半。overlay 起点落在「让」这种双宽字内部时，这个字从左右两段都去掉，空出的列用空格补上。回归测试是 `packages/tui/test/regression-overlay-cjk-boundary.test.ts`。

焦点恢复是一层小状态机，避免“对话框还在，键盘却回到了编辑器”：

- 显示一个会捕获焦点的 overlay 时，`setFocus` 把它记成 `eligible`。
- 若焦点随后被设到 overlay 外面的组件，状态变成 `blocked`，记下是谁挡住的，以及之后要恢复 overlay 还是恢复某个明确目标。
- 下一次按键如果焦点不在 overlay 上，而状态仍是 `eligible`，按键处理前会把焦点抢回 overlay（`packages/tui/src/tui.ts:1136-1148`）。
- `unfocus({ target })` 可以指定抢回去之后谁收键盘。`unfocus({ target: null })` 留下空焦点，直到再次 `setFocus`。

`dispatchMouseEvent` 还有一条：子组件把带 `target` 的结果转上来，并且请求 focus，而父组件自己有 `handleInput`，则键盘焦点留在父组件（`packages/tui/src/tui.ts:84-89`）。设置子菜单关掉之后，焦点不会停在已经卸掉的子列表上。

#### 备用屏的行级覆盖

备用屏没有 scrollback 可比。它每帧把布局画成恰好 `height` 行，和 `previousScreen` 逐行比较。宽度、高度变化或第一帧会 `CSI 2J`。否则只对不相等的行发 `CSI row;1H` 加清行（`packages/tui/src/tui-alt-screen.ts:1717-1781`）。

Kitty 图例外。有的终端把图存在被覆盖的单元格里（注释点名 WezTerm），清一行会擦掉图的一截。于是只要变化碰到图的锚点或它覆盖的行，就先删掉全部 placement（`d=a`，保留已上传数据），先写文本，再写图。iTerm2 协议不能删除或裁切已贴上的图，备用屏在 `beforeTerminalStart` 里把能力临时改成 `images: null`，让 `Image` 走文字占位，`stop` 时再改回来（`packages/tui/src/tui-alt-screen.ts:357-360` 与 `425-427`）。主屏继续画真正的 iTerm2 内联图。

退出备用屏且需要把文档留在主屏时，先离开备用缓冲区，再把 `lastDocument` 逐行写回，最后打开自动换行并显示光标（`packages/tui/src/tui-alt-screen.ts:417-423`）。interactive 在以转录方式退出 fullscreen 时，会先切回 regular 再 `renderNow()`，而不是依赖这段恢复（见后面的集成）。

鼠标、选区、OSC 133 提示跳转、`Ctrl+Shift+F` 搜索都在这个类里。它们不改变 `Component.render` 的契约。`capturesViewportInput === true` 的焦点组件会吃掉 `tui.altScreen.*` 里除搜索以外的滚动键。`Editor` 在补全列表打开时返回 true，于是 PageUp 移动的是列表而不是转录（`packages/tui/src/components/editor.ts:307-310`）。

#### 输入：从字节到一次 handleInput

```mermaid
sequenceDiagram
  participant P as ProcessTerminal
  participant B as StdinBuffer
  participant T as TuiBase
  participant C as 焦点组件
  P->>P: raw mode, 打开 bracketed paste, 查询 Kitty
  P->>B: stdin chunk
  B-->>P: 完整序列, 或 paste 事件
  P->>T: 重新包上 200~ / 201~ 的粘贴, 或单键
  T->>T: 吞掉颜色回复、单元格尺寸、调试键
  T->>C: handleInput
  C->>T: requestImmediateRender
```

`ProcessTerminal.start`（`packages/tui/src/terminal.ts:207-237`）：

1. `setRawMode(true)`，编码 UTF-8。Ctrl+C 不再变成 SIGINT，要由应用自己认。
2. 打开 bracketed paste：`\x1b[?2004h`。终端把粘贴包在 `\x1b[200~` 和 `\x1b[201~` 之间。
3. 监听 `resize`。POSIX 上对自己发 `SIGWINCH`，刷新可能在挂起期间过期的行列数。`kill` 返回 EACCES 时吞掉，不让受限环境崩溃（`packages/tui/src/terminal.ts:54-59`）。
4. Windows 上让原生助手打开 `ENABLE_VIRTUAL_TERMINAL_INPUT`。否则 Shift+Tab 会变成普通 Tab。这一步必须在 `setRawMode(true)` 之后，因为 raw mode 会重置控制台标志。
5. 查询键盘协议。

Kitty 查询不是等超时。它先请求标志再读回来，并在后面加一次 DA1（`\x1b[c`）当哨兵。希望的标志是 7，即 1（消歧义转义）加 2（press / repeat / release）加 4（shift 后的键和基础布局键）（`packages/tui/src/terminal.ts:19-21` 与 `287-312`）。终端若先回答非零的 `\x1b[?<flags>u`，就 `setKittyProtocolActive(true)` 并关掉 modifyOtherKeys。若 Kitty 标志是 0，或 DA1 先到而 Kitty 没到，就发送 `\x1b[>4;2m`，退到 xterm 的 modifyOtherKeys。同一条 DA1 还用来判断 OSC 7501 程序状态是否被支持。`PI_PROGRAM_STATUS=1` 或 `0` 跳过查询。

`keys.ts` 里的 `_kittyProtocolActive` 是模块全局，和 `Terminal.kittyProtocolActive` 是两个字段。`ProcessTerminal` 两处一起写。只改其中一个，`matchesKey` 对 `\n` 和 `\x1b\r` 的解释就会和终端对象不一致。

`StdinBuffer` 存在的原因是 stdin 的 `data` 会把序列拆开。鼠标 `\x1b[<35;20;5m` 可能分三次到。缓冲到 CSI 的终止字节（0x40–0x7E）、OSC / DCS / APC 的 ST 或 BEL 才吐出。单独的 ESC 等 `escapeTimeout`：本地 10 ms，有 `SSH_CONNECTION` 或 `SSH_TTY` 时 100 ms，`PI_TUI_ESC_TIMEOUT` 可覆盖（`packages/tui/src/terminal.ts:150-158`）。等太短会把 Alt+键拆成 Escape 加字符；等太长会让 Escape 感觉迟钝。其它不完整序列等 50 ms。认得出的终端回复头（OSC 10/11、OSC 4、OSC 7501、XTVersion、Kitty 图形）不等待超时，以免把迟到的尾巴当成按键，或把 OSC 的 BEL 当成 Ctrl+G。

粘贴不逐字节进编辑器。缓冲看到 `\x1b[200~` 就进入 `pasteMode`，直到 `\x1b[201~`，然后发 `paste` 事件。`ProcessTerminal` 再把内容包回标记交给 TUI（`packages/tui/src/terminal.ts:273-277`）。组件侧的粘贴解析可以假设标记还在。

另外两处拆包注释值得记住：

- WezTerm 有时把 Escape 的按下发成单个 `\x1b`，松开发成 CSI-u。连在一起是 `\x1b\x1b[27;...u`。缓冲若把 `\x1b\x1b` 当成 Meta 前缀，后面的 `[27;...u` 会变成正文。后面的字符若是 CSI / OSC / SS3 / DCS / APC 的引导符，就只吐出第一个 ESC（`packages/tui/src/stdin-buffer.ts:232-253`）。
- 有的终端对可打印键既发 CSI-u 又发原始字符。`emitDataSequence` 记下 CSI-u 的码位，下一个相同码位的单字符被丢掉（`packages/tui/src/stdin-buffer.ts:435-443`）。

`TuiBase.handleTerminalInput`（`packages/tui/src/tui.ts:1087-1162`）的顺序：

1. 若有未完成的颜色查询，吞掉 OSC 颜色回复和属于它的 DA1。
2. 吞掉主题明暗报告。
3. 输入监听器按插入顺序跑。返回 `{ consume: true }` 就停。返回 `{ data }` 就替换后面的人看到的字节。interactive 的扩展监听器挂在这里。
4. 吞掉单元格尺寸回复 `\x1b[6;<height>;<width>t`，写入 `setCellDimensions`，并 `invalidate` 全部组件，让图片按真实像素重算。
5. `shift+ctrl+d` 且设置了 `onDebug` 则调用并返回。这是库级调试键，不在 keybinding 表里。
6. 焦点上的 overlay 若因 `visible()` 变成不可见，焦点改到最前的可见捕获 overlay，或退回 `preFocus`。
7. 按上面的状态机，必要时把焦点抢回 overlay。
8. 有 `handleInput` 才投递。`isKeyRelease` 为真且组件没有 `wantsKeyRelease` 时丢掉松开事件。Ctrl+C 也会交到组件，库不自己退出。

`isKeyRelease` 不是去解析整条序列。它在排除粘贴之后，查找 `:3u`、`:3A` 这类子串（`packages/tui/src/keys.ts:559-585`）。`:3` 是 Kitty 事件类型 3。粘贴内容里会出现 `90:62:3F:A5` 这种 MAC，所以含 `\x1b[200~` 的数据一律不当成松开。`isKeyRepeat` 同理查找 `:2`。

`matchesKey` 对同一逻辑键接受多条物理序列。Enter 是典型的（`packages/tui/src/keys.ts:967-1021`）：

- 无修饰：`\r`，Kitty 未开启时的 `\n`，小键盘 SS3 `M`，以及 CSI-u 的 Enter / KP-Enter。
- Shift+Enter：CSI-u，modifyOtherKeys，以及 Kitty 已开启时的 `\x1b\r`（Kitty 的 `map shift+enter`）和 `\n`（Ghostty 的 `keybind`）。
- Alt+Enter：CSI-u 或 modifyOtherKeys。`\x1b\r` 只在 Kitty 未开启时算 Alt+Enter。协议一开，同一字节串改算 Shift+Enter。

因此业务代码如果手写 `data === "\x1b\r"`，在两种终端上会做相反的事。`decodePrintableKey` 只接受无修饰或仅 Shift 的可打印 CSI-u / modifyOtherKeys，Ctrl 和 Alt 留给键匹配（`packages/tui/src/keys.ts:1456-1473`）。

`stop` 前 `drainInput` 先发 `\x1b[<u` 关掉 Kitty，再空读 stdin，最多 1 秒、空闲 50 ms 就停（`packages/tui/src/terminal.ts:443-478`）。目的是慢速 SSH 上松开键的 CSI-u 不要漏给父 shell。

#### keybindings 怎么被匹配

库的默认表在 `TUI_KEYBINDINGS`（`packages/tui/src/keybindings.ts:71-210`）。编辑器动作是 `tui.editor.*`，提交和换行是 `tui.input.submit` / `tui.input.newLine`，列表是 `tui.select.*`，备用屏滚动和搜索是 `tui.altScreen.*`。`tui.editor.historyPrevious` 和 `historyNext` 的默认键是空数组，专门留给用户绑定。`tui.altScreen.pageUp` 的默认是 `pageUp`，和编辑器的翻页重合；备用屏在焦点组件没有 `capturesViewportInput` 时先消费它。

`getKeybindings()` 在没人 `setKeybindings` 时懒建一份只有库默认值的管理器（`packages/tui/src/keybindings.ts:315-319`）。interactive 在构造编辑器之前用自己的子类覆盖全局对象，否则 `Editor` 看不到 `app.*`，也看不到 Windows 上改过的默认键。

coding-agent 用声明合并扩展 `Keybindings` 接口，再把 `APP_KEYBINDINGS` 和库表合成 `KEYBINDINGS`（`packages/coding-agent/src/core/keybindings.ts:176-199`）。几条默认值按平台改写：

- 撤销：原生 Windows 是 `ctrl+z`，WSL 是 `alt+z`，其它是 `ctrl+-`。`app.suspend` 在 Windows 上是空数组，因为没有把进程放到后台这一说。
- 搜索：Windows 和 WSL 用 `ctrl+f`，其它用 `ctrl+shift+f`。
- `useWindowsKeybindings` 在 `win32` 或存在 `WSL_DISTRO_NAME` / `WSL_INTEROP` 时为真（`packages/coding-agent/src/core/keybindings.ts:16-21`）。

`KeybindingsManager.create()` 读 `<agent-dir>/keybindings.json`。文档约定一个动作的配置值替换整个默认列表，空列表关闭该动作，改完执行 `/reload`（`packages/coding-agent/docs/keybindings.md`）。`super` 只在终端单独报告该修饰键时有效，通常要 Kitty 协议。

匹配是 `manager.matches(data, id)`，内部对每个 `KeyId` 调用 `matchesKey`。它不解析“用户刚才按了什么”再比较。一条输入可以同时匹配多个动作，谁先 `matches` 谁赢。`CustomEditor.handleInput` 因此把应用动作放在 `super.handleInput` 前面。

#### Editor

构造需要 `TUI`，因为可见行数依赖 `tui.terminal.rows`（`packages/tui/src/components/editor.ts:379` 与 `541-543`）。可见区是终端高度的 30%，至少 5 行。这是编辑器自己的窗口，不是终端 scrollback。上下边框用 `↑ n more` / `↓ n more` 表示窗外还有折行。光标移出窗口时改 `scrollOffset`。

折行在 `wordWrapLine`。它按 grapheme 累加 `visibleWidth`，在空白后或 CJK 边界折断。一个 paste 标记比行宽还宽时，视觉上再拆开，但光标移动仍把整个标记当一个单位（`packages/tui/src/components/editor.ts:173-178`）。`segmentWithMarkers` 只合并 `pastes` 里仍存在的 id，用户手打的 `[paste #1]` 不会变成原子段。

`render` 在焦点存在时，于假光标前插入 `CURSOR_MARKER`。光标在字符上时，反色替换该 grapheme，可见宽度不变。光标在行尾时追加一个反色空格，宽度加 1。无水平 padding 时布局宽度少留一列给这个空格；有 padding 时允许光标溢进 padding（`packages/tui/src/components/editor.ts:531-607`）。补全列表画在底边框下面，高度记下来给鼠标命中。

`handleInput` 的顺序（`packages/tui/src/components/editor.ts:701-931`）：

1. 若正在等 `ctrl+]` / `ctrl+alt+]` 的目标字符，下一个可打印字符执行跳转，再按一次热键取消。
2. 含 `\x1b[200~` 就进入粘贴状态，跨多次 `handleInput` 缓冲，直到 `\x1b[201~`。剩余字节递归处理。
3. `tui.input.copy`（默认 Ctrl+C）直接返回，留给 `CustomEditor` 或输入监听器。库的 `Editor` 不清空自己。
4. 撤销、补全列表的上下和确认、Tab、删除、kill ring、历史、光标、换行、提交。
5. 其余交给 `decodePrintableKey`。解得出就插入。解不出且首字节 `>= 32` 的原始串也插入，用来接 legacy 的直接字符。

换行除了 `tui.input.newLine`（默认 `shift+enter` 和 `ctrl+j`），还认几条历史序列：以 LF 开头的多字节、`\x1b\r`、`\x1b[13;2~`、又含 ESC 又含 CR 的串、以及单字节 `\n`（`packages/tui/src/components/editor.ts:900-907`）。这些硬编码是终端差异的补丁，不在键表里。改键表关不掉它们。

提交前有一个反斜杠约定。光标前一个字符是 `\` 时，退格删掉它，再插入换行，而不是提交（`packages/tui/src/components/editor.ts:922-928`）。给没有 Shift+Enter 的终端一条退路。`shouldSubmitOnBackslashEnter` 是反过来的窄条件：这次按键既走了换行分支又 `matchesKey(..., "enter")`，并且用户的提交键里包含 `shift+enter`。这时反斜杠加这次按键变成提交。默认提交键只有 `enter`，这条通常不触发。

上方向键在第一条视觉行、并且（缓冲为空，或已经在翻历史，或光标在列 0）时调用 `navigateHistory(-1)`。否则若已经在第一行，就跳到行首。下方向键只在正在翻历史且位于最后一行时向前翻（`packages/tui/src/components/editor.ts:936-959`）。专用的 `tui.editor.historyPrevious` 不受光标位置限制，默认没有键。

大粘贴（`packages/tui/src/components/editor.ts:1270-1335`）：

- tmux 弹出层可能把粘贴里的控制字节编成 CSI-u 的 Ctrl+字母（`\x1b[<code>;5u`）。先把 `a–z` / `A–Z` 的这类序列还原成控制字节，否则 ESC 被滤掉后会留下 `[106;5u` 这种尾巴。
- 规范化换行和 Tab，丢掉除换行外码位小于 32 的字符。
- 以 `/`、`~`、`.` 开头且光标前是单词字符时，前面补一个空格。
- 超过 10 行或超过 1000 个字符：递增 id，正文进 `pastes`，缓冲里只插入 `[paste #N +行数 lines]` 或 `[paste #N 字符数 chars]`。
- 没超过就直接插入，粘贴过程中不触发补全。

退格打在标记上时，删掉对应 paste，并把更大的 id 和正文里的标记一起减一（`packages/tui/src/components/editor.ts:1405-1428`）。标记编号跟着登记表，不跟着它们在文本里的出现顺序。`submitValue` 展开标记、`trim`、清空缓冲和撤销栈，再调用 `onSubmit`。`disableSubmit` 为真时 Enter 什么也不做。

垂直移动记住目标视觉列，短行不会把下一行的列永久改小。单词边界用 `Intl.Segmenter` 的 word 粒度，另有 `word-navigation.ts`。Kill ring 是 Emacs 风格的 `ctrl+y` / `alt+y`，和系统剪贴板不是一回事。`app.clipboard.pasteImage` 由 `CustomEditor` 截走，不进这段。

补全：`/` 在消息开头进入 slash 菜单；Tab 强制文件补全；`@` 和 `#` 以及 provider 给的触发字符走 debounce，附件类触发是 20 ms。结果用 `SelectList` 画在编辑器下面。确认 slash 项之后会继续落到提交；确认文件项则只替换 token。列表打开时 `capturesViewportInput` 为真。

鼠标只在备用屏送到这里。按下、拖动、松开故意不处理，好让渲染器做屏幕级选区。单击（按下和松开在同一格、没有拖动）才按视觉行和 grapheme 宽度放置光标（`packages/tui/src/components/editor.ts:659-698`）。

#### Markdown

`Markdown` 用一份模块级 `Marked` 解析器，带严格删除线、块级和行内 LaTeX、以及流式时未闭合围栏的修剪（`packages/tui/src/components/markdown.ts:1-175` 一带）。HTML 注释被去掉。HTML 标签当普通文本，避免终端里出现半截标签。

缓存分三层，都只为少做工作，不表示持久状态：

- `cachedLines`：同一 `text` 和同一 `width` 直接返回。`setText` 清掉它。
- `cachedTokens`：`WeakRef`。token 树大约是源文本的十倍，长会话里每条消息一个组件，所以不拿强引用撑着。主题预览这种连续重绘期间它还在，之后可以被收掉（`packages/tui/src/components/markdown.ts:322-325`）。
- `blocks`：同样是 `WeakRef<Map>`。流式输出通常只有最后一个顶层块的 `token.raw` 变了。没变的块若宽度和后继 token 类型都相同，就复用已经折好的行（`packages/tui/src/components/markdown.ts:326-416`）。存在引用式链接时不复用，因为定义可以出现在别的块里。

`invalidate()` 清行缓存和块缓存，但留着 token。主题变了，样式要重算，词法不用重做。

每个逻辑行先 `wrapTextWithAnsi`。`AnsiCodeTracker` 记住粗体、颜色和当前 OSC 8 链接，在折行处重新打开。OSC 8 保留原来的终止符：有的终端只把 BEL 结尾的链接当成可点，OAuth URL 用的是 BEL，若折行后改成 ST，只有第一行能点（`packages/tui/src/utils.ts:609-613`）。背景色不在文字阶段加，而在补齐到整行宽度时加，否则背景到不了行尾。

`isImageLine` 的行跳过折行和 padding（`packages/tui/src/components/markdown.ts:458-460`）。图片序列不是文本，按列折断会毁了协议。谁把图片序列放进 Markdown 文本，谁就要保证它自己已经是合法行。组件库的 `Image` 是单独的 `Component`，不经过 Markdown 词法。

#### 图片协议

能力按环境变量猜，不查询终端（`packages/tui/src/terminal-image.ts:70-154`）：

- `TMUX` 或 `TERM` 以 `tmux` 开头：不发图。OSC 8 只在探测到 tmux 会转发时打开。
- `screen`：图和链接都关。
- Kitty、Ghostty、WezTerm、Warp、Herdr、Rex，以及同时带 `ORCA_IMAGE_PROTOCOL=kitty` 的 Orca：Kitty 协议，真彩色，链接开。
- `ITERM_SESSION_ID` 或 iTerm：iTerm2 协议。
- Windows Terminal、Alacritty、VS Code、Zed：无图，有链接。其余 Windows 控制台无图也无链接。
- 认不出的终端：链接默认关。OSC 8 被吞掉时 URL 会从画面上消失，所以不能乐观打开。

`Image.render`（`packages/tui/src/components/image.ts:93-160`）把宽度夹到 `width - 2` 和 `maxWidthCells`（默认 60）的较小值。Kitty 只收 PNG。其它 MIME 要先经过 `setImageTranscoder`。没有转换器，或转换失败，就画 `imageFallback` 文字。interactive 在 `init` 里调用 `ensurePngTranscoder` 注册转换器。

成功时 `renderImage` 按单元格像素把图片换成列数和行数。默认单元格是 9×18，直到终端回答 `CSI 16 t`（`packages/tui/src/terminal-image.ts:38-39` 与 `packages/tui/src/tui.ts:1002-1009`）。Kitty 路径分配随机 id（1 到 0xfffffffe），避免主程序和扩展各拿一份模块时撞车。序列是 APC `\x1b_G`，参数里 `a=T` 传输并显示，`f=100` 表示 PNG，`q=2` 抑制终端自己的应答，`C=1` 表示不要移动光标。payload 超过 4096 字符就分块，`m=1` 还有后续，`m=0` 结束（`packages/tui/src/terminal-image.ts:240-283`）。

组件返回的行数等于图的行数。Kitty 把序列放在第一行，后面是空行，给差分渲染留出高度。iTerm2 用 OSC `1337;File=`，空行在前，最后一行先把光标上移再画，这样 TUI 的行计数和终端光标还在同一块区域里。

不支持图、或编码失败时，一行截断后的 `[Image: ...]`。有文件名且终端支持 OSC 8、路径是绝对路径时，显示名是可点的 `file://` 链接。

备用屏对 Kitty 还可以按视口裁切 placement。滚出屏幕的图有缓存上限：最多 16 张，传输 32 MiB，解码 64 MiB（`packages/tui/src/tui-alt-screen.ts:78-80`）。超过就删数据。主屏不做这种裁切，图跟着 scrollback 走。

#### interactive 模式怎么接上

构造时（`packages/coding-agent/src/modes/interactive/interactive-mode.ts:636-701`）：

1. `setCapabilityOverrides` 用设置覆盖图、真彩色和链接。
2. `tuiMode` 来自选项或设置，`regular` 或 `fullscreen`。
3. `createInteractiveTui` 建具体渲染器。备用屏带上搜索高亮、滚到底指示、打开 URL、右键粘贴、选区复制和滚轮行数。主屏只收终端、硬件光标和日志目录（`packages/coding-agent/src/modes/interactive/tui-renderer.ts:22-49`）。
4. `createInteractiveTuiReference` 包一层 `Proxy`。组件保存的 `tui` 是这个代理。换渲染器之后，方法调用转到新对象（`packages/coding-agent/src/modes/interactive/tui-renderer.ts:53-72`）。
5. 一棵组件树搭好：页眉、资源、聊天记录在 `documentContainer` 里；其下是待发送、状态、编辑器上方 widget、编辑器、下方 widget、页脚。这些容器在两种模式里是同一批对象。
6. `KeybindingsManager.create()` 然后 `setKeybindings`，再 `new CustomEditor(this.ui, ...)`。编辑器拿到的是代理，键管理器已经是全局的。
7. `InteractiveThemeController` 稍后查询终端颜色。`system` 主题在颜色到达前是灰度。等待上限 100 ms，迟到的回复仍会再应用一次（`packages/coding-agent/src/modes/interactive/theme/theme-controller.ts:21-38`）。查询本身是库的 `queryTerminalColors`：OSC 10、OSC 11、OSC 4 的 16 色，再加 DA1（`packages/tui/src/tui.ts:166-177`）。

`init` 在 `start()` 之前建好备用屏布局，但两种模式都 `addChild` 同一组孩子（`packages/coding-agent/src/modes/interactive/interactive-mode.ts:1006-1035`）。

```ts
// packages/coding-agent/src/modes/interactive/chat-viewport.ts:22-44
export function createChatViewport(options: ChatViewportOptions): ChatViewport {
	const transcript = new ScrollView(options.document, {
		follow: "end",
		primary: true,
		overscroll: "chain",
		scrollbar: options.scrollbar ?? "auto",
	});
	const dock = new VStack([
		{ component: options.pendingMessages, shrink: 1, minSize: 0 },
		// ... status, widgets, editor minSize 3, footer
	]);
	return {
		transcript,
		root: new VStack([
			{ component: transcript, basis: 0, grow: 1, shrink: 1, minSize: 1 },
			{ component: dock, basis: "auto", grow: 0, shrink: 1, minSize: 1 },
		]),
	};
}
```

`mountInteractiveTui` 在两种模式下都 `addChild` 同一组容器，只有 `isViewportTUI` 时才 `setLayoutRoot`（`packages/coding-agent/src/modes/interactive/interactive-mode.ts:920-925`）。主屏的 `render` 把这些孩子按顺序拼成一份长文档，滚动交给终端。备用屏改写了 `render`：设置了布局根就只画那棵 `VStack`，孩子列表不再走一遍（`packages/tui/src/tui-alt-screen.ts:335-337`）。转录和底栏因此分成两个有限区域。编辑器 `minSize: 3`，对应上边框、至少一行、下边框。转录 `follow: "end"`，流式输出时贴底；用户滚上去之后保持位置。`primary: true` 让它接收备用屏的键盘滚动和空白处的滚轮。

切换（`packages/coding-agent/src/modes/interactive/interactive-mode.ts:937-987`）：已有 overlay 就拒绝。否则摘下孩子和焦点，主屏先 `captureRenderState`，`stop({ preserveScreen: true })`，建另一个渲染器。回到主屏时 `restoreRenderState`。然后重新 `mount`、`invalidate`、`setFocus`、`start`。主题控制器重新绑定颜色监听，扩展的输入监听器也重新挂上。代理使编辑器里的 `this.tui.requestRender` 在切换后打到新渲染器。

退出 fullscreen 并要留下转录时，先 `hideOverlay` 直到栈空，`switchTuiMode("regular")`，`renderNow()`，再 `stop`。普通退出若仍是备用屏，则 `preserveScreen: true`，让备用屏自己把文档打回主缓冲区（`packages/coding-agent/src/modes/interactive/interactive-mode.ts:928-934`）。

`CustomEditor.handleInput`（`packages/coding-agent/src/modes/interactive/components/custom-editor.ts:88-156`）在库编辑器之前：

1. 扩展快捷键。
2. 补全列表开着时，PageUp / PageDown 先交给列表，这样用户可以把 Ctrl+V 绑成别的事，而默认的粘贴图片不会吃掉翻页。
3. `app.clipboard.pasteImage`。
4. `app.interrupt`（默认 Escape）。列表开着则把 Escape 交给库去关列表。
5. `app.exit`（默认 Ctrl+D）只在缓冲为空时退出。非空则落到库的向前删除。
6. 专用历史键优先于其它 `app.*`，所以用户可以把 Ctrl+P 绑成翻历史，即使它默认是切模型。
7. 其余已登记的 `app.*`。
8. `super.handleInput`。

启动阶段只登记 `app.clear`、Ctrl+D 和提交。`ui.start()` 在扩展初始化之前，这样 `session_start` 可以弹对话框。主题颜色等 DA1 或 100 ms 之后才画页眉，避免把 ANSI 回退色烤进 logo（`packages/coding-agent/src/modes/interactive/interactive-mode.ts:1031-1046`）。

提交链是 `editor.onSubmit`。启动时指向 `handleStartupSubmit`。初始化结束后换成异步处理函数：展开后的文本进入会话的 `prompt` 路径。TUI 到此为止。流式回复把新的 `Markdown` 或工具组件 `addChild` 到 `chatContainer`，再 `requestRender()`。那些调用走 16 ms 合并，不走按键的立即渲染。

扩展对话框走 `showOverlay`。关闭时用该次返回的 `handle.hide()`，避免拆掉后打开的另一层。打开前保存 `getExpandedText()`，非 overlay 的临时界面在结束时 `setText` 回去（`packages/coding-agent/src/modes/interactive/interactive-mode.ts:3088-3157`）。`docs/tui.md` 要求扩展使用注入的 `KeybindingsManager` 和 `requestRender`，并在改状态后 `invalidate`。自定义编辑器应扩展 `CustomEditor`，否则 `app.*` 会消失。

主题文件 `packages/coding-agent/docs/themes.md` 描述的是 interactive 的调色，不是库的 `EditorTheme`。`system` 用终端报上来的前景、背景和 16 色，按对比度重放亮度。终端什么都不报时退回 ANSI 下标，面板没有背景。`theme` 设置可以是一个名字，或 `"light/dark"` 这种随明暗切换的对。名字里的 `/` 被保留给这个格式。库提供 `parseColor`、`mixColors` 和 OKLCH，但 interactive 的令牌表在 `theme/`，不在 `packages/tui`。

### 设计要点与不变量

1. 组件只返回行，不写终端。保证点是渲染器独有的 `terminal.write`，组件接口上没有输出方法。破坏之后，差分无法替换这两次写入之间的字节，测试里的 `VirtualTerminal` 也看不到完整帧。
2. 一行的可见宽度不得超过 `render` 得到的 `width`。主屏在 `packages/tui/src/tui-main-screen.ts:522` 抛错并停机。破坏它会在用户终端上留下半帧，并在临时目录写下 `pi-tui-crash.log`。
3. 每条非图片行以 SGR 重置和 OSC 8 关闭结束。`applyLineResets`（`packages/tui/src/tui.ts:1456-1464`）保证。漏掉的话，粗体和链接会染到下一行，overlay 的样式会漏回正文。
4. 差分比较的是最终行，含 ANSI。主题或假光标变化必须体现在字符串上。只改组件内部字段、不改变 `render` 结果，画面不会更新。
5. 滚出视口的变化不能用相对光标修补。`firstChanged < prevViewportTop` 时全量重绘（`packages/tui/src/tui-main-screen.ts:456-458`）。若删掉这条，scrollback 里会留下旧行，屏幕上却是新内容。
6. 宽度变化清掉 scrollback。`fullRender(true)` 发送 `CSI 3J`（`packages/tui/src/tui-main-screen.ts:288`）。把宽度变化改成差分，折行位置会对不齐。
7. CSI 2026 包住的是一次 `doRender` 里的文档写入。主屏的硬件光标移动在结束序列之后。把光标移动插进同步块中间，或让调用方再包一层，会和渲染器的 begin/end 交错。
8. 松开键默认不进组件。`wantsKeyRelease` 才放行（`packages/tui/src/tui.ts:1154-1156`）。否则 Kitty 的松开序列会插进编辑器。
9. 大粘贴在提交前是标记，正文在 `pastes`。`submitValue` 必须走 `expandPasteMarkers`（`packages/tui/src/components/editor.ts:1376`）。若提交 `getText()`，模型只能看见 `[paste #1 +50 lines]`。
10. paste 标记的 id 集合和正文里的标记一起重编号。只删 Map 不改字符串，或只改字符串不改 Map，下一次退格会删错登记项。
11. 全局 `setKeybindings` 必须早于第一下按键。`Editor` 每次 `handleInput` 都 `getKeybindings()`。interactive 若在 `setKeybindings` 之前建了编辑器并开始读键，会用到只有库默认值的管理器，`app.interrupt` 不会存在。
12. 同一 `TUI` 代理下面任意时刻只有一个具体渲染器。`switchTuiMode` 先 `stop` 旧的再 `start` 新的。两个都 `start` 会抢同一个 stdin。
13. 备用屏在 iTerm2 上把图像能力置空。主屏不这样做。在备用屏路径里重新 `setCapabilities({ images: "iterm2" })` 会让滚不动、删不掉的图盖住后面的文本。
14. `CURSOR_MARKER` 不能出现在最终 `write` 里。提取函数和 `applyLineResets` 都会删。组件若在标记前后再包一层会被终端显示出来的序列，IME 列号会偏。

### 边界情况与坑

- `\n` 和 `\x1b\r` 的含义取决于 Kitty 是否已经协商成功。协商完成前到达的字节和完成后到达的字节不是同一套映射。测试里若只把 `VirtualTerminal.kittyProtocolActive` 设为 true，而没有 `setKittyProtocolActive(true)`，`matchesKey` 仍按 legacy 解释。`VirtualTerminal` 的 getter 固定返回 true，但不会设置那个全局量（`packages/tui/test/virtual-terminal.ts:62-64`）。
- `isKeyRelease` 是子串判断。自己拼测试数据时，释放序列必须带 `:3` 终止形式。粘贴必须保留 `\x1b[200~`，否则 MAC 地址一类文本会被当成松开而丢掉。
- 编辑器的换行硬编码比键表宽。把 `tui.input.newLine` 设成空数组，`\n` 和 `\x1b\r` 仍会换行。
- 反斜杠加 Enter 在默认键位下是换行，不是提交。想提交一行以 `\` 结尾的文本，需要光标不紧挨在那个反斜杠后面，或先改提交逻辑。
- 首帧不擦屏幕。单元测试若复用同一个 `VirtualTerminal` 又不 `reset`，第二轮 “首帧” 其实是差分。`previousLines.length === 0` 才是首帧条件。
- `requestRender(true)` 在主屏上会清 scrollback，因为它把宽度记成 -1，命中宽度变化分支。想强制重算组件又保留滚动记录，应 `invalidate` 再普通 `requestRender`。
- Termux 改高度不重绘。在 Termux 上把软键盘造成的高度变化当成 bug 去修，会把整段历史重放回来。
- overlay 的屏幕坐标依赖文档被垫到终端高度。组件自己若返回的行已经超过宽度，合成前会被 `sliceByColumn` 截断，宽字可能整个消失。
- 主屏在写入前剥掉行首 OSC 133，`previousLines` 里也不留标记，所以 regular 模式没有提示跳转。备用屏的跳转读的是布局里的 `scrollContentLines`，那里还保留 `133;A`（`packages/tui/src/tui-alt-screen.ts:518-526`）。写到终端的那一帧会先去掉同一前缀（`packages/tui/src/tui-alt-screen.ts:1703`），避免终端把 `133;A` 当成新的 shell 提示。文本搜索不靠这些标记。
- 图片行不参与每行重置。Kitty / iTerm2 序列里若混进样式重置，协议会被截断。`isImageLine` 用前缀快路径，也用 `includes`，因为多行 iTerm2 图的序列前有光标上移。
- 单元格尺寸在第一帧之后才到。第一帧用 9×18 估算行数，回复到达后 `invalidate` 再画。看到图片先高后矮，是这次查询，不是差分算错。
- `Markdown` 的 token 缓存是弱引用。在测试里解析一次、等 GC、再渲染，可能重新 lexer。不要把“第二次 render 没有调用 lexer”写成强不变量。
- 容器不转发 `focused`。对话框里放了 `Editor` 却只让对话框获得焦点时，中文 IME 的候选窗会跑到屏幕左上角或上一次硬件光标的位置。
- `hideOverlay` 和 `handle.hide` 不是一回事。扩展代码若在两层 overlay 时调用前者，拆掉的是后打开的那层。
- 切换渲染器时若栈非空，`switchTuiMode` 返回 false，模式不变。要先关掉对话框。
- 调试日志：`PI_TUI_WRITE_LOG` 记录原始写入；`PI_TUI_DEBUG=1` 把差分中间态写到 `/tmp/tui`（这条路径是 POSIX 风格，写在主屏源码里）；`PI_TUI_DEBUG_REDRAW=1` 把全量重绘原因追加到 `logDirectory/pi-tui-debug.log`。

### 测试

包脚本是 `node --test`，不是 vitest（`packages/tui/package.json` 的 `test`）。假终端在 `packages/tui/test/virtual-terminal.ts`。它用 `@xterm/headless` 执行渲染器写出的字节，再读视口或整段 scrollback。`sendInput` 直接调用 TUI 的输入回调，不经过 `ProcessTerminal` 和 `StdinBuffer`。要测粘贴拆包或 Kitty 协商，得用 `stdin-buffer.test.ts`、`terminal.test.ts`，或自己把标记包好再 `sendInput`。

`packages/tui/test/tui-render.test.ts` 的套路是：小的 `TestComponent` 只返回预设行，`TuiMainScreen` 包一个 `VirtualTerminal` 或只记录 `write` 的假终端。断言落在三类事实上。

- 视口文本：中间一行变化后其它行还在；缩到空再长出来；高度变化触发全量重绘，Termux 不触发。
- 原始字节：大帧按 1 MiB 切开但拼回去相同；OSC 133 没有写到终端；同步输出和 Kitty 删除序列的相对顺序。
- 光标标记：焦点上的假光标在硬件光标开启时消失，没焦点的输入框仍是反色；标记本身不出现在终端缓冲里。

`BoundedWriteTerminal` 不解释 ANSI，用来看有没有全量清屏。`LoggingVirtualTerminal` 两者都留，既能看字节也能看 xterm 理解之后的格子。

`packages/tui/test/editor.test.ts` 覆盖折行、历史、paste 标记的插入和退格重编号、补全和键位。输入同样是直接 `handleInput`，包括手工拼的 `\x1b[200~` … `\x1b[201~`。宽字符和区域指示符的宽度有独立的回归文件，例如 `regression-regional-indicator-width.test.ts` 和 `visible-width.test.ts`。overlay 的 CJK 边界不经过完整 TUI，直接调用 `compositeTuiLine`。

interactive 模式没有把这套虚拟终端再包一层进本章范围。它依赖库测试保证字节，自己的组件测试渲染成行后做字符串比较。换模式时要同时看 `captureRenderState` 是否还被恢复，单测组件的 `render` 看不出主屏差分是否被清空。

### 动手练习

1. 在 `packages/tui/test/tui-render.test.ts` 里跑 “triggers full re-render when terminal width changes”。预期 `fullRedraws` 增加，写入里出现清屏。再把终端宽度改回原值，仍会再全量一次，因为每次宽度不等都会进 `fullRender(true)`。
2. 写一个 `render` 返回全角字符且 `visibleWidth` 大于 `width` 的组件，挂到 `TuiMainScreen` 上请求一帧。预期抛出 “exceeds terminal width”，临时目录出现 `pi-tui-crash.log`，终端被 `stop`。然后改成 `truncateToWidth`，同一帧应正常结束。
3. 在 `Editor` 获得焦点时分别用 `showHardwareCursor` false 和 true 各画一帧，用 `LoggingVirtualTerminal` 看字节。false 时期望看到 `\x1b[7m` 包住光标处的字符，并且硬件光标隐藏序列仍在。true 时期望该处不再反色，并有 `\x1b[?25h`。没焦点的第二个输入框在两种设置下都应保留反色。
4. 对 `Editor.handleInput` 送入 11 行文本，包在 `\x1b[200~\n` 与 `\x1b[201~` 之间。预期缓冲里是一个 `[paste #1 +11 lines]`，`getText()` 不含原文，`getExpandedText()` 含原文。再退格一次，标记和 `pastes` 一起消失。把行数改成 10、字符数改成不超过 1000，预期直接插入，不建标记。
5. 在 interactive 里把设置的 TUI 模式从 regular 换到 fullscreen（走现有的设置界面或 `switchTuiMode`）。预期同一 `CustomEditor` 实例还在，代理上的 `requestRender` 打到 `TuiAltScreen`，聊天记录变成 `ScrollView` 里的文档而不是终端 scrollback。若当时有 overlay，预期切换被拒绝。
6. 设 `PI_IMAGE_PROTOCOL=none` 后渲染 `Image`。预期一行 `[Image: ...]`，没有 `\x1b_G`。改成 `kitty` 且提供 PNG，预期行数等于计算出的 `rows`，第一行是 APC。把同一组件放进已经 `start` 的 `TuiAltScreen`，且探测结果是 iTerm2，预期仍是文字，因为备用屏会把能力改成没有图。

### 自检问题

1. 主屏什么情况下不擦 scrollback 就把整份文档写出来？

<details><summary>答案</summary>

`previousLines` 还是空的，并且这一帧的宽度和高度都不算“变过”（相对初值 0）。`fullRender(false)` 不发送 `CSI 2J` / `3J`。见 `packages/tui/src/tui-main-screen.ts:336-339`。宽度一旦和上一帧不同，就会改走清屏的全量路径。

</details>

2. 为什么内容只改了滚出屏幕的那一行，却整屏重画？

<details><summary>答案</summary>

差分用相对光标移动改可见行。变化行号小于 `previousViewportTop` 时，那一行在 scrollback 里，相对移动够不着。`doRender` 因此 `fullRender(true)`。见 `packages/tui/src/tui-main-screen.ts:454-459`。

</details>

3. CSI 2026 是谁写的？硬件光标在不在这段同步输出里面？

<details><summary>答案</summary>

`TuiMainScreen.doRender` 和 `TuiAltScreen.doRender` 自己写 `\x1b[?2026h` 和 `\x1b[?2026l`。调用方只 `requestRender`。主屏的 `positionHardwareCursor` 在 `flush` 同步块之后另写一次。备用屏把光标定位放在结束序列之前。

</details>

4. `showHardwareCursor` 为 false 时，IME 靠什么定位？

<details><summary>答案</summary>

组件仍在焦点处发出 `CURSOR_MARKER`。渲染器算出列号，把硬件光标挪过去，然后隐藏它。假光标用反色画出来。有的 IME 会跟踪隐藏光标。必须看见光标的终端才打开 `showHardwareCursor`，那时紧跟标记的假光标会被拿掉。

</details>

5. overlay 还显示着，按键却进了编辑器。下一键会怎样？

<details><summary>答案</summary>

若该 overlay 的恢复状态是 `eligible`，`handleTerminalInput` 在投递前把焦点设回 overlay，这一键交给对话框。若之前 `unfocus({ target })` 把状态改成恢复某个明确组件，则交给那个组件，并清掉恢复状态。见 `packages/tui/src/tui.ts:1136-1148`。

</details>

6. 为什么粘贴里的 `90:62:3F:A5` 不会被当成键松开？

<details><summary>答案</summary>

`StdinBuffer` 把 bracketed paste 收成一次 `paste`，`ProcessTerminal` 重新包上 `\x1b[200~`。`isKeyRelease` 看到这个前缀就返回 false，即使后面有 `:3F`。见 `packages/tui/src/keys.ts:559-566`。

</details>

7. Kitty 协商成功之后，`\x1b\r` 是 Alt+Enter 还是 Shift+Enter？

<details><summary>答案</summary>

Shift+Enter。它被当成 Kitty 或 Ghostty 的自定义映射。Alt+Enter 必须是 CSI-u 或 modifyOtherKeys。协议未开启时，`\x1b\r` 才是 Alt+Enter。见 `packages/tui/src/keys.ts:969-1006`。

</details>

8. 用户把 `tui.input.newLine` 设成 `[]` 之后，单字节 `\n` 还会换行吗？

<details><summary>答案</summary>

会。`Editor.handleInput` 在键表匹配之外，把单字节 `\n`、`\x1b\r` 和 `\x1b[13;2~` 等直接当成换行。见 `packages/tui/src/components/editor.ts:900-914`。

</details>

9. 超过 10 行的粘贴，提交给会话的字符串是标记还是原文？

<details><summary>答案</summary>

原文。标记只活在编辑缓冲里。`submitValue` 先 `expandPasteMarkers` 再 `trim`，然后调用 `onSubmit`。`getText()` 才会看到 `[paste #N ...]`。见 `packages/tui/src/components/editor.ts:1374-1387`。

</details>

10. interactive 从 fullscreen 切回 regular 时，编辑器为什么不用新建？

<details><summary>答案</summary>

孩子组件从旧渲染器摘下来挂到新渲染器上，是同一批对象。编辑器构造时拿到的 `TUI` 是代理，`requestRender` 会转到当前的具体类。主屏的差分状态通过 `captureRenderState` / `restoreRenderState` 交接，图片行在恢复时被清空，避免用过期的 Kitty 序列去做差分。见 `interactive-mode.ts:937-975` 和 `tui-renderer.ts:53-72`。

</details>

11. 备用屏在 iTerm2 里为什么看不到内联图？

<details><summary>答案</summary>

iTerm2 协议不能删除或裁切已经贴上的图。滚动视口时旧图会盖住新文本。`TuiAltScreen` 在启动时把能力改成 `images: null`，`Image` 因此画文字占位，停止时再恢复。主屏不改这个能力。见 `packages/tui/src/tui-alt-screen.ts:357-360`。

</details>

12. `Markdown.invalidate()` 之后，token 还会重新 lex 吗？

<details><summary>答案</summary>

不因为 `invalidate` 本身。它清的是行缓存和块缓存，token 的 `WeakRef` 留着。宽度或主题变了会用旧 token 重画块。`setText` 改了源文本才会让下一次渲染发现 `cached.source` 不同并重新 lex。弱引用若已被回收，也会重新 lex。见 `packages/tui/src/components/markdown.ts:355-400`。

</details>
