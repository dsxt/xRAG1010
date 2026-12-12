## 定位

Orca 的 tools 层不是「一堆 JSON Schema 函数」。仓库里没有 `tools.json`，没有 function-calling 声明，也没有把自家命令包成 MCP server 的适配器（`orca mcp` 只有 `list`、`connect`、`exec`、`env` 四个子命令，见 `src/cli/specs/mcp.ts:5-45`，其中后三个还是 `hidden: true`）。agent 使用 Orca 能力的唯一内置通道是 shell：在终端里敲 `orca <command> --flags`。

这不是省略，而是一个有意的选择：把工具面做成 CLI，就能让任何能跑 shell 的 agent（Claude Code、Codex、Cursor、Gemini CLI、Pi 系、Droid、Grok、Antigravity）用同一套接口，且工具文档、参数、退出码可以随二进制一起版本化，不需要为每个 agent 写一份 tool schema。

于是「工具」在 Orca 里有三种含义，本篇要分清：

| 含义 | 载体 | 谁消费 | 本篇覆盖 |
| --- | --- | --- | --- |
| 内置能力 | `orca` CLI 命令（457 条 `path:` 声明，67 个 spec 模块） | agent 的 shell | 全篇主线 |
| 外部能力 | MCP server（host 列表、bot 自有 tools） | agent 的 MCP 客户端 | 只写到交接点，细节归 03-MCP |
| 拦截与观测 | agent hook（`PreToolUse` 等）归一化后进 plugin hook `agent.tool.before` | Orca 自己 | 治理与失败分支各一节 |

三条主线支配整套设计，后面的细节都可以挂到它们下面：

1. **声明与校验分离。** 声明是给人（和 agent）读的散文（`summary`/`usage`/`notes`），校验是另一份机械规则（`allowedFlags`/`booleanFlags`/`positionalArgs`）。两者不共享数据结构，所以「文档说能传」和「校验放行」可以不一致。
2. **执行不在本进程。** CLI 进程只做解析、校验、选目标，真正的动作全在运行的 Orca 主进程（daemon 或 Electron 主进程）里，中间隔一层 RPC，带权限、特性就绪等待和参数二次校验。
3. **结果即指令。** 工具输出不是给日志看的，是给模型读的。所以错误信息一律附 `Next step:`，分页提示直接写「继续用 `--cursor N`」，超时退出码 1 并说明下一跳。这套做法在 `src/cli/output/cli-error.ts:246` 和 `src/cli/terminals/terminal-format.ts:169` 各有一处样板。

边界说明：本篇讲清「工具如何声明、如何被发现、如何被调用、失败怎么回灌」；MCP server 的凭据、OAuth、生命周期、插件 MCP 归 03-MCP；`orchestration` 这个「工具的编排层」只讲它如何复用同一套 RPC 与 hook，不展开 worker 协议。

### 本篇用到的数字

- `457`：`src/cli/specs/` 下 67 个模块中 `path: [` 声明数（按行统计）。
- `8`：RPC 方法权限档位数（`src/main/runtime/rpc/callers/rpc-method-permission.ts:4-21`）。
- `20_000` / `16_000`：单次工具输出字符上限与文本分页页长（`src/shared/tool-output-limits.ts:8-10`）。
- `6_000`：plugin hook 的 `agent.tool.before` 决策预算（`src/main/agent-hooks/tool-events/agent-tool-plugin-hooks.ts:16`）。
- `30 * 60_000`：共享 MCP 命令 server 的单次调用超时（`src/main/mcp-servers/shared-process/shared-mcp-process.ts:48`）。

## 文件地图

### 工具声明与发现

| 文件 | 职责 | 关键行 |
| --- | --- | --- |
| `src/cli/specs/*.ts` | 67 个模块，457 条命令声明：`summary`、`usage`、`allowedFlags`、`examples`、`notes` | 例：`src/cli/specs/mcp.ts:5-45` |
| `src/cli/discovery/command-spec.ts` | `CommandSpec` 类型定义，工具声明结构的唯一真源 | `:1-25` |
| `src/cli/discovery/agent-context.ts` | 把 spec 树降维成机器可读清单（`schemaVersion`、`commandCount`、`flags`） | `:4`、`:27-52` |
| `src/cli/discovery/agent-context-handlers.ts` | `orca agent-context` 的 handler | 见 `src/cli/specs/introspection.ts:6-13` |
| `src/cli/discovery/command-suggestion.ts` | 未知命令/未知 flag 的恢复建议（Levenshtein + 破坏性动词家族） | `:58-91`、`:109-119`、`:144-152` |
| `src/cli/discovery/root-help-text-primary.ts` | 顶层 `--help` 文本 | 文件 |
| `src/cli/discovery/root-help-text-secondary.ts` | 顶层 `--help` 的次级章节 | 文件 |
| `skills/orca-cli/SKILL.md` | 给 agent 的发现桩：如何解析可执行文件、如何取版本匹配的指南 | `:1-17`、`:45-70` |
| `src/cli/skills/bundled-skill-guides.ts` | 打包进二进制的指南正文，由 `config/scripts/skills/bundle-generation/generate-bundled-skill-guides.mjs` 生成 | `:1-11` |
| `skill-guides/orca-cli/*.md` | 指南源文件（`browser.md`、`bots.md`、`automations.md` 等 10 个） | 目录 |

### 解析、校验与路由

| 文件 | 职责 | 关键行 |
| --- | --- | --- |
| `src/cli/cli-main.ts` | CLI 入口：特判、解析、校验、身份接管、分发、错误收尾 | `:55-65`、`:82-97`、`:110-118`、`:200-236` |
| `src/cli/arguments/args.ts` | `parseArgs`、`normalizeCommandPositionals`、`validateCommandAndFlags` | `:73`、`:182`、`:227-281` |
| `src/cli/arguments/flags.ts` | flag 取值助手（`getPresentStringFlag` 等） | 文件 |
| `src/cli/dispatch/handler-group-manifest.ts` | 懒加载组清单：命令键到模块的映射 | `:14-19`、`:109-125`、`:128-167`、`:191-211` |
| `src/cli/dispatch/dispatch.ts` | 建立路由表并分发；重复注册与未知命令在此报错 | 文件 |
| `src/cli/runtime/session-tool-caller.ts` | 会话工具身份：`adoptSessionToolCaller`、`isInertAntigravityMcpConnect` | `:179`、`:210` |

### 执行：CLI 侧

| 文件 | 职责 | 关键行 |
| --- | --- | --- |
| `src/cli/runtime/client.ts` | RPC 客户端：连接、重连、按方法选超时 | 文件 |
| `src/cli/runtime/connection/types.ts` | `RuntimeCallOptions`、`RuntimeClientError`、`RuntimeRpcFailureError` | `:13-50` |
| `src/cli/runtime/connection/runtime-request-timeout.ts` | 按方法覆盖超时（artifacts、worktree、agent.launch） | `:24-43` |
| `src/cli/terminals/terminal.ts` | 12 个终端命令的 handler，含参数互斥与能力探测 | `:59`、`:94-123`、`:127-145` |
| `src/cli/terminals/terminal-format.ts` | 终端结果的人读格式与「下一步」提示 | `:134-180`、`:205-226` |
| `src/cli/terminals/terminal-send.ts` | 写入的幂等重发（`--retry-request`、`--wait-submit`） | `:23-31`、`:48-53`、`:85-105` |
| `src/cli/terminals/terminal-selector.ts` | 目标终端解析：显式 `--terminal` 或 `terminal.resolveActive` | `:7-23` |
| `src/cli/output/command-result-output.ts` | 结果打印：`--json` 打完整 envelope，否则打 formatter 文本 | `:5-15` |
| `src/cli/output/cli-error.ts` | 错误文案、`Next step:` 拼接、JSON 错误 envelope | `:70`、`:93`、`:150-175`、`:246` |
| `src/cli/output/cli-exit-code.ts` | 退出码：只有 `orca plugin` 有 2/3 两档语义 | `:3-13` |

### 执行：主进程侧

| 文件 | 职责 | 关键行 |
| --- | --- | --- |
| `src/main/runtime/rpc/core.ts` | RPC 方法声明类型、成功/失败 envelope、注册表构建 | `:97-114`、`:300-339`、`:370-383` |
| `src/main/runtime/rpc/dispatcher.ts` | 分发：准入、特性等待、handler 调用与错误映射 | `:82-98`、`:203-295` |
| `src/main/runtime/rpc/dispatch/rpc-request-admission-prologue.ts` | 准入顺序：权限、方法存在性、围栏、参数解析、传输能力 | `:55-119` |
| `src/main/runtime/rpc/callers/rpc-method-permission.ts` | 8 档权限定义与配对设备可获授权列表 | `:4-27` |
| `src/main/runtime/rpc/methods/terminal/terminal-query-methods.ts` | `terminal.read` 等方法声明：权限、Zod 参数、handler | `:141-153` |
| `src/main/runtime/rpc/responses/dispatcher-error-response.ts` | 异常到 `RpcFailure` 的映射 | 文件 |
| `src/main/runtime/rpc/rpc-argument-errors.ts` | `formatZodError`、`InvalidArgumentError` | 文件 |

### 观测、拦截与 MCP 交接

| 文件 | 职责 | 关键行 |
| --- | --- | --- |
| `src/main/agent-hooks/tool-events/agent-tool-call-reader.ts` | 把不同 agent 的 tool 事件归一化成 `AgentToolCall` | `:20-40`、`:184-235` |
| `src/main/agent-hooks/tool-events/agent-tool-plugin-hooks.ts` | `agent.tool.before` 决策：6 秒预算、deny 回灌、fail open | `:13-16`、`:51-85` |
| `src/shared/plugins/events/plugin-hook-payloads.ts` | hook 契约：`agent.tool.before` 可改 `input`、可 deny | `:188-203` |
| `src/shared/tool-output-limits.ts` | 工具输出上限、文本分页、截断标记 | `:7-43` |
| `src/main/native-chat/agent-session-journal/journal-tool-output-cap.ts` | 会话记录里工具输出的二次截断 | `:32-50` |
| `src/main/mcp-servers/session-mcp-tools.ts` | 一个会话的 MCP 清单：bot 自有 + host 列表，经中继改写 | `:82-170`、`:195-224` |
| `src/main/mcp-servers/agent-files/mcp-connect-bridge.ts` | `orca mcp connect` 的 stdio 侧 | `:21-46` |
| `src/main/mcp-servers/shared-process/shared-mcp-process.ts` | 命令型 MCP server 的宿主级共享进程 | `:46-49`、`:114-157`、`:277-316` |
| `src/main/mcp-servers/shared-process/shared-mcp-http-answers.ts` | 中继地址自己回答的 JSON-RPC 错误 | `:15-31` |

### 钉住这些契约的测试

| 测试 | 钉住的契约 |
| --- | --- |
| `src/shared/tool-output-limits.test.ts` | 分页在代理对边界不切坏字符；截断标记文本 |
| `src/cli/terminals/terminal-read-cursor.test.ts` | 游标推进与 `nextCursor` 语义 |
| `src/main/mcp-servers/agent-files/mcp-connect-bridge.test.ts` | 关掉的 server 表现为空工具列表且不退出 |
| `src/main/mcp-servers/shared-process/shared-mcp-processes.test.ts` | 一个 server 全机一份、按会话回收 |
| `src/main/mcp-servers/shared-process/child-stdio-mcp-transport.test.ts` | 子进程启动与超时 |
| `src/main/runtime/rpc/layout-write-reply-contract.test.ts` | 写方法的回包契约 |

这些测试的共同点：只钉「静默回归代价高」的东西（字符边界、进程生命周期、错误形状、回包契约），不钉具体文案。

## 工具定义与 schema

### CommandSpec：唯一的工具声明结构

`CommandSpec` 只有 17 个字段，全部与「命令行怎么被解析」有关，没有一个字段描述返回值的类型：

```ts
// src/cli/discovery/command-spec.ts:1-23（末两行 identityFlagRoles 略去，见「身份是怎么被确定的」）
export type CommandSpec = {
  path: string[]
  aliases?: string[][]
  argumentMode?: 'parsed' | 'passthrough'
  // Prevent typo recovery from suggesting destructive actions for unrelated commands.
  destructive?: boolean
  hidden?: boolean
  summary: string
  usage: string
  allowedFlags: string[]
  // Flag repeatability varies by command, even for the same flag name.
  repeatableFlags?: string[]
  // Per-command overrides of CLI_BOOLEAN_FLAGS, which stays the default: switches here, and flags
  // that take a value here though they are switches elsewhere (sheets --tab <name>).
  booleanFlags?: string[]
  valueFlags?: string[]
  positionalArgs?: string[]
  variadicPositional?: boolean
  examples?: string[]
  notes?: string[]
  // Takes `--page <browserPageId>`; only the browser spec modules set it.
  browserPageTarget?: boolean
}
```

字段可分四类，理解这个分法比记字段名有用：

| 类别 | 字段 | 作用 | 谁读 |
| --- | --- | --- | --- |
| 路由 | `path`、`aliases`、`argumentMode` | 决定这段文本归哪个 handler | `dispatch` |
| 校验 | `allowedFlags`、`repeatableFlags`、`booleanFlags`、`valueFlags`、`positionalArgs`、`variadicPositional` | 决定哪些 flag 合法、哪些带值 | `validateCommandAndFlags` |
| 文档 | `summary`、`usage`、`examples`、`notes` | 给人读，也给 `--help` 与 `agent-context` 用 | 模型/人 |
| 提示与治理 | `hidden`、`destructive`、`browserPageTarget`、`identityFlagRoles` | 影响发现面、建议、身份校验 | `suggestCommands`、发现、dispatch |

`usage` 与 `allowedFlags` 是两份手写的独立数据：`usage` 里写 `orca terminal read <handle> [--cursor <n>] [--limit <n>] [--screen]`，`allowedFlags` 里再列一遍 `['cursor', 'limit', 'screen', 'terminal']`。二者不一致时，校验按 `allowedFlags` 执行，文档会骗人。

### 一个 spec 的解剖

`orca mcp connect` 是最小但完整的例子：一个命令声明、一条 usage、一组 flag、一条解释为什么 hidden 的注释。

```ts
// src/cli/specs/mcp.ts:16-25
  {
    path: ['mcp', 'connect'],
    summary: "Run one of this host's MCP servers over stdio for an agent's own MCP config",
    usage: 'orca mcp connect <id> --agent <agent> [--workspace <id> | --outside-workspace]',
    allowedFlags: [...LOCAL_COMMAND_FLAGS, 'id', 'agent', 'workspace', 'outside-workspace'],
    booleanFlags: ['outside-workspace'],
    positionalArgs: ['id'],
    // Orca writes it into Grok's, Cursor's and Droid's MCP files; nobody types it.
    hidden: true
  },
```

三点可以看出来：

- `allowedFlags` 是拼装出来的（`...LOCAL_COMMAND_FLAGS`、`...CLI_GLOBAL_FLAGS`），所以「全局 flag 出现在每条命令里」是拼接结果，不是逐条声明。`effectiveAllowedFlags`（`src/cli/arguments/args.ts:155`）在发现面把同一份拼装再算一遍，这是清单与校验能对上的唯一机制。
- `booleanFlags` 是**逐命令覆盖**。默认布尔集合是 78 个名字的 `CLI_BOOLEAN_FLAGS`（`src/shared/cli/cli-argument-boundary.ts:4-83`），这里只补自己多出来的 `outside-workspace`。同名 flag 在不同命令里可能一个是开关、一个要值（`command-spec.ts:13-16` 的注释举了 `sheets --tab`）。
- `positionalArgs: ['id']` 与 `usage` 里的 `<id>` 是两份数据：前者参与校验与折装，后者只给人看。

### 全局 flag 与布尔 flag 的两级判定

全局只有四个：`--help`、`--json`、`--pairing-code`、`--environment`，后两个要值（`src/shared/cli/cli-argument-boundary.ts:1-2`）。`--json` 是唯一被所有命令共享的行为开关，它决定 `printResult` 走哪个分支。

布尔判定分两级：先看命令自己的 `booleanFlags` 与 `valueFlags`，再落到 78 项的 `CLI_BOOLEAN_FLAGS`。这张表是硬编码字符串集合，改一个 flag 名要同步改三处：spec、集合、`FLAG_SYNONYMS`（`command-suggestion.ts:128`）。

`=false` 的语义只在一处生效：`isCliSwitchValueOn` 认为只有 `=false` 关掉全局开关（`cli-argument-boundary.ts:85-88`）。命令级布尔 flag 带值直接报错（`args.ts:273-276`），理由写在注释里：`--enter=true` 会被 handler 读成没传，`--all=false` 会被读成传了。

### 机器可读清单：agent-context

模型不需要解析 `--help`。`orca agent-context --json` 直接给出扁平清单，且刻意做成「不连 runtime 也能用」：

```ts
// src/cli/discovery/agent-context.ts:27-52
export function buildAgentContext(specs: CommandSpec[]): AgentContextSchema {
  const commands = specs
    // Hidden commands dispatch but stay off discovery surfaces.
    .filter((spec) => spec.hidden !== true)
    .map((spec) => ({
      command: spec.path.join(' '),
      path: spec.path,
      aliases: spec.aliases ?? [],
      argumentMode: spec.argumentMode ?? 'parsed',
      summary: spec.summary,
      usage: spec.usage,
      // Include globals and conditional flags so discovery matches validation.
      flags: effectiveAllowedFlags(spec),
      positionalArgs: spec.positionalArgs ?? [],
      ...(spec.variadicPositional ? { variadicPositional: true } : {}),
      ...(spec.repeatableFlags ? { repeatableFlags: spec.repeatableFlags } : {}),
      examples: spec.examples ?? [],
      notes: spec.notes ?? []
    }))
    .sort((a, b) => a.command.localeCompare(b.command))
  return {
    schemaVersion: SCHEMA_VERSION,
    commandCount: commands.length,
    commands
  }
}
```

关键的三个设计点：

1. `schemaVersion = 1`（`:4`）。清单格式是契约，但版本号只有递增一途，没有兼容层。
2. `flags: effectiveAllowedFlags(spec)`（`:39`）把全局 flag 与条件 flag 合并进来，注释写明目的是「让发现面与校验一致」。这是全篇唯一一处刻意消除「文档/校验不一致」的地方，其余字段仍然靠手写。
3. `hidden: true` 的命令**从清单消失但仍可 dispatch**（`:29-30`）。`orca mcp connect`、`orca mcp exec`、`orca mcp env` 都属此类（`src/cli/specs/mcp.ts:24`、`:34`、`:44`），它们是 Orca 自己写进 agent 配置的内部入口，不该出现在模型的工具清单里。

`AgentContextCommand` 的形状（`:6-19`）里，参数只有 `flags: string[]`：一串名字，没有类型、没有枚举、没有必填/可选、没有默认值。模型想知道 `--cursor` 是数字还是游标字符串，只能读 `notes` 或 `usage`。

### 校验只到 flag 级

校验函数在连接 runtime 之前跑（`src/cli/cli-main.ts:114`），因此参数错误不会浪费一次 RPC。它检查五类问题：

```ts
// src/cli/arguments/args.ts:227-281（节选）
export function validateCommandAndFlags(specs: CommandSpec[], parsed: ParsedArgs): void {
  const spec = findCommandSpec(specs, parsed.commandPath)
  if (!spec) {
    const path = parsed.commandPath.join(' ')
    // A real group is not a typo; point at its help instead of unrelated suggestions.
    if (isCommandGroup(specs, parsed.commandPath)) {
      const command = resolveInvokedCliCommand()
      throw new RuntimeClientError(
        'invalid_argument',
        `Missing subcommand for: ${command} ${path}`,
        {
          suggestions: [],
          nextSteps: [`Run \`${command} ${path} --help\` to list its commands.`]
        }
      )
    }
    throw new RuntimeClientError(
      'invalid_argument',
      `Unknown command: ${path}`,
      unknownCommandData(specs, parsed.commandPath)
    )
  }
  // ...
}
```

五类问题与对应错误码：

| 问题 | 判定位置 | 错误 |
| --- | --- | --- |
| 命令不存在 | `args.ts:229-248` | `invalid_argument` + `unknownCommandData` |
| 命令组缺子命令 | `args.ts:232-242` | `invalid_argument` + 「去跑 `--help`」 |
| 位置参数与 flag 重复 | `args.ts:250-257` | `invalid_argument`，提示二选一 |
| flag 不在白名单 | `args.ts:266-272` | `invalid_argument` + `unknownFlagData`（含全部合法 flag 列表） |
| 布尔 flag 带值 / 必带值没带 | `args.ts:263-279` | `invalid_argument` |

值本身不做类型校验。`--limit abc` 在这里通过，直到 `parseRpcRequestParams`（`src/main/runtime/rpc/dispatch/rpc-request-admission-prologue.ts:103-106`）被 Zod schema 拒掉。这是第二道、也是唯一真正的类型校验，位于主进程。

### 返回值约定

工具结果只有两种形态，由 `--json` 决定：

```ts
// src/cli/output/command-result-output.ts:5-15
export function printResult<TResult>(
  response: RuntimeRpcSuccess<TResult>,
  json: boolean,
  formatter: (value: TResult) => string
): void {
  if (json) {
    console.log(JSON.stringify(prepareComputerCliJsonResult(response), null, 2))
    return
  }
  console.log(formatter(response.result) + formatBrowserActionEffects(response.result))
}
```

`--json` 打的是**整个 RPC 成功 envelope**，不是 `result` 本身。模型看到的是 `{ id, ok: true, result: {...}, _meta: {...} }`，envelope 形状定义在 `src/main/runtime/rpc/core.ts:97-103`；失败时是 `{ id, ok: false, error: { code, message, data? }, _meta }`（`:105-114`）。这套 envelope 与 agent 的 provider 无关，是 Orca 自己的 RPC 契约（`src/shared/remote-runtime/rpc/runtime-rpc-envelope.ts`）。

人读模式的返回是**每个命令自己写的 formatter**，没有统一结构。例如 `formatTerminalRead` 先输出一段 header（handle、status、source、cursor、oldest、latest、warning），再拼终端内容（`src/cli/terminals/terminal-format.ts:134-158`）。这让输出对模型很友好（旁边就有继续读的游标），代价是 457 条命令就有几百个 formatter，无法程序化消费。

`printResult` 里有两处特例值得记住：`prepareComputerCliJsonResult`（`:11`）会在 JSON 模式下改写 computer 结果（截图等二进制被换成引用），`formatBrowserActionEffects`（`:14`）会在人读模式下追加浏览器副作用说明。两者都写死在打印层，不在 handler 层。

### 分页与截断约定

Orca 对「一次能给模型多少」有明确立场，写在 `src/shared/tool-output-limits.ts` 的文件头注释里：列表分页、长文本按 offset 分页、仍然过长就截断并**明说**被截断。

```ts
// src/shared/tool-output-limits.ts:7-43（节选）
export const TOOL_LIST_PAGE_SIZE = 20
export const TOOL_OUTPUT_MAX_CHARS = 20_000
/** A text page leaves room under the cap for Orca's lines and fences around it. */
export const TOOL_TEXT_PAGE_CHARS = 16_000
export const TOOL_DOWNLOAD_MAX_BYTES = 2_900_000

export function truncationNote(length: number, hint: string, kept: number): string {
  return `[Orca: truncated at ${kept} of ${length} characters. ${hint}]`
}

export function capToolOutput(text: string, hint: string, max = TOOL_OUTPUT_MAX_CHARS): string {
  if (text.length <= max) {
    return text
  }
  const clipped = sliceAtCodeUnitLimit(text, max)
  return `${clipped}\n${truncationNote(text.length, hint, clipped.length)}`
}
```

但 `capToolOutput` 的实际调用点只在 Google 系工具里：`src/cli/google/google-files-format.ts:59,85,137,174`、`src/cli/google/google-read-format.ts:103-107`、`src/main/google/google-sheets.ts:19`、`src/main/google/google-drive-read.ts:131`、`src/main/google/google-docs.ts:59`。**没有全局截断**：终端读取靠游标分页，`grep` 结果靠 `--limit`，其它命令不管。

终端这条路径的分页约定最完整，因为它最容易爆炸：

| 概念 | 出处 | 语义 |
| --- | --- | --- |
| `cursor` | `src/main/runtime/rpc/methods/terminal/terminal-query-methods.ts:145` | 从哪个游标往后读 |
| `limit` | 同上 | 本次最多几行 |
| `nextOffset` 风格提示 | `src/cli/terminals/terminal-format.ts:169` | `warning: output limited; continue with --cursor N` |
| 溢出提示 | `terminal-format.ts:177` | 只能从 `oldestCursor` 重新取保留区 |
| 被丢弃的输出 | `terminal-format.ts:149` | `warning: older output is no longer retained` |

`--screen` 与游标互斥，`terminal.ts:103-110` 直接拒绝并给出替代指令，而不是静默忽略其中一个。老 host 不支持 `source` 时（`terminal.ts:117-123`）报 `incompatible_runtime`，同样附带下一步。

截断在会话记录层还有一次：`capToolOutputPayload` 返回 `AgentJournalBoundedPayload`（head + 原始 byteLength），用于渲染侧展示（`src/main/native-chat/agent-session-journal/journal-tool-output-cap.ts:43-50`）。这一层只影响 Orca 自己的会话记录，不影响模型看到的 stdout。

### hidden 的语义

`hidden` 只做一件事：从发现面移除。它不影响三件事——dispatch（照样能跑）、校验（照样要参数正确）、`suggestCommands`（`:64-66` 里显式跳过 hidden，避免建议模型去跑内部命令）。

这造成一个必须记住的不变量：**工具清单不全等于可调用集合**。想枚举全部能力必须读 spec 源，而不是 `agent-context --json`。

## 调用链路

### 一条命令的十二层

以 `orca terminal read --terminal t1 --limit 200 --json` 为例，从模型输出到模型再看到结果，经过这些层：

1. **shell 启动进程。** agent 的 bash/PowerShell 执行命令，可执行文件由环境变量决定。`skills/orca-cli/SKILL.md:18-38` 规定了解析顺序：先 `ORCA_CLI_COMMAND`，其次 dev checkout 的 `orca-dev`，再次 Linux 上的 `orca-ide`，最后才是 `orca`。这份解析规则写在 skill 里而不是代码里，所以 agent 必须先读 skill。
2. **入口特判。** `src/cli/cli-main.ts:55-65` 先处理 `--version`/`-v`（注意这里 `-v` 是 version，不是 verbose）；`:66-78` 处理 `agent-teams-tmux` 与 `claude-teams`；`:79-81` 把「单个 URL 参数」改写成 `open-url --url`。
3. **解析 argv。** `parseArgs`（`src/cli/arguments/args.ts:73`）把 `--flag=value`、布尔 flag、位置参数分开，重复 flag 用 `\u0000` 连接（`:26`、`:40`）。
4. **位置参数折算。** `normalizeCommandPositionals`（`:182`）把 `orca terminal read t1` 里的 `t1` 折成 `--terminal t1`，并记录「位置与 flag 同传」的冲突。
5. **spec 校验。** `validateCommandAndFlags(COMMAND_SPECS, parsed)`（`src/cli/cli-main.ts:114`），规则见上一节。
6. **本地短路。** `isInertAntigravityMcpConnect`（`:115-117`）为真时不连 runtime，直接 `serveNoTools` 并退出 0。
7. **身份接管。** `adoptSessionToolCaller`（`:124-129`，实现于 `src/cli/runtime/session-tool-caller.ts:210`）把当前进程的调用者身份换成会话身份。这决定主进程看到的 `callerScope`。
8. **建连接 + 定超时。** `RuntimeClient` 按方法选超时：`artifacts.*` 用 artifact 专用值，`worktree.create`/`worktree.set`/带 `create-worktree` 的 `agent.launch` 用 worktree 专用值（`src/cli/runtime/connection/runtime-request-timeout.ts:24-43`）。
9. **RPC 准入。** 主进程 `RpcDispatcher.dispatch`（`src/main/runtime/rpc/dispatcher.ts:62-98`）先 `admitRpcRequest`，次序是权限拒绝、方法不存在、来源围栏、托管认证围栏、迁移围栏、编排 peer 解析、参数解析、传输能力（`src/main/runtime/rpc/dispatch/rpc-request-admission-prologue.ts:64-116`）。
10. **特性就绪等待。** `rpcMethodFeatureWait(resolveOrcadFeatureRequirement(...))`（`dispatcher.ts:82-88`）等方法声明的 `requires` 满足。这让「daemon 还在启动」与「方法坏了」区分开。
11. **handler 执行。** `invokeUnary`（`dispatcher.ts:203-295`）先看是不是 client-hosted browser / desktop bridge / 旧版兼容 / remote-owned，最后才调 `method.handler(params, ctx)`。`terminal.read` 的 handler 只有一行转调：`runtime.readTerminal(params.terminal, { cursor, limit, screen })`（`terminal-query-methods.ts:146-152`）。
12. **回程。** `successResponse(id, meta, result)`（`dispatcher.ts:90`）返回 CLI，由 `printResult`（`src/cli/output/command-result-output.ts:10-14`）写到 stdout，再进入模型上下文。

```mermaid
sequenceDiagram
  participant M as 模型
  participant S as agent shell
  participant C as orca CLI
  participant D as RpcDispatcher
  participant R as runtime
  M->>S: orca terminal read --terminal t1 --json
  S->>C: spawn(argv)
  C->>C: parseArgs + validateCommandAndFlags
  C->>C: adoptSessionToolCaller
  C->>D: RPC terminal.read (callerScope)
  D->>D: admitRpcRequest (权限/围栏/参数)
  D->>D: rpcMethodFeatureWait
  D->>R: handler -> runtime.readTerminal
  R-->>D: terminal payload
  D-->>C: RpcSuccess {ok,result,_meta}
  C-->>S: stdout JSON
  S-->>M: 文本进入上下文
```

### 三层边界

| 边界 | 位置 | 跨越什么 | 失败形态 |
| --- | --- | --- | --- |
| 进程 | shell 到 CLI | argv、环境变量、退出码 | 进程不存在、被沙箱拦、参数错 |
| 传输 | CLI 到主进程 | 本机 socket / 中继 / SSH | `runtime_unavailable`、`runtime_access_denied` |
| 契约 | 主进程内部 | `RpcRequest` 经权限与 Zod 到 handler | `forbidden`、`invalid_argument`、`method_not_found` |

跨第 1 层时没有任何结构化信息，只有字符串和退出码；第 2 层有 code 与 `data`；第 3 层最严格。这也是为什么 CLI 侧的错误处理要重（`src/cli/output/cli-error.ts`，330 行），而 handler 侧可以很薄。

### CLI 怎么在 flag 之间找到命令

`orca --json terminal read` 与 `orca terminal --json read` 都要能工作。`findCliCommandIndex`（`src/shared/cli/cli-argument-boundary.ts:110-137`）扫描 argv，跳过前置 flag 时靠两个线索判断「下一个 token 是 flag 的值还是命令的第一个词」：`=` 形式与 `CLI_BOOLEAN_FLAGS` 成员关系；两者都不成立时，再看「从这里开始是不是某条命令的路径」（`:132-133`）。

这段逻辑要在启动器与 CLI 之间共用，所以它不能依赖完整 spec，只能看命令路径列表与那张布尔表。这也解释了为什么 `CLI_BOOLEAN_FLAGS` 必须集中定义：它同时服务解析与「找命令」。

### handler 为什么可以这么薄

`terminal.read` 的 handler 只有三行有效代码，因为入口层已经把该做的都做了：

```ts
// src/main/runtime/rpc/methods/terminal/terminal-query-methods.ts:141-153
  defineMethod({
    name: 'terminal.read',
    permission: 'workspace',
    share: 'not-shared',
    params: TerminalRead,
    handler: async (params, { runtime }) => ({
      terminal: await runtime.readTerminal(params.terminal, {
        cursor: params.cursor,
        limit: params.limit,
        screen: params.screen
      })
    })
  }),
```

方法名、权限、共享范围、参数 schema 都在声明里，`params` 已经过 Zod 解析，`ctx` 里有 `runtime`。handler 不再判断存在性与类型，只做业务转调。声明比实现长，是这套结构的常态：声明承担治理，实现只承担编排。

### 身份是怎么被确定的

目标终端不是模型传的，而是解析出来的。`getTerminalHandle`（`src/cli/terminals/terminal-selector.ts:7-23`）先看显式 `--terminal`，有就 `resolveTerminalReference`；没有就问主进程 `terminal.resolveActive`，并可选 `requireUnambiguous`：

```ts
// src/cli/terminals/terminal-selector.ts:12-23
  const explicit = getPresentStringFlag(flags, 'terminal')
  if (explicit) {
    return await resolveTerminalReference(client, explicit)
  }
  const worktree = await getBrowserWorktreeSelector(flags, cwd, client, options.purpose)
  const response = await client.call<{ handle: string }>('terminal.resolveActive', {
    worktree,
    ...(options.requireUnambiguous ? { requireUnambiguous: true } : {})
  })
  return response.result.handle
```

这条设计让「agent 不知道自己在哪个终端」也能工作，但代价是命令语义依赖 cwd 与运行时状态。`identityFlagRoles`（`command-spec.ts:24`）进一步区分 caller 与 target：`--terminal` 在多数命令里是目标，在少数命令里是调用者身份；`command-suggestion.ts:93-107` 会用这个字段在「把 handle 当位置参数传」时建议改成 `--terminal <handle>`。

### MCP 路径（03-MCP 的交接点）

外部工具不走 CLI。一个会话的 MCP 清单由 `SessionMcpTools.for`（`src/main/mcp-servers/session-mcp-tools.ts:82-170`）算出，规则是「bot 自有 server + host 列表，去掉同名冲突」：

```ts
// src/main/mcp-servers/session-mcp-tools.ts:94-117
    const own = sources.own ?? []
    const ownNames = new Set(own.map((server) => server.name))
    const host = (sources.host?.servers ?? []).filter((server) => !ownNames.has(server.name))
    if ([...own, ...host].some((server) => 'url' in server && hasHeaders(server))) {
      // Header values live in the credential store; one here was never migrated, so it never launches.
      throw new BotFailureError('toolValuesUnmoved')
    }
```

三处与「工具如何使用」直接相关，值得记住，细节留给 03：

1. **有 header 或 Orca 已登录的 server 被改写成 Orca 的中继地址 + token**（`:140-158`），保存的值不进 CLI argv/env/配置。这是凭据隔离，不是工具语义。
2. **token 的投放位置按 agent 硬编码**：Claude 与 Pi 会在 header 里展开 `${VAR}`，所以只给配置里放变量名（`ENV_REFERENCING_AGENTS = ['claude','pi']`，`:233`）；Codex 会把 env 存进 shell snapshot，所以只给「它跑的命令」加 token（`:160-164`）；终端启动一律用 env，因为 argv 会进 shell history（`:79-80`）。
3. **同名 host server 会被 `beside()` 剔除**（`:195-224`），否则会与 agent 自带的服务器合并或遮蔽。

命令型 server 还有第三条路径：`orca mcp connect <id>` 由 agent 当 MCP server 启动，桥接到宿主上的真实 server：

```ts
// src/main/mcp-servers/agent-files/mcp-connect-bridge.ts:28-45
  const connection = await connect()
  if (!connection.on) {
    await serveNoTools(version)
    return 0
  }
  if ('command' in connection) {
    return await runCommand(connection, cwd, options)
  }
  const bridge = new HttpBridge(
    new StdioServerTransport(),
    connection,
    connect,
    undefined,
    undefined,
    options.normalizeArrayItems === true
  )
  await bridge.run()
  return 0
```

`connection.on === false` 时**不报错**，而是起一个「没有工具的 server」并保持在线（`:29-32`，`serveNoTools` 在 `:48-55`）。文件头注释写明了理由：关掉的 server 如果报错，agent 会显示失败；空工具列表则表现为「这个 server 没提供工具」。

## 执行治理

### 权限：8 档，工具面全在最低档

RPC 方法必须声明一个权限，全表只有 8 个值：

```ts
// src/main/runtime/rpc/callers/rpc-method-permission.ts:4-27（节选）
export type RpcMethodPermission =
  /** Projects, worktrees, terminals, files, git, browser, orchestration and integrations; equals
   *  running commands as this host's user. */
  | 'workspace'
  /** Drives this machine's own desktop: clicks, keys and app state outside Orca. */
  | 'desktop-control'
  /** Adds, removes or switches agent and integration accounts and their credentials. */
  | 'accounts-admin'
  /** Changes Orca settings. */
  | 'settings-write'
  /** Installs, publishes or removes agent skills. */
  | 'skills-admin'
  /** Pairing offers, relay credentials and push registration for paired devices. */
  | 'pairing-admin'
  /** Updates, managed servers, SSH connections, plugins and network tunnels on this host. */
  | 'host-admin'
  /** Changes only the caller's own paired-device credential (never another device's). */
  | 'device-self'

export const RUNTIME_DEVICE_GRANTS = [
  'desktop-control'
] as const satisfies readonly RpcMethodPermission[]
```

注释第一行是这套设计的自我说明：「Workspace already runs host-user code」，所以 `workspace` 不再细分读写。终端方法全部是 `permission: 'workspace', share: 'not-shared'`（`src/main/runtime/rpc/methods/terminal/terminal-query-methods.ts:134-144`）。

结论对读代码的人很重要：**Orca 不在 RPC 层区分「读终端」和「写终端」**，也不区分「读文件」和删文件。它区分的是**调用者是谁**（`callerScope`）与**这台机器上哪些权限被授予了谁**，而「agent 能对工作区做什么」交给 agent 自己的沙箱与审批。

权限拒绝的形状是固定的：`errorResponse(id, meta, 'forbidden', denial)`（`rpc-request-admission-prologue.ts:71-76`）。注意拒绝发生在「方法是否存在」之前（`:65-76` 在 `:77` 之前），所以越权调用一个不存在的方法会得到 `forbidden` 而不是 `method_not_found`。这是刻意的信息隐藏。

### admission 顺序

```ts
// src/main/runtime/rpc/dispatch/rpc-request-admission-prologue.ts:62-116（节选）
  const reject = (rejected: RpcResponse) => ({ rejected })
  const method = registry.get(rawRequest.method)
  const callerScope = pinnedCallerScope ?? options?.callerScope ?? OWNER_RPC_CALLER_SCOPE
  const denial = denyRpcMethodForCaller(
    callerScope,
    rawRequest.method,
    method?.permission,
    method?.share
  )
  if (denial) {
    if (callerScope.kind === 'bot-share') {
      reportAgentShareFailure({ stage: 'admission_refused', reason: 'method_not_found' })
    }
    return reject(errorResponse(rawRequest.id, meta, 'forbidden', denial))
  }
  if (!method) {
    return reject(
      errorResponse(rawRequest.id, meta, 'method_not_found', `Unknown method: ${rawRequest.method}`)
    )
  }
```

顺序表：

| 步 | 检查 | 失败错误码 | 出处 |
| --- | --- | --- | --- |
| 1 | 权限与分享范围 | `forbidden` | `:65-76` |
| 2 | 方法存在 | `method_not_found` | `:77-81` |
| 3 | 运行时来源围栏 | 见 `runtimeSourceFence` | `:82-85` |
| 4 | 托管认证围栏 | 见 `managedAuthRpcFence` | `:86-89` |
| 5 | 编排迁移围栏 | 见 `orchestrationMigrationFence` | `:90-93` |
| 6 | 编排 peer 解析 | 映射异常 | `:95-100` |
| 7 | Zod 参数解析 | `invalid_argument` | `:103-106` |
| 8 | 传输是否支持（流式/一次性） | `method_not_supported` | `:107-116` |

`bot-share` 调用者在第 1 步被拒时上报的是 `reason: 'method_not_found'`（`:72-74`），即对外假装方法不存在。同一个信息隐藏策略。

### 超时：默认、覆盖、硬编码

超时不是全局常数，而是「方法 + 参数」的函数：

| 场景 | 值 | 出处 |
| --- | --- | --- |
| 默认 RPC 调用 | `RuntimeCallOptions.timeoutMs` 由调用点给 | `src/cli/runtime/connection/types.ts:13-23` |
| `artifacts.*` | `ARTIFACT_CLI_REQUEST_TIMEOUT_MS`（桌面端可能在限流后重放一次） | `runtime-request-timeout.ts:23-26` |
| `worktree.create`、带 `create-worktree` 的 `agent.launch` | `WORKTREE_CREATE_TIMEOUT_MS` | `:29-38` |
| `worktree.set` | `WORKTREE_SET_TIMEOUT_MS` | `:39-41` |
| `terminal.wait` | 用户 `--timeout` + 5000ms，否则 5 分钟 | `src/cli/terminals/terminal.ts:59`、`:137` |
| 共享 MCP 命令 server 启动 | 120s | `shared-mcp-process.ts:46` |
| 共享 MCP 命令 server 单次调用 | 30 分钟，带进度重置 | `shared-mcp-process.ts:48`、`:302` |
| 共享 MCP 进程停止宽限 | 2s 后强杀进程树 | `shared-mcp-process.ts:49`、`:187` |

`terminal.wait` 的 `+5000` 是一个可复用的模式：客户端的请求超时必须比它等待的内部超时略长，否则客户端先放弃，服务端还在等，用户看到的是「超时」而终端其实刚刚满足条件。`terminal.ts:137` 就这一行。

### 截断与信息密度

治理里唯一与「模型上下文预算」直接相关的机制是输出裁剪，见「工具定义与 schema」一节的分页表。补充三点本节才知道的：

1. 渲染侧另有一条 4MiB 级限制：`TOOL_DOWNLOAD_MAX_BYTES = 2_900_000`（`tool-output-limits.ts:11-13`），注释说明这是为了让 base64 塞进配对服务器的 4MiB 回复。
2. 用户跑的工具（如 `cat` 大文件）Orca 不管；Orca 只管自己产出的文本。
3. `capToolOutput` 的 hint 由调用者写，所以「被截断时该怎么办」是每个工具的文案责任，不是框架能力。

### 会话记录层的二次截断

模型看到的 stdout 与 Orca 自己记的会话是两条链路。后者在写入前再裁一次：`capToolOutputPayload` 返回 `AgentJournalBoundedPayload`，保留 `head` 与原始 `byteLength`（`src/main/native-chat/agent-session-journal/journal-tool-output-cap.ts:43-50`），渲染时 `:83` 再按记录的实际字节裁一遍。

原因是会话记录要进 SQLite、要被搜索、还要被 Codex 的历史视图复用（`src/main/codex/history/journal-views/codex-history-item-values.ts:96` 调同一个函数）。所以同一条工具输出在两处被裁，上限不同，语义一致：截断必须有标记，不能假装完整。

### 沙箱：没有

Orca 不沙箱 agent。agent 的 shell 权限来自它自己的宿主（Claude Code 的权限模式、Codex 的沙箱）。Orca 侧只有两道相关机制：

- **连接层面的拒绝**：沙箱可能阻止连本机 socket，表现为 `runtime_access_denied`。`skills/orca-cli/SKILL.md:60-64` 明确要求「用提权重跑，不要 `ORCA open`，不要重启 Orca」。
- **中继 token 的边界**：`SessionMcpTools` 保证保存的凭据不进 argv/env（`session-mcp-tools.ts:1-4` 的注释与 `:140-158` 的实现）。

所以读 Orca 的 tools 层时，「权限」指的是**谁能调这个方法**，不是「这个方法能碰什么文件」。

### 高危工具与确认机制

有三个看起来该有确认、实际没有的地方：

1. **桌面控制（`orca computer ...`）。** 16 个动作（`src/cli/specs/computer.ts:24-158`）会点击、打字、拖动**用户当前桌面**。spec 上没有 `--confirm`，代码里没有确认分支。真正的闸门是权限档 `desktop-control` 与 `RUNTIME_DEVICE_GRANTS`（`rpc-method-permission.ts:8-9`、`:24-26`）：配对设备必须在对配时拿到该授权，否则连不上。
2. **终端写入（`orca terminal send`）。** 会把文本敲进用户正在看的终端。没有确认，但有一套「不确定就报告」的机制（见失败分支）。`skills/orca-cli/SKILL.md` 用散文约束：不要在用户没要求时抢焦点、不要用 `ORCA open` 重试。
3. **`destructive: true`。** 全仓 31 处标记（`src/cli/specs/*.ts`）。它只做一件事：在「未知命令建议」里，只有当用户输入的动词与破坏性动词家族编辑距离 ≤1 时才提出建议（`command-suggestion.ts:16-42`、`:67-72`），避免把 `move` 打错成 `remove` 时推荐删除命令。执行层不看这个字段。

于是「确认」在这套体系里由三样替代：调用者权限（能不能调）、plugin hook（要不要拦）、agent 自己的审批 UI（要不要问人）。第三样不在 Orca 里。

### share 与 bot-share 调用者

`share` 只有两个值，终端方法全是 `'not-shared'`（`terminal-query-methods.ts:134-144`）。它决定 bot 分享链接还能不能调这个方法，和权限是两件事。

bot-share 调用者在准入时有额外两步：被拒时上报 `stage: 'admission_refused', reason: 'method_not_found'`（`prologue:72-74`），即对外假装方法不存在；通过权限后还要过 host 窗口围栏与 `admitTeammateCall`（`prologue:121-173`）。后者的拒绝文案是常量：`HOST_WINDOW_REFUSAL`（`prologue:45-46`），原文写「A teammate's pages and navigation stay on their own computer, never on the host's window.」

结论：`share` 不是权限的替代品。它只决定「从 bot 视角这个方法存不存在」，真正的边界仍是 `callerScope` 的授权。

### 观测：把十几种事件归一化

不同 agent 的 tool 事件名、字段名、阶段划分都不同，Orca 在 hook 入口做了一次归一化：

```ts
// src/main/agent-hooks/tool-events/agent-tool-call-reader.ts:184-235（节选）
    const phase = BEFORE_EVENTS.has(eventName)
      ? 'before'
      : AFTER_EVENTS.has(eventName)
        ? 'after'
        : null
    // ...
      ? Buffer.from(rawCallId.slice(0, 256), 'utf8').toString('utf8')
      : null
    // ...
    tool: tool.slice(0, 256),
```

三个细节：

- `BEFORE_EVENTS`（`:20`）与 `AFTER_EVENTS`（`:32`）是硬编码集合，两种阶段之外的事件直接丢。
- `callId` 与 `tool` 都被截到 256（`:205`、`:230`），因为这两个值会进 plugin hook payload 与日志。
- 字段名按 provider 分派（`:87-155`），Pi 系还要把 `tool_call` 的 input 缓存到 `tool_execution_end` 才有（`:207-222`）。这是「不同 agent 的 hook 协议没有标准」的直接代价。

归一化之后是 plugin hook。`agent.tool.before` 是唯一能改变行为的 hook：

```ts
// src/main/agent-hooks/tool-events/agent-tool-plugin-hooks.ts:51-85（节选）
  const decides =
    source === 'claude' && headers[AGENT_TOOL_DECISION_HEADER] === CLAUDE_PRE_TOOL_USE_DECISION
  if (!wantsBefore || !decides) {
    notifyPluginHook('agent.tool.before', call.payload)
    return null
  }
  // ...
  try {
    const decided = await Promise.race([
      runPluginHook(
        'agent.tool.before',
        PLUGIN_HOOK_SPECS['agent.tool.before'].payload,
        call.payload
      ),
      budget
    ])
```

只有 Claude Code 会等答案（`decides` 的条件写死在 `:51-52`）；其他 agent 只上报，不等（`:53-56`）。等的时候有 6 秒预算（`:16`、`:58-60`），超时按「放行」处理。deny 时返回 Claude 能识别的 `permissionDecision`（`:76-80`）。

## 失败分支

### 错误码到「模型看到什么」

| 错误码 | 产生位置 | 模型看到 | 下一步 |
| --- | --- | --- | --- |
| `invalid_argument` | `args.ts:227-281`、Zod 解析 | 一句话原因 + `suggestions` + `validFlags` | `Did you mean: ...` / `Valid flags: ...`（`command-suggestion.ts:109-119`、`:144-152`） |
| `forbidden` | `prologue:71-76` | 权限拒绝文案 | 换调用者或提权 |
| `method_not_found` | `prologue:77-81` | `Unknown method: x` | 版本不匹配 |
| `method_not_supported` | `prologue:107-116` | `Method x requires a streaming transport` | 用对的传输 |
| `incompatible_runtime` | `terminal.ts:118-123`、`:205-211`、`:259-263` | 老 host 缺能力 | 升级 host 或用旧参数 |
| `runtime_unavailable` | `cli-error.ts:93-145` | 「Orca 忙或重启中」 | 等几秒重试，不要 `ORCA open` |
| `runtime_access_denied` | 沙箱阻断连接 | 提权提示 | 用提权重跑 |
| `plugin_invalid` / `approval_required` / `approval_stale` | `cli-exit-code.ts:3-7` | 退出码 2 / 3 / 3 | 修正插件或找人审批 |

`Next step:` 的统一拼装在 `src/cli/output/cli-error.ts:246`：

```ts
// src/cli/output/cli-error.ts:246
  return `${message}\n${nextSteps.map((step) => `Next step: ${step}`).join('\n')}`
```

这一行是「工具结果即指令」的具体落地：错误不是终点，是带修复动作的提示。所以 `RuntimeClientError` 的第三参数是 `data`，装 `suggestions` 与 `nextSteps`（`src/cli/runtime/connection/types.ts:25-35`），并且 `data` 在 JSON 模式下也输出（`cli-error.ts:150-175`）。

### 错误文案的分层

`formatCliError`（`src/cli/output/cli-error.ts:70`）按错误类型分层，从最具体到最泛：

| 层 | 判定 | 文案策略 | 出处 |
| --- | --- | --- | --- |
| 运行时不可用 | `code === 'runtime_unavailable'` | 说明会自愈，禁止 `ORCA open` | `:93-145` |
| RPC 失败 | `RuntimeRpcFailureError` | 用服务端 `message` 与 `data` | `:63-68` |
| 本地客户端错误 | `RuntimeClientError` | `message` 与 `data.nextSteps` | 同上 |
| 未知异常 | 兜底 | 原始 `Error.message`，不加猜测 | `:167-175` |

`reportCliError` 再按 `--json` 分流：JSON 模式写失败 envelope（`:150-175`），人读模式写 stderr（`:173`）。退出码由 `cliErrorExitCode` 单独决定（`cli-exit-code.ts:10-13`），与文案无关。文案与退出码分离，意味着脚本可以只看码，模型可以只看字。

### 参数错误尽力自愈

未知命令的恢复有三层：

1. terminal handle 当位置参数传时，建议改成 `--terminal <handle>`（`command-suggestion.ts:93-107`）。
2. 编辑距离 ≤3、最多 3 条（`:6-7`、`:49-55`），并按深度匹配避免推荐父组（`:77-79`）。
3. 破坏性命令只有「像在说这个动词」时才推荐（`:67-72`）。

未知 flag 的恢复额外有同义词表：`FLAG_SYNONYMS = { from: 'terminal' }`（`:128`），因为 `--from` 被改名成 `--terminal`，旧脚本仍然在跑。

这里有个诚实的设计：`unknownFlagData` 把**全部合法 flag** 列进 `validFlags`（`:145-152`），不只是建议。这让模型一次就能看到整个参数面，代价是长命令的报错很长。

### 终端写入的三种结局

`terminal send` 是最难处理的分支，因为「发出去」与「确认被接收」是两件事。它把结果分成三种：

| 结局 | 判定 | 模型看到 |
| --- | --- | --- |
| accepted | 收到 prompt receipt | `formatTerminalSend` 打 requestId、stages、observation（`terminal-format.ts:182-197`） |
| unverified | 命令成功但没有 receipt | `attachUnverifiedTerminalPromptRecovery(...)` 补 `prompt={requestId:'unsupported-old-host', provider:'old-host', observation:'unsupported'}`（`terminal-send.ts:85-105`） |
| refused | 参数或能力不符 | `incompatible_runtime` 等，退出码 1 |

`promptObservationWarning`（`terminal-format.ts:205-226`）会按 `permission`、`incarnation_replaced`、`unsupported`、缺 `turn_started` 四种情况分别写提示，其中 `permission` 与 `incarnation_replaced` 明确要求「用 `--retry-request <id> --wait-submit` 重发同一命令」，而缺 `turn_started` 时要求「不要重发」。这两句是相反的建议，写在同一段代码里，是这套机制里最容易读错的地方。

重发本身有严格前置：`--retry-request`/`--wait-submit` 必须搭配 `--text --enter` 且不能是 `--interrupt`（`terminal-send.ts:23-28`），`--wait-submit` 上限 3600 秒（`:29-31`），而且老 host 直接拒绝并说明「本次没发，但早先可能已送达，别重发」（`:48-53`）。

### MCP 侧的失败形状

```ts
// src/main/mcp-servers/shared-process/shared-mcp-http-answers.ts:15-31
/** Anything but initialize without a session (an agent's `server/discover` probe, say), which
 *  agents take as "initialize first". */
export function answerNoSession(res: ServerResponse): void {
  answer(res, 400, -32000, 'Bad Request: Mcp-Session-Id header is required')
}

/** Streamable HTTP's "start a new session" answer. */
export function answerSessionGone(res: ServerResponse): void {
  answer(res, 404, -32001, 'Session not found')
}

export function answerParseError(res: ServerResponse): void {
  answer(res, 400, -32700, 'Parse error')
}

/** The agent hung up, or the relay cut the call (its token was revoked): nothing goes to the child. */
export const cut = (res: ServerResponse): boolean => res.closed || res.destroyed
```

注意 `answerNoSession` 的注释：agent 的 `server/discover` 探测会被当成「先 initialize」。这些错误码不是 Orca 发明的，是照 SDK 自己的 HTTP server 形状写的（文件头注释 `:1`）。`cut` 则保证「agent 挂了或 token 被吊销」时请求不会继续传给子进程。

共享进程里还有一层合并取消：HTTP abort 与 MCP cancel 合成一个 `AbortSignal.any([extra.signal, httpSignal])`，取消时关闭 SSE 流（`shared-mcp-process.ts:277-291`）。

### 重试与幂等

| 层 | 有无自动重试 | 依据 |
| --- | --- | --- |
| CLI 到 RPC | 无自动重试，只有按方法加超时 | `runtime-request-timeout.ts` |
| 终端写入 | 应用层幂等：`--retry-request <id>` 复用请求 ID | `terminal-send.ts:23-31`、`:85-94` |
| 共享 MCP 调用 | 无重试；靠 30 分钟超时 + 进度通知保活 | `shared-mcp-process.ts:48`、`:302-316` |
| 连接断开 | 由 `RuntimeClient` 重连，不做请求重放 | `src/cli/runtime/client.ts` |

「不重试」在这套设计里是有意的：写类操作重复执行的代价远大于失败一次，所以把幂等交给调用者用请求 ID 表达。

### fail open 与 fail closed 的分布

| 机制 | 失败时的行为 | 出处 |
| --- | --- | --- |
| plugin hook `agent.tool.before` | 放行（超时或抛非 deny 异常都放行） | `agent-tool-plugin-hooks.ts:58-81` |
| plugin hook `agent.tool.after` | 不上报也不影响 | `:47-50` |
| MCP server 关闭 | 返回空工具列表并保持在线 | `mcp-connect-bridge.ts:29-32` |
| 老 host 不支持 screen | 拒绝而不是降级 | `terminal.ts:118-123` |
| 老 host 不支持 prompt receipt | 降级 + 明确标注 `observation: 'unsupported'` | `terminal-send.ts:95-105` |

前两条是「观测不该影响主流程」，第 3 条是「不打扰 agent」，后两条是「不确定就说不确定」。这四类判断没有统一框架，是逐个场景手写的。

## 不变量与坑

1. **hidden 不等于不可调用。** `agent-context` 过滤 hidden（`agent-context.ts:29-30`），dispatch 不过滤。`orca mcp connect` 就是这样：模型看不到，Orca 自己天天用（`src/cli/specs/mcp.ts:24`）。
2. **类型校验只有一处。** CLI 只校验 flag 名与「带不带值」（`args.ts:227-281`），值的类型由主进程 Zod 校验（`prologue:103-106`）。所以在 CLI 层加「参数合法性检查」是白做的。
3. **`usage` 与 `allowedFlags` 会漂移。** 两份手写数据，无测试约束一致性。改参数必须同时改两处。
4. **`-v` 是 version。** `cli-main.ts:56` 只认 `--version` 与 `-v`，没有 verbose。想在 `-v` 上加日志级别会破坏所有版本探测脚本（注释 `:55` 说明了原因：version 审计用 bundled launcher）。
5. **裸 URL 会被偷换成 `open-url`。** `cli-main.ts:79-81`。所以 `orca http://x` 不是错误，而是隐式别名。
6. **`destructive` 不参与执行。** 它只影响建议（`command-suggestion.ts:16-42`）。想靠它做危险操作确认会落空。
7. **`workspace` 权限等于宿主用户。** `rpc-method-permission.ts:5-6` 的注释直说。终端、文件、git、browser、orchestration 全在这一档，读写不分离。
8. **拒绝先于存在性检查。** 越权调用不存在的方法返回 `forbidden`（`prologue:65-81`）。写客户端时不要用 `method_not_found` 判断版本。
9. **`share: 'not-shared'` 是默认答案。** 终端方法全用它（`terminal-query-methods.ts:134-144`）。想把这些方法开放给 bot-share 调用者，需要改 share 字段而不是权限字段。
10. **token 投放位置按 agent 名硬编码。** `ENV_REFERENCING_AGENTS = new Set(['claude','pi'])`（`session-mcp-tools.ts:233`）、`launch.agent === 'codex'`（`:160`）、`launch.agent === 'antigravity'`（`:147`）。新增 agent 必须逐个判断，没有能力协商。
11. **hook 决策只有 Claude 生效。** `decides` 的判定写死 `source === 'claude'`（`agent-tool-plugin-hooks.ts:51-52`）；SSH 与 WSL host 上的 agent 根本不挂钩（`plugin-hook-payloads.ts` 的 summary 原文）。
12. **hook 预算 6 秒，注释说脚本最多 8 秒。** `DECISION_BUDGET_MS = 6_000`（`:16`）。插件脚本超过 6 秒会被当成放行，而它可能还在跑。
13. **输出上限只覆盖自家 Google 工具。** `capToolOutput` 的调用点全在 google 目录。终端靠游标，其它命令不设限。
14. **`terminal.wait` 的 5 分钟是硬编码。** `terminal.ts:59`。用户不给 `--timeout` 时无法延长，只能重试。
15. **共享 MCP 进程按宿主唯一。** 一个命令型 server 全机只启一份，所有会话共享（`shared-mcp-process.ts` 文件头与 `:114-157`）。一个会话的慢调用会占住串行队列，另一个会话排在后面。
16. **`schemaVersion` 只有一个版本。** `agent-context.ts:4`。清单格式一变就是破坏性变更，没有协商字段。

17. **重复 flag 用 NUL 连接。** `REPEATED_FLAG_SEPARATOR = '\u0000'`（`args.ts:26`、`:40`），handler 必须自己 split。它不是数组，也不是逗号分隔，误用 `split(',')` 会静默拿到一整串。
18. **方法名重复会让进程启动即崩。** `buildRegistry` 遇重复抛 `duplicate_rpc_method:<name>`（`src/main/runtime/rpc/core.ts:373-375`），不是运行时错误。加方法前先搜全仓方法名。
19. **`orchestration.` 前缀带强制检查。** 没有 access check 的 orchestration 方法在注册时抛 `orchestration_method_without_access`（`core.ts:376-379`）。这是唯一按名字前缀施加的注册期约束。
20. **命令级布尔 flag 不接受 `=false`。** 只有全局开关有「`=false` 表示关」的语义（`cli-argument-boundary.ts:85-88`），命令级带值直接 `invalid_argument`（`args.ts:273-276`）。

### 看起来可扩展、实际有硬编码边界的地方

| 看起来能扩展 | 实际边界 | 出处 |
| --- | --- | --- |
| 加新工具 | 必须同时改 spec、manifest、handler、format 四处 | `handler-group-manifest.ts:14-19`、`dispatch.ts` |
| 给工具加参数类型 | `AgentContextCommand.flags` 只有名字 | `agent-context.ts:13` |
| 按模式过滤工具清单 | 只有 `hidden` 与 MCP 层，没有 read-only 模式 | `agent-context.ts:29` |
| 用 plugin 拦所有 agent 的工具 | 只有 Claude 等答案 | `agent-tool-plugin-hooks.ts:51-52` |
| 在客户端做参数校验 | 类型校验在主进程 Zod | `prologue:103-106` |
| 给工具加确认弹窗 | 没有 per-call 确认 | `computer.ts:24-158` |
| 自定义退出码 | 只有 `orca plugin` 有 2/3 | `cli-exit-code.ts:10-13` |

## 自检问题

<details><summary>1. 为什么 `orca agent-context` 被设计成不依赖运行中的 Orca？</summary>

因为它的职责是「让模型在动手之前知道有哪些工具」。如果它需要连 runtime，那么在最需要它的场景（Orca 没启动、SSH 里、headless、daemon 正在重启）它会失效。

证据：`src/cli/specs/introspection.ts:10-12` 的 notes 原文「Pure local read of the command registry — works without a running Orca app, so it is safe over SSH and in headless contexts.」实现上 `buildAgentContext`（`src/cli/discovery/agent-context.ts:27-52`）只读 spec 数组，不碰 client。

对照：`--help` 也是纯本地，所以两者可以互为备份。而真正需要 runtime 的命令在 `validateCommandAndFlags` 之后才建连接（`src/cli/cli-main.ts:114` 在 `:200` 之前），参数错误不会浪费连接。

</details>

<details><summary>2. `hidden: true` 的命令会不会出现在 agent 的工具清单里？会不会因此无法被调用？</summary>

不会出现在清单里，但完全能被调用。

`buildAgentContext` 明确过滤（`src/cli/discovery/agent-context.ts:29-30`，注释「Hidden commands dispatch but stay off discovery surfaces」），`suggestCommands` 也跳过 hidden（`command-suggestion.ts:64-66`），避免模型被建议去跑内部命令。

但 dispatch 不看 hidden：`orca mcp connect`、`orca mcp exec`、`orca mcp env` 都是 `hidden: true`（`src/cli/specs/mcp.ts:24`、`:34`、`:44`），它们由 Orca 写进 agent 的 MCP 配置文件，由 agent 作为 MCP server 启动，而不是由模型在 shell 里敲。

所以「清单」是一个面向模型的推荐视图，不是权限边界。

</details>

<details><summary>3. 一次 `orca terminal read` 从 argv 到终端数据，中间有几层校验？</summary>

三层，且职责不重叠。

第一层在 CLI 进程、连 runtime 之前：`validateCommandAndFlags`（`src/cli/arguments/args.ts:227-281`），检查命令存在、flag 白名单、布尔 flag 不带值、必带值的 flag 有值、位置参数与 flag 不冲突。这一层不知道值是什么类型。

第二层在主进程准入：`parseRpcRequestParams`（`src/main/runtime/rpc/dispatch/rpc-request-admission-prologue.ts:103-106`），用方法声明的 Zod schema 解析 `params`（`terminal.read` 用 `TerminalRead`，见 `terminal-query-methods.ts:145`）。这是唯一的类型校验。

第三层在 handler 内部：业务性互斥，例如「`--screen` 不能与游标同用」在 CLI 侧拒绝（`terminal.ts:103-110`），「老 host 没有 `source`」在结果回来后拒绝（`terminal.ts:118-123`）。这一层不是参数格式，是能力探测。

</details>

<details><summary>4. 谁能调用 `desktop-control` 档的方法？</summary>

只有拿到该授权的调用者。`RUNTIME_DEVICE_GRANTS = ['desktop-control']`（`src/main/runtime/rpc/callers/rpc-method-permission.ts:24-26`）说明：配对运行时客户端必须在对配时获得 `desktop-control` 授权，并且永远拿不到 `pairing-admin`（`:3` 的注释）。

本机 owner 调用者默认拥有全部（`OWNER_RPC_CALLER_SCOPE` 是 `admitRpcRequest` 的兜底，`prologue:64`）。移动端另有一份方法白名单（`:2` 注释）。

这也解释了为什么 `orca computer` 没有 `--confirm`：闸门在「这个调用者有没有被授予桌面控制」，而不是「这次调用要不要问人」。

</details>

<details><summary>5. 工具输出有全局长度上限吗？超长时模型怎么知道该继续读？</summary>

没有全局上限。`TOOL_OUTPUT_MAX_CHARS = 20_000` 与 `capToolOutput` 只被 Google 系工具调用（`src/cli/google/google-files-format.ts:59`、`src/main/google/google-sheets.ts:19` 等）。

终端这类会产生无限输出的工具走分页：`cursor` + `limit`（`terminal-query-methods.ts:145-146`），并且格式化层直接把下一步命令写进输出：`warning: output limited; continue with --cursor N`（`src/cli/terminals/terminal-format.ts:169`）。保留区被覆盖时给的是另一句：`page retained output with --cursor <oldest> --limit <count>`（`:177`），因为那两种情况能做的事不同。

被截断时一定有标记，不会静默：`truncationNote` 输出 `[Orca: truncated at K of N characters. ...]`（`src/shared/tool-output-limits.ts:32-34`），文件头注释写明「never silently」。

</details>

<details><summary>6. 插件能阻止一次工具调用吗？对所有 agent 都有效吗？</summary>

能，但只对 Claude Code 有效。

`agent.tool.before` 的 result 支持 `{ deny }`，deny 时 Orca 回给 Claude 一个 `permissionDecision: 'deny'` 与 `permissionDecisionReason: "<pluginKey>: <reason>"`（`src/main/agent-hooks/tool-events/agent-tool-plugin-hooks.ts:76-80`），person 仍然会被正常询问（`plugin-hook-payloads.ts:188-203` 的 summary 原文：`the person is still asked as usual`）。

对其他 agent，`decides` 条件不成立（`:51-56`），只上报不等待，返回值被忽略。SSH/WSL host 上的 agent 完全不挂钩。

另外两点：预算是 6 秒（`:16`），超时按放行处理；非 deny 的异常也放行（`:75-81`），即 fail open。

</details>

<details><summary>7. 为什么 Orca 不把 `orca` CLI 包成一个 MCP server？</summary>

因为那会把「工具面」绑到一个协议上，而 Orca 要支持十几种 agent，其中相当一部分在同一台机器的终端里、只需要 shell。

CLI 方案的三个实际好处在代码里都能看到：`orca agent-context` 可以离线输出工具清单（`agent-context.ts:27-52`）；工具文档随二进制版本化（`skills/orca-cli/SKILL.md:45-70` 用 `ORCA skills get orca-cli` 取版本匹配的指南）；错误与分页提示就是普通的 stdout 文本，任何 agent 都能读。

代价也写在代码里：没有结构化参数 schema（`flags: string[]`，`agent-context.ts:13`），没有统一的返回值类型（每个命令一个 formatter），无法在协议层做超时/取消（只能靠 CLI 的进程与 `RuntimeClient` 超时）。

MCP 仍然存在，但只用于**外部**工具：host 列表里的 server、bot 自有的 tools、以及 `orca mcp connect` 这样的桥。Orca 自己的命令没有走这条路。

</details>

<details><summary>8. 「MCP server 被关掉」时 agent 会看到什么？为什么这样设计？</summary>

会看到一个正常在线、但工具列表为空的 server。

`bridgeMcpServer` 里 `connection.on` 为假时调用 `serveNoTools(version)` 并返回 0（`src/main/mcp-servers/agent-files/mcp-connect-bridge.ts:29-32`），`serveNoTools` 用 `answerWithNoTools(stdio, version)` 起一个 stdio server，然后等 shutdown 再关闭（`:48-55`）。

理由写在文件头（`:1-4`）：「A server that's off for the session answers as one with no tools and stays up, so the agent never shows it failing.」如果这里返回错误，agent 的 UI 会出现一个持续报错的 MCP server，而用户只是暂时关掉了它。

这是「观测影响最小化」原则的又一例：关掉的东西不该变成噪音。同样的取舍在 plugin hook 的 fail open（`agent-tool-plugin-hooks.ts:58-81`）与 `agent.tool.after` 的「只上报不等待」（`:47-50`）里重复出现。

</details>
