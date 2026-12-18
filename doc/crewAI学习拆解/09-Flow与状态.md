# 09 Flow 与状态

结论先给三条：

1. Flow 是一条「方法图 + 共享 state」的事件驱动执行器，Crew 是「一组 Agent + 一份任务列表」。Flow 的方法里可以直接起 Crew，官方声明式写法里还有专门的 `crew` 动作。
2. 触发靠装饰器写进 `FlowDefinition`：`@start` 决定入口，`@listen` 决定「谁完成时我跑」，`@router` 的返回值变成下一个触发名。router 串行，普通 listener 并行。
3. state 一定带 `id`。跨运行恢复有两套互不相通的系统：`@persist`（每个方法完成后存一份快照，按 `state.id` 取）和 checkpoint（按事件写整份运行时状态）。两者不能同时用。

## 问题 / 一句话答案 / 落点

| 问题 | 一句话答案 | 落点 |
| --- | --- | --- |
| Flow 和 Crew 什么时候用哪个 | 要角色分工和任务交接用 Crew；要分支、循环、多个 Crew 串联用 Flow | `flow/runtime/__init__.py`，`crew.py` |
| 触发机制是什么 | 装饰器把方法包成 `StartMethod`/`ListenMethod`/`RouterMethod`，并挂一份 `FlowMethodDefinition` | `flow/dsl/_start.py`，`_listen.py`，`_router.py`，`flow_wrappers.py` |
| `@start` 什么时候跑 | 有无条件 start 时，kickoff 只跑无条件的那批；全是条件 start 才全跑 | `flow/runtime/__init__.py` 的 `kickoff_async` |
| `@listen` 的 and / or 怎么判 | 每个 listener 有一份「已见事件」集合，条件满足才触发，满足后清空 | `_condition_met`，`_find_triggered_methods` |
| router 怎么分支 | 返回值（Enum 取 `.value`）变成新的触发名，router 循环执行到没有 router 被触发为止 | `_execute_listeners` |
| state 是什么 | dict 或 Pydantic 模型，必须有 `id` 字段；`Flow[T]` 的泛型参数决定结构 | `FlowState`，`_create_initial_state` |
| 能不能持久化 | 能。`@persist` 每个方法完成后存一份；默认 SQLite | `flow/persistence/` |
| 跨运行怎么恢复 | `kickoff(inputs={"id": uuid})` 续跑；`kickoff(restore_from_state_id=uuid)` 复制一份换新 id；checkpoint 用 `from_checkpoint` / `fork` | `kickoff_async`，`from_checkpoint`，`fork` |
| Flow 里能不能再起 Crew | 能。同步方法被放进线程池跑，注释写明就是为了让 `Agent.kickoff()` 能在方法里同步调用；声明式有 `crew` 动作 | `_execute_method`，`flow/runtime/_actions.py` 的 `CrewAction` |
| 事件和 state 什么关系 | 每个方法的开始/结束事件都带一份 state 的深拷贝快照；恢复时按事件记录重放 | `events/types/flow_events.py`，`_replay_recorded_events` |
| 同步还是异步 | 引擎是异步的；`kickoff()` 是同步包装，同步方法丢进线程池 | `kickoff`，`kickoff_async`，`_execute_method` |

## 定位

这一篇讲 `crewai.flow` 包：怎么声明一条 Flow、怎么触发、state 怎么存、怎么跨运行恢复。Crew 内部的顺序/层级编排见 [01-Crew与任务编排.md](01-Crew与任务编排.md)，执行器循环见 [02-执行器与循环.md](02-执行器与循环.md)，事件总线见 [08-事件总线与可观测.md](08-事件总线与可观测.md)。

所有路径都是 GitHub main 分支，根目录 `lib/crewai/src/crewai/`。这一版把 Flow 拆成了三层：作者层（`flow/dsl`）、可序列化契约层（`flow/flow_definition.py`）、执行引擎（`flow/runtime`）。

## 文件地图

| 路径（GitHub main 分支） | 作用 |
| --- | --- |
| `flow/__init__.py` | 对外导出 `Flow`、`start`、`listen`、`router`、`and_`、`or_`、`persist` 等 |
| `flow/flow.py` | 兼容旧导入路径；公开 `Flow` = 会话扩展 mixin + 运行时 `Flow` |
| `flow/flow_definition.py` | 可序列化的 Flow 契约：`FlowDefinition`、`FlowMethodDefinition`、各种 action、state 定义 |
| `flow/flow_wrappers.py` | `FlowMethod` 及其三个子类，保存被装饰方法的元数据 |
| `flow/dsl/_start.py` `_listen.py` `_router.py` `_conditions.py` | 四个装饰器与 `and_` / `or_` |
| `flow/dsl/_utils.py` | 从 Python 类投影出 `FlowDefinition`（`build_flow_definition`） |
| `flow/runtime/__init__.py` | 执行引擎：`Flow`、`FlowMeta`、`FlowState`、`kickoff`、listener 派发、state 读写 |
| `flow/runtime/_actions.py` | 把声明式 action 变成可调用对象：`code` / `tool` / `crew` / `agent` / `expression` / `script` / `each` |
| `flow/persistence/base.py` `decorators.py` `factory.py` `sqlite.py` | `@persist` 与持久化后端 |
| `state/checkpoint_config.py` `checkpoint_listener.py` `runtime.py` | checkpoint 配置、事件监听写盘、整份运行时状态快照 |
| `events/types/flow_events.py` | Flow 相关事件定义 |

## Flow 与 Crew 的关系

`Flow` 是一个 Pydantic 模型加元类 `FlowMeta`（`flow/runtime/__init__.py`）。CrewAI 自己也用 Flow 做内部执行器：类属性 `is_crewai_internal` 的注释写明，agent 执行器和记忆的编码/召回 flow 都属于内部 flow。

分工是这样：

- **Crew**：一组有角色的 Agent 加一份任务列表，按顺序或层级跑。交接靠前序任务的原文，见 [01-Crew与任务编排.md](01-Crew与任务编排.md)。
- **Flow**：一张方法图加一份共享 state。分支、循环、扇出、多个 Crew 串联都在这一层。

Flow 里起 Crew 有两条路：

1. **Python 写法**：方法体里直接 `crew.kickoff(...)`。`_execute_method` 把同步方法放进 `asyncio.to_thread`，源码注释写的是「This allows Agent.kickoff() to work synchronously inside Flow methods」。
2. **声明式写法**：`FlowCrewActionDefinition`（`flow/flow_definition.py`）声明 `call: crew`，运行时 `CrewAction.run` 用 `load_crew` 或 `load_crew_from_definition` 建出 Crew，再 `await crew.kickoff_async(inputs=...)`（`flow/runtime/_actions.py`）。

Flow 还自动带一份记忆：`_flow_post_init` 里如果 `self.memory is None`，就建 `Memory(root_scope=f"/flow/{name}")`。记忆本身见 [04-记忆与知识.md](04-记忆与知识.md)。

token 用量是 Flow 级汇总的：`kickoff_async` 期间挂一个 `LLMCallCompletedEvent` 监听器，按 `current_flow_id` 关联，累加进 `usage_metrics`。官方文档写明它包含 Flow 里所有 Crew、工具和裸 `LLM.call` 的调用。

## 触发机制

### 装饰器只做两件事

`@start`、`@listen`、`@router` 把方法包成 `StartMethod` / `ListenMethod` / `RouterMethod`，并在包装对象上挂一份 `FlowMethodDefinition`（`flow/dsl/_start.py` 等）。类定义时不做重活：`FlowMeta` 的注释写明，静态 `FlowDefinition` 是懒构建的，第一次访问 `Flow.flow_definition()` 才投影。

`@router` 还会顺手记下它可能发出的标签：显式 `emit=[...]`，或者从返回注解里抽 `Literal[...]` / `Enum` 的字符串值。用途是画图和静态检查。

`@start()` 不带参数就是无条件入口；`@start(condition)` 是条件入口。条件是方法名、路由标签，或者 `and_(...)` / `or_(...)` 的组合；`or_` / `and_` 在 `_conditions.py` 里生成 `{"type": "OR"|"AND", "conditions": [...]}`，再转成定义里的 `{"or": [...]}` / `{"and": [...]}`。

### kickoff 时哪些 start 会跑

`kickoff_async` 的逻辑是：先挑出所有无条件 start；只要有无条件 start，就只跑这批；一个都没有，才把所有 start 都当入口。多个 start 用 `asyncio.gather` 并行，除非运行时扩展要求顺序执行。

### listener 怎么被触发

`_execute_listeners` 的顺序是：

1. **先跑 router**，串行，而且是个循环：router 的返回值变成新的触发名，再去找被这个新名字触发的 router，直到没有 router 被触发为止。
2. **再跑普通 listener**，同一批用 `asyncio.gather` 并行。

条件判定在 `_condition_met`：每个 listener 在 `_pending_events` 里有一份「已见事件名」集合，`and_` 要全部到齐，`or_` 到一个就够；满足后这份集合被删掉，下次重新累计。

多事件的 `or_()` 有一条额外的「竞速」规则：`_build_racing_groups` 只把「独占喂给同一个 or 监听器」的事件算成竞速组，源码注释写明是 first-wins——第一个完成的赢，其余的 task 被 `cancel()`。嵌在 `and_()` 分支里的事件不参与竞速，否则 AND 永远凑不齐。

### 防死循环

两道闸：

- **定义期**：`FlowDefinition` 的校验器发现某个方法的 `listen` 引用了它自己的名字，直接 `ValueError`，错误文案里点名「A listener triggered by its own completion creates an infinite loop」。
- **运行期**：`_execute_single_listener` 每次调用给该方法计数，超过 `max_method_calls`（默认 100）就抛 `RecursionError`。

循环是允许的：一个已完成的方法再次被触发时，会从 `_completed_methods` 里移除，并清空「已触发过的 or 监听器」集合，于是它能再跑一轮。

## state 是什么

`FlowState`（`flow/runtime/__init__.py`）是所有结构化 state 的基类，只保证一件事：有一个 `id: str`，默认 `uuid4()`。

state 可以是 dict，也可以是 Pydantic 模型：

- `Flow[MyState]` 的泛型参数存成 `_initial_state_t`，`_create_initial_state` 据此建实例。
- 传入的模型如果自己没有 `id` 字段，会被包成 `class StateWithId(FlowState, model)`；如果显式给了模型类但没有 `id` 字段，抛 `ValueError("Flow state model must have an 'id' field")`。
- 什么都没声明时，state 就是 `{"id": uuid4()}`。
- dict state 用 `_initialize_state` 合并输入，并保留原有 id；结构化 state 用 `model_validate` 整体重建，校验失败抛 `ValueError("Invalid inputs for structured state: ...")`。

方法通过 `self.state` 读写。`flow_id` 属性从 state 里取 `id`，取不到返回空串。

## 持久化与跨运行恢复

### `@persist`：按方法存快照

`@persist` 本身只是打元数据（`flow/persistence/decorators.py` 的注释：纯 metadata stamper）。真正落盘在引擎：每个方法完成后 `_persist_method_completion` 被调用，方法级配置优先于 Flow 级配置，然后 `PersistenceDecorator.persist_state` 调 `backend.save_state(flow_uuid, method_name, state_data)`。

默认后端是 `SQLiteFlowPersistence`（`flow/persistence/factory.py` 的 `default_flow_persistence`，也可以用 `set_flow_persistence_factory` 换成自己的）。表结构是 `flow_states(id, flow_uuid, method_name, timestamp, state_json)`，每次保存插一行；`load_state` 的文档写明返回该 uuid 的最新一份。

恢复有两个入口，都写在 `kickoff` 的文档里：

- `kickoff(inputs={"id": uuid})`：**续跑**。载入最新快照，继续用同一个 `state.id` 写下去，历史会延长。
- `kickoff(restore_from_state_id=uuid)`：**分叉**。载入最新快照给新运行当起点，然后换一个新的 `state.id`，新运行的写入落到新 key，源 flow 的历史不变。找不到就静默退回普通行为。

注意 `FlowStateHistoryRecord.id` 是存储行号，不是 `state.id`，不能拿去当 `restore_from_state_id`。

### checkpoint：按事件存整份运行时状态

这是另一套系统，`Flow.checkpoint` 字段接 `CheckpointConfig`（`state/checkpoint_config.py`）。默认触发事件是 `task_completed`、`method_execution_finished`、`conversation_turn_completed`；默认位置 `./.checkpoints`，默认 provider 是 JSON。

写盘内容不是 Flow 的 state，而是一份 `RuntimeState`：`crewai_version`、`parent_id`、`branch`、`entities`（每个活动实体一份 `model_dump`）、`event_record`。`_sync_checkpoint_fields` 在序列化前把 Flow 的私有执行状态搬进公开的 checkpoint 字段：已完成方法、方法输出、方法执行次数、state。

恢复走 `Flow.from_checkpoint(config)` 或 `Flow.fork(config, branch)`。恢复时 `_restore_from_checkpoint` 把这些字段搬回私有属性，`_restore_state` 还原 state。文档还写明：从 checkpoint 读到的配置不能决定后续写到哪里，恢复后的运行写回读它的那个存储旁边。

两套系统不能混用：`from_checkpoint` 和 `restore_from_state_id` 同时给会抛 `ValueError`。

### 人工反馈暂停

第三种「跨运行」是 `@human_feedback` 的异步暂停：方法抛 `HumanFeedbackPending` 时，引擎发 `FlowPausedEvent`，把 state 和待反馈上下文存进 `pending_feedback` 表；之后用 `Flow.from_pending(flow_id, persistence)` 拿回实例，再 `resume(feedback)` 继续。`resume` 在已有事件循环里会抛 `RuntimeError`，要改用 `resume_async`。

## 事件与 state 的关系

每个方法执行前后各发一个事件，事件里带一份 state 快照（`_copy_and_serialize_state`：先深拷贝，再 `model_dump(mode="json")`）：

- `MethodExecutionStartedEvent`：`method_name`、`params`、`state`。
- `MethodExecutionFinishedEvent`：`method_name`、`result`、`state`。
- `MethodExecutionPausedEvent` / `FlowPausedEvent`：`state`、`flow_id`、`message`、`emit`。
- `FlowFinishedEvent`：`result`、`state`。

恢复时 `_replay_recorded_events` 从 `RuntimeState.event_record` 里挑出已完成方法的 `MethodExecution*` 事件，按 `emission_sequence` 排序重放，让监听器补上之前的痕迹。checkpoint 监听器也是靠这些事件触发的，所以「事件」和「能恢复」是同一套东西的两头。事件总线本身见 [08-事件总线与可观测.md](08-事件总线与可观测.md)。

## 同步还是异步

引擎是异步的，`kickoff()` 只是同步外壳：

- 没有运行中的事件循环时直接 `asyncio.run`。
- 已经有事件循环时，复制 context，丢进单线程池跑 `asyncio.run`。
- `stream=True` 时 `kickoff` 直接返回 `stream_events()` 的会话对象。

`kickoff_async` 内部：

- 多个 start 并行（`asyncio.gather`）。
- router 串行，普通 listener 并行。
- 同步方法用 `asyncio.to_thread` 跑，协程方法直接 `await`；同步方法返回的协程会被自动 await。
- 结束前先 `await asyncio.to_thread(self._drain_memory_writes)`，再 `crewai_event_bus.flush()`，然后才发 `FlowFinishedEvent`。注释写明这是为了让后台记忆保存的完成/失败事件赶在监听器拆掉之前发出去。

## 坑与不变量

- **state 必须有 `id`**。没有它，持久化会报「Flow state must have an 'id' field for persistence」，恢复会报「Stored state must have an 'id' field」。
- **两套恢复系统互斥**。`from_checkpoint` 与 `restore_from_state_id` 同时传会 `ValueError`。
- **分叉会换 id**。`restore_from_state_id` 默认给新 `state.id`；如果同时把 `inputs["id"]` 钉住，就和别的 flow 共用一个持久化 key，源码注释提醒通常只该给 `restore_from_state_id`。
- **条件 start 不等于入口**。只要存在无条件 start，条件 start 在 kickoff 时不跑，只有被路由标签触发时才跑。
- **router 返回 `None`** 会让当前触发名变成空串，循环继续；不要靠返回 `None` 来「停止」。
- **多事件 `or_()` 是 first-wins**。竞速组里第一个完成的赢，其余被取消；只有「独占」事件才竞速。
- **同一个方法监听自己** 在定义期就报错；运行期靠 `max_method_calls`（默认 100）兜底。
- **计数在 Task/方法上不清零**：`_method_call_counts` 和 `_method_execution_counts` 在一次 kickoff 内累计。
- **`persist` 的行号不是 `state.id`**，不能传给 `restore_from_state_id`。

## 这次没在源码里确认

- `flow/conversational_mixin.py`（会话扩展）这次没读，`Flow` 的会话行为不在本篇结论里。
- `flow/human_feedback.py` 的反馈收敛、`learn` 写入记忆的实现没展开，只确认了暂停/恢复的存取路径。
- `Flow.ask()` 与 `flow/input_provider.py` 只看到方法名和事件定义，细节没读。
- `flow/visualization/builder.py`（`plot()` 的图怎么画）没读。
- `flow/dsl/_human_feedback.py`、`flow/async_feedback/` 没读。
- 声明式 Flow 的 YAML 加载细节只读了 `FlowDefinition.from_declaration` 的入口，各 action 的完整校验规则没有逐条核对。
- `SQLiteFlowPersistence.load_state` 的具体 SQL（取最新一条的排序方式）没读，只核对了基类文档「返回最近一次状态」。
- `kickoff_for_each` 这类批量入口在 `flow/runtime/__init__.py` 里没看到，未确认是否存在。

## 自检问题

1. 一个 Flow 同时有 `@start()` 和 `@start("approved")`，kickoff 时哪个会跑？
2. `@router` 返回 `"failed"`，下游怎么知道要跑哪个方法？router 和普通 listener 的执行顺序有什么区别？
3. `kickoff(inputs={"id": uuid})` 和 `kickoff(restore_from_state_id=uuid)` 在持久化上有什么差别？
4. 为什么方法完成事件里要放 state 的深拷贝快照？
5. 结构化 state 模型忘了写 `id` 字段会怎样？
6. `and_` 条件和 `or_` 条件在多次触发之间怎么累计「已见事件」？
7. 一个方法的 `listen` 写了自己的名字，会在哪一层被拦住？

## 60 秒口述

Flow 是方法图加共享 state。装饰器把方法标成 start、listen、router，写进一份可序列化的 `FlowDefinition`，引擎按它派发：kickoff 先跑 start，router 串行、返回值变成下一个触发名，普通 listener 并行。state 是 dict 或 Pydantic 模型，一定带 `id`。跨运行恢复有两套：`@persist` 每个方法完成后往 SQLite 存一份快照，用 `inputs={"id"}` 续跑、用 `restore_from_state_id` 分叉换新 id；checkpoint 按事件写整份运行时状态，用 `from_checkpoint` 或 `fork` 恢复，两者不能混用。方法里可以直接起 Crew，同步方法被丢进线程池就是为这个。
