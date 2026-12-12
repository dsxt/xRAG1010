## 03 MCP：外部工具从哪进入这条循环

先说结论，四条。

**第一，Orca 基本不是 MCP 客户端。** 它没有自己的 tool registry，也没有对外的 `tools/call` 调用器。真正跟 MCP server 说 JSON-RPC 的是各家 agent CLI（Claude Code、Codex、Cursor、Gemini、Grok 等），Orca 做的是另外三件事：存一份 server 清单、给每个 server 决定一条"递送路径"、在路径中间插一个自己的入口（relay 或共享子进程或 `orca mcp connect` 桥）。这条分工写在 `src/main/mcp-servers/session-mcp-tools.ts:1-4` 的头注释里：一个带保存 headers 或 Orca 自己登录态的 server，会被换成一个 Orca 的 relay 地址加一个 token，"so no saved value reaches the CLI's argv, env or config"。

**第二，仓库根的 `.mcp.json` 不是 Orca 的配置。** 它是"可导入的仓库配置"四候选之一，Orca 只读它、只用于设置页展示与一键导入（`src/shared/mcp/configuration/mcp-config.ts:44-69`）。Orca 自己启动 server 用的清单在 `<userData>/mcp-servers/.orca/bot-tools.json`（`src/main/mcp-servers/mcp-host-list-folder.ts:5`），而且复用了 bot 的工具账本格式——连"改名要带着 credential id 一起搬"这种事务都走同一套写路径（`src/main/mcp-servers/mcp-host-list.ts:1-3`）。

**第三，热更新不是文件监听，是三层版本号。** 文件层 `version` 是 sha256（`src/main/bots/bot-tools-snapshot.ts:61-67`），主机层 `epoch` 是内存计数器（`src/main/bots/bot-tools-revision.ts:7-18`），终端层 `fingerprint` 是"这个 pane 当初拿到的工具集摘要"（`src/main/mcp-servers/terminal/terminal-mcp-launch.ts:78-82`）。三层的用途完全不同：前两层决定"下一轮/下一次启动要不要重开"，第三层只决定"这个 pane 现在改还敢不敢说重启有用"。

**第四，`tools/list` 在 Orca 里被当成字节流处理，不当成语义处理。** 它在 JSON-RPC 流里只认 id，做一件很窄的事：把 `result.tools[].inputSchema` 里每个 `type: array` 补上 `items`（`src/shared/mcp-servers/mcp-array-items-schema.ts:1-7`）。原因是 Gemini/Antigravity 会对缺 `items` 的数组 schema 返回 400 `INVALID_ARGUMENT`。除此之外，`tools/list` 的差异、缓存、失效，Orca 一概不碰——那在 CLI 手里。

## 索引：问题、一句话答案、落点

| 问题 | 一句话答案 | 落点 |
| --- | --- | --- |
| 配置在哪 | `<userData>/mcp-servers/.orca/bot-tools.json`，一个 host 一份 | `src/main/mcp-servers/mcp-host-list-folder.ts:5` |
| 什么格式 | bot-tools 格式，`servers[]` 里每个条目除 schema 键外都是 Orca 私有字段 | `src/main/bots/bot-tools-snapshot.ts:12-14` |
| 怎么读 | 一次快照读，`readBotToolsSnapshot` 带 version 与 epoch | `src/main/mcp-servers/mcp-host-list.ts:87-96` |
| 怎么热更新 | 三处触发：Orca 自己写完、登录完成、终端每次 spawn 各自重读 | `src/main/mcp-servers/mcp-host-list-launch.ts:27`、`:54-84` |
| 启动方式 | relay 地址、命令行直跑、共享子进程、`orca mcp connect` 桥、终端 adapter，五种 | `src/main/mcp-servers/session-mcp-tools.ts:82-170` |
| 有没有 SSE | 客户端侧没有：只认 stdio 与 Streamable HTTP | `src/main/mcp-skills/mcp-skills-client.ts:15-24` |
| 握手失败怎么办 | 桥只把"没到过 server"算硬失败，其余按断线重连 | `src/main/mcp-servers/agent-files/mcp-http-bridge-protocol.ts:82-87` |
| 工具清单谁拉 | agent CLI 拉，Orca 只在字节层补 schema | `src/shared/mcp-servers/mcp-tools-list-jsonrpc.ts:81-94` |
| `list_changed` | 没有处理，全仓无 MCP 侧分支 | `src/main/mcp-servers/shared-process/shared-mcp-process.ts:85-97` |
| 名字冲突 | bot 压 host，agent 自己的同名 server 压 host，不做前缀 | `src/main/mcp-servers/session-mcp-tools.ts:96`、`:191-224` |
| 调用超时 | 单次 30 分钟，启动 120 秒，停止宽限 2 秒 | `src/main/mcp-servers/shared-process/shared-mcp-process.ts:46-49` |
| 取消 | 两个中止原因 Symbol，走到一半的流直接 destroy，不重放 | `src/main/bots/tool-relay/bot-tool-relay.ts:239-262` |
| 权限从哪来 | 用户在设置页勾选，落到 token 作用域；agent 自己的文件另有一次 opt-in | `src/main/mcp-servers/mcp-host-list.ts:172-181` |
| 有没有确认 | 没有逐次确认，只有"保存值不出主机"这条结构性约束 | `src/main/mcp-servers/session-mcp-tools.ts:1-4` |

## 一、定位：MCP 在这套代码里的三条走廊

Orca 的 MCP 代码分布在三个互不重叠的层，用一句话区分它们：**账本、投递、入口**。

| 层 | 位置 | 它回答的问题 |
| --- | --- | --- |
| 账本 | `src/main/mcp-servers/mcp-host-list*.ts`、`src/main/bots/bot-tools*.ts` | 有哪些 server，谁能用，值存在哪 |
| 投递 | `src/main/mcp-servers/session-mcp-tools.ts`、`session-mcp-launch.ts`、`terminal/*` | 这次启动，把哪几个 server 以什么形状交给哪个 CLI |
| 入口 | `src/main/bots/tool-relay/bot-tool-relay.ts`、`src/main/mcp-servers/shared-process/*`、`src/main/mcp-servers/agent-files/*` | agent 拿到的地址背后，谁来真正连 server |

定位文档里对这一篇的分工写得很清楚：MCP 是"工具的来源和协议边界"，要回答"外部工具从哪接入这条循环，协议边界停在执行和写回的哪一侧"（`orca学习拆解/00-拆解地图.md`，第 3 节与第 4 节第 3 步）。落到代码上就是一句话：**边界停在"agent 拿到地址"这一刻，之后 Orca 只做透明中继，不做语义解释。**

这条边界在三个地方能直接看到：

1. `McpServerConnection` 只有三种形状，`{ on: false }` / `{ on: true, url, headers }` / `{ on: true, command, args, env }`（`src/shared/mcp-servers/mcp-servers.ts`）。没有第四种，也没有"本地内置工具"这种形状。
2. 没有 `tools/call` 的宿主侧实现，唯一的"调用"代码在 relay 里，做的是转发而不是执行（`src/main/bots/tool-relay/bot-tool-relay.ts:264-334`）。
3. 与内置工具合并的动作不在 Orca 里，在 CLI 里。Orca 只交付 `servers` 与 `env` 两个字段（`src/main/mcp-servers/session-mcp-tools.ts:53-73`），之后 CLI 把 MCP 工具和自己的内置工具放进同一个 `tools/list` 回答。

与 02-tools 的交接点只有两处，本文只指出位置不复述：一是 `SessionMcpTools` 这个对象被塞进会话启动参数（`session-session-mcp-tools` 的消费者在会话启动路径上）；二是 `MCP_TOKEN_ENV` 这个环境变量约定，值 `ORCA_MCP_TOKEN`（`src/shared/agent-session/lifecycle/launch/agent-session-caller-env.ts:58`），以及 bot 侧的 `ORCA_BOT_TOOLS_TOKEN`（同文件 :55）。

## 二、文件地图

行数是用 `Get-Content | Measure-Object -Line` 数的，不含 `.test.ts`。

| 文件 | 行数 | 职责 |
| --- | --- | --- |
| `src/main/mcp-servers/mcp-host-list.ts` | 349 | 主机清单的读写、id 修复、版本校验、开关字段 |
| `src/main/mcp-servers/mcp-host-list-folder.ts` | 5 | 清单目录：`<userData>/mcp-servers` |
| `src/main/mcp-servers/mcp-host-list-changes.ts` | 16 | 进程内变更广播，只给 agent 文件同步用 |
| `src/main/mcp-servers/mcp-host-list-launch.ts` | 269 | 决定"这次会话给哪些 server"，以及"要不要重开" |
| `src/main/mcp-servers/mcp-host-list-add.ts` | 82 | 新增一条 server 并分类（OAuth 还是纯 headers） |
| `src/main/mcp-servers/mcp-host-list-sign-in.ts` | 74 | 登录完成后的回写 |
| `src/main/mcp-servers/mcp-host-list-health-checks.ts` | 83 | 清单级健康检查（本次未细读） |
| `src/main/mcp-servers/mcp-host-list-file-reads.ts` | 38 | 把多 pane 的读合并成一次快照读 |
| `src/main/mcp-servers/mcp-server-connection.ts` | 170 | 单个 server 的连接解析（含插件来源） |
| `src/main/mcp-servers/mcp-server-set-key.ts` | 45 | 写入一个 header 键 |
| `src/main/mcp-servers/mcp-server-set-key-secret.ts` | 147 | 写入密钥键，走凭据存储 |
| `src/main/mcp-servers/mcp-servers-error.ts` | 11 | `McpServersError` 及错误码类型 |
| `src/main/mcp-servers/mcp-plugin-server-sync.ts` | 218 | 把插件贡献的 server 同步进清单 |
| `src/main/mcp-servers/mcp-plugin-server-mark.ts` | 33 | 插件来源标记与"不许编辑"断言 |
| `src/main/mcp-servers/mcp-shared-process-servers.ts` | 92 | 挑出"可以共享一个进程"的 command server |
| `src/main/mcp-servers/mcp-agent-problems.ts` | 53 | 哪些 agent 整体拿不到清单，为什么 |
| `src/main/mcp-servers/bot-host-mcp-access.ts` | 14 | bot 能否用主机清单的单点判断 |
| `src/main/mcp-servers/agent-own-mcp-server-names.ts` | 111 | 读 agent 自己配置里的 server 名 |
| `src/main/mcp-servers/session-mcp-launch.ts` | 342 | 启动时的工具集与"过时"判定 |
| `src/main/mcp-servers/session-mcp-tools.ts` | 255 | 一次会话的工具集对象：servers、env、relayed |
| `src/main/mcp-servers/session-mcp-at-rest.ts` | 327 | 静止会话的清单视图（本次未细读） |
| `src/main/mcp-servers/session-host-mcp-delivery.ts` | 174 | 主机清单投递给会话的接线 |
| `src/main/mcp-servers/agent-files/mcp-agent-file-sync.ts` | 329 | 写进 agent 自己 MCP 文件的那条路 |
| `src/main/mcp-servers/agent-files/mcp-connect-bridge.ts` | 55 | `orca mcp connect` 的 stdio 侧 |
| `src/main/mcp-servers/agent-files/mcp-http-bridge.ts` | 330 | 桥的转发、重连、会话终止 |
| `src/main/mcp-servers/agent-files/mcp-http-bridge-protocol.ts` | 130 | 超时常量、重连 id、帧判定 |
| `src/main/mcp-servers/agent-files/mcp-no-tools-server.ts` | 18 | "关掉的 server"答 0 个工具 |
| `src/main/mcp-servers/shared-process/shared-mcp-process.ts` | 346 | 共享子进程本体：spawn、会话、超时 |
| `src/main/mcp-servers/shared-process/shared-mcp-session.ts` | 112 | 一个 agent 会话的 HTTP 侧 |
| `src/main/mcp-servers/shared-process/shared-mcp-peer.ts` | 92 | 包 SDK 客户端探活与版本校验 |
| `src/main/mcp-servers/shared-process/shared-mcp-processes.ts` | 306 | 共享进程的注册表、限额、回收 |
| `src/main/mcp-servers/shared-process/child-stdio-mcp-transport.ts` | 83 | 子进程 stdio 的传输适配 |
| `src/main/mcp-servers/shared-process/shared-mcp-http-answers.ts` | 31 | relay 自己回的错误信封 |
| `src/main/mcp-servers/terminal/terminal-mcp-launch.ts` | 333 | 终端 pane 的投递与 fingerprint |
| `src/main/mcp-servers/terminal/terminal-mcp-adapters.ts` | 326 | 每家 CLI 怎么吃 server 列表 |
| `src/main/mcp-servers/terminal/terminal-mcp-delivery.ts` | 174 | 通用投递工具：写文件、拼参数、拒绝 |
| `src/main/mcp-servers/terminal/terminal-mcp-servers.ts` | 199 | 按 workspace 与 WSL 过滤 |
| `src/main/mcp-servers/terminal/terminal-mcp-wsl-servers.ts` | 130 | WSL 侧的地址与环境改写 |
| `src/main/bots/tool-relay/bot-tool-relay.ts` | 344 | loopback relay：入口、鉴权、转发、会话 |
| `src/main/bots/tool-relay/bot-tool-relay-grants.ts` | 193 | token 签发、撤销、作用域 |
| `src/main/bots/bot-tools-file.ts` | 348 | bot-tools 文件的事务式读写 |
| `src/main/bots/bot-tools-snapshot.ts` | 87 | 快照、schema、version |
| `src/main/bots/bot-tools-path.ts` | 33 | `.orca/bot-tools.json` |
| `src/main/bots/bot-tools-revision.ts` | 30 | epoch 与 revision |
| `src/main/bots/bot-tool-entry-extras.ts` | 13 | schema 之外的键怎么保留 |
| `src/shared/mcp-servers/mcp-servers.ts` | 214 | 共享类型与 workspace 归属计算 |
| `src/shared/mcp-servers/mcp-tools-list-jsonrpc.ts` | 145 | 在 JSON-RPC 里认 `tools/list` 的 id |
| `src/shared/mcp-servers/mcp-array-items-schema.ts` | 303 | 给数组 schema 补 `items` |
| `src/shared/mcp/configuration/mcp-config.ts` | 约 200 | 仓库配置的四候选扫描 |
| `src/shared/mcp/agent-mcp-config-entry.ts` | 347 | 把 Orca 的 server 翻译成各家 CLI 的条目 |
| `src/shared/mcp/agent-mcp-bridge-entry.ts` | 102 | 认"这是我们自己塞进去的桥" |
| `src/main/mcp-skills/mcp-skills-client.ts` | 274 | Orca 自己作为 MCP 客户端的唯一一处 |
| `src/main/mcp-skills/mcp-skills-sse.ts` | 90 | 手写 SSE 解析（只给技能用） |
| `src/cli/mcp/mcp-connect.ts` | 23 | `orca mcp connect` 入口 |
| `src/cli/mcp/mcp-exec.ts` | 26 | `orca mcp exec` 入口 |
| `src/cli/mcp/mcp-stdio-bridge.ts` | 70 | `orca mcp stdio-bridge`，带数组补叶 |

## 三、配置与加载

### 3.1 那个 `.mcp.json` 到底是什么

仓库根有一份，九行：

```json
// D:\python\orca\.mcp.json
{
  "mcpServers": {
    "orca-component-fixtures": {
      "type": "stdio",
      "command": "node",
      "args": ["config/scripts/component-fixtures/fixtures-mcp-server.mjs"]
    }
  }
}
```

它是给"组件截图夹具"用的：`pnpm fixtures:shot` 那套工具需要一个能跑起来的 MCP server 来演示 `<McpServerForm>` 之类的组件。也就是说，**它在这份仓库里的身份是"示例数据"**，不是 Orca 运行时依赖。

Orca 对这个文件的处理在 `src/shared/mcp/configuration/mcp-config.ts`。候选是四个：

```ts
// src/shared/mcp/configuration/mcp-config.ts:44-69
export const MCP_CONFIG_CANDIDATES: McpConfigCandidate[] = [
  { format: 'workspace', label: 'Workspace', relativePath: '.mcp.json', serversPath: ['mcpServers'] },
  { format: 'cursor', label: 'Cursor', relativePath: '.cursor/mcp.json', serversPath: ['mcpServers'] },
  { format: 'claude', label: 'Claude', relativePath: '.claude.json', serversPath: ['mcpServers'] },
  { format: 'claude', label: 'Claude workspace', relativePath: '.claude/mcp.json', serversPath: ['mcpServers'] }
]
```

读取流程分两步：`getMcpConfigParentDirs` 把候选按父目录去重（`src/shared/mcp/configuration/mcp-config.ts:76-86`），然后 `selectExistingMcpConfigCandidates` 拿一次目录列举的结果筛出真实存在的（同文件 :92-…）。这样设计的原因是它要跨四个目录做一次 IPC，而不是四次 `fs.existsSync`。

产物类型很窄，只够做展示和导入：`McpServerSummary` 有 `name/transport/status/command/url/env/issue` 七个字段（同文件 :26-34），`transport` 只有 `'stdio' | 'http' | 'unknown'`（:23），`status` 只有 `'enabled' | 'disabled' | 'invalid'`（:24）。注意这里 `http` 是宽口径——它对 `.mcp.json` 里写 `"type": "sse"` 或 `"url"` 的条目一视同仁，因为这一步不做语义判断。

结论：**这个文件是"导入源"，不是"运行源"。** 设置页把它读出来给用户抄进 Orca 的清单，之后 Orca 再也不看它。

### 3.2 真正的清单：一个 host 一个目录

```ts
// src/main/mcp-servers/mcp-host-list-folder.ts:4-5
/** `<userData>/mcp-servers`; the host's MCP list is `.orca/bot-tools.json` inside, as in a bot's home. */
export const mcpHostListFolder = (): string => join(getProfileUserDataPath(), 'mcp-servers')
```

`getProfileUserDataPath()` 说明它是 per-profile 的：Orca 支持多 profile，每个 profile 有自己的一套 MCP 清单。清单文件本身是 `<userData>/mcp-servers/.orca/bot-tools.json`（`src/main/bots/bot-tools-path.ts` 里 `join(folder, '.orca', 'bot-tools.json')`）。

选择复用 bot-tools 的目录形状，理由写在 `mcp-host-list.ts` 的头注释里：

```ts
// src/main/mcp-servers/mcp-host-list.ts:1-3
// A host's own MCP server list: a bot-tools file in a folder of its own, so its saved headers,
// sign-ins and relay addresses key by that folder exactly as a bot's do. Each server's id, agents,
// workspaces and shared-process choice ride on the entry's extra keys, which bot tools keep as they are.
```

这句话里的因果链值得拆开：凭据存储、token 签发、relay 地址缓存全部以"文件夹"为键。如果 host 清单用一个新格式，就得给这三套存储再写一遍键规则；而复用 bot 的形状，host 就成了"一个没有 botId 的 bot"，三套存储一行不用改。

### 3.3 文件形状

文件顶层是 `looseObject`，所以可以带额外键：

```ts
// src/main/bots/bot-tools-snapshot.ts:12-14
export const BotToolsFile = z.looseObject({
  servers: z.array(z.record(z.string(), z.unknown()))
})
```

每个 server 条目里，schema 认得的键只有八个：`name`、`url`、`transport`、`headers`、`credential`、`command`、`args`、`env`（`src/main/bots/bot-tool-entry-extras.ts:5`）。其余全部原样保留成 `extras`：

```ts
// src/main/bots/bot-tool-entry-extras.ts:10-13
export const botToolEntryExtras = (
  stored: Record<string, unknown> | undefined
): Record<string, unknown> =>
  Object.fromEntries(Object.entries(stored ?? {}).filter(([key]) => !KNOWN_KEYS.includes(key)))
```

host 清单把它的私有字段全塞进 extras：`id`、`agentsOff`、`workspaces`、`sharedProcess`，以及可选的 `plugin`。所以一份真实的文件长这样（字段名来自 `viewOf`、`setMcpServerAgentEnabled`、`setMcpServerWorkspaces`、`setMcpServerSharedProcess` 的读写法）：

```json
// 形状示意，字段名来自 mcp-host-list.ts:46-57、278-343
{
  "servers": [
    {
      "name": "linear",
      "url": "https://mcp.linear.app/mcp",
      "transport": "http",
      "credential": "cred_8f2c",
      "id": "3f9a1c2d-...",
      "workspaces": { "later": false, "on": ["repo-orca"], "off": [] },
      "sharedProcess": false,
      "agentsOff": ["codex"]
    }
  ],
  "agentFiles": { "cursor": true }
}
```

`transport` 字段在条目里其实不被信任：读的时候一律按"有没有 `url`"重算，`transport: 'url' in entry.server ? 'http' : 'command'`（`src/main/mcp-servers/mcp-host-list.ts:52`）。这是有意为之——外部手改文件写错 `transport` 不该影响行为。

### 3.4 读取：一次快照，附带版本号

```ts
// src/main/mcp-servers/mcp-host-list.ts:87-96
export async function readHostEntries(folder: string): Promise<HostList> {
  const snapshot = await readBotToolsSnapshot(folder)
  const read = withIds(botToolEntries(snapshot))
  if (!read.assigned) {
    return { entries: read.entries, file: snapshot.file }
  }
  await changeHostEntries(folder, (entries) => entries)
  const saved = await readBotToolsSnapshot(folder)
  return { entries: withIds(botToolEntries(saved)).entries, file: saved.file }
}
```

`withIds` 是这段代码里最朴素也最实用的一段：id 缺失、不匹配 `^[A-Za-z0-9_-]{8,64}$`、或重复，就发一个新的 UUID 并**立刻回写**（`src/main/mcp-servers/mcp-host-list.ts:60-75`）。注释把动机写明了："Every entry with a unique id; one missing or repeated (an edit outside Orca) gets a new one."（:59）

为什么要 id 这层间接？因为 `name` 是用户可见、可改的，而设置页的开关、终端 pane 的 fingerprint、登录态、凭据都引用某条 server。用 name 做键，一次改名就把这些引用全打断。`updateMcpServer` 因此要带着 `rename: { from, to }` 去写，让写事务顺手把 credential 的键也搬过去（`src/main/mcp-servers/mcp-host-list.ts:239-243`）。

`readRawBotToolsSnapshot` 的错误策略也写在同一个文件里：文件不存在按空清单处理；文件非法、server 不合 schema、或出现重名，抛一句可直接给用户看的话——"The bot tools file is invalid. Repair it before editing tools."（`src/main/bots/bot-tools-snapshot.ts:46-52`）。这里选择抛而不是自行修复，因为一份解析不了的文件再写一遍就是数据丢失。

version 是懒算的：

```ts
// src/main/bots/bot-tools-snapshot.ts:61-67（注释与算法）
// A header-only edit keeps the file and its credential id, so the saved values count too
version = sha256(text + botToolCredentialsFingerprint(folder, credentialIds))
```

把凭据指纹也算进去，是因为改一个 header 的值不会改动文件本身（值在系统凭据存储里），只改文件会漏掉"值变了"这件事。

### 3.5 写入：三条并发防线

第一道是乐观锁。`updateMcpServer` 收一个 `version`，写事务里再算一次，不等就抛：

```
mcp_server_stale: 'This server changed since the editor opened. Reopen it before saving.'
```

（`src/main/mcp-servers/mcp-host-list.ts:225-230`）

第二道是"只写差异"。`setMcpServerWorkspaces` 带 `base` 时做三方合并，注释说"only what the editor changed is written, so a save from another client since then survives"（:298-300）。合并之后还要再 `parse` 一次，因为"a merge past the schema's caps would read back as on nowhere"（:311）——workspace 白名单有 1000 条上限，合并可能把它撑破，撑破之后整条 server 会被读成"哪儿都不开"。

第三道是把"同时翻两个开关"关进同一个事务。`changeMcpServerExtras` 的注释直说："Changes one server's extra keys inside the file's transaction, so concurrent switches don't drop each other."（:261）

### 3.6 热更新：三层版本

这是本文最需要说清楚的一节，因为"热更新"这三个字在 Orca 里是三种不同的东西。

**第一层，文件版本。** 任何写入都会让 `version` 变。它只用于"编辑器里的这份还是不是最新的"。

**第二层，host epoch。** 一个进程内 `Map<resolvedFolder, number>`：

```ts
// src/main/bots/bot-tools-revision.ts:7-27
const epochs = new Map<string, number>()
export function botToolsEpoch(folder: string): number { return epochs.get(key(folder)) ?? 0 }
export function advanceBotToolsEpoch(folder: string): void {
  epochs.set(key(folder), botToolsEpoch(folder) + 1)
}
export function botToolsRevision(version: string, epoch: number): string {
  return createHash('sha256').update(`${version}\0${epoch}`).digest('hex')
}
```

epoch 只在两件事之后 +1：Orca 自己写完了清单、或者一次登录真的完成了（注释：never for one still pending or failed，:15）。为什么还要 epoch，而不是直接比 `version`？因为"外部编辑器改了文件"这件事不应该悄悄改变已经跑到一半的会话的工具集——它会在下一次启动时被读到，而不是让正在跑的会话半路换工具。这条理由在 `terminal-mcp-launch.ts:118` 有正面表述："Fresh for each count: an edit made outside Orca moves no epoch, and a restart stops agents on it."

**第三层，终端 fingerprint。** 每个 pane 启动时算一次：把它拿到的 servers、env，以及它背后 `orca mcp exec` 桥的定义一起序列化后 sha256（`src/main/mcp-servers/terminal/terminal-mcp-launch.ts:76-82`）。用途只有一个是非判断：现在再算一遍，如果和当初不同，就说"这个 pane 重启有用"；相同则说明重启也是白搭，别再劝用户。

三层之外还有一个容易被误认成缓存的物件：`fingerprint` 对"全被 agent 自己同名 server 压住"的情形记 `null`，理由写在 `terminal-mcp-launch.ts:242`："Every offered server is shadowed by the agent's own config, so no stale fingerprint is recorded."记 null 表示"不是这套配置的问题"，避免一个永远不可能重启出结果的 pane 被反复提示。

### 3.7 读不到清单的时候

```ts
// src/main/mcp-servers/mcp-host-list-launch.ts:77（注释）
// A broken list never stops a chat starting
console.warn('[mcp-servers] the host list could not be read; this session starts without it', error)
```

`hostServersFor` 返回 `undefined` 而不是抛（`src/main/mcp-servers/mcp-host-list-launch.ts:54-84`），调用方把它当成"这次没有"处理。同一段里还有一个读序上的讲究：

```ts
// src/main/mcp-servers/mcp-host-list-launch.ts:59-64（注释与顺序）
// Read before the list: a write in between makes this launch look stale, never current
const epoch = botToolsEpoch(folder)
const list = await readMcpHostList(folder)
```

先读 epoch 再读列表，是为了让"读列表期间发生的写入"表现为"这次启动看起来旧了"，而不是"看起来是新的"。前者只会让下一轮多一次重启判断，后者会让新工具被漏掉而且永远发现不了。

### 3.8 每个 agent 自己的 MCP 文件

除了 relay，Orca 还有一条路：直接把 server 写进 agent 自己的配置文件（Cursor 的 `~/.cursor/mcp.json`、Grok 的 TOML 等）。这条路要求用户单独授权，授权状态存在清单文件的顶层 `agentFiles`：

```ts
// src/main/mcp-servers/mcp-host-list.ts:98-102
/** The file's `agentFiles`: which agents' own MCP file the user let Orca keep its servers in. */
export function agentFilesOf(file: Readonly<Record<string, unknown>>): McpAgentFiles {
  const stored = AgentFilesSchema.safeParse(file.agentFiles).data ?? {}
  return mcpAgentFilesFrom((agent) => stored[agent] === true)
}
```

可写的 agent 集合是四个：`MCP_FILE_AGENTS = ['grok', 'cursor', 'droid', 'antigravity']`（`src/shared/mcp-servers/mcp-servers.ts:75`）。注意这份名单比"能接收 server 的 agent"名单短得多——后者有十个（同文件 :55-66）。差异的原因不是能力，而是"这家 CLI 愿意让第三方往它的全局文件里写"。

写入侧的同步器订阅清单变更：

```ts
// src/main/mcp-servers/agent-files/mcp-agent-file-sync.ts:337
const stop = onMcpHostListChanged(() => void run())
```

而广播器本身极简，还顺手写了一句测试友好的注释：

```ts
// src/main/mcp-servers/mcp-host-list-changes.ts:1-2
// Tells this host's own followers (the agent-file sync) that its MCP server list changed, beside the
// clients the runtime tells. Nothing listens until a host starts the sync, so tests write no files.
```

这里有一个设计取舍：为什么是进程内事件，而不是 `fs.watch`？因为清单的写入方只有 Orca 自己（`changeBotToolEntries` 是唯一入口）。文件监听会带来两个额外问题——自己写自己的抖动、以及跨平台的 inotify 限额——而换来的只是"手改文件也能被感知"，这恰好是 epoch 机制主动放弃的能力。

## 四、连接生命周期

### 4.1 五种递送形态

决定形态的代码在 `SessionMcpTools.for` 里，判据顺序如下（`src/main/mcp-servers/session-mcp-tools.ts:82-170`）：

| 条件 | 形态 | agent 侧看到什么 |
| --- | --- | --- |
| 有保存 headers，或有 Orca 登录态 | relay | `http` + loopback URL + `Authorization: Bearer <token>` |
| command server 且勾了 sharedProcess | 共享子进程 | 同一个 loopback URL，背后是常驻子进程 |
| command server，未勾共享 | 直跑 | `command`/`args`/`env` 原样给 CLI，由 CLI 自己 spawn |
| 在终端 pane 里启动（非会话） | adapter | 每家 CLI 各自的启动参数或临时配置文件 |
| server 在这次会话里被关掉 | 空 | 一个答 0 个工具的 server，不报错 |

最后一行是 `orca mcp connect` 桥的行为，注释解释了为什么：

```ts
// src/main/mcp-servers/agent-files/mcp-connect-bridge.ts:1-3
// `orca mcp connect`'s stdio side: the agent starts it as an MCP server and it becomes the host's
// server (its HTTP address, through Orca's relay when Orca holds the sign-in, or its command). A
// server that's off for the session answers as one with no tools and stays up, so the agent never
// shows it failing.
```

这条注释点出一个真实的坑：MCP 客户端对"连不上"的处理普遍很吵（Claude 会打红字、Codex 会重试、Cursor 会弹提示）。在"用户临时关掉一个 server"这种正常场景下，这些噪音全是误报。所以桥宁可假装自己是个健康的、零工具的 server。`serveNoTools` 就是这 18 行（`src/main/mcp-servers/agent-files/mcp-no-tools-server.ts`）。

### 4.2 relay 的时序

一次 relay 调用从 agent 发起，到上游回包，中间要过五道闸。下图是一次正常调用（`src/main/bots/tool-relay/bot-tool-relay.ts:162-334`）：

```mermaid
sequenceDiagram
    participant A as agent CLI
    participant R as botToolRelay (127.0.0.1:0)
    participant G as grants (token 作用域)
    participant U as 上游 MCP server
    A->>R: POST /<token>/<serverId> (Mcp-Session-Id?)
    R->>R: Origin 必须缺失；方法只许 POST/GET/DELETE
    R->>G: bearer 解析，取 host 作用域
    G-->>R: 无 token 或已撤：401/404
    R->>R: RelayAdmission 限流
    R->>R: 比对 session 身份（adopt 或拒绝）
    R->>U: 带上保存的 headers 或签名的 token
    U-->>R: 401 且是 Orca 的 bearer：换 token 重试一次
    U-->>R: 3xx：拒绝转发
    U-->>R: 正常流
    R-->>A: 原样流回，记下 Mcp-Session-Id
```

图里每一步都有对应代码，其中三个判断值得单独看。

**Origin 检查。** `req.headers.origin !== undefined` 直接 403，理由是：

```
// src/main/bots/tool-relay/bot-tool-relay.ts:166-169
// A browser page can reach loopback too; Orca's agents send no Origin
```

这是一条真正有效的 DNS rebinding 防御，因为它不依赖 token 强度——浏览器发起的跨源请求一定带 `Origin`，而 agent 的 HTTP 客户端不会。

**会话身份。** relay 记住"这个 MCP session 是在哪个上游会话身份下建立的"（`sessions: BoundedMap(1_000)`，注释"Which upstream session identity an MCP session was made under, so a changed one starts over"，:46）。当身份变了（比如用户换了账号、或者从 headers 切到登录态），旧 session 一律按会话已结束处理：

```
// src/main/bots/tool-relay/bot-tool-relay.ts:294-300 的判定
known === undefined ? answer.bearer !== undefined : known !== answer.session
```

读懂这行需要知道两种 server 的差别：**用保存 headers 的 server**，上游不认识任何 session，所以第一次见到的 `Mcp-Session-Id` 直接采纳（adopt）；**用 Orca 登录态的 server**，session 是绑定到具体 token 的，绝不能采纳陌生的 id。注释把后果写明了："Saved headers adopt an unknown session; a sign-in never does, so ended sessions can't return."

**上游 401 的两种含义。** relay 拿到的 401 有两种可能：token 过期了，或者上游根本不认这个 token。处理是"换一次新 token 重试"，第二次还 401 就判定为需要重新登录（:301-312）。注释："A token fresh from the app was refused too: only a new sign-in helps."

### 4.3 `orca mcp connect` 桥的握手与重连

桥是唯一一处真的"冒充 MCP server"的代码：agent 把 `orca mcp connect` 当 stdio server 启动（`src/cli/mcp/mcp-connect.ts`），桥再把每一条消息转成 HTTP 请求打到 relay（`src/main/mcp-servers/agent-files/mcp-http-bridge.ts`）。它要处理的事情比 relay 多，因为它有连接状态。

```ts
// src/main/mcp-servers/agent-files/mcp-connect-bridge.ts:21-46
export async function bridgeMcpServer(connect, version, runCommand, cwd = process.cwd(), options = {}) {
  const connection = await connect()
  if (!connection.on) {
    await serveNoTools(version)
    return 0
  }
  if ('command' in connection) {
    return await runCommand(connection, cwd, options)
  }
  const bridge = new HttpBridge(new StdioServerTransport(), connection, connect, undefined, undefined,
    options.normalizeArrayItems === true)
  await bridge.run()
  return 0
}
```

注意 `connect` 是个函数而不是一个值：桥可以重新解析"这个 server 现在应该连哪儿"——地址变了（relay 换端口）、账号换了（token 换了）都能自愈，不需要 agent 重启。

重连判据只有一条，写在协议文件里：

```ts
// src/main/mcp-servers/agent-files/mcp-http-bridge-protocol.ts:82-87
export function neverReachedServer(error: unknown): boolean {
  // 401/403/404 与 ECONNREFUSED 才算"从没到过 server"；其余一律可以重连
}
```

三个超时常量（同文件 :29-32）：`HANDSHAKE_TIMEOUT_MS = 30_000`、`TERMINATE_SESSION_TIMEOUT_MS = 2_000`、`RECONNECT_ID = 'orca-reconnect-'`。

`RECONNECT_ID` 是个细节活：桥断线重连时，如果原封不动重放 `initialize`，上游会当成第二个会话；所以重连用的请求 id 带一个可识别前缀，让它既能被上游当新会话处理，又能在回包里被认出来是"我这次重连"。这一点在 CLI 之间差异很大（有的 CLI 会缓存 `initialize` 结果，有的不会），所以桥选择不依赖 CLI 的配合。

### 4.4 共享子进程：一个进程服务多个会话

这是最难的一块，因为要把"一个 stdio 子进程"伪装成"每个 agent 会话一个独立的 MCP server"。

```ts
// src/main/mcp-servers/shared-process/shared-mcp-session.ts:57-75
const transport = new StreamableHTTPServerTransport({
  sessionIdGenerator: () => randomUUID(),
  onsessioninitialized: ...
})
// tools/list 请求命中时，在 fallbackRequestHandler 里做数组补叶
if (normalizeRequestIds.has(id)) { normalizeMcpToolsListResultAsync(...) }
```

初始化握手交给官方 SDK 客户端，但有一个硬性校验：

```ts
// src/main/mcp-servers/shared-process/shared-mcp-peer.ts:48-50
if (!SUPPORTED_PROTOCOL_VERSIONS.includes(result.protocolVersion)) {
  throw new Error(`the server speaks MCP ${result.protocolVersion}, which Orca doesn't`)
}
```

这条校验的存在说明一件事：共享子进程这条路会解析协议版本，而 relay 那条路完全不解析。差别来自风险：共享子进程要复用同一个连接给多个会话，版本不兼容时错误会被放大成"所有会话都坏"，所以宁可在握手时就失败。

生命周期参数（`src/main/mcp-servers/shared-process/shared-mcp-process.ts`）：

| 常量 | 值 | 出处 |
| --- | --- | --- |
| `START_TIMEOUT_MS` | 120_000 | :46 |
| `CALL_TIMEOUT_MS` | 30 分钟 | :48 |
| `STOP_GRACE_MS` | 2_000 | :49 |

停止是"先礼后兵"：`child.stop()` 发出后等 `STOP_GRACE_MS`，然后整棵进程树强杀（`setTimeout(() => void forceTerminateProcessTree(child), STOP_GRACE_MS).unref()`，:187）。`unref()` 让这个定时器不会拖住进程退出——对一个"马上要退出"的 Electron 主进程来说，这是必需的。

### 4.5 SSE 的缺席

对外只支持两种传输，这是**明确的选择**，不是没做完：

```ts
// src/main/mcp-skills/mcp-skills-client.ts:15-24
type McpSkillsServer = { stdio: ... } | { http: ... }
```

翻译层对 SSE 的拒绝写在两处：

```ts
// src/shared/mcp/agent-mcp-config-entry.ts:211-214
// Gemini reads a bare `url` as SSE; Orca's servers speak streamable HTTP only
if (dialect === 'gemini' && type !== 'http') return null
```

`return null` 的语义是"这一条 Orca 跑不了，别导入"（注释 :280-283：Null when Orca can't run the entry exactly as its agent does）。同一个函数还拒绝另外两类：值里带 `${VAR}`、`{env:X}`、`{file:X}` 这类替换语法的（Orca 无法保证两边的展开结果一致），以及带 per-tool approval 的（Cline/Roo 那种，:215-222）。

唯一出现 `text/event-stream` 的地方是技能客户端的 HTTP 头：

```ts
// src/main/mcp-skills/mcp-skills-client.ts:232-257
// Accept 同时给 application/json 与 text/event-stream；只有回包 content-type 含 text/event-stream
// 才走 sseAnswer，否则按普通 JSON 解析
```

这是 MCP 2026-07-28 版规范里"服务端可以就一个请求回 SSE 流"的那条，不是旧版 SSE 传输。两者容易混，`mcp-skills-sse.ts` 的 90 行只做后者——按 `\n\n` 切事件、只读 `data:` 行、用 id 匹配，超过 `maxBytes` 抛 "The server's answer is too large."（`src/main/mcp-skills/mcp-skills-sse.ts:56-59`）。

## 五、工具发现与缓存

### 5.1 谁在拉 `tools/list`

agent CLI。Orca 没有"启动时先拉一遍工具清单存起来"的代码，所以也就不存在"工具清单缓存"这种东西。这解释了为什么设置页只展示 server 连不连得上，不展示"这个 server 有几个工具"——那个数字只有 CLI 知道，而且每个 CLI 有自己的缓存策略。

### 5.2 Orca 在字节流里做的唯一一件事

`tools/list` 出现在 JSON-RPC 流里，Orca 需要知道"哪个响应是 `tools/list` 的响应"，才能对它动手。做法是记请求 id：

```ts
// src/shared/mcp-servers/mcp-tools-list-jsonrpc.ts:81-94
export function toolsListRequestIds(payload): (string | number)[]  // 挑出 method === 'tools/list' 的 id
```

拿到 id 之后，只改 `result` 字段，其余原样返回（copy-on-write，:29-52）。要改的内容就是补 `items`：

```ts
// src/shared/mcp-servers/mcp-array-items-schema.ts:1-7
// Normalizes MCP tool JSON schemas so every array-typed node has a typed `items` schema object,
// preventing Gemini / Antigravity 400 INVALID_ARGUMENT ("items: missing field") rejections.
const MAX_SCHEMA_DEPTH = 64
const NODES_PER_SLICE = 512
const FALLBACK_ITEMS = { type: 'string' }
```

这里有三个工程细节值得记：

1. **有上限。** 深度 64、每片 512 节点（:5-7）。MCP server 可以返回任意深的 JSON Schema，一个递归炸开的 schema 会把主进程卡死。
2. **有异步版。** `normalizeNodeGen` 是生成器，异步版每片 `setImmediate` 并检查 `signal`（:260-279）。同步版给 CLI 用（`orca mcp stdio-bridge`，`src/cli/mcp/mcp-stdio-bridge.ts:66-69`），异步版给主进程用。
3. **补的值有讲究。** 缺 `items` 时补 `{ type: 'string' }`；元组 `items: []` 从同位元素推（`fallbackItemsFromTuple`，:58-83），同构原始类型保留成 `{ type: 'number' }`；`additionalItems === false` 时顺手补 `maxItems`（:211-213）。

只在需要的时候做，也是刻意的：`normalize = launch.agent === 'antigravity'`（`src/main/mcp-servers/session-mcp-tools.ts:147`）。注释："Antigravity (Gemini) rejects array tool parameters without `items`; relayed servers normalize them."其它 agent 不吃这一套，就不多付这份 CPU。

### 5.3 三种"缓存"其实是版本号

| 名字 | 存在哪 | 生命周期 | 用来判断什么 |
| --- | --- | --- | --- |
| `version` | 文件内容的 sha256 | 每次写入 | 编辑器里的值是不是最新的 |
| `epoch` | 进程内 Map | 进程存活期间 | 这次启动之后有没有 Orca 自己写过 |
| `revision` | sha256(version + epoch) | 与聊天记录一起存 | 这个聊天当初拿的是哪一版 |
| `fingerprint` | sha256(servers + env + bridged) | 每个终端 pane | 重启这个 pane 有没有用 |

`revision` 的用处只有一个：聊天记录里存着它，下一轮比较当前值，不同就让这个聊天在下一次启动时重开（`src/main/bots/bot-tools-revision.ts:2-3`：a chat whose tools changed starts again at its next turn）。

判"要不要重开"的代码在 `session-mcp-launch.ts`，注释写得比代码长：

```ts
// src/main/mcp-servers/session-mcp-launch.ts:186-192
// Whether the bot's tools changed (reread, so edits made outside Orca count too), or a host-list
// server this session got, or would get now, did … an edit that isn't this session's moves the
// recorded epoch on instead
```

注意这里和 3.6 节的说法相反：这里**会**重读文件，所以"外部编辑也算"。两者不矛盾——3.6 说的是"正在跑的会话不换工具"，这里说的是"下一轮启动前重读一次，决定要不要重启"。epoch 只是用来区分"这次变化是我自己造成的还是别人造成的"。

还有一个 explicit 的妥协：

```ts
// src/main/mcp-servers/session-mcp-launch.ts:331-332
// A new server whose name the agent's own config already has restarts once; reading the agent's
// config every turn to spare it would cost more.
```

即：每轮都去读 agent 的配置文件，能省掉一次无用的重启，但那个读盘成本高于一次重启。这是一个典型的"用一次多余的重启换每轮的 IO"的取舍。

### 5.4 `tools/list` 变更感知：没有

全仓搜 `list_changed` 只命中 Orca 自己的 UI 事件（`tabListChangedAtByWorktree`、`agentListChanged` 之类），MCP 侧一条都没有。子进程那侧的通知处理器只做两件事：

```ts
// src/main/mcp-servers/shared-process/shared-mcp-process.ts:85-97
this.client.fallbackNotificationHandler = async (notification) => {
  // 1. 认 logging/setLevel 相关的日志级别，取最啰嗦的那个（shared-mcp-peer.ts:58-72）
  // 2. 其余通知广播给所有 agent 会话
}
```

也就是说，如果上游 server 发 `notifications/tools/list_changed`，Orca 会把它**原样广播**给每个 agent 会话，由各 CLI 自己决定要不要重拉。这是一个正确的偷懒：转发的语义是"我不知道这是什么，但它在原会话里出现过，就让它继续出现"。转发的代价是每个会话都会收到不属于自己的通知，收益是 Orca 不需要知道有几种通知类型。

文件级差异（用户改了清单）走的是另一条路：`noteMcpHostListChanged`（`src/main/mcp-servers/mcp-host-list-changes.ts:12-16`），订阅者目前只有一个（agent 文件同步，`mcp-agent-file-sync.ts:337`）。会话侧的感知完全靠 epoch 与 revision 的比对，不靠事件。

### 5.5 名字冲突：不做前缀，做让位

三个优先级，写在不同位置：

1. **bot 自己的 server 压 host 清单。** `const host = (sources.host?.servers ?? []).filter((server) => !ownNames.has(server.name))`（`src/main/mcp-servers/session-mcp-tools.ts:96`）。
2. **agent 自己配置里的同名 server 压 Orca 的。** `beside(taken)` 把撞名的丢掉，记进 `skipped`：

```ts
// src/main/mcp-servers/session-mcp-tools.ts:191-224（注释与判定）
// Without the host list's servers named like one of the agent's own (`taken`), which would merge
// into or shadow it; the agent's own server runs instead. A bot's own servers are kept.
const skipped = hostNames ∩ taken
```

3. **agent 之间不共享。** 每条 server 有 `agentsOff` 数组（`src/main/mcp-servers/mcp-host-list.ts:287-292`），Workspaces 有 `on`/`off` 白名单（`src/shared/mcp-servers/mcp-servers.ts` 的 `McpServerWorkspacesSchema`）。

为什么不做前缀（`orca__linear` 之类）？因为前缀会污染工具名，进而污染 agent 的提示词与用户的 muscle memory，而 MCP 的工具名本来就是 `mcp__<server>__<tool>` 这种由 CLI 决定的形状——Orca 再加一层前缀，最终名会变成三节。所以冲突用"让位"处理：谁更接近用户，谁赢。

只有一处确实做了名字净化，但那不是去重，而是合法性：

```ts
// src/shared/mcp/agent-mcp-config-entry.ts:69-80
// Orca's server names are narrower than agents' keys
export function mcpServerNameFromConfigName(name: string): string
```

把 `my.server`、`My Server` 这类在导入时收成 Orca 的 `BOT_TOOL_NAME_PATTERN` 允许的形状。

### 5.6 用户自己的工具过滤不能被冲掉

当 Orca 把 server 写进 agent 自己的文件时，要小心一件事：那个文件里可能有用户手写的 `disabledTools`。所以有一条专门的判别：

```ts
// src/shared/mcp/agent-mcp-bridge-entry.ts:21-33
export function hasMcpEntryToolRestriction(entry): boolean
// 认 disabledTools / disabled_tools / disallowedTools / excludeTools /
//    enabledTools / allowedTools / includeTools / tools
```

八个拼写是因为八家 CLI 各叫各的。`rawOrcaBridgeEntry` 在识别出"这是我们自己写的桥"时会把这些字段原样留住，"so delivery can keep its disable/filter intact"（`src/shared/mcp/agent-mcp-bridge-entry.ts:56-57`）。

"这是不是我们写的"的判据有三层（同文件 :94、:320-347）：

| 判据 | 内容 |
| --- | --- |
| 环境变量 | `env.ORCA_USER_DATA_PATH !== undefined` |
| 命令形状 | 匹配 `/(^|[\\/])orca(-[a-z]+)?(\.(cmd|exe))?$/i` |
| 命令行 | 含 `orca mcp connect` 或 `orca mcp exec` |

三层都失败就不认，宁可把一条用户自己手写的、长得像 Orca 的条目当成用户的——误判成"不是我们的"只会导致它被跳过，误判成"是我们的"会导致它被覆盖。

## 六、调用与失败

### 6.1 一次调用的路径

以 relay + HTTP 上游为例（`src/main/bots/tool-relay/bot-tool-relay.ts`）：

```ts
// src/main/bots/tool-relay/bot-tool-relay.ts:162-237（骨架）
const handle = (req, res) => {
  if (req.headers.origin !== undefined) return forbid(res)        // :166
  const match = relayToolPath(req.url)                            // :170
  if (!match) return notFound(res)
  if (!['POST','GET','DELETE'].includes(req.method)) return methodNotAllowed(res)
  const answer = kept.bearer(req)                                 // :184
  if (!answer) return unauthorized(res, 'This tool needs the bot’s Orca token.')
  if (hostScopeRevoked(answer)) return notFound(res, 'This token has no such tool.')
  if (!admission.admit(...)) return tooMany(res, 'Too many tool calls at once.')
  res.on('close', () => { if (!res.writableEnded) abort.abort(AGENT_LEFT) })  // :210
  if (match.process !== undefined) return processes.handle({...})  // :226
}
```

注意 `res.on('close')` 那段：它把"客户端走了"变成一次 abort，这是整个取消机制的源头。没有它，一个已经断开的 agent 调用会继续把上游的流读进内存。

### 6.2 超时表

| 场景 | 值 | 出处 |
| --- | --- | --- |
| 共享子进程启动 | 120 秒 | `shared-mcp-process.ts:46` |
| 共享子进程单次调用 | 30 分钟 | `shared-mcp-process.ts:48` |
| 共享子进程停止宽限 | 2 秒 | `shared-mcp-process.ts:49` |
| 桥的上游握手 | 30 秒 | `mcp-http-bridge-protocol.ts:29` |
| 桥的会话终止 | 2 秒 | `mcp-http-bridge-protocol.ts:31` |
| relay 请求整体 | 5 秒 | `bot-tool-relay-fronts.ts:27` |
| relay 慢 header | 10 秒 | `bot-tool-relay.ts:132` |
| relay 请求体（流式） | 不设限 | `bot-tool-relay.ts:132` |
| 技能回包上限 | 6 倍技能正文 + 1MB | `mcp-skills-client.ts:54` |

30 分钟这个数字值得单独说：MCP 工具里确实存在"跑一次十几分钟"的（构建、迁移、爬取）。把它设成 30 秒会让这些工具永远失败，设成无限又会让挂死的调用永远占着连接。30 分钟是一个"人还能等"的上界。

`requestTimeout = 0` 配 `headersTimeout = 10_000` 是同一思路的精确版：

```
// src/main/bots/tool-relay/bot-tool-relay.ts:132
// Streams stay open as long as the tool keeps them; only slow request headers are cut
```

### 6.3 取消

两个中止原因 Symbol（`src/main/bots/tool-relay/bot-tool-relay.ts:23-24`）：`AGENT_LEFT`（agent 断了）与 `CREDENTIAL_ENDED`（凭据被撤了）。失败处理分三种（:239-262）：

```ts
// src/main/bots/tool-relay/bot-tool-relay.ts:239-262（判定顺序）
if (reason === AGENT_LEFT || res.headersSent) { res.destroy(); return }
if (reason === CREDENTIAL_ENDED) { return notFound(res, SESSION_ENDED) }   // 404
return badGateway(res, 'Orca couldn’t reach this tool’s server.')          // 502
```

第一条的注释是整篇里最该记住的一句：

```
// src/main/bots/tool-relay/bot-tool-relay.ts:247
// A stream that started is cut, never replayed: the call may already have run.
```

MCP 的工具调用没有幂等约定。重放一个已经开始流式返回的调用，在某些 server 上等于执行两次。所以 Orca 的选择是"宁可让调用方看到一个截断的流，也不重试"。

### 6.4 错误映射

relay 自己回的错误信封，刻意做成 SDK 自家的形状：

```ts
// src/main/mcp-servers/shared-process/shared-mcp-http-answers.ts:15-28
export function answerNoSession(res) { answer(res, 400, -32000, 'Bad Request: Mcp-Session-Id header is required') }
export function answerSessionGone(res) { answer(res, 404, -32001, 'Session not found') }
export function answerParseError(res) { answer(res, 400, -32700, 'Parse error') }
```

`answerNoSession` 的注释说明了用意："Anything but initialize without a session (an agent's `server/discover` probe, say), which agents take as 'initialize first'."（:15-16）——即用 SDK 的原话回答，agent 侧的 SDK 才能正确识别并重试握手。

面向用户的错误码是另一套，九个：

```
MCP_SERVER_TYPED_FAILURE_CODES（src/shared/mcp-servers/mcp-servers.ts:168-178）
```

加上 `McpServersError` 的业务码：`mcp_server_gone`、`mcp_server_name_taken`、`mcp_server_stale`、`mcp_server_not_command`（`src/main/mcp-servers/mcp-host-list.ts:41-44`、:226-234）。这些是能直接给用户看的中文语境文案的来源。

agent 级的问题（"这个 agent 整体拿不到清单"）单独一套，只有三种：

```ts
// src/main/mcp-servers/mcp-agent-problems.ts:5-8、:35-43
const CLAUDE_BLOCKED = { kind: 'blocked', detail: 'Blocked by your organization’s Claude settings' }
// 其余是 { kind: 'terminal-off', detail }
```

`noteClaudeMcpConfigRefused` 的来源很具体：Claude 的组织托管设置可以禁止 `--mcp-config`，此时 CLI 会直接退出。Orca 记住这个结果并让设置页显示"被组织策略拦了"，而不是显示一个连不上的 server（:14-20）。

### 6.5 三类失败对 agent 的呈现

| 失败 | agent 看到什么 | 为什么 |
| --- | --- | --- |
| server 在这次会话被关掉 | 一个 0 工具的 server | 不让用户看到自己的开关造成红字 |
| relay 不可达 | tool call 报错 | 真的坏了，必须可见 |
| 凭据被撤 | 404 + "This tool's session ended. Start a new one." | 引导重开而不是重试 |

## 七、安全边界

### 7.1 保存值不进 argv、env、config

这条是整个设计的核心约束，头注释原话：

```ts
// src/main/mcp-servers/session-mcp-tools.ts:1-4
// A session's MCP servers as its agent CLI gets them … A server with saved headers or Orca's own
// sign-in becomes Orca's relay address plus a token, so no saved value reaches the CLI's argv, env
// or config, and so does a command server Orca runs once for every session.
```

为什么这条这么重要？因为 agent CLI 的 argv 会进进程表（同机任何进程可见），env 会被子进程继承（可能被写进日志、shell snapshot、崩溃报告），config 文件会被备份、被同步、被贴进 issue。三种泄漏面，只要有一个就够。

两个 CLI 连 token 都不拿明文：

```ts
// src/main/mcp-servers/session-mcp-tools.ts:134-145
// Claude and Pi expand `${VAR}` in a server's headers, so their config names only the variable
const ENV_REFERENCING_AGENTS = new Set(['claude', 'pi'])
const authorization = referencesEnv ? `Bearer \${${tokenName}}` : `Bearer ${token}`
```

Codex 更特殊，它连 env 都不该拿到：

```ts
// src/main/mcp-servers/session-mcp-tools.ts:159-160
// Codex saves its own env into shell snapshots on disk, so only the commands it runs get the token
const commandsOnly = launch.agent === 'codex' && launch.terminal !== true
```

`commandsOnly` 的语义是：token 只进 `commandEnv`（`SessionMcpTools` 的字段之一，注释"Added to the environment of the commands the CLI runs, not the CLI's own"，:57-58），不进 CLI 自己的 env。这样即使 Codex 把 env 写进 shell snapshot，里面也没有 token。

### 7.2 只能走 loopback，且要绕开代理

relay 只听 `127.0.0.1`，端口是 0（随机）：

```ts
// src/main/bots/tool-relay/bot-tool-relay.ts:126-148
const server = createServer(...)
server.requestTimeout = 0
server.headersTimeout = 10_000
server.listen(0, '127.0.0.1')
server.unref()
```

反过来的问题是：agent CLI 可能把 loopback 请求发进代理。所以要在 env 里补 `NO_PROXY`：

```ts
// src/main/mcp-servers/session-mcp-tools.ts:236-243、:253
// Both CLIs send loopback calls into HTTP(S)_PROXY unless NO_PROXY names loopback.
const LOOPBACK_HOSTS = ['127.0.0.1', 'localhost', '::1']
```

两种拼写都写（`NO_PROXY` 与 `no_proxy`），并且保留用户自己的条目——这一步是合并而不是覆盖，因为覆盖会让用户原本的代理例外失效。

### 7.3 权限从哪来

三层，逐层收窄：

| 层 | 授权动作 | 落在哪 |
| --- | --- | --- |
| 开关 | 用户可以按 agent、按 workspace 关掉某条 server | `agentsOff`、`workspaces` |
| token 作用域 | 签发时限定 host 或某个 bot，加文件夹列表 | `relay.grant(...)`（`session-mcp-tools.ts:123-132`） |
| 撤销 | 关掉即撤，撤后旧 token 变 404 | `bot-tool-relay-grants.ts` |

`grant` 的第一个参数是身份：

```ts
// src/main/mcp-servers/session-mcp-tools.ts:123-127
relay.grant(launch.bot?.botId ?? MCP_HOST_LIST_RELAY_OWNER, folders, {...})
```

没有 bot 的会话（终端、host 自己的聊天）用 `MCP_HOST_LIST_RELAY_OWNER` 这个合成身份。这样"主机清单"在 relay 眼里就是"一个特殊的 bot"，作用域逻辑不用分叉。

撤销的时序有一个专门的讲究，写在会话启动路径里：

```ts
// src/main/mcp-servers/session-mcp-launch.ts:129
// Re-check opt-in and revocation right before granting so a concurrent disable cannot be undone
```

先授权后检查的写法会有一个时间窗：用户点了"关掉"，但一个并发启动的会话刚好在窗口里拿到 token，于是关掉的操作看起来没生效。所以在 grant 之前再查一次。

### 7.4 没有逐次确认

MCP 工具调用不弹确认框。原因是结构性的：调用发生在 agent CLI 里，Orca 只是中间人，看不到"这一次要写文件"这件事——它看到的是 `tools/call` 的字节，而且（在 relay 里）连方法名都不解析。

那用户的控制点在哪？三个：

1. 启动前决定哪些 server 开着（按 agent、按 workspace）。
2. 决定哪些值存在 Orca 里（保存的 headers、登录态），从而决定哪些值走 relay 而不是进 CLI 的配置文件。
3. agent 自己的权限模型照旧生效——Orca 不绕过它，也不替它做决定。

第三条值得强调：Orca 的 relay 只是换了个地址，agent 那边"允许不允许调用这个工具"的判断完全没变。这是它敢做透明中继的前提。

### 7.5 重定向不放行

```ts
// src/main/bots/tool-relay/bot-tool-relay.ts:313-319
// The tool's server redirected; Orca won't send its saved values elsewhere.
```

一个 302 就足以把带着保存 headers 的请求引到攻击者的服务器上。所以 relay 把 3xx 当成错误，而不是跟随。这条规则对 MCP 来说成本很低——正经的 MCP server 不做重定向。

### 7.6 插件的 server 是只读的

插件可以贡献 MCP server 条目，但用户不能编辑或单独删除它们：

```ts
// src/main/mcp-servers/mcp-plugin-server-mark.ts:33
assertNotFromPlugin(extras)
```

理由写在 `removeMcpServer` 的注释里：

```
// src/main/mcp-servers/mcp-host-list.ts:248-249
// Removing a server Orca signs in to revokes that sign-in with it (bot-tools-file's write). A
// plugin's server goes only with the plugin, or the next sync would bring it back.
```

即：允许删会造成"删了又回来"的诡异循环，用户会以为删除失败。所以删除按钮对插件 server 直接不显示，代码层再断言一次。

### 7.7 WSL 的方向性

WSL pane 需要把 Windows 侧的变量传进去，但只单向：

```ts
// src/main/mcp-servers/terminal/terminal-mcp-launch.ts:296-302
if (wsl) {
  // 只加 `/u` 后缀的键，让变量只在 Win32 到 WSL 的方向生效
  addWslEnvKeys(input.env, Object.keys(added).map((key) => `${key}/u`))
}
```

注释（:297）说明目的是"inline configs/tokens never leak back to Windows children"。方向性在这里不是洁癖：WSL 里的进程可以启动 Windows 的 exe，如果不加方向限制，WSL 侧看到的 token 会被它启动的 Windows 子进程继承。

## 八、坑：源码注释里写明的限制

以下每一条都是作者预判过、并且在注释里留了话的。

**1. 关掉的 server 要装成健康。** 见 4.1。`mcp-connect-bridge.ts:1-3`。

**2. 已经开始流的调用不能重放。** 见 6.3。`bot-tool-relay.ts:247`。

**3. 头文件改了文件版本也要变。** 值在凭据存储里，文件字节没变，但"值变了"必须让 version 变，否则编辑器的乐观锁形同虚设。`bot-tools-snapshot.ts:61`。

**4. workspace 合并可能撑破 schema 上限。** 撑破之后整条 server 会读成"哪儿都不开"，所以合并完要再 parse 一次。`mcp-host-list.ts:311`。

**5. 每轮读 agent 配置太贵。** 宁可让一个被同名压住的 server 触发一次无用重启。`session-mcp-launch.ts:331-332`。

**6. 外部编辑不推 epoch。** 否则已经跑起来的会话会在半路换工具。`terminal-mcp-launch.ts:118`。

**7. 全被压住时 fingerprint 记 null。** 否则会反复劝用户重启一个不可能有结果的 pane。`terminal-mcp-launch.ts:242`。

**8. 两个 LRU 而不是一个。** "chats that launched with no server can't evict the ones that launched with some"——零工具的聊天占满了缓存，会把有工具的挤掉。`session-mcp-launch.ts:302`。

**9. 命名空间会变成三节。** 不做前缀的理由见 5.5，代价是冲突时用户看不到"被谁压住了"，只能在设置页看到 `skipped`。

**10. 一个 header 编辑就可能让上游会话失效。** 改 header 后 `known !== answer.session`，所有旧 session 按已结束处理，agent 会连续吃到 404。这是正确行为，但用户体感是"改了个 header 就全断了"。

**11. Gemini 的 `url` 等于 SSE。** 不显式写 `type: 'http'` 的 Gemini 条目在 Orca 里跑不了，只能拒绝导入（`agent-mcp-config-entry.ts:211-214`）。这也是 Orca 不支持 SSE server 的最直接后果。

**12. 数组补叶只在 antigravity 上开。** 其它 agent 不吃这套，开了只是白烧 CPU。`session-mcp-tools.ts:147`。

**13. Codex 的 token 只能进命令行环境。** 因为 Codex 会把 env 写进 shell snapshot（`session-mcp-tools.ts:159-160`）。这意味着 `commandEnv` 这条通路是专为 Codex 存在的。

**14. 技能回包要留 6 倍余量。** JSON 转义最坏能把一个字节膨胀成 `\u00XX` 六个字符（`mcp-skills-client.ts:54`）。按正文长度设上限会误杀。

**15. 网关类失败只剩一句笼统话。** 502 的文案是固定的 "Orca couldn't reach this tool's server."，哪怕上游其实给了具体原因——因为把上游的错误文本原样透传，会把可能含内网地址的信息露给 agent。

## 九、这次没在源码里确认的部分

以下内容只读到文件名与行数，没有读正文，笔记里也没有据此下结论：

| 文件 | 行数 | 未确认的问题 |
| --- | --- | --- |
| `src/main/mcp-servers/session-mcp-at-rest.ts` | 327 | 静止会话（窗口关了但会话还在）怎么表示工具集，是否复用 `SessionMcpTools` |
| `src/main/mcp-servers/mcp-plugin-server-sync.ts` | 218 | 插件 server 的同步时序、冲突时谁赢 |
| `src/main/mcp-servers/mcp-host-list-health-checks.ts` | 83 | "健康检查"是探活还是配置合法性 |
| `src/main/mcp-servers/mcp-server-set-key-secret.ts` | 147 | 密钥写入的重试与失败回滚 |
| `src/main/mcp-servers/terminal/terminal-mcp-delivery.ts` | 174 | `cliRefusal` 怎么判断旧版 CLI、临时文件何时删 |
| `src/cli/mcp/mcp-stdio-array-items-bridge.ts` | 308 | CLI 侧如何在流式转发里插入补叶而不破坏分帧 |
| `src/main/mcp-skills/mcp-skills-listing.ts` | 239 | 技能列表怎么从 MCP 资源映射到内部模型 |

另外两处属于"我读了但没读全"：

- `src/main/mcp-servers/agent-files/mcp-http-bridge.ts`（330 行）只读了骨架与几个关键分支，它的重连状态机（哪些消息在重连后重放、哪些丢弃）没有逐行读。
- `src/main/mcp-servers/shared-process/shared-mcp-processes.ts`（306 行）只读了注册表结构，限额数值与回收策略没有确认。

还有一个结论是推断而非读到的：**"Orca 不支持 SSE 传输的 server"** 这个说法，依据是 `McpSkillsServer` 只有两种形状、`agent-mcp-config-entry.ts` 对非 http 的 Gemini 条目返回 null、以及全仓没有 `SSEClientTransport` 的引用。这三条合起来足以支撑，但不是"代码里有一行写着不支持"。

## 十、自检问题

<details><summary>1. 仓库根的 `.mcp.json` 和 Orca 自己启动 server 用的清单，是什么关系？</summary>

没有关系，是两条完全独立的路。

`.mcp.json` 属于"仓库配置四候选"（`src/shared/mcp/configuration/mcp-config.ts:44-69`），只读、只用于设置页展示与导入，产物是 `McpServerSummary` 这种展示用的窄结构（:26-34）。Orca 从不按它启动 server。

真正驱动启动的是 `<userData>/mcp-servers/.orca/bot-tools.json`（`src/main/mcp-servers/mcp-host-list-folder.ts:5`、`src/main/bots/bot-tools-path.ts`），读写走 bot-tools 的事务层，字段比 `.mcp.json` 多得多（`id`、`agentsOff`、`workspaces`、`sharedProcess`、`agentFiles`）。

判据很简单：谁被 `SessionMcpTools.for` 消费，谁才是运行源（`src/main/mcp-servers/session-mcp-tools.ts:82-170`）。而 `mcp-config.ts` 的产物连 `SessionMcpTools` 的字段都凑不齐。

</details>

<details><summary>2. 为什么 host 清单要复用一个"bot 的"文件格式，而不是自己一套？</summary>

因为下游三套存储都以"文件夹"为键：凭据存储、token 签发、relay 地址缓存。头注释直接说了这一点：

```
// src/main/mcp-servers/mcp-host-list.ts:1-3
// … so its saved headers, sign-ins and relay addresses key by that folder exactly as a bot's do.
```

复用的收益是把 host 变成"一个没有 botId 的 bot"：`relay.grant(launch.bot?.botId ?? MCP_HOST_LIST_RELAY_OWNER, ...)` 这一行（`session-mcp-tools.ts:123-127`）就是全部适配成本。如果另起格式，三套存储各要一套新键规则，且"同一个 server 既是 bot 的又是 host 的"这种情形会出现两份值。

代价是 host 清单必须容忍 bot 侧那些它用不到的字段，并且要遵守同一套写事务规则（改名带 credential、`topLevel` 改写、`replaceSignInWithHeaders`）。

</details>

<details><summary>3. 一次终端启动，Orca 怎么决定"这个 pane 现在重启有没有用"？</summary>

算 fingerprint 再比一次：

```ts
// src/main/mcp-servers/terminal/terminal-mcp-launch.ts:76-82
function fingerprintOf({ tools, bridged }) {
  return sha256(JSON.stringify([tools.servers, tools.env, bridged]))
}
```

三个输入分别是：投递的 server 列表、投递的环境变量、以及背后 `orca mcp exec` 桥的定义。第三个是必需的，因为桥条目的命令或保存 env 可能在条目本身不变的情况下变化。

比较入口是 `currentTerminalMcpFingerprints`（:109-139），它做两件事：整个 pane 集合只读一次清单快照；同设置（agent + workspaceId + wsl）的 pane 共用一个计算 promise。读不到清单时返回 `null`，表示"不知道"，不是"没变化"。

全被 agent 自己同名 server 压住时记 `null`（:242），因为那种情况下重启永远没用。

</details>

<details><summary>4. `tools/list` 的变更，Orca 怎么感知？</summary>

不感知，也不缓存。

全仓 `list_changed` 的命中全是 Orca 自己的 UI 事件，MCP 侧零处理。子进程那边把收到的通知原样广播给所有 agent 会话（`src/main/mcp-servers/shared-process/shared-mcp-process.ts:85-97`），由各 CLI 自己决定要不要重拉。

清单文件的变更走另一条：`noteMcpHostListChanged`（`src/main/mcp-servers/mcp-host-list-changes.ts:12-16`），目前只有 agent 文件同步订阅（`mcp-agent-file-sync.ts:337`）。

所以"工具清单缓存"在 Orca 里不存在。存在的只有四种版本号（`version`、`epoch`、`revision`、`fingerprint`），它们判断的是"这份配置还是不是当初那份"，不是"这个 server 现在有几个工具"。

</details>

<details><summary>5. relay 为什么要区分"采纳未知 session"和"拒绝未知 session"？</summary>

因为两种 server 的 session 语义不同。

用保存 headers 的 server：上游不认任何 Orca 身份，`Mcp-Session-Id` 是上游自己发的，Orca 第一次见到就该记下来（adopt），否则每个请求都会被当成新会话。

用 Orca 登录态的 server：session 绑定具体 token。一个不认识的 id 可能来自已经过期的旧 token，采纳它等于让一个本该结束的会话复活。注释："Saved headers adopt an unknown session; a sign-in never does, so ended sessions can't return."（`src/main/bots/tool-relay/bot-tool-relay.ts:294-300`）

判据落在一行：`known === undefined ? answer.bearer !== undefined : known !== answer.session`。

</details>

<details><summary>6. 为什么 Codex 拿不到 token 的环境变量，而只让子命令拿到？</summary>

```ts
// src/main/mcp-servers/session-mcp-tools.ts:159-160
// Codex saves its own env into shell snapshots on disk, so only the commands it runs get the token
const commandsOnly = launch.agent === 'codex' && launch.terminal !== true
```

`SessionMcpTools` 因此有两个 env 字段：`env`（给 CLI 本身）与 `commandEnv`（"Added to the environment of the commands the CLI runs, not the CLI's own"，:57-58）。

Codex 会把环境写进 shell snapshot 落盘，那是一个会长期留在磁盘上的文件。token 进那里就等于落盘。所以对 Codex 只走 `commandEnv`。

Claude 和 Pi 是另一种情形：它们会在 headers 里展开 `${VAR}`，所以配置文件里只写变量名（:134-139）——值在 env 里，而 env 不进文件。两个方案解决的是同一个问题的不同侧面。

</details>

<details><summary>7. 一个 MCP 工具调用挂了，agent 会收到什么？</summary>

分三种，看失败在哪一层（`src/main/bots/tool-relay/bot-tool-relay.ts:239-262`）：

1. agent 自己断了（`AGENT_LEFT`）或响应头已经发出去：`res.destroy()`。调用方看到截断的流。不重放，因为调用可能已经执行过（:247）。
2. 凭据被撤（`CREDENTIAL_ENDED`）：404 + "This tool's session ended. Start a new one."。
3. 其余（上游不可达、3xx、超时）：502 + "Orca couldn't reach this tool's server."。

上游 401 是特例：换一次新 token 重试，第二次仍 401 就当需要重新登录（:301-312）。

另外"server 在这次会话被关掉"不算失败：桥会起一个 0 工具的 server（`mcp-connect-bridge.ts:1-3`、:48-55），agent 看到的是一个健康的空服务器，`tools/list` 回答空数组后等 stdin 关闭。理由是 MCP 客户端对"配置里有但连不上"普遍很吵（Claude 打红字、Codex 重试、Cursor 弹提示），而"用户主动关掉"是全误报。代价是"真的配错了"与"主动关掉了"在 agent 侧看起来一样，补偿在 Orca 侧：设置页显示开关，`mcp-agent-problems.ts` 显示 agent 级原因。

</details>

<details><summary>8. 如果有人写了一个页面去 `fetch('http://127.0.0.1:<port>/...')`，会发生什么？</summary>

拿不到任何东西。relay 的第一道判断就是 `Origin`：

```ts
// src/main/bots/tool-relay/bot-tool-relay.ts:166-169
if (req.headers.origin !== undefined) { /* 403 */ }
// A browser page can reach loopback too; Orca's agents send no Origin
```

浏览器发起的跨源请求一定带 `Origin`（即便值是 `null`，也是存在的头），所以这一步不依赖 token 强度，也不依赖 CORS 配置。第二道是 token：路径里带 token 但 `kept.bearer` 解析不出，401（:184-186）。第三道是作用域：token 有效但作用域里没有这个 server，404（:187-193）。

这三道之外还有一个常被忽略的：relay 只 `listen(0, '127.0.0.1')`（:126-148），不监听 `0.0.0.0`，所以局域网内其它机器连不上。

</details>
