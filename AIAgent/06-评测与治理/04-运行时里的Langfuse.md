# 运行时里的 Langfuse

> 口径：2026-12-16。从 `04-Agent架构/06-运行时与Pi对照.md` 迁出。这是运行时接入时的服务层草图，不是该模块的口径源。
> 题集和指标以 `01-评测集样例.md` 为准。

## 10. 评测与追踪：Langfuse

循环已经把一次运行拆成稳定事件。Langfuse 按这些事件记录，用来做发布门禁和事后抽检。`packages/evals` 仍回归运行时自身；业务任务放在 Langfuse Dataset。

一次受理对应一条 Trace。trace id 在网关生成，覆盖到 `agent_end`。会话 id 写入 Langfuse session，企业身份写入 user。

```mermaid
%%{init: {"flowchart": {"nodeSpacing": 36, "rankSpacing": 44, "padding": 12}, "themeVariables": {"fontSize": "14px"}}}%%
flowchart TB
    GW["网关 trace id · 企业身份"]
    EV["循环事件<br/>turn · message · tool_execution"]
    USAGE["助手消息上的 usage · cost"]
    HOST["宿主按密级裁剪"]
    LF["一条 Trace"]
    DS["Dataset 发布对照"]
    SC["Score · 标注队列"]

    GW --> HOST
    EV --> HOST
    USAGE --> HOST
    HOST --> LF
    DS --> LF
    LF --> SC
    SC -->|"确认后的坏例"| DS
```

| 循环里的对象 | Langfuse | 写什么 |
|---|---|---|
| 一次 `prompt()` 到 `agent_end` | Trace | 与网关同一个 id |
| `turn_start` 到 `turn_end` | Span | 一轮模型调用和该轮工具 |
| 助手消息 | Generation | 物理模型、`usage`、`usage.cost`。输入输出由宿主从消息拷贝并脱敏。span 元数据沿用 Pi 的边界，不含提示词 |
| 工具执行 | Span | 工具名、是否错误、数据集版本、命中记录 id、因权限丢弃的条数 |
| 人工、用户、裁判模型 | Score | 挂在 Trace 上 |
| 一条业务任务 | Dataset item | 期望包含必须命中的记录 id 或必须出现的工具名 |
| 提示词、Skill、路由、Ontology、索引的一次变更 | Dataset run | 与上一版比 Score |

三件事分开：

1. **发布门禁**是 Dataset run。低于基线不发布快照。
2. **线上抽检**是 Score 和标注队列。确认后的坏例变成新的 Dataset item，不把整份会话原样入库。
3. **裁判模型**只产生 Score。它不进入 `finishTurn`，也不阻断当次返回。

提示词、Skill 索引和规则段落在 Langfuse Prompt 里版本化。发布动作把快照交给运行时的对应段落。已发布的运行不依赖 Langfuse 在线。

机密运行只写工具名、记录 id 和结果哈希。Langfuse 与数据中台同一安全域，脱敏规则与会话导出一致。
