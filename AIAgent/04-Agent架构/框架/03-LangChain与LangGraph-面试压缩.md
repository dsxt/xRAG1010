# LangChain 与 LangGraph

> 口径：本文把尚硅谷《LangChain》V1.0.2、《LangGraph》V1.1.0 压成一份按链路复述的机制稿。对象、默认值、协议字段和「错了先看哪一层」都在下面。课件里的安装点击和完整示例留在 `02-LangChain与LangGraph.md` 第一部分、`02-LangChain与LangGraph.md` 第二部分。在线 RAG 的切分长度、精召回和引用校验见 `03-数据与知识/05-RAG全流程.md`。网关里的路由、半截 JSON 和多维限流见 `01-agent运行时.md` 第 6 节。

一句话：LangChain 把模型、提示、解析、检索和工具收成可拼接的组件；同一次任务要循环、暂停、恢复时，状态交给 LangGraph 的图。

复述顺序：分工 → 模型调用和结构化输出 → LCEL → 加载、切分、Milvus → 工具协议和三层记忆 → Reducer 和超步 → 人审与停机 → 评测门禁。

## 0. 先记住的数

| 要记住的 | 口径 |
|---|---|
| 出生 | 2022-10，Harrison Chase。比 ChatGPT 公开发布早大约一个月 |
| 环境 | 两门课都是 Python 3.12。LangGraph 钉在 `langgraph==1.0.5` |
| Token 粗算 | 1 个中文 token 约 1～1.8 个汉字；1 个英文 token 约 3～4 个字母 |
| 工具回写 | 助手消息里的 `tool_calls` 带 `id` / `name` / `arguments`。执行结果用 `role: tool`，`tool_call_id` 对齐 |
| 会话键 | `thread_id` 是状态空间的键。同一个 id 才是同一段历史 |
| 混合检索 | 稠密、稀疏各召回一路，RRF 融合。平滑常数 `k` 通常取 60，一路的贡献是 `1 / (k + rank_i(d))` |
| Milvus | 课程地址 `http://localhost:19530`。Lite 只用 FLAT，且只支持 macOS / Linux。课程稠密索引用 HNSW + `L2`，稀疏用倒排 + `IP` |
| 超步上限 | `recursion_limit` 默认 25，计的是超步，超过抛 `GraphRecursionError`。业务步数另定，常见 8～20 |
| 人审重入 | 含 `interrupt` 的函数恢复时从头再执行。挂起前的外部写要幂等，或拆到单独节点 |
| 评测冲突 | 业务看任务完成。工具选择准确率用来查描述和路由。两者冲突时先保任务完成 |

## 1. 两层分工

直接调各家 API 也能做应用。框架收走三件事：少写各厂商出入参适配；换模型时调用方式不变；Agent、检索、提示词、输出解析有现成组合。业务代码停在组流程。

LangChain 是组件层，适合固定的线性流程。LangGraph 是低级编排和运行时：节点是一次计算（模型、工具或任意函数），边是转移，状态是整次执行共享、沿图传递的数据。执行可持久化，故障后接着跑；任意点可以停下来让人看、改状态；短期记忆和跨会话长期记忆分开；为流式设计；有状态的长流程能部署。

| | LangGraph | LangChain |
|---|---|---|
| 抽象 | 低，控制到每一步 | 高，开箱即用 |
| 状态 | 自带状态机和检查点 | 要自己管 |
| 执行 | 按图，同一步里可以并行 | 线性的链 |
| 持久化 | 原生 | 要另做 |
| 适合 | 复杂、有状态的智能体 | 简单的链式调用 |

用图的场合：多智能体、长期记忆、人工审核、后台任务和实时交互混在一起、编排必须精细控制。分支事先写死的流程用配置或低代码。自研状态机控制粒度最高，成本也最高。Temporal 适合长事务和重试，选工具的语义仍要自己做。简单链路用链。上了图就带上第 12 节的停机条件。

Chain、`AgentExecutor` 是 1.0 前的遗留接口。要循环就上图，或自己写 loop。Chain 和 LCEL 仍要认得，读源码会碰到。

| 包 | 作用 |
|---|---|
| `langchain` | 构建 LLM 应用的主入口 |
| `langchain-core` | 核心接口和抽象，Runnable 在这里 |
| `langchain-openai`、`langchain-deepseek` 等 | 某个模型或工具的集成包。文本模型、工具、文档加载、向量库都走集成包 |
| `langchain-mcp-adapters` | 把 MCP 工具接进 LangChain / LangGraph |
| `langchain-text-splitters` | 文档切分 |
| `langchain-tests` | 校验集成包实现的标准测试 |
| `langchain-classic` | 1.0 之前的遗留实现 |

逻辑四块：Model I/O（Format 整理输入，Predict 调模型，Parse 收成稳定结构）、Chains、Retrieval、Agents。

LangChain 依赖放在课程 `requirements.txt`，某节要新包再单独装。LangGraph 用 `conda create --name=langgraph_venv python=3.12`，`pip show langgraph` 确认版本。看图要 `grandalf`，然后 `compiled_graph.get_graph().draw_ascii()`。仓库：`langchain-ai/langchain`、`langchain-ai/langgraph`。文档在 `docs.langchain.com` 的 oss/python 下，Python API 在 `reference.langchain.com/python/langchain/`。

## 2. 模型调用

Model I/O 三步：准备输入、调用模型、解析输出。

密钥不进代码、不进 git。正式项目用 `.env`，`load_dotenv()` 后 `os.getenv`。学习时同一组 Key 反复用，可以放 Windows 全局环境变量。常见两项：`OPENAI_API_KEY`、`OPENAI_BASE_URL`。课程里的接入方都是注册后拿 Key 和 Base URL：CloseAI、OpenRouter、阿里云百炼、百度千帆、硅基流动。

多数国产和开源模型兼容 OpenAI 的调用形状，所以 OpenAI SDK 是默认入口。复杂能力（结构化输出等）各家参数仍不一样，所以要包一层。

| API | 调用 | 结果在哪 |
|---|---|---|
| Chat Completions | `client.chat.completions.create`，`model` + `messages` | `choices[0].message.content` |
| Responses | `client.responses.create`。2025 年中的新接口。可带服务端内置工具（如 `web_search`），也可由服务端维护短期状态 | `response.output_text` |

Gemini 用 `google-genai`：`genai.Client` 配 `api_key` 和 `http_options.base_url`，再 `models.generate_content`。

`init_chat_model` 内部去调对应集成包的类，和 `from langchain_openai import ChatOpenAI` 后直接实例化等价。DeepSeek 换 `langchain-deepseek`。不传 `base_url` / `api_key` 时，初始化也会读同名环境变量。`invoke` 返回 `AIMessage`，正文在 `content`。

| 参数 | 含义 |
|---|---|
| `model` | 模型名，如 `gpt-4o-mini` |
| `model_provider` | 厂商，如 `openai` |
| `base_url` / `api_key` | 请求地址和身份 |
| `temperature` | 越大越随机，越小越稳定，背后是采样 |
| `timeout` | 取消前最多等多少秒 |
| `max_tokens` | 限制这次回复的 token 数 |
| `max_retries` | 失败后最多重试几次 |

Token 是模型处理的最小单位，按 token 计费，也是一个一个往外吐。粗算见第 0 节。可视化：OpenAI Tokenizer、百度智能云 Tokenizer。

只生成一次、不留历史，可以直接传字符串。要表达角色和历史，传消息列表。

| 类型 | 谁在说话 |
|---|---|
| `SystemMessage` | 人设、语气、回答规范 |
| `HumanMessage` | 用户，可带额外元数据 |
| `AIMessage` | 模型回复。除文本外还有工具调用、token 用量 |
| `ToolMessage` | 工具执行结果，只在工具调用里出现 |

简写和消息类等价：`("system", "...")`、`("user", "...")`，或 `{"role": "system", "content": "..."}`。

| 方法 | 作用 |
|---|---|
| `invoke` / `ainvoke` | 一次输入一次输出。异步用 `ainvoke`，生产里提高并发 |
| `stream` | 迭代器，读 `chunk.content` 就是打字机 |
| `batch` | 一组输入并行发出、统一收回。同步实现底层用线程池 |

这四个名字在后面所有 Runnable 上重复出现。

Ollama 把 Qwen、DeepSeek 这类 LLaMA 架构开源模型的下载、启动、本地推理包成一套，适合原型和本地开发。生产部署用 vLLM 这一类。Windows 走安装包，Linux 用官网 `install.sh`（检查环境、下二进制、建用户和服务、拉起进程）。`ollama run qwen3:8b` 下载并运行；模型很大时把 model location 指到已有目录。LangChain 侧装 `langchain-ollama`，`ChatOllama(model="qwen3:8b")`，不在默认地址就加 `base_url="http://localhost:11434"`。之后同样是 `invoke`。

## 3. 结构化输出、模板、LCEL

对话可以直接要一段文字。生产里的中间结果要 JSON，下游要字段。两条路。

1. 提示词约束。Pydantic 定义 schema，交给 `JsonOutputParser`，`get_format_instructions()` 放进 system，再 `parser.invoke` 收成 dict。模型不够强时会幻觉：JSON 语法坏了，或字段对不上 schema。
2. 厂商的结构化输出。提示词里不必写「请输出 JSON」，API 自己约束。LangChain 收成 `with_structured_output(schema=某个 BaseModel)`，返回新的模型对象，`invoke` 的结果直接是该类型的实例。换 OpenAI 或 Gemini，只改模型怎么构造。

厂商原生形状：OpenAI 用 `chat.completions.parse(..., response_format=某个 BaseModel)`，结果在 `message.parsed`。Gemini 在 `generate_content` 的 config 里设 `response_mime_type="application/json"` 和 `response_json_schema`，再用 `model_validate_json`。

解析器知道名字即可，JSON 能覆盖大多数场景：`StrOutputParser`；`JsonOutputParser`、`SimpleJsonOutputParser`；`PydanticOutputParser`；`XMLOutputParser`；`CommaSeparatedListOutputParser`、`MarkdownListOutputParser`、`NumberedListOutputParser`；工具调用的 `JsonOutputToolsParser`、`JsonOutputKeyToolsParser`、`PydanticToolsParser`。

结构化输出约束的是模型自己回复的格式。工具调用约束的是它想执行的动作。要落库的字段用结构化输出或校验器收，要查外部系统再用工具。业务写入走工具和确定性节点，见第 7、12 节。

固定字符串换一个产品就要改代码。模板把变量留成占位符，调用时用字典填。`PromptTemplate` 是一条字符串，`from_template("讲一个关于{topic}的笑话")`，变量列表在 `input_variables`。`ChatPromptTemplate` 是一组带角色的消息，`from_messages` 后 `invoke(字典)`。输出是 `PromptValue`：同一份提示既能交给聊天模型，也能转成字符串或消息列表。

模型、提示词、解析器、检索器、编译后的 LangGraph，底层都实现 Runnable。Runnable 是可以调用、批处理、流式、变换和组合的工作单元。没有这层时，提示词用 `.format()`，模型用 `.generate()`，解析器用 `.parse()`，工具用 `.run()`，每接一个组件就要改调用。统一之后全是 `invoke`，再用管道接上。LCEL 就是用已有 Runnable 声明式地造出新 Runnable。造出来的东西叫链，链自己也是 Runnable。

```python
chain = prompt_template | llm | StrOutputParser()
chain.invoke({"topic": "人工智能"})
```

| 原语 | 行为 |
|---|---|
| `RunnableSequence` | 顺序执行，上一个的输出是下一个的输入。`a \| b` 就是它 |
| `RunnableParallel` | 同一份输入同时喂给多个 Runnable。同步用 `ThreadPoolExecutor`，异步用 `asyncio.gather`。每个分支的名字变成结果字典的键 |

字典就是并行，管道后面再接汇总。两条链同时跑，输出键名正好填进下游模板的占位符：

```python
map_chain = {
    "paragraph_1": paragraph_1_chain,
    "paragraph_2": paragraph_2_chain,
} | summary_chain
```

其余认得即可：`RunnableLambda` 把普通函数包成 Runnable；`RunnableBranch` 按输入做 if-else；`RunnablePassthrough` 原样传下去，用来在流水线里保留上下文或往输出里加键；`RunnableWithFallbacks` 失败时改走备用 Runnable。

复述时讲管道、顺序、并行和回退。组件名单留着读源码。

## 4. 从文件到 Chunk

模型有三类硬伤。知识滞后：预训练、微调和安全评估都很贵，新事实进不了权重。知识缺失：私有领域细节不在训练语料里。幻觉：错误陈述、编造事实、推理出错、复杂语境理解失败；来源包括训练数据里的错被学会、过度泛化、没学到深层含义、没见过的领域就编。没有方案能把幻觉清到零。金融和医疗里一次错误就可能是事故。

RAG 是生成时配上刚检索到的外部资料。私有知识库很大、又要靠模型回答时，微调和 RAG 是两条主路。LangChain 把 RAG 收成加载、切分、嵌入、存储、检索、生成。

| | 优点 | 代价 |
|---|---|---|
| 相对提示词工程 | 上下文和样本更丰富，用户不必把背景全部写进问题 | |
| 相对微调 | 时效性和可靠性更好改，换文档不用重新训练；业务数据不必写进权重 | |
| RAG 自己的代价 | | 每次都要查外部系统，延迟更高；塞进上下文的资料消耗 token |

两条流程：索引是加载、切块、嵌入、入库；检索生成是用问题取出相关块，和问题一起放进提示词再生成。在线那条链的顺序见 `03-数据与知识/05-RAG全流程.md`。

文件格式不统一，加载器把它们收成同一种 `Document`。所有加载器实现 `BaseLoader`：`load()` 一次拿全，`lazy_load()` 延迟逐个给。三个字段：`page_content`、`metadata`、可选 `id`。集成列表在官方 document loaders 页。

Markdown 是半结构化的。Unstructured 先按标题等结构切成 element，同一标题下再按空行切段落。`UnstructuredMarkdownLoader(..., mode="elements")`，依赖 `markdown`、`langchain_community`、`unstructured[md]`。

`.docx` 本质是 XML：`<w:p>` 是段落，`<w:r>` 是一段文本。层级比 Markdown 松，标题常常只是正文加了手工样式。`UnstructuredWordDocumentLoader` 的 `mode`：`single` 整个文件一个 Document，`elements` 按元素切。它对 Word 基本按换行切，认不出标题层级。层级重要时改用 MinerU，先得到 Markdown，再用 Markdown 加载器。

PDF 更难：扫描件、电子文本、混合件；单栏、双栏、竖排；页眉页脚、表格、公式、化学式、图片。要做文本提取、版面检测、表格和公式识别。MinerU 把 PDF 转成 Markdown、JSON，课程模型是 `opendatalab/MinerU2.5-2509-1.2B`。两阶段：先在下采样图上做全局版面分析，再对文本、公式、表格的原分辨率裁剪做细识别。支持 PDF、Word、PPT、图片，以及 OCR、公式、表格。可以 Docker 本地部署（`opendatalab/MinerU`），也可以走官网 API。API 两步：带 `MINERU_TOKEN` 向 `https://mineru.net/api/v4/file-urls/batch` 申请上传地址（`model_version` 可用 `vlm`），PUT 文件；再用 `batch_id` 轮询 `.../extract-results/batch/{batch_id}`，状态变成 `done` 后取 `full_zip_url`。

整篇直接塞进提示词不合适：无关段落会干扰生成，长上下文里相关信息夹在中间时利用率明显下降；模型有最大输入 token，太长会被截断。所以索引和检索的单位是 Chunk。

| 策略 | 做法 | 取舍 |
|---|---|---|
| 固定字符数或 token 数 | 数够就切 | 可能把句子切断 |
| 递归分隔符 | 按分隔符从粗到细切，同时卡住长度 | 课程采用的折中，尽量不切断句子 |
| 语义切分 | 相邻句子组成句组，嵌入后看余弦距离，距离分布的第 N 百分位当阈值，跳变大的地方切开，再合并过短的段 | 语义最完整，慢，块长度可能很不均 |

结构切分、父子块、句子窗口的取舍在 `03-数据与知识/05-RAG全流程.md`。`RecursiveCharacterTextSplitter` 是第二种。默认分隔符 `["\n\n", "\n", " ", ""]`，按顺序试，直到块足够小，因此优先保住段落，其次句子，最后词。中文材料把句号、问号、逗号加进列表。

| 参数 | 含义 |
|---|---|
| `separators` | 从粗到细的切分符 |
| `chunk_size` | 块的最大长度 |
| `chunk_overlap` | 相邻块重叠多少，保住跨界语义 |
| `length_function` | 怎么量长度，默认 `len`。换成 token 计数就按 token 切 |
| `add_start_index` | metadata 里记下这块在原文的起始位置 |

对 Document 列表用 `split_documents`。`len()` 数的是字符。中文里字符 512 和 token 512 不是同一个块，粗算见第 0 节。

## 5. 嵌入、向量库、Milvus

切完要变成向量，检索时和问题的向量比相似度。BERT 能出向量，但没为句子嵌入优化。Sentence-BERT 改了结构和预训练任务，句子向量可以直接用余弦相似度比。论文：https://arxiv.org/pdf/1908.10084

| 模型 | 机构 | 维度 | 序列长度 | 备注 |
|---|---|---|---|---|
| bge-large-zh | BAAI | 1024 | 512 | 开源，中文 |
| bge-base-zh | BAAI | 768 | 512 | 开源，中文 |
| bge-small-zh | BAAI | 512 | 512 | 开源，中文 |
| bge-m3 | BAAI | 1024 | 8192 | 开源，多语言，能同时出稠密和稀疏 |
| text-embedding-3-small | OpenAI | 1536 | 8192 | 多语言 |
| text-embedding-3-large | OpenAI | 3072 | 8192 | 多语言 |

`Embedding` 两个方法：`embed_documents` 给文档，`embed_query` 给问题。实现类包括 `HuggingFaceEmbeddings`、`OpenAIEmbeddings`。本地开源模型依赖 `sentence-transformers`、`langchain_huggingface`。

关系库擅长精确条件（时间、地点、型号）。按内容相似性找照片、商品、段落，要把对象放进向量空间，检索的是最相近的一批。图片、视频、商品向量化之后，就是以图搜图、相关推荐、相似商品。LangChain 给向量库一套标准接口，本地库和云库可以换。

| 库 | 特点 | 什么时候用 |
|---|---|---|
| FAISS | 稠密向量的相似性搜索和聚类 | 单机、离线 |
| Chroma | 轻量，API 极简 | 本地原型 |
| Pgvector | PostgreSQL 扩展 | 原型，或要和业务表放在一起 |
| Elasticsearch | 结构化、非结构化、向量放在同一套存储里 | 已经有搜索引擎，还要关键词和过滤 |
| Redis | 内存数据结构，支持向量搜索 | 已有 Redis，规模不大 |
| Milvus | 为向量搜索做的云原生库，从原型到十亿级 | 规模上去，要专门的稠密加稀疏和水平扩展 |

权限过滤和混合检索的要求，比「哪个库更流行」先决定选型。课程后文以 Milvus 为准。

搜索、插入、索引和压缩被拆成可并行的进程，查询节点、数据节点、索引节点可以各自纵向或横向扩展。数据组织是数据库、Collection、实体，对应库、表、行。Collection 是列固定、行可变的二维表。有哪些列、什么类型、什么索引，由 Schema 决定。

| 种类 | 类型 | 是什么 |
|---|---|---|
| 稠密 | `FLOAT_VECTOR` / `FLOAT16_VECTOR` / `BFLOAT16_VECTOR` / `INT8_VECTOR` | 浮点或 8 位整数列表。`FLOAT_VECTOR` 通常由 Transformer Encoder（如 Sentence-BERT）生成。BF16 指数范围接近 float32，尾数更短 |
| 稀疏 | `SPARSE_FLOAT_VECTOR` | 非零值加它的序号，表示关键词和权重 |
| 二进制 | `BINARY_VECTOR` | 0/1 列表 |

稀疏向量早期用 TF-IDF 这类词袋统计，现在也可以由模型直接学习。BGE-M3 一次编码能同时给 `dense_vecs` 和 `lexical_weights`；`convert_id_to_token` 把稀疏向量里的 id 变回 token。

标量字段用来存元数据，检索时做过滤：`VARCHAR`、`BOOL`、`INT8/16/32/64`、`FLOAT`、`DOUBLE`、`ARRAY`、`JSON`。Schema 规则：一个主键，最多四个向量字段，外加若干标量。主键只能是 Int64 或 VarChar。默认插入时要带主键；打开 `auto_id` 后由 Milvus 生成，插入数据里就不要再带主键。

索引是另建的加速结构，类型跟字段走。

稠密两种：

- HNSW（分层导航小世界）。多层图，底层是全部点，上层是抽样。搜索从顶层固定入口开始，在当前层贪心走向更近的邻居，到局部最近后降到下一层，底层再做一次细化。精度高、延迟低，分层图占内存。
- FLAT。查询向量和库里每条都比一遍，没有预处理。召回率 100%，最慢。

稀疏用 `SPARSE_INVERTED_INDEX`：倒排先找出包含查询 token 的文档，再算相似度。两种 metric：

- IP（内积）。两边都有的维度，权重相乘再相加。查询 `{27:0.7, 100:0.4}` 对文档 `{27:0.5, 100:0.3, 5369:0.6}`，得分是 `0.5×0.7 + 0.3×0.4 = 0.47`。
- BM25。对重合词加权，综合词频 TF、逆文档频率 IDF（出现该词的文档越少，IDF 越高）、文档长度归一化。

| 部署 | 场景 | 限制 |
|---|---|---|
| Milvus Lite | `pip install pymilvus[milvus-lite]`，本机轻量 | 只用 FLAT，不管建库时写了什么索引；只支持 macOS 和 Linux |
| Standalone | 单机 Docker，课程演示用这档 | |
| Distributed | Kubernetes | 生产集群 |

课程资料 `milvus_image.tar`，`docker load -i` 之后，Linux 用 `standalone_embed.sh start`，Windows Docker Desktop 用 `standalone.bat start`。图形客户端 Attu 用 token 连上去看数据。

建库三步：schema、index、`create_collection`。课程示例：`auto_id=True`；`id` 为 INT64 主键；`vector` 为 1024 维 `FLOAT_VECTOR`；`text` 为 VARCHAR；`metadata` 为 JSON；`sparse_vector` 为 `SPARSE_FLOAT_VECTOR`。稠密索引用 HNSW、metric `L2`；稀疏索引用 `SPARSE_INVERTED_INDEX`、metric `IP`。

插入：实体做成 `list[dict]`，字段对齐 schema，`client.insert`。课程流水线是 Word 加载、递归切分、BGE-M3 同时出稠密和稀疏、组装后插入。`auto_id` 打开时字典里不写 `id`。删用 `client.delete`，可以传 id 列表，也可以写过滤表达式，返回里的 `delete_count` 是删掉的条数。

向量检索四项：查询向量（维度必须和字段一致）、`anns_field`（比哪一列）、`limit`（TopK）、`metric_type`（`COSINE`、`L2` 或 `IP`，要和索引、向量语义一致）。支持精确 KNN 和近似 ANN。`client.search` 走单路。

混合检索把稠密和稀疏各做一路召回，再用重排序融合。重排序只重排已有候选。课程用 RRF，公式见第 0 节。代码是两个 `AnnSearchRequest` 交给 `client.hybrid_search`，`ranker=RRFRanker(k=60)`。

标量检索不算向量相似度，只按过滤条件返回。`client.query` 的 `filter` 可以写 `text like "%大模型%"`，也可以写 JSON 路径 `metadata["source"] like "%sample%"`。它的定位是配合向量检索做筛选。

生成阶段把命中文本拼进上下文。课程示例的系统提示要求：只根据上下文回答；上下文不够时固定回答「根据上下文无法回答该问题」。然后把上下文和问题一起作为 user 消息交给模型。

## 6. 检索错了先看哪一层

嵌入、切分、重排、引用是四件不同的事。

| 层 | 管什么 |
|---|---|
| 嵌入 | 把问题和文档放进同一个向量空间，快速召回一批候选 |
| 切分 | 候选的粒度。太大夹杂无关句子，太小把实体和表格切断 |
| 重排 | 在已经召回的小集合里重新排序，不扩大召回范围 |
| 引用 | 回答能点回原文，并且回答里的句子确实来自那一段 |

两段式是因为成本不同。第一段用稠密或稀疏检索，便宜，可以多召回一些。第二段用重排模型，更准也更慢，只吃前几十条。重排的延迟要单独预算。候选已经很少、或者时延预算很紧时，可以关掉第二段，并用评测看忠实度掉了多少。

稠密检索吃语义，稀疏检索吃关键词和实体。问「小细胞癌」却召回「细胞癌」，多半是向量近、词没对齐。这种错同时看三处：查询和文档的分词、元数据过滤、重排有没有把更精确的条目抬上来。混合检索加 RRF 是课程里的默认融合。图检索适合关系本身就是答案的问题，例如「这个零件被哪些流程引用」。

权限写进检索条件。先按用户、租户、密级滤掉看不见的块，再做向量检索。先召回全文、再在提示词里要求模型别说，挡不住。制造、车企还要加上项目、工厂、供应商这几维。

| 现象 | 先看 |
|---|---|
| 召回高，回答瞎编 | 生成约束和引用。召回本身先不动 |
| 召回低 | 切分、查询改写、索引 |
| 换了嵌入模型，当晚全错 | 向量空间已经对不上。切回旧模型和旧索引。重建完成、用同一套查询对过 Recall 之后，再切新索引 |
| 用户看到旧答案 | 索引有延迟。版本化索引、回答里带上文档时间，或在新索引就绪前继续读旧索引 |
| 专有名词搜不到 | 改写是否把原词换成了更通顺的词。专有名词原样保留 |
| 不该看的内容进了回答 | 权限有没有写进检索条件 |

没有命中时，拒答还是改用模型自身的知识，是产品决定，写进系统提示，并放进评测。知识库问答默认拒答，并说明库里没有。开放助手可以声明「以下不是来自知识库」。

离线指标分成两层。Recall@k、nDCG 看相关文档在不在前 k 条、排得靠不靠前。忠实度看生成的句子有没有被检索到的材料支持。

查询改写包括补全指代、拆成多个子查询、加上同义词。Agentic RAG 让模型自己决定要不要改写、换数据源、再检一次。朴素 RAG 是固定的「检索一次然后生成」。多一次检索就多一次延迟和跑偏。要有步数上限，并且每一步的 query 和命中都进 trace。

百万级文档先按租户、文档类型或目录路由到小索引，再在小索引里检索。

## 7. Agent、工具协议、MCP

固定的链走预定步骤。Agent 用 LLM 当推理引擎，决定采取什么行动、行动的输入是什么；行动结果再喂回去，由它决定继续还是结束。适合开放的、多步的问题：自己拆任务、选工具、用中间结果往下推。

| 组件 | 作用 |
|---|---|
| LLM | 推理、规划、理解 |
| Memory | 短期和长期记忆，以及快速把知识检回来 |
| Tools | 调 API、数据库等外部能力 |
| Planning | 拆任务、反思 |
| Action | 把决策真正执行掉 |
| 协作 | 多个 Agent 配合 |

`create_agent` 必填的只有 `model`。其余：`system_prompt`、`tools`、`response_format`（结构化输出的 schema）、`checkpointer`（短期记忆）、`middleware`（一组中间件，在各个阶段拦截并修改行为）。课程把中间件停在这一句。调用输入是 `{"messages": [{"role": "user", "content": "..."}]}`。

| | 副作用和容错 | 适合 |
|---|---|---|
| Chatbot | 多轮对话，很少改外部系统 | 问答 |
| Workflow | 预定状态机，分支固定。错一次就有资损 | 退款审批 |
| Agent | 模型循环选工具，按 observation 改计划 | 要探索的排查 |

也可以外层用固定流程守住合规，内层只让 Agent 做局部探索。

| 规划 | 行为 | 取舍 |
|---|---|---|
| ReAct | 边想边做 | 适应变化。步数和延迟难控 |
| Plan-and-Execute | 先给出计划再执行 | 方便并行和审计。计划容易过时 |

可分解、工具稳定的任务用 Plan-and-Execute。探索性任务用 ReAct。生产里常见的是短计划加上局部 ReAct，并加上步数、重复调用和费用的硬限制。

模型不执行工具。所有工具先变成 JSON Schema，跟问题一起送给模型。模型在助手消息里返回 `tool_calls`，每一项有 `id`、`name` 和 JSON 格式的 `arguments`。应用校验之后执行，再用 `role: tool` 的消息把结果送回，`tool_call_id` 必须对上那次调用。轨迹里三样东西分开记：thought 是推理痕迹，action 是工具名和参数，observation 是工具返回。日志按这三段对齐，才能分开看「选错了工具」和「工具结果没写回上下文」。

OpenAI 原生工具 JSON 包含 `name`、`description`、`parameters`（含 `properties`、`required`、`additionalProperties`），并可设 `strict: true`。一轮五步：带 `tools` 请求；把带 `tool_calls` 的助手消息追加进历史；按函数名找到实现，`json.loads` 参数并执行；追加 `role: "tool"`；再请求一次，由模型根据工具结果组织最终回复。

LangChain 用 `@tool` 装饰普通函数。说明文字来自装饰器的 `description` 或文档字符串。参数说明用 Pydantic `BaseModel` 加 `Field(description=...)`，传给 `args_schema`。`llm.bind_tools([get_weather])` 得到知道这些工具的新模型。`invoke` 之后看 `AIMessage.tool_calls`，里面有 `args` 和 `id`。执行用 `get_weather.invoke(args)`，再构造 `ToolMessage(tool_call_id=id, content=...)`，第二次 `invoke` 才是最终回复。接到 Agent 上时不用手写这个循环。

一次回复里可以有多个 `tool_calls`。没有数据依赖的读操作可以并行，有依赖的必须串行。错误要带错误码和模型能执行的下一步：重试、改参数或换工具。

| `tool_choice` | 含义 | 用在哪 |
|---|---|---|
| `auto` | 由模型决定 | 开放对话 |
| `required` | 至少调用一个 | 这一轮必须动手 |
| 指定函数名 | 强制走那一个 | 结构化抽取、必须查实时数据的那个节点 |
| `none` | 禁止调用 | 这一轮只生成 |

forced 只决定选不选工具。Schema 校验、权限和人工确认仍然要做。写操作仍然要服务端鉴权。更稳的入口是先分层：闲聊直接回答，明确业务进固定流程，目标开放再交给 Agent。

最小 loop：步数没到上限就调模型；有 `tool_calls` 就先做 Schema 校验再执行、把结果写回消息，否则返回最终答复。取消、重复签名和预算在循环里检查。

统一的工具定义里至少有：名字、参数 Schema、超时、重试策略、副作用标记（只读还是会写）、幂等键怎么生成。Schema 用服务端再校验一遍，模型和客户端各写一套就会漂移。

| 场景 | 做法 |
|---|---|
| 结果很大 | 先摘要、分页或只回模型做下一步需要的字段，再写进上下文。整页 HTML 或整表塞回去会爆窗 |
| 写操作 | 幂等键放在业务主键上，例如订单号加动作加一次请求的 id。续跑时同一个键不能写第二次 |
| 分页 | 模型决定要不要翻下一页，用目标字段有没有变化来判断。页码在涨、目标没变，是正常翻页 |
| 多个写操作 | 每一步可补偿。中间失败就按相反顺序补偿，或停在已成功的那一步等人处理 |
| 第三方限流 | 工具层排队，并把「稍后重试」这种结构化错误交回模型 |
| 描述写得差 | 描述里写清何时用、何时不用、参数单位。两个都能「搜」的工具，要分开「搜文档」和「打开网页」 |

动态注册工具要分信任等级。内置工具和租户自己上传的脚本不能进同一张可调用清单。Schema 改名或改字段时，旧 Agent 还在跑，要保留旧名字一个兼容期，或在网关上做映射。线上行为变了，要能回到上一版工具定义。

Skill 是装给业务方的能力包，里面有提示、数据和它依赖的工具。Tool 是运行时真正执行的契约。装一个外部 Skill 之前要检查：它声明了哪些工具、会不会写、数据出不出租户、Schema 和现有工具冲不冲突。

课程用 Tavily 演示搜索：`TavilySearch(max_results=5)`，Key 放环境变量。多步工具用 `agent.stream(...)` 看进度。要看每步耗时和完整输入输出，设 `LANGSMITH_TRACING=true` 和 `LANGSMITH_API_KEY`，代码不用改。记录默认进 `default` 项目，`LANGSMITH_PROJECT` 指定别的项目，不存在会自动建。LangSmith 是调试、测试、评估和监控平台。

MCP（Model Context Protocol）把「模型和外部工具、数据源怎么说话」收成一个协议。工具提供方集成一次，就能被任何兼容 MCP 的宿主使用。类比是 USB-C。传统插件通常绑死在某一个应用的进程里，换宿主就要再写一遍。

| 角色 | 做什么 |
|---|---|
| MCP 主机 | AI 应用本身，管一个或多个客户端 |
| MCP 客户端 | 维持连接，发现并请求资源、工具，管理连接生命周期 |
| MCP 服务器 | 向客户端暴露工具、资源和提示模板 |

| 传输 | 场景 |
|---|---|
| Stdio | 标准输入输出。本机子进程，适合开发者和可信的本地文件服务。没有独立的网络鉴权面，留在本机 |
| Streamable HTTP | HTTP POST 和 GET。服务器可用 SSE 把多条消息流回来，支持服务端到客户端的通知，也支持 Bearer、API Key、自定义头。才能谈租户和工具级 ACL，复杂依赖留在服务器 |
| SSE | 早期的 HTTP + Server-Sent Events，新系统用 Streamable HTTP |

一次调用：握手和能力声明，宿主按配置拉起服务器（常常是子进程），记住工具名字和说明，此时不执行工具代码；用户提问，宿主把问题和工具说明书一起送给模型；模型决定要不要调、调哪个；宿主用 JSON-RPC 发给服务器，驱动和复杂逻辑都留在服务器；结果送回宿主，再交给模型生成下一步。

Python SDK 用 `mcp` 包的 `FastMCP`：`@mcp.tool()`、`@mcp.resource("greeting://default")`、`@mcp.prompt()`。`mcp.run(transport="stdio")` 走标准流；`transport="streamable-http"` 默认听 `127.0.0.1:8000`，host 和 port 可在 `mcp.settings` 里改。客户端都是先建立传输，再 `ClientSession`，然后 `initialize()`。之后才是 `list_tools` / `call_tool`、`list_resources` / `read_resource`、`list_prompts` / `get_prompt`。Stdio 用 `StdioServerParameters`（`command` 是解释器，`args` 是服务器脚本）包进 `stdio_client`。HTTP 用 `streamable_http_client(url="http://127.0.0.1:8000/mcp")`。

接到 LangChain：`MultiServerMCPClient`。配置 JSON 里的 `type` 要改成 `transport`。`await client.get_tools()` 收成 LangChain 工具，传给 `create_agent`。这个客户端只有异步接口，所以 Agent 用 `ainvoke`。每个工具设 `handle_tool_error`，工具抛错时返回一段说明，避免整次 Agent 退出。示例可以接魔搭上已经部署好的服务（如 12306），也可以用自己的函数计算部署。

MCP 和企业已有的 API 网关并存：网关继续做鉴权、限流和审计，MCP 只暴露已经过网关的那一组工具。

## 8. 三层记忆

没有 checkpointer 时，每次 `invoke` 都是新的消息列表。`create_agent(..., checkpointer=InMemorySaver())` 底层就是 LangGraph 的检查点。隔离单位是 `thread_id`，调用时放进 `config = {"configurable": {"thread_id": "abc123"}}`。同一个 id 共用一条消息历史；新会话用新 id。`InMemorySaver` 存在进程内存里，进程退出就没了；要跨进程保留，换 `SqliteSaver`。两次调用要记住，必须是同一个 id。课程示例里第二次若写成了另一个 id，按这个规则不会记得第一次。

`thread_id` 只解决这一次会话的消息。任务进行中的槽位和跨会话的画像要分开存，过滤器和寿命也分开。

| 层 | 存什么 | 怎么隔离 |
|---|---|---|
| 短期 | 会话消息 | 一个 `thread_id` 一条历史，检查点可恢复，会话结束可过期 |
| 工作记忆 | 可校验的槽位：意图、实体、待确认项、已用预算 | 属于这一次任务。结束时丢掉，或压成摘要。推理草稿限制长度，不进长期存储 |
| 长期 | 用户或租户的画像、已确认的事实 | 单独的库。检索必须带 `tenant_id`。TTL 和权限过滤与会话消息不同 |

上下文放不下时，用滑动窗口加上结构化摘要。摘要里留下实体、已经作出的承诺、还没填的槽位。压完用几道探针题问这些约束还在不在。只看摘要变短了多少，会把「还不能退款」这类限制丢掉。工具返回的大结果放在外面，上下文里留摘要和指针。网页和工单原文不直接写进长期记忆。

长期记忆带版本和置信度。写入前做冲突检测。用户可以纠正，也可以按条遗忘。记错了用回放集看污染范围，按版本回滚。多租户查询强制带租户条件，并有越权用例。向量库上的 metadata 过滤同样不能省。

## 9. 最小的图、状态、Reducer

五步：定义状态，写节点函数，用状态构造 `StateGraph` 并添加节点和边，`compile()` 得到可调用的图，`invoke`。

课程的例子是问答：拿到问题后，知识库检索和联网搜索同时做，两边都到了再汇总。状态是 `TypedDict`：`query`、`rag_result`、`web_search_result`、`final_answer`。两个搜索节点都从 `START` 拉边，都再连到汇总节点，汇总连到 `END`。从 `START` 分出两条边，就是同一步并行。节点返回的是自己改过的那几项，例如 `{"rag_result": ...}`。`add_node` 不另起名字时，节点名就是函数名。

`START` 是 `"__start__"`，表示把用户输入送进图，用来指定谁先跑。`END` 是 `"__end__"`，这条边走完就停。两者都是图里的特殊节点。`START` 跑完也会落一个检查点。

状态是整张图的目标，也是节点允许改的数据。先定状态，再写节点。

| 写法 | 特点 |
|---|---|
| `TypedDict` | 给字典的键标类型，reducer 也标在键上。课程推荐 |
| Pydantic `BaseModel` | 运行时校验，静态检查也能推类型 |
| `@dataclass` | 标准库数据容器 |

`StateGraph` 有三个 schema。`state_schema` 是图内部的完整状态，必填。`input_schema` 是调用方允许传入的键，省略时等于内部状态。`output_schema` 是调用返回的键，省略时同样等于内部状态。这样对外只暴露 `query` 进、`final_answer` 出，中间的检索结果留在图里。多传了 schema 里没有约定的输入键，不会变成合法输入。

节点函数的注解还可以写成另一份更窄的类型，表示这个节点只声明自己关心的字段。课程把这叫做节点间的数据隔离。真正写回图的，仍然是返回字典里的增量，并且这些键要能和 `state_schema` 合并。

每个节点返回的是增量，不是新的完整状态。某个键怎么从旧值变成新值，由这个键自己的 reducer 决定。reducer 接收 `(left, right)`：左边是当前全局值，右边是节点刚写出的值。

| 种类 | 行为 |
|---|---|
| 不写 reducer | 覆盖。没返回的键保持原样 |
| `operator.add` | 由类型决定。`list` 追加，`str` 拼接，`int` 相加。并行节点写同一个键时靠它汇总 |
| 自定义函数 | `(left, right) -> merged`。消息场景里，左边是已有消息，右边是这个节点新产生的消息 |
| `add_messages` | `langgraph.graph.messages` 里的内置 reducer，专门合并消息列表 |

挂法是 `Annotated[list[int], operator.add]`。并行时两个节点都从 `START` 出发、都连到 `END`，各自返回一段列表，`operator.add` 会把两段都接在初始值后面。字符串、整数同样：初始 `"Say: "` 接上 `"Hello "` 和 `"World!"`；初始 `10` 加上 `5` 和 `3`。

默认覆盖的例子：初始 `{"foo": 1, "bar": ["hi"]}`，一个节点只写 `foo=2`，另一个只写 `bar=["bye"]`，结果是 `foo` 被换成 2，`bar` 被换成 `["bye"]`。

返回字典里只放这个节点改过的键。把整个 `state` 改完再返回会出两种问题：没有 reducer 的键无法合并，直接抛异常；有 reducer 的键会被算进这次更新，顺手把不属于自己的键带出去，数据会被多合并一次。并行的搜索节点各自只返回自己的结果键；汇总节点只返回 `final_answer`。

## 10. 检查点、快照、Pregel

`invoke` 的默认行为是先做一个空状态，再把这次传入的初始值合并进去，然后跑图。一次性任务这样即可。两类场景会丢进度：同一会话多次调用时，第一次写入的 `messages` 第二次不存在，因为又从一个空列表开始；跑到中间某个节点抛错，已经成功的节点不想重算。两边都靠把状态存下来，下次按同一个 `thread_id` 取回来。同一个 Agent 会有多用户、单用户多会话，所以存储必须带这个 id。

接法三步：创建 checkpointer；`compile(checkpointer=...)`；调用时传入 `config={"configurable": {"thread_id": "..."}}`。`create_agent` 底层就是一张图，把 `InMemorySaver` 传进去，效果和自己 `compile` 一样。生产用数据库。课程用 SQLite：`pip install langgraph-checkpoint-sqlite`，`sqlite3.connect(path, check_same_thread=False)`，再 `SqliteSaver(conn)`。同一个 `user_1_session_1` 上，第二次问「适合出去玩吗」能看见第一次查过的天气。

断点续跑：节点修好之后，`invoke(None, config=原来的 config)`。`None` 表示不要新的初始状态，用这个 `thread_id` 上一次留下的检查点继续。第一次失败前已经成功的节点写进库，恢复时不会被当作全新输入再跑一遍。

有检查点之后才能回答状态是什么时候写下的。都要 `thread_id`：`get_state(config)` 返回最近一个时间步的快照；`get_state_history(config)` 返回全部时间步的迭代器，按时间倒序。每条是 `StateSnapshot`。

| 字段 | 含义 |
|---|---|
| `values` | 这一步的状态值 |
| `next` | 下一步超步要执行的节点名，恢复时靠它知道从哪继续 |
| `config` | 取到这条快照所用的配置 |
| `metadata` | 这条快照的元数据 |
| `parent_config` | 父快照的配置，没有则为空 |
| `interrupts` | 这一步尚未处理的中断 |

`compile()` 把逻辑图变成一个 Pregel 实例，管从开始到结束的整次运行。Actor 就是节点，类是 `PregelNode`，实现 Runnable。每个 Actor 订阅一些通道、写入一些通道。Channel 是 Actor 之间的通信，每个通道有值类型、更新类型、更新函数。更新函数收下一批更新，改掉通道里存的值。边就是在声明：这个节点订阅哪些通道，跑完写哪些通道。

节点在这一步被选中，是因为自己订阅的通道在上一步被写过。传统 DAG 要等所有上游边都完成才启动，选中条件不一样。

执行单位叫超步，课件里的超级步骤就是它。一个超步三阶段：

1. Plan。决定这一步跑哪些 Actor。第一步选订阅了特殊输入通道的；之后选订阅了「上一步被更新的通道」的。
2. Execute。选中的 Actor 并行跑，直到全部完成、有一个失败，或超时。
3. Update。用这一步写出的值更新通道。

超步反复做，直到没有 Actor 被选中，或步数到达上限。

课程的五节点图：

```text
step -1  START 把输入写进通往 a 的通道，并落检查点
step  0  a     写通往 b 和 c 的通道
step  1  b ∥ c
step  2  b_2 ∥ d
step  3  d     再跑一次，因为 b_2 又写了通往 d 的通道
```

`d` 会执行两次，是因为它的通道被写了两次。编译后的图上能看 `graph.channels`、`graph.nodes`，以及某个节点的 `triggers`（订阅）和 `writers`（写入）。

## 11. 节点、缓存、重试、流、人审、边

节点一般是普通 Python 函数，同步或异步都可以。三个参数由运行时注入：`state` 是业务状态；`config` 是 `RunnableConfig`，里面有 `thread_id`，也可以放调用时带上的其它配置，例如 `user_id`；`runtime` 是 `Runtime`，`context` 是调用时传入的依赖（模型、数据库），另外还有 `store`、`stream_writer`。`config` 和 `runtime` 用关键字传入，签名里的顺序可以调换。

依赖不要写死在节点里。`invoke(..., context={"llm": ..., "db": ...})`，节点里用 `runtime.context["llm"]` 取。和某次调用相关、但不是业务状态的配置放 `config["configurable"]`。进度不必写进状态：`runtime.stream_writer({"status": "thinking"})` 把自定义数据送到图外，只有流式模式 `custom` 收得到。

同一个节点、同一份输入、缓存没过期，就不再计算。编译时给存储：`langgraph.cache` 里有内存、Redis、SQLite，`compile(cache=InMemoryCache())`。节点上给策略：`add_node(..., cache_policy=CachePolicy(ttl=10))`。`ttl` 单位秒，不写则永不过期。`key_func` 默认用 pickle 对输入做哈希。缓存键看的是节点输入，不是线程 id。课程演示一个睡 5 秒的节点：第一次 `x=5` 真的算；第二次换了 `thread_id` 但输入仍是 `x=5`，10 秒内直接拿缓存。

`add_node(..., retry_policy=RetryPolicy(...))`。`RetryPolicy` 是命名元组：`max_attempts` 是总共最多尝试几次，`retry_on` 是哪些异常才重试。默认策略会重试一般异常，但这些不重试：`ValueError`、`TypeError`、`ArithmeticError`、`ImportError`、`LookupError`、`NameError`、`SyntaxError`、`RuntimeError`、`ReferenceError`、`StopIteration`、`StopAsyncIteration`、`OSError`。课件里故意抛 `ValueError` 的节点，即使写了 `max_attempts=3`，也不会被默认策略再试。普通 `Exception` 会重试：演示里前两次失败，第三次成功。

`invoke` 要等整张图结束才返回最终状态。图实现了 Runnable，所以有 `stream` / `astream`。对用户的出口是 SSE。

| `stream_mode` | 每次给出什么 |
|---|---|
| `values` | 某个节点结束后的完整状态 |
| `updates` | 该步的增量。同一步有多份增量就分多次吐。元素是 `{节点名: 该节点返回值}` |
| `custom` | `stream_writer` 推出来的自定义数据，不进状态。用来报「正在检索」 |
| `messages` | 任何调用了 LLM 的节点里，模型的流式片段。元素是 `(token chunk, metadata)`，`metadata` 里有 `langgraph_node` |
| `debug` | 调度、输入输出等全部调试事件 |
| 多种模式的列表 | 例如 `["updates", "custom"]`。元素变成 `(mode, data)` |

在节点任意位置调用 `interrupt(payload)`，执行停在这里，payload 随着结果离开图。必须有 checkpointer，否则停住的状态无处可放。人处理完，用同一次配置再 `invoke`。课程的例子是转账前审核：`compile(checkpointer=InMemorySaver())`，调用带固定 `thread_id`；第一次 `invoke` 停住，`result["__interrupt__"][0].value` 就是给用户看的审核数据；第二次 `invoke(Command(resume=用户的决定), config=同一个 config)`。`resume` 的值回到 `interrupt(...)` 的返回值，可以是 `bool`，也可以是带 `approved`、以及改过的收款人、金额、备注的字典。节点根据这个返回值写字段，后面的执行节点再决定真转还是取消。

恢复时，有 `interrupt` 的函数会从头再执行一遍。`interrupt` 前面的写库、调外部 API 会再跑一次。这些操作要做成幂等的，或者挪到单独的节点里。

普通边 `add_edge(源, 目标)`。条件边是一个路由函数，看当前状态决定下一步去哪：`add_conditional_edges(源节点, 路由函数, 路径映射)`。路由函数的返回值如果是别名，映射表把它变成真实节点名；也可以直接返回节点名或 `END`。课程的例子：`value` 为偶数去 B，奇数去 C。边的本质仍是第 10 节的通道订阅和写入。普通边直接指定下一个节点，条件边调用函数决定接下来去哪个或哪些节点。

条件边可以指回前面的节点，图就有了环。典型的 ReAct 就是模型节点和工具节点互相指，直到模型决定不再调工具。课件的计数环：`count >= max_count` 时路由返回 `END`，否则回到下一个节点。

环可能停不下来。`recursion_limit` 放在 `invoke` 的 config 里，限制的是超步数量，默认 25。超过仍没自然结束，抛 `GraphRecursionError`。这是安全阀，业务上的停止条件仍写在路由函数里。限制设得很小、而循环次数设得很大时，会先撞上这个异常。

条件边可以让模型决定下一跳，但下一跳必须落在白名单里。非法输出就重试，或进入兜底节点。边表放进配置，每种 observation 到边的映射都有单测。退款、支付这类关键边仍用确定性条件。

## 12. 运行时：续跑、停机、并行、发布

入口先鉴权。然后组装这一次的提示：系统指令、工具说明书、历史和检索结果。模型路由选定模型，解析 `tool_calls`，按权限执行，把状态和 trace 写下来，再决定继续循环、挂起等人，还是结束。短对话走同步 loop；要等外部系统很久的，改成队列里的异步任务，用同一份会话状态接上。低延迟对话用同步 loop。多段等待、长任务用事件和队列。可以同步开场、异步收尾。

硬限制、检查点、取消令牌和工具的副作用标记都要在这条链上。人审是挂起，恢复后从挂起点继续。权威状态在服务端。前端只持有会话 id，停止按钮只停界面不算停完。

模型进出和任务循环分成两层。网关管鉴权、选模型、流式、限流、计量和缓存。Harness 管循环、工具执行、人审和恢复。只转发云厂商接口、没有计量和追踪的，仍是反向代理。自建推理还要管调度、KV Cache 和批大小。只接云 API 时，把这层讲成网关。

缓存分精确键和语义键。两边的键都带上租户、权限范围和模型。命中之后仍做 ACL。用户私有数据、价格库存、写意图默认不进缓存，或 TTL 极短。带工具的对话只缓存没有副作用的答案。错答要能按条剔除。命中率和错答率一起看。

费用在入口按模型单价预留，上游返回 usage 之后实扣，失败和取消退回预留。流式在 `done` 时结算，记下供应商请求号用来对账。并发扣减用预留、提交、回滚。按租户和项目出成本，和成功率放在同一张报表里。

每步之后把续跑必需的状态序列化：消息、目标、还没写回的工具结果、步数、token 或费用预算、挂起点。恢复源是检查点。trace 用来排障，要脱敏。恢复前对一下图的版本，版本对得上才从这条检查点继续。

中断之后先看副作用有没有发生。已经写成功、并且带了幂等键，走续跑。搞不清写没写成功，先查执行凭证再决定。用户取消之后算不算失败，要产品先定义。

等人补充信息时进入 wait：检查点留着，下一轮消息或回调来了再醒，同时设 TTL 和提醒。前端展示待填的槽位。`interrupt` 所在函数恢复时会从头再执行，所以挂起前的写操作要么幂等，要么挪到单独节点。

`recursion_limit` 只限制超步数量。生产上的停止条件要更多：

| 条件 | 怎么判 |
|---|---|
| 步数 | 常见上限 8 到 20，按任务单独定 |
| token、费用、墙钟 | 按租户配额，超了就停 |
| 重复调用 | 同一工具加同一组参数，连续 2 到 3 次就停 |
| 无进展 | 对规范化后的工具签名、检索 query，或订单号、金额这类目标字段做指纹。连续几步没变化就判空转，然后换工具、追问或停止 |

分页翻页要用目标字段的变化来判断。页码在涨、目标没变，是正常翻页。超限之后转人工，或回一句固定话术。看板上要有强制终止率和无进展触发率。

用户点停止，或立刻再发一条，要作废当前请求代号、发起下一个。界面只采纳代号等于当前值的片段。服务端不能只靠连接断开：前面有反向代理时，断开常常到不了推理。取消令牌从入口下传到占着 GPU 的那一层，按 token 或调度步检查，命中就把请求移出批次并释放 KV Cache。沙箱里还要杀掉进程组或微虚拟机、摘掉网络。已经发生的外部写靠幂等或补偿。

没有数据依赖的只读工具可以并行，有依赖的必须串行。汇合时用「全部落定」：成功的子集和失败的错误码一起交回模型，独立工具可以单独重试。每个调用有自己的超时和取消，外面再加一个总超时。关键路径可以短路。子任务各自有预算，一个烧光不能拖垮整单，回传用摘要。

模型节点不做业务提交。写库和支付放在确定性节点里，可回滚或带幂等键。模型输出先经过校验，再进入写路径。失败时的补偿要事先写明。

任务切不开，就一个 Agent 加工具。能切开，再拆规划、执行、审核。共享状态用受限的黑板或消息，冲突用监督者或投票，汇总用摘要。循环讨论要有轮次上限和重复论点检测。子 Agent 另加深度上限和子预算，只回摘要。超预算就收束，或升级到人。

图本身要版本化。两套编排同时在线时，按租户或用户哈希分流，看板上对比成功率、成本和延迟。放量前用影子流量比指标，保留一键回到上一版图的能力。

平台上三件是运行时的钩子：工具执行前后要有拦截点（跑权限检查、跑测试）；评测要能拿到每步的 action 和 observation；Worker 按任务隔离，脏任务不要和在线对话挤在同一组进程里。

## 13. 评测门禁

单次模型评测看的是一段文本好不好。Agent 评测看三层：工具选得对不对、轨迹里的关键步骤在不在、任务有没有做完。业务以任务完成为准。工具选择准确率用来查描述和路由。两者冲突时先保任务完成，持续选错再改工具说明。

黄金轨迹是标好的工具序列和关键断言，带版本。产品改了就修订这条轨迹并重跑。离线评测用模拟器：订单这类对象做成有限状态，非法操作返回和线上一致的错误码。真打第三方又贵又飘。模拟器把鉴权放宽，线上才会露出越权。

提示词、模型、工具变更走同一条：版本化，评测不过不发布，灰度或影子流量对照成功率、成本和安全拒答，保留一键回到上一版。PR 跑冒烟、契约和一小套轨迹；夜间跑全量。上线前的集合至少有主路径、该拒答的边界、注入和越权、工具失败。

线上坏例子的闭环是：采样，按检索、路由、工具、生成、产品预期归类，修对应模块，看复发率。P0 进每次发布的冒烟，其余进夜间全量。每步有主人和时间。只改提示词、不改工具契约，同类坏例还会回来。

离线金标很好、换模型掉点，按这个顺序查：评测样本和线上分布是不是一批人；工具 JSON 和对话模板是否还兼容，不兼容就先降成只读或转人工；解码是否把参数截断，tokenizer 是不是这只模型自己的。先有归因，再决定要不要换回去。

人工介入率要和风险等级一起看。外发、支付、改价、删除必须确认，这一档的介入率下降要能对上策略变更。自动放行的单子按比例抽检。介入率单独下降、自动路径的错误率上升，视为指标被刷。

运行时交给评测的是每步的 action、observation、当时的提示词版本、模型版本、工具版本，以及能按同一条轨迹重放的入口。CI 用同一组钩子跑冒烟。
