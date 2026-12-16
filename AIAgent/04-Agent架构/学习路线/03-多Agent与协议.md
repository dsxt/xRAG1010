# 多 Agent 与协议

> 口径：2026-12-16。从原长课程迁出，顺序见 `04-Agent架构/学习路线/00-路线地图.md`。这是课程练习，不是生产口径。生产步骤以 `04-Agent架构/01-请求全流程.md` 和 `16-口径总表.md` 为准。
> 版本号以 `02-后端工程/13-版本基线与依据.md` 为准，正文里的版本只是当时写卡片时的示例。Web 练习用 FastAPI，不用 Sanic。

原阶段 8。先有单 Agent 基线。协议口径见 `16-口径总表.md` §5。

# 阶段 8：多智能体、协议与复杂任务协作

## 核心目标

掌握多 Agent 的职责拆分、通信、调度、冲突解决和共享状态，并理解 MCP 等工具/上下文协议。只有单 Agent 明显不足时才使用多 Agent。

## 阶段 8 核心原子概念卡（十段式系统扩展）

> 本节默认 **CPython（版本见 02-后端工程/13-版本基线与依据.md） + Pydantic（版本见 02-后端工程/13-版本基线与依据.md）**。消息代理、共享数据库、对象存储和 Agent/模型调用均使用锁定版本端口或伪代码；投递语义必须以所选产品文档和故障测试为准。MCP 示例以协议能力而非某个 SDK 导入路径为核心，实施时锁定 **MCP specification revision 与 SDK 精确版本**；远端 Server、工具结果、resource 和 prompt 一律视为不可信输入，身份、授权与审计由宿主服务强制。

### 核心原子概念卡 8-A：单 Agent、多工具工作流与多 Agent 的选型

1. **通俗定义 + 专业定义**：单 Agent 是一个决策主体使用多个能力；工作流是代码定义的节点、状态和边，可包含模型但控制拓扑明确；多 Agent 是多个具有独立上下文、职责、预算或权限边界的决策主体协作。多个角色 Prompt 不自动形成真正的多 Agent。
2. **作用与 Agent 链路位置**：选型决定编排拓扑。默认从确定性工作流或单 Agent 开始，只有专业上下文隔离、独立验证、明显可并行任务或组织/权限边界带来可测收益时，才引入多 Agent。
3. **工作原理**：建立同一数据集的 direct/workflow/single-agent 基线，测成功率、步骤、token、P95、错误传播和人工介入率；多 Agent 方案还要计算通信与协调开销。ADR 记录假设、边界、回滚方案，指标不达门槛则降回简单拓扑。
4. **适用 / 不适用场景**：研究、数据分析和独立事实复核可拆分；固定表单处理、线性 ETL、单工具问答用工作流足够。强共享上下文、严格低延迟、无法定义子任务合同的任务不适合多 Agent；不能为“更聪明”盲目复制同模型角色。
5. **最小代码 + 异常路径 + 生产改造**（Python（版本见 02-后端工程/13-版本基线与依据.md）；依赖：标准库；可运行决策门槛）：

```python
from dataclasses import dataclass

@dataclass(frozen=True)
class Evidence:
    success_gain: float
    latency_ratio: float
    cost_ratio: float
    needs_isolated_permissions: bool
    parallel_fraction: float

def select_architecture(e: Evidence, gate: Evidence) -> str:
    # gate 来自评测契约。本文不预设无出处的增益比例。
    if min(gate.success_gain, gate.latency_ratio, gate.cost_ratio) <= 0:
        raise ValueError("门槛必须来自评测契约")
    isolated = e.needs_isolated_permissions and e.success_gain >= gate.success_gain
    worth_split = (
        e.success_gain >= gate.success_gain
        and e.parallel_fraction >= gate.parallel_fraction
        and e.latency_ratio <= gate.latency_ratio
        and e.cost_ratio <= gate.cost_ratio
    )
    if isolated or worth_split:
        return "multi_agent"
    return "workflow_or_single_agent"
```

没有单 Agent 基线、指标缺失或样本过少时不得声称多 Agent 更优。生产中按风险切片评测，预算和 SLA 进入路由，支持 feature flag 回退到单 Agent，并限制 Agent 数、轮次和总 token。
6. **优缺点**：多 Agent 可隔离上下文/权限、并行和独立复核；缺点是通信损耗、延迟费用、部分失败、调试和一致性显著增加。工作流可预测但对开放任务适应较弱；单 Agent 简单却容易上下文拥挤。
7. **易错与排查顺序**：效果变差先查任务/基线/路由配置，再看拆分粒度、上下文和预算状态，再查跨 Agent trace 与失败传播，再查模型/队列依赖，最后在同一固定样本比较三种拓扑。
8. **踩坑总结**：把同一模型复制成五个角色并让其互相聊天，费用升高但偏差高度相关。预防规则是先有单 Agent 基线；每个 Agent 必须有独立合同、所需上下文、最小权限，并在同一评测集上写出增益，否则合并。不引用没有出处的百分比。
9. **面试题与答案要点**：**何时多 Agent 优于工作流？** 要点：定义三者；只有专业化、并行、独立证据或权限隔离收益超过协调成本时采用；用基线和 ADR 证明；例如复杂审计让 Reviewer 独立查原始证据。
10. **练习与验收**：对 50 条调研任务实现工作流、单 Agent、多 Agent 三版；覆盖子任务超时与预算耗尽；报告质量、成本、P95 和失败点；若多 Agent 无显著收益，验收结论应是“不采用”并可一键回退。

### 核心原子概念卡 8-B：Supervisor 与 Planner/Worker/Reviewer 职责隔离

1. **通俗定义 + 专业定义**：Supervisor 是调度和策略边界；Planner 将目标转成结构化子任务；Worker 在最小上下文/权限内产出 artifact；Reviewer 使用验收合同和原始证据独立复核。Reviewer 不是润色者，也不应只读取 Worker 的自述。
2. **作用与 Agent 链路位置**：它们覆盖 `goal → plan → dispatch → execute → review → accept/rework/escalate`。Supervisor 不承担所有推理，避免成为吞吐和单点故障瓶颈；真正授权仍由服务端 Policy。
3. **工作原理**：Planner 输出带依赖、输入、预算和 acceptance criteria 的 Task；Supervisor 只派发 ready 节点并维护状态；Worker 返回 artifact/provenance；Reviewer 从可信源重算关键数字并产生 issue codes，失败只返工具体节点且轮数有上限。
4. **适用 / 不适用场景**：长报告、代码迁移、财务分析等可验证分工适用；小任务或无独立证据的创意写作不必拆。Reviewer 与 Worker 使用完全相同上下文和结论会共享锚定偏差；Supervisor 不能拥有所有高风险工具。
5. **最小代码 + 异常路径 + 生产改造**（Python（版本见 02-后端工程/13-版本基线与依据.md）；Pydantic（版本见 02-后端工程/13-版本基线与依据.md）；可运行合同）：

```python
from enum import StrEnum
from pydantic import BaseModel, Field

class ReviewStatus(StrEnum):
    ACCEPT = "accept"
    REWORK = "rework"
    ESCALATE = "escalate"

class WorkProduct(BaseModel):
    task_id: str
    artifact_uri: str
    sha256: str = Field(pattern=r"^[0-9a-f]{64}$")
    evidence_ids: list[str] = Field(min_length=1)

class Review(BaseModel):
    task_id: str
    status: ReviewStatus
    issue_codes: list[str] = []
    checked_evidence_ids: list[str] = []

def accept(product: WorkProduct, review: Review) -> bool:
    if product.task_id != review.task_id:
        raise ValueError("评审与产物任务不匹配")
    if review.status == ReviewStatus.ACCEPT and not review.checked_evidence_ids:
        raise ValueError("接受结论必须记录独立检查证据")
    return review.status == ReviewStatus.ACCEPT
```

生产中角色映射到不同服务身份/工具 allowlist，Supervisor 状态持久化并可选主，Reviewer 读取不可变 artifact hash；返工上限、deadline 和人工升级必备。
6. **优缺点**：职责合同降低上下文污染并支持独立质量门禁；代价是交接丢失信息、重复读取成本和 Supervisor 调度复杂，Reviewer 仍可能有模型偏差。
7. **易错与排查顺序**：返工循环先查任务/验收合同，再看 owner、artifact hash、review issue 和轮数，再查 parent-child trace，再查模型/存储，最后固定 Worker 产物测试 Reviewer；Supervisor 堵塞要看队列等待而非只看模型延迟。
8. **踩坑总结**：Reviewer 只看 Worker 摘要后回答“同意”，没有核对原始数据。预防规则是接受必须附 `checked_evidence_ids` 和确定性检查结果，缺证据自动升级而非投票。
9. **面试题与答案要点**：**Reviewer 如何避免共享偏差？** 要点：角色/上下文/证据来源隔离；按明确 rubric，从原始证据重算；固定错误码和返工边界；高风险人工升级；例如重新执行 SQL 而非相信报表摘要。
10. **练习与验收**：实现 Planner—两个 Worker—Reviewer；注入错误数字、伪 artifact hash、Reviewer 超时和重复返工；Reviewer 能定位具体 task，接受含独立证据，超过两轮升级；Supervisor 重启后从 checkpoint 恢复。

### 核心原子概念卡 8-C：Message Envelope、共享状态、事件总线、黑板、At-least-once 与 DLQ

1. **通俗定义 + 专业定义**：message envelope 是业务载荷外的标准信封，携带 message/correlation/causation/idempotency ID、sender、recipient、schema version、deadline 和 trace；共享状态让参与者读写同一真相源；事件总线广播已发生事实；黑板让多个 Agent 围绕可版本化公共工作区协作。at-least-once 允许重复但尽量不丢，DLQ 隔离超过重试上限或无法解析的消息。
2. **作用与 Agent 链路位置**：它连接调度、Agent、工具和 artifact 存储。envelope 负责追踪和去重，状态库负责权威状态，事件负责解耦通知，黑板负责共享候选；大正文不进消息，只发送 URI、hash、大小、媒体类型和 ACL。
3. **工作原理**：生产者用 Outbox 原子保存状态和待发事件；消费者在 Inbox/去重表原子声明 message ID，再执行业务并 ack。at-least-once 下 ack 丢失会重投，因此 handler 必须幂等；反复瞬态失败退避，永久 Schema/权限错误直接 DLQ，并保留可审计 redrive 流程。
4. **适用 / 不适用场景**：跨进程长任务、异步 fan-out 适合事件总线；强一致小事务优先共享数据库；探索型协作可用黑板。不要用消息顺序暗示全局事务，不要让多个 Agent 无版本地覆盖黑板，也不要自动无限重放 DLQ。
5. **最小代码 + 异常路径 + 生产改造**（Python（版本见 02-后端工程/13-版本基线与依据.md）；Pydantic（版本见 02-后端工程/13-版本基线与依据.md）；可运行 envelope 校验）：

```python
from datetime import datetime
from typing import Any, Literal
from pydantic import BaseModel, Field

class AgentMessage(BaseModel):
    message_id: str = Field(min_length=16, max_length=80)
    correlation_id: str
    causation_id: str | None = None
    idempotency_key: str
    sender: str
    recipient: str
    kind: Literal["task.requested", "task.succeeded", "task.failed"]
    schema_version: Literal["1"]
    deadline_at: datetime
    payload: dict[str, Any]

def consume(raw: bytes, now: datetime):
    msg = AgentMessage.model_validate_json(raw)
    if msg.deadline_at <= now:
        raise TimeoutError("消息 deadline 已过")
    with store.transaction():                    # 伪代码
        if not inbox.claim_once(msg.message_id):
            return "duplicate"
        result = handlers[msg.kind](msg)
        outbox.append_all(result.events)
    return "processed"
```

未知 schema/kind、过期消息和毒消息不得反复消耗主队列。生产中限制 payload 字节/深度、签名或 mTLS、租户校验、partition key 保序、Outbox relay、DLQ 告警/redrive 审批和 artifact 短期授权。
6. **优缺点**：消息解耦并吸收峰值，at-least-once 配合幂等可恢复，黑板便于协作；代价是最终一致性、重复/乱序、Schema 演进、DLQ 运维和跨系统调试复杂。
7. **易错与排查顺序**：重复或丢进度先查 envelope/schema/deadline，再看 inbox/outbox/ack/partition/DLQ 状态，再查 correlation trace 与 broker 日志，再查代理/数据库/对象存储，最后单消息模拟 ack 丢失。
8. **踩坑总结**：消费者先产生副作用、后写去重记录，进程在两者之间崩溃导致重投重复发送。预防规则是业务状态、Inbox 与 Outbox 同事务；外部副作用另带稳定 idempotency key。
9. **面试题与答案要点**：**为什么 at-least-once 要求幂等？** 要点：网络无法原子化“处理+ack”，重投不可避免；envelope ID、Inbox/Outbox、业务幂等键；DLQ 处理永久失败；举重复创建工单示例。
10. **练习与验收**：实现内存或测试容器消息链；模拟 ack 丢失、重复、乱序、未知版本、过期和毒消息；同一业务只生效一次，失败进入 DLQ 可审批重放；跨 Agent trace 由 correlation ID 串联，大 artifact 不进消息。

### 核心原子概念卡 8-D：证据仲裁、投票局限与人工升级

1. **通俗定义 + 专业定义**：证据仲裁不是“少数服从多数”，而是按来源权威、时效、适用范围、独立性和可复算性评价相互冲突的主张。投票只聚合意见，相关错误会让多数同时错；人工升级是在自动系统无法达到风险门槛时移交带上下文的决策包。
2. **作用与 Agent 链路位置**：位于多个 Worker/来源产物之后、最终结论或动作之前。它保留 claim—evidence provenance，先运行确定性一致性检查，再按规则选权威源；无法消解时明确输出冲突而不是生成假共识。
3. **工作原理**：每个 Claim 携带 source、observed_at、method、scope、hash 和 confidence 类型；仲裁规则按领域配置，例如账单以总账为准、库存以事务库为准。独立来源可提高支持度，同一网页的三个摘要不算三票；高影响或低置信触发人工队列。
4. **适用 / 不适用场景**：多来源调研、数字复核、政策版本冲突适用；有唯一权威 API 时直接查真相源，无需模型投票。不可用多数票决定访问权限、合规结论或付款；人工不能只收到“Agent 不同意”而无证据。
5. **最小代码 + 异常路径 + 生产改造**（Python（版本见 02-后端工程/13-版本基线与依据.md）；依赖：标准库；可运行简化仲裁）：

```python
from dataclasses import dataclass
from datetime import datetime

@dataclass(frozen=True)
class Claim:
    value: str
    source: str
    observed_at: datetime
    authority: int
    evidence_hash: str

def arbitrate(claims: list[Claim]) -> Claim:
    if not claims:
        raise ValueError("没有可仲裁证据")
    unique = {(c.source, c.evidence_hash): c for c in claims}.values()
    ranked = sorted(unique, key=lambda c: (c.authority, c.observed_at), reverse=True)
    if len(ranked) > 1:
        first, second = ranked[0], ranked[1]
        if first.authority == second.authority and first.value != second.value:
            raise RuntimeError("同等级证据冲突，必须人工升级")
    return ranked[0]
```

生产中 authority 由受审 Policy 配置而非模型自报，验证 hash/签名和时区，人工包包含差异、原始引用、风险、已做检查与 deadline；裁决结果反哺评测但不自动改 Policy。
6. **优缺点**：证据优先可解释、能抵御相关多数偏差；代价是 provenance 和领域规则维护昂贵，权威源也可能过期，人工升级增加等待。
7. **易错与排查顺序**：仲裁异常先查 claim/value/unit/scope，再看 source/hash/time/authority 和独立性，再查 provenance trace/规则命中，再查权威系统，最后用两个最小冲突主张复现。
8. **踩坑总结**：三个 Agent 都基于同一篇错误网页，投票得到“3:1 高置信”。预防规则是按独立证据簇而非 Agent 数计数，优先可复算与权威数据源，冲突不消失就升级。
9. **面试题与答案要点**：**为什么多数投票不等于真相？** 要点：错误相关、同源和模型偏差；以 provenance、时效、权威、范围、复算仲裁；高风险/同等级冲突人工介入；例如财务数字以总账重算。
10. **练习与验收**：构造同源三票、过期权威源、单位冲突和两个同等级冲突；系统去重同源证据、检测单位/时间、明确输出 unresolved；高风险任务生成人工决策包且未自动执行。

### 核心原子概念卡 8-E：MCP Client/Server、Tools/Resources/Prompts、Capability、Auth 与安全

1. **通俗定义 + 专业定义**：MCP（Model Context Protocol）用统一协议连接 AI 宿主与能力提供方；Host 管理用户会话和安全边界，Client 与一个 Server 建立协议连接，Server 暴露 tools（可调用动作）、resources（可读取上下文）和 prompts（可发现模板）。capability negotiation/discovery 声明双方支持功能，不等于授权。
2. **作用与 Agent 链路位置**：MCP 位于编排器与外部工具/数据之间，标准化发现、Schema、调用和内容交换。Host 必须把用户身份、租户、同意、Policy、超时、审计和结果隔离贯穿每次调用，不能仅依赖模型或 Server 描述。
3. **工作原理**：每个 tool 用输入 Schema，resource 用 URI 和 MIME 类型，prompt 返回消息模板。远程传输是 Streamable HTTP：每个请求自带协议版本和客户端能力，版本不匹配就拒绝，不依赖粘性会话，也不再做 `initialize` 握手。本机用 stdio。旧的 HTTP+SSE 双端点不作为新接入。`tools/list` 可以缓存，但缓存范围、断流重发和 tasks 扩展以 `01` 第 5.5 节和锁定规范为准。
4. **适用 / 不适用场景**：多个宿主复用受控知识查询、工单、代码工具适合 MCP；单进程固定函数可直接接口，没必要引入协议。MCP 不自动防 Prompt Injection、SSRF、越权或恶意 Server；prompt 不是高于系统指令的可信策略。
5. **最小代码 + 异常路径 + 生产改造**（Python（版本见 02-后端工程/13-版本基线与依据.md）；MCP SDK API 版本敏感；协议伪代码）：

```python
async def safe_mcp_call(client, actor, server_id, tool_name, arguments):
    # 远程：Streamable HTTP，请求自带协议版本。本机：stdio。旧 HTTP+SSE 双端点不用于新 Server。
    if client.protocol_version not in LOCKED_MCP_REVISIONS:
        raise RuntimeError("MCP 协议版本不兼容")
    tools = {tool.name: tool for tool in client.tools_for(server_id)}  # 伪代码
    tool = tools.get(tool_name)
    if tool is None:
        raise ValueError("Server 未声明该 tool")
    validated = validate_json_schema(arguments, tool.input_schema)
    policy.require(actor, server_id, tool_name, validated)  # 与网关同一份策略
    async with total_deadline.remaining_timeout(max_seconds=3):
        result = await client.call_tool(server_id, tool_name, validated)
    return sanitize_and_validate_untrusted_content(result, max_bytes=200_000)
```

生产中远端连接使用 TLS、受众绑定短期 token/mTLS、凭据不下发给模型；Server 身份 allowlist、工具逐项授权、DNS/出站限制、resource 大小/类型限制、敏感内容脱敏、调用审计和版本升级兼容测试。
6. **优缺点**：统一发现和 Schema 降低 N×M 集成成本，Server 可独立演进；缺点是增加协议/传输故障面、能力漂移和供应链风险，不同实现对可选能力支持不一。
7. **易错与排查顺序**：调用失败先查协议版本、传输（远程是否 Streamable HTTP、本机是否 stdio）和 SDK 锁定版本，再看 auth scope 与 tool Schema，再查脱敏后的请求/响应与异常链，再查 Server，最后用最小只读 Server 复现。若还在等 `initialize` 或粘性会话，先确认是不是旧的 HTTP+SSE 双端点。
8. **踩坑总结**：动态发现到新 `delete_all` 工具后直接展示给模型，旧角色意外获得删除能力。预防规则是发现与授权分离：Host allowlist 默认拒绝，新能力需审批、评测和最小 scope。
9. **面试题与答案要点**：**MCP 解决什么、没解决什么？** 要点：标准化 Host/Client/Server 与 tools/resources/prompts、能力协商；不提供业务授权和内容可信性；认证、最小权限、审计、输入输出验证仍由宿主/服务端承担；举只读知识 Server。
10. **练习与验收**：按锁定规范实现只读 MCP Server，暴露 search tool、document resource 和提示模板；Client 动态发现但只启用 allowlist；覆盖未知版本、非法 Schema、越权、恶意 resource、超时和 Server 断开；凭据不进 Prompt/日志，所有调用可追踪。

### 核心原子概念卡 8-F：可恢复、最小权限的综合多 Agent 系统

1. **通俗定义 + 专业定义**：综合多 Agent 系统把任务图、角色合同、消息协议、共享状态、artifact、验证和人审组合成一个可恢复分布式工作流；“综合”不意味着 Agent 越多越好，而是端到端约束相互闭合。
2. **作用与 Agent 链路位置**：入口校验目标和 actor，Planner 产 DAG，Supervisor 派发，Retriever/Analyst/Writer 产出带 provenance 的 artifact，Reviewer 验证，Policy 控制工具，最终由发布节点提交；trace/cost/audit 横切全链。
3. **工作原理**：状态库是任务真相源，事件总线只传 envelope 和 artifact reference；每个 Worker 独立身份与预算，Inbox/Outbox 保证可恢复投递；Reviewer 失败只重开相关节点。暂停停止新派发，恢复按 checkpoint 继续，取消传播并为已提交副作用启动 Saga。
4. **适用 / 不适用场景**：跨知识、数据、写作和审查的长办公任务适用；简单摘要/搜索不适用。系统若不能在一个 Worker 故障时输出部分结果或恢复，就不应以“多 Agent”掩盖脆弱性；高风险动作必须人工确认。
5. **最小代码 + 异常路径 + 生产改造**（Python（版本见 02-后端工程/13-版本基线与依据.md）；端口式伪代码；消息/模型/存储版本均锁定）：

```python
async def run_office_task(command, actor):
    policy.require(actor, "task:create", command.scope)
    run = await state.create_once(command.idempotency_key, actor.id)
    plan = validate_dag(await planner.plan(command, budget=run.budget))
    await state.save_plan(run.id, plan, expected_version=0)
    while ready := await state.claim_ready(run.id, limit=4):
        products = await dispatch_with_role_credentials(ready)  # 伪代码
        for product in products:
            await artifacts.verify_hash_acl(product, actor)
            review = await reviewer.check(product, original_evidence=True)
            if review.accepted:
                await state.complete_once(product.task_id, product)
            elif review.reworkable and product.attempt < 2:
                await state.requeue_scope(review.issue_codes)
            else:
                await human_queue.enqueue(run.id, review)
    return await assemble_partial_or_complete_result(run.id)
```

异常路径包括 Planner 非法图、Worker 超时、重复消息、artifact 篡改、Reviewer 无证据、取消与补偿失败。生产中加租户 quota、总 deadline、舱壁、熔断、加密、DLQ、checkpoint CAS、SLO 和单 Agent fallback。
6. **优缺点**：组合后可专业化、并行、局部返工且全链审计；代价是系统状态、消息、权限、成本和运维复杂度高，任何弱合同都可能跨 Agent 放大。
7. **易错与排查顺序**：run 卡住先查 command/actor/预算，再看 plan/task/message/artifact/review 状态，再沿 correlation trace 和审计定位，再查模型/队列/存储/MCP 依赖，最后缩成单任务单 Worker 复现。
8. **踩坑总结**：所有 Agent 共用一个高权限服务账号，角色隔离只存在 Prompt 中。预防规则是每个角色使用可撤销的独立服务身份和 tool scope，Supervisor 也无默认全权。
9. **面试题与答案要点**：**设计生产级多 Agent 办公助手。** 要点：先证明多 Agent 必要；DAG、角色合同、envelope、状态/Outbox、artifact、独立 Review、证据仲裁、MCP 安全、最小权限、暂停恢复取消、降级与指标。
10. **练习与验收**：完成调研—分析—写作—审查项目；至少注入八类失败；一个 Worker 故障不丢全局状态，重复消息不重复副作用，暂停/恢复/取消可测；有单 Agent 基线、角色权限矩阵、trace、成本报告和人工升级记录。

## 任务 8.1：何时需要多 Agent

### 学习知识点

- 单 Agent + 多工具、工作流、多 Agent 的选择；
- 角色专业化、上下文隔离、并行；
- 通信成本和错误传播；
- supervisor、peer-to-peer、hierarchical；
- 多 Agent 不是“多写几个角色 Prompt”。

### 代码练习

- 对内容调研任务设计单 Agent 与多 Agent 两版；
- 比较准确率、延迟、成本、失败点；
- 写 ADR 说明是否值得采用多 Agent。

## 任务 8.2：Planner、Worker、Reviewer

### 学习知识点

- supervisor 分配；
- worker 输入输出契约；
- reviewer 的独立证据；
- 任务队列和状态；
- 避免 reviewer 只重复 worker 结论。

### 代码练习

- Planner 生成任务；
- Researcher 收集证据；
- Analyst 计算；
- Reviewer 使用原始证据复核；
- Reviewer 不通过时只返工具体任务。

## 任务 8.3：消息通信与共享状态

### 学习知识点

- message envelope、sender、recipient、correlation_id；
- 共享数据库、事件总线、黑板模式；
- at-most-once、at-least-once；
- 去重、顺序和超时；
- 大 artifact 外置存储。

### 代码练习

- Pydantic 定义 AgentMessage；
- 使用 Redis Streams 或消息队列模拟通信；
- 消费端用 message_id 去重；
- 大文档只发送 URI、hash 和权限信息；
- 超时任务进入 dead-letter queue。

## 任务 8.4：冲突解决与共识

### 学习知识点

- 基于证据和规则的仲裁；
- 投票不等于真相；
- 权威数据源优先级；
- 不确定性与人工升级；
- 结果 provenance。

### 代码练习

- 两个 Agent 给出不同数字；
- 仲裁器检查数据时间、来源和计算过程；
- 无法决定时输出冲突，不强行生成单一答案；
- 高风险结论进入人工审核。

## 任务 8.5：MCP 与工具生态

### 学习知识点

- Model Context Protocol 的 client/server 思路；
- tools、resources、prompts；
- capability discovery；
- 传输、认证、授权和审计；
- MCP 解决接入标准化，不自动解决工具安全；
- 了解 agent-to-agent 协议和生态变化，核心仍是契约、身份、权限、幂等。

### 代码练习

- 实现一个只读知识查询 MCP Server；
- 暴露搜索工具和文档资源；
- 客户端动态发现能力；
- 服务端按用户权限过滤；
- 注入恶意参数验证拦截。

## 任务 8.6：多 Agent 综合项目

### 项目：多智能体办公任务助手

- Supervisor 接收复杂任务；
- Planner 构建 DAG；
- Retriever 查知识库；
- Analyst 统计数据；
- Writer 形成文档；
- Reviewer 校验证据、数字和格式；
- 高风险工具人工审批；
- 任务可暂停、恢复、取消；
- 每个 Agent 有独立最小权限和 token 预算；
- 失败时支持局部返工。

### 阶段验收标准

- 有数据证明多 Agent 优于单 Agent 基线；
- Agent 间消息具备 Schema、trace 和幂等；
- Reviewer 使用独立验证手段；
- 权限按角色最小化；
- 部分 Agent 失败时可降级输出，而非全局崩溃。

### 本阶段避坑点

- 不为“看起来高级”而增加 Agent 数量；
- 不让所有 Agent 共享无限完整上下文；
- 不用投票替代证据；
- 不将工具权限绑定在角色 Prompt 上；
- 不忽视多 Agent 带来的成本、延迟和调试难度。

---
