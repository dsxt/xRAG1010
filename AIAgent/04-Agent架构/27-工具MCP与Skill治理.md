# 工具、MCP 与 Skill 治理

> 口径：2026-12-17。性质：设计稿。协议版本和头字段以 `16-口径总表.md` 第 5 节为准。团队怎么写 Skill，见 `01-工程实践/AI提效与FDE/02-能力底座.md` 第 2 节。这里只写平台怎么管。
> 目录约定只写已打开的厂商官方页面；不同产品和云端 / 远程 surface 不混用。

## 0. 问题

工具定义会进模型的上下文，也会打到外部系统。缺一张注册表时，谁都能把新工具塞进提示词，描述事后还能改。MCP `2026-07-28` 又是无状态的，跨调用的进度不能靠会话 ID。

## 1. 做法

### 1.1 从注册到执行

工具注册中心是 Python + Postgres，和 `03-语言分工.md` 的分工一致。接入网关是 Go。远端 MCP 客户端在 Python 编排器。

| 步 | 负责组件 | 过了才发生的事 |
| --- | --- | --- |
| 提交 | 工具负责人 | 待审行里有名称、JSON Schema、副作用、描述、负责人 |
| 审查 | 注册中心 | schema 能拒非法参数；写操作有幂等键；描述哈希已钉 |
| 进入工具面 | 注册中心按租户裁剪 | 这个租户的清单里有它，别的租户没有 |
| 模型可见 | 编排器 | 名称和描述进入本次请求。工具超过十个时按 `26-上下文工程与提示缓存.md` 延迟加载 |
| 路由和换凭证 | 接入网关 | 按 `Mcp-Method`、`Mcp-Name` 转发。入站用户令牌不转给 MCP server，换成网关持有的短时下游凭证。字段在 `05-架构契约.md` 附录 B.11 |
| 执行 | 编排器的远端客户端，或本机 stdio | 读工具可以执行。写工具在人确认前只可提议 |
| 审计 | 任务审计 | 记下工具版本、描述哈希、调用结果 |

注册了不等于模型看得见。没进该租户工具面的工具，不会出现在这次请求里。

### 1.2 无状态之下怎么带进度

协议层没有会话。需要跨调用记住的进度，由服务端发一个不透明句柄，模型把它当普通参数传回下一次调用。句柄不是许可，也不是用户身份。模型没把句柄传回来，就当一次新调用，不从进程内存里猜上一次。

### 1.3 MRTR 不是审批

服务端缺输入时走 MRTR：结果里说明缺什么，客户端带 `inputResponses` 重试原来的请求。这只补协议输入。它不能把 `waiting_approval` 收掉，也不能代替人的确认。写工具仍然是确认前可见、可提议、不可执行。

### 1.4 描述哈希

登记时对描述和 schema 算一个哈希，写进这个版本。调用时比对。不一致就拒绝这一次，并要求重新列出工具。不拿新描述静默执行模型刚才看见的旧工具。

### 1.5 工具面最小化

按工具统计调用次数。一个发布周期里调用次数是零的，标成删除候选，不自动删。先从工具面拿掉，再观察一轮。仍要保留的，由负责人写明原因。

### 1.6 Hooks 不是工具

面经里的 Claude Code command hooks 是宿主在生命周期事件上执行的确定性代码，不是模型可选的工具；官方明确写可用于 enforce project rules。prompt / agent hooks 仍需要模型判断，不能一并称为确定性。这批面经里 `hook` 词面 12 篇，标题写成 Hooks 的 1 篇。平台侧的强制仍是注册、哈希和确认。

### 1.7 Skill

写法仍是目标、验收、可用能力。模板只在 `01-工程实践/AI提效与FDE/07-模板库.md` 第 4 节。

平台要管的是版本、测试、分发和扫描：

- 版本：正文或 `description` 变了就升版本，并重新钉哈希。旧版本留在审计里。
- 测试：至少一条不靠模型的检查，例如脚本的退出码，或一组固定输入和期望输出。
- 分发：按所用工具自己的目录放。不要假设一份目录所有工具都读。
- 扫描：`scripts/` 里的可执行文件进共享目录之前要扫描。没过的不进工具面。

2026-12-17 打开的 Agent Skills 规范写明：`SKILL.md` 必须有 YAML 头，`name` 和 `description` 必填，`name` 要和目录名一致；可带 `scripts/`、`references/`、`assets/`；正文建议少于 500 行，长材料拆到旁边的文件。规范这一页没有写仓库里该放哪个发现目录。

Claude Code v2.1.277（发布于 2026-09-18）的发布页写明：项目里没有 `CLAUDE.md` 时改读 `AGENTS.md`，可在 `/config` 的 Project instructions 里改。同一条写明 Bedrock、Vertex、Foundry 还没有这项。同一页的修复说明里出现了 `.claude/skills`，没有写它会读 `.agents/skills/`。

Codex 官方发现目录是仓库各级 `.agents/skills/` 与用户级 `$HOME/.agents/skills/`。Cursor 本地 Agents Window 官方列出 `.agents/skills/`、`.cursor/skills/` 及对应用户目录，并兼容 `.claude/skills/`、`.codex/skills/`；这套发现规则不能直接外推到 Cloud Agents 或 remote SSH。

## 2. 代价

审查让新工具不能当天进提示词。句柄要多传一个参数，模型漏传就丢进度。调用计数要有日志，否则「零调用」没有数。描述一改就拒绝调用，会多一次重新列举。

## 3. 失败模式

- 描述改了仍用旧哈希执行，模型看见的工具和实际执行的不是同一个。
- 网关把入站令牌转给 MCP server。下游凭证的范围就跟用户令牌一样宽。
- 用 MRTR 的重试把待确认的写工具放行。
- 无状态服务在内存里记上一次，副本一换进度就串了。
- 零调用的工具留在前缀里，基线上下文变大，缓存键也跟着变。
- 把 Skill 正文全部放进系统提示。规范的建议是启动时只放名称和描述。

## 4. 实验

注册一个只读工具，记下描述哈希，让它进入测试租户的工具面。不升版本，只改描述里的一句话。下一次调用应被拒绝。工具面里模型能看见的仍是旧描述，直到按新版本重新登记。通过标准：拒绝原因指向哈希不一致，并且没有发出外部调用。

## 5. 验收

新工具上线前逐项有证据。空着的项不算过。

| 检查 | 证据 |
| --- | --- |
| 有负责人 | 注册行 |
| schema 拒掉一份非法参数 | 一条失败用例 |
| 写操作有幂等键 | 唯一约束，不只是锁 |
| 描述哈希已钉，改描述会被拒 | 第 4 节的实验记录 |
| 只出现在目标租户的工具面 | 两个租户各列一次 |
| 写工具确认前没有执行 | 确认前的调用日志为空 |
| 网关日志有 `Mcp-Method` 和 `Mcp-Name` | 一条转发日志 |
| MCP server 的请求里没有入站用户令牌 | 一条下游请求 |

从注册、模型可见到执行，每一步的组件就是第 1.1 节那张表。

## 6. 依据

| 事实 | 核验日 | 来源 |
| --- | --- | --- |
| `SKILL.md` 必填 `name`、`description`；`name` 与目录名一致；可带 `scripts/`、`references/`、`assets/`；正文建议少于 500 行 | 2026-12-17 | [Agent Skills 规范](https://agentskills.io/specification) |
| Claude Code v2.1.277 于 2026-09-18 发布。没有 `CLAUDE.md` 时改读 `AGENTS.md`。Bedrock、Vertex、Foundry 还没有。发布说明里出现 `.claude/skills`，没有写 `.agents/skills/` | 2026-12-17 | [v2.1.277](https://github.com/anthropics/claude-code/releases/tag/v2.1.277) |
| issue #31005 的正文是在请求支持 `AGENTS.md` 和 `.agents/skills/`，不是发布说明 | 2026-12-17 | [claude-code#31005](https://github.com/anthropics/claude-code/issues/31005) |
| 一篇论文的目录表写的是 `.claude/skills/`、`.github/skills/`、`.codex/skills/`、`.cursor/skills/`、`.gemini/skills/`。这是仓库扫描，不是厂商文档 | 2026-12-17 | [arXiv:2602.14690](https://arxiv.org/html/2602.14690) §6.2 |
| Codex 仓库与用户级 `.agents/skills`；Cursor 本地 `.agents/skills`、`.cursor/skills` 及兼容目录 | 2026-12-17 | [Codex](https://developers.openai.com/codex/build-skills#where-codex-loads-local-skills)；[Cursor](https://docs.grok.com/build/agents-window/skills#skill-directories) |
