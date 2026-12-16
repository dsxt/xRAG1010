# pi-durable

> 口径：2026-12-16。源码行号按提交 `e8ec20291`（2026-11-10）阅读；对不上就按符号名搜。企业运行时怎么借用这些形状，见 `../06-运行时与Pi对照.md`。
> 文中「优秀设计」在 `00-地图与阅读顺序.md`。公开包版本以各包 `package.json` 的 `1.5.1` 为准。

## 深挖六：pi-durable（持久化运行时）

动机和「看得见的进度都已经提交」那条规则见优秀设计 17。这一章按当前源码把那条规则落到记录、存储、一次 turn 和崩溃恢复上。包版本以 `packages/durable/package.json` 为准，是 `1.5.1`（`CHANGELOG.md` 的 `[1.5.1] - 2026-11-09`）。README 标明 API 实验性，发版之间可以改。

### 定位

CLI 那条运行时把一轮放在进程里。`Agent` 持有 transcript 和两个队列，`runLoop` 在同一次调用里流式请求模型、执行工具、把 `toolResult` 推进内存数组；`SessionManager` 把已经形成的条目追加进 JSONL 树。进程死在模型请求或工具执行中途时，文件里有上一轮已经 `append` 成功的条目，这一轮的内存状态没有。

Durable 把同一件事拆成可重启的状态机。`Harness` 打开一份 `Storage`，上面是一个 `Session`：一条变更线，会话、entry、task、submission、document 都从这条线出去。一次回答是若干次已经存储的 commit。`pi.generation` 在 checkpoint 之间调模型，`pi.tool` 在记录执行意图之后才碰文件和进程。进程再打开同一份存储时，调度器从最后一条已存储的 checkpoint 继续；死在模型请求或 deferred poll 途中的那一次算失败的尝试，按 `settings.retry` 退避或结束。

它不管的事：

- 不画 TUI，不解析 CLI 参数，不读 `~/.pi/agent` 的会话树。
- 不实现各家模型 HTTP。模型调用走宿主传入的 `pi-ai` `Models`。
- 不自带远端机器。文件系统和 shell 的契约在本包；SSH daemon 在 `@earendil-works/pi-env`。
- 不拥有 Chord 对象的生命周期。它可以被一个 Chord 对象或 Cloudflare Durable Object 托管，自己仍是库。

依赖方向以各包 `package.json` 的 `dependencies` 为准。`@earendil-works/pi-durable` 依赖 `@earendil-works/chord`、`pi-ai`、`pi-codemode`、`pi-schema`、`pi-telemetry`。它不依赖 `@earendil-works/pi-env`。`@earendil-works/pi-env` 依赖 `chord` 和 `pi-durable`：远端环境实现本包定义的接口。`coding-agent` 的工具循环不经过这个包。

规格是 `packages/durable/docs/spec.md`，开头的 core rule 是：一次 Session commit 原子写入不可变 entry、完整 task 记录和 Chord 跟踪的 document；只有已提交的状态可被观察。标成 deferred 的 commit 可以在落盘前被看见（规格第 4.1 节）。Group commit 的设计说明在 `docs/group-commit.md`，语义已经进 `SessionImpl` 和 `Writer`。

### 文件地图

行数是文件总行数（含空行）。

| 文件 | 行数 | 职责 |
|---|---:|---|
| `src/types.ts` | 1449 | ID、entry、task、document、`Storage`、`Session` |
| `src/entries.ts` | 34 | 六个内置 entry kind |
| `src/documents.ts` | 208 | `defineDoc` / `defineDocFamily`，地址与迁移 |
| `src/tasks.ts` | 8 | `defineTask` |
| `src/timers.ts` | 79 | `SetTimer` 包装；Workers 里拒绝后台定时器 |
| `src/session/session.ts` | 2105 | 变更线、延迟提交、发布、缓存 |
| `src/session/writer.ts` | 361 | 把已准入的 commit 打成一批 `Storage.commit` |
| `src/session/transaction.ts` | 1300 | 事务草稿、`holdable` |
| `src/session/keys.ts` | 275 | 未发布写入的冲突 key |
| `src/harness/harness.ts` | 612 | `Harness.open`、`buildEnv`、`resume` |
| `src/harness/submissions.ts` | 317 | `submit` 准入 |
| `src/harness/generation.ts` | 1197 | `pi.generation` |
| `src/harness/compaction.ts` | 519 | `pi.compaction` |
| `src/harness/tool.ts` | 1146 | `pi.tool`、结果 entry、嵌套调用 |
| `src/harness/scheduler.ts` | 3193 | 预约、恢复、sleep、重启计数 |
| `src/harness/live.ts` | 452 | `pi.live` |
| `src/harness/agent.ts` | 390 | `pi.agent` 与默认策略 |
| `src/env/index.ts` | 380 | `ExecutionEnv` |
| `src/env/node.ts` | 1235 | `NodeExecutionEnv` |
| `src/codemode/codemode.ts` | 1043 | 可重放的 QuickJS 工具 |
| `src/tool-search/tool-search.ts` | 105 | `tool_search` |
| `src/storage/sqlite/migrations.ts` | 138 | SQLite 表，schema version 2 |
| `src/storage/jsonl/storage.ts` | 965 | `main.jsonl` 加 sidecar |
| `src/storage/store/storage.ts` | 576 | Chord store 上的 `Storage` |
| `docs/spec.md` | 6571 | 规范性规格 |
| `docs/group-commit.md` | 297 | 组提交设计 |
| `packages/env/src/remote-env.ts` | 976 | `RemoteExecutionEnv` |

测试集中在 `packages/durable/test/`。存储还有 memory、IndexedDB；它们实现同一份 `Storage` 契约，下面只展开 SQLite、JSONL 和 Chord store 的布局差异。

### 核心数据结构

#### ID 和四类表记录

ID 在类型上是带 brand 的 `number`，品牌只存在于编译期。内存、JSON、JSONL、SQLite 里都是普通安全整数。`Seq` 是另一次 brand，防止把实体 ID 当成文档的提交点（`src/types.ts:20-39`）。根会话固定是 `ROOT_CONVERSATION_ID = 1`（`src/types.ts:42`）。SQLite 初始化把 `next_id` 写成 `'2'`、`next_seq` 写成 `1`（`src/storage/sqlite/migrations.ts:20`），所以 1 留给根会话。`Storage.mintId` 的契约是：返回值大于本次打开以来 mint 过的每一个 ID，也大于已存储的每一个 ID，重开之后仍然成立（`src/types.ts:1359-1364`）。

一次 `StorageWrite` 只能是这几类（`src/types.ts:914-930`）：`conversation`、`entry`、`task`、`submission`，以及 `document.create` / `document.copy` / `document.change` / `document.retire`。表记录整行替换；文档是「化身记录 + base 或 delta」。

`ConversationRecord` 把两件容易混的事拆开（`src/types.ts:429-441`）：

- `parent` 是 fork 的历史：父会话 ID 和那条可见的 `at` entry。子会话的模型上下文先走自己的 entry，再沿父链走到 `parent.at`。
- `owner` 是任务归属：哪个任务创建了这个会话。它用于子树 abort 和 idle 遍历，规格写明它不是访问控制能力。任务结束后这条边还在。

创建会话时调用方给的是 `ConversationOwnership`（`ownerless` 或一个 `taskId`）。Session 自己从任务记录推出持久化的 owner 对，调用方不手写那一对。

#### Entry：不可变，模型只看 `model`

```ts
// packages/durable/src/types.ts:460-475
export type EntryRecord = {
	readonly id: EntryId;
	readonly conversationId: ConversationId;
	readonly kind: string;
	readonly model?: readonly Message[];
	readonly data?: JsonValue;
	readonly head?: EntryId;
	readonly edits?: readonly ContextEdit[];
	readonly byTaskId?: TaskId;
};
```

`kind` 是应用判别符。`model` 才进模型上下文；没有 `model` 的 entry 是展示或记账。`data` 给视图和扩展。`head` 把之后的活动上下文起点改到某个 entry（`"self"` 在草稿里表示新 ID）。`edits` 只改更早 entry 对模型的贡献：`omit` 或 `replace`，不改存储里的旧行。`byTaskId` 是写出这条 entry 的任务。Entry ID 在整个 Session 内有序，提交之后不改、不复用（规格不变量 5）。

内置 kind 在 `src/entries.ts`：

| kind | `model` | 谁写 |
|---|---|---|
| `pi.user` | `[UserMessage]` | submission |
| `pi.assistant` | `[AssistantMessage]`，任何 stop reason | generation |
| `pi.system` | `[SystemMessage]`，`content` 恒为 `""` | generation |
| `pi.tool-result` | `[ToolResultMessage]`，`data.diagnostics` | tool 任务；未提供的调用也由 generation 侧的工具任务写 |
| `pi.reset` | 没有，或 handoff 的 `[UserMessage]`；`head: "self"` | `reset()` 和工具的 `handoff` |
| `pi.compaction` | 包好的摘要 `[UserMessage]`，`head` 是第一条保留的 entry | compaction 任务 |

规格要求 Durable 写的 system 消息 `content` 始终是 `""`。提示的每一段，包括 preamble，都是具名 section，从会话的 agent 解析出来。重放全部 `pi.system` 得到当前提示和工具集，和 CLI 把差量写进 system 消息是同一份 pi-ai 契约，载体换成了 entry。

活动转录的算法在规格 2.1，实现给 `Conversation.context()`。要点：找截止点之前最新的 `head`，从 `head` 指向的 entry 扫到截止点；同一目标上最新的 edit 获胜；若存在 head entry `H`，上下文是 `H` 加上范围内其余非 head entry。然后把每个 assistant 的 tool result 按 tool call 顺序挪到它后面，给没有结果的 call 合成错误结果（fork 切掉、尾巴被打断），丢掉没有对应 call 的 result，并排除没有 `model` 的 entry，以及 `stopReason` 为 `aborted`、`error`、`deferred` 的 assistant。第一条 system 在特定条件下被移到最前，避免后面的工具变更把整段 prompt cache 打掉。存储顺序和 `contributions` 仍是提交顺序。UI 看的会话视图是另一条窗口，默认最新 50 条、上限 100，head 标记留在原位；模型上下文必须走 `context()`，不能把视图窗口当提示。

发给模型的是推导后的 `Message[]`。`pi.live`、`pi.inbox`、`pi.agent`、`pi.usage`、任务 checkpoint、工具参数的修复结果都不进请求体。模型看见的工具列表是转录里 system 消息折出来的声明；真正能执行的集合在当时的 registry 和 `pi.agent` 里，工具任务执行时再解析。

#### Document：Chord 草稿，三种 scope

`defineDoc` 只做校验并包住定义（`src/documents.ts:54-57`）。`kind` 和 `version` 是协议。`checkpointWhen` 决定这次普通变更存成完整 base 还是 delta。`migrate` 在读到更旧版本时跑。

`DocumentRecord` 是一次化身（`src/types.ts:769-805`）：`id` 永不复用，`createdAt` / `retiredAt` 是 `Seq`。地址是 `kind + scope + 可选 family key`。scope 三种：

- `session`：整份存储一份。
- `conversation`：必须声明 `history` 和 `fork`。`history: "latest"` 只留当前值；`"rewindable"` 保留按 entry 回放所需的历史。`fork` 决定子会话初始值：`"initial"` 用定义的初值，`"current"` 抄当前，`"asOf"` 抄 fork 切点（仅 rewindable）。
- `task`：跟着任务，任务进入 `terminal` 时化身退休。

内置文档和它们的持久化语义：

| kind | scope | history / fork | version | 里面有什么 |
|---|---|---|---|---|
| `pi.agent` | conversation | rewindable / asOf | 1 | 模型名、thinking、扩展名、工具过滤、`cwd`、`maxTurns`、本会话 compaction。`checkpointWhen` 恒为 true，每次变更都是 base（`src/harness/agent.ts:46-54`） |
| `pi.provider` | conversation | latest / initial | 1 | `{ sessionId }`，UUIDv7。fork 和子会话拿新的，不抄父级（`src/harness/provider.ts:12-20`） |
| `pi.live` | conversation | latest / initial | 3 | 运行控制与展示：`run`、`generation`、`tools`、`nestedTools`、compaction、`runFailure`（`src/harness/live.ts:195-224`） |
| `pi.inbox` | conversation | latest / initial | 1 | 等待边界的队列（`src/harness/inbox.ts:22-30`） |
| `pi.usage` | conversation | latest / initial | 1 | 按模型、按工具累加的 usage（`src/harness/usage.ts:15-23`） |
| `pi.tool.nested-call` | task family | 随任务退休 | 1 | 一次嵌套调用的 `taskId` 和结果 |
| `pi.codemode.run` / `journal` | task | 随任务退休 | 1 | 脚本起点和日志 |
| `pi.codemode.store` | conversation | rewindable / asOf | 1 | `store()` / `load()`，64 个 delta 后打 base |

`pi.agent` 存的是名字和选项，不存工具函数。每次使用时 `resolveAgent` 用当前 registry 快照把名字解析成可执行工具（`src/harness/harness.ts:278-288`）。Registry 本身不落盘。所以换扩展代码之后，新工作用新快照；正在跑的任务保留预约时的那份定义，对不上就 blocked。

`pi.live` 的 `checkpointWhen` 在「没有 generation、也没有 status 为 `running` 的工具槽」时存 base（`src/harness/live.ts:220-223`）。空闲、把一轮交给工具、以及工具之间，delta 链最多跨一个 generation 或一轮并行工具。嵌套调用的完整结果在调用方的 `NestedCallDoc`，不在 `pi.live`。`fork: "initial"` 让 fork 从空的 live 状态开始，不会继承父会话正在跑的 run。

`LiveState` 里要分清持久化和展示。`run`、`runFailure`、槽的 `status` / `taskId` / `entry` 是控制状态，后续 commit 会读它们。`generation.message` 和槽的 `output` 是节流的进度，用 deferred commit 写，崩溃可以丢掉最多一个 `persistWithinMs` 窗口。版本 3 的 `migrate` 给旧 run 补 `turns: 0`，并把 compaction 上的 `reason` 改名为 `trigger`（`src/harness/live.ts:205-214`）。

`AgentState` 的字段全部可选（`src/harness/types.ts:464-496`）。`modelTools` 决定模型能看见谁：缺省是已启用且非 deferred 的工具；数组是精确列表，可以包含 deferred；对象则是「非 deferred 减去 `remove`，再按 `add` 接上 deferred」。`tool_search` 的 `control.addTools` 写的就是这个 `add`。`cwd` 是环境文件系统里的目录，交给 `HarnessOptions.env`，不是本进程的 `process.cwd()`。

#### Task：整份记录替换的状态机

`TaskState` 六个 `status`（`src/types.ts:660-704`）：

- `pending`：可被预约，带完整 `checkpoint`。
- `running`：一次内存中的 invocation 占着它。持久化的仍是 checkpoint，不是调用栈。
- `waiting`：没有 invocation，直到 `on` 里的任务都 terminal，再从 `checkpoint` 继续。`policy` 是 `failFast` 或 `allSettled`。
- `sleeping`：没有 invocation，直到 `HarnessOptions.now` 的毫秒时钟到达 `until`。abort 标记不会干等这个时间。
- `completing`：结果已经决定，下面还有普通的活着的子工作，不再跑代码。
- `terminal`：永久回执。checkpoint 和 memos 都不再保留。

`defineTask` 要求 `initial`、按 `phase` 穷尽的 `phases`，以及 `abort`（`src/types.ts:366-388`）。每个 phase 必须通过 `runtime.commit` 留下一个新 checkpoint、一次等待、一次 sleep，或一个终态。phase 函数自己 return 而不提交进度，任务会 fault。phase 从顶部重跑，所以等待不能写在 phase 中间：等待点就是这次 commit 的 `waiting` 或 `sleeping`。

记录上还有调度字段（`src/types.ts:707-748`）：`kind`、`version`、`input`、`owner`、`background`、`abortRequested`、`abortReason`（目前只有 `"restart"`）、`abandonOnRestart`、`startedAt`、`endedAt`、`restarts`、`trace`、`links`。活着的任务可以有 `memos`，先写赢。`restarts` 是连续被崩溃、驱逐或重置打断、且期间没有自己改过状态的次数。`close()` 不算崩溃，不加这个计数。

内置任务：

| name | version | 输入 | checkpoint 的 phase |
|---|---:|---|---|
| `pi.generation` | 2 | `{}` | `prepare`、`request`、`retry`、`poll`、`tools`、`finish`、`drain` |
| `pi.tool` | 3 | `model`（assistant entry + callId，可带 `unoffered`）或 `nested` | `call`，然后 `execute` |
| `pi.compaction` | 1 | 触发原因 `threshold`、`overflow` 或 `compact()` | `select`、`summarize`、`retry` |

`pi.tool` 的 `execute` checkpoint 是执行前的意图：最终参数和 `replay: "safe" | "unsafe"`（`src/harness/tool.ts:85-88`）。默认 `unsafe`。

Submission 是另一张表，不是任务。`type` 为 `input`、`write` 或 `continue`；`status` 为 `queued`、`placed`、`done`、`unanswered`（`src/types.ts:508-601`）。`continue` 没有 entry，也不会 `queued`。同一会话里 `requestId` 再次提交返回已有记录。`trace` 是遥测 carrier，可选，不单独做存储迁移。

#### 定时器没有自己的表

任务的睡眠是 `TaskRecord.state` 里的 `{ status: "sleeping", until, checkpoint }`。恢复不靠进程内的 `setTimeout` 句柄。句柄只存在于这次打开的 Harness：调度器用 `SetTimer` 在最早的 `until` 上武装一个前台定时器，到点把到期任务放进可运行集合（`src/harness/scheduler.ts:1806-1825`）。`HarnessOptions.now` 默认 `Date.now`。睡眠期限存在这份时钟上，所以打开同一存储的每个进程必须用同一时钟。

`nativeTimer` 是默认 `setTimer`：超出 `setTimeout` 上限 `2_147_483_647` 就分段等；`background: true` 的定时器会 `unref`，并且在 Cloudflare Workers 里直接返回 `undefined`（`src/timers.ts:7-36`）。`hostTimers` 把前台定时器的拒绝或抛错回退到 `setTimeout` 并报告一次；后台定时器抛错就报告并放弃，内存改到以后的 commit 再释放（`src/timers.ts:51-78`）。带 `onWake` 时，Harness 不为睡眠武装自己的定时器，只在 `wake()` 变化时告诉宿主：`active` 表示现在有任务能跑或正在跑，`at` 是最早的睡眠。宿主自己保 alarm 并在触发时 `resume()`。README 里的 Durable Object 示例在 `active` 时还会加 60 秒心跳，因为进程在落地恢复之前死掉必须再被叫醒。

Node 的文件系统、文件监视和图片 worker 用自己的定时器，不走 `SetTimer`。它们不是 Session 的持久状态。

#### 存储里这些东西怎么摆

SQLite（schema version 2）把索引列和整份 JSON 分开。`entries` 的列是 `id`、`conversation_id`、`head`、`commit_seq`、`record`（`src/storage/sqlite/migrations.ts:33-41`）。`tasks` 的列是 `id`、`conversation_id`、`kind`、`status`、`abort_requested`、`background`、`record`。version 2 重建这张表，是为了让 `status` 的 CHECK 包含 `sleeping`；SQLite 不能原地改 CHECK（`src/storage/sqlite/migrations.ts:91-106`）。`documents` 存化身，`document_revisions` 以 `(document_id, seq)` 为主键，`kind` 是 `base` 或 `delta`，`content` 是 JSON。全局 `record_ids` 保证五种记录共用一个 ID 空间。表前缀可以加，迁移和查询都走 `createSqliteSchema`。

JSONL 目录的事实来源是 `main.jsonl` 里的 commit 标记：`{ format: 1, type: "commit", seq, writes }`（`src/storage/jsonl/storage.ts:47-52`）。conversation、entry、submission、`document.retire`，以及已经 `terminal` 的 task，整行写在标记里。还活着的 task 把完整记录写到 `task-<id>.jsonl`，标记里只留 `{ type: "task.sidecar", id, ordinal }`（`src/storage/jsonl/storage.ts:504-512`）。文档的 base/delta 同样进 `doc-<id>.jsonl`。一次 `commit()` 先写受影响的 sidecar，再把这批标记一次追加进 `main.jsonl`（`src/storage/jsonl/storage.ts:323-324`）。标记没写上，这次提交就不算数；可写打开会截掉撕开的最后一行。任务进入 `terminal` 后，它的 sidecar 被替换成空文件（`src/storage/jsonl/storage.ts:582-588`）。`history: "latest"` 的文档，以及非会话 scope 的文档，在写入新 base 时用这份 base 替换 sidecar；rewindable 的会话文档保留历史（`src/storage/jsonl/storage.ts:127-128`、`576-580`）。`fsync` 默认关。`{ readOnly: true }` 不创建、不截断、不回收，`commit()` 抛 `JsonlStorageReadOnlyError`。可写打开会修文件，可能截掉另一个进程刚追加的行，所以只看的进程必须用只读打开。`HarnessOptions.readOnly` 到不了存储的 open。

`StoreStorage` 把同一份记录放进 Chord store（`src/storage/store/storage.ts:1-3`）。表行用 `defineTable`：`record_ids`、`conversations`、`entries`、`entry_heads`、`tasks`、`submissions`，索引列加一个 `json` 单元格装着整份记录（`src/storage/store/tables.ts:14-75`）。缺席的 owner 用 `0`，缺席的 `request_id` 用 `""`，因为索引列不能是 optional，而 Durable 的 JSON 字符串编码一定以 `"` 开头。文档不进这些表，进 store 的 documents 引擎，命名空间是 `session`、`conversation:`、`task:`（`src/storage/store/documents.ts:29`）。ID 用 store 那一个分配器。`close()` 不关 store，store 归应用。

三种后端对 Session 的契约相同：`commit(batches, receive, context)` 按顺序持久化多批，每批自己的 seq，对着前面几批留下的状态做检查；Durable 自己的检查拒绝某一批时，前面的批已经持久，这一批和后面的不写；驱动或 I/O 失败则整次调用拒绝，拒绝前已经 `receive` 过的回执仍然算数（`src/types.ts:1333-1349`）。`receive` 是持久回执，发布在 Session 里稍后发生。

### 关键流程

#### 提交：先持久，再可见；延迟提交是唯一的提前可见

规格不变量 1 到 3（`docs/spec.md:59-76`）：一次 commit 对所有记录和文档原子；存储调用落定之后按变更线顺序发布，即便这次调用随后 reject，已经持久的部分仍发布；存储失败之前没持久的，什么都不发布。Session 一旦失败，之后不再发布。已经持久但没轮到发布的，重开后恢复。延迟提交在内存采纳时就给 watch 和会话视图，`observeCommits()` 要等它真正存储。

不变量 4：外部效果不在 Session 的变更事务里执行。commit 回调里只能做内存中的 JSON 变更和排队要写的记录。bash、模型 HTTP、QuickJS 都在回调返回、状态已经（或即将）提交之后跑。不变量 7：变更线一次只跑一个回调的同步段；它们的存储调用重叠。回调观察不到未发布的写入：第一次读或写那个 key 时，等到该 commit 存储并发布。

`SessionImpl` 的类注释把 group commit 写成操作顺序（`src/session/session.ts:204-211`）：回调和结算在线上跑完，有写入的 commit 做逻辑准入，线就可以接下一个。`Writer` 在没有在途调用时，把已经准入的部分一次 `Storage.commit`。发布仍按线序，两笔之间隔一个 macrotask，这样前一笔 resolve 的等待的延续，先于下一笔的发布开始。延迟提交是没有 `writes` 的 part，排在它前面的 part 发布之后才在内存里采纳。

冲突 key 在 `src/session/keys.ts`。任务记录是 `task:<id>`，会话是 `conv:<id>`，单条 entry 是 `entry:<id>`，一次会话的追加是盲写 key `entry-append:<id>`（追加彼此不冲突，但和「读最新 entry」冲突）。文档地址是 `doc:<addressId>`。调度器用 `owned:`、`roots`、`intent`。扫全表的读触摸 `*`，和任何未发布写入冲突。盲写只和该 key 的读冲突，不和另一个盲写冲突。

延迟提交的门槛在 `Transaction.holdable`：

```ts
// packages/durable/src/session/transaction.ts:809-825
holdable(): { readonly loaded: LoadedDocument; readonly ops: readonly Op[]; readonly base: boolean }[] | undefined {
	if (this.#writes.some((write) => write.type !== "document.change")) return undefined;
	const held = [];
	for (const plan of this.#plans) {
		const { content, change } = plan;
		if (content === undefined && !plan.retire) continue;
		if (plan.retire || change?.loaded === undefined || content?.type !== "document.change") return undefined;
		const { loaded, prepared, version } = change;
		const record = loaded.record;
		if (record.scope.kind !== "conversation" || record.history !== "latest" || record.fork !== "initial") {
			return undefined;
		}
		if (loaded.storedVersion !== version) return undefined;
		held.push({ loaded, ops: prepared.ops, base: content.content.kind === "base" });
	}
	return held;
}
```

调用方传了 `{ persistence: { kind: "deferred" } }`，并且这次只改已经存在的、`history: "latest"` 且 `fork: "initial"` 的会话文档，才会走持有路径（`src/session/session.ts:1119-1133`）。创建、退休、迁移、entry、task、rewindable 文档，都会让这次变成立即存储。持有的变更钉在缓存里，和下一次读或写该文档的 commit 一起落盘，或在文档离开内存、`close()`、以及 `withinMs` 到期时落盘。默认 `withinMs` 是 `settings.progress.persistWithinMs`，即 1000（`src/harness/agent.ts:36-40`，`src/session/session.ts:182`）。`pi.live` 的流式正文和工具输出用 `PROGRESS_COMMIT`（`src/harness/live.ts:231-236`）。watch 马上看得见；`observeCommits()` 只在存储后看到，并且看到的是实际存储的内容。崩溃丢掉还拿在手里的窗口。流在第一次存储之前就死掉，则没有 aborted entry，这次尝试的 usage 也不记。

背压：结果还没送达的已准入 job 最多 `MAX_OUTSTANDING = 256`（`src/session/session.ts:122`）。读缓存返回的任务、会话、entry 是冻结对象，就地改会抛。正常一轮不再为了读存储：最近的记录、每个会话的最新 entry、活任务的文档、运行中会话的上下文范围都留在内存里。

存储错误对这次打开的 Session 是致命的。第一次失败让后续调用变成 `SessionFailed`，必须重开。回调自己的校验错误只拒绝这一笔。

#### 一次 turn：从 submit 到下一轮 generation

空闲会话上 `submit({ type: "input" })` 在同一次 commit 里做完准入（`src/harness/submissions.ts:312-316`）：追加 `pi.user`（或调用方给的非 `pi.` kind），submission 成为 `placed`，`startRun` 创建会话拥有的 `pi.generation`，并写上 `pi.live.run`。`run` 的形状是 `{ taskId, inputs, turns: 0, first }`（`src/harness/generation.ts:1172-1182`）。`first` 是这条 user entry。

忙的会话把 input 放进 `pi.inbox`。默认 `whenBusy` 走 follow-up；`"steer"` 进 steer 模式；`"reject"` 抛 `ConversationBusy` 且不写。空闲时 `whenIdle: "reject"` 抛 `ConversationIdle`。`continue` 只在空闲时准入，不排队，也不写 user entry；失败 run 留下的队列项先被 final 边界放置，再和这次 continue 一起进新 run（`src/harness/submissions.ts:264-273`）。已知 `requestId` 直接返回旧 submission。

边界在 `applyBoundary`（`src/harness/inbox.ts:71-77`）：先放 write，再放 user。`postTools` 放 write 和 steer（`one-at-a-time` 时只取最老一条 steer）；`final` 再放 follow-up。带 `head: "self"` 的 write 是 reset，会把 `postTools` 提升成 `final`。队列模式默认都是 `one-at-a-time`（`src/harness/agent.ts:82-83`），和 CLI 的队列默认相同，但队列在 `pi.inbox` 里，重启还在。

`pi.generation` 从 `{ phase: "prepare", attempt: 1 }` 开始（`src/harness/generation.ts:164-167`）。调度器预约后把记录改成 `running`，然后调用 `phases[checkpoint.phase]`（`src/harness/scheduler.ts:2236-2243`）。一次 invocation 可以连着跑多个 phase，直到 commit 出 `waiting`、`sleeping` 或 `terminal`。每个 phase 前都在线上再看一次这条记录还该不该继续。

`prepare`（`src/harness/generation.ts:182-267`）：

1. `restarts` 已经到 `restartLimit` 就结束 run，原因 `restart_limit`。
2. 解析 `pi.agent` 里的模型。没有模型，run 以 `no_model` 结束。
3. 若上次为了溢出或阈值压过缩，先看那个 compaction 任务的结果。失败则 `model_error`。
4. `runtime.context` 取活动消息。最后一条非 system 既不是 user 也不是 toolResult，则 `nothing_to_answer`，不发请求。空会话和「已经答完再 continue」走这里。
5. 渲染 section，规划要追加的 `pi.system`。估算 token 超过 `contextWindow - reserveTokens`（默认 reserve 16384，与 CLI 的阈值同形）且找得到切点，就创建 compaction 子任务并 `waiting`，checkpoint 仍是 `prepare`，带上 `compacted` 和 `threshold: true`。超过 `backgroundTokens`（默认 32768）且当前没有 compaction，则在同一次进入 `request` 的 commit 里另起一个不阻塞的 compaction。
6. 否则追加 system entry，checkpoint 变成 `request`，钉死这次的 `model`、`thinkingLevel`、`streamOptions` 和 `cutoff`。

`request`（`src/harness/generation.ts:269-306`）：若 `task.restarts !== undefined`，不重发，走 `interrupted`。否则用 deferred commit 把 `pi.live.generation = { attempt }` 写上，并 `convertPartial`：若 `pi.live.generation.message` 里还有半截回答，就复制出来，把 `stopReason` 改成 `"aborted"`，作为 `pi.assistant` 追加（`src/harness/generation.ts:668-672`）。这一笔因为追加了 entry，不再是延迟提交。然后 `beforeRequest` 钩子可以换消息，`streamResponse` 在事务外打模型。`sessionId` 来自 `pi.provider`，旧会话在第一次请求前补一条迁移 commit。

流式 partial 最多每 `progress.partialIntervalMs`（默认 100 毫秒）一笔，且同时只有一笔在飞，走 `PROGRESS_COMMIT`。`streamResponse` 的 `finally` 停掉节流并等那笔 commit，避免结果落地之后还有过期 partial 写进来。每一笔只追加自上次以来新长出来的 text 和 thinking，并套用这段时间里参数 JSON 的增量（`src/harness/generation.ts:690-695`）。工具运行中的 stdout 用另一档 `outputIntervalMs`，同样默认 100 毫秒，写进槽的 `output`。这些字符串不进模型请求；模型要等工具任务把 `pi.tool-result` 提交之后，下一轮 `prepare` 才读得到。

`classify` 在模型消息结束时一次 commit（`src/harness/generation.ts:765-805`）：

- `stopReason === "deferred"`：checkpoint 变成 `poll`，状态 `sleeping`，直到 `pollAt`。默认再等 5000 毫秒，且严格晚于上一次 poll。
- `stopReason === "toolUse"` 且 content 里有 tool call：`startToolRound`。
- `stop`、`length`，以及没有 tool call 的 `toolUse`：`answer`。整条 assistant 追加进转录，这个 generation 进入终态。`length` 里夹着的 tool call 不会创建 `pi.tool`。之后若这些 call 还出现在模型上下文里，规格 2.1 第 8 步会给没有结果的 call 合成错误结果。
- 上下文溢出且还没为它压过缩：追加这条失败 assistant，`waiting` 一个 overflow compaction，回到 `prepare`。
- 可重试的 `error`，且 `attempt <= maxRetries`（默认开启，最多 3 次，基数 2000 毫秒，封顶 60000）：`sleeping` 在 `retry`。溢出不重试。
- 其余：run 以 `model_error` 结束，输入 `unanswered`。

`answer` 还可以被 `onYield` 接成同一 run 的下一次 generation（turn 计数清零），或在选了 `afterRun` 时进入 `finish`。`finish` 再问钩子要子任务，`drain` 等它们 terminal。回答 entry 和输入的 `done` 在进入 `finish` 之前就提交了，所以 `Submission.wait()` 在 after-run 任务还在跑时已经 resolve。`pi.live.run` 仍在，会话仍忙。

工具轮在 `startToolRound`（`src/harness/generation.ts:1019-1065`）一次 commit 里完成：追加 assistant（并记 usage），给每个 call 建 `pi.tool`，owner 是这个 generation。`settings.toolExecution === "sequential"`，或者这批里某个已提供的工具 `executionMode === "sequential"`，就只创建第一个任务，其余 callId 留在 checkpoint 的 `pending` 里，槽是 `pending` 且还没有 `taskId`。否则全部创建，generation `waiting`，`policy: "allSettled"`。`pi.live.run.turns` 加 1。未出现在当时 system 工具声明里的名字带 `unoffered: true`，任务不解析名字，直接以 `tool_unavailable` 结束。

`tools` phase 在 `pending` 空了之后 `finishToolRound`（`src/harness/generation.ts:1074-1151`）：

- 每个已完成结果的 `control.terminate` 都为 true，且至少有一个槽，才结束本轮不再请求模型。
- 最后一个 `handoff` 写一条 `pi.reset`（`head: "self"`，model 是交接文本）。同一 run 继续，队列里的 write 和 steer 落在新上下文里。`terminate` 才是不再请求模型的办法。
- `turns >= maxTurns` 时，这一轮的工具已经跑完，run 以 `turn_limit` 结束。`afterFailedRun` 决定后面的队列。`continue` 可以在这些 tool result 上接着跑。
- 队列里的 reset 让本轮以 `reset` 无回答结束。
- 都不是：删掉工具槽，`handOver` 把 `pi.live.run.taskId` 交给新的 `pi.generation`，旧任务 `completed`，结果 entry 是那条带 tool call 的 assistant。

`afterTools` 钩子在这次决策 commit 之前跑。`addTools` 写进 `pi.agent` 的 `tools` 和 `modelTools`，下一次请求才提供它们。

一次会调用工具的回答，提交顺序是：

```mermaid
sequenceDiagram
  participant Host
  participant Session
  participant Gen as pi.generation
  participant Tool as pi.tool
  Host->>Session: submit(input)
  Session->>Session: pi.user, submission placed, 创建 generation
  Gen->>Session: prepare 追加 pi.system, checkpoint request
  Gen->>Gen: 事务外 streamResponse
  Gen->>Session: assistant 与 pi.tool 任务, waiting
  Tool->>Session: checkpoint execute
  Tool->>Tool: 事务外 execute
  Tool->>Session: pi.tool-result, 任务 terminal
  Gen->>Session: finishToolRound 交接或结束 run
```

图里每条进 Session 的箭头都是一次逻辑 commit。`streamResponse` 和 `execute` 中间还可以有延迟的 partial 或工具输出，它们先改内存里的 `pi.live`，再被后一笔立即 commit 卷进存储。

模型看见的工具结果是 `pi.tool-result` 的 `model[0]`，一条 `ToolResultMessage`。`appendToolResult` 把 `output` 抄进 `content`，若有 diagnostics，再追加一块文本，包在 `<harness>` 里，每行是 `[severity] message`（`src/harness/tool.ts:1071-1098`）。同一份 diagnostics 结构放在 entry 的 `data` 里，给视图和钩子，不另做一条模型消息。`details` 写在 `ToolResultMessage.details` 上。发给供应商时，Anthropic 的 `convertToolResult` 只带 `content`、`tool_use_id` 和 `is_error`（`packages/ai/src/api/anthropic-messages.ts:1605-1611`），OpenAI completions 只把文本 content 拼进 `role: "tool"` 的消息（`packages/ai/src/api/openai-completions.ts:1409-1423`）。`usage` 同时加进 `pi.usage.tools[工具名]`，类型注释写明它不计入主上下文的用量账（`packages/ai/src/types.ts:655-656`）。`isError` 来自结果。嵌套调用不写这条 entry：结果进调用方的 `NestedCallDoc`，父工具自己的 `output` 才是模型在 `pi.tool-result` 里看见的脚本输出。

发布顺序和存储顺序再差一个 macrotask。`Writer` 在存储调用落定后，按线序逐 part 发布，两笔之间隔一个 macrotask，让前一笔 resolve 的等待先跑（`src/session/writer.ts:194-199`）。读缓存先吃进这批写入，然后内存采纳、遥测、Session 自己的观察者（文档 watch、会话视图、任务图、调度器、`wait`）。`observeCommits()` 再晚一个 microtask，排在这批 commit 所 resolve 的等待和所触发的 abort 之前。watch 监听和 `onWake` 与 `observeCommits` 没有相对顺序。延迟 part 没有 seq，在它前面的 part 都发布之后才采纳；`observeCommits` 要等它后来真正存储。Session 自己的观察者若在发布时抛错，这笔仍然持久，Session 在 `Storage.commit` 返回之后失败。若存储在采纳之后又拒绝了同一笔，以存储错误失败 Session，观察者的异常另报 `listener_error`。

失败 run 的默认 `afterFailedRun` 是 `"keep"`（`src/harness/agent.ts:86`）：排在后面的输入一直等到下一次新输入。`"continue"` 像答完一样开下一 run；`"withdraw"` 把它们结算成 `unanswered`，原因 `run_failed`。`pi.live.runFailure` 留到下一 run 开始才删，空闲不能再靠「`pi.live` 是不是 `{}`」判断。

`docs/group-commit.md:11` 量过：正常一轮、调用一个工具，存储 12 次 commit。延迟提交把「槽变成 `running`」和「generation 的 attempt」并进下一笔，否则是 14 次（`CHANGELOG.md` 1.5.0 的进度条目）。一次 `Storage.commit` 调用可以带走好几笔逻辑 commit。沿上面的函数，会立即存储的点包括：准入 `pi.user` 并创建 generation；`prepare` 写入 `pi.system` 并进入 `request`；`classify` 追加带 tool call 的 assistant 并创建 `pi.tool`；工具提交 `execute` 意图；工具结算 `pi.tool-result` 并让任务 terminal；`finishToolRound` 交接或结束 run；下一轮 `prepare`；最终 `answer`。partial 和槽输出不各算一笔存储，除非窗口到期或下一次读 `pi.live` 把它们卷进去。`convertPartial` 追加 entry 的那一次会把还拿在手里的 partial 一起变成立即提交。这张清单是这些函数的落点，不是把 12 拆成八步。

#### 压缩是另一个任务

`pi.compaction` 版本 1，phase 是 `select`、`summarize`、`retry`（`src/harness/compaction.ts:59-62`、`116-119`）。`select` 在活动上下文里找切点。`summarize` 在事务外向模型要摘要，系统提示要求只输出结构化摘要、不要接着对话（`src/harness/compaction.ts:74-76`）。失败则 `sleeping` 在 `retry`。摘要 entry 的 `model` 是包在固定前后缀里的 user 文本，`head` 指向第一条保留的 entry，`data.reason` 是 `threshold`、`overflow` 或手动 `compact()`。

generation 自己创建并 `waiting` 的那次是阻塞的：compaction 直接追加摘要。会话拥有的后台 compaction 不阻塞当前请求，摘要通过一次 write submission 放进转录（`src/harness/compaction.ts:111-114`）。阈值和 CLI 的公式同形，默认 `reserveTokens` 16384、`keepRecentTokens` 20000，另加 `backgroundTokens` 32768（`src/harness/agent.ts:29-34`）。切点、摘要格式和「旧 entry 仍在表里」与 CLI 的压缩树是两套代码。CLI 在 `coding-agent` 的 `core/compaction/` 追加 `CompactionEntry`；这里追加的是 kind 为 `pi.compaction` 的 Durable entry。

#### 工具 checkpoint 和崩溃恢复

`pi.tool` 的 `call` phase 把解析、校验、`beforeTool` 和执行意图放在同一次调度里（`src/harness/tool.ts:148-199`）：

1. 从 assistant entry 读出 call。嵌套调用的 call 在任务输入里，因为没有 entry 持有它。
2. 找不到工具、参数不合法、或 `beforeTool` 给出 `block`：不执行，写错误结果，仍跑 `afterTool`。
3. 用 deferred commit 把槽标成 `running`。嵌套槽上的 `arguments` 换成修复、钩子和强制转换之后的值。
4. 再一次立即 commit，checkpoint 变成 `{ phase: "execute", arguments, replay }`。这一笔返回之后才 `run()`。

所以「已经决定要执行」是持久的。「进程正停在 `execute()` 里」没有单独的状态。`execute()` 里的 bash 或写文件发生在事务外。进度输出再以 deferred commit 写进槽。

phase 返回时，checkpoint 必须已经变了。调度器把返回后的 checkpoint 和进入 phase 时的那份做 `jsonEqual`，相同就 fault，文案是 `returned without durable progress`（`src/harness/scheduler.ts:2332-2336`）。`waiting`、`sleeping`、`terminal` 都算离开了原来的 running checkpoint。另有一条独立规则：任务自己提交的状态若和当前状态不同，`restarts` 清零；原样再提交一次相同 checkpoint 则不清零，注释举的例子就是「效果发生前再写一次意图」（`src/harness/scheduler.ts:2489-2492`）。因此 `call` 里那次改成 `execute` 的提交会把崩溃计数清掉，随后死在 `run()` 里，下次打开从 0 加到 1。若 phase 只把同一个 `execute` checkpoint 再写一遍就返回，任务会 fault，而不是再执行。

等别人的任务也不能形成环。`waiting` 的 `on` 必须是已存在的任务；`failFast` 只能等自己拥有的任务。等待图的边是「等到谁」加上「活着的普通子工作」，自己等自己、或等一个正 holding 自己的 owner，都是环，提交会被拒绝（`src/harness/scheduler.ts:2495-2501`）。abort 处理函数不能 `waiting`。返回 `terminal` 时若下面还有活着的子工作，记录先写成 `completing`，子工作结束才变成 `terminal`（`src/harness/scheduler.ts:2480-2487`）。`completing` 不再跑 phase 代码。

恢复只进入 `execute` phase（`src/harness/tool.ts:201-227`）。存储的 `replay` 和当前工具注册的 `replay` 都是 `"safe"` 时，清掉槽上的旧进度，再 `run()` 一次。否则写错误结果，诊断码 `interrupted`，文案说明可能已经部分执行，任务结果是 `failed`，这样它拥有的子会话会被 abort。默认工具不标 `replay`，因此是 `unsafe`：崩溃后不会再跑一遍 bash。`tool_search` 和 `codemode` 标了 `replay: "safe"`。

嵌套调用在第一次准入前写 memo `pi.tool.madeNestedCalls`。重跑按 key 找到已经存在的 `NestedCallDoc` 和子任务，不把同一次调用再创建一遍。子任务自己的 `replay` 决定它再执行还是直接用已存储的结果。

打开时的恢复在 `TaskScheduler.open`（`src/harness/scheduler.ts:447-488`）：扫所有活状态，把仍是 `running` 的记录改回 `pending`，`restarts` 加 1，checkpoint 原样保留。`close()` 留下的 `running` 不会出现在这份扫描里，因为正常关闭会把 invocation 收干净；注释写明 close 不是崩溃。只读 Harness 只加载，不改 `running`，因为另一个进程还占着它们。`abandonOnRestart` 的任务在第一次预约前被标上 abort，原因 `restart`，并级联到普通子工作。`resume()`、`submit`、`wait` 都会把调度打开。

预约时若 `restarts >= restartLimit`（默认 5，`Infinity` 表示不因此结束，`src/harness/agent.ts:59-64`）：内置任务自己结束并给出看得见的结果；其它 kind 由调度器 fault。工具是错误结果，码 `restart_limit`。generation 在 `request` / `poll` 上先把这次算作失败尝试；连「记账」本身都被打断到上限，才是 `restart_limit`。abort 处理函数被打断到上限也会 fault，但被人 abort 的 run 仍以 `aborted` 结束，打断记在 `detail` 里。每个死掉时处于 `running` 的任务都计数，不只有那个把进程打崩的。

`interrupted`（`src/harness/generation.ts:508-550`）把半截回答收成 aborted entry。还有重试就 `sleeping` 到退避点，`pi.live.generation.retry` 可见；poll 的下一次仍用同一个 `DeferredHandle`，不重新提交请求。没有重试就 `runFailure.reason = "interrupted"`，并取消还在供应商那边的 deferred 作业。替换宿主的时钟即使回拨，也先看 `restarts`，再看 `pollAt`（`src/harness/generation.ts:330-336`）。

工具槽的 `running` 和 generation 的 `attempt` 跟进度一样，随下一笔 commit 才存储。崩溃后可能看到槽仍是 `pending`，而任务 checkpoint 已经是 `execute`。安全的重跑会再把槽设成 `running`。

#### 任务等待和定时器怎么接上

`runtime.sleepUntil(until, checkpoint, context)` 在线上把状态提交成 `sleeping`（`src/harness/scheduler.ts:2767-2772`）。invocation 结束，任务不再占着运行槽。`#wakeDue` 在定时器、`resume()` 和任何一次有工作的调度 pass 里，把 `until <= now` 的睡眠放进可运行集合。提前醒来的 `retry` / `poll` 会再次 `sleepUntil` 同一个 checkpoint。abort 标记不等待 `until`，直接走 `abort` phase。

`waiting` 没有定时器。子任务进入终态时，提交观察把父任务放回候选。1.5.1 修过一个丢通知的坑：调度 pass 在规划前就把候选和收尾检查从 pending 集合里取走，规划期间结束的最后一个子任务留下的通知会留到下一 pass（`CHANGELOG.md` 的 `#11892`）。`failFast` 在打开时额外登记一次检查（`src/harness/scheduler.ts:477-479`）。

`wake()` 不扫全部会话。最早的睡眠来自 `#sleeping` 这一个集合；只有当前没有 invocation 时才扫描「现在就能跑」的任务（`src/harness/scheduler.ts:533-550`）。带 `onWake` 的宿主在每次可能开始工作的调用之前要把 alarm 武装上：`onWake` 发生在 commit 之后，漏掉一次 alarm，工作就会停在睡眠或崩溃恢复里。早到的 alarm 无害。

phase 抛出且接不住，结果是 `faulted`，报告 `task_faulted`，原因 `threw`。定义缺失、版本太旧、或更新版本没有 `migrate`，任务 blocked，不跑，直到 registry 变化。blocked 的原因会出现在任务图里，并让 `onWake` 把 Session 报成 active。

#### tool_search

`tool_search` 是一个普通工具，扩展名 `tool-search`（`src/tool-search/tool-search.ts:102-105`）。它只允许 `callers: ["model"]`，`replay: "safe"`。脚本有自己的 `searchTools()`，所以 codemode 不走这个工具。

`execute` 读当前 agent 的 `deferred` 列表，用 `rankDocuments` 做 BM25，默认最多 8 个（`src/tool-search/tool-search.ts:76-97`）。空查询和非法 `limit` 抛错，变成工具的错误结果。命中则返回 `control: { addTools: loaded }`。`finishToolRound` 把这些名字写进 `pi.agent.modelTools`，所以加载沿这条分支保留，压缩之后也还在。没命中就只有文本，没有 `addTools`。

搜索文本是工具描述，加上参数 schema 里的属性名和 `description`。本地 `$ref` 用 `resolveSchemaRef` 展开一次；`seen` 挡住递归；没有被引用到的 `$defs` 不进文本（`src/tool-search/tool-search.ts:33-66`）。`resolveSchemaRef` 在 `packages/codemode/src/declarations.ts:160-169`：畸形的百分号转义返回 `undefined`，不抛 `URIError`。声明渲染把解析不到的 `$ref` 打成 `unknown`（同文件 `toType` 在 target 缺失时返回 `"unknown"`）。因此一个坏 schema 不会让所有 codemode 运行失败，也挡不住对其它工具的搜索。

#### codemode

Durable 的 codemode 是一个 `replay: "safe"` 的工具，包住 `pi-codemode` 的 QuickJS。文件头写了要解决的崩溃（`src/codemode/codemode.ts:1-35`）：脚本停在 `Promise.all` 的 200 个 `read` 上时，VM 状态在内存里。重启后 `execute()` 会再跑，因为工具是 safe。它用同一份起点、时钟、种子和按顺序喂回的结果，让 VM 发出同样的调用。

三份文档都在 `src/codemode/codemode.ts:126-173`：

- `pi.codemode.run`：VM 启动前写一次起点（`version`、`startedAt`、`seed`、工具清单、命名空间、指纹、超时截止）。决定结果时再写 `result`。重跑若已经有 `result`，不再起 VM。
- `pi.codemode.journal`：每个已经交给 VM 的结果一条，按交付顺序。含 VM call id、时钟、确认过的已发出调用数，以及 global 的结果。工具结果本身在 `NestedCallDoc`。
- `pi.codemode.store`：会话级，rewindable，fork 按切点抄。

嵌套工具的 key 是 `c<VM call id>`。日志提交之后才真正启动下一次嵌套调用，所以重放结束时，更早一次尝试可能已经准入的 key 都已经出现。脚本若发出日志里没有的调用，或顺序不同，这次重放拒绝继续：不再创建新的嵌套调用，已经存在的子任务可以自己恢复，然后随这次调用的清理被 abort，工具以错误结果结束。模块版本 `CODEMODE_MODULE_VERSION = 2`、VM 指纹变化、或越过 `deadline`，同样拒绝重放（`src/codemode/codemode.ts:84-88`、`32-35`）。

顺序脚本的代价写在文件头：每个结果一次 journal commit，再加一次已发出计数的 commit，再加上嵌套调用自己的 commit。这是为了覆盖「正等一个长调用」这个最常见的崩溃点。

`store` / `load` 跟着会话的 fork 切点，不跟着全局 Map。和 CLI 把 codemode store 放进会话树是同一类分支语义，载体换成了 rewindable 文档。

#### ExecutionEnv：契约在 durable，远端实现在 pi-env

`ExecutionEnv` 是 `FileSystem` 与 `Shell` 的交集，定义在 `packages/durable/src/env/index.ts:377`。文件操作和 `exec` 返回 `Result`，失败不抛。`FileSystem.id` 是命名空间：相同 id 在相同路径上看见相同文件，与 `cwd` 无关。`Shell.exec` 接受字符串（走环境的 shell）或数组（直接 exec，不经 shell）。abort 或超时只杀这一次命令的进程。`cleanup` 杀这个环境还在跑的全部命令，给环境的主人关机用。

`NodeExecutionEnv` 在 `packages/durable/src/env/node.ts:612`。`id` 固定 `"node:local"`，因此每份本地 Node 环境共享一个文件命名空间。它使用本机的文件系统和进程。构造参数是 `cwd`、可选的 `shellPath`、`shellEnv`、`watch`。

`RemoteExecutionEnv` 在 `packages/env/src/remote-env.ts:354`。类注释写明：它是另一台机器上的 `ExecutionEnv`，经 pi-env daemon；结果对齐「在那台机器上跑的 `NodeExecutionEnv`」。它从 `@earendil-works/pi-durable/env` 引入 `ExecutionEnv` 再实现（同文件第 6 到 30 行）。`id` 由调用方传入，例如 `pi-env:<名字>`。daemon 做系统调用，这个类套用 Node 的路径、错误和结果规则。

Harness 不 import `pi-env`。宿主通过 `HarnessOptions.env` 提供一个函数。`buildEnv` 读该会话 `pi.agent.cwd`，再调用这个函数（`src/harness/harness.ts:291-296`）：

```ts
// packages/durable/src/harness/harness.ts:291-296
async buildEnv(id: ConversationId, context: Context): Promise<ExecutionEnv | undefined> {
	const build = this.#options.env;
	if (build === undefined) return undefined;
	const cwd = (await this.snapshot(AgentDoc, id, context))?.cwd;
	return build({ conversationId: id, ...(cwd === undefined ? {} : { cwd }), read: this }, context);
}
```

没有 `env` 选项时，生成提示和工具拿到的环境是 `undefined`。工具若要碰文件，会在自己的执行里失败。`env` 回调抛错被记成 `host_error`，callback 名是 `"env"`，这次准备仍继续，只是没有环境（`src/harness/generation.ts:212-218`）。凭证和 Session 存储留在打开 Harness 的进程里；远端环境只执行文件和命令。

内置 `read` / `write` / `edit` / `bash` 在 `@earendil-works/pi-durable/tools`，只通过这次调用的 `ExecutionEnv` 碰外界。`edit` 和 `write` 经 `withFileMutationQueue` 串行。队列是模块级 `Map`，键是 `文件命名空间 id + NUL + canonical path`（`src/tools/file-mutation-queue.ts:4-9`、`28-32`）。同一进程里两份 `NodeExecutionEnv` 的 `id` 都是 `node:local`，所以它们共用这条链。别的 `id`（另一台 `RemoteExecutionEnv`）互不等。还不存在的文件用「父目录的 canonical 路径加上文件名」，避免符号链接目录下先创建、后修改对不上。这条队列只管本进程里的 `edit` / `write`。`bash` 和别的进程不进这把链。

`Submission.wait` 和 `waitForTask` 把调用方的 `Context` 交给 `Waiters`。abort 只 `reject` 这一份 promise，并从等待集合里摘掉它（`src/harness/util.ts:15-21`，登记在 `src/harness/submissions.ts:133-144`）。run、工具和睡眠照旧提交。要停工作得 `Conversation.abort()` 或 `abortTask()`，那会写 `abortRequested`，等子工作安静后跑任务的 `abort` phase。

#### 和 Chord 的托管关系

Chord 是宿主运行时：对象用引用访问，状态是可观察 JSON，store 有一条提交队列。Durable 使用 Chord 的 `Context`（取消和 span）、`delta` 的 `Draft` / `Op`（文档草稿）、`json`、`watch`，以及 SQLite 迁移助手和输出缓冲。这些是库依赖。Durable 的 Session 不是 Chord 对象；`Harness` 也不实现 Chord 的对象契约。

托管时三者接在一起：

1. **存储。** `StoreStorage.open(store, owner, context)` 在指定 owner 下声明表，文档放进 store 的 documents 引擎，ID 用 store 的分配器。一次 `commit()` 走 `ChordStore.commitSeries`：一批 Durable commit 对应 store 的一个事务，每个 batch 自己的 seq 和 outbox 行。`Storage.publishing` 把 Session 的发布放进 store 所服务的那个宿主 batch，因此 Chord 对象和 Durable Session 共用一条队列、一份 outbox（`CHANGELOG.md` 1.5.0 的 `StoreStorage` 条目，实现在 `src/storage/store/`）。Session 的 `close()` 留下 store。
2. **扩展。** `registryReader(value, context)` 把 Chord 的 `RegistryValue<RegistrySnapshot>` 收成 Durable 的 `RegistryReader`（`src/harness/registry-reader.ts:14-33`）。`snapshot()` 读当前组合；组合失败时保留上一份好的。`subscribe` 的监听在 Chord batch 里同步调用，所以它只负责踢调度器。在那个监听里再进 Chord 会抛重入。
3. **观察。** `observeDoc`、`observeConversation`、`observeTaskGraph`、`observeCommits` 是同步观察者，给「Chord source 跟着 Durable 视图」用。`advance` 不能 await，不能再调 Session。Session 正常关闭时，应用自己的 watch 以 `ended` 结束；同步观察者以 `failed` 结束，错误文案是 `"session closed"`，这样跟着这份 Session 的适配器会去跟下一份（`src/session/session.ts:1834-1848`，`src/types.ts:1111-1114`）。任务文档的主人结束仍是 `ended`。Session 因存储失败而结束时，两边都是 `failed` 加那个错误。

延迟提交对这条链有分叉。watch 和会话视图在内存采纳时就更新，Chord 源可以跟着流式正文。`observeCommits()` 只在存储之后推进，副本若只听它，会比 UI 少一个尚未落盘的窗口。`StoreStorage` 的发布跑在宿主 batch 里，所以一个 Durable commit 在 Chord 侧仍是一批标记。

`HarnessOptions.telemetry` 由宿主持有，不放进 Chord `Context`。span 名 `pi.durable.submit`、`pi.durable.phase` 等的属性只有 ID 和控制信息。carrier 存在 submission 和 task 的 JSON 里，恢复时从记录抽出父 span。

#### 自己加一个任务时要守住的形状

`defineTask` 的 `phases` 必须覆盖 checkpoint 里每个 `phase` 字符串。处理函数从顶部重跑，所以读外部世界、然后 `commit` 一个新的 `waiting` 或 `sleeping`，把下一步要的数据放进 checkpoint。返回时 checkpoint 已经变过，否则调度器 fault。`abort` 也必须 commit 一个 `terminal`。`input` 和 checkpoint 都是严格 JSON：`undefined` 属性要先拿掉，`copyJson(..., { omitUndefinedProperties: true })` 是工具任务自己在用的办法（`src/harness/tool.ts:179-180`）。

任务要进调度，得注册进这次进程的 registry。会话的 `pi.agent.extensions` 存的是名字。子任务用 `tx.createTask(task, input, { ownership: { kind: "task", taskId } })`，owner 必须是同一会话里的任务。`background: true` 只对会话拥有的任务有意义：普通 idle、会话 abort 和级联都不算它。`abandonOnRestart: true` 的任务在下一次 Harness 开始调度时被标成 abort，原因 `restart`，它不再从 checkpoint 继续干活。

版本一旦写进存储就不能让旧 checkpoint 被新代码误读。要改 checkpoint 形状就提高 `version`，并提供 `migrate`。没有 `migrate` 的更新版本会把已有任务留成 blocked，原因 `migration_failed`。更旧的 Harness 看到更高版本则是 `task_too_old`。

### 设计要点与不变量

1. **可见进度已经提交，延迟窗口除外。** 保证在规格不变量 2、3 和 `holdable`（`src/session/transaction.ts:809-820`）。破坏它（在 commit 回调里先 bash，或把 entry 追加标成 deferred）会让崩溃后的重放看到没发生过的副作用，或丢掉不该丢的转录。deferred 只适用于丢掉也允许的展示字段。
2. **回调看不到未发布的写入。** 保证在 `Writer.gate` 和 key 触摸（`src/session/writer.ts:122-126`，`src/session/keys.ts:1`）。破坏它会让后一个会话读到还没落盘的 `pi.live`，存储失败后内存和磁盘分裂。回调在碰到 key 之前就写进调用方变量的值，在 commit 的 promise resolve 之前不能拿去做事。
3. **外部效果在意图 checkpoint 之后。** 保证在 `pi.tool` 的两段 commit（`src/harness/tool.ts:183-199`）和规格不变量 4。把 `execute()` 挪进第一次 commit 的回调，会让存储延迟期间占着变更线，崩溃时也没有「已经开始执行」的记录。
4. **`unsafe` 工具崩溃后不自动再执行。** 保证在 `execute` phase 的双条件（`src/harness/tool.ts:208`）。只看注册表、不看 checkpoint 里记下的 `replay`，会把一次已经写过磁盘的 bash 再跑一遍。
5. **死在 `request` 或 `poll` 途中是一次失败尝试。** 保证在 `task.restarts !== undefined` 的分支（`src/harness/generation.ts:272-273`、`333-335`）和 `interrupted`。重开就无条件重发，会把稳定打崩进程的请求打成循环，也会对 deferred 作业付第二次费。`close()` 不增加 `restarts`，关闭期间停掉的请求会再发。
6. **模型上下文是 head 之后的推导，不是全表。** 保证在规格 2.1。删掉旧 entry 才能「压缩」会断开 fork 的 `parent.at`。`pi.compaction` 追加带 `head` 的摘要，旧 entry 留着。
7. **`pi.agent` 存名字，registry 存代码。** 保证在 `AgentDoc` 的字段和 `resolveAgent`。把函数塞进文档会无法 JSON 化，热更新也会把正在跑的任务的代码换掉。
8. **一条变更线，多笔存储重叠。** 保证在 `MAX_OUTSTANDING` 和 `Writer.#pump`（`src/session/writer.ts:138-144`）。为了吞吐把两个回调的同步段并行，会让草稿和 ID 分配交错。
9. **睡眠在记录里，定时器只是唤醒。** 保证在 `TaskState` 的 `sleeping` 和 `#wakeDue`。把 `await sleep` 写在 phase 中间，重启会从 phase 顶部再执行等待点之前的外部效果。
10. **环境的方向是 durable 定义、pi-env 实现。** 保证在两个 `package.json` 和 `remote-env.ts` 的 import。让 durable 依赖 `RemoteExecutionEnv` 会把 SSH 和 daemon 协议拖进每一个嵌入，包括只使用 `NodeExecutionEnv` 的进程。

### 边界情况与坑

- ID 品牌挡不住 JSON。从 SQLite 的 `record` 读出来再写回去，要在边界上 `idFromNumber` / `seqFromNumber`。把 `Seq` 传给要 `EntryId` 的 API，类型上不该过，运行时它们都是 `number`。
- `parent` 和 `owner` 同时存在时，历史继承看 `parent`，abort 和 idle 看 `owner`。只改其中一个，fork 的上下文和「停掉这棵任务子树」会指向不同的会话。
- 组提交下，存储已经 `receive`、发布尚未发生时 Session 失败：这些批持久但不发布，调用方拿到 `SessionFailed`。重开才能看见。`observeCommits` 的副本会缺这一段，直到重开。
- 延迟提交的崩溃窗口默认约 1 秒，不是 0。把 `persistWithinMs` 设成 0 会在每笔进度后存储。`Infinity` 则一直等到有人读 `pi.live`、文档被逐出或 `close()`。
- 只读查看 JSONL 必须在存储 open 上传 `{ readOnly: true }`。只给 Harness `readOnly: true` 时，可写的 JSONL open 仍会截断另一个写入者的尾部。SQLite 靠文件锁，可以按普通方式打开。
- 工具槽 `pending` 而 checkpoint 已是 `execute`，是进度延迟存储的正常结果，不是丢了任务。
- `stopReason === "length"` 即使 content 里有 tool call，也不会开工具轮。截断参数不会被执行，也不会像 CLI 的 `failToolCallsFromTruncatedMessage` 那样写成失败的 `pi.tool-result`。它们留在 assistant entry 里。
- 并行工具共享的 `pi.live` 写入被做成 deferred，避免每个槽的 `running` 各占一次立即提交。`docs/group-commit.md:11` 记录一轮一个工具是 12 次存储 commit。把每次 partial 也算进存储，数字会随回答长度涨，而不是停在这一轮的立即点上。
- `handoff` 不结束 submission。等 `wait()` 的人要等到新上下文里的最终回答。想停在这一轮用 `terminate`，而且本轮每一个结果都要投这一票。
- `maxTurns` 数的是工具轮（`pi.live.run.turns`），纯文本回答不加。达到上限的那一轮工具会跑完。
- codemode 重放要求日志顺序严格一致。改 `CODEMODE_MODULE_VERSION` 或 VM 指纹会让进行中的脚本以错误结束，而不是用新语义把旧日志放完。
- `registryReader` 的监听跑在 Chord batch 内。在里面 `submit` 或 `commit` 会重入失败。正确做法是记下「要醒」，离开 batch 再踢调度器；现成实现只调用 listener 去唤醒。
- 所有打开同一存储的进程必须共用 `now`。一个用 `Date.now`，一个用测试里的假时钟，睡眠会提前或永远不到期。
- 内置 `pi.live` 版本 3 读不懂版本 1 写入方的字段名时会迁移；用版本 1 的代码去读这份新写入的会话会对不上。任务版本也一样：`pi.tool` version 3、`pi.generation` version 2，更旧的 Harness 把它们留成 blocked（`task_too_old`），而不是用旧语义解释 `unoffered`。

### 测试

测试用 faux 模型发脚本化的 `AssistantMessage`，用 SQLite 文件或内存存储，关掉 Harness 再打开同一路径，断言 checkpoint 和「工具函数跑了几次」。这是恢复测试的套路：第一次打开把工具堵在 `execute()` 里，`close()` 模拟进程消失，第二次打开看记录而不是看内存。

`packages/durable/test/harness-tools-recovery.test.ts` 的 `"answers an unsafe tool interrupted after intent with its durable partial output"`（约第 109 行）把一个不带 `replay: "safe"` 的工具堵在开始之后，重开后期望 checkpoint 为 `{ phase: "execute", replay: "unsafe" }`，`state.runs` 仍是 1，结果是错误文本而不是第二次执行。同文件里 safe 工具的用例则期望再执行。

`packages/durable/test/harness-generation-recovery.test.ts` 用 `openNodeSqliteStorage` 和 `checkpoint()` 读 generation 的 phase。看 `request` 中断、poll 复用 handle、阈值 compaction 时从这里进。`packages/durable/test/harness-restart-failure.test.ts` 覆盖 `interrupted` 和 `restartLimit`。

组提交和延迟提交不走模型。`packages/durable/test/session-group-commit.test.ts` 按「合批、gate、逐 part 的失败、发布抛错、背压」分 describe。`packages/durable/test/session-deferred-commits.test.ts` 有一节 `describe("crash")`，断言持有中的变更在重开后不在。`packages/durable/test/tool-search.test.ts` 的 `"deferred tools and tool_search"` 检查 BM25 命中会变成下一请求的工具，以及 `$ref` 属性名能被搜到。

仓库若没有装好的依赖，就不要为了这一章 `npm install`。读这些测试的断言即可。

### 动手练习

1. 在 `src/harness/tool.ts` 的 `execute` phase 里临时去掉 `tool?.replay === "safe"` 这一半条件，只留存储的 `replay`。跑 `harness-tools-recovery.test.ts` 里 unsafe 被打断的用例，会看到工具又执行了一次。改回去。
2. 用 `MemoryStorage` 打开 Harness，`submit` 一次会调用 `read` 的输入。在 `PROGRESS_COMMIT` 上把 `persistWithinMs` 通过 settings 设为 `0` 和 `1000` 各跑一次，数 `Storage.commit` 被调用的批次数。0 时应更接近「每个 partial 一笔」。
3. 写一个 `replay: "safe"` 的工具，在 `execute` 里 `runtime.sleepUntil(Date.now() + 60_000, ...)`。这句不该出现：`sleepUntil` 在 `TaskRuntime` 上，工具的 `api` 没有它。把等待放进自定义 `defineTask` 的下一 phase，提交 `{ status: "sleeping" }`，用假 `now` 和 `setTimer` 把时钟拨过 `until`，确认 phase 只在到期后跑第二段。
4. 构造一个参数 schema，里面有 `$ref: "#/$defs/%E0"`。安装成 deferred 工具，跑一次 `tool_search` 和一次 codemode 声明渲染。搜索应跳过这个坏引用而不是抛 `URIError`；声明里对应参数应变成 `unknown`。
5. 用 `openNodeJsonlStorage` 可写打开一个正在被另一个 Harness 追加的目录，看恢复是否截断最后一行。再以 `{ readOnly: true }` 打开同一目录，确认 `commit()` 抛 `JsonlStorageReadOnlyError`，且文件长度不变。
6. 在 `finishToolRound` 里给两个工具，只让一个返回 `control.terminate`。确认会 `handOver` 出下一个 `pi.generation`，submission 仍是 `placed`。两个都返回 `terminate` 时，submission 变为 `done`，回答 entry 是那条带 tool call 的 assistant。

### 自检问题

1. 崩溃后，模型请求会不会原样重发？
<details><summary>答案</summary>
不会。打开时 `running` 变回 `pending` 且 `restarts` 加 1。`request` 和 `poll` 看见 `restarts !== undefined` 就走 `interrupted`：半截回答收成 aborted entry，还有重试则睡眠后进入下一次 `attempt`，poll 复用原来的 `DeferredHandle`。没有重试则 run 以 `interrupted` 结束。`close()` 不增加 `restarts`，被关闭打断的请求会再发。见 `src/harness/scheduler.ts:472-475` 和 `src/harness/generation.ts:272-273`、`508-550`。</details>

2. 哪些写入可以在落盘前被 watch 看见？
<details><summary>答案</summary>
只有调用方标了 `persistence: "deferred"`，并且这次只修改已经存在的、`history: "latest"`、`fork: "initial"` 的会话文档。entry、task、创建和退休都不行。默认窗口 1000 毫秒。`observeCommits()` 仍要等存储。见 `src/session/transaction.ts:809-825` 和 `src/harness/live.ts:231-236`。</details>

3. `pi.tool` 的 `call` 和 `execute` 各保证什么？
<details><summary>答案</summary>
`call` 做解析、校验和 `beforeTool`，然后提交 `{ phase: "execute", arguments, replay }`，返回之后才调用工具函数。`execute` 只在恢复时进入：存储的策略和当前注册都是 `safe` 才再跑，否则写 `interrupted` 错误结果，不再执行。见 `src/harness/tool.ts:183-227`。</details>

4. 并行的五个 `read`，generation 处于什么状态？
<details><summary>答案</summary>
一次 commit 创建五个 `pi.tool`，generation checkpoint 是 `{ phase: "tools", tools: 五个 id, pending: [] }`，状态 `waiting`。它没有 invocation。五个工具任务各自 checkpoint。全是 `sequential` 时只创建第一个，其余 callId 在 `pending` 里。见 `src/harness/generation.ts:1032-1064`。</details>

5. `stopReason === "length"` 且正文里有一个 tool call，会执行吗？
<details><summary>答案</summary>
不会。`classify` 只在 `stopReason === "toolUse"` 且存在 tool call 时 `startToolRound`。`length` 走 `answer`，整条 assistant 落盘，这个 generation 结束。见 `src/harness/generation.ts:800-805`。</details>

6. fork 之后，子会话能看见父会话的 `pi.live.run` 吗？`pi.agent` 呢？
<details><summary>答案</summary>
`pi.live` 是 `fork: "initial"`，子会话从空对象开始，不继承正在进行的 run。`pi.agent` 是 rewindable 且 `fork: "asOf"`，子会话拿到 fork 切点上的那份 agent。`pi.provider` 也是 `initial`，会有新的 `sessionId`。见 `src/harness/live.ts:195-200`、`src/harness/agent.ts:46-54`、`src/harness/provider.ts:12-20`。</details>

7. JSONL 里一条还在 `running` 的任务记在哪？
<details><summary>答案</summary>
完整记录在 `task-<id>.jsonl`。`main.jsonl` 的 commit 标记只含 `task.sidecar` 的 id 和 ordinal。变成 `terminal` 后，整份记录写进 main，sidecar 被收成空文件。entry 始终在 main 的标记里。见 `src/storage/jsonl/storage.ts:504-512` 和 `582-588`。</details>

8. group commit 失败时，同一批里前面的 commit 还在吗？
<details><summary>答案</summary>
Durable 自己的检查拒绝第 k 批时，前 k 批已经持久并会发布，第 k 批带着拒绝原因失败，更后的批和之后排队的 job 得到 `SessionFailed`，Session 失败。驱动错误则已 `receive` 的部分先发布再拒绝，没收到回执的部分不持久。见 `src/types.ts:1337-1341` 和 `src/session/writer.ts:194-199`。</details>

9. `tool_search` 加载的工具存在哪，压缩之后还在吗？
<details><summary>答案</summary>
存在该会话 `pi.agent.modelTools` 的 `add` 里。`pi.agent` 是 rewindable，压缩只追加 `pi.compaction` 的 head，不退休 agent 文档。下一次请求按新的 `modelTools` 渲染 `pi.system`。见 `src/tool-search/tool-search.ts:93-97` 和 `src/harness/agent.ts:91-102`。</details>

10. 为什么 `packages/env` 可以 import `ExecutionEnv`，而 `packages/durable` 不能 import `RemoteExecutionEnv`？
<details><summary>答案</summary>
`ExecutionEnv` 定义在 `packages/durable/src/env/index.ts`。`RemoteExecutionEnv` 在 `packages/env/src/remote-env.ts` 实现它，`pi-env` 的依赖包含 `pi-durable`。durable 的依赖列表里没有 `pi-env`。Harness 只调用宿主传入的 `HarnessOptions.env`。见两个 `package.json` 和 `src/harness/harness.ts:291-296`。</details>

11. 睡眠任务重启后，谁负责在 `until` 到达时把它跑起来？
<details><summary>答案</summary>
`until` 在任务记录里。新进程 `resume()` 或调度 pass 调用 `#wakeDue`，用 `HarnessOptions.now` 比较。进程内的 `SetTimer` 只是到点踢一脚；带 `onWake` 的宿主自己保 alarm 并调用 `resume()`。phase 中间没有可恢复的 `await`。见 `src/harness/scheduler.ts:1806-1825` 和 `2767-2772`。</details>

12. Chord 对象和 Durable Session 怎样共用一次提交？
<details><summary>答案</summary>
用 `StoreStorage`。表和文档写在 Chord store 的一个 owner 下，`commit()` 走 store 的 `commitSeries`，发布通过 `publishing()` 进入宿主 batch。扩展用 `registryReader` 读 Chord registry。同步观察者在 Session 关闭时以 `"session closed"` 失败，适配器改跟下一份 Session。见 `src/storage/store/storage.ts` 开头、`src/harness/registry-reader.ts:14-33`、`src/session/session.ts:1834-1848`。</details>
