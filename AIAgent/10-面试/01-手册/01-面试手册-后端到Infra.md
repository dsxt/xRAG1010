# Python + FastAPI 后端 → Agent 后端 → 推理服务化 → AI Infra 学习手册

> 目标：把后端、Agent 后端、推理服务化、AI Infra 四段串成一条能口述、能落地的链路。不设时间表，按目标与验收推进。
> 用法：每个知识点按「核心原理 → 实战代码 → 面试题（含参考答案）」组织。面试前把每节的「面试题」用自己的话复述一遍，答不上来的回到「核心原理」。
> 标记：★★★ 必考必会；★★ 高频加分；★ 了解即可，能聊。
> 口径：2026-12-17。性质：阅读笔记。正文已按节拆到本目录其余文件，这里只留对照。原口径日期是 2026-11-20。
> 生产步骤以 `04-Agent架构/01-请求全流程.md`、`04-Agent架构/03-语言分工.md`、`04-Agent架构/04-生产架构.md` 为准。面经里的数字和框架选型不升格为上线步骤。
> 口述沿用这些判断：接入网关和模型网关用 Go；沙箱和热点计算用 Rust；编排、RAG、评测用 Python；页面和 CLI 用 TypeScript。远程 MCP 是 Streamable HTTP，本机用 stdio，新接入不用旧的 HTTP+SSE 双端点。AutoGen 的维护说法不当口径，见 `04-Agent架构/16-口径总表.md` §6。微软生态新项目用 Microsoft Agent Framework，对照实验可以用 CrewAI。vLLM V1 抢占后重算，不写 `swap_space` 把 KV 换到 CPU。策略只有一份，写操作在策略不可用时失败关闭。幂等的最后一道是业务表唯一约束；Redis 只做锁、取消、限流。任务状态只用小写：`queued`、`running`、`waiting_approval`、`waiting_tool`、`succeeded`、`failed`、`cancelled`、`timed_out`、`handed_off`。预算耗尽是 `failed` + `budget_exceeded`。断开一次生成不等于取消多步任务。空召回不等于拒答。模型重试不套到写工具。收益若要报数字，标明是例题或写明须压测校准。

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

> 口径日期以文首 2026-12-17 为准。下表在 2026-12-17 按发布页重核。链接在 `04-Agent架构/11-外部事实出处.md` 第 21 节。标待核的格子不当口径。第 51 节的百分比仍是占位例题。

| 领域 | 当前状态 | 面试时要能说出的影响 | 出处 |
|---|---|---|---|
| Python | 3.15.0 于 2026-10-09 发布：PEP 810 惰性导入、`frozendict`、默认 UTF-8、自由线程稳定 ABI `abi3t`。3.14 起自由线程构建官方支持但仍可选，注解默认延迟求值 | CLI/Agent 冷启动可用惰性导入；CPU 密集的预处理可以开始评估多线程 | `11` 第 21 节 |
| FastAPI 栈 | 0.163.0（2026-11-14）要求 Python ≥3.11，并加入 `Depends(max_concurrency=...)`。去掉 3.10 写在 0.162.6。Pydantic 2.14.0 是 2026-10-08，打开列表时最新是 2.14.4。SQLAlchemy 2.1.0 是 2026-09-24。这三件不是同一个发布说明里的一行 | 依赖级并发上限可用来保护模型或向量库调用。版本号不要说成 FastAPI 自带钉死了后两家 | `11` 第 21 节 |
| Django 栈 | 6.1 发布说明日期是 2026-08-05。支持 Python 3.12–3.14，6.1.3 起含 3.15。有 `fetch_mode()` 和数据库级 `on_delete`。5.2 LTS 延长支持到 2028-04，主流支持已在 2025-12-03 结束。DRF 3.18.0（2026-08-07）去掉 4.2、5.0、5.1 并加入 6.1。PyPI 上 graphene-django 3.2.3 只写 `Django>=3.2`，没有 `Django<6`。strawberry-django 待核 | 用 graphene 3.2.3 不能从 PyPI 元数据推出它拒绝 Django 6。DRF 是否仍支持 5.2，发布说明没有逐条写 | `11` 第 21 节 |
| AWS 计算 | 打开的是中国区文档：`python3.12` 到 `python3.14` 在支持表里，`python3.15` 是公开预览，目标月写 2026-11。SnapStart、Durable Functions、Managed Instances、ECS 蓝绿和 Express Mode 待核 | 不要把中国区预览说成全球区已经提供 `python3.15` | `11` 第 21 节 |
| LangChain / LangGraph | `langchain` 1.5.0（2026-11-11）要求 Python ≥3.11。迁移页用 `create_agent` 代替 `create_react_agent`，旧 Chain 放到 `langchain-classic`。`AgentExecutor` 这个类名是否在 classic 包里，待核。LangGraph 1.x 的 StateGraph、checkpointer、`interrupt`、`Command`、`Send` 是否不变，待核 | 新项目讲 `create_agent` 和 middleware。没打开的 API 名单不要背成事实 | `11` 第 21 节 |
| 微软系 | Agent Framework 1.0 于 2026-04-02 GA，官方公告为 2026-04-03；.NET 与 Python production-ready，Go 仍 public preview。AutoGen 于 2026-11-20 归档并停止维护 | 选型可以提 1.0，不把 AutoGen 当成仍维护的新项目选型 | `11` 第 2、21 节 |
| Agent 协议 | MCP `2026-07-28` 与 A2A 1.0.0（2026-03-12）见第 1 节。AG-UI 1.0 的博文是 2026-09-30。AAIF 于 2025-12-09 成立，公告项目是 MCP、goose、AGENTS.md。A2A 和 Agent Skills 是否已转入，待核 | 三层协议仍可按工具、Agent、界面来讲。AAIF 的项目名单以公告为准 | `11` 第 1 节和第 21 节 |
| OpenAI 接口 | 新项目用 Responses。Assistants API 于 2026-08-26 停服，迁移到 Responses 和 Conversations。自 GPT-5.4 起，Chat Completions 在 `reasoning_effort` 不是 `none` 时不支持工具调用 | 网关要能接 Chat Completions 和 Responses。带工具又要推理时走 Responses | `11` 第 21 节 |
| 开源模型 | Qwen3.8、DeepSeek V4.1、Kimi K3.1、GLM-5.3、MiniMax-M3.1 的许可证、上下文和注意力结构，这一轮没有打开发布页，待核 | 不要用这行的模型名回答许可证或上下文长度 | `11` 第 6 节 |
| 推理框架 | 2026-12-17 打开的标签是 vLLM 0.35.0（2026-12-08）和 SGLang 1.0.0（2026-12-04）。0.29 与 0.5.23 不是这次打开的最新标签，特性待核 | 启动命令和版本以第 18 节为准 | `11` 第 18 节 |
| K8s / AI Infra | 核心 DRA 自 1.34 起 GA。1.36 里可分区设备、按容量消费、设备污点是 Beta 且默认开启；优先列表在 1.36 为 GA。CNCF AI 一致性、Gateway API Inference Extension、llm-d 待核 | GPU 调度可以讲 DRA。后三件没有打开，不要说成已经要求 | `11` 第 21 节 |
| 中间件 | MySQL 8.0 随 8.0.46 在 2026-04 到达 EoL，升级目标写的是 8.4 LTS 或 Innovation。9.7 有发布说明，该页没有写 LTS。Redis 8.4 有 `FT.HYBRID`，8.6 的 Stream 可用 `IDMP` 幂等写入。Kafka 4.0 只剩 KRaft，4.2.0 起 share group 为 production-ready | 向量和队列语义要报版本。不要把 9.7 说成 LTS | `11` 第 21 节 |
| 可观测性 | v1.37.0（2025-08-25）把 `gen_ai.system` 改名为 `gen_ai.provider.name`。v1.42.0（2026-06-12）把 GenAI 约定迁到独立仓库 | 埋点字段名要跟上，否则后端对不上 | `11` 第 21 节 |
| 硬件 | B300、Rubin、H20、H200、昇腾 910C、950PR、950DT 的容量和出口状态，这一轮没有打开厂商页，待核 | 不要用这行报显存或带宽 | `11` 第 6 节 |
| 安全合规 | OWASP Agentic Top 10 2026 见第 16 节。网络安全法修改决定自 2026-01-01 施行，新增的第二十条写支持人工智能研究和安全监管。备案与登记的区分、2026-04 清朗专项，待核 | 能讲工具越权和上线前要查哪一条法律。没打开的专项不要背日期 | `11` 第 16 节和第 21 节 |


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
