## 05 token 节约：不重建、只追加，与两套上限

这篇只回答一个问题:Orca 为了让一次对话少花 token、少发请求，在代码里实际做了什么，以及这些做法在哪里打了折。

先把结论摆在前面，后面每一节都是在证伪或细化这三句话。

**第一，Orca 几乎不重建上下文。** 会话的真实上下文活在 provider 子进程自己的 transcript 里(Claude 的 session、Codex 的 thread、Pi 的 session)。Orca 这一侧只做两件事:启动时投递一次常驻指令，之后每一轮只投递"这一轮新增的东西"。所以本篇最大的省 token 机制不是"把 system prompt 写短"，而是"永远不重发 system prompt"。这一点决定了后面所有的设计:压缩为什么必须由 provider 执行、缓存为什么只能观测不能干预、增量为什么按指纹算而不是按文件算。

**第二，上限有两套，作用对象完全不同。** 面向模型的是 `TOOL_OUTPUT_MAX_CHARS = 20_000`，面向落盘与重放的是 `JOURNAL_TOOL_OUTPUT_CAP_BYTES = 64 * 1024`。前者只在本仓库自己产出的工具上生效(实测只有 Google 系五个调用点)，后者只影响保存下来的字节和之后的重放，不影响当前这一轮模型读到什么。把两者混为一谈，会得出"Orca 把工具输出压到 20k"的错误印象。

**第三，压缩的触发权大半不在 Orca 手里。** 用户敲 `/compact`、provider 自己触发 auto-compact，这是两条主路。Orca 唯一主动发起的压缩是 idle compaction，它的门槛是三个条件同时成立:缓存是 1 小时档、上下文已过 200k、且到了缓存寿命的 90%。这个门槛写得非常窄，窄到在默认 5 分钟缓存下它根本不会触发。

阅读范围限于源码，没有运行任何东西。凡是"没生效"的判断，都附了调用点统计或常量条件，可以自己复核。

## 文件地图

先说清楚哪几个文件在管这件事。行数是文件总行数，关键行是本文重点引用的位置。

| 文件 | 行数 | 职责 | 关键行 |
| --- | --- | --- | --- |
| `src/shared/tool-output-limits.ts` | 47 | 模型侧答案上限的常量、分页与截断标记 | `:7` `:8` `:10` `:32` `:37` |
| `src/main/native-chat/agent-session-journal/journal-tool-output-cap.ts` | 135 | 落盘侧 64 KiB 头尾截断 | `:14` `:16` `:57` |
| `src/main/native-chat/agent-session-journal/journal-stored-output-compaction.ts` | 297 | 行内 output 换成 blob、分页扫描 | `:31` `:185` `:193` |
| `src/main/native-chat/agent-session-wire/recovery/structured-agent-session-idle-compaction.ts` | 216 | 唯一主动压缩的调度者 | `:31` `:72` `:145` |
| `src/main/native-chat/agent-session-wire/operations/structured-conversation-compaction.ts` | 200 | `/compact` 与 idle 的命令投递 | `:37` `:165` |
| `src/main/native-chat/agent-session-wire/operations/structured-conversation-command.ts` | — | 压缩命令的自由文本约定 | `:44` |
| `src/main/acp/turns/acp-compaction-turn.ts` | 207 | ACP 侧压缩轮的状态机 | `:27` `:140` `:170` `:193` |
| `src/main/pi/rpc/rpc-compaction.ts` | 139 | Pi 侧压缩去重与 noop 识别 | `:48` `:69` `:104` `:115` |
| `src/main/codex/structured/journal/codex-structured-journal-compactions.ts` | 131 | Codex 压缩账本与用量 | `:14` `:23` `:106` |
| `src/main/claude/structured/journal/claude-journal-compactions.ts` | 122 | Claude compact_boundary 记账 | `:16` `:32` `:107` |
| `src/shared/agent-session/conversation-context/agent-session-compaction.ts` | 73 | 压缩行在 journal 里的统一形状 | `:28` `:35` |
| `src/shared/agent-session/conversation-context/agent-session-context-usage.ts` | 147 | context 用量的四个状态与口径 | `:12` `:31` `:51` |
| `src/main/claude/context-usage/claude-prompt-cache-clock.ts` | 56 | 从 `message_start` 反推缓存寿命 | `:16` `:38` `:51` |
| `src/main/native-chat/agent-session-timeline/turn-context-usage-throttle.ts` | 189 | 用量写入节流(不是 token 节省) | `:1` `:40` |
| `src/main/acp/launch/acp-instructions.ts` | 394 | 每家 agent 的常驻指令投递通道 | `:1` `:59` `:293` |
| `src/main/bots/bot-preamble.ts` | 273 | bot 系统提示的固定段落顺序 | `:180` `:202` |
| `src/main/bots/bot-turn-context.ts` | 340 | 每轮只发增量 | `:175` `:200` `:203` |
| `src/main/bots/bot-turn-rules-update.ts` | 93 | Tools 与 Rules 的指纹去重 | `:10` `:61` |
| `src/main/bots/bot-turn-memory-update.ts` | 201 | MEMORY 与 SOUL 的差分 | `:98` `:135` |
| `src/shared/bot-memory-lines.ts` | 360 | 首 200 行进上下文 | `:8` `:34` |
| `src/main/native-chat/agent-session-wire/delivery/structured-agent-session-handover-dispatch.ts` | 129 | 不重发原则的落点之一 | `:17` |
| `src/main/native-chat/agent-session-wire/operations/structured-agent-session-late-dispatch.ts` | 97 | unknown 结果不重发 | `:11` `:45` |
| `src/shared/agent-session/failures/agent-session-usage-limit.ts` | 82 | 额度窗口(不是预算) | `:5` `:20` |

有三处最容易看错，先点名:

1. 上限不是一套，是两套，而且两套的作用位置隔了一整个进程边界。
2. 压缩不是一个人做的，至少三方都能触发，代码里对三方的记账方式各不相同。
3. 缓存断点不是 Orca 打的。全仓搜不到一处 `cache_control`，Orca 只读 `message_start` 里 provider 自己报的写入量。

## 上下文构成与缓存前缀

### 一次 launch 到底交出去什么

Claude 系走 SDK options，Orca 能写进 system prompt 的只有尾巴上的 append:

```ts
// src/main/claude/structured/launch/claude-bot-session-options.ts:31-45
// Claude loads every linked project's skills, so the section lists none as unloaded.
const own = await basis.instructions(linkedSkillsSection(linked, []))
// Managed settings that refuse --mcp-config would stop Claude starting; it starts without them.
const toolsOff = tools.servers.length > 0 && refused.mcpConfig
// Only a bot's own tools are announced off; the host list's go quietly (its settings page says why).
const ownOff = toolsOff && tools.servers.length > tools.hostNames.size
const instructions = ownOff
  ? [own, botToolsOffInstruction("your organization's Claude Code managed settings refuse them")]
      .filter(Boolean)
      .join('\n\n')
  : own
return {
  ...(instructions
    ? { systemPrompt: { type: 'preset', preset: 'claude_code', append: instructions } }
    : {}),
```

`preset: 'claude_code'` 意味着基础提示由 provider 提供且永远不变，Orca 的文本全部落在 append 段。这个位置对缓存的含义很重:append 位于 system prompt 尾部，它一旦变化，整段对话的前缀缓存全部作废。所以这段文本必须是"每次 launch 都一样"的。

非 Claude 的 agent 没有统一通道，`acp-instructions.ts` 文件开头一句话说完了:

```ts
// src/main/acp/launch/acp-instructions.ts:1
// ACP has no standard channel for standing instructions; each agent takes them its own way.
```

于是每种 agent 一条投递路径，形态差别极大。下表按源码里的注释整理，可以看到"省"的着力点其实五花八门:

| agent | 通道 | 重开对话是否重投 | 源码 |
| --- | --- | --- | --- |
| Grok | `sessionMeta.rules` | 保留首次 | `acp-instructions.ts:95` |
| Antigravity | `_meta.antigravity.systemPrompt.append` | 保留首次 | `acp-instructions.ts:101` |
| OpenCode 1.x | `OPENCODE_CONFIG_CONTENT` 内联 | 每次 | `acp-instructions.ts:129` |
| Kilo / Mimo | `KILO_CONFIG_CONTENT` / `MIMOCODE_CONFIG_CONTENT` | 每次 | `acp-instructions.ts:140` |
| OpenCode 2.x | 临时 config 目录 | 每次 | `acp-instructions.ts:147` |
| OMP / Auggie | `--append-system-prompt=<文件路径>` | 每次 | `acp-instructions.ts:169` |
| Kiro | `sessionMeta.kiro.steering` | 保留首次 | `acp-instructions.ts:175` |
| 支持 file 变体的 | `--append-system-prompt-file` | 每次 | `acp-instructions.ts:180` |
| Cursor | 会话开启时放规则文件 | 每次 | `acp-instructions.ts:187` |
| Hermes | `.hermes.md` | 每次 | `acp-instructions.ts:193` |
| Kimi | `.kimi-code/AGENTS.md` | 保留首次 | `acp-instructions.ts:201` |
| Goose | `.goosehints` | 每次 | `acp-instructions.ts:209` |
| Gemini | `GEMINI.md` + 信任工作区环境变量 | 每次 | `acp-instructions.ts:216` |
| Qwen | `QWEN.md` | 每次 | `acp-instructions.ts:223` |
| Cline | `.cline/rules/orca.md` | 每次 | `acp-instructions.ts:230` |
| Devin | `AGENTS.local.md` | 保留首次 | `acp-instructions.ts:237` |
| CodeBuddy | `CODEBUDDY.local.md` | 每次 | `acp-instructions.ts:244` |
| Copilot | `.github/instructions/orca.instructions.md` | 每次 | `acp-instructions.ts:252` |
| DSH | Cordis `--patch` 插件的 systemPrompt section | 每次 | `acp-instructions.ts:267` |

`--append-system-prompt` 形式的路径化投递有一个与 token 无关但同类的好处，注释写得很直接:

```ts
// src/main/acp/launch/acp-instructions.ts:169-173
// OMP and Auggie, both built on Pi, read the file; a path keeps the text out of the process list
// and clear of argument-length limits.
export const deliverAppendSystemPromptInstructions = givenEachStart(async ({ file }) => ({
  args: [`--append-system-prompt=${await file()}`]
}))
```

这句话点出的两个限制(进程表可见性、命令行长度)都不是 token 问题，但它们和 token 问题共用同一个约束:常驻文本不能无限长。CodeBuddy 那条注释把限制说透了:它的 `--append-system-prompt` 只收内联文本，而一段长到几百行的 bot preamble 会顶爆 Windows 的命令行长度上限。所以"文件投递"这类做法，在 Windows 上是必需，不是偏好。

### 写文件的那一侧也要防半截

常驻指令写到工作区的做法有一个不容易想到的漏洞:如果直接覆盖写，正在运行的 agent 可能读到写了一半的文件。源码用临时文件加改名解决的:

```ts
// src/main/acp/launch/acp-instructions.ts:293-312
// (writeAcpInstructionsFile: 每 chat 一个文件，每次 launch 重写)
// 先写 `.${randomUUID()}` 再 rename，整文件替换，运行中的子进程不会读到半截
```

同一处的失败语义是"拒绝启动"而不是"带着错误指令启动":投递失败抛 `cannot take this chat's standing instructions, so it did not start`(`acp-instructions.ts:363`)。这是 token 经济学的一个前提:指令没送到就开跑，等于整轮都白花钱。

### 稳定段与变化段

把一次请求里的文本按"变化频率"分层，才能看出哪些设计是为了保住缓存前缀。

| 段 | 谁写 | 变化频率 | 对前缀缓存的影响 |
| --- | --- | --- | --- |
| claude_code preset 基础提示 | provider | 永不变 | 位于最前，命中率最高 |
| Orca 的 append 指令 | Orca | 每次 launch 重建，同一 chat 内容不变 | 位于 system prompt 尾部，一变则整段对话失效 |
| bot 的 Tools 与 Rules | Orca 构建期文本 | 跟着 build 版本走 | 用指纹挡在会话中段再发 |
| SOUL.md | 用户或 bot | 随时 | 不重写 system prompt，改为轮内差分 |
| MEMORY.md | 用户或 bot | 随时 | 同上，且首 200 行入上下文 |
| 链接的 skills 清单 | Orca | 链接变化时 | 在 launch 时算进 append |
| 用户这一轮 | 用户 | 每轮 | 追加在尾部，前缀不动 |

这张表解释了 Orca 为什么把 SOUL 和 MEMORY 的处理做得那么麻烦:它们本来最该进 system prompt(语义上是常驻指令)，但一进就破坏前缀。所以它们被降级成"轮内的替换式更新"，见下一节。

### bot 系统提示的固定顺序

`buildBotPreamble` 把段落顺序写死，顺序本身就是缓存策略:

```ts
// src/main/bots/bot-preamble.ts:180-196
export function buildBotPreamble(input: {
  name: string
  /** The bot's own agent, which its workers start on. */
  agent: BotAgent
  soul: string | null
  memory: string | null
}): string {
  const { tools, rules } = botRulesSections(input.agent)
  return [
    `You are ${input.name}, a bot that runs in Orca. Your home is the current folder.`,
    tools,
    `## SOUL.md\n\n${input.soul?.trim() || '(empty)'}`,
    botNameLine(input.name),
    `## MEMORY.md\n\n${quotedBotMemory(input.memory)}`,
    rules
  ].join('\n\n')
}
```

六段全部是固定位置，没有一段是按条件插入到中间的:身份在最前，工具与规则在两翼，用户内容夹在中间。`botNameLine` 被单独插在 SOUL 与 MEMORY 之间:

```ts
// src/main/bots/bot-preamble.ts:175-178
/** Follows SOUL.md, so the current name outranks one SOUL.md states; a rules update restates it,
 *  so a rename reaches running chats. */
export const botNameLine = (name: string): string =>
  `Your name is ${name}. If SOUL.md names you differently, use ${name}.`
```

这句名字行出现两次(开头一句、中间一句)看起来浪费，实际是在防一种很贵的错误:SOUL.md 里如果写了另一个名字，模型可能整轮按那个名字自称，之后每一条后续请求都带着这个错误身份。用十几个 token 换掉"整段对话被污染"，划算。

Tools 与 Rules 的文本按 `agent + 团队共享开关` 缓存:

```ts
// src/main/bots/bot-preamble.ts:202-215
// Share the build-owned text across sessions on the same provider and sharing mode.
const botRulesByKey = new Map<`${BotAgent}:${0 | 1}`, BotRulesSections>()
// ...
return Object.freeze({ tools, rules, block })
```

这个 Map 省的是字符串拼接与内存，看上去与 token 无关。但它保证了一件对缓存至关重要的事:同一 provider、同一共享模式下的两个会话，Tools 与 Rules 字节级完全一致。字节一致才谈得上前缀一致。这里是一个"看起来省 CPU、实际省缓存"的例子。

MEMORY.md 只加载前 200 行:

```ts
// src/shared/bot-memory-lines.ts:8
// Lines of MEMORY.md a session loads at start; the rest stays on disk for the bot to read.
export const BOT_MEMORY_INDEX_LINE_CAP = 200
```

为什么单位是行而不是字符:一条 fact 就是一行，按行截断不会把一条记忆切一半，模型也就不会读到"半条规则"并据此行动。`loadedBotMemoryLines` 同时返回 `omitted` 计数(`:34-41`)，让上层能说"还有多少条没给你"，而不是让模型以为已经看全了。

### 每轮只发增量

`bot-turn-context.ts` 的 `plan()` 是整个仓库里最直接的 token 经济学:先指纹比较，再决定要不要拼文本。

```ts
// src/main/bots/bot-turn-context.ts:175-199
const soul = fingerprint(files.soul)
const memory = fingerprint(files.memory)
// ...
const memoryNow = memory !== entry.memory ? botMemoryUpdateText(entry.memoryText, files.memory) : null
const topicsNow = ...
const soulNow = soul !== entry.soul ? botSoulUpdateText(files.soul) : null
const others = recent && recent.key !== entry.recentChats ? recent.text : null
```

拼装处只有一行，但这一行定义了"什么时候一个字都不发":

```ts
// src/main/bots/bot-turn-context.ts:198-207
const workNotes = [work, unanswered?.text].filter(Boolean)
const updates = [soulNow, memoryNow, topicsNow, skillsNow?.text, others].filter(Boolean)
if (updates.length === 0 && !rules && workNotes.length === 0) {
  return withOrcaRules(sessionId, entry, held, null)
}
return withOrcaRules(sessionId, entry, held, {
  text: [...(rules ? [rules] : []), ...updates, ...workNotes].join('\n\n'),
  ...(changed.length > 0
    ? { note: botContextNoteBody({ botId: entry.botId, changed }) }
    : {}),
```

注意最后那个 `null`:全无变化时返回的是"没有 prepend 文本"，而不是"一段说没有变化的话"。空文本比"一切如常"四个字便宜，而且不会给模型一个多余的注意力落点。

差分粒度由"模型实际看到了多少"决定，不由文件有多大决定:

```ts
// src/main/bots/bot-turn-memory-update.ts:98-113
export function botMemoryUpdateText(had: string | null, now: string | null): string | null {
  const current = now?.trim() ?? ''
  const loaded = loadedBotMemory(current)
  const facts = had !== null && onlyBotMemoryFactsChanged(had, loaded)
  // A fact pushed past the loaded lines is still in the file, so it is not told as removed.
  const told = facts && {
    added: botMemoryChange(had, loaded).added,
    removed: botMemoryChange(had, current).removed
  }
  if (told && isEmptyBotMemoryChange(told)) {
    return null
  }
  return told && changedLines(told) <= countBotMemoryLines(loaded)
    ? `${COPY.memoryChange}\n${changeBlock(told)}`
    : `${COPY.memory}\n\n${quotedBotMemory(current)}`
}
```

判断条件是"变化的行数 ≤ 模型当前加载的行数"。模型只记得前 200 行，所以只有这 200 行范围内的增删值得差分;超出范围的改动它本来就没读过，发差分反而制造幻觉。代码里还有一处上限同理:

```ts
// src/main/bots/bot-turn-memory-update.ts:20-24
// Bounds on the topic files read each turn and on what is said of them
// BOT_MEMORY_TOPICS = { files: 100, keptBytes: 20_000, lines: 20, chars: 3_000 }
// A file larger than this (bytes) is never read: remembered by size and time, said by name
```

一个超过 20 KB 的 topic 文件不会被读，只用 `size:mtime` 当指纹，然后按名字告诉模型"这个文件变了，自己去看"。这是把"读一遍的成本"转成"一次文件读取的成本"，由 agent 自己决定要不要花。

### 指纹与"至少一次"

Tools 与 Rules 的更新用一个常量版本号加 sha256:

```ts
// src/main/bots/bot-turn-rules-update.ts:10-21
// Bumped when stored keys stop vouching for contexts; v2: resumed Claude kept its first prompt
const KEY_VERSION = 'v2'
const rulesText = (rules: BotRulesSections): string => `${botNameLine(name)}\n\n${block}`
const botRulesKey = (rules) => fingerprint(`${KEY_VERSION}\n${rulesText(rules)}`)
const COPY = '[Orca rules update: your name and the Tools and Rules below replace the earlier ones in your instructions; nothing else changes.]'
```

`v2` 那条注释是整篇里最有价值的一行历史记录:它承认 v1 判断错了一次。依据是"恢复的 Claude 保留了它第一次的 prompt"，所以"我以为它已经换过 system prompt"这个前提不成立。版本号的意义不是让文本变化，而是让存量的旧指纹全部作废，强制重发一次。

发送判定与"至少一次"语义，函数的文档注释把规则写死了:

```ts
// src/main/bots/bot-turn-rules-update.ts:58-60
/** `plan` with the block put first when the agent may not hold it, or only its receipt owed when the
 *  launch gave it. At least once: only a written receipt moves `held`, so an unwritten one (a crash,
 *  a takeover) sends the block again. */
```

```ts
// src/main/bots/bot-turn-rules-update.ts:74-92
  const key = botRulesKey(rules)
  const send = rules.held !== key
  if (!send && rules.recorded === key) {
    return plan
  }
  return {
    ...plan,
    text: [
      ...(send ? [`${COPY}\n\n${rulesText(rules)}`] : []),
      ...(plan?.text ? [plan.text] : [])
    ].join('\n\n'),
    instructionsKey: key,
    given: (receipt) => {
      plan?.given(receipt)
      if (receipt.instructionsRecorded) {
        keep({ ...rules, held: key, recorded: key })
      }
    }
  }
}
```

宁可重发也不假设送达:重发一次 block 是几百 token，判错的代价是整轮按过时规则运行，之后还要再纠正一次。这个取舍在别处会反过来(见"预算与重试"里的 unknown 不重发)，区别在于这里的失败代价是"规则错误持续"，那里的失败代价是"重复投递一整段上下文"。

### 缓存断点不在 Orca

全仓搜索 `cache_control` 零命中。与缓存相关的代码只出现在读取侧:

- `src/main/claude/context-usage/claude-prompt-cache-clock.ts:39` 读 `ephemeral_5m_input_tokens`
- `src/main/claude-usage/transcript-record-parser.ts:42` 把同一个字段当可选项解析

也就是说，断点位置、缓存条数、TTL 档位全由 provider CLI 决定，Orca 只是观测结果。这个结论直接推出后面 idle compaction 的全部设计:既然 Orca 不能延长缓存，那就在缓存到期之前把上下文压小，好让下一次请求不必带着全量历史去重建缓存。

观测到的缓存时钟长这样:

```ts
// src/main/claude/context-usage/claude-prompt-cache-clock.ts:21-26
/** The main thread's prompt cache, from the lifetime each request's `message_start` says it wrote. */
export type AgentSessionPromptCacheClock = {
  requestedAt: number
  ttlMs: number
  contextTokens: number
}
```

三个字段正好是 idle compaction 判定所需的全部输入，没有多余的。这份时钟由谁供给也很明确:`src/main/claude/structured/claude-structured-session-adapter.ts:223` 把 translator 的 `promptCache.current` 暴露成 `promptCacheClock`，路由层在 `adapter-router.ts:167` 按会话取。

## 裁剪与压缩

### 两套上限

| 面向 | 常量 | 值 | 定义处 | 谁执行 | 模型能否看到 |
| --- | --- | --- | --- | --- | --- |
| 模型 | `TOOL_OUTPUT_MAX_CHARS` | 20 000 字符 | `src/shared/tool-output-limits.ts:8` | Orca 自己的工具实现 | 能看到截断标记 |
| 模型 | `TOOL_TEXT_PAGE_CHARS` | 16 000 字符 | `src/shared/tool-output-limits.ts:10` | 同上，分页默认值 | 能看到下一页偏移 |
| 模型 | `TOOL_LIST_PAGE_SIZE` | 20 条 | `src/shared/tool-output-limits.ts:7` | 列表类工具 | 能看到页 |
| 模型 | `TOOL_DOWNLOAD_MAX_BYTES` | 2 900 000 字节 | `src/shared/tool-output-limits.ts:13` | 下载类工具 | 能看到大小 |
| 存储与重放 | `JOURNAL_TOOL_OUTPUT_CAP_BYTES` | 65 536 字节 | `journal-tool-output-cap.ts:14` | journal 写入路径 | 只能看到头尾 |

### 20k 与 16k 的关系

两个数不是重复定义，16k 是为了给 Orca 自己的包装行留余量:

```ts
// src/shared/tool-output-limits.ts:7-13
export const TOOL_LIST_PAGE_SIZE = 20
export const TOOL_OUTPUT_MAX_CHARS = 20_000
/** A text page leaves room under the cap for Orca's lines and fences around it. */
export const TOOL_TEXT_PAGE_CHARS = 16_000
/** The most bytes one answer carries (a download, an attachment): base64 of this fits a paired
 *  server's 4 MiB reply with room to spare. */
export const TOOL_DOWNLOAD_MAX_BYTES = 2_900_000
```

4 000 字符的差额要装:围栏、来源标注、"还有下一页"的提示、不可信内容的包裹标签。下载上限那条注释还顺手解释了 2.9 MB 这个怪数:base64 之后要塞进配对服务 4 MiB 的回复里。

分页函数的语义就是"不切坏字符":

```ts
// src/shared/tool-output-limits.ts:15-29
export function pageOfText(
  text: string,
  offset = 0,
  size = TOOL_TEXT_PAGE_CHARS
): { text: string; total: number; nextOffset?: number } {
  const start = Math.min(Math.max(0, offset), text.length)
  const page = sliceAtCodeUnitLimit(text.slice(start), size)
  const end = start + page.length
  return {
    text: page,
    total: text.length,
    ...(end < text.length ? { nextOffset: end } : {})
  }
}
```

`sliceAtCodeUnitLimit` 来自 `src/shared/text/surrogate-safe-text-slice`(`:5` 的 import)。它保证切点不落在一个代理对的中间，代价是一页可能只有 15 999 个字符。这个代价被测试固定下来了:

```ts
// src/shared/tool-output-limits.test.ts:6-8
expect(pageOfText(text).nextOffset).toBe(15_999)
expect(pageOfText(text, 15_999)).toEqual({ text: '\u{1f600}z', total: 16_002 })
expect(capToolOutput('ab\u{1f600}z', 'Read a smaller page.', 3)).toBe(...)
```

第二条测试是在伪造的偏移上再取一页，验证 emoji 被完整还原而不是变成两个替换符。第三条验证截断标记的措辞。这类测试存在的原因很实际:一个坏掉的 UTF-16 切点会让模型读到乱码，然后花一整轮去猜那是什么。

### 截断标记：告诉模型"被截了，怎么看到别的"

```ts
// src/shared/tool-output-limits.ts:31-34
/** Orca's line saying content was cut, and how to see less at once. */
export function truncationNote(length: number, hint: string, kept: number): string {
  return `[Orca: truncated at ${kept} of ${length} characters. ${hint}]`
}
```

这个标记有三重作用，缺一个都会让模型行为变差:

1. 给出 `kept` 与 `length` 两个数，模型能自己判断"还差多少"，进而决定继续要还是换策略。
2. `hint` 是可执行建议，不是道歉语。注释写的是 "how to see less at once"，即让模型主动缩小范围。
3. 格式固定、可被测试断言，避免不同工具各写一套措辞。

文件头的三条注释把整套约定压缩成三行:

```ts
// src/shared/tool-output-limits.ts:1-3
// How much one tool answer may hand an agent: lists are pages, long text is paged by offset, and
// content still too long is cut with a marker that says so, never silently. Orca's own paging lines
// go after the capped content, so they always survive.
```

第三句是最容易写错的地方:`capToolOutput` 会把尾部切掉，所以"还有下一页"这类行必须加在 cap 之后，否则它自己先被切了。顺序即正确性。

```ts
// src/shared/tool-output-limits.ts:36-43
/** Content cut at the limit with a marker naming how to see less at once; add paging lines after. */
export function capToolOutput(text: string, hint: string, max = TOOL_OUTPUT_MAX_CHARS): string {
  if (text.length <= max) {
    return text
  }
  const clipped = sliceAtCodeUnitLimit(text, max)
  return `${clipped}\n${truncationNote(text.length, hint, clipped.length)}`
}
```

`max` 有默认值也意味着调用方可以自己定预算。`src/google/google-sheets.ts:19` 就是这么做的:

```ts
// src/main/google/google-sheets.ts:19
const READ_BUDGET_CHARS = TOOL_OUTPUT_MAX_CHARS - 2_000
```

表格读取留 2 000 字符给表头、行列标记与说明行，剩下的才是数据。这是"先给自己留包装开销，再分配内容预算"的写法，比在末尾补一句"被截断了"要好。

### 落盘侧的 64 KiB 头尾截断

这一段与模型无关，但常被误当成模型侧的节约。文件头的注释先说清楚它管什么:

```ts
// src/main/native-chat/agent-session-journal/journal-tool-output-cap.ts:13-14
/** A finished tool call's saved output keeps at most this many bytes, its start and end. */
export const JOURNAL_TOOL_OUTPUT_CAP_BYTES = 64 * 1024
```

截断标记本身也被写进那段字节里，总字节数是原始大小:

```ts
// src/main/native-chat/agent-session-journal/journal-tool-output-cap.ts:16-18
function capMarker(byteLength: number): string {
  return `\n… output truncated when saved, ${byteLength} bytes in total …\n`
}
```

领先的换行与结尾的换行让标记不会和首尾字节粘在一起；`byteLength` 是原始大小，所以读到一个截断行也能知道它原来多大。

为什么保留头尾而不是只保头:

```ts
// src/main/native-chat/agent-session-journal/journal-tool-output-cap.ts:57-60
// The saved row keeps an output's first and last bytes; the middle is gone for good, as in a
// terminal's scrollback.
```

终端 scrollback 这个比喻是有意的:一次构建或一次测试运行，开头是命令与配置，结尾是结果与报错，中间才是没人看的日志行。保头尾等于保"输入什么"和"结果如何"。

切的时候要按字节预算扣掉标记本身，并且不能切坏 UTF-8 序列:

```ts
// src/main/native-chat/agent-session-journal/journal-tool-output-cap.ts:21-29
const budget = JOURNAL_TOOL_OUTPUT_CAP_BYTES - Buffer.byteLength(capMarker(byteLength))
// 头尾各留 budget / 2，分别用 clampUtf8TextPrefix 与 clampUtf8TextTail
```

重放要和原写入读到同一份字节，否则重开对话会看到与当初不同的内容，模型据此得出的结论也会变。所以还配了一组判定函数:

```ts
// src/main/native-chat/agent-session-journal/journal-tool-output-cap.ts:100-135
// isCapCut / isWholeOfCutOutput / withSavedCutOutput
```

`capToolOutputPayload` 另外保留了 `byteLength` 与 `digest`(`:43-55`)，`truncated: true` 是显式字段而不是"看字符串里有没有省略号"。这一点值得记:用标记字符串当状态位，早晚会被一段碰巧包含省略号的正常输出骗到。

### 行内 output 换成 blob

journal 里每条工具结果原本整段存在行记录里。`journal-stored-output-compaction.ts` 做的是"把行内的大字段搬到 blob 表、把已验证行里重复的内联预览删掉、保留 saved output 文本"(`:179-184` 的文档注释)。它省的是 SQLite 页数与读放大，不是 token，但它和工具输出上限是同一条链上的东西:都在限制"一次读取要把多少字节搬进内存"。

预算全部是显式常量，且是"每页一小口"的形状:

```ts
// src/main/native-chat/agent-session-journal/journal-stored-output-compaction.ts:31-37
const SCAN_ROWS = 512
const INSPECT_ROWS = 128
const PAGE_REWRITE_BYTES = 128 * 1024
const PAGE_WORK_BYTES = 256 * 1024
const PAGE_MS = 5
const MIN_ROW_BYTES = 512
const SQLITE_PAGE_BYTES = 4096
```

5 毫秒的墙钟预算配上 256 KiB 工作量预算，是在"主线程别卡住"和"别做无用扫描"之间找的平衡。进度游标存在 meta 表里(`:193-197`)，所以这是个可中断、可续跑的清扫，而不是一次性迁移。超大的行不在这里处理，交给专门的读者。

### 三个压缩触发者

| 触发者 | 入口 | 谁决定压缩阈值 | 源码 |
| --- | --- | --- | --- |
| 用户 | `/compact` 命令，可带自由文本 | 用户自己 | `structured-conversation-command.ts:44` |
| provider | Claude 的 auto-compact、Codex 的 `thread/compacted` | provider 配置 | `codex-structured-journal-compactions.ts:14` |
| Orca | idle compaction 定时器 | Orca 的三个条件 | `structured-agent-session-idle-compaction.ts:31` |

`/compact` 的自由文本语义写在注释里:

```ts
// src/main/native-chat/agent-session-wire/operations/structured-conversation-command.ts:44
/** /compact only: free text that steers the summary. */
```

注意这里没有 Orca 自己的摘要模板。Orca 把自由文本原样交给 provider 的压缩实现(`acp-compaction-turn.ts:27-29` 的 `acpCompactPrompt` 只是把文本包成 ContentBlock)。**这是源码里找不到的点之一:仓库里没有 Orca 自己写的摘要 prompt。** 想要"Orca 怎么总结对话"，答案是它不总结，只转交。

### 没有按轮数的阈值

Orca 没有任何"每 N 轮压缩一次"的逻辑。轮数只出现在两个与压缩无关的位置:

| 常量 | 值 | 作用 | 位置 |
| --- | --- | --- | --- |
| `MAX_TRACKED_TURNS` | 64 | 节流表的内存上限，超出即淘汰 | `turn-context-usage-throttle.ts:3` |
| `MAX_CODEX_GENERIC_TURN_BUCKETS` | 64 | Codex 压缩账本的桶淘汰 | `codex-structured-journal-compactions.ts:97`，常量在 `codex-structured-journal-limits.ts:4` |

两个 64 都只是内存上限，与压缩阈值无关；它们同值是巧合，代码里没有共用的常量。

也就是说，触发依据是 token 数与时间，不是轮数。这个选择有它的道理:轮数不能反映"窗口还剩多少"，一个 200 轮但每轮都很短的对话，和一个 5 轮但每轮塞了整份代码的对话，前者可能才用了 8% 的窗口。

### idle compaction 的三个条件

这是 Orca 唯一主动发起的压缩，整个文件的头部注释就是它的设计声明:

```ts
// src/main/native-chat/agent-session-wire/recovery/structured-agent-session-idle-compaction.ts:1-2
// Compact a long idle chat before its prompt cache expires, as Claude Code does in a terminal:
// one-hour caches only, from 200k tokens, at 90% of the cache's life.
```

判定函数只有八行，条件全部是硬编码:

```ts
// src/main/native-chat/agent-session-wire/recovery/structured-agent-session-idle-compaction.ts:28-38
export function idleCompactionDue(
  clock: AgentSessionPromptCacheClock | null
): { dueAt: number; expiresAt: number } | null {
  if (!clock || clock.ttlMs !== ONE_HOUR_MS || clock.contextTokens < 200_000) {
    return null
  }
  return {
    dueAt: clock.requestedAt + clock.ttlMs * 0.9,
    expiresAt: clock.requestedAt + clock.ttlMs
  }
}
```

三个条件的含义各不相同:

- `ttlMs !== ONE_HOUR_MS` 直接放弃。5 分钟缓存的场景是"人一直在打字"，等不到人离开，压缩只会在热路径上加一次摘要请求。只有 1 小时缓存才说明这个会话处在"聊很深、然后人走了"的形态。
- `contextTokens < 200_000` 放弃。上下文还不够大时，全量重读的代价小于摘要本身的代价。
- `dueAt` 取 90% 而非 100%，留出压缩请求自己的往返时间。压缩本身要读完全量上下文，如果卡在到期那一刻发，缓存已经失效，等于白压。

还有一个"太晚就不压"的闸:

```ts
// src/main/native-chat/agent-session-wire/recovery/structured-agent-session-idle-compaction.ts:16-19
const ONE_HOUR_MS = 60 * 60_000
// A timer that wakes late (after sleep) must still leave time to resume a stopped agent.
const LATEST_START_BEFORE_EXPIRY_MS = 2 * 60_000
const IDLE_COMPACTION_CALLER = { callerKey: 'trusted-local:idle-compaction' }
```

笔记本合盖再打开，定时器会迟到。迟到到离到期不足 2 分钟时就不发起了:压缩请求发出去也来不及在缓存存活期内跑完，反而要付一次全量读。

触发链挂在一轮结束上:

```ts
// src/main/native-chat/agent-session-wire/recovery/structured-agent-session-idle-compaction.ts:176-187
const unsubscribe = host.subscribeTurnCompletions({
  id: 'host-idle-compaction',
  emit: (event) => {
    if (event.type !== 'completion') { return }
    const { sessionId, turnId, outcome, awaitingUser } = event.completion
    cancel(sessionId)
    if (outcome === 'success' && !awaitingUser) { arm(sessionId, turnId) }
  },
```

只有"成功"且"不等人"的轮才武装定时器。失败的轮、等用户回答的轮都不压:前者可能马上要重试，后者的人还在。

### 真正点火前的六道闸

`stillIdle` 是这套机制里最容易读漏的函数。它要回答"这一轮结束到我该压缩之间，世界有没有变"。

```ts
// src/main/native-chat/agent-session-wire/recovery/structured-agent-session-idle-compaction.ts:72-115
const stillIdle = async (sessionId: string, turnId: string): Promise<boolean> => {
  // 1. 会话没了、被显式关掉、所在 workspace 睡了
  // 2. 恢复的 agent 会跑在"现在选中"的账号上，另一个账号读不到这份缓存
  // 3. 必须是刚完成的那一轮，且没有 pending / queued
  // 4. Claude 自己的 auto-compact 关着，说明这人不想要主动压缩
  // 5. 还有未结束的工作
}
```

逐条看代码里的判定:

```ts
// :87-95
// A resumed agent runs on the account selected now; another account can't read this cache.
const launched = context.sessions.get(sessionId)?.child ? undefined : record.launchedAccount
const launchHome = launched && (await context.deps.launchAccountHome?.(record, 'identity'))
if (launched && launchHome && !agentSessionAccountHomesEqual(launchHome, launched.accountHome)) {
  return false
}
```

缓存绑定在"provider 会话 + 账号"上，换了账号就没有可保的前缀，压缩会变成纯支出。

```ts
// :102-110
const used = turn?.contextUsage?.used
if (
  turn?.turnId !== turnId ||
  turn.state !== 'completed' ||
  pending.length > 0 ||
  queued.length > 0 ||
  // Claude's own auto-compact is off: this person doesn't want compaction they didn't ask for.
  (used?.kind === 'report' && used.autoCompactAtTokens === undefined)
) {
  return false
}
```

最后一条最反直觉，也最值得抄:用 `autoCompactAtTokens` 是否为空来判断"用户关掉了 Claude 的自动压缩"，然后 Orca 也尊重这个选择。一个配置位在两套系统之间传递用户的意图，比新增一个 Orca 自己的开关更省事，也更不容易出现"两边设置打架"。

### 发起压缩与释放 agent

```ts
// src/main/native-chat/agent-session-wire/recovery/structured-agent-session-idle-compaction.ts:117-135
const compact = async (sessionId: string): Promise<void> => {
  const result = await host.conversationCommand(IDLE_COMPACTION_CALLER, {
    envelope: { /* sessionId, clientOperationId, expectedRuntimeFence, payloadFingerprint */ },
    command: 'compact',
    idle: true
  })
```

`idle: true` 是这一整条链的语义标记，它在下一跳被翻译成"不要排队":

```ts
// src/main/native-chat/agent-session-wire/operations/structured-conversation-compaction.ts:165-166
// An idle compaction never waits: anything that would queue it means the chat isn't idle
```

如果压缩请求要排队，说明这个会话并不空闲，那就当场取消。这条注释把一个定时器机制和用户可见行为连接起来了。

为了压缩而临时启动的 agent，压完要放掉:

```ts
// :45-49
let built: StructuredAgentSessionMutationContext | undefined
const ctx = () => (built ??= hostContext())
const timers = new Map<string, ReturnType<typeof setTimeout>>()
// Agents started only to compact: let go once that compaction has run.
const releaseAfter = new Map<string, 'sent' | 'running'>()
```

状态机两格:`sent` 表示命令已发出但还没观测到运行，`running` 表示正在跑。观测到从 `running` 回到不跑，才 `releaseIdleSession`(`:188-205`)。为什么需要 `sent` 这一格:命令返回不等于压缩已开始，直接释放会把刚起的 agent 杀掉。

### 压缩之后保留什么

四家 provider 的记账形状不同，但最终都归一到同一个 journal 行:

```ts
// src/shared/agent-session/conversation-context/agent-session-compaction.ts:35-51
export function agentSessionCompactionRow(before: unknown, after: unknown) {
  return {
    kind: 'status',
    text: 'Context compacted',
    presentation: 'compaction',
    compaction: { tokensBefore, tokensAfter }
  }
}
```

计数只收"有限且不小于 1"的值:

```ts
// src/shared/agent-session/conversation-context/agent-session-compaction.ts:28-32
const tokenCount = (value: unknown): number | undefined =>
  typeof value === 'number' && Number.isFinite(value) && value >= 1 ? Math.round(value) : undefined
```

`>= 1` 这个下界是为了区分"provider 说 0"和"provider 没说"。如果让 0 通过，UI 会画出"压缩到 0 token"，用户会以为上下文被清空了。

四家的差异:

| provider | 触发信号 | before / after 来源 | 幂等或去重 | 失败处理 |
| --- | --- | --- | --- | --- |
| Codex | `thread/compacted`，或 `item/completed` 里 `item.type === 'contextCompaction'` | before 取压缩开始时的 usage，after 取新一轮 usage | 按 thread 与 turn 建键，`sha256(JSON.stringify([threadId, turnId]))` | 摘要请求自身的用量不计入 after |
| Claude | `message.type === 'system'` 且 `subtype === 'compact_boundary'`，且是根帧 | `compact_metadata.pre_tokens` / `post_tokens` | 按消息落到 turn | 只有真 failure 才写失败行 |
| Pi | `compact` RPC 的返回值 | `result.tokensBefore` / `result.estimatedTokensAfter` | `running` / `requested` 两态去重 | 识别 "Nothing to compact (session too small)" |
| ACP | `compaction_update` 帧 + 轮结束时判定 | 由方言从 reply 里取 | 吸收帧不渲染 | skipped 变成 warning |

Codex 那条"摘要请求自身的用量不计入 after"值得单独摘出来:

```ts
// src/main/codex/structured/journal/codex-structured-journal-compactions.ts:106-118
// The newest report wins unless it is the summarization request's own, which spends tokens
sizes.after = previous && previous.spent !== usage.spent ? undefined : usage.used
```

这是"压缩本身不免费"的代码级证据:摘要请求自己也要读全量上下文、也要产出 token，所以它的 usage 不能当作压缩后的上下文大小。

Claude 那边的失误模式是另一类:

```ts
// src/main/claude/structured/journal/claude-journal-compactions.ts:107-122
// Only a real failure is written: Claude reports a declined compaction (too_few_groups) or one cut
// by Stop as failed, and carries on.
```

把"拒绝压缩"当失败写进 journal 会造成什么:用户看到一条红色的"压缩失败"，但对话其实好得很。更糟的是下一次自动压缩会因为"上次失败"而被抑制。

ACP 侧则要处理"压缩后 pre 计数失效":

```ts
// src/main/acp/turns/acp-compaction-turn.ts:193-197
// The pre-compaction count is stale; it stays unknown until the agent restates it
```

压缩之后，之前那个 `usedTokens` 已经不代表当前上下文了。代码选择把 after 留成未知，而不是拿 before 减一个估计值。这个选择在数据上不好看(UI 会出现一段"未知")，但避免了错误数字引出的连锁判断。

ACP 的压缩轮还有两个细节:吸收帧不渲染(`:81-116`)，避免把 provider 内部的压缩过程当对话内容显示；skipped 变成 warning 行(`:140-156`)，用 `AGENT_SESSION_COMPACTION_SKIPPED_PRESENTATION` 区分"压缩了"和"没必要压"。

## 缓存与统计

### 从 message_start 反推缓存寿命

这是 Orca 对缓存唯一能做实的观测:

```ts
// src/main/claude/context-usage/claude-prompt-cache-clock.ts:38-45
const ttlMs = positiveCount(written?.ephemeral_5m_input_tokens)
  ? 5 * 60_000
  : positiveCount(written?.ephemeral_1h_input_tokens)
    ? 60 * 60_000
    : counts?.cacheReadInputTokens
      ? (this.current?.ttlMs ?? null)
      : null
```

三条规则各有理由，注释写在其中一条上:

```ts
// src/main/claude/context-usage/claude-prompt-cache-clock.ts:36-37
// Any five-minute write bounds the whole prompt; a pure cache read renews the lifetime it read
```

1. 只要这次请求写了任何 5 分钟缓存，整段提示的寿命就是 5 分钟。因为最短的那一段决定整条链什么时候断。
2. 只写了 1 小时缓存的，寿命 1 小时。
3. 一次纯读(`cacheReadInputTokens` 有值但没有写入)会续用上一次的寿命。读本身不新建缓存，但读取动作发生在缓存还活着的时候，所以可以推断它仍然活着。

请求时刻要回推，因为帧到达得比请求晚:

```ts
// src/main/claude/context-usage/claude-prompt-cache-clock.ts:50-51
// The frame arrives after the request's time to first token
this.current = { requestedAt: (observedAt ?? Date.now()) - positiveCount(message.ttft_ms), ... }
```

不回推会怎样:`dueAt` 整体后移一个首 token 延迟。对 1 小时缓存是几分钟的误差，对"只剩 2 分钟"的最后一班车就是错过。

重放时必须清空:

```ts
// src/main/claude/context-usage/claude-prompt-cache-clock.ts:13-19
// A kept agent's replayed output arrives now, not when its requests ran: trust Orca's next send
replayingKeptAgent() { this.replaying = true; this.current = null }
```

保留的 agent 重开时会把历史输出重放一遍，这些帧看起来像"刚刚发生的请求"，其实是几小时前的。如果拿重放帧更新时钟，idle compaction 会在错误的时刻点火，而且是用一个已经失效的缓存去算到期时间。

### 只有 Claude 提供缓存时钟

适配器接口上的 `promptCacheClock` 是可选成员，全仓只有一个 provider 实现它:

| provider | 缓存时钟 | 能否触发 idle compaction | 依据 |
| --- | --- | --- | --- |
| Claude | 有 | 条件成立时可以 | `claude-structured-session-adapter.ts:223` |
| Codex | 无 | 永不 | 接口上不提供，取到 `null` |
| ACP 各家 | 无 | 永不 | 同上 |
| Pi | 无 | 永不 | 同上 |

```ts
// src/main/claude/structured/claude-structured-session-adapter.ts:223
promptCacheClock = (id) => this.sessions.get(id)?.translator?.promptCache.current ?? null
```

```ts
// src/main/native-chat/agent-session-wire/providers/structured-agent-session-adapter-router.ts:167
liveOwnerOrNull(id)?.promptCacheClock?.(id)
```

调用点是可选链，取不到就是 `null`，而 `idleCompactionDue` 的第一个条件就把它挡掉了。所以 idle compaction 在代码结构上放在通用的 native-chat 层，实际效果只覆盖 Claude。这不算缺陷，它本来就是照着 Claude Code 在终端里的行为做的。

### 一次请求读了什么

```ts
// src/shared/agent-session/conversation-context/agent-session-context-usage.ts:11-14
// Everything the model read on that request, which is what fills the window
export const contextTokensFromUsage = (usage: AgentSessionTokenUsage): number =>
  usage.inputTokens + usage.cacheCreationInputTokens + usage.cacheReadInputTokens
```

三项相加而不是只取 `inputTokens`，因为缓存读到的 token 同样占窗口。这三项分开计费(缓存读便宜、缓存写贵)，但对"窗口还剩多少"这个问题，它们是同一件事。

注意这里没有 `outputTokens`。用量的口径是"这一轮读了多少"，不是"这一轮花了多少"。想算钱得另外乘三个不同单价，仓库里没有这个乘法。

### 用量的四个状态

```ts
// src/shared/agent-session/conversation-context/agent-session-context-usage.ts:51-59
export type AgentSessionContextUsed =
  | { kind: 'report'; ... }
  | { kind: 'estimate'; usage: AgentSessionTokenUsage }
  | { kind: 'percentage'; percentage: number }
  | { kind: 'unknown' }
```

`percentage` 那条的注释解释了它为什么存在:有的 provider 只报比例，不报绝对数。`unknown` 出现在压缩后、重置后、换模型后。上层不区分这四种就会出问题:拿 estimate 当 report 去做"是否过 200k"的判断，会在压缩前后反复横跳。

报告对象里有几个字段值的看:

```ts
// src/shared/agent-session/conversation-context/agent-session-context-usage.ts:31-42
// The provider's rounding, unclamped: an over-limit session reads above 100
// Where the provider compacts on its own, when auto-compaction is on
export type AgentSessionContextReport = {
  model, usedTokens, windowTokens, percentage,
  autoCompactAtTokens?, categories, capturedAt
}
```

`percentage` 故意不 clamp。超过 100% 的会话要看起来超过 100%，不然用户不知道已经越界。`autoCompactAtTokens` 既是显示数据，也是 idle compaction 判断"用户关没关自动压缩"的唯一依据。

`deferred` 分类有专门的注释:

```ts
// src/shared/agent-session/conversation-context/agent-session-context-usage.ts:26-27
// Listed for awareness but loaded on demand, so outside the used count
```

这类分类(典型是 skills 索引)会被列出来但不计入已用，因为它们不是一次性全部进上下文的。这正好也是省 token 的一种形态:把"可发现"与"已加载"分开，让模型知道有什么，但不预先付钱。

### 写入节流，不是 token 节流

```ts
// src/main/native-chat/agent-session-timeline/turn-context-usage-throttle.ts:1-3
export const TURN_CONTEXT_USAGE_MIN_FRACTION_CHANGE = 0.05
export const TURN_CONTEXT_USAGE_MIN_INTERVAL_MS = 15_000
const MAX_TRACKED_TURNS = 64
```

注释说明了触发条件:"Persist turn-row contextUsage on turn open, >=5% change, >=15 s elapsed, or settle; hold intermediate reads."(`:40`)。

这段代码在最容易被误读的位置:它让写入变少，但一个 token 也没省。它省的是 SQLite 写与 IPC 次数。副作用是"你看到的用量可能是 15 秒前的"，而 idle compaction 读的是 journal 里最新的 turn 记录，两者有轻微的时间差。

### 没有缓存命中率

仓库里没有任何"缓存命中率"指标。能拿到的只有 `cacheReadInputTokens` 与 `cacheCreationInputTokens` 两个绝对值(`agent-session-context-usage.ts:4-9`)，以及 UI 上的 used / window。要算命中率得自己写 `cacheRead / (cacheRead + cacheCreation + input)`，代码里不存在这个除法。

这个缺席是有道理的:命中率是"花的钱的形状"，而 Orca 的 UI 只回答"窗口还剩多少"。两者受众不同，硬塞进同一个面板会让两个问题互相干扰。

## 预算与重试

### 没有预算，只有额度

先说结论:Orca 不设 max tokens、不设 max turns、不设成本上限。

证据是搜索结果的形状:`maxTurns` 与 `max_tokens` 在全仓只出现在消费侧，没有设定侧。

| 位置 | 内容 | 性质 |
| --- | --- | --- |
| `src/main/claude/context-usage/claude-context-usage.ts:146` | `count(value.rawMaxTokens) \|\| count(value.maxTokens)` | 读 provider 报的窗口大小 |
| `src/main/native-chat/agent-session-wire/providers/provider-frame-disposition.ts:163` | `'message:result:error_max_turns'` 归为状态栏文字 | 翻译 provider 的停止原因 |
| `src/main/acp/timeline/acp-prompt-turns.ts:216` | `['refusal','max_tokens','max_turn_requests','error','rate_limit']` | 列出终止原因 |
| `src/main/native-chat/transcript-decoding/transcript-turn-lifecycle.ts:66` | `new Set(['end_turn','max_tokens','stop_sequence','refusal'])` | 判定终止 |

这些全是"provider 说停就停，Orca 负责把这件事说清楚"。设计上说得通:turn 上限与 token 上限是 provider 的参数，Orca 中间再加一层只会让两边配置打架。

### 额度窗口不是预算

```ts
// src/shared/agent-session/failures/agent-session-usage-limit.ts:5-10
export const AGENT_SESSION_USAGE_LIMIT_WINDOWS = [
  'session',
  'weekly',
  'weeklyModel',
  'credits'
] as const
```

四个窗口分别对应:滚动几小时的会话额度、账号周额度、单模型周额度、超出套餐的付费额度。这是 provider 侧的额度，Orca 只能识别并显示。

显示侧有个 31 天的上限:

```ts
// src/shared/agent-session/failures/agent-session-usage-limit.ts:19-20
/** Past this, a reset time is not one a person waits for, so the words leave it out. */
const MAX_RESET_WAIT_MS = 31 * 24 * 60 * 60 * 1000
```

超过一个月的重置时间不显示。这不是省 token，是省一句话的认知负担:告诉用户"下个月 12 号恢复"不会让他改变任何行为。

### 失败重试不重发整段上下文

这是本篇最反直觉的一条，也是三处独立注释反复强调的同一件事。

```ts
// src/main/native-chat/agent-session-wire/delivery/structured-agent-session-handover-dispatch.ts:17
/** Adapter throws may be lost replies; never resend. Only explicit rejection proves non-delivery. */
```

```ts
// src/main/native-chat/agent-session-wire/operations/structured-agent-session-late-dispatch.ts:11
/** Never resend unknown outcomes. Explicit unrun proof requeues cards; direct sends retain refusal. */
```

```ts
// src/main/native-chat/agent-session-wire/providers/structured-agent-session-adapter.ts:115
/** Unsettled calls never authorize automatic resend. */
```

三句话对应三个位置:投递、迟到结算、适配器能力声明。规则是同一条:只有"明确证明没送到"才允许重发。

"unknown"被当成一等状态存下来，还带一个标记:

```ts
// src/main/native-chat/agent-session-wire/operations/structured-agent-session-late-dispatch.ts:45-52
: input.state === 'unknown'
  ? { clientMessageId, state: 'unknown', reason: input.reason, fence, recovered: true }
```

`recovered: true` 说明这条消息是恢复时结算出来的，不是新消息。它不会被自动重发，只在 UI 上留下一个可查的状态。

为什么这条规则是 token 决策而不是正确性决策:一次重发就是一次完整请求，要重新读整段上下文(即使缓存命中，也要付输出与缓存读)。而 unknown 说明请求可能已经送达并且已经计费。自动重发的期望成本是"两次请求的钱"，期望收益只是"偶尔少一次手动重试"。

反过来说，什么时候允许重发:只有在"证明没跑"的情况下。`late-dispatch` 里的 `unrun: true` 和注释里的 "explicit unrun proof" 就是这个证明。它在语义上等于"这次请求一定没有产生费用"。

### 唯一允许的自动重放是启动

启动路径有重试，而且重试前要重查环境:

```ts
// src/main/native-chat/agent-session-wire/startup/structured-agent-session-start-attempts.ts:139
// Rechecked here, where the next attempt starts, so the backoff cannot hide an account switch.
```

```ts
// src/main/native-chat/agent-session-wire/startup/structured-agent-session-start-replay.ts:129
/** At the reacquisition boundary, after the backoff and before the next attempt is timed: the ...
```

区别在于重放的是"启动"而不是"提问"。启动失败没有产生模型调用费用，重试的成本是进程启动与一次 transcript 加载，不是整段上下文重读。这两件事成本差了两三个数量级，所以策略可以相反。

`start-attempts.ts:139` 那条注释还点出一个更贵的错误:退避期间账号可能已经切换，第二次尝试如果不重查，会用旧账号的凭证去跑，失败后又是一轮退避。

### 能并的请求

排队消息有一个"入场即合并"的选项:

```ts
// src/main/native-chat/agent-session-wire/delivery/structured-agent-session-queued-wiring.ts:96-97
(ctx.deps.adapter.steeringMode?.(sessionId) ??
  ctx.deps.agents.capabilities(record.provider)?.steering) !== 'queue'
```

```ts
// src/main/native-chat/agent-session-wire/delivery/structured-agent-session-queued-messages.ts:94
joinsRunningTurn: claimed.steer
```

当 provider 支持"注入"式引导时，用户在 agent 干活期间发的第二条消息会进入正在运行的那一轮，而不是开新的一轮。效果是一轮读一次上下文，而不是两轮各读一次。`steeringMode` 返回 `'inject' | 'queue' | undefined`(`adapter.ts:266-267`)，能力不够时就老实排队。

同类做法还有状态读的合并(`structured-agent-session-status-read-coalescing.test.ts` 覆盖的场景)与用量写入节流。它们省的不是模型 token，但都属于"同一个事实不要问两遍"。

### 能在本地算的

几处明显的本地化:

- 上下文 token 数用三项相加得(`agent-session-context-usage.ts:12`)，不问模型"你觉得还剩多少"。
- 文件与规则的变化用 sha256 指纹(`bot-turn-memory-update.ts:43-47` 的 `botTurnFingerprint`)。
- MEMORY 的增删行由本地文本比较得出(`bot-memory-lines.ts:331-354` 的 `addBotMemoryFact` 等)。
- 缓存到期时间由 TTFT 回推(`claude-prompt-cache-clock.ts:51`)。

这四条的共同点:都是"能从已有字节推出来的事实"。把它们做成模型调用，等于为每个字花两次钱。

## 效果与失效点

### 真省下来的

| 机制 | 省的是 | 依据 |
| --- | --- | --- |
| 不重建 system prompt | 每次请求的 input token 与缓存重建 | `claude-bot-session-options.ts:44` 只在 launch 拼一次 |
| 轮内增量 | SOUL 与 MEMORY 的全文重发 | `bot-turn-context.ts:175-208` |
| Tools 与 Rules 指纹去重 | 每轮几百 token 的常驻块 | `bot-turn-rules-update.ts:61-92` |
| MEMORY 首 200 行 | 长记忆文件的持续开销 | `bot-memory-lines.ts:8` |
| 工具输出 20k 上限 | 大结果进上下文的量 | `tool-output-limits.ts:8` |
| 分页而非全量 | 一次读一个文件就把窗口填满 | `tool-output-limits.ts:16` |
| 64 KiB 头尾 | 落盘字节与重放时的读放大 | `journal-tool-output-cap.ts:14` |
| idle compaction | 回来继续时的全量重读 | `structured-agent-session-idle-compaction.ts:31` |
| unknown 不重发 | 一次误判就是双份请求费 | `handover-dispatch.ts:17` |
| steer 合并 | 两条提问两次上下文读 | `queued-messages.ts:94` |

### 打折的、看错了的

**一、20k 上限的调用面比看起来小得多。** 全仓 `capToolOutput(` 的调用点只有四处，而且都在同一个文件里:

| 文件 | 行 | 用法 |
| --- | --- | --- |
| `src/cli/google/google-files-format.ts` | `:59` `:85` `:137` `:174` | 唯一直接调 `capToolOutput` 的地方 |
| `src/cli/google/google-read-format.ts` | `:103-107` | 自己算预算，只借 `truncationNote` |
| `src/main/google/google-sheets.ts` | `:19` | 只借常量，留 2 000 字符给包装 |
| `src/main/google/google-drive-read.ts` | `:131` | 用 `pageOfText` |
| `src/main/google/google-docs.ts` | `:59` | 用 `pageOfText` |

全部集中在 Google 系工具。Bash、Read、Grep 的结果由 provider 自己截断，Orca 一步都不插手。所以 `TOOL_OUTPUT_MAX_CHARS` 的准确定位是"Orca 自产工具的上限"，而不是"Orca 里工具结果的上限"。写文档时说成后者就是错的。

**二、64 KiB 只作用于保存与重放。** 当前轮模型读到的是全量(Google 工具那 20k 之外)。想靠 `JOURNAL_TOOL_OUTPUT_CAP_BYTES` 解释"为什么大输出没把窗口撑爆"，方向就错了。它真正保护的是 SQLite 行大小、重开对话时的加载时间、以及 fork 或换 provider 时的重放。

**三、5 分钟缓存下 idle compaction 永不触发。** `clock.ttlMs !== ONE_HOUR_MS` 直接返回 null。这条机制依赖 Claude 写出 1 小时缓存，而 1 小时缓存要走 provider 的长期缓存策略。默认配置下它可能是死代码——这是本篇最需要实测确认的一点，但代码路径上确实如此。

**四、用户关掉自动压缩就不压。** `used?.kind === 'report' && used.autoCompactAtTokens === undefined` 时直接返回 false。三条硬条件之外还有这条软条件，实际触发面比看起来更窄。

**五、压缩本身花 token。** Codex 那处专门把摘要请求的用量排除在 after 之外(`codex-structured-journal-compactions.ts:106-118`)。这意味着一次压缩的净收益要过几轮才回本:压缩请求读全量、写摘要，之后每轮少读一截。

**六、用量节流会让判断基于旧值。** 5% 与 15 秒的门槛(`turn-context-usage-throttle.ts:1-2`)意味着 journal 里的最近一条 turn 记录可能比现实旧 15 秒。idle compaction 读的正是这条记录。

**七、`TOOL_TEXT_PAGE_CHARS` 只是默认值。** 调用方可以传任意 `size`(`tool-output-limits.ts:16-19`)，而 `capToolOutput` 的 `max` 也可以覆盖。所以"16 000 字符一页"是默认约定，不是不变式。

**八、`deferred` 分类不影响发送。** 它的注释说得很清楚，"listed for awareness but loaded on demand"(`agent-session-context-usage.ts:26-27`)。省 token 的效果来自"没有一次性把所有 skills 塞进上下文"这个上游决定，而不是这个分类字段本身。

### 只能靠 provider 的

四件事 Orca 一个字都改不了:

1. 缓存断点位置与条数。全仓无 `cache_control`。
2. auto-compact 的阈值。Orca 只读 `autoCompactAtTokens`。
3. 工具结果的截断规则。Bash 的输出上限在 provider 里。
4. max turns 与 max tokens。Orca 只翻译停止原因。

这四条划出了这篇笔记的边界:Orca 的 token 节约全部发生在"请求之间"和"请求之外"(增量、去重、上限、压缩调度、不重发)，而不在"请求之内"。

## 坑

**坑一、system prompt 尾部的 append 是全有全无的缓存赌注。** `claude-bot-session-options.ts:32` 每次 launch 都调 `basis.instructions(linkedSkillsSection(linked, []))` 重建。只要 skills 清单的顺序或内容有一字节变化，整段对话的前缀缓存全部作废。所以这个函数必须做到"同样输入，逐字节同样输出"。

**坑二、指纹版本号改动是全局事件。** `bot-turn-rules-update.ts:10` 的 `KEY_VERSION` 一改，所有存量会话的 key 都对不上，下次说话时每条会话都要重发一次 block。这是一次性的、有意的成本，但改之前要知道它会发生。

**坑三、"消息丢了"是设计行为。** unknown 不重发(`late-dispatch.ts:11`)会让人觉得消息消失。用重发换安心，代价是双份请求费与可能的重复副作用。代码选的是丢失，因此 UI 上必须有可查的状态，否则用户只能手动重发。

**坑四、压缩后不要拿 before 减 after 算节省。** ACP 侧明确写了 pre 计数会失效(`acp-compaction-turn.ts:193-197`)，Codex 侧把摘要请求的用量排除在外(`:106-118`)。两个数字不构成一次干净减法。

**坑五、头尾截断的中间真的没了。** `journal-tool-output-cap.ts:57-60` 说得很直白:"the middle is gone for good"。需要完整输出的场景(比如事后审计一次构建日志)不能指望 journal。

**坑六、report 与 estimate 混用会漂。** 压缩或换模型后是 `unknown`(`agent-session-context-usage.ts:51-59`)，之后可能变成 `estimate`。用 estimate 去做"是否过 200k"的判断，会在边界附近反复触发或反复不触发。

**坑七、分页行在 cap 之后，一页可能略超预算。** `tool-output-limits.ts:1-3` 的第三条注释就是这个约定。做总长度断言时要把这行算进去。

**坑八、idle compaction 的 2 分钟窗口最容易踩空。** 合盖、休眠、系统卡顿都会让定时器迟到。`LATEST_START_BEFORE_EXPIRY_MS = 2 * 60_000`(`:18`)之后直接放弃。用户看到的现象是"有时候回来会重读，有时候不会"，原因在这里。

**坑九、`autoCompactAtTokens` 是两套系统的公共接口。** 用它判断"用户关没关自动压缩"(`:108-109`)很省事，但它同时是 UI 显示字段。provider 若改了上报语义，两处会同时错。

## 自检问题

<details><summary>1. Orca 里 prompt caching 的断点是谁打的？这个答案能推出 idle compaction 的什么设计？</summary>

不是 Orca 打的。全仓 `cache_control` 零命中，与缓存相关的代码全部在读取侧(`claude-prompt-cache-clock.ts:39`、`transcript-record-parser.ts:42`)。断点位置、条数、TTL 档位由 provider CLI 决定。

推出两点:Orca 不能延长缓存，只能赶在它过期前把上下文压小；因此 idle compaction 必须先"观测出 TTL 是 1 小时"，而不是自己假设一个时长。`idleCompactionDue` 里 `clock.ttlMs !== ONE_HOUR_MS` 那条早退(`structured-agent-session-idle-compaction.ts:31`)就是这个依赖的直接体现。

</details>

<details><summary>2. 一个工具输出 30 000 字符，模型这一轮各读到多少？分别回答 Google 工具与 Bash。</summary>

Google 工具(走 `capToolOutput`):最多 20 000 字符，加一行 `[Orca: truncated at 20000 of 30000 characters. <hint>]`。如果走 `pageOfText` 则是 16 000 一页，带 `nextOffset`。

Bash:Orca 不管。截断发生在 provider 里，与 `TOOL_OUTPUT_MAX_CHARS` 无关。这五处 `capToolOutput(` 调用全在 Google 系文件里，是这个结论的证据。

</details>

<details><summary>3. 为什么 Tools 与 Rules 用"至少一次"而不是"至多一次"？</summary>

因为两种错误的代价不对称。漏发一次 block 的后果是整轮按过时规则运行，之后还要再纠正一次；重发一次的代价是几百 token。`bot-turn-rules-update.ts:58-60` 的注释把规则写死了:只有写下的回执才移动 `held`，崩溃或接管导致的未写回执会再发一次。

注意这与"unknown 不重发"是相反的选择，区别在于失败代价:规则错误会持续，重复投递只是多花一次请求费。

</details>

<details><summary>4. MEMORY.md 的差分为什么以 200 行为界？</summary>

因为模型只加载前 200 行(`bot-memory-lines.ts:8` 的 `BOT_MEMORY_INDEX_LINE_CAP`)。差分条件是 `changedLines(told) <= countBotMemoryLines(loaded)`(`bot-turn-memory-update.ts:98-113`)，即"变化行数不超过模型当前加载的行数"。

超出这个范围的变化，模型本来就没读过，发差分只会制造"我好像见过"的幻觉。此时改为整份重发或只报文件名。

</details>

<details><summary>5. idle compaction 的三个条件缺一个会怎样？</summary>

缺 1 小时缓存:直接返回 null，机制完全不生效。这是默认情况下最可能发生的一种，5 分钟缓存下这条路径是死的。

缺 200k 上下文:返回 null。上下文不够大时，摘要请求的读全量成本大于之后省下的量。

到不了 90%:定时器仍会武装，但要等。而如果由于休眠导致迟到到离到期不足 2 分钟(`:18`)，`tooLate` 会直接放弃。

</details>

<details><summary>6. 压缩之后 context 百分比为什么会短暂显示未知？</summary>

因为压缩前的 `usedTokens` 已经不代表当前上下文了。ACP 侧明确选择留空:"The pre-compaction count is stale; it stays unknown until the agent restates it"(`acp-compaction-turn.ts:193-197`)。Codex 侧还把摘要请求自身的用量排除在 after 之外(`:106-118`)，因为那是一次"花 token 的请求"，不是压缩后的上下文大小。

数据上不好看，但避免用错误数字做后续判断。

</details>

<details><summary>7. 为什么 Orca 不自动重发 unknown 结果？</summary>

三处注释说的同一件事:`handover-dispatch.ts:17`、`late-dispatch.ts:11`、`structured-agent-session-adapter.ts:115`。规则是只有"明确证明没送到"才重发，unknown 一律不重发。

理由是一次重发等于一次完整请求，要重读整段上下文；而 unknown 说明请求很可能已经送达并计费。自动重发的期望成本是双份请求费，期望收益只是偶尔省一次手动重试。

</details>

<details><summary>8. 5 分钟缓存用户"回到长对话"的路径与 1 小时缓存用户差在哪？</summary>

1 小时缓存用户:离开后缓存还活着，Orca 在 90% 寿命处发起 idle compaction，压缩请求本身命中缓存(便宜)，之后回来继续时读的是压缩后的短上下文。

5 分钟缓存用户:人一走缓存就过期。回来时第一次请求要重新写全量缓存(最贵的一种请求)。Orca 不会提前压缩(条件不成立)，也无力延长缓存(断点不由它打)。所以这条路径上唯一省下来的是"Orca 不做无用功"，而不是"Orca 帮用户省了钱"。

</details>
