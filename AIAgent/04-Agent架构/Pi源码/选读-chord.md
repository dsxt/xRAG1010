# 选读：Chord

> 口径：2026-12-16。源码行号按提交 `e8ec20291`（2026-11-10）阅读；对不上就按符号名搜。企业运行时怎么借用这些形状，见 `../06-运行时与Pi对照.md`。
> 文中「优秀设计」在 `00-地图与阅读顺序.md`。公开包版本以各包 `package.json` 的 `1.5.1` 为准。

> 这份与企业运行时无关，只在要读终端或实验运行时时打开。

## 深挖七：Chord（对象运行时与热重载）

Chord 是多进程对象运行时。CLI 的 `Agent` 循环不经过它（见笔记开头的两条运行时）。这里只挖对象怎么被声明、引用、调用、落盘，以及一次 reload 怎么处理还在跑的调用。规则书是 `packages/chord/docs/design.md`（正文称它为 Chord v2，并且它就是包根 `@earendil-works/chord`）。`packages/chord/src/next/` 与 `docs/next/` 都不存在。

### 定位

Chord 解决的问题写在 `packages/chord/README.md:3`：对象可以同时活在 server、worker、浏览器标签里，插件换代码时宿主进程继续跑。它给出六样东西：

- **contract**：运行时值，用 `@earendil-works/pi-schema` 的 builder 描述成员。
- **facet**：一个插件对一个 host 的声明。工厂只声明，Chord 负责激活（`docs/design.md:27`）。
- **reference**：`get` / `hold` 交出去的句柄。本地和跨 link 是同一种写法。
- **document / derive / job**：对象拥有的 JSON、从 watchable 算出的值、比这次调用活得更久的工作。
- **principal**：每次调用的身份。link 盖章，应用定义类型。
- **reload**：在已经 `load` 过的 host 上换插件集合。数据、连接和能保住的在途工作留下来。

边界也是设计写明的。认证、起进程、选哪份插件，都是应用的入口代码：kernel 没有 `listen`，入口认证之后调用 `accept`（`docs/design.md:289-293`）。Chord 不跑模型循环，不写 CLI 的 JSONL 会话。一个 host 不关闭自己的 store：应用 `openStore`，在 `host.close` 之后再 `store.close`（`docs/design.md:265-266`）。OS 句柄只许对象自己 `open` / `close`，别的插件只能通过方法、状态或 registry 碰到它们（`docs/design.md:29-30`）。

依赖只有 `@earendil-works/pi-schema` 和 `@earendil-works/pi-telemetry`（`packages/chord/package.json` 的 `dependencies`）。`esbuild`、`ws`、`react` 是可选 peer，只在 `/plugins`、`/http`、`/react` 里 import。Durable 和 `pi-env` 坐在 Chord 上面；这一章不展开 Durable 的任务状态机。

设计的目录把 HTTP、workers、web 和终端面放在 §23，把和 Durable 的对齐放在 §24（`docs/design.md:12-16`）。下面不走那些可选组件。native（`self.open`）和 routine（`self.on` / `self.onLive`）只在它们碰到 reload 时出现：routine 在 restart 一开始就停，native 在旧 attempt seal 时以 reason `reload` 关闭，successor 再打开自己的（`docs/design.md:2076-2094`）。取舍的历史在 `docs/decisions.md`；和代码不一致时以 `docs/design.md` 为准，它写明自己是当前每一条规则的那一份（`docs/design.md:1-6`）。

插件怎么摆目录、一次 reload 里调用最多跑多久，写在 `docs/plugin-authoring.md`。那里的 5 秒和 host 的 `reloadDrainTimeout` 是同一条规则，后面按源码展开。

包版本是 `1.5.1`（`packages/chord/package.json:3`）。根导出是当前这套对象运行时，子路径见 README 的 Entry points 表。

### 文件地图

行数是文件的总行数。下面只列这一章要走的文件。`src/remote/` 不在目录名单的前几个名字里，跨进程调用的收发在那里，所以一并列出。

| 文件 | 行数 | 职责 |
|---|---:|---|
| `packages/chord/README.md` | 228 | 概念和 Quick start |
| `packages/chord/docs/design.md` | 3141 | 规则书。reload 在 §21，线协议在 §22 |
| `packages/chord/docs/plugin-authoring.md` | 276 | 插件作者要守的 reload 时限 |
| `packages/chord/src/contracts/declare.ts` | 247 | `local` / `remote` |
| `packages/chord/src/contracts/contract.ts` | 199 | 品牌句柄和 `ContractData` |
| `packages/chord/src/contracts/schema.ts` | 217 | `method` / `keyed` |
| `packages/chord/src/data/principal.ts` | 66 | principal 的 canonical key |
| `packages/chord/src/data/params.ts` | 43 | 对象 identity |
| `packages/chord/src/host/facet.ts` | 136 | `defineFacet`，setup 只在打开时有效 |
| `packages/chord/src/host/host.ts` | 1904 | `load` / `reload` / `get`，命运的启动顺序 |
| `packages/chord/src/host/reference.ts` | 1030 | 引用对象、停泊中的调用、`release` |
| `packages/chord/src/host/object.ts` | 1445 | 对象生命周期，`restart` 与 `retry` |
| `packages/chord/src/host/attempt.ts` | 1456 | 一次激活上的方法调用和 drain |
| `packages/chord/src/host/old-work.ts` | 69 | 调用链上的旧工作 |
| `packages/chord/src/host/staging.ts` | 385 | reload 前对工厂的无副作用录制 |
| `packages/chord/src/documents/definition.ts` | 179 | `defineState` |
| `packages/chord/src/documents/transaction.ts` | 594 | 一条线上的事务和 store step |
| `packages/chord/src/state/derive.ts` | 199 | 脏标记，读时重算 |
| `packages/chord/src/jobs/definition.ts` | 163 | `defineJob` |
| `packages/chord/src/jobs/job.ts` | 539 | intent / run / finish |
| `packages/chord/src/registries/registry.ts` | 89 | `defineRegistry` |
| `packages/chord/src/link/message.ts` | 228 | `Message` schema |
| `packages/chord/src/link/binary.ts` | 576 | 默认二进制 codec，`call.old` 的标志位 |
| `packages/chord/src/delta/index.ts` | 742 | `Op` / `WireOp` / `encoder` |
| `packages/chord/src/delta/tracker.ts` | 2319 | 所有权式不可变修订 |
| `packages/chord/src/store/store.ts` | 969 | 提交队列和 group commit |
| `packages/chord/src/remote/consumer.ts` | 379 | 调用方把 `call` 送上 link |
| `packages/chord/src/remote/provider.ts` | 638 | 提供方拆包并跑方法 |
| `packages/chord/src/remote/relay.ts` | 248 | 中继转发；不可信下游的 `old` 在这里丢掉 |

### 核心数据结构

#### Contract

声明出来的 contract 是带品牌的句柄。运行时只有 `kind`、`name`、`version`、`fingerprint`。类型形状 `"~shape"` 只存在于类型层（`packages/chord/src/contracts/contract.ts:26-33`）。真正的 schema 快照放在 `WeakMap` 里，展开或手造的副本会被 `contractData` 拒绝：

```ts
// packages/chord/src/contracts/contract.ts:145-152
export function contractData(contract: Contract): ContractData {
	const data = contracts.get(contract);
	if (data === undefined) {
		throw new Error(`${contract.name}: not a declared contract (spread and hand-built copies are refused)`);
	}
	return data;
}
```

`local` 是一张扁平成员表：schema 是状态，`method(...)` 是方法，`keyed(schema)` 是按 key 的文档。`remote` 按 variant 分状态和方法，并且必须有 `hostAddress(params)`。`hostAddress` 不进 fingerprint（`packages/chord/src/contracts/declare.ts:82-83`）。成员名在整个历史上只有一种 kind；方法在所有 variant 里签名相同；状态 schema 可以按 variant 不同（`packages/chord/src/contracts/README.md:53-55`）。`then`、`release`、`variant`、`state`、`retry` 不能当成员名，因为引用对象自己占了这些字段。

`method(args?, result?)` 省略的一侧是 `nul()`。参数 schema 为 `null` 时，实现和引用都省掉参数，调用写成 `clear(context)`（`packages/chord/src/contracts/schema.ts:210-216`，`contract.ts:156-160`）。

params 只能是必填的 `str()`、`int()`、`bool()`，或字符串的 `oneOf`。演化不能改 params，也不能改 variant 集合；要改就新开一条 history（`packages/chord/src/contracts/README.md:63-64`）。

下一版用 `evolve(previous, (e) => e...)`。它把 `previous.version + 1` 接到同一条 history 上，编辑函数必须把拿到的 editor 原样返回，否则 `editWith` 抛错（`packages/chord/src/contracts/evolve.ts:183-203`）。`local` 的编辑没有 variant 参数：`state`、`addState`、`removeState`、`args`、`result`、`method`、`addMethod`、`removeMethod`，以及 keyed 成员的 `keyed` / `addKeyed` / `removeKeyed`（`evolve.ts:80-118`）。`remote` 的状态编辑要带 variant 名（`evolve.ts:56-77`）。成员一旦在历史上是 state，就不能在后面的版本里变成 method。

fingerprint 是 normal form 的 `hash64`，16 个十六进制字符，和 link 上 `hold.fingerprint` 的 pattern 一致（`packages/chord/src/link/message.ts:94`）。normal form 带上 `NORMAL_FORM_VERSION`，现在是 `2`；改 normal form 就是改链路协议（`packages/chord/src/contracts/fingerprint.ts:8-15`、`33-36`）。`local` 的 normal form 是 `{ kind, params, members }`，`remote` 是 `{ kind, params, variants }`。`hostAddress` 不在里面。注释写明这不是安全边界（`fingerprint.ts:1`）。

旧消费者靠提供方的 `accepts`。映射是「旧 version 直接到当前 version」，每接受一个旧版，其后每一次编辑都要有一份映射，包括 no-op 编辑（`packages/chord/src/contracts/README.md:65-66`）。对得上的旧调用在 `Attempt.call` 里先把参数映射到当前签名，结果再映射回去（`attempt.ts:841-850` 的注释）。对不上的 hold 停在 `failed { waiting }`，原因是 `contract_mismatch`，引用留着上一份值，等下一次 publication（`docs/design.md:164-165`）。

#### Facet

`defineFacet` 只是把 setup 函数包起来（`packages/chord/src/host/facet.ts:85-87`）。`setUp` 调用它时有一个 `open` 标志。setup 返回之后，`host.serve` 和 `self.contribute` 再被调用会抛错（`facet.ts:100-103`、`130-134`）。同一 registry 贡献两次也在这里拒绝。

setup 可以做的事：`host.serve(Type, factory, options?)`、`host.serve(Registry, provider)`、`host.references(Type)`、`self.contribute`。工厂要同步，只返回实现。文档、routine、native 都在对象里面，所以 facet 自己在 `load` 之后不会再失败（`facet.ts:1-3`）。

`ServeOptions` 有三样：`accepts`（旧版本怎么映射）、`linger`（最后一个引用放开之后对象再活多久，默认 0）、`untraced`（这个类型的调用不打 `chord.method` span）。

#### 对象身份、principal、引用

进程内 identity 由 `identityKey` 拼出来：`name|key|principalKey`，各段转义后用 `|` 连接。`local` 不接收 principal 这一段（`packages/chord/src/data/params.ts:25-31`）。params 的 key 是声明顺序上的字段值，同样转义后用 `|` 连接（`params.ts:9-22`）。所以 Quick start 里的 `Greeter` 是「每个 `language` 一个对象」，全主机共享，不按调用者拆开。`remote` 才是「每个 (类型, params, principal key) 一个对象」（`docs/design.md:55`）。

principal 是带 `kind` 的 JSON。Chord 不把它落盘（`packages/chord/src/data/principal.ts:7-8`）。默认 key 是 canonical JSON：对象键排序，`-0` 写成 `0`，按对象身份缓存在 `WeakMap` 里（`principal.ts:17-28`、`50-57`）。应用可以传 `principalKey`，但每个 host 必须是同一个函数（`principal.ts:10-11`）。

`get` 返回的 `Reference` 是一张按成员填出来的普通对象。构造时按当前版本的每个 variant 填成员：状态成员是 `ReferenceMember`，方法是闭包，另外挂上 `release`、`retry` 和 getter `state`。`remote` 再加 getter `variant`（`packages/chord/src/host/reference.ts:276-295`）。`ReferenceMember.value` 读的是提供方的 source 或 constant（`reference.ts:824-835`）。

引用对外只有四种状态（`packages/chord/src/host/ref-state.ts:18-22`）：

```ts
// packages/chord/src/host/ref-state.ts:18-22
export type RefState =
	| { readonly kind: "loading" }
	| { readonly kind: "live" }
	| { readonly kind: "failed"; readonly cause: FailureCause; readonly retryAt: number | undefined }
	| { readonly kind: "ended"; readonly error: ChordError };
```

`loading` 覆盖对象还在激活、停在依赖上、等第一次 publication、parent link 还没接上、以及 link 掉了正在重连。`failed` 里 `transient` 带 `retryAt`（退避到点自己再试），`broken` 不自动重试，`waiting` 等下一次发布或 `retry()` 把它叫醒。`ended` 是终态：持有者自己 `release` 是不带 reason 的 `released`；对象结束是 `released/ended`；host 关闭是 `released/closed`；撤销是 `forbidden/revoked`（`ref-state.ts:9-16`）。`ref.state` 是 `NativeWatchable`，每一次换成另一个状态对象都会通知 watch；同一次状态对象不发帧（`ref-state.ts:74-78`）。

`Binding.#call` 按这四种状态分支：`live` 才把调用交给 target；若还有停泊队列没发完，新调用排在后面，避免超车。`loading` 进入 `ParkedCalls`，对象 live 之后按到达顺序发出。`failed` 和 `ended` 直接抛当时的错误（`reference.ts:733-747`）。`release` 幂等（`reference.ts:681-689`）。

对象什么时候结束，看 `#idle`。没有持有者、没有正在 running 或 finishing 的 job，并且不是 params 为空的 `local`（那种是 host-lifetime，跟 host 一起活）时：非 live 或 `linger === 0` 立刻 `end()`；live 且 `linger > 0` 则起一个定时器，到期再 `end()`。新的 `hold` 会清掉这个定时器（`packages/chord/src/host/object.ts:622-631`、`1348-1367`）。job run 也算持有者。`countRuns` 在 `delta > 0` 时 `#stopLingering`，最后一条 run 结束且没有引用时，走和最后一次 `release` 一样的 `#idle`（`object.ts:761-769`）。

所以 Quick start 的 `german.release()` 在默认 `linger` 为 0 时，`unhold` 进 `#idle`，`end()` 在 `release()` 返回前跑完。返回之后再 `get` 同一 params，是新的一次激活。`linger: 1000` 时，这一秒内的 `get` 加回 `#holders` 并 `#stopLingering`，工厂不重跑，文档还是那一份。

#### Document、derive、job、registry

文档用 `defineState(name, { schema, version, initial, ... })` 声明。根必须是 JSON 对象。`persist: true` 还要 `checkpointWhen`，并且只能出现在 params 为空的 `local` 类型上、host 有 store 的时候（`packages/chord/src/documents/definition.ts:56-60`，`documents/README.md:35`）。文档属于 `ChordObject`，不属于某一次 attempt：重试和 reload 的 successor 拿到的是同一批 slot（`packages/chord/src/host/object.ts:187-188`，`documents/README.md:52-53`）。

`initial()` 只在这个定义第一次被使用时对照 schema 检查一次（`definition.ts:150-156`）。同一 version 换了 fingerprint（schema 变了却没 bump version）会把对象打成 `broken`，数据留着（`documents/README.md:66-67`）。

工厂里 `self.state(Definition)` 拿到的句柄在对象的历次 attempt 之间是同一批文档。单例句柄有 `value`、`watch(ctx)`、`change(fn, ctx)`、`retire(ctx)`。keyed 句柄有 `get`、`keys`、`watch`、`change`、`retire`，另外 `at(key)` 只能在工厂里调用：它把这个 key 钉住，直到下一次工厂返回，缺席时 watchable 的值是 `initial()`（`documents/README.md:20-28`、`39-43`）。持久化的 key 在对象的线上第一次被读时加载，读着、钉着或被 watch 时留在内存里，空闲十分钟后逐出；缺席的 key 不缓存。

`self.tx` 的回调里只能 `await tx.*`。`tx.draft(handle, key?)` 在同一事务里对同一文档返回同一份草稿；冷的持久化 key 会先加载。`tx.retire` 对缺席的 key 是空操作。`tx.start` 把 job 的 intent 和这次文档、表的写入放进同一次提交。表的 `put` 是 upsert，key 列不能改。`tx.get` 能看见本事务自己的单键写；批量写之后的 `get` 看不见那些行（`documents/README.md:45-48`，`store/README.md:50-52`）。回调 resolve 时若 `ctx` 已 abort 或 attempt 正在结束，事务丢掉，回调的结果以 `released/discarded` 拒绝。没改过的草稿不产生提交。草稿在事务结算后作废，要从回调里带走普通值。

`change` 和 `retire` 是单文档简写，谁拿到句柄谁都能调。只有 owner 写自己的文档，这是约定，运行时不拦（`documents/README.md:64-65`）。旧 handle 的 version 低于 slot 时，使用被拒 `released/version`（`documents/README.md:53-54`）。reload 的 seal 会把还拿着旧 version 的调用切在这道栅栏上（`docs/design.md:2065-2066`）。

derive 是 `Derive`。commit 只把它标脏；真正的 `compute` 发生在下一次读，并且一批里最多算一次（`packages/chord/src/state/derive.ts:36-39`、`62-66`）。状态是 `dirty`、`clean`、`failed`、`detached` 四种。`value` 在 `clean` 时直接返回，`dirty` 时 `#recompute`，后两种抛保存的错误（`derive.ts:62-66`）。

```ts
// packages/chord/src/state/derive.ts:156-178
	#recompute(): JsonValue {
		return this.batch.compute(() => {
			try {
				this.batch.count("chord.derive.computes");
				const values = this.#sources.map((source) => source.value);
				let value: JsonValue;
				try {
					value = this.#compute(values);
				} catch (error) {
					if (!this.#failing) this.#report?.(handedOut(error));
					this.#failing = true;
					throw error;
				}
				this.#failing = false;
				this.#state = { kind: "clean", value };
				this.#good = value;
				return value;
			} catch (error) {
				this.#state = { kind: "failed", error };
				throw error;
			}
		});
	}
```

源自己抛错时，derive 用同一个错误失败，不再包一层；`#report` 只报 `compute` 自己抛的错，并且一次失败过程只报一次，下一次算出值就结束这段（`derive.ts:80-82`、`165-170`）。已经脏的 derive 不再向下标：它的依赖在下次读时会先重算自己（`derive.ts:105-115`）。被 watch 时，`deliver` 用 `diffRevisions` 把上一帧和这一帧收成 ops；上一帧还没有值时发 `[["r", after]]`。源文档在这一批里 retire 过，即使 ops 为空也要带上 retirement（`derive.ts:130-153`）。对象 `detach` 之后 watch 以 `ended` 结束，再读一直抛对象的错误（`derive.ts:93-102`）。

跟不上的消费者用 `PendingOps` 把还没取走的批次折起来。叶子 op（字符串 `a`，或标量 `s`）折进同一路径上最后一条叶子 op；`p`、`m`、`d`、`t` 以及对象或数组的 `s` 会截断前面的折叠；`r` 把前面的丢掉。折完仍超过 10000 条时只留替换，调用方发送 `[["r", value]]`（`packages/chord/src/delta/README.md:85-112`）。watch 的监听器还在跑时，新变更合成一次调用，规则相同（`packages/chord/README.md:190-195`）。

job 是调用启动、调用结束后还在的工作。`defineJob` 的 `args` 不能含 `bytes()`，因为 `running` 要把参数带着走（`packages/chord/src/jobs/definition.ts:17-18`、`78-79`）。阶段是 intent（一次事务里 `start`）、run（事务外）、finish（再进一次事务）。`persist.resume` 只能是 `"rerun"` 或 `"abandon"`（`definition.ts:40`）。

`start` 在对象的那条线上开事务，提交之后才解析出 `Run`，然后才跑 `run`。同一 `key` 若已有未结束的 run（含本事务里更早的 start），返回那一条，参数不做比较。达到 `concurrency`（running 加 finishing，再加本事务里已经 start 的）时拒绝 `unavailable/busy`。只是去重、没有新 run 的 start 不产生提交（`packages/chord/src/jobs/README.md:51-60`）。`finish` 自己的事务不占这个并发名额，所以 `finish` 里可以再 `start` 同一个 job、甚至同一个 key。

一次 run 的结局是带判别字段的 `Outcome`：`done` 带 `result`，`failed` 带 `JobError`。`JobError` 三种：`threw`（`run` 抛错；普通异常收成 `PluginError`，code `internal`）、`aborted`（reason 为 `abort`、`restart` 或 `reload`）、`restart_limit`（持久化 run 连续被切断五次）（`definition.ts:50-65`）。内存里的 run 在 attempt 被 reload seal 时走 `aborted`、`reason: "reload"`（`docs/design.md:2026`）。`run` 在 abort 之后若仍然返回了结果，结果保留；abort 之后才抛，才记成 `aborted`（`jobs/README.md:76-79`）。

registry 是共享 token：`kind: "registry"`、名字、版本。定义它的插件用 `host.serve(R, { compose, accepts? })` 当唯一 provider。`compose` 必须同步、必须返回一个值；抛错算 owner 的 bug，上次成功的组合留着（`packages/chord/src/registries/registry.ts:14-20`、`56-65`）。一个 facet 对同一个 registry 最多贡献一条（`facet.ts:124-127`）。

这些字段里，会持久化的是：`persist: true` 的文档、表行、`persist` 的 job run，以及 store 的 `lastSeq`。principal、引用、derive 的脏标记、内存 job、`self.writable` 都只在进程里。Chord 不把消息正文发给 LLM；那是 Durable / agent 的事。

### 关键流程

#### Quick start，逐行

下面是 `packages/chord/README.md:46-74` 的例子，拆成两段，按源码说明每一行在做什么。

```ts
// packages/chord/README.md:46-64
import { createHost, defineFacet, local, method, obj, str, constant } from "@earendil-works/chord";
import { BACKGROUND_CONTEXT } from "@earendil-works/chord/context";

const context = BACKGROUND_CONTEXT; // every call takes a context, used for cancellation

// A contract: params select the instance (one object per language), members are state and methods.
const Greeter = local("example.greeter", {
	version: 1,
	params: { language: str() },
	members: { language: str(), greet: method(obj({ name: str() }), str()) },
});

// A facet serves types with factories; a factory only declares and returns the implementation.
const facet = defineFacet((host) => {
	host.serve(Greeter, ({ language }) => ({
		language: constant(language),
		greet: async ({ name }) => (language === "de" ? `Hallo ${name}` : `Hello ${name}`),
	}));
});
```

1. 从包根引入声明和 host。`local`、`method`、`obj`、`str` 在 contracts；`constant` 在 `packages/chord/src/state/watchable.ts:185`。`BACKGROUND_CONTEXT` 来自 `@earendil-works/chord/context`，取消信号是空的，遥测 span 是 noop。
2. `context` 会传给 `load`、`get`、`greet`、`close`。取消、principal 和调用链都挂在这个参数上，没有环境上的「当前 span」（和笔记设计 19 同一条规则）。
3. `local("example.greeter", ...)` 做一次声明检查：名字合法、键只能是 `version` / `params` / `members`、params 是必填标量。返回的 `Greeter` 进 `WeakMap`。`version: 1` 是这条 history 的基版。`params.language` 是 `str()`，所以 `{ language: "de" }` 和 `{ language: "en" }` 是两个 identity。
4. `members.language` 是状态 schema，引用上是 watchable。`greet` 的参数是闭合对象 `{ name: string }`，结果是 `string`。调用形态是 `greet(args, context)`。
5. `defineFacet` 不跑工厂。`host.serve` 只在稍后的 `load` 里、setup 还开着的时候把工厂登记进表。
6. 工厂的参数解构出 `language`。返回值里 `language: constant(language)` 是一个永不发变更帧的 watchable，值就是当时的字符串（`watchable.ts:184-187`）。`greet` 是普通 async 函数，Chord 不检查它的返回类型；schema 是给跨 link 和旧版本映射用的。这个方法没有读 `context`，所以它自己不会因为调用方 abort 而停；abort 会拒绝调用方的 Promise，处理函数要自己看 `ctx.abortSignal`。

```ts
// packages/chord/README.md:66-74
const host = createHost({ onError: (error) => console.error(error) });
await host.load([{ name: "@example/greeter", facet }], context);

const german = await host.get(Greeter, { language: "de" }, context); // live: state has values, methods can be called
console.log(german.language.value, await german.greet({ name: "Mario" }, context)); // de Hallo Mario
german.release(); // the last reference released ends the object
await host.close(context);
```

7. `createHost` 没有 `address`、没有 `principal`，这是一个 client host。`incarnation` 由 Chord 自己铸 uuidv7，不从选项传入（`docs/design.md:286-288`）。`onError` 收后台失败，例如激活失败、drain 超时、存储失败。默认 `closeTimeout` 30 秒，`readyTimeout` 60 秒，`reloadDrainTimeout` 是二者里较小的那个、默认 5 秒（`packages/chord/src/host/host.ts:619-621`）。
8. `load` 每个 host 只能跑一次（`host.ts:632`）。插件名必须像 npm 包名，`@example/greeter` 通过。setup 同步执行，`Greeter` 进入已发布类型表，整批在一个 batch 里发布（`host.ts:667-670`）。这个类型带 params，不是 host-lifetime（host-lifetime 要求 params 字段数为 0，`packages/chord/src/host/staging.ts:163`），所以 `load` 的启动栅栏不会先把德语对象拉起来。`load` 解析为 `{ failed: [] }`，例子没有看这个返回值。
9. `get` 在 `load` 之前会立刻拒绝 `not_ready`（`host.ts:301-306`）。这里 `load` 已经完成。params 用编译过的闭合对象检查；多出来的字段是 `invalid/params`。`local` 类型放在本 host。对象还不存在就创建，跑工厂，引用等到 `live` 才解析。`german` 是那个普通对象：`language` 有 `.value`，`greet` 是函数，`release` 在上面。
10. `german.language.value` 读 constant，得到 `"de"`。`greet({ name: "Mario" }, context)` 走 `Binding.#call`。对象已经 live，于是 `#send` 把调用交给本进程的 attempt（`reference.ts:733-756`）。参数在 attempt 里按 schema 检查，然后跑工厂返回的那个 async 函数，得到 `"Hallo Mario"`。第二个参数是 context，不能省。
11. `release()` 把这一个引用放掉。没有别的持有者，`linger` 默认 0，对象结束。再调用 `greet` 会抛 `released`。
12. `close` 先关 link（这个例子没有），封住 root scope，然后立刻结束每个对象，再按「最后 live 的先拆」拆掉（`host.ts:393-397`）。native 的 `close` 抛错会收成 `AggregateError`。

同一个 `language` 再 `get` 一次、并且上一个引用还没 `release`，工厂不会再跑：identity 相同，引用加在同一个对象上。先 `release` 再 `get`，默认 `linger` 为 0，是一次新的激活。

#### 引用被放到哪一台 host

`get`、`hold` 和链路上到来的 `hold` 先按地址选路，再检查提供方。`local` 没有 `hostAddress`，留在本进程。`remote` 的地址由调用方用 `hostAddress(params)` 算好，放进 `hold`；中继不打开 contract（`docs/design.md:127-131`、`137-146`）。

| 条件 | 去向 |
| --- | --- |
| `local`；或算出来的地址就是本 host；或到来的 hold 点名本 host | 在这里对照已服务的类型 |
| 地址的 kind 在本 host 登记了 `route` | 先 `authorize(principal, address)`，再走那条 link |
| 其余 `remote` | 走 parent link。从 parent 进来的 hold 不再送回去，结果是 `unavailable` |
| 这台 host 从来没有 parent | `unavailable` |
| parent 掉了 | 停在这条路径上，`loading`，直到下一次 `connect` |

放在本 host 之后才做版本检查：有对得上的提供方就绑定；还没 publication 是 unbound `unpublished`，引用显示 `loading`；这个名字没人服务，或服务成了另一种 kind，是 `not_served`；version 或 fingerprint 不合，或提供方把 `hostAddress` 算到别处，是 `version` 或 `invalid/host_address`。后三类都是 `failed { waiting }`，挂在这个名字的索引上，下一次服务这个名字的 publication 会叫醒它们（`docs/design.md:156-175`）。`authorize` 返回 false、params 不合法、依赖成环，是 `failed { broken }`，不进索引。

`route(Kind, { authorize, resolve }, context)` 要在 `load` 之前、每个 kind 一次。`resolve` 对每个地址同时最多跑一个：第一个 hold 启动它，后来的等同一条 link。被拒绝的 `resolve`，或握手前就已经关闭的 link，让这条地址上的持有者进入 `failed { waiting }`。再次 resolve 只发生在新的 hold、`RouteHandle.retry(address)`，或一条完成过握手的 link 在仍有 hold 时掉线（`docs/design.md:316-330`）。`host.close` 会 abort 传给 `route` 的 context。不要把这份 signal 交给 `fork`：子进程因此退出时，Node 会发没有监听器的 `error`，进程可能直接死掉。Chord 自己在 `close` 时关 link，worker 跟着 parent link 的关闭退出（`docs/design.md:241-246`）。

link 只搬有序的整帧 `Uint8Array`。`memoryLinkPair` 用 `queueMicrotask` 交付，关一端时另一端再晚一个微任务关闭（`docs/design.md:339-340`）。`ipcLink` 忽略通道上不是 `Uint8Array` 的消息，应用的启动消息可以和 Chord 帧共用一条 IPC，并且在 listener 装上之前到达的帧会先排队（`docs/design.md:341-345`）。`webSocketLink` 只要二进制帧，文本帧关掉 link（`docs/design.md:346-349`）。

每端先发 `hello { protocol, incarnation, calls }`。`calls` 是这一侧对每个 origin 同时接受的调用个数。心跳默认 15 秒发 `ping`，30 秒没有对端消息就关（`host.ts:622`）。第一条消息不是本 codec 的 `hello`、协议版本不是 `1`、或处理函数抛错，都是 `protocol_error`，link 关掉（`link/README.md:115-120`）。`trusted: true` 跳过 `MESSAGE` schema；分帧、codec 和解开 part 的检查还在。principal 只在 parent link 上认 hold 自己带的那份，可信并不让子进程冒充调用者（`link/README.md:69-71`，`provider.ts:373-382`）。

#### 一次跨进程方法调用

Quick start 是本进程 `local`。跨进程要用 `remote`：调用方自己用 `hostAddress(params)` 算出地址，放进 `hold`；中继只看地址，不打开 contract（`docs/design.md:127-131`）。本地调用在 `Attempt.call` 就结束。远程调用多出来两段：先 `hold` / `bound` 把引用变成 `live`，再发 `call`。

**绑定。** `Consumer` 发出 `hold`：本方向的 hold id、类型名、version、16 位十六进制 fingerprint、params part、调用方算好的 `address`。parent link 上还可以带 principal、incarnation、激活链 `chain`（最多 32 个 instance id）和 part 上限 `limit`。这些可选字段在别的链路上被忽略，子进程不能自称别人（`packages/chord/src/link/message.ts:88-106`，`packages/chord/src/remote/provider.ts:373-382`）。

提供方把 hold 放在本 host 或继续中继。放在本 host 时，对照这里服务的那一个类型：名字没有、kind 不对、version 或 fingerprint 不合、提供方自己的 `hostAddress` 把 params 放到别的地址，这条请求停在 unbound，`failed { waiting }`，等下一次 publication 再查（`docs/design.md:156-168`）。对上之后，`bound` 消息带着 variant 下标、每个状态成员的快照（或该成员的 `failed`），名字都是绑定版本里排好序的下标（`message.ts:125-130`，`packages/chord/src/remote/hold.ts:413-421`）。快照在发 `bound` 的同步步里取下，之后的 ops 从这份快照往后接。consumer 把若干 hold 的 `bound` 在一个 batch 里 adopt，引用变成 `live`，然后回一条 `ack`（`packages/chord/src/remote/consumer.ts:247-250`）。`ack` 对在途的 `bound` / `state` 按 origin 计窗口：提供方收到 `ack` 才认为消费方已经应用，之后发出的 `call` 排在这个 `ack` 后面（`provider.ts:515-528`）。

consumer 应用完 `bound` 之后回 `ack`。同一方向保持顺序，所以这次 `ack` 之后才发出的 `call` 会排在它后面到达；提供方据此知道这次调用看见的是已经应用的快照（`provider.ts:515-528`）。

此后每个状态变更是 `state`：成员 ops，外加 `retired` 下标列表，表示自上一帧以来哪些文档被 retire（`message.ts:131-138`）。窗口按 origin 计，每条已应用的 `bound` 或 `state` 对应一条 `ack`（`message.ts:138-139`）。`loading` 表示对象换 attempt，消费方保留最后的值，在途调用继续等（`docs/design.md:2048-2050`）。`failed` 带 `transient` / `broken` / `waiting` 和可选的 `retryIn`。`gone` 是 hold 本身结束。

**调用。** 引用已经 `live` 之后，方法调用走下面这条链。

```mermaid
sequenceDiagram
  participant B as Binding
  participant R as RemoteObject
  participant C as Consumer
  participant P as Provider
  participant A as Attempt
  B->>R: call(method, args, context)
  R->>C: side.call(holdId, methodIndex, args)
  C->>P: Message kind call
  P->>A: hold.call 进入 Attempt.call
  A-->>P: 处理函数的结果或拒绝
  P-->>C: result 或 error
  C-->>B: Promise 落定
```

1. 引用上的方法闭包调用 `Binding.#call`。`refState` 是 `live` 才 `#send`。`#send` 用引用自己的 `AbortController` 链上调用方的 signal：引用结束时，在途调用的调用方被拒绝，处理函数的 context 被 abort（`reference.ts:243-245`、`750-756`）。
2. 目标若是本 host 的 `ChordObject`，`Target.call` 进 `Attempt.call`。目标若在 link 另一头，实现是 `RemoteObject.call`（`packages/chord/src/remote/remote-object.ts:223-232`）。它用绑定 variant 的方法名表找下标。名字不在这张表里，立刻 `invalid/member`，消息还没发。参数不在调用方检查，注释写明由提供方检查。
3. `Consumer.call`（`packages/chord/src/remote/consumer.ts:93-128`）组 payload。无参方法不带 `args`。schema 有 `bytes()` 叶子时附 `segments`。往 parent link 送的参数不压缩，因为 child 方向的压缩参数会被提供方当成协议错误（`consumer.ts:97-101`，`provider.ts:408-410`）。`link.host.oldWork.of(context)` 为真时带上 `old: true`（`consumer.ts:114`）。调用方 abort 时，还在窗口里的调用直接取消；已经在飞的发 `abort`（`consumer.ts:213-224`）。
4. 调用窗口来自对端 `hello` 的 `calls`（`packages/chord/src/link/message.ts:86-87`）。拿到槽之后 `#send` 分配本方向的 call id，发出：

```ts
// packages/chord/src/remote/consumer.ts:195-210
	#send(call: OutgoingCall): void {
		const id = this.#nextCall++;
		call.id = id;
		this.#calls.set(id, call);
		const { hold, method, args, segments, trace } = call;
		this.#link.send({
			kind: "call",
			call: id,
			hold,
			method,
			...(args === undefined ? {} : { args }),
			...(segments === undefined ? {} : { segments }),
			trace,
			...(call.old ? { old: true as const } : {}),
		});
	}
```

5. link 只搬 `Uint8Array`。默认 `binaryCodec`。`call.old` 占 kind 字节的 `0x20`，origin 占 `0x80`，trace 占 `0x40`（`packages/chord/src/link/binary.ts:46-53`、`79`）。不可信 link 在解码后再用 `MESSAGE` schema 查一遍；可信 link 跳过这层 schema，分帧和 owner 自己的检查还在（`packages/chord/src/link/README.md:69-71`）。`hello` 的 `protocol` 必须等于 `PROTOCOL_VERSION`，现在是 `1`（`packages/chord/src/data/errors.ts:6-7`）。对不上就关 link。
6. 提供方 `Provider.#call`（`provider.ts:402-456`）。不认识的 hold id 直接忽略。并发超过本端窗口是协议错误。hold 若是中继，先按本 link 的 part 上限检查字节，再转发。下游 link 不可信时，`old` 被剥掉再送上游（`packages/chord/src/remote/relay.ts:172-173`、`244-247`），页面不能自称旧工作。还不能调用的 hold 回 `not_ready`。方法下标越界是协议错误。参数 part 在这里 `openPart` 再 `parsePayload`；超过上限，这一次调用失败 `too_large/part`，link 还在。
7. `old === true` 并且 link `trusted` 时，这次调用记入本 host 的旧工作计数，context 换成 `asRemoteOldWork`（`provider.ts:444-455`）。否则用 link 自己的 context。
8. `Hold.call` 转到对象当前暴露的 attempt：`Attempt.call(method, args, context, caller, version, parent)`（`packages/chord/src/remote/hold.ts:396-398`）。parent link 上，hold 可以自带 principal 和 incarnation；别的 link 上，身份是这条 link 盖的章，子进程不能自称别人（`provider.ts:373-382`）。
9. `Attempt.call` 先查方法在不在、再用该 version 的 schema 查参数。旧 version 走 `accepts` 的向前映射，结果再映射回去。检查失败直接拒绝，处理函数不跑（`packages/chord/src/host/attempt.ts:860-874`）。通过之后，调用在跑起来之前就登记进 `#running`，这样 drain 数得着它，哪怕处理函数马上把对象结束掉（`attempt.ts:889-898`）。处理函数拿到的 `ctx` 是 `CallContext`：principal、incarnation、`ctx.get`，并且它自己就是调用链的一个节点（`packages/chord/src/host/ctx.ts:14-24`、`37-39`）。`local` 对象的处理函数以 host 的 principal 行动；`remote` 对象以 hold 上的 caller 行动（`attempt.ts:878-881`）。
10. 结果经 `#run` 编成 `result`（`null` / `undefined` 省略 value）或 `error`。编不出结果时，错误被当成这次调用的 `error` 送回，不关 link（`provider.ts:479-492`）。线上的错误只有 code、reason、message 和 JSON details（`docs/plugin-authoring.md:145-150`）。consumer 收到 `result` / `error` 后解析 Promise。
11. link 关掉时，在途和还在窗口里的调用一律拒绝 `unavailable`，消息是 `"the link closed"`，并且不会重发（`consumer.ts:186-192`）。引用可以在新 link 上重新 hold，那是另一条调用。

成功路径上，调用方看到的是处理函数的返回值。参数不合法是提供方的 `invalid/args`，方法名不在 variant 里：调用方在发之前就 `invalid/member`，提供方在下标越界时则是协议错误并关 link。调用方 abort 发 `abort`，提供方 abort 处理函数的 signal（`provider.ts:502-507`），调用方自己的 Promise 已经在 consumer 里按 abort reason 拒绝。

#### Reload 的 fate 和在途调用

`host.reload(facets, context)` 要的是 **load 之后的完整插件集合**。同一个 facet 对象表示没改，setup 不再跑。不在集合里的已加载插件被移除。新出现的是新增（`host.ts:283-299`）。reload 在每个 host 上串行：`#reloading` 链把下一次接在上一次后面（`host.ts:715-726`）。

步骤和 `docs/design.md:1978-1984` 一致，代码在 `#reloadSteps`（`host.ts:757-773`）：

1. **staging**，同步。每个要换的插件跑新 setup。受影响对象若类型还在，就用 `recordFactory` 对着录音用的 `self` 再跑一遍新工厂（`packages/chord/src/host/staging.ts:189-197`）。录音只记下文档、表、job、贡献和 `self.get` / `self.registry` 请求，句柄是惰性的，不激活、不打开 native。某一插件的新代码抛错，它留在旧 facet 上（新增的则被丢掉），staging 再来一轮。然后是闭包规则：一个改过的插件，若它录到的请求会因为「别人被迫留在旧代码」而绑不上，它自己也留在旧代码（`host.ts:860-881`）。
2. **commit**，一个 batch。已服务类型换成 staged 表，registry 重新 compose，按插件替换 facet 贡献（`host.ts:917-938`）。
3. **fate**。先处理移除，再处理 restart / retry。全部启动之后，restart 才 `startSuccessor`，这样新的请求绑到的是新类型表（`host.ts:954-965`）。

报告里的 kind 只有四种（`host.ts:436-445`）：

| `ReloadedObject.kind` | 何时 |
|---|---|
| `ended` | 类型被拿掉。持有者的请求不结束，他们以 `not_served` 继续等 |
| `retried` | 对象当时不是 live（失败、停泊、正在激活、在退避）。新 attempt 用新代码 |
| `restarted` | 当时 live。旧 attempt 先服务旧工作 |
| `parked` | restart 的 readiness 或 retry 的第一次依赖检查发现失败，`cause` 附在报告上 |

`reloadFate()` 的分法就是「live 则 restart，否则 retry」（`packages/chord/src/host/object.ts:878-881`）。纯 swap 已经被「每个受影响的 live 对象都 restart」这条决策取代（`docs/design.md:2019-2020`）。

restart 的旧工作规则：

- commit 时已经在这个对象上跑的调用，以及它们通过自己的 `ctx` 再发出的调用，是旧工作。`OldWork.of` 沿 `CALL_CHAIN` 向上找 `draining === true` 的节点。计数为 0 时直接返回 false，reload 之外不走这条链（`packages/chord/src/host/old-work.ts:44-50`）。
- 跨 host 时，consumer 把这种调用标成 `call.old`。只有 trusted link 的提供方承认它（`provider.ts:444-446`）。中继从不信任的下游剥掉这个标志（`relay.ts:172-173`）。
- 旧工作跑在还开着的旧 attempt 上，句柄仍然有效（`object.ts:896-902`）。新调用在门口等，等 successor live，上限是 `readyTimeout`，超时 `unavailable/park_timeout`（`docs/design.md:2046-2047`）。
- 旧 attempt 的 seal 条件：successor 在 staging 里录下的请求都已就绪（live、ended，或失败原因不是另一台 host 的版本错位），并且 `#running` 里的调用和 routine 调用都排空。`drainCalls` 在等待期间会把新路由进来的旧工作也算进去。时间上限是 `reloadDrainTimeout`（`attempt.ts:751-764`，`object.ts:930-932`）。到点上报 `drain_timeout`，还在跑的方法被切成 `released`。插件作者指南把这条写成硬规则：超过几秒的工作要做成 job，因为 5 秒一到调用就被 `released`（`docs/plugin-authoring.md:161-167`）。
- seal 之后 native 以 reason `reload` 关闭，successor 才跑工厂（`object.ts:936-943`）。文档和表留在对象上。内存 job run 以 `aborted { reason: "reload" }` 结束；持久化的 run 停掉再按 `rerun` 或 `abandon` 恢复（`docs/design.md:2026`）。`self.writable` 从新的 initial 重新开始（`docs/design.md:2074`、`2156`）。
- 旧工作若等的正是「自己这条旧 attempt 的激活」，立刻失败 `unavailable/reload_cycle`（`docs/design.md:2085-2087`，错误原因表在 `errors.ts:22-23`）。方法里开的 `host.root` 必须把方法的 `ctx` 传进去（`withoutAbortSignal(ctx)`），那些调用才算旧工作（`plugin-authoring.md:165-166`）。

`context` 在 commit 前 abort：什么都不变，拒绝 `aborted`。commit 之后 abort：提交还在，只是不再等报告，错误的 `details.committed` 是 `CommittedReload`（`host.ts:1006-1010`）。reload 的 Promise 在命运都启动、retry 做完第一次依赖检查之后就解析，不等对象 live（`host.ts:986-990`）。

在途调用因此有三条归宿。还在旧 attempt 上、并且在 drain 时限内结束的，用旧代码跑完，结果正常返回。时限到了还没结束的，调用方收到 `released`，`onError` 看到 `drain_timeout`。commit 之后才进来的新调用，不进旧 attempt，在门口等到新代码，或者在 successor 停泊时拿到那个 `failed { waiting }` 的原因。link 上的 hold 在旧 attempt 还开着、并且版本对得上时，消费方仍看见 `live`（`docs/design.md:2067-2069`）。

#### Delta 的线协议

状态同步用 `@earendil-works/chord/delta`。进程内是 `Op`，过边界是 `WireOp`。`Op` 不知道 path 字典（`packages/chord/src/delta/index.ts:29-40`）：

```ts
// packages/chord/src/delta/index.ts:32-40
export type Op =
	| readonly ["r", JsonValue]
	| readonly ["s", NonEmptyPath, JsonValue]
	| readonly ["d", NonEmptyPath]
	| readonly ["a", NonEmptyPath, string]
	| readonly ["t", NonEmptyPath, number]
	| readonly ["p", Path, number, number, JsonValue[]]
	/** Reorder an array in place: `new[i] = old[permutation[i]]`. */
	| readonly ["m", Path, number[]];
```

`r` 替换整棵值。`s` 设置属性或元素，`d` 删除，`a` 往字符串末尾追加，`t` 从字符串前面删掉若干 UTF-16 code unit，`p` 是数组 splice，`m` 按置换重排。同一份修改可以有不同的 tuple，批次精确，但不是唯一写法（`packages/chord/src/delta/README.md:198-199`）。

`WireOp` 在这之上做两件事（`delta/index.ts:42-66`）。路径第二次出现时先发 `["#", id, path]`，之后用数字 id。同一批次里若和上一条 op 同路径，tuple 省掉路径，靠长度区分。`["r", value]` 没有路径，编码后还是它自己。`r` 清空字典：它是恢复点，后面的批次必须自洽（`delta/index.ts:585-594`）。同路径省略不能跨批次，否则跳过一批就会解到错误路径（`delta/index.ts:578-581`）。一条状态流配一对 encoder / decoder。decode 或 apply 出错之后，丢掉这对 decoder 和副本，从后面的 `r` 恢复（`delta/README.md:210-213`）。

link 上的 `state` 消息带的是成员的 ops（`link/README.md:83-84`）。part 在来源处是 JSON 文本；host 装了 compression 时，UTF-8 超过 `COMPRESS_ABOVE`（16 KiB）才尝试 raw deflate，并且只有变小才用压缩形式（`packages/chord/src/link/part.ts:72`，`link/README.md:105-107`）。中继不解析 part。`bound` 先送快照，之后的 `state` 必须接在那份快照上。

不可变靠所有权，不靠 `Object.freeze`。`track(initial)` 之后调用方不能再改那棵树。草稿只在 `beginChange` 到 `prepare` 之间可写。`adopt` 才换权威根。`applyImmutable` 的结果和 `prepared.base`、op 的 payload 共享没改过的子树（`delta/README.md:28-37`）。非法就地修改不会被检测，会静默把权威和副本一起改坏。这是写明的代价：这条路径是热的，调用方是 Chord 自己的运行时。

字符串用 `+=` 再 `prepare()` 会按整串长度比较，一段一段追加是平方开销。流式文本要用 `appendText`（`delta/README.md:215-237`）。derive 做不到这一点：它用 `diffRevisions` 比较两份自己没写过的修订（`derive.ts:148-151`）。

#### Store

一个 host 一个 store，应用打开，应用关闭。`openStore` 先跑 schema 迁移、UTF-8 检查、读一次元数据；失败则关掉 backend 再抛出（`packages/chord/src/store/store.ts:54-67`）。`lastSeq` 从 0 起。`outbox: true` 从当前 seq 打开 outbox。

提交队列只把 **commit step** 串行化。一个 step 在跑时，后面排队的写进 `#open`。这个 step 结束后，这一组在 **一个** backend 事务里写完：每条提交自己的 seq、自己的 outbox 记录、自己的 adoption，元数据写一次（`store.ts:332-358`、`508-513`）。组里有一条的写抛了「拒绝」，整组回滚，再逐条重跑，拒绝留在那一条上，store 继续（`store.ts:514-538`）。别的失败是未知结果，store 停。空的提交不占事务，也不加入组（`store.ts:345-346`）。

文档事务在 `Transaction.commit`。没有持久化写时，在 Chord 的 batch 里同步 adopt（`packages/chord/src/documents/transaction.ts:353-386`）。空 ops 的草稿在这里 `abort`，不进入 adoption（`transaction.ts:364-367`）。有持久化文档或表写时，走 `#step`：先 `fence.admit`（被 seal 或已经被切掉则 `released`，什么都不写），store 的 step 落盘之后再 `fence.adopt`（`transaction.ts:391-406`）。一旦进了队列，调用方的 abort 不再取消这次提交。

store 自己的表和对象的表分开。元数据和引擎表是 `chord_meta`、`chord_tables`、`chord_documents`、`chord_revisions`、`chord_outbox`（`packages/chord/src/store/schema.ts:8-14`）。`chord_meta` 只有一行：`last_seq`、分配器的 `next_id`（新库从 2 起，1 留给 Durable 的根对话）、outbox 开关和 floor（`schema.ts:16-19`、`37`）。对象声明的表名叫 `"<owner>:<table>"`，所以不会和这些名字相撞（`schema.ts:1-3`）。一份持久化文档在 `chord_documents` 里记当前 base 的 version、fingerprint 和 `revision` 计数；base 之后的增量在 `chord_revisions`。`checkpointWhen` 返回 true 时这次提交写成新 base，否则写成 delta（`documents/definition.ts:31-32`、`145-147`）。创建和 version 变化总是 base（`definition.ts:52`）。

同一个地址上不能有两条活着的文档记录：部分唯一索引拒绝（`schema.ts:20-21`）。host-keyed 的记录带 `host` 列，导出和删除按这列找；别的记录该列是 `NULL`（`schema.ts:23-24`）。id 由 store 的一个分配器发，`store.mintId()` 是这条线的唯一来源（`store/README.md:67-68`）。

表用 `defineTable` / `evolveTable`。对象在工厂里 `self.table`，写入只能经过 `self.tx` 的 `put` / `update` / `delete`。live query 是带上限的查询，在激活时跑一遍，之后只在「这次提交写了这张表」的 commit step 里再跑（`packages/chord/src/store/README.md:47-49`）。每秒写几百次的表不适合 live query，那种用文档。

host 级数据（host-keyed 文档、`host(...)` 单元格）走 `exportHostData` / `importHostData` / `deleteHostData`，和对象自己的提交共用队列，导入期间激活要等这扇门（`host.ts:372-392`，`docs/design.md:2080-2084`）。

### 设计要点与不变量

1. **工厂只声明。** `setUp` 在 setup 返回后把 `open` 设为 false（`facet.ts:130-134`）。工厂本身是同步函数：`self.get` 在这一次调用里只记下依赖，激活阶段才去等它 live。`recordFactory` 能在 reload 前把这些请求录下来，是因为工厂不在这里做 I/O（`staging.ts:189-197`）。把 socket 打开或 `await` 放进工厂，录音阶段要么抛错把插件留在旧代码，要么录到一份和真正激活不一致的依赖。
2. **引用不把对象交出去。** `Binding` 构造的是一张成员表（`reference.ts:276-295`）。换 attempt、换进程，调用方手里的函数还是 `#call`。若改成返回工厂的闭包对象，reload 无法把旧调用留在旧 attempt 上。
3. **`local` 的 identity 不含 principal，`remote` 含。** `identityKey` 的类型把 principal 段只留给非 local（`params.ts:26-29`）。在 client 上按「每个用户一个 local 对象」去 `get`，得到的是全进程一份。
4. **文档属于对象，事务在对象的一条线上。** 重试不丢内存文档（`object.ts:187-188`）。一条事务里再调别的对象或再开 `self.tx`，代码不检测，会挂住（`documents/README.md:63`）。回调必须 `await` 每一个返回 Promise 的 `tx.*`，否则 `#pending > 0` 时 `commit` 抛错（`transaction.ts:355-356`）。
5. **derive 在读时算，一批一次。** 已经脏的 derive 不再向下标（`derive.ts:105-115`）。在 commit 回调里指望 derive 已经是新值，会读到旧的，直到这次 batch 里有人读它。
6. **job 的 run 在事务外，finish 在事务内。** 把外部效果放进 `start` 的事务里，会把 store 的提交队列卡在网络或进程上。这和 Durable「外部效果不在提交回调里」是同一条取向（笔记设计 17）。reload 只保证把内存 run 收成 `aborted { reload }`，不保证 `run` 里的副作用只发生一次；要幂等就用 `persist: { resume: "rerun" }`。
7. **registry 一个 provider，`compose` 必有值。** 第二个 `serve` 在 load 时拒绝（`facet.ts:21-23` 的注释）。`compose` 抛错留下一次组合，读者不会看到「半张表」。
8. **错误长得像断线。** 没有请求 id 框架。link 关闭时在途调用拒绝 `unavailable` 且不重发（`consumer.ts:186-192`）。引用自己会在新 link 上再 hold。调用方要准备同一条调用失败之后再试，而不是假设运行时会重放。
9. **旧工作有时限，并且只沿着 ctx。** `OldWork.of` 在计数为 0 时不走链（`old-work.ts:45-46`）。`drainCalls` 到 `due` 就停（`attempt.ts:760-763`）。把长循环放在方法里，reload 会在默认 5 秒把它切成 `released`。不用方法的 `ctx` 去 `host.root`，那些调用算新工作，会在门口等到新代码，和还在跑的旧方法交错。
10. **Delta 的共享结构不可写。** Mutation rights 表在 `packages/chord/src/delta/README.md:28-40`。改 `tracker.value` 或 `applyImmutable` 的结果，权威和所有副本一起坏，没有运行时报警。
11. **store 的组提交要么整组落盘，要么按条重试拒绝。** 在 `fence.adopt` 里做外部 IO，会拖住同组后面的 adoption，并且崩溃窗口落在「已经 COMMIT、内存还没换根」上。adopt 只改内存。
12. **发布之前的请求要么立刻 `not_ready`，要么等第一次 publication。** 本 host 自己在 `load` 之前 `get`，抛 `not_ready`（`host.ts:305`）。链路上先到的 hold 停在 `loading`，publication 之后才放置（`docs/design.md:150-155`）。栅栏只覆盖同步 setup，不等激活，所以两个 host 互相 `get` 对方的类型不会在 `load` 上死锁。
13. **依赖成环时整环失败，不留一个人在重试。** `assertNoCycle` 找到回到自己的等待链，抛 `invalid/cycle`，链上其他正在激活的对象用同一个 `broken` 原因放弃（`object.ts:773-793`）。跨 host 的环靠激活链里的 instance id：对方的激活 id 已经在自己的 `chain` 里，同样失败。reload 期间旧工作等回自己的旧 attempt，走的是另一条码：`unavailable/reload_cycle`（`errors.ts:22-23`）。

对象在这些命运之前自己有五种内部状态（`object.ts:124-133`）：`waiting`（退避窗口，还没有 attempt）、`activating`（工厂、native 打开，或停在依赖上）、`live`、`failed`、`ended`。引用把 `waiting` 和 `activating` 都显示成 `loading`，把「停在失败的依赖上」显示成 `failed { waiting }`（`object.ts:119-122`）。`reloadFate` 只问当前是不是 `live`（`object.ts:878-880`）。

### 边界情况与坑

- **Quick start 的 host 没有 principal。** 它只能 `serve` `local`。在同一个 `createHost()` 上 `serve` 一个 `remote`，`load` 会把这个插件放进 `failed`，host 仍然开着（`host.ts:278-280`）。
- **`get` 会等，`hold` 不会拒绝。** `hold` 立刻返回，`variant` 在第一次绑定前是 `undefined`（`host.ts:308-314`）。对 `hold` 的结果 `await` 它的方法，在 `loading` 期间调用进 `ParkedCalls`，等到 live 再按顺序发出（`reference.ts:736-742`）。`failed { broken }` 则直接抛。
- **成员名 `state` 是引用自己的。** `ref.state` 是引用的 `ReferenceState`，不是你的文档。契约里再声明一个叫 `state` 的成员，声明期就失败。
- **`hostAddress` 改了但 version 没变，fingerprint 仍相同。** 错位表现为 `invalid/host_address` 的等待，不是 `contract_mismatch`（`docs/design.md:129-130`、`164-165`）。
- **同一 version、schema 变了。** 文档的 fingerprint 对不上时对象 `broken`，旧数据保留，不会悄悄用新 schema 去读（`documents/README.md:66-67`）。
- **事务里的草稿在结算后作废。** 从 `tx` 回调里把 draft 返回给调用方，之后再写会抛。要带走的值先读成普通 JSON。
- **`+=` 追加文档里的长字符串。** `prepare` 为了认出 `a` op 会扫整串。流式输出用 `appendText`。derive 的输出做不到这条捷径。
- **reload 期间消费方仍可能读到旧状态，最长一个 drain 时限**（`docs/design.md:2067-2068`）。新代码若假设 provider 的形状已经是新的，会在这几秒里读到旧成员。版本对不上的引用显示 `loading` 或 `failed { waiting }`，调用立刻带着 `contract_mismatch` 失败，而不是拿到错数据（`docs/design.md:2159`）。
- **无 native 的旧 attempt 把 registry 贡献留到 successor live**（`object.ts:909-910`、`933-935`）。有 native 的在 seal 时撤贡献。UI 若显示「贡献还在」，不代表新工厂已经跑完。
- **base 代码（Chord 自己、worker 入口）不走 `host.reload`。** 那是重启进程。在途调用随 link 结束，页状态丢掉，store 还在（`docs/design.md:2161`）。
- **README 的 Context 小节说这些 helper 还没有给 host、方法和网络帧打点**（`packages/chord/README.md:107`）。host 的 `load` / `reload`、`Attempt.call` 的 `chord.method`、`RemoteObject.call` 的 `chord.call` 各自开 span。那句话描述的是 `withTelemetry` / `traceIn` 本身不改 Chord 的帧，不是「运行时没有 span」。
- **`PROTOCOL_VERSION` 同时管握手和错误表。** 增删 `CHORD_ERROR_REASONS` 里的 code 或 reason 就要 bump 它（`errors.ts:6-7`）。只改消息文案不用。

### 测试

这一层的测试直接 `createHost` + `defineFacet`，传输用 `memoryLinkPair()`，需要表的时候用内存 store。不打真实网络。

`packages/chord/test/host/old-work.test.ts` 不建 host。它用 `withContextValue(CALL_CHAIN, node, context)` 搭一条假调用链，断言 `OldWork.of`：计数为 0 时即使链上有 `draining: true` 也不算旧工作；`open()` 之后才沿 `up()` 找。文件头注释写明，reload 里的行为在 `object.test.ts`，跨 link 在 `provider.test.ts`。

`packages/chord/test/host/object.test.ts` 是对象生命周期的套件：`local` / `remote`、`defineState`、`defineJob`、`memoryLinkPair`、`memoryStore`，计时器用 `fakeTimers`。reload 的 drain、successor、贡献去留在这里和 `test/host/reload-cycle.test.ts` 对照 `docs/design.md` §21 的规则 6。

线协议的形状在 `packages/chord/test/link/message.test.ts`。`EVERY_KIND` 为每种 `Message` 准备一份，可选字段有和没有各来一次，再让 `binaryCodec` 和 `textCodec` 往返（`forEachCodec`）。改 `message.ts` 的 schema 或 `binary.ts` 的标志位，先看这个文件能不能把 `call` 的 `old` 编出来再解回去。

仓库若已有 `node_modules`，在 `packages/chord` 下跑 `npx vitest run test/host/old-work.test.ts`。没有依赖就不要为了这一章去 `npm install`。

### 动手练习

1. 把 Quick start 抄进一个临时脚本（不要改 `packages/chord`）。`get` 两次 `{ language: "de" }`，两次都 `await` 之后再 `release`。在工厂里打印一次。预期只打印一次。先 `release` 再第二次 `get`，工厂再跑。然后把 `linger` 设为 `1000` 再试「先 release 再立刻 get」，工厂应只跑一次。
2. 给 `greet` 里加 `await new Promise((r) => setTimeout(r, 10_000))`。`createHost({ onError, reloadDrainTimeout: 200, closeTimeout: 30_000 })`。`load` 之后 `get`，调用 `greet` 但不 await 完，立刻用 **另一个 facet 对象**（新的函数身份）`reload` 同一个插件名。预期：大约 200 毫秒后 `onError` 收到 `kind: "drain_timeout"`，`greet` 的 Promise 以 `released` 拒绝。报告里这个对象的 kind 是 `restarted`。
3. 用 `memoryLinkPair` 建两个 host，照 `docs/design.md:227-237` 的测试形状。一边 `remote` + `hostAddress`，一边 `connect`。从 client `get` 再 `greet`。在 `onError` 里不要吞掉 `protocol_error`。把两边的 codec 一个 `binaryCodec`、一个 `textCodec`，握手应失败并关 link。改回两边默认，调用得到和本进程一样的字符串。
4. `track({ text: "" })` 之后改当初传进去的那个对象的 `text`，再 `beginChange` / `prepare` / `adopt`，对 `prepared.base` 做 `applyImmutable`。预期副本和 `tracker.value` 可以不再相等。这就是 Mutation rights 表第一行。做完丢掉这个 tracker。
5. 在 `packages/chord` 跑 `npx vitest run test/link/message.test.ts test/host/old-work.test.ts`。然后只读打开 `binary.ts` 的 `OLD = 0x20`，想一句：若把这个位并进别的 kind，`message.test.ts` 的往返会在哪种消息上先失败。不要改文件。

### 自检问题

1. Quick start 里 `load` 会不会已经把 `{ language: "de" }` 的对象造出来？
<details><summary>答案</summary>
不会。host-lifetime 只覆盖 params 字段数为 0 的 `local` 类型（`staging.ts:163`，`host.ts:676-678`）。`Greeter` 有 `language`，对象在第一次 `get` 时创建。`load` 只发布类型。</details>

2. 两个 principal 对同一个 `local` 类型、同一组 params 各 `get` 一次，是几个对象？
<details><summary>答案</summary>
一个。`identityKey` 在 `local` 上不接 principal 段（`params.ts:25-31`）。`remote` 才会把 principal key 算进 identity。</details>

3. 方法调用的参数在 link 的哪一端对照 schema？
<details><summary>答案</summary>
提供方的 `Attempt.call`，在处理函数运行前（`attempt.ts:868`）。`RemoteObject.call` 的注释写明调用方不检查参数（`remote-object.ts:230-231`）。调用方只检查方法名是否在自己绑定的 variant 里。</details>

4. link 断了，已经发出去的 `call` 会不会在重连后自动再发？
<details><summary>答案</summary>
不会。`Consumer.closed` 用 `unavailable` / `"the link closed"` 拒绝在途和窗口里的调用（`consumer.ts:186-192`）。引用可以重新 hold，那是新的调用。</details>

5. `reload` 时，正在跑的方法一定能跑完吗？
<details><summary>答案</summary>
只在 `reloadDrainTimeout` 之内，默认 5 秒，并且不会超过 `closeTimeout`（`host.ts:620`）。`drainCalls` 到点就返回并上报 `drain_timeout`（`attempt.ts:760-763`）。更长的工作要做成 job（`plugin-authoring.md:166-167`）。</details>

6. 什么样的调用算旧工作？
<details><summary>答案</summary>
本 host 上，context 的 `CALL_CHAIN` 里有一个 `draining` 的 attempt（`old-work.ts:45-49`）。别的 host 上，trusted link 送来的 `call.old`（`provider.ts:444-446`）。计数为 0 时 `OldWork.of` 不看链。不可信 link 上的 `old` 会被中继丢掉（`relay.ts:172-173`）。</details>

7. live 对象 reload 之后，文档还在吗？`self.writable` 呢？
<details><summary>答案</summary>
文档挂在 `ChordObject` 上，跨 attempt（`object.ts:187-188`）。版本升高时 successor 用 `migrate`。`self.writable` 从新的 initial 开始（`docs/design.md:2156`）。内存 job 以 `aborted { reason: "reload" }` 结束。</details>

8. 插件新代码在 staging 里抛错，host 上别的插件会怎样？
<details><summary>答案</summary>
抛错的那个留在旧 facet（新增的被丢掉），写进报告的 `failed`。staging 重跑。闭包规则可能把依赖它的、本来要更新的插件也留在旧代码（`host.ts:776-804`）。其余插件照常 commit。`load` 同样按插件留下失败项，不因此 `close`。</details>

9. `state` 消息里的 op 和 `Op` 类型差在哪？
<details><summary>答案</summary>
线上可以是 `WireOp`：路径第二次出现变成 `["#", id, path]` 再引用 id，同一批次内连续同路径会省掉路径（`delta/index.ts:42-66`）。`r` 清空字典。一条状态流必须独占一对 encoder / decoder，并从那条流的 base 开始。</details>

10. 为什么事务回调里不能调用别的对象？
<details><summary>答案</summary>
对象的事务在它自己的一条线上排队，Chord 不检测这种重入（`documents/README.md:63`）。对方若再回调进来，两条线互相等。回调里只 `await tx.*`。</details>

11. `compose` 抛错时，registry 的读者看到什么？
<details><summary>答案</summary>
上次成功的组合还在（`registry.ts:59-61`）。这次失败走 `onError` 的 `registry_failed`。第一次 `compose` 就抛，则值还不可用，`host.registry` 会等到 `readyTimeout`。</details>

12. client host 上能不能 `serve` 一个 `remote` 类型？
<details><summary>答案</summary>
不能。没有 principal 或没有地址的 host 拒绝服务 remote 类型，这是声明错误：`load` 把该插件放进 `failed`，reload 则让它留在旧代码（`docs/design.md:91-94`，`host.ts:278-280`）。client 只服务 `local`，它调用 server 时由 link 盖 principal。</details>
