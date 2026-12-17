# Trace 与在线监控

> 口径：2026-12-17。性质：设计稿。语义约定钉在 OpenTelemetry GenAI v0.1.0（2026-11-21）。GenAI 整体与主要 agent spans 仍是 Development；复用的通用 OTel 属性可以有自身 Stable 状态。
> 字段表不替代 `04-Agent架构/05-架构契约.md` 附录 B.10 和附录 C。这里只写 span 名字和线上怎么用。

## 0. 问题

最终回答看不出中途失败。要先有 Trace，才能做错误分析。生成阶段的题集仍在 `01-评测集样例.md`。本篇是四阶段里的「执行」。

## 1. 钉住的 span

只使用 v0.1.0 发布说明里写过的名字。`invoke_workflow` 作为独立 span 已并进进程内的 agent span，操作名仍可以是 `invoke_workflow`。不要按旧清单再造一只 workflow span。

| 约定里的名字 | 谁导出 | 记什么 |
| --- | --- | --- |
| `create_agent` | 编排器 | 这次运行用的 agent 名称。默认不采集系统提示正文 |
| `gen_ai.client.invoke_agent` | 调用方进程 | 进程外调用另一个 Agent |
| `gen_ai.invoke_agent.internal` | 编排器 | 进程内的这一轮循环 |
| `plan` | 编排器 | 把任务拆开的那一步 |
| `gen_ai.execute_tool` | 编排器 | 一次工具执行。正文默认不进 span |
| `gen_ai.client.inference` | 模型网关 | 一次模型调用。首 token 用约定里的 `gen_ai.client.inference.time_to_first_chunk`，本库直方图仍是 `agent_model_ttft_seconds` |

发布说明写明内容采集默认是 `NO_CONTENT`。本库同样默认不把提示词、工具参数和用户原文放进 span 或指标标签。要开采集，另写审批，不在这里改默认。

`gen_ai.usage.*` 不跨不同类型的 span 相加。token 用附录 C 的 counter。缓存读写也不要再加进 input 一次。

## 2. 效率指标和质量指标

两套数回答不同的问题，不能互相代替。

| 类 | 看什么 | 落点 |
| --- | --- | --- |
| 效率 | 首 token、步数、token、单任务成本 | 附录 C。目标格子下面填，本文不写数字 |
| 质量 | 任务是否按结束条件成功、引用是否成立、该拒答时是否拒答、红队是否通过 | `01-评测集样例.md` 与 `07-红队与发布门禁.md` |

返工率是研发流程的效率数，分母在 `01-工程实践/01-AI辅助编程工作流.md` 第 8 节。它不是模型质量。

## 3. 能填的 SLO

目标列留空。没有实测就不要填。P95 在查询时从直方图或 Trace 起止来算，不新造一只 counter。

| 指标 | 定义 | 导出 | 目标 |
| --- | --- | --- | --- |
| 首 token | `agent_model_ttft_seconds` | 模型网关 |  |
| 任务时延 P95 | 任务行从 `running` 到终态的时间，单位秒 | 查询，不新造指标 |  |
| 单任务成本 | `agent_cost_units_total` 按 `task_id` 汇总 | 模型网关、检索、工具各自记，查询时加总 |  |

掉了先看附录 C 的分项还在不在，再按 `04-Agent架构/26-上下文工程与提示缓存.md` 第 5 节查缓存。不要为了把 P95 拉下来把失败记成成功。

## 4. 从采样到补题

2026-12-08 的 Langfuse 文章写的是：先看整条 trace，确定性检查用代码，语义检查才用 judge，告警前先对人工标签校准，再把失败 trace 放进数据集。文章用的是错误分析和聚类，没有写「开放编码」四个字。

本库按这个顺序做，每步留下记录：

1. 从线上 trace 抽样。样本要带 `trace_id`，不靠印象。
2. 逐条记下失败现象。这一步是本库的记录方式，不是那篇文章的原词。
3. 把现象收成类别。同一类留下一条代表 trace。
4. 能用代码判定的（工具顺序、错误码、空回复、步数）写成代码评估器，可以全量跑。
5. 要比较「声称」和「工具结果」的，才用 judge。judge 的校准在 `06-评估器校准与人审.md`。
6. 高影响的一类至少补一条用例进 `01-评测集样例.md`，并升题集版本。

评估器在跑完之后才打分。必须拦住的写工具，仍是执行前的策略，不靠这份事后分数。

## 5. 实验

拿一条工具返回 409、最终回答却说「已经办好」的 trace。代码评估器应判失败。只看最终回答的检查应被这条用例打败。通过标准：用例进题集，并且失败原因指向那次 409，而不是一句空泛的「回答不好」。

## 6. 依据

| 事实 | 核验日 | 来源 |
| --- | --- | --- |
| GenAI 语义约定独立仓库的第一版是 v0.1.0，发布于 2026-11-21。`invoke_workflow` span 并入进程内 agent span。进程外用 `gen_ai.client.invoke_agent`，进程内用 `gen_ai.invoke_agent.internal`。另有 `plan`、`gen_ai.execute_tool`。内容采集默认 `NO_CONTENT`。首 token 指标名为 `gen_ai.client.inference.time_to_first_chunk` | 2026-12-17 | [v0.1.0](https://github.com/open-telemetry/semantic-conventions-genai/releases/tag/v0.1.0) |
| GenAI 整体及主要 agent spans 在 v0.1.0 仍为 Development；复用的通用属性可以有自身 Stable 状态 | 2026-12-17 | [GenAI README v0.1.0](https://github.com/open-telemetry/semantic-conventions-genai/blob/v0.1.0/docs/gen-ai/README.md)；[Agent spans](https://github.com/open-telemetry/semantic-conventions-genai/blob/v0.1.0/docs/gen-ai/gen-ai-agent-spans.md) |
| 先看 trace；代码评估器做确定性检查；judge 做语义检查；告警前对人工标签校准；失败 trace 进数据集 | 2026-12-17 | [Langfuse，2026-12-08](https://langfuse.com/blog/2026-12-08-how-to-evaluate-agent-traces) |
