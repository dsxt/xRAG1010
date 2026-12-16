# pi-agent-core

> 口径：2026-12-16。源码行号按提交 `e8ec20291`（2026-11-10）阅读；对不上就按符号名搜。企业运行时怎么借用这些形状，见 `../06-运行时与Pi对照.md`。
> 文中「优秀设计」在 `00-地图与阅读顺序.md`。公开包版本以各包 `package.json` 的 `1.5.1` 为准。

## 深挖一：pi-agent-core（Agent 与 agent loop）

### 定位

`@earendil-works/pi-agent-core`（`packages/agent`，6 个源文件）只做一件事：拿一份已经存在的 `AgentContext`，反复向 `StreamFn` 要 assistant 消息，执行里面的工具调用，把新消息以事件交出去。

它不管会话文件、压缩、权限、系统提示怎么拼、模型从哪来。这些都在 `coding-agent`。它依赖 `pi-ai`（消息、`validateToolArguments`、`getToolStateChanges`）和 `pi-schema`（工具参数的 `Static<>`）。`coding-agent` 和测试是它的调用方。

两层入口，不要混：

- 低层是 `agentLoop` / `agentLoopContinue` 和 `runAgentLoop` / `runAgentLoopContinue`。调用方传入 context 的副本、config 和 `emit`。循环改的是这份副本。
- 高层是 `Agent`。它持有真正的 transcript、两个队列和 abort controller，把循环事件折进 `state`，再按注册顺序 await 监听器。

### 文件地图

| 文件 | 职责 |
|---|---|
| `packages/agent/src/types.ts` | `StreamFn`、`AgentLoopConfig`、`AgentMessage`、`AgentTool`、`AgentEvent` |
| `packages/agent/src/agent-loop.ts` | 内外循环、工具声明差量、流式响应、工具执行 |
| `packages/agent/src/agent.ts` | 队列、订阅、`prompt` / `continue` / `abort`、事件折进 state |
| `packages/agent/src/stream-fn.ts` | `setDefaultStreamFn` / `getDefaultStreamFn`，没有内置实现 |
| `packages/agent/src/proxy.ts` | `streamProxy`：走自有服务器，本地把 delta 拼回 partial |
| `packages/agent/src/index.ts` | 再导出 |
| `packages/agent/test/agent-loop.test.ts` | 循环、队列、钩子、`terminate`、截断 |
| `packages/agent/test/agent.test.ts` | `Agent` 的队列、`continue`、监听器结算 |

### 核心数据结构

`AgentMessage` 是 pi-ai 的 `Message`，再并上 `CustomAgentMessages`。这个接口默认为空，靠 declaration merging 加角色。`types.ts` 示例里写的模块名是 `@mariozechner/agent`，那是旧名。coding-agent 实际合并的是 `@earendil-works/pi-agent-core`：

```70:77:packages/coding-agent/src/core/messages.ts
declare module "@earendil-works/pi-agent-core" {
	interface CustomAgentMessages {
		bashExecution: BashExecutionMessage;
		custom: CustomMessage;
		branchSummary: BranchSummaryMessage;
		compactionSummary: CompactionSummaryMessage;
	}
}
```

这些自定义角色只活在 transcript 里。发给模型之前必须被 `convertToLlm` 变成 `system` / `user` / `assistant` / `toolResult`，或者滤掉。默认实现只做过滤，见 `packages/agent/src/agent.ts:39-47`。

`AgentContext` 只有两块运行时数据，都不落盘：`messages` 是本轮可见 transcript，`tools` 是当前能执行的工具。模型看见的工具列表不是这个数组，而是 transcript 里 system 消息上的 `toolsAdded` / `toolsRemoved` 折出来的结果。

`AgentToolResult` 里要分清三件事。`content` 才是模型看见的。`details` 给 UI 和日志。`structuredContent` 给程序调用方，不进模型上下文；`outputSchema` 描述它的形状。`terminate` 只是提前结束的投票，一张票不够。`usage` 是工具自己的用量，不计入主上下文。

`AgentTool.replay` 取值 `"never" | "safe"`，注释写的是「持久化意图已在、结果未知时的恢复策略」。agent-core 自己不解释这个字段，Durable 才用。

`AgentState.systemPrompt` 是只读的，从 transcript 的 system 消息回放出来（`getCurrentSystemPrompt`）。改提示不能赋值，要追加一条带 `content` 或 `sections` 的 system 消息。`initialState.systemPrompt` 只会在 `messages` 还没有以 system 开头时，变成第一条 system 消息（`agent.ts:86-87`）。

### 关键流程

#### 一次 `prompt()` 的外壳

`prompt` 在已有 `activeRun` 时直接抛错，文案要求改用 `steer()` 或 `followUp()`（`agent.ts:383-386`）。`steer` 和 `followUp` 不看 `activeRun`，任何时候都能入队。

`runWithLifecycle` 建一个 `AbortController`，把 `isStreaming` 设为 true，然后跑 executor。executor 抛出的异常不会冒泡给 `prompt()` 的调用方：`handleRunFailure` 造一条 `stopReason` 为 `error` 或 `aborted`、`content` 为空文本的 assistant 消息，补发 `message_start`、`message_end`、`turn_end`、`agent_end`（`agent.ts:542-557`）。这条路径没有 `turn_start`。

`finally` 里 `finishRun` 清掉 `isStreaming`、`streamingMessage`、`pendingToolCalls`，resolve `waitForIdle`，再把 `activeRun` 置空。`agent_end` 发出去之后，监听器还在 `processEvents` 里被 await；`waitForIdle()` 要等这些监听器结束才 resolve。这是 README 的 Event Flow 和 `agent.ts:354-360`、`568-573` 共同保证的。

`processEvents` 是 Agent 状态的唯一写入点。循环拿到的是 `messages.slice()` 和 `tools.slice()`（`agent.ts:469-473`），两边数组不共享。`message_end` 把消息推进 Agent 的数组；`message_start` 只更新 `streamingMessage`，不入库。所以钩子若在 `message_end` 之前抛错，Agent transcript 里不会留下半条 assistant，只会多出 `handleRunFailure` 那条。

#### 循环：先 steer，后 follow-up

`runLoop`（`agent-loop.ts:172`）外面一层等「本来要停了」的 follow-up，里面一层消化工具调用和 steering。

1. 进入时先 `getSteeringMessages()` 一次。用户可能在上一轮结束后、这次 `prompt` 开始前就 `steer` 过。
2. 内层：若上一轮已经完成，先 `prepareNextTurn`，再在 `pendingMessages` 仍为空时补一次 steering。注释写明只在上次轮询为空时才补，否则 `one-at-a-time` 会在同一轮送出两条（`agent-loop.ts:210-215`）。然后发 `turn_start`。第一轮没有 `lastCompletedTurn`，不走这里；`turn_start` 已由 `runAgentLoop` 在循环外发出。
3. `declareToolChanges` 改写待插入消息，逐条 `message_start` / `message_end`，推进 context 和 `newMessages`。
4. `prepareRequest`。它不轮询队列。在它运行期间进来的 steering 要等到步骤 2 或步骤 7。
5. `streamAssistantResponse`。`stopReason` 为 `error` 或 `aborted` 时仍调用 `finishTurn`，但丢掉返回值，发 `turn_end` 和 `agent_end` 后 return。这是硬退出，不看队列。
6. 有工具调用就执行。`stopReason === "length"` 时一个都不执行，全部回错误结果，`terminate` 固定为 false，让模型下一轮重发完整参数（`agent-loop.ts:273-278`、`488-512`）。
7. `finishTurn`，然后 `turn_end`。返回 `{ action: "end" }` 就 `agent_end` 并 return，不再轮询。`{ action: "continue" }` 先记到 `explicitContinuation`。接着轮询 steering。若还有工具后续或 steering，这个标记被清掉，因为下一轮请求已经有了，不需要额外的空转。
8. 内层退出后才 `getFollowUpMessages()`。有则塞进 `pendingMessages`，`continue` 外层。没有，且 `explicitContinuation` 仍为真，就再空转一轮（上下文不变，再要一次模型）。然后清标记，避免无条件 `continue` 以外的死循环；若 `finishTurn` 每次都返回 `continue`，下一轮还会再置上，循环不会停。README 把这件事写明了。

`QueueMode` 在 `PendingMessageQueue`（`agent.ts:149-180`）。`"all"` 一次取光，`"one-at-a-time"` 只取最老的一条。两个队列默认都是 `"one-at-a-time"`（`agent.ts:255-256`）。`peek` 优先 steering，steering 空才看 follow-up。

#### 流式响应与 LLM 边界

`streamAssistantResponse`（`agent-loop.ts:390`）的顺序是固定的：`transformContext`（可无）→ `convertToLlm` → `normalizeContext` → `getApiKey`（没有再用 `config.apiKey`）→ `streamFunction`。`identity` 用 `mergeClientIdentity(DEFAULT_AGENT_IDENTITY, config.identity)` 盖上去。`DEFAULT_AGENT_IDENTITY` 只有 `{ attribution: PI_ATTRIBUTION }`（`agent-loop.ts:41`）。

流事件里，`start` 把 partial 推进 context 并发 `message_start`。文本、thinking、toolcall 的 start/delta/end 替换 context 末尾并发 `message_update`。`done` 和 `error` 都走 `response.result()`，把 partial 换成最终消息，发 `message_end`。流提前结束、没有 `done`/`error` 时，函数末尾仍取 `result()` 并补发 `message_end`（`agent-loop.ts:470-478`）。最终消息会带上 `thinkingLevel: config.reasoning ?? "off"`。

`StreamFn` 的契约在 `types.ts:27-31`：请求失败不能 throw，要放进 `stopReason: "error" | "aborted"` 的 assistant 消息。`transformContext`、`convertToLlm`、`getApiKey`、两个队列函数同样不允许 throw。throw 会跳出低层循环，落到 `Agent.handleRunFailure`，事件序列不再是 README 画的那条。

#### 工具调用

执行模式在 `executeToolCalls`（`agent-loop.ts:518-532`）。全局 `toolExecution === "sequential"`，或者这一批里任意一个工具的 `executionMode === "sequential"`，整批改成顺序执行。默认全局是 `"parallel"`。

单次调用的准备在 `prepareToolCall`（`agent-loop.ts:718`）：

1. 按名字找工具。找不到，立即错误结果 `Tool ${name} not found`。
2. `prepareArguments`，再 `validateToolArguments`。校验抛错变成错误结果，不抛出循环。
3. `beforeToolCall`。`{ block: true }` 用 `reason` 或默认的 `"Tool execution was blocked"`。`terminate: true` 抄到结果上。
4. `beforeToolCall` 返回之后，以及决定放行、真正返回 `prepared` 之前，各看一次 `signal.aborted`。命中就用 `"Operation aborted"`，不再调用 `execute`。钩子自己也要遵守这个 signal，循环不会替它中断。

真正执行在 `executePreparedToolCall`。`onUpdate` 在 `execute` 的 promise 落下后就被丢掉（`acceptingUpdates = false`），已发出的 update 会先 `Promise.all` 再返回。`execute` 抛错同样变成错误结果。`durationMs` 用 `performance.now()`，四舍五入到毫秒；没跑到 `execute` 的调用没有这个字段。

`afterToolCall` 按字段替换，不深合并。只给了 `content` 却没给 `structuredContent` 时，结构化结果被删掉，因为两者可能已经对不上（`agent-loop.ts:894-905`）。钩子自己抛错会把整份结果换成错误文本。

`runToolCall`（`agent-loop.ts:821`）走同一套准备、执行、收尾，但不发事件、不写消息。嵌套工具调用应走它，权限钩子才会作用到内层。

并行批的事件顺序：先按源顺序逐个 `tool_execution_start` 并准备；能跑的放进并发数组；每个完成后立刻 `tool_execution_end`（完成序）；`Promise.all` 保住源顺序后，再按源顺序发 toolResult 的 `message_start` / `message_end`。顺序批则是每个调用 start、end、message 走完才下一个。

`shouldTerminateToolBatch` 要求本批每一个已收尾结果的 `terminate === true`，且至少有一个（`agent-loop.ts:700-701`）。混进一个普通结果，循环继续。

`content` 为空时写成 `[]`，避免 JS 扩展漏字段把 `null` 写进会话（`agent-loop.ts:945-947`）。

#### `continue()` 的三条路

`agent.ts:393-419`：

- 没有消息，或全都是 system：抛 `"No messages to continue from"`。队列不动。
- 最后一条不是 assistant：`runAgentLoopContinue`。启动时会轮询 steering，follow-up 要等到内层自然退出。
- 最后一条是 assistant：不能直接续。先 `drain` 一批 steering，作为新 prompt 跑，并且 `skipInitialSteeringPoll`。已经取出的那批是 prompt 本身，不在队列里；这个开关挡住的是循环入口那一次 `getSteeringMessages`，否则 `one-at-a-time` 下还排着的下一条会立刻跟进来。没有 steering 再取一批 follow-up，当作新 prompt。两队都空才抛 `"Cannot continue from message role: assistant"`。

低层 `agentLoopContinue` 自己也拒绝空 context 和 assistant 结尾（`agent-loop.ts:86-92`）。`Agent.continue` 先拦住，所以正常走 `Agent` 时看不到这两句，直接调 `agentLoopContinue` 才看得到。

#### 工具声明差量

`declareToolChanges`（`agent-loop.ts:342`）在每次把待插入消息写进 context 之前运行，包括 `runAgentLoop` 的初始 prompt。

它在待插入消息里从后往前找最后一条 system。找到了，就把这条的 `toolsAdded` / `toolsRemoved` 当成调用方意图，先抹掉再跟「已提交 transcript + 其余待插入消息」比较，用 `getToolStateChanges` 换成相对 `context.tools` 的差量。没找到且确实有变化，就新造一条 `content: ""` 的 system，插在第一条非 system 消息之前；全是 system 时追加到末尾。没有变化且原消息也没写工具字段时，原数组原样返回，连对象都不换。

回放不变量写在函数注释里：把这些差量再跑一遍，得到的工具集应正好等于当时的 `context.tools`。

#### `proxy.ts`

`streamProxy` 是一个 `StreamFn`：POST 到 `proxyUrl`，服务器为了省带宽剥掉事件里的 `partial`，客户端用 `ToolCallArgumentsStream` 把 text/thinking/toolcall 重新积成 `AssistantMessage`。`done` 的 `reason` 只能是 `stop | length | toolUse`，`error` 只能是 `aborted | error`（`proxy.ts:22-45`）。`Agent` 不依赖它。要走代理时，把它当作构造参数里的 `streamFn`。

### 设计要点与不变量

1. 循环不碰 `Agent` 的数组。破坏它（把 `state.messages` 直接传进 `runAgentLoop`）会让 `message_end` 再 push 一次，transcript 里每条消息出现两遍。
2. 模型只在 `streamAssistantResponse` 里见到 `convertToLlm` 的输出。`context.systemPrompt` 和 `context.tools` 不传给 `StreamFn`，`types.ts:23-25` 写明系统提示和工具声明都在 transcript 的 system 消息上。
3. `error` / `aborted` 结束本轮运行，不读 `finishTurn` 的决定，不排空队列。队列里的消息还在，下次 `prompt` 或 `continue` 才会被取走。
4. `terminate` 是全批与，不是或。只给一个工具标 `terminate` 不会停。
5. 并行时 `tool_execution_end` 是完成序，toolResult 消息是源序。UI 若按事件到达顺序插 DOM，会和最后落盘的顺序不一致。
6. 监听器按 `subscribe` 的注册顺序 await，抛错会卡住后续监听器和 `waitForIdle`。`agent_end` 之后循环不再发事件，但 run 还没结束。
7. `reset()` 在 `activeRun` 存在时抛错。它只留当前回放出来的那一条 system 基线，并清空两个队列（`agent.ts:363-376`）。

### 边界情况与坑

- `types.ts:357` 的 declaration merging 示例模块名是 `@mariozechner/agent`。按它写，自定义角色不会进 `AgentMessage`。要以 `packages/coding-agent/src/core/messages.ts:70` 为准。
- `stopReason === "length"` 时，流式 JSON 修补可能已经产出能通过 schema 的参数，但内容是截断的。循环故意全部不执行。错误文本要求模型带完整参数重发（`agent-loop.ts:502-504`）。
- 顺序执行中途 abort，`executeToolCallsSequential` 在当前工具收尾后 `break`（`agent-loop.ts:585-587`）。后面的 tool call 没有对应的 toolResult。并行准备阶段 abort 同样丢掉还没入队的调用。下一轮若没有被同一个 signal 立刻打成 `aborted`，provider 会看到对不上的 tool call。
- `beforeToolCall` 看到的 `args` 是校验后的值，但 `tool_execution_start` 里的 `args` 仍是模型原始 `toolCall.arguments`。两者可以不一样，因为中间有 `prepareArguments`。
- `afterToolCall` 只替换 `content` 时会丢掉 `structuredContent`。要保留就必须两个一起返回。
- `finishTurn` 对错误轮也会被调用。里面如果无条件做副作用（记成功、改会话），会把失败记成成功。README 的迁移示例先判断 `stopReason`。
- `prepareNextTurn` 和 `prepareNextTurnWithContext` 同时存在时，Agent 只用带 context 的那个（`agent.ts:497-501`）。
- `getDefaultStreamFn` 在没人调用 `setDefaultStreamFn` 时抛错，不是静默走某个供应商。`packages/coding-agent/src/core/sdk.ts:46` 把 `streamSimple` 装进去。直接 `new Agent({ streamFn })` 则不依赖这个全局量。

### 测试

`packages/agent/test/agent-loop.test.ts` 和 `test/agent.test.ts` 不打真实模型。它们 `setDefaultStreamFn` 成一个立刻结束的假流，用脚本化的 assistant 消息驱动循环，断言事件序列和队列取走了几条。看 `terminate`、`length` 截断、`one-at-a-time` 时，先读这两个文件里的假 `StreamFn`，再对 `runLoop`。仓库当前没有 `node_modules`，先装依赖才能跑 `npx vitest run test/agent-loop.test.ts`。

### 动手练习

1. 在 `shouldTerminateToolBatch` 里临时改成 `some`。用一个 `terminate: true` 和一个普通工具的批次跑 `agent-loop.test.ts` 里相关用例，看本来会继续的轮次停在哪里，然后改回去。
2. 写一个 20 行的脚本：`new Agent({ streamFn, initialState })`，`streamFn` 第一次返回带两个 toolCall 的消息，工具一个 `executionMode: "sequential"`。在 `tool_execution_end` 里打时间戳，确认两个 `execute` 没有重叠。
3. `subscribe` 里对 `agent_end` 延迟 200ms。调用 `prompt` 之后立刻看 `state.isStreaming`，再 `await waitForIdle()`。前者在监听器结束前仍为 true。
4. assistant 结尾时先 `steer` 两条，`steeringMode` 保持默认的 `"one-at-a-time"`，`await continue()`。只应消耗最老的一条 steering。再把 `steeringMode` 设为 `"all"` 试一次，两条一起进入同一次 `prompt`。
5. `convertToLlm` 里故意 `throw`。确认 `prompt()` 本身不抛，transcript 末尾是一条 `stopReason: "error"` 的 assistant，并且没有成对的 `turn_start`。

### 自检问题

1. steering 和 follow-up 各在循环的什么位置被取走？
<details><summary>答案</summary>
steering 在 `runLoop` 入口、`prepareNextTurn` 之后（仅当手头还没有 pending）、以及 `turn_end` 之后且没有 `{ action: "end" }` 时取走。follow-up 只在内层因为「没有待执行工具、也没有 steering」而退出之后取走。`prepareRequest` 运行期间不取。见 `agent-loop.ts:185`、`213-215`、`304`、`310-316`。</details>

2. 为什么并行工具的 `tool_execution_end` 和 toolResult 消息顺序不同？
<details><summary>答案</summary>
`tool_execution_end` 在每个并发任务完成时就发。toolResult 的 `message_start` / `message_end` 要等 `Promise.all` 之后，按 assistant 里 tool call 的源顺序发。落盘和下一轮模型看到的顺序是源顺序，不是完成顺序。见 `agent-loop.ts:629-664`。</details>

3. `finishTurn` 返回 `{ action: "continue" }`，而这轮已经有工具结果，会多打一次模型吗？
<details><summary>答案</summary>
不会。工具结果已经让 `hasMoreToolCalls` 为真，循环把 `explicitContinuation` 清掉，下一轮就是消化工具结果的那一轮。只有没有任何自然后续时，外层才用这个标记再请求一次。见 `agent-loop.ts:303-322`。</details>

4. 模型报错时，队列里的 steering 会不会被丢掉？
<details><summary>答案</summary>
不会被循环取走，也就不会丢。`error` / `aborted` 在 `finishTurn` 之后直接 `agent_end` 返回，后面的 `getSteeringMessages` 不会跑。消息还在 `PendingMessageQueue` 里。见 `agent-loop.ts:254-264`。</details>

5. `Agent.state.messages` 和循环里的 `currentContext.messages` 是不是同一个数组？
<details><summary>答案</summary>
不是。`createContextSnapshot` 做了 `slice()`。Agent 的数组只在 `processEvents` 的 `message_end` 里增长。两边可以共享同一条消息对象，但 push 和替换数组互不影响。</details>

6. 自定义消息怎样才会被模型看见？
<details><summary>答案</summary>
声明合并进 `CustomAgentMessages` 只让它能放进 transcript。`convertToLlm` 必须把它变成四种 LLM 角色之一。默认实现会滤掉任何其他 `role`。转换发生在每次 `streamAssistantResponse`，不写入 transcript。</details>

7. 一批三个工具，只有两个返回 `terminate: true`，循环停吗？
<details><summary>答案</summary>
不停。`shouldTerminateToolBatch` 要求每个已收尾结果都为 true。校验失败、未知工具、`beforeToolCall` 拦住但没带 `terminate`，都算反对票。</details>

8. `waitForIdle()` 和「收到 `agent_end`」差在哪？
<details><summary>答案</summary>
`agent_end` 表示循环不会再发事件。`processEvents` 还要按注册顺序 await 监听器，`finishRun` 才把 `isStreaming` 置 false 并 resolve `activeRun.promise`。`prompt()` 和 `waitForIdle()` 都等的是后者。见 `agent.ts:568-573` 和 `560-565`。</details>

9. 为什么 `stopReason === "length"` 时参数已经通过 schema 也不执行？
<details><summary>答案</summary>
流式参数用补全过的 JSON 收尾，截断处可能补成合法但不完整的对象。`failToolCallsFromTruncatedMessage` 给每个调用一条错误结果，让模型重发。`terminate` 为 false，所以还会再要一轮。见 `agent-loop.ts:481-512`。</details>

10. `continue()` 在 assistant 结尾、两条队列都有消息时，先跑哪条？
<details><summary>答案</summary>
先 `drain` steering，整批当作新的 `prompt`，并跳过循环入口的第一次 steering 轮询。follow-up 留在队列里，等这次运行自然停下来才取。两队都空才抛错。见 `agent.ts:403-416`。</details>
