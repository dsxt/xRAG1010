# Agent SDK 类框架

> 口径：2026-12-16。性质：框架使用面参考，不是生产口径。版本和核验日写在表里，出处在 `../11-外部事实出处.md` §9。
> 企业运行时仍以 `../09-Agent运行时.md` 为准。各框架「拿走哪一段」的短表在 `01-框架各自拿走哪一段.md`。LangChain / LangGraph 的课件不在这里重复。

这五家都是「模型循环 + 工具 + 一点持久化」的 SDK，不是接入网关，也不是策略服务。工具契约、租户权限和业务幂等仍要自建。表里的「循环」和「持久化」只写本轮读到的官方页，没打开的类名标待核。

| SDK | 本轮钉的版本 | 核验日 | 循环 | 持久化 | 工具与 MCP |
| --- | --- | --- | --- | --- | --- |
| Claude Agent SDK（Python 包 `claude-agent-sdk`） | PyPI **0.2.195**（2026-12-15 上传）。GitHub Releases 当时最新标签是 **v0.2.194**（同日）。0.2.195 已在 PyPI，标签没打上，见仓库 PR 1658 | 2026-12-16 | 入口是 `query()`，选项类型 `ClaudeAgentOptions`。工具许可走 `can_use_tool`；已经由 allow 规则或权限模式放行的调用不会进这个回调 | 审批可能拖过进程寿命时，用 `PreToolUse` 返回 `defer`，进程退出后从已持久化的会话恢复。会话里具体存哪些字段，本轮没开存储专页，待核 | `mcp_servers` 配服务器。MCP 工具默认要许可，用 `allowed_tools` 里的 `mcp__服务器__工具` 显式放开。`acceptEdits` 不会自动放开 MCP 工具 |
| OpenAI Agents SDK（Python 包 `openai-agents`） | 稳定版 **0.27.0**（2026-12-09）。另有预发布 **v1.0.0-alpha.7**（2026-12-14，包版本 `1.0.0a7`）。下表按稳定版，不按 alpha | 2026-12-16 | `Agent` 上挂 `handoffs`。交接对模型表现为工具，默认名 `transfer_to_<agent_name>`。接收方默认看见交接前的历史，可用 `input_filter` 裁 | 会话在每次运行前自动前置历史，结束后写入。同一轮不能再叠加 `conversation_id`、`previous_response_id` 或 `auto_previous_response_id`；要服务端续接就改用这三项，不要再叠一层会话 | `MCPServerStreamableHttp` 放进 Agent 的 `mcp_servers`。两个 Agent 共用一个带固定 `Authorization` 的实例时，交接前后是同一张凭证。官方参考写明 MCP `2026-07-28` 不再使用协议会话 |
| Google ADK（Python 包 `google-adk`） | **2.16.1**（GitHub 2026-12-09 发布，PyPI 2026-12-10 上传）。Python 3.11+ | 2026-12-16 | 一轮由 `Runner` 推进：取出 `Session`，跑完把 `Event` 交给 `sessionService.append_event`。层级 Agent 的具体类名本轮没对 2.16.1 标签逐类核对，待核 | `InMemorySessionService` 重启即丢。`DatabaseSessionService` 落到自管数据库（Python 要异步驱动；会话表在 v1.22.0 改过，要迁移）。`VertexAiSessionService` 走 Google Cloud Agent Runtime。该文档页眉仍写「Python v0.1.0」，和 2.16.1 包版本不是同一行字，类名以这页为准、包版本以发布标签为准 | 仓库有 MCP 工具指南。本轮没有把指南对到 2.16.1 标签，客户端类名待核。2.16.0 说明里写过：默认的内存 A2A 任务存储按用户限定并有上界 |
| Microsoft Agent Framework（Python 包 `agent-framework`） | **1.28.0**（标签 `python-1.28.0`，2026-12-15）。Python 3.11+。`11` §2 里「1.0 于 2026-04-03 GA」仍是二手，本行不重复那个日期 | 2026-12-16 | 工作流按超步执行。单 Agent 循环的类名本轮没单独开页，待核 | 检查点在每个超步结束时写，含执行器状态、待发消息、未完成的请求和共享状态。Python 1.13.0 起还会在第一超步之前写一条入口检查点。存储有 `InMemoryCheckpointStorage`、`FileCheckpointStorage`、`CosmosCheckpointStorage` | 官方有「Using MCP Tools」，也有把 Agent 或工作流挂成 MCP 工具的托管页。`WorkflowMCPTool` 遇到还要外部输入的暂停会报错：一次 MCP 工具调用必须能结束，人审不能藏在这次调用里面 |
| Pydantic AI（Python 包 `pydantic-ai`） | **2.81.0**（2026-12-11）。同一天前后还标着 **v1.107.12**（2026-12-08）。新代码看 2.x，不要把两条线的 API 混用 | 2026-12-16 | 从已有消息继续时，文档写的是 `Agent.run(message_history=...)`。完整循环的其它入口本轮没逐个核对 | 三件事分开：`ConversationStore` 存整段会话（SQLite / PostgreSQL / MongoDB，或自己的表）；`StepPersistence` 在每个已落定的工具边界拍消息快照，用来恢复或分叉，不代替会话存储；耐久引擎（Temporal、DBOS、Prefect、Restate 等）才负责进程死在工具调用中途时重放。快照不含能力状态和工作区文件 | 耐久执行那页把 MCP server 算进可被引擎包住的工具调用。具体客户端类名本轮没开 MCP 专页，待核 |

## 怎么选，不选什么

- 编码类循环、要跟 Claude Code 同一套许可和 MCP 配置：看 Claude Agent SDK。企业侧的租户策略和沙箱不在这个 SDK 里。
- 要 handoff、guardrail，并且接受会话存在客户端：看 OpenAI Agents SDK 稳定版。alpha 线单独锁版本。
- 要 `Session` + `Runner`，会话可以落到自己的数据库或 Vertex：看 ADK。驻地跟着所选的会话服务走。
- 要超步检查点、人审请求能随检查点恢复：看 Microsoft Agent Framework。把它暴露成 MCP 工具时，人审必须在这次工具调用之外完成。
- 要类型化工具，并且把「存会话」「拍步骤」「耐久重放」分成三套：看 Pydantic AI 2.x。

选完仍要能指到三张表：状态存在哪、崩溃后从哪条记录续、工具谁能调。说不清就还停在原型。这三件事的企业口径在 `../09-Agent运行时.md`，不在上表。

## 本轮没核的

- 五家 SDK 与 MCP `2026-07-28` 的兼容矩阵。只有 OpenAI Agents SDK 的参考页写明该修订不再使用协议会话。
- ADK 层级 Agent 的类名、Pydantic AI 的 MCP 客户端类名、Microsoft Agent Framework 的单 Agent 循环类名。
- 任何一家的默认步数上限。`recursion_limit` 只属于 LangGraph，解释在 `03-LangGraph.md` 第 7 节。
