## 定位

这一篇只回答一个问题：crewAI 在什么地方、用多大的力气，去控制「一次请求送进模型的 token 体积」。

范围划定：

- 讲输入侧的构造与裁剪：system prompt 拼装、历史压缩、工具结果落盘、预算参数对轮数的约束、prompt cache 断点、Observation 的累积方式。
- 不讲记忆系统本身怎么存、怎么检索、怎么隔离。`Memory` / `unified_memory.recall` / knowledge 的存储与召回策略见 06-上下文与记忆隔离，本文只在它把文本拼进 prompt 的那一行停一下，说明这对 token 意味着什么。
- 只讲源码里能指到行的事实。凡是「找不到」的机制，我在对应小节直接写「没有」，并说明为什么这个缺失是设计选择而不是遗漏。

判定标准很朴素：一条结论要么能指到某个函数和某一行的乘积阈值，要么能指到某个分支让它消失。凡是只能靠文档或注释说「会节省」的，我不写。

## 文件地图

行数取自 `Get-Content | .Count`（不是非空行数），与你打开文件看到的总行数一致。

| 文件 | 行数 | 在 token 议题里的职责 |
| --- | --- | --- |
| `lib/crewai/src/crewai/utilities/prompts.py` | 262 | 拼 system prompt 与 user prompt，决定哪些片段常驻 |
| `lib/crewai/src/crewai/translations/en.json` | 103 | 上面那些片段的实际文本（`slices` 段） |
| `lib/crewai/src/crewai/agents/agent_executor.py` | 3660 | 消息序列的装配、工具结果落盘、cache 断点打标、轮数检查 |
| `lib/crewai/src/crewai/llms/context_window.py` | 431 | 上下文窗口推导、按窗口比例切块、整段摘要 |
| `lib/crewai/src/crewai/llms/base_llm.py` | 1442 | 两个阈值判定（请求是否溢出、单个工具结果是否过大）与默认值 |
| `lib/crewai/src/crewai/utilities/tool_result_artifacts.py` | 103 | 把超大工具结果写到临时文件，只把预览与引用塞回对话 |
| `lib/crewai/src/crewai/utilities/agent_utils.py` | 2146 | 主动压缩包装、max_iter 强制收尾、重复调用检测 |
| `lib/crewai/src/crewai/utilities/message_utils.py` | 81 | 消息压平成纯文本（多模态转写、摘要输入构造） |
| `lib/crewai/src/crewai/agent/core.py` | 2719 | 任务 prompt 的最终加工：schema、context、knowledge、memory、training |
| `lib/crewai/src/crewai/agent/utils.py` | 406 | 上面那些加工函数本体，以及 planning 追加 |
| `lib/crewai/src/crewai/task.py` | 1761 | `prompt()` 的组成、conversation_history 拼接 |
| `lib/crewai/src/crewai/crew.py` | 2625 | 任务间上下文传递、crew 级 planning、max_rpm、cache 开关 |
| `lib/crewai/src/crewai/utilities/formatter.py` | 45 | 把前序任务输出全量拼成上下文 |
| `lib/crewai/src/crewai/utilities/planning_handler.py` | 167 | crew planning 的输入摘要与额外一次 LLM 调用 |
| `lib/crewai/src/crewai/utilities/rpm_controller.py` | 89 | 只控速率，不控体积 |
| `lib/crewai/src/crewai/llm.py` | 2900 | 剥离内部标记、本地 token 计数、窗口尺寸解析 |
| `lib/crewai/src/crewai/llms/cache.py` | 37 | prompt cache 断点的标记与擦除约定 |
| `lib/crewai/src/crewai/llms/providers/anthropic/completion.py` | 2177 | 唯一把断点翻译成 `cache_control` 的 provider |
| `lib/crewai/src/crewai/tools/tool_usage.py` | 1120 | 工具结果格式化、周期性重注入工具清单 |
| `lib/crewai/src/crewai/tools/base_tool.py` | 821 | `cache_function` / `result_as_answer` / `max_usage_count` 三个开关 |
| `lib/crewai/src/crewai/agents/cache/cache_handler.py` | 60 | 进程内工具结果缓存 |
| `lib/crewai/src/crewai/agents/tools_handler.py` | 52 | 缓存的写入入口 |
| `lib/crewai/src/crewai/tools/agent_tools/deferred_tool_result_reader.py` | 83 | 读回落盘结果的工具（默认整文件读） |
| `lib/crewai/src/crewai/tools/agent_tools/read_file_tool.py` | 101 | `read_file`，无截断 |
| `lib/crewai/src/crewai/knowledge/utils/knowledge_utils.py` | 12 | knowledge 片段拼成一段 `Additional Information:` |
| `lib/crewai/src/crewai/flow/conversational_mixin.py` | 1917 | Flow 对话路径的压缩与重试 |
| `lib/crewai/src/crewai/lite_agent.py` | 1069 | 轻量 Agent 的轮数默认值与 `respect_context_window` |

## 一、一次请求的输入由什么拼成

### 1.1 两条 prompt 分支，不是一条

`Prompts.task_execution()` 只产出两种形态之一，后面所有 token 账目都从这里分叉。

```python
# lib/crewai/src/crewai/utilities/prompts.py:93-141
def task_execution(self) -> SystemPromptResult | StandardPromptResult:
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

分支条件在 120-131 行：只有当 `system_template`、`prompt_template` 都没给、并且 `use_system_prompt` 为真时，才返回 `SystemPromptResult`（拆成 system 与 user 两段）；否则返回 `StandardPromptResult`（只有一段 prompt，全部当 user 消息发）。

这个分叉的价值在于消息边界，而消息边界决定了 prompt cache 能锚定多长的前缀。`SystemPromptResult` 走的是「system 一条、user 一条」，`StandardPromptResult` 走的是「user 一条」。对应的打标位置在 `agent_executor.py:541-563`，两条分支各自在 system 或唯一那条 user 上打 `mark_cache_breakpoint`。所以关掉 `use_system_prompt` 或给一个自定义模板，不只是「没有 system prompt」，而是断点结构退化成单段。

### 1.2 常驻与按需

`role_playing` 永远在。工具相关的 ReAct 格式说明只在「有工具且不是 native tool calling」时进 system。这三个分支的文本在 `en.json` 里：

```python
# lib/crewai/src/crewai/translations/en.json:11-16（JSON 片段，逐行摘录）
"role_playing": "You are {role}. {backstory}\nYour personal goal is: {goal}",
"tools": "\nYou ONLY have access to the following tools, ... (ReAct 格式说明)",
"no_tools": "",
"task_no_tools": "\nCurrent Task: {input}\n\nProvide your complete response:",
"native_tools": "",
"native_task": "\nCurrent Task: {input}",
```

`en.json:12` 的 `tools` 是这一整份文件里最长的一段，内容是「Thought / Action / Action Input / Observation」的格式示范。它有两个后果：

1. 走 native tool calling 时，这段整体消失，system prompt 缩短；工具的描述与参数 schema 改由 API 的 `tools` 参数携带（`agent_executor.py:306-313` 的 `setup_native_tools`）。
2. 走 ReAct 时，这段每轮重发。它属于「常驻」成本，与任务长度无关。

哪些片段常驻、哪些按需，落到下面这张表。判断依据是「它是否随任务或轮次内容变化」，不随变化的进 system，随变化进 user 或更后面。

| 片段 | 文本位置 | 出现条件 | 是否每轮重发 |
| --- | --- | --- | --- |
| `role_playing` | `en.json:11` | 总是 | 是，进 system |
| `tools`（ReAct 格式说明） | `en.json:12` | 有工具且非 native | 是，进 system |
| `no_tools` | `en.json:13` | 无工具 | 是，但为空串 |
| `<skills>` | `prompts.py:190` | 有 `disclosure_level >= INSTRUCTIONS` 的 skill | 是，进 system 尾部 |
| `<available_skills>` | `prompts.py:198-206` | 有未加载的 skill | 是，只放目录与 loader 指引 |
| `Current Date` | `prompts.py:163` | `inject_date=True` | 是，且刻意放最尾 |
| `task` / `native_task` / `task_no_tools` | `en.json:9` / `16` / `14` | 按是否有工具、是否 native | 是，进首条 user |
| `expected_output` | `en.json:22` | 恒在 `task.prompt()` 内 | 是 |
| 附件清单 | `task.py:1095-1115` | 任务或 crew 挂载了文件 | 是，只列名字 |
| `task_with_context` | `en.json:21` | `task.context` 非空 | 是 |
| knowledge 片段 | `knowledge_utils.py:12` | agent 或 crew 有 knowledge | 是，每任务检索一次后固定 |
| `memory` | `en.json:10` | 有可用 memory | 是，每任务检索一次后固定 |
| training 指令 | `core.py:1678-1681` / `core.py:1700-1703` | 在训练模式或有 trained 文件 | 是 |
| plan | `agent/utils.py:55` / `crew.py:1500` | `planning` 打开 | 是，拼进 `description` 后永久留下 |
| `conversation_history_instruction` + 历史 | `en.json:30` / `task.py:1247-1249` | `inputs` 里有 `crew_chat_messages` | 是 |

### 1.3 三个「为了 cache 而放在尾部」的设计

`prompts.py` 里有两处注释直接写明了动机，值得单独拎出来，因为它们是这份代码里少见的「主动考虑 token 计费」的地方。

```python
# lib/crewai/src/crewai/utilities/prompts.py:143-163
def _build_date_block(self) -> str:
    """Render the current date when the agent has ``inject_date`` enabled.

    Kept at the tail of the prompt so the stable prefix ahead of it stays
    usable as a prompt-cache anchor.
    """
    if not getattr(self.agent, "inject_date", False):
        return ""
```

日期每天变一次，如果塞在 system prompt 中间，整段前缀的缓存每天失效一次；放在最尾，前面的 `role_playing` 与 `tools` 仍然是稳定前缀。skill 块同理：

```python
# lib/crewai/src/crewai/utilities/prompts.py:165-206（节选）
    def _build_skill_block(self) -> str:
        """... Metadata-only skills remain a stable prompt-cache anchor ..."""
        skills = getattr(self.agent, "skills", None)
        if not skills:
            return ""
        ...
        if catalog:
            loader = self.skill_loader_tool_name or LOAD_SKILL_TOOL_NAME
            blocks.append(
                "<available_skills>\n"
                "These skills are not loaded. Most requests need none of them, "
                "so answer directly unless one clearly applies to this request. "
                f"When one does, call `{loader}` with its exact name to load its "
                "full instructions, and do not follow a skill's instructions "
                "without loading it first.\n\n"
                f"{entries}\n"
                "</available_skills>"
            )
```

注意 198-205 行的措辞：目录里只放「名字 + 何时该用」，完整指令要通过 loader 工具显式加载。这是一个两段式的按需展开，代价是模型多一次工具调用，收益是每次请求不必携带所有 skill 全文。

### 1.4 任务侧的四层增量

`Agent._prepare_task_execution` 是任务 prompt 的装配线，四步加四个来源：

```python
# lib/crewai/src/crewai/agent/core.py:826-852（节选）
    def _prepare_task_execution(self, task: Task, context: str | None) -> str:
        ...
        task_prompt = task.prompt()
        if task.output_json or task.output_pydantic:
            task_prompt += json.dumps(...)
        if context and len(context) > 0:
            task_prompt += self.i18n.slice("task_with_context").format(
                task=task_prompt, context=context
            )
        ...
        return self._retrieve_memory_context(task, task_prompt)
```

四层依次是：

1. `task.prompt()`：`description` + `expected_output`，`markdown` 为真时再加一段 Markdown 指令（`task.py:1117-1134`）。
2. schema：只在 `output_json` / `output_pydantic` 且没有 `response_model` 时才 `json.dumps(..., indent=2)` 拼进去（`agent/utils.py:74` 的条件）。这一步是纯 token 支出，但对结构化输出是必须的，因为走 native 结构化时 schema 由 `response_model` 通过 `instructor` 传给 API。
3. `task_with_context`：把前序任务的输出整块包进来（`en.json:21`）。
4. knowledge 与 memory：分别走 `agent/utils.py:125-207` 与 `core.py:921-987`。

第 3 层是最容易失控的一层，它的内容来自 `aggregate_raw_outputs_from_task_outputs`：

```python
# lib/crewai/src/crewai/utilities/formatter.py:13-26
DIVIDERS: Final[str] = "\n\n----------\n\n"


def aggregate_raw_outputs_from_task_outputs(task_outputs: list[TaskOutput]) -> str:
    """Generate string context from the task outputs.
    ...
    """
    return DIVIDERS.join(output.raw for output in task_outputs)
```

没有任何截断、没有条数上限、没有按 token 计数。整条流水线假设「任务数量是人为控制的」，于是把体积控制的责任交给了写 `context=[...]` 的人。这是我在整个仓库里看到的最明确的「不设上限」点，后面「不变量与坑」会把它和 `conversation_history` 并列。

### 1.5 每轮重发的东西

一个 agent 在执行一个任务时，`state.messages` 的变化规律是：前缀固定，尾巴增长。前缀是 `[system, 首条 user(task_prompt)]`，尾巴是每一轮的 assistant 消息与工具结果。

于是每轮的实际输入是「固定的两段 + 已经长出来的全部尾巴」。这意味着总 token 成本与轮数是二次关系，而不是线性：第 n 轮的输入含前 n-1 轮的全部产物。crewAI 对此的两个对策，正好是后面第二、三节的主角（整段摘要，与把大结果挪到文件里）。

## 二、历史消息的压缩：没有滑动窗口

先把结论写死：crewAI 不做「保留最近 N 条」的窗口裁剪，也不做「按条数淘汰」。它的两种手段是「按窗口比例整体摘要」和「把单条过大结果挪出上下文」。前者会把历史压成一条消息，后者只动一条。

### 2.1 触发路径只有两条

路径一，主动预检，在每次 LLM 调用之前：

```python
# lib/crewai/src/crewai/utilities/agent_utils.py:750-764
    with _prepare_llm_call(
        executor_context, messages, printer, verbose=verbose
    ) as prepared_messages:
        if getattr(executor_context, "respect_context_window", False):
            _proactively_summarize_context(
                llm=llm,
                messages=prepared_messages,
                callbacks=callbacks,
                printer=printer,
                tools=tools,
                response_model=response_model,
                verbose=verbose,
                from_task=from_task,
                from_agent=from_agent,
            )
```

路径二，被动兜底，上游返回上下文超限之后：`agent_executor.py:3122-3136` 的 `recover_from_context_length` 调 `handle_context_length`，后者在 `respect_context_window` 为真时再摘要一次（`agent_utils.py:1032-1038`）。

对应关系是：`respect_context_window` 为真，两条路都开；为假，两条路都关。关掉以后 `handle_context_length` 直接 `raise SystemExit(...)`（`agent_utils.py:1045-1047`），文案是「Context length exceeded and user opted not to summarize」。

`Agent` 的字段默认值是真：

```python
# lib/crewai/src/crewai/agent/core.py:400-407
    respect_context_window: bool = Field(
        default=True,
        description="Keep messages under the context window size by summarizing content.",
    )
    use_better_compaction: bool = Field(
        default=True,
        description="Defer oversized tool results to temporary artifacts for bounded reads.",
    )
```

容易看错的一处：`AgentExecutor` 自己的同名字段默认是 `False`（`agent_executor.py:236`）。真实运行时 `Agent` 会把值显式传进执行器（`core.py:1917` 与 `core.py:1935`），所以那个 `False` 只影响「直接构造 AgentExecutor」的场景。读源码时如果先看到 236 行，很容易得出「默认不压缩」的错误结论。

### 2.2 阈值

窗口尺寸推导只有一条路：拿 provider 目录里的原始窗口，乘 0.85。

```python
# lib/crewai/src/crewai/llms/context_window.py:38-40
DEFAULT_CONTEXT_WINDOW_SIZE: Final[int] = 8192
CONTEXT_WINDOW_USAGE_RATIO: Final[float] = 0.85
MESSAGE_SPLIT_BUDGET_RATIO: Final[float] = 0.75
```

```python
# lib/crewai/src/crewai/llms/context_window.py:278-283（节选）
        if configured is not None:
            return max(1, int(configured * CONTEXT_WINDOW_USAGE_RATIO))
        if size is not None:
            return max(1, int(size * CONTEXT_WINDOW_USAGE_RATIO))
```

三个后果：

- 用户显式传 `context_window_size=200000`，实际生效的是 170000。想留 0 余量办不到，这是常量不是参数。
- 目录未命中时用 `DEFAULT_CONTEXT_WINDOW_SIZE`（8192）再乘 0.85，等于 6963。而且只 warning 一次，提示「pass it as LLM(model=..., context_window_size=<tokens>)」（`context_window.py:285-296`）。
- 另一处默认值不同：`base_llm.py:146` 的 `DEFAULT_CONTEXT_WINDOW_SIZE = 4096`。同一个概念在两个模块里有两个默认值，前者给摘要逻辑用，后者给 `BaseLLM` 自己的推导用。`LLM` 类最终走的是 `llm.py:2646-2654` 的 `get_context_window_size()`，也是 0.85。

判定请求是否溢出，用的是严格大于：

```python
# lib/crewai/src/crewai/llms/base_llm.py:506-528（节选）
    def is_context_window_overflowing_threshold(
        self,
        messages: str | list[LLMMessage],
        tools: list[dict[str, BaseTool]] | None = None,
        response_model: type[BaseModel] | None = None,
    ) -> bool:
        """... so this preflight check triggers compaction once a request
        reaches more than 85% of the provider's advertised limit.
        ...
        """
        input_tokens = self.get_input_tokens_count(messages, tools, response_model)
        return input_tokens > self.get_context_window_size()
```

注意 `get_input_tokens_count` 已把 `tools` 的 schema 算进去（`llm.py:840` 的 `_prepare_completion_params`，`llm.py:852-859` 的 `litellm.token_counter`）。这一点常被忽略：工具很多时，光 schema 就能吃掉几千 token，而它确实计入溢出判定。

### 2.3 摘要算法本体

```python
# lib/crewai/src/crewai/llms/context_window.py:299-328（节选）
def summarize_messages(llm, messages, callbacks, verbose) -> None:
    """..."""
    system_messages = [m for m in messages if m.get("role") == "system"]
    work_messages = [m for m in messages if m.get("role") != "system"]
    if not work_messages:
        return
    preserved_files = collect_user_message_files(messages)
    max_tokens = llm.get_context_window_size()
    chunks = _chunk_messages(llm, work_messages, max_tokens, preserved_files)
    summaries = _summarize_chunks(llm, chunks, callbacks)
    summary_message = format_message_for_llm(
        I18N_DEFAULT.slice("summary").format(merged_summary="\n\n".join(summaries))
    )
    attach_files_to_message(summary_message, preserved_files)
    messages.clear()
    messages.extend(system_messages)
    messages.append(summary_message)
```

（这段是功能等价的节选，`attach_files_to_message` 是 323-324 行的调用点。）

四个要点：

1. system 消息原样保留，不动。
2. 其余消息按窗口预算贪心切块，块之间并发摘要，并发上限 4（`context_window.py:346` 的 `asyncio.Semaphore(4)`）。
3. 摘要结果用正则从 `<summary>` 里抽（`context_window.py:343`），抽不到就整段 strip 当摘要用。抽不到时模型可能回了一段解释性文字，这段文字会原样进对话。
4. `messages.clear()` 之后只剩 `[system..., 一条 summary]`。没有「最近的 k 轮也留着」。

切块的贪心判定：

```python
# lib/crewai/src/crewai/llms/context_window.py:362-396（节选）
def _chunk_messages(llm, messages, max_tokens, preserved_files):
    ...
    if not messages:
        raise LLMContextLengthExceededError(
            "Summarization prompt exceeds the context window before "
            "conversation history is added."
        )
    chunks = []
    current = []
    for message in messages:
        if _summary_request_tokens(llm, [*current, message]) <= max_tokens:
            current.append(message)
        else:
            if current:
                chunks.append(current)
            ...
```

单条消息本身就超窗时，走 `_split_message_to_fit`，按 75% 预算把它切成字符等分的若干段（`context_window.py:402` 的 docstring 与 `context_window.py:421-422` 的计算）。这是按字符切，不按句子切，所以一条被切的工具结果可能从 JSON 中间断开。摘要能容忍这件事，但如果下游还要解析原文，就会出问题。

还有一处成本容易被忽略：`_summary_request_tokens` 每个候选消息都算一次（`context_window.py:429-431`），走的是 `llm.get_input_tokens_count`。贪心是 O(n) 次计数，用 tiktoken 本地算，不发请求，但 CPU 时间随历史长度线性增长。

### 2.4 压缩之后的形态

一条 `<summary>` 消息的内容由 `en.json` 两个片段决定：`summarizer_system_message`（25 行，一句话设定角色）与 `summarize_instruction`（26 行，要求输出五段结构：Task Overview / Current State / Important Discoveries / Next Steps / Context to Preserve，并用 `<summary>` 包裹）。

最终拼进对话的是 `en.json:27`：

```python
# lib/crewai/src/crewai/translations/en.json:27（JSON 片段，逐行摘录）
"summary": "<summary>\n{merged_summary}\n</summary>\n\nContinue the task from where the conversation left off. The above is a structured summary of prior context.",
```

所以压缩后的历史长这样：system 若干条，然后一条 user 消息，内容是「摘要 + 一句让我继续」。工具结果、思考过程、文件内容全都变成摘要里的一句话。这就是「整段替换」的全部含义。

一条重要的边界：如果压缩后仍然超窗（比如单个附件本身比窗口大），`_chunk_messages` 抛 `LLMContextLengthExceededError`，而 `_proactively_summarize_context` 会把这个异常吞掉：

```python
# lib/crewai/src/crewai/utilities/agent_utils.py:693-711（节选）
    try:
        if llm.is_context_window_overflowing_threshold(messages, tools, response_model):
            _summarize_context_before_llm_call(...)
    except (HookAborted, LLMCallBlockedError):
        raise
    except Exception:
        logger.debug(
            "Proactive context preflight or summarization failed; continuing with the LLM call.",
            exc_info=True,
        )
```

这是刻意设计：预检失败不该阻断一次本来可能成功的调用。代价是失败被吞掉之后，请求照发，由上游返回 400，再走被动路径 `handle_context_length`，那里如果又失败就会 `SystemExit`。链路上有两道闸，但两道用的是同一个可能失败的操作。

### 2.5 主动压缩时会跳过的一种输入

```python
# lib/crewai/src/crewai/utilities/agent_utils.py:596-604
    non_system_messages = [
        message for message in messages if message.get("role") != "system"
    ]
    if (
        not allow_single_user_compaction
        and len(non_system_messages) == 1
        and non_system_messages[0].get("role") == "user"
    ):
        return
```

只有一条 user 消息时不压缩。注释给了理由（592-594 行）：对话式调用方会把整个上下文序列化进一条消息，压缩那一条没有意义；agent 调用方保持原行为。Flow 那条路显式打开 `allow_single_user_compaction=True`（`conversational_mixin.py:1495-1505`）。所以「单条 user 巨大」在 agent 路径下会直接撞墙，在 Flow 路径下会被摘要。

### 2.6 压缩的开关成本

`respect_context_window=True` 不是免费的：

- 每次 LLM 调用前多一次 token 计数（本地 tiktoken）。
- 触发压缩时，一次压缩要发 N 次摘要请求（N 是块数，`Semaphore(4)` 控制并发但不减少总量）。
- 摘要请求本身也是一次完整调用，system 是 `summarizer_system_message`，user 是 `summarize_instruction` 加上整块对话的纯文本（`message_utils.py:61-72`）。

所以「压缩省 token」在单次比较上成立，在「压一次就要发好几次请求」上不成立。真正的收益出现在压缩之后的每一轮，因为那些轮不再重发全部历史。

## 三、工具结果的落盘：唯一按「单个结果」做的裁剪

### 3.1 判定

```python
# lib/crewai/src/crewai/llms/base_llm.py:484-504
    def is_tool_result_overflowing_threshold(
        self, tool_result: str
    ) -> tuple[bool, int]:
        """... The threshold is 25% of the model's usable context window ...
        """
        tool_result_tokens = self.get_input_tokens_count(tool_result)
        threshold = (
            self.get_context_window_size() * TOOL_RESULT_CONTEXT_WINDOW_THRESHOLD
        )
        return tool_result_tokens > threshold, tool_result_tokens
```

`TOOL_RESULT_CONTEXT_WINDOW_THRESHOLD` 是 0.25（`base_llm.py:148`），而 `get_context_window_size()` 已经是原始窗口的 85%。两层相乘，等效阈值是原始窗口的 21.25%。对一个 200k 窗口的模型，单个工具结果超过约 42.5k token 才落盘。这个门槛相当高，意味着「几万 token 的工具结果」在 crewAI 里仍然是直接进上下文的。

这里有个细节值得记：`get_input_tokens_count(tool_result)` 传的是字符串，`llm.py:776-777` 会把它包成一条 user 消息再算，所以计数里含消息框架的固定开销。对极端短的结果，这会让「token 数」略高于纯文本长度。

### 3.2 五个放行条件

```python
# lib/crewai/src/crewai/agents/agent_executor.py:315-347（节选）
    def _prepare_tool_result_for_context(self, execution_result: dict[str, Any]) -> str:
        """Replace an oversized successful result with a deferred-file reference."""
        result = cast(str, execution_result["result"])
        if execution_result.get("tool_failure") is not None:
            return result

        original_tool = execution_result.get("original_tool")
        if isinstance(original_tool, DeferredToolResultReader):
            return result

        if getattr(original_tool, "result_as_answer", False):
            return result

        if not self.use_better_compaction:
            return result

        if self.llm is None:
            return result
        try:
            should_defer, token_count = self.llm.is_tool_result_overflowing_threshold(
                result
            )
        except Exception:
            return result
```

五个例外各有理由，逐条看：

1. `tool_failure` 不为空：失败信息要原样给模型看，换成文件引用等于让它去读错误详情，多一轮。
2. 工具本身是 `DeferredToolResultReader`：读回来的内容就是模型要的，再落盘会变成无限套娃。
3. `result_as_answer=True`：这个工具的结果直接就是最终答案（`agent_utils.py:919-924`），落盘会把答案替换成一句路径说明。
4. `use_better_compaction=False`：用户显式关掉落盘。
5. 计数抛异常：估算失败时不冒险。

第 3 条是这套机制里最容易踩的坑。一个搜索工具若标了 `result_as_answer=True`，输出 50k token 也照进上下文，不落盘。

### 3.3 落盘与引用文本

`ToolResultArtifactStore.store` 写一个 `result.md` 到临时目录，目录权限 0700（`tool_result_artifacts.py:73`），文件编号是 `f"tool-result-{token_urlsafe(16)}"`（71 行）。预览取前 10 行，超过 2000 字符再截短（11-12 行的常量、77-83 行的实现）。

引用文本是这一整套机制的门面，它要同时告诉模型「东西去哪了」「多大」「怎么读」「别引用路径」：

```python
# lib/crewai/src/crewai/agents/agent_executor.py:400-414（节选）
        artifact_reference = (
            f"The result of `{execution_result['func_name']}` with arguments "
            f"`{tool_args}` was stored as temporary artifact "
            f"`{artifact.artifact_id}` at relative file path "
            f"`{artifact.relative_path.as_posix()}`. It contains "
            f"{artifact.line_count} lines and is estimated at "
            f"{artifact.estimated_token_count} tokens (about "
            f"{average_tokens_per_line:.1f} tokens per line).\n\nPreview of the first "
            f"{TOOL_RESULT_PREVIEW_LINE_COUNT} lines:\n---\n{artifact.preview}"
            f"{preview_suffix}\n---\n\nUse `{reader_name}` to read it in bounded sections. For a "
            f"roughly {read_target_tokens:,}-token read, request about "
            f"{recommended_line_count} lines, for example with `start_line=1` and "
            f"`line_count={recommended_line_count}`.\n\nThe artifact is deleted when "
            "this run ends, so do not cite its path in your final answer; include "
            "the content you need instead."
        )
```

推荐行数的算法在 377-399 行：先算平均每行 token（总 token 除行数），再用「窗口的 5%」作为目标预算，两者相除得出建议行数。`TOOL_RESULT_READ_CONTEXT_WINDOW_RATIO = 0.05`（`tool_result_artifacts.py:13`）。

这个 5% 与 25% 是一对：写入时容忍到 25% 才落盘，读回时按 5% 建议。也就是说读回是**多次小块读**，每次占窗口的二十分之一。这是全仓库唯一一处「按窗口比例给出具体行数建议」的机制。

### 3.4 reader 的默认参数是个坑

```python
# lib/crewai/src/crewai/tools/agent_tools/deferred_tool_result_reader.py:68-77
        start_index = max((start_line or 1) - 1, 0)
        try:
            with open(resolved_path, encoding="utf-8") as artifact_file:
                if start_index == 0 and line_count is None:
                    return artifact_file.read()

                stop_index = (
                    None if line_count is None else start_index + max(line_count, 0)
                )
                lines = list(islice(artifact_file, start_index, stop_index))
```

schema 里 `line_count` 默认 `None`（19-22 行），`start_line` 默认 1。于是模型如果只传 `file_path`，71-72 行会把这个文件整份读回来。而 reader 的结果被 3.2 的第 2 条放行，不会再落盘一次。结论：落盘省下的 token，可能因为一次「只给路径」的调用全数吐回，并且这次不会有任何二次保护。

引用文本里那句「request about N lines, for example with start_line=1 and line_count=N」不是客套话，它是这个机制唯一的护栏。

### 3.5 生命周期

artifact 存在临时目录，`invoke` 结束就清（`agent_executor.py:3168` 的 `_cleanup_deferred_tool_results()`，以及 3231-3233 的 finally）。引用文本明说「The artifact is deleted when this run ends」（412-413 行）。跨任务的引用会失效，这限制了 agent 把大结果「存起来慢慢用」的可能。

另有一个 `keep_across_turns` 字段（`base_tool.py:215`）：工具若声明 `keep_across_turns=False`，它的结果在后续轮次里连预览都不给（`agent_executor.py:363-364` 把它加入 `_withheld_artifact_aliases`）。这是按工具性质做的额外收紧。

## 四、预算参数：哪些真的影响 token

### 4.1 `max_iter`

默认 25（`agent_executor.py:227`），`LiteAgent` 是 15（`lite_agent.py:228-230`）。

它限制轮数，而每轮输入是「前缀 + 尾巴」，所以它限制的是二次增长的上界。轮数检查在 `agent_executor.py:2526-2538`：

```python
# lib/crewai/src/crewai/agents/agent_executor.py:2525-2538（节选）
    @router(or_(initialize_reasoning, continue_iteration))
    def check_max_iterations(
        self,
    ) -> Literal[
        "force_final_answer", "continue_reasoning", "continue_reasoning_native"
    ]:
        """Check if max iterations reached before proceeding with reasoning."""
        if has_reached_max_iterations(
            self.state.iterations, self.max_iter
        ) or repeated_tool_call_limit_reached(self._tool_call_counts):
            return "force_final_answer"
```

触顶之后不是立刻返回，而是再发一次请求强制收尾：

```python
# lib/crewai/src/crewai/utilities/agent_utils.py:419-432（节选）
    # A trailing assistant turn is a prefill request, which current Claude
    # models reject with a 400; every provider accepts a trailing user turn.
    messages.append(
        format_message_for_llm(I18N_DEFAULT.errors("force_final_answer"), role="user")
    )

    enforce_rpm_limit(request_within_rpm_limit)
    answer = _call_llm_retrying_empty(
        llm,
        lambda: llm.call(messages, callbacks=callbacks),
        printer,
        verbose=verbose,
        request_within_rpm_limit=request_within_rpm_limit,
    )
```

所以 `max_iter` 是「25 次正常调用 + 1 次收尾调用」，不是 25 次封顶。这次收尾调用带的是完整历史，最贵的一次。

`_call_llm_retrying_empty` 还有一层：返回空内容会重试一次（`agent_utils.py:559-576` 是 async 版，逻辑相同）。所以「一次调用」在极端情况下是两次。

### 4.2 `max_method_calls`

```python
# lib/crewai/src/crewai/agents/agent_executor.py:281
        self.max_method_calls = self.max_iter * 10
```

这是一个内部上限（工具调用方法数），用意是防止 flow 路由异常导致无限循环。它不直接影响 token，但与 `max_iter` 成 10 倍关系，读的时候不要误以为它是「工具调用次数上限」这类用户可调参数。

### 4.3 `max_rpm`

只控制请求速率，不改输入体积。

```python
# lib/crewai/src/crewai/utilities/rpm_controller.py:38-58（节选）
    def check_or_wait(self) -> bool:
        """Checks if a new request can be made based on the RPM limit.
        ...
        """
        if self.max_rpm is None:
            return True

        def _check_and_increment() -> bool:
            if self.max_rpm is not None and self._current_rpm < self.max_rpm:
                self._current_rpm += 1
                return True
            if self.max_rpm is not None:
                self.logger.log(
                    "info", "Max RPM reached, waiting for next minute to start."
                )
                self._wait_for_next_minute()
                self._current_rpm = 1
                return True
            return True
```

触顶是 `time.sleep(60)`（`rpm_controller.py:73-75`），不是拒绝。它对 token 的间接影响只有一个：等待期间时间流逝，如果套了 `max_execution_time`，任务可能因超时中断，从而少花 token。除此之外它只是账单的分布问题，不是总额问题。

### 4.4 `max_execution_time`

按墙上时钟中断，不缩上下文：

```python
# lib/crewai/src/crewai/agent/core.py:1223-1239（节选）
        ctx = contextvars.copy_context()
        executor = concurrent.futures.ThreadPoolExecutor()
        try:
            future = executor.submit(
                ctx.run,
                self._execute_without_timeout,
                task_prompt=task_prompt,
                task=task,
            )

            try:
                return future.result(timeout=timeout)
            except concurrent.futures.TimeoutError as e:
                future.cancel()
                raise TimeoutError(
                    f"Task '{task.description}' execution timed out after {timeout} seconds. Consider increasing max_execution_time or optimizing the task."
                ) from e
```

1248-1252 行用 `executor.shutdown(wait=False, cancel_futures=True)`，注释说明不用 context manager 是因为 `shutdown(wait=True)` 会阻塞到超时的工作真正返回，让超时看起来像在工作完成之后才报。

对 token 的实际含义：超时抛出 `TimeoutError` 后，这一轮已经发出去的请求不会退钱；中断只是止住了后续轮次。它和 `max_iter` 的差别是「按时间」对「按次数」，在工具很慢的任务里前者更早生效。

### 4.5 几个隐形的次数开关

- `MAX_REPEATED_TOOL_CALLS = 5`（`agent_utils.py:2043`）。同一工具、同一参数、同一结果连做 5 次就被判为 `REPEATED_CALL` 并停手（`agent_utils.py:2097-2118`）。第 4 次时会先给一句警告让模型自己收手（2091-2096）。这是防止「原地打转烧 token」的硬闸，比 `max_iter` 更早触发。
- `_max_parsing_attempts = 3`（`tool_usage.py:110`）。工具调用解析失败三次就放弃该次调用。大模型（`OPENAI_BIGGER_MODELS`）降到 2（130-135 行）。解析失败的重试会把错误文本塞回对话，也是 token 支出。
- `_remember_format_after_usages = 3`（`tool_usage.py:111`）。这个不是上限而是「每 3 次工具调用重注入一次工具清单」，见 6.1。
- `max_usage_count`（`base_tool.py:211-215`，检查在 `tool_usage.py:791-808`）。按工具维度限制可被调用次数，触顶返回一句错误文本。

### 4.6 `max_tokens`

`llm.py:804` 的 `"max_tokens": self.max_tokens or self.max_completion_tokens` 只限制**输出**。它不影响输入体积，也不影响压缩阈值。想靠它省输入是无效的；想靠它省钱只在长输出场景有效。

## 五、缓存：断点、命中条件、以及一个不省 token 的缓存

### 5.1 prompt cache 的断点机制

crewAI 自己不打 provider 的缓存标记，它只标「稳定前缀到这里结束」，由 provider 适配层翻译：

```python
# lib/crewai/src/crewai/llms/cache.py:1-32（节选）
"""Provider-agnostic prompt-cache breakpoint marker.

Application code (prompt builders, agent executors) marks messages where a
stable prefix ends. Provider adapters then translate the marker into the
cache directive their API expects, or strip it for providers that cache
implicitly (OpenAI, Gemini) or do not cache at all.
...
"""

CACHE_BREAKPOINT_KEY = "cache_breakpoint"


def mark_cache_breakpoint(message: dict[str, Any]) -> dict[str, Any]:
    """Return ``message`` with the cache-breakpoint flag set.

    Returns a new dict so callers can safely pass literal dicts.
    """
    return {**message, CACHE_BREAKPOINT_KEY: True}
```

整个仓库只有两处打标，都在 `_setup_messages`：

```python
# lib/crewai/src/crewai/agents/agent_executor.py:541-563（节选）
        if isinstance(self.prompt, SystemPromptResult):
            system_prompt = self._format_prompt(self.prompt["system"], inputs)
            user_prompt = self._format_prompt(self.prompt["user"], inputs)
            self.state.messages.append(
                mark_cache_breakpoint(
                    format_message_for_llm(system_prompt, role="system")
                )
            )
            self._append_history(inputs)
            self.state.messages.append(
                mark_cache_breakpoint(format_message_for_llm(user_prompt))
            )
            self._append_trailing(inputs)
        elif isinstance(self.prompt, StandardPromptResult):
            user_prompt = self._format_prompt(self.prompt["prompt"], inputs)
            self._append_history(inputs)
            self.state.messages.append(
                mark_cache_breakpoint(format_message_for_llm(user_prompt))
            )
            self._append_trailing(inputs)
```

于是稳定的前缀被切成两段：`system` 一段，`首条 user（task_prompt）` 一段。Anthropic 允许一次请求最多 4 个断点（`anthropic/completion.py:1051-1057` 的注释），crewAI 只用了 2 个。

翻译层是 Anthropic 独有的：

```python
# lib/crewai/src/crewai/llms/providers/anthropic/completion.py:1076-1086
        # Convert system to content-block form when caching is requested.
        system_payload: str | list[dict[str, Any]] | None = system_message
        if system_message and cache_system:
            system_payload = [
                {
                    "type": "text",
                    "text": system_message,
                    "cache_control": {"type": "ephemeral"},
                }
            ]

        return formatted_messages, system_payload
```

user 消息那一段用「内容匹配」定位，而不是位置索引：

```python
# lib/crewai/src/crewai/llms/providers/anthropic/completion.py:1051-1074（节选）
        # Stamp cache_control on the message(s) whose original content was
        # marked. We scan formatted_messages in order and stamp the first
        # match per marked content — Anthropic permits up to 4 cache
        # breakpoints per request, which is more than enough for our usage.
        # Matching by content (rather than position) handles the ReAct
        # case where tool_result blocks get expanded into trailing user
        # messages: the stable initial-task prompt still maps cleanly.
        for needle in cache_match_contents:
            for fm in formatted_messages:
                if fm.get("role") != "user":
                    continue
```

用内容匹配的原因在 913-919 行的注释里：Anthropic 会把 tool_result 重写成 user 消息，位置索引在转换后不再可靠。这是这份代码里对「缓存断点必须打在对的东西上」考虑得最深的一处。

标记必须在下发前擦掉，否则会被转发给 provider：

```python
# lib/crewai/src/crewai/llm.py:776-789（节选）
        if isinstance(messages, str):
            messages = [{"role": "user", "content": messages}]
        # The cache-breakpoint flag is crewAI-internal; LiteLLM would forward
        # it to the provider, and strict APIs (e.g. Groq) reject the request.
        # Copy rather than mutate: the executor reuses its message buffer.
        cleaned: list[LLMMessage] = []
        for m in messages:
            if isinstance(m, dict) and CACHE_BREAKPOINT_KEY in m:
                copy: dict[str, Any] = dict(m)
                copy.pop(CACHE_BREAKPOINT_KEY)
                cleaned.append(cast("LLMMessage", copy))
            else:
                cleaned.append(m)
        messages = cleaned
```

注意「Copy rather than mutate」：执行器复用同一份 messages 缓冲，直接 pop 会把断点信息永久抹掉，下一轮就再也不打标了。

OpenAI / Gemini 走「隐式缓存」，标记被直接 strip（`base_llm.py:1172` 的字段过滤，`flow/conversational.py:288` 同理）。它们的缓存命中由 provider 按前缀自动匹配，crewAI 不控制，只能通过在响应里读 `cached_prompt_tokens` 知道命中了多少（`base_llm.py:1297`）。

### 5.2 命中条件与破坏者

命中要求「前缀逐字节相同」。crewAI 对前缀稳定性的处理有三处：

1. 日期块与 skill 块放 prompt 最尾（1.3 节）。日期每天变，但它在断点之后，不影响断点之前的内容。
2. `_build_prompt` 最后只做三个 replace（`{goal}` / `{role}` / `{backstory}`，`prompts.py:258-262`）。三者在一轮任务里固定。
3. 断点打在 `task_prompt` 上，而 `task_prompt` 在任务开始时构造一次（`core.py:826-852`），整个任务的各轮复用同一个字符串。

所以缓存粒度是「一个任务内的一次稳定前缀」。一旦进入下一个任务，knowledge 检索结果、memory 片段、context 都会变，前缀失效，重新计费。跨任务复用缓存的前提是这些东西都为空且 `task.prompt()` 相同，实际很少成立。

会被误认为「应该命中但没命中」的几种情况：

- 用 `StandardPromptResult`（关掉 `use_system_prompt` 或给了自定义模板）时只有 1 个断点，历史插在它前面，前缀变短，能复用的部分也变少。
- `inject_date=True` 且日期格式里带时分秒（`%H:%M:%S` 这类），日期块每轮变化。它在尾部，不影响断点前的内容，但断点之后的内容每轮都不同，所以「尾部」的缓存永远不命中，只有前缀命中。
- 首条 user 里带了 `knowledge` 或 `memory`：同一任务内稳定，跨任务不稳定，见上。

### 5.3 工具结果缓存：省的是执行，不是 token

```python
# lib/crewai/src/crewai/agents/agent_executor.py:2338-2352（节选）
        input_str = json.dumps(args_dict) if args_dict else ""
        if (
            not hook_blocked
            and self.tools_handler
            and self.tools_handler.cache
            and output_tool is not None
        ):
            cached_result = self.tools_handler.cache.read(
                tool=func_name, input=input_str
            )
            if cached_result is not None:
                raw_tool_result = cached_result
                result = format_native_tool_output_for_agent(output_tool, cached_result)
                tool_failure = detect_tool_failure(cached_result)
                from_cache = True
```

命中之后 `result` 仍然被写进 tool 消息（2135-2141 行），还是要发给模型。所以这个缓存节约的是「工具执行本身」，包括外部 API 费用与延迟；对 input token 没有影响，有时甚至更贵，因为命中会跳过工具执行、直接进入下一轮，模型少了一次「等待工具返回」的自然停顿。

缓存的键与生命周期：

```python
# lib/crewai/src/crewai/agents/cache/cache_handler.py:38-44
        from crewai.tools.tool_failure import ToolFailure

        if isinstance(output, ToolFailure):
            return

        with self._lock.w_locked():
            self._cache[f"{tool}-{input}"] = output
```

键是 `f"{tool}-{input}"` 字符串拼接（`cache_handler.py:44` 与 60 行读取同形）。风险很直接：工具名里带 `-`、参数 JSON 里恰好出现同样的分隔符时，理论上存在键冲突。实践中 `input` 是 JSON，冲突概率低，但这不是结构化的键。

值是个 `dict`，无 TTL、无容量上限、无淘汰（20-21 行只有 `_cache` 和 `_lock`）。一次超长运行里所有工具结果都在内存里留一份，这是另一类成本。

写入入口还有一层过滤：

```python
# lib/crewai/src/crewai/agents/tools_handler.py:39-52
        self.last_used_tool = calling
        if self.cache and should_cache and calling.tool_name != CacheTools().name:
            input_str = ""
            if calling.arguments:
                if isinstance(calling.arguments, dict):
                    input_str = json.dumps(calling.arguments)
                else:
                    input_str = str(calling.arguments)

            self.cache.add(
                tool=calling.tool_name,
                input=input_str,
                output=output,
            )
```

`should_cache` 来自工具的 `cache_function`（`agent_executor.py:2367-2372`），默认实现恒 `True`（`base_tool.py:98-100`）。所以默认行为是「有 cache handler 就缓存一切」，包括写文件、发请求这类有副作用的工具。这是 token 议题之外的正确性风险，但它的开关在同一处，值得一并记住。

要真正开启缓存，需要 `cache=True` 或显式给 `cache_handler`（`core.py:710-720` 的 `opted_in` 判定），crew 级还会建一个 `_cache_handler`（`crew.py:646-650`）。默认不开。

### 5.4 不存在的东西

- 没有 LLM 响应级缓存。同一组 messages 重复调用会重复计费，源码里没有任何「按 messages 哈希缓存 completion」的实现。
- 没有 cross-process 的缓存。`CacheHandler` 是 `PrivateAttr` 的内存字典。
- 没有对 OpenAI / Gemini 的显式缓存控制，只有被动读取 `cached_prompt_tokens` 做统计（`base_llm.py:1297`、`types/usage_metrics.py:175-198`）。
- 没有「同一会话多次 kickoff」之间的缓存复用。`invoke` 开头就 `self.state.messages.clear()`（`agent_executor.py:3170`）。

## 六、Observation 与中间步骤

### 6.1 ReAct 路径：一条 assistant 消息，一颗常驻小尾巴

ReAct 下模型自己写 `Thought / Action / Action Input`，crewAI 把工具结果拼进同一条 assistant 文本：

```python
# lib/crewai/src/crewai/utilities/agent_utils.py:916-924
    formatted_answer.text += f"\nObservation: {tool_result.result}"
    formatted_answer.result = tool_result.result

    if tool_result.result_as_answer:
        return AgentFinish(
            thought="",
            output=tool_result.result,
            text=formatted_answer.text,
        )
```

这一行决定了 Observation 的位置：它不是一个独立的 tool 消息，而是 assistant 消息的一部分。于是「Observation 在历史里」和「模型上一轮的输出在历史里」是同一件事。想删掉 Observation 而不删模型输出，做不到。

紧接着每一步都会追加一条固定的 user 消息：

```python
# lib/crewai/src/crewai/agents/agent_executor.py:2005-2010
        reasoning_prompt = I18N_DEFAULT.slice("post_tool_reasoning")
        reasoning_message_post: LLMMessage = {
            "role": "user",
            "content": reasoning_prompt,
        }
        self.state.messages.append(reasoning_message_post)
```

文本是 `en.json:17` 的一句「Analyze the tool result. If requirements are met, provide the Final Answer. Otherwise, call the next tool. Deliver only the answer without meta-commentary.」。每次工具调用后加一条，轮数越多这笔固定开销越大。它很小（几十 token），但它是纯重复内容。

还有一处周期性的注入：

```python
# lib/crewai/src/crewai/tools/tool_usage.py:760-777（节选）
    def _format_result(self, result: Any) -> str:
        if self.task:
            self.task.used_tools += 1
        if self._should_remember_format():
            result = self._remember_format(result=result)
        return str(result)

    def _should_remember_format(self) -> bool:
        if self.task:
            return self.task.used_tools % self._remember_format_after_usages == 0
        return False

    def _remember_format(self, result: str) -> str:
        result = str(result)
        result += "\n\n" + I18N_DEFAULT.slice("tools").format(
            tools=self.tools_description, tool_names=self.tools_names
        )
        return result
```

每 3 次工具调用（大模型是每 4 次，`tool_usage.py:130-135`）就把整个工具清单加上 ReAct 格式说明重新拼到结果后面。这是一个「宁可多花 token，也要保住格式」的选择。工具多的时候这一下就很贵：`render_text_description_and_args(tools)` 是每个工具的名字、描述、参数 schema 全量渲染（`tool_usage.py:113`）。

### 6.2 native 路径：tool 消息与并行批处理

native tool calling 下，工具结果是一条独立消息：

```python
# lib/crewai/src/crewai/agents/agent_executor.py:2123-2141（节选）
                result = self._prepare_tool_result_for_context(execution_result)
                result += check_repeated_tool_call(
                    self._tool_call_counts,
                    tool_name=func_name,
                    tool_args=execution_result.get("tool_args"),
                    result=execution_result["result"],
                    agent=self.agent,
                    task=self.task,
                    crew=self.crew,
                )
                original_tool = execution_result["original_tool"]

                tool_message: LLMMessage = {
                    "role": "tool",
                    "tool_call_id": call_id,
                    "name": func_name,
                    "content": result,
                }
                self.state.messages.append(tool_message)
```

和 ReAct 的差别在 token 结构上：native 下「模型输出」与「工具结果」分成两条消息，所以 `result_as_answer`、落盘替换都只作用于 tool 那一条，模型自己的文本不被污染。并行调用时多个 tool 消息一次性追加，轮数更少，尾巴增长更快但总轮数更低。

两种路径的 Observation 体积上限是同一个：都先过 `_prepare_tool_result_for_context`。这就是为什么第三节的机制在两条路径上都要看。

### 6.3 任务之间：全量拼接，没有摘要

一个 crew 跑多个任务时，任务间的传递靠 `task.context` 或「前序全部输出」：

```python
# lib/crewai/src/crewai/crew.py:1904-1913
    @staticmethod
    def _get_context(task: Task, task_outputs: list[TaskOutput]) -> str:
        """Get the context for a task, including task outputs."""
        if task.context is _NotSpecified:
            return aggregate_raw_outputs_from_task_outputs(task_outputs)
        return aggregate_raw_outputs_from_tasks(task.context)
```

默认（没写 `context=`）就是「所有前序任务原文」。第 k 个任务的输入里含前 k-1 个任务的完整输出。总 token 随任务数呈 O(n²)。这里没有摘要、没有截断、没有去重，只有 `\n\n----------\n\n` 分隔（`formatter.py:13`）。

这是 crewAI 里「省 token」与「保正确」冲突最明显的地方：截断前序输出会让后续任务丢信息，所以框架选择不截断，把控制权交给写 `context=[...]` 的人。想省就得显式指定依赖图，而不是靠框架自动裁。

### 6.4 计划与训练数据：两笔容易忽略的常驻支出

crew planning 会额外发一次 LLM 调用，产出每个任务的计划，然后追加进任务描述：

```python
# lib/crewai/src/crewai/crew.py:1497-1500
        for idx, task in enumerate(self.tasks):
            task_number = idx + 1
            if task_number in plan_map:
                task._append_model_text(plan_map[task_number])
```

`_append_model_text` 就是 `self.description += text`（`task.py:1257-1260`）。计划一旦拼进去，之后每次 refresh 任务描述都带着它，整个任务生命周期内每轮都在。agent 级 planning 走同一个模式（`agent/utils.py:51-55` 的 `task.description += f"\n\nPlanning:\n{planning_output.plan.plan}"`）。

而 planning 自己的输入摘要里有一处明显的重复：

```python
# lib/crewai/src/crewai/utilities/planning_handler.py:157-164
            task_summary = f"""
                Task Number {idx + 1} - {task.description}
                "task_description": {task.description}
                "task_expected_output": {task.expected_output}
                "agent": {task.agent.role if task.agent else "None"}
                "agent_goal": {task.agent.goal if task.agent else "None"}
                "task_tools": {task.tools}
                "agent_tools": {"".join(agent_tools)}"""
```

`{task.description}` 在 158 与 159 行各出现一次。任务描述越长，这份重复越贵。148-156 行还会把 agent 的 `knowledge_sources` 内容塞进 summary，那是可能很长的原始知识文本。

训练数据的注入同样无上限：

```python
# lib/crewai/src/crewai/agent/core.py:1674-1683（节选）
            if data.get(agent_id):
                human_feedbacks = [
                    i["human_feedback"] for i in data.get(agent_id, {}).values()
                ]
                task_prompt += (
                    "\n\nYou MUST follow these instructions: \n "
                    + "\n - ".join(human_feedbacks)
                )
```

每一条历史人类反馈都拼进去，训练轮数越多越长。另一条分支（`core.py:1698-1703`）拼的是 `trained_data_output["suggestions"]`，同理。

### 6.5 Flow 路径：默认压缩，且不让摘要进入流式输出

```python
# lib/crewai/src/crewai/flow/conversational_mixin.py:1489-1507（节选）
        compact = isinstance(llm, BaseLLM) and (
            config is None or config.respect_context_window
        )
        if compact:
            original_messages = list(messages)
            with call_stream_override(llm, False):
                _proactively_summarize_context(
                    llm=llm,
                    messages=messages,
                    callbacks=[],
                    printer=Printer(),
                    tools=None,
                    response_model=kwargs.get("response_format")
                    or kwargs.get("response_model"),
                    verbose=False,
                    allow_single_user_compaction=True,
                )
            if messages != original_messages and current_user_message:
                messages.append({"role": "user", "content": current_user_message})
```

三个与 token 有关的细节：

1. `respect_context_window` 在 Flow 里默认 `True`（`flow/conversational.py:109` 的 dataclass 字段，docstring 在 82-85 行说明「one compact-and-retry attempt」），和 `Agent` 一致，但和 `AgentExecutor` 的字段默认相反。
2. 压缩时关掉 streaming（`call_stream_override(llm, False)`），理由在 1474-1475 行的 docstring：摘要调用的输出不能混进助手正在流式输出的回复里。
3. 压缩之后把 `current_user_message` 重新 append（1506-1507）。因为摘要会清空整段历史，当前这一问必须补回去，否则模型答的是上一轮的问题。这是「整段替换」策略必须配的一步。

被动兜底只有一次机会：

```python
# lib/crewai/src/crewai/flow/conversational_mixin.py:1508-1524（节选）
        try:
            return llm.call(messages=messages, **kwargs)
        except Exception as exc:
            if not compact or not is_context_length_exceeded(exc):
                raise
            with call_stream_override(llm, False):
                _summarize_context_before_llm_call(
                    llm=llm,
                    messages=messages,
                    callbacks=[],
                    printer=Printer(),
                    verbose=False,
                    allow_single_user_compaction=True,
                )
            if current_user_message:
                messages.append({"role": "user", "content": current_user_message})
            return llm.call(messages=messages, **kwargs)
```

压一次、重试一次，第二次还失败就抛出。这和 agent 路径的「预检 + 被动」双层结构不同，Flow 是先试后压，agent 是先压后试。两者都只有一次压缩机会。

## 七、哪些地方看起来能省，其实不能

这一节是本文的实际结论。每一条都给出「省下去会坏在哪」。

### 7.1 删掉 Observation

Observation 是 assistant 消息的一部分（`agent_utils.py:916`）。删掉它等于删掉模型上一轮的整段输出，包括它的 Thought 与 Action。模型看不到自己做过什么，只能重新决定，于是要么重复调用同一个工具（4 次后被警告，5 次后被 `REPEATED_CALL` 掐断），要么给出与已取回数据无关的答案。想省这部分，正确做法是让工具结果在产生时就变小（落盘），而不是事后删除。

### 7.2 把 `respect_context_window` 关掉

关掉之后，两条路都不压缩，`handle_context_length` 直接 `SystemExit`（`agent_utils.py:1045-1047`）。在超窗时这不是省钱，是把「多花一次摘要请求」换成「整轮失败」。只有在「我确信输入永远不会超窗」时才该关，此时它省的是每轮一次本地 token 计数，不是请求。

### 7.3 调低有效窗口

`CONTEXT_WINDOW_USAGE_RATIO` 是模块常量（`context_window.py:39`），没有配置项。唯一的旋钮是 `context_window_size` 字段，而它也会被乘 0.85（278-279 行）。把 `context_window_size` 设得比真实窗口小，会让压缩更早触发，历史被摘要得更频繁。摘要是有损的：`en.json:26` 要求模型输出五段，实际输出质量取决于模型，细节（具体数值、URL、代码片段）靠「Context to Preserve」一节兜底。频繁摘要的累积损失是真实风险。

### 7.4 把 `result_as_answer` 的工具也落盘

`agent_executor.py:325-326` 专门为这类工具放行。如果为了省 token 把这条例外去掉，最终答案会变成一句「结果存放在临时文件 xxx」。这个工具的存在意义就是结果即答案，落盘等于把答案换成指针。

### 7.5 关掉 `use_better_compaction`

关掉之后大结果原样进上下文（328-329 行）。表面上少了一次文件写入和一次预览构造，实际是把「可回读的大文本」换成「永久留在上下文里的大文本」。落盘机制的全部价值在于后续轮次不必重发那几十 k token。

### 7.6 以为工具缓存能省 token

5.3 节已说明：命中缓存后结果照样进 messages。它省的是执行成本。把它当成 token 优化的手段会得到错误的成本模型。

### 7.7 把 `max_iter` 调得很小

触顶之后仍有一次强制收尾调用，带完整历史（`agent_utils.py:421-432`）。`max_iter=3` 不是「最多 3 次调用」，是「3 次正常 + 1 次收尾」。而且收尾时历史里已经堆了 3 轮的产物，这一次通常是最贵的一次。真正的节省来自减少无效轮（重复调用检测、清晰的工具描述），而不是硬砍轮数。

### 7.8 只保留最近 N 轮

crewAI 没提供这个开关，不是遗漏。agent 的一次任务执行里，早期轮次包含任务目标、已检索的知识、已确认的中间结论；砍掉它们，模型会重新检索、重新确认。摘要至少试图保留「Current State」与「Context to Preserve」两段（`en.json:26` 的第 2、5 节），朴素窗口做不到。这也是为什么框架选「整段摘要」而不选「保留最近 k 条」。

### 7.9 让 agent 用 reader 读全文

3.4 节的坑：`line_count` 不给就整文件读。这次读回不受落盘保护（`agent_executor.py:322-323` 放行 reader 自身）。省 token 的正确用法是让它带 `line_count`，引用文本里已经算好了建议值。

## 不变量与坑

按「如果破坏会发生什么」排序。

1. **压缩会把历史替换成一条消息，不保留最近轮次。** `context_window.py:326-328` 的 `messages.clear(); messages.extend(system); messages.append(summary)`。任何依赖「早期消息仍在数组里」的下游逻辑（例如按索引取第 n 条、按条数统计）在压缩后会失效。`flow/conversational_mixin.py:971` 的注释提到「A count heuristic breaks when handlers trim history mid-turn」，说明这条已被踩过。

2. **单条 user 消息不压缩，除非调用方显式允许。** `agent_utils.py:599-604`。agent 路径下「一个巨大的 user prompt」是压缩机制的盲区，只能靠上游 400 暴露。

3. **压缩失败会被吞掉，继续发请求。** `agent_utils.py:705-711`。预检失败不等于请求失败，所以日志里出现 `logger.debug` 之后仍然可能看到 400。

4. **落盘的五个例外必须与工具语义一致。** `agent_executor.py:318-332`。给一个「结果即答案」的工具去掉 `result_as_answer`，或者把它标上却期望落盘，两种都会产生错误行为。

5. **reader 默认整文件读。** `deferred_tool_result_reader.py:71-72`。这是这套机制里唯一的「默认值方向错了」的地方：默认值让它退化成不做裁剪。

6. **artifact 在运行结束时删除。** `agent_executor.py:3168`、412-414 行文案。跨任务的引用会指向不存在的文件，agent 会收到第 63-66 行的错误文本。

7. **cache 断点只能打在 system 与首条 user 上。** `agent_executor.py:545-561`。打在 assistant 或 tool 消息上没有意义：`anthropic/completion.py:930-935` 明确忽略非 user 的标记，因为 tool_result 展开后没有稳定的打标位置。

8. **断点标记必须 copy 后擦除。** `llm.py:776-789`。原地 pop 会让执行器的消息缓冲永久失去标记，后续轮次不再命中缓存，而且不会有任何报错。

9. **工具缓存的键是字符串拼接。** `cache_handler.py:44`、`60`。键冲突不会报错，只会返回别的调用的结果。缓存默认关闭（需要 `cache=True` 或显式 `cache_handler`，`core.py:710-720`），这降低了风险，但一旦打开就没有 TTL 与容量上限。

10. **`max_iter` 触顶后还有一次完整请求。** `agent_utils.py:421-432`。按调用次数做预算时必须把这一次算进去。

11. **周期性重注入工具清单是设计行为。** `tool_usage.py:767-777`。把 `_remember_format_after_usages` 当 bug「修掉」会让小模型丢失格式，输出解析失败率上升，重试反而更贵。

12. **crew 级 planning 的输入摘要里任务描述出现两次。** `planning_handler.py:158-159`。这不是注释错误，是真实的重复支出；想省就得改这段 f-string，而不是调参数。

13. **前序任务输出全量拼接。** `formatter.py:26`。任务数多时上下文按 O(n²) 增长，且没有框架级上限。

14. **`conversation_history` 拼接没有条数或长度上限。** `task.py:1241-1249`。`inputs["crew_chat_messages"]` 有多少条就拼多少条。

15. **`read_file` 没有截断，且二进制走 base64。** `read_file_tool.py:78-82`。base64 会让体积膨胀约 4/3，且这段文本会原样进上下文。这是「工具返回大结果」的第二条路径，它不会经过落盘阈值判定（阈值判定只看结果大小，base64 结果若够大仍会被落盘，但读回的 base64 无法按行切分使用）。

16. **`max_rpm` 与 `max_execution_time` 不是 token 预算。** `rpm_controller.py:38-58`、`core.py:1223-1239`。它们约束的是「请求分布」与「墙上时钟」，不做任何体积判断。

## 省 token 手段 vs 代价

| 手段 | 源码位置 | 省什么 | 代价 |
| --- | --- | --- | --- |
| 有效窗口取 85% | `context_window.py:39`、`278-283` | 给输出与工具 schema 留余量，避免 400 | 可用输入少 15%，长任务更早触发摘要 |
| 请求前预检溢出 | `agent_utils.py:754-764` | 避免「请求发出去才失败」的一整轮浪费 | 每次调用多一次本地 token 计数 |
| 整段摘要替换历史 | `context_window.py:299-328` | 后续轮次不再重发全历史 | 有损；摘要本身要发 N 次请求；细节靠「Context to Preserve」兜底 |
| 摘要分块 + 并发 4 | `context_window.py:331-359` | 让「一次压不完的历史」也能压 | 块之间互相看不见，可能重复叙述 |
| 按 75% 预算切单条消息 | `context_window.py:421-422` | 避免单条超大消息把压缩卡死 | 按字符切，可能切断 JSON 或代码块 |
| 工具结果落盘（阈值 25%） | `base_llm.py:484-504`、`agent_executor.py:315-425` | 后续轮次只带 10 行预览 + 引用 | 多一次工具调用去读；读回默认可能整文件；artifact 随运行销毁 |
| 读回按窗口 5% 建议行数 | `agent_executor.py:377-399`、`tool_result_artifacts.py:13` | 每次读回只占窗口 1/20 | 大文件需要多次读，轮数上升 |
| native tool calling 替代 ReAct 说明 | `prompts.py:100-104`、`en.json:12` 与 `15` | 省掉整段 ReAct 格式文本 | 工具 schema 改由 API 携带，仍计入输入（`llm.py:852-859`） |
| 日期块与 skill 块放尾部 | `prompts.py:143-209` | 保住稳定前缀的缓存命中 | 尾部内容变化时尾部不命中 |
| cache 断点打在 system + 首条 user | `agent_executor.py:545-561`、`anthropic/completion.py:1076-1086` | 命中 Anthropic 前缀缓存，输入按折扣计费 | 只有 Anthropic 显式生效；换任务即失效 |
| skill 目录只放名字，全文按需加载 | `prompts.py:165-209` | 每次请求不带 skill 全文 | 多一次 loader 调用 |
| 附件只列名字 | `task.py:1095-1115` | 避免把文件内容复制进 prompt | 模型要多调一次 `read_file` |
| `max_iter` 限制轮数 | `agent_executor.py:227`、`2526-2538` | 给二次增长设上界 | 触顶后仍有 1 次完整收尾请求 |
| 重复调用检测（5 次） | `agent_utils.py:2043`、`2046-2118` | 砍掉原地打转的轮次 | 误判风险：参数与结果全同才算；不同参数的不算 |
| `max_usage_count` | `base_tool.py:211-215`、`tool_usage.py:791-808` | 限制单个工具的调用次数 | 触顶后工具直接不可用，任务可能完不成 |
| `max_parsing_attempts`（3/2） | `tool_usage.py:109-135` | 限制解析失败的重试 | 放弃调用后模型可能改用更差的办法 |
| `result_as_answer=True` | `base_tool.py:207-210`、`agent_utils.py:919-924` | 免掉后续轮次 | 结果不进落盘判定，大结果照样占满上下文 |
| 工具结果缓存 | `cache_handler.py:23-60`、`tools_handler.py:39-52` | 省工具执行与外部 API 费用 | 不省 token；无 TTL/容量上限；键为字符串拼接 |
| `max_rpm` | `rpm_controller.py:38-64` | 不省 token，只平滑请求 | 触顶 sleep 60 秒，可能撞 `max_execution_time` |
| `max_execution_time` | `core.py:1208-1252` | 止住后续轮次 | 已发出的请求不退费；线程无法真正中断 |
| `respect_context_window=False` | `core.py:400-403`、`agent_utils.py:1045-1047` | 省掉预检计数与摘要请求 | 超窗直接 `SystemExit` |
| `use_better_compaction=False` | `core.py:404-407`、`agent_executor.py:328-329` | 省掉文件写入与预览构造 | 大结果永久留在上下文 |
| Flow 压缩后补回当前问 | `conversational_mixin.py:1506-1507` | 让「整段替换」仍能答当前问题 | 多一条消息 |
| `keep_across_turns=False` | `base_tool.py:215`、`agent_executor.py:363-364` | 后续轮次连预览都不给 | 模型必须再读一次才能引用内容 |

## 自检问题

### 1. 一次 `Agent` 任务执行中，哪部分输入是「每轮都不变的前缀」，哪部分是「每轮都会重发的尾巴」？

<details><summary>答案</summary>

前缀是 `_setup_messages` 建立的两条：带断点的 system 消息与带断点的首条 user 消息（`agent_executor.py:541-563`）。首条 user 的内容就是 `_prepare_task_execution` 拼出来的 `task_prompt`（`core.py:826-852`），在一个任务里构造一次、全程复用。

尾巴是之后追加的每一条：ReAct 下是 assistant 文本（含 `\nObservation: ...`，`agent_utils.py:916`）加一条 `post_tool_reasoning` 的 user 消息（`agent_executor.py:2005-2010`）；native 下是 tool 消息（`agent_executor.py:2135-2141`）。

所以第 n 轮输入 = 固定前缀 + 前 n-1 轮全部产物。总输入成本与轮数是二次关系。
</details>

### 2. crewAI 压缩历史时，是否会保留最近几轮对话？

<details><summary>答案</summary>

不会。`summarize_messages` 只保留 system 消息，其余全部换成一条 `<summary>` 消息：

`context_window.py:326-328` 的 `messages.clear(); messages.extend(system_messages); messages.append(summary_message)`。

没有「保留最近 k 条」的参数，也没有按条数淘汰的逻辑。整个仓库里与「保留」有关的唯一机制是 `collect_user_message_files`（`context_window.py:316`）把用户附件挂回摘要消息，那是文件引用而不是消息历史。
</details>

### 3. 一个工具返回 30k token 的文本，会被落盘吗？

<details><summary>答案</summary>

取决于模型窗口与工具标记。判定式是 `tool_result_tokens > get_context_window_size() * 0.25`（`base_llm.py:500-504`），而 `get_context_window_size()` 已经是原始窗口的 85%（`context_window.py:278-283`）。对 200k 窗口的模型，阈值约 42.5k，30k 不落盘；对 128k 窗口的模型，阈值约 27.2k，30k 落盘。

另外四种情况不落盘，即使超过阈值：结果是 `tool_failure`（`agent_executor.py:318-319`）、工具是 `DeferredToolResultReader`（322-323）、工具 `result_as_answer=True`（325-326）、`use_better_compaction=False`（328-329）。计数抛异常也放行（337-338）。
</details>

### 4. prompt cache 在哪个 provider 上真正生效？断点打在哪两条消息上？

<details><summary>答案</summary>

只有 Anthropic 显式生效：`anthropic/completion.py:1076-1086` 把带断点的 system 转成带 `cache_control: {"type": "ephemeral"}` 的 content block；1051-1074 行按内容匹配给对应的 user 消息打标。OpenAI 与 Gemini 是隐式缓存，标记在 `llm.py:783-786` 与 `base_llm.py:1172` 被剥掉，只能从响应的 `cached_prompt_tokens` 看命中量。

断点两条：system 消息与首条 user 消息，都在 `agent_executor.py:545-552`（`SystemPromptResult` 分支）或 `551`（`StandardPromptResult` 分支，此时只有一条）。Anthropic 允许多达 4 个断点，crewAI 只用了 2 个。
</details>

### 5. `max_iter=25` 在最坏情况下会发多少次 LLM 请求？

<details><summary>答案</summary>

25 次正常轮次的调用，加 1 次强制收尾调用（`agent_utils.py:388-442`，由 `agent_executor.py:2526-2538` 路由到 `force_final_answer`）。收尾那次带完整历史，并且可能因为返回空内容再重试一次（`_call_llm_retrying_empty`，`agent_utils.py:559-576` 是 async 版，sync 版逻辑相同）。

还要加上压缩触发时的摘要请求：每次压缩会按块数发 N 次（`context_window.py:331-359`，并发 4 不减少总数）。
</details>

### 6. 工具结果缓存能减少 input token 吗？为什么？

<details><summary>答案</summary>

不能。命中缓存只是跳过了工具执行，结果仍然被构造进 tool 消息或 assistant 文本发给模型：`agent_executor.py:2348-2352` 把 `cached_result` 赋给 `result`，之后 2135-2141（native）或 `agent_utils.py:916`（ReAct）照常写入消息数组。

它节约的是工具执行成本、外部 API 费用和延迟。真正减少 input token 的是落盘机制（第三节），那才改变「进入消息的内容」。
</details>

### 7. 为什么 `respect_context_window` 在 `Agent` 和 `AgentExecutor` 上的默认值相反？

<details><summary>答案</summary>

`Agent` 上是 `True`（`core.py:400-403`），`AgentExecutor` 上是 `False`（`agent_executor.py:236`）。

`Agent` 构造执行器时会显式传入自己的值：`executor.respect_context_window = self.respect_context_window`（`core.py:1917`，构造参数版在 `core.py:1935`）。所以那个 `False` 只对「绕过 `Agent` 直接实例化 `AgentExecutor`」的路径生效，是给内部/测试路径留的保守默认。

读源码时先看到 236 行会得出相反结论，这是这份代码里最容易误读的默认值。
</details>
