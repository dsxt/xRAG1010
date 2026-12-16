# 工具、扩展与 SDK

> 口径：2026-12-16。源码行号按提交 `e8ec20291`（2026-11-10）阅读；对不上就按符号名搜。企业运行时怎么借用这些形状，见 `../06-运行时与Pi对照.md`。
> 文中「优秀设计」在 `00-地图与阅读顺序.md`。公开包版本以各包 `package.json` 的 `1.5.1` 为准。

## 深挖三：工具、扩展、运行模式与 SDK

工具循环和会话树分别见深挖一、深挖二。这一章只讲 coding-agent 在循环外面加上的东西：八个内置工具怎么执行、扩展怎么加载并接到会话、`main` 怎么选运行模式、RPC 的 JSONL 长什么样、`createAgentSession` 能注入什么。

### 定位

`packages/coding-agent` 的工具层把「模型决定调用谁」变成「在这个进程的用户权限下读写文件、起子进程」。它不决定并行还是串行（那是 agent-core 的 `executeToolCalls`，见优秀设计 9），也不把结果写进 JSONL（那是 `AgentSession`）。同一 inode 的写串行见优秀设计 11，截断方向见优秀设计 12。这里补的是每个工具的参数、常量和失败分支。

扩展层是进程内的插件。工厂函数在加载时只能登记工具、命令、事件；会话动作要等 `ExtensionRunner` 绑上 `AgentSession` 之后才可用。信任决定哪些项目资源会进这次加载（见优秀设计 16），信任之后扩展和工具都跑在启动 `pi` 的那个用户下。

运行模式共用同一个 `AgentSession`。差别在入口怎么喂输入、stdout 留给谁、`ExtensionContext.mode` / `hasUI` 是什么。SDK 的 `createAgentSession` 是不画 TUI、不读 stdin 的那条构造路径。CLI 的 `main` 在它外面再包一层 `AgentSessionRuntime`。

依赖方向：工具和扩展依赖 `pi-agent-core` 的 `AgentTool`、`pi-ai` 的消息类型、`typebox` 的参数 schema。`grep` / `find` 另外依赖本机的 `rg` / `fd`（`ensureTool` 会尝试下载）。模式依赖 `AgentSession` 的事件。RPC 和 JSON 模式还依赖 `output-guard`，把协议字节和诊断日志拆开。

### 文件地图

行数是文件的总行数（含空行）。

| 文件 | 行数 | 职责 |
|---|---|---|
| `src/core/tools/index.ts` | 224 | 八个名字、三套工厂：coding / read-only / all |
| `src/core/tools/truncate.ts` | 302 | 2000 行 / 50KB，头截、尾截、单行截断 |
| `src/core/tools/output-accumulator.ts` | 257 | bash / PowerShell 的流式尾部缓冲和临时文件 |
| `src/core/tools/read.ts` | 362 | 文本流式选行、图片、offset/limit |
| `src/core/tools/bash.ts` | 476 | 本地 shell 进程、超时、abort、两套输出上限 |
| `src/core/tools/edit.ts` | 221 | 参数兼容、写盘、abort 不提前放锁 |
| `src/core/tools/edit-diff.ts` | 745 | 精确 / 模糊匹配、重叠、CRLF、diff |
| `src/core/tools/write.ts` | 96 | 建目录并覆盖写 |
| `src/core/tools/grep.ts` | 337 | 调 `rg --json` |
| `src/core/tools/find.ts` | 359 | 调 `fd`，Windows 路径模式走 minimatch |
| `src/core/tools/ls.ts` | 175 | `readdir` + 目录后缀 |
| `src/core/tools/powershell.ts` | 87 | 复用 bash 的执行器，补退出码后缀 |
| `src/core/tools/file-mutation-queue.ts` | 61 | 同 inode 写队列 |
| `src/core/tools/path-utils.ts` | 118 | `~`、cwd、macOS 截图文件名变体 |
| `src/core/bash-executor.ts` | 148 | 用户 `!` 命令，不走模型 bash 工具 |
| `src/core/output-guard.ts` | 108 | 非交互模式把 `console.log` 赶到 stderr |
| `src/core/extensions/types.ts` | 2353 | `ExtensionAPI`、事件、`ToolDefinition` |
| `src/core/extensions/loader.ts` | 888 | jiti 加载、发现目录、加载期动作桩 |
| `src/core/extensions/runner.ts` | 1572 | 按扩展顺序调用 handler，合并返回值 |
| `src/core/resource-loader.ts` | 1319 | 信任前后两遍加载、replaceable、冲突 |
| `src/extensions/index.ts` | 14 | 四个内置扩展 |
| `src/core/sdk.ts` | 481 | `createAgentSession` |
| `src/main.ts` | 1060 | `resolveAppMode` 和模式分发 |
| `src/cli.ts` | 6 | `setupCli()` 然后 `main(argv)` |
| `src/modes/print-mode.ts` | 182 | text 与 json 两种一次性输出 |
| `src/modes/json-event.ts` | 61 | 去掉流式 `partial` |
| `src/modes/rpc/rpc-mode.ts` | 846 | stdin 命令、stdout 事件 |
| `src/modes/rpc/rpc-types.ts` | 303 | 命令和响应的类型 |
| `src/modes/rpc/jsonl.ts` | 58 | 只按 LF 切帧 |
| `src/core/event-bus.ts` | 33 | 扩展之间的 `pi.events` |
| `src/core/slash-commands.ts` | 44 | 交互模式内置斜杠命令表 |
| `src/core/mcp-servers.ts` | 268 | MCP 配置校验和工具名匹配；连接在 MCP 扩展里 |

`src/modes/interactive/interactive-mode.ts` 有 7302 行。它只是 TUI 对 `session.prompt` 和 `bindExtensions({ mode: "tui" })` 的调用方，这一章不读它的绘制逻辑。

### 核心数据结构

#### 工具名和默认启用集

八个内置名字是 `read`、`bash`、`powershell`、`edit`、`write`、`grep`、`find`、`ls`（`packages/coding-agent/src/core/tools/index.ts:95-105`）。三套工厂切的是不同子集：

| 工厂 | 返回 |
|---|---|
| `createCodingTools` | `read` `bash` `edit` `write` |
| `createReadOnlyTools` | `read` `grep` `find` `ls` |
| `createAllTools` | 八个全有，含 `powershell` |

`AgentSession` 用的是 `createAllToolDefinitions`，八个都会进注册表（`packages/coding-agent/src/core/agent-session.ts:3776-3783`）。默认激活的只有 `DEFAULT_TOOL_NAMES`：`read`、`bash`、`edit`、`write`（`packages/coding-agent/src/core/settings-manager.ts:85`）。`grep`、`find`、`ls`、`powershell` 已注册，模型默认看不见，直到设置、`--tools` 或 `setActiveTools` 把它们放进活动集。活动集才是声明给模型的那份，见深挖一的 `declareToolChanges`。

每个工具的参数都是一份 TypeBox schema，同时是发给模型的 JSON Schema 和执行前的校验来源（优秀设计 13）。下表是 schema 里的字段和工具自己的常量。没有默认超时的写「无」。

| 工具 | 参数 | 常量 |
|---|---|---|
| `read` | `path`；可选 `offset`（1 起）、`limit` | 2000 行或 50KB，先到先截 |
| `bash` / `powershell` | `command`；可选 `timeout`（秒） | 同上，但是留尾部；结构化输出另有 1MiB；超时上限 2147483.647 秒 |
| `edit` | `path`；`edits[]` 的 `oldText` / `newText` | 无截断。`oldText` 不能空，必须在原文里唯一且互不重叠 |
| `write` | `path`；`content` | 无截断。覆盖写，并创建父目录 |
| `grep` | `pattern`；可选 `path`、`glob`、`ignoreCase`、`literal`、`context`、`limit` | 默认 100 条；单行 500 字符；输出再按 50KB 截 |
| `find` | `pattern`；可选 `path`、`limit` | 默认 1000 条，再按 50KB 截 |
| `ls` | 可选 `path`、`limit` | 默认 500 条，再按 50KB 截 |

共享截断常量：

```ts
// packages/coding-agent/src/core/tools/truncate.ts:11-13
export const DEFAULT_MAX_LINES = 2000;
export const DEFAULT_MAX_BYTES = 50 * 1024; // 50KB
export const GREP_MAX_LINE_LENGTH = 500; // Max chars per grep match line
```

`truncateHead` 留给从文件头读的工具。第一行自己就超过字节上限时，它返回空内容并把 `firstLineExceedsLimit` 设为 true，不切半行（`truncate.ts:103-118`）。`truncateTail` 留给命令输出。只有「还一行都没收下、最后一行就超过字节上限」时，才从该行末尾切一段，并置 `lastLinePartial`（`truncate.ts:203-212`）。`grep` / `find` / `ls` 调用 `truncateHead` 时把 `maxLines` 设成 `Number.MAX_SAFE_INTEGER`，行数帽已经由各自的 `limit` 管了，字节帽仍是 50KB。

模型看见的 `content` 和程序看见的 `structuredContent` 不是同一份预算。`read` 的结构化结果是字符串，或一张图（`read.ts:33-36`）。`bash` 的结构化结果带完整一些的输出、退出码和耗时：

```ts
// packages/coding-agent/src/core/tools/bash.ts:21-23
const MAX_TIMEOUT_MS = 2_147_483_647;
/** Output limit of `structuredContent.output`, which programmatic callers such as codemode scripts receive. */
const STRUCTURED_OUTPUT_MAX_BYTES = 1024 * 1024;
```

`details` 只给 UI：截断元数据、完整输出路径、edit 的 diff。它不进模型上下文。

#### 扩展类型

`ToolDefinition` 是 `registerTool` 和内置工具共用的形状（`types.ts:600-689`）。和 agent-core 的 `AgentTool` 相比，多出来的是提示片段、渲染器、暴露方式和加载期钩子。`wrapToolDefinition` 把 `execute` 收成 `AgentTool`，第五个参数 `ctx` 只有会话里调用时才有（`tool-definition-wrapper.ts:40-48`）。直接 `createBashTool()` 再丢进一个裸 `Agent` 时，`ctx` 是空的。

`ToolExposure` 决定模型怎么够到这个工具（`types.ts:537`）：

| 值 | 声明给模型 | `ctx.executeTool` 能调 | 注册时激活 |
|---|---|---|---|
| `direct`（默认） | 活动时声明 | 活动时可以 | 是 |
| `model-only` | 活动时声明 | 不可以 | 是 |
| `codemode` | 显式激活才声明 | 只要还注册着就可以 | 否 |
| `deferred` | 同 codemode，但 codemode 的说明里不列出它 | 同左 | 否 |
| `hidden` | 激活也没用 | 不可以 | 否 |

`ExtensionContext` 是事件和工具执行时的只读会话视图：`ui`、`mode`、`hasUI`、`cwd`、`sessionManager`、`model`、`signal`、`abort`、`shutdown`、`compact`、`getSystemPrompt`（`types.ts:346-386`）。`mode` 是 `"tui" | "rpc" | "json" | "print"`。`hasUI` 为真当且仅当这次 `bindExtensions` 传了 UI 上下文；交互和 RPC 为真，print / json 为假（`runner.ts:572-575`、`628-629`）。命令 handler 拿到的是 `ExtensionCommandContext`，上面才有 `newSession`、`fork`、`navigateTree`、`switchSession`、`reload`、`waitForIdle`（`types.ts:422-456`）。工具里的 `ctx.executeTool` 走和模型调用同一套校验和 `tool_call` 钩子，失败不 reject，而是 `isError: true`（`types.ts:404-415`）。

`ExtensionEvent` 是下面这些 `type` 的并集（`types.ts:1426-1458`）。返回值怎么合并写在关键流程里。

| 事件 | 返回值有没有用 |
|---|---|
| `project_trust` | 有。`"yes"` / `"no"` 立刻定案，`"undecided"` 继续问下一个 |
| `resources_discover` | 有。skill / prompt / theme 路径会追加 |
| `session_before_switch` / `fork` / `compact` / `tree` | 有。`cancel: true` 短路 |
| `context` / `context_with_system` | 有。替换本次请求的消息 |
| `cache_warming_decision` | 有。最后一个写出 `action` 的赢 |
| `before_provider_request` | 有。返回值替换 payload |
| `before_provider_headers` | 返回值被忽略。handler 就地改 `event.headers` |
| `before_agent_start` | 有。可加一条 custom 消息，或替换本轮系统提示 |
| `turn_end` / `agent_before_settle` | 有。可追加边界条目，或要求 `continue` |
| `message_end` | 有。替换消息，角色必须相同 |
| `tool_call` | 有。`block` 立刻停，不再问后面的 handler |
| `tool_result` | 有。按字段替换；只换 `content` 会丢掉 `structuredContent` |
| `user_bash` | 有。第一个合法结果赢，用来换 `operations` 或整段替换 |
| `input` | 有。`handled` 短路，`transform` 往下传 |
| `session_start`、`session_shutdown`、`session_compact`、`agent_start`、`agent_end`、`agent_settled`、`turn_start`、`message_start`、`message_update`、`tool_execution_*`、`model_select`、`thinking_level_select`、`after_provider_response`、`provider_stream_event`、`mcp_servers_change`、`ui_prompt_*` | 无。只做副作用 |

`ExtensionAPI` 的方法按用途分成这些组（`types.ts:1638-1966`）：

- 订阅：上面每个事件一个 `on(event, handler)`，返回取消函数。
- 登记：`registerTool`、`registerCommand`、`registerShortcut`、`registerFlag`、`registerMessageRenderer`、`registerMarkdownTransformer`、`registerEntryRenderer`、`registerToolRenderer`。
- 会话动作：`sendMessage`、`sendUserMessage`、`appendEntry`、`setSessionName`、`getSessionName`、`setLabel`、`exec`、`getActiveTools`、`getAllTools`、`getSettings`、`setActiveTools`、`getCommands`、`getFlag`。
- 模型：`setModel`、`getThinkingLevel`、`setThinkingLevel`、`registerProvider`、`unregisterProvider`、`registerVirtualModel`、`unregisterVirtualModel`。
- MCP：`registerMcpServer`、`unregisterMcpServer`、`getMcpServers`。core 只保存配置，真正连接的是处理 `mcp_servers_change` 的扩展。
- `events`：扩展之间的 `EventBus`。一个 handler 抛错只打到 `console.error`，不进 `onError`（`event-bus.ts:18-24`）。

`pi.exec(command, args, options)` 是按参数数组启动一个程序（`loader.ts:423-426`）。它不经过 shell，也不是 `bash` 工具。

加载期动作是抛错的桩，除了三件事先排队：`registerProvider`、`registerNativeProvider`、`registerVirtualModel`（`loader.ts:164-241`）。`refreshTools` 在加载期是空函数。`sendMessage` 这一类在 `bindCore` 之前调用会抛 `"Extension runtime not initialized..."`。

内置扩展只有四个，后三个 `replaceable`（`extensions/index.ts:8-14`）：

```ts
// packages/coding-agent/src/extensions/index.ts:8-14
export const builtInExtensions: InlineExtension[] = [
	{ name: "llama.cpp", factory: llamaExtension, builtin: true },
	{ name: "codemode", factory: codemodeExtension, replaceable: true, builtin: true },
	{ name: "tool-search", factory: toolSearchExtension, replaceable: true, builtin: true },
	{ name: "mcp", factory: mcpExtension, replaceable: true, builtin: true },
];
```

`builtin: true` 让它们变成资源路径 `builtin:<name>`，信任决定之后才加载，所以处理不了 `project_trust`（`types.ts:2115-2122`）。SDK 默认不把这份数组传进 `DefaultResourceLoader`。CLI 的 `main` 会传（`main.ts:615`）。

#### 会话构造可注入项

`CreateAgentSessionOptions` 的字段就是能换掉的边界（`sdk.ts:48-106`）：

| 字段 | 不传时 |
|---|---|
| `cwd` | `sessionManager.getCwd()`，再没有就是 `process.cwd()` |
| `agentDir` | `~/.pi/agent` |
| `modelRuntime` | `ModelRuntime.create`，auth 和 models 文件跟着 `agentDir` |
| `model` | 先恢复会话里的选择，再 `findInitialModel` |
| `thinkingLevel` | 会话条目、按模型的设置、全局默认，最后按模型能力夹紧 |
| `scopedModels` | 无 |
| `noTools` | 不抑制。`"all"` 从空集开始，`"builtin"` 去掉默认四个内置 |
| `tools` | 用 `defaultTools` 或 `DEFAULT_TOOL_NAMES`。纯 `+name`/`-name` 是在默认集上加减，和普通名字混用会抛错 |
| `excludeTools` | 无。在 `tools` 之后再滤，含 MCP |
| `customTools` | 无。同名会盖住扩展工具和内置工具 |
| `resourceLoader` | `new DefaultResourceLoader` 并 `reload()` |
| `sessionManager` | `SessionManager.create(cwd)` |
| `settingsManager` | `SettingsManager.create(cwd, agentDir)` |
| `sessionStartEvent` | 会话自己补 `{ type: "session_start", reason: "startup" }` |

文件顶部立刻执行 `setDefaultStreamFn(streamSimple)`（`sdk.ts:46`）。这是给没传 `streamFn` 的低层 `Agent` 用的。`createAgentSession` 自己构造的 `Agent` 另有一个闭包：走 `modelRuntime.streamSimple`，并接上 cache warmer 和四个 provider 钩子（`sdk.ts:403-438`）。

返回值是 `{ session, extensionsResult, modelFallbackMessage? }`（`sdk.ts:109-116`）。`extensionsResult.errors` 在 CLI 里会变成退出；SDK 调用方要自己看。

#### RPC 记录

协议是严格 JSONL：一个 JSON 对象加一个 `\n`。读的时候只按 `\n` 切，行尾的 `\r` 丢掉。U+2028 / U+2029 留在字符串里，所以不用 Node 的 `readline`（`jsonl.ts:6-19`）。

四类记录：

1. stdin 命令。`type` 是命令名，`id` 可选。`prompt` 的形状是 `{ id?, type: "prompt", message, images?, streamingBehavior?: "steer" | "followUp" }`（`rpc-types.ts:22`）。完整命令名见 `RpcCommand`（`rpc-types.ts:20-74`）：`prompt`、`steer`、`follow_up`、`abort`、`clear_queue`、`new_session`、`get_state`、`set_model`、`cycle_model`、`get_available_models`、`set_thinking_level`、`cycle_thinking_level`、`get_available_thinking_levels`、`set_steering_mode`、`set_follow_up_mode`、`compact`、`set_auto_compaction`、`set_auto_retry`、`abort_retry`、`bash`、`abort_bash`、`get_session_stats`、`export_html`、`switch_session`、`fork`、`clone`、`get_fork_messages`、`get_entries`、`get_tree`、`get_last_assistant_text`、`set_session_name`、`get_messages`、`get_commands`。
2. stdout 响应。成功是 `{ id?, type: "response", command, success: true, data? }`。失败是 `{ id?, type: "response", command, success: false, error }`（`rpc-types.ts:116-245`）。`prompt` 的 `data.disposition` 是 `"handled" | "queued" | "started"`（`agent-session.ts:325-326`）。`JSON.parse` 失败时命令名是 `"parse"`，`id` 为 `undefined`，所以序列化结果里通常没有 `id` 字段（`rpc-mode.ts:768-778`）。命令对象本身抛错时，响应用该命令的 `id` 和 `type`（`rpc-mode.ts:814-822`）。
3. stdout 会话事件。就是 `AgentSessionEvent`，但 `message_update` 被 `toJsonEvent` 剥掉 cumulative `message` 和每个 delta 上的 `partial`。`toolcall_start` 补上 `id` 和 `toolName`（`json-event.ts:17-60`）。`agent_end` 带 `messages` 和 `willRetry`。`agent_settled` 带 `aborted`。`bash_execution_update` 带 `delta`，如果 RPC `bash` 命令有 `id`，事件会带同一个 `id`（`agent-session.ts:251`）。
4. 扩展 UI。请求是 `{ type: "extension_ui_request", id, method, ... }`，`method` 为 `select`、`confirm`、`input`、`editor`、`notify`、`setStatus`、`setWidget`、`setTitle`、`set_editor_text`（`rpc-types.ts:252-287`）。应答是 `{ type: "extension_ui_response", id, value | confirmed | cancelled }`，不产生普通 `response`。handler 抛错另有 `{ type: "extension_error", extensionPath, event, error }`（`rpc-mode.ts:355-357`），这不是 `AgentSessionEvent`。

JSON 模式（`pi --mode json`）先写会话头 `{ type: "session", ... }`，再写和 RPC 相同的会话事件，然后退出（`print-mode.ts:129-133`）。它没有命令，也没有 `extension_ui_request`。

### 关键流程

#### edit 怎么匹配

一次调用里的所有 `edits` 都对着同一份原文匹配，不在前一次替换的结果上再找。这样后面的 `oldText` 不会被前面的替换挪走，重叠也能在写盘前被拒绝。

1. `prepareArguments` 在 schema 校验前改参数（`edit.ts:98-129`）。`edits` 如果是 JSON 字符串就 `JSON.parse`；解析出单个 `{ oldText, newText }` 就包成数组。顶层的旧字段 `oldText` / `newText` 会再追加成一次 edit。解析失败就保持原样，让后面的校验失败。
2. `edits` 必须是非空数组（`edit.ts:131-136`）。空 `oldText` 在匹配函数里拒绝（`edit-diff.ts:353-356`）。
3. `withFileMutationQueue` 锁住这个路径的真实 inode。abort 只在每次 `await` 之后看 `signal.aborted`，不在 abort 监听器里 reject。监听器里 reject 会先放开队列，而文件系统调用可能还没结束（`edit.ts:158-166`）。`write` 用同一套写法（`write.ts:67-73`）。
4. 读入 UTF-8，剥掉 BOM。匹配在 `normalizeToLF` 之后的文本上进行。BOM 写回去（`edit.ts:185-200`）。
5. `applyEditsToNormalizedContent`（`edit-diff.ts:343-405`）：
   - 每个 edit 的两边都先换成 LF。
   - `fuzzyFindText` 先 `indexOf` 精确匹配。失败再在 `normalizeForFuzzyMatch` 的空间里找（`edit-diff.ts:250-287`）。模糊归一化是 NFKC、每行去掉行尾空白、弯引号换成 ASCII、几类破折号换成 `-`、几类空白换成普通空格（`edit-diff.ts:77-97`）。
   - 只要有一个 edit 走了模糊匹配，所有 edit 都在整份模糊文本上重找。
   - 出现次数用模糊归一化之后的 `split` 来数（`edit-diff.ts:290-294`）。大于 1 就抛错，不会悄悄改第一处。
   - 按起点排序。前一段的结尾越过下一段的起点就是重叠，要求合并成一次 edit（`edit-diff.ts:384-392`）。
   - 精确匹配时，从后往前替换，偏移不变。模糊匹配时，先把每个替换扩到它碰到的整行，再把这些行从模糊文本写回 LF 文本；没碰到的行保留原字节，包括行尾空白（`edit-diff.ts:176-213`、`396-399`）。
   - 替换完和原文相同就抛错，不写盘。
6. `generateEditDiff` 在写盘之前算展示 diff 和 unified patch。窗口只包住改动附近 32 行，避免整文件 diff（`edit-diff.ts:581-586`）。
7. 原文里如果还有 CR，用 `applyReplacementsToOriginal` 把替换嵌回原始字节。新文本里的 `\n` 换成被替换那一行自己的行尾；没碰到的行保持 CRLF 或单独的 CR（`edit-diff.ts:21-55`）。没有 CR 时，LF 文本就是最终内容。
8. `writeFile` 之后再看一次 abort。已经写完的文件不会回滚。

重叠在写盘前抛出，文件字节不动：

```ts
// packages/coding-agent/src/core/tools/edit-diff.ts:384-392
	matchedEdits.sort((a, b) => a.matchIndex - b.matchIndex);
	for (let i = 1; i < matchedEdits.length; i++) {
		const previous = matchedEdits[i - 1];
		const current = matchedEdits[i];
		if (previous.matchIndex + previous.matchLength > current.matchIndex) {
			throw new Error(
				`edits[${previous.editIndex}] and edits[${current.editIndex}] overlap in ${path}. Merge them into one edit or target disjoint regions.`,
			);
		}
	}
```

`read` 的路径还会试 macOS 截图的几种文件名（窄不换行空格、NFD、弯引号）。`edit` 和 `write` 只用 `resolveToCwd`，不做这些猜测（`path-utils.ts:52-83` 对比 `edit.ts:156`）。

#### bash 的进程、超时和 abort

模型的 `bash` 和用户的 `!` 不是一条实现。模型工具用 `OutputAccumulator`（`bash.ts:304`），换执行后端要靠 `BashToolOptions.operations` 或同名工具覆盖。`!` 和 RPC 的 `bash` 命令用 `executeBashWithOperations`（`bash-executor.ts:48`），滚动缓冲是 `DEFAULT_MAX_BYTES * 2` 个字符，截断仍走 `truncateTail`。这两条才发 `user_bash`。

本地后端是 `createLocalShellOperations`（`bash.ts:110-194`）：

1. `timeout` 缺省表示没有超时。非有限数、小于等于 0、或换算成毫秒后大于 `2147483647`，在 `spawn` 之前抛错（`bash.ts:26-36`）。单位是秒，内部乘 1000。
2. 已经 abort 的 signal 直接抛 `"aborted"`。`cwd` 不存在也在 spawn 前抛错。
3. `spawn` 的 shell 来自 `getShellConfig`：显式路径、Windows 上的 Git Bash、Unix 上的 `/bin/bash`，最后退到 `sh`（`utils/shell.ts:86-94`）。命令一般放在 `-c` 后面。旧 WSL bash 走 stdin（`shell.ts:27`）。非 Windows 用 `detached: true`，这样超时和 abort 可以杀进程组。`windowsHide: true`。stdout 和 stderr 合成一个 `onData`。
4. `env` 先删掉 `PI_SESSION_ID`、`PI_SESSION_FILE`、`PI_PROVIDER`、`PI_MODEL`、`PI_REASONING_LEVEL`，再按需写回。默认写回（`bash.ts:221-237`）。`spawnHook` 可以改命令、cwd 和 env，发生在 spawn 之前。
5. 有 `timeout` 就 `setTimeout`。到期后 `killProcessTree`。shell 已经退出也照样杀：Unix 上进程组里的后台进程可能还占着管道。Windows 上 shell pid 没了就找不到那些进程（`bash.ts:151-157`）。
6. abort 监听器同样 `killProcessTree`（`bash.ts:145-166`）。Unix 是进程组 `SIGKILL`；macOS 先对组 `SIGSTOP`，避免 `a; b` 在取消过程中又启动 `b`（`utils/shell.ts:238-254`）。Windows 是 `taskkill.exe /F /T /PID`。
7. `waitForChildProcess` 不在 `exit` 的那一刻返回。子进程退出后，如果还有脱离的后代往管道写，每来一块数据就把 100ms 的空闲计时重开；管道真正 `end` 才立刻返回（`utils/child-process.ts:38-48`、`EXIT_STDIO_GRACE_MS = 100`）。这样不会把超时之后还在写的输出切掉，也不会被一个永远不关闭的继承句柄挂死。
8. signal 杀掉、没有退出码时，用 `128 + 信号编号`。既没有退出码也没有信号就用 `1`（`bash.ts:174-177`）。然后如果已经超时，抛 `ShellTimeoutError`，消息是 `timeout:<秒数>`。shell 自己在截止时间前退出过，消息里再带上它的退出码和经过的秒数（保留一位小数）。
9. 工具层把 `"aborted"` 收成带已有输出的 `Command aborted`，把 `timeout:` 收成 `Command timed out after ...`（`bash.ts:399-414`）。这两种都是 `execute` 抛错，agent-core 把它变成错误的 tool result。非零退出码不抛：返回 `isError: true`，同时仍带 `structuredContent`（`bash.ts:434-440`）。`exitCode === null` 才抛 `"Command terminated without an exit code"`。

流式更新最多每 100ms 一次（`renderers/bash.ts:19` 的 `BASH_UPDATE_THROTTLE_MS`）。`finish` 之后模型文本是尾部截断，超限就写临时文件，路径放进 `details.fullOutputPath` 和模型看见的那句说明。`structuredContent.output` 再读一次，上限 1MiB；更长就留头尾各一半，中间写 `[... N bytes omitted ...]`（`output-accumulator.ts:149-172`）。codemode 拿到的是这份，模型拿到的是 50KB 尾部。

PowerShell 套同一执行器。命令前加一行把输出编码设成 UTF-8。Windows PowerShell 5.1 在命令不以反引号结尾时，再追加一段脚本：原生程序的 stderr 被包装成错误记录、但 `LASTEXITCODE` 为 0 时，仍然 `exit 0`（`powershell.ts:17-25`、`41-55`）。

用户敲的 `!` / `!!` 和 RPC 的 `bash` 命令走 `user_bash`，不走模型工具的 `execute`。交互模式在 `handleBashCommand` 里发事件（`interactive-mode.ts:7178-7191`）。RPC 在命令分支里发同样的事件，默认 `excludeFromContext: false`（`rpc-mode.ts:582-602`）。handler 返回 `{ result }` 就直接记录，不再启动本地 shell。返回 `{ operations }` 就把这份操作交给 `session.executeBash`。RPC 还会把命令 `id` 传进去，于是每个输出块成为带同一 `id` 的 `bash_execution_update`。`!!` 把 `excludeFromContext` 设为 true，`convertToLlm` 会丢掉这条 `bashExecution`（深挖二）。`emitUserBash` 抛错时，交互模式直接 return，不退回本地执行（`interactive-mode.ts:7190-7192`）。RPC 把这个异常收成该命令的 `success: false`。

`grep` 和 `find` 的取消是 `child.kill()`，不是进程树。`rg` 的参数固定带 `--no-config --json --line-number --color=never --hidden`，避免用户的 `RIPGREP_CONFIG_PATH` 改变工具契约（`grep.ts:160-173`）。退出码 1 是没有匹配，不是失败。`find` 在 git 仓库里用 fd 的默认 gitignore，仓库外加 `--no-require-git`（`find.ts:188-202`）。Windows 上带 `/` 的模式不走 `fd --full-path`（老版本和新版本行为相反），改由 minimatch 过滤 fd 列出的全部路径（`find.ts:219-231`）。

`read` 对整数 `offset` 和非负整数 `limit` 走流，只把将要展示的行留在内存里（`read.ts:121-126`、`141-144`）。分数、负数 `limit` 退回整文件再 `slice`，这样 `limit: -1` 仍表示去掉最后一行。abort 时流式路径抛 `"Operation aborted"`。第一行超过 50KB 时，模型看到的是一条让它改用 `sed | head -c` 的说明，文件内容本身不进上下文（`read.ts:317-320`）。

#### 扩展怎么加载

CLI 路径在 `main` 里先解析，再交给 `DefaultResourceLoader`。顺序是：

1. 若需要问信任，先 `setProjectTrusted(false)`，只加载用户、全局和临时 CLI 扩展，并且去掉所有 `builtin:` 路径（`resource-loader.ts:533-538`、`719-723`）。内联工厂（不是 `builtin` 的 `extensionFactories`）参加这一遍，所以它们可以处理 `project_trust`。内置扩展不参加。
2. `emitProjectTrustEvent`：第一个返回 `"yes"` 或 `"no"` 的 handler 定案（`runner.ts:307-317`）。都没有，就按深挖二的 trust store 和 `defaultProjectTrust`。
3. 按最终信任状态 `settingsManager.reload()`，再解析包和设置里的扩展。路径合并是 CLI 临时路径在前，设置里的路径在后；同一路径只留第一次（`resource-loader.ts:609-610`、`1056-1068`）。`builtin:<name>` 由包管理器追加，除非设置里写了 `-builtin:<name>`，或 CLI 传了 `--no-mcp`（它只禁用 `mcp`，`main.ts:846`）。`--no-extensions` 时只留 CLI 显式 `-e` 的那些。
4. 信任前已经加载成功的文件复用，不二次执行工厂。失败过的路径不再试。剩下的路径，文件用 jiti `import`，`builtin:` 用对应工厂（`loader.ts:571-593`、`resource-loader.ts:759-787`）。工厂抛错则 `discard`：这次登记的工具和 handler 都不要（`loader.ts:635-641`），错误记在 `errors` 里，其它扩展继续。
5. 内联工厂接在路径列表后面（`resource-loader.ts:815-821`）。
6. `omitReplacedExtensions`：非 replaceable 扩展先占住 `tool:`、`command:`、`flag:` 名字。replaceable 扩展如果撞上这些名字，整份从列表里拿掉。内置的会多一条 warning，说明是谁换掉了它（`resource-loader.ts:148-178`）。工厂已经跑过，所以 replaceable 工厂里不要做连接之类的副作用；`types.ts:2111-2113` 写明它只该登记工具、命令、flag 和 handler。
7. 两个都不是 replaceable、却登记了同名工具或 flag：两条都留在列表里，后一条记一条 error（`resource-loader.ts:1282-1314`）。CLI 把任何 `errors` 当成 `"Failed to load extension"`，有 error 就 `process.exit(1)`（`main.ts:861-864`、`976-983`）。真正执行时若两边都还在，`getAllRegisteredTools` 保留先加载的那个（`runner.ts:636-646`）。
8. `AgentSession` 构造时 `new ExtensionRunner`，`bindCore` 把动作桩换成真实现，然后 `_refreshToolRegistry`。内置定义先放入 Map，扩展工具和 `customTools` 按顺序 `set`，所以同名时 SDK 的 `customTools` 盖住扩展，扩展盖住内置（`agent-session.ts:3715-3718`）。`includeAllExtensionTools: true` 会把注册时就该激活的工具加进活动集（`agent-session.ts:554-556`）。
9. 模式调用 `session.bindExtensions`。这里才 `emit({ type: "session_start" })`（`agent-session.ts:3434`）。MCP 扩展在这个事件里连接服务器。加载期调用 `sendMessage` 仍然会抛；`session_start` 里调用是合法的。

发现目录的规则在 `discoverExtensionsInDir`（`loader.ts:792-835`）：只扫一层。`*.ts` / `*.js` 直接加载；子目录要有 `index.ts`、`index.js`，或 `package.json` 的 `pi.extensions`。`discoverAndLoadExtensions` 的顺序是项目 `.pi/extensions`、然后 `agentDir/extensions`、然后显式路径（`loader.ts:861-885`）。资源加载器走的是包管理器解析出的列表，不是每次都调用这个函数；规则相同。

handler 调度用调用当时的 handler 数组快照（`runner.ts:276-277`）。通用 `emit` 里单个 handler 抛错记 `ExtensionError`，继续下一个（`runner.ts:1107-1127`）。`session_before_*` 的 `cancel: true` 立刻返回。例外：`emitToolCall` 没有 try/catch，handler 抛错会冒泡（`runner.ts:1256-1273`）。`emitUserBash` 记下错误之后重新抛出，调用方必须失败关闭，不能退回本地 shell（`runner.ts:1284-1299`）。

`input` 的 `handled` 结束整条链。`transform` 把新文本交给下一个 handler。都没改就返回 `{ action: "continue" }`（`runner.ts:1531-1570`）。这发生在斜杠模板展开之前，见深挖二。扩展命令本身更早，不进这个事件。

内置斜杠命令表在 `slash-commands.ts:19-44`，名字包括 `settings`、`model`、`tree`、`compact`、`reload`、`quit` 等 25 个。它们由交互模式实现，不是 `registerCommand`。扩展命令和这张表重名时，扩展命令走 `AgentSession.prompt` 的那条提前路径。

#### main 怎么选模式

`cli.ts` 只有两行：`setupCli()`，然后 `main(process.argv.slice(2))`。

```ts
// packages/coding-agent/src/main.ts:115-126
function resolveAppMode(parsed: Args, stdinIsTTY: boolean, stdoutIsTTY: boolean): AppMode {
	if (parsed.mode === "rpc") {
		return "rpc";
	}
	if (parsed.mode === "json") {
		return "json";
	}
	if (parsed.print || !stdinIsTTY || !stdoutIsTTY) {
		return "print";
	}
	return "interactive";
}
```

之后还有一次改写：模式不是 rpc 时先读管道 stdin；如果这时仍是 interactive，但管道里有内容，改成 print（`main.ts:955-961`）。两边都是 TTY、没有 `--print`、没有 `--mode`，才停留在 interactive。

```mermaid
flowchart TD
  start[resolveAppMode] --> rpc{mode 是 rpc}
  rpc -->|是| rpcMode[rpc]
  rpc -->|否| json{mode 是 json}
  json -->|是| jsonMode[json]
  json -->|否| forced{print 或 stdin 或 stdout 不是 TTY}
  forced -->|是| printMode[print]
  forced -->|否| interactive[interactive]
  interactive --> piped{管道里读到了内容}
  piped -->|是| printMode
  piped -->|否| stay[保持 interactive]
```

分发在会话和信任都准备好之后（`main.ts:1008-1058`）：

- `rpc`：`runRpcMode(runtime)`。stdout 已被接管。后台刷新模型目录，15 秒超时。
- `interactive`：`new InteractiveMode(...).run()`。`bindExtensions` 的 `mode` 是 `"tui"`，并传入 TUI 的 UI 上下文（`interactive-mode.ts:2098-2102`）。
- 其余：`runPrintMode`。`toPrintOutputMode` 把 `json` 收成 `"json"`，其它收成 `"text"`（`main.ts:128-129`）。扩展模式分别是 `"json"` 和 `"print"`，没有 UI 上下文。

非交互模式一进来就 `takeOverStdout`，除非这次只是 `--help` 或 `--list-models`（`main.ts:702-706`）。接管之后 `process.stdout.write` 实际写到 stderr，协议和最终文本走 `writeRawStdout`（`output-guard.ts:45-70`）。写满管道时对 `ENOBUFS` / `EAGAIN` / `EWOULDBLOCK` 每 10ms 重试。这条原始写失败会 `process.exit(1)`（`output-guard.ts:85-92`）。JSON 和 RPC 还在 agent 的每个事件上 `await waitForRawStdoutBackpressure()`，所以客户端不读 stdout 时，循环会停在背压上，而不是把记录丢掉（`print-mode.ts:120-125`、`rpc-mode.ts:368-370`）。

text 模式不写事件。全部 prompt 结束后，取最后一条 assistant：`error` 或 `aborted` 把 `errorMessage` 打到 stderr 并返回 1；否则把文本块写到真正的 stdout。`stopReason === "length"` 也返回 1，并在 stderr 说明被截断（`print-mode.ts:146-166`）。json 模式把每个 `AgentSessionEvent` 过 `toJsonEvent` 再写一行。

RPC 的 `prompt` 在 preflight 成功后就回 `success: true`，不等模型跑完（`rpc-mode.ts:409-419` 附近的注释）。客户端要继续读事件，直到 `agent_settled`。`ctx.shutdown()` 在空闲且没有正在处理的命令时退出；否则等到当前命令结束或下一次 `agent_settled`。第一次 SIGTERM（非 Windows 还有 SIGHUP）开始清理并杀掉已跟踪的脱离子进程；清理过程中再来一次信号才立刻 `exit`。SIGHUP 的退出码是 129，SIGTERM 是 143（`rpc-mode.ts:373-394`、`print-mode.ts:54-72`）。关掉 stdin 也会要求有序退出。

`get_state` 的 `data` 是 `RpcSessionState`：`model?`、`thinkingLevel`、`isStreaming`、`isCompacting`、两个队列模式、`sessionFile?`、`sessionId`、`sessionName?`、`autoCompactionEnabled`、`messageCount`、`pendingMessageCount`（`rpc-types.ts:96-109`）。坏 JSON 的处理是：

```ts
// packages/coding-agent/src/modes/rpc/rpc-mode.ts:768-778
	const handleInputLine = async (line: string) => {
		let parsed: unknown;
		try {
			parsed = JSON.parse(line);
		} catch (parseError: unknown) {
			output(
				error(
					undefined,
					"parse",
					`Failed to parse command: ${parseError instanceof Error ? parseError.message : String(parseError)}`,
				),
			);
```

`before_agent_start` 把每个 handler 返回的 `message` 按顺序收进数组，后一个 handler 能看见已经改过的 `systemPrompt`。返回 `systemPrompt` 会把 `forceSystemPrompt` 设成这整段字符串，而不是打一个分段补丁（`runner.ts:1450-1468`）。`before_provider_headers` 不看返回值，多个 handler 依次改同一份 header 对象（`runner.ts:1406-1431`）。`before_provider_request` 才用返回值替换 payload，下一个 handler 看到的是替换后的值（`runner.ts:1375-1403`）。

#### SDK 注入之后实际接上什么

`createAgentSession` 在选项落定后做这些连接，调用方不用再做：

1. 有历史时，从 `model_change` 恢复模型。恢复失败就留下 `modelFallbackMessage`，再找一个能用的模型（`sdk.ts:223-250`）。
2. `tools` 先过 `getToolListError`。纯修饰符列表走 `applyToolModifiers`；`noTools: "all"` 时修饰符加在空集上。普通列表就是白名单。`excludeTools` 用 `createToolNameMatcher`：没有 `*` 的是精确名，有 `*` 的是整段匹配的正则（`mcp-servers.ts:21-33`）。
3. `convertToLlm` 外包一层。`blockImages` 设置打开时，图片块换成文本 `"Image reading is disabled."`（`sdk.ts:296-331`）。
4. `Agent` 的 `transformContext` 转到 `runner.emitContext`。`before_provider_headers`、`before_provider_request`、`after_provider_response`、`provider_stream_event` 只有真的有 handler 才调用。请求的 `timeoutMs`、重试和 `identity` 来自设置，每次请求重读（`sdk.ts:340-357`）。
5. 新会话立刻追加 `model_change` 和 `thinking_level_change`。旧会话缺 thinking 条目时补一条。这些是会话文件里的条目，不是只活在内存里的选项。
6. `new AgentSession({ ... initialActiveToolNames, customTools, allowedToolNames, excludedToolNames })`。扩展要到调用方 `bindExtensions` 才收到 `session_start`。只 `createAgentSession` 而不 `bind`，工具已经在注册表里，MCP 和依赖 `session_start` 的扩展还没启动。CLI 的三个模式都会 bind。SDK 示例要自己 bind，文档 `docs/sdk.md` 对 codemode / MCP 写了这一点。

`sessionManager: SessionManager.inMemory()` 时不产生会话文件，树的语义仍在。换 cwd 或换会话文件要用 `AgentSessionRuntime` 的 `newSession` / `switchSession` / `fork`，换完之后旧的 `subscribe` 还指着旧会话。

### 设计要点与不变量

1. 模型输出和结构化输出是两套上限。模型侧 bash 是 2000 行或 50KB 的尾部，加临时文件路径。`structuredContent.output` 最多 1MiB，头尾各留一半。把结构化结果原样塞回模型，会绕过 50KB 帽。保证点在 `bash.ts:424-432` 和 `output-accumulator.ts:149-172`。
2. 截断不切行，除了尾部那一个「单行超限」例外。`read` 遇到超限的第一行时给出 `sed` 提示，不把半行当文件内容。破坏它会让模型把半个 UTF-8 序列当成源码。
3. edit 的全部替换对着同一份原文，并且模糊空间里必须唯一。精确 `indexOf` 只找到一处不够：`countOccurrences` 仍按模糊文本计数。两处只差行尾空格或弯引号时，调用失败，文件不动。
4. 写盘前先算 diff。diff 抛错不会留下已经写了一半的文件。abort 发生在 `writeFile` 成功之后则不会回滚。
5. 同文件的 edit/write 在队列里串行，abort 不能提前放锁。监听器里 reject 会让下一个写和这个还在飞的写重叠。
6. bash 没有默认超时。不传 `timeout` 的命令可以一直占着轮次，直到用户 abort 或进程自己退出。超时和 abort 都走进程树杀死，然后仍然把已经读到的输出放进错误文本。
7. 扩展工厂要么整份提交，要么整份丢弃。抛错后那次 `registerTool` 不会留在列表里。replaceable 内置扩展在撞名后整份移除，不是只卸掉撞上的那个工具。
8. 同名工具的执行体：内置被扩展盖住，扩展被 `customTools` 盖住。两个普通扩展撞名在 CLI 里直接退出；若调用方忽略 `errors` 继续跑，先生效的是先加载的那个。
9. 加载期不能 `sendMessage`。`session_start` 时可以。`builtin:*` 扩展看不到 `project_trust`。
10. 非交互模式的 stdout 只留给协议或最终文本。扩展里的 `console.log` 在接管之后去 stderr。客户端把 stdout 当日志解析会把两条流混在一起；反过来，不读 stdout 会把进程堵在背压上。
11. `tool_call` 的 `block: true` 短路，并且这个 emit 不吞异常。权限扩展抛错会让整次工具调用失败，而不是悄悄执行。`user_bash` 更严：非法返回值或抛错都不会退回本地 shell。

### 边界情况与坑

- `sdk.ts:172-174` 的示例写了 `continueSession: true`。`CreateAgentSessionOptions` 没有这个字段。要接着旧会话，传入已经 `open` 的 `SessionManager`。
- `grep` 的 `GrepOperations.readFile` 标了 `@deprecated`，执行路径不再读匹配文件，上下文行来自 `rg` 的 `context` 事件（`grep.ts:61-63`、`168`）。远程搜索要换掉整个 `execute`。
- `find` 的 `limit: 0` 和 `ls` 的 `limit: 0` 都会被抬到 1。fd 把 `--max-results 0` 当成无限制（`find.ts:112-113`、`ls.ts:83-84`）。实现多取一条，用来区分「正好 N 条」和「还有更多」。
- `read` 的 `offset` 越过文件末尾会抛错，而不是返回空。流式读取在打开时记下普通文件的 size，读取过程中追加的字节不算进去；size 为 0 的文件（例如 `/proc`）读到 EOF（`read.ts:71-83`）。
- edit 的模糊匹配会改写被碰到的整行。那一行上模型没写进 `oldText` 的行尾空格，会按模糊文本的样子写回。没碰到的行不变。
- 文件只有 LF 时，单独的 CR 不当成行尾。整份都没有 LF 时，CR 才是经典 Mac 行尾（`edit-diff.ts:59-67`）。
- bash 超时消息以 `timeout:` 开头。自定义 `BashOperations` 若要被工具认成超时，要抛同样前缀的 `Error`。想带上「shell 先退出了」那句，必须抛 `ShellTimeoutError`，而它没有被导出；普通 `Error` 只有秒数。
- `emitToolCall` 不捕获异常，和旁边的 `emit` 不一样。`tool_call` handler 里抛错不会变成 `extension_error` 之后继续执行工具，它会失败这次调用。
- 扩展之间的 `pi.events` 吞掉 handler 异常。拿它做可靠通知会丢错误。
- `registerFlag` 的默认值只在 `flagValues` 还没有这个名字时写入。后加载的扩展盖不住先写入的值（`loader.ts:351-357`）。
- MCP 的 `exposure` 默认是 `codemode`（`mcp-servers.ts:73-74`）。`timeout` 默认 60 秒，服务器的 progress 通知会重置它。名字 `mcp__...` 或以三个资源工具名之一开头的，才被当成 MCP 工具（`mcp-servers.ts:36-49`）。白名单里没有任何 `mcp__` 前缀时，MCP 工具仍注册着，只是不因此被这条白名单激活；写了 `mcp__` 之后，只有匹配的 MCP 工具留下。空列表和 `noTools: "all"` 会把 MCP 也关掉（`sdk.ts:72-81`）。
- text 模式的退出码看的是最后一条消息。前面的工具失败、只要最后一条 assistant 是正常文本，进程仍是 0。`length` 才额外变成 1。
- 交互模式的 `hasUI: true` 出现在快捷键用的那份手写上下文里（`interactive-mode.ts:2386-2389`）。事件和工具用的是 `bindExtensions` 传进去的 `uiContext`，`hasUI` 由 runner 根据它是不是 no-op 算出来。两处要一起看，不要只改其中一份。

### 测试

工具行为集中在 `packages/coding-agent/test/tools.test.ts`：`read`、`write`、`edit`、`bash`、`grep`、`find`、`ls` 各一组，用临时目录和可替换的 `operations`，不依赖模型。模糊匹配和 CRLF 另有 `describe("edit tool fuzzy matching")` 与 `describe("edit tool CRLF handling")`。PowerShell 的退出码后缀在 `test/powershell-tool.test.ts`。

扩展加载的失败路径在 `test/suite/regressions/`，例如 `8423-extension-factory-failure.test.ts`（工厂抛错不留下半截登记）和 `8092-extension-realpath-jiti.test.ts`（加载前先 realpath）。`user_bash` 失败必须关闭的用例在 `9068-user-bash-fail-closed.test.ts`。这些测试用 faux provider 或直接调用工厂，不打真实模型 API。

仓库里如果没有 `node_modules`，不要为了这一章去 `npm install`。读断言即可。有依赖时可以对单个文件跑 `npx vitest run test/tools.test.ts`。

### 动手练习

1. 在一个临时 git 仓库里放 3 行文件，用 `createEditTool(cwd)` 直接调用 `execute`，`edits` 里给两段互相重叠的 `oldText`。预期抛出 `edits[i] and edits[j] overlap`，文件字节不变。再把两段合成一段，预期写盘成功，`details.patch` 是 unified diff。
2. 把同一文件的某一行改成 60KB 不换行。用 `createReadTool` 读它。预期文本以 `[Line 1 is` 开头，并提到 `sed -n '1p'`，`details.truncation.firstLineExceedsLimit` 为 true。
3. `createBashTool` 执行 `sleep 30`，`timeout: 1`。预期大约 1 秒后抛错，消息含 `Command timed out after 1 seconds`。再执行 `sleep 30` 不设超时，在 200ms 后 abort 传入的 `AbortSignal`。预期消息含 `Command aborted`，进程组里不应留下 `sleep`。
4. 把下面的扩展存成 `~/.pi/agent/extensions/stamp.ts`，在一个信任过的空目录运行 `pi`。这是按 `ExtensionAPI` 和 `registerTool` 的真实签名写的最小扩展：一个 `direct` 工具，外加一个会短路的 `tool_call`。

```ts
import { Type } from "@earendil-works/pi-ai";
import type { ExtensionAPI } from "@earendil-works/pi-coding-agent";

export default function (pi: ExtensionAPI) {
	pi.registerTool({
		name: "stamp",
		label: "stamp",
		description: "Return the session working directory and an optional note.",
		promptSnippet: "Echo cwd",
		parameters: Type.Object({
			note: Type.Optional(Type.String({ description: "Short note to append" })),
		}),
		async execute(_toolCallId, params, _signal, _onUpdate, ctx) {
			const note = params.note ? `: ${params.note}` : "";
			return {
				content: [{ type: "text", text: `${ctx.cwd}${note}` }],
				details: { cwd: ctx.cwd },
			};
		},
	});

	pi.on("tool_call", (event) => {
		if (event.toolName !== "bash") return;
		if (event.input.command.includes("blocked-marker")) {
			return { block: true, reason: "blocked-marker is refused" };
		}
	});
}
```

预期：启动不报加载错误；活动工具里有 `stamp`（默认 `direct` 会在注册时激活）。让模型调用 `stamp`，结果文本是当前 cwd。让模型跑 `echo blocked-marker`，工具结果是拒绝原因，没有 shell 输出。测完删掉这个文件。

5. `pi --mode json -p "say hi"` 把 stdout 重定向到文件。第一行是 `type: "session"`。之后有 `agent_start`，最后有 `agent_settled`。`message_update` 里没有 `partial` 字段。stderr 上可以有诊断，stdout 上不应有。再跑 `pi --mode rpc`，写入一行 `{"id":"1","type":"get_state"}\n`。应答的 `command` 是 `get_state`，`success` 为 true，`data.sessionId` 是字符串。
6. 用 `createAgentSession({ sessionManager: SessionManager.inMemory(), tools: ["read"] })`。`session.getActiveToolNames()` 只有 `read`。不传 `tools` 时是 `read`、`bash`、`edit`、`write`，注册表里仍能查到 `grep` 的定义，只是不在活动集。测完 `session.dispose()`。

### 自检问题

1. `createCodingTools` 返回 powershell 吗？
<details><summary>答案</summary>
不返回。它是 `read`、`bash`、`edit`、`write`。`powershell` 只在 `createAllTools` / `createAllToolDefinitions` 里，而会话注册表用的是后者。默认活动集也不含它。见 `index.ts:195-201` 和 `settings-manager.ts:85`。</details>

2. edit 找到了唯一的精确匹配，还会因为「不唯一」失败吗？
<details><summary>答案</summary>
会。`countOccurrences` 始终在模糊归一化之后的文本上计数。两处只有行尾空白、弯引号或破折号不同时，精确 `indexOf` 只命中一处，计数仍可能大于 1，于是抛出 duplicate，文件不写。见 `edit-diff.ts:290-294` 和 `371-374`。</details>

3. bash 不传 `timeout` 时，默认几秒杀掉？
<details><summary>答案</summary>
没有默认超时。`timeout === undefined` 时 `resolveTimeoutMs` 返回 undefined，不会 `setTimeout`。只有非法数值，或超过 `2147483647` 毫秒，才会在 spawn 前抛错。见 `bash.ts:26-36` 和 `151-159`。</details>

4. 模型看见的 bash 输出和 `structuredContent.output` 哪一份更长？
<details><summary>答案</summary>
结构化那份。模型文本是 `truncateTail` 的 2000 行或 50KB。`structuredContent.output` 读临时文件或原始缓冲，上限 1MiB，超出则头尾各约一半。见 `bash.ts:22-23` 和 `424-432`。</details>

5. 扩展工厂里调用 `pi.sendMessage` 会怎样？
<details><summary>答案</summary>
抛 `"Extension runtime not initialized..."`。加载期只有登记方法和 provider / virtual model 的排队是安全的。`sendMessage` 要等 `bindCore` 之后，例如 `session_start`。工厂若抛错，这次登记整份丢弃。见 `loader.ts:164-188` 和 `635-641`。</details>

6. 为什么内置 `mcp` 扩展处理不了 `project_trust`？
<details><summary>答案</summary>
它是 `builtin: true`，资源路径是 `builtin:mcp`。信任前的那一遍加载会滤掉所有 `builtin:` 路径。信任定案之后它才进最终列表。能决定信任的是用户扩展、CLI `-e` 和普通内联工厂。见 `resource-loader.ts:719-723` 和 `types.ts:2115-2122`。</details>

7. 两个扩展都 `registerTool("stamp")`，CLI 怎么处理？
<details><summary>答案</summary>
若都不是 replaceable，后加载的那个在 `errors` 里记一条冲突，`main` 把扩展错误当成致命错误并退出。若其中一个是 replaceable（例如内置 codemode），撞上同名工具、命令或 flag 时，整份 replaceable 扩展被拿掉，另一个留下。见 `resource-loader.ts:148-178` 和 `1289-1300`。</details>

8. `pi --mode json` 和 `pi -p` 是两个 runner 吗？
<details><summary>答案</summary>
不是。两者都进 `runPrintMode`。json 的 `mode` 是 `"json"`，会写会话头和 `toJsonEvent` 行；`-p` 在 TTY 判断之后是 `"text"`，只写最后一条 assistant 的文本。`resolveAppMode` 里 json 是单独的 app mode，分发时被 `toPrintOutputMode` 收进去。见 `main.ts:115-129` 和 `1045-1051`。</details>

9. RPC 的 `prompt` 响应成功，是不是模型已经答完了？
<details><summary>答案</summary>
不是。响应表示 prompt 被接受、排队或被扩展处理。`data.disposition` 为 `"started"`、`"queued"` 或 `"handled"`。模型结束要等事件流里的 `agent_settled`。`agent_end` 只结束一次底层运行，后面还可能重试或压缩。见 `agent-session.ts:325-326` 和 `docs/rpc.md` 与 `rpc-mode.ts` 里「preflight 成功再响应」的注释。</details>

10. `message_update` 在 RPC 里为什么比 `session.subscribe` 拿到的小？
<details><summary>答案</summary>
`toJsonEvent` 删掉了 assistant 的累积快照和 delta 上的 `partial`，避免每块输出都重复整段消息。`toolcall_start` 补了 `id` 和 `toolName`。`message_end.message` 仍是完整的最终消息。SDK 进程内订阅拿到的是没剥过的 `AgentSessionEvent`。见 `json-event.ts:40-60`。</details>

11. `tool_call` handler 抛错，工具还会执行吗？
<details><summary>答案</summary>
不会。`emitToolCall` 没有 try/catch，异常冒泡到工具执行，变成失败结果，而不是记一条 `extension_error` 后继续。旁边的通用 `emit` 才会吞掉异常并继续下一个 handler。见 `runner.ts:1107-1127` 对比 `1256-1273`。</details>

12. stdout 被接管之后，扩展 `console.log` 写到哪？
<details><summary>答案</summary>
写到 stderr。`takeOverStdout` 把 `process.stdout.write` 换成原来的 stderr 写入。JSONL 和 text 模式的最终回答走 `writeRawStdout`，那才是原来的 stdout。非交互模式在选出模式后立刻接管，`--help` 除外。见 `output-guard.ts:45-70` 和 `main.ts:702-706`。</details>
