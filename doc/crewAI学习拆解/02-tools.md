# 02 工具执行与结果写回

这篇只写一次任务循环里的那一小段：模型说要调工具、框架真的去调、结果回到消息列表、模型读到、什么时候不再调。

路径都相对于包根 `lib/crewai/src/crewai/`。主要入口：

| 文件 | 管什么 |
| --- | --- |
| `agents/agent_executor.py` | Flow 状态机、两条执行链路、停机判断 |
| `agent/core.py` | 把任务 prompt 交给执行器，管超时与整任务重试 |
| `utilities/tool_utils.py` | ReAct 侧唯一执行入口 `execute_tool_and_check_finality` |
| `tools/tool_usage.py` | 真正调用工具、缓存、次数计数、事件 |
| `tools/tool_failure.py` | 结构化失败的分类与三种策略 |
| `utilities/agent_utils.py` | `Observation` 拼接、强制收尾、重复调用检测 |

## 1. 结论先放这里

- 工具不在 `Agent` 里执行，在执行器的 Flow 图里执行。`AgentExecutor(Flow[AgentExecutorState], BaseAgentExecutor)`，`agents/agent_executor.py` L203。没有 `while` 循环，迭代靠图上的路由回边。
- `invoke` 只是开图：重置状态、拼消息、`self.kickoff()`、确认最后拿到的是 `AgentFinish`，再把 `{"output": ...}` 交回去（`agents/agent_executor.py` L3138-3233）。
- ReAct 路径把工具结果拼进同一段助手文本：`formatted_answer.text += f"\nObservation: {tool_result.result}"`（`utilities/agent_utils.py` L916），再补一条 user 提醒。
- 原生路径把结果写成 `role="tool"` 消息，一条调用一条，靠 `tool_call_id` 对齐（`agents/agent_executor.py` L2135-2141、L2177-2183）。
- 工具报错默认不抛，变成文本回灌给模型。只有 `HookAborted` 和 `ToolExecutionFailedError` 是中止型，且三层都不拦。
- 停机不是一条通道，是七条独立通道，见第 6 节表。

## 2. 两条链路

| | ReAct（文本协议） | 原生（function calling） |
| --- | --- | --- |
| 模型怎么表达调用 | 输出 `Thought:/Action:/Action Input:` 文本 | 输出 `tool_calls` 列表 |
| 谁解析 | `ToolUsage.parse_tool_calling`（`tools/tool_usage.py`） | `extract_tool_call_info`（`utilities/agent_utils.py`） |
| 图入口 | `execute_tool` → `execute_tool_action` L1911-1924 | `native_tool_calls` → `execute_native_tool` L2014 |
| 结果落点 | 追加到 assistant 消息的 `text` 里 | 新的 `role="tool"` 消息 |
| 结果之后的推力 | 追加一条 user `post_tool_reasoning`（L2005-2010） | 不追加，等模型自己接着输出 |
| 并行 | 一次一个 | 一轮可并行多调用（L2075） |

哪条链路在 iteration 0 决定：`initialize_reasoning` 里检查原生工具调用支持（L1608）；`call_llm_native_tools` 里如果模型不支持工具，会 `_downgrade_to_text_tool_calling()` 然后返回 `continue_reasoning`（L1729 起）。

`agent/core.py` 只负责把 prompt 递进来：`_execute_without_timeout` 调

```python
self.agent_executor.invoke({
    "input": task_prompt,
    "tool_names": self.agent_executor.tools_names,
    "tools": self.agent_executor.tools_description,
    "ask_for_human_input": task.human_input,
})
```

（L1267-1274），然后取 `invoke_result["output"]`。**没有 `history` 键**——跨任务历史不是从这里进的。工具列表在这里已经定好：`create_agent_executor` 用 `parse_tools(raw_tools)` 得到 `tools`（包装），`original_tools=raw_tools`（原始）（`agent/core.py` L1485-1515）。

## 3. 逐步走一遍 `invoke`

| 步骤 | 发生什么 | 源码 |
| --- | --- | --- |
| 1. 入口分流 | 已在事件循环里就把 `invoke` 变成返回协程，走 `invoke_async` | L3155 |
| 2. 并发闸门 | 加 `_execution_lock`，同实例重入直接 `RuntimeError("Executor is already running. …")` | L3157-3164 |
| 3. 重置状态 | 清 `messages`、`iterations=0`、`_tool_call_counts`、`last_used_tool`、`current_answer`、`is_finished`、`use_native_tools`、`pending_tool_calls`、`todos`、`observations`、`execution_log` | L3168-3185 |
| 4. 拼消息 | `_setup_messages`：system + history + user prompt + trailing；user prompt 打一个 cache 断点 | L3194 → L533 |
| 5. 开图 | `with _llm_stop_words_applied(self.llm, self): self.kickoff()` | L3202-3203 |
| 6. 首轮初始化 | iteration 0 决定 ReAct 还是原生、建工具表 | `initialize_reasoning` L1608 |
| 7. 问模型 | `call_llm_and_parse`（ReAct）或 `call_llm_native_tools`（原生） | L1648 / L1729 |
| 8. 分叉 | `AgentAction` → `execute_tool`；`AgentFinish` → 收尾 | `route_by_answer_type` L1911-1922 |
| 9. 执行工具 | `execute_tool_and_check_finality`；异常按类型分流 | L1941-1981 |
| 10. 重复检测 | `check_repeated_tool_call`，警告追加到结果文本尾部 | L1983-1992 |
| 11. 写回 | ReAct 拼 `Observation:`；原生写 tool 消息 | `agent_utils.py` L916 / L2135-2141 |
| 12. 迭代 +1 | `increment_and_continue`：`iterations += 1` 返回 `initialized` | L2658 |
| 13. 停机判断 | `check_max_iterations`，命中就去 `force_final_answer` | L2525-2538 |
| 14. 收尾 | `finalize` 幂等合成最终答案，`is_finished=True` | L2669-2741 |
| 15. 出图 | 非 `AgentFinish` 抛 `RuntimeError`；否则 `{"output": ...}` | L3205-3217 |

迭代计数一共四处，不只在正常回边上：`increment_and_continue` L2658、parser 错误恢复 L3103 与 L3118、上下文超长恢复 L3134。解析失败和超长也吃迭代预算。

## 4. 结果怎么写回历史

### 4.1 ReAct：结果变成助手自己的话

`handle_agent_action_core` 只做三件事（`utilities/agent_utils.py` L889-929）：

1. 跑 `step_callback`；
2. `formatted_answer.text += f"\nObservation: {tool_result.result}"`（L916），同时记 `formatted_answer.result`；
3. `tool_result.result_as_answer` 为真就直接返回 `AgentFinish(thought="", output=tool_result.result, text=formatted_answer.text)`（L919-924）。

回到 `execute_tool_action`，`_append_message_to_state(result.text)` 默认 `role="assistant"`（L3393），再追加一条 user：

> Analyze the tool result. If requirements are met, provide the Final Answer. Otherwise, call the next tool. Deliver only the answer without meta-commentary.

（`translations/en.json` 的 `post_tool_reasoning`）

**边界**：工具输出和模型的 Action 挤在同一条 assistant 消息里。对模型来说这是「我刚说过的话」，不是独立的工具通道；结果越长这条消息越胖，压缩和截断都作用在同一块。这也是重复调用警告能直接拼在结果后面还看得见的原因。

### 4.2 原生：一条调用一条消息

先用一条 assistant 消息声明整批调用（`content: None` + `tool_calls`，全是 Gemini `Part` 时再塞 `raw_tool_call_parts`），然后每条结果一条消息：

```python
{"role": "tool", "tool_call_id": call_id, "name": func_name, "content": result}
```

（L2054-2062、L2135-2141、L2177-2183）

两个顺序细节：

- 写回按模型发起调用的顺序，不按完成顺序。注释写得很直白：「Here rather than in the worker threads, so the streak follows the order the model made the calls in, not the order they finished.」（L2164-2165）
- 并行只在线程里跑执行，`contextvars.copy_context().run` 逐个提交，结果落到 `ordered_results[idx]`，下标就是发起时的下标（L2075 起）。

超大结果不会原样进历史：`_prepare_tool_result_for_context` 只在四种情况下原样返回、其余交给 deferral（L315）——工具失败、`DeferredToolResultReader`、`result_as_answer`、`use_better_compaction=False`。`use_better_compaction` 在 Agent 上默认 True（`agent/core.py` L404-407），执行器上同名字段默认也是 True（L237）。

### 4.3 一次工具循环后，模型看到什么

ReAct，调一次工具后消息序列长这样：

```
assistant: Thought: …\nAction: search\nAction Input: {"q": "x"}\nObservation: <结果>
user:      Analyze the tool result. …（post_tool_reasoning）
```

原生：

```
assistant: content=None, tool_calls=[{id: call_1, function: {name, arguments}}]
tool:      tool_call_id=call_1, name=…, content=<结果>
```

差别在视角：ReAct 里 Observation 属于 assistant 自己的话，原生里它是独立的工具通道，模型能分辨「这是我编的」和「这是工具返回的」。

## 5. 错误怎么回到模型

先分清两件事：**工具自己失败** 和 **框架执行失败**。前者尽量变成文本，后者看异常类型。

### 5.1 ReAct：异常先被 `ToolUsage` 吃掉

工具在 `ToolUsage._ause` 里被调用。抛出的异常不会穿到执行器：跑满 `_max_parsing_attempts`（默认 3）后转成文本并置 `last_failure`（`tools/tool_usage.py` L451-475）：

- 文本模板 `tool_usage_exception`：`I encountered an error while trying to use the tool. This was the error: {error}. Tool {tool} accepts these inputs: {tool_inputs}`，后面还接一句 `Moving on then. …`；
- `self.last_failure = failure_from_exception(e)`（L471）；
- `task.increment_tools_errors()`（L473）。

没到上限的几次会 `should_retry = True`，在 `finally` 之后递归回 `ause`（L498-499）。

然后 `execute_tool_and_check_finality` 在 after-hook 之后统一处理这个失败（`utilities/tool_utils.py` L327-336），策略是 `raise` 就在这一步抛 `ToolExecutionFailedError`。

**所以** `execute_tool_action` 里那个 `except Exception → "\nObservation: Error executing tool: {e}"`（`agents/agent_executor.py` L1963-1981）接的主要不是「工具函数抛异常」，而是这条链路之外的框架异常（hook 抛错、工具解析、映射缺失等）。这个区分容易读错。

### 5.2 原生：异常直接变 tool 消息

`_execute_single_native_tool_call` 捕获执行异常：

```python
except Exception as e:
    result = f"Error executing tool: {e}"
    tool_failure = failure_from_exception(e)
    task.increment_tools_errors()
    ... ToolUsageErrorEvent ...
```

（L2382 起）

并行分支里如果工人线程整个炸了，写回的是 `{"result": "Error executing tool: ...", "from_cache": False, "original_tool": None}`（L2101-2112），也就是**没有** `tool_failure`——这条失败对策略层不可见，只有文本。

### 5.3 声明式失败：`ToolFailure`

工具可以正常返回却表示失败（Slack `HTTP 200` + `{"ok": false}`、MCP `isError`）。`tools/tool_failure.py` 的模块 docstring 把这个动机写清楚了：这类调用「worked」，错误以前只能当普通字符串回去，整次运行还被记成成功。

`ToolFailure` 是 frozen model：`message`、`reason`、`code`（机器可读，如 `channel_not_found`）、`retryable`（默认 False）、`details`（L74-105）。给模型看的文本由 `as_agent_message()` 生成：有 `code` 就 `f"{message} (code: {code})"`，否则就是 `message`（L107-111）。

七种 `reason`（L35-57）：`tool_reported` / `exception` / `mcp_error` / `usage_limit` / `unknown_tool` / `invalid_input` / `repeated_call`。

**边界**：检测严格声明式，只认 `isinstance(result, ToolFailure)`（L157-165）。返回 `"Error: ..."` 字符串的工具不会被识别为失败。

### 5.4 三种策略与解析顺序

| 策略 | 行为 |
| --- | --- |
| `ignore` | 不记录、不发事件、不动作（注释称这是 1.16 前行为） |
| `warn` | 记录 + 发 `ToolFailureDetectedEvent` + 继续（默认） |
| `raise` | 记录 + 发事件 + 抛 `ToolExecutionFailedError` |

定义在 `tools/tool_failure.py` L60-71。

有效策略按具体度解析：`for source in (tool, original_tool, task, agent, crew)`，读 `tool_failure_policy` 属性，非法值只 warning 并继续，最后兜底 `warn`（L180-211）。`original_tool` 单列，是因为原生路径拿到的是 `CrewStructuredTool` 包装，不读回原始对象的话工具级策略在原生路径上等于没设。

`ToolExecutionFailedError` 带 `.record`，`str()` 走 `ToolFailureRecord.summary()`：`Tool '{tool_name}' failed during '{task_name}': {…}`（L114-154）。

`ignore` 也不等于完全无声：`reportable_failure`（L307-324）返回 None，`ToolUsageFinishedEvent` 上不挂 failure；但重复调用的停机统计独立计数，注释明确说「the stop happens under every policy, including `ignore`」（`agent_utils.py` L2097-2100）。

### 5.5 中止型：三层都不拦

| 层 | 行为 | 源码 |
| --- | --- | --- |
| `execute_tool_action` | `except HookAborted: raise`、`except ToolExecutionFailedError: raise`，注释：通用处理器会把策略中止当成可恢复观察回灌 | `agents/agent_executor.py` L1953-1961 |
| 执行器外层 | `_passthrough_exceptions = (ToolExecutionFailedError, HookAborted)` | `agent/core.py` L169-172 |
| 重试判断 | `_check_execution_error` 见到这两类直接 `raise`，不进 `max_retry_limit` 循环 | `agent/core.py` L1036-1037 |
| 超时包装 | `_execute_with_timeout` 里 `except _passthrough_exceptions: raise`，不包成 `RuntimeError`，否则会被当普通失败重试 | `agent/core.py` L1240-1244 |

对比：普通异常走 `_handle_execution_error` → `return self.execute_task(task, context, tools)`（`agent/core.py` L1054-1073），**整任务重跑**，最多 `max_retry_limit=2` 次（L408-411）。工具的外部副作用会跟着重复。

### 5.6 失败类型对照

| 失败 | 模型看到的文本 | 框架记录 | 源码 |
| --- | --- | --- | --- |
| 工具抛异常（ReAct，跑满 3 次） | `I encountered an error while trying to use the tool. … Moving on then. …` | `ToolFailure(EXCEPTION)`；`task.tools_errors += 1` | `tools/tool_usage.py` L460-475 |
| 工具抛异常（原生） | `Error executing tool: {e}` | 同上 + `ToolUsageErrorEvent` | `agents/agent_executor.py` L2382 |
| 工具名不存在（ReAct） | `You tried to use the tool {tool}, but it doesn't exist. …` | `UNKNOWN_TOOL` | `utilities/tool_utils.py` L346-361 |
| 参数解析失败 | 解析错误消息本身 | `INVALID_INPUT` | `utilities/tool_utils.py` L255-272 |
| 用量超限 | `Tool 'x' has reached its usage limit of N times …` | `USAGE_LIMIT` | `tools/tool_usage.py` L803-807；`tools/base_tool.py` L351-357 |
| 同一调用 5 次 | 第 4 次给警告，第 5 次不再有工具结果 | `REPEATED_CALL`，停机 | `utilities/agent_utils.py` L2091-2117 |
| 相邻同名同参 | `I tried reusing the same input, I must stop using this action input. …` | 不执行、不记录 | `tools/tool_usage.py` L254-265、L779-793 |
| hook 拦截 | `Tool execution blocked by hook. Tool: x` | 无 | `utilities/tool_utils.py` L287-307 |

## 6. 停机条件与默认值

| 条件 | 默认值 | 触发后 | 源码 |
| --- | --- | --- | --- |
| 迭代上限 | `max_iter=25` | `force_final_answer`：再问一次模型要最终答案 | `agents/agent_executor.py` L227、L2525-2538 |
| 强制收尾 | 追加一条 user 消息 | `I18N_DEFAULT.errors("force_final_answer")`，非 AgentFinish 则包装 | `utilities/agent_utils.py` L388-442 |
| 同一调用重复 | `MAX_REPEATED_TOOL_CALLS=5` | 第 4 次警告；第 5 次记 `REPEATED_CALL` 并停工具 | `utilities/agent_utils.py` L2043、L2091、L2097 |
| 相邻调用重复 | 上一次工具同名同参 | 直接返回 `task_repeated_usage` 文本，不执行 | `tools/tool_usage.py` L254、L779-793 |
| 工具次数上限 | `max_usage_count=None` | 返回 usage limit 文本或 `ToolFailure`，不执行 | `tools/base_tool.py` L211；`tools/tool_usage.py` L803-807 |
| 失败策略 | `warn` | `ignore`/`warn`/`raise` | `tools/tool_failure.py` L60、L180-211 |
| 工具直达答案 | `result_as_answer=False` | 立刻 `AgentFinish` + `is_finished`，返回 `"tool_result_is_final"` | `utilities/tool_utils.py` L342；L2143-2156 |
| 执行超时 | `max_execution_time=None` | `TimeoutError`，发事件后抛 | `agent/core.py` L1208-1252 |
| 全程没有最终答案 | — | `RuntimeError("Agent execution ended without reaching a final answer.")` | L3207-3210 |
| 整任务重试 | `max_retry_limit=2` | 重跑 `execute_task` | `agent/core.py` L408-411、L1050-1052 |

重复检测两个要点：

- 键是 `hash(json.dumps([tool_name, tool_args, str(result)], sort_keys=True, default=str))`（`agent_utils.py` L2083-2085）。**结果也算进键**：同工具同参数但换了结果，不算重复。
- 只保留当前 streak：`if key not in counts: counts.clear()`（L2086-2089）。别的调用一插进来就清零。

`check_max_iterations` 同时看两个条件（L2532-2538）：

```python
if has_reached_max_iterations(self.state.iterations, self.max_iter) or repeated_tool_call_limit_reached(self._tool_call_counts):
    return "force_final_answer"
```

重复到 5 次不必等迭代用完，直接进收尾。而 `repeated_tool_call_limit_reached` 一旦为真就保持为真，直到 `invoke` 下次重置 `_tool_call_counts`（L3172）。

## 7. 次数、缓存、直达答案

### 7.1 `max_usage_count` 被计了两次

检查点有三处：

- ReAct 侧 `_check_usage_limit`（`tools/tool_usage.py` L803-807），命中时不执行、返回文本、置 `last_failure` 的 `USAGE_LIMIT`；
- `CrewStructuredTool.ainvoke` 开头的 `has_reached_max_usage_count()`，命中抛 `ToolUsageLimitExceededError`（`tools/structured_tool.py` L398-401）；
- 原生侧 `current_usage_count >= max_usage_count`（`agents/agent_executor.py` L2286-2291）。

自增点也有三处：

- `BaseTool.run` / `arun` 的 `_claim_usage()`：检查并 `current_usage_count += 1`，超限时**返回** `ToolFailure(USAGE_LIMIT)` 而不抛（`tools/base_tool.py` L346-359、L369、L397）；
- `CrewStructuredTool.invoke` / `ainvoke` 的 `_increment_usage_count()`（`tools/structured_tool.py` L403、L437、L456-460），顺带把计数同步回 `_original_tool`；
- `ToolUsage` 执行成功后又一次 `available_tool._increment_usage_count()`（`tools/tool_usage.py` L422-425；异步孪生 L680-682）。

两次链路各计两下：

| 路径 | 调用链 | 计数 |
| --- | --- | --- |
| ReAct | `wrapper.ainvoke`（+1）→ `func=original._run` → `tool_usage` 再 +1 | +2 |
| 原生 | `wrapper.run`（`_claim_usage` +1）→ `_run` → `invoke`（+1）→ `func` | +2 |

因为 `to_structured_tool` 把 `func=self._run` 直接绑到原始工具的方法上（`tools/base_tool.py` L440-456），原始工具自身不再走 `run`，所以原始工具的计数完全靠 `_increment_usage_count` 回写。

**结论**：`max_usage_count=N` 实际只允许约 N/2 次成功调用。这条建议人工复核，见交付备注。

### 7.2 `Crew.cache`

`Crew.cache: bool = False`（`crew.py` L234-243），docstring 写明是 opt-in，且「do not enable for live-data or state-mutating tools unless they set a cache_function that prevents caching」。打开后 `agent.set_cache_handler(self._cache_handler)`（L778-779），manager agent 也一样（L1579-1580）。

`CacheHandler` 只有内存 dict + 读写锁（`agents/cache/cache_handler.py`）：

- 键：`f"{tool}-{input}"`，`input` 是 `json.dumps(calling.arguments)`（`tools/tool_usage.py` L301-312；原生侧 `input_str = json.dumps(args_dict)`，`agents/agent_executor.py` L2338）；
- 写之前过 `cache_function`：`_default_cache_function` 恒 True、`_never_cache_function` 恒 False（`tools/base_tool.py` L98-110）；
- `add()` 遇到 `ToolFailure` 直接 return，理由是重放会让临时错误变永久错误；
- 没有 TTL、没有失效、不跨进程，`invoke` 也不清它；
- 缓存命中不执行工具，自然也不计数。

### 7.3 `result_as_answer`

三处配合：

1. 执行时只在不失败时标记：`tool.result_as_answer and tool_usage.last_failure is None`（`utilities/tool_utils.py` L342）；ReAct 侧写 `data["result_as_answer"]` 前再查一次 `last_failure is None`（`tools/tool_usage.py` L409-417）。
2. 原生侧同类判断：`original_tool.result_as_answer and execution_result.get("tool_failure") is None`（L2143-2149、L2185-2191）。
3. 输出层再覆盖一遍：`process_tool_results` 遍历 `agent.tools_results`，把最后一个 `result_as_answer` 为真的结果赋给 `result`（`agent/utils.py` L250-253），在 `_finalize_task_execution` 里执行（`agent/core.py` L1002）。

**边界**：第 3 步无条件覆盖，发生在最终答案已经产出之后。`result_as_answer` 工具的返回值会盖掉模型后来的最终答案。

## 8. 事件顺序

| 事件 | 时机 | 源码 |
| --- | --- | --- |
| `ToolUsageStartedEvent` | 执行前 | `tools/tool_usage.py` L291；原生在同函数内 |
| `ToolUsageFinishedEvent` | ReAct 在 `finally` 里，且没发过 error 事件才发 | L487-495、L1058 |
| `ToolUsageErrorEvent` | 工具执行抛异常 | `on_tool_error` L1005 起 |
| `ToolFailureDetectedEvent` | `handle_tool_failure` 内，先于 `RAISE` | `tools/tool_failure.py` L365-385 |

顺序上有个刻意的安排：原生路径先发 `ToolUsageFinishedEvent`（带 `failure=reportable_failure(...)`），再调 `handle_tool_failure`，注释说订阅者要看到完整生命周期，即使随后策略中止（`agents/agent_executor.py` `_execute_single_native_tool_call` 尾部）。

## 9. 边界与坑

- **两条链路的行为不等价**。失败可见性（并行工人线程崩了没有 `tool_failure`，L2101-2112）、结果压缩（`_prepare_tool_result_for_context` 只在原生路径）、并行度都只在其中一条成立。
- **`retryable` 目前没有消费者**。grep 全包只有字段定义（`tools/tool_failure.py` L98）、`failure_from_exception` 的形参（L169、L176），以及四处调用点，全部用默认 `False`（`agents/agent_executor.py` L2384、`tools/tool_usage.py` L471 与 L728、`utilities/agent_utils.py` L1723）。它不驱动任何重试。
- **失败记录按执行隔离**。`_active_failures` 是 `ContextVar`（`tools/tool_failure.py` L263-288），`Task.execute_sync` 用 `with tool_failure_collector() as execution_failures:` 包住 `agent.execute_task`（`task.py` L932-937）。共享 agent 并发跑任务时不会互相串记录。
- **工具列表可能在任务级被换掉**。`prepare_tools` 是 `final_tools = tools or agent.tools or []` 再 `agent.create_agent_executor(tools=final_tools, task=task)`（`agent/utils.py` L295-310），而 `tools` 源自 `tools = tools or self.tools or []`（`task.py` L907）。task 级工具进的是执行器，不是 agent 属性。
- **格式提醒会周期性污染结果**。`_remember_format_after_usages`（`tools/tool_usage.py` L110、L134-135）会把格式提示追加到结果尾部，所以重复检测必须用 `raw_result` 而不是格式化后的文本（`agents/agent_executor.py` L1987 注释）。
- **重试次数和迭代预算分开算**。工具内部重试走 `_run_attempts`，任务重试走 `_times_executed`，迭代走 `iterations`，三者互不抵扣。

## 10. 这次没在源码里确认

- 原生并行分支里工人线程整批抛出时，`ordered_results[idx]` 只写回文本、不带 `tool_failure`（L2101-2112）。我读到了这份 dict 的形状，但**没有**逐个确认下游是否在别处补失败记录——查过 `handle_tool_failure` / `tool_failure` 在 `agents/agent_executor.py` 的调用点，只见于 `_execute_single_native_tool_call` 与解析失败两处。
- `DeferredToolResultReader` 把超大结果落到哪里（临时工件路径、读回接口）没有展开，只确认 `_prepare_tool_result_for_context` 会跳过它。查过 `_prepare_tool_result_for_context`、`_cleanup_deferred_tool_results`。
- `use_better_compaction` 打开后「延后」的具体形态没读，只看到它在四种例外里被跳过。
- 规划／`todos` 分支（`generate_plan`、`step_executed`、`multiple_todos_ready` 等路由，L577-1600）只确认了 `_route_finish_with_todos` 的返回值和 `todo_satisfied` / `todo_not_satisfied` 两个回边，没逐个读那些 router 内部。
- `_handle_human_feedback` 的交互流程没读。
- `tools/tool_usage.py` L256 用 `.format(tool_names=...)` 而模板 `task_repeated_usage` 里没有该占位符，实际文本不带工具名。看着像小瑕疵，没有验证是否有意为之。
- 事件 `ToolUsageFinishedEvent` 在原生路径的具体行号没逐个确认，只按函数范围定位。

## 11. 读这套代码的顺序

`invoke`（`agents/agent_executor.py` L3138）→ `route_by_answer_type`（L1911）→ `execute_tool_action`（L1925）→ `execute_tool_and_check_finality`（`utilities/tool_utils.py` L201）→ `ToolUsage.use`（`tools/tool_usage.py`）→ 回到 `handle_agent_action_core`（`utilities/agent_utils.py` L889）。这条线走完，ReAct 侧全通。原生侧从 L2014 进，跳过 `agent_utils`，只看 `_execute_single_native_tool_call`。

## 60 秒口述

工具在执行器的 Flow 图里跑，不在 agent 里。`invoke` 只管加锁重置、拼消息、`kickoff`、确认拿到最终答案。ReAct 把工具结果拼成 `Observation:` 塞回同一条助手消息；原生写成 `role=tool` 消息，并行但按发起顺序写回。工具报错默认不抛，只有 hook 中止与失败策略中止这两路穿透、不重试。停机七条：迭代二十五、重复五次、相邻同参、用量上限、直达答案、超时、无最终答案。最容易踩的坑是一次成功调用被记两次用量，排查时先看这里。
