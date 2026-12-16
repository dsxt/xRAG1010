# 实验：Agent 与工作流

> 口径：2026-12-16。从原长课程迁出，顺序见 `04-Agent架构/学习路线/00-路线地图.md`。这是课程练习，不是生产口径。生产步骤以 `04-Agent架构/01-请求全流程.md` 和 `16-口径总表.md` 为准。
> 版本号以 `02-后端工程/13-版本基线与依据.md` 为准，正文里的版本只是当时写卡片时的示例。Web 练习用 FastAPI，不用 Sanic。

原深化 B。

# 深化 B：LLM、RAG、Agent 与工作流

> 模型 SDK、LangChain、LangGraph、LlamaIndex 和向量库 API 更新较快。示例表达稳定的架构思想；实际运行时必须按项目锁定版本核对官方文档、类型签名和迁移指南。

## 实验 B1：统一模型端口、能力发现与结构化输出

### 实验契约

- **前置知识**：阶段 3 核心卡 3-E/F/G；阶段 5 核心卡 5-H；阶段 7 核心卡 7-F。
- **环境与依赖**：Python（版本见 02-后端工程/13-版本基线与依据.md）、Pydantic 2、httpx、pytest；供应商 SDK 与本地 OpenAI-compatible 服务按锁文件，密钥仅用 `${MODEL_API_KEY}`。
- **启动/执行**：默认用 FakeModel 执行 `python -m pytest -q experiments/b1`；可选集成测试显式设置占位配置后运行 `pytest -m integration`。
- **预期结果**：两个 Adapter 经同一 `ModelPort` 返回一致领域结果和错误语义；不支持必要能力时在调用前 fail-closed。
- **失败注入**：至少残缺 JSON、429；再选未知字段、deadline 超限或 fallback 缺少结构化能力。
- **关键指标**：Schema 通过率、任务准确率、TTFT/总延迟 P95、token/费用、各错误码与 fallback rate。
- **验收标准**：50 条固定集跨 Adapter 可比较；业务层无供应商 import；两类失败映射为统一 `retryable/cancelled` 语义且无静默降级。

### 深入知识点

适配器不能只统一 `chat()` 方法，还要处理：

- system/developer/tool 消息支持差异；
- JSON Schema 和工具并行调用能力；
- 流式事件格式；
- reasoning、usage、finish reason；
- timeout、429 和供应商错误；
- 模型上下文、价格和数据政策；
- 不可被统一的能力通过 capabilities 明确暴露。

### 可运行端口定义（Adapter 由实验补齐）

```python
from dataclasses import dataclass
from typing import Protocol, TypeVar
from pydantic import BaseModel

T = TypeVar("T", bound=BaseModel)

@dataclass(frozen=True)
class ModelCapabilities:
    tools: bool
    parallel_tools: bool
    structured_output: bool
    max_context_tokens: int

@dataclass
class ModelUsage:
    input_tokens: int
    output_tokens: int

@dataclass
class ModelResult:
    content: str
    structured: BaseModel | None
    usage: ModelUsage
    finish_reason: str

class ModelPort(Protocol):
    capabilities: ModelCapabilities

    async def generate(
        self,
        messages: list[dict],
        *,
        output_schema: type[T] | None = None,
        deadline: float,
    ) -> ModelResult: ...

class Ticket(BaseModel):
    category: str
    priority: int
    reason: str

async def classify(model: ModelPort, text: str, deadline: float) -> Ticket:
    if not model.capabilities.structured_output:
        raise RuntimeError("model does not support required capability")
    result = await model.generate(
        [{"role": "user", "content": text}],
        output_schema=Ticket,
        deadline=deadline,
    )
    return Ticket.model_validate(result.structured)
```

### 实验要求

- 实现云模型和本地 OpenAI-compatible 两个 Adapter；
- 同一 50 条数据集切换 Adapter；
- 统一记录 usage、TTFT、总延迟、错误类型；
- 注入残缺 JSON、未知字段、429、超时；
- Schema 版本变化时验证兼容性；
- 业务代码禁止直接 import 供应商 SDK。

### 验收问题

1. Adapter 应统一什么，哪些供应商能力不应强行统一？
2. 模型返回符合 Schema 后还需要哪些业务校验？
3. Fallback 模型不支持同等工具能力时怎么办？

## 实验 B2：有界 Agent Loop、循环检测和预算

### 实验契约

- **前置知识**：阶段 4 核心卡 4-B/C；阶段 7 核心卡 7-A/F。
- **环境与依赖**：Python（版本见 02-后端工程/13-版本基线与依据.md）、Pydantic 2、pytest/pytest-asyncio（按锁文件）；默认 Fake `ModelPort` 与 Fake Tool Registry。
- **启动/执行**：补齐下方骨架为 `AgentRun` 状态机后执行 `python -m pytest -q experiments/b2`。
- **预期结果**：正常 run 在预算内完成；重复无进展、未知工具、token/cost/step/deadline 任一越界均确定性停止。
- **失败注入**：至少连续同参命令、工具成功但响应丢失；再选 5MB `ToolResult`、未知工具或预算耗尽。
- **关键指标**：任务成功率、步骤/token/费用、重复命令数、预算停止数、结果未知数、run 时长。
- **验收标准**：每个停止原因映射唯一状态/错误码；至少 2 个故障无无限循环和重复副作用；`cancelled` 可传播到模型与工具。

### 决策模型

```python
from typing import Literal
from pydantic import BaseModel, Field

class ToolCommand(BaseModel):
    kind: Literal["tool"]
    tool: str
    arguments: dict

class FinalAction(BaseModel):
    kind: Literal["final"]
    answer: str

class AgentBudget(BaseModel):
    max_steps: int = Field(default=8, ge=1, le=30)
    max_tokens: int = Field(default=20_000, ge=1)
    max_cost: float = Field(default=1.0, ge=0)
```

### 执行循环

```python
import hashlib
import json
import time

def action_fingerprint(tool: str, arguments: dict) -> str:
    raw = json.dumps(
        {"tool": tool, "arguments": arguments},
        sort_keys=True,
        ensure_ascii=False,
    )
    return hashlib.sha256(raw.encode()).hexdigest()

async def run_agent(goal, model, tools, budget, deadline):
    state = [{"role": "user", "content": goal}]
    seen: dict[str, int] = {}
    used_tokens = 0
    used_cost = 0.0

    for step in range(budget.max_steps):
        if time.monotonic() >= deadline:
            raise TimeoutError("agent deadline exceeded")

        decision, usage, cost = await model.decide(state, deadline=deadline)
        used_tokens += usage.total
        used_cost += cost
        if used_tokens > budget.max_tokens or used_cost > budget.max_cost:
            raise RuntimeError("agent budget exhausted")

        if decision.kind == "final":
            return decision.answer

        fingerprint = action_fingerprint(decision.tool, decision.arguments)
        seen[fingerprint] = seen.get(fingerprint, 0) + 1
        if seen[fingerprint] > 2:
            raise RuntimeError("repeated action without progress")

        tool_result = await tools.execute(
            decision.tool,
            decision.arguments,
            deadline=deadline,
        )
        state.extend([decision.to_message(), tool_result.to_message()])

    raise RuntimeError("step budget exhausted")
```

### 故障注入

- 模型连续调用同一参数工具；
- 模型生成不存在的工具；
- 工具结果为空；
- 工具返回 5MB 文本；
- 工具执行成功但响应丢失；
- 最后一步达到预算时模型仍要求继续。

### 验收问题

1. 最大步数之外为什么还需要 token、费用和 deadline？
2. 工具执行结果未知时是否可以重试？
3. 如何判断重复调用是否真的“无进展”？

## 实验 B3：Tool Registry、Command、策略和审计

### 实验契约

- **前置知识**：阶段 4 核心卡 4-B/G/H；阶段 7 核心卡 7-C/F；阶段 9 核心卡 9-D/E。
- **环境与依赖**：Python（版本见 02-后端工程/13-版本基线与依据.md）、Pydantic 2、pytest（按锁文件）；副作用测试使用 Fake 外部服务。
- **启动/执行**：将 `execute` 输入/输出统一为 `ToolCommand`/`ToolResult`，执行 `python -m pytest -q experiments/b3`。
- **预期结果**：工具先按权限展示、调用时再次鉴权；参数严格校验；副作用命令经 dry-run、审批、幂等和脱敏审计。
- **失败注入**：至少伪造未展示工具名、同幂等键不同 payload；再选审批过期或 handler deadline 超限。
- **关键指标**：工具选择/执行成功率、策略拒绝数、Schema 错误数、重复副作用数、工具 P95、审计完整率。
- **验收标准**：未授权与畸形命令执行次数为 0；至少 2 个失败有审计但无 secret/PII；`ToolResult` 始终含稳定 status/error/artifact_ref 契约。

### 可运行核心代码（策略与 Adapter 由实验补齐）

```python
from dataclasses import dataclass
from typing import Awaitable, Callable
from pydantic import BaseModel

class ToolContext(BaseModel):
    user_id: str
    tenant_id: str
    roles: set[str]
    trace_id: str

@dataclass(frozen=True)
class ToolSpec:
    name: str
    input_model: type[BaseModel]
    handler: Callable[..., Awaitable[dict]]
    required_role: str
    has_side_effect: bool

class ToolRegistry:
    def __init__(self):
        self._tools: dict[str, ToolSpec] = {}

    def register(self, spec: ToolSpec) -> None:
        if spec.name in self._tools:
            raise ValueError(f"duplicate tool: {spec.name}")
        self._tools[spec.name] = spec

    async def execute(self, name: str, raw_args: dict, ctx: ToolContext):
        spec = self._tools.get(name)
        if spec is None:
            raise LookupError("unknown tool")
        if spec.required_role not in ctx.roles:
            raise PermissionError("tool access denied")
        args = spec.input_model.model_validate(raw_args)
        # 副作用工具还需审批、幂等和审计
        return await spec.handler(**args.model_dump())
```

### 深化要求

- 列工具清单时先按用户权限过滤；
- 调用时再次鉴权，防止伪造工具名；
- Query Tool 和 Command Tool 分开；
- 副作用命令包含 idempotency_key、payload_hash、deadline；
- 参数与结果日志脱敏；
- 邮件、删除、付款加入 dry-run 和审批；
- 工具返回统一为 status/data/error/artifact_ref。

### 验收问题

1. 为什么“模型看不到某工具”仍不能代替服务端鉴权？
2. Schema、Policy、Approval 各解决什么问题？
3. 工具成功但 Agent 超时时如何恢复？

## 实验 B4：上下文预算与不可丢失信息

### 实验契约

- **前置知识**：阶段 3 核心卡 3-B/C/F；阶段 4 核心卡 4-D；阶段 7 核心卡 7-D。
- **环境与依赖**：Python（版本见 02-后端工程/13-版本基线与依据.md）、模型对应 tokenizer、pytest（按锁文件）；模型评测默认 Fake，可选锁定模型。
- **启动/执行**：使用真实 tokenizer 补齐 token 计数，执行 `python -m pytest -q experiments/b4` 与固定评测集。
- **预期结果**：安全约束、目标和未完成状态不被裁剪；大 `ToolResult` 转 artifact；上下文总量保留输出/安全余量。
- **失败注入**：至少恶意长文档挤占上下文、required 项总量超过预算；再选 tokenizer 与模型不匹配或摘要丢 provenance。
- **关键指标**：上下文 token、裁剪率、required 保留率、任务成功率、事实/引用保留率、每 run 成本。
- **验收标准**：两类故障 fail-closed 或明确拒答；required 保留率 100%；window/summary/retrieval 三策略在同数据与预算下可比较。

### 深入知识点

上下文由不同优先级组成：

1. 系统和安全约束：不可由普通裁剪删除；
2. 当前用户目标；
3. 任务状态与未完成步骤；
4. 必要工具 Schema；
5. 检索证据；
6. 最近消息；
7. 历史摘要；
8. 大型工具结果只保留摘要和 artifact_ref。

### 可运行核心代码

```python
from dataclasses import dataclass

@dataclass
class ContextItem:
    key: str
    content: str
    tokens: int
    priority: int
    required: bool = False

def build_context(
    items: list[ContextItem],
    context_limit: int,
    output_reserve: int,
    safety_reserve: int,
) -> list[ContextItem]:
    budget = context_limit - output_reserve - safety_reserve
    required = [item for item in items if item.required]
    used = sum(item.tokens for item in required)
    if used > budget:
        raise ValueError("required context exceeds available budget")

    selected = list(required)
    for item in sorted(
        (x for x in items if not x.required),
        key=lambda x: x.priority,
        reverse=True,
    ):
        if used + item.tokens <= budget:
            selected.append(item)
            used += item.tokens
    return selected
```

### 实验要求

- 使用真实 tokenizer，不用字符数代替 token；
- 预留模型输出和工具结果空间；
- 对超长工具结果存 artifact；
- 摘要中的事实保留来源；
- 构造恶意长文档试图挤掉系统约束；
- 比较 window、summary、retrieval 三种策略质量与成本。

### 验收问题

1. 哪些上下文绝不能由模型自行删除？
2. 摘要怎样避免把推测固化成事实？
3. 为什么上下文窗口 128K 不表示应填满 128K？

## 实验 B5：可追溯 RAG 摄取流水线

### 实验契约

- **前置知识**：阶段 6 核心卡 6-B/C/D/H/I；阶段 2 核心卡 2-M。
- **环境与依赖**：Python（版本见 02-后端工程/13-版本基线与依据.md）、Pydantic 2、PostgreSQL + pgvector、解析/embedding Adapter 与 pytest（按锁文件）。
- **启动/执行**：启动数据库，加载合成文档后执行 `python -m pytest -q experiments/b5`；下方摄取片段是需补齐 Repository/UoW 的伪代码。
- **预期结果**：重复内容不重复向量化；新版本完整后原子激活；来源、页码、版本、ACL 和 embedding 模型可追踪。
- **失败注入**：至少 embedding 第三批失败、激活前进程重启；再选 OCR 乱码、删除后缓存残留或 ACL 延迟。
- **关键指标**：摄取吞吐/失败率、重复跳过率、端到端新鲜度、孤儿 chunk 数、ACL 延迟、每文档成本。
- **验收标准**：至少 2 个故障后旧 active 版本仍可用且可恢复续跑；无半版本可检索、无越权、删除覆盖缓存与派生向量。

### 数据模型

```python
from pydantic import BaseModel

class Chunk(BaseModel):
    chunk_id: str
    document_id: str
    document_version: str
    content: str
    content_hash: str
    page: int | None
    section: str | None
    embedding_model: str
    acl: list[str]
```

### 摄取伪代码

```python
async def ingest(document):
    raw_hash = sha256(document.bytes)
    if await repository.version_exists(document.id, raw_hash):
        return "unchanged"

    parsed = await parser.parse(document)
    cleaned = remove_headers_and_duplicates(parsed)
    chunks = chunker.split(cleaned)

    for batch in batched(chunks, 64):
        vectors = await embedding.embed([item.content for item in batch])
        await repository.upsert_chunks(
            attach_vectors(batch, vectors, embedding.model_name)
        )

    await repository.activate_version(document.id, raw_hash)
    await repository.delete_obsolete_versions(document.id, keep=raw_hash)
```

### 故障注入

- 同一文档重复上传；
- OCR 返回乱码；
- embedding 第三批失败；
- 新版本索引完成前服务重启；
- 文档删除后缓存仍有结果；
- ACL 改变但向量未更新。

### 验收问题

1. 为什么新版本应完成后再原子切换 active version？
2. content hash 与 document version 各解决什么问题？
3. 删除文档需要清理哪些系统？

## 实验 B6：Hybrid Retrieval、RRF 与引用验证

### 实验契约

- **前置知识**：阶段 6 核心卡 6-D/E/F/G；阶段 2 核心卡 2-L。
- **环境与依赖**：Python（版本见 02-后端工程/13-版本基线与依据.md）、PostgreSQL + pgvector/FTS、reranker Adapter、pytest（按锁文件）；固定带 relevance/citation 标注的数据集。
- **启动/执行**：初始化测试索引，执行 `python -m pytest -q experiments/b6` 和 `python -m experiments.b6.evaluate --dataset <dataset-path>`。
- **预期结果**：dense/lexical 经 RRF 与 rerank 返回授权候选；claim 引用属于本次结果。索引健康且语料确无时拒答；向量检索不可用标 retrieval_failed，不记入拒答。
- **失败注入**：至少向量检索不可用、citation 指向未授权 chunk；再选 reranker 超时或支持文档删除。
- **关键指标**：Recall@K、MRR/nDCG、citation precision/recall、groundedness、拒答正确率、P95/成本。
- **验收标准**：两个故障不产生无依据答案或越权引用；指标达到仓库声明阈值，阈值写明样本和分母；支持文档删除且索引健康时对应问题必须拒答。图检索和多模态不在这个基线之前启用。

### RRF 代码

```python
from collections import defaultdict

def reciprocal_rank_fusion(
    rankings: list[list[str]],
    k: int = 60,
) -> list[tuple[str, float]]:
    scores = defaultdict(float)
    for ranking in rankings:
        for rank, document_id in enumerate(ranking, start=1):
            scores[document_id] += 1.0 / (k + rank)
    return sorted(scores.items(), key=lambda item: item[1], reverse=True)
```

### 检索流程

```python
async def retrieve(query, tenant, permissions):
    dense, lexical = await asyncio.gather(
        vector_search(query, tenant, permissions, k=30),
        full_text_search(query, tenant, permissions, k=30),
    )
    fused_ids = reciprocal_rank_fusion([
        [x.chunk_id for x in dense],
        [x.chunk_id for x in lexical],
    ])
    candidates = await load_chunks([x[0] for x in fused_ids[:40]])
    return (await rerank(query, candidates))[:6]
```

### 引用验证

- 生成输出为 `{answer, claims:[{text, citation_ids}]}`；
- citation_id 必须属于本次授权检索结果；
- 验证引用 chunk 是否包含支持性证据；
- 数值和日期使用确定性规则复核；
- 证据不足的 claim 删除或拒答；
- UI 显示文档、版本、页码和原文片段。

### 指标

- Recall@K；
- MRR/nDCG；
- rerank Top-1 命中率；
- citation precision/recall；
- groundedness；
- 拒答正确率；
- P95 和每次查询成本。

## 实验 B7：LangGraph Checkpoint、Interrupt 与幂等恢复

### 实验契约

- **前置知识**：阶段 5 核心卡 5-D/E/F；阶段 7 核心卡 7-B/F；阶段 4 核心卡 4-H。
- **环境与依赖**：Python（版本见 02-后端工程/13-版本基线与依据.md）、LangGraph/checkpointer、PostgreSQL、pytest（均按锁文件）；框架 API 以锁定版官方文档为准。
- **启动/执行**：启动持久化后执行 `python -m pytest -q experiments/b7`；下方为伪代码，仓库中需使用锁定版 `interrupt`/`Command(resume=...)`。
- **预期结果**：`AgentRun` 在审批点暂停、重启后恢复；命令 hash/版本/审批期限有效；副作用只执行一次。
- **失败注入**：至少审批前杀进程、执行成功但 checkpoint 未更新；再选并发 resume、命令篡改或 checkpoint 损坏。
- **关键指标**：恢复成功率/耗时、重复副作用数、checkpoint 大小/耗时、审批拒绝数、人工恢复数。
- **验收标准**：至少 2 个故障后状态一致、重复副作用为 0；篡改/过期审批 fail-closed；损坏 checkpoint 有可审计人工路径。

### 稳定架构原则

- Graph state 保存恢复所需的最小状态；
- 大型内容放 artifact store；
- checkpoint 不等于业务事务；
- 高风险副作用前 interrupt；
- 恢复时检查 state version、审批人、审批期限；
- 副作用工具必须通过幂等键防重。

### 伪代码

```python
def prepare_command(state):
    command = build_command(state)
    return {
        "command": command,
        "command_hash": sha256_json(command),
        "status": "waiting_approval",
    }

def approval_node(state):
    if not state.get("approval"):
        return interrupt({
            "command": state["command"],
            "command_hash": state["command_hash"],
        })
    validate_approval(
        approval=state["approval"],
        expected_hash=state["command_hash"],
        expected_version=state["version"],
    )
    return {"status": "approved"}
```

### 实验要求

- 构建“计划—准备命令—审批—执行—验证”图；
- 审批前关闭进程；
- 重启后用 thread_id 恢复；
- 并发发送两次 resume；
- 审批后替换命令，验证 hash 不匹配；
- 执行成功但 checkpoint 未更新，验证幂等防重；
- checkpoint 损坏时进入人工恢复。

### 版本说明

`interrupt`、`Command(resume=...)`、checkpointer 和持久化接口以项目锁定的 LangGraph 版本官方文档为准。

## 实验 B8：多 Agent Supervisor 与单 Agent 对照

### 实验契约

- **前置知识**：阶段 8 核心卡 8-A/B/C/D/F；阶段 3 核心卡 3-H。
- **环境与依赖**：Python（版本见 02-后端工程/13-版本基线与依据.md）、Pydantic 2、pytest、统一 `ModelPort`（按锁文件）；使用固定评测集、模型版本、随机种子与预算。
- **启动/执行**：分别执行单 Agent、多工具；Planner/Worker；Supervisor 三组实验，并运行 `python -m pytest -q experiments/b8`。
- **预期结果**：DAG 依赖正确、输出可验证、冲突可仲裁；报告展示质量收益是否抵得过延迟、费用和调试复杂度。
- **失败注入**：至少 Planner 循环依赖、Worker Schema 错误；再选结论冲突、预算耗尽或循环委派。
- **关键指标**：任务/工具成功率、延迟、token/费用、错误传播率、冲突升级率、调试时间。
- **验收标准**：至少 2 个故障有界停止；三组使用同一数据和预算；仅当预先声明的质量增益且守护指标达标才保留多 Agent。

### 代码骨架

```python
from dataclasses import dataclass

@dataclass
class Job:
    id: str
    role: str
    goal: str
    depends_on: list[str]
    max_tokens: int

async def supervise(task, planner, workers, reviewer, total_budget):
    plan = await planner.create_plan(task, total_budget)
    results = {}

    for wave in topological_waves(plan.jobs):
        wave_results = await run_with_limit([
            workers[job.role].run(
                job,
                inputs={dep: results[dep] for dep in job.depends_on},
            )
            for job in wave
        ])
        results.update(dict(zip([job.id for job in wave], wave_results)))

    review = await reviewer.verify(task, results)
    if not review.accepted:
        raise RuntimeError(review.reason)
    return synthesize(results)
```

### 对照实验

同一任务分别运行：

- 单 Agent + 多工具；
- Planner + Worker；
- Supervisor + 三个专业 Agent。

必须比较：

- 任务成功率；
- 工具准确率；
- 延迟；
- token 和费用；
- 错误传播；
- 调试时间；
- 简单任务是否被过度拆分。

### 失败注入

- Planner 生成循环依赖；
- Worker 输出不符合 Schema；
- 两个 Agent 结论冲突；
- Reviewer 与 Worker 共享错误来源；
- 子 Agent 预算耗尽；
- Supervisor 循环委派。

### 最终验收

只有多 Agent 在代表性评测上显著优于单 Agent，且收益超过成本、延迟和复杂度时，才保留多 Agent 架构。

---
