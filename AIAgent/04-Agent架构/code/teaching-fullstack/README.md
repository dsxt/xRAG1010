# 企业知识问答 + 受控建单（教学）

非生产口径。`AgentState`、`completed` 和 `*_BUDGET_EXCEEDED` 只为本地把流程跑通。生产任务状态和 Trace 阶段以 `04-Agent架构/02-落地与运营.md` 第 6.2 节、`01-请求全流程.md` 第 4.1 节为准。`approval_required` 是演示事件，对应的生产任务状态是 `waiting_approval`。预算耗尽是 `failed` + `budget_exceeded`，墙钟超时是 `timed_out`。

依赖版本是示例，不是库的运行时基线。基线见 `02-后端工程/13-版本基线与依据.md`。

默认使用 Fake 模型，不需要 API Key。

## 目录

与原第 24.2 节相同：`backend/app/main.py`、`backend/tests/test_app.py`、`frontend/src/`、`compose.yaml`。

## 后端

```bash
cd backend
python -m venv .venv
.\.venv\Scripts\Activate.ps1
pip install -e ".[test]"
pytest
uvicorn app.main:app --reload --port 8000
```

## 前端

```bash
cd frontend
npm install
npm test
npm run build
```

## 设计要点

## 24.6 后端关键设计解读

### 为什么身份不交给模型

`RequestContext` 来自服务端可信认证上下文；工具调用时再次检查 `scope`。模型即使输出 `create_ticket`，没有 `ticket:write` 也会被拒绝。

### 为什么 ACL 在 Retriever 内

租户和角色过滤发生在相关性计算之前，避免先召回敏感内容再在应用层删除导致泄露和侧信道风险。

### 为什么只对可重试错误切换模型

只有超时、429、5xx 等临时错误进入主备切换。参数错误、权限错误和内容安全拒绝不能靠切换模型绕过。

### 为什么写工具必须确认

计划命中写工具时，Agent 先返回 `approval_required`，只有用户显式确认后才执行。`approval_required` 是演示事件。生产中高风险动作进入 `waiting_approval`，并走审批队列，超时转入 `handed_off`。

### 为什么幂等键包含 `request_id`

教学示例里，确认会再次发请求。前端复用相同 `request_id`，内存字典才能返回已有结果。生产里这只是客户端重试标记。最后一道是业务表唯一约束，键落在业务单据上。Redis 只做锁，不用 Lua 代替唯一约束。

### 为什么 SSE 错误也作为事件

HTTP 响应一旦开始流式发送，就不能再改变 HTTP 状态码。中途错误必须通过统一 `error` 事件告知客户端。这里的 SSE 是用户可见出口。远端 MCP 的新接入用 Streamable HTTP，见第 3.2 节。

## 生产替换清单

## 24.13 生产替换清单

该项目是教学闭环，以下部分必须在生产中替换：

1. **身份**：请求头模拟身份改为网关验证 OIDC/JWT；应用只信任网关签名后的身份。
2. **RAG**：字符重叠检索改为全文 + 向量 + Rerank；保留召回前 ACL。
3. **幂等**：内存字典改为业务表唯一约束。Redis 只做锁，锁过期不能证明写有没有发生。
4. **工具**：Fake 工单改为真实事务、状态查询、Outbox 和补偿。
5. **状态**：进程内演示枚举改为数据库里的九个小写任务状态，阶段只写 Trace。等待审批是 `waiting_approval`，取消是 `cancelled`，转人工是 `handed_off`。
6. **会话**：增加持久化、租户隔离、保留和删除策略。
7. **流式**：接入模型原生流；首 token 输出后失败不能无痕切换模型。
8. **Trace**：内存 Span 改为 OpenTelemetry，接入指标、日志和追踪平台。
9. **策略**：正则改为词库、语义检测、DLP、PII 和策略引擎组合。
10. **预算**：字符估算改为真实 tokenizer 和供应商计费。token、步数或费用到顶时任务状态为 `failed`，原因码 `budget_exceeded`。墙钟超时为 `timed_out`。
11. **并发**：增加网关限流、连接池、并发舱壁、队列、背压和取消传播。
12. **容灾**：对主备模型做业务级兼容评测，而不是只验证 HTTP 接口。
13. **审计**：写入不可篡改审计库，记录证据、决策摘要和动作，不记录隐藏思维链。
14. **制品**：把 Prompt、策略、模型路由、工具和知识索引全部版本化。
15. **前端**：身份信息不能由浏览器任意构造；增加 CSP、CSRF、XSS 和会话保护。

## 递进练习

## 24.14 递进练习

### 初级：掌握最小闭环

1. 新增只读 `get_ticket` 工具，只能查询当前租户数据。
2. 新增“查工单”和“创建工单”两类意图。
3. 为每种 SSE 事件定义严格 TypeScript 类型。
4. 增加输入长度、并发和用户级限流。
5. 增加模型主备切换测试。

### 中级：走向真实工程

1. 用 PostgreSQL + pgvector 替换内存 RAG。
2. 增加文档版本、生效时间、数据等级和部门 ACL。
3. 把幂等结果迁移到 PostgreSQL，编写并发测试。
4. 加入 Redis 会话、租户 token 配额和费用预算。
5. 任务状态只使用 `queued`、`running`、`waiting_approval`、`waiting_tool`、`succeeded`、`failed`、`cancelled`、`timed_out`、`handed_off`。预算耗尽写 `failed` 与 `budget_exceeded`。阶段只写入 Trace。不要增加 `PAUSED`、`CANCELLED`、`HUMAN_REVIEW`。
6. 使用消息队列运行长任务并支持查询状态。
7. 接入 OpenTelemetry。

### 高级：达到生产标准

1. 使用 Temporal/Camunda 等持久化工作流。
2. 实现 Outbox/Inbox 和跨系统 Saga。
3. 建立 Prompt 注入、越权和跨租户对抗集。
4. 注入模型 429、工具超时、Redis 故障和毒消息。
5. 建立 Recall@K、引用准确率、任务成功率和单任务成本看板。
6. 实现 Shadow、灰度、只读和关闭写工具 Feature Flag。
7. 把全部版本写入 Trace 并支持历史请求回放。
8. 做 Kubernetes 滚动发布、驱逐、扩缩容和灾备演练。

## 验收

## 24.15 代码实战验收标准

只有同时满足以下条件，才算完成本实战：

- 无模型 Key 可以完整运行；
- 知识问答返回授权引用；
- 跨租户和无角色知识不可见；
- 写工具必须确认并检查服务端权限；
- 相同请求重复确认不会重复创建；
- 主模型临时故障可切备用；
- Prompt 注入样例被阻断；
- 步骤、工具、token 和时间有硬上限；
- SSE 可以分块解析、取消和返回结构化错误；
- 后端测试、前端测试和构建通过；
- Docker Compose 可启动；
- 能解释每项教学简化为何不能直接用于生产。

---

2026-12-16：后端 `pytest` 7 项通过；前端 `npm test` 1 项通过，`npm run build` 通过。Docker Compose 没有启动。

2026-12-17 复测：后端仍为 7 项通过；前端升级到 Vitest 5.1.2 后 1 项通过，Vite 生产构建通过，`npm audit` 为 0。此次只升级 Vitest 及其传递依赖，没有用 `npm audit fix --force`。Docker Compose 仍未启动。
