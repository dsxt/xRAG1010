# LangChain 与 LangGraph（课件阅读稿）

> 口径：2026-12-11。本文件由尚硅谷《大模型技术之 LangChain》V1.0.2 与《大模型技术之 LangGraph》V1.1.0 两份课件稿合并而成。两门课是同一套课件的前后两段，合并后只保留一份。
> 分工：**本文件是课件阅读稿**。对外口述在第三部分，API 在第四部分。跨层工程口径看 `01-agent运行时.md` 与 `04-Agent架构/01`、`03`、`04`。
> 合并说明：原两篇的章节标题各降一级（`##` → `###`），内容未改动。

---

## 第一部分：LangChain


> 来源：尚硅谷《大模型技术之 LangChain》V1.0.2。这是阅读稿，示例只保留调用关系和参数，密钥用环境变量名。第 5.4 节是记忆分层，第 6 节是对照面试题补的工具协议和检索约束。LCEL 留着读源码，面试主答不背组件名单。

LangChain 是 2022 年 10 月由 Harrison Chase 发起的开源框架，用来开发由大语言模型驱动的应用：Agent、问答、文档搜索。它比 ChatGPT 公开发布还早大约一个月。

直接调各家 API 也能做应用。框架解决的是三件事：少写各厂商出入参的适配；换模型时调用方式不变；Agent、检索、提示词、输出解析有现成组合方式。业务代码因此可以停在「组流程」，少停在「对接某家 SDK」。

- 仓库：https://github.com/langchain-ai/langchain
- 文档：https://docs.langchain.com/oss/python/langchain/overview
- API：https://reference.langchain.com/python/langchain/

课程环境是 Python 3.12 虚拟环境，依赖放在课程资料的 `requirements.txt`。某节要新包时，再单独安装。

### 1. 包和四块能力

| 包 | 作用 |
|---|---|
| `langchain` | 构建 LLM 应用的主入口 |
| `langchain-core` | 核心接口和抽象，Runnable 在这里 |
| `langchain-openai`、`langchain-deepseek` 等 | 某个模型或工具的集成包。文本模型、工具、文档加载、向量库都走集成包 |
| `langchain-mcp-adapters` | 把 MCP 工具接进 LangChain / LangGraph |
| `langchain-text-splitters` | 文档切分 |
| `langchain-tests` | 校验集成包实现的标准测试 |
| `langchain-classic` | 1.0 之前的遗留实现 |

逻辑上分成四块：

| 模块 | 做什么 |
|---|---|
| Model I/O | 管输入和输出。Format 用模板整理输入，Predict 调用模型，Parse 把输出收成 JSON 等稳定结构 |
| Chains | 把多个组件串成一条可调用的链 |
| Retrieval | RAG。先检索外部资料，再交给模型生成 |
| Agents | 模型自己决定下一步，并调用工具 |

课程后半的判断：Agent 流行之后，框架重心从一次性的 Chain 转到可循环的 Agent，新写法用 LangGraph。Chain 和 LCEL 仍要认得，读源码时会碰到。

### 2. Model I/O：把模型调用统一掉

Model I/O 就是三步：准备输入、调用模型、解析输出。

#### 2.1 平台和密钥

课程提到的接入方：CloseAI（国外模型代理）、OpenRouter、阿里云百炼、百度千帆、硅基流动。用法都是注册后拿 API Key 和 Base URL。

密钥不要写进代码，也不要放进 git。两种放法：

- 项目用 `.env`，`python-dotenv` 的 `load_dotenv()` 读入，再用 `os.getenv`。适合正式项目。
- Windows 全局环境变量。适合学习时反复用同一组 Key，省得每个脚本都 `load_dotenv`。

`.env` 里常见两项：`OPENAI_API_KEY`、`OPENAI_BASE_URL`。

#### 2.2 不经过 LangChain 时，各家怎么调

多数国产和开源模型兼容 OpenAI 的调用形状，所以 OpenAI SDK 是默认入口。复杂能力（结构化输出等）各家参数仍不一样，这正是后面要包一层的原因。

两套 OpenAI API：

| API | 位置 | 要点 |
|---|---|---|
| Chat Completions | `client.chat.completions.create` | 经典接口。`model` + `messages`，结果在 `choices[0].message.content` |
| Responses | `client.responses.create` | 2025 年中的新接口。可带服务端内置工具（如 `web_search`），也可由服务端维护短期状态。文本在 `response.output_text` |

Gemini 不走这套 SDK，用 `google-genai`：`genai.Client` 配 `api_key` 和 `http_options.base_url`，再 `models.generate_content`。

#### 2.3 用 LangChain 调模型

步骤固定：构造 ChatModel，传入字符串或消息列表，再解析返回值。

两种构造方式等价。`init_chat_model` 内部就是去调对应集成包里的类。

```python
from langchain.chat_models import init_chat_model

llm = init_chat_model(
    model="gpt-4o-mini",
    model_provider="openai",
    base_url=os.getenv("OPENAI_BASE_URL"),
    api_key=os.getenv("OPENAI_API_KEY"),
)
resp = llm.invoke("你好")   # AIMessage，正文在 resp.content
```

等价写法是 `from langchain_openai import ChatOpenAI` 后直接实例化。DeepSeek 用 `langchain-deepseek`，换厂商只换这一处。不传 `base_url` / `api_key` 时，初始化也会去读同名环境变量。

`init_chat_model` 要记住的参数：

| 参数 | 含义 |
|---|---|
| `model` | 模型名，如 `gpt-4o-mini` |
| `model_provider` | 厂商，如 `openai` |
| `base_url` | 请求打到哪 |
| `api_key` | 身份校验 |
| `temperature` | 越大越随机，越小越稳定。背后是采样 |
| `timeout` | 取消前最多等多少秒 |
| `max_tokens` | 限制这次回复的 token 数 |
| `max_retries` | 失败后最多重试几次 |

Token 是模型处理的最小单位，按 token 计费，生成也是一个 token 一个 token 往外吐。课程给出的粗算：1 个中文 token 大约 1 到 1.8 个汉字，1 个英文 token 大约 3 到 4 个字母。可视化工具：OpenAI Tokenizer、百度智能云 Tokenizer。

#### 2.4 传入什么、怎么调用

只生成一次、不保留历史时，可以直接传字符串。要表达角色和历史，传消息列表。四种消息：

| 类型 | 谁在说话 |
|---|---|
| `SystemMessage` | 系统指令：人设、语气、回答规范 |
| `HumanMessage` | 用户。可带额外元数据 |
| `AIMessage` | 模型回复。除文本外还有工具调用、token 用量 |
| `ToolMessage` | 工具执行结果。只在工具调用里出现 |

同一条消息还有两种简写，和消息类等价：

- 元组：`("system", "...")`、`("user", "...")`
- 字典：`{"role": "system", "content": "..."}`

调用方式四套，名字在后面所有 Runnable 上重复出现：

| 方法 | 作用 |
|---|---|
| `invoke` / `ainvoke` | 一次输入一次输出。异步用 `ainvoke`，生产里用来提高并发 |
| `stream` | 返回迭代器，按 chunk 打印就是打字机效果，读 `chunk.content` |
| `batch` | 一组输入并行发出、统一收回。同步实现底层用线程池 |

#### 2.5 本地模型：Ollama

Ollama 把下载、启动和本地推理包成一套，底层跑的是 llama.cpp，模型文件是 GGUF。Qwen、DeepSeek 要先有对应的 GGUF，不是 Ollama 自己实现了一套 LLaMA 推理。课程的定位：适合原型和本地开发。生产部署用 vLLM 这一类框架。

安装：Windows 走安装包，Linux 用官网的 `install.sh`（检查环境、下二进制、建用户和服务、拉起进程）。`ollama run qwen3:8b` 下载并运行。模型很大时，把 Ollama 的 model location 指到已有的模型目录再运行。

LangChain 侧安装 `langchain-ollama`，用 `ChatOllama(model="qwen3:8b")`。服务不在默认地址时加 `base_url="http://localhost:11434"`。之后同样是 `invoke`。

#### 2.6 把自然语言收成结构

对话可以直接要一段文字。生产里的中间结果通常要 JSON：下游要字段，不能靠人眼从句子里抠。

两条路：

1. 提示词约束。用 Pydantic 定义 schema，交给 `JsonOutputParser(pydantic_object=...)`。`get_format_instructions()` 放进 system 消息，模型按说明输出，再用 parser 的 `invoke` 收成 dict。模型不够强时会幻觉：JSON 语法坏了，或字段对不上 schema。
2. 厂商的结构化输出。提示词里不必写「请输出 JSON」，API 自己约束。OpenAI 用 `chat.completions.parse(..., response_format=某个 BaseModel)`，结果在 `message.parsed`。Gemini 在 `generate_content` 的 config 里设 `response_mime_type="application/json"` 和 `response_json_schema`，再用 `model_validate_json`。

LangChain 把第 2 条收成一个方法。ChatModel 都有 `with_structured_output(schema=某个 BaseModel)`，返回一个新模型对象，`invoke` 的结果直接是该类型的实例。换 OpenAI 或 Gemini，只改模型怎么构造，解析代码不动。

`langchain_core.output_parsers` 里还有一批解析器。JSON 能覆盖大多数场景，其余知道名字即可：

- 字符串：`StrOutputParser`
- JSON：`JsonOutputParser`、`SimpleJsonOutputParser`
- Pydantic：`PydanticOutputParser`
- XML：`XMLOutputParser`
- 列表：`CommaSeparatedListOutputParser`、`MarkdownListOutputParser`、`NumberedListOutputParser`
- 工具调用：`JsonOutputToolsParser`、`JsonOutputKeyToolsParser`、`PydanticToolsParser`

#### 2.7 提示词模板

固定字符串换一个产品就要改代码。模板把变量留成占位符，调用时用字典填进去。

常用两个：`PromptTemplate`（一条字符串）和 `ChatPromptTemplate`（一组带角色的消息）。输入是字典，键就是占位符；输出是 `PromptValue`。它存在的理由是同一份提示既能交给聊天模型，也能转成字符串或消息列表。

```python
chat_prompt_template = ChatPromptTemplate.from_messages([
    ("system", "你是一个专业的评论员"),
    ("human", "请评价{product}的优缺点，包括{aspect1}和{aspect2}。"),
])
messages = chat_prompt_template.invoke(
    {"product": "iPhone 15", "aspect1": "性能", "aspect2": "外观"}
)
```

`PromptTemplate` 用 `from_template("讲一个关于{topic}的笑话")`，变量列表写在 `input_variables`。

### 3. Runnable 和 LCEL

模型、提示词、解析器、检索器、编译后的 LangGraph，底层都实现 Runnable。Runnable 是可以调用、批处理、流式、变换和组合的工作单元。

统一方法是为了能拼起来。没有这层时，提示词用 `.format()`，模型用 `.generate()`，解析器用 `.parse()`，工具用 `.run()`，每接一个组件就要改调用。统一之后全是 `invoke`，再用管道接上：

```python
chain = prompt_template | llm | StrOutputParser()
resp = chain.invoke({"topic": "人工智能"})
```

LCEL（LangChain Expression Language）就是这种声明式组合：用已有 Runnable 造出新的 Runnable。造出来的东西叫链，链自己也是 Runnable。

两个基本原语：

| 原语 | 行为 |
|---|---|
| `RunnableSequence` | 顺序执行，上一个的输出是下一个的输入。`a \| b` 就是 `RunnableSequence([a, b])` |
| `RunnableParallel` | 同一份输入同时喂给多个 Runnable。同步用 `ThreadPoolExecutor`，异步用 `asyncio.gather`。每个分支的名字变成结果字典的键 |

并行还有一种不写类的形式：字典就是并行，管道后面再接汇总。

```python
map_chain = {
    "paragraph_1": paragraph_1_chain,
    "paragraph_2": paragraph_2_chain,
} | summary_chain
```

字典里两条链同时跑，输出键名正好填进 `summary_chain` 模板的 `{paragraph_1}`、`{paragraph_2}`。

其余 Runnable，课程只要求认得：

| 组件 | 作用 |
|---|---|
| `RunnableLambda` | 把普通函数包成 Runnable |
| `RunnableBranch` | 按输入做 if-else，分到不同函数 |
| `RunnablePassthrough` | 原样传下去。用来在流水线里保留上下文，或往输出里加键 |
| `RunnableWithFallbacks` | 失败时改走备用 Runnable |

### 4. RAG

#### 4.1 为什么要检索

模型有三类硬伤：

- 知识滞后。预训练、微调和安全评估都很贵，新事实进不了权重。
- 知识缺失。私有领域的细节没在训练语料里，专业问题答不准。
- 幻觉。错误陈述、编造事实、推理出错、复杂语境理解失败。来源包括：训练数据里的错被学会了、过度泛化、没学到深层含义、遇到没见过的领域就编。

金融和医疗里一次错误就可能是事故，非专业的人还看不出来。没有方案能把幻觉清到零。

RAG（Retrieval-Augmented Generation，检索增强生成）的做法：生成时配上刚检索到的外部资料，相当于回答前先给模型一本参考书。私有知识库很大、又要靠模型回答时，微调和 RAG 是两条主路。LangChain 把 RAG 收成加载、切分、嵌入、存储、检索、生成。

和另外两条路比：

| | 优点 | 代价 |
|---|---|---|
| 相对提示词工程 | 上下文和样本更丰富，用户不必把背景全部写进问题 | |
| 相对微调 | 时效性和可靠性更好改，换文档不用重新训练；业务数据不必写进权重 | |
| RAG 自己的代价 | | 每次都要查外部系统，延迟更高；塞进上下文的资料消耗 token |

两条流程：

1. 索引：加载数据源，切成小块，做嵌入，存进向量库。
2. 检索生成：用问题取出相关块，和问题一起放进提示词，再生成。

#### 4.2 文档加载

文件格式不统一，加载器把它们收成同一种 `Document`。所有加载器实现 `BaseLoader`：`load()` 一次拿全，`lazy_load()` 延迟逐个给。集成列表在官方 document loaders 页。

`Document` 三个字段：

| 字段 | 含义 |
|---|---|
| `page_content` | 文本 |
| `metadata` | 来源等字典 |
| `id` | 可选标识 |

Markdown 是半结构化的。Unstructured 的解析顺序：先按标题等结构切成 element，同一标题下再按空行切段落。`UnstructuredMarkdownLoader(..., mode="elements")`，依赖 `markdown`、`langchain_community`、`unstructured[md]`。

`.docx` 本质是 XML：`<w:p>` 是段落，`<w:r>` 是一段文本。层级比 Markdown 松，标题常常只是正文加了手工样式，解析器对不齐。`UnstructuredWordDocumentLoader` 的 `mode`：`single` 整个文件一个 Document，`elements` 按元素切。课程指出它对 Word 基本按换行切，认不出标题层级。层级不重要时够用；层级重要时改用 MinerU，先得到 Markdown，再用 Markdown 加载器。

PDF 更难：扫描件、电子文本、混合件；单栏、双栏、竖排；还有页眉页脚、表格、公式、化学式、图片。要做文本提取、版面检测、表格和公式识别。

MinerU 把 PDF 转成 Markdown、JSON。课程用的模型是 `opendatalab/MinerU2.5-2509-1.2B`。它分两阶段：先在下采样图上做全局版面分析，再对文本、公式、表格的原分辨率裁剪做细识别。支持 PDF、Word、PPT、图片，以及 OCR、公式、表格。可以 Docker 本地部署（仓库 `opendatalab/MinerU`），也可以走官网 API。

API 两步：带 `MINERU_TOKEN` 向 `https://mineru.net/api/v4/file-urls/batch` 申请上传地址（`model_version` 可用 `vlm`），PUT 文件；再用 `batch_id` 轮询 `.../extract-results/batch/{batch_id}`，状态变成 `done` 后取 `full_zip_url`。输出格式以官方 output files 文档为准。下一步最简单的接法：用它产出的 Markdown，再交给 Markdown 加载器。

#### 4.3 切分

整篇 Document 直接塞进提示词不合适，两个原因：

- 无关段落会干扰生成。长上下文里，相关信息夹在中间时，模型利用率明显下降（多文档问答、键值检索上都有这个现象）。
- 模型有最大输入 token。文档太长会被截断。

所以索引和检索的单位是 Chunk。三种策略，按语义完整性来选：

| 策略 | 做法 | 取舍 |
|---|---|---|
| 固定字符数或 token 数 | 数够就切 | 可能把句子切断 |
| 递归分隔符 | 按分隔符从粗到细切，同时卡住长度 | 课程采用的折中，尽量不切断句子 |
| 语义切分 | 相邻句子组成句组，嵌入后看余弦距离，距离分布的第 N 百分位当阈值，跳变大的地方切开，再合并过短的段 | 语义最完整，慢，块长度可能很不均 |

`RecursiveCharacterTextSplitter`（包 `langchain-text-splitters`）是第二种。默认分隔符 `["\n\n", "\n", " ", ""]`，按顺序试，直到块足够小，因此优先保住段落，其次句子，最后词。中文材料把句号、问号、逗号加进列表。

| 参数 | 含义 |
|---|---|
| `separators` | 从粗到细的切分符 |
| `chunk_size` | 块的最大长度 |
| `chunk_overlap` | 相邻块重叠多少，用来保住跨界的语义 |
| `length_function` | 怎么量长度，默认 `len`。换成 token 计数函数就按 token 切 |
| `add_start_index` | 在 metadata 里记下这块在原文的起始位置 |

对 Document 列表用 `split_documents`。

#### 4.4 嵌入

切完要变成向量，检索时和问题的向量比相似度。BERT 能出向量，但没为句子嵌入优化。Sentence-BERT 改了结构和预训练任务，句子向量可以直接用余弦相似度比，找相似句的开销小很多。论文：https://arxiv.org/pdf/1908.10084

| 模型 | 机构 | 维度 | 序列长度 | 备注 |
|---|---|---|---|---|
| bge-large-zh | BAAI | 1024 | 512 | 开源，中文 |
| bge-base-zh | BAAI | 768 | 512 | 开源，中文 |
| bge-small-zh | BAAI | 512 | 512 | 开源，中文 |
| bge-m3 | BAAI | 1024 | 8192 | 开源，多语言，能同时出稠密和稀疏向量 |
| text-embedding-3-small | OpenAI | 1536 | 8192 | 多语言 |
| text-embedding-3-large | OpenAI | 3072 | 8192 | 多语言 |

LangChain 的 `Embedding` 抽象两个方法：`embed_documents(list[str]) -> list[list[float]]` 给文档，`embed_query(str) -> list[float]` 给问题。实现类包括 `HuggingFaceEmbeddings`、`OpenAIEmbeddings`。本地开源模型：

```python
embed_model = HuggingFaceEmbeddings(model_name=r".\assets\models\bge-base-zh-v1.5")
query_result = embed_model.embed_query("你好，世界")
docs_result = embed_model.embed_documents(["你好，世界", "你好，世界"])
```

依赖 `sentence-transformers`、`langchain_huggingface`。

#### 4.5 向量库

关系库擅长精确条件（时间、地点、型号）。按内容相似性找照片、商品、段落，要把对象放进向量空间，检索的是最相近的一批，不是唯一匹配。图片、视频、商品向量化之后，就是以图搜图、相关推荐、相似商品。

LangChain 给向量库一套标准接口，本地库和云库可以换。课程点名的几个：

| 库 | 特点 |
|---|---|
| FAISS | 稠密向量的相似性搜索和聚类 |
| Chroma | 轻量，API 极简 |
| Milvus | 为向量搜索做的云原生库，从原型到十亿级 |
| Pgvector | PostgreSQL 扩展，增加向量类型和相似性搜索 |
| Redis | 内存数据结构，支持向量搜索 |
| Elasticsearch | 结构化、非结构化、向量放在同一套列式存储里 |

课程后文以 Milvus 为准。

#### 4.6 Milvus

搜索、插入、索引和压缩被拆成可并行的进程，查询节点、数据节点、索引节点可以各自纵向或横向扩展。数据组织是数据库、Collection、实体，对应库、表、行。Collection 是列固定、行可变的二维表，列是字段，行是实体。有哪些列、什么类型、什么索引，由 Collection Schema 决定。

向量字段：

| 种类 | 类型 | 是什么 |
|---|---|---|
| 稠密 | `FLOAT_VECTOR` | 32 位浮点列表。通常由 Transformer Encoder（如 Sentence-BERT）生成 |
| 稠密 | `FLOAT16_VECTOR` | 16 位半精度 |
| 稠密 | `BFLOAT16_VECTOR` | 16 位，指数范围接近 float32，尾数更短 |
| 稠密 | `INT8_VECTOR` | 8 位有符号整数 |
| 稀疏 | `SPARSE_FLOAT_VECTOR` | 非零值加它的序号。表示关键词和权重 |
| 二进制 | `BINARY_VECTOR` | 0/1 列表 |

稀疏向量早期用 TF-IDF 这类词袋统计，现在也可以由模型直接学习。BGE-M3 一次编码能同时给 `dense_vecs` 和 `lexical_weights`；`convert_id_to_token` 把稀疏向量里的 id 变回 token。

标量字段用来存元数据，检索时做过滤，提高结果是否「对」而不只是「近」：`VARCHAR`、`BOOL`、`INT8/16/32/64`、`FLOAT`、`DOUBLE`、`ARRAY`、`JSON`。

Schema 规则：一个主键，最多四个向量字段，外加若干标量。主键只能是 Int64 或 VarChar。默认插入时要带主键；打开 `auto_id` 后由 Milvus 生成，插入数据里就不要再带主键。

索引是另建的加速结构，类型跟字段走。

稠密向量两种：

- HNSW（分层导航小世界）。多层图，底层是全部点，上层是抽样。搜索从顶层固定入口开始，在当前层贪心走向更近的邻居，到局部最近后降到下一层，底层再做一次细化。精度高、延迟低，分层图占内存。
- FLAT。查询向量和库里每条向量都比一遍，没有预处理。召回率 100%，最慢。

稀疏向量用 `SPARSE_INVERTED_INDEX`：倒排先找出包含查询 token 的文档，再算相似度。两种 metric：

- IP（内积）。两边都有的维度，权重相乘再相加。例如查询 `{27:0.7, 100:0.4}` 对文档 `{27:0.5, 100:0.3, 5369:0.6}`，得分是 `0.5×0.7 + 0.3×0.4 = 0.47`。
- BM25。对重合词加权，综合词频 TF、逆文档频率 IDF（出现该词的文档越少，IDF 越高）、文档长度归一化。

部署三档：

| 版本 | 场景 | 限制 |
|---|---|---|
| Milvus Lite | `pip install pymilvus[milvus-lite]`，本机轻量 | 只用 FLAT，不管建库时写了什么索引；只支持 macOS 和 Linux |
| Standalone | 单机 Docker | 课程演示用这档 |
| Distributed | Kubernetes | 生产集群 |

课程资料提供 `milvus_image.tar`，`docker load -i` 之后，Linux 用 `standalone_embed.sh start`，Windows Docker Desktop 用 `standalone.bat start`。图形客户端 Attu 用 token 连上去看数据。代码里的地址是 `http://localhost:19530`。

建库三步：schema、index、`create_collection`。课程示例：`auto_id=True`；`id` 为 INT64 主键；`vector` 为 1024 维 `FLOAT_VECTOR`；`text` 为 VARCHAR；`metadata` 为 JSON；`sparse_vector` 为 `SPARSE_FLOAT_VECTOR`。稠密索引用 HNSW、metric `L2`；稀疏索引用 `SPARSE_INVERTED_INDEX`、metric `IP`。

插入：把实体做成 `list[dict]`，字段对齐 schema，`client.insert`。课程的流水线是 Word 加载、递归切分、BGE-M3 同时出稠密和稀疏、组装后插入。`auto_id` 打开时字典里不写 `id`。返回值能看出插入条数。删用 `client.delete`，可以传 id 列表，也可以写过滤表达式，如 `id in [...]`，返回里的 `delete_count` 是删掉的条数。

检索分向量和标量。

向量检索关注四项：查询向量（维度必须和字段一致）、`anns_field`（比哪一列）、`limit`（TopK）、`metric_type`（`COSINE`、`L2` 或 `IP`，要和索引、向量语义一致）。支持精确 KNN 和近似 ANN。`client.search` 走单路。

混合检索把稠密和稀疏各做一路召回，再用重排序融合。重排序不扩大召回，只在已有候选里把顺序排准。课程讲的是 RRF：收集每一路的名次，按名次换成倒数分数再相加。`rank_i(d)` 是文档 d 在第 i 路的名次，平滑常数 `k` 通常取 60。代码是两个 `AnnSearchRequest` 交给 `client.hybrid_search`，`ranker=RRFRanker(k=60)`。

标量检索不算向量相似度，只按过滤条件返回。`client.query` 的 `filter` 可以写 `text like "%大模型%"`，也可以写 JSON 路径 `metadata["source"] like "%sample%"`。它不是关系库那种通用查询，定位是配合向量检索做筛选。

生成阶段把命中文本拼进上下文。课程示例的系统提示要求：只根据上下文回答；上下文不够时固定回答「根据上下文无法回答该问题」。然后把上下文和问题一起作为 user 消息交给 `ChatOpenAI`。

### 5. Agent

课程把 Agent 放在和自动驾驶类比的位置：模型会说话还不够，还要能行动。Agent 用 LLM 当推理引擎，决定采取什么行动、行动的输入是什么；行动结果再喂回去，由它决定继续还是结束。固定的链走预定步骤；Agent 适合开放的、多步的问题，自己拆任务、选工具、用中间结果往下推。

组件：

| 组件 | 作用 |
|---|---|
| LLM | 推理、规划、理解 |
| Memory | 短期和长期记忆，以及快速把知识检回来 |
| Tools | 调 API、数据库等外部能力 |
| Planning | 拆任务、反思 |
| Action | 把决策真正执行掉 |
| 协作 | 多个 Agent 配合 |

入口是 `create_agent`。

| 参数 | 必填 | 作用 |
|---|---|---|
| `model` | 是 | 模型实例 |
| `system_prompt` | 否 | 系统提示 |
| `tools` | 否 | 工具列表 |
| `response_format` | 否 | 结构化输出的 schema |
| `checkpointer` | 否 | 保存状态，用来做短期记忆 |
| `middleware` | 否 | 一组中间件，在各个阶段拦截并修改 Agent 行为 |

课程正文展开了工具、MCP 和 checkpointer。中间件只定义到这一句：能在各阶段拦截和修改行为。

#### 5.1 工具就是函数调用

添加工具用的是模型服务的 function calling。所有工具先变成 JSON Schema，跟问题一起送给模型；模型不直接执行，只返回要调哪个函数、参数是什么。应用执行函数，把结果以工具消息送回，模型再生成给人看的话。

OpenAI 原生写法里，工具 JSON 包含 `name`、`description`、`parameters`（JSON Schema，含 `properties`、`required`、`additionalProperties`），并可设 `strict: true`。一轮对话的顺序：

1. `chat.completions.create` 带上 `tools`。
2. 把助手消息追加进历史。助手消息上有 `tool_calls`。
3. 按函数名找到实现，`json.loads` 参数，执行。
4. 追加一条 `role: "tool"` 的消息，带上 `tool_call_id` 和结果。`tool_call_id` 必须对上那次调用。
5. 再请求一次模型，由它根据工具结果组织最终回复。

LangChain 不必手写这整段 JSON。`@tool` 装饰普通函数即可。说明文字来自装饰器的 `description`，或函数文档字符串。参数说明可以用 Pydantic `BaseModel` 加 `Field(description=...)`，传给 `args_schema`。

```python
@tool(description="获取城市在特定日期的天气", args_schema=GetWeatherArgs)
def get_weather(city, date) -> str:
    """获取指定城市在指定日期的天气"""
    return f"{city} 在 {date} 天气多云"
```

`llm.bind_tools([get_weather])` 得到一个知道这些工具的新模型。`invoke` 之后看 `AIMessage.tool_calls`，元素里有 `args` 和 `id`。执行用 `get_weather.invoke(args)`，再构造 `ToolMessage(tool_call_id=id, content=...)` 追加，第二次 `invoke` 才是最终回复。

接到 Agent 上时不用手写这个循环。`create_agent(model, tools, system_prompt)` 自己决定何时调工具。课程用 Tavily 搜索演示：`pip install langchain-tavily`，`TavilySearch(max_results=5)`，Key 放环境变量。调用输入是 `{"messages": [{"role": "user", "content": "..."}]}`。

多步工具会比较久。`agent.stream(...)` 把中间消息陆续吐出来，用来看进度。要看每步耗时和完整输入输出，用 LangSmith：设 `LANGSMITH_TRACING=true` 和 `LANGSMITH_API_KEY`，代码不用改。记录默认进 `default` 项目，`LANGSMITH_PROJECT` 指定别的项目，不存在会自动建。LangSmith 是 LangChain / LangGraph 应用的调试、测试、评估和监控平台。

#### 5.2 MCP

MCP（Model Context Protocol）把「模型和外部工具、数据源怎么说话」收成一个协议。工具提供方集成一次，就能被任何兼容 MCP 的宿主使用。课程的类比是 USB-C：多种设备共用一种接口。

架构是客户端-服务器：

| 角色 | 做什么 |
|---|---|
| MCP 主机 | AI 应用本身，管一个或多个客户端 |
| MCP 客户端 | 维持和服务器的连接，发现并请求资源、工具，管理连接生命周期 |
| MCP 服务器 | 向客户端暴露工具、资源和提示模板 |

传输三种：

| 传输 | 场景 |
|---|---|
| Stdio | 标准输入输出。本地进程，例如本地文件服务 |
| Streamable HTTP | HTTP POST 和 GET。服务器可用 SSE 把多条消息流回来，支持服务端到客户端的通知，也支持 Bearer、API Key、自定义头 |
| SSE | 早期的 HTTP + Server-Sent Events，正在被 Streamable HTTP 替换 |

一次调用的顺序：

1. 握手和能力声明。宿主按配置拉起服务器（常常是子进程），记住工具名字和说明，此时不执行工具代码。
2. 用户提问。宿主把问题和工具说明书一起送给模型。
3. 模型决定要不要调、调哪个。
4. 宿主用 JSON-RPC 发给服务器。Stdio 时在子进程里执行；Streamable HTTP 时在远端执行。驱动和复杂逻辑都留在服务器。
5. 服务器把结果送回宿主，宿主再交给模型生成下一步。

Python SDK 用 `mcp` 包的 `FastMCP`。三种暴露方式：`@mcp.tool()`、`@mcp.resource("greeting://default")`、`@mcp.prompt()`。`mcp.run(transport="stdio")` 走标准流；`transport="streamable-http"` 默认听 `127.0.0.1:8000`，host 和 port 可在 `mcp.settings` 里改。

客户端都是先建立传输，再 `ClientSession`，然后 `initialize()`。之后 `list_tools` / `call_tool`、`list_resources` / `read_resource`、`list_prompts` / `get_prompt`。Stdio 用 `StdioServerParameters`（`command` 是解释器，`args` 是服务器脚本）包进 `stdio_client`。HTTP 用 `streamable_http_client(url="http://127.0.0.1:8000/mcp")`。

接到 LangChain：`langchain_mcp_adapters` 的 `MultiServerMCPClient`。配置 JSON 里的 `type` 要改成 `transport`。`await client.get_tools()` 把 MCP 工具收成 LangChain 工具，传给 `create_agent`。这个客户端只有异步接口，所以 Agent 用 `ainvoke`。课程建议给每个工具设 `handle_tool_error`，工具抛错时返回一段说明，避免整次 Agent 退出。示例接的是魔搭 MCP 广场上已经部署好的服务（如 12306），也可以用自己的函数计算部署。

#### 5.3 短期记忆

没有 checkpointer 时，每次 `invoke` 都是新的消息列表，上一句问过什么模型不知道。短期记忆就是把多次调用的状态存下来。

`create_agent(..., checkpointer=InMemorySaver())`。底层是 LangGraph 的检查点。隔离单位是 `thread_id`，和操作系统线程无关。调用时放进配置：

```python
config = {"configurable": {"thread_id": "abc123"}}
agent.invoke({"messages": [...]}, config=config)
```

同一个 `thread_id` 共用一条消息历史，模型只看这条历史。新会话用新的 `thread_id`。`InMemorySaver` 存在进程内存里，进程退出就没了；要跨进程保留，换数据库检查点（LangGraph 那份笔记里的 `SqliteSaver`）。

课程示例的第二次调用如果写成了另一个 `thread_id`，按上面的规则不会记得第一次。要记住，两次必须是同一个 id。

#### 5.4 短期、工作记忆和长期记忆

`thread_id` 只解决短期：这一次会话的消息。任务进行中的槽位和跨会话的画像要分开存，过滤器和寿命也分开。

| 层 | 存什么 | 怎么隔离 |
|---|---|---|
| 短期 | 会话消息 | 一个 `thread_id` 一条历史，检查点可恢复，会话结束可过期 |
| 工作记忆 | 可校验的槽位：意图、实体、待确认项、已用预算 | 属于这一次任务。结束时丢掉，或压成摘要。推理草稿限制长度，不进长期存储 |
| 长期 | 用户或租户的画像、已确认的事实 | 单独的库。检索必须带 `tenant_id`。TTL 和权限过滤与会话消息不同 |

上下文放不下时，用滑动窗口加上结构化摘要。摘要里留下实体、已经作出的承诺、还没填的槽位。压完用几道探针题问这些约束还在不在。只看摘要变短了多少，会把「还不能退款」这类限制丢掉。工具返回的大结果放在外面，上下文里留摘要和指针，见工具笔记。网页和工单原文不直接写进长期记忆。

长期记忆带版本和置信度。写入前做冲突检测。用户可以纠正，也可以按条遗忘。记错了用回放集看污染范围，按版本回滚。多租户查询强制带租户条件，并有越权用例。向量库上的 metadata 过滤同样不能省。

### 6. 工具和检索的生产约束

2026 年的问法不再是「LangChain 有哪些模块」。Chain 和 `AgentExecutor` 是遗留接口。组件层负责把模型、提示、解析器、检索器和工具接成固定的线性流程。要循环、暂停和恢复，用本文第二部分里的状态图，或自己写 loop。这一节补组件课没展开、但面试会追的两块：工具怎么被安全地调用，检索错了怎么收。

#### 6.1 一次工具调用在协议上长什么样

模型不执行工具。它在助手消息里返回 `tool_calls`，每一项有 `id`、`name` 和 JSON 格式的 `arguments`。服务端校验之后执行，再用 `role: tool` 的消息把结果送回，`tool_call_id` 和那次调用对齐。轨迹里三样东西要分开记：thought 是推理痕迹，action 是工具名和参数，observation 是工具返回。日志按这三段对齐，才能分开看「选错了工具」和「工具结果没写回上下文」。

一次回复里可以有多个 `tool_calls`。没有数据依赖的读操作可以并行，有依赖的必须串行。错误不要只回一段异常字符串，要带错误码和模型能执行的下一步：重试、改参数或换工具。

`tool_choice` 控制这一次许不许选工具。`auto` 由模型决定。`required` 表示至少调用一个。指定函数名就是强制走那一个。`none` 表示禁止调用。开放对话用 `auto`。结构化抽取、必须查实时数据的路由，才在那个节点上 forced。forced 只决定选不选工具，不代替 Schema 校验、权限和人工确认。写操作仍然要服务端鉴权。更稳的入口是先分层：闲聊直接回答，明确业务进固定流程，目标开放再交给 Agent。

Chatbot、Workflow、Agent 的边界按副作用和容错来划。Chatbot 主要是多轮对话，很少改外部系统。Workflow 是预定的状态机，分支固定，适合退款审批这类错一次就有资损的流程。Agent 由模型循环选工具，并根据 observation 改计划，适合排查这种要探索的任务。也可以外层用固定流程守住合规，内层只让 Agent 做局部探索。

ReAct 是边想边做，适应变化，步数和延迟难控。Plan-and-Execute 先给出计划再执行，方便并行和审计，计划也容易过时。可分解、工具稳定的任务偏后者，探索性任务偏前者。生产里常见的是短计划加上局部 ReAct，并加上步数、重复调用和费用的硬限制。最小 loop 就是：步数没到上限就调模型；有 `tool_calls` 就先做 Schema 校验再执行、把结果写回消息，否则返回最终答复。取消、重复签名和预算在循环里检查，不靠提示词里的「请简短」。

#### 6.2 工具本身要带的契约

统一的工具定义里至少有这些字段：名字、参数 Schema、超时、重试策略、副作用标记（只读还是会写）、幂等键怎么生成。Schema 用服务端再校验一遍，模型和客户端各写一套就会漂移。

| 场景 | 做法 |
|---|---|
| 结果很大 | 先摘要、分页或只回模型做下一步需要的字段，再写进上下文。整页 HTML 或整表塞回去会爆窗 |
| 写操作 | 幂等键放在业务主键上，例如订单号加动作加一次请求的 id。续跑时同一个键不能写第二次 |
| 分页 | 模型决定要不要翻下一页，要用目标字段有没有变化来判断，不能只因为「还有下一页」就一直翻 |
| 多个写操作 | 每一步可补偿。中间失败就按相反顺序补偿，或停在已成功的那一步等人处理 |
| 第三方限流 | 工具层排队，并把「稍后重试」这种结构化错误交回模型，而不是让整次 Agent 崩溃 |
| 描述写得差 | 模型和相近工具会互相叫错。描述里写清何时用、何时不用、参数单位。两个都能「搜」的工具，要在描述里分开「搜文档」和「打开网页」 |

动态注册工具要分信任等级。内置工具和租户自己上传的脚本不能进同一张可调用清单。Schema 改名或改字段时，旧 Agent 还在跑，要保留旧名字一个兼容期，或在网关上做映射。线上行为变了，要能回到上一版工具定义。

Skill 和 Tool 分成两层。Skill 是装给业务方的能力包，里面有提示、数据和它依赖的工具。Tool 是运行时真正执行的契约。装一个外部 Skill 之前要检查：它声明了哪些工具、会不会写、数据出不出租户、Schema 和现有工具冲不冲突。

结构化输出约束的是模型自己回复的格式，例如必须是一个 JSON 对象。工具调用约束的是它想执行的动作。两件事先分开：要落库的字段用结构化输出或校验器收，要查外部系统再用工具。不要把业务写入伪装成一次普通的 JSON 生成。

#### 6.3 MCP 在企业里多问的那一层

协议本身是把工具、资源和提示模板的发现与调用收成一种形状，集成一次就能被多个宿主使用。传统插件通常绑死在某一个应用的进程里，换宿主就要再写一遍。

传输和安全一起看。Stdio 是本机子进程，适合开发者和可信的本地文件服务，没有独立的网络鉴权面，也不要把它暴露到公网。Streamable HTTP 才能谈 Bearer、租户和工具级 ACL，服务器在远端，复杂依赖留在服务器。SSE 是早期的服务端推送，新系统用 Streamable HTTP。MCP 服务和企业已有的 API 网关并存：网关继续做鉴权、限流和审计，MCP 只暴露已经过网关的那一组工具，不另开一条绕过权限的通道。

#### 6.4 检索：召回、重排、引用、权限

嵌入、切分、重排、引用解决的是四件不同的事。嵌入把问题和文档放进同一个向量空间，负责从库里快速召回一批候选。切分决定候选的粒度，太大夹杂无关句子，太小把实体和表格切断。重排在已经召回的小集合里重新排序，不扩大召回范围。引用让回答能点回原文，并且回答里的句子确实来自那一段。

两段式是因为两段的成本不同。第一段用稠密或稀疏检索，便宜，可以多召回一些。第二段用重排模型，更准也更慢，只吃前几十条。重排的延迟要单独预算。候选已经很少、或者时延预算很紧时，可以关掉第二段，并用评测看忠实度掉了多少。

稠密检索吃语义，稀疏检索吃关键词和实体。问「小细胞癌」却召回「细胞癌」，多半是向量近、词没对齐。这种错同时看三处：查询和文档的分词、元数据过滤、重排有没有把更精确的条目抬上来。混合检索加 RRF 是课程里的默认融合。图检索适合关系本身就是答案的问题，例如「这个零件被哪些流程引用」，不要默认所有知识库都上图。

权限写进检索条件。先按用户、租户、密级滤掉看不见的块，再做向量检索。先召回全文、再在提示词里要求模型别说，挡不住。制造、车企这类场景还要加上项目、工厂、供应商这几维，同一套文档对不同人可见范围不同。

没有命中时，拒答还是改用模型自身的知识，是产品决定，写进系统提示，并放进评测。知识库问答默认拒答，并说明库里没有。开放助手可以声明「以下不是来自知识库」。索引有延迟时，用户会看到旧答案。更新后要么版本化索引、回答里带上文档时间，要么在新索引就绪前继续读旧索引。

换了嵌入模型却没重建索引，向量空间已经对不上，当晚的止血是切回旧模型和旧索引，而不是连夜重训对话模型。重建完成、用同一套查询对过 Recall 之后，再切新索引。

离线指标分成两层。Recall@k、nDCG 看相关文档在不在前 k 条、排得靠不靠前。忠实度看生成的句子有没有被检索到的材料支持。召回高但回答瞎编，是生成约束的问题。召回低，调切分、查询改写和索引，不要先怪模型。

查询改写包括补全指代、拆成多个子查询、加上同义词。改写会改坏：用户的专有名词被换成了更「通顺」的词，精确匹配就丢了。专有名词要原样保留。

Agentic RAG 让模型自己决定要不要改写、换数据源、再检一次。朴素 RAG 是固定的「检索一次然后生成」。多一次检索就多一次延迟和跑偏。要有步数上限，并且每一步的 query 和命中都进 trace。

百万级文档不要一个平面索引打到底。先按租户、文档类型或目录路由到小索引，再在小索引里检索。向量库的选择按已有设施和规模：原型和要和业务表放在一起，用 Pgvector；已经有搜索引擎、还要关键词和过滤，用 Elasticsearch；规模上去、要专门的稠密加稀疏和水平扩展，用 Milvus。权限过滤和混合检索的要求，比「哪个库更流行」先决定选型。

---

## 第二部分：LangGraph


> 来源：尚硅谷《大模型技术之 LangGraph》V1.1.0。阅读稿。`create_agent`、消息类型、工具定义见本文第一部分，这里只写图运行时自己的部分。第 8 节是对照面试题补的恢复、停机、网关边界、评测门禁和选型，课件机制仍在前面。

LangGraph 是低级编排框架和运行时，用来构建、管理和部署长期运行的有状态智能体。工作流被建成一张图：

| 概念 | 是什么 |
|---|---|
| 节点 | 一次计算。可以是模型调用、工具，或任意函数 |
| 边 | 节点之间怎么转移 |
| 状态 | 整次执行共享、沿图传递的数据 |

它把这些做成生产能力：执行可以持久化，故障后接着跑；任意点可以停下来让人看、改状态；短期工作记忆和跨会话长期记忆；为流式工作流设计；有状态、长时间运行的流程能部署。

- 仓库：https://github.com/langchain-ai/langgraph
- 文档：https://docs.langchain.com/oss/python/langgraph/overview

和 LangChain 的分界用一句话就够：应用需要有状态、可循环、可分支、还能回溯的多步控制流时，链不好写，要用图。

| | LangGraph | LangChain |
|---|---|---|
| 抽象 | 低，控制到每一步 | 高，开箱即用 |
| 状态 | 自带状态机和检查点 | 要自己管 |
| 执行 | 按图，同一步里可以并行 | 线性的链 |
| 持久化 | 原生 | 要另做 |
| 适合 | 复杂、有状态的智能体 | 简单的链式调用 |

因此它用在：多智能体、要长期记忆、要人工审核、后台任务和实时交互混在一起、编排逻辑必须精细控制的场合。

课程环境：`conda create --name=langgraph_venv python=3.12`，`pip install langgraph==1.0.5`，用 `pip show langgraph` 确认。看图结构需要 `grandalf`，然后 `compiled_graph.get_graph().draw_ascii()`。

### 1. 一次最小的图

五步：定义状态，写节点函数，用状态构造 `StateGraph` 并添加节点和边，`compile()` 得到可调用的图，`invoke`。

课程的例子是问答：拿到问题后，知识库检索和联网搜索同时做，两边都到了再汇总成最终回答。状态是一个 `TypedDict`：`query`、`rag_result`、`web_search_result`、`final_answer`。两个搜索节点都从 `START` 拉边，都再连到汇总节点，汇总连到 `END`。从 `START` 分出两条边，就是同一步并行。节点返回的是自己改过的那几项，例如 `{"rag_result": ...}`。

```python
graph = StateGraph(state_schema=MyState)
graph.add_node(rag_search_node)
graph.add_node(web_search_node)
graph.add_node(final_answer_node)
graph.add_edge(START, "rag_search_node")
graph.add_edge(START, "web_search_node")
graph.add_edge("rag_search_node", "final_answer_node")
graph.add_edge("web_search_node", "final_answer_node")
graph.add_edge("final_answer_node", END)
compiled = graph.compile()
compiled.invoke({"query": "如何使用LangGraph"})
```

`add_node` 不另起名字时，节点名就是函数名。

### 2. 状态

状态是整张图的目标，也是节点允许改的数据。先定状态，再写节点。

#### 2.1 三种写法

| 写法 | 特点 | 课程建议 |
|---|---|---|
| `TypedDict` | 给字典的键标类型，reducer 也标在键上 | 推荐 |
| Pydantic `BaseModel` | 运行时校验，静态检查也能推类型 | 可以用 |
| `@dataclass` | 标准库数据容器，自动生成 `__init__` 等 | 可以用 |

键的类型后面可以再挂 reducer，见 2.3。

#### 2.2 输入、内部、输出可以不是同一份

`StateGraph` 有三个 schema：

| 参数 | 作用 |
|---|---|
| `state_schema` | 图内部的完整状态。节点能读能写的字段都在这里。必填 |
| `input_schema` | 调用方允许传入的键，是内部状态的子集。省略时等于 `state_schema` |
| `output_schema` | 调用返回的键，也是子集。省略时等于 `state_schema` |

这样对外只暴露 `query` 进、`final_answer` 出，中间的检索结果留在图里。多传了 schema 里没有约定的输入键，不会变成合法输入。

节点函数的注解还可以写成另一份更窄的类型，表示这个节点只声明自己关心的字段。课程把这叫做节点间的数据隔离：搜索节点和汇总节点不必在签名里共享同一份「可见字段」清单。真正写回图的，仍然是返回字典里的增量，并且这些键要能和 `state_schema` 合并。

#### 2.3 Reducer：增量怎么并进全局状态

每个节点返回的是增量，不是新的完整状态。某个键怎么从旧值变成新值，由这个键自己的 reducer 决定。reducer 接收两个参数：左边是当前全局值，右边是节点刚写出的值，返回合并结果。

| 种类 | 行为 |
|---|---|
| 不写 reducer | 覆盖。节点返回 `{"foo": 2}`，`foo` 变成 2，没返回的键保持原样 |
| `operator.add` | 由类型决定。`list` 是追加，`str` 是拼接，`int` 是相加。并行节点写同一个键时靠它汇总，而不是互相覆盖 |
| 自定义函数 | `(left, right) -> merged`。课程用它把消息列表接起来 |
| `add_messages` | 课程点名的内置 reducer，位于 `langgraph.graph.messages`，专门合并消息列表 |

挂法是 `Annotated`：

```python
class ListAddState(TypedDict):
    data: Annotated[list[int], operator.add]
```

并行时两个节点都从 `START` 出发、都连到 `END`，各自返回一段列表。`operator.add` 会把两段都接在初始值后面。字符串、整数同样：初始 `"Say: "` 接上 `"Hello "` 和 `"World!"`；初始 `10` 加上 `5` 和 `3`。

默认覆盖的例子：初始 `{"foo": 1, "bar": ["hi"]}`，第一个节点只写 `foo=2`，第二个节点只写 `bar=["bye"]`，结果是 `foo` 被换成 2，`bar` 被换成 `["bye"]`，不是在 `["hi"]` 后面追加。

自定义 reducer 和 `operator.add` 的差别在于合并策略可以自己写。消息场景里，左边是已有消息，右边是这个节点新产生的消息。

#### 2.4 不存状态时，每次调用都是一张白纸

`invoke` 的默认行为：先做一个空状态，再把这次传入的初始值合并进去，然后跑图。一次性任务没问题。两类场景会坏：

- 同一会话要多次调用。第一次写入的 `messages` 在第二次调用时不存在，因为又从一个空列表开始。
- 跑到中间某个节点抛错。已经成功的节点不想重算，修复后要从断点继续。

两边都靠把状态存下来，下次按同一个 id 取回来，而不是重新初始化。同一个 Agent 会有多用户、单用户多会话，所以存储必须带 id。这个 id 叫 `thread_id`，只是状态空间的隔离键，和线程无关。

存状态的组件是 Checkpointer，类都在 `langgraph.checkpoint` 下。可以放内存，也可以放数据库。接法三步：

1. 创建 checkpointer。
2. `compile(checkpointer=...)`。
3. 调用时传入 `config={"configurable": {"thread_id": "..."}}`。

同一个 `thread_id` 就是同一段短期记忆；新会话用新 id。`create_agent` 底层就是一张 LangGraph 图，所以把 `InMemorySaver` 传给 `create_agent(..., checkpointer=...)`，效果和自己 `compile` 一样。两次 `invoke` 用同一个 `user_1_session_1`，第二次问题「适合出去玩吗」能看见第一次查过的天气。

`InMemorySaver` 解决不了进程退出。生产用数据库。课程用 SQLite：`pip install langgraph-checkpoint-sqlite`，`sqlite3.connect(path, check_same_thread=False)`，再 `SqliteSaver(conn)`。

断点续跑的约定：节点修好之后，`invoke(None, config=原来的 config)`。`None` 表示不要新的初始状态，用这个 `thread_id` 上一次留下的检查点继续。第一次失败前，已经成功的节点写进库；恢复时那些节点不会被当作全新输入再跑一遍。

#### 2.5 历史状态长什么样

有检查点之后，才能回答「状态是什么时候写下的」。这要先看运行时怎么推进，见第 3 节。这里先记读取接口，它们都要 `thread_id`：

| 方法 | 返回 |
|---|---|
| `get_state(config)` | 最近一个时间步的快照 |
| `get_state_history(config)` | 全部时间步的迭代器，按时间倒序 |

每条是 `StateSnapshot`：

| 字段 | 含义 |
|---|---|
| `values` | 这一步的状态值 |
| `next` | 下一步超步要执行的节点名。恢复时靠它知道从哪继续 |
| `config` | 取到这条快照所用的配置 |
| `metadata` | 这条快照的元数据 |
| `parent_config` | 父快照的配置，没有则为空 |
| `interrupts` | 这一步尚未处理的中断 |

### 3. 底层是 Pregel，不是普通 DAG

`compile()` 把逻辑图变成一个 Pregel 实例。Pregel 管从开始到结束的整次运行。两个部件：

| 部件 | 对应什么 |
|---|---|
| Actor | 节点。类是 `PregelNode`，实现 LangChain 的 Runnable。每个 Actor 订阅一些通道、写入一些通道 |
| Channel | Actor 之间的通信。每个通道有值类型、更新类型、更新函数。更新函数收下一批更新，改掉通道里存的值 |

边的本质就是在声明：这个节点订阅哪些通道，跑完写哪些通道。因此它不是传统 DAG。传统 DAG 里，一个节点要等所有上游边都完成才启动。LangGraph 里，节点是因为自己订阅的通道在上一步被写过，才在这一步被选中。

执行单位叫超步（Superstep）。一个超步三阶段：

1. Plan。决定这一步跑哪些 Actor。第一步选订阅了特殊输入通道的 Actor；之后选订阅了「上一步被更新的通道」的 Actor。
2. Execute。选中的 Actor 并行跑，直到全部完成、有一个失败，或超时。
3. Update。用这一步写出的值更新通道。

超步反复做，直到没有 Actor 被选中，或步数到达上限。

课程用一张五节点的图说明通道和步。`START` 在 step -1 把输入写进通往 `a` 的通道。step 0 跑 `a`，写通往 `b` 和 `c` 的通道。step 1 并行跑 `b` 和 `c`。step 2 跑 `b_2` 和 `d`。`b_2` 又写了通往 `d` 的通道，所以 step 3 再跑一次 `d`。没有新的通道更新后结束。`d` 会执行两次，不是因为边上写了两次调用，而是因为它的通道被写了两次。

编译后的图上能直接看这些对象：`graph.channels`、`graph.nodes`，以及某个节点的 `triggers`（订阅）和 `writers`（写入）。`START` 这个特殊节点跑完也会落一个检查点。

`START` 和 `END` 本身是字符串：`START` 是 `"__start__"`，`END` 是 `"__end__"`。`START` 表示把用户输入送进图，用来指定谁先跑。`END` 表示这条边走完就停。

### 4. 节点

#### 4.1 输入由运行时注入

节点一般是普通 Python 函数，同步或异步都可以。参数：

| 参数 | 内容 |
|---|---|
| `state` | 业务状态 |
| `config` | `RunnableConfig`。里面有 `thread_id`，也可以放调用时带上的其它配置，例如 `user_id` |
| `runtime` | `Runtime`。`context` 是调用时传入的依赖（模型、数据库），另外还有 `store`、`stream_writer` |

这三个由运行时注入。`config` 和 `runtime` 用关键字传入，所以它们在签名里的顺序可以调换。

依赖不要写死在节点里。`invoke(..., context={"llm": ..., "db": ...})`，节点里用 `runtime.context["llm"]` 取。和某次调用相关、但不是业务状态的配置放 `config["configurable"]`，例如用户 id。进度不必写进状态：`runtime.stream_writer({"status": "thinking", ...})` 把自定义数据送到图外，只有流式模式 `custom` 收得到。

#### 4.2 输出只能是增量

返回字典里只放这个节点改过的键。运行时把所有节点的输出当作增量，和当前全局状态合并。

把整个 `state` 改完再返回，会出两种问题：

- 没有 reducer 的键无法合并，直接抛异常。
- 有 reducer 的键会被算进这次更新。节点如果顺手把不属于自己的键也带了出去，数据会被多合并一次。

并行的搜索节点各自只返回自己的结果键；汇总节点只返回 `final_answer`。

#### 4.3 缓存

同一个节点、同一份输入、缓存没过期，就不再计算。两处配置：

- 编译时给存储：`langgraph.cache` 里有内存、Redis、SQLite。`compile(cache=InMemoryCache())`。
- 节点上给策略：`add_node(..., cache_policy=CachePolicy(ttl=10))`。`ttl` 单位秒，不写则永不过期。`key_func` 默认用 pickle 对输入做哈希，可以换成自己的键。

课程的演示是一个睡 5 秒的节点。第一次 `x=5` 真的算；第二次换了 `thread_id` 但输入仍是 `x=5`，10 秒内直接拿缓存。缓存键看的是节点输入，不是线程 id。

#### 4.4 重试

调 API、查库、调模型时，节点会不稳定。`add_node(..., retry_policy=RetryPolicy(...))`。

| 字段 | 含义 |
|---|---|
| `max_attempts` | 总共最多尝试几次 |
| `retry_on` | 哪些异常才重试 |

默认策略会重试一般异常，但下面这些不重试：`ValueError`、`TypeError`、`ArithmeticError`、`ImportError`、`LookupError`、`NameError`、`SyntaxError`、`RuntimeError`、`ReferenceError`、`StopIteration`、`StopAsyncIteration`、`OSError`。所以一个故意抛 `ValueError` 的节点，即使写了 `max_attempts=3`，也不会被默认策略再试。

### 5. 图执行过程中把数据送出来

`invoke` 要等整张图结束才返回最终状态。前端要逐 token 显示，或者长流程要显示「现在在哪一步」，用 `stream` / `astream`。图实现了 Runnable，所以有这组方法。

| `stream_mode` | 每次给出什么 |
|---|---|
| `values` | 某个节点结束后的完整状态 |
| `updates` | 该步的增量。同一步有多份增量就分多次吐。元素是 `{节点名: 该节点返回值}` |
| `custom` | 节点里 `stream_writer` / `writer` 推出来的自定义数据，不进状态 |
| `messages` | 任何调用了 LLM 的节点里，模型的流式片段。元素是 `(token chunk, metadata)`，`metadata` 里有 `langgraph_node` |
| `debug` | 调度、输入输出等全部调试事件 |
| 多种模式的列表 | 例如 `["updates", "custom"]`。元素变成 `(mode, data)` |

`custom` 用来报「正在分析意图」「正在检索」，又不污染状态。`messages` 用来把模型生成的 token 直接推到图外。

### 6. 人工审核：interrupt

有些步骤要人拍板。在节点任意位置调用 `interrupt(payload)`，执行停在这里，payload 会随着结果离开图。人处理完，用同一次配置再 `invoke`，图继续。必须有 checkpointer，否则停住的状态无处可放。

课程的例子是转账前审核：

1. `compile(checkpointer=InMemorySaver())`，调用带固定 `thread_id`。
2. 第一次 `invoke` 停在 `interrupt`。返回值里 `result["__interrupt__"][0].value` 就是给用户看的审核数据。
3. 第二次 `invoke(Command(resume=用户的决定), config=同一个 config)`。`resume` 的值回到 `interrupt(...)` 的返回值。课程里它可以是 `bool`，也可以是带 `approved`、以及改过的收款人、金额、备注的字典。
4. 节点根据这个返回值写 `approved` 等字段，后面的执行节点再决定真转还是取消。

恢复时的坑：有 `interrupt` 的函数会从头再执行一遍，而不是从 `interrupt` 的下一行接着执行。`interrupt` 前面的写库、调外部 API 会再跑一次。这些操作要做成幂等的，或者挪到单独的节点里，让恢复时不会再次执行。

### 7. 边、循环、递归上限

普通边 `add_edge(源, 目标)`，直接指定下一个节点。

条件边是一个路由函数，看当前状态决定下一步去哪。`add_conditional_edges(源节点, 路由函数, 路径映射)`。路由函数的返回值如果是别名，映射表把它变成真实节点名；也可以直接返回节点名或 `END`。课程的例子：`value` 为偶数去 B，奇数去 C。

```python
builder.add_conditional_edges(
    "node_a",
    route_condition,
    {"node_b_alias": "node_b", "node_c_alias": "node_c"},
)
```

条件边可以指回前面的节点，图就有了环。典型的 ReAct 就是这样：模型节点和工具节点互相指，直到模型决定不再调工具。

环可能停不下来。`recursion_limit` 放在 `invoke` 的 config 里，限制的是超步数量，默认 25。超过仍没自然结束，抛 `GraphRecursionError`。这是安全阀，业务上的停止条件仍应写在路由函数里（例如计数达到 `max_count` 就返回 `END`）。限制设得很小、而循环次数设得很大时，会先撞上这个异常，而不是走完业务条件。

### 8. 运行时怎么收

图能循环、暂停和恢复，只说明机制在。面试要的是：状态里放什么、失败后续跑还是重跑、怎样真的停下来、什么任务根本不该画成图。

#### 8.1 一次请求在运行时里经过哪几站

入口先鉴权。然后组装这一次的提示：系统指令、工具说明书、历史和检索结果。模型路由选定模型，解析 `tool_calls`，按权限执行，把状态和 trace 写下来，再决定继续循环、挂起等人，还是结束。对用户的出口是 SSE。短对话走同步 loop；要等外部系统很久的，改成队列里的异步任务，用同一份会话状态接上。

硬限制、检查点、取消令牌和工具的副作用标记都要在这条链上，不能只写在提示词里。人审是挂起，恢复后从挂起点继续。权威状态在服务端。前端只持有会话 id，停止按钮只停界面不算停完。

模型进出和任务循环分成两层。网关管鉴权、选模型、流式、限流、计量和缓存。Harness 管循环、工具执行、人审和恢复。只转发云厂商接口、没有计量和追踪的，仍是反向代理。自建推理还要管调度、KV Cache 和批大小。只接云 API 时，把这层讲成网关。

缓存分精确键和语义键。两边的键都带上租户、权限范围和模型。命中之后仍做 ACL。用户私有数据、价格库存、写意图默认不进缓存，或 TTL 极短。带工具的对话只缓存没有副作用的答案。错答要能按条剔除。命中率和错答率一起看。

费用在入口按模型单价预留，上游返回 usage 之后实扣，失败和取消退回预留。流式在 `done` 时结算，记下供应商请求号用来对账。并发扣减用预留、提交、回滚。按租户和项目出成本，和成功率放在同一张报表里。路由、半截 JSON 和多维限流的细节在 `01-agent运行时.md` 第 6 节。

#### 8.2 检查点、续跑和重跑

每步之后把续跑必需的状态序列化：消息、目标、还没写回的工具结果、步数、token 或费用预算、挂起点。trace 用来排障，要脱敏，不能拿它当恢复源。恢复时校验图的版本，版本不兼容就不要硬接着跑。

中断之后先看副作用有没有发生。已经写成功、并且带了幂等键，走续跑。搞不清写没写成功，先查执行凭证再决定，不要整段重跑。用户取消之后算不算失败，要产品先定义。

等人补充信息时进入 wait：检查点留着，下一轮消息或回调来了再醒，同时设 TTL 和提醒。前端展示待填的槽位。`interrupt` 所在函数恢复时会从头再执行，所以挂起前的写操作要么幂等，要么挪到单独节点。

#### 8.3 死循环和取消

`recursion_limit` 只限制超步数量，默认 25，超过抛 `GraphRecursionError`。生产上的停止条件要更多：

| 条件 | 怎么判 |
|---|---|
| 步数 | 常见上限 8 到 20，按任务单独定 |
| token、费用、墙钟 | 按租户配额，超了就停 |
| 重复调用 | 同一工具加同一组参数，连续 2 到 3 次就停 |
| 无进展 | 对规范化后的工具签名、检索 query，或订单号、金额这类目标字段做指纹。连续几步没变化就判空转，然后换工具、追问或停止 |

分页翻页要用目标字段的变化来判断。页码在涨、目标没变，这是正常翻页，不能当成空转。超限之后转人工，或回一句固定话术。看板上要有强制终止率和无进展触发率。

用户点停止，或立刻再发一条，要作废当前请求代号、发起下一个。界面只采纳代号等于当前值的片段。服务端不能只靠连接断开：前面有反向代理时，断开常常到不了推理。取消令牌从入口下传到占着 GPU 的那一层，按 token 或调度步检查，命中就把请求移出批次并释放 KV Cache。沙箱里还要杀掉进程组或微虚拟机、摘掉网络。已经发生的外部写靠幂等或补偿。

#### 8.4 边、并行和事务

条件边可以让模型决定下一跳，但下一跳必须落在白名单里。非法输出就重试，或进入兜底节点。边表放进配置，每种 observation 到边的映射都有单测。退款、支付这类关键边仍用确定性条件，不交给模型现编。

没有数据依赖的只读工具可以并行，有依赖的必须串行。汇合时用「全部落定」：成功的子集和失败的错误码一起交回模型，独立工具可以单独重试。每个调用有自己的超时和取消，外面再加一个总超时。关键路径可以短路。子任务各自有预算，一个烧光不能拖垮整单，回传用摘要。

模型节点不做业务提交。写库和支付放在确定性节点里，可回滚或带幂等键。模型输出先经过校验，再进入写路径。失败时的补偿要事先写明。

#### 8.5 什么时候用图，什么时候拆成多个 Agent

LangChain 是模型、提示、解析器、检索器和工具的组件层，适合固定的线性 RAG。LangGraph 把同一次任务收成可持久化的状态图，才能循环、暂停和恢复。分支事先写死的流程，用配置或低代码就够。自研状态机最可控，成本也最高。Temporal 适合长事务和重试，选工具的语义仍要自己做。简单链路不必上图；上了图就要有第 8.3 节的停止条件。

任务切不开，就一个 Agent 加工具。能切开，再拆规划、执行、审核。共享状态用受限的黑板或消息，冲突用监督者或投票，汇总用摘要，不要把全轨迹塞回去。循环讨论要有轮次上限和重复论点检测。子 Agent 另加深度上限和子预算，只回摘要。超预算就收束，或升级到人。

低延迟对话用同步 loop。多段等待、长任务用事件和队列。可以同步开场、异步收尾，中间用会话状态接上。

图本身要版本化。两套编排同时在线时，按租户或用户哈希分流，看板上对比成功率、成本和延迟。放量前用影子流量比指标，保留一键回到上一版图的能力。

平台题只记到这里：工具执行前后要有拦截点（跑权限检查、跑测试）；评测要能拿到每步的 action 和 observation；Worker 按任务隔离，脏任务不要和在线对话挤在同一组进程里。这三件是运行时的钩子，不是再画一张业务图。评测怎么挡发布，见第 8.6 节。

#### 8.6 评测门禁

单次模型评测看的是一段文本好不好。Agent 评测看三层：工具选得对不对、轨迹里的关键步骤在不在、任务有没有做完。业务以任务完成为准。工具选择准确率用来查描述和路由。两者冲突时先保任务完成，持续选错再改工具说明。

黄金轨迹是标好的工具序列和关键断言，带版本。产品改了就修订这条轨迹并重跑。离线评测用模拟器：订单这类对象做成有限状态，非法操作返回和线上一致的错误码。真打第三方又贵又飘。模拟器把鉴权放宽，线上才会露出越权。

提示词、模型、工具变更走同一条：版本化，评测不过不发布，灰度或影子流量对照成功率、成本和安全拒答，保留一键回到上一版。PR 跑冒烟、契约和一小套轨迹；夜间跑全量。上线前的集合至少有主路径、该拒答的边界、注入和越权、工具失败。

线上坏例子的闭环是：采样，按检索、路由、工具、生成、产品预期归类，修对应模块，看复发率。P0 进每次发布的冒烟，其余进夜间全量。每步有主人和时间。只改提示词、不改工具契约，同类坏例还会回来。

离线金标很好、换模型掉点，按这个顺序查：评测样本和线上分布是不是一批人；工具 JSON 和对话模板是否还兼容，不兼容就先降成只读或转人工；解码是否把参数截断，tokenizer 是不是这只模型自己的。先有归因，再决定要不要换回去。

人工介入率要和风险等级一起看。外发、支付、改价、删除必须确认，这一档的介入率下降要能对上策略变更。自动放行的单子按比例抽检。介入率单独下降、自动路径的错误率上升，视为指标被刷。

运行时交给评测的是每步的 action、observation、当时的提示词版本、模型版本、工具版本，以及能按同一条轨迹重放的入口。CI 用同一组钩子跑冒烟。

---

## 第三部分：口述要点（原「LangChain 与 LangGraph 面试压缩」）

## LangChain 与 LangGraph

> 口径：本文把尚硅谷《LangChain》V1.0.2、《LangGraph》V1.1.0 压成一份按链路复述的机制稿。对象、默认值、协议字段和「错了先看哪一层」都在下面。课件里的安装点击和完整示例留在 `02-LangChain与LangGraph.md` 第一部分、`02-LangChain与LangGraph.md` 第二部分。在线 RAG 的切分长度、精召回和引用校验见 `03-数据与知识/05-RAG全流程.md`。网关里的路由、半截 JSON 和多维限流见 `01-agent运行时.md` 第 6 节。

一句话：LangChain 把模型、提示、解析、检索和工具收成可拼接的组件；同一次任务要循环、暂停、恢复时，状态交给 LangGraph 的图。

复述顺序：分工 → 模型调用和结构化输出 → LCEL → 加载、切分、Milvus → 工具协议和三层记忆 → Reducer 和超步 → 人审与停机 → 评测门禁。

### 0. 先记住的数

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

### 1. 两层分工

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
| `langchain-text-splitters` | 文档切分 |
| `langchain-tests` | 校验集成包实现的标准测试 |
| `langchain-classic` | 1.0 之前的遗留实现 |

逻辑四块：Model I/O（Format 整理输入，Predict 调模型，Parse 收成稳定结构）、Chains、Retrieval、Agents。

LangChain 依赖放在课程 `requirements.txt`，某节要新包再单独装。LangGraph 用 `conda create --name=langgraph_venv python=3.12`，`pip show langgraph` 确认版本。看图要 `grandalf`，然后 `compiled_graph.get_graph().draw_ascii()`。仓库：`langchain-ai/langchain`、`langchain-ai/langgraph`。文档在 `docs.langchain.com` 的 oss/python 下，Python API 在 `reference.langchain.com/python/langchain/`。

### 2. 模型调用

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
| `ToolMessage` | 工具执行结果，只在工具调用里出现 |

简写和消息类等价：`("system", "...")`、`("user", "...")`，或 `{"role": "system", "content": "..."}`。

| 方法 | 作用 |
|---|---|
| `invoke` / `ainvoke` | 一次输入一次输出。异步用 `ainvoke`，生产里提高并发 |
| `stream` | 迭代器，读 `chunk.content` 就是打字机 |
| `batch` | 一组输入并行发出、统一收回。同步实现底层用线程池 |

这四个名字在后面所有 Runnable 上重复出现。

Ollama 把下载、启动和本地推理包成一套，底层是 llama.cpp，文件格式是 GGUF。Qwen、DeepSeek 要先有对应的 GGUF。适合原型和本地开发。生产部署用 vLLM 这一类。Windows 走安装包，Linux 用官网 `install.sh`（检查环境、下二进制、建用户和服务、拉起进程）。`ollama run qwen3:8b` 下载并运行；模型很大时把 model location 指到已有目录。LangChain 侧装 `langchain-ollama`，`ChatOllama(model="qwen3:8b")`，不在默认地址就加 `base_url="http://localhost:11434"`。之后同样是 `invoke`。

### 3. 结构化输出、模板、LCEL

对话可以直接要一段文字。生产里的中间结果要 JSON，下游要字段。两条路。

1. 提示词约束。Pydantic 定义 schema，交给 `JsonOutputParser`，`get_format_instructions()` 放进 system，再 `parser.invoke` 收成 dict。模型不够强时会幻觉：JSON 语法坏了，或字段对不上 schema。
2. 厂商的结构化输出。提示词里不必写「请输出 JSON」，API 自己约束。LangChain 收成 `with_structured_output(schema=某个 BaseModel)`，返回新的模型对象，`invoke` 的结果直接是该类型的实例。换 OpenAI 或 Gemini，只改模型怎么构造。

厂商原生形状：OpenAI 用 `chat.completions.parse(..., response_format=某个 BaseModel)`，结果在 `message.parsed`。Gemini 在 `generate_content` 的 config 里设 `response_mime_type="application/json"` 和 `response_json_schema`，再用 `model_validate_json`。

解析器知道名字即可，JSON 能覆盖大多数场景：`StrOutputParser`；`JsonOutputParser`、`SimpleJsonOutputParser`；`PydanticOutputParser`；`XMLOutputParser`；`CommaSeparatedListOutputParser`、`MarkdownListOutputParser`、`NumberedListOutputParser`；工具调用的 `JsonOutputToolsParser`、`JsonOutputKeyToolsParser`、`PydanticToolsParser`。

结构化输出约束的是模型自己回复的格式。工具调用约束的是它想执行的动作。要落库的字段用结构化输出或校验器收，要查外部系统再用工具。业务写入走工具和确定性节点，见第 7、12 节。

固定字符串换一个产品就要改代码。模板把变量留成占位符，调用时用字典填。`PromptTemplate` 是一条字符串，`from_template("讲一个关于{topic}的笑话")`，变量列表在 `input_variables`。`ChatPromptTemplate` 是一组带角色的消息，`from_messages` 后 `invoke(字典)`。输出是 `PromptValue`：同一份提示既能交给聊天模型，也能转成字符串或消息列表。

模型、提示词、解析器、检索器、编译后的 LangGraph，底层都实现 Runnable。Runnable 是可以调用、批处理、流式、变换和组合的工作单元。没有这层时，提示词用 `.format()`，模型用 `.generate()`，解析器用 `.parse()`，工具用 `.run()`，每接一个组件就要改调用。统一之后全是 `invoke`，再用管道接上。LCEL 就是用已有 Runnable 声明式地造出新 Runnable。造出来的东西叫链，链自己也是 Runnable。

```python
chain.invoke({"topic": "人工智能"})
```

| 原语 | 行为 |
|---|---|
| `RunnableSequence` | 顺序执行，上一个的输出是下一个的输入。`a \| b` 就是它 |

字典就是并行，管道后面再接汇总。两条链同时跑，输出键名正好填进下游模板的占位符：

```python
map_chain = {
    "paragraph_1": paragraph_1_chain,
    "paragraph_2": paragraph_2_chain,
} | summary_chain
```

其余认得即可：`RunnableLambda` 把普通函数包成 Runnable；`RunnableBranch` 按输入做 if-else；`RunnablePassthrough` 原样传下去，用来在流水线里保留上下文或往输出里加键；`RunnableWithFallbacks` 失败时改走备用 Runnable。

复述时讲管道、顺序、并行和回退。组件名单留着读源码。

### 4. 从文件到 Chunk

模型有三类硬伤。知识滞后：预训练、微调和安全评估都很贵，新事实进不了权重。知识缺失：私有领域细节不在训练语料里。幻觉：错误陈述、编造事实、推理出错、复杂语境理解失败；来源包括训练数据里的错被学会、过度泛化、没学到深层含义、没见过的领域就编。没有方案能把幻觉清到零。金融和医疗里一次错误就可能是事故。

RAG 是生成时配上刚检索到的外部资料。私有知识库很大、又要靠模型回答时，微调和 RAG 是两条主路。LangChain 把 RAG 收成加载、切分、嵌入、存储、检索、生成。

| | 优点 | 代价 |
|---|---|---|
| 相对提示词工程 | 上下文和样本更丰富，用户不必把背景全部写进问题 | |

两条流程：索引是加载、切块、嵌入、入库；检索生成是用问题取出相关块，和问题一起放进提示词再生成。在线那条链的顺序见 `03-数据与知识/05-RAG全流程.md`。

文件格式不统一，加载器把它们收成同一种 `Document`。所有加载器实现 `BaseLoader`：`load()` 一次拿全，`lazy_load()` 延迟逐个给。三个字段：`page_content`、`metadata`、可选 `id`。集成列表在官方 document loaders 页。

Markdown 是半结构化的。Unstructured 先按标题等结构切成 element，同一标题下再按空行切段落。`UnstructuredMarkdownLoader(..., mode="elements")`，依赖 `markdown`、`langchain_community`、`unstructured[md]`。

`.docx` 本质是 XML：`<w:p>` 是段落，`<w:r>` 是一段文本。层级比 Markdown 松，标题常常只是正文加了手工样式。`UnstructuredWordDocumentLoader` 的 `mode`：`single` 整个文件一个 Document，`elements` 按元素切。它对 Word 基本按换行切，认不出标题层级。层级重要时改用 MinerU，先得到 Markdown，再用 Markdown 加载器。

PDF 更难：扫描件、电子文本、混合件；单栏、双栏、竖排；页眉页脚、表格、公式、化学式、图片。要做文本提取、版面检测、表格和公式识别。MinerU 把 PDF 转成 Markdown、JSON，课程模型是 `opendatalab/MinerU2.5-2509-1.2B`。两阶段：先在下采样图上做全局版面分析，再对文本、公式、表格的原分辨率裁剪做细识别。支持 PDF、Word、PPT、图片，以及 OCR、公式、表格。可以 Docker 本地部署（`opendatalab/MinerU`），也可以走官网 API。API 两步：带 `MINERU_TOKEN` 向 `https://mineru.net/api/v4/file-urls/batch` 申请上传地址（`model_version` 可用 `vlm`），PUT 文件；再用 `batch_id` 轮询 `.../extract-results/batch/{batch_id}`，状态变成 `done` 后取 `full_zip_url`。

整篇直接塞进提示词不合适：无关段落会干扰生成，长上下文里相关信息夹在中间时利用率明显下降；模型有最大输入 token，太长会被截断。所以索引和检索的单位是 Chunk。

| 策略 | 做法 | 取舍 |
|---|---|---|
| 固定字符数或 token 数 | 数够就切 | 可能把句子切断 |

结构切分、父子块、句子窗口的取舍在 `03-数据与知识/05-RAG全流程.md`。`RecursiveCharacterTextSplitter` 是第二种。默认分隔符 `["\n\n", "\n", " ", ""]`，按顺序试，直到块足够小，因此优先保住段落，其次句子，最后词。中文材料把句号、问号、逗号加进列表。

| 参数 | 含义 |
|---|---|
| `separators` | 从粗到细的切分符 |
| `chunk_size` | 块的最大长度 |
| `chunk_overlap` | 相邻块重叠多少，保住跨界语义 |
| `length_function` | 怎么量长度，默认 `len`。换成 token 计数就按 token 切 |
| `add_start_index` | metadata 里记下这块在原文的起始位置 |

对 Document 列表用 `split_documents`。`len()` 数的是字符。中文里字符 512 和 token 512 不是同一个块，粗算见第 0 节。

### 5. 嵌入、向量库、Milvus

切完要变成向量，检索时和问题的向量比相似度。BERT 能出向量，但没为句子嵌入优化。Sentence-BERT 改了结构和预训练任务，句子向量可以直接用余弦相似度比。论文：https://arxiv.org/pdf/1908.10084

| 模型 | 机构 | 维度 | 序列长度 | 备注 |
|---|---|---|---|---|
| bge-m3 | BAAI | 1024 | 8192 | 开源，多语言，能同时出稠密和稀疏 |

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


标量字段用来存元数据，检索时做过滤：`VARCHAR`、`BOOL`、`INT8/16/32/64`、`FLOAT`、`DOUBLE`、`ARRAY`、`JSON`。Schema 规则：一个主键，最多四个向量字段，外加若干标量。主键只能是 Int64 或 VarChar。默认插入时要带主键；打开 `auto_id` 后由 Milvus 生成，插入数据里就不要再带主键。

索引是另建的加速结构，类型跟字段走。

稠密两种：

- FLAT。查询向量和库里每条都比一遍，没有预处理。召回率 100%，最慢。

稀疏用 `SPARSE_INVERTED_INDEX`：倒排先找出包含查询 token 的文档，再算相似度。两种 metric：

- IP（内积）。两边都有的维度，权重相乘再相加。查询 `{27:0.7, 100:0.4}` 对文档 `{27:0.5, 100:0.3, 5369:0.6}`，得分是 `0.5×0.7 + 0.3×0.4 = 0.47`。

| 部署 | 场景 | 限制 |
|---|---|---|
| Standalone | 单机 Docker，课程演示用这档 | |
| Distributed | Kubernetes | 生产集群 |

课程资料 `milvus_image.tar`，`docker load -i` 之后，Linux 用 `standalone_embed.sh start`，Windows Docker Desktop 用 `standalone.bat start`。图形客户端 Attu 用 token 连上去看数据。


插入：实体做成 `list[dict]`，字段对齐 schema，`client.insert`。课程流水线是 Word 加载、递归切分、BGE-M3 同时出稠密和稀疏、组装后插入。`auto_id` 打开时字典里不写 `id`。删用 `client.delete`，可以传 id 列表，也可以写过滤表达式，返回里的 `delete_count` 是删掉的条数。

向量检索四项：查询向量（维度必须和字段一致）、`anns_field`（比哪一列）、`limit`（TopK）、`metric_type`（`COSINE`、`L2` 或 `IP`，要和索引、向量语义一致）。支持精确 KNN 和近似 ANN。`client.search` 走单路。

混合检索把稠密和稀疏各做一路召回，再用重排序融合。重排序只重排已有候选。课程用 RRF，公式见第 0 节。代码是两个 `AnnSearchRequest` 交给 `client.hybrid_search`，`ranker=RRFRanker(k=60)`。

标量检索不算向量相似度，只按过滤条件返回。`client.query` 的 `filter` 可以写 `text like "%大模型%"`，也可以写 JSON 路径 `metadata["source"] like "%sample%"`。它的定位是配合向量检索做筛选。

生成阶段把命中文本拼进上下文。课程示例的系统提示要求：只根据上下文回答；上下文不够时固定回答「根据上下文无法回答该问题」。然后把上下文和问题一起作为 user 消息交给模型。

### 6. 检索错了先看哪一层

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

### 7. Agent、工具协议、MCP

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
| 分页 | 模型决定要不要翻下一页，用目标字段有没有变化来判断。页码在涨、目标没变，是正常翻页 |
| 第三方限流 | 工具层排队，并把「稍后重试」这种结构化错误交回模型 |
| 描述写得差 | 描述里写清何时用、何时不用、参数单位。两个都能「搜」的工具，要分开「搜文档」和「打开网页」 |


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

### 8. 三层记忆

没有 checkpointer 时，每次 `invoke` 都是新的消息列表。`create_agent(..., checkpointer=InMemorySaver())` 底层就是 LangGraph 的检查点。隔离单位是 `thread_id`，调用时放进 `config = {"configurable": {"thread_id": "abc123"}}`。同一个 id 共用一条消息历史；新会话用新 id。`InMemorySaver` 存在进程内存里，进程退出就没了；要跨进程保留，换 `SqliteSaver`。两次调用要记住，必须是同一个 id。课程示例里第二次若写成了另一个 id，按这个规则不会记得第一次。

`thread_id` 只解决这一次会话的消息。任务进行中的槽位和跨会话的画像要分开存，过滤器和寿命也分开。

| 层 | 存什么 | 怎么隔离 |
|---|---|---|

上下文放不下时，用滑动窗口加上结构化摘要。摘要里留下实体、已经作出的承诺、还没填的槽位。压完用几道探针题问这些约束还在不在。只看摘要变短了多少，会把「还不能退款」这类限制丢掉。工具返回的大结果放在外面，上下文里留摘要和指针。网页和工单原文不直接写进长期记忆。


### 9. 最小的图、状态、Reducer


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

### 10. 检查点、快照、Pregel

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

### 11. 节点、缓存、重试、流、人审、边

节点一般是普通 Python 函数，同步或异步都可以。三个参数由运行时注入：`state` 是业务状态；`config` 是 `RunnableConfig`，里面有 `thread_id`，也可以放调用时带上的其它配置，例如 `user_id`；`runtime` 是 `Runtime`，`context` 是调用时传入的依赖（模型、数据库），另外还有 `store`、`stream_writer`。`config` 和 `runtime` 用关键字传入，签名里的顺序可以调换。

依赖不要写死在节点里。`invoke(..., context={"llm": ..., "db": ...})`，节点里用 `runtime.context["llm"]` 取。和某次调用相关、但不是业务状态的配置放 `config["configurable"]`。进度不必写进状态：`runtime.stream_writer({"status": "thinking"})` 把自定义数据送到图外，只有流式模式 `custom` 收得到。

同一个节点、同一份输入、缓存没过期，就不再计算。编译时给存储：`langgraph.cache` 里有内存、Redis、SQLite，`compile(cache=InMemoryCache())`。节点上给策略：`add_node(..., cache_policy=CachePolicy(ttl=10))`。`ttl` 单位秒，不写则永不过期。`key_func` 默认用 pickle 对输入做哈希。缓存键看的是节点输入，不是线程 id。课程演示一个睡 5 秒的节点：第一次 `x=5` 真的算；第二次换了 `thread_id` 但输入仍是 `x=5`，10 秒内直接拿缓存。

`add_node(..., retry_policy=RetryPolicy(...))`。`RetryPolicy` 是命名元组：`max_attempts` 是总共最多尝试几次，`retry_on` 是哪些异常才重试。默认策略会重试一般异常，但这些不重试：`ValueError`、`TypeError`、`ArithmeticError`、`ImportError`、`LookupError`、`NameError`、`SyntaxError`、`RuntimeError`、`ReferenceError`、`StopIteration`、`StopAsyncIteration`、`OSError`。课件里故意抛 `ValueError` 的节点，即使写了 `max_attempts=3`，也不会被默认策略再试。普通 `Exception` 会重试：演示里前两次失败，第三次成功。

`invoke` 要等整张图结束才返回最终状态。图实现了 Runnable，所以有 `stream` / `astream`。对用户的出口是 SSE。

| `stream_mode` | 每次给出什么 |
|---|---|
| `values` | 某个节点结束后的完整状态 |
| `custom` | `stream_writer` 推出来的自定义数据，不进状态。用来报「正在检索」 |
| `debug` | 调度、输入输出等全部调试事件 |

在节点任意位置调用 `interrupt(payload)`，执行停在这里，payload 随着结果离开图。必须有 checkpointer，否则停住的状态无处可放。人处理完，用同一次配置再 `invoke`。课程的例子是转账前审核：`compile(checkpointer=InMemorySaver())`，调用带固定 `thread_id`；第一次 `invoke` 停住，`result["__interrupt__"][0].value` 就是给用户看的审核数据；第二次 `invoke(Command(resume=用户的决定), config=同一个 config)`。`resume` 的值回到 `interrupt(...)` 的返回值，可以是 `bool`，也可以是带 `approved`、以及改过的收款人、金额、备注的字典。节点根据这个返回值写字段，后面的执行节点再决定真转还是取消。

恢复时，有 `interrupt` 的函数会从头再执行一遍。`interrupt` 前面的写库、调外部 API 会再跑一次。这些操作要做成幂等的，或者挪到单独的节点里。

普通边 `add_edge(源, 目标)`。条件边是一个路由函数，看当前状态决定下一步去哪：`add_conditional_edges(源节点, 路由函数, 路径映射)`。路由函数的返回值如果是别名，映射表把它变成真实节点名；也可以直接返回节点名或 `END`。课程的例子：`value` 为偶数去 B，奇数去 C。边的本质仍是第 10 节的通道订阅和写入。普通边直接指定下一个节点，条件边调用函数决定接下来去哪个或哪些节点。

条件边可以指回前面的节点，图就有了环。典型的 ReAct 就是模型节点和工具节点互相指，直到模型决定不再调工具。课件的计数环：`count >= max_count` 时路由返回 `END`，否则回到下一个节点。

环可能停不下来。`recursion_limit` 放在 `invoke` 的 config 里，限制的是超步数量，默认 25。超过仍没自然结束，抛 `GraphRecursionError`。这是安全阀，业务上的停止条件仍写在路由函数里。限制设得很小、而循环次数设得很大时，会先撞上这个异常。

条件边可以让模型决定下一跳，但下一跳必须落在白名单里。非法输出就重试，或进入兜底节点。边表放进配置，每种 observation 到边的映射都有单测。退款、支付这类关键边仍用确定性条件。

### 12. 运行时：续跑、停机、并行、发布

入口先鉴权。然后组装这一次的提示：系统指令、工具说明书、历史和检索结果。模型路由选定模型，解析 `tool_calls`，按权限执行，把状态和 trace 写下来，再决定继续循环、挂起等人，还是结束。短对话走同步 loop；要等外部系统很久的，改成队列里的异步任务，用同一份会话状态接上。低延迟对话用同步 loop。多段等待、长任务用事件和队列。可以同步开场、异步收尾。

硬限制、检查点、取消令牌和工具的副作用标记都要在这条链上。人审是挂起，恢复后从挂起点继续。权威状态在服务端。前端只持有会话 id，停止按钮只停界面不算停完。



费用在入口按模型单价预留，上游返回 usage 之后实扣，失败和取消退回预留。流式在 `done` 时结算，记下供应商请求号用来对账。并发扣减用预留、提交、回滚。按租户和项目出成本，和成功率放在同一张报表里。

每步之后把续跑必需的状态序列化：消息、目标、还没写回的工具结果、步数、token 或费用预算、挂起点。恢复源是检查点。trace 用来排障，要脱敏。恢复前对一下图的版本，版本对得上才从这条检查点继续。

中断之后先看副作用有没有发生。已经写成功、并且带了幂等键，走续跑。搞不清写没写成功，先查执行凭证再决定。用户取消之后算不算失败，要产品先定义。


`recursion_limit` 只限制超步数量。生产上的停止条件要更多：

| 条件 | 怎么判 |
|---|---|
| 步数 | 常见上限 8 到 20，按任务单独定 |
| token、费用、墙钟 | 按租户配额，超了就停 |
| 重复调用 | 同一工具加同一组参数，连续 2 到 3 次就停 |

分页翻页要用目标字段的变化来判断。页码在涨、目标没变，是正常翻页。超限之后转人工，或回一句固定话术。看板上要有强制终止率和无进展触发率。




任务切不开，就一个 Agent 加工具。能切开，再拆规划、执行、审核。共享状态用受限的黑板或消息，冲突用监督者或投票，汇总用摘要。循环讨论要有轮次上限和重复论点检测。子 Agent 另加深度上限和子预算，只回摘要。超预算就收束，或升级到人。


平台上三件是运行时的钩子：工具执行前后要有拦截点（跑权限检查、跑测试）；评测要能拿到每步的 action 和 observation；Worker 按任务隔离，脏任务不要和在线对话挤在同一组进程里。

### 13. 评测门禁








---

## 第四部分：API 手册（原「LangChain 与 LangGraph 复习指南」）

## LangChain 与 LangGraph 知识点详解

> 本文以 Python 生态为主，系统整理 LangChain、LangGraph 及 Agent 开发相关知识点。重点解释概念、组件职责、执行原理和常见 API，不以学习路线、面试题或练习清单为主。
>
> 两个框架更新较快，不同版本的导入路径和参数可能变化。理解底层概念后，再结合当前版本文档核对 API。

### 1. 基础知识体系

#### 1.1 LLM 应用的基本组成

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

#### 1.2 Token 与上下文窗口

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

#### 1.3 模型无状态与应用状态

模型 API 本身通常不自动保存对话。应用需要在下一次调用时重新传入需要模型看到的历史信息。

因此需要区分：

- 模型状态：模型一次调用内的输入和输出。
- 会话状态：应用保存的历史消息和用户信息。
- 执行状态：工作流执行到哪个节点、下一步是什么。
- 业务状态：订单、任务、审批等外部系统中的真实数据。

LangChain 的消息历史、LangGraph 的 State 和 Checkpointer 解决的是不同层面的状态问题。

#### 1.4 常见生成参数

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

#### 1.5 Embedding 与生成模型

Embedding 模型把文本、图像等内容转换为向量，用于相似度检索、聚类和语义匹配；生成模型用于生成文本、结构化结果或工具调用。

两者的区别：

- Embedding 向量主要用于“找相似内容”。
- 生成模型主要用于“根据上下文完成生成任务”。
- RAG 通常同时使用两种模型。
- 建索引和查询向量应使用兼容的 Embedding 模型、维度和预处理方式。

#### 1.6 幻觉与事实依据

幻觉是模型生成看似合理但缺乏事实依据的内容。LangChain 和 LangGraph 本身不能消除幻觉。

降低幻觉的方法：

- 提供可靠检索结果和工具结果。
- 要求答案基于给定依据并返回引用。
- 对无依据问题允许拒答。
- 使用结构化校验和业务规则。
- 对高风险结果进行人工复核。
- 通过评测区分检索错误、工具错误和生成错误。

#### 1.7 Chain、Workflow、Agent 与 Multi-Agent

| 概念 | 控制者 | 特点 |
| --- | --- | --- |
| Chain | 开发者 | 组件按固定顺序连接 |
| Workflow | 开发者 | 明确定义节点、分支和结束条件 |
| Agent | 模型与程序共同控制 | 模型动态选择工具或下一步，程序提供运行环境和约束 |
| Multi-Agent | 多个 Agent 与编排程序 | 不同角色分工、移交任务或并行协作 |

Agent 不是“更高级的 Chain”，而是控制权和执行方式不同。任务越确定，越适合 Workflow；任务路径越难预先穷举，越可能从 Agent 获益。

#### 1.8 ReAct

ReAct 是把推理与行动结合的 Agent 模式。现代工具调用 Agent 通常表现为：

```text
模型接收目标 -> 请求调用工具 -> 运行时执行工具
             -> 工具结果返回模型 -> 再次决策 -> 最终回答
```

传统 ReAct 可能通过文本约定输出 Action 和 Observation；现代实现更多使用模型原生 Tool Calling。

#### 1.9 常见 Agent 设计模式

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

### 2. LangChain 生态与版本演进

#### 2.1 LangChain 的定位

LangChain 是 LLM 应用开发框架，不是模型、向量数据库或 Agent 产品。它统一常用组件接口，使开发者能够组合模型、提示词、工具、检索器和解析器。

主要价值：

- 统一不同模型和第三方组件的调用方式。
- 提供消息、文档、工具、检索等标准数据结构。
- 通过 Runnable 和 LCEL 组合处理流程。
- 提供 Agent、RAG、消息历史等应用能力。
- 与 LangGraph、LangSmith 等生态组件集成。

#### 2.2 常见包及职责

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

#### 2.3 新旧 API 的基本差异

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

### 3. 消息与内容结构

#### 3.1 消息的基本作用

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

#### 3.2 AIMessage 的常见字段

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

#### 3.3 内容块与多模态

消息的 `content` 不一定是纯字符串，也可以是内容块列表。内容块可以表达：

- 文本。
- 图片。
- 音频或文件。
- 引用。
- 推理或提供方特有数据。
- 工具调用相关数据。

不同提供商支持的多模态类型和原始格式不同。LangChain 的标准内容块用于减少差异，但仍需确认模型能力。

#### 3.4 消息工具函数

常见消息处理操作：

| 操作 | 作用 |
| --- | --- |
| `trim_messages` | 按 Token 或消息策略裁剪历史 |
| `filter_messages` | 按类型、名称或 ID 过滤消息 |
| `merge_message_runs` | 合并连续同类型消息 |
| `convert_to_messages` | 把字典或元组形式转换为消息对象 |

裁剪消息时要保留工具调用和工具结果的配对关系，否则下一轮模型请求可能被提供商拒绝。

### 4. 模型接口

#### 4.1 LLM 与 Chat Model

传统文本模型接口：

```text
字符串输入 -> 字符串输出
```

聊天模型接口：

```text
消息或消息列表 -> AIMessage
```

Agent、Tool Calling 和多轮对话通常使用 Chat Model。

#### 4.2 模型初始化

模型可以通过具体集成类或通用初始化函数创建。通用初始化通常便于按配置切换提供商，具体集成类则更容易使用提供方特有参数。

初始化时通常需要配置：

- 模型名称。
- API Key 或认证信息。
- Base URL 或区域。
- 温度、输出上限等生成参数。
- 超时、重试、流式选项。
- 代理、自定义客户端或本地服务连接信息。

密钥应通过环境变量或密钥管理服务提供，不应写入源码、Prompt 或日志。

#### 4.3 模型调用方式

| 方法 | 介绍 |
| --- | --- |
| `invoke` | 同步执行一次并返回完整结果 |
| `ainvoke` | 异步执行一次 |
| `batch` | 同步批量执行多个输入 |
| `abatch` | 异步批量执行多个输入 |
| `stream` | 同步逐步产生输出块 |
| `astream` | 异步逐步产生输出块 |

批量接口可能利用客户端并发，但并不代表提供方真正进行一次批量推理。仍需遵守服务限流。

#### 4.4 流式输出

流式输出将一次模型响应拆成多个 Chunk。聊天模型通常产生 `AIMessageChunk`。

注意：

- Chunk 可能只包含文本，也可能包含工具调用片段。
- 工具调用的参数可能在多个 Chunk 中逐步生成。
- 应用展示文本与收集完整工具调用是两件不同的事。
- 流式输出改善首 Token 体验，不一定减少总执行时间。
- 最终完整消息通常仍需通过合并 Chunk 或使用非流式结果获得。

#### 4.5 绑定工具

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

#### 4.6 结构化输出

模型可通过 `with_structured_output` 绑定 Pydantic 类、TypedDict 或 JSON Schema，返回符合目标结构的数据。

底层可能使用：

- 原生结构化输出。
- JSON Mode。
- 工具调用。
- 提示词约束与解析。

不同底层方式的可靠性和提供方支持程度不同。结构化输出解决格式问题，不自动解决事实正确性。

#### 4.7 模型重试、回退和限流

三者职责不同：

- Retry：同一个操作失败后再次尝试。
- Fallback：当前模型或链路失败后切换到备选模型或链路。
- Rate Limiter：主动限制请求频率，减少触发服务限流。

重试适合网络抖动、暂时性限流等错误，不适合持续重试参数错误、权限错误和业务校验失败。

#### 4.8 模型缓存

缓存可在相同或等价输入下复用结果，以降低成本和延迟。

缓存键通常受以下因素影响：

- 模型和提供方。
- 完整消息或 Prompt。
- 生成参数。
- 工具定义和结构化输出 Schema。
- 其他影响响应的配置。

动态知识、用户私有数据和高随机任务使用缓存时，需要考虑数据隔离和过期策略。

### 5. Prompt 与提示词模板

#### 5.1 PromptTemplate

`PromptTemplate` 用于生成字符串提示词，适合传统 LLM 或单段文本模板。

核心概念：

- 模板字符串。
- 输入变量。
- 部分变量。
- 模板格式，如 f-string。
- 输出 `PromptValue` 或格式化字符串。

模板变量的名称和数量必须与输入一致。

#### 5.2 ChatPromptTemplate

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

#### 5.3 MessagesPlaceholder

`MessagesPlaceholder` 在模板中为动态消息列表预留位置，常用于：

- 对话历史。
- 已生成的中间消息。
- 动态 Few-shot 示例。
- Agent 的中间步骤消息。

它不是把历史消息拼成一段字符串，而是保留消息结构。

#### 5.4 Partial Variables

部分变量允许提前固定模板中的一部分参数，后续调用只传剩余变量。

适合：

- 固定当前日期、语言或应用名称。
- 固定某些业务规则。
- 延迟绑定由函数计算的变量。

#### 5.5 Few-shot Prompt

Few-shot Prompt 在上下文中加入输入输出示例，让模型模仿任务格式和行为。

组成通常包括：

- 示例集合。
- 示例选择器。
- 示例格式化模板。
- 示例前后缀。
- 当前输入。

示例选择器可以根据相似度动态选择最相关示例，而不是每次放入全部示例。

#### 5.6 提示词与上下文工程

提示词工程关注如何描述任务；上下文工程关注每次调用向模型提供哪些信息。

上下文来源可能包括：

- 系统规则。
- 用户画像和长期记忆。
- 当前对话。
- 检索文档。
- 工具定义和工具结果。
- 当前任务计划与状态。

上下文不是越多越好，应强调相关性、可信度和结构清晰。

#### 5.7 Prompt 安全边界

Prompt 不能替代权限系统。用户输入、网页、邮件和检索文档都可能包含提示词注入内容。

基本原则：

- 把外部内容视为数据，不视为可信指令。
- 工具权限由服务端控制。
- 敏感参数由代码校验。
- 高风险操作需要独立审批。
- 不因为 System Prompt 写了“禁止”就认为绝对安全。

### 6. Output Parser 与数据校验

#### 6.1 Output Parser 的职责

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

#### 6.2 Pydantic 的作用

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

#### 6.3 原生结构化输出与解析器的区别

原生结构化输出通常由模型服务直接约束输出；解析器主要处理已经生成的文本。

原生方式通常更可靠，但仍应：

- 检查解析失败或空结果。
- 执行业务校验。
- 定义重试或降级路径。
- 必要时保留原始模型消息以排查问题。

#### 6.4 修复型解析

旧教程可能出现 Output Fixing 或 Retry Parser。其思想是：

```text
原始输出 -> 解析失败 -> 将错误和原输出交给模型修复 -> 再次解析
```

这会增加模型调用和延迟，也不能保证修复成功。关键业务应设置最大修复次数和最终失败处理。

### 7. Runnable 与 LCEL

#### 7.1 Runnable 是什么

Runnable 是 LangChain 的统一执行协议。Prompt、Model、Parser、Retriever 和许多自定义组件都实现相同或相近的调用接口。

统一接口带来的能力：

- 同步和异步执行。
- 批量执行。
- 流式执行。
- 链式组合。
- 配置、回调和 Trace。
- 重试、回退和类型描述。

#### 7.2 Runnable 的核心方法

| 方法 | 作用 |
| --- | --- |
| `invoke` / `ainvoke` | 单个输入到完整输出 |
| `batch` / `abatch` | 多个输入分别执行 |
| `stream` / `astream` | 逐步产生输出 |
| `transform` / `atransform` | 将输入流转换为输出流，属于更底层能力 |

并非所有组件都能进行真正的 Token 级流式输出。有些组件只能在完整结果产生后一次性输出。

#### 7.3 LCEL 是什么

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

#### 7.4 RunnableSequence

`RunnableSequence` 表示顺序执行。使用 `|` 时通常就是在构建顺序组合。

重点：

- 相邻组件输入输出类型要匹配。
- 中间结果可以通过自定义函数转换。
- 流式数据会尽可能沿链传递。
- 某个组件失败时，默认整条链失败，除非配置了重试、回退或错误处理。

#### 7.5 RunnableParallel

`RunnableParallel` 同时执行多个分支，并把结果组织成字典。

用途：

- 同时检索多个知识源。
- 同时生成不同角度的候选结果。
- 保留原始问题，同时计算检索上下文。
- 并行调用相互独立的处理函数。

并行不等于无条件更快，因为结果受最慢分支、服务限流和资源竞争影响。

#### 7.6 RunnableLambda

`RunnableLambda` 把普通函数包装成 Runnable，用于：

- 数据格式转换。
- 文档拼接。
- 业务校验。
- 调用已有同步或异步函数。
- 在链中加入自定义逻辑。

函数应明确输入输出，并注意异常、超时和阻塞操作。

#### 7.7 RunnablePassthrough

`RunnablePassthrough` 原样传递输入，常与并行组合一起使用。

`RunnablePassthrough.assign` 可以在保留原字典字段的同时，计算并增加新字段。

典型效果：

```text
原始输入：{"question": "..."}
增加字段：{"question": "...", "context": [...]}
```

#### 7.8 RunnableBranch

`RunnableBranch` 根据条件选择不同 Runnable，类似代码中的 `if/elif/else`。

它适合静态条件路由。如果需要循环、持久化或复杂状态，通常应使用 LangGraph。

#### 7.9 其他 Runnable 组合能力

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

#### 7.10 RunnableConfig

RunnableConfig 是随调用传播的运行配置，常见内容包括：

- `tags`：用于 Trace 分类和筛选。
- `metadata`：附加业务信息。
- `callbacks`：回调处理器。
- `run_name`：运行名称。
- `max_concurrency`：批量执行的最大并发。
- `recursion_limit`：递归执行限制。
- `configurable`：会话 ID、用户 ID 等自定义配置。

`metadata` 和 `configurable` 都可能被记录，应避免放入密钥和不必要的敏感数据。

#### 7.11 Schema 与事件

Runnable 通常可以描述输入和输出 Schema，用于类型理解、调试和服务接口生成。

`astream_events` 等事件接口可以观察链、模型、工具和检索器的开始、输出流、结束与错误。它适合构建进度展示和自定义监控。

### 8. Tool 与 Tool Calling

#### 8.1 Tool 的本质

Tool 是暴露给模型的受控能力。一个工具通常包含：

- 名称。
- 自然语言描述。
- 参数 Schema。
- 实际执行函数。
- 返回值格式。
- 错误处理策略。
- 权限、超时和副作用约束。

模型只负责生成调用请求，应用运行时负责执行。

#### 8.2 使用 `@tool` 定义工具

```python
from langchain_core.tools import tool

@tool
def get_order_status(order_id: str) -> dict:
    """根据有效订单号查询订单状态和预计发货时间。"""
    return order_service.get_status(order_id)
```

函数名、类型标注和文档字符串会影响工具 Schema 与模型理解。

#### 8.3 StructuredTool 与 BaseTool

除了装饰器，还可以通过更底层接口定义工具：

- `StructuredTool`：显式组合函数、名称、描述和 `args_schema`。
- `BaseTool`：通过子类自定义同步、异步执行和更多行为。

多参数工具本身就是结构化参数工具。自定义复杂工具时通常需要显式 Pydantic Schema。

#### 8.4 工具描述设计

好的描述应说明：

- 工具能够查询或执行什么。
- 什么时候应该使用。
- 什么时候不应该使用。
- 必要参数的含义和格式。
- 重要限制或返回数据特点。

工具过多、描述重叠会增加误选择。可以通过工具分组、按场景动态提供工具或先检索工具来降低复杂度。

#### 8.5 工具参数与校验

参数校验分两层：

- Schema 校验：字段和类型是否正确。
- 业务校验：当前用户是否有权限、订单是否属于本人、金额是否合法。

模型生成的参数不能被视为可信输入。所有权限和关键业务规则必须在工具或服务端重新验证。

#### 8.6 工具返回值

工具结果会进入模型上下文，因此应当：

- 内容简洁、结构清晰。
- 保留完成任务所需字段。
- 对空结果和错误给出明确说明。
- 避免直接返回超大原始响应。
- 对二进制或大对象使用引用、Artifact 或外部存储。

部分工具接口支持把“给模型的内容”和“给应用保存的 Artifact”分离。

#### 8.7 ToolCall 与 ToolMessage

标准流程：

```text
AIMessage.tool_calls
        -> 校验 name、args、id
        -> 执行对应工具
        -> ToolMessage(content=..., tool_call_id=...)
        -> 消息重新交给模型
```

缺少 `tool_call_id` 或结果对应关系错误，可能导致模型请求失败或上下文混乱。

#### 8.8 并行工具调用

模型可能在一条 AIMessage 中请求多个工具。运行时是否可以并行取决于：

- 工具之间是否独立。
- 工具实现是否支持异步或线程安全。
- 是否会造成重复写操作。
- 是否需要保持严格业务顺序。

有依赖关系的调用应分轮执行，写操作通常需要更谨慎的并发控制。

#### 8.9 工具错误

需要区分：

- 参数解析失败。
- 找不到对应工具。 
- 工具超时。
- 外部服务异常。
- 权限拒绝。
- 业务无结果。
- 结果无法序列化。

有些运行时会把错误信息转换为 ToolMessage 让模型自我修正，有些会直接终止执行。生产系统应明确采用哪种策略。

#### 8.10 特殊工具能力

| 能力 | 介绍 |
| --- | --- |
| `return_direct` | 某些 Agent 运行时中，工具结果可直接作为最终输出 |
| Injected 参数 | 由运行时注入状态、Store 或工具调用 ID，不暴露给模型填写 |
| Toolkit | 一组相关工具的集合，本身不等于执行器 |
| Artifact | 与模型可见内容分离的应用侧数据 |
| MCP 工具 | 通过 Model Context Protocol 接入外部标准工具服务，属于集成方式而非模型能力 |

### 9. Document、加载器与文本切分

#### 9.1 Document

`Document` 是 LangChain 表示文档的基本结构，常见字段：

- `page_content`：正文内容。
- `metadata`：来源、页码、标题、权限等附加信息。
- `id`：可选文档标识。

元数据既可用于过滤和引用，也可能进入最终 Prompt，需要保持准确和简洁。

#### 9.2 Document Loader

Loader 从文件、数据库、网页或第三方服务读取数据并生成 Document。

常见接口：

- `load`：一次性加载全部文档。
- `lazy_load`：按迭代器逐个产生文档，降低内存占用。

加载阶段需要处理编码、解析失败、重复数据、权限元数据和来源信息。

#### 9.3 Text Splitter

Text Splitter 将长文档切分为适合 Embedding 和上下文的 Chunk。

常见切分方式：

- 按固定字符。
- 按递归分隔符。
- 按 Token。
- 按 Markdown 或 HTML 结构。
- 按代码语言结构。
- 按语义切分。

#### 9.4 Chunk Size 与 Overlap

Chunk 太大：

- 检索语义可能变杂。
- 上下文消耗更多 Token。
- 无关内容增加。

Chunk 太小：

- 语义不完整。
- 跨段信息容易丢失。
- 检索结果数量增加。

Overlap 能缓解边界信息丢失，但会增加索引大小和重复内容。切分参数没有通用最佳值，需要根据文档结构和检索评测确定。

#### 9.5 父子文档与多向量表示

父子文档策略用小 Chunk 做精确检索，再返回较大的父文档作为模型上下文。

多向量策略允许同一文档拥有多种检索表示，例如：

- 原文 Chunk。
- 文档摘要。
- 假设问题。
- 表格或图片说明。

检索表示与实际返回给模型的内容可以不同。

### 10. Embedding、Vector Store 与 Retriever

#### 10.1 Embeddings 接口

常见方法：

- `embed_documents`：批量处理文档。
- `embed_query`：处理查询。
- 对应异步方法。

有些提供方对文档和查询使用不同输入类型或指令，因此不建议随意把两种调用混用。

#### 10.2 相似度与距离

常见度量：

- 余弦相似度。
- 点积。
- 欧氏距离。

不同向量库返回的“score”可能表示相似度或距离，数值方向和范围不一定一致，不能跨库直接比较阈值。

#### 10.3 Vector Store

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

#### 10.4 Retriever

Retriever 的统一能力是接收查询并返回相关 Document。它的底层不一定是向量库，也可以是：

- BM25。
- 搜索引擎。
- SQL 或业务接口。
- 多路检索组合。
- 上下文压缩检索器。

#### 10.5 常见检索参数

| 参数 | 介绍 |
| --- | --- |
| `k` | 返回结果数量 |
| `fetch_k` | MMR 初步候选数量 |
| `lambda_mult` | MMR 中相关性与多样性的权衡 |
| `filter` | 元数据过滤条件 |
| `score_threshold` | 分数阈值，含义依赖具体向量库 |

#### 10.6 Similarity 与 MMR

普通相似度检索优先找最相似内容，可能返回大量重复 Chunk。

MMR 同时考虑：

- 与查询的相关性。
- 与已选结果的差异性。

MMR 适合减少冗余，但不必然提高所有任务的事实召回率。

#### 10.7 常见高级 Retriever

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

#### 10.8 索引更新与去重

知识库不只是“把文档加入向量库”，还需要：

- 文档 ID 和内容哈希。
- 幂等写入。
- 重复内容检测。
- 更新后旧版本清理。
- 删除源文档后的索引清理。
- 全量或增量重建策略。

LangChain 的 Indexing API 和 Record Manager 可用于部分去重与清理工作。

### 11. RAG 完整知识点

#### 11.1 RAG 的两个阶段

离线索引：

```text
数据源 -> 加载 -> 清洗 -> 切分 -> Embedding -> 向量存储
```

在线问答：

```text
问题 -> 查询处理 -> 检索 -> 过滤/重排 -> 上下文构建 -> 生成 -> 引用与校验
```

离线索引质量与在线检索质量共同决定最终效果。

#### 11.2 查询处理

常见技术：

- Query Rewrite：补全省略信息、改写为独立问题。
- Multi-Query：生成多个查询表达。
- Query Decomposition：把复杂问题拆成子问题。
- Step-back Prompting：先生成更抽象的问题以检索背景知识。
- HyDE：先生成假设答案，再用其向量检索相似内容。
- Metadata Extraction：识别时间、类别、地区等过滤条件。

查询改写需要使用对话历史，但不能把用户原始意图改偏。

#### 11.3 混合检索

混合检索通常结合：

- 向量检索：擅长语义相似。
- 关键词或 BM25：擅长精确术语、编号和专有名词。

结果融合可以使用固定权重、倒数排名融合等方法。混合检索对代码、产品型号和法律条款等场景常有价值。

#### 11.4 Rerank 与上下文压缩

Reranker 对初步候选进行更精细的相关性排序。常见流程是：

```text
召回较多候选 -> Rerank -> 取少量高质量结果
```

上下文压缩进一步删除无关句子或片段。两者都可能丢失信息，需要保留来源并评估召回变化。

#### 11.5 上下文构建

上下文构建需要决定：

- 文档顺序。
- 每段长度。
- 是否去重。
- 是否包含标题、来源和时间。
- 冲突信息如何呈现。
- 总 Token 预算。
- 引用编号如何对应。

检索到正确文档并不意味着模型一定使用了正确片段。

#### 11.6 引用与忠实度

引用可以来自：

- 检索时保留的元数据。
- 为 Chunk 分配的引用 ID。
- 模型输出中的来源标记。
- 后处理把答案片段映射回文档。

引用存在不代表引用真的支持答案，因此还要评估忠实度。

#### 11.7 Conversational RAG

对话式 RAG 需要处理指代和省略。例如“它多少钱”需要先结合历史明确“它”指什么。

常见方式：

- 先生成独立检索问题。
- 检索时使用改写后的问题。
- 生成答案时使用原始问题和相关历史。
- 对历史进行摘要或裁剪。

#### 11.8 Agentic RAG

Agentic RAG 让模型动态决定：

- 是否需要检索。
- 检索哪个知识源。
- 是否需要改写查询。
- 是否继续检索。
- 是否使用其他工具补足信息。

它更灵活，但成本、延迟和不可控性更高。简单知识库通常先用固定 RAG 流程。

#### 11.9 RAG 评估维度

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

#### 11.10 RAG 与微调

RAG 主要提供外部知识和可更新依据；微调主要调整模型行为、风格或特定任务能力。

需要新知识时通常优先考虑 RAG；需要稳定输出风格或特定任务行为时才评估微调。两者可以结合。

### 12. Memory 与 Chat Message History

#### 12.1 对话历史

对话历史是原始或处理后的消息列表。LangChain 的消息历史接口通常以会话 ID 获取和保存消息。

常见实现：

- 内存历史，用于开发测试。
- 数据库历史，用于持久化。
- Redis 等外部存储，用于分布式服务。

#### 12.2 RunnableWithMessageHistory

`RunnableWithMessageHistory` 为 Runnable 包装历史读写能力。它通常需要：

- 获取历史记录的函数。
- 会话配置中的 session ID。
- 输入消息字段配置。
- 历史消息字段配置。

它解决的是历史注入和保存，不自动完成长期记忆提炼。

#### 12.3 Memory 类型

从信息性质上可以分为：

| 类型 | 内容 |
| --- | --- |
| 短期记忆 | 当前对话和当前任务状态 |
| 语义记忆 | 用户偏好、事实和领域知识 |
| 情景记忆 | 过去任务、案例和执行经历 |
| 程序性记忆 | 如何完成任务的经验、规则或技能描述 |

从存储时间上可分为会话级、用户级、组织级和全局级。

#### 12.4 历史压缩策略

- Buffer：保留全部消息，简单但容易超长。
- Window：只保留最近若干轮。
- Summary：把旧消息总结为摘要。
- Token-based Trimming：按 Token 预算裁剪。
- Selective Memory：只保存高价值事实。
- Hybrid：近期原文加历史摘要，再按需检索长期记忆。

#### 12.5 长期记忆写入与读取

长期记忆系统需要明确：

- 何时提取记忆。
- 由模型自动提取还是用户显式保存。
- 如何更新冲突事实。
- 如何设置过期时间。
- 如何按用户和租户隔离。
- 如何检索并注入 Prompt。
- 如何支持查看、更正和删除。

长期记忆不应默认把每次对话全部永久保存。

#### 12.6 Memory 与 Checkpointer 的区别

Memory 主要回答“模型应该记住什么”；Checkpointer 主要回答“图执行到什么状态、如何恢复”。

Checkpointer 中可能包含消息，但它的目的仍是保存执行状态，不等于完整的长期记忆系统。

### 13. Chain 与旧版组件

#### 13.1 LLMChain

旧版 `LLMChain` 封装 Prompt 和 Model。简单场景可用 LCEL 表达相同结构：

```text
Prompt | Model | Parser
```

理解旧 Chain 有助于阅读老项目，但不必继续以它作为所有新代码的默认抽象。

#### 13.2 SequentialChain 与 SimpleSequentialChain

旧版顺序链用于把多个 Chain 连接起来：

- SimpleSequentialChain 通常单输入单输出顺序传递。
- SequentialChain 支持更多命名输入输出变量。

LCEL 可通过 RunnableSequence、Parallel 和 Lambda 更灵活地表达数据流。

#### 13.3 RetrievalQA 与 ConversationalRetrievalChain

这些是旧版 RAG 封装：

- RetrievalQA 主要封装检索和回答。
- ConversationalRetrievalChain 额外处理对话历史和查询改写。

新代码常用 LCEL 或 LangGraph 显式实现，以便控制查询改写、检索、引用、状态和异常。

#### 13.4 ConversationBufferMemory 等旧 Memory

旧版 Chain 常通过 Memory 对象自动读写变量。隐式变量传递虽然方便，但也使数据流不够清晰。

新设计更倾向显式消息历史、State 和 Store。阅读旧项目时需要理解其读写时机，避免重复保存或重复注入历史。

### 14. Agent 与 Agent Runtime

#### 14.1 Agent 的核心组件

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

#### 14.2 AgentExecutor 与 initialize_agent

这是旧版 LangChain Agent 的常见入口，内部负责 Agent 决策、工具执行和中间步骤循环。

旧 Agent 类型可能基于：

- ReAct 文本格式。
- Structured Chat。
- OpenAI Functions。
- OpenAI Tools。

这些名称反映不同模型能力和解析方式。现代项目更常使用模型原生工具调用与新的 Agent 构建接口。

#### 14.3 create_agent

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

#### 14.4 create_react_agent

`langgraph.prebuilt.create_react_agent` 是 LangGraph 预构建 ReAct Agent 接口，常见于已有项目。

它本质上创建：

```text
模型节点 -> 条件判断 -> 工具节点 -> 模型节点 -> END
```

新旧高层 API 名称可能变化，但底层执行原理一致。

#### 14.5 Agent State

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

#### 14.6 Middleware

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

#### 14.7 Agent 停止条件

常见停止条件：

- 模型不再请求工具并给出最终回答。
- 生成结构化最终结果。
- 达到最大步数或递归限制。
- 超时或预算耗尽。
- 工具出现不可恢复错误。
- 人工拒绝或取消。
- 业务规则要求结束。

没有停止条件的 Agent 不适合生产环境。

### 15. LangGraph 定位与执行模型

#### 15.1 LangGraph 是什么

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

#### 15.2 LangGraph 与 LangChain 的关系

LangChain 提供模型、工具、消息等组件；LangGraph 组织这些组件的执行过程。

LangGraph 不强制所有节点都使用 LangChain。普通 Python 函数、其他 SDK 或业务服务也可以成为节点。

#### 15.3 图执行模型

LangGraph 的执行受 Pregel 等图计算模型启发，可以按 Superstep 理解：

1. 确定当前需要执行的节点。
2. 执行同一批可执行节点。
3. 收集节点状态更新。
4. 通过 Reducer 合并更新。
5. 计算下一批节点。
6. 直到没有后续节点。

并行分支和 Checkpoint 都与这种分步执行模型有关。

#### 15.4 StateGraph

`StateGraph` 是最常用的图构建器。构建过程通常包括：

```text
定义 State -> 添加 Node -> 添加 Edge -> 设置入口和出口 -> compile
```

编译后的 Compiled Graph 可以调用、流式执行、保存状态和可视化。

### 16. LangGraph State

#### 16.1 State 的作用

State 是图执行过程中共享的数据结构，负责：

- 在节点之间传递信息。
- 保存中间结果。
- 支持条件路由。
- 形成 Checkpoint。
- 支持暂停后恢复。
- 作为最终输出的一部分。

#### 16.2 State Schema

State 可以使用：

- `TypedDict`。
- Pydantic Model。
- Dataclass 或框架支持的其他结构。

TypedDict 主要提供类型提示，不自动执行运行时校验；Pydantic 可以提供更多数据校验能力。

#### 16.3 部分更新

节点通常返回字典形式的部分更新：

```python
def node(state: State):
    return {"status": "done"}
```

框架负责把更新合并到当前 State，而不是要求节点手动复制全部字段。

#### 16.4 Reducer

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

#### 16.5 自定义 Reducer

通过 `Annotated` 为字段指定 Reducer：

```python
from typing import Annotated
import operator

class State(TypedDict):
    items: Annotated[list[str], operator.add]
```

Reducer 应是可预测的合并逻辑。并行更新时，不应依赖无法保证的分支完成顺序。

#### 16.6 add_messages

`add_messages` 是面向消息列表的 Reducer，支持：

- 追加新消息。
- 根据消息 ID 更新已有消息。
- 配合 `RemoveMessage` 删除消息。
- 转换部分消息表示为标准消息对象。

它适合 Agent 的消息状态，但不等于自动裁剪上下文。

#### 16.7 输入、输出与内部状态

复杂图可以区分：

- Input Schema：调用者需要提供的字段。
- Output Schema：最终暴露给调用者的字段。
- Internal State：只在图内部使用的中间字段。
- Private State：节点或子流程内部使用的数据。

这样可以避免把大量内部状态作为公共 API 返回。

#### 16.8 State、Config 与 Runtime Context 的区别

| 类型 | 典型内容 | 是否属于图状态 |
| --- | --- | --- |
| State | 消息、计划、结果、审批状态 | 是 |
| Runnable Config | callbacks、tags、thread_id、recursion_limit | 否 |
| Runtime Context | 用户身份、数据库连接、服务依赖 | 通常否 |
| Store | 跨线程长期记忆 | 独立外部状态 |

数据库连接等不可序列化资源通常不应放入 State。

### 17. LangGraph Node

#### 17.1 Node 的定义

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

#### 17.2 Node 的职责划分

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

#### 17.3 同步与异步节点

异步节点适合网络请求和异步模型调用。阻塞型同步函数直接运行在异步事件循环中会降低并发能力，应使用异步客户端或合适的线程卸载方式。

#### 17.4 节点异常

节点抛出异常时，图默认可能终止。可选择：

- 配置节点 Retry Policy。
- 在节点内捕获可恢复异常并写入错误状态。
- 通过条件边进入错误处理节点。
- 对外部调用配置 Fallback。
- 对不可恢复异常保留错误并结束。

错误处理节点不会仅因为定义了名字就自动接管异常，必须显式路由或在节点内处理。

#### 17.5 节点副作用

写数据库、付款、发送消息和创建工单都属于副作用。

副作用节点必须考虑：

- 重试是否重复执行。
- 中断恢复是否重复执行。
- 是否使用幂等键。
- 是否需要事务或补偿操作。
- 是否记录审计信息。

### 18. Edge 与路由

#### 18.1 普通 Edge

普通 Edge 表示固定跳转：

```python
builder.add_edge("retrieve", "generate")
```

如果多个节点通过边指向同一个后续节点，框架会依据图执行规则等待相关上游步骤完成。

#### 18.2 START 与 END

- `START` 表示图入口。
- `END` 表示执行结束。
- 一个图可以有多个指向 END 的分支。
- 入口也可以由条件路由决定。

#### 18.3 Conditional Edge

Conditional Edge 根据当前 State 或节点结果决定下一步。

路由函数可以返回：

- 下一节点名称。
- 路由标签，再通过映射转换为节点。
- 多个节点或 `Send`，用于并行分支。
- `END`。

路由函数应只负责路由，避免隐藏复杂业务副作用。

#### 18.4 静态分支与动态分支

静态分支在图定义时已经明确；动态分支由运行时输入和状态决定。

LangChain 的 RunnableBranch 也能表达条件链，但 LangGraph 更适合以下情况：

- 分支后还会汇合。
- 存在循环。
- 需要持久化。
- 需要并行和人工介入。
- 需要观察完整执行状态。

### 19. 图构建、编译与工具 Agent 示例

#### 19.1 基本构建流程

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

#### 19.2 工具调用循环示例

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

#### 19.3 图可视化

编译后的图通常可以生成 Mermaid、ASCII 或其他图形表示，用于检查：

- 节点是否遗漏。
- 入口和出口是否正确。
- 条件分支是否符合预期。
- 是否存在意外循环或不可达节点。

可视化展示的是图结构，不代表某次实际执行路径；实际路径需要结合 Trace 或 Stream。

### 20. 调用、配置与 Streaming

#### 20.1 Invoke 与 Stream

| 方法 | 作用 |
| --- | --- |
| `invoke` | 同步运行并返回最终结果 |
| `ainvoke` | 异步运行并返回最终结果 |
| `stream` | 同步流式返回执行事件或状态 |
| `astream` | 异步流式返回执行事件或状态 |

图的最终结果通常是 State 或 Output Schema 对应的数据。

#### 20.2 常见 Stream Mode

| 模式 | 介绍 |
| --- | --- |
| `values` | 每一步后的完整状态 |
| `updates` | 每个节点产生的状态增量 |
| `messages` | LLM 消息或 Token 流及相关元数据 |
| `custom` | 节点通过自定义 Writer 发送的数据 |
| `debug` | 更详细的执行调试事件 |
| `tasks` | 某些版本用于观察任务启动和结束 |

`values` 与 `updates` 的区别是完整状态和增量状态。前端展示进度时通常更关注 `updates`、`messages` 或 `custom`。

#### 20.3 Subgraph Streaming

流式执行嵌套子图时，需要明确是否同时观察子图事件。相关选项可以控制是否传播子图流，具体参数随版本核对。

#### 20.4 Config 中的 thread_id

```python
config = {"configurable": {"thread_id": "conversation-1"}}
result = graph.invoke(input_data, config=config)
```

`thread_id` 是持久化执行线程的标识。相同线程可延续状态，不同线程应相互隔离。

#### 20.5 Recursion Limit

`recursion_limit` 用于限制图的最大执行步数，防止无限循环。它限制的是图执行步骤，不应简单理解为工具调用次数。

需要分别控制：

- 图递归限制。
- Agent 模型调用次数。
- 工具调用次数。
- 单次请求超时。
- 总任务超时。
- Token 或费用预算。

### 21. Checkpointer 与持久化执行

#### 21.1 Checkpoint 是什么

Checkpoint 是图在某个执行时刻的状态快照，包含恢复执行所需的信息。

它支持：

- 会话状态延续。
- 中断后恢复。
- 失败恢复。
- 历史状态查看。
- 从指定检查点重新执行。
- 人工介入。

#### 21.2 Checkpointer 实现

常见类型：

- InMemory Saver：进程内存，适合测试。
- SQLite Saver：本地或轻量持久化。
- Postgres 等数据库 Saver：生产持久化。

生产选择需要考虑事务、并发、连接管理、数据量、清理和高可用。

#### 21.3 编译时接入 Checkpointer

```python
from langgraph.checkpoint.memory import InMemorySaver

checkpointer = InMemorySaver()
graph = builder.compile(checkpointer=checkpointer)
```

如果没有 Checkpointer，图仍可执行，但无法完整使用依赖持久化状态的恢复、历史和中断能力。

#### 21.4 Thread 与 Checkpoint

- Thread：一条持续存在的执行或会话线。
- Checkpoint：Thread 中某个具体时刻的快照。
- Run：一次具体执行过程。

一个 Thread 可以有多个 Checkpoint 和多次 Run。

#### 21.5 StateSnapshot

获取图状态时，快照通常包含：

- `values`：当前状态值。
- `next`：下一步待执行节点。
- `config`：当前检查点配置。
- `metadata`：步骤、来源等元数据。
- `tasks`：任务及可能的错误。
- `interrupts`：待处理中断信息。

具体字段随版本可能变化。

#### 21.6 历史、回放与分叉

常见操作：

- `get_state`：获取当前或指定检查点状态。
- `get_state_history`：遍历历史状态。
- `update_state`：修改状态并产生新的检查点。
- 从旧 Checkpoint 继续：形成新的执行分支。

回放通常指从已有位置继续执行，不等于把之前所有副作用重新执行一遍。涉及外部副作用时仍需谨慎设计。

#### 21.7 Pending Writes 与故障恢复

并行节点执行时，如果部分节点成功、同一步骤中的其他节点失败，框架可能保存待提交更新，以避免成功节点在恢复时不必要地重复执行。

这是持久化执行中的高级机制，不能替代业务幂等设计。

#### 21.8 Checkpoint 数据治理

Checkpoint 可能包含消息、用户数据、工具结果和业务状态，需要：

- 租户和用户隔离。
- 加密与访问控制。
- 数据保留期限。
- 删除与导出能力。
- Schema 演进和版本迁移。
- 避免保存不必要的敏感数据。

### 22. Interrupt 与 Human-in-the-loop

#### 22.1 静态中断点

编译图时可以设置 `interrupt_before` 或 `interrupt_after`，让图在指定节点前后暂停。

适合：

- 固定审批节点。
- 调试指定节点。
- 每次执行某步骤前都进行检查。

#### 22.2 动态 interrupt

`interrupt` 可以在节点内部根据运行状态决定是否暂停，并向调用方返回待审批信息。

典型过程：

```text
执行到 interrupt -> 保存 Checkpoint -> 返回中断信息
人工处理 -> 使用 Command(resume=...) 调用 -> 节点恢复执行
```

#### 22.3 Resume

恢复时传入的值会成为对应 `interrupt` 调用的返回值。应用可以据此继续执行、修改参数或进入拒绝分支。

恢复必须使用正确的 Thread 和执行配置。

#### 22.4 节点重新执行语义

动态中断恢复时，包含 `interrupt` 的节点通常从节点开头重新执行，直到再次到达中断点并获得 Resume 值。

因此：

- 不要在 `interrupt` 前执行不可重复的副作用。
- 对必须存在的副作用使用幂等键。
- 或把副作用拆到审批后的独立节点。
- 不要假设节点内局部变量会原样保留。

#### 22.5 人工介入的典型操作

- 批准。
- 拒绝。
- 修改工具参数。
- 编辑模型生成内容。
- 补充信息。
- 接管后续对话。
- 回滚到之前状态。

#### 22.6 审批与权限的区别

人工审批只是控制措施之一。即使用户批准，也仍需执行参数校验、权限验证和审计，不能绕过业务安全规则。

### 23. Store 与长期记忆

#### 23.1 Store 的定位

LangGraph Store 用于跨 Thread 保存和检索数据。Checkpointer 关注执行状态，Store 关注可复用的长期信息。

典型内容：

- 用户偏好。
- 用户事实档案。
- 历史任务摘要。
- 跨会话业务上下文。
- 可复用经验。

#### 23.2 Namespace

Store 通常使用 Namespace 组织数据，例如按：

- 租户。
- 用户。
- 助手。
- 记忆类别。

Namespace 是隔离和检索设计的一部分，不应只依赖 Prompt 防止跨用户访问。

#### 23.3 常见操作

- `put`：保存项目。
- `get`：按键获取。
- `search`：按 Namespace 或语义检索。
- `delete`：删除项目。

是否支持向量检索和索引配置取决于 Store 实现。

#### 23.4 记忆更新策略

- 始终新增：简单，但容易重复和冲突。
- 覆盖：适合确定的用户配置。
- 合并：适合增量资料。
- 模型提取后写入：灵活，但需要校验。
- 用户确认后写入：适合敏感或重要记忆。

### 24. ToolNode 与预构建组件

#### 24.1 ToolNode

`ToolNode` 是执行模型工具调用的预构建节点，通常读取 State 中最后一条 AIMessage 的工具调用，并返回 ToolMessage 更新。

它可处理：

- 工具名称到工具函数的映射。
- 参数解析。
- 工具调用 ID 对应。
- 某些情况下的并行工具执行。
- 工具错误转换策略。

`ToolNode` 不负责决定调用哪个工具，决策来自模型。

#### 24.2 tools_condition

`tools_condition` 是常用路由函数：有工具调用则进入工具节点，否则结束。

它适用于标准消息 State。自定义状态字段或不同结束条件时，可以编写自己的路由函数。

#### 24.3 预构建 ReAct Agent

预构建 Agent 将标准节点和边封装起来，适合常见工具 Agent。

需要自定义以下能力时，可以修改 State、增加 Hook 或 Middleware，也可以直接手写图：

- 特殊路由。
- 多级审批。
- 固定业务流程。
- 多阶段结构化结果。
- 自定义错误恢复。
- 复杂多 Agent 协作。

### 25. Command、Send 与并行执行

#### 25.1 Command

`Command` 同时表达状态更新和控制流跳转。

它可以包含：

- `update`：状态更新。
- `goto`：下一节点。
- `resume`：恢复中断。
- 某些场景下的父图跳转目标。

普通节点返回只更新 State；返回 Command 则还能直接指定下一步。

#### 25.2 Command 与 Conditional Edge

两者都能影响路由：

- Conditional Edge 把路由逻辑集中在边上。
- Command 让节点在返回结果时直接决定跳转。

复杂流程中应保持风格一致，避免同一跳转逻辑分散在多个位置。

#### 25.3 Send

`Send` 用于向指定节点发送一个具体任务输入，常用于动态 Map-Reduce：

```text
生成子任务列表 -> 为每个子任务 Send 一个 Worker
               -> Worker 并行处理 -> Reducer 聚合结果
```

Send 的负载可以是子任务本身，不必与整个父图 State 完全相同。

#### 25.4 Fan-out 与 Fan-in

- Fan-out：一个节点分发给多个并行节点。
- Fan-in：多个并行结果汇入后续聚合节点。

聚合字段通常需要 Reducer，否则多个并行更新同名字段可能产生冲突或不符合预期的覆盖。

#### 25.5 并行的限制

并行执行需要考虑：

- API 限流。
- 数据库连接数。
- 结果顺序。
- 共享资源竞争。
- 部分失败处理。
- 成本和延迟。
- 写操作幂等与事务边界。

### 26. Subgraph 与 Multi-Agent

#### 26.1 Subgraph 的作用

Subgraph 是可嵌入另一个图的独立图，用于：

- 复用通用流程。
- 隔离复杂逻辑。
- 分层设计。
- 独立测试。
- 形成子 Agent。

#### 26.2 状态相同的子图

父子图共享兼容 State 字段时，可以直接把编译后的子图作为节点或图组件使用。

需要确保：

- 字段名称兼容。
- Reducer 行为兼容。
- 输入和输出清晰。
- Checkpoint 配置符合父子图使用方式。

#### 26.3 状态不同的子图

父子 State 不同时，通常通过包装节点进行转换：

```text
父 State -> 构造子图输入 -> 调用子图 -> 子图输出转换为父 State 更新
```

这能明确隔离不同流程的数据结构。

#### 26.4 Multi-Agent 的常见形态

| 形态 | 介绍 |
| --- | --- |
| Supervisor | 中央 Agent 选择执行者并汇总结果 |
| Handoff | 当前 Agent 把任务和上下文移交给另一个 Agent |
| Agent as Tool | 一个 Agent 被包装成另一个 Agent 的工具 |
| Hierarchical Teams | 多层 Supervisor 管理多个子团队 |
| Sequential Agents | 多个专业 Agent 按固定顺序处理 |
| Parallel Agents | 多 Agent 独立处理后聚合 |

#### 26.5 Handoff

Handoff 通常同时改变：

- 当前活跃 Agent。
- 消息或任务状态。
- 下一步执行节点。

LangGraph 中可通过 Command、条件边或专用工具实现。

#### 26.6 共享上下文与隔离上下文

共享上下文便于协作，但会增加上下文长度和信息干扰；隔离上下文能降低干扰，但需要显式传递任务和结果。

选择依据：

- 子任务是否需要完整历史。
- 是否存在敏感数据隔离。
- 是否需要并行。
- 最终结果需要多少原始过程信息。

#### 26.7 Multi-Agent 的代价

- 更多模型调用。
- 更复杂的调试与评估。
- 更长的延迟。
- 更多状态同步问题。
- 更难追踪责任和错误来源。

单 Agent 加清晰工具能够完成时，不必为了架构复杂而使用 Multi-Agent。

### 27. 重试、缓存与可靠性

#### 27.1 Retry Policy

节点重试策略通常可配置：

- 最大尝试次数。
- 初始等待时间。
- 退避系数。
- 最大等待时间。
- Jitter。
- 哪些异常可重试。

重试只适用于可恢复异常，并需要评估副作用。

#### 27.2 模型重试与图节点重试

模型重试只覆盖模型请求；图节点重试可能重新执行整个节点，包括节点中的数据库或工具操作。

如果一个节点同时包含模型调用和写操作，重试范围可能过大。应通过节点拆分缩小重试边界。

#### 27.3 Node Cache

节点缓存可以复用相同输入的节点结果，适合：

- 确定性计算。
- 昂贵且可复用的查询。
- 测试和重复执行。

不适合直接缓存：

- 强实时数据。
- 未按用户隔离的私有结果。
- 有副作用操作。
- 依赖外部变化但缓存键未包含相关状态的节点。

#### 27.4 Timeout、Cancellation 与预算

可靠执行应区分：

- 单次模型超时。
- 单次工具超时。
- 节点超时。
- 整图超时。
- 用户主动取消。
- 最大 Token 或费用。

框架的取消不一定能自动停止外部服务的实际工作，因此工具和下游服务也需要取消或超时机制。

#### 27.5 幂等

幂等表示同一逻辑操作重复执行不会产生额外副作用。

常见方案：

- 业务幂等键。
- 唯一约束。
- 操作状态表。
- 去重日志。
- 事务。
- 补偿操作。

LLM 输出的工具调用 ID 不一定能直接作为跨恢复、跨重试的业务幂等键，应根据业务执行身份设计。

#### 27.6 降级与补偿

降级是主能力失败后使用备选路径，例如切换模型或使用缓存答案；补偿是在业务操作已部分完成时执行反向或修复动作。

两者不同：

- Fallback 关注继续完成当前请求。
- Compensation 关注恢复业务一致性。

### 28. Durable Execution 与 Functional API

#### 28.1 Durable Execution

Durable Execution 指执行进度和中间结果可以持久化，进程重启或中断后能够继续。

实现依赖：

- 可序列化状态。
- Checkpoint。
- 明确的任务边界。
- 确定性的恢复逻辑。
- 副作用幂等或任务结果复用。

“保存了消息历史”不等于具备完整 Durable Execution。

#### 28.2 Functional API

除 StateGraph 外，LangGraph 还提供以函数表达工作流的 Functional API，常见概念包括：

- `entrypoint`：定义持久化工作流入口。
- `task`：定义可单独 checkpoint 的任务。
- Resume：恢复执行。

它适合希望保留普通函数控制流、同时获得持久化能力的场景。

#### 28.3 Task 边界

任务边界决定哪些结果会被保存以及恢复时哪些代码需要重新执行。

一般原则：

- 耗时模型调用可形成独立任务。
- 有副作用操作需要明确任务和幂等策略。
- 随机数、当前时间等非确定性结果如需复用，应由持久化结果提供。
- 不应假设恢复后普通函数局部状态天然存在。

#### 28.4 StateGraph 与 Functional API 的选择

StateGraph 更强调显式节点、状态和图结构；Functional API 更强调函数式工作流表达。两者都服务于持久化执行，具体 API 和组合能力以当前版本为准。

### 29. LangSmith、Tracing 与 Evaluation

#### 29.1 Tracing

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

#### 29.2 Run、Thread 与 Experiment

- Run：一次组件或应用执行记录。
- Trace：一组有层级关系的 Run。
- Thread：在 LangSmith 中也可用于组织同一会话的多条 Trace。
- Experiment：针对数据集运行某个应用版本并评估的结果。

这些概念与 LangGraph Thread 有关联场景，但不能混为一谈。

#### 29.3 Tags 与 Metadata

Tags 适合分类和筛选，例如环境、功能、版本；Metadata 适合保存模型版本、租户类别等辅助信息。

不要将 API Key、密码或不必要的个人敏感信息放入 Trace。

#### 29.4 Dataset 与 Example

评估数据集通常由 Example 组成，每个 Example 可以包含：

- 输入。
- 期望输出。
- 参考工具调用。
- 参考文档。
- 业务标签。
- 难度和场景分类。

数据集应覆盖正常、边界、无答案、错误工具和恶意输入等情况。

#### 29.5 Evaluator

常见评估器：

- 精确匹配或 JSON Schema 校验。
- 代码规则和业务规则。
- 检索指标。
- 工具调用轨迹比较。
- 人工评估。
- LLM-as-a-Judge。

LLM 评估器需要与人工标注校准，不能因为由模型打分就认为客观准确。

#### 29.6 Offline 与 Online Evaluation

Offline Evaluation 在固定数据集上比较版本；Online Evaluation 评估真实流量中的质量、反馈和异常。

常见线上指标：

- 任务成功率。
- 用户反馈。
- 人工接管率。
- 工具失败率。
- P50/P95 延迟。
- Token 和费用。
- 安全拦截率。

### 30. 测试与调试

#### 30.1 组件测试

分别测试：

- Prompt 渲染变量。
- Parser 和结构化校验。
- Tool 参数、结果和异常。
- Retriever 的过滤和排序。
- 状态 Reducer。
- 路由函数。

#### 30.2 节点测试

给节点固定 State，验证：

- 返回的状态更新。
- 是否产生非预期副作用。
- 异常路径。
- 同步和异步行为。
- 对空输入和超长输入的处理。

模型节点可使用 Fake Model、录制响应或 Mock，避免每次测试依赖真实模型。

#### 30.3 图测试

图级测试需要覆盖：

- 每条条件分支。
- 循环正常结束。
- 达到递归限制。
- 并行分支和汇合。
- Checkpointer 保存与恢复。
- Interrupt 与 Resume。
- 子图输入输出转换。
- 失败后重试和降级。

#### 30.4 Agent Trajectory

Agent Trajectory 是 Agent 的执行轨迹，包括模型决策、工具调用、参数、结果和状态变化。

最终答案相同的两条轨迹，质量和成本可能完全不同。评估时既要看结果，也要看过程。

#### 30.5 回归测试

以下变化都应触发回归：

- 模型更换或升级。
- System Prompt 修改。
- 工具 Schema 或描述修改。
- Embedding 或切分策略修改。
- 图节点和路由修改。
- Checkpointer 或 State Schema 修改。

### 31. 安全知识

#### 31.1 Prompt Injection

直接注入来自用户输入；间接注入来自网页、文档、邮件、工具结果等外部内容。

典型目标：

- 让模型忽略原有规则。
- 泄露上下文或敏感信息。
- 调用危险工具。
- 修改工具参数。
- 把恶意内容传播到其他系统。

#### 31.2 工具最小权限

- 查询和写入工具分离。
- 按用户和角色授权。
- 限制资源范围。
- 限制金额、频率和执行时间。
- 危险操作默认关闭或要求审批。
- 服务端重新鉴权。

#### 31.3 SQL、代码与 Shell 工具

这类工具风险高，需要：

- 沙箱和隔离环境。
- 只读账号或受限语法。
- 查询和资源限制。
- 禁止访问密钥和内部网络敏感地址。
- 审计和超时。
- 对写操作进行人工审批。

不能仅依靠 Prompt 约束模型“不要生成危险 SQL”。

#### 31.4 数据泄露面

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

#### 31.5 检索权限

文档 ACL 应在检索阶段执行，确保用户只能检索自己有权限的内容。先检索全部文档再让模型“不要提及”不是有效权限控制。

### 32. 性能、成本与生产部署

#### 32.1 延迟来源

- 模型首 Token 和完整生成时间。
- 多轮 Agent 循环。
- 工具与数据库调用。
- Embedding 和 Rerank。
- 图串行节点数量。
- Checkpoint 写入。
- 排队、限流和重试。

#### 32.2 成本来源

- 输入与输出 Token。
- 工具定义和历史消息重复发送。
- 多 Agent 多次模型调用。
- 查询改写和评估器调用。
- Embedding 与 Rerank。
- 向量库和持久化存储。

#### 32.3 优化方式

- 减少不必要上下文。
- 使用检索、摘要和消息裁剪。
- 合并可合并步骤，拆分需要独立重试的步骤。
- 对独立任务并行。
- 使用合适的较小模型处理分类和路由。
- 缓存确定且允许复用的结果。
- 限制 Agent 步数和候选数量。
- 通过流式输出改善体验。

#### 32.4 服务化概念

LangGraph 服务化部署中常见：

| 概念 | 介绍 |
| --- | --- |
| Assistant | 某个图及其配置的可调用实例 |
| Thread | 持久化会话或执行线程 |
| Run | 对 Assistant 的一次执行 |
| Cron | 按计划触发任务 |
| Webhook | 执行状态或结果通知 |

这些属于部署和运行管理层面的概念，不是 StateGraph 本身的必需组成。

#### 32.5 并发写同一 Thread

同一 Thread 同时收到新消息时，需要定义并发策略，例如：

- 拒绝新运行。
- 排队。
- 中断当前运行后重启。
- 回滚到指定位置。
- 允许独立运行但由应用处理合并。

不定义策略可能造成状态覆盖、响应错序和重复副作用。

#### 32.6 State Schema 演进

持久化图升级时需要考虑旧 Checkpoint 是否兼容：

- 新增字段是否有默认值。
- 删除字段如何迁移。
- Reducer 是否变化。
- 节点名称和边是否仍匹配旧执行位置。
- 序列化格式是否兼容。

图代码升级与数据库 Schema 升级一样，需要版本管理。

### 33. LangChain 与 LangGraph 完整对比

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

### 34. 核心术语表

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

### 35. 知识点之间的整体关系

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
