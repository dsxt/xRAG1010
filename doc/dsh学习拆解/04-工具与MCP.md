# 04 工具与 MCP

> 系列：DeepSeek Harness（dsh）源码拆解 · 源码根 `C:\xProject\deepseek-harness`
> 相关：[`01-插件内核与扩展模型.md`](01-插件内核与扩展模型.md) · [`02-会话与持久化.md`](02-会话与持久化.md) · [`03-模型与提供商.md`](03-模型与提供商.md) · [`05-上下文与压缩.md`](05-上下文与压缩.md) · [`07-安全、沙箱与审批.md`](07-安全、沙箱与审批.md)

## 结论

1. **工具不是插件直接塞给模型的。** 插件只做一件事：`ctx.tools.register()` 贡献一个 `ToolDefinition`（`packages/core/tools/src/index.ts:168`）。`ctx.tools` 本身是「按作用域分层 + 限制 + 守卫」的路由层，真正把条目交给模型的是每个 scope 选中的 **root registry**（Native 或 PTC，`index.ts:435`）。模型每一步看到的是 `ToolStep.capture()` 冻结下来的那一份（`src/step.ts:30`），调用时只执行那一份。
2. **一次调用要穿过 prepare → dispatch → complete 三段，策略按模型顺序、只有工具体可以并发。** `tools/pre-execute`（可 deny / ask / cancel）→ approval → guards → `tools/execute` 包装 → 工具体 → `tools/post-execute`（可替换 content/value 或 block）→ `tools/result` 通知（`src/pipeline.ts:305`、`:421`、`:471`）；批调度保证 pre-execute 与结果提交按模型顺序，只有 dispatch 阶段重叠（`src/batch.ts:112`）。
3. **MCP 不是第二套工具系统。** `dsh-mcp-client` 把上游工具包成普通 `ToolDefinition`，公开名 `mcp__<server>__<raw>`（非法字符或超 64 字符时追加 12 位 SHA-256 后缀，`packages/mcp/mcp-client/src/tools.ts:148`），按「先取列表、再整体换代」两阶段注册（`tools.ts:186`）；上游 `isError`、协议错误、输出不合 schema 全部走普通工具错误路径，模型看得见（`tools.ts:470`）。

## 索引

| 问题 | 一句话答案 | 落点 |
|---|---|---|
| 插件怎么贡献工具？ | `ctx.tools.register(defineTool({...}))`，注册即 effect，返回精确 disposer | `packages/core/tools/src/index.ts:168` |
| 工具定义包含什么？ | 模型可见字段（name/description/parameters）+ 强制的 `output{schema,render}` + `execute` + 仅宿主可见的调度/呈现元数据 | `packages/core/tools/src/contracts.ts:57` |
| 谁决定模型这一步能看到哪些工具？ | 该 Agent 的 scope 选中的 root registry，`ToolStep.capture()` 在 pre-step 冻结 | `packages/core/tools/src/step.ts:30`、`agent-loop/src/agent.ts:295` |
| 调用怎么被执行？ | `ctx.tools.execute()` → `executeToolBatch()` → `ToolExecutionPipeline` 的 prepare/dispatch/complete | `packages/core/tools/src/batch.ts:49`、`src/pipeline.ts:88` |
| 结果怎么写回？ | 批结算在模型顺序上追加 `tool/call` 与 `tool/result` 两条 durable 事件，`additionalContexts` 排进下一 step 的 inbox | `packages/core/tools/src/batch.ts:238`、`agent-loop/src/agent.ts:572` |
| 工具失败怎么回灌给模型？ | 统一成 `isError` 结果（`Error: <message>` + 结构化 `ToolErrorInfo`）；步骤整体失败时由 `ToolCallRecovery` 补写缺失的 `tool/result` | `src/pipeline.ts:840`、`packages/core/session/src/repair.ts:105` |
| 权限/审批在工具管线的哪一格？ | `tools/pre-execute` 返回 `ask` → `ctx.approval.request()`；`ToolGuard` 只能削减权限；细节见 07 | `src/pipeline.ts:568`、`src/index.ts:583` |
| MCP 客户端在哪？ | `packages/mcp/mcp-client`（一个 server 一个插件实例），`mcp-manager` 负责配置对账与生命周期 | `packages/mcp/mcp-client/src/index.ts:141`、`packages/mcp/mcp-manager/src/index.ts:68` |
| MCP 工具怎么进工具表？ | `syncTools()` 把 `tools/list` 结果编译成 `ToolDefinition` 并整代注册；on-demand 模式只注册一个 loader 工具 | `packages/mcp/mcp-client/src/tools.ts:186`、`src/tool-loading.ts:34` |
| MCP 断了怎么办？ | 监督连接按退避重连并重新同步工具；会话被服务端拒绝的调用会在新连接上重发一次 | `packages/mcp/mcp-client/src/connection.ts:239`、`src/tools.ts:307` |

## 定位

dsh 的工具层要同时满足三件互相拉扯的事：

- **模型可见面要小**：`execute`、`output`、`presentCall` 这些回调绝不能进请求体，只有一份显式白名单投影（`projectToolSchema()`，`packages/core/tools/src/schema.ts:647`）。
- **策略面要可插**：任何插件都能在不改 loop 的前提下拦截、改写、拒绝一次调用（`tools/pre-execute` / `tools/execute` / `tools/post-execute` 三个 waterfall + `ctx.tools.guard()`）。
- **审计面要一致**：模型看到的工具调用与结果必须能从 session log 重建（AGENTS.md:80「Model-visible ⟺ logged」），所以参数在进策略前就被快照并冻结，结果在 `tools/result` 之前被物化。

MCP 在这套结构里只是「另一个工具来源」：它复用同一个 `ToolDefinition`、同一套管线、同一套错误回灌，唯一的特殊性在于工具集合会随连接代际变化，需要「整代切换」而不是逐个注册。

## 文件地图

核心（`packages/core/tools/`）：

- `src/contracts.ts:57` — `ToolDefinition`；`:249` `ToolExecutionInput`；`:311` `ToolExecution`；`:350` `ToolRunContext`；`:446`/`:459` 成功与失败结果；`:481` `PreToolDecision`；`:492` `PostToolDecision`；`:517` `ToolGuard`
- `src/schema.ts:484` — `DefineToolOptions`；`:559` `defineTool()`；`:647` `projectToolSchema()`
- `src/json-schema.ts:25` — `JsonSchemaNode`；`:59` `JsonSchemaError`；`:70` 受支持的关键字集合
- `src/entries.ts:40` — `assertToolDefinition()`；`:69` `collectToolCandidates()`；`:114` `resolveToolCandidate()`；`:175` `ToolEntries`
- `src/registry.ts:17` — `ToolRegistry` 接口；`:52` `ToolBatchInput`；`:91` `ToolBatchResult`；`:98` `ToolBatchExecutionError`；`:106` `ToolRegistryUnavailableError`
- `src/index.ts:113` — `ToolsService`（`ctx.tools`）；`:168` `register()`；`:224` `include()`；`:273` `restrict()`；`:435` `setRoot()`；`:512` `setHosts()`；`:556` `execute()`；`:583` `guard()`
- `src/native-registry.ts:12` — `NativeToolRegistry`；`src/agent-tools.ts:16` — `AgentToolRegistry`
- `src/step.ts:15` — `ToolStep`
- `src/pipeline.ts:88` — `ToolExecutionPipeline`（`:305` prepare、`:421` dispatch、`:471` complete、`:568` serviceAsk、`:622` postExecute、`:535` notifyResult）
- `src/batch.ts:19` — `DEFAULT_MAX_PARALLEL_TOOL_CALLS`；`:49` `executeToolBatch()`；`:112` `runGroup()`；`:232` `BatchSettlement`
- `src/events.ts:18` — `tools/*` 事件签名

调用方与恢复：

- `packages/core/agent-loop/src/agent.ts:295` — pre-step 捕获 `ToolStep`；`:350` 步骤级 `ToolCallRecovery`；`:568` 取 `tool-call` 块；`:572` `ctx.tools.execute()`
- `packages/core/session/src/repair.ts:105` — `ToolCallRecovery`；`:53` `openTurnClosers()`
- `packages/guard/timeout-policy/src/index.ts:55` — `tools/execute` 包装，按 `definition.timeoutMs` 施加协作式超时
- `packages/interaction/user-approval/src/index.ts:243` — `ApprovalService.request()`

MCP（`packages/mcp/`）：

- `mcp-client/src/index.ts:141` — 插件 `apply()`；`:52`/`:90` stdio 与 streamable-http 配置
- `mcp-client/src/tools.ts:148` — `publicToolName()`；`:186` `syncTools()`；`:424` `createMcpToolDefinition()`；`:470` `createExecutor()`
- `mcp-client/src/tool-loading.ts:34` — `McpToolLoader`（on-demand）
- `mcp-client/src/connection.ts:131` — `startConnection()`；`:41` `RECONNECT_DEFAULTS`；`:239` `scheduleReconnect()`
- `mcp-client/src/status.ts:56` — `McpStatusCell`（同时是工具注册器）；`:165` `registerStatusCell()`
- `mcp-client/src/host.ts:44` — `McpClientHost`；`src/transport.ts:33` — `createTransport()`；`src/server-context.ts:28` — server instructions 进 prompt
- `mcp-manager/src/index.ts:68` — `McpServerManager`；`mcp-resources/src/tools.ts:31` — 三个资源工具；`mcp-account/src/index.ts:24` — 连接器账号

一个真实的一等公民工具例子：`packages/todo/tool-todo/src/index.ts:155`。

## 1 工具的定义：一个 `ToolDefinition` 的两副面孔

`ToolDefinition` 同时是「给模型看的 schema」和「给宿主执行的实现」（`packages/core/tools/src/contracts.ts:57`）。模型可见的只有四个字段，由 `projectToolSchema()` 显式白名单挑出（`src/schema.ts:647`）：

```ts
// packages/core/tools/src/schema.ts:647
export function projectToolSchema(definition: ToolDefinition, detachParameters: boolean): ToolSchema {
  const { name, description, parameters, deferLoading } = definition
  ...
  return { name, description, parameters: detached, ...deferLoading === true ? { deferLoading } : {} }
}
```

`output` / `execute` / `projectContent` / `finalizeContent` / `timeoutMs` / `guidance` / `isConcurrencySafe` / `presentCall` / `presentResult` 永远不会进入请求体。

一等公民工具不手写 `ToolDefinition`，而是用 `defineTool()`（`src/schema.ts:559`）。它做三件事：

1. 把作者 DSL（`ValueSchemaSpec`）编译成受强制的原始 JSON Schema（`:582`、`:583`）；
2. 在 `execute` 外包一层参数校验，违规抛 `ToolArgsError`（`:604`）；
3. **呈现器软校验**：`presentCall` / `presentResult` / `isConcurrencySafe` 在参数不合当前 schema 时返回 `undefined` / `false` 而不是抛错（`:620`、`:626`、`:632`），因为它们会在「重放旧日志」时被调用。

`output` 是强制的：`assertToolDefinition()` 在注册时检查 `output.schema` 可支持、`output.render` 是函数、`timeoutMs` 是正有限数，并拒绝保留名 `run_code`（`src/entries.ts:40`）。

`execute` 的返回值不是自由 JSON：它必须通过 `output.schema` 校验，然后由纯函数 `output.render(args, value)` 渲染成 `ContentBlock[]`；`output.presentationMeta` 可选，产出持久化的呈现元数据（`src/pipeline.ts:671`）。

### 字段逐项（`src/contracts.ts`）

| 字段 | 作用 | 模型可见 | 位置 |
|---|---|---|---|
| `output` | 强制的规范输出契约：`schema` + `render` + 可选 `presentationMeta` | 否 | `contracts.ts:19` |
| `execute(args, exec)` | 跑一次被接受的调用，只返回规范无损 JSON 值；异步工作必须观察或转发 `exec.signal`，并且只在自有工作静止后才 settle | 否 | `contracts.ts:70` |
| `projectContent` | 在 `tools/post-execute` 之前装入「执行期准备好的内容」；策略替换仍然权威，绕过 post-execute 的管线失败不做投影 | 否 | `contracts.ts:80` |
| `finalizeContent` | 同步的最后一公里内容变换，对**每个**规范化结果恰好调用一次（包括绕过 post-execute 的失败）；必须全函数、不得抛错；除 content 外其他字段归执行器所有 | 否 | `contracts.ts:92` |
| `timeoutMs` | 协作式超时预算，由 `dsh-tool-call-timeout-policy` 强制；声明它等于断言「本工具会把 `exec.signal` 转发给能静止的实现」 | 否 | `contracts.ts:100` |
| `guidance` | 遗留的 system prompt section，只有观看 scope 仍解析到本定义时才渲染；新工具不鼓励使用 | 否 | `contracts.ts:107` |
| `host` | `'bound' \| 'explicit' \| 'independent'`；省略表示只在本地跑，指向别的宿主会在策略前以 `HOST_UNSUPPORTED` 失败 | 否 | `contracts.ts:122`、`:190` |
| `origin` | 宿主 registry 派生本条目时的原定义（消费者顺着这条链认自己的条目） | 否 | `contracts.ts:128` |
| `resolveHost` | 返回一次调用的执行目标；由提供条目的宿主 registry 设置，**不是工具自己设**；根调用在参数快照后、`tools/pre-execute` 之前调用一次，程序调用继承父调用的目标；抛错即在策略前拒绝 | 否 | `contracts.ts:140` |
| `isConcurrencySafe` | 纯同步分类器，只有严格 `true` 才允许并行；省略、抛错、非 `true`、参数非法一律排他 | 否 | `contracts.ts:154` |
| `presentCall` / `presentResult` | 纯呈现投影（`card` 标签的渲染意图）；因为 UI 可能在**重放旧日志**时调用，只能依赖 `args` / 持久化结果 | 否 | `contracts.ts:164`、`:172` |

`ToolRunContext`（`contracts.ts:350`）在 `ToolExecution` 之上只加两件事：`deferContext()` 把上下文挂到本次执行自己的结果上（loop 在 `tool/result` 之后才追加），`concludeTurn()` 标记这次成功结果终结当前 turn。

### 受强制的 JSON Schema 子集

工具参数与输出、MCP 上游 schema、子代理输出 schema 共用同一个**强制子集**（`src/json-schema.ts`）：只接受 `type` / `oneOf` / `properties` / `required` / `additionalProperties` / `items` / `enum` / `const` 八个约束关键字和四个注解关键字（`:70`、`:80`）。`assertSupportedJsonSchema()` 会列出**所有**违规路径而不是遇到第一个就停（`JsonSchemaError`，`:59`）。`oneOf` 至少两个分支且必须恰好命中一个；空节点表示「任意无损 JSON」。需要对象根的消费者再调 `assertObjectJsonSchema()`（`:3`）。

这条约束的实际后果：MCP 上游用到的 `$schema`、`pattern`、`format` 之类关键字不会被静默接受，而是让 schema 被判为不支持——`dsh-mcp-client` 因此在 `supportedOutputSchema()` 里直接退化为 `JsonValue`（`packages/mcp/mcp-client/src/tools.ts:384`）。

### 一个真实的一等公民工具

`packages/todo/tool-todo/src/index.ts:155` 的 `apply()` 是最小完整样例：

1. 先注册一个 session projection（`todos`，`:161`），UI 与重放从事件折叠；
2. 再 `ctx.tools.register(defineTool({...}))`（`:173`）：`host: 'independent'`（不依赖执行机器）、参数是显式 `additionalProperties: false` 的对象数组、`output.render` 产出模型可见的一句话；
3. `execute` 里先做 schema 表达不了的约束（非空、去重、至多一个 `in_progress`，`:120`），没有 owning agent 就抛 `ToolContextUnavailableError`（`:236`），然后 `exec.agent.session.append('todo/write', { todos })`（`:238`）。

也就是说：**工具的副作用通常不是「改世界」，而是往 session 写一条 durable 事件**——这也是「模型可见 ⟺ 已记录」在工具侧的落地方式。

## 2 注册：作用域分层、限制、root

`ctx.tools` 是一个 `Service`（`src/index.ts:113`），它自己实现了 `ToolRegistry` 接口，但语义是「路由」而不是「仓库」：

- **分层**：每次 `register()` / `include()` / `restrict()` / `guard()` 都写进「调用方 scope 的层」（`ScopedLayers`），全局层 + 祖先层 + 自己的层组成一条链（`src/index.ts:305`、`:347`）。
- **遮蔽**：同名时最近的 scope 胜出；一个 scope 自己提供两个不同定义（或 inclusion 造成歧义）时抛 `ToolCompositionError`（`src/entries.ts:159`）。
- **限制只作用于继承来的工具**：`ToolRestriction` 的 `allow`/`deny` 在整条链上求交，但不影响本 scope 自己的贡献（`src/index.ts:273`、`:305`）。`allow` 的名字必须是「已继承可见」的名字，`deny` 可以先于任何提供者出现；`restrict()` 拒绝无 scope 的上下文（会遮蔽所有 Agent）和空过滤器。
- **root 决定条目形态**：每个 scope 用 `setRoot()` 选一个 root registry（`src/index.ts:435`）。Native root 把注册项作为模型可调条目；PTC root 只暴露一个 `run_code` 条目，把其余工具绑定进程序里。root 必须 `include(this.registrations)`（由 `setRoot` 代劳），并且**不允许再读 `ctx.tools`**——`callRoot()` 用 `callingRoot` 标志把这种读变成 `ToolCompositionError`（`src/index.ts:401`）。
- **root 卸载后仍保持选中**：这样后续查找/调用会以 `ToolRegistryUnavailableError` 失败，而不是悄悄落到另一个 root（`src/index.ts:481`、`:106`）。
- **`setHosts()`**（`src/index.ts:512`）在 root 之上再叠一层「执行宿主 registry」，用于把工具复制到远端执行宿主；`origin` 字段指回原定义。

注册是 effect：`register()` 返回的 disposer 精确移除这一次注册及其 `guidance` section（`src/index.ts:181`）。

`guidance` 是一个值得注意的遗留机制：工具可以在注册时附带一段 system prompt section，只有当「观看 scope 的注册仍解析到这个定义」时才渲染（`src/index.ts:208`）。新工具被明确劝阻使用它——描述写进自己的 schema。

`AgentToolRegistry`（`src/agent-tools.ts:16`）给「按 Agent 状态动态给工具」用：提供者在自己的 scope `include()` 一次，然后 `set(agent, names)` 决定某个 Agent 能看到哪些；无 scope 视图列出全部，所以限制和 `toolOrder` 可以提前引用尚未对某个 Agent 出现的名字。

## 3 每一步冻结：`ToolStep`

模型一步能看到什么，在 pre-step 就定死了：

```ts
// packages/core/agent-loop/src/agent.ts:295
const toolStep = ToolStep.capture(this.loopCtx.tools, this)
const assembly = await this.loopCtx.systemPrompt.assemble({ ...assembleContextFor(this, signal), modelSelection: selection, toolStep })
```

`ToolStep.capture()` 把 `getAll(agent)` 解析成 `name → definition` 的只读 Map（`src/step.ts:30`），`declares(definition)` 用**对象身份**比较（`src/step.ts:44`）。后果是：

- 模型响应期间新增或替换的工具，这一步调用会以 `UNKNOWN_TOOL` 失败，下一步才生效；
- 已被声明、但提供者随后为该 Agent 撤下的工具，同样失败；
- prompt 装配读的是 `toolStep.declarations`，不是「此刻 registry 里有什么」（`src/index.ts:145`）。

`ctx.tools.execute()` 的 `toolStep` 参数就是这张快照（`src/index.ts:556`、`:559`）。

## 4 执行管线：prepare / dispatch / complete

`ToolExecutionPipeline`（`src/pipeline.ts:88`）被批调度和 PTC 程序调用共用。三段职责：

### prepare（`:305`）

1. `createExecution()`（`:182`）：向 source 查一次定义、问一次 `reject()`；把参数做一次无损 JSON 快照并 `deepFreeze`（`:210`）；分配不透明 `Symbol` token（`:836`）；解析执行宿主（`resolveCallHost`，`:283`）；把 `finalizeContent` / `projectContent` 提前快照进 WeakMap（`:255`、`:269`）。
   - 参数不是无损 JSON → 直接 `final-result`（跳过 post-execute）；
   - source 拒绝（如「只在程序里可用的工具被模型直接调用」）或查找抛错 → `final-result`，**不经过任何策略、审批、守卫、包装器**；
   - 调用方已取消 → `toolAbortedBeforeDispatchResult()`。
2. `tools/pre-execute` waterfall（`:314`），默认值 `{ kind: 'allow' }`。返回 `ask` 时走 `serviceAsk()`（`:568`）：`ctx.get('approval')` 不存在、或调用没有 Agent，都退化为 `APPROVAL_UNAVAILABLE` 的 deny；`allowed-once` 才放行。
3. `decision.kind === 'allow'` 时才跑 `this.tools.checkGuards(exec)`（`:328`）。`ToolGuard` 的返回类型**没有 allow**：`undefined` 保持原判，返回字符串或 `ToolGuardDenial` 只能削减权限，所以监听器顺序无法把拒绝变回允许（`src/contracts.ts:517`、`src/index.ts:592`）。

deny 的结果不是抛异常，而是一个 `isError` 结果：`content: [{type:'text', text: 'Error: ' + reason}]`，可选带结构化 `info`（`:330`）。

### dispatch（`:421`）

`tools/execute` 是一个 around-wrapper waterfall（`:425`），默认实现是 `dispatchToolBody()`（`:378`）：

- 把调用方 signal 与包装器替换过的 signal **融合**（`fuseToolSignals`，`:858`），不嵌套 `AbortSignal.any`，并在 settle 后摘掉监听器；
- dispatch 开始时**再查一次**定义，必须与 prepare 捕获的是同一个对象，否则 `ToolNotFoundError`（`:130`、`:392`）；
- 取消**不会遗弃**工具体：已启动的 promise 必须走到静止，成功结果才会被改写成 `ABORTED`（`:396`）。

包装器返回的结果会被 `normalizeDispatchResult()`（`:704`）按所属定义的 `output` 契约重新校验一遍——除非它就是本管线自己产出的 canonical 结果（用 token 在 WeakMap 里认，`:662`）。

### complete（`:471`）

- `final-result`（管线级失败）跳过 post-execute；
- `post-result` 先跑工具自己的 `projectContent`（`:483`），再跑 `tools/post-execute` waterfall（`:622`）：
  - `accept` 可以替换 `content` **或** `value`，二者同时出现直接抛错（`:637`）；替换 `value` 会重新校验并重算 content/meta（`:644`）；失败结果不允许被替换 value（`:645`）；
  - `block` 把结果变成 `isError`，内容是纠正性 `feedback`，工具自己 defer 的 context 被丢弃，只保留 block 决策显式给出的（`:628`）；
  - 两种决策都可以附加 `additionalContexts`。
- `finish()`（`:509`）：物化 → 应用 `finalizeContent`（每个规范化结果恰好一次，`:527`）→ 再物化并冻结 → `notifyResult()`（`:535`）冻结 exec 后以 emit 方式通知 `tools/result`，观察者**不能改结果**，异常被吞并记日志。

`materializeFinalResult()`（`:723`）保证交给 `tools/result` 的对象已经是无损 JSON 且 deep-frozen，因此稍后写 durable 事件不会失败。

### 一次调用的完整时序

```text
模型 tool-call 块
  → parseArguments（失败保留原文）
  → executionMode 分类（parallel / exclusive）
  → createExecution：查定义 / reject / 快照冻结参数 / token / resolveHost
  → tools/pre-execute → (ask → ctx.approval.request) → checkGuards
  → tools/execute 包装 → dispatchToolBody（融合 signal，再查一次定义，跑 execute）
  → normalizeDispatchResult → 附加 deferContext
  → projectContent → tools/post-execute
  → finish：物化 → finalizeContent → 物化冻结 → tools/result（emit）
  → BatchSettlement.commit：追加 tool/result（sourceEventSeqs → tool/call）
```

## 5 事件面：五个 `tools/*` 事件

`src/events.ts` 用 declaration merging 声明了五个事件，签名与语义都在源码注释里（不是文档转述）：

| 事件 | 模式 | 语义要点 | 位置 |
|---|---|---|---|
| `tools/pre-execute` | waterfall | `next()` 委托即 allow；`cancel` 选规范取消结果；缺审批支持时 `ask` 变 deny。异步闸门必须观察 `exec.signal`，registry 在它们 settle 后**复查**取消，但绝不遗弃它们的 promise | `events.ts:18` |
| `tools/execute` | waterfall（around） | 包装器**只能改 `exec.signal`**，调用身份不可变；registry 在工具体前重新融合原始调用方 signal，所以替换无法脱离调用方取消；包装器仍必须还原自己的 signal 并静止 | `events.ts:29` |
| `tools/post-execute` | waterfall | `next()` 即原样接受；抛错的工具也会以错误结果到达这里；监听器 settle 后，调用方取消只会把「成功的已接受结果」换成按「体是否已启动」选码的取消结果 | `events.ts:41` |
| `tools/result` | emit | 观察已冻结、无损 JSON 的最终结果；监听器失败被包含 | `events.ts:49` |
| `tools/change` | emit | 注册/注销、inclusion 变化、限制变化、root 选中或卸载都会发；被 include 的 registry 之后自行增删条目**不发**。`ctx.tools` 发它时每个监听器都会跑，失败汇总成 `AggregateError`，从而让那次贡献失败并撤销，再发一次；移除不撤销。不做 scope 过滤——全局贡献会影响每个 Agent 的下一次装配 | `events.ts:64` |

前四个事件的 dispatch 载体是 `scopeTarget(this.tools, exec.agent)`（`src/pipeline.ts:313`、`:424`、`:624`、`:544`），所以 Agent-scoped 监听器只收到该 Agent 的调用；`tools/change` 不带 scope。

## 6 并发与顺序：`executeToolBatch`

```ts
// packages/core/tools/src/batch.ts:19
export const DEFAULT_MAX_PARALLEL_TOOL_CALLS = 10
```

`executeToolBatch()`（`:49`）把模型的 `tool-call` 块解析成计划（`parseArguments` 解析失败时**保留原始字符串**，让工具自己的参数诊断去报错，`:94`），然后循环：

- 取下一个未启动调用，用 `pipeline.executionMode()` 分类（`:170`）：只有 `isConcurrencySafe(args) === true` 才 `parallel`，未知/隐藏/抛错一律 `exclusive`（fail-closed）；
- `parallel` 时把后续调用切成一段池，直到遇到一个需要排他的调用（`:186`）；
- **pre-execute 与结果提交按模型顺序**（`commitReady`，`:134`），只有 dispatch 重叠（`inFlight` 池，`:147`）；每次提交后重新分类后面的调用，所以注册表变化可以在运行中制造屏障；
- 中止时停止启动新调用、排空已启动的调用，并为被跳过的调用合成 `ABORTED_BEFORE_DISPATCH` 结果（`:220`、`:266`）；
- 调度器自身失败会先 `Promise.allSettled` 排空，再抛 `ToolBatchExecutionError`，其中带已提交的部分结果（`:89`、`:216`）。

## 7 结果写回

`BatchSettlement`（`src/batch.ts:232`）是唯一写 durable 事件的地方：

- `start()`（`:238`）：有 `log` 时追加 `tool/call`，记下 seq；
- `commit()`（`:247`）：追加 `tool/result`，载荷是 `createToolResultMessage({ callId, content, isError })`，可选 `error`（结构化 `ToolErrorInfo`）与 `meta`，并用 `sourceEventSeqs: [callSeq]` 指向对应的 `tool/call`；
- canonical `value` **刻意不进 durable 事件**——重放能重现呈现，不能重建中间值（`src/contracts.ts:448`）。

loop 侧：

```ts
// packages/core/agent-loop/src/agent.ts:572
const result = await this.loopCtx.tools.execute({
  calls: toolCalls, signal, agent: this, log: { turn, step },
  maxParallelToolCalls, toolStep: decision.toolStep,
})
for (const context of result.additionalContexts) {
  this.inbox.splice('next-step', this.inbox.nextStep.length, 0, [context])
}
return result.concluded ? { kind: 'completed' } : null
```

`additionalContexts`（工具 `deferContext()` 或 post-execute 附加的上下文）不插进当前请求，而是排进 `next-step` 队列，在 `tool/result` 之后才被下一 step 认领。`concluded`（工具调用 `exec.concludeTurn()`）让 loop 在提交这批结果后结束 turn。

批内部失败时，loop 仍会把已提交部分的 `additionalContexts` 排进 inbox，然后重新抛出根因（`agent.ts:580`）。

## 8 工具失败如何回灌

失败有多条来源，全部收敛成同一个形状（`isError: true` + `error.message` + 可选 `error.info`）：

| 来源 | 结果 | 位置 |
|---|---|---|
| 工具体抛错 | `Error: <message>`；`HarnessError` 保留 `name`/`code` 作为 `info` | `src/pipeline.ts:840`、`:790` |
| 工具不存在 / 定义被换 / 组合歧义 | `ToolNotFoundError` → `UNKNOWN_TOOL`；歧义时日志记原文、给模型一句「不要重试，换工具或告知用户」 | `src/pipeline.ts:114`、`:130`、`src/contracts.ts:397` |
| 策略拒绝（deny / guard / 未获批） | `Error: <reason>`，审批类带 `ApprovalError` + `APPROVAL_REJECTED` / `APPROVAL_CANCELLED` / `APPROVAL_UNAVAILABLE` | `src/pipeline.ts:328`、`:799` |
| 取消 | `AbortError` + `ABORTED`（体已启动）或 `ABORTED_BEFORE_DISPATCH`（体未启动） | `src/pipeline.ts:888`、`:902` |
| 输出不合 `output.schema` / 渲染器抛错 | `ToolOutputError`（`INVALID_TOOL_OUTPUT`） | `src/pipeline.ts:671`、`:742`、`src/contracts.ts:434` |
| 工具缺上下文（无 Agent / 无服务 / 无打开的 turn） | `ToolContextUnavailableError`（`TOOL_CONTEXT_UNAVAILABLE`）——「不是模型能改的参数」 | `src/contracts.ts:422` |

关键性质：**工具失败不结束 turn**。失败结果照常写成 `tool/result`，模型下一步就能看到并纠正。

真正危险的是「步骤整体失败，导致模型请求里的 tool-call 没有配对结果」。这由 `ToolCallRecovery` 兜底（`packages/core/session/src/repair.ts:105`）：它从本 step 起点观察事件，记住 `assistant/message` 里的每个 `tool-call`，`tool/call` 记下起始 seq，`tool/result` 消掉；step 失败时 loop 把 `results()` 生成的合成错误结果补写进日志（`agent-loop/src/agent.ts:350`、`:363`）。文案区分两种情况（`repair.ts:32`）：

- `TOOL_NOT_STARTED`：「在被记录为已启动之前就中断了，需要就重试」；
- `TOOL_OUTCOME_UNKNOWN`：「已启动但结果未知；只有只读/幂等操作才重试，有副作用的先核实外部状态或问用户，不要盲目重试」。

同一套逻辑也用于崩溃恢复（`openTurnClosers()`，`repair.ts:53`）和 fork 种子（`cause: 'forked'`）。

## 9 权限与审批在管线里的位置

工具层只提供三个挂点，策略本身属于 07：

- **`tools/pre-execute` 返回 `ask`** → 管线消费 `ctx.approval`（`src/pipeline.ts:568`）。审批服务的语义是 fail-closed：无审批通道、answerer 抛错、返回了词表外的值，一律 `unavailable`；`approval/policy` 事件把会话策略持久化（`'never'` 时在分发前就 `rejected`，`packages/interaction/user-approval/src/index.ts:294`）。审批必须在打开的 turn 内发起，因为 `approval/asked` + `approval/decided` 这对审计事件必须被 turn 包住（`:243`）。
- **`ctx.tools.guard()`** 是单调的最终否决（`src/index.ts:583`）。
- **参数不可改写**：`PreToolDecision` 没有 rewrite 分支，因为参数已经写进日志、已经呈现给 UI（`src/contracts.ts:478`）。

另外两个与权限相邻但常被误认的机制：

- `timeoutMs` 是**协作式**预算，由 `dsh-tool-call-timeout-policy` 这个 `tools/execute` 包装器实现（`packages/guard/timeout-policy/src/index.ts:55`）。它只在自己计时器触发时把结果换成 `TOOL_TIMEOUT`，并且在 `finally` 里把上游 signal 还原，避免 post-execute 看到已中止的超时 signal。
- `host` 模式（`'bound' | 'explicit' | 'independent'`）决定一次调用跑在哪台机器上（`src/pipeline.ts:283`）；不支持目标宿主的定义在策略之前就以 `HostUnsupportedError` 失败（`src/contracts.ts:221`）。

## 10 MCP 客户端在哪

`packages/mcp/mcp-client` 是一个 Cordis 插件，**一个 server 一个实例**（`src/index.ts:141`）：

- 两种传输：stdio（子进程）与 streamable-http（`src/transport.ts:33`）。stdio 的环境变量复用 subprocess seam 的 `scrubbedParentEnv()`（`src/transport.ts:21`），即凭据形状的名字和所有 `DSH_*` 都不传给子进程。
- `inject = ['tools']`（`src/index.ts:40`），并用 `activeServerNames` WeakMap 保证同一注册 scope 内 `serverName` 唯一（`:47`、`:156`）。
- 配置面（`:52`、`:90`）：`serverName`、`toolCallTimeoutMs`、`startupTimeoutMs`、`closeTimeoutMs`、`expandTemplates`（运行时解析 `${credential:…}` 并从诊断里脱敏）、`failOnStartupError`、`maxInstructionBytes`、`reconnect`、`toolLoading: 'eager' | 'on-demand'`、`catalogDescriptionMaxLength`。
- 激活会**阻塞**在首次连接 + 首次工具同步上（`await connection.ready`，`:203`），这样消费者在 fiber 激活后立刻能看到工具；`failOnStartupError` 决定失败是否让插件回滚。
- 监督连接（`src/connection.ts:131`）拥有 client/transport 代际、重连循环与当前代的工具注册；`dispose()` 停止重连、静止在途工作、注销当前代（`:525`）。

谁在管这些实例？`dsh-mcp-manager`（`packages/mcp/mcp-manager/src/index.ts:68`）是一个 Typert Remote 服务：

- 把配置里的 `servers`（volatile）与插件 `register()` 的条目对账成子实例（`:426`），所有生命周期操作串行在一条 tail 上（`:414`）；
- `McpClientHost`（`mcp-client/src/host.ts:44`）负责校验、挂载（`ownerContext.plugin(McpClient, config)`，`:90`）、探测、OAuth 授权；
- 清理不完整会**阻塞替换**直到 Host 重启（`:368`、`:501`）；
- `watch()`（`:195`）给管理界面推服务器视图，`whenSettled()`（`:228`）等所有服务器离开首次尝试。

OAuth 不在连接里自己弹浏览器。`McpOAuthAuthorization.start`（`oauth.ts:76-80`）要求调用方显式开始；进行中的尝试直接返回原视图。刷新在 `oauth-credentials.ts` 的 `transport`（`:210-234`）：取 token 时如果 `expiresAt` 已到就 `refreshAuthorization`；收到 401 且能对上这次请求的 token，再刷新一次。没有 refresh token 就要求重新授权（`:184`）。刷新写回同一条凭据记录，并且 `redirect: 'error'`，不跟随重定向（`:243`）。

`McpGeneration` 是一代传输（`generation.ts:11`）。`close`（`:96-117`）先中止这一代的 signal，再关传输，然后等已经发出的工作结束。调用方自己的超时不取消那份工作（`run` 的注释，`:68-73`）。清理在 `closeTimeoutMs` 内没结束，返回里 `cleanupError` 写明没结算；传输已经报告关闭时 `closeConfirmed` 仍为真。

PTC 嵌套调用在 `tool-registry-ptc/src/ptc.ts` 的 `runBinding`（`:545`）。子调用 id 是 `${父 callId}:ptc:${序号}`（`:560`）。传给宿主的 `parent` 只有 `{ token: exec.token, host: exec.host }`（`:577`），注释写明孩子继承父的宿主和目录。程序已经结束时不再派发（`:549-551`）。次数在校验之前就计入上限（`:552-557`）。

## 11 MCP 工具如何进工具表

`syncTools()`（`mcp-client/src/tools.ts:186`）分两阶段：

**阶段一（取）**：列工具（`client.listTools(undefined, { cacheMode: 'refresh', signal })`），逐个计算公开名、编译输出校验、构造 `ToolDefinition`。任何失败（网络错误、重复原始名）都直接 reject，**上一代注册原封不动**。

公开名是 `(serverName, rawName)` 的纯函数（`:148`）：

```ts
const joined = `mcp__${serverName}__${rawName}`
const normalized = joined.replace(/[^A-Za-z0-9_-]/g, '_')
if (normalized === joined && normalized.length <= 64) return normalized
const hash = createHash('sha256').update(`${serverName}\0${rawName}`).digest('hex').slice(0, 12)
return `${normalized.slice(0, 64 - 12 - 1)}_${hash}`
```

即「干净就原样，脏了才加哈希」，保证不同 MCP 身份不会塌成同一个公开名。原始名保留用于 `tools/call`（`:229`），因为公开名的规范化不可逆（`:2`）。

**阶段二（换）**：先 `eligible()` 复核（代际可能已被放弃），再注销上一代、注册新一代；`eligible` 为假则原样返回 `previous`（`:271`）。注册冲突意味着有外来注册占了 `mcp__<server>__` 命名空间——**整代回滚**（模型看到「全有或全无」），记 error 并抛 `McpToolRegistrationError` 让监督器关闭这一代（`:283`）。

单个工具的适配在 `createMcpToolDefinition()`（`:424`）：

- `output.schema` 是 `{ content: ContentBlock[], structuredContent? }`；上游声明了 `outputSchema` 且在支持子集内时才采用，否则退化为 `JsonValue`（`:384`、`:448`）；
- `execute`（`:470`）：`taskSupport === 'required'` 直接抛 `MCP_UNSUPPORTED_TASK_EXECUTION`；结果先过 SDK 的 `specTypeSchemas.CallToolResult` 校验，再判 `isError`——**上游 isError 在这里抛成 `McpToolError`**，于是走普通工具错误路径；含图片时把图片解码、校验、存进 attachment store，并用一个按 exec 索引的 WeakMap 把「富投影」交给 `projectContent`（`:436`、`:590`）；
- 上游声明了 `outputSchema` 时，桥自己用 Ajv 校验 `structuredContent`（`:343`），因为 SDK 的本地校验失败与服务端 JSON-RPC 错误不可区分；
- 模型给的参数若不是对象（模型乱输出裸字符串/数字/null），桥退化成 `{}`，让上游服务器自己报「缺必填参数」（`:484`）。

**on-demand 模式**（`toolLoading: 'on-demand'`，`src/tool-loading.ts:34`）：该 server 的工具不进注册表，只注册一个 `mcp__<server>__load_tools`，并把目录写进 system prompt section（`:59`、`:113`）。模型调用 loader 时，工具被注册进**调用方 Agent 自己的 scope**（`createScope(this.ctx, agent)`，`:144`、`:156`），所以不同 Agent 的加载互不影响；`agent/disposed` 时释放（`:70`）。新一代发布时会为每个 Agent 重新注册它仍加载着的工具（`:89`）。loader 会先校验所有请求的名字再注册任何一个（`:135`）。

**server instructions** 走的是 prompt 而不是工具：`registerServerContext()` 注册一个 `mcp:<server>` section，文本是最近一次成功连接的 instructions（`src/server-context.ts:28`），超过 `maxInstructionBytes`（默认 32768，`src/connection.ts:49`）会让启动失败。

## 12 MCP 的失败与重连

- **单次调用**：`client.callTool` 的 signal 是 `AbortSignal.any([execution.signal, generationSignal])`，超时用 `toolCallTimeoutMs`（`src/tools.ts:229`）。SDK 把中止报成超时，所以桥先 `throwIfAborted()` 再分类（`:237`）。
- **会话被服务端拒绝**：`McpSessionRefused` 携带「替代连接的 attempts」Promise；`sendAgain()`（`:307`）等新连接（或超时/取消）后**重发一次**，新连接没有这个工具就抛回原来的拒绝。这一代的请求在被拒后仍保持打开，直到重连定时器关闭它（`src/connection.ts:390`）。
- **重连策略**：`RECONNECT_DEFAULTS` = `enabled: true`、`initialDelayMs: 500`、`maxDelayMs: 30000`、`maxAttempts: 10`（`src/connection.ts:41`）；连续失败超限就 `clearTools()` 并进入 `failed/gave-up`，需要重载插件或重启 Host（`:251`）。`resolveReconnectPolicy()` 是唯一的显式 resolve 步骤，配置错误在插件加载时就失败（`:70`）。
- **凭据变化**：`credentials/reference-updated` / `credentials/record-updated` 触发 `requestCredentialRefresh()`，重连并重置重试计数（`:323`）。
- **状态可观测**：`McpStatusCell`（`src/status.ts:56`）按 Fiber 存活，跨重载保留清理结果；它同时是 `McpToolRegistrar`——所有工具注册都经它记录，因此 `registers(definition)` 能回答「这个定义是不是本实例的活注册」。

## 13 MCP 周边

- `dsh-mcp-resources`（`packages/mcp/mcp-resources/src/tools.ts:31`）注册三个共享工具：`list_mcp_resources`、`list_mcp_resource_templates`、`read_mcp_resource`，全部 `isConcurrencySafe: () => true`，通过 `ServerContext.resources` 打到当前连接代际（`src/connection.ts:489`）。
- `dsh-mcp-account`（`packages/mcp/mcp-account/src/index.ts:24`）把连接器的 MCP server 账号显示到 Plugins 页面，操作（connect / sign-out / retry）经 manager 走。
- Web 组合里 `mcp-manager` 与 `mcp-account` 是 host 行（`packages/bundle/web-app/cordis.patch.yml:171`、`:177`），也就是说 MCP 服务器是**进程级**共享的，不是每个 Agent 一套。

## 坑与不变量

- **不要往 root registry 里直接 `register()`**：`ctx.tools` 的冲突检查只覆盖经它注册的名字，直接注册会让下一个 `getAll()` 抛歧义（`src/index.ts:423`）。
- **`ctx.tools` 不能被 root 或被 include 的 registry 读**：`setRoot()` 会探测一次，之后的读在「到达它的那次查找/调用」上失败；被 include 的 registry 读它则算 inclusion cycle（`src/index.ts:401`、`:252`）。
- **pre-execute 的顺序是「策略 → 审批 → 守卫」**。守卫在 `allow` 之后才跑，所以它只能否决，不能放行（`src/pipeline.ts:328`）。
- **取消优先于拒绝**：source 拒绝的调用如果调用方已取消，结算成 `ABORTED_BEFORE_DISPATCH` 而不是拒绝理由（`src/pipeline.ts:266`）。
- **`concludesTurn` 只认权威嵌套成功**：composite 工具必须从嵌套结果转发它（`src/contracts.ts:358`）。
- **MCP 名字不可逆**：日志里存的是公开名，`tools/call` 用原始名；不要试图从公开名反推原始名（`src/tools.ts:2`、`:229`）。
- **on-demand 的工具注册在 Agent scope**：给 Agent 加了工具后，该 Agent 的后续 step 才会声明它（`ToolStep` 每步冻结）。
- **post-execute 替换 content 不是保密手段**：canonical value 仍在结果里；要隐藏程序值必须 `block` 或替换 value（`src/pipeline.ts:637`）。

## 这次没在源码里确认

- PTC 程序怎么被装进运行时、以及 `parent` 之外的字段怎么传。`runBinding` 的 id、`parent` 和次数上限已读。
- `probe.ts`、`credentials.ts`、`templates.ts`、`oauth-options.ts`、`deadline.ts`、`diagnostic.ts` 没读。刷新时序和 `McpGeneration.close` 已写在第十节。
- `dsh-mcp-manager` 的 `entry.ts` / `types.ts`（条目 schema、状态联合）未逐行读；`watch()` 的合并策略只看了实现轮廓。
- `src/presentation.ts`（`ToolCallView` / `ToolResultView` 的卡片种类）只读了字段级 JSDoc，没有逐个核对 UI 侧渲染。
- 沙箱与权限预设如何把「工具名 + 参数」映射成 `ask`/`deny` 属于 07，本文只确认了挂点位置。

## 自检问题

1. 为什么 `ctx.tools` 要把「注册」和「给模型的条目」拆成两层？如果合成一层，`ToolStep` 的冻结语义会出什么问题？
2. 一个工具在模型响应期间被同名替换，这一步的调用会怎样？为什么 `ToolStep.declares()` 要用对象身份而不是名字比较？
3. `tools/pre-execute` 返回 `ask`、审批服务不存在、调用没有 Agent——这三种情况的错误码分别是什么？它们对模型的说法有什么差别？
4. 为什么 `tools/post-execute` 的 `accept` 不能同时替换 `content` 和 `value`？只替换 `content` 时 canonical value 还在吗？
5. 批内一个工具抛错会不会让整批失败？为什么 provider 不会看到「悬空的 tool-call」？
6. MCP 的 `syncTools` 为什么必须「整代切换」？如果逐个注册，命名空间冲突会造成什么后果？
7. on-demand 模式把工具注册到 Agent scope，而不是全局——这对「不同 Agent 看到不同 MCP 工具」意味着什么？
8. `finalizeContent` 与 `projectContent` 都是「改内容」，为什么管线要把它们放在 post-execute 的两侧？

## 60 秒口述

dsh 的工具层有三层：`ctx.tools` 负责按作用域收集贡献、施加限制和守卫；每个 scope 选中的 root registry 决定这些贡献以什么形态交给模型（Native 是条目，PTC 是程序绑定）；模型每一步看到的工具在 pre-step 就被 `ToolStep` 冻结成一份快照，调用时只执行那一份，所以中途换工具会得到 `UNKNOWN_TOOL` 而不是「跑到新定义上」。

一次调用穿过 prepare、dispatch、complete 三段。prepare 做参数快照冻结、`tools/pre-execute`、审批、守卫；dispatch 是 around-wrapper 加工具体，信号会融合，取消不会遗弃已启动的工具体；complete 跑 `projectContent` 和 `tools/post-execute`，然后物化、冻结、通知 `tools/result`。批调度保证策略和结果按模型顺序提交，只有工具体并发，默认上限 10。

失败一律回灌成 `isError` 结果：工具体抛错、工具不存在、策略拒绝、取消、输出不合 schema，模型都能看到并纠正，工具失败不结束 turn。步骤整体失败时，`ToolCallRecovery` 会为没有配对结果的 tool-call 补写合成错误结果，并明确告诉模型「结果未知，只读或幂等才重试」。

MCP 只是另一个工具来源：`dsh-mcp-client` 把上游工具包成普通 `ToolDefinition`，公开名 `mcp__<server>__<raw>`，脏名字加 12 位哈希防碰撞；工具列表按「先取后换」整代切换，冲突就整代回滚。on-demand 模式只注册一个 loader 工具，模型要哪个加载哪个，注册在它自己的 Agent scope 里。连接断了由监督器退避重连并重新同步，会话被拒的调用会在新连接上重发一次。
