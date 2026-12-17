# Python + FastAPI 后端 → Agent 后端 → 推理服务化 → AI Infra 学习手册

> 目标：把后端、Agent 后端、推理服务化、AI Infra 四段串成一条能口述、能落地的链路。不设时间表，按目标与验收推进。
> 用法：每个知识点按「核心原理 → 实战代码 → 面试题（含参考答案）」组织。面试前把每节的「面试题」用自己的话复述一遍，答不上来的回到「核心原理」。
> 标记：★★★ 必考必会；★★ 高频加分；★ 了解即可，能聊。
> 口径：2026-12-17。性质：阅读笔记。正文已按节拆到本目录其余文件，这里只留对照。原口径日期是 2026-11-20。
> 生产步骤以 `04-Agent架构/01-请求全流程.md`、`04-Agent架构/03-语言分工.md`、`04-Agent架构/04-生产架构.md` 为准。面经里的数字和框架选型不升格为上线步骤。
> 口述沿用这些判断：接入网关和模型网关用 Go；沙箱和热点计算用 Rust；编排、RAG、评测用 Python；页面和 CLI 用 TypeScript。远程 MCP 是 Streamable HTTP，本机用 stdio，新接入不用旧的 HTTP+SSE 双端点。AutoGen 处于维护状态，微软生态新项目用 Microsoft Agent Framework，对照实验可以用 CrewAI。vLLM V1 抢占后重算，不写 `swap_space` 把 KV 换到 CPU。策略只有一份，写操作在策略不可用时失败关闭。幂等的最后一道是业务表唯一约束；Redis 只做锁、取消、限流。任务状态只用小写：`queued`、`running`、`waiting_approval`、`waiting_tool`、`succeeded`、`failed`、`cancelled`、`timed_out`、`handed_off`。预算耗尽是 `failed` + `budget_exceeded`。断开一次生成不等于取消多步任务。空召回不等于拒答。模型重试不套到写工具。收益若要报数字，标明是例题或写明须压测校准。

## 旧节号对照

| 旧节 | 现在 |
| --- | --- |
| 1、8、10–12 | `04-语言与框架.md` |
| 2–7 | `05-存储网络与分布式.md` |
| 9 | `06-Django.md` |
| 13–21 | `07-Agent后端核心.md` |
| 22–29 | `08-Agent生产化.md` |
| 30–36 | `09-推理服务化.md` |
| 37–44 | `10-AI-Infra.md` |
| 45–46 | 本文后两节 |
| 47、48、50、53、54 | `11-面试冲刺.md` |
| 49 | `02-题库/04-2026下半年面试题.md` |
| 51 | `03-营销科技业务与项目.md` 文末 |
| 52 | `02-面试流程与话术.md` 文末 |

# 〇、技术版本速查

> 口径日期以文首 2026-12-17 为准。下表是 2026-11-17 核对过的状态，这一轮没有逐行重核。正文各节有展开。表里没有链到 `04-Agent架构/11-外部事实出处.md` 的行，仍按该文第 6 节待核，不当口径。

| 领域 | 当前状态 | 面试时要能说出的影响 |
|---|---|---|
| Python | 3.15（2026-10）：lazy import（PEP 810）、`frozendict`、默认 UTF-8、free-threaded 稳定 ABI（abi3t）；3.14 起 free-threaded 构建官方支持（仍可选）、注解默认延迟求值 | CLI/Agent 冷启动可用 lazy import；CPU 密集的预处理（分词、切片、JSON 解析）可以开始评估多线程 |
| FastAPI 栈 | FastAPI 0.163（已不支持 3.10，要求 ≥3.11，新增 `Depends(max_concurrency=...)`）、Pydantic 2.14、SQLAlchemy 2.1 | 依赖级并发上限可直接用来保护 LLM/向量库调用 |
| Django 栈 | Django 6.1（2026-08，Python 3.12–3.15，`fetch_mode()`、数据库级 `on_delete`）；5.2 LTS 支持到 2028-04；DRF 3.18（Django 5.2–6.1）；graphene-django 3.2.3 仍限定 `Django<6` 且缺少维护者，替代方案是 strawberry-django | 用 graphene 的平台升级目标是 Python 3.12+ + Django 5.2 LTS；Python 3.8–3.10 均已停止安全更新（9.1、9.9） |
| AWS 计算 | Lambda 运行时 `python3.12`–`python3.14`（`python3.15` 计划 2026-11），SnapStart 支持 Python，新增 Durable Functions 和 Managed Instances；ECS 原生蓝绿 / 线性 / 金丝雀部署，Express Mode 一键建服务 | Django 主站放 ECS Fargate，事件驱动的短任务放 Lambda（9.7） |
| LangChain / LangGraph | LangChain 1.5（要求 Python ≥3.11）：`create_agent` + middleware 取代 `create_react_agent`；`AgentExecutor`、旧 Chain 移到 `langchain-classic`；LangGraph 1.x 的 StateGraph / checkpointer / `interrupt` / `Command` / `Send` 不变 | 面试别再讲 AgentExecutor；讲 middleware（HITL、摘要、模型路由、工具调用限制） |
| 微软系 | Microsoft Agent Framework 1.0 GA（2026-04，Python/.NET），合并 Semantic Kernel 与 AutoGen；AutoGen 进入维护模式 | 多 Agent 编排选型时提它，而不是 AutoGen 0.4 |
| Agent 协议 | MCP 2026-07-28 稳定版（2026-07-28 发布，无状态核心）；A2A 1.0.0（2026-03-12，签名 Agent Card、多租户、gRPC/HTTP/JSON-RPC 绑定）；AG-UI 1.0（2026-09，Agent ↔ 前端）；MCP、A2A、Agent Skills 都归入 Linux 基金会下的 AAIF | 三层协议：Agent↔工具（MCP）、Agent↔Agent（A2A）、Agent↔UI（AG-UI）。AAIF 归属 2026-12-16 未复核 |
| OpenAI 接口 | Responses API 为新项目推荐接口；Assistants API 已于 2026-08-26 下线（迁移到 Responses + Conversations）；GPT-5.4 起 Chat Completions 在 `reasoning_effort≠none` 时不支持工具调用 | 网关要同时兼容 Chat Completions 与 Responses 两种协议 |
| 开源模型 | Qwen3.8 系列（27B 为 Apache-2.0，Gated DeltaNet 线性注意力与全注意力 3:1 混合）、DeepSeek V4.1（MIT，1M 上下文）、Kimi K3.1、GLM-5.3（稀疏 + 线性混合注意力）、MiniMax-M3.1 | 混合注意力 / 稀疏注意力让 KV Cache 公式和长上下文成本都变了（见 31.3、32.6） |
| 推理框架 | vLLM 0.29（Model Runner V2 默认、`vllm serve`）；SGLang 0.5.23（`sglang serve`，镜像 CUDA 13） | 启动命令、PD 分离、EPD（多模态编码分离）是高频追问 |
| K8s / AI Infra | K8s 1.36：DRA 已 GA，可分区设备、按容量消费、设备污点为 Beta 默认开启；CNCF AI 一致性要求 DRA 与 gang 调度；Gateway API Inference Extension（InferencePool v1）+ llm-d（CNCF Sandbox） | GPU 调度从 device plugin 计数转向 DRA；推理流量按 KV/队列感知路由 |
| 中间件 | MySQL 8.0 已于 2026-04 EOL，升级目标 8.4 LTS / 9.7 LTS；Redis 8.4 `FT.HYBRID` 混合检索、8.6 Stream 幂等写入；Kafka 4.x 仅 KRaft，4.2 起 share group（队列语义）生产可用 | 传统中间件都在补 AI 能力：向量、混合检索、任务队列语义 |
| 可观测性 | OTel GenAI 语义约定：`gen_ai.system` 已改为 `gen_ai.provider.name`；2026-06 起 GenAI 约定迁到独立仓库 `semantic-conventions-genai` | 埋点字段名要跟上，否则 Langfuse/Phoenix 等后端对不上 |
| 硬件 | B300（288GB HBM3e）、Rubin（HBM4）；国内 H20 仍可买，H200 已获准个案出口；昇腾 910C、950PR，950DT（144GB、4TB/s）2026 Q4 上市 | 国产卡适配（vLLM-Ascend、MindIE）是国内岗位常见要求 |
| 安全合规 | OWASP Agentic Top 10（2026 版，ASI01–ASI10）；修订后的《网络安全法》2026-01-01 施行，新增 AI 条款；生成式 AI 服务区分"备案"（自研/微调模型）与"登记"（调用已备案模型）；2026-04 起"清朗"专项整治应备未备 | 做 Agent 产品要能讲清工具越权、记忆投毒和上线合规流程 |


---

# 五、可暂缓（够用即可）

## 45. 前端（联调够用版）

**需要掌握到的程度**：能看懂 React 组件和请求代码、能用浏览器开发者工具定位是前端还是后端问题、能写出消费 SSE 的代码（见第 21.6 节）。

- React 基础：函数组件、`useState`（状态）、`useEffect`（副作用，如发请求）、`useRef`（保存 AbortController）、props、列表渲染需要 `key`。
- 流式渲染注意：每个 token 都 `setState` 会频繁重渲染，可以用 `requestAnimationFrame` 合并更新；Markdown 渲染用增量方式；代码块未闭合时的显示处理。
- **CORS**：浏览器同源策略。报错 `No 'Access-Control-Allow-Origin'` 是后端没配置跨域；带 `Authorization` 头或 JSON 请求会先发 `OPTIONS` 预检请求。FastAPI：

```python
from fastapi.middleware.cors import CORSMiddleware
app.add_middleware(CORSMiddleware, allow_origins=["https://app.example.com"], allow_credentials=True,
                   allow_methods=["*"], allow_headers=["*"])
```

- **开发者工具排查**：Network 面板看请求 URL、方法、状态码、请求头/响应头、响应内容（SSE 请求在 EventStream 或 Response 中能看到逐条事件）、耗时瀑布（Waiting/TTFB 就是首字节时间）；Console 看 JS 报错。
- 常见联调问题：401（token 没带或过期）、422（请求体字段和 Pydantic 模型不一致——看响应里的 `detail` 精确到字段）、流式不逐字显示（代理缓冲，见第 5、21 节）、页面卡顿（渲染过于频繁）。

---

## 46. 云平台

工作中用到再学。面试前至少了解：对象存储（OSS/S3，存文档和模型权重）、托管 K8s（ACK/EKS/TKE）、GPU 实例类型与计费方式（按量、包年包月、抢占式）、托管数据库/Redis、VPC 与安全组、负载均衡（SLB/ALB）、大模型平台（阿里百炼、火山方舟、腾讯混元、AWS Bedrock）的 API 接入方式。
