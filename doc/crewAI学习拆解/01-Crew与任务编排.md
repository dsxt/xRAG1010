# 01 Crew 与任务编排

这一篇写「谁在编排谁」：一个 `Crew` 怎么把任务分给 `Agent`，顺序流程和层级流程差在哪，任务之间到底传了什么，以及这些交接在 token 上花多少。

## 结论

- **Crew 是编排者，不是执行者。** `kickoff` 选流程，`_execute_tasks` 逐任务循环，每个任务交给 `agent.execute_task`；真正调模型的那圈在 `AgentExecutor.invoke` 里（见 [02-执行器与循环.md](02-执行器与循环.md)）。`Process` 只有 `sequential` 和 `hierarchical` 会执行，其余值在 `kickoff` 里抛 `NotImplementedError`。
- **层级流程不改变循环，只换执行者。** `_get_agent_to_use` 在层级下对每个任务都返回 `manager_agent`，工人只在经理调委托工具时出场，交回一段结果字符串。经理不能带非委托工具，不能出现在 `agents` 列表里。
- **任务之间只传 `TaskOutput.raw` 拼成的字符串，不传消息历史。** `Task.context` 默认 `NOT_SPECIFIED`，等于「本次 kickoff 前面所有任务」；要切断得显式写 `None` 或 `[]`。拼接没有条数上限、没有截断、不按 token 计数。

## 索引表

| 问题 | 一句话答案 | 落点 |
| --- | --- | --- |
| Crew / Agent / Task / Process 怎么配合 | Crew 持有后三者；Process 只在 `kickoff` 里选一条执行路径 | `crew.py` 的 `kickoff`、`_execute_tasks`；`process.py` |
| sequential 和 hierarchical 差在哪 | 差在 `_get_agent_to_use` 返回谁，以及谁被 `_create_manager_agent` 造出来 | `crew.py` |
| manager 有什么要求 | 要有 `manager_llm` 或 `manager_agent`；不能带非委托工具；不能在 `agents` 里 | `crew.py` 的 `check_manager_llm`、`_create_manager_agent` |
| 任务之间传什么 | 前序任务的 `raw`，用固定分隔线拼成一段字符串，贴进下一个 prompt | `task.py` 的 `context`；`crew.py` 的 `_get_context`；`utilities/formatter.py` |
| `raw` 和 `messages` 有什么区别 | `raw` 是最终答案正文，会传给下游；`messages` 是整轮对话，只进输出对象和 SQLite | `tasks/task_output.py` |
| 角色、目标、背景怎么进 prompt | `role_playing` 片段常驻 system：`You are {role}. {backstory}\nYour personal goal is: {goal}` | `utilities/prompts.py`；`translations/en.json` |
| 多 Agent 的上下文代价是什么 | 每个下游任务重发前序全部正文；工人看不到别人的消息列表，只看到拼接文本 | `agent/core.py` 的 `_prepare_task_execution`；`tools/agent_tools/base_agent_tools.py` |

## 定位

这一篇管的是「任务这一层」，边界画在两处：入口是 `Crew.kickoff`，出口是 `AgentExecutor.invoke` 收到 `input`。中间发生的是选流程、选执行者、选工具、拼上下文、拼任务提示。循环内部（模型怎么调、工具怎么执行、什么时候停）在 [02-执行器与循环.md](02-执行器与循环.md)；任务提示里那两块长期内容（记忆、知识）在 [04-记忆与知识.md](04-记忆与知识.md)；任务出口的护栏和结构化输出在 [10-护栏与结构化输出.md](10-护栏与结构化输出.md)。

路径都相对于 `lib/crewai/src/crewai/`。本轮联网核对的部分标「GitHub main 分支」，旧稿带来的标「旧稿行号，本次未复核」。

## 文件地图

| 文件 | 在编排层的职责 |
| --- | --- |
| `process.py` | `Process` 枚举。全文只有 `sequential`、`hierarchical` 两个值，外加一行被注释掉的 `consensual` TODO |
| `crew.py` | `kickoff`、流程分派、`_execute_tasks`、`_get_agent_to_use`、`_create_manager_agent`、`_update_manager_tools`、`_get_context`、`_prepare_tools`、`_inject_delegation_tools` |
| `task.py` | `Task` 模型、`context` 字段、`prompt()`、`execute_sync` / `execute_async` |
| `tasks/task_output.py` | `TaskOutput` 字段，含 `raw` 与 `messages` |
| `utilities/formatter.py` | `aggregate_raw_outputs_from_task_outputs`、`aggregate_raw_outputs_from_tasks`，分隔线常量 |
| `crews/utils.py` | `prepare_kickoff`、`setup_agents`、`prepare_task_execution`（旧稿行号，本次未复核） |
| `utilities/prompts.py` | system / user 提示的分段与模板 |
| `translations/en.json` | 各片段实际文本：`role_playing`、`task`、`native_task`、`task_no_tools`、`expected_output`、`task_with_context`、`manager_request` |
| `agent/core.py` | `_prepare_task_execution`（拼任务提示）、`_execute_task`、`_retrieve_memory_context` |
| `tools/agent_tools/base_agent_tools.py` | 委托工具的 `_execute`：按角色名匹配同事、新建 `Task`、调 `execute_task` |

## 1. 四个对象的关系

`Crew` 持有 `agents`（`list[BaseAgent]`，允许写角色名字符串，由 `BeforeValidator(_resolve_agents)` 解析成实例）、`tasks`、`process`（默认 `Process.sequential`）。`Task` 有一个可选的 `agent` 字段；`Agent` 有一个单值的 `crew` 反向引用。

`Process` 本身只有枚举，层级和顺序的差别不在这个文件里，而在 `crew.py` 选谁来执行任务、委托工具指向谁（GitHub main 分支，`process.py` 全文）。

三处装配动作值得记住，它们决定了「谁是同一份」：

- `prepare_kickoff` 把 `crew.agents` 和每个 task 自己的 agent 合并去重，再交给 `setup_agents`；`setup_agents` 里 `agent.crew = crew` 是赋值，不是登记（旧稿行号，本次未复核）。同一个 agent 对象放进两个 crew，后装配的赢。
- 顺序流程要求每个 task 都有 agent，否则校验直接失败：`validate_tasks` 在 `process == Process.sequential` 时对 `task.agent is None` 抛 `PydanticCustomError("missing_agent_in_task", ...)`（GitHub main 分支，`crew.py`）。
- 每个任务的工具是 `task.tools or agent.tools or []` 再过 `_prepare_tools`，`_prepare_tools` 可能返回新列表，所以必须重新赋值；合并策略是「按清洗后的名字覆盖同名旧工具」（旧稿行号，本次未复核）。

## 2. 从 kickoff 到任务循环

`kickoff` 里选流程只有三分支（GitHub main 分支，`crew.py`）：

```python
if self.process == Process.sequential:
    result = self._run_sequential_process()
elif self.process == Process.hierarchical:
    result = self._run_hierarchical_process()
else:
    raise NotImplementedError(
        f"The process '{self.process}' is not implemented yet."
    )
```

`_run_sequential_process` 直接 `return self._execute_tasks(self.tasks)`；`_run_hierarchical_process` 先 `_create_manager_agent()` 再 `_execute_tasks(self.tasks)`。异步版 `_arun_hierarchical_process` 同构（GitHub main 分支，`crew.py`）。

`_execute_tasks` 是这一篇的核心循环（GitHub main 分支，`crew.py`）：

1. `task_outputs`、`futures`、`last_sync_output` 三个局部变量初始化。
2. 逐任务调 `prepare_task_execution`，拿到执行数据；`should_skip` 就 `continue`（replay 的前缀任务走这里）。
3. `ConditionalTask` 走 `_handle_conditional_task`，先抽干已有 futures，再判断跳过。
4. `task.async_execution` 为真：`context = self._get_context(task, [last_sync_output] if last_sync_output else [])`，起 future，挂进 `futures`。
5. 否则：先把 `futures` 抽干并追加进 `task_outputs`，再 `context = self._get_context(task, task_outputs)`，同步执行，追加输出，写执行日志。
6. 循环结束后再抽干一次剩余 futures，`_create_crew_output(task_outputs)`。

两个直接后果：

- **异步任务拿到的是「上一个同步任务的输出」，不是累积列表。** 源码的理由是并行的任务之间不该有先后依赖（旧稿行号，本次未复核）。异步任务若显式写了 `context=[...]`，仍然走按任务对象取 `output` 的那条分支，可能读到 `None`。
- **两个并行任务被同一个同步任务依赖时，顺序由完成时间决定，不由源码顺序决定。** futures 在下一个同步任务前被抽干，结果按抽干顺序进共享列表（旧稿行号，本次未复核）。

## 3. sequential 与 hierarchical 的执行差异

差别集中在两处。

**执行者。** `_get_agent_to_use`（GitHub main 分支，`crew.py`）：

```python
def _get_agent_to_use(self, task: Task) -> BaseAgent | None:
    if self.process == Process.hierarchical:
        return self.manager_agent
    return task.agent
```

层级下，Crew 任务列表上的执行者是经理，不是工人。工人要等委托工具被调用才跑。任务上写的 `task.agent` 在层级流程里不决定谁执行任务。

**委托工具指向谁。** `_update_manager_tools`（GitHub main 分支，`crew.py`）：任务已经指定了 agent、且那个 agent 不是经理时，委托工具的同事列表只有这一个 agent；否则列表是 `self.agents`。注释写明理由：上一次运行会把经理留在任务上，那不是可委托的工人。

顺序流程下，每个 agent 各自拿自己的工具列表跑自己的任务；层级流程下，被限制工具的是经理，工人仍然各自持有自己的工具。

## 4. manager 的要求

**配置校验。** `check_manager_llm`（GitHub main 分支，`crew.py`）：

- `process == Process.hierarchical` 时，`manager_llm` 和 `manager_agent` 都没有 → `PydanticCustomError("missing_manager_llm_or_manager_agent", ...)`。
- `manager_agent` 出现在 `self.agents` 里 → `PydanticCustomError("manager_agent_in_agents", "Manager agent should not be included in agents list.")`。

**创建。** `_create_manager_agent`（GitHub main 分支，`crew.py`）：

- 已有 `manager_agent`：`allow_delegation = True`；若它的 `tools` 里有任何一个不是 `BaseAgentTool`，打一句 `Manager agent should not have tools`，把 `tools` 置空并 `raise Exception("Manager agent should not have tools")`。
- 没有 `manager_agent`：用 `manager_llm` 造一个 `Agent`，role / goal / backstory 来自 i18n 的 `hierarchical_manager_agent`，工具是 `AgentTools(agents=self.agents).tools()`，`allow_delegation=True`。
- 两种分支最后都 `manager.crew = self`；`self.cache` 为真时再 `manager.set_cache_handler(self._cache_handler)`。

**委托工具怎么执行。** `BaseAgentTool._execute`（GitHub main 分支，`tools/agent_tools/base_agent_tools.py`）：

1. `sanitize_agent_name` 清洗传入的同事名（注释说明是为了容忍弱模型吐出的截断 JSON）。
2. 在 `self.agents` 里按清洗后的 role 匹配；匹配不到返回 i18n 的 `agent_tool_unexisting_coworker`，并列出可用同事。
3. 匹配到就新建一个 `Task`：`description` 是那段任务字符串，`agent` 是选中的工人，`expected_output` 是 i18n 的 `manager_request`。然后 `selected_agent.execute_task(task_with_assigned_agent, context)`。
4. 整个过程包在 `try` 里，任何异常都变成 `agent_tool_execution_error` 的一段文字返回。

所以**跨 agent 的失败不升级，只在对话里降级成信息**。工人自己的 `max_retry_limit` 用尽、护栏不过，到了经理这里都只是一段文本（旧稿行号，本次未复核）。

## 5. 任务之间传什么

### 5.1 `Task.context` 的三态

字段定义（GitHub main 分支，`task.py`）：

```python
context: list[Task] | None | _NotSpecified = Field(
    description="Other tasks that will have their output used as context for this task.",
    default=NOT_SPECIFIED,
)
```

`NOT_SPECIFIED` 是一个自定义哨兵实例，`_NotSpecified` 没有 `__bool__`、没有 `__len__`，所以它是真值（旧稿行号，本次未复核）。聚合逻辑（GitHub main 分支，`crew.py`）：

```python
@staticmethod
def _get_context(task: Task, task_outputs: list[TaskOutput]) -> str:
    if not task.context:
        return ""

    return (
        aggregate_raw_outputs_from_task_outputs(task_outputs)
        if task.context is NOT_SPECIFIED
        else aggregate_raw_outputs_from_tasks(task.context)
    )
```

| `task.context` | `not task.context` | 走哪条分支 | 结果 |
| --- | --- | --- | --- |
| 默认 `NOT_SPECIFIED` | False | 聚合 `task_outputs` | 本次 kickoff 里所有已产出输出 |
| `None` | True | 提前返回 | 空字符串，上游全切断 |
| `[]` | True | 提前返回 | 空字符串 |
| `[a, b]` | False | 聚合 `task.context` | 只取 a、b 的 `output.raw` |

默认值就是「全部共享」，`None` 和 `[]` 才是「不共享」。这让最常见的串行流水线零配置可用，代价是依赖关系隐式：任务 N 看到任务 1 到 N-1 的拼接，没人声明过。

### 5.2 聚合只取 `raw`

`utilities/formatter.py` 的两个函数（旧稿行号，本次未复核）：分隔线是 `"\n\n----------\n\n"`，`aggregate_raw_outputs_from_task_outputs` 就是 `DIVIDERS.join(output.raw for output in task_outputs)`；`aggregate_raw_outputs_from_tasks` 先把 `task.output is not None` 的挑出来，再调前者。

三个事实：

1. **只传 `raw`。** `pydantic`、`json_dict`、`messages`、`artifact` 都不传。下游拿不到结构化对象，除非上游把 JSON 写进 `raw`。
2. **顺序就是列表顺序。** `task_outputs` 是执行顺序，`task.context` 是你写的顺序，两者可能不一致。
3. **引用一个还没跑的任务，就是静默丢掉。** `task.output is None` 被过滤掉，不报错。这是接错线的典型症状：下游说「没看到上游结果」，而上游其实刚跑完，只是 `context` 指错了对象。

### 5.3 `raw` 与 `messages` 的区别

`TaskOutput` 的字段（GitHub main 分支，`tasks/task_output.py`）：`description`、`name`、`expected_output`、`summary`、`raw`（唯一有默认值的必需内容字段）、`pydantic`、`json_dict`、`agent`（存 role 字符串，序列化安全）、`output_format`，以及 `messages`、`artifact`、`tool_failures`。

| | `raw` | `messages` |
| --- | --- | --- |
| 内容 | 最终答案正文 | 整轮对话的消息列表 |
| 谁读它 | 下游任务的 `_get_context` | 输出对象本身、SQLite 落库、`replay` 重建 |
| 会不会进下一个 prompt | 会，作为 context 拼进去 | 不会 |
| 体积 | 一段正文 | 随任务时长增长 |

`messages` 是这里最重的字段：它随输出对象一起进 SQLite，任务越久表越大；也正因为带了它，`replay` 才能重建「当时到底说了什么」（旧稿行号，本次未复核）。

### 5.4 注入点只有一处

`Agent._prepare_task_execution`（GitHub main 分支，`agent/core.py`）：

```python
task_prompt = task.prompt()
task_prompt = build_task_prompt_with_schema(task, task_prompt)
task_prompt = format_task_with_context(task_prompt, context)
return self._retrieve_memory_context(task, task_prompt)
```

`Task.prompt()` 自己完全不碰 context（GitHub main 分支，`task.py`）。分工很干净：prompt 负责「任务是什么」，context 负责「前情」，记忆召回负责「长期经验」，三者顺序拼接、互不改写。唯一痕迹是 `task.prompt_context = context`，那是诊断字段，不参与后续计算，但会跨 kickoff 留着上一次的值（旧稿行号，本次未复核）。

`format_task_with_context` 在记忆召回之前，所以记忆是拼在「任务 + 前情」之后的；记忆很长时，上游上下文在 prompt 里会被推得更远。

## 6. 角色、目标、背景怎么进 prompt

`Prompts.task_execution()`（GitHub main 分支，`utilities/prompts.py`）先决定片段列表：

```python
slices: list[COMPONENTS] = ["role_playing"]
if self.has_tools:
    if not self.use_native_tool_calling:
        slices.append("tools")
else:
    slices.append("no_tools")
system: str = (
    self._build_prompt(slices)
    + self._build_skill_block()
    + self._build_date_block()
)
```

片段文本（GitHub main 分支，`translations/en.json`）：

| 片段 | 文本 | 什么时候进 |
| --- | --- | --- |
| `role_playing` | `You are {role}. {backstory}\nYour personal goal is: {goal}` | 总是，进 system |
| `tools` | ReAct 格式说明（全文件最长的一段） | 有工具且不是 native tool calling |
| `no_tools` | 空串 | 没有工具 |
| `task` | `\nCurrent Task: {input}\n\nBegin! …` | 有工具、ReAct |
| `native_task` | `\nCurrent Task: {input}` | native tool calling |
| `task_no_tools` | `\nCurrent Task: {input}\n\nProvide your complete response:` | 没有工具 |
| `expected_output` | `\nThis is the expected criteria for your final answer: {expected_output}\n…` | 在 `task.prompt()` 里恒在 |
| `task_with_context` | `{task}\n\nThis is the context you're working with:\n{context}` | context 非空 |

两点值得记：

- **`role_playing` 是常驻成本。** 角色、目标、背景每轮重发，与任务长度无关。走 native tool calling 时 `tools` 那段整体消失，工具描述改由 API 的 `tools` 参数携带（见 [05-上下文窗口与压缩.md](05-上下文窗口与压缩.md)）。
- **输出形态分两条。** 只有当 `system_template`、`prompt_template` 都没给、并且 `use_system_prompt` 为真时，才返回 `SystemPromptResult`（拆成 system 和 user 两段）；否则返回 `StandardPromptResult`，整段当 user 消息发（GitHub main 分支，`utilities/prompts.py`）。

`Task.prompt()` 组装任务正文（GitHub main 分支，`task.py`）：`description`（可能追加 trigger payload 和输入文件清单）+ `expected_output` 片段，`markdown` 为真时再追加 Markdown 指令。

`kickoff(inputs=...)` 的输入不是放进共享变量供读取，而是**烧进每个 task 的文本**：`_interpolate_inputs` 遍历所有 task 和 agent，就地改写 `description`、`expected_output`、`output_file` 和 agent 的 `role`、`goal`、`backstory`。哪些占位符必须有值，由 `fetch_inputs` 扫描这些字段决定（旧稿行号，本次未复核）。所以角色和目标本身也可以带模板占位符。

## 7. 多 Agent 的上下文代价

把上面几节合起来算一次账。

**顺序流程。** 任务 N 的 prompt = 自己的 `description` + `expected_output` + 任务 1 到 N-1 的 `raw` 全量拼接 + 记忆片段 + 知识片段。拼接**没有截断、没有条数上限、不按 token 计数**（旧稿行号，本次未复核）。整条流水线假设「任务数量是人为控制的」，体积控制的责任交给了写 `context=[...]` 的人。

**层级流程。** 交接物是两段字符串：委托工具参数里的任务（或问题），和参数里的 context。经理侧把工人的返回值当工具结果，**不会收到工人的 `state.messages`**。工人自己的执行器在 `invoke` 开头清空消息列表，所以他看不到经理的消息列表，也看不到另一个工人的消息列表；同一个工人被委托第二次，同样先清空（旧稿行号，本次未复核）。

于是少掉的那部分是：经理没写进 context 字符串、也还没被写进 crew 记忆并被这次召回选中的内容，工人这次提示里没有。反过来，同 crew 的默认记忆召回又会把别的角色已经落盘的记录算进候选，所以「对话历史隔离」和「记忆隔离」不是同一句话（见 [04-记忆与知识.md](04-记忆与知识.md)）。

**跨 agent 的失败也是文本。** 工人整段执行抛错，在 `BaseAgentTool._execute` 里被 `except Exception` 转成 `agent_tool_execution_error` 的一段文字回到经理手里（GitHub main 分支，`tools/agent_tools/base_agent_tools.py`）。

**并发边界。** `AgentExecutor` 挂在 agent 实例上，`invoke` 用 `_execution_lock`：已经在跑就抛 `RuntimeError("Executor is already running. Cannot invoke the same executor instance concurrently.")`（GitHub main 分支，`agents/agent_executor.py`）。同一个 agent 的两个任务并行直接抛错；`async_execution=True` 的两个任务恰好指派给同一个 agent 就是这个结局。

## 坑与不变量

- **`context` 只进 prompt，不回写 `task.context`。** 想改下游看到的内容，改 `context` 列表，或者用 PRE_STEP 钩子改 payload。
- **默认共享，显式切断。** `None` 和 `[]` 行为完全一致，区别只在类型注解和可读性。
- **任务输出写回 `Task` 对象，下游再从对象上读。** 不是「传递一份数据」。所以 `task.output` 跨 kickoff 存活：第二轮开始时里面是上一轮结果；这轮该任务被跳过或中途抛异常，`aggregate_raw_outputs_from_tasks` 会把上一轮输出当这一轮的上下文。这条不需要并发就能触发。
- **第二轮不传 inputs，描述还是上一轮的。** 插值的早退分支不恢复原文，症状是「没传参数，prompt 里却有上次的主题」。
- **`task_outputs` 是 `_execute_tasks` 的局部变量。** 第二次 kickoff 从空列表开始。想复用上一次输出，官方路径只有 `replay`。
- **计数器跨轮累加。** `used_tools`、`tools_errors`、`delegations` 是普通字段，kickoff 开始时不重置。报表、回调、`output_file` 里带这些数字就会读错。
- **层级流程里 `task.agent` 不决定执行者。** 它只影响委托工具的同事列表。
- **经理带非委托工具会让创建失败。** 先清空 `tools` 再抛异常，不是只警告。
- **`agent.crew` 被覆盖。** 同一 agent 放进两个 crew，后装配的赢，并发装配是竞态。

## 这次没在源码里确认

- `prepare_kickoff`、`setup_agents`、`prepare_task_execution` 的实现本轮没核，描述来自旧稿（旧稿行号，本次未复核）。
- `ConditionalTask` 的 `_handle_conditional_task` / `check_conditional_skip` 只在 `_execute_tasks` 里看到调用点，没读实现。
- `Task.execute_sync` / `execute_async` 的内部没读，包括 `tool_failure_collector()` 的包法（来自旧稿）。
- `_prepare_tools` 的完整注入清单（委派、代码执行、多模态、平台、MCP、记忆、文件、制品工具）来自旧稿，本轮只核到 `_inject_delegation_tools` 与 `_inject_mcp_tools` 的存在和签名。
- 层级流程下 `manager_agent` 的 `allow_delegation` 之外还改了哪些属性，本轮只读到片段。
- 顺序流程与层级流程下 `async_execution` 的差异，本轮只读了同步 `_execute_tasks`。

## 自检问题

<details><summary>1：`Process` 里为什么只有两个值？`consensual` 去哪了？</summary>

`process.py` 里 `consensual` 仍是一行被注释掉的 TODO（GitHub main 分支，`process.py`）。`kickoff` 的分派只有 `sequential` 和 `hierarchical` 两条，其余值抛 `NotImplementedError`。

</details>

<details><summary>2：`task.context` 默认值意味着什么？写 `None` 和写 `[]` 有区别吗？</summary>

默认是 `NOT_SPECIFIED` 哨兵，它是真值，所以 `if not task.context` 不成立，走「聚合本次 kickoff 所有已产出输出」的分支（GitHub main 分支，`crew.py` 的 `_get_context`）。写 `None` 或 `[]` 都让 `not task.context` 成立，直接返回空字符串。两者行为完全一致。

</details>

<details><summary>3：层级流程里，工人能看到经理的对话历史吗？</summary>

不能。`BaseAgentTool._execute` 新建一个 `Task` 调 `selected_agent.execute_task(task, context)`，经理侧只拿到返回的结果字符串；工人自己的执行器在 `invoke` 开头清空消息列表。交接物只有任务字符串和 context 字符串两段。

</details>

<details><summary>4：下游任务能拿到上游的结构化输出吗？</summary>

不能直接拿。`aggregate_raw_outputs_from_task_outputs` 只取 `output.raw`，`pydantic`、`json_dict`、`messages`、`artifact` 都不传。要传结构化内容，上游得自己把 JSON 写进 `raw`。

</details>

<details><summary>5：为什么「没传参数，prompt 里却有上次的主题」？</summary>

`kickoff` 的输入是就地插值进 `description`、`expected_output` 和 agent 的 `role` / `goal` / `backstory`。`_original_description` 保存用户写的那一版，每次插值从它出发；但不传 inputs 的早退分支不做恢复，`description` 保持上一轮填好的样子（旧稿行号，本次未复核）。

</details>

## 60 秒口述

Crew 是编排者：持有 agents、tasks 和 process，`kickoff` 只分派两条路径，顺序直接 `_execute_tasks`，层级先造经理再跑同一个循环，其余 process 值抛 `NotImplementedError`。层级和顺序的差别只有两处：`_get_agent_to_use` 在层级下对每个任务返回经理，以及委托工具的同事列表由 `_update_manager_tools` 决定。经理必须有 `manager_llm` 或 `manager_agent`，不能带非委托工具（带了会先清空再抛异常），不能出现在 `agents` 里。任务之间只传 `TaskOutput.raw` 拼成的字符串，`context` 默认是本次 kickoff 前面所有任务，写 `None` 或 `[]` 才切断；`messages` 只进输出对象和 SQLite，不进下一个 prompt。角色目标背景走常驻的 `role_playing` 片段，每轮重发。代价是每个下游任务重发前序全部正文，拼接没有上限；工人只交回一段结果，交不回对话历史。
