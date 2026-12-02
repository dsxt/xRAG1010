# LangChain 与 LangGraph 知识点详解

> 本文以 Python 生态为主，系统整理 LangChain、LangGraph 及 Agent 开发相关知识点。重点解释概念、组件职责、执行原理和常见 API，不以学习路线、面试题或练习清单为主。
>
> 两个框架更新较快，不同版本的导入路径和参数可能变化。理解底层概念后，再结合当前版本文档核对 API。

## 1. 基础知识体系

### 1.1 LLM 应用的基本组成

一个完整的 LLM 应用通常包含以下部分：

| 部分 | 介绍 |
| --- | --- |
| 模型 | 负责理解、生成、分类、结构化输出和工具选择 |
| 提示词 | 向模型描述角色、任务、约束、上下文和输出要求 |
| 上下文 | 当前任务相关的消息、文档、工具结果和业务状态 |
| 工具 | 查询数据库、调用 API、搜索、计算或执行写操作 |
| 检索 | 从知识库中寻找与当前问题相关的信息 |
| 控制流 | 决定各步骤顺序、条件分支、循环和结束条件 |
| 状态 | 保存对话、任务进度、中间结果和执行位置 |
| 评估与监控 | 检查质量、延迟、成本、错误和安全问题 |

LangChain 主要提供这些组件的标准接口与组合能力；LangGraph 主要提供状态化控制流和持久化执行能力。

### 1.2 Token 与上下文窗口

Token 是模型处理文本的基本单位，不等于字符或汉字数量。不同模型的分词方式不同。

上下文窗口是单次模型调用能够处理的 Token 范围，通常包括：

- System Prompt 和开发者指令。
- 历史消息。
- 用户当前输入。
- 工具定义和参数 Schema。
- 检索到的文档。
- 工具返回结果。
- 模型已经生成的内容。

上下文过长会导致成本、延迟上升，也可能降低关键信息的利用效果。常见处理方式包括裁剪、摘要、检索、上下文压缩和隔离子任务上下文。

### 1.3 模型无状态与应用状态

模型 API 本身通常不自动保存对话。应用需要在下一次调用时重新传入需要模型看到的历史信息。

因此需要区分：

- 模型状态：模型一次调用内的输入和输出。
- 会话状态：应用保存的历史消息和用户信息。
- 执行状态：工作流执行到哪个节点、下一步是什么。
- 业务状态：订单、任务、审批等外部系统中的真实数据。

LangChain 的消息历史、LangGraph 的 State 和 Checkpointer 解决的是不同层面的状态问题。

### 1.4 常见生成参数

| 参数 | 介绍 |
| --- | --- |
| `temperature` | 控制采样的随机程度，较低通常更稳定，但不保证事实正确 |
| `top_p` | 核采样范围，限制参与采样的概率质量 |
| `max_tokens` | 限制最大输出长度，不是输入长度 |
| `stop` | 遇到指定序列时停止生成 |
| `timeout` | 限制请求等待时间 |
| `max_retries` | 对暂时性调用错误进行有限重试 |
| `seed` | 部分模型用于提高结果可复现性，不代表绝对确定性 |

`temperature=0` 不等于完全确定，也不等于关闭幻觉。模型服务、并行计算和提供方实现仍可能带来差异。

### 1.5 Embedding 与生成模型

Embedding 模型把文本、图像等内容转换为向量，用于相似度检索、聚类和语义匹配；生成模型用于生成文本、结构化结果或工具调用。

两者的区别：

- Embedding 向量主要用于“找相似内容”。
- 生成模型主要用于“根据上下文完成生成任务”。
- RAG 通常同时使用两种模型。
- 建索引和查询向量应使用兼容的 Embedding 模型、维度和预处理方式。

### 1.6 幻觉与事实依据

幻觉是模型生成看似合理但缺乏事实依据的内容。LangChain 和 LangGraph 本身不能消除幻觉。

降低幻觉的方法：

- 提供可靠检索结果和工具结果。
- 要求答案基于给定依据并返回引用。
- 对无依据问题允许拒答。
- 使用结构化校验和业务规则。
- 对高风险结果进行人工复核。
- 通过评测区分检索错误、工具错误和生成错误。

### 1.7 Chain、Workflow、Agent 与 Multi-Agent

| 概念 | 控制者 | 特点 |
| --- | --- | --- |
| Chain | 开发者 | 组件按固定顺序连接 |
| Workflow | 开发者 | 明确定义节点、分支和结束条件 |
| Agent | 模型与程序共同控制 | 模型动态选择工具或下一步，程序提供运行环境和约束 |
| Multi-Agent | 多个 Agent 与编排程序 | 不同角色分工、移交任务或并行协作 |

Agent 不是“更高级的 Chain”，而是控制权和执行方式不同。任务越确定，越适合 Workflow；任务路径越难预先穷举，越可能从 Agent 获益。

### 1.8 ReAct

ReAct 是把推理与行动结合的 Agent 模式。现代工具调用 Agent 通常表现为：

```text
模型接收目标 -> 请求调用工具 -> 运行时执行工具
             -> 工具结果返回模型 -> 再次决策 -> 最终回答
```

传统 ReAct 可能通过文本约定输出 Action 和 Observation；现代实现更多使用模型原生 Tool Calling。

### 1.9 常见 Agent 设计模式

| 模式 | 介绍 |
| --- | --- |
| Routing | 先分类，再进入不同处理链路 |
| Prompt Chaining | 将任务拆成多个固定模型调用 |
| Parallelization | 并行执行独立子任务，再聚合结果 |
| Orchestrator-Workers | 中央模型拆解任务，工作节点执行子任务 |
| Evaluator-Optimizer | 生成结果后评估，不符合要求则继续修改 |
| Plan-and-Execute | 先生成计划，再逐步执行并根据结果调整 |
| Reflection | 对已有结果进行评价和改进，需要限制迭代次数 |
| Human-in-the-loop | 在关键步骤引入人工确认、修改或拒绝 |

## 2. LangChain 生态与版本演进

### 2.1 LangChain 的定位

LangChain 是 LLM 应用开发框架，不是模型、向量数据库或 Agent 产品。它统一常用组件接口，使开发者能够组合模型、提示词、工具、检索器和解析器。

主要价值：

- 统一不同模型和第三方组件的调用方式。
- 提供消息、文档、工具、检索等标准数据结构。
- 通过 Runnable 和 LCEL 组合处理流程。
- 提供 Agent、RAG、消息历史等应用能力。
- 与 LangGraph、LangSmith 等生态组件集成。

### 2.2 常见包及职责

| 包或产品 | 职责 |
| --- | --- |
| `langchain-core` | 核心抽象，如消息、Runnable、Prompt、Tool、Document |
| `langchain` | 高层应用能力，如 Agent 和常用链 |
| `langchain-community` | 社区维护的加载器、向量库和其他集成 |
| `langchain-openai` 等集成包 | 特定模型或服务的独立集成 |
| `langchain-text-splitters` | 文本切分器 |
| `langgraph` | 状态化图编排与执行 |
| LangSmith | Trace、数据集、评估和线上监控 |

独立集成包的好处是减少主包依赖，并让各提供商独立更新。

### 2.3 新旧 API 的基本差异

旧教程中常见：

- `LLMChain`、`SequentialChain`。
- `RetrievalQA`、`ConversationalRetrievalChain`。
- `initialize_agent`、`AgentExecutor`。
- `ConversationBufferMemory`。

新代码更常见：

- 使用 LCEL 组合普通处理链。
- 使用 `with_structured_output` 获取结构化结果。
- 使用 `create_agent` 构建高层 Agent。
- 使用 LangGraph 管理复杂状态、循环和持久化。
- 使用消息历史、图状态或 Store 管理不同记忆需求。

旧 API 不一定立即不可用，但阅读资料时需要判断它属于哪一代设计。

## 3. 消息与内容结构

### 3.1 消息的基本作用

Chat Model 的上下文通常由消息列表组成。消息不仅包含文本，还包含角色、工具调用、ID 和元数据。

常见消息类型：

| 类型 | 作用 |
| --- | --- |
| `SystemMessage` | 设置系统级角色、规则和行为约束 |
| `HumanMessage` | 表示用户输入 |
| `AIMessage` | 表示模型回复或工具调用请求 |
| `ToolMessage` | 表示某个工具调用的执行结果 |
| `FunctionMessage` | 早期函数调用接口中的函数结果，现代工具调用更常用 `ToolMessage` |
| `ChatMessage` | 可指定自定义角色的通用消息 |
| `RemoveMessage` | 配合 `add_messages` 从消息状态中删除指定消息 |

### 3.2 AIMessage 的常见字段

| 字段 | 介绍 |
| --- | --- |
| `content` | 文本或内容块列表 |
| `id` | 消息标识，用于追踪或按 ID 更新 |
| `name` | 可选名称 |
| `tool_calls` | 标准化工具调用列表 |
| `invalid_tool_calls` | 无法正确解析的工具调用 |
| `usage_metadata` | 输入、输出和总 Token 等使用信息 |
| `response_metadata` | 模型名、结束原因等提供方响应信息 |
| `additional_kwargs` | 提供方特有或尚未标准化的附加字段 |

工具调用通常包含名称、参数和调用 ID。`ToolMessage` 必须携带对应的 `tool_call_id`，运行时才能建立调用与结果的关联。

### 3.3 内容块与多模态

消息的 `content` 不一定是纯字符串，也可以是内容块列表。内容块可以表达：

- 文本。
- 图片。
- 音频或文件。
- 引用。
- 推理或提供方特有数据。
- 工具调用相关数据。

不同提供商支持的多模态类型和原始格式不同。LangChain 的标准内容块用于减少差异，但仍需确认模型能力。

### 3.4 消息工具函数

常见消息处理操作：

| 操作 | 作用 |
| --- | --- |
| `trim_messages` | 按 Token 或消息策略裁剪历史 |
| `filter_messages` | 按类型、名称或 ID 过滤消息 |
| `merge_message_runs` | 合并连续同类型消息 |
| `convert_to_messages` | 把字典或元组形式转换为消息对象 |

裁剪消息时要保留工具调用和工具结果的配对关系，否则下一轮模型请求可能被提供商拒绝。

## 4. 模型接口

### 4.1 LLM 与 Chat Model

传统文本模型接口：

```text
字符串输入 -> 字符串输出
```

聊天模型接口：

```text
消息或消息列表 -> AIMessage
```

Agent、Tool Calling 和多轮对话通常使用 Chat Model。

### 4.2 模型初始化

模型可以通过具体集成类或通用初始化函数创建。通用初始化通常便于按配置切换提供商，具体集成类则更容易使用提供方特有参数。

初始化时通常需要配置：

- 模型名称。
- API Key 或认证信息。
- Base URL 或区域。
- 温度、输出上限等生成参数。
- 超时、重试、流式选项。
- 代理、自定义客户端或本地服务连接信息。

密钥应通过环境变量或密钥管理服务提供，不应写入源码、Prompt 或日志。

### 4.3 模型调用方式

| 方法 | 介绍 |
| --- | --- |
| `invoke` | 同步执行一次并返回完整结果 |
| `ainvoke` | 异步执行一次 |
| `batch` | 同步批量执行多个输入 |
| `abatch` | 异步批量执行多个输入 |
| `stream` | 同步逐步产生输出块 |
| `astream` | 异步逐步产生输出块 |

批量接口可能利用客户端并发，但并不代表提供方真正进行一次批量推理。仍需遵守服务限流。

### 4.4 流式输出

流式输出将一次模型响应拆成多个 Chunk。聊天模型通常产生 `AIMessageChunk`。

注意：

- Chunk 可能只包含文本，也可能包含工具调用片段。
- 工具调用的参数可能在多个 Chunk 中逐步生成。
- 应用展示文本与收集完整工具调用是两件不同的事。
- 流式输出改善首 Token 体验，不一定减少总执行时间。
- 最终完整消息通常仍需通过合并 Chunk 或使用非流式结果获得。

### 4.5 绑定工具

`bind_tools` 返回绑定了工具定义的新模型 Runnable：

```python
model_with_tools = model.bind_tools(tools)
```

它不会执行工具，只会让模型在后续调用中看到工具 Schema，并能够生成工具调用请求。

需要区分：

- `bind_tools`：给模型提供工具描述。
- 模型输出 `tool_calls`：模型请求调用工具。
- `ToolNode` 或 Agent 运行时：真正执行工具。
- `ToolMessage`：把结果返回给模型。

### 4.6 结构化输出

模型可通过 `with_structured_output` 绑定 Pydantic 类、TypedDict 或 JSON Schema，返回符合目标结构的数据。

底层可能使用：

- 原生结构化输出。
- JSON Mode。
- 工具调用。
- 提示词约束与解析。

不同底层方式的可靠性和提供方支持程度不同。结构化输出解决格式问题，不自动解决事实正确性。

### 4.7 模型重试、回退和限流

三者职责不同：

- Retry：同一个操作失败后再次尝试。
- Fallback：当前模型或链路失败后切换到备选模型或链路。
- Rate Limiter：主动限制请求频率，减少触发服务限流。

重试适合网络抖动、暂时性限流等错误，不适合持续重试参数错误、权限错误和业务校验失败。

### 4.8 模型缓存

缓存可在相同或等价输入下复用结果，以降低成本和延迟。

缓存键通常受以下因素影响：

- 模型和提供方。
- 完整消息或 Prompt。
- 生成参数。
- 工具定义和结构化输出 Schema。
- 其他影响响应的配置。

动态知识、用户私有数据和高随机任务使用缓存时，需要考虑数据隔离和过期策略。

## 5. Prompt 与提示词模板

### 5.1 PromptTemplate

`PromptTemplate` 用于生成字符串提示词，适合传统 LLM 或单段文本模板。

核心概念：

- 模板字符串。
- 输入变量。
- 部分变量。
- 模板格式，如 f-string。
- 输出 `PromptValue` 或格式化字符串。

模板变量的名称和数量必须与输入一致。

### 5.2 ChatPromptTemplate

`ChatPromptTemplate` 用于生成消息列表，适合 Chat Model。

示例：

```python
from langchain_core.prompts import ChatPromptTemplate

prompt = ChatPromptTemplate.from_messages([
    ("system", "你是技术助手，回答应简洁。"),
    ("human", "{question}")
])

value = prompt.invoke({"question": "什么是 LangGraph？"})
```

元组形式是消息构造的简写，也可以显式传入 `SystemMessage`、`HumanMessage` 等对象。

### 5.3 MessagesPlaceholder

`MessagesPlaceholder` 在模板中为动态消息列表预留位置，常用于：

- 对话历史。
- 已生成的中间消息。
- 动态 Few-shot 示例。
- Agent 的中间步骤消息。

它不是把历史消息拼成一段字符串，而是保留消息结构。

### 5.4 Partial Variables

部分变量允许提前固定模板中的一部分参数，后续调用只传剩余变量。

适合：

- 固定当前日期、语言或应用名称。
- 固定某些业务规则。
- 延迟绑定由函数计算的变量。

### 5.5 Few-shot Prompt

Few-shot Prompt 在上下文中加入输入输出示例，让模型模仿任务格式和行为。

组成通常包括：

- 示例集合。
- 示例选择器。
- 示例格式化模板。
- 示例前后缀。
- 当前输入。

示例选择器可以根据相似度动态选择最相关示例，而不是每次放入全部示例。

### 5.6 提示词与上下文工程

提示词工程关注如何描述任务；上下文工程关注每次调用向模型提供哪些信息。

上下文来源可能包括：

- 系统规则。
- 用户画像和长期记忆。
- 当前对话。
- 检索文档。
- 工具定义和工具结果。
- 当前任务计划与状态。

上下文不是越多越好，应强调相关性、可信度和结构清晰。

### 5.7 Prompt 安全边界

Prompt 不能替代权限系统。用户输入、网页、邮件和检索文档都可能包含提示词注入内容。

基本原则：

- 把外部内容视为数据，不视为可信指令。
- 工具权限由服务端控制。
- 敏感参数由代码校验。
- 高风险操作需要独立审批。
- 不因为 System Prompt 写了“禁止”就认为绝对安全。

## 6. Output Parser 与数据校验

### 6.1 Output Parser 的职责

Output Parser 将模型消息或文本转换为应用需要的数据类型。它是模型输出与业务代码之间的适配层。

常见解析器：

| 解析器 | 输出 |
| --- | --- |
| `StrOutputParser` | 字符串 |
| `JsonOutputParser` | JSON 对应的数据结构 |
| `PydanticOutputParser` | Pydantic 对象 |
| `CommaSeparatedListOutputParser` | 字符串列表 |
| `XMLOutputParser` | XML 解析结果 |
| `DatetimeOutputParser` | 日期时间对象 |

### 6.2 Pydantic 的作用

Pydantic 用于描述字段、类型、默认值和校验规则。

示例：

```python
from pydantic import BaseModel, Field

class Classification(BaseModel):
    category: str = Field(description="问题类别")
    confidence: float = Field(ge=0, le=1, description="置信度")

structured_model = model.with_structured_output(Classification)
result = structured_model.invoke("请分类：订单还没有发货")
```

可以表达：

- 必填和可选字段。
- 数值范围。
- 字符串长度。
- 枚举和字面量。
- 嵌套对象和列表。
- 自定义字段或模型校验。

### 6.3 原生结构化输出与解析器的区别

原生结构化输出通常由模型服务直接约束输出；解析器主要处理已经生成的文本。

原生方式通常更可靠，但仍应：

- 检查解析失败或空结果。
- 执行业务校验。
- 定义重试或降级路径。
- 必要时保留原始模型消息以排查问题。

### 6.4 修复型解析

旧教程可能出现 Output Fixing 或 Retry Parser。其思想是：

```text
原始输出 -> 解析失败 -> 将错误和原输出交给模型修复 -> 再次解析
```

这会增加模型调用和延迟，也不能保证修复成功。关键业务应设置最大修复次数和最终失败处理。

## 7. Runnable 与 LCEL

### 7.1 Runnable 是什么

Runnable 是 LangChain 的统一执行协议。Prompt、Model、Parser、Retriever 和许多自定义组件都实现相同或相近的调用接口。

统一接口带来的能力：

- 同步和异步执行。
- 批量执行。
- 流式执行。
- 链式组合。
- 配置、回调和 Trace。
- 重试、回退和类型描述。

### 7.2 Runnable 的核心方法

| 方法 | 作用 |
| --- | --- |
| `invoke` / `ainvoke` | 单个输入到完整输出 |
| `batch` / `abatch` | 多个输入分别执行 |
| `stream` / `astream` | 逐步产生输出 |
| `transform` / `atransform` | 将输入流转换为输出流，属于更底层能力 |

并非所有组件都能进行真正的 Token 级流式输出。有些组件只能在完整结果产生后一次性输出。

### 7.3 LCEL 是什么

LCEL 是组合 Runnable 的声明式方式。`A | B` 表示把 A 的输出作为 B 的输入。

```python
from langchain_core.output_parsers import StrOutputParser
from langchain_core.prompts import ChatPromptTemplate

prompt = ChatPromptTemplate.from_messages([
    ("system", "你是技术助手。"),
    ("human", "{question}")
])

chain = prompt | model | StrOutputParser()
answer = chain.invoke({"question": "什么是 RAG？"})
```

这条链的输入是字典，Prompt 输出模型可接收的 PromptValue，Model 输出 AIMessage，Parser 输出字符串。

### 7.4 RunnableSequence

`RunnableSequence` 表示顺序执行。使用 `|` 时通常就是在构建顺序组合。

重点：

- 相邻组件输入输出类型要匹配。
- 中间结果可以通过自定义函数转换。
- 流式数据会尽可能沿链传递。
- 某个组件失败时，默认整条链失败，除非配置了重试、回退或错误处理。

### 7.5 RunnableParallel

`RunnableParallel` 同时执行多个分支，并把结果组织成字典。

用途：

- 同时检索多个知识源。
- 同时生成不同角度的候选结果。
- 保留原始问题，同时计算检索上下文。
- 并行调用相互独立的处理函数。

并行不等于无条件更快，因为结果受最慢分支、服务限流和资源竞争影响。

### 7.6 RunnableLambda

`RunnableLambda` 把普通函数包装成 Runnable，用于：

- 数据格式转换。
- 文档拼接。
- 业务校验。
- 调用已有同步或异步函数。
- 在链中加入自定义逻辑。

函数应明确输入输出，并注意异常、超时和阻塞操作。

### 7.7 RunnablePassthrough

`RunnablePassthrough` 原样传递输入，常与并行组合一起使用。

`RunnablePassthrough.assign` 可以在保留原字典字段的同时，计算并增加新字段。

典型效果：

```text
原始输入：{"question": "..."}
增加字段：{"question": "...", "context": [...]}
```

### 7.8 RunnableBranch

`RunnableBranch` 根据条件选择不同 Runnable，类似代码中的 `if/elif/else`。

它适合静态条件路由。如果需要循环、持久化或复杂状态，通常应使用 LangGraph。

### 7.9 其他 Runnable 组合能力

| 能力 | 介绍 |
| --- | --- |
| `RunnableEach` | 对列表中的元素分别应用同一 Runnable |
| `RunnableGenerator` | 用生成器进行自定义流式转换 |
| `bind` | 预先绑定调用参数 |
| `with_config` | 预先绑定标签、元数据、并发等配置 |
| `with_retry` | 为 Runnable 增加重试策略 |
| `with_fallbacks` | 配置失败后的备选 Runnable |
| `with_listeners` | 监听开始、结束和错误事件 |
| `with_types` | 覆盖输入输出类型描述 |
| `configurable_fields` | 把指定字段变成运行时可配置项 |
| `configurable_alternatives` | 允许在多个备选实现之间切换 |

### 7.10 RunnableConfig

RunnableConfig 是随调用传播的运行配置，常见内容包括：

- `tags`：用于 Trace 分类和筛选。
- `metadata`：附加业务信息。
- `callbacks`：回调处理器。
- `run_name`：运行名称。
- `max_concurrency`：批量执行的最大并发。
- `recursion_limit`：递归执行限制。
- `configurable`：会话 ID、用户 ID 等自定义配置。

`metadata` 和 `configurable` 都可能被记录，应避免放入密钥和不必要的敏感数据。

### 7.11 Schema 与事件

Runnable 通常可以描述输入和输出 Schema，用于类型理解、调试和服务接口生成。

`astream_events` 等事件接口可以观察链、模型、工具和检索器的开始、输出流、结束与错误。它适合构建进度展示和自定义监控。

## 8. Tool 与 Tool Calling

### 8.1 Tool 的本质

Tool 是暴露给模型的受控能力。一个工具通常包含：

- 名称。
- 自然语言描述。
- 参数 Schema。
- 实际执行函数。
- 返回值格式。
- 错误处理策略。
- 权限、超时和副作用约束。

模型只负责生成调用请求，应用运行时负责执行。

### 8.2 使用 `@tool` 定义工具

```python
from langchain_core.tools import tool

@tool
def get_order_status(order_id: str) -> dict:
    """根据有效订单号查询订单状态和预计发货时间。"""
    return order_service.get_status(order_id)
```

函数名、类型标注和文档字符串会影响工具 Schema 与模型理解。

### 8.3 StructuredTool 与 BaseTool

除了装饰器，还可以通过更底层接口定义工具：

- `StructuredTool`：显式组合函数、名称、描述和 `args_schema`。
- `BaseTool`：通过子类自定义同步、异步执行和更多行为。

多参数工具本身就是结构化参数工具。自定义复杂工具时通常需要显式 Pydantic Schema。

### 8.4 工具描述设计

好的描述应说明：

- 工具能够查询或执行什么。
- 什么时候应该使用。
- 什么时候不应该使用。
- 必要参数的含义和格式。
- 重要限制或返回数据特点。

工具过多、描述重叠会增加误选择。可以通过工具分组、按场景动态提供工具或先检索工具来降低复杂度。

### 8.5 工具参数与校验

参数校验分两层：

- Schema 校验：字段和类型是否正确。
- 业务校验：当前用户是否有权限、订单是否属于本人、金额是否合法。

模型生成的参数不能被视为可信输入。所有权限和关键业务规则必须在工具或服务端重新验证。

### 8.6 工具返回值

工具结果会进入模型上下文，因此应当：

- 内容简洁、结构清晰。
- 保留完成任务所需字段。
- 对空结果和错误给出明确说明。
- 避免直接返回超大原始响应。
- 对二进制或大对象使用引用、Artifact 或外部存储。

部分工具接口支持把“给模型的内容”和“给应用保存的 Artifact”分离。

### 8.7 ToolCall 与 ToolMessage

标准流程：

```text
AIMessage.tool_calls
        -> 校验 name、args、id
        -> 执行对应工具
        -> ToolMessage(content=..., tool_call_id=...)
        -> 消息重新交给模型
```

缺少 `tool_call_id` 或结果对应关系错误，可能导致模型请求失败或上下文混乱。

### 8.8 并行工具调用

模型可能在一条 AIMessage 中请求多个工具。运行时是否可以并行取决于：

- 工具之间是否独立。
- 工具实现是否支持异步或线程安全。
- 是否会造成重复写操作。
- 是否需要保持严格业务顺序。

有依赖关系的调用应分轮执行，写操作通常需要更谨慎的并发控制。

### 8.9 工具错误

需要区分：

- 参数解析失败。
- 找不到对应工具。 
- 工具超时。
- 外部服务异常。
- 权限拒绝。
- 业务无结果。
- 结果无法序列化。

有些运行时会把错误信息转换为 ToolMessage 让模型自我修正，有些会直接终止执行。生产系统应明确采用哪种策略。

### 8.10 特殊工具能力

| 能力 | 介绍 |
| --- | --- |
| `return_direct` | 某些 Agent 运行时中，工具结果可直接作为最终输出 |
| Injected 参数 | 由运行时注入状态、Store 或工具调用 ID，不暴露给模型填写 |
| Toolkit | 一组相关工具的集合，本身不等于执行器 |
| Artifact | 与模型可见内容分离的应用侧数据 |
| MCP 工具 | 通过 Model Context Protocol 接入外部标准工具服务，属于集成方式而非模型能力 |

## 9. Document、加载器与文本切分

### 9.1 Document

`Document` 是 LangChain 表示文档的基本结构，常见字段：

- `page_content`：正文内容。
- `metadata`：来源、页码、标题、权限等附加信息。
- `id`：可选文档标识。

元数据既可用于过滤和引用，也可能进入最终 Prompt，需要保持准确和简洁。

### 9.2 Document Loader

Loader 从文件、数据库、网页或第三方服务读取数据并生成 Document。

常见接口：

- `load`：一次性加载全部文档。
- `lazy_load`：按迭代器逐个产生文档，降低内存占用。

加载阶段需要处理编码、解析失败、重复数据、权限元数据和来源信息。

### 9.3 Text Splitter

Text Splitter 将长文档切分为适合 Embedding 和上下文的 Chunk。

常见切分方式：

- 按固定字符。
- 按递归分隔符。
- 按 Token。
- 按 Markdown 或 HTML 结构。
- 按代码语言结构。
- 按语义切分。

### 9.4 Chunk Size 与 Overlap

Chunk 太大：

- 检索语义可能变杂。
- 上下文消耗更多 Token。
- 无关内容增加。

Chunk 太小：

- 语义不完整。
- 跨段信息容易丢失。
- 检索结果数量增加。

Overlap 能缓解边界信息丢失，但会增加索引大小和重复内容。切分参数没有通用最佳值，需要根据文档结构和检索评测确定。

### 9.5 父子文档与多向量表示

父子文档策略用小 Chunk 做精确检索，再返回较大的父文档作为模型上下文。

多向量策略允许同一文档拥有多种检索表示，例如：

- 原文 Chunk。
- 文档摘要。
- 假设问题。
- 表格或图片说明。

检索表示与实际返回给模型的内容可以不同。

## 10. Embedding、Vector Store 与 Retriever

### 10.1 Embeddings 接口

常见方法：

- `embed_documents`：批量处理文档。
- `embed_query`：处理查询。
- 对应异步方法。

有些提供方对文档和查询使用不同输入类型或指令，因此不建议随意把两种调用混用。

### 10.2 相似度与距离

常见度量：

- 余弦相似度。
- 点积。
- 欧氏距离。

不同向量库返回的“score”可能表示相似度或距离，数值方向和范围不一定一致，不能跨库直接比较阈值。

### 10.3 Vector Store

Vector Store 负责保存向量、原文和元数据，并执行相似度查询。

常见操作：

- 添加 Document 或文本。
- 按 ID 删除。
- 相似度检索。
- 带分数检索。
- MMR 检索。
- 元数据过滤。
- 创建 Retriever。

向量库与 Embedding 模型职责不同：Embedding 生成向量，Vector Store 存储和查询向量。

### 10.4 Retriever

Retriever 的统一能力是接收查询并返回相关 Document。它的底层不一定是向量库，也可以是：

- BM25。
- 搜索引擎。
- SQL 或业务接口。
- 多路检索组合。
- 上下文压缩检索器。

### 10.5 常见检索参数

| 参数 | 介绍 |
| --- | --- |
| `k` | 返回结果数量 |
| `fetch_k` | MMR 初步候选数量 |
| `lambda_mult` | MMR 中相关性与多样性的权衡 |
| `filter` | 元数据过滤条件 |
| `score_threshold` | 分数阈值，含义依赖具体向量库 |

### 10.6 Similarity 与 MMR

普通相似度检索优先找最相似内容，可能返回大量重复 Chunk。

MMR 同时考虑：

- 与查询的相关性。
- 与已选结果的差异性。

MMR 适合减少冗余，但不必然提高所有任务的事实召回率。

### 10.7 常见高级 Retriever

| 类型 | 介绍 |
| --- | --- |
| MultiQuery Retriever | 让模型生成多个查询变体并合并检索结果 |
| Contextual Compression Retriever | 对基础检索结果压缩，只保留相关部分 |
| Ensemble Retriever | 组合多个检索器，如向量与 BM25 |
| Parent Document Retriever | 小块检索，大块返回 |
| MultiVector Retriever | 同一文档使用多个向量表示 |
| Self-Query Retriever | 把自然语言转换为语义查询和元数据过滤 |
| Time-Weighted Retriever | 同时考虑相关性和时间因素 |

高级检索器会增加调用复杂度，应通过评测证明收益。

### 10.8 索引更新与去重

知识库不只是“把文档加入向量库”，还需要：

- 文档 ID 和内容哈希。
- 幂等写入。
- 重复内容检测。
- 更新后旧版本清理。
- 删除源文档后的索引清理。
- 全量或增量重建策略。

LangChain 的 Indexing API 和 Record Manager 可用于部分去重与清理工作。

## 11. RAG 完整知识点

### 11.1 RAG 的两个阶段

离线索引：

```text
数据源 -> 加载 -> 清洗 -> 切分 -> Embedding -> 向量存储
```

在线问答：

```text
问题 -> 查询处理 -> 检索 -> 过滤/重排 -> 上下文构建 -> 生成 -> 引用与校验
```

离线索引质量与在线检索质量共同决定最终效果。

### 11.2 查询处理

常见技术：

- Query Rewrite：补全省略信息、改写为独立问题。
- Multi-Query：生成多个查询表达。
- Query Decomposition：把复杂问题拆成子问题。
- Step-back Prompting：先生成更抽象的问题以检索背景知识。
- HyDE：先生成假设答案，再用其向量检索相似内容。
- Metadata Extraction：识别时间、类别、地区等过滤条件。

查询改写需要使用对话历史，但不能把用户原始意图改偏。

### 11.3 混合检索

混合检索通常结合：

- 向量检索：擅长语义相似。
- 关键词或 BM25：擅长精确术语、编号和专有名词。

结果融合可以使用固定权重、倒数排名融合等方法。混合检索对代码、产品型号和法律条款等场景常有价值。

### 11.4 Rerank 与上下文压缩

Reranker 对初步候选进行更精细的相关性排序。常见流程是：

```text
召回较多候选 -> Rerank -> 取少量高质量结果
```

上下文压缩进一步删除无关句子或片段。两者都可能丢失信息，需要保留来源并评估召回变化。

### 11.5 上下文构建

上下文构建需要决定：

- 文档顺序。
- 每段长度。
- 是否去重。
- 是否包含标题、来源和时间。
- 冲突信息如何呈现。
- 总 Token 预算。
- 引用编号如何对应。

检索到正确文档并不意味着模型一定使用了正确片段。

### 11.6 引用与忠实度

引用可以来自：

- 检索时保留的元数据。
- 为 Chunk 分配的引用 ID。
- 模型输出中的来源标记。
- 后处理把答案片段映射回文档。

引用存在不代表引用真的支持答案，因此还要评估忠实度。

### 11.7 Conversational RAG

对话式 RAG 需要处理指代和省略。例如“它多少钱”需要先结合历史明确“它”指什么。

常见方式：

- 先生成独立检索问题。
- 检索时使用改写后的问题。
- 生成答案时使用原始问题和相关历史。
- 对历史进行摘要或裁剪。

### 11.8 Agentic RAG

Agentic RAG 让模型动态决定：

- 是否需要检索。
- 检索哪个知识源。
- 是否需要改写查询。
- 是否继续检索。
- 是否使用其他工具补足信息。

它更灵活，但成本、延迟和不可控性更高。简单知识库通常先用固定 RAG 流程。

### 11.9 RAG 评估维度

检索侧：

- Recall@K。
- Hit Rate。
- MRR。
- NDCG。
- 元数据过滤正确率。

生成侧：

- 答案正确性。
- 上下文相关性。
- 忠实度。
- 引用准确性和完整性。
- 无答案时的拒答能力。

系统侧：

- 延迟、Token 成本、索引更新时间和权限隔离。

### 11.10 RAG 与微调

RAG 主要提供外部知识和可更新依据；微调主要调整模型行为、风格或特定任务能力。

需要新知识时通常优先考虑 RAG；需要稳定输出风格或特定任务行为时才评估微调。两者可以结合。

## 12. Memory 与 Chat Message History

### 12.1 对话历史

对话历史是原始或处理后的消息列表。LangChain 的消息历史接口通常以会话 ID 获取和保存消息。

常见实现：

- 内存历史，用于开发测试。
- 数据库历史，用于持久化。
- Redis 等外部存储，用于分布式服务。

### 12.2 RunnableWithMessageHistory

`RunnableWithMessageHistory` 为 Runnable 包装历史读写能力。它通常需要：

- 获取历史记录的函数。
- 会话配置中的 session ID。
- 输入消息字段配置。
- 历史消息字段配置。

它解决的是历史注入和保存，不自动完成长期记忆提炼。

### 12.3 Memory 类型

从信息性质上可以分为：

| 类型 | 内容 |
| --- | --- |
| 短期记忆 | 当前对话和当前任务状态 |
| 语义记忆 | 用户偏好、事实和领域知识 |
| 情景记忆 | 过去任务、案例和执行经历 |
| 程序性记忆 | 如何完成任务的经验、规则或技能描述 |

从存储时间上可分为会话级、用户级、组织级和全局级。

### 12.4 历史压缩策略

- Buffer：保留全部消息，简单但容易超长。
- Window：只保留最近若干轮。
- Summary：把旧消息总结为摘要。
- Token-based Trimming：按 Token 预算裁剪。
- Selective Memory：只保存高价值事实。
- Hybrid：近期原文加历史摘要，再按需检索长期记忆。

### 12.5 长期记忆写入与读取

长期记忆系统需要明确：

- 何时提取记忆。
- 由模型自动提取还是用户显式保存。
- 如何更新冲突事实。
- 如何设置过期时间。
- 如何按用户和租户隔离。
- 如何检索并注入 Prompt。
- 如何支持查看、更正和删除。

长期记忆不应默认把每次对话全部永久保存。

### 12.6 Memory 与 Checkpointer 的区别

Memory 主要回答“模型应该记住什么”；Checkpointer 主要回答“图执行到什么状态、如何恢复”。

Checkpointer 中可能包含消息，但它的目的仍是保存执行状态，不等于完整的长期记忆系统。

## 13. Chain 与旧版组件

### 13.1 LLMChain

旧版 `LLMChain` 封装 Prompt 和 Model。简单场景可用 LCEL 表达相同结构：

```text
Prompt | Model | Parser
```

理解旧 Chain 有助于阅读老项目，但不必继续以它作为所有新代码的默认抽象。

### 13.2 SequentialChain 与 SimpleSequentialChain

旧版顺序链用于把多个 Chain 连接起来：

- SimpleSequentialChain 通常单输入单输出顺序传递。
- SequentialChain 支持更多命名输入输出变量。

LCEL 可通过 RunnableSequence、Parallel 和 Lambda 更灵活地表达数据流。

### 13.3 RetrievalQA 与 ConversationalRetrievalChain

这些是旧版 RAG 封装：

- RetrievalQA 主要封装检索和回答。
- ConversationalRetrievalChain 额外处理对话历史和查询改写。

新代码常用 LCEL 或 LangGraph 显式实现，以便控制查询改写、检索、引用、状态和异常。

### 13.4 ConversationBufferMemory 等旧 Memory

旧版 Chain 常通过 Memory 对象自动读写变量。隐式变量传递虽然方便，但也使数据流不够清晰。

新设计更倾向显式消息历史、State 和 Store。阅读旧项目时需要理解其读写时机，避免重复保存或重复注入历史。

## 14. Agent 与 Agent Runtime

### 14.1 Agent 的核心组件

一个工具 Agent 通常包含：

- Chat Model。
- 工具集合。
- System Prompt。
- 消息或状态结构。
- 工具调用路由。
- 工具执行器。
- 循环和停止条件。
- 错误处理。
- 可选 Checkpointer、Store 和人工介入。

### 14.2 AgentExecutor 与 initialize_agent

这是旧版 LangChain Agent 的常见入口，内部负责 Agent 决策、工具执行和中间步骤循环。

旧 Agent 类型可能基于：

- ReAct 文本格式。
- Structured Chat。
- OpenAI Functions。
- OpenAI Tools。

这些名称反映不同模型能力和解析方式。现代项目更常使用模型原生工具调用与新的 Agent 构建接口。

### 14.3 create_agent

`create_agent` 是较新的高层 Agent 构建入口，用于快速组合模型、工具和系统提示词。

```python
from langchain.agents import create_agent

agent = create_agent(
    model=model,
    tools=[get_order_status],
    system_prompt="你是订单助手，只能根据工具结果回答订单状态。"
)

result = agent.invoke({
    "messages": [{"role": "user", "content": "查询订单 A123 的状态"}]
})
```

高层 Agent 通常构建在 LangGraph 执行体系之上，因此可以进一步配置状态、持久化和中间件，具体能力取决于版本。

### 14.4 create_react_agent

`langgraph.prebuilt.create_react_agent` 是 LangGraph 预构建 ReAct Agent 接口，常见于已有项目。

它本质上创建：

```text
模型节点 -> 条件判断 -> 工具节点 -> 模型节点 -> END
```

新旧高层 API 名称可能变化，但底层执行原理一致。

### 14.5 Agent State

Agent State 可能包含：

- 消息列表。
- 当前计划。
- 剩余步数。
- 结构化最终结果。
- 用户与会话信息。
- 工具错误。
- 审批状态。
- 当前执行节点。

State 与模型上下文不是完全相同的概念。State 可以保存不直接发送给模型的业务数据。

### 14.6 Middleware

中间件是在 Agent 的模型调用、工具调用和执行生命周期周围插入逻辑的机制。

可以实现：

- 动态 Prompt。
- 动态模型或工具选择。
- 消息摘要与上下文裁剪。
- 工具调用限制。
- 人工审批。
- PII 检测和内容安全。
- 模型或工具重试。
- 结果校验。
- 审计与监控。

中间件与图节点的区别：中间件主要增强 Agent 生命周期；图节点主要表达显式业务流程。

### 14.7 Agent 停止条件

常见停止条件：

- 模型不再请求工具并给出最终回答。
- 生成结构化最终结果。
- 达到最大步数或递归限制。
- 超时或预算耗尽。
- 工具出现不可恢复错误。
- 人工拒绝或取消。
- 业务规则要求结束。

没有停止条件的 Agent 不适合生产环境。

## 15. LangGraph 定位与执行模型

### 15.1 LangGraph 是什么

LangGraph 是用于构建有状态、可循环、可持久化 LLM 应用的框架。它既可用于 Agent，也可用于不包含模型的普通 Workflow。

核心能力：

- 显式状态。
- 节点和边。
- 条件分支和循环。
- 并行执行。
- Checkpoint。
- 中断和恢复。
- 子图和多 Agent。
- 流式执行与调试。

### 15.2 LangGraph 与 LangChain 的关系

LangChain 提供模型、工具、消息等组件；LangGraph 组织这些组件的执行过程。

LangGraph 不强制所有节点都使用 LangChain。普通 Python 函数、其他 SDK 或业务服务也可以成为节点。

### 15.3 图执行模型

LangGraph 的执行受 Pregel 等图计算模型启发，可以按 Superstep 理解：

1. 确定当前需要执行的节点。
2. 执行同一批可执行节点。
3. 收集节点状态更新。
4. 通过 Reducer 合并更新。
5. 计算下一批节点。
6. 直到没有后续节点。

并行分支和 Checkpoint 都与这种分步执行模型有关。

### 15.4 StateGraph

`StateGraph` 是最常用的图构建器。构建过程通常包括：

```text
定义 State -> 添加 Node -> 添加 Edge -> 设置入口和出口 -> compile
```

编译后的 Compiled Graph 可以调用、流式执行、保存状态和可视化。

## 16. LangGraph State

### 16.1 State 的作用

State 是图执行过程中共享的数据结构，负责：

- 在节点之间传递信息。
- 保存中间结果。
- 支持条件路由。
- 形成 Checkpoint。
- 支持暂停后恢复。
- 作为最终输出的一部分。

### 16.2 State Schema

State 可以使用：

- `TypedDict`。
- Pydantic Model。
- Dataclass 或框架支持的其他结构。

TypedDict 主要提供类型提示，不自动执行运行时校验；Pydantic 可以提供更多数据校验能力。

### 16.3 部分更新

节点通常返回字典形式的部分更新：

```python
def node(state: State):
    return {"status": "done"}
```

框架负责把更新合并到当前 State，而不是要求节点手动复制全部字段。

### 16.4 Reducer

Reducer 定义旧值与节点更新如何合并。

无 Reducer 的字段通常被覆盖：

```text
old value + update -> update
```

有 Reducer 的字段按函数合并：

```text
old value + update -> reducer(old value, update)
```

Reducer 常用于：

- 追加消息。
- 合并列表。
- 累加计数。
- 合并字典。
- 并行分支结果聚合。

### 16.5 自定义 Reducer

通过 `Annotated` 为字段指定 Reducer：

```python
from typing import Annotated
import operator

class State(TypedDict):
    items: Annotated[list[str], operator.add]
```

Reducer 应是可预测的合并逻辑。并行更新时，不应依赖无法保证的分支完成顺序。

### 16.6 add_messages

`add_messages` 是面向消息列表的 Reducer，支持：

- 追加新消息。
- 根据消息 ID 更新已有消息。
- 配合 `RemoveMessage` 删除消息。
- 转换部分消息表示为标准消息对象。

它适合 Agent 的消息状态，但不等于自动裁剪上下文。

### 16.7 输入、输出与内部状态

复杂图可以区分：

- Input Schema：调用者需要提供的字段。
- Output Schema：最终暴露给调用者的字段。
- Internal State：只在图内部使用的中间字段。
- Private State：节点或子流程内部使用的数据。

这样可以避免把大量内部状态作为公共 API 返回。

### 16.8 State、Config 与 Runtime Context 的区别

| 类型 | 典型内容 | 是否属于图状态 |
| --- | --- | --- |
| State | 消息、计划、结果、审批状态 | 是 |
| Runnable Config | callbacks、tags、thread_id、recursion_limit | 否 |
| Runtime Context | 用户身份、数据库连接、服务依赖 | 通常否 |
| Store | 跨线程长期记忆 | 独立外部状态 |

数据库连接等不可序列化资源通常不应放入 State。

## 17. LangGraph Node

### 17.1 Node 的定义

Node 是接收状态并返回状态更新的函数或 Runnable，可以是同步或异步。

典型输入可能包括：

- 当前 State。
- Config。
- Runtime Context 或依赖。
- `Send` 传入的子任务数据。

典型输出：

- 部分状态字典。
- 消息更新。
- `Command`。
- 无返回或按具体节点约定返回。

### 17.2 Node 的职责划分

常见节点：

- 输入校验。
- 查询改写。
- 检索。
- 模型决策。
- 工具执行。
- 结构化输出。
- 结果评估。
- 人工审批。
- 错误处理。
- 最终答案生成。

### 17.3 同步与异步节点

异步节点适合网络请求和异步模型调用。阻塞型同步函数直接运行在异步事件循环中会降低并发能力，应使用异步客户端或合适的线程卸载方式。

### 17.4 节点异常

节点抛出异常时，图默认可能终止。可选择：

- 配置节点 Retry Policy。
- 在节点内捕获可恢复异常并写入错误状态。
- 通过条件边进入错误处理节点。
- 对外部调用配置 Fallback。
- 对不可恢复异常保留错误并结束。

错误处理节点不会仅因为定义了名字就自动接管异常，必须显式路由或在节点内处理。

### 17.5 节点副作用

写数据库、付款、发送消息和创建工单都属于副作用。

副作用节点必须考虑：

- 重试是否重复执行。
- 中断恢复是否重复执行。
- 是否使用幂等键。
- 是否需要事务或补偿操作。
- 是否记录审计信息。

## 18. Edge 与路由

### 18.1 普通 Edge

普通 Edge 表示固定跳转：

```python
builder.add_edge("retrieve", "generate")
```

如果多个节点通过边指向同一个后续节点，框架会依据图执行规则等待相关上游步骤完成。

### 18.2 START 与 END

- `START` 表示图入口。
- `END` 表示执行结束。
- 一个图可以有多个指向 END 的分支。
- 入口也可以由条件路由决定。

### 18.3 Conditional Edge

Conditional Edge 根据当前 State 或节点结果决定下一步。

路由函数可以返回：

- 下一节点名称。
- 路由标签，再通过映射转换为节点。
- 多个节点或 `Send`，用于并行分支。
- `END`。

路由函数应只负责路由，避免隐藏复杂业务副作用。

### 18.4 静态分支与动态分支

静态分支在图定义时已经明确；动态分支由运行时输入和状态决定。

LangChain 的 RunnableBranch 也能表达条件链，但 LangGraph 更适合以下情况：

- 分支后还会汇合。
- 存在循环。
- 需要持久化。
- 需要并行和人工介入。
- 需要观察完整执行状态。

## 19. 图构建、编译与工具 Agent 示例

### 19.1 基本构建流程

```python
builder = StateGraph(State)
builder.add_node("call_model", call_model)
builder.add_node("tools", tool_node)
builder.add_edge(START, "call_model")
builder.add_conditional_edges("call_model", route_after_model)
builder.add_edge("tools", "call_model")
graph = builder.compile()
```

`compile` 后得到可执行图。Checkpointer、Store、静态中断点等能力通常在编译或运行配置中接入。

### 19.2 工具调用循环示例

```python
from typing import Annotated, TypedDict
from langchain_core.messages import AnyMessage
from langgraph.graph import END, START, StateGraph
from langgraph.graph.message import add_messages
from langgraph.prebuilt import ToolNode, tools_condition

class State(TypedDict):
    messages: Annotated[list[AnyMessage], add_messages]

tools = [get_order_status]
model_with_tools = model.bind_tools(tools)

def call_model(state: State):
    response = model_with_tools.invoke(state["messages"])
    return {"messages": [response]}

builder = StateGraph(State)
builder.add_node("call_model", call_model)
builder.add_node("tools", ToolNode(tools))
builder.add_edge(START, "call_model")
builder.add_conditional_edges("call_model", tools_condition)
builder.add_edge("tools", "call_model")
graph = builder.compile()
```

流程含义：

- `call_model` 让模型根据消息生成回复或工具调用。
- `tools_condition` 检查是否存在工具调用。
- `ToolNode` 执行工具并生成 ToolMessage。
- 工具节点返回模型节点，形成循环。
- 模型不再调用工具时进入 END。

### 19.3 图可视化

编译后的图通常可以生成 Mermaid、ASCII 或其他图形表示，用于检查：

- 节点是否遗漏。
- 入口和出口是否正确。
- 条件分支是否符合预期。
- 是否存在意外循环或不可达节点。

可视化展示的是图结构，不代表某次实际执行路径；实际路径需要结合 Trace 或 Stream。

## 20. 调用、配置与 Streaming

### 20.1 Invoke 与 Stream

| 方法 | 作用 |
| --- | --- |
| `invoke` | 同步运行并返回最终结果 |
| `ainvoke` | 异步运行并返回最终结果 |
| `stream` | 同步流式返回执行事件或状态 |
| `astream` | 异步流式返回执行事件或状态 |

图的最终结果通常是 State 或 Output Schema 对应的数据。

### 20.2 常见 Stream Mode

| 模式 | 介绍 |
| --- | --- |
| `values` | 每一步后的完整状态 |
| `updates` | 每个节点产生的状态增量 |
| `messages` | LLM 消息或 Token 流及相关元数据 |
| `custom` | 节点通过自定义 Writer 发送的数据 |
| `debug` | 更详细的执行调试事件 |
| `tasks` | 某些版本用于观察任务启动和结束 |

`values` 与 `updates` 的区别是完整状态和增量状态。前端展示进度时通常更关注 `updates`、`messages` 或 `custom`。

### 20.3 Subgraph Streaming

流式执行嵌套子图时，需要明确是否同时观察子图事件。相关选项可以控制是否传播子图流，具体参数随版本核对。

### 20.4 Config 中的 thread_id

```python
config = {"configurable": {"thread_id": "conversation-1"}}
result = graph.invoke(input_data, config=config)
```

`thread_id` 是持久化执行线程的标识。相同线程可延续状态，不同线程应相互隔离。

### 20.5 Recursion Limit

`recursion_limit` 用于限制图的最大执行步数，防止无限循环。它限制的是图执行步骤，不应简单理解为工具调用次数。

需要分别控制：

- 图递归限制。
- Agent 模型调用次数。
- 工具调用次数。
- 单次请求超时。
- 总任务超时。
- Token 或费用预算。

## 21. Checkpointer 与持久化执行

### 21.1 Checkpoint 是什么

Checkpoint 是图在某个执行时刻的状态快照，包含恢复执行所需的信息。

它支持：

- 会话状态延续。
- 中断后恢复。
- 失败恢复。
- 历史状态查看。
- 从指定检查点重新执行。
- 人工介入。

### 21.2 Checkpointer 实现

常见类型：

- InMemory Saver：进程内存，适合测试。
- SQLite Saver：本地或轻量持久化。
- Postgres 等数据库 Saver：生产持久化。

生产选择需要考虑事务、并发、连接管理、数据量、清理和高可用。

### 21.3 编译时接入 Checkpointer

```python
from langgraph.checkpoint.memory import InMemorySaver

checkpointer = InMemorySaver()
graph = builder.compile(checkpointer=checkpointer)
```

如果没有 Checkpointer，图仍可执行，但无法完整使用依赖持久化状态的恢复、历史和中断能力。

### 21.4 Thread 与 Checkpoint

- Thread：一条持续存在的执行或会话线。
- Checkpoint：Thread 中某个具体时刻的快照。
- Run：一次具体执行过程。

一个 Thread 可以有多个 Checkpoint 和多次 Run。

### 21.5 StateSnapshot

获取图状态时，快照通常包含：

- `values`：当前状态值。
- `next`：下一步待执行节点。
- `config`：当前检查点配置。
- `metadata`：步骤、来源等元数据。
- `tasks`：任务及可能的错误。
- `interrupts`：待处理中断信息。

具体字段随版本可能变化。

### 21.6 历史、回放与分叉

常见操作：

- `get_state`：获取当前或指定检查点状态。
- `get_state_history`：遍历历史状态。
- `update_state`：修改状态并产生新的检查点。
- 从旧 Checkpoint 继续：形成新的执行分支。

回放通常指从已有位置继续执行，不等于把之前所有副作用重新执行一遍。涉及外部副作用时仍需谨慎设计。

### 21.7 Pending Writes 与故障恢复

并行节点执行时，如果部分节点成功、同一步骤中的其他节点失败，框架可能保存待提交更新，以避免成功节点在恢复时不必要地重复执行。

这是持久化执行中的高级机制，不能替代业务幂等设计。

### 21.8 Checkpoint 数据治理

Checkpoint 可能包含消息、用户数据、工具结果和业务状态，需要：

- 租户和用户隔离。
- 加密与访问控制。
- 数据保留期限。
- 删除与导出能力。
- Schema 演进和版本迁移。
- 避免保存不必要的敏感数据。

## 22. Interrupt 与 Human-in-the-loop

### 22.1 静态中断点

编译图时可以设置 `interrupt_before` 或 `interrupt_after`，让图在指定节点前后暂停。

适合：

- 固定审批节点。
- 调试指定节点。
- 每次执行某步骤前都进行检查。

### 22.2 动态 interrupt

`interrupt` 可以在节点内部根据运行状态决定是否暂停，并向调用方返回待审批信息。

典型过程：

```text
执行到 interrupt -> 保存 Checkpoint -> 返回中断信息
人工处理 -> 使用 Command(resume=...) 调用 -> 节点恢复执行
```

### 22.3 Resume

恢复时传入的值会成为对应 `interrupt` 调用的返回值。应用可以据此继续执行、修改参数或进入拒绝分支。

恢复必须使用正确的 Thread 和执行配置。

### 22.4 节点重新执行语义

动态中断恢复时，包含 `interrupt` 的节点通常从节点开头重新执行，直到再次到达中断点并获得 Resume 值。

因此：

- 不要在 `interrupt` 前执行不可重复的副作用。
- 对必须存在的副作用使用幂等键。
- 或把副作用拆到审批后的独立节点。
- 不要假设节点内局部变量会原样保留。

### 22.5 人工介入的典型操作

- 批准。
- 拒绝。
- 修改工具参数。
- 编辑模型生成内容。
- 补充信息。
- 接管后续对话。
- 回滚到之前状态。

### 22.6 审批与权限的区别

人工审批只是控制措施之一。即使用户批准，也仍需执行参数校验、权限验证和审计，不能绕过业务安全规则。

## 23. Store 与长期记忆

### 23.1 Store 的定位

LangGraph Store 用于跨 Thread 保存和检索数据。Checkpointer 关注执行状态，Store 关注可复用的长期信息。

典型内容：

- 用户偏好。
- 用户事实档案。
- 历史任务摘要。
- 跨会话业务上下文。
- 可复用经验。

### 23.2 Namespace

Store 通常使用 Namespace 组织数据，例如按：

- 租户。
- 用户。
- 助手。
- 记忆类别。

Namespace 是隔离和检索设计的一部分，不应只依赖 Prompt 防止跨用户访问。

### 23.3 常见操作

- `put`：保存项目。
- `get`：按键获取。
- `search`：按 Namespace 或语义检索。
- `delete`：删除项目。

是否支持向量检索和索引配置取决于 Store 实现。

### 23.4 记忆更新策略

- 始终新增：简单，但容易重复和冲突。
- 覆盖：适合确定的用户配置。
- 合并：适合增量资料。
- 模型提取后写入：灵活，但需要校验。
- 用户确认后写入：适合敏感或重要记忆。

## 24. ToolNode 与预构建组件

### 24.1 ToolNode

`ToolNode` 是执行模型工具调用的预构建节点，通常读取 State 中最后一条 AIMessage 的工具调用，并返回 ToolMessage 更新。

它可处理：

- 工具名称到工具函数的映射。
- 参数解析。
- 工具调用 ID 对应。
- 某些情况下的并行工具执行。
- 工具错误转换策略。

`ToolNode` 不负责决定调用哪个工具，决策来自模型。

### 24.2 tools_condition

`tools_condition` 是常用路由函数：有工具调用则进入工具节点，否则结束。

它适用于标准消息 State。自定义状态字段或不同结束条件时，可以编写自己的路由函数。

### 24.3 预构建 ReAct Agent

预构建 Agent 将标准节点和边封装起来，适合常见工具 Agent。

需要自定义以下能力时，可以修改 State、增加 Hook 或 Middleware，也可以直接手写图：

- 特殊路由。
- 多级审批。
- 固定业务流程。
- 多阶段结构化结果。
- 自定义错误恢复。
- 复杂多 Agent 协作。

## 25. Command、Send 与并行执行

### 25.1 Command

`Command` 同时表达状态更新和控制流跳转。

它可以包含：

- `update`：状态更新。
- `goto`：下一节点。
- `resume`：恢复中断。
- 某些场景下的父图跳转目标。

普通节点返回只更新 State；返回 Command 则还能直接指定下一步。

### 25.2 Command 与 Conditional Edge

两者都能影响路由：

- Conditional Edge 把路由逻辑集中在边上。
- Command 让节点在返回结果时直接决定跳转。

复杂流程中应保持风格一致，避免同一跳转逻辑分散在多个位置。

### 25.3 Send

`Send` 用于向指定节点发送一个具体任务输入，常用于动态 Map-Reduce：

```text
生成子任务列表 -> 为每个子任务 Send 一个 Worker
               -> Worker 并行处理 -> Reducer 聚合结果
```

Send 的负载可以是子任务本身，不必与整个父图 State 完全相同。

### 25.4 Fan-out 与 Fan-in

- Fan-out：一个节点分发给多个并行节点。
- Fan-in：多个并行结果汇入后续聚合节点。

聚合字段通常需要 Reducer，否则多个并行更新同名字段可能产生冲突或不符合预期的覆盖。

### 25.5 并行的限制

并行执行需要考虑：

- API 限流。
- 数据库连接数。
- 结果顺序。
- 共享资源竞争。
- 部分失败处理。
- 成本和延迟。
- 写操作幂等与事务边界。

## 26. Subgraph 与 Multi-Agent

### 26.1 Subgraph 的作用

Subgraph 是可嵌入另一个图的独立图，用于：

- 复用通用流程。
- 隔离复杂逻辑。
- 分层设计。
- 独立测试。
- 形成子 Agent。

### 26.2 状态相同的子图

父子图共享兼容 State 字段时，可以直接把编译后的子图作为节点或图组件使用。

需要确保：

- 字段名称兼容。
- Reducer 行为兼容。
- 输入和输出清晰。
- Checkpoint 配置符合父子图使用方式。

### 26.3 状态不同的子图

父子 State 不同时，通常通过包装节点进行转换：

```text
父 State -> 构造子图输入 -> 调用子图 -> 子图输出转换为父 State 更新
```

这能明确隔离不同流程的数据结构。

### 26.4 Multi-Agent 的常见形态

| 形态 | 介绍 |
| --- | --- |
| Supervisor | 中央 Agent 选择执行者并汇总结果 |
| Handoff | 当前 Agent 把任务和上下文移交给另一个 Agent |
| Agent as Tool | 一个 Agent 被包装成另一个 Agent 的工具 |
| Hierarchical Teams | 多层 Supervisor 管理多个子团队 |
| Sequential Agents | 多个专业 Agent 按固定顺序处理 |
| Parallel Agents | 多 Agent 独立处理后聚合 |

### 26.5 Handoff

Handoff 通常同时改变：

- 当前活跃 Agent。
- 消息或任务状态。
- 下一步执行节点。

LangGraph 中可通过 Command、条件边或专用工具实现。

### 26.6 共享上下文与隔离上下文

共享上下文便于协作，但会增加上下文长度和信息干扰；隔离上下文能降低干扰，但需要显式传递任务和结果。

选择依据：

- 子任务是否需要完整历史。
- 是否存在敏感数据隔离。
- 是否需要并行。
- 最终结果需要多少原始过程信息。

### 26.7 Multi-Agent 的代价

- 更多模型调用。
- 更复杂的调试与评估。
- 更长的延迟。
- 更多状态同步问题。
- 更难追踪责任和错误来源。

单 Agent 加清晰工具能够完成时，不必为了架构复杂而使用 Multi-Agent。

## 27. 重试、缓存与可靠性

### 27.1 Retry Policy

节点重试策略通常可配置：

- 最大尝试次数。
- 初始等待时间。
- 退避系数。
- 最大等待时间。
- Jitter。
- 哪些异常可重试。

重试只适用于可恢复异常，并需要评估副作用。

### 27.2 模型重试与图节点重试

模型重试只覆盖模型请求；图节点重试可能重新执行整个节点，包括节点中的数据库或工具操作。

如果一个节点同时包含模型调用和写操作，重试范围可能过大。应通过节点拆分缩小重试边界。

### 27.3 Node Cache

节点缓存可以复用相同输入的节点结果，适合：

- 确定性计算。
- 昂贵且可复用的查询。
- 测试和重复执行。

不适合直接缓存：

- 强实时数据。
- 未按用户隔离的私有结果。
- 有副作用操作。
- 依赖外部变化但缓存键未包含相关状态的节点。

### 27.4 Timeout、Cancellation 与预算

可靠执行应区分：

- 单次模型超时。
- 单次工具超时。
- 节点超时。
- 整图超时。
- 用户主动取消。
- 最大 Token 或费用。

框架的取消不一定能自动停止外部服务的实际工作，因此工具和下游服务也需要取消或超时机制。

### 27.5 幂等

幂等表示同一逻辑操作重复执行不会产生额外副作用。

常见方案：

- 业务幂等键。
- 唯一约束。
- 操作状态表。
- 去重日志。
- 事务。
- 补偿操作。

LLM 输出的工具调用 ID 不一定能直接作为跨恢复、跨重试的业务幂等键，应根据业务执行身份设计。

### 27.6 降级与补偿

降级是主能力失败后使用备选路径，例如切换模型或使用缓存答案；补偿是在业务操作已部分完成时执行反向或修复动作。

两者不同：

- Fallback 关注继续完成当前请求。
- Compensation 关注恢复业务一致性。

## 28. Durable Execution 与 Functional API

### 28.1 Durable Execution

Durable Execution 指执行进度和中间结果可以持久化，进程重启或中断后能够继续。

实现依赖：

- 可序列化状态。
- Checkpoint。
- 明确的任务边界。
- 确定性的恢复逻辑。
- 副作用幂等或任务结果复用。

“保存了消息历史”不等于具备完整 Durable Execution。

### 28.2 Functional API

除 StateGraph 外，LangGraph 还提供以函数表达工作流的 Functional API，常见概念包括：

- `entrypoint`：定义持久化工作流入口。
- `task`：定义可单独 checkpoint 的任务。
- Resume：恢复执行。

它适合希望保留普通函数控制流、同时获得持久化能力的场景。

### 28.3 Task 边界

任务边界决定哪些结果会被保存以及恢复时哪些代码需要重新执行。

一般原则：

- 耗时模型调用可形成独立任务。
- 有副作用操作需要明确任务和幂等策略。
- 随机数、当前时间等非确定性结果如需复用，应由持久化结果提供。
- 不应假设恢复后普通函数局部状态天然存在。

### 28.4 StateGraph 与 Functional API 的选择

StateGraph 更强调显式节点、状态和图结构；Functional API 更强调函数式工作流表达。两者都服务于持久化执行，具体 API 和组合能力以当前版本为准。

## 29. LangSmith、Tracing 与 Evaluation

### 29.1 Tracing

Tracing 将一次请求拆成具有父子关系的 Run，例如：

```text
总请求
├─ 查询改写模型调用
├─ 检索器
├─ Rerank
├─ 生成模型调用
└─ 工具调用
```

可以观察每一步输入输出、延迟、错误、Token 和元数据。

### 29.2 Run、Thread 与 Experiment

- Run：一次组件或应用执行记录。
- Trace：一组有层级关系的 Run。
- Thread：在 LangSmith 中也可用于组织同一会话的多条 Trace。
- Experiment：针对数据集运行某个应用版本并评估的结果。

这些概念与 LangGraph Thread 有关联场景，但不能混为一谈。

### 29.3 Tags 与 Metadata

Tags 适合分类和筛选，例如环境、功能、版本；Metadata 适合保存模型版本、租户类别等辅助信息。

不要将 API Key、密码或不必要的个人敏感信息放入 Trace。

### 29.4 Dataset 与 Example

评估数据集通常由 Example 组成，每个 Example 可以包含：

- 输入。
- 期望输出。
- 参考工具调用。
- 参考文档。
- 业务标签。
- 难度和场景分类。

数据集应覆盖正常、边界、无答案、错误工具和恶意输入等情况。

### 29.5 Evaluator

常见评估器：

- 精确匹配或 JSON Schema 校验。
- 代码规则和业务规则。
- 检索指标。
- 工具调用轨迹比较。
- 人工评估。
- LLM-as-a-Judge。

LLM 评估器需要与人工标注校准，不能因为由模型打分就认为客观准确。

### 29.6 Offline 与 Online Evaluation

Offline Evaluation 在固定数据集上比较版本；Online Evaluation 评估真实流量中的质量、反馈和异常。

常见线上指标：

- 任务成功率。
- 用户反馈。
- 人工接管率。
- 工具失败率。
- P50/P95 延迟。
- Token 和费用。
- 安全拦截率。

## 30. 测试与调试

### 30.1 组件测试

分别测试：

- Prompt 渲染变量。
- Parser 和结构化校验。
- Tool 参数、结果和异常。
- Retriever 的过滤和排序。
- 状态 Reducer。
- 路由函数。

### 30.2 节点测试

给节点固定 State，验证：

- 返回的状态更新。
- 是否产生非预期副作用。
- 异常路径。
- 同步和异步行为。
- 对空输入和超长输入的处理。

模型节点可使用 Fake Model、录制响应或 Mock，避免每次测试依赖真实模型。

### 30.3 图测试

图级测试需要覆盖：

- 每条条件分支。
- 循环正常结束。
- 达到递归限制。
- 并行分支和汇合。
- Checkpointer 保存与恢复。
- Interrupt 与 Resume。
- 子图输入输出转换。
- 失败后重试和降级。

### 30.4 Agent Trajectory

Agent Trajectory 是 Agent 的执行轨迹，包括模型决策、工具调用、参数、结果和状态变化。

最终答案相同的两条轨迹，质量和成本可能完全不同。评估时既要看结果，也要看过程。

### 30.5 回归测试

以下变化都应触发回归：

- 模型更换或升级。
- System Prompt 修改。
- 工具 Schema 或描述修改。
- Embedding 或切分策略修改。
- 图节点和路由修改。
- Checkpointer 或 State Schema 修改。

## 31. 安全知识

### 31.1 Prompt Injection

直接注入来自用户输入；间接注入来自网页、文档、邮件、工具结果等外部内容。

典型目标：

- 让模型忽略原有规则。
- 泄露上下文或敏感信息。
- 调用危险工具。
- 修改工具参数。
- 把恶意内容传播到其他系统。

### 31.2 工具最小权限

- 查询和写入工具分离。
- 按用户和角色授权。
- 限制资源范围。
- 限制金额、频率和执行时间。
- 危险操作默认关闭或要求审批。
- 服务端重新鉴权。

### 31.3 SQL、代码与 Shell 工具

这类工具风险高，需要：

- 沙箱和隔离环境。
- 只读账号或受限语法。
- 查询和资源限制。
- 禁止访问密钥和内部网络敏感地址。
- 审计和超时。
- 对写操作进行人工审批。

不能仅依靠 Prompt 约束模型“不要生成危险 SQL”。

### 31.4 数据泄露面

敏感数据可能出现在：

- 模型 Prompt。
- 消息历史。
- Checkpoint。
- Store。
- Vector Store。
- Trace。
- 工具日志。
- 缓存。
- 错误堆栈。

安全设计需要覆盖整个数据生命周期，而不只是模型请求。

### 31.5 检索权限

文档 ACL 应在检索阶段执行，确保用户只能检索自己有权限的内容。先检索全部文档再让模型“不要提及”不是有效权限控制。

## 32. 性能、成本与生产部署

### 32.1 延迟来源

- 模型首 Token 和完整生成时间。
- 多轮 Agent 循环。
- 工具与数据库调用。
- Embedding 和 Rerank。
- 图串行节点数量。
- Checkpoint 写入。
- 排队、限流和重试。

### 32.2 成本来源

- 输入与输出 Token。
- 工具定义和历史消息重复发送。
- 多 Agent 多次模型调用。
- 查询改写和评估器调用。
- Embedding 与 Rerank。
- 向量库和持久化存储。

### 32.3 优化方式

- 减少不必要上下文。
- 使用检索、摘要和消息裁剪。
- 合并可合并步骤，拆分需要独立重试的步骤。
- 对独立任务并行。
- 使用合适的较小模型处理分类和路由。
- 缓存确定且允许复用的结果。
- 限制 Agent 步数和候选数量。
- 通过流式输出改善体验。

### 32.4 服务化概念

LangGraph 服务化部署中常见：

| 概念 | 介绍 |
| --- | --- |
| Assistant | 某个图及其配置的可调用实例 |
| Thread | 持久化会话或执行线程 |
| Run | 对 Assistant 的一次执行 |
| Cron | 按计划触发任务 |
| Webhook | 执行状态或结果通知 |

这些属于部署和运行管理层面的概念，不是 StateGraph 本身的必需组成。

### 32.5 并发写同一 Thread

同一 Thread 同时收到新消息时，需要定义并发策略，例如：

- 拒绝新运行。
- 排队。
- 中断当前运行后重启。
- 回滚到指定位置。
- 允许独立运行但由应用处理合并。

不定义策略可能造成状态覆盖、响应错序和重复副作用。

### 32.6 State Schema 演进

持久化图升级时需要考虑旧 Checkpoint 是否兼容：

- 新增字段是否有默认值。
- 删除字段如何迁移。
- Reducer 是否变化。
- 节点名称和边是否仍匹配旧执行位置。
- 序列化格式是否兼容。

图代码升级与数据库 Schema 升级一样，需要版本管理。

## 33. LangChain 与 LangGraph 完整对比

| 维度 | LangChain | LangGraph |
| --- | --- | --- |
| 核心定位 | LLM 应用组件与组合框架 | 有状态图编排与持久化执行框架 |
| 核心抽象 | Message、Model、Prompt、Tool、Retriever、Runnable | State、Node、Edge、Reducer、Checkpoint |
| 数据流 | 链中上一个组件输出传给下一个组件 | 节点通过部分更新修改共享 State |
| 条件分支 | RunnableBranch 等 | Conditional Edge、Command、Send |
| 循环 | 高层 Agent 内部或自行编码 | 图的一等能力 |
| 并行 | RunnableParallel、batch | 多分支、Send、Map-Reduce |
| 持久化 | 消息历史、缓存和具体组件存储 | Checkpointer、Store、Durable Execution |
| 人工介入 | Agent Middleware 或自定义代码 | Interrupt、静态中断点、Resume |
| 多 Agent | 高层封装或自定义组合 | Supervisor、Handoff、Subgraph 等 |
| 可视化 | 主要观察 Chain 和 Trace | 图结构可视化加执行 Trace |
| 是否依赖模型 | 否，许多组件可独立使用 | 否，节点可以是普通业务函数 |
| 是否互相替代 | 否 | 通常组合使用 |

## 34. 核心术语表

| 术语 | 含义 |
| --- | --- |
| LLM | 大语言模型 |
| Chat Model | 以消息为主要输入输出的聊天模型接口 |
| Token | 模型处理文本的基本单位 |
| Prompt | 提供给模型的指令和上下文 |
| PromptValue | 可转换为文本或消息的提示词结果 |
| AIMessage | 模型输出消息，可包含工具调用 |
| ToolCall | 模型生成的工具调用请求 |
| ToolMessage | 工具执行结果消息 |
| Output Parser | 把模型输出转换为目标数据结构的组件 |
| Structured Output | 符合 Pydantic、TypedDict 或 JSON Schema 的模型输出 |
| Runnable | LangChain 的统一执行抽象 |
| LCEL | 组合 Runnable 的声明式表达式方式 |
| Tool | 模型可以请求应用执行的工具能力 |
| Document | 包含正文、元数据和可选 ID 的文档对象 |
| Embedding | 内容的向量表示 |
| Vector Store | 向量及其关联文档的存储与检索系统 |
| Retriever | 接收查询并返回相关文档的统一接口 |
| RAG | 检索增强生成 |
| Reranker | 对初步检索候选重新排序的组件 |
| Memory | 供后续任务使用的信息保存与读取机制 |
| Agent | 由模型动态参与决策的执行系统 |
| Middleware | 在 Agent 生命周期中插入通用逻辑的扩展机制 |
| State | LangGraph 节点共享并持续更新的状态 |
| Reducer | 定义旧 State 字段与新更新如何合并的函数 |
| Node | 图中的执行单元 |
| Edge | 节点之间的执行连接 |
| Conditional Edge | 根据运行时状态选择后续节点的边 |
| Superstep | 图执行中的一轮节点计划、执行和状态更新过程 |
| Command | 同时表达状态更新和控制流跳转的对象 |
| Send | 向指定节点发送动态子任务的对象 |
| Checkpointer | 保存和读取图 Checkpoint 的组件 |
| Checkpoint | 图执行状态的快照 |
| Thread | 持久化执行或会话线 |
| StateSnapshot | 某个 Checkpoint 对应的状态及执行信息 |
| Interrupt | 暂停图执行并等待外部输入的机制 |
| Resume | 向中断点提供值并恢复执行 |
| Store | 跨 Thread 保存长期数据的存储接口 |
| Subgraph | 嵌入父图的独立图 |
| Handoff | Agent 之间移交任务和控制权 |
| Durable Execution | 可持久化并在故障或中断后恢复的执行 |
| Trace | 一次请求中多个组件执行的层级记录 |
| Agent Trajectory | Agent 的模型决策、工具调用和状态变化轨迹 |
| Idempotency | 同一逻辑操作重复执行不会产生额外副作用的性质 |

## 35. 知识点之间的整体关系

```text
LangChain
├─ 数据与消息：Document、BaseMessage、AIMessage、ToolMessage
├─ 输入：PromptTemplate、ChatPromptTemplate、MessagesPlaceholder
├─ 模型：Chat Model、Embedding、bind_tools、with_structured_output
├─ 输出：StrOutputParser、JSON、Pydantic
├─ 组合：Runnable、LCEL、Sequence、Parallel、Branch
├─ 行动：Tool、ToolCall、ToolMessage、Toolkit
├─ 知识：Loader、Splitter、Vector Store、Retriever、RAG
├─ 记忆：Message History、Summary、Long-term Memory
└─ Agent：create_agent、Agent Runtime、Middleware

LangGraph
├─ 图结构：StateGraph、Node、Edge、START、END
├─ 状态：State、Reducer、add_messages、Input/Output Schema
├─ 控制流：Conditional Edge、Command、Send、循环、并行
├─ 执行：compile、invoke、stream、Superstep
├─ 持久化：Checkpointer、Thread、Checkpoint、StateSnapshot
├─ 人工介入：interrupt、resume、静态中断点
├─ 长期数据：Store、Namespace、跨 Thread Memory
├─ 组合：Subgraph、Supervisor、Handoff、Multi-Agent
├─ 可靠性：Retry、Cache、Timeout、Idempotency、Durable Execution
└─ 工程化：Tracing、Evaluation、Testing、安全与部署
```

最核心的理解是：LangChain 关注“模型应用由哪些组件构成以及如何组合”，LangGraph 关注“这些组件如何在明确状态和控制流下可靠执行”。Agent 则是在这套组件与执行体系之上，让模型根据上下文动态参与工具和路径选择。
