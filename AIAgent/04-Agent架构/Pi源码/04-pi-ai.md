# pi-ai

> 口径：2026-12-16。源码行号按提交 `e8ec20291`（2026-11-10）阅读；对不上就按符号名搜。企业运行时怎么借用这些形状，见 `../06-运行时与Pi对照.md`。
> 文中「优秀设计」在 `00-地图与阅读顺序.md`。公开包版本以各包 `package.json` 的 `1.5.1` 为准。

## 深挖四：pi-ai（统一 LLM 接口）

### 定位

`@earendil-works/pi-ai`（`packages/ai`，当前 `package.json` 版本 `1.5.1`）把各家聊天 API 收成同一套消息、同一种 `AssistantMessageEvent` 流，以及同一份 `usage`。调用方持有一个 `Models` 集合：注册 `Provider`，按 `model.api` 派发到 `src/api/` 里的实现，并在派发前解析鉴权。

它不管会话文件、压缩、工具是否执行、UI。那些在 `pi-agent-core` 和 `coding-agent`。循环侧的契约见深挖一：`StreamFn` 失败要收成 `stopReason: "error" | "aborted"` 的 assistant 消息，不要抛到循环外面。自定义角色在进 `streamFn` 之前由 `convertToLlm` 收成四种 LLM 角色，见深挖二。`pi-ai` 看到的 transcript 只有 `system` / `user` / `assistant` / `toolResult`。

依赖只有叶子包 `pi-schema`（工具参数校验、模型元数据 schema）和 `pi-telemetry`（可选 span）。各家 SDK（`@anthropic-ai/sdk`、`openai`、`@google/genai`、Bedrock）是运行时依赖，但包根入口不加载它们。`coding-agent` 的 `ModelRuntime` 实现同一套 `Models` 接口，请求最终仍进这里的 provider 和 API 模块。

边界要划清三件事：

- 聊天走 `stream` / `streamSimple`。图像生成和分类器是另外的模型类型（`ImageModel`、`ClassifierModel`），`generateImages` 和 `classify` 失败时返回错误结果，不抛（`packages/ai/src/models.ts:1021-1055`）。本章不展开这两条线。
- `Models.stream` 把鉴权失败、未知 provider、动态 `import` 失败收成流里的 `error` 事件。直接调用某一家的 `streamSimple` 时，缺密钥可以在返回流之前同步抛出。见 `packages/ai/src/types.ts:401-405` 和下面的懒加载一节。
- 工具参数的 JSON Schema 会发给模型，也会在循环里用 `validateToolArguments` 再校验一次。`pi-ai` 自己不执行工具。

### 文件地图

行数是文件总行数。`src/api/` 有 44 个 `.ts`，`src/providers/` 有 97 个；下面只列本章要走的文件。

| 文件 | 行数 | 职责 |
|---|---:|---|
| `packages/ai/src/index.ts` | 48 | 无副作用入口：类型、`Models`、鉴权、faux、校验。不注册供应商 |
| `packages/ai/src/types.ts` | 925 | 消息、内容块、`AssistantMessageEvent`、`Usage`、`Model` |
| `packages/ai/src/models.ts` | 1343 | `Provider`、`Models`、`createProvider`、`calculateCost`、thinking 档位 |
| `packages/ai/src/models-store.ts` | 46 | 动态目录的 `ModelsStore` 接口和内存实现 |
| `packages/ai/src/models.generated.ts` | 316 | 生成的目录索引，文件头写明不要手改 |
| `packages/ai/src/compat.ts` | 302 | 旧的全局 `stream` / `streamSimple`，以及 `getApiProvider` |
| `packages/ai/src/api/lazy.ts` | 140 | `lazyStream`、`lazyApi` |
| `packages/ai/src/api/transform-messages.ts` | 256 | 换模型时改写 thinking、tool id、孤儿 tool call |
| `packages/ai/src/api/anthropic-messages.ts` | 1966 | Anthropic Messages 请求、SSE、cache、threads |
| `packages/ai/src/api/openai-responses.ts` | 455 | OpenAI Responses 请求体和客户端 |
| `packages/ai/src/api/openai-responses-shared.ts` | 891 | Responses 的消息转换和流解析 |
| `packages/ai/src/auth/resolve.ts` | 217 | API key 与 OAuth 的解析顺序 |
| `packages/ai/src/utils/transcript.ts` | 263 | `normalizeContext`、系统消息回放、工具差量 |
| `packages/ai/src/utils/event-stream.ts` | 135 | 可异步迭代的事件流，并填写 `durationMs` |
| `packages/ai/src/utils/validation.ts` | 69 | `pi-schema` 编译并校验工具参数 |
| `packages/ai/src/utils/streaming-json.ts` | 559 | 流式参数的增量解析，`ToolCallArgumentsStream` |
| `packages/ai/src/utils/error-body.ts` | 178 | 各 SDK 错误体的归一 |
| `packages/ai/src/providers/faux.ts` | 732 | 测试用假 provider |
| `packages/ai/src/providers/model-schema.ts` | 115 | 价格、thinking 档、cache 寿命的 schema |
| `packages/ai/catalog/README.md` | 48 | 目录从哪生成、生成物写到哪 |
| `packages/coding-agent/src/core/model-runtime.ts` | 1078 | CLI 侧的 `Models`：凭证、虚拟模型、再派发 |
| `packages/coding-agent/src/core/provider-composer.ts` | 745 | 内置 provider、`models.json`、扩展流的合成 |
| `packages/coding-agent/src/core/model-registry.ts` | 244 | 给扩展用的同步门面 |
| `packages/coding-agent/src/core/model-resolver.ts` | 690 | 把 CLI / scope 模式解析成 `Model` |
| `packages/coding-agent/src/core/auth-storage.ts` | 508 | `auth.json` 上的 `CredentialStore` |
| `packages/coding-agent/src/core/models-store.ts` | 147 | `models-store.json` 上的 `ModelsStore` |
| `packages/coding-agent/src/core/virtual-models.ts` | 238 | 虚拟模型：目录里有，provider 收不到 |

### 核心数据结构

#### 消息和内容块

公开入口接受 `Context`：可选的 `systemPrompt`、`messages`、可选的 `tools`。`normalizeContext` 把后两者折进一条开头的 system 消息，产出带品牌的 `TranscriptContext`。provider 函数的参数类型是 `TranscriptContext`，裸的 `Context` 过不了类型检查（`packages/ai/src/types.ts:790-813`，`packages/ai/src/utils/transcript.ts:30-34`）。

四类消息里，哪些字段会进供应商请求，哪些只留在本地，要分开记。

`SystemMessage`（`packages/ai/src/types.ts:569-585`）的 `content` 是提示正文，`sections` 按名字替换或用 `null` 删除一节，`toolsAdded` / `toolsRemoved` 是工具集的差量。回放全部 system 消息得到当前提示和当前工具，这和深挖一的 `declareToolChanges` 是同一份约定。`timestamp` 不发给模型。不接受对话中途 system 消息的 API，会先把它们折回第一条（`resolveTranscript`，`packages/ai/src/utils/transcript.ts:115-120`）。

`UserMessage.content` 是字符串，或 `TextContent | ImageContent` 数组。图片是 base64 加 `mimeType`，没有 URL 字段（`packages/ai/src/types.ts:446-450`、`587-591`）。

`AssistantMessage.content` 只含三种块（`packages/ai/src/types.ts:430-465`、`593-624`）：

```ts
// packages/ai/src/types.ts:430-465
export interface TextContent {
	type: "text";
	text: string;
	textSignature?: string; // e.g., for OpenAI responses, message metadata
}
export interface ThinkingContent {
	type: "thinking";
	thinking: string;
	thinkingSignature?: string;
	redacted?: boolean;
}
export interface ToolCall {
	type: "toolCall";
	id: string;
	name: string;
	arguments: JsonObject;
	thoughtSignature?: string;
	namespace?: string;
	argumentsError?: string;
}
```

- `text` 会按各家格式重放。`textSignature` 是 OpenAI Responses 的消息 id 和 phase，换模型时被剥掉。
- `thinking` 只在「同一 provider、同一 api、同一 model id」时原样重放。`thinkingSignature` 是供应商的不透明回放数据：Anthropic 是签名字符串，OpenAI 是整段 reasoning item 的 JSON。`redacted: true` 时正文是占位文本，真正要送回去的是 `thinkingSignature` 里的密文。
- `arguments` 在流式过程中是补全过的残缺对象，`toolcall_end` 之后是一次完整解析的结果。解析不成 JSON 对象时 `arguments` 为 `{}`，并带上 `argumentsError`。`thoughtSignature` 是 Google 的，换模型就删。`namespace` 是 OpenAI 动态工具的命名空间，只在同一模型上送回。
- `api`、`provider`、`model` 记的是这次回复用的目录项。下一次请求用它们判断「是不是同一个模型」，从而决定签名能不能送。`responseModel` 是供应商报回来的具体模型，和请求的 `model` 不同才写上。`responseId` 是上游消息 id。
- `usage`、`stopReason`、`errorMessage`、`diagnostics`、`durationMs`、`timestamp`、`thinkingLevel` 是本地记账。`thinkingLevel` 由 agent 循环在 `result()` 上补（`packages/agent/src/agent-loop.ts:419`），适配器自己写的是 `providerThinkingLevel`。
- `deferred` 是延迟回复的句柄，见 `stopReason`。

`ToolResultMessage` 里，供应商看得到的是 `toolCallId`、`toolName`、`content`（文本和图片）、`isError`。`details`、`usage`、`nestedCalls`、`durationMs`、`timestamp` 留在会话里。类型注释写明 `usage` 不进主上下文记账，`nestedCalls` 不发给模型（`packages/ai/src/types.ts:648-664`）。Anthropic 转换只读 `content` / `toolCallId` / `isError`（`packages/ai/src/api/anthropic-messages.ts:1605-1611`）。

空 `content` 会被 `transformMessages` 收成 `[]`。未类型化的调用方、旧会话文件可能塞进 `null`（`packages/ai/src/api/transform-messages.ts:98-100`）。

#### AssistantMessageEvent

事件联合在 `packages/ai/src/types.ts:815-847`。注释规定的顺序是：成功流先 `start`，再发局部更新，以 `done` 结束。准备失败可以不发 `start`，直接 `error`。`start` 之后的失败也以 `error` 结束。更新和 `done` 不会出现在 `start` 之前。

| `type` | 结束流 | 随事件携带的字段 |
|---|---|---|
| `start` | 否 | `partial` |
| `text_start` / `thinking_start` / `toolcall_start` | 否 | `contentIndex`、`partial` |
| `text_delta` / `thinking_delta` / `toolcall_delta` | 否 | `contentIndex`、`delta`、`partial` |
| `text_end` / `thinking_end` | 否 | `contentIndex`、`content`、`partial` |
| `toolcall_end` | 否 | `contentIndex`、`toolCall`、`partial` |
| `done` | 是 | `reason` 为 `stop`、`length`、`toolUse` 或 `deferred`，以及最终 `message` |
| `error` | 是 | `reason` 为 `aborted` 或 `error`，以及 `error` 那条 assistant 消息 |

一块内容的顺序是 `*_start`，然后零个或多个 `*_delta`，然后 `*_end`。不同块按 `contentIndex` 交错，下标就是 `partial.content` 里的位置。文本和 thinking 在 `*_start` 时正文为空，只靠对应的 `*_delta` 生长，直到 `*_end`。被安全过滤涂掉的 thinking 可以在 `thinking_start` 时就已经完整，中间没有 delta。`toolcall_start` 上的参数形状由适配器决定：Anthropic 此时多半是 `content_block.input`（经常是 `{}`），OpenAI 可能已经带上 `added` 事件里的整段参数。

`partial` 是同一份正在生长的 `AssistantMessage`，每次事件都指向它，不是该时刻的快照（`packages/ai/src/types.ts:824-826`）。把某次事件的 `partial` 存下来，后面的 delta 会改到那份对象。要留历史就得自己拷贝。faux 做的是浅拷贝消息对象（`packages/ai/src/providers/faux.ts:374`），内容块仍可能共享。

`AssistantMessageEventStream` 在 `done` 或 `error` 时 resolve `result()`，并给最终消息填 `durationMs`（单调时钟，从这条流构造时算起）。消息上已经有 `durationMs`，或者 `timestamp` 早于这条流的创建时间，就保持原样。转发别的流、或者事后取回的 deferred 结果，因此不会被外层流重计时（`packages/ai/src/utils/event-stream.ts:91-129`）。`push` 在 `done` 之后被忽略（`packages/ai/src/utils/event-stream.ts:43-44`）。

内置适配器的成功路径都是：构造输出消息，`stopReason` 先置 `"pending"`，HTTP 成功后 `start`，解析事件，若仍是 `pending` 或已被映射成 `error` / `aborted` 就抛出，外层 `catch` 改成 `error` 事件。正常结束才 `push({ type: "done" })`。所以 `done.reason` 的类型里没有 `error` 和 `aborted`，和运行时一致。

#### stopReason

`StopReason` 是 `"pending" | "stop" | "length" | "toolUse" | "error" | "aborted" | "deferred"`（`packages/ai/src/types.ts:497`）。

| 值 | 谁写 | 调用方该怎么看 |
|---|---|---|
| `pending` | 适配器在 `start` 前的初值 | 只出现在流式 `partial` 上。流结束时仍是它，适配器会改成 `error` |
| `stop` | 正常说完 | Anthropic 的 `end_turn`、`pause_turn`、`stop_sequence`；OpenAI 的 `completed` |
| `length` | 输出被截断 | 深挖一：此时 tool call 参数可能是补全出来的，循环不执行 |
| `toolUse` | 停下来等工具 | Anthropic 的 `tool_use`。OpenAI 在 `completed` 且内容里有 tool call 时，把 `stop` 改写成它 |
| `error` | 供应商拒绝、流残缺、准备失败 | 消息上有 `errorMessage`。循环结束这次运行 |
| `aborted` | `AbortSignal` 已触发 | `catch` 里优先于一般错误（两家都是 `signal?.aborted ? "aborted" : "error"`） |
| `deferred` | 这次只拿到句柄 | `done` 的合法 reason。当前源码里写出这个值的是 faux |

Anthropic 的映射在 `mapStopReason`（`packages/ai/src/api/anthropic-messages.ts:1940-1965`）：`refusal` 和未进 SDK 类型的 `sensitive` 变成 `error` 并带说明；未知 reason 抛 `"Unhandled stop reason"`，再被 `catch` 收成 `error` 事件。它不会因为内容里有 tool call 就把 `end_turn` 改成 `toolUse`。

OpenAI 的映射在 `packages/ai/src/api/openai-responses-shared.ts:861-889`。`incomplete` 且原因是 `max_output_tokens` 才是 `length`，其他 `incomplete` 是 `error`。`failed` 和 `cancelled` 是 `error`。`in_progress` 和 `queued` 被映射成 `stop`，旁边注释写着这两个状态很别扭。真正结束流之前还有一道闸：没看到 `response.completed` 或 `response.incomplete` 就抛 `"OpenAI Responses stream ended before a terminal response event"`；`stopReason === "toolUse"` 时，任何没收到 `output_item.done` 的 tool call 也会抛，避免把截断或串台的参数交给 agent（`packages/ai/src/api/openai-responses-shared.ts:815-826`）。

`rawStopReason` 保留供应商原文，不参与循环分支。Anthropic 写 `stop_reason` 字符串。OpenAI 在有 incomplete 细节时写成 `` `${status}.${incompleteReason}` ``。

`deferred` 的句柄类型是 `DeferredHandle`（`packages/ai/src/types.ts:547-557`）：`provider`、`modelId`、`api`、`id`，外加可选的 `expiresAt`、`pollAfterMs`、`data`。`Models.fetchDeferred` 再去取最终消息。遥测在结果仍是 `pending` 或 `deferred` 时不计 token 和费用，避免把「还没生成完」记成一次用量（`packages/ai/src/telemetry.ts:199-205`）。内置 `*.lazy.ts` 没有声明 `fetchDeferred` 能力，当前聊天实现里真正发出 `stopReason: "deferred"` 的是 faux。

#### usage 和 cost

`Usage` 的计数字段和 `cost` 子对象定义在 `packages/ai/src/types.ts:467-495`。

- `input`、`output`、`cacheRead`、`cacheWrite` 分开记。`totalTokens` 由适配器填。
- `cacheWrite1h` 是 `cacheWrite` 里按 1 小时保留写入的子集，只有 Anthropic 报这个拆分。
- `reasoning` 是 thinking token，已经包含在 `output` 里，不能再加进 `totalTokens`。供应商给出分解时写成数字（可以是 0）；不提供就保持 `undefined`。OpenAI 用 `|| 0`，所以缺字段会变成 0（`packages/ai/src/api/openai-responses-shared.ts:644`）。Anthropic 只在 `thinking_tokens != null` 时赋值（`packages/ai/src/api/anthropic-messages.ts:1122-1126`）。
- `cost.*` 的单位是美元。目录价是「每百万 token 多少美元」（`packages/ai/src/providers/model-schema.ts:53-57`）。

`calculateCost` 就地改写 `usage.cost`（`packages/ai/src/models.ts:1279-1299`）：

```ts
// packages/ai/src/models.ts:1279-1298
export function calculateCost(model: AnyModel, usage: Usage): Usage["cost"] {
	const inputTokens = usage.input + usage.cacheRead + usage.cacheWrite;
	let rates: ModelCostRates = model.cost;
	let matchedThreshold = -1;
	for (const tier of model.cost.tiers ?? []) {
		if (inputTokens > tier.inputTokensAbove && tier.inputTokensAbove > matchedThreshold) {
			rates = tier;
			matchedThreshold = tier.inputTokensAbove;
		}
	}
	const longWrite = usage.cacheWrite1h ?? 0;
	const shortWrite = usage.cacheWrite - longWrite;
	usage.cost.input = (rates.input / 1000000) * usage.input;
	usage.cost.output = (rates.output / 1000000) * usage.output;
	usage.cost.cacheRead = (rates.cacheRead / 1000000) * usage.cacheRead;
	usage.cost.cacheWrite = (rates.cacheWrite * shortWrite + rates.input * 2 * longWrite) / 1000000;
	usage.cost.total = usage.cost.input + usage.cost.output + usage.cost.cacheRead + usage.cost.cacheWrite;
	usage.cost.totalFromProvider = false;
	return usage.cost;
}
```

分档用的输入量是 `input + cacheRead + cacheWrite`。命中的是「阈值最高且被超过」的那一档，整次请求都用这一档，不是按档分段计价。1 小时 cache 写入按基础 input 价的 2 倍，短保留写入用 `cacheWrite` 价，并且从 `cacheWrite` 里扣掉 `cacheWrite1h`，避免算两次。算完后 `totalFromProvider` 固定为 `false`。

两家对「输入里包不包括缓存」的口径不同，所以适配器先拆数，再调用 `calculateCost`：

- Anthropic 的 `input_tokens`、`cache_read_input_tokens`、`cache_creation_input_tokens` 已经分开。`totalTokens` 是四项之和，因为上游没有 `total_tokens`（`packages/ai/src/api/anthropic-messages.ts:968-978`）。`message_delta` 里为 `null` 的字段不覆盖 `message_start` 已经记下的 input，避免代理漏字段时把输入量抹成空（`packages/ai/src/api/anthropic-messages.ts:1100-1102`）。
- OpenAI 的 `input_tokens` 已经含缓存读和缓存写，适配器减掉这两项再写入 `usage.input`，用 `Math.max(0, ...)` 托底。`totalTokens` 用上游的 `total_tokens`（`packages/ai/src/api/openai-responses-shared.ts:632-647`）。

供应商实报费用只改 `cost.total`，不动四项分项。OpenRouter 在 Anthropic 流的 `message_delta` 上调用 `applyOpenRouterReportedCost`：非 BYOK 用 `reported.cost`；BYOK 用 `reported.cost` 加上游推理费用。成功时 `totalFromProvider` 为 `true`（`packages/ai/src/utils/openrouter-cost.ts:28-54`）。OpenAI 的 `service_tier` 在目录价算完后乘到四项和总计上：`flex` 为 0.5，`priority` / `fast` 为 2，`gpt-5.5` 为 2.5（`packages/ai/src/api/openai-responses.ts:426-439`）。这仍是目录估计，`totalFromProvider` 保持 `false`。

`responseModel` 和请求 id 不同、且 `compat.allowedFallbackModels` 里有同名项时，Anthropic 用那一项的 `cost` 重新估价（`packages/ai/src/api/anthropic-messages.ts:959-967`）。

#### Api、Provider、Model

这三个词在代码里不是同义词。

`Api` 是线路 id。已知聊天线路是 `openai-completions`、`mistral-conversations`、`openai-responses`、`azure-openai-responses`、`openai-codex-responses`、`anthropic-messages`、`bedrock-converse-stream`、`google-generative-ai`、`google-vertex`、`pi-messages`（`packages/ai/src/types.ts:64-76`）。`Api = KnownApi | (string & {})`，所以自定义字符串也能通过类型检查。`model.api` 决定 `createProvider` 调用哪一个 `ProviderStreams`。

`Provider` 是运行时对象：`id`、`name`、可选 `baseUrl`、`auth`、同步的 `getModels()`，以及 `stream` / `streamSimple`（`packages/ai/src/models.ts:158-255`）。一家 provider 可以只有一个 `api` 实现，也可以按 `model.api` 放一张表。表里没有该 api 时，流以 `ModelsError("stream", ...)` 结束（`packages/ai/src/models.ts:1137-1156`）。`auth` 必填：至少要有 `apiKey` 或 `oauth`。本地无密钥服务也要提供一个 `apiKey.resolve`，用它报告「是否已配置」。

`Model` 是目录项，不含 HTTP 客户端（`packages/ai/src/types.ts:849-897`）。聊天模型可以省略 `type`，省略就是 chat。和请求有关的字段：

- 身份：`id`、`name`、`api`、`provider`、`baseUrl`、可选 `headers`。
- 能力：`input`（`"text" | "image"`）、`reasoning`、`contextWindow`、`maxTokens`、`thinkingLevelMap`、`promptCache`、`inputLimits`、`samplingParams`。
- 价格：`cost`，含可选 `tiers`。
- `compat`：按 `api` 收窄。Anthropic 和 OpenAI Responses 的默认值不写在模型上时，由适配器里的 `getAnthropicCompat` / `getCompat` 填。例如 Anthropic 的 `supportsMidConvoSystemMessages` 默认 `false`，`supportsMessageThreads` 默认只对 `provider === "anthropic"` 且 `baseUrl` 含 `api.anthropic.com` 打开（`packages/ai/src/api/anthropic-messages.ts:233-252`）。

`thinkingLevelMap` 的值是发给供应商的字符串，`null` 表示该档不支持。没写的键：`off` 到 `high` 用供应商默认，`xhigh` 和 `max` 视为不支持（`packages/ai/src/models.ts:1304-1313`）。`clampThinkingLevel` 先向上找支持的档，再向下找（`packages/ai/src/models.ts:1315-1333`）。

元数据从哪来，分四层：

1. `catalog/generate.ts`（`npm run generate-models`）拉上游，写出 `src/providers/data/<provider>.json`（gitignore）和提交进库的 `src/providers/<provider>.models.ts`、`src/models.generated.ts`。`catalog/README.md` 写了顺序：上游映射、compat 默认、`families/` 的家族规则、`finalize`。不要手改 `models.generated.ts`，文件头第 1–2 行就是这句话。
2. 工厂把这些模型交给 `createProvider` 当静态基线。例如 `anthropicProvider()` 使用 `ANTHROPIC_MODELS` 和 `anthropicMessagesApi()`（`packages/ai/src/providers/anthropic.ts:74-89`），`openaiProvider()` 使用 Responses API，另外挂了 `openai-decisions` 分类器（`packages/ai/src/providers/openai.ts:9-34`）。
3. 动态目录走 `refreshModels`。`createProvider` 先按 `context.stored` 恢复，网络允许时再 `fetchModels`，经 `publish` 写入 `ModelsStore` 并同步更新内存列表。未知 `type` 会被丢掉（`packages/ai/src/models.ts:1166-1192`）。存储项是 `{ models, lastModified?, checkedAt?, etag? }`（`packages/ai/src/models-store.ts:3-15`）。
4. `coding-agent` 在此之上再叠 `models.json` 和虚拟模型，见最后一节。

`hasApi(model, "anthropic-messages")` 同时检查「是聊天模型」和 `api` 相等。图像或分类器即使 api 字符串碰巧相同也不算（`packages/ai/src/models.ts:1275-1277`）。

### 关键流程

#### 从 Context 到一条流

`Models.stream` 和 `Models.streamSimple` 都是同步返回流（`packages/ai/src/models.ts:929-969`）：

1. 立刻 `normalizeContext`。这一步是同步的，失败会直接抛。空的 `systemPrompt` 和空的 `tools` 不会插入 system 消息。
2. `lazyStream` 同步构造外层 `AssistantMessageEventStream` 并返回。
3. 异步里 `requireChatProvider`：未知 provider 或非聊天模型抛 `ModelsError`。
4. `applyAuth`：`getAuth`，把 `apiKey`、`headers`、`env`、`baseUrl`、`identity` 合成请求选项。显式的 `options.apiKey` 盖过解析结果；`options.headers` 盖过鉴权头；`transformHeaders` 最后跑（`packages/ai/src/models.ts:884-926`）。未配置则抛 `ModelsError("auth", ...)`。
5. 调用 `provider.stream` 或 `provider.streamSimple`，把内层事件转发出来。
6. 上面任何抛出都变成外层的 `error` 事件。`signal` 已中止时 reason 是 `aborted`。

`complete` / `completeSimple` 只是 `stream(...).result()`。

内置工厂的 `api` 又包了一层 `lazyApi`，所以一次 `Models.stream` 通常有两层 `lazyStream`：外层等鉴权，内层等 `import()`。成功时 `durationMs` 写在内层流上，从 API 模块的 `stream()` 被调用算起，不含鉴权和加载模块的时间。外层看到 `durationMs` 已有值就不再改。

`stream` 和 `streamSimple` 的差别在选项，不在事件协议。`stream` 接受该 API 的具体选项（Anthropic 的 `effort`、`thinkingBudgetTokens`，OpenAI 的 `reasoningEffort`）。`streamSimple` 接受统一的 `reasoning`、`thinkingBudgets`、`toolChoice`、`deferred`，再翻译成具体选项。agent 循环走的是 `streamSimple`。

```mermaid
sequenceDiagram
  participant Caller
  participant Models
  participant Auth
  participant LazyApi
  participant Adapter
  Caller->>Models: stream(model, context, options)
  Models->>Models: normalizeContext
  Models-->>Caller: 同步返回外层流
  Models->>Auth: getAuth
  Auth-->>Models: apiKey / headers / baseUrl
  Models->>LazyApi: provider.stream
  LazyApi->>LazyApi: import 实现模块
  LazyApi->>Adapter: stream(transcript, requestOptions)
  Adapter-->>Caller: start，然后 delta，然后 done 或 error
```

#### 懒加载

`lazyStream`（`packages/ai/src/api/lazy.ts:65-92`）在 `setup()` 的 Promise 后面跑。成功就把内层每个事件 `push` 到外层，结束时 `end(result)`。失败时造一条 `content: []`、用量全 0 的 assistant，`push` 一个 `error`，再 `end`。调用方只有一种消费方式：`for await` 加上最后的 `result()`。准备阶段 abort 已经挂在 `options.signal` 上，所以还没发出 HTTP 也能收成 `aborted`。

`lazyApi` 把 `() => import("./anthropic-messages.ts")` 这类加载器包成 `ProviderStreams`（`packages/ai/src/api/lazy.ts:105-139`）。模块加载失败同样是 `error` 事件，不是拒绝的 Promise。`fetchDeferred` / `cancelDeferred` 只有在 `capabilities` 里声明了才会挂上。Anthropic 和 OpenAI 的懒加载文件都只有一行，没有声明这两项能力：

```ts
// packages/ai/src/api/anthropic-messages.lazy.ts:1-4
import type { ProviderStreams } from "../types.ts";
import { lazyApi } from "./lazy.ts";

export const anthropicMessagesApi = (): ProviderStreams => lazyApi(() => import("./anthropic-messages.ts"));
```

包根 `index.ts` 第 1–6 行写明无副作用：不带生成目录、不带工厂、不带 OAuth 实现、不带 `compat`。`package.json` 的 `sideEffects` 只标了 `compat.js`、`images.js` 和图像内置注册。`types.ts` 对 API 选项的 import 是 `import type`，发出去会被擦掉，所以类型层引用 Anthropic 选项不会把 SDK 打进包。`test/lazy-module-load.test.ts` 用 `registerHooks` 断言：只 import 包根并调用 `createModels`，不会加载 `@anthropic-ai/sdk`、`openai`、`@google/genai`、Bedrock SDK。

直接调用 `anthropic-messages.ts` 的 `streamSimple` 时，`assertRequestAuth` 在调用 `stream` 之前执行（`packages/ai/src/api/anthropic-messages.ts:1211-1213`）。OpenAI 的 `streamSimple` 同样先跑 `getClientApiKey`（`packages/ai/src/api/openai-responses.ts:280`）。缺密钥这里是同步抛出。同一检查放进 `stream()` 的异步函数里时，则变成 `error` 事件。`Models.streamSimple` 先 `applyAuth`，再进 provider，两步都在 `lazyStream` 的异步回调里，所以走 `Models` 时缺密钥也是事件。

#### OAuth 和 API key 的顺序

解析入口是 `resolveProviderAuth`（`packages/ai/src/auth/resolve.ts:27-92`）。注释写明：库存凭证占有这家 provider；什么都没存时才看环境。刷新失败之后，不会悄悄改用环境变量。凭证类型和 handler 对不上，同样返回 `undefined`，不回落到另一种登录。

顺序是：

1. `overrides.apiKey !== undefined` 且这家 provider 有 `apiKey` 鉴权：用这个字符串调用 `apiKey.resolve`，不读仓库。`Models.stream` 把 `options.apiKey` 传进这里，所以单次请求的密钥盖过 OAuth 和 `auth.json`。provider 只有 `oauth`、没有 `apiKey` 时，这个覆盖不生效。
2. 否则读 `CredentialStore`。存的是 `oauth` 且有 oauth handler：剩余有效期不足 5 分钟（`DEFAULT_OAUTH_MINIMUM_VALIDITY_MS`，可用 `minOAuthValidityMs` 加大）就在 `modify` 锁里刷新。锁内再查一次，并发请求只刷新一次。刷新一旦开始就不再看调用方的 abort，超时 15 秒，避免取消把已经轮换的 refresh token 丢掉（`packages/ai/src/auth/resolve.ts:102-154`）。成功后 `source` 为 `"OAuth"`。刷新抛 `ModelsError`，code 是 `"oauth"`，库存凭证保留。
3. 存的是 `api_key` 且有 apiKey handler：把请求的 `env` 叠到凭证的 `env` 上，再 `resolve`。`source` 由该 provider 的 `resolve` 填写，Anthropic 库存密钥写的是 `"stored credential"`。
4. 存了凭证但类型没有对应 handler：返回 `undefined`。已登录的 OAuth 不会因为环境里还有 `ANTHROPIC_API_KEY` 就被换掉。
5. 什么都没存：调用 `apiKey.resolve`，`credential` 为 `undefined`，这才是环境变量、AWS profile、ADC 文件。没有 `apiKey` handler 的纯 OAuth provider 在这一步也是 `undefined`。

Anthropic 的 `apiKey.resolve` 在「没有库存 key」时还有自己的环境顺序（`packages/ai/src/providers/anthropic.ts:28-70`）：`ANTHROPIC_AUTH_TOKEN` 变成 `Authorization` 头；然后 `ANTHROPIC_OAUTH_TOKEN`、`ANTHROPIC_API_KEY`；最后才是 workload identity 所需的三个环境变量。这一串只在第 3 步或第 5 步运行。库存 OAuth 走第 2 步，不会进这里。

请求真正发出时，Anthropic 再用 `apiKey.includes("sk-ant-oat")` 判断这是不是 OAuth token（`packages/ai/src/api/anthropic-messages.ts:1256-1258`）。是的话要带 Claude Code 身份、改工具名大小写，并加上 `claude-code-20250219` 和 `oauth-2025-04-20` 两个 beta。OpenAI 用另一条规则识别 ChatGPT 登录：`provider === "openai"`、`baseUrl` 正好是 `https://api.openai.com/v1`、密钥不以 `sk-` 开头（`packages/ai/src/api/openai-responses.ts:49-56`）。这种 token 会拒绝 `prompt_cache_retention`、`temperature`、`max_output_tokens` 和 `configuration_update`。

`getAuth` 失败的 code：`"oauth"` 是刷新或 `toAuth` 失败；`"auth"` 是 api key 解析或凭证库读写失败；未知 provider 在 `getAuth` 里返回 `undefined`，到 `applyAuth` 才变成 `"auth"` 的「未配置」（`packages/ai/src/models.ts:314-321`、`900-901`）。

#### Anthropic Messages

`stream` 从 `packages/ai/src/api/anthropic-messages.ts:810` 开始。下面按请求、thinking、工具 schema、流、错误、cache 分开。

**请求。** `resolveTranscript` 先决定对话中途的 system 消息是留在原地还是折进第一条。然后 `transformMessages`，再 `buildParams`（`packages/ai/src/api/anthropic-messages.ts:1420-1597`）。HTTP 用 `client.beta.messages.create(...).asResponse()`，SDK 自己的重试关掉（`maxRetries: 0`），改走 `retryProviderRequest`。`onPayload` 可以替换 body，替换结果会被强制 `stream: true`。

系统提示放在顶层 `system`，不放在 `messages` 里。OAuth 时第一条必须是「You are Claude Code...」，用户的提示接在后面，两段都可以带 `cache_control`。非 OAuth 只有用户提示那一段。`max_tokens` 来自选项，否则用 `model.maxTokens`。`temperature` 在开启 thinking、或模型走 mid-conversation effort、或 compat 关掉温度时不发送。

`betas` 由 `getBetaFeatures` 组装（`packages/ai/src/api/anthropic-messages.ts:1369-1410`）。调用方或模型头里若有 `anthropic-beta`，整份列表被换成那个头，不再自动加。否则按条件加入细粒度工具流、交错 thinking、服务端 fallback、mid-conversation effort、inline tools、message threads。OAuth 再加上面那两个 Claude Code beta。

**thinking。** `streamSimple`（`packages/ai/src/api/anthropic-messages.ts:1206-1253`）把统一的 `reasoning` 翻成两种形态。没传 `reasoning` 时 `thinkingEnabled: false`。`compat.forceAdaptiveThinking === true` 时走 adaptive，effort 来自 `thinkingLevelMap`，没有映射时 `minimal`/`low` 为 `low`，`medium` 为 `medium`，其余（含 `high`）为 `high`。旧模型用预算：`adjustMaxTokensForThinking` 之后，预算再被压到 `maxTokens - 1024`。

`buildParams` 里实际写出的 `thinking` 有四条（`packages/ai/src/api/anthropic-messages.ts:1541-1575`）：

- 模型会思考，但这次 `thinkingEnabled === false`，且 `thinkingLevelMap.off` 不是 `null`：`{ type: "disabled" }`。这种情况下不发送 effort 标记。
- `supportsMidConvoEffort`：`type: "adaptive"`，`display` 默认 `"summarized"`，`block_binding.prefix_mismatch_behavior` 为 `"drop_block"`。顶层 `output_config.effort` 固定 `"low"`，因为有的组织会拒绝任何高于上限的 effort，而顶层 effort 留在缓存前缀里不能变。真正的档位写在每条回复前的 system 消息上。
- `forceAdaptiveThinking`：`type: "adaptive"`，effort 放在顶层 `output_config`。
- 其余开启 thinking 的模型：`type: "enabled"`，`budget_tokens` 默认 1024。

effort 标记的插入在 `insertThinkingLevelMessages`（`packages/ai/src/api/anthropic-messages.ts:1832-1845`）：历史 assistant 若带有本 provider 的 `providerThinkingLevel`，就在它前面插一条 `content: []`、`output_config.effort` 为当时档位的 system 消息；请求末尾再插当前档位。回放时 `convertMessages` 只在 `msg.api === "anthropic-messages"` 且 provider 相同、档位是合法 effort 时记录这个值（`packages/ai/src/api/anthropic-messages.ts:1760-1767`）。

重放 thinking 块时（`packages/ai/src/api/anthropic-messages.ts:1709-1742`）：`redacted` 送 `redacted_thinking` 和 `thinkingSignature`。有非空签名就送 `thinking` 加 `signature`。签名空且 `allowEmptySignature` 为假时，正文降级成普通 `text`，避免 Anthropic 拒收中断留下的空签名。compat 允许空签名的端点则保留 `signature: ""`。

**工具 schema。** 工具来自 transcript，不是 `Context.tools`。`supportsMidConvoToolChanges` 且第一条 system 上就有工具时，走原生变更：请求级 `tools` 永远是初始工具加上一个永远不可调用的占位符 `__pi_deferred_placeholder__`（`packages/ai/src/api/anthropic-messages.ts:215-227`、`1527-1533`）。注释说明 Anthropic 会为中途变更注入隐藏提示，占位符让这段脚手架从第一次请求就留在缓存前缀里。之后的增删变成 `tool_addition` / `tool_removal` 块。同名重定义只发送 addition，不发送 removal。没有这条能力时，每次请求发送 `getCurrentTools` 的当前全集。

`convertTools`（`packages/ai/src/api/anthropic-messages.ts:1890-1937`）把 JSON Schema 收成 `input_schema`。非 strict 时只留 `type`、`properties`、`required` 和 `$defs` / `definitions`，因为根上的 `anyOf` / `oneOf` / `allOf` 会 400。strict 为真时保留完整 schema，并设 `strict: true`。`minimum`、`maximum`、`format` 等不在允许表里的关键字会使 strict 降级（`packages/ai/src/api/anthropic-messages.ts:1857-1887`）。OAuth 把工具名改成 Claude Code 的大小写，回来时再按当前工具表改回去。`eager_input_streaming: true` 在 compat 允许时带上，这样可以不申请 fine-grained beta。

`cache_control` 打在工具数组的最后一项上，前提是 `supportsCacheControlOnTools`。

**流。** 响应体用自写的 SSE 解码器，不用 SDK 的流对象，因为要在消费 body 之前把 `Response` 交给 `onResponse`。`message_start` 记下 `responseId`、可能的 `responseModel` 和初始 usage，然后 `content_block_start` / `delta` / `stop` 映射到 `text_*`、`thinking_*`、`toolcall_*`。工具参数的 delta 进入 `ToolCallArgumentsStream.append`，`content_block_stop` 时 `finish()`，用一次完整解析替换流式对象（`packages/ai/src/api/anthropic-messages.ts:1079-1086`）。`signature_delta` 拼进 `thinkingSignature`，不单独发事件。`fallback` 块在已经有内容时抛错，禁止输出中途换模型。`message_delta` 更新 `stopReason` 和 usage。流在没有 `message_stop` 时抛 `"Anthropic stream ended before message_stop"`（`packages/ai/src/api/anthropic-messages.ts:805-807`）。

**错误。** `catch` 用 `withCauseDetail` 把最深的 `cause` 附到消息上（连接失败时 SDK 往往只说一层套话），然后 `error` 事件（`packages/ai/src/api/anthropic-messages.ts:1170-1174`）。Anthropic 这条路径不调用 `normalizeProviderError`：错误体注释认为这家 SDK 已经把 body 折进 `error.message`。strict 工具被 400 拒绝且文案命中限额时，不把这次失败交给调用方，而是关掉本会话的 preferred strict，重发一次，并在消息上记 `anthropic_strict_tools_fallback` 诊断（`packages/ai/src/api/anthropic-messages.ts:920-941`）。这次重试只发生在响应还没开始之前。

**prompt cache。** `cacheRetention` 默认 `"short"`。环境变量 `PI_CACHE_RETENTION=long` 且调用方没传时升为 `"long"`。`"none"` 不发送 `cache_control`，也不把 `sessionId` 用于线程（`packages/ai/src/api/anthropic-messages.ts:82-106`、`845`）。`"long"` 且 compat 允许时，`cache_control` 是 `{ type: "ephemeral", ttl: "1h" }`，否则是不带 ttl 的 ephemeral。断点打在三处：系统提示的文本块、工具列表最后一项、转换后最后一条 user 或 system 消息的最后一个允许的块（文本、图片、tool result、tool addition、tool removal）（`packages/ai/src/api/anthropic-messages.ts:1797-1822`）。

消息线程是另一层缓存：服务器留着会话，下次可以只送新增消息。`pi` 仍先拼出完整 body，`prepareThreadRequest` 用前缀哈希和上次的 `replyId` 决定发 `thread: { type: "continue", previous_message_id }` 还是 `create`（`packages/ai/src/api/anthropic-messages.ts:363-388`）。`disableContinuation: true` 时不走线程，给缓存预热用，避免预热覆盖真会话的服务端状态（`packages/ai/src/types.ts:260-265`）。线程状态在进程内的 `Map` 里，上限 10000。一次 `continue` 会先删掉状态，防止并发请求重复续上。拒绝码属于「该开新线程」时，用完整 body 再 `create` 一次；端点不认识 `thread` 字段时，去掉 `thread` 重发，并把该 `sessionId` 记为 `"off"`，之后仍发送 threads beta，只是不再带 `thread`（`packages/ai/src/api/anthropic-messages.ts:403-440`）。fallback 模型的回复没有服务端副本，`responseModel` 有值时不记录续接点。

#### OpenAI Responses

`stream` 在 `packages/ai/src/api/openai-responses.ts:155`。解析在 `openai-responses-shared.ts` 的 `processResponsesStream`。

**请求。** `buildParams`（`packages/ai/src/api/openai-responses.ts:340-424`）把 transcript 收成 `input`，`stream: true`，`store: false`。`store: false` 是为了多轮重放不依赖服务端保存的 item；Azure 有时把 `encrypted_content` 只放在最终 `response.completed` 里，解析器会从那里回填签名（`packages/ai/src/api/openai-responses-shared.ts:606-623`）。

`max_output_tokens` 低于 16 会被上游拒绝，所以有值时抬到至少 16（`packages/ai/src/api/openai-responses.ts:37-38`、`375-377`）。ChatGPT 登录 token 省略这个字段、温度和 cache retention。`samplingParams` 在具名参数之后 `Object.assign`，因此能盖过它们。只有 completions、responses、Azure responses 会应用 `samplingParams`，Anthropic 忽略（`packages/ai/src/types.ts:234-239`）。

系统消息的角色：模型会思考且 compat 没关掉 developer role 时用 `"developer"`，否则 `"system"`（`packages/ai/src/api/openai-responses-shared.ts:273-274`）。用户文本是 `input_text`，图片是 `data:` URL 的 `input_image`。

**thinking。** `streamSimple` 先 `clampThinkingLevel`。clamp 结果是 `"off"` 或调用方没传 `reasoning` 时，不设置 `reasoningEffort`（`packages/ai/src/api/openai-responses.ts:286-292`）。`buildParams` 在模型 `reasoning` 为真且有 effort 时写：

```ts
// packages/ai/src/api/openai-responses.ts:398-416
const reasoningEffort = options?.reasoningEffort ?? (options?.reasoningSummary ? "medium" : undefined);
if (model.reasoning) {
	if (reasoningEffort) {
		const requestedEffort = options?.reasoningEffort
			? (model.thinkingLevelMap?.[options.reasoningEffort] ?? options.reasoningEffort)
			: reasoningEffort;
		const effort = configurationUpdateEffort === undefined ? requestedEffort : CONFIGURATION_UPDATE_REQUEST_EFFORT;
		params.reasoning = {
			effort: effort as NonNullable<typeof params.reasoning>["effort"],
			summary: options?.reasoningSummary || "auto",
		};
		params.include = ["reasoning.encrypted_content"];
	} else if (model.provider !== "github-copilot" && model.thinkingLevelMap?.off !== null) {
		params.reasoning = {
			effort: (model.thinkingLevelMap?.off ?? "none") as NonNullable<typeof params.reasoning>["effort"],
		};
	}
	if (model.provider === "xai") params.include = ["reasoning.encrypted_content"];
}
```

`CONFIGURATION_UPDATE_REQUEST_EFFORT` 固定是 `"medium"`。支持对话中途改 effort 的模型，把真实档位放进 `configuration_update` item，请求级 `reasoning.effort` 保持 `"medium"`，这样前缀可以缓存。ChatGPT 登录拒绝这种 item，于是退回请求级 effort（`packages/ai/src/api/openai-responses.ts:108-123`）。历史回复上的 `providerThinkingLevel` 会在该回复前再插一条 `configuration_update`（`packages/ai/src/api/openai-responses-shared.ts:402-408`）。

重放时，thinking 块只有在 `thinkingSignature` 能 `JSON.parse` 成 reasoning item 时才送出（`packages/ai/src/api/openai-responses-shared.ts:335-339`）。`transformMessages` 已经丢掉其他模型的 thinking，所以这里剩下的是同一模型的签名。流里 `response.reasoning_summary_text.delta` 和 `response.reasoning_text.delta` 都变成 `thinking_delta`。`output_item.done` 时用 summary 或 content 覆盖正文，并把整个 item `JSON.stringify` 进 `thinkingSignature`。

**工具 schema。** 顶层 `params.tools` 来自 `resolveTranscriptTools`（`packages/ai/src/utils/transcript.ts:242-263`）。`getResponsesToolSupport` 把 compat 收成三档（`packages/ai/src/api/openai-responses-shared.ts:167-174`）：

- `"none"`（默认）：顶层列表是 `getCurrentTools` 的当前全集，全部 system 消息算作已经折进这份列表，消息流里不再重复声明工具。
- `"changes"`（对话中途 system 消息，且 `supportsAdditionalTools`）：顶层列表为空。每条 system 上的工具以 `additional_tools` 就地声明，同名再声明会替换旧定义。删除在线上表达不了，所以工具仍留在已声明集合里，另插一段英文，列出仍然不可用的名字。第二条及以后的增量前面还有一句说明：先前声明的工具继续可用，除非被明确标成不可用（`packages/ai/src/api/openai-responses-shared.ts:176-186`、`232-246`）。
- `"additions"`（只有 tool search）：顶层列表停在最后一次删除或同名重定义之后的状态，其后的新增用一对 `tool_search_call` / `tool_search_output` 送出，工具带 `defer_loading: true`。

`convertResponsesTools`（`packages/ai/src/api/openai-responses-shared.ts:439-475`）在未传入 `strict` 时把函数工具的 `strict` 写成 `false`。compat `supportsStrictMode` 为假时连这个字段都不写。`constrainedSampling` 若是 grammar 且端点支持，工具变成 `type: "custom"`，`format` 里是 `openai_lark` 或 `openai_regex`。否则是 `type: "function"`，`parameters` 来自 `getJsonSchemaToolParameters`。

tool call 的 id 在线上是 `call_id` 加 item id，pi 里拼成 `` `${callId}|${itemId}` ``。function call 的 item id 要以 `fc_` 开头，custom tool 以 `ctc_` 开头。换了模型就丢掉 item id，避免和旧的 `rs_` reasoning 配对校验冲突（`packages/ai/src/api/openai-responses-shared.ts:361-397`）。`namespace` 只在同一模型时送回。

**流。** `response.output_item.added` 建槽并发 `*_start`。文本 delta、refusal delta 都进 `text_delta`。函数参数走 `response.function_call_arguments.delta`，`done` 事件若带来完整文本，用 `replace` 对齐，避免重复拼接。custom tool 的输入不是 JSON，解析器把它包成 `{ [property]: input }` 再以 JSON delta 的形式推给统一的 `toolcall_delta`，这样消费方始终看到 JSON 片段。`response.output_item.done` 发 `*_end`。`response.completed` / `response.incomplete` 才结算 usage 和 `stopReason`。流内 `error` 和 `response.failed` 抛异常，由外层收成 `error` 事件。

**错误。** 和 Anthropic 不同，这里走 `normalizeProviderError` 加 `formatProviderError`（`packages/ai/src/api/openai-responses.ts:252-266`）。`normalizeProviderError` 按 SDK 字段取状态码：`statusCode`、`status`、`$metadata.httpStatusCode`、`$response.statusCode`。body 只接受普通对象或字符串；带 `pipe` 的流和类实例不当 body，避免把 AWS SDK 的内部结构 stringify 成「错误原因」盖掉真正的 `error.message`（`packages/ai/src/utils/error-body.ts:40-57`、`127-146`）。body 截断到 4000 字符。连接错误没有状态码时，`withCauseDetail` 追到最深 5 层 `cause`。ChatGPT 用量限制的两种错误码会在文案后追加设置页或管理员说明。

**prompt cache。** 三样东西：

- `prompt_cache_key`：`cacheRetention !== "none"` 且 compat 没把 key 模式设为 `disabled` 时，把 `sessionId` 截到 64 个码点（`packages/ai/src/api/openai-prompt-cache.ts:1-8`）。
- `prompt_cache_retention`：`"long"` 且支持长保留、又没有显式 cache mode 时送 `"24h"`。
- `prompt_cache_options`：显式模式在 `"none"` 时是 `{ mode: "explicit" }`，`"long"` 时是 `{ ttl: "30m" }`，`"short"` 不送（`packages/ai/src/api/openai-responses.ts:125-142`）。

另外用 HTTP 头做会话亲和：OpenRouter 是 `x-session-id`；OpenAI 格式是 `session-id` 加 `x-client-request-id`（`packages/ai/src/api/openai-responses.ts:315-324`）。`cacheRetention === "none"` 时 `sessionId` 不进这些头，因为 `cacheSessionId` 被置空（`packages/ai/src/api/openai-responses.ts:189-190`）。`store` 保持 `false`，缓存靠前缀和 `prompt_cache_key`，不靠服务端存下的 response。

#### 跨 provider 切换

两家在拼请求前都调用 `transformMessages`（`packages/ai/src/api/transform-messages.ts:91-255`）。「同一个模型」的判断是 `provider`、`api`、`model` 三个字段全相等。换 id、换线路或换供应商都算换模型。

换模型时发生这些事：

1. thinking 块丢掉，包括有签名的和被涂掉的。注释写明原因：签名只对产出它的模型有效，把可读的 thinking 当成普通文本又会让新模型把它当成已经说过的话。
2. 文本块只留 `text`，`textSignature` 不带走。OpenAI 因此会给旧回复生成新的 `msg_pi_*` id。
3. tool call 去掉 `thoughtSignature`。若适配器提供了 `normalizeToolCallId`，重写 id，并让后面的 `toolResult.toolCallId` 跟着改。Anthropic 的规则是非字母数字和 `_`、`-` 换成 `_`，再截到 64 字符（`packages/ai/src/api/anthropic-messages.ts:1601-1603`）。OpenAI 对含 `|` 的外来 id 会把 item 部分收成 `fc_` 加短哈希，满足 item id 的前缀和长度。
4. 模型的 `input` 不含 `"image"` 时，用户图片和工具图片换成固定占位句，连续图片只留一句。
5. `stopReason` 为 `error` 或 `aborted` 的 assistant 整条跳过。这些回合可能只有半截 reasoning 或半截 tool call，OpenAI 会因「reasoning 后面没有 item」拒绝重放。
6. assistant 发出的 tool call 若到下一条 user、下一条 assistant，或 transcript 结束都没有结果，就插入 `isError: true`、正文 `"No result provided"` 的合成 toolResult。夹在中间的 system 消息先按住，等结果（含合成结果）写完再发出，避免拆开 tool call 和 tool result，也避免对稍后才出现的真结果再合成一次。

同一模型内，空的 thinking（没有 `redacted`、也没有签名、正文为空白）会被丢掉。有签名的空 thinking 保留，OpenAI 的加密 reasoning 就靠这个。

Anthropic 还有一层只属于自己的降级：同一模型上签名为空的 thinking 变成 text，见上一节。那一步在 `transformMessages` 之后。

错误 tool result 里的图片，Anthropic 不接受，`splitErrorToolResultImages` 把图片从结果里拆出，改成占位句，再在同一条 user 消息里、全部 tool result 之后，附上说明和图片（`packages/ai/src/api/transform-messages.ts:25-39`，使用处 `packages/ai/src/api/anthropic-messages.ts:1768-1790`）。

#### faux provider

`fauxProvider()` 返回一个真正的 `Provider`，鉴权是 `resolve: async () => ({ auth: {} })`，所以 `getAuth` 永远「已配置」，且没有密钥（`packages/ai/src/providers/faux.ts:709-721`）。默认模型 id 是 `faux-1`，`api` 是随机的 `"faux"` 前缀，`baseUrl` 是 `http://localhost:0`。

响应来自队列。`setResponses` / `appendResponses` 放进 `AssistantMessage` 或工厂函数。每次 `stream` 取出一条，`callCount` 加一。队列空了就 `error`，文案是 `"No more faux responses queued"`。工厂函数看到的是已经 `normalize` 过的 `TranscriptContext`。

`streamWithDeltas` 按 3 到 5 个字符切块（可配置），发出和真适配器相同的 `start` / `*_start` / `*_delta` / `*_end` / `done`。工具参数用同一个 `ToolCallArgumentsStream`，所以消费方看到的残缺 JSON 和线上一致。`tokensPerSecond` 用定时器拖慢；不设就用 microtask。中途 abort 发 `error` / `aborted`，partial 停在已经推出的块上。脚本消息自己的 `stopReason` 若是 `error` 或 `aborted`，整段内容发完后仍以 `error` 事件结束，而不是 `done`。

`options.deferred` 为真时，队列里的那条被存起来，流以 `stopReason: "deferred"` 和一把 `DeferredHandle` 结束。随后 `fetchDeferred` 可以先返回若干次仍为 deferred 的轮询（`pendingFetches`），再给出最终消息。`cancelDeferred` 只是把条目标成取消。

用量是估计：字符数除以 4 向上取整。带了 `sessionId` 且 `cacheRetention !== "none"` 时，按消息文本的公共前缀拆成 `cacheRead` 和 `cacheWrite`，`input` 置 0（`packages/ai/src/providers/faux.ts:246-286`）。`cost` 全是 0，不跑 `calculateCost`。这个前缀规则让测试能断言「第二次请求命中了缓存」，它不是任何一家的真实计费。

`coding-agent/test/suite/` 用它跑会话，不打网络。包根 `index.ts` 导出 faux，测试不必 import 某一家工厂。

#### pi-schema 校验

发给模型的 `parameters` 和本地校验用的是同一份 JSON Schema。构建可以用 `pi-schema` 的 `obj` / `str`，也可以是 TypeBox 或普通对象（`packages/ai/src/types.ts:775-784`）。目录字段自己的形状也由 `pi-schema` 描述，`ModelCost`、`ThinkingLevelMap` 等都是 `Static<>`（`packages/ai/src/providers/model-schema.ts`）。

运行时校验在 `validateToolArguments`（`packages/ai/src/utils/validation.ts:54-69`）：

```ts
// packages/ai/src/utils/validation.ts:54-68
export function validateToolArguments(tool: Tool, toolCall: ToolCall): any {
	if (toolCall.argumentsError) {
		throw new Error(`Invalid arguments for tool "${toolCall.name}": ${toolCall.argumentsError}`);
	}
	const result = getValidator(tool.parameters).parse(structuredClone(toolCall.arguments));
	if (result.ok) {
		return result.value;
	}
	const errors = result.errors.map((error) => `  - ${formatValidationPath(error.path)}: ${error.message}`).join("\n");
	const errorMessage = `Validation failed for tool "${toolCall.name}":\n${errors}\n\nReceived arguments:\n${JSON.stringify(toolCall.arguments, null, 2)}`;
	throw new Error(errorMessage);
}
```

`getValidator` 对每个 schema 对象 `compile` 一次，放在 `WeakMap` 里。选项是 `coerce: true` 和 `unresolvedRefs: "reject"`。coerce 会把模型常犯的 `"42"`、单值当成数组、`null` 当成省略的可选属性收成合法值。悬空 `$ref` 只拒绝落在那个位置的值，不会让这个工具的每次调用都失败。`structuredClone` 保证工具改参数时改不到 transcript 里的那份。错误路径从 JSON Pointer 收成 `edits.0.oldText` 这种点分路径。

这和供应商的 strict 采样是两件事。strict 是请求里的约束，让模型少发非法 JSON。本地 `compile` 是执行前的门。流式 `append` 用的 `StreamingJsonParser` 尽量给出部分对象，并且不抛。`finish` 调用 `parseToolCallArguments`：完整文本必须是 JSON 对象，否则 `arguments` 为 `{}` 且带 `argumentsError`（`packages/ai/src/utils/json-parse.ts:106-119`，`packages/ai/src/utils/streaming-json.ts:484-487`）。`validateToolArguments` 看到 `argumentsError` 就抛，不再跑 schema。agent 循环把这个抛出收成错误 tool result，见深挖一。

`parseStreamingJson` 仍使用 `partial-json`，但当前两家适配器的 delta 路径不调用它。流式补全走 `StreamingJsonParser`。最终解析走 `JSON.parse`，失败再 `repairJson`（转义未转义的控制字符、非法反斜杠），不走 `partial-json`。

#### coding-agent 怎么用这些接口

CLI 的会话不调用 `compat.streamSimple` 作为主路径。`packages/coding-agent/src/core/sdk.ts:412-422` 把 `Agent` 的 `streamFn` 设成 `modelRuntime.streamSimple`。`sdk.ts` 仍从 `compat` 引入 `streamSimple` 并 `setDefaultStreamFn`，那是没人传入 `streamFn` 时的兜底，主路径不经过它。

`ModelRuntime` 自己实现 `Models`。构造时 `createModels({ credentials, modelsStore })`（`packages/coding-agent/src/core/model-runtime.ts:214`），再把内置工厂和合成后的 provider 注册进去。它的 `stream` / `streamSimple` 不调用内层 `ModelsImpl.stream`，而是再包一层 `lazyStream`，用自己的 `prepareRequest` 做和 `applyAuth` 同等的事，然后调用 `provider.streamSimple`（`packages/coding-agent/src/core/model-runtime.ts:667-780`）。鉴权因此只解析一次。虚拟模型在这一层被换掉，内层 `pi-ai` 看不到 `api: "pi-virtual"`。

各文件只做下面这些和 `pi-ai` 有关的事：

- `auth-storage.ts` 的 `AuthStorage` 实现 `CredentialStore`，背后是 `auth.json`，`modify` 用文件锁串行（类从 `packages/coding-agent/src/core/auth-storage.ts:329` 起）。`pi-ai` 的 OAuth 刷新就跑在这个 `modify` 里。进程退出前 `ModelRuntime.settleCredentialWrites` 要等这些写完成，否则轮换过的 refresh token 会丢。
- `models-store.ts` 的 `FileModelsStore` 实现 `ModelsStore`，默认文件是 `models.json` 旁边的 `models-store.json`。动态 provider 的 `publish({ persist })` 写到这里。`InMemoryCodingAgentModelsStore` 给没有 `models.json` 路径的场景。
- `provider-composer.ts` 把内置 provider、`models.json`、扩展合成一个 `Provider`。`models.json` 的 `baseUrl` 和 `compat` 盖到每个模型上；`models` 数组按 id 替换或追加聊天模型；`modelOverrides` 是字段级合并，和整项替换不是同一条路径（`applyModelsJson` 在 `packages/coding-agent/src/core/provider-composer.ts:302-343`，`applyModelOverride` 在 `179-209`）。扩展若声明了 `streamSimple`，必须同时给 `api`，该 api 的模型走扩展函数。其余模型走内置 provider；内置没有这个 api 时，用 `compat` 的 `getApiProvider` 按线路找实现（`packages/coding-agent/src/core/provider-composer.ts:588-613`）。这一跳外面还有一层 `lazyStream`。
- `model-registry.ts` 是给扩展的同步门面。`find`、`getAll` 读的是 runtime 上一次刷新后的快照。`streamSimple` 原样转到 runtime（`packages/coding-agent/src/core/model-registry.ts:44-47`、`138-139`）。`getApiKeyAndHeaders` 把 `getAuth` 的抛出收成 `{ ok: false, error }`。
- `model-resolver.ts` 把 `--model`、`--models`、`enabledModels` 解析成目录里的 `Model`。匹配用 `modelRuntime.getModels()` 或 `getAvailable()`，也就是 `pi-ai` 的聊天模型列表。`buildFallbackModel` 克隆该 provider 的默认模型，只换 `id` 和 `name`（`packages/coding-agent/src/core/model-resolver.ts:302-312`），所以未知 id 仍带着默认项的 `api`、`baseUrl`、`cost`、`compat`。`resolveCliModel` 故意用全部模型而不是「已有凭证的模型」，这样首次 `--api-key` 还能选到还没登录的 provider（`packages/coding-agent/src/core/model-resolver.ts:451-467`）。
- `virtual-models.ts` 的 `VIRTUAL_MODEL_API` 是 `"pi-virtual"`。`withVirtualModels` 把它们并进 provider 的 `getModels`，同 id 的物理聊天模型被藏起。直接对流调用 `stream` 会 `lazyStream` 出一个错误：必须先路由（`packages/coding-agent/src/core/virtual-models.ts:190-214`）。`ModelRuntime.streamSimple` 在虚拟模型上调用 `resolveModel`，再用物理模型递归。路由到别的 provider 时，丢掉调用方带来的 `apiKey`、`headers`、`env`，让那一家自己解析（`packages/coding-agent/src/core/model-runtime.ts:744-766`）。`resolveModel` 要求目标是物理模型且已配置凭证，thinking 档用 `clampThinkingLevel`（`packages/coding-agent/src/core/model-runtime.ts:1040-1070`）。

### 设计要点与不变量

1. 事件流一旦返回，失败只以 `error` 事件出现。`Models` 和 `lazyApi` 都把准备失败收进 `lazyStream` 的 `catch`。破坏它（在 `stream()` 同步段抛出）会让 agent 循环离开正常的 `message_end` 序列，落到 `handleRunFailure`。直接使用某家 `streamSimple` 时，缺密钥的同步抛出是类型注释允许的例外。
2. `partial` 在一次响应里是同一个对象。监听器若把 `event.partial` 推进自己的数组而不拷贝，数组里每一项都会变成最后的样子。
3. `done` 只承载 `stop`、`length`、`toolUse`、`deferred`。`error` 和 `aborted` 走 `error` 事件。适配器若在 `stopReason` 已是 `error` 时仍 `push` `done`，类型上就错了；两家实现都是先抛再由 `catch` 发 `error`。
4. 换模型必须丢掉 thinking 签名和 `textSignature`。留下签名，Anthropic 会因签名不匹配 400，OpenAI 会把别的模型的 reasoning item 当成自己的。`transformMessages` 用三个字段一起判断，只改 `model.id` 也算换。
5. 孤儿 tool call 在出站前要有 tool result。没有合成结果时，下一次请求会被供应商拒绝。合成结果是 `isError: true` 的 `"No result provided"`，循环若把这条 transcript 原样执行，不会真的去跑工具。
6. `error` / `aborted` 的 assistant 不重放。把它们留在请求里，OpenAI 会抱怨 reasoning 没有后续 item，Anthropic 可能收到没有签名的半截 thinking。
7. 库存凭证优先于环境变量。刷新失败不回落。调用方若在 OAuth 损坏时还指望 `ANTHROPIC_API_KEY` 生效，请求会以 `"oauth"` 错误结束，而不是悄悄换钥匙。单次 `options.apiKey` 仍然优先，且只对有 `apiKey` handler 的 provider 生效。
8. `calculateCost` 把 `totalFromProvider` 设回 `false`。实报费用必须在它之后写入。OpenRouter 就是这个顺序。先写实报再 `calculateCost`，实报会被目录价盖掉。
9. OpenAI 的 `input_tokens` 含缓存，Anthropic 的不含。适配器负责拆开。若有人把 OpenAI 的原始 `input_tokens` 直接放进 `usage.input`，`calculateCost` 会把缓存再算一遍输入价。
10. `durationMs` 只由看见 `start` 的那条流填写，且不覆盖已有值。外层 `lazyStream` 转发内层 `done` 时不会把鉴权时间算进去。`timestamp` 早于该流创建时间的消息（事后取回的 deferred）保持不计时。
11. 工具的可执行集合在 agent，模型看见的集合在 transcript 的 system 消息上。`pi-ai` 的适配器用 `getCurrentTools` 或原生 tool change 读 transcript，不读 `Context.tools`。`normalizeContext` 之后 `Context.tools` 已经不在类型里。
12. 虚拟模型的 `api` 是 `pi-virtual`，provider 实现若收到它，`createProvider` 的线路表里没有这一项，流会报「没有这个 api 的实现」。`ModelRuntime` 必须在调用 provider 之前换成物理模型。

### 边界情况与坑

- 直接调用 Anthropic `streamSimple` 时，`reasoning: "off"` 是非空字符串，过了 `if (!options?.reasoning)` 这道关，`mapThinkingLevelToEffort` 的 default 把它变成 `"high"`（`packages/ai/src/api/anthropic-messages.ts:1186-1203`、`1219`）。OpenAI 的 `streamSimple` 会把 clamp 后的 `"off"` 收成「不传 effort」。`Agent.createLoopConfig` 在传入前把 `"off"` 变成 `undefined`（`packages/agent/src/agent.ts:480`），所以 CLI 主路径两边都是「不开启」。自己写 `streamSimple` 时要省略 `reasoning`，不要传 `"off"` 给 Anthropic。
- Anthropic 的 `pause_turn` 映射为 `stop`，注释写的是「够用，调用方会再提交」。它不会变成 `length` 或 `toolUse`。
- 对话中途的 system 更新，在 Anthropic 转换里会先按住，插到下一条真正发出的 assistant 之前，或 transcript 末尾。于是「写在 user 前面的更新」在线上出现在这条 user 之后（`packages/ai/src/api/anthropic-messages.ts:1630-1636`）。这是为了满足 tool result 必须紧跟 tool use，也和 effort 标记的插入点对齐。
- 消息线程的 `continue` 在发送前删除内存状态。发送失败且不属于「换新线程」或「端点不支持」时，错误原样抛出，下一次请求会重新 `create`，而不是继续一个已经删掉的续接点。状态不落盘，进程重启后的第一次请求总是 `create`。
- strict 工具的 400 会在同一次 `stream()` 里静默重发。调用方看到的是成功流，消息的 `diagnostics` 里有 `anthropic_strict_tools_fallback`。同 `sessionId` 之后的请求会直接关掉 preferred strict。
- OpenAI `output_item.done` 没到就结束，且 `stopReason` 已被写成 `toolUse` 时，整次请求变成 `error`，已流式发出的 `toolcall_start` 不会有配对的 `toolcall_end`。agent 仍会 `result()` 到这条错误消息。
- `service_tier` 的倍率乘在目录价上，看 `totalFromProvider` 会以为这是上游账单。只有 OpenRouter 那条路径把该标志设为 `true`。
- `models.json` 里 `models` 数组是按 id 整项替换，缺省 `contextWindow` 会落到 128000，而不是保留内置模型原来的窗口（`modelFromJson`，`packages/coding-agent/src/core/provider-composer.ts:244-245`）。想改一两个字段要用 `modelOverrides`。
- `buildFallbackModel` 克隆默认模型再改 id。未知 id 因此继承默认模型的价格和 compat。用它估价或选 thinking 档，看的是那份默认模型，不是一个「空白模型」。
- faux 的缓存估算把 `input` 置 0，全部算进 `cacheRead` 或 `cacheWrite`。拿它和 Anthropic 的真实 usage 字段一一对比会对不上。
- `partial-json` 还在依赖里，但工具参数的流式路径已经不用它。改 delta 行为要改 `StreamingJsonParser`，改最终非法 JSON 的报错要改 `parseToolCallArguments`。

### 测试

仓库里的 `packages/ai/test/` 大多不打真实网络，用假 `fetch` 或 faux。和本章直接相关的几类：

- `test/lazy-module-load.test.ts` 起一个子进程，hook `node:module` 的 `resolve`，断言包根和 `createModels` 不加载四家 SDK，而 `compat` 或 `providers/all` 会加载。这是「入口无副作用」的回归。
- `test/transform-messages-cross-model-thinking.test.ts` 构造带 thinking 的 assistant，换一个 `Model` 调用 `transformMessages`，断言可读 thinking 不会变成 text。换模型行为以此为准。
- `test/validation.test.ts` 用 TypeBox 和普通 schema 喂 `validateToolArguments`，覆盖 coerce（字符串数字、单值变数组）和 `argumentsError` 短路。
- `test/oauth-auth.test.ts` 用 `InMemoryCredentialStore` 和 `createModels`，对 Anthropic、OpenAI、Copilot 等 oauth 适配器做刷新和 `toAuth`。鉴权顺序的锁行为在 `auth/resolve.ts` 的调用方这边测。
- OpenAI 缓存、终端事件、外来 tool id、空 tool result 分别有 `openai-responses-prompt-cache.test.ts`、`openai-responses-terminal-event.test.ts`、`openai-responses-foreign-toolcall-id.test.ts`。Anthropic 的空签名、strict 回退、对话中途 effort 也各有文件。套路都是构造 `Model` 和 transcript，mock HTTP，断言请求体字段和事件序列。

`coding-agent/test/suite/` 通过 faux 驱动整个会话。要看「流事件长什么样」时，先读 `faux.ts` 的 `streamWithDeltas`，再读某一个 suite 用例如何 `setResponses`。

当前工作区若没有装好的 `node_modules`，不要为了读源码去 `npm install`。测试文件本身就是规格。

### 动手练习

1. 在 `packages/ai/src/api/transform-messages.ts` 的 thinking 分支里临时让「不同模型」也返回原块。用 `test/transform-messages-cross-model-thinking.test.ts` 里那条用例看断言怎么失败，然后改回去。预期：别的模型的 thinking 文本被保留，测试失败。
2. 写一个 30 行脚本：`createModels()`，`setProvider(fauxProvider().provider)`，`setResponses` 一条带 text 和 tool call 的 `fauxAssistantMessage`，`for await` 打印 `event.type`。预期顺序是 `start`、`text_start`、若干 `text_delta`、`text_end`、`toolcall_start`、若干 `toolcall_delta`、`toolcall_end`、`done`。再把 `stopReason` 改成 `"error"`，预期最后是 `error` 而不是 `done`。
3. 同一个 faux，连续两次 `streamSimple`，都带同一个 `sessionId`，第二次把用户文本加长。打印两次 `result()` 的 `usage`。预期第二次 `cacheRead` 大于 0，`input` 为 0。把 `cacheRetention: "none"` 再跑，预期 `cacheRead` 回到 0。
4. 读 `validateToolArguments`：schema 要求 `count` 为 number，分别传入 `42` 和 `"42"`。预期两者都通过，后者被 coerce。再把 `argumentsError` 设成任意字符串、`arguments` 设成合法对象，预期在 schema 之前就抛，消息里含那段 `argumentsError`。
5. 对一个 Anthropic 形状的 `Model` 调用 `getSupportedThinkingLevels` 和 `clampThinkingLevel`。`thinkingLevelMap` 里把 `high` 设为 `null`、不写 `xhigh`。预期 `high` 不在列表里，`clampThinkingLevel(model, "high")` 向上落到下一个支持档，没有则向下。对照 `packages/ai/src/models.ts:1304-1333`。
6. 在 `coding-agent` 里给 `models.json` 的某个内置模型写 `modelOverrides.contextWindow`，另写一条同 id 的 `models` 项且不写 `contextWindow`。走 `ModelRuntime.getModel` 看两个结果。预期 override 只改窗口，`models` 项把窗口重置为 128000，并带上你写的 `api`。

### 自检问题

1. `Context.tools` 和 transcript 里的 `toolsAdded` 同时存在时，供应商看到哪一份？
<details><summary>答案</summary>
`normalizeContext` 把 `Context.tools` 折进一条新的开头 system 消息的 `toolsAdded`，再拼上原有 `messages`。之后适配器只读 transcript。对话中途的 `toolsRemoved` 仍会作用在这份额外的初始工具上，因为 `getCurrentTools` 按顺序回放每一条 system。</details>

2. 为什么 `toolcall_delta` 期间的 `arguments` 不能直接拿去执行？
<details><summary>答案</summary>
delta 阶段是 `StreamingJsonParser` 的部分对象，缺的括号会被补上，字段可能还没到。`toolcall_end` 才用完整文本做一次 `parseToolCallArguments`。即便那时 schema 能过，`stopReason === "length"` 时循环仍不执行，见深挖一。</details>

3. `done` 和 `error` 都会让 `result()` resolve。调用方怎么区分？
<details><summary>答案</summary>
看 resolve 出来的消息的 `stopReason`，或看事件的 `type`。`done` 的 reason 只有 `stop`、`length`、`toolUse`、`deferred`。`error` 事件的 reason 是 `aborted` 或 `error`，消息上有 `errorMessage`。`result()` 本身不拒绝。</details>

4. 同一条 assistant 上既有文字又有 tool call，OpenAI Responses 的 `stopReason` 是什么？
<details><summary>答案</summary>
上游 `completed` 先映射成 `stop`。`finalizeResponse` 发现 `content` 里有 `toolCall` 且当前是 `stop` 时改成 `toolUse`（`packages/ai/src/api/openai-responses-shared.ts:666-668`）。Anthropic 不会做这步改写，它依赖上游的 `tool_use`。</details>

5. 库存里是过期 OAuth，环境里又有 API key。`Models.stream` 用哪一个？
<details><summary>答案</summary>
用 OAuth，并先刷新。环境变量只在仓库里没有这家 provider 的凭证时才参与。刷新失败抛 `ModelsError`，code `"oauth"`，不会改用 API key。请求级 `options.apiKey` 例外，它在读仓库之前就返回，且 provider 必须有 `apiKey` handler。</details>

6. 为什么 Anthropic OAuth 请求的系统提示第一条是 Claude Code 的句子？
<details><summary>答案</summary>
`isOAuthToken` 看到密钥里含 `sk-ant-oat` 后，`buildParams` 把该句子放进 `system[0]`，用户提示接在后面，并加上 Claude Code 与 oauth 的 beta。工具名会改成 Claude Code 的大小写。这是订阅 token 被端点接受的条件，写在 `packages/ai/src/api/anthropic-messages.ts:1490-1505`。</details>

7. `calculateCost` 之后 `cost.total` 一定等于四项之和吗？
<details><summary>答案</summary>
刚返回时是，且 `totalFromProvider` 为 `false`。OpenRouter 随后可能用账单覆盖 `total` 并把标志设为 `true`，四项分项仍是目录价。OpenAI `service_tier` 会把四项和总计一起乘倍率，标志仍是 `false`。</details>

8. 换了模型之后，上一条的 `thinkingSignature` 还会出现在请求里吗？
<details><summary>答案</summary>
不会。`transformMessages` 在 provider、api、model id 任一不同时丢掉整个 thinking 块。同一模型但签名为空、且不是 redacted 时，Anthropic 还会把正文降级成 text，除非 `allowEmptySignature`。</details>

9. `lazyStream` 的外层流和 API 模块里的内层流，谁的 `durationMs` 会留在最终消息上？
<details><summary>答案</summary>
内层。内层在 `push(done|error)` 时已经写上 `durationMs`，外层的 `#time` 看到字段有值就返回。准备失败时没有内层流，外层用自己的单调时钟填写，前提是错误消息的 `timestamp` 不早于外层流的创建时间。</details>

10. `models.json` 里把某模型的 `models` 项和 `modelOverrides` 各写一遍，哪个生效？
<details><summary>答案</summary>
两条都跑，但是先后不同。`applyModelsJson` 用 `models` 项按 id 整项替换，缺的 `contextWindow` 变成 128000。`getAllModels` 之后再用 `modelOverrides` 做字段合并。两处都写了同一个字段时，override 盖过替换结果。只想改窗口时只写 override。</details>

11. faux 队列空了，`streamSimple` 抛异常吗？
<details><summary>答案</summary>
不抛。它 `push` 一条 `error` 事件，`errorMessage` 是 `"No more faux responses queued"`，然后 `end`。`result()` resolve 出 `stopReason: "error"` 的消息。这和真适配器把 HTTP 失败收成事件是同一条约定。</details>

12. 虚拟模型为什么不能直接交给 `anthropic-messages.ts`？
<details><summary>答案</summary>
它的 `api` 是 `pi-virtual`，Anthropic 实现和 `createProvider` 的线路表都不认识这个 id。`withVirtualModels` 把未路由的 `stream` 做成立刻失败的 `lazyStream`。`ModelRuntime.streamSimple` 先 `resolveModel` 换成有凭证的物理模型，再调用那一家的 `streamSimple`。</details>
