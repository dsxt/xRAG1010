## 一句话定义
Agent 架构本质是一套**带状态、可循环、能调用外部能力、可反思纠偏**的闭环，区别于单次 LLM 调用；企业版会叠加权限、追踪、评测、模型网关、工具治理等横切层。

## 一、单 Agent 核心循环 & 组件


标准循环（ReAct / Understand-Plan-Retrieve-Reason-Act-Observe）：
1. **感知 / 理解（Understand）**：接收用户请求、上下文、约束、身份权限；做意图识别、校验输入。
2. **规划（Plan）**：把目标拆成子任务、判定依赖、设定终止条件；模式：ReAct 边做边规划、Plan-and-Execute 先出计划再跑、Reflexion 事后反思修正。
3. **检索（Retrieve）**：从记忆、知识库、向量库（RAG）、业务数据库拉取事实；做过滤、重排、权限校验。
4. **推理（Reason）**：模型决策下一步动作：直接回答 / 调用工具 / 转交别的 Agent / 人工审批。
5. **行动与观察（Act & Observe）**：调用工具（MCP、API、代码、数据库），拿到返回结果，写回状态。
6. **判断终止 / 重规划**：是否达成目标、是否出错重试、是否继续循环。

组件清单：
- **推理底座**：LLM / 多模态模型，可多模型路由（LiteLLM、模型网关）
- **记忆层**
  - 工作记忆：当前任务状态、会话上下文（checkpoint，LangGraph 风格）
  - 情景记忆：历史任务轨迹、成败案例
  - 语义记忆：知识、文档、事实
  - 实体记忆：用户、业务对象偏好与属性
- **工具层**：工具注册、参数校验、ACL、限流、审批、MCP 协议接入
- **状态管理器**：持久化、断点恢复、回滚、并发控制
- **反思/校验模块**：事实核查、格式校验、自评、评审 Agent
- **观测与评测**：Trace、日志、成本、延迟、输出打分（Langfuse / LangSmith）

## 二、多 Agent 拓扑（协作架构）
| 模式 | 说明 | 适用 |
|---|---|---|
| Supervisor / 分层调度 | 一个协调 Agent 接收请求、委派给专业子 Agent、汇总结果；可多层嵌套 | 企业业务、复杂拆解（CrewAI、LangGraph supervisor） |
| Handoff 转交 | Agent 在满足条件时把会话状态交给另一指定 Agent，适合客服、专家流转 | 领域边界清晰、固定流转链路 |
| 对等协作 / Group Chat | 多个 Agent 平等对话协商，没有唯一总管 | 头脑风暴、多方评审、博弈场景（AG2 / AutoGen 传统群聊） |
| 黑板（Blackboard） | 共享状态区，所有 Agent 读写同一个公共事实池，各自独立触发动作 | 复杂监控、多源证据融合 |
| 路由 + Skill 模式 | Router 判断意图，分发到专用小技能 Agent；轻量、可控 | 产品内置助手、大量独立小能力 |
| 蜂群 Swarm | 去中心化、大量同质 Agent 并行探索、聚合结果 | 搜索、优化、仿真 |

## 三、企业级分层架构（完整参考）
参考信通院、AWS 公开参考架构，从外到内分层：
1. **接入网关层**：鉴权、身份、限流、输入消毒、外部事件（Webhook、IM、API）
2. **业务编排层**：工作流 DAG、条件分支、并行、人工介入节点（Temporal、LangGraph）
3. **Agent 运行时层**：单 Agent 循环、状态 checkpoint、调度、Agent 之间消息总线
4. **增强能力层**：记忆管理、RAG、工具市场、提示词管理、校验/反思
5. **模型底座层**：模型路由、负载均衡、量化、推理集群（vLLM、SGLang）、成本管控
6. **治理横切层（贯穿全部）**：权限、审计、安全过滤、可观测、评测门禁、告警、计费、数据隔离

## 四、经典架构模式对比
- **ReAct**：Thought → Action → Observation，轻量通用，适合探索型任务；缺点：长任务容易发散、步数不可控。
- **Plan & Execute**：先输出完整计划，再分步执行 + 重规划；适合代码工程、长流程自动化；风险：计划一开始就错。
- **Reflective Agent**：生成 + 独立评审两步；适合报告、代码、方案输出；注意模型自评审盲区，最好接入外部校验。
- **Graph / State Machine Agent**：显式状态转移，把确定流程交给图，模型只负责判断分支；生产稳定性高、可回放、可调试，是企业主流方向。
- **Ontology / 知识本体增强 Agent**：用业务本体约束理解、工具选择、召回；工业、医疗、金融等高规范场景。

## 五、框架与协议对照
- 单 Agent 运行时：Pi、DSH、PydanticAI、LlamaIndex
- 多 Agent 编排：LangGraph、CrewAI、AG2（AutoGen 演进）、Microsoft Agent Framework、OpenAI Agents SDK
- 工具标准：MCP（Model Context Protocol）、A2A（Google Agent2Agent）
- 观测评测：Langfuse、LangSmith、OpenTelemetry 链路追踪
- 模型网关：LiteLLM、NewAPI、自研路由层

## 六、工程落地路径（推荐）
PoC：ReAct + 少量工具 + 简单 RAG
→ 稳定单 Agent：增加状态 checkpoint、重试、参数校验、Trace
→ 技能化：Router + 多个专用 Skill Agent
→ 多 Agent：Supervisor / Handoff，明确状态交接契约
→ 企业平台：接入治理、模型池、工具注册中心、评测门禁、成本看板

## 七、常见坑
- 把所有逻辑压进 LLM，缺少显式状态和终止条件，目标漂移
- 记忆无过滤，上下文腐化、混入错误历史
- 工具没有 ACL、参数校验，带来安全风险
- 缺少评测门禁，上线后行为不可控
- 多 Agent 之间状态随意传递，无法审计、回滚

