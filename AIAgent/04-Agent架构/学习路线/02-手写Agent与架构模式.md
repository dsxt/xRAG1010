# 手写 Agent 与架构模式

> 口径：2026-12-16。从原长课程迁出，顺序见 `04-Agent架构/学习路线/00-路线地图.md`。这是课程练习，不是生产口径。生产步骤以 `04-Agent架构/01-请求全流程.md` 和 `16-口径总表.md` 为准。
> 版本号以 `02-后端工程/13-版本基线与依据.md` 为准，正文里的版本只是当时写卡片时的示例。Web 练习用 FastAPI，不用 Sanic。

原阶段 4 与阶段 7。任务状态只使用 `16-口径总表.md` §1。

# 阶段 4：不依赖框架手写最小 Agent

## 核心目标

真正理解 Agent 的模型、状态、工具、规划、执行与终止机制，避免只会调用框架黑盒 API。

## 阶段 4 核心原子概念卡（十段式系统扩展）

> 本节默认 **CPython（版本见 02-后端工程/13-版本基线与依据.md） + Pydantic（版本见 02-后端工程/13-版本基线与依据.md）**。模型、队列和持久化调用均标注为伪代码；生产实现必须锁定 SDK 与协议版本。任务 4.7、4.8 已有架构和模式详解，本节引用其结构与用途，只补齐统一十段式要求和选型边界，不机械复制。

### 核心原子概念卡 4-A：Chat、Chain、Workflow、Agent 与 Agent 五组件

1. **通俗定义 + 专业定义**：Chat 是围绕消息生成回复；Chain 是固定顺序的可组合调用；Workflow 是代码定义节点、分支、状态和恢复的确定性流程；Agent 让模型在受控边界内根据观察动态选择下一动作。Agent 五组件是感知（解析输入/观察）、推理与决策、工具、记忆/状态、行动；“模型 + 循环”若没有行动和环境反馈，仍不构成完整 Agent。
2. **作用与 Agent 链路位置**：四者决定编排层的自主性。感知接输入，决策产生结构化 `ToolCommand`，工具连接环境，状态保存可恢复事实，行动执行副作用并形成 `ToolResult`。
3. **工作原理**：Chat 通常一次请求响应；Chain 的拓扑固定；Workflow 的路径由代码条件决定；Agent Loop 的下一边由模型决策与 Validator 共同决定。应优先选择最确定的结构，只在步骤确实无法预先枚举时增加自主性。
4. **适用 / 不适用场景**：FAQ 用 Chat，固定“抽取—校验—入库”用 Chain/Workflow，动态调研或排障可用 Agent。不适合 Agent 的场景包括固定审批、强事务批处理、单一 API 调用和无法容忍非确定行为的高风险写操作。
5. **最小代码 + 异常路径 + 生产改造**（Python（版本见 02-后端工程/13-版本基线与依据.md）；伪代码）：

```python
def choose_runtime(task: Task) -> Runtime:
    if task.has_fixed_steps:
        return Workflow(task.workflow_version)
    if not task.allowed_tools:
        return Chat()
    if task.risk == "high" and not task.has_human_gate:
        raise UnsafeAutonomy("高风险动态动作必须人工审批")
    return Agent(max_steps=6, budget=task.budget)
```

异常路径在缺少安全门时拒绝开放自治。生产中用 ADR 记录为什么不能用更简单结构；为每类 runtime 设置权限、SLO、评测、预算和可观测字段。
6. **优缺点**：Chat/Chain/Workflow 简单、可预测、易测试，但适应动态环境较弱；Agent 能处理未知步骤，却增加成本、延迟、循环、越权和评测复杂度。
7. **易错与排查顺序**：任务失控先核对输入分类与 runtime 配置，再看当前状态/允许动作，再查决策和工具异常链，再查模型依赖，最后用固定 `ToolResult` 最小复现；不要先增加更多 Agent。
8. **踩坑总结**：把任何调用 LLM 的系统都称为 Agent，会掩盖控制权和风险。预防规则是架构文档明确“谁选择下一步、谁执行副作用、谁判定完成”。
9. **面试题与答案要点**：**Workflow 与 Agent 的本质区别是什么？** 要点：Workflow 的控制流主要由代码预定义，Agent 由模型结合观察动态决策；前者可预测，后者适应性强；企业助手可由 Router 把固定业务送 Workflow、开放调研送受控 Agent。
10. **练习与验收**：为同一客服任务画 Chat/Chain/Workflow/Agent 四图并标五组件；实现 runtime 选择器；高风险无审批触发异常；能用任务成功率、成本和恢复复杂度证明最终选型。

### 核心原子概念卡 4-B：Tool 描述、Registry、Schema、权限、超时、幂等与审计

1. **通俗定义 + 专业定义**：Tool 是 Agent 可请求的受控能力；描述帮助模型判断何时使用，Schema 定义参数/结果合同，Registry 管理名称、版本、实现和 capability。权限决定“谁能做什么”，超时限定资源占用，幂等保证重复请求不重复产生副作用，审计记录主体、决策、参数摘要、结果与时间。
2. **作用与 Agent 链路位置**：位于“模型提出 `ToolCommand` → 服务端校验 → 执行环境 → `ToolResult`”的信任边界，是防止幻觉参数、越权和重复副作用的核心。
3. **工作原理**：Registry 只向当前主体暴露允许发现的 ToolSpec；收到调用后仍重新鉴权、解析 Schema、执行业务 Policy，使用总 deadline 和幂等键调用实现；结果标准化为成功、可重试失败、不可重试失败或待审批，并追加不可篡改审计。
4. **适用 / 不适用场景**：只读查询、计算和受限业务命令适合工具化；任意 Shell、无根目录限制的文件系统、裸数据库连接和未隔离浏览器不应直接暴露。工具描述不是权限控制，Registry 过滤也不能替代执行时鉴权。
5. **最小代码 + 异常路径 + 生产改造**（Python（版本见 02-后端工程/13-版本基线与依据.md）；Pydantic（版本见 02-后端工程/13-版本基线与依据.md）；存储为伪代码）：

```python
async def execute(call: ToolCall, ctx: Context) -> ToolResult:
    spec, fn = registry.require(call.name, version=call.version)
    if spec.side_effect and not policy.available():
        raise PolicyUnavailable("policy_unavailable")  # 写操作失败关闭；策略只有这一份
    authorize(ctx.actor, spec.permission, resource=call.arguments)
    args = spec.input_model.model_validate(call.arguments)
    claim = None
    if spec.side_effect:
        claim = await business.insert_or_get(  # 伪代码：UNIQUE(tenant_id, idempotency_key)
            ctx.tenant, call.idempotency_key, payload_hash(args))
        if claim.already_finished:
            return claim.result
    try:
        result = await asyncio.wait_for(fn(args, ctx), timeout=spec.timeout_s)
    except TimeoutError as exc:
        await audit("tool_timeout", ctx, call.redacted())
        if spec.side_effect:
            raise UnknownToolOutcome(call.name) from exc  # 写工具不套模型重试
        raise RetryableToolError(call.name) from exc
    return await save_result_and_audit_atomically(claim, result, ctx)  # 伪代码
```

生产中参数限长、返回 artifact 化、网络/文件沙箱、凭证按工具下发；写操作用审批、Outbox 或状态机协调，审计脱敏但保留请求/结果哈希。幂等的最后一道是业务表唯一约束；Redis 锁过期不能单独证明没有写成功。
6. **优缺点**：统一工具合同提升发现、校验、替换、测试和审计能力；代价是版本治理、幂等存储、沙箱和错误分类复杂，过多相似工具也会降低选择准确率。
7. **易错与排查顺序**：调用失败先查工具名/版本和原始参数，再查 Schema、主体权限与资源状态，再看 timeout/异常链和审计，再查外部服务，最后绕模型直接调用最小实现；不得把 403 重试成成功。
8. **踩坑总结**：模型重试“发送邮件”导致重复发送。预防规则是模型重试不套到写工具；每个副作用命令必须有业务幂等键，最后一道是业务表唯一约束，状态不明时先查询而非再次执行。
9. **面试题与答案要点**：**为什么隐藏工具和执行时鉴权都需要？** 要点：隐藏减少泄露和误选，但列表可能过期或被伪造；执行时按主体、资源和当前状态授权才是安全边界；Agent Registry 负责发现，Policy/执行器负责许可。
10. **练习与验收**：实现 calculator、search、send_email；覆盖重复注册、Schema 错误、无权限、超时、重复幂等键；重复邮件只发送一次；审计可关联 trace 且不包含密钥和邮件正文。

### 核心原子概念卡 4-C：结构化 Agent Loop、停止条件、重复/无进展检测与预算

1. **通俗定义 + 专业定义**：Agent Loop 是“观察—结构化决策—执行—记录新观察”的有限状态循环。停止条件包括完成、拒绝、最大步数、总 deadline、token/费用/工具预算、取消和不可恢复错误；重复检测识别相同动作，无进展检测识别状态虽变化但目标没有更接近。
2. **作用与 Agent 链路位置**：它是 Agent 编排核心，把模型的不确定决策限制在明确 Action 联合类型和资源包络内，并产出可恢复的最终状态。
3. **工作原理**：每轮从持久状态构造最小上下文，模型返回 `Final | ToolCommand | AskHuman | Abort`；Validator 校验命令，执行器返回标准 `ToolResult`；指纹集合检测同工具同参数，progress marker/未完成条件检测无进展；预算账本在调用前预留、调用后结算。
4. **适用 / 不适用场景**：适合下一步依赖上一观察、步骤不可完全预知的任务；固定 DAG、强事务写入或单次检索不应使用开放循环。重复只读查询有时因数据变化合理，应结合版本/时间而非一刀切。
5. **最小代码 + 异常路径 + 生产改造**（Python（版本见 02-后端工程/13-版本基线与依据.md）；模型和工具为伪代码）：

```python
async def run(state: RunState) -> Final:
    seen: dict[str, int] = {}
    while state.step < state.max_steps:
        state.budget.reserve_model_call()  # 不足则抛 BudgetExceeded
        decision = Decision.model_validate(await model_decide(state))  # 伪代码
        if decision.kind == "final":
            return validate_final(decision, state)
        tool_command = ToolCommand.model_validate(decision)
        fp = stable_hash(tool_command.tool, tool_command.arguments)
        seen[fp] = seen.get(fp, 0) + 1
        if seen[fp] > 1 or state.no_progress_rounds >= 2:
            raise StalledAgent(fp)
        tool_result = await tools.execute(tool_command, deadline=state.deadline)
        state = await checkpoint(state.advance(tool_command, tool_result))  # 伪代码
    raise StepLimitExceeded(state.max_steps)
```

生产中 deadline 贯穿下游，显式取消可传播；预算使用原子账本，耗尽时把 run 写成 `failed`，`reason_code=budget_exceeded`，不另造状态名。`ToolResult` 限长并引用原 artifact；失败返回 checkpoint_id 和可恢复原因，不把异常伪装成最终答案。断开一次生成只停这次模型调用。
6. **优缺点**：结构化循环可观察、可测试、能阻止自由文本误执行；缺点是状态和恢复设计更复杂，过严重复规则会阻断合法重试，过松又会形成费用黑洞。
7. **易错与排查顺序**：循环先看当前目标/未完成条件和命令序列，再看状态是否真正写入、指纹规范化与预算账本，再查工具返回及异常分类，最后固定决策器复现；不要只提高 max_steps。
8. **踩坑总结**：每步独立 30 秒超时会让 20 步任务拖到 10 分钟。预防规则是入口生成总 deadline，各下游使用剩余时间且保留清理余量。
9. **面试题与答案要点**：**最大步数之外为什么还要无进展检测和预算？** 要点：少量高成本步骤也可超支，相同动作可能在步数内造成副作用；指纹/目标差异检测更早终止；Agent 需同时约束时间、token、费用、工具和重复。
10. **练习与验收**：制造同参重复、交替两动作、状态未更新、预算不足和取消；均在规定轮数内终止；正常任务可完成；失败状态能从 checkpoint 恢复且不会重复副作用。

### 核心原子概念卡 4-D：短期状态、长期记忆、RAG 与 Checkpoint

1. **通俗定义 + 专业定义**：短期状态是当前 run 完成任务所需的消息、变量和中间结果；长期记忆是跨会话保留、与用户或实体相关的已治理事实/偏好；RAG 是从外部知识源按查询检索证据后生成；checkpoint 是某个执行时刻可恢复的状态快照。它们分别解决运行、个性化、知识接地和故障恢复，不能用一个向量库代替全部。
2. **作用与 Agent 链路位置**：短期状态贯穿循环，长期记忆在构造上下文时按权限读取，RAG 在回答前获取证据，checkpoint 在节点/副作用边界持久化以支持暂停、恢复和审计。
3. **工作原理**：状态按 run_id 和版本乐观并发；长期记忆经提取、用户同意、Schema 校验、来源与 TTL 后写入；RAG 对文档切片、索引、过滤、检索和引用；checkpoint 保存状态与游标，但外部副作用仍靠幂等键/Outbox 协调。
4. **适用 / 不适用场景**：短期状态适合进行中任务，长期记忆只保存稳定且允许保留的信息，RAG 用于大量可更新知识，checkpoint 用于长任务/HITL。不得把模型推测写成用户事实，不把 checkpoint 当业务真相库，也不把完整聊天无期限保存。
5. **最小代码 + 异常路径 + 生产改造**（Python（版本见 02-后端工程/13-版本基线与依据.md）；仓储伪代码）：

```python
def write_memory(candidate: MemoryCandidate, consent: Consent) -> Memory:
    if not consent.allows(candidate.category):
        raise MemoryWriteDenied(candidate.category)
    if candidate.source not in {"user_explicit", "verified_system"}:
        raise UnverifiedMemory(candidate.source)
    return Memory(key=candidate.key, value=candidate.value,
                  source=candidate.source, expires_at=candidate.expires_at)

state = state_repo.load(run_id, expected_version=7)  # 伪代码
state.evidence = rag.retrieve(query, acl=current_user.acl)
checkpoint_repo.save(state, idempotency_key=state.last_command_id)
```

生产中字段级加密、租户隔离、删除/导出接口、来源与 TTL；checkpoint 使用版本控制，恢复前重验权限和外部资源状态，敏感数据不进入 embedding。
6. **优缺点**：分层存储使上下文更小、可恢复且知识可更新；代价是同步、删除、过期、召回和一致性治理复杂，摘要或向量检索可能丢失关键细节。
7. **易错与排查顺序**：状态错乱先查 run/thread/user 标识和版本，再查窗口/摘要及 checkpoint 边界，再看记忆来源/ACL 与 RAG 过滤，再查存储依赖，最后用单 run 最小复现；不要把旧 checkpoint 恢复成最新业务状态。
8. **踩坑总结**：把“用户可能喜欢咖啡”写成永久偏好会持续误导。预防规则是只保存用户明确表达或已验证事实，并允许查看、更正、删除和过期。
9. **面试题与答案要点**：**长期记忆、RAG、checkpoint 有何区别？** 要点：长期记忆是跨会话个体事实，RAG 是外部知识检索流程，checkpoint 是执行恢复快照；数据生命周期和一致性不同；Agent 可同时使用但要分别授权和治理。
10. **练习与验收**：实现最近 N 轮、显式偏好记忆、带 ACL 的 RAG、节点 checkpoint；拒绝未经同意写入；删除记忆后检索不到；崩溃恢复不重复发送已完成命令。

### 核心原子概念卡 4-E：Plan-and-Execute、动态重规划、Validator 与 Reflexion

1. **通俗定义 + 专业定义**：Plan-and-Execute 先把目标拆为带依赖和验收条件的结构化任务，再逐项执行；动态重规划只依据新观察调整受影响部分；Validator 用规则、测试、Schema 或独立证据判断结果；Reflexion 根据明确失败反馈形成有限修正策略，而不是无限“再想想”。
2. **作用与 Agent 链路位置**：Planner 位于目标解析后，Executor 调工具，Validator 位于每个任务和最终输出后，Replanner/Reflexion 只在可分类失败且仍有预算时进入。
3. **工作原理**：计划建模为 Task DAG，每项含 id、依赖、输入、预期输出、验收、状态和尝试数；执行后 Validator 产生 `pass | repairable | blocked | unsafe`；仅 repairable 且有新证据时局部重规划，已验证结果保持冻结。
4. **适用 / 不适用场景**：适合长任务、可并行子任务、可暂停恢复和有外部验证的代码/SQL/调研；短任务不值得先规划。无可靠反馈、目标主观或高风险不可逆动作不适合自动 Reflexion。
5. **最小代码 + 异常路径 + 生产改造**（Python（版本见 02-后端工程/13-版本基线与依据.md）；伪代码）：

```python
async def execute_task(task: PlanTask, state: PlanState):
    require_dependencies_passed(task, state)
    output = await executor.run(task)  # 伪代码
    verdict = await validator.check(task.acceptance, output)
    if verdict.kind == "pass":
        return state.complete(task.id, output)
    if verdict.kind == "repairable" and task.attempts < 2 and verdict.new_evidence:
        return replanner.patch_subgraph(state, task.id, verdict)  # 伪代码
    if verdict.kind == "unsafe":
        raise HumanApprovalRequired(task.id)
    raise PlanBlocked(task.id, verdict.reason)
```

生产中计划/补丁版本化、限制任务数与重规划次数；Validator 优先确定性工具，反馈脱敏；并行任务隔离资源，副作用任务在重规划前核对幂等状态。
6. **优缺点**：显式计划提高进度、并行、恢复和审计能力；缺点是初始信息不足会产生错误计划，规划调用有额外成本，过细 DAG 会僵化。Reflexion 可修正可验证错误，也可能放大同源偏差。
7. **易错与排查顺序**：计划卡住先查依赖/验收和任务状态，再看 Validator 证据与尝试数，再查重规划 diff 是否误改已完成节点，再查工具，最后对单任务最小复现；不要整份计划重新生成覆盖状态。
8. **踩坑总结**：Validator 只问同一模型“你确定吗”通常得不到新证据。预防规则是使用测试、执行结果、检索证据或不同职责裁判，错误类型不变即停止。
9. **面试题与答案要点**：**何时选 ReAct，何时选 Plan-and-Execute？** 要点：短而高度动态用受控 ReAct，长且可拆依赖/并行/恢复用计划执行；两者都需结构化动作和预算；局部未知可在计划节点内使用小循环。
10. **练习与验收**：把三家产品调研建成 Task DAG；一个来源失败时只替换受影响节点；Validator 拒绝无引用结论；两次同类失败后停止；恢复后已通过节点不重复执行。

### 核心原子概念卡 4-F：经典 Agent 架构与选型

1. **通俗定义 + 专业定义**：经典架构是控制权、状态与协作方式的可复用拓扑：Tool-use 动态选少量工具；ReAct 按观察循环；Router 分流专用路径；Agentic RAG 动态选择/改写检索；Reflection 用反馈修正；Supervisor 分派多个专员；Blackboard 通过共享 artifact 协作；Event-driven 用队列和事件解耦长任务；HITL 在关键决策等待人工。详细结构见 **任务 4.7**。
2. **作用与 Agent 链路位置**：架构决定决策分布、工具边界、状态存放、通信方式、恢复策略和人工控制点，贯穿整个 Agent 运行时。
3. **工作原理**：Tool-use/ReAct 以单循环为中心；Router 先分类再进入隔离路径；Agentic RAG 把检索变成有限决策；Reflection 增加 Validator 回路；Supervisor 用层级消息协调，Blackboard 用版本化共享物协调；Event-driven 以至少一次事件和状态机推进；HITL 将 proposed action 持久化后中断并恢复。
4. **适用 / 不适用场景**：少工具短任务选 Tool-use，动态依赖选 ReAct，多意图选 Router，知识证据不足才升级 Agentic RAG，可验证产物选 Reflection，专长/权限确需隔离才选 Supervisor/Blackboard，长任务选 Event-driven，真实副作用选 HITL。固定流程优先 Workflow；没有评测证据不升级多 Agent。
5. **最小代码 + 异常路径 + 生产改造**（Python（版本见 02-后端工程/13-版本基线与依据.md）；架构选择伪代码）：

```python
def select_architecture(t: TaskProfile) -> str:
    if t.fixed_flow:
        return "workflow"
    if t.has_irreversible_action:
        return "hitl"
    if t.long_running:
        return "event_driven"
    if t.primary_need == "knowledge" and t.single_retrieval_failed_in_eval:
        return "agentic_rag"
    if t.distinct_domains and t.single_agent_failed_in_eval:
        return "supervisor" if t.central_control else "blackboard"
    if t.multiple_intents:
        return "router"
    return "react" if t.next_step_depends_on_observation else "tool_use"

if select_architecture(profile) == "supervisor" and not profile.permission_isolation:
    raise ArchitectureRejected("多 Agent 缺少独立权限边界")
```

生产改造补齐各架构的 SLO、预算、追踪、状态恢复、权限和评测；Event-driven 使用 DLQ/幂等消费者，HITL 审批过期并在执行前重新鉴权。
6. **优缺点**：架构模板加速沟通和复用；缺点是名称容易掩盖实现差异。自主检索/反思/多 Agent 增强复杂任务能力，也会增加跳数、共享偏差、延迟与故障面。
7. **易错与排查顺序**：效果差先看任务分类和实际拓扑，再看状态/消息交接与权限，再查每跳 trace、事件和异常，再查模型/队列依赖，最后用单 Agent/固定 Workflow 作对照；不要只增加角色。
8. **踩坑总结**：Supervisor 给所有子 Agent 全部工具会把“分工”变成共享越权。预防规则是每个角色独立最小权限、上下文和预算，Supervisor 只下发必要 artifact 引用。
9. **面试题与答案要点**：**何时从单 Agent 升级多 Agent？** 要点：领域、权限或上下文确需隔离，任务可并行，且单 Agent 在固定评测上失败；Supervisor/Blackboard 各有中心瓶颈或冲突治理成本；升级须证明成功率收益覆盖成本。
10. **练习与验收**：按 任务 4.7 同题实现 Tool-use、ReAct、Plan-and-Execute、Supervisor；另为副作用加入 HITL、为长任务加入事件恢复；比较成功率、P95、费用、循环和恢复难度，选择满足目标的最简单架构。

### 核心原子概念卡 4-G：Agent 结构与行为模式——Adapter、Strategy、Factory、Registry、Command、State、Middleware、Observer、Decorator

1. **通俗定义 + 专业定义**：Adapter 统一异构接口，Strategy 可替换算法，Factory 集中构造，Registry 管理命名实例/规格，Command 把动作封装为数据，State 把合法转换显式化，Middleware 组成有序处理链，Observer 发布事件给订阅者，Decorator 在对象外叠加超时/审计等能力。详细 Agent 用法见 **任务 4.8 模式 1—9**。
2. **作用与 Agent 链路位置**：Adapter/Decorator 包围模型和工具，Strategy/Factory/Registry 位于选择与装配，Command/State 位于执行和恢复，Middleware 贯穿请求守卫，Observer 连接进度、指标与审计消费者。
3. **工作原理**：依赖稳定 Protocol 而非供应商类型；Factory 根据配置注入 Strategy 和装饰后的 Adapter；Registry 返回 ToolSpec；action 转成 Command 并驱动 State 转换；Middleware 按鉴权—校验—执行—输出顺序短路；核心发布领域事件，Observer 异步处理。
4. **适用 / 不适用场景**：存在第二个供应商/策略、真实替换测试或横切关注点时使用；只有一个简单实现且无变化压力时不必预建抽象。Observer 不适合保证关键审计，内存事件也不能替代可靠 Outbox。
5. **最小代码 + 异常路径 + 生产改造**（Python（版本见 02-后端工程/13-版本基线与依据.md）；Protocol；可运行骨架）：

```python
from typing import Protocol

class ToolPort(Protocol):
    async def execute(self, command: "Command") -> "Result": ...

class TimeoutDecorator:
    def __init__(self, inner: ToolPort, seconds: float):
        self.inner, self.seconds = inner, seconds

    async def execute(self, command):
        try:
            return await asyncio.wait_for(self.inner.execute(command), self.seconds)
        except TimeoutError as exc:
            raise RetryableToolError(command.name) from exc

tool = AuditDecorator(TimeoutDecorator(registry.require("search"), 5.0))
```

生产中明确装饰顺序、统一错误/usage/capability；Factory 校验配置，Registry 禁止重复版本，State 拒绝非法转换，Middleware 不吞异常，关键 Observer 事件经 Outbox。
6. **优缺点**：这些模式隔离变化、提升测试替换和横切治理；缺点是类/间接层增多、调用栈变深，错误组合会造成双重重试、重复审计或状态分散。
7. **易错与排查顺序**：行为异常先核对实际 Factory 配置与 Registry 版本，再看 State/Command 和装饰顺序，再查 middleware trace/事件订阅异常，再查底层 Adapter，最后替换为 Fake 最小复现。
8. **踩坑总结**：在 Adapter、Decorator 和调用方各自重试会形成指数重试风暴。预防规则是仅一个策略层拥有重试决策，底层只分类异常并上报 attempt。
9. **面试题与答案要点**：**Adapter、Strategy、Decorator 如何区分？** 要点：Adapter 转换接口，Strategy 替换决策算法，Decorator 保持接口并叠加行为；三者可组合；Agent 中分别用于供应商统一、模型路由、超时审计。
10. **练习与验收**：实现两个模型 Adapter、两种路由 Strategy、测试 Factory/Fake、版本 Registry、邮件 Command/State、鉴权 Middleware、进度 Observer、超时 Decorator；覆盖重复注册、非法状态、超时和订阅者失败且核心执行不被拖垮。

### 核心原子概念卡 4-H：Agent 持久化与可靠性模式——Repository/UoW、Saga、Circuit Breaker、Bulkhead、Outbox 与 Policy

1. **通俗定义 + 专业定义**：Repository 隔离领域对象持久化，Unit of Work（UoW）协调多个仓储的一次本地事务；Saga 用一组本地事务与补偿管理跨系统副作用；Circuit Breaker 在依赖持续失败时快速失败并探测恢复；Bulkhead 隔离资源池；Outbox 在同一事务保存业务状态和待发事件；Policy 把权限/风险规则做成可组合、可测试的代码。详细用途见 **任务 4.8 模式 10—15、18**。
2. **作用与 Agent 链路位置**：Repository/UoW 负责 run、command、memory、checkpoint；Policy 在执行前裁决；Saga 协调多工具写操作；Breaker/Bulkhead 保护外部依赖与租户；Outbox 可靠传播状态/审计事件。
3. **工作原理**：UoW 提交领域状态与 outbox，relay 至少一次发布，消费者按 event_id 幂等；Saga 持久化每步及反向补偿；Breaker 在 Closed/Open/Half-open 转换，Bulkhead 以独立队列/Semaphore 限流；Policy 对 actor、resource、action、context 给出 allow/deny/approval。
4. **适用 / 不适用场景**：本地多表一致性用 UoW，跨邮件/支付/存储用 Saga，故障依赖用 Breaker，资源争用用 Bulkhead，数据库状态驱动事件用 Outbox。单表简单写不必套完整 UoW；不可逆动作无法靠“补偿”真正回滚，应延后并审批。
5. **最小代码 + 异常路径 + 生产改造**（Python（版本见 02-后端工程/13-版本基线与依据.md）；仓储与消息总线伪代码）：

```python
async def approve_and_enqueue(cmd: Command, actor: Actor):
    decision = policy.evaluate(actor, cmd)
    if decision == "deny":
        raise PermissionDenied(cmd.name)
    if decision == "approval":
        raise HumanApprovalRequired(cmd.id)
    async with uow_factory() as uow:  # 伪代码：单数据库事务
        uow.commands.add(cmd)
        uow.outbox.add(Event(id=cmd.id, type="command.ready"))
        await uow.commit()

async def consume(event: Event):
    if await inbox.seen(event.id):
        return
    async with bulkhead.for_tool(event.tool):
        await breaker.call(execute_idempotently, event)
    await inbox.mark_seen(event.id)
```

生产中 relay 重试/DLQ、补偿告警、breaker 指标与半开探测、租户级舱壁和原子 inbox；Policy 版本进入审计，禁止模型修改策略结论。
6. **优缺点**：这些模式提高一致性、隔离、恢复和可审计性；代价是最终一致、重复消息、补偿失败和运维状态增多。Breaker 可能延迟恢复，Bulkhead 会降低资源利用率，Outbox 需要清理和顺序策略。
7. **易错与排查顺序**：状态不一致先查业务行、UoW 提交和 outbox，再看 relay/inbox、幂等键与 Saga 步骤，再查 breaker/bulkhead 状态和外部依赖，最后单事件重放；不能手工重复执行副作用来“修复”。
8. **踩坑总结**：数据库事务成功、消息发布失败会让下游永远不知道。预防规则是业务状态和 Outbox 同事务提交，消费者按 event_id 去重，并监控未发布事件年龄。
9. **面试题与答案要点**：**为什么数据库事务不能覆盖模型、邮件或支付 API？** 要点：外部系统不参与本地 ACID；应以幂等、Outbox、Saga 和补偿获得可恢复的最终一致；高风险不可逆步骤加入 Policy/HITL。
10. **练习与验收**：实现 run + outbox 原子写、重复事件去重、邮件 Saga 补偿、供应商超时熔断、租户 Bulkhead、Policy 审批；模拟 relay 崩溃后最终发布一次业务效果；补偿失败可见且进入人工队列。

## 任务 4.1：Agent 定义与五大组件

### 学习知识点

- 普通聊天、工作流、Agent 的区别；
- 感知、推理/决策、工具、记忆、行动；
- Agent loop：观察—决策—执行—再观察；
- 自主性越高，成本和风险越高；
- 确定性流程优先于开放式自主循环。

### 代码练习

- 绘制聊天机器人、RAG、工作流、Agent 四种架构；
- 为“查天气后建议出行”标注每个组件；
- 写 ADR 说明哪些节点应该由代码控制，哪些交给模型。

## 任务 4.2：工具注册与执行器

### 学习知识点

- 工具名称、描述、参数 Schema、返回 Schema；
- 注册表、权限、超时、幂等、审计；
- 工具结果标准化；
- 本地函数、HTTP API、数据库工具；
- 命令执行和文件系统工具的安全边界。

### 代码练习

```python
from collections.abc import Awaitable, Callable
from pydantic import BaseModel

class ToolSpec(BaseModel):
    name: str
    description: str
    input_schema: dict

class ToolRegistry:
    def __init__(self) -> None:
        self._tools: dict[str, Callable[..., Awaitable[dict]]] = {}

    def register(self, name: str, fn: Callable[..., Awaitable[dict]]) -> None:
        if name in self._tools:
            raise ValueError(f"duplicate tool: {name}")
        self._tools[name] = fn
```

- 增加参数校验、权限检查、超时和统一 ToolResult；
- 实现 calculator、search、weather 三个工具；
- 高风险工具增加 dry-run 和人工确认。

## 任务 4.3：Agent Loop 与停止条件

### 学习知识点

- ReAct 的 Thought/`ToolCommand`/`ToolResult` 思路；
- 使用结构化决策代替解析自由文本；
- 最大步数、总超时、token 预算、费用预算；
- 重复工具检测、无进展检测；
- 最终回答与中间状态。

### 代码练习

```python
for step in range(max_steps):
    decision = await model.decide(state)
    if decision.kind == "final":
        return decision.answer
    result = await tools.execute(decision.tool, decision.arguments)
    state.add_observation(result)
raise StepLimitExceeded(max_steps)
```

继续加入：

- deadline 而非每一步独立无限累积超时；
- 同参数工具连续调用拦截；
- 总 token/费用预算；
- 每一步 trace；
- 最终失败返回可恢复状态。

## 任务 4.4：短期状态与长期记忆

### 学习知识点

- 当前运行状态、会话历史、用户长期记忆；
- Buffer、Window、Summary、向量记忆；
- 事实、偏好、任务状态不能混为一体；
- 写入策略、读取策略、过期与删除；
- 用户隐私和“被遗忘权”。

### 代码练习

- 实现最近 N 轮窗口；
- 超预算时总结旧消息，并保留关键事实引用；
- 只有经过 Schema 校验且用户允许的偏好才能写长期记忆；
- 实现查询、修改、删除记忆接口。

## 任务 4.5：计划、执行与复盘

### 学习知识点

- Plan-and-Execute；
- 计划是可修改状态，不是一次性长文本；
- 子任务依赖、优先级和完成条件；
- 执行结果验证；
- Reflexion 应基于外部反馈，而不是无限自言自语。

### 代码练习

- 将“收集三家产品并比较”拆成结构化任务；
- 每个任务有 id、依赖、输入、状态、验收；
- 工具失败后只重规划受影响部分；
- 无新证据时禁止重复反思。

## 任务 4.6：最简可用 Agent 项目

### 项目要求

构建“调研与计算助手”：

- 多轮会话；
- 搜索、计算器和本地笔记工具；
- Pydantic 工具参数；
- 最大 8 步、总超时和费用预算；
- 工具异常自动恢复一次；
- 每一步可追踪；
- 至少 30 条评测任务；
- 危险操作必须确认。

## 任务 4.7：AI Agent 经典架构

### 架构 1：Tool-Using Agent（模型 + 工具）

#### 结构

```text
User → LLM → ToolCommand → Tool Executor → ToolResult → LLM → Answer
```

#### 适用场景

- 查询天气、搜索、计算；
- 工具数量少；
- 任务步骤短；
- 不需要长期运行和复杂恢复。

#### 优点与风险

- 优点：实现简单，交互自然；
- 风险：工具选择错误、重复调用、循环；
- 生产要求：结构化参数、最大步数、工具权限、超时和审计。

### 架构 2：ReAct Agent

#### 结构

```text
ToolResult → Decide ToolCommand → Execute → New ToolResult → ... → Final
```

#### 适用场景

- 下一步依赖上一工具的返回；
- 无法预先确定全部步骤；
- 调研、排障、动态查询。

#### 不适用场景

- 固定审批流程；
- 强事务写操作；
- 可以用确定性工作流完成的任务。

#### 核心控制

- Action 使用 Schema，不解析自由文本；
- 最大步数、deadline、token/费用预算；
- 重复动作与无进展检测；
- 每次 `ToolResult` 限制长度并保留原始 artifact 引用。

### 架构 3：Plan-and-Execute

#### 结构

```text
User → Planner → Task DAG → Executor → Validator → Replanner/Final
```

#### 适用场景

- 长任务；
- 多步骤依赖；
- 可并行子任务；
- 需要进度、暂停和恢复。

#### 风险

- 初始计划基于信息不足；
- 计划过细导致调用成本高；
- 计划过粗导致执行器仍需临时猜测；
- 重规划可能推翻已验证结果。

#### 生产要求

- 计划结构化；
- 每个任务有输入、输出、依赖和验收条件；
- 支持局部重规划；
- 任务结果可缓存、可幂等恢复。

### 架构 4：Router / Intent-Based Agent

#### 结构

```text
User → Guardrail → Router
                    ├── FAQ/RAG
                    ├── Data Agent
                    ├── Workflow Agent
                    └── Human Support
```

#### 适用场景

- 企业助手同时处理多类需求；
- 不同任务需要不同模型、工具和权限；
- 希望简单问题走低成本路径。

#### 核心设计

- 路由使用结构化分类和置信度；
- 低置信度进入澄清或人工；
- 每条路径独立设置 SLO、预算和权限；
- 不让 Router 直接继承所有工具权限。

### 架构 5：Agentic RAG

#### 结构

```text
Question
  → Query Analyzer
  → Retriever Selection
  → Retrieve / Rewrite / Retry
  → Rerank
  → Evidence Validator
  → Grounded Answer
```

#### 与普通 RAG 的区别

- 普通 RAG 执行固定的一次检索和生成；
- Agentic RAG 根据问题选择数据源、改写查询、判断证据是否足够；
- 自主检索提高复杂问题能力，也增加成本和不可控性。

#### 生产要求

- 限制检索轮数；
- 权限过滤不能交给 Agent；
- 每轮保留 query、文档和评分；
- 索引健康且语料确无时拒答；空召回先分类，不等于拒答；
- 检索策略必须通过离线评测验证。

### 架构 6：Reflection / Critic 架构

#### 结构

```text
Generator → Candidate → Validator/Critic
              ▲               │
              └── Feedback ───┘
```

#### 适用场景

- 代码、SQL、数学等可自动验证内容；
- 有明确规则、测试或独立证据；
- 错误可被反馈为具体修复建议。

#### 风险

- Generator 与 Critic 使用同一模型和上下文，可能共享偏差；
- 没有外部证据时只是在重复改写；
- 无限反思造成高成本和延迟。

#### 控制

- 优先确定性 Validator；
- Critic 使用独立证据；
- 限制修正次数；
- 错误类型没有变化时停止；
- 超限进入人工。

### 架构 7：Supervisor / Hierarchical Multi-Agent

#### 结构

```text
Supervisor
  ├── Research Agent
  ├── Data Agent
  ├── Writing Agent
  └── Review Agent
```

#### 适用场景

- 子领域差异明显；
- 子任务可以并行；
- 每个角色需要独立上下文和权限；
- 单 Agent 工具过多、上下文混乱且已有实验数据证明。

#### 风险

- Supervisor 成为瓶颈；
- Agent 之间信息失真；
- 成本和延迟成倍增加；
- 共享权限导致越权。

### 架构 8：Blackboard（共享工作区）架构

#### 结构

```text
Shared Blackboard / Artifact Store
   ↑          ↑           ↑
Planner   Specialist   Reviewer
```

#### 适用场景

- 多 Agent 围绕同一个复杂 artifact 协作；
- 文档、代码、调查证据需要增量沉淀；
- 消息互传会导致上下文重复。

#### 生产要求

- artifact 有版本和锁；
- 每次修改记录作者、来源和差异；
- Agent 只读取完成当前任务所需部分；
- 冲突由规则或人工解决。

### 架构 9：Event-Driven / Queue-Based Agent

#### 结构

```text
API → Command Queue → Worker/Agent → Event Bus → Downstream/Notification
```

#### 适用场景

- 长时间运行任务；
- 高峰削峰；
- 需要重试、暂停、恢复；
- 文档摄取、批量评测、异步报告生成。

#### 生产要求

- message_id 和幂等消费者；
- at-least-once 下处理重复消息；
- retry queue 与 Dead Letter Queue；
- 任务状态机；
- 取消、TTL、优先级和人工重放。

### 架构 10：Human-in-the-Loop Agent

#### 结构

```text
Agent → Proposed Action → Policy Check → Human Approval → Execute
```

#### 适用场景

- 发送邮件、付款、删除、发布、生产变更；
- 低置信度决策；
- 安全或合规要求人工负责。

#### 核心设计

- 审批显示实际参数、影响范围和证据；
- 批准前重新校验权限和资源状态；
- 审批有过期时间；
- 审批者可修改、拒绝和要求补充信息；
- 执行使用幂等键并保留审计。

### 经典架构选型决策

按以下顺序判断：

1. **流程完全固定吗？** 是：使用普通工作流，不使用开放式 Agent。
2. **只需要在少量工具中动态选择吗？** 是：Tool-Using Agent。
3. **下一步必须依赖上一观察吗？** 是：受控 ReAct。
4. **任务长且可以预先拆解吗？** 是：Plan-and-Execute。
5. **存在多个业务意图吗？** 是：Router 分流到专用工作流。
6. **问题核心是知识检索吗？** 是：先普通 RAG，确有收益再上 Agentic RAG。
7. **结果可以自动验证吗？** 是：Generator + Validator/Reflection。
8. **任务需要长时间异步执行吗？** 是：Event-Driven。
9. **单 Agent 经评测确认能力不足吗？** 是：再考虑 Supervisor 或 Blackboard 多 Agent。
10. **动作有真实副作用吗？** 是：加入 Human-in-the-loop。

### 架构对比实操

选择同一“竞品调研并生成报告”任务，分别实现：

1. 单次模型调用；
2. Tool-Using/ReAct；
3. Plan-and-Execute；
4. Supervisor 多 Agent。

记录：

- 任务成功率；
- 平均步骤；
- 工具调用正确率；
- P95 延迟；
- token 和费用；
- 无效循环次数；
- 失败后的恢复难度；
- 代码与运维复杂度。

最终必须基于数据选择最简单且满足目标的架构。

## 任务 4.8：AI Agent 常用设计模式

### 模式 1：Adapter（适配器）

#### Agent 中的用途

- 统一 OpenAI、通义、豆包、本地模型接口；
- 统一不同搜索、向量库和工具返回格式；
- 将框架对象隔离在基础设施层。

```python
from typing import Protocol

class ModelPort(Protocol):
    async def generate(self, request: "ModelRequest") -> "ModelResponse": ...

class OpenAIAdapter:
    async def generate(self, request):
        # 转换统一请求 → 供应商请求
        # 转换供应商响应 → 统一响应
        ...
```

#### 避坑

- 不只统一方法名，还要统一错误、usage、finish reason 和流式事件；
- 供应商特有能力通过 capability 描述，不能伪装成完全相同。

### 模式 2：Strategy（策略）

#### Agent 中的用途

- 模型路由策略；
- 检索策略；
- 规划策略；
- 重试和降级策略；
- 记忆压缩策略。

#### 练习

- 实现 `CheapModelStrategy`、`QualityFirstStrategy`；
- 根据任务风险、预算和上下文长度选择；
- 策略选择结果写入 trace；
- 用评测证明策略优于固定模型。

### 模式 3：Factory（工厂）

#### Agent 中的用途

- 根据配置创建 Model、Retriever、Memory；
- 测试环境创建 Fake；
- 生产环境创建带监控和安全包装的实例。

#### 避坑

- 不把 Factory 写成包含全部业务逻辑的巨大 `if/elif`；
- Factory 负责构造，不负责运行 Agent。

### 模式 4：Registry（注册表）

#### Agent 中的用途

- 工具注册与发现；
- 根据用户权限返回可见工具；
- 防止工具名称冲突；
- 支持插件式扩展。

#### 关键约束

- 注册时验证名称、Schema 和版本；
- 调用时重新鉴权；
- 工具列表不能泄露用户无权知道的能力；
- 动态插件必须经过签名/允许列表审查。

### 模式 5：Command（命令）

#### Agent 中的用途

将一次工具调用封装成对象：

```text
ToolCommand
├─ command_id
├─ tool_name
├─ arguments
├─ actor
├─ idempotency_key
└─ deadline
```

带来的能力：

- 入队；
- 审批；
- 审计；
- 重试；
- 撤销或补偿；
- 幂等。

#### 练习

- 将“发送邮件”建模为 Command；
- 执行前生成预览；
- 批准后才执行；
- 重复 command_id 不重复发送。

### 模式 6：State（状态）

#### Agent 中的用途

- run 使用 `queued`、`running`、`waiting_approval`、`waiting_tool`、`succeeded`、`failed`、`cancelled`、`timed_out`、`handed_off`；预算耗尽是 `failed` + `budget_exceeded`；
- 工具调用状态；
- 文档摄取状态；
- 长任务恢复。

#### 关键要求

- 明确定义允许的状态转换；
- 非法转换拒绝；
- 状态与副作用在事务边界内协调；
- 状态变化产生事件。

### 模式 7：Chain of Responsibility / Middleware

#### Agent 中的用途

请求依次经过：

```text
Authentication
→ Authorization
→ Rate Limit
→ Input Validation
→ Prompt Injection Check
→ Model/Tool Execution
→ Output Validation
→ Audit
```

#### 优点

- 横切逻辑解耦；
- 每个处理器可独立测试；
- 可按任务风险组合不同链。

#### 避坑

- 顺序错误会导致未鉴权请求消耗模型；
- 中间件不能静默吞异常；
- trace 上应能看到哪个 Guardrail 拒绝。

### 模式 8：Observer / Event Bus

#### Agent 中的用途

- token 流；
- 节点进度；
- tracing；
- metrics；
- 审计；
- UI 通知。

#### 关键原则

- 业务核心发布领域事件，不直接依赖 UI；
- 观测消费者失败不能拖垮核心执行；
- 审计类事件需要可靠持久化，不能只用内存通知。

### 模式 9：Decorator

#### Agent 中的用途

为模型或工具增加：

- timeout；
- retry；
- tracing；
- caching；
- rate limiting；
- permission check；
- redaction。

```python
tool = AuditedTool(
    PermissionCheckedTool(
        TimeoutTool(
            raw_tool,
            seconds=10,
        )
    )
)
```

#### 避坑

- 装饰顺序影响语义；
- 写工具不能随意加自动 retry；
- cache 必须包含权限和版本维度。

### 模式 10：Repository

#### Agent 中的用途

- 隔离 Conversation、Run、Memory、Checkpoint 的持久化；
- 业务层不直接依赖 SQLAlchemy；
- 测试可替换为 InMemory Repository。

#### 练习

- 定义 `RunRepository` Protocol；
- 实现 PostgreSQL 与 InMemory 两版；
- 测试业务服务不感知 ORM；
- 明确 repository 方法的事务语义。

### 模式 11：Unit of Work

#### Agent 中的用途

协调一次业务操作中的多个 Repository：

- 创建 Agent run；
- 写用户消息；
- 保存初始状态；
- 写 outbox event。

要么全部成功，要么全部回滚。

#### 避坑

- 数据库事务无法直接覆盖外部模型、邮件、支付；
- 跨系统一致性使用 Outbox、Saga 或幂等，而不是假装拥有分布式事务。

### 模式 12：Saga / Compensating Transaction

#### Agent 中的用途

多步骤副作用：

```text
创建草稿 → 上传附件 → 发送通知 → 发布
```

中途失败时执行明确补偿：

```text
撤回通知 → 删除附件 → 删除草稿
```

#### 关键原则

- 每一步有幂等键；
- 补偿本身也可能失败；
- 保存执行与补偿状态；
- 不可逆操作必须推迟并审批。

### 模式 13：Circuit Breaker

#### Agent 中的用途

模型或工具持续失败时：

- Closed：正常请求；
- Open：快速失败或走降级；
- Half-Open：少量探测恢复。

#### 练习

- 模型 10 次请求中 6 次超时触发熔断；
- Open 状态简单任务走备用模型；
- Half-Open 只允许少量探测；
- 观察重试风暴是否消失。

### 模式 14：Bulkhead（舱壁隔离）

#### Agent 中的用途

- 不同租户独立并发额度；
- 高成本任务与普通聊天分开线程池/队列；
- 文档解析与在线请求分开 Worker；
- 某工具故障不耗尽全部连接。

#### 练习

- PDF 解析压满 CPU 时，普通聊天仍能响应；
- 大租户耗尽自身额度但不影响其他租户；
- 为模型、搜索、数据库配置独立 Semaphore。

### 模式 15：Outbox + Idempotent Consumer

#### Agent 中的用途

数据库状态与事件发布一致：

1. 同一事务写业务数据和 outbox；
2. 后台发布 outbox；
3. 消费端按 event_id 去重；
4. 发布成功后标记。

适合：

- Agent run 状态变更通知；
- 异步评测；
- 审计事件；
- 工作流后续任务。

### 模式 16：CQRS（谨慎使用）

#### Agent 中的用途

- 读取知识、查询状态与执行写操作分离；
- 只读工具可以自动调用；
- 命令类工具进入审批、幂等和审计链；
- 查询模型可为 UI 优化。

#### 使用边界

系统较小时无需完整 CQRS 框架，只需先把 Query Tool 与 Command Tool 权限明确分开。

### 模式 17：Blackboard

#### Agent 中的用途

多个专业 Agent 通过共享 artifact 协作，而不是反复互发完整对话。

#### 关键约束

- artifact 版本化；
- 写入采用乐观锁或明确合并规则；
- 每条结论带来源；
- reviewer 只接受有 provenance 的内容。

### 模式 18：Policy / Specification

#### Agent 中的用途

把业务规则从 Prompt 中提取成可组合、可测试规则：

- 用户能否调用某工具；
- 某订单是否允许自动执行；
- 某文档能否进入外部模型；
- 某结果是否必须人工审批。

#### 练习

- 实现 `CanExecuteTool`、`RequiresApproval`；
- 使用规则组合；
- 为每条策略编写边界测试；
- 模型只能提出动作，策略对象决定是否允许。

### 设计模式组合案例：安全工具执行管线

```text
Router Strategy
  → Tool Registry
  → Command
  → Policy/Specification
  → Chain of Responsibility
  → Decorator(timeout/tracing)
  → Circuit Breaker
  → Tool Adapter
  → Observer/Event Bus
  → Repository + Audit
```

这不是要求一次性使用所有模式。选择原则是：模式必须解决已存在、可说明的问题；如果只增加抽象层而没有测试、替换或可靠性收益，就不应引入。

### 设计模式综合练习

实现“企业邮件 Agent”：

- Adapter 支持两个模型供应商；
- Strategy 根据任务选择模型；
- Registry 管理搜索、联系人、邮件工具；
- Command 封装发送邮件；
- Policy 判断是否允许发送；
- State 管理 draft/waiting_approval/sent/failed；
- Repository 保存草稿和 run；
- Observer 推送 UI 进度；
- Decorator 增加超时和 tracing；
- Circuit Breaker 保护模型供应商；
- Outbox 发布邮件已发送事件；
- 幂等键防止重复发送；
- Saga 处理附件上传成功但邮件发送失败。

### 阶段验收标准

- 不借助 Agent 框架完成完整工具调用循环；
- 能解释每条状态如何进入下一轮模型上下文；
- 死循环、重复调用、超时、参数错误均有处理；
- 工具执行受服务端权限控制；
- 评测集通过率达到自定基线，并记录失败分类；
- 能根据任务特征选择经典架构，并用指标证明选型；
- 能在实际代码中正确使用 Adapter、Strategy、Command、State、Repository；
- 能解释 Circuit Breaker、Bulkhead、Saga、Outbox 如何提高 Agent 可靠性；
- 不为展示模式而增加无效抽象。

### 本阶段避坑点

- 不把无限循环称为“自主”；
- 不把所有历史消息原样塞入上下文；
- 不让模型绕过权限直接调用底层函数；
- 不在没有新证据时无限 Reflexion；
- 不将模型自由文本用脆弱正则解析成关键动作；
- 不把多 Agent 当默认经典架构；
- 不在没有副作用和一致性需求时滥用 Saga/CQRS；
- 不把设计模式名称写进代码，却没有对应测试和替换场景。

---

# 阶段 7：高级规划、记忆、工具与自主纠错

## 核心目标

在可控边界内提升 Agent 处理复杂任务的能力，掌握规划策略、记忆治理、多工具联动、结果校验和有限反思。

## 阶段 7 核心原子概念卡（十段式系统扩展）

> 本节默认 **CPython（版本见 02-后端工程/13-版本基线与依据.md） + Pydantic（版本见 02-后端工程/13-版本基线与依据.md）**；异步编排只依赖标准库，模型、队列、数据库和对象存储均为“锁定版本”的端口式伪代码。模型不得输出或保存私有思维链；系统只持久化结构化计划、动作、证据、验证结果和可审计摘要。涉及写操作时，重试、补偿和恢复都必须由代码控制，不能交给 Prompt 猜测。

### 核心原子概念卡 7-A：ReAct、CoT、ToT 与 Plan-and-Execute 选择

1. **通俗定义 + 专业定义**：ReAct 是“看一步、做一步”，交替产生可审计动作与观察；CoT 是模型内部逐步推理能力，不应要求暴露私有思维过程，可用简短 rationale/结构化中间结论替代；ToT 把候选思路形成有界搜索树并评分；Plan-and-Execute 先生成显式计划，再由执行器逐项完成。四者是控制策略，不等于模型智力等级。
2. **作用与 Agent 链路位置**：它们位于校验后的编排/推理层。路由器按任务可分解性、工具反馈频率、搜索空间、风险、延迟和预算选择策略；权限、终止条件和验证器始终在策略外由代码强制。
3. **工作原理**：ReAct 循环为 `state → ToolCommand → policy → tool → ToolResult`；Plan-and-Execute 将 planning 与 execution 分离并在失败时局部修订；ToT 使用宽度、深度、评分器和预算进行 beam/best-first 搜索；简单 CoT 类任务只请求答案、关键依据和置信边界，不记录隐藏 token。
4. **适用 / 不适用场景**：未知信息需边查边改适合 ReAct；依赖清晰的研究/迁移任务适合 Plan-and-Execute；组合谜题且分支可验证可小规模 ToT；分类、抽取、精确计算优先规则、检索或代码。支付、授权等高风险动作不应由自由推理直接决定，简单任务不应上 ToT。
5. **最小代码 + 异常路径 + 生产改造**（Python（版本见 02-后端工程/13-版本基线与依据.md）；依赖：标准库；路由可运行，模型执行为伪代码）：

```python
from dataclasses import dataclass
from enum import StrEnum

class Strategy(StrEnum):
    DIRECT = "direct"
    REACT = "react"
    TREE = "tree"
    PLAN_EXECUTE = "plan_execute"

@dataclass(frozen=True)
class TaskProfile:
    steps: int
    needs_live_observation: bool
    branches_are_verifiable: bool
    high_risk: bool

def choose(p: TaskProfile) -> Strategy:
    if p.high_risk:
        return Strategy.PLAN_EXECUTE  # 仍需 Policy 与人工审批
    if p.branches_are_verifiable and p.steps >= 4:
        return Strategy.TREE
    if p.needs_live_observation:
        return Strategy.REACT
    return Strategy.PLAN_EXECUTE if p.steps >= 3 else Strategy.DIRECT

def run_bounded(task, profile):
    strategy = choose(profile)
    return orchestrator.run(  # 伪代码
        task, strategy=strategy, max_steps=12, max_branches=3,
        deadline_s=20, persist_private_reasoning=False
    )
```

超步数、无新观察、评分并列或 deadline 到期必须返回结构化 `incomplete`，不能假装成功。生产中记录策略、公开计划、证据、调用数、token、P95 和成功率，以离线路由实验替代“永远选最强策略”。
6. **优缺点**：ReAct 适应反馈但容易循环且调用多；Plan-and-Execute 可审计、易并行但初始计划可能过时；ToT 能探索局部最优之外的候选，但成本随分支爆炸且评分器会偏；直接/简短推理最快，却不适合长依赖任务。
7. **易错与排查顺序**：循环或成本突增先查任务画像/路由配置，再看 step/branch/deadline 状态，再看动作—观察 trace 和无进展计数，再查模型/工具依赖，最后用固定 Fake Model 复现；不要通过索取完整思维链调试。
8. **踩坑总结**：把“请一步步思考”当成可靠性机制，既不可验证又可能泄露敏感上下文。预防规则是要求结构化计划、证据 ID、动作结果与验收结论，把真正正确性放在外部验证器。
9. **面试题与答案要点**：**四种策略如何选？** 要点：先定义控制流；按反馈频率、可分解性、可验证分支、风险和预算取舍；权限/停止条件外置；例如实时排障用有界 ReAct，固定报告用 Plan-and-Execute，简单抽取直接结构化调用。
10. **练习与验收**：同一旅行规划集实现四个路由分支；覆盖正常、工具超时、无进展和预算耗尽；报告成功率、平均步骤、token、P95；ToT 宽深受限，日志不含私有推理，能口述每个策略的反例。

### 核心原子概念卡 7-B：结构化 Task DAG、依赖、关键路径、局部重规划与取消

1. **通俗定义 + 专业定义**：Task DAG 是“有先后约束、但没有回头环的任务图”；节点包含输入、输出、状态和验收合同，边表达依赖。关键路径是决定最短总工期的最长依赖链；局部重规划只替换失败节点及其未完成后继；取消传播把父任务停止信号传到尚未提交副作用的子任务。
2. **作用与 Agent 链路位置**：它把自然语言目标变成编排层可验证状态，使并行、恢复、版本 diff、进度和失败范围可计算。模型可提出候选图，代码必须验证 ID、依赖、权限、资源预算和完成条件。
3. **工作原理**：先做拓扑排序检测环与缺失依赖；入度为零的节点进入 ready 队列；节点成功后释放后继，失败按分类重试或生成 plan v2。关键路径按节点持续时间动态规划；已成功且输入未失效的节点冻结，取消 token 沿后继传播，并在等待点协作终止。
4. **适用 / 不适用场景**：报告、数据流水线、迁移等可分解任务适合 DAG；持续事件循环、允许回边的审批状态机更适合显式状态图。未知依赖极多时先探索再成图；不能把数据库写入和通知并行，也不能取消后假设正在执行的外部副作用自动撤销。
5. **最小代码 + 异常路径 + 生产改造**（Python（版本见 02-后端工程/13-版本基线与依据.md）；Pydantic（版本见 02-后端工程/13-版本基线与依据.md）；可运行验证核心）：

```python
from collections import deque
from pydantic import BaseModel, Field

class Task(BaseModel):
    id: str = Field(pattern=r"^[a-z0-9_-]+$")
    depends_on: set[str] = set()
    estimated_ms: int = Field(gt=0, le=3_600_000)

def topological(tasks: list[Task]) -> list[str]:
    by_id = {t.id: t for t in tasks}
    if len(by_id) != len(tasks):
        raise ValueError("任务 ID 重复")
    missing = {d for t in tasks for d in t.depends_on if d not in by_id}
    if missing:
        raise ValueError(f"依赖不存在: {sorted(missing)}")
    followers = {i: [] for i in by_id}
    indegree = {i: len(t.depends_on) for i, t in by_id.items()}
    for task in tasks:
        for dep in task.depends_on:
            followers[dep].append(task.id)
    ready, order = deque(sorted(i for i, n in indegree.items() if n == 0)), []
    while ready:
        node = ready.popleft()
        order.append(node)
        for nxt in followers[node]:
            indegree[nxt] -= 1
            if indegree[nxt] == 0:
                ready.append(nxt)
    if len(order) != len(tasks):
        raise ValueError("任务图存在环")
    return order
```

生产中 Task 还含 typed input/output、acceptance、risk、owner、deadline、plan_version 和 idempotency key；checkpoint 用 CAS 防并发覆盖，局部重规划验证“已完成节点输入是否仍有效”，取消与补偿分开建模。
6. **优缺点**：DAG 依赖透明、可安全并行、能计算关键路径和局部恢复；代价是动态图版本、一致性、长任务状态存储复杂，且环形业务流程需另一抽象。
7. **易错与排查顺序**：节点不启动先查 Task Schema/依赖 ID，再看 indegree、状态、plan version 和取消 token，再查调度 trace/异常链，再查队列/存储，最后缩成三节点图复现；关键路径错误要检查单位与实际持续时间更新。
8. **踩坑总结**：失败后让模型重写整张图，已发出的邮件被再次执行。预防规则是冻结已完成副作用节点，v2 只替换失败闭包，并以稳定 idempotency key 对账。
9. **面试题与答案要点**：**局部重规划如何不推翻已完成工作？** 要点：DAG 与版本化状态；计算失败节点后继闭包；验证已完成产物的新鲜度，复用有效节点；副作用幂等，取消与补偿显式；举数据分析部分重算示例。
10. **练习与验收**：实现拓扑排序、关键路径和 ready 队列；缺依赖、重复 ID、环均拒绝；节点失败只生成受影响子图 v2；取消后未开始节点不执行，已提交写操作进入补偿；保存 v1/v2 diff 并可恢复。

### 核心原子概念卡 7-C：多函数并行/串行、Schema 与工具结果 Artifact

1. **通俗定义 + 专业定义**：多函数调用是让模型提出一个或多个结构化工具意图，再由编排器执行。无共享写状态、无顺序依赖的只读调用可并行；后一步需要前一步结果或包含不可交换副作用时必须串行。Schema 是语法合同，业务 Policy 决定调用是否合法；artifact 是外置的大结果，模型只接收摘要、URI、hash 和权限元数据。
2. **作用与 Agent 链路位置**：位于模型命令与工具执行之间：`ToolCommand → Schema 校验 → 鉴权/业务校验 → 调度 → 结果校验 → artifact/摘要 → ToolResult`。它防止模型直接调用函数、并发竞态和上下文膨胀。
3. **工作原理**：注册表暴露最小名称/描述/JSON Schema；调度器建立读写集或显式依赖，使用有界并发执行独立调用；结果按 output Schema 校验。超过 token/字节阈值的结果写对象存储，内容哈希校验完整性，短期签名引用按调用者授权读取。
4. **适用 / 不适用场景**：天气+汇率等独立读取可并行；“查库存→算价→确认→创建订单”必须串行并在写前重读。未知工具、任意 URL/Shell、同一账户的冲突写入不得并行；参数能通过 Schema 不代表用户有权下单。
5. **最小代码 + 异常路径 + 生产改造**（Python（版本见 02-后端工程/13-版本基线与依据.md）；依赖：标准库；可运行并发骨架）：

```python
import asyncio
from dataclasses import dataclass

@dataclass(frozen=True)
class Call:
    name: str
    args: dict
    read_only: bool

async def execute_batch(calls: list[Call], actor) -> list[object]:
    if not calls or len(calls) > 4:
        raise ValueError("工具调用数必须为 1..4")
    for call in calls:
        registry.validate_schema(call.name, call.args)  # 伪代码
        policy.require(actor, call.name, call.args)     # 伪代码
    if all(call.read_only for call in calls):
        async with asyncio.timeout(3):
            return await asyncio.gather(
                *(registry.invoke(c) for c in calls),  # 伪代码
            )
    results = []
    for call in calls:  # 写操作保守串行
        results.append(await registry.invoke(call))    # 伪代码
    return results
```

`gather` 任一失败时应保留逐调用状态并取消可取消兄弟，不把部分成功说成全成。生产中使用 semaphore/bulkhead、每工具 deadline、结果大小上限、内容类型扫描、artifact TTL/ACL、写操作幂等键和人工确认。
6. **优缺点**：并行降低独立 I/O 的墙钟时间，Schema 提升互操作与可测性，artifact 控制上下文；代价是部分失败、取消、结果排序、权限和对象生命周期更复杂，过度并行会压垮依赖。
7. **易错与排查顺序**：工具选错或结果缺失先查模型提议/Schema/actor，再看依赖、读写属性、partial result 与 artifact 状态，再查 tool trace/异常链，再查外部 API/存储，最后用 Fake Tool 最小复现。
8. **踩坑总结**：并行“检查库存”和“创建订单”，订单依据旧库存成功。预防规则是工具声明副作用与读写资源，编排器按依赖串行，提交前做条件写或版本比较。
9. **面试题与答案要点**：**哪些工具能并行？** 要点：不仅看“只读”，还看共享资源、顺序依赖、限流和一致性；Schema 后仍需 Policy；大结果外置并带 hash/ACL；举多个搜索并行、订单链串行的实例。
10. **练习与验收**：实现库存场景，两个只读查询并行，价格依赖库存，创建订单前确认并重读；覆盖非法参数、工具超时、部分失败、artifact 过期/越权；结果超过阈值不进入模型上下文，写调用重复提交只生效一次。

### 核心原子概念卡 7-D：Episodic、Semantic、Procedural Memory 与写入治理

1. **通俗定义 + 专业定义**：episodic memory 保存“某次发生了什么”的带时间事件；semantic memory 保存从多次事实中提炼的稳定知识/偏好；procedural memory 保存经过审核的流程、策略或技能版本。记忆不是完整聊天历史，模型推断也不是用户确认事实。
2. **作用与 Agent 链路位置**：写链为 `candidate → 分类/敏感检测 → 同意/Policy → 去重冲突 → 持久化`，读链为 `actor/purpose → ACL/TTL filter → 检索 → 引用`。它为跨会话个性化和经验复用服务，但不能越过 tenant/user/session 边界。
3. **工作原理**：每条记录保留 subject、kind、value、source、confidence、consent、valid_from/to、TTL 和 version。冲突采用时间、来源权威和用户显式声明优先级，不静默覆盖；procedural 更新走代码评审/评测。删除先 tombstone 阻断读，再清理索引、缓存、备份到期记录并生成删除证明。
4. **适用 / 不适用场景**：用户明确语言偏好、已完成任务摘要、审批后的操作手册适合记忆；密码、密钥、短期验证码、未经同意的健康/政治推断不应写入。精确账户余额应实时查权威系统，不从 semantic memory 回答。
5. **最小代码 + 异常路径 + 生产改造**（Python（版本见 02-后端工程/13-版本基线与依据.md）；Pydantic（版本见 02-后端工程/13-版本基线与依据.md）；可运行准入核心）：

```python
from datetime import UTC, datetime, timedelta
from enum import StrEnum
from pydantic import BaseModel, Field

class Kind(StrEnum):
    EPISODIC = "episodic"
    SEMANTIC = "semantic"
    PROCEDURAL = "procedural"

class MemoryCandidate(BaseModel):
    user_id: str
    kind: Kind
    value: str = Field(min_length=1, max_length=500)
    source: str
    explicit_consent: bool = False
    ttl_days: int = Field(ge=1, le=365)

def admit(c: MemoryCandidate, now: datetime | None = None) -> dict:
    if not c.explicit_consent:
        raise PermissionError("记忆写入缺少用户同意")
    if secret_scanner.matches(c.value):  # 伪代码：确定性敏感信息规则
        raise ValueError("禁止把密钥或高敏数据写入记忆")
    now = now or datetime.now(UTC)
    return {**c.model_dump(), "expires_at": now + timedelta(days=c.ttl_days)}
```

生产中值加密、租户键隔离、乐观锁处理并发冲突、TTL worker 与删除 outbox 对账；procedural memory 不允许模型运行时自改，读取结果视为不可信数据并防间接注入。
6. **优缺点**：分型与 provenance 提升相关性、可解释和删除能力；代价是同意管理、冲突、过期、派生数据删除和错误记忆污染成本高。
7. **易错与排查顺序**：读到错误偏好先查 actor/purpose/consent，再看 source/version/conflict/TTL/tombstone，再查写入与检索审计，再查存储/索引/缓存，最后用单用户两条冲突记录复现；跨用户泄露立即按安全事件处理。
8. **踩坑总结**：模型从一句玩笑推断“用户长期偏好”，以后不断强化。预防规则是语义偏好默认不写，显式确认后保存来源和有效期，用户可查看、修改和删除。
9. **面试题与答案要点**：**为什么记忆写入比读取更危险？** 要点：错误会跨会话放大并参与后续决策；分三类、候选准入、同意/来源/冲突/TTL；严格租户与用途边界；删除覆盖所有派生物。
10. **练习与验收**：实现三类记录、显式授权、冲突展示、TTL 和删除；无同意/含密钥拒绝，过期不可读；同一偏好保留两个来源而非静默覆盖；“删除我的记忆”后数据库、向量索引和缓存均不可见并有对账报告。

### 核心原子概念卡 7-E：Deterministic Validator、LLM Judge 与有限 Reflexion

1. **通俗定义 + 专业定义**：deterministic validator 用 Schema、计算、规则和权威查询给出可重复判定；LLM judge 按 rubric 评价难以代码化的语义质量，但本身有偏差；Reflexion 是依据外部失败证据进行有次数上限的修正，不是让同一模型无限“再想想”。
2. **作用与 Agent 链路位置**：位于工具/模型输出之后、提交或展示之前。优先确定性验证，语义裁判补充软指标，高风险不确定结果进入人工队列；反馈只包含错误码、证据和可执行约束。
3. **工作原理**：validator 产出 typed issues；judge 使用固定版本 rubric、盲化候选和校准集；修正器根据 issue 生成新候选。停止条件包括通过、达到最大轮数、错误指纹不变、分数无提升、预算/deadline 到期或风险升级。
4. **适用 / 不适用场景**：JSON、数值、引用、权限和业务约束适合确定性验证；风格、完整性可用经校准 judge。裁判不能授权付款、证明事实或作为唯一发布门禁；没有新证据时不应 Reflexion。
5. **最小代码 + 异常路径 + 生产改造**（Python（版本见 02-后端工程/13-版本基线与依据.md）；依赖：标准库；可运行控制核心）：

```python
from dataclasses import dataclass

@dataclass(frozen=True)
class Verdict:
    ok: bool
    issues: tuple[str, ...]
    score: float

def repair_limited(draft, validate, repair, max_repairs: int = 2):
    seen, best = set(), draft
    best_score = float("-inf")
    for attempt in range(max_repairs + 1):
        verdict = validate(best)
        if verdict.ok:
            return best
        fingerprint = tuple(sorted(verdict.issues))
        if fingerprint in seen or verdict.score <= best_score:
            raise RuntimeError("修正无进展，转人工处理")
        if attempt == max_repairs:
            raise RuntimeError("达到修正上限")
        seen.add(fingerprint)
        best_score = verdict.score
        best = repair(best, verdict.issues)  # 可替换 Fake 修正器
    raise AssertionError("unreachable")
```

验证器异常必须 fail closed；生产中分离生成与裁判模型/上下文，judge 多次采样只用于估计稳定性，保存 rubric/model 版本和脱敏证据，监控修正净提升与误拒率。
6. **优缺点**：确定性验证稳定、便宜、可审计但覆盖有限；LLM judge 能处理开放语义却有位置、长度、同源和提示偏差；有限 Reflexion 可修复局部错误，但增加延迟并可能越改越差。
7. **易错与排查顺序**：反复失败先查输入/rubric/validator 配置，再看 issue 指纹、score、轮数与候选状态，再查逐轮 trace/异常链，再查 judge/模型依赖，最后固定候选手工与单测对照。
8. **踩坑总结**：同一模型既写答案又无独立证据地判“正确”，形成自我确认。预防规则是可计算项代码复算，引用查原文，judge 用独立 rubric/校准集，超过两次无提升即停止。
9. **面试题与答案要点**：**何时停止自动修复？** 要点：Reflexion 依赖外部反馈；通过、无进展、重复错误、预算/次数/deadline 或高风险即停；确定性优先、judge 有偏；失败输出诊断并人工升级。
10. **练习与验收**：验证分析报告的 Schema、数字复算和引用；覆盖一次修复成功、验证器异常、同错误重复、分数下降和两次耗尽；统计修正前后分数与成本，证明停止条件生效且高风险结果未自动发布。

### 核心原子概念卡 7-F：Timeout、Retry、Bulkhead、Circuit Breaker、Fallback、幂等、Saga 与 Deadline

1. **通俗定义 + 专业定义**：timeout 限制单次等待；deadline 是整条请求剩余时间并向下传播；retry 对瞬态错误有限重试，backoff+jitter 拉开重试；bulkhead 隔离资源池；circuit breaker 在持续失败时快速拒绝；fallback 提供明确降级；idempotency 保证同一逻辑写请求重复到达只生效一次；Saga 用一组本地事务与补偿管理跨系统副作用。
2. **作用与 Agent 链路位置**：这些模式包围模型、检索、工具、队列和写动作。调用前检查 deadline/熔断/舱壁，调用中 timeout，失败后按分类重试或降级，跨步骤提交用幂等记录与 Saga 状态恢复。
3. **工作原理**：仅对 429、连接重置、部分 5xx 等瞬态错误退避重试，并随机 jitter；breaker 在 closed/open/half-open 间转换；bulkhead 用独立 semaphore/队列；幂等表以 `(tenant,key,operation)` 唯一并缓存结果；Saga 持久化每步状态，按逆序执行语义补偿，但补偿不等于数据库回滚。
4. **适用 / 不适用场景**：幂等读取可自动重试，带稳定键的创建可安全重放；供应商故障适合熔断和缓存降级。参数错误、权限拒绝、内容安全拒绝不可重试；付款不可仅靠随机 retry；法律通知等不可撤销动作不能假设补偿能消除影响。
5. **最小代码 + 异常路径 + 生产改造**（Python（版本见 02-后端工程/13-版本基线与依据.md）；依赖：标准库；可运行退避核心）：

```python
import asyncio
import random
import time

class TransientError(Exception): ...

async def retry_with_deadline(fn, *, deadline: float, attempts: int = 3):
    last = None
    for index in range(attempts):
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            raise TimeoutError("总 deadline 已耗尽") from last
        try:
            async with asyncio.timeout(min(remaining, 2.0)):
                return await fn()
        except TransientError as exc:
            last = exc
            if index + 1 == attempts:
                break
            delay = min(0.2 * (2 ** index), 1.0) * random.uniform(0.5, 1.5)
            await asyncio.sleep(min(delay, max(0, deadline - time.monotonic())))
    raise RuntimeError("有限重试耗尽") from last
```

生产中解析 `Retry-After`、设置 retry budget、按依赖独立 bulkhead/breaker，fallback 标记 stale/degraded；幂等结果与请求 hash 原子写入，Saga 使用 transactional outbox，补偿失败进入人工队列。
6. **优缺点**：组合模式限制级联故障并提升恢复性；代价是状态机和参数复杂，重试放大流量，熔断误开会降低可用性，fallback 可能返回陈旧结果，Saga 只有最终一致性。
7. **易错与排查顺序**：延迟和重复写先查 deadline/错误分类/idempotency key，再看 attempts、breaker、bulkhead、Saga step 状态，再查 trace 与异常链，再查供应商/队列/数据库，最后用故障注入复现；警惕 SDK、HTTP 层和业务层叠加重试。
8. **踩坑总结**：三层各重试三次导致一次请求最多 27 次外呼。预防规则是端到端 retry budget，只有一层负责重试，所有子调用消耗同一 deadline 并记录 attempt。
9. **面试题与答案要点**：**这些可靠性模式如何配合？** 要点：deadline 统领预算，timeout 限单次，分类后退避重试；bulkhead 隔离、breaker 快速失败、fallback 降级；写操作幂等，跨系统用 Saga/补偿；举订单创建和通知失败实例。
10. **练习与验收**：对搜索和下单注入超时、429、永久 400、连续 5xx、队列拥塞和补偿失败；验证 jitter、熔断 half-open、舱壁隔离、缓存降级标记、重复下单一次生效、deadline 传播；补偿失败可对账并人工恢复。

## 任务 7.1：ReAct、CoT、ToT、Plan-and-Execute 对比

### 学习知识点

- ReAct：边观察边行动；
- CoT：复杂推理的中间步骤思想；
- ToT：分支搜索与评估，成本较高；
- Plan-and-Execute：先计划再执行；
- 何时用代码搜索、规则和验证器替代模型推理；
- 不依赖输出模型私有思维过程，改用任务计划、证据和可审计结论。

### 代码练习

- 用四种策略解决同一旅行规划任务；
- 统计成功率、调用次数、token、延迟；
- 为 ToT 限制分支宽度和深度；
- 设计路由器选择策略，而不是所有任务都用最复杂方案。

## 任务 7.2：结构化任务图与动态重规划

### 学习知识点

- DAG、依赖、关键路径；
- 任务输入输出契约；
- 局部重试与局部重规划；
- 完成条件和取消传播；
- 计划版本。

### 代码练习

- Pydantic 定义 Task、Dependency、AcceptanceCriteria；
- 验证缺失依赖和循环依赖；
- 某节点失败后只重规划其下游；
- 任务取消向子任务传播；
- 记录计划 v1、v2 的差异。

## 任务 7.3：高级函数调用

### 学习知识点

- 多函数选择、并行工具调用；
- 嵌套流程应由编排器管理；
- 输入/输出 Schema；
- 参数修复、业务校验；
- 工具选择歧义；
- 工具返回过大时摘要和引用。

### 代码练习

- 用户提出“查库存、算折扣、创建订单”；
- 只允许只读工具并行；
- 创建订单前重新读取库存并请求确认；
- 参数错误最多修复一次；
- 输出太大时保存 artifact，仅将摘要和引用送入模型。

## 任务 7.4：记忆治理

### 学习知识点

- episodic、semantic、procedural memory；
- 记忆提取、合并、冲突、衰减；
- 用户显式偏好与模型推断；
- tenant/user/session 边界；
- 加密、保留期限、导出和删除。

### 代码练习

- 设计 memory candidates，写入前经过规则与用户授权；
- 同一偏好冲突时保留时间和来源；
- 给记忆增加 TTL；
- 查询时按用户、用途和权限过滤；
- 编写“删除我的所有记忆”端到端测试。

## 任务 7.5：结果验证与有限 Reflexion

### 学习知识点

- deterministic validator；
- LLM judge 与规则组合；
- citation verifier、计算器复算、Schema 校验；
- 自我修正次数；
- 无进展检测；
- 人工升级。

### 代码练习

- 数据分析答案必须通过数值复算；
- RAG 答案必须通过引用验证；
- 修正前后错误类型不变则停止；
- 两次失败后输出诊断并进入人工队列；
- 记录修正是否真正提高评测得分。

## 任务 7.6：Agent 可靠性模式

### 学习知识点

- timeout、retry、backoff、jitter；
- bulkhead、circuit breaker；
- fallback、cache、queue；
- idempotency key；
- compensation/Saga；
- deadline propagation。

### 代码练习

- 为外部工具实现有限重试；
- 连续失败触发熔断；
- 主搜索不可用时降级到缓存；
- 写操作使用 idempotency key；
- 多步骤写操作失败时执行补偿。

### 阶段验收标准

- 能基于任务特征选择规划策略；
- 计划可验证、可版本化、可局部重规划；
- 多工具联动满足权限、幂等和事务约束；
- Reflexion 有外部反馈和严格停止条件；
- 记忆可查看、修改、过期和删除。

### 本阶段避坑点

- 不用高成本推理策略解决简单分类；
- 不将模型生成的计划直接视为合法 DAG；
- 不让“自我反思”无限消耗；
- 不把工具失败文本原样无限回灌；
- 不为写操作盲目自动重试。

---
