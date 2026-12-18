# 07 · Chord 与 Durable

> 本篇属于 pi 源码学习笔记系列。交叉链接只指向同目录的其余九篇：
> [00-拆解地图](00-拆解地图.md)、[01-包结构与运行形态](01-包结构与运行形态.md)、[02-模型目录与提供商](02-模型目录与提供商.md)、[03-会话与持久化](03-会话与持久化.md)、[04-工具与权限](04-工具与权限.md)、[05-上下文与压缩](05-上下文与压缩.md)、[06-TUI与交互](06-TUI与交互.md)、[08-环境守护进程](08-环境守护进程.md)、[09-工程规范与测试](09-工程规范与测试.md)。
> 源码根：`C:\xProject\pi`（下文路径都相对它）。

## 三条结论

1. **Chord 不是 agent 框架，是对象运行时。** 它把「应用」拆成活在多个进程里、插件可热重载的**对象**；契约（contract）、facet、引用、文档、store、link、registry 是它的全部词汇。pi 的 agent 逻辑在 `packages/durable`，Chord 只提供底座（`packages/chord/README.md:3-11`、`packages/durable/README.md:5-7`）。
2. **Chord v2 的开发方式是垂直切片（vertical slice），不是分层。** 第一版自底向上的分层实现被整体删掉，改成「每个特性打通所有层的最薄端到端路径」，每个切片配一份 spec、一张 feature map、一次 carry-over 登记（`packages/chord/docs/slices.md:6-24`、`packages/chord/docs/design.md:5446-5459`）。
3. **「tagged union / 禁止按序列化比较 / WeakMap 缓存 + GC 测试」不是风格偏好，是同一条成本约束的三个面。** 它们都写在根 `AGENTS.md` 里（`AGENTS.md:20`、`AGENTS.md:22`、`AGENTS.md:41`），Chord v2 的代码风格一节又复述了一遍（`AGENTS.md:38-46`），`design.md` §1.6 / §30 给出理由。违反它们的代价是每帧分配、对象被模块级缓存钉死、类型收窄失效。

## 索引表

| 问题 | 一句话答案 | 落点 |
| --- | --- | --- |
| Chord 是什么？ | 跨进程、可热重载的对象运行时：契约 + facet + 引用 + 文档 + store + link + registry | `packages/chord/README.md:3-11`；`packages/chord/docs/design.md:20-42` |
| Chord v2 和 pi-durable 什么关系？ | Chord v2 的模型以 pi-durable 为源；Durable 用 Chord 存文档状态、用 pi-ai 调模型 | `AGENTS.md:36`；`packages/durable/README.md:7`；`packages/chord/docs/design.md:5165-5174` |
| 为什么用切片开发？ | 分层实现让每层为还不存在的调用方猜需求，L2 长出没人看得懂的通用机制后被删 | `packages/chord/docs/slices.md:6-11` |
| 一个切片怎么落地？ | spec → owner 批准 → 新 subagent 实现 → 两路 review → owner 审 diff → commit；延后的活写进 Carry-over | `packages/chord/docs/slices.md:13-24`、`packages/chord/docs/slices.md:606-611` |
| `params` 是什么？ | 选出实例的必填扁平标量记录，参与身份，声明期就检查字段类型 | `packages/chord/docs/design.md:975-981`；`packages/chord/src/contracts/params.ts:15-58` |
| `principal key` 是什么？ | 把调用方身份映射成对象身份的一部分；默认是规范化 JSON，按 principal 对象缓存 | `packages/chord/docs/design.md:722-725`；`packages/chord/src/data/principal.ts:18-32` |
| `binding` 是什么？ | 引用与其对象之间的绑定体：计数、跟随状态、停泊调用、结束时带走最后值 | `packages/chord/src/host/reference.ts:397-402`；`packages/chord/src/host/reference.ts:259-303` |
| 为什么必须 tagged union？ | 用 `in` 区分联合成员在类型上不可靠；`kind` + `switch` 让每个状态只带自己的字段 | `AGENTS.md:20`；`packages/chord/docs/design.md:33-34` |
| 为什么禁止按序列化比较？ | 每次比较都分配，即使值没变；共享值按身份比，否则逐字段比 | `AGENTS.md:22`；`packages/chord/src/data/plain-json.ts:1-3` |
| 为什么缓存必须是 WeakMap 且带 GC 测试？ | 模块级强缓存会把已退役的插件代、对象、组合钉在内存里；GC 测试把「不该留存」变成可失败断言 | `AGENTS.md:41`；`packages/chord/docs/design.md:5460`；`packages/chord/test/host/retained.test.ts:367-379` |
| `packages/durable` 承担什么？ | 持久化的 agent harness：会话、条目、提交、文档、任务、扩展、工具、压缩、存储后端 | `packages/durable/README.md:92-113` |

## 定位

`packages/` 下 12 个包（`agent`、`ai`、`chord`、`codemode`、`coding-agent`、`durable`、`env`、`evals`、`mcp`、`schema`、`telemetry`、`tui`），根 `package.json:5-12` 的 workspaces 是 `packages/*`、`apps/*` 外加四个示例目录。Chord 是其中最大、最特殊的一个：它有自己的设计文档体系（`docs/design.md` 565 KB、`docs/decisions.md` 644 KB、`docs/slices.md` 97 KB），并且在根 `AGENTS.md` 里独占一节「Chord v2 Code Style」（`AGENTS.md:34-46`）。

本篇讲三件事：Chord 是什么、它怎么被开发出来、它的词汇和三条硬规则背后的理由；最后交代 `packages/durable` 在这张图里的位置。`packages/env` 的守护进程见 [08-环境守护进程](08-环境守护进程.md)，`npm run check` 与共享测试 worker 见 [09-工程规范与测试](09-工程规范与测试.md)。

## 文件地图

规范与计划：

- `AGENTS.md:20-22` — 三条代码质量硬规则（tagged union / 不做多余运行时检查 / 不按序列化比较）
- `AGENTS.md:34-46` — 「Chord v2 Code Style」全节
- `packages/chord/README.md:3-11` — Chord 的六个概念一句话版
- `packages/chord/README.md:16-41` — 入口点表（`/context`、`/delta`、`/http`、`/plugins`、`/app`、`/react`、`/tui` …）
- `packages/chord/docs/design.md:20-42` — §1 目标与原则（10 条）
- `packages/chord/docs/design.md:46-77` — §2 概念表
- `packages/chord/docs/design.md:713-789` — §4 principals
- `packages/chord/docs/design.md:793-1036` — §5 对象类型（params、arguments、providers、errors）
- `packages/chord/docs/design.md:1395-1640` — §7 引用
- `packages/chord/docs/design.md:5165-5240` — §24 Durable 集成与可移植性
- `packages/chord/docs/design.md:5446-5472` — §28 构建：切片
- `packages/chord/docs/design.md:5640-5679` — §30 成本模型与 cost guard
- `packages/chord/docs/slices.md:6-24` — 「Why slices」与每切片流程
- `packages/chord/docs/slices.md:26-429` — 「What exists」（已建成的切片清单）
- `packages/chord/docs/slices.md:431-461` — 「The slices」表
- `packages/chord/docs/slices.md:463-600` — 「Feature map」（design 每节 → 切片）
- `packages/chord/docs/slices.md:606-611` — 「Carry-over」规则

实现：

- `packages/chord/src/data/principal.ts:18-32` — `principalKey` 与它的 WeakMap 缓存
- `packages/chord/src/data/principal.ts:39-60` — `principalJson`（线上共享键的调用方部分）与自定义 key 的两级 WeakMap
- `packages/chord/src/data/principal.ts:62-79` — `canonicalJson` / `canonicalJsonOnly`
- `packages/chord/src/data/principal.ts:140-186` — 规范化文本的拼装与 `samePrincipal`
- `packages/chord/src/data/params.ts:13-43` — `checkParams`、`identityKey`、`checkAddress`
- `packages/chord/src/data/validator.ts:12-34` — 编译期校验器按 owner 弱缓存
- `packages/chord/src/data/plain-json.ts:1-71` — `sameJson`：不造文本的 JSON 相等
- `packages/chord/src/data/failure.ts:10-21` — `FailureCause` 四种 tagged 分支
- `packages/chord/src/data/failure.ts:94-105` — `sameCause`
- `packages/chord/src/contracts/params.ts:15-97` — params 字段策略与 `joinKey`
- `packages/chord/src/contracts/fingerprint.ts:17-73` — 契约版本的规范形式与 64 位哈希
- `packages/chord/src/contracts/accepts.ts:157-230` — `checkAccepts` 与「按编辑而非按 schema 比较」的需要表
- `packages/chord/src/host/ref-state.ts:19-34` — `RefState` 的 tagged union
- `packages/chord/src/host/reference.ts:89-140` — `Target` 接口（绑定指向什么）
- `packages/chord/src/host/reference.ts:259-325` — `BindingState` / `Decision` / `Bound`
- `packages/chord/src/host/reference.ts:397-522` — `Binding` 类

测试：

- `packages/chord/test/support.ts:92-104` — `counted`（cost guard 的计数入口）
- `packages/chord/test/support.ts:106-149` — `expectCollected`（GC 断言）
- `packages/chord/test/support.ts:1119-1176` — `instancesOf` / `patchMethod`
- `packages/chord/test/data/principal.test.ts:87-191` — principal key 的缓存、计数、GC 用例
- `packages/chord/test/host/retained.test.ts:331-394` — 「宿主在工作来去之后留下了什么」
- `packages/chord/test/examples/01-objects.ts` — 切片 1 的可运行示例

Durable：

- `packages/durable/README.md:5-7` — 定位与依赖
- `packages/durable/README.md:92-113` — 概念表与「一次输入」展开
- `packages/durable/README.md:1062-1120` — 存储后端表
- `packages/durable/package.json:185-194` — 依赖（chord / pi-ai / pi-codemode / pi-schema / pi-telemetry）
- `packages/durable/src/storage/store/storage.ts:1-16` — `StoreStorage`：Durable 的 Storage 落在 Chord 的 store 上

## Chord 是什么

`packages/chord/README.md:3` 一句话：**Chord 用「活在多个进程里、插件被重载时仍在运行的对象」搭应用**。六个概念（`packages/chord/README.md:5-11`）：

| 概念 | 是什么 |
| --- | --- |
| object type（契约） | 名字、params、所在 host、成员（state/method）、版本；用 `@earendil-works/pi-schema` 的 builder 写成 JSON Schema，是运行时值 |
| facet | 一个插件对某个 host 的声明：它服务哪些类型、给 registry 贡献什么。facet 只声明，Chord 负责激活 |
| reference | 拿到手的永远不是对象而是引用；引用是活的，`get` resolve 后即 hydrated，本地与跨 link 行为一致，并让对象保活 |
| document / derive / job | 对象拥有的命名 JSON 值（事务写、落 store）；从 watchable 计算出的值；比发起它的调用活得更久的工作 |
| principal | 每次调用都有身份：link 盖章、app 定类型、对象按 principal key 分开存 |
| reload | 在运行中的应用里换掉插件代码，逐 host 推出；数据、连接、进行中的工作尽量存活 |

`design.md` §1 的十条原则里有两条最能说明它的取向（`packages/chord/docs/design.md:25-27`）：**Ownership**——每样东西恰有一个拥有者，且是最小的那个；**Factories declare, Chord activates**——工厂是同步的、只声明，激活由 Chord 做。第 3 条「Natives only in objects」把 OS 级资源也收进对象，别的插件只能通过拥有者的方法/state/registry 项拿到。

Chord 的入口点很多（`packages/chord/README.md:16-41`）：`@earendil-works/chord` 是核心，`/context`、`/delta`、`/json`、`/watch`、`/output`、`/sqlite*` 是可移植层，`/http`、`/files`、`/workers`、`/plugins`、`/app`、`/surfaces`、`/tui`、`/tui/launcher` 是 Node 侧，`/web`、`/react` 是浏览器侧，`/sync` 是实验性的同步。`esbuild`、`ws`、`react` 是可选 peer 依赖，只在对应入口里 import（`packages/chord/README.md:43`）。

`design.md` 自己的定位是「每条规则的唯一现行陈述」（`packages/chord/docs/design.md:3`），并说明它取代了 `apps/p2/docs/target-design.md`（`packages/chord/docs/design.md:6`）——也就是说 Chord v2 的设计是从 p2 的目标设计里长出来、再独立成包的。

## Chord v2 与 pi-durable 的关系

三条互相印证的落点：

- 根 `AGENTS.md:36`：「Binding for Chord v2 (`packages/chord/src/`) and its tests … **The model is pi-durable's source.**」——Chord v2 的写法以 pi-durable 为样板。
- `packages/durable/README.md:7`：「Built on `@earendil-works/pi-ai` for model access and `@earendil-works/chord` for document state.」——依赖方向是 Durable → Chord + pi-ai；`packages/durable/package.json:185-194` 的 dependencies 印证了这一点（`@earendil-works/chord`、`pi-ai`、`pi-codemode`、`pi-images`、`pi-schema`、`pi-telemetry`）。
- `packages/chord/docs/design.md:41-42`（原则 10）：Chord 与 Durable 解决同一类问题（commits、lines、loads、storage errors、watches）时用同一套规则和机制。

`design.md` §24 把集成面写得很具体（`packages/chord/docs/design.md:5165-5229`）：

- Durable 继续 import Chord 的 `context`、`delta`、`json`、`output`、`sqlite`，所以 `Context`、`Draft`、`JsonValue` 是同一个类型（`:5169-5171`）。
- Durable 的会话视图、任务图、文档通过 Durable 的 watch 成为 `Watchable`（`WatchHandle` 现在住在 Chord 里），并在存储的 commit 里**同步**采纳与派发（`:5171-5173`）。
- Harness 在 Chord 里是一个 core facet 的 `local` 对象（空 params），用 `self.open` 在 barrier 期间打开；模型访问与执行环境从 registry 项里**每次使用时**查（`:5175-5189`）。
- 反方向，从 Durable 代码进 Chord 只有一条路：`chord(fn, context)` = `host.root(fn, context)`，工具/hook/section 拿到的是 Durable 的 `ToolExecutionApi` 和 `Context`，永远不是 Chord `ctx`（`:5216-5223`）。
- 只有 plain data 在 Durable 与 v2 对象之间跨界（`:5173-5174`）。

代码上也能看到这条边界：`packages/durable/src/storage/store/storage.ts:1-3` 的 `StoreStorage` 把 Durable 的 `Storage` 建在 Chord 的 store 上——「以一个 owner 名字打开（claims、tables、allocator），提交是 store 提交步骤的一次复合写，读是 store 的一次 guarded read」。

## 垂直切片

### 为什么

`packages/chord/docs/slices.md:6-11` 记了原因：自底向上做，每层都要为还不存在的调用方猜需求；L2 因此长出一堆通用机制（nodes、sinks、deliveries、publications）没人看得懂，最后被删。切片是「一个特性所需所有层上最薄的端到端路径」，所以**每个 API 从第一行起就有真实调用方**；后续切片扩展前面的代码，出现真实需要时返工是预期的，提前猜不是。

`design.md` §28 补了一句历史：第一版分层构建（kernel steps 1-6）在 2026-10-22 被删，只留在 git 历史里（`packages/chord/docs/design.md:5450-5451`）。

### 一个切片的流程

`packages/chord/docs/slices.md:13-24`（owner 2026-10-22 定）：

1. 一页 spec（`slice-N.md`，含它接下的 carry-over 条目）；
2. owner 批准；
3. 一个全新的 Opus 5.5 subagent 实现；
4. 两路 reviewer（`v2-review-astra`、`v2-review-fable`）审未提交的代码；
5. 实现者修；
6. owner 审未提交的 diff；
7. commit。

同一段还规定：碰热路径（link、store、relay）的切片要加一个轻量 benchmark 脚本（`packages/chord/test/bench/`，手跑），结果写进 `docs/benchmarks.md`；每个切片加一个或多个可运行示例（`packages/chord/test/examples/NN-topic.ts`，跨切片统一编号，格式照 Durable 的 `test/examples/`）。**实现者和 reviewer 要读三样东西——切片 spec、feature map、整份 `design.md`——并对着三者检查；spec 里引用的章节只是导航，不是阅读上限**（`packages/chord/docs/slices.md:22-24`，`AGENTS.md:44` 复述）。

### 三张表

| 表 | 位置 | 作用 |
| --- | --- | --- |
| What exists | `packages/chord/docs/slices.md:26-429` | 已经建成的切片、提交号、涉及目录、示例编号 |
| The slices | `packages/chord/docs/slices.md:431-461` | 15 个切片各做什么（一行一个） |
| Feature map | `packages/chord/docs/slices.md:463-600` | `design.md` 每一节的每个特性 → 建它的切片。「feature map 里缺一条是规划 bug，要在需要它的切片之前补上」（`:466-467`） |
| Carry-over | `packages/chord/docs/slices.md:606-611` | 故意推迟的义务，挂在**必须做它的那个切片**下；谁推迟（会话、subagent、reviewer）就在同一次改动里登记；切片 spec 包含自己那节的每一条；做完的条目删掉 |

切片顺序本身也被改过几次并记了原因（`packages/chord/docs/slices.md:433-435`）：routines/jobs 先于 store 与 reload；slice 8 先于 slice 7（reload 要能 reload 真实的 registry）；slice 7 拆成 7a/7b/7c；插件模型（12）和 app kit（13）先于 web 与 TUI（11）。

`design.md` §28 还给了「每个切片都要守的规则」（`packages/chord/docs/design.md:5455-5462`）：代码守 `AGENTS.md` 的「Chord v2 Code Style」；一个源文件一个测试文件、一个机制一个 `describe`、spec 的测试清单逐条；cost guard 走内存 telemetry adapter；每个缓存和 binding 都要 GC 测试；示例；热路径切片加 bench；报告前跑 `npm run check` 和该层的测试。

## 词汇与机制：params / principal key / binding

`AGENTS.md:42` 明确要求「用 design 的词汇（`params`、`binding`、`principal key`），不要发明同义词」。三个词在 `design.md` 里各有一节，落到代码是三个文件。

### params

`design.md` §5（`packages/chord/docs/design.md:975-981`）：

- params 是**扁平记录、字段必填**，每个字段是 `str()`、`int()`、`bool()` 或字符串字面量的 `oneOf(...)`；允许约束（`str({ pattern })`、`int({ min: 0 })`），**不允许**默认值、可选、嵌套或未知字段。
- 对每个调用方都用一个编译好的 closed-object 检查（缺字段或多字段 → `invalid/params`）。
- 身份键是「按声明顺序的字段值，逐个转义，用 `|` 连接」。
- **params 从不复制也不冻结**：对象保留调用方的对象，靠约定不可变。

代码：`packages/chord/src/contracts/params.ts:38-58` 的 `readParams` 在声明期就拒绝可选字段和不合法的 schema 关键字（`PARAM_KEYWORDS` 白名单在 `:88-92`）；`packages/chord/src/contracts/params.ts:60-74` 的 `joinKey` 用 `|` 连接并转义 `\` 与 `|`，且「大多数键没有要转义的东西：直接 join，不做 map（一个键每次 get、每次 hold 都要造）」；`packages/chord/src/data/params.ts:13-23` 的 `checkParams` 检查后返回**调用方自己的对象**加它的键。

### principal key

`design.md` §4（`packages/chord/docs/design.md:715-725`）：

- app 自己定义 principal 类型 `P`：JSON、联合的每个成员带 `kind`、用 type alias（不是 interface）、不带版本。**Chord 从不持久化 principal**；对象持久化的是它自己 schema 的投影。
- **Link 盖章 principal**：调用方自己的数据永远不能设置自己的 principal。
- principal key 把 principal 映射到对象身份，默认是规范化 JSON，**按 principal 对象缓存**；每个 host 上必须是同一个函数（facet 读作 `host.principalKey`）。它应当包含连接来源与授权修订号，这样被吊销的授权的对象与新授权的对象是不同对象。

代码：`packages/chord/src/data/principal.ts:18-30` 的 `principalKey(principal, context, customKey?)`，默认键存在 `defaultKeys`（一个 `WeakMap<Principal, string>`，`:32`），自定义键函数再套一层 `WeakMap<函数, WeakMap<Principal, string>>`（`:51-60`），注释写明了理由：「a custom key's cache is keyed by the function too, so a live principal never retains a dropped function」。

`identityKey` 把三段拼起来：`name|key|principalKey`，`local` 没有 principal（`packages/chord/src/data/params.ts:26-32`）；`remote` 的身份是（类型、params、principal key），`local` 是（类型、params）（`packages/chord/docs/design.md:800-803`）。

### binding

`binding` 在 Chord 里至少有两层意思，都值得记住。

**(a) 引用到对象的绑定。** `packages/chord/src/host/reference.ts:397-402` 的 `Binding` 类注释：「A reference's binding to its object: counted by the object as one of its references while bound, and told of each change of its state. Calls run while live, park while loading (sent in order once live) and reject while failed. Released, or ended with its object, it ends the watches taken through it and rejects the calls made through it.」

它的状态是一个 tagged union（`packages/chord/src/host/reference.ts:259-303`）：

```ts
type BindingState =
  | { kind: "unbound";  batch; dependent }
  | { kind: "bound";    batch; dependent; target }
  | { kind: "waiting";  batch; dependent; failure; place; leave }
  | { kind: "refused";  batch; dependent; failure; bind }
  | { kind: "released"; state: Ended; last; label; grantable };
```

`Binding` 实现了 `Holder` 与 `UnboundRequest`，构造时把引用对象造出来（`packages/chord/src/host/reference.ts:472-522`）：给每个 state 成员一个 `ReferenceMember`、给每个方法一个函数、给 remote 契约加 `granted` getter；被 tick 给出的成员用 accessor，授权时返回同一个对象、否则 `undefined`。所有「按需创建」的槽位（watches、parked calls、waiters、sources、held keys、events）一开始都是 `undefined`，第一次用时才造——这就是「没有决策要求的热路径工作不做」的落点。

它指向的东西是 `Target`（`packages/chord/src/host/reference.ts:89-140`）：本机上的 `ChordObject`，或跨路径持有的 `RemoteObject`；`Target` 提供 `stateFor(version, fingerprint)`、`hydratedFor(...)`、`grantedFor(version)`、`hold(binding)` / `unhold(binding)` 等。

**(b) 提供方接受的版本绑定。** `design.md` §5 的 Providers（`packages/chord/docs/design.md:990-996`）：`bindProvider(Type, accepts)` 每次 load/reload 跑一次 `checkAccepts` 并保存校验过的映射；每次调用 `checkArgs(provider, method, raw, boundVersion, context)` 返回 tagged 值 `{ kind: "method"; args; result? }` 或 `{ kind: "call"; args; call }`。同一段还给了一条硬约束：**「The binding is held only by the served type's registration and by calls in flight (GC-tested; no global strong cache).」**

`checkAccepts` 的实现（`packages/chord/src/contracts/accepts.ts:164-179`）值得单独看：它「按编辑而不是按 schema 比较」算出每个旧版本需要哪些映射（`needs()`，`:200-230`），多一个映射报 `unnecessary mapping`，少一个报 `missing mapping`。这里的 `changeKey` 用了 `JSON.stringify`（`:232-234`）——它是声明期（每次 load/reload 一次）构造的 Map/Set 键，不是热路径比较。

### 三者怎么合成一个身份

```text
params ──checkParams──► { params: 调用方自己的对象, key: "a|b|c" }
principal ──principalKey──► ' {"id":"u1","kind":"user"}'   （WeakMap 缓存）
                │
                └──► identityKey = joinKey([contract.name, paramsKey, principalKey])
```

`design.md` §3 的地址也是同一套：`Session({ id: "S1" })` 是 `{ kind, params, key }`，key 的造法与身份键相同，两个地址相等当且仅当键相等（`packages/chord/docs/design.md:129-131`）。

## 为什么要求 tagged union

规则原文（`AGENTS.md:20`）：

> Never tell the members of a typed union apart with `in` (`"report" in entry`): make it a tagged union (a `kind` field) and switch on the tag. `in` is only for values of unknown type at a trust boundary (wire input, files, Node errors), for feature detection, and for stored or frozen wire formats that a version bump would have to change (say so in a comment).

`design.md` 把它列为原则 6（`packages/chord/docs/design.md:33-34`）：「States, results and outcomes are discriminated by `kind`; each state carries exactly its own fields.」Chord v2 Code Style 再复述一次（`AGENTS.md:40`）：「tagged unions for every state and result.」

理由在代码里能直接看到：

1. **每个分支只带自己的字段，类型收窄是真的。** `RefState`（`packages/chord/src/host/ref-state.ts:19-23`）四个分支：`loading`、`live`、`failed { cause, retryAt }`、`ended { error }`。没有字段的两个状态各用一个常量对象（`:32-34`），因为「native watch 按身份比较，状态变化必须是一个新对象」。
2. **错误原因同理。** `FailureCause`（`packages/chord/src/data/failure.ts:10-15`）四种：`transient` / `broken` / `waiting` / `denied`，文件头写明「kind 来自失败的阶段，绝不来自错误码」（`:1-4`）。
3. **契约本身也被拆成可切换的形状。** 引用是一个联合：`local` 契约给完整 `Implementation`，`remote` 给 plain 成员 + 可选 given 成员 + `granted`（`packages/chord/src/host/reference.ts:68-75`）。
4. **`in` 会把「字段恰好存在」和「这是哪个成员」混为一谈。** 一个 optional 字段、一个被 `Object.defineProperty` 定义成 getter 的成员，都会让 `in` 说真话但不说明分支；`kind` 字段把判别变成一次 `switch`。

配套的另一半规则在 `AGENTS.md:21`：**不对 TypeScript 已经保证的值做运行时检查**（不在有类型的参数、回调结果、声明上写 `typeof`/`instanceof`/`Array.isArray`），只在明确的信任边界（线上输入、schema 校验过的参数与 params、类型表达不了的声明策略）校验。两句话合起来的意思是：类型系统能表达的判别交给类型，只在边界校验一次。

## 为什么禁止按序列化比较

规则原文（`AGENTS.md:22`）：

> Never compare values by serializing them (`JSON.stringify`, canonical JSON, a joined text key): it allocates on every comparison, also when nothing changed. Compare by identity where the value is shared, else field by field (a set of names: same size and each name in the other). Where a text key is unavoidable (a `Map` key), build it once and keep it.

Chord 里三处落点正好覆盖三种情况：

**(1) 共享值按身份比。** `packages/chord/src/data/plain-json.ts:31` 的第一行就是 `if (kept === value) return true;`。文件头直接引了规则（`:1-3`）：「Plain JSON compared without text (AGENTS.md: never compare values by serializing them)」。

**(2) 否则逐字段比。** `sameJson`（`packages/chord/src/data/plain-json.ts:16-18`）比较两个从插件代码读来的 plain JSON 值，「as their canonical JSON texts were the same」——语义等价于比较规范化文本，但不造文本：

- 先比身份，再比基本类型（`:31-32`）；
- 数组先比长度再按下标比，注释说明用下标循环是因为 `for-of` 每次分配一个迭代器（`:34-40`）；
- 对象用 `for-in` 而不是 `Object.keys`（后者分配列表），只算自有键（`:45-53`）；
- 深度超过 `RECURSION_DEPTH = 256` 后改成「待比较对」的循环，避免 5000 层嵌套时未优化帧爆栈（`:5-8`、`:63-71`）；
- 文档明确「Allocates nothing for values up to `RECURSION_DEPTH` deep」。

`design.md` 的 Hold memory / Hot paths 记录说：admission 的重读就是用 `sameJson` 把值与上次读到的逐字段比较，名字集合用授权索引的位来比，「no canonical text」（`packages/chord/docs/slices.md:115-119`）。

**(3) 文本键不可避免时，造一次并留着。** `principalKey` 正是这样：规范化 JSON 算一次，存进按 principal 对象的 WeakMap，之后每个调用方只付一次 `WeakMap.get`（`packages/chord/src/data/principal.ts:18-30`）。测试把它钉成 cost guard：`packages/chord/test/data/principal.test.ts:100-105` 断言同一个 principal 第二次调用 `walks` 为 0；`:151-160` 断言 `samePrincipal` 对两个不同对象各算一次（共 2 次），再换一个新对象变 3 次。

规范化文本本身也有讲究：`canonicalJson` 的注释说它「Built from its parts in one join, so the text is one flat string: keys are kept (a decision's, a reader's arguments), and text concatenated piece by piece is kept as the tree of its pieces (several times its size)」（`packages/chord/src/data/principal.ts:62-66`，实现在 `:140-178`）。`canonicalJsonOnly`（`:71-79`）在同一次遍历里拒绝非严格 JSON（bytes、函数、`undefined`、非有限数、类的实例、带额外属性的数组、accessor、symbol 键、环），用于 named query 的参数。

一个诚实的例外：`sameCause`（`packages/chord/src/data/failure.ts:94-105`）比较两个失败原因时，先按身份比 `details`，不相等才 `JSON.stringify`——注释写着「Details are rare and small (JSON): compared only when there are some」。这是规则里「共享值按身份比」之后仍然需要文本时的折中，代价被限制在「有 details 且已经不相等」的窄路径上。

`design.md` §30 的 cost guard 把这件事变成可断言的东西：全值遍历、深拷贝、编码、schema 校验、物化都作为普通 telemetry metric 上报（始终开启，没有测试模式），测试用内存 adapter 逐跳断言，例如「给一个 500 KB 文档加一条 note、10 个观察者：没有 walk、没有 copy、每个 hold part 在源头编码一次、中继不编码」（`packages/chord/docs/design.md:5676-5679`）。`packages/chord/test/support.ts:92-104` 的 `counted(work)` 就是拿 `chord.data.walks` / `validations` / `compilations` 三个计数器的入口。

## 为什么缓存必须是 WeakMap 且带 GC 测试

规则原文（`AGENTS.md:41`）：

> Cost and memory: no hot-path work a decision did not ask for (walks, copies, compilations, per-call allocations). The function doing counted work counts it through its context; call sites never count for others. **Caches are `WeakMap`s keyed by their owner, each with a GC test; no module-level strong caches.**

`design.md` §28 复述：「Caches are `WeakMap`s keyed by their owner; no module-level strong caches; no hot-path work no decision asked for.」（`packages/chord/docs/design.md:5460`）

### 为什么不能是模块级强缓存

Chord 的核心承诺之一是**插件可以在运行中的应用里被换掉**（`packages/chord/README.md:10`），而且共享对象**不保留消费方的契约**——理由写得很直白：「a copy kept by the shared object would keep its generation alive after a reload for as long as the hold lives」（`packages/chord/docs/design.md:1561-1566`）。

同一种「被留住的东西把不该活的东西拖活」在 `design.md` §5 有一整段：A kept error keeps no code（`packages/chord/docs/design.md:1007-1033`）——V8 会保留每个栈帧的函数和接收者直到栈被读成文本，一个插件自己的错误类会保留那个类（它的方法、它们闭包里的东西），一个 cause 是闭包也会。所以 Chord 规定：**原始错误只交给当下被交到的人，一切被存储、排队、之后才读的都是惰性副本**（`data/kept.ts`）。

缓存是同一个问题的另一面：模块级 `Map<key, value>` 会让 value 指向的插件代、facet、对象实例在最后一个真实持有者消失后继续活着。`WeakMap` 按 owner 作键，owner 走则条目走。

### 三个真实缓存

| 缓存 | 位置 | 键 | 计数 |
| --- | --- | --- | --- |
| principal 的默认键 | `packages/chord/src/data/principal.ts:32` | principal 对象 | `chord.data.walks`（每次规范化算 1） |
| principal 的线上 JSON | `packages/chord/src/data/principal.ts:49` | principal 对象 | `chord.data.walks` |
| 自定义 key 的缓存 | `packages/chord/src/data/principal.ts:51-60` | key 函数 → principal 对象 | — |
| 编译好的校验器 | `packages/chord/src/data/validator.ts:12-23` | 拥有 schema 的 Chord 记录 | `chord.data.compilations` |

`validatorFor` 的注释就是规则本身：「The validator of an owner's schema, compiled on first use (counted) and cached weakly by the owner」（`packages/chord/src/data/validator.ts:11`）。`design.md` §5 也点了同一处：「Provider schemas compile lazily at first use, cached in `WeakMap`s keyed by the schema owner; accepted versions' validators also on first use.」（`packages/chord/docs/design.md:988`）

### GC 测试长什么样

工具在 `packages/chord/test/support.ts`：

- `expectCollected(...refs)`（`:125-136`）：先在 10 轮内（每轮一次 `setImmediate` + `compiled()` + `gc()`）尝试；失败后再跑 200 轮只为**分类**——「collected later: pending async work the case did not wait for」还是「still retained: a real retainer」。注释强调「the verdict never turns a miss into a pass」（`:132`）。
- `compiled()`（`:112-117`）：等 V8 的后台编译（Maglev、TurboFan）落地。理由写在注释里：一个 job 会持有它正在优化的函数及其闭包上下文，所以 release 造出的闭包会在 job 运行期间保住已释放的 replica。
- `instancesOf(Class, method)`（`:1119-1136`）：弱记录某个类的每个调用过某方法的实例，给测试够不着的对象（hold、remote object）做 GC 用例。

用例长这样（`packages/chord/test/data/principal.test.ts:119-138`）：

```ts
it("never retains a dropped custom key function while its principal lives", async () => {
  const principal = { kind: "user", id: "u1" };
  const ref = (() => { const custom = () => "k";
    principalKey(principal, BACKGROUND_CONTEXT, custom); return new WeakRef(custom); })();
  await expectCollected(ref);
});
```

`packages/chord/test/host/reference.test.ts:83-85` 在文件顶层用 `instancesOf(RemoteObject, "hold")` / `instancesOf(ChordObject, "attempt")` 收集弱引用，供文件里十几处 `expectCollected` 使用。

### 这条规则抓到过什么

`packages/chord/test/host/retained.test.ts` 的注释记了一个真实泄漏（`:367-368`）：

> Found by this test (2026-11-26): `grantedMembers` kept one entry per combination of granted members ever seen for its contract version's life (fixed: its table holds its members weakly).

同一个文件测的是「宿主在工作来去之后留下了什么」（`:331`）：预热若干轮后记录对象计数，再跑若干轮，断言没有哪一类对象在增长（`:369-379`）；另外分别断言一轮的 server 对象/attempt/decision/hold/list、两侧引用与 replica、granted 集合、granted 成员组合都被回收（`:381-397`）。

这就是「每个缓存都要有 GC 测试」的价值：泄漏在没有 GC 断言时只是「内存慢慢涨」，在有断言时是一条会红的用例。

## packages/durable 承担什么

`packages/durable/README.md:3-7`：实验性（API 在版本间无通知地变）；「A durable agent harness. Conversations, model turns, tool calls, and your own state are committed to storage before anything is shown.」——**先提交再显示**，进程中途死掉后重开存储能接着干；死在模型请求中算一次失败尝试并重试，反复杀死进程的那个请求最终会结束。

概念表（`packages/durable/README.md:92-104`）：

| 概念 | 是什么 |
| --- | --- |
| Harness | 一个打开的存储加上跑 agent 的机制；所有改动走一条原子提交线，提交存好之前什么都不显示 |
| Conversation | 一份 transcript；`root()` 首次使用时创建根会话；句柄无状态，按 `id` 比较 |
| Entry | 一条不可变记录：`pi.user`、`pi.assistant`、`pi.tool-result`、`pi.system`、`pi.reset` 或你自己的种类 |
| Commit | 一次原子写：追加条目、改文档、建任务，要么全存要么全不存 |
| Document | 存在 transcript 旁边的带类型 JSON 状态：`pi.agent`、`pi.provider`、`pi.live`、`pi.inbox`、`pi.usage` |
| Task | 每步存 checkpoint 的持久状态机，重启后从最后一个继续；每个任务有 owner |
| Submission | 交给会话的东西（用户输入或要写的条目），可以 wait |
| Extension / Registry / Agent | 命名的一捆 tools、system prompt sections、hooks、wrappers、tasks；本进程装了哪些扩展；会话跑什么（模型、thinking、扩展、工具、指令、工作目录） |

一次被回答的输入展开成条目与任务（`packages/durable/README.md:106-113`）：

```text
submit(input) → pi.user
  pi.generation → pi.system (只在 prompt 或工具变了时), pi.assistant (tool calls)
    pi.tool × n → pi.tool-result × n   (归 generation 所有，由它等待)
  pi.generation → pi.assistant (answer) → submission done
```

它自己的子系统（目录可见）：`harness`（scheduler、generation、tool、compaction、submissions、task-graph、live）、`session`（session、transaction、writer、keys、forks）、`storage`（memory、indexeddb、jsonl、sqlite、store）、`tools`、`codemode`、`tool-search`、`images`、`env`、`testing`。

存储后端五选一（`packages/durable/README.md:1062-1070`）：Memory、IndexedDB（浏览器）、SQLite（WAL + `synchronous = NORMAL`）、JSONL（追加写，整份历史也在内存里）、Cloudflare Durable Object 的 SQLite。

**它与 Chord 的分工**：Durable 提供「agent 会话 + 任务 + 存储」这套语义；Chord 提供对象、引用、文档、store、link、registry、telemetry、watch。Durable 的 `WatchHandle` 已经搬进 Chord（`packages/chord/docs/design.md:5171`），`Context` 也直接是 Chord 的（`packages/durable/README.md:49`：`import { BACKGROUND_CONTEXT } from "@earendil-works/chord/context"`）。所以在 pi 里「一个 agent 跑起来」需要两层：Durable 的 Harness/Session，加上（p2/p3 里的）Chord host、facet 与 registry。

## 坑与不变量

- **params 不是配置，是身份。** 它只允许必填扁平标量，禁止默认值/可选/嵌套/未知字段（`packages/chord/docs/design.md:975-978`），声明期就检查（`packages/chord/src/contracts/params.ts:38-46`）。想加一个可选参数就是一次契约版本变更。
- **params 与参数从不被复制或冻结**（`packages/chord/src/data/README.md:61-62`、`packages/chord/docs/design.md:979-981`）：对象保留调用方的对象，靠约定不可变；提供方不得改写它们。
- **principal 从不落盘**（`packages/chord/docs/design.md:716-717`）：对象只持久化它自己 schema 的投影；想存身份，自己存一份投影。
- **自定义 principal key 必须在每个 host 上是同一个函数**（`packages/chord/src/data/README.md:24-26`）：不一样会**静默地**把身份劈成两半。
- **`local` 对象没有 principal**（`packages/chord/docs/design.md:789`、`packages/chord/src/data/params.ts:26-32`）：它的 handler 与引用都以 host 的身份行事。
- **「upward is a boundary」**（`packages/chord/docs/design.md:746-748`）：server 忽略来自子 host 的 principal 字段，worker 往 server 走时是 worker 自己；worker 要替用户行事就把用户当数据传，由 server 对象决定。
- **引用是唯一的间接层**（`packages/chord/docs/design.md:1434-1436`）：watch 与 derive 直接穿过引用的成员挂到对象自己的文档或 derive 上，没有额外一跳、没有拷贝。
- **引用的状态是 tagged union**（`packages/chord/src/host/ref-state.ts:19-23`），且 `loading`/`live` 是两个共享常量对象（`:32-34`）——native watch 按身份比较，所以状态变化必须是新对象。
- **`Binding` 的槽位按需创建**（`packages/chord/src/host/reference.ts:413-470`）：watches、parked calls、waiters、sources、held keys、events 都是 `undefined` 起步；一个没有事件成员的契约不给 binding 造任何事件簿记（`:497-501`）。
- **binding 不留全局强缓存**（`packages/chord/docs/design.md:996`）：只由被服务类型的注册和在途调用持有。
- **契约指纹是文本键，但只算一次**（`packages/chord/src/contracts/fingerprint.ts:70-73`）：`hash64(JSON.stringify({ normalFormVersion, value }))`，注释明说「Not a security boundary」（`:1-2`）；`NORMAL_FORM_VERSION` 保持 2 是为了让已存文档的指纹不失效（`:12-17`）。
- **`accepts` 表多一个映射都算错**（`packages/chord/src/contracts/accepts.ts:250-263`）：`unnecessary mapping` / `missing mapping` 都是抛错。
- **`sameJson` 的深度上限是 256**（`packages/chord/src/data/plain-json.ts:5-8`）：再深改走待比较对的循环，因为未优化帧在 5000 层相等值上会爆栈。
- **`expectCollected` 的两段式**（`packages/chord/test/support.ts:125-136`）：先 10 轮判失败，再 200 轮只为分类；「the verdict never turns a miss into a pass」。
- **`patchMethod` 的补丁必须随测试或 suite 结束**（`packages/chord/test/support.ts:1138-1176`）：共享 worker 里的测试文件共享 Chord 的类，留下的补丁会作用于之后的每个文件，每次再包一层、每层永久记录。详见 [09-工程规范与测试](09-工程规范与测试.md)。
- **切片推迟的活必须当场登记**（`packages/chord/docs/slices.md:609-611`、`AGENTS.md:45`）：写进 `slices.md` 的 Carry-over 里对应切片下，同一次改动。

## 这次没在源码里确认

- `packages/chord/docs/decisions.md`（644 KB）没有通读；本篇只引用了 `design.md` 与 `slices.md` 已经折叠进去的结论。
- `design.md` §22（wire）、§21（reload and rollout）、§11（kinds of state）的细节没有逐段核对，只在需要时读了 §3 的片段、§7 全文与 §24/§28/§30/§31。
- 「Chord v2 是否已经发布为 npm 上的 `@earendil-works/chord` 1.10.0、发布产物是否与 `packages/chord/src` 一致」没有核实（`packages/chord/package.json:2-3` 只给出 `version` 与 `description`）。
- `packages/chord/src/host/README.md`（80 KB）、`packages/chord/src/contracts/README.md`（14 KB）只读了 `src/data/README.md` 与 `src/contracts/accepts.ts` 等具体文件，没有通读这两份层 README。
- `packages/chord/test/bench/` 下的 benchmark 脚本没有跑也没有读；`docs/benchmarks.md`（199 KB）里的数字只在 `design.md` §30 与 `slices.md` 的转述中见到。
- `packages/durable/docs/spec.md`（440 KB）没有读；本篇对 Durable 的描述来自它的 `README.md`、`package.json` 与 `src/storage/store/storage.ts` 的文件头。
- `apps/p3`、`apps/chord-playground` 在当前 checkout 的 `apps/` 下不存在（只有 `p2`、`p2-mac`、`p4`、`p4-mac`、`p4-windows`），`design.md` 里提到它们的地方无法在源码里对照。
- `design.md` §26 的「Decision needed」列表（`:5275-5284`）只读了表头几行，没有逐条核对。

## 自检问题

1. Chord 的六个核心概念分别是什么？哪一个负责「让对象保活」？
2. 为什么第一版分层实现被删？切片定义里的「最薄端到端路径」解决了什么具体问题？
3. 实现一个切片时，实现者必须读哪三样东西？spec 里的章节引用算什么？
4. `params` 允许哪四种字段类型？禁止什么？它的身份键怎么拼？
5. `principalKey` 的默认实现是什么？为什么自定义 key 的缓存要再套一层按函数的 WeakMap？
6. `Binding` 类的五个状态分别是什么？它在 `released` 时带走了什么、丢掉了什么？
7. `AGENTS.md` 里「binding」有哪两处可对应的机制？其中哪一处明确要求「GC-tested; no global strong cache」？
8. 用 `in` 区分联合成员为什么不可靠？Chord 的 `RefState` 怎么组织才让类型收窄成立？
9. `sameJson` 为什么不造文本？它在什么深度之后改变算法，为什么？
10. 「文本键不可避免时造一次并留着」在 principal key 上怎么落实？测试怎么把它钉成 cost guard？
11. 模块级强缓存在 Chord 里具体会破坏什么？`grantedMembers` 的泄漏是怎么被发现的？
12. `expectCollected` 为什么要等 V8 的后台编译？为什么失败后还要再跑 200 轮？
13. `packages/durable` 的 Harness 是什么？它和 Chord 的 host 是什么关系？
14. Durable 的「先提交再显示」在一次被回答的输入上表现为哪些条目和任务？

## 60 秒口述

Chord 是 pi 的对象运行时，不是 agent 框架。它把应用拆成活在多个进程、插件可热重载的对象：契约定义类型，facet 只声明，Chord 负责激活；你拿到的永远是引用，引用让对象保活；数据在文档和 store 里，跨进程靠 link，每次调用带 principal。pi 的 agent 语义在 `packages/durable`，它用 Chord 存文档状态、用 pi-ai 调模型；反过来从 Durable 代码进 Chord 只有 `host.root` 一条路。Chord v2 是按垂直切片建的：第一版分层实现让每层为还不存在的调用方猜需求，长出没人看得懂的机制后被删；现在每个切片打通所有层的最薄路径，配 spec、feature map 和 carry-over，实现者和 reviewer 要对着三样东西检查。三条硬规则来自根 `AGENTS.md`：联合必须带 `kind` 而不能用 `in` 区分，因为 `in` 只说明字段存在、不说明是哪个成员；禁止按序列化比较，因为每次比较都分配，哪怕值没变——共享值按身份比，否则像 `sameJson` 那样逐字段比；缓存必须是按 owner 的 WeakMap 且每个都要有 GC 测试，因为模块级强缓存会把退役的插件代钉在内存里，`grantedMembers` 的泄漏就是 `retained.test.ts` 抓出来的。
