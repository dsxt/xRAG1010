# 03 MCP：外部工具怎么接进来

MCP 在这一版里不是一层适配器，是三条各走各的路：结构化配置、`https://` 字符串、平台 slug。三条最后都落到 `BaseTool` 上，但连接方式、命名、失败语义都不一样。这篇只追四条线：怎么发现、怎么装载、叫什么名字、出错落在哪。

主要入口：

- `lib/crewai/src/crewai/mcp/config.py`：`MCPServerStdio`、`MCPServerHTTP`、`MCPServerSSE`、`MCPServerConfig`
- `lib/crewai/src/crewai/mcp/tool_resolver.py`：`MCPToolResolver.resolve`、`_resolve_native`、`_resolve_external`、`_resolve_amp`
- `lib/crewai/src/crewai/mcp/client.py`：`MCPClient.connect`、`list_tools`、`call_tool_result`、`_retry_operation`
- `lib/crewai/src/crewai/tools/mcp_native_tool.py`：`MCPNativeTool`，每次调用新建连接
- `lib/crewai/src/crewai/tools/mcp_tool_wrapper.py`：`MCPToolWrapper`，`https://` 字符串那条路
- `lib/crewai/src/crewai/mcp/filters.py`：`ToolFilter`、`StaticToolFilter`、`ToolFilterContext`
- `lib/crewai/src/crewai/crew.py`：`_prepare_tools`、`_add_mcp_tools`、`_inject_mcp_tools`
- `lib/crewai/src/crewai/agent/core.py`：`mcps` 字段、`get_mcp_tools`、`_prepare_kickoff`

## 1. 一句话

`agent.mcps` 里写的东西，在每次任务（`Agent.kickoff` 是每次 kickoff）开始前被解析成一组普通的 `BaseTool`，塞进执行器已有的工具列表。模型看不到"MCP"这个概念，只看到一张和别的工具混在一起的函数表。

解析是**同步、串行、一次性的**：先建一条临时连接做发现，拿到工具清单就断开，然后给每个工具包一个闭包，真正调用时再建一条新连接（`tool_resolver.py` 的 `_resolve_native`，第 339-496 行；`mcp_native_tool.py` 的 `_run_async`，第 126-132 行）。所以"装载"和"连接"是分开的：发现阶段连一次，每次调用再连一次。

代价写得很直白：同一个工具并行调两次，就是两条连接、两次握手（`mcp_native_tool.py` 第 21-26 行注释）。好处是没有共享 session，不会撞 anyio 的 cancel scope。

## 2. 三种引用形态，一张字段表

`MCPServerConfig` 不是类，是三个 Pydantic 模型的联合类型别名（`config.py` 第 132 行）：

```python
MCPServerConfig = MCPServerStdio | MCPServerHTTP | MCPServerSSE
```

没有统一的 `transport` 字段。选哪条传输由**实例类型**决定，`_create_transport` 里就是三个 `isinstance` 分支（`tool_resolver.py` 第 312-336 行）。文档里那种 `{"transport": "stdio", ...}` 的字典也没在这一层出现；项目 JSON 的 `mcps` 另走 `project/json_loader.py` 第 1188 行那段转换，这次没读。

| 字段 | 属于哪一类 | 作用 | 源码 |
| --- | --- | --- | --- |
| `command` | Stdio（必填） | 要执行的程序，`python` / `node` / `npx` / `uvx` | `config.py:32-35` |
| `args` | Stdio | 程序参数，默认空列表 | `config.py:36-39` |
| `env` | Stdio | 追加到 SDK 默认环境之上，不是替换 | `config.py:40-43`；`stdio.py:86-90` |
| `url` | HTTP / SSE（必填） | 服务器地址 | `config.py:72-74`、`114-116` |
| `headers` | HTTP / SSE | 鉴权头等 | `config.py:75-78`、`118-121` |
| `streamable` | HTTP | 是否用 streamable HTTP，默认 `True` | `config.py:79-82` |
| `auth` | HTTP | `httpx.Auth`，每次请求跑；`exclude=True`、`repr=False`，不进序列化 | `config.py:83-88` |
| `tool_filter` | 三类都有 | 发现后按工具定义过滤，同步可调用 | `config.py:44-47`、`89-92`、`122-125` |
| `cache_tools_list` | 三类都有 | 缓存**工具清单**，默认 `False` | `config.py:48-51`、`93-96`、`126-129` |

`prompt_filter`、`resource_filter` 这次没在源码里确认。查过：`mcp/config.py` 全文、`mcp/` 目录下所有文件对这两个名字的搜索，以及整个 `lib/crewai/src` 的 `rg`。`MCPServerStdio` 只有上面五个字段，没有 prompt / resource 侧的过滤钩子。

`MCPClient` 确实有 `list_prompts` 和 `get_prompt`（`client.py:633-704`），但**没有任何代码把 prompt 装进 agent 的工具表**。资源同理：只在结果内容里当文本展开（`content.py` 第 36-43 行把 `EmbeddedResource` 的正文拼进来，非文本的写成 `[resource: uri]`）。所以这一版 MCP 只用 tools 这一半能力。

两段最小配置，字段和表里对得上：

```python
from crewai.mcp import MCPServerStdio, MCPServerHTTP

MCPServerStdio(
    command="npx",
    args=["-y", "@modelcontextprotocol/server-filesystem", "/tmp"],
    env={"LOG_LEVEL": "info"},
    # tool_filter=create_static_tool_filter(allowed_tool_names=["read_file"]),
    cache_tools_list=True,
)

MCPServerHTTP(
    url="https://mcp.example.com/mcp",
    headers={"Authorization": "Bearer ..."},
    streamable=True,
    cache_tools_list=False,
)
```

三条路不止是写法不同，能带的东西和出错的样子都不同：

| | 配置对象 | `https://` 字符串 | 平台 slug |
| --- | --- | --- | --- |
| 进入哪个函数 | `_resolve_native` | `_resolve_external` | `_resolve_native`（先查平台配置） |
| 能带 headers / auth | 能 | 不能 | 不需要，平台侧鉴权 |
| 支持 `tool_filter` | 支持 | 不支持 | 支持 |
| 工具清单缓存 | 受 `cache_tools_list` 控制 | 走 resolver 自己那份 URL 缓存 | 同配置对象 |
| 调用实现 | `MCPNativeTool` + `call_tool_result` | `MCPToolWrapper` + `call_tool` | `MCPNativeTool` |
| 单台服务器失败 | 整个解析中止 | 抛 `ConnectionError` | 发事件后跳过，继续下一台 |
| 源码 | `tool_resolver.py:301-503` | 第 237-299 行 | 第 134-198 行 |

字符串引用分两种，由前缀区分（`tool_resolver.py:89-97`）：

- 以 `https://` 开头 → `_resolve_external`，只带 `{"url": ...}`，没有 headers、没有 auth。
- 其它字符串 → 当平台 slug 解析，`"notion"`、`"notion#search"`、旧写法 `"crewai-amp:notion"`（`_parse_amp_ref`，第 123-132 行）。

校验在字段上：字符串必须是 `https://` 或匹配 slug 正则，否则直接 `ValueError`（`agents/agent_builder/base_agent.py:562-595`）。配置对象则必须是这三个类之一。

## 3. 名字是怎么长出来的

不是统一的 `mcp_<server>_<tool>`。规则是 `f"{server_name}_{tool_name}"`（`mcp_native_tool.py:48`，`MCPToolWrapper` 同，`mcp_tool_wrapper.py:35`），`server_name` 的算法按传输分叉：

- Stdio：`f"{command}_{'_'.join(args)}"`（`tool_resolver.py:318-320`）。`python` + `["server.py"]` 得到 `python_server.py`。
- HTTP / SSE：取 URL 的 host 和 path，点和斜杠换成下划线，去掉 `user:pass@`，再拼起来（`_extract_server_name`，第 526-534 行）。`https://mcp.example.com/api` 得到 `mcp_example_com_api`。
- AMP slug：`server_name` 还是从 URL 推，slug 只作为 `server_reference` 附在工具上（第 339-352 行注释明说推不回去）。按 `#tool` 选具体工具时，用的是 `t.name.endswith(f"_{sanitized}")`（第 190-194 行）。

只有一种情况会多出 `mcp_` 前缀：整串清洗后首字符不是字母（`_ensure_letter_prefix`，第 536-545 行）。注释给的理由是 provider 的函数名必须字母开头，IP 当服务器名会让整台服务器的工具全废。

名字里能留下什么，要看在哪一层。工具清单里的 `name` 已经过 `sanitize_tool_name`（`client.py:449`），原始名另存在 `original_name` 里，调用时用原始名回服务器（`mcp_native_tool.py:130`）。转到 OpenAI schema 时再清洗一次，重名会加 `_2`、`_3` 后缀（`utilities/agent_utils.py` 第 293-301 行）。但 `BaseTool.name` 本身保留原串，`to_structured_tool` 原样传下去（`tools/base_tool.py:443-444`）。Stdio 的 `args` 里带 `/` 时，工具名里也就带着 `/`，靠后面几层清洗兜。

这一条值得复核：如果哪条路径用未清洗的名字去查表，调用会落空。这次没把所有查表点读完。

举几个推出来的例子，方便对日志：

| 配置 | `server_name` | 工具 `read_file` 的全名 |
| --- | --- | --- |
| `Stdio(command="python", args=["mcp_server.py"])` | `python_mcp_server.py` | `python_mcp_server.py_read_file` |
| `Stdio(command="uvx", args=["mcp-server-fetch"])` | `uvx_mcp-server-fetch` | `uvx_mcp-server-fetch_read_file` |
| `HTTP(url="https://mcp.example.com/api")` | `mcp_example_com_api` | `mcp_example_com_api_read_file` |
| `HTTP(url="http://127.0.0.1:8000/mcp")` | 清洗后以数字开头，补前缀成 `mcp_127_0_0_1_8000_mcp` | `mcp_127_0_0_1_8000_mcp_read_file` |

`Stdio` 那两行保留了点和连字符（`sanitize_tool_name` 只换不合法字符），HTTP 那两行把点和冒号换成了下划线。所以同一个工具，stdio 和 HTTP 接进来名字形态不一样，写正则匹配时别假设统一。

## 4. 一条工具从启动到被调用

| 阶段 | 发生什么 | 源码 |
| --- | --- | --- |
| 声明 | `Agent.mcps` 收字符串或配置对象，字段校验拦掉非法串 | `base_agent.py:381-384`、`562-595` |
| 组装 | crew 路径在任务前调 `_prepare_tools`；`Agent.kickoff` 在 `_prepare_kickoff` 里单独调 | `crew.py:1677-1749`、`1710-1711`；`agent/core.py:1864` |
| 收口 | `_add_mcp_tools` → `_inject_mcp_tools` → `agent.get_mcp_tools` | `crew.py:1800-1809`、`1875-1879`；`agent/core.py:1628-1637` |
| 清旧 | 先 `_cleanup_mcp_clients()` 断上一轮连接，再新建 resolver | `agent/core.py:1633-1637`、`1639-1643` |
| 建传输 | `_create_transport` 按实例类型造 transport，同时算出 `server_name` | `tool_resolver.py:301-337` |
| 发现 | 临时连一次：`connect` → `list_tools` → `disconnect`，中间 `sleep(0.1)` | `tool_resolver.py:357-376`；`client.py:155-294`、`406-455` |
| 过滤 | 有 `tool_filter` 就逐条判；先按两参 `(context, tool)` 调，抛 `TypeError`/`AttributeError` 再按一参调 | `tool_resolver.py:426-445` |
| 包工具 | 每个工具定义造一个 `MCPNativeTool`，带 `client_factory` 闭包；`inputSchema` 转 Pydantic，失败就 `None` 加警告 | `tool_resolver.py:461-496`、`689-714` |
| 合并 | 与 `self.tools`、平台工具、表格工具合成一张表 | `agent/core.py:1866-1868` |
| 进执行器 | `parse_tools` 转 `CrewStructuredTool`，写成 `tools` / `tools_names` / `tools_description` / `original_tools` | `agent/core.py:1481-1515`；`agent_executor.py:228-234` |
| 给模型看 | 支持 native 就走函数 schema，否则用文本工具表 | `agent_executor.py:302-313`；`agent/core.py:1706-1719` |
| 调用 | 每次新建 `MCPClient` + transport，`call_tool_result(原始名, 参数)`，`finally` 断开 | `mcp_native_tool.py:113-148` |
| 回灌 | 结果或 `ToolFailure` 进 `ToolUsage`，追加到 `agent.tools_results` | `tool_usage.py:399-420` |

两处容易看错。

一是 `create_agent_executor` **不碰 MCP**（`agent/core.py:1476-1528`）。它只接收外面传进来的 `tools`。MCP 工具是在更早的 `_prepare_tools` 或 `_prepare_kickoff` 里加进列表的。谁先谁后搞反，会以为执行器自己去连服务器。

二是 `Agent.kickoff` 那条路把 MCP 工具**留在局部变量**里，不写回 `self.tools`（`agent/core.py:1863` 的注释：签名过的工具清单属于调用方）。crew 路径则是每任务重新解析一次。同一个 agent 在一个 crew 里跑三个任务，就是三次发现、三次握手。

`tools_results` 不在执行器上，在 agent 上（`base_agent.py:335-337`），由 `ToolUsage` 追加（`tool_usage.py:419-420`、`676-677`）。执行器上只有 `tools` 和 `original_tools`。`crew_agent_executor.py`、`crew_agent_executor_adapter` 这次没找到——这个版本里只有一个 `AgentExecutor(Flow)`，独立模式和 crew 模式共用（`agent_executor.py:203-216`）。

### 4.1 两条模型路径，MCP 工具的差别在哪

执行器在准备阶段探一次模型支不支持原生函数调用（`agent_executor.py:302-304`），然后分叉：

- **支持**：所有工具（含 MCP）转成 OpenAI 风格的函数 schema，MCP 的 `inputSchema` 直接进 `parameters`，参数由模型按结构给（`_setup_native_tools`，第 306-313 行）。
- **不支持**：退回文本工具表，`tools_description` 里列出名字和参数说明，模型输出 `Action: <工具名>`，再按名字在 `tools` 里查（第 228-234 行存的就是这份表）。

同一条 MCP 工具在两条路上的表现不同。`inputSchema` 转不出 Pydantic 模型时 `args_schema=None`（`tool_resolver.py:689-714`），native 路径下这个函数就没有参数描述，模型只能从 `description` 里猜；文本路径下至少还有 description 里的一行说明。参数错了落在哪也是通用的：schema 校验失败在进 `_run` 之前就被拦（`tools/structured_tool.py:374`），走不到 MCP 客户端。

## 5. 发现阶段怎么跑异步

`_resolve_native` 是同步函数，但 MCP SDK 只有异步接口，于是先探测当前线程有没有 running loop（`tool_resolver.py:398-404`）：

- 有（比如在 flow 或 jupyter 里）：不能 `asyncio.run`，改成 `contextvars.copy_context()` 加 `ThreadPoolExecutor`，把协程丢进工人线程跑（第 406-419 行）。
- 没有：直接 `asyncio.run`（第 420-424 行）。

两条分支的异常最后都归到 `raise_connection_failure`（第 416-424 行）。工具调用侧是同一套判断，写在 `MCPNativeTool._run` 里（`mcp_native_tool.py:94-106`）。

发现完就断，并且 `sleep(0.1)`（`tool_resolver.py:370-374`）。注释没写原因，看起来是给 stdio 子进程留收尾时间。断开失败只记日志，不影响发现结果。

这一步还顺带解释了"MCP 服务器起不来为什么会让整个任务失败"：这段代码在任务主线程里同步跑，除了连接超时，没有别的隔离。

## 6. tool_filter 有几种写法

| 写法 | 行为 | 源码 |
| --- | --- | --- |
| 不设 | 全收 | `tool_resolver.py:426` |
| `create_static_tool_filter(allowed, blocked)` | 名字比对；`blocked` 优先于 `allowed` | `filters.py:38-88`、`91-127` |
| `create_dynamic_tool_filter(fn)` | 只是个透传包装，返回原函数 | `filters.py:130-163` |
| 自己传一个 `Callable` | 先按 `(context, tool)` 试，抛 `TypeError`/`AttributeError` 再按 `(tool)` 试 | `tool_resolver.py:429-442` |

`ToolFilterContext` 三个字段：`agent`、`server_name`、`run_context`（`filters.py:17-29`）。构造时 `run_context` 写死 `None`（`tool_resolver.py:436`），所以动态过滤能用的只有 agent 和服务器名。源码里没有给运行期上下文留入口。

过滤发生在发现**之后**：被滤掉的工具，服务器照样被连过一次，清单也照样拉过。它省的是模型看到的函数数量，不是连接成本。

`https://` 字符串那条不支持过滤（`_resolve_external` 第 237-299 行没有 filter 参数），AMP 那条走的是 `_resolve_native`，所以支持。

## 7. 调用时参数和结果各被改了什么

参数进来先洗一遍（`_clean_tool_arguments`，`client.py:568-615`）：

- 值等于 `None` 的键直接丢，不发给服务器。
- 嵌套 dict / list 递归洗，洗空了也丢。
- 键名 `sources` 且值是字符串列表时，改写成 `[{"type": "web"}]` 这种形状。这是针对具体服务器的补丁，写在通用客户端里。

结果出来先拍平成文本（`content_blocks_to_text`，`content.py:6-48`）：

| 块类型 | 变成什么 |
| --- | --- |
| `TextContent` | 原文 |
| `EmbeddedResource` 里的文本资源 | 资源正文 |
| `EmbeddedResource` 其它 | `[embedded_resource: uri]` |
| `ResourceLink` | `[resource_link: uri]` |
| `ImageContent` / `AudioContent` | `[image: image/png]` 这类占位 |
| 其它 | 该块自己的 `str()` |

图片和音频的 base64、`blob` 都不进结果。所以模型拿到的是"这里有一张 png"，不是图本身。多块之间用换行拼。

`isError` 的标志不在这层：`call_tool_result` 先把它拆出来（`client.py:626-631`），`MCPNativeTool` 再转成 `ToolFailure`（第 136-146 行）。

## 8. 两个缓存不是一回事

`cache_tools_list` 和 `Crew.cache` 名字像，作用不重叠，也不互相读。

| | `cache_tools_list` | `Crew.cache` |
| --- | --- | --- |
| 缓存什么 | 服务器返回的**工具清单** | 某次工具调用的**结果** |
| 键 | 传输类型 + 地址/命令 + 凭据指纹 + 资源类型 | 工具名 + 入参 |
| 存在哪 | 进程内模块级字典，TTL 300 秒 | `CacheHandler`，挂在 `tools_handler.cache` |
| 怎么开 | 每个 server 配置上单独设，默认 `False` | crew 上设，默认 `False`；agent 还要 `cache=True` 才接 |
| 源码 | `client.py:406-438`、`767-793`；`tool_resolver.py:57-58` | `crew.py:234-243`、`1579-1580`；`base_agent.py:800-809`；`tool_usage.py:301-312` |

清单缓存的键带凭据哈希，因为同一个 URL 换个 token 可能看到不同工具（`client.py:776` 注释）。带 `auth` 的 HTTP 配置还会强制关掉缓存（`client.py:420-421`），并且把工具标成不可缓存结果，理由同样是"签过名的东西属于调用方"（`tool_resolver.py:488-490` 设 `_never_cache_function`）。

结果缓存那条链是另一套：`Crew.cache=True` → `set_cache_handler` → agent 的 `tools_handler.cache` → `ToolUsage` 在调用前 `read`、调用后 `write`（`tool_usage.py:294-312`、`377-390`）。MCP 工具默认参与，除非上面那个 `auth` 分支把它标成永不缓存。MCP 这一层不知道这件事，`MCPNativeTool` 里没有任何 cache 判断。

还有第三块缓存，只服务 `https://` 字符串那条路：`tool_resolver.py` 自己的 `_mcp_schema_cache`，键就是 URL，同样 300 秒（第 547-574 行）。它和 `cache_tools_list` 是两份实现，别当成一个。

清单缓存只省发现那一次往返。调用时仍然每次新建连接，这块没有池化，也没有 keep-alive。

## 9. 一个服务器挂了，会怎样

结论：**发现阶段的失败不降级，直接抛；调用阶段的失败降级成文本或 `ToolFailure`。** 分界线在 `_resolve_native` 有没有跑完。

发现阶段的异常出口是 `raise_connection_failure`（`exceptions.py:162-189`）：能捞出 HTTP 状态就抛 `MCPAuthenticationError`（401/403）或 `MCPHTTPError`，捞不到就抛普通 `ConnectionError`。`_resolve_native` 对外只重新抛 `MCPConnectionError` / `ConnectionError`（`tool_resolver.py:497-503`），中间层没有 try/except，一路穿过 `get_mcp_tools`、`_inject_mcp_tools`、`_prepare_tools`（`crews/utils.py:163`，没有兜底），任务在模型还没被调用前就失败。

多服务器时这条更明显：`resolve` 是个顺序 `for`（`tool_resolver.py:89-97`），第一台抛了就出循环，后面几台的清单都拿不到。只有 AMP slug 那条有逐台的 try/except，失败发 `MCPConfigFetchFailedEvent` 后 `continue`（第 168-182 行）。这是三条路里唯一"坏了还能继续"的。

| 场景 | 落到哪 | 降级吗 | 源码 |
| --- | --- | --- | --- |
| `command` 不存在、进程起不来 | `ConnectionError("Failed to start MCP server process: ...")` | 否，任务失败 | `stdio.py:99-122` |
| 握手超时 | `MCPConnectionError("...timed out after N seconds...")` | 否 | `client.py:244-260` |
| 401 / 403 | `MCPAuthenticationError`，带状态码，文案指向 headers | 否 | `exceptions.py:67-84`、`client.py:296-336` |
| 其它 HTTP 状态 | `MCPHTTPError` | 否 | `exceptions.py:87-100` |
| 连上了但一个工具都没有 | 警告 + 空列表，agent 正常跑，只是没这个工具 | 是 | `tool_resolver.py:447-452` |
| `inputSchema` 转不出 Pydantic | 警告，`args_schema=None`，工具能调但参数不校验、不描述 | 是 | `tool_resolver.py:689-714` |
| 调用超时 | 重试 3 次（等 1s、2s）后 `ConnectionError("Operation failed after 3 attempts")`，被包成 `RuntimeError` | 是，走通用工具错误回灌 | `client.py:706-765`；`mcp_native_tool.py:108-111` |
| 服务器回 `isError: true` | 返回 `ToolFailure(reason=MCP_ERROR)`，details 带 server 和 tool | 是，默认 WARN，文本回给模型 | `mcp_native_tool.py:136-146`；`tool_failure.py:44-45`、`327-387` |
| 多服务器里一台坏 | 整批失败，后面几台不解析 | 否 | `tool_resolver.py:89-97`、`497-503` |
| 工具名撞车 | schema 里加 `_2` 后缀；crew 合并时后者覆盖前者 | 是 | `agent_utils.py:293-301`；`crew.py:1756-1775` |
| agent 被 `copy()` | `mcps` 在排除名单里，副本没有 MCP 工具 | 静默 | `base_agent.py:712-731` |

两处细节值得单独记。

**超时是叠的。** `_retry_operation` 外面套一层 `wait_for(timeout=30)`（`client.py:723-735`），里面的 `_call_tool_impl` 自己又 `wait_for(...timeout=30)`（第 621-624 行）。所以单次调用最坏是 3 次 × 30 秒再加 3 秒退避。MCP 常量有两套值：`tool_resolver.py` 第 52-55 行是 10/30/15 秒，`client.py` 第 55-58 行是 30/30/30 秒；同名的 `MCP_MAX_RETRIES=3` 在 `tool_resolver.py` 只被 `https://` 那条发现路径用，native 路径的发现不重试。

**同一条协议，两种失败语义。** `https://` 字符串走 `MCPToolWrapper`，它的 `_run` 把所有异常都吞成字符串返回（`mcp_tool_wrapper.py:79-84`、`118-155`），并且用的是 `call_tool`——那个方法明确丢掉了 `isError`（`client.py:457-470` 的 docstring 自己说了）。于是服务器报错在模型眼里是一个正常结果：既没有 `ToolFailure`，也不进 `TaskOutput.tool_failures`。配置对象那条路走 `call_tool_result`，`isError` 会被认出来。同样是"调用失败"，一条留痕，一条不留。

`isError` 转出来的 `ToolFailure` 里 `code` 是空的，`retryable` 是默认的 `False`（`tool_failure.py:74-105`）。所以客户端不会因为它自动重调，重试策略只能由上层按 `reason` 决定。

### 9.1 按报错反推是哪一段

排查时先分两段：任务在模型输出第一句之前就炸，是发现阶段；模型已经跑起来、某次工具调用回了一段错误文本，是调用阶段。前者只能改配置，后者才有降级可言。

| 现象 | 先看哪里 |
| --- | --- |
| `ConnectionError` 里带 `Failed to start MCP server process` | `command` 写错了、依赖没装、`args` 路径不对（`stdio.py:99-122`） |
| `MCPAuthenticationError`，带 401/403 | `headers` 里的 token；`https://` 字符串那条没法带 header，只能换配置对象 |
| 任务卡住十几秒后抛超时 | 发现阶段 10 秒上限；`npx` 第一次拉包经常超（`consts.CONNECTION_TIMEOUT`） |
| 连上了但没有任何工具 | `tool_filter` 把全滤掉了，或服务器本身没导出工具（`tool_resolver.py:447-452`） |
| 模型调了不存在的工具名 | 名字前缀规则没对上，或 schema 清洗时加了 `_2` 后缀（`agent_utils.py:293-301`） |
| 工具回了 `[image: image/png]` | 服务器返回了图，框架只留占位（`content.py:6-48`） |
| 并行调同一工具偶发报错 | 这不是连接复用的问题，每次调用是独立连接；先查服务器侧并发限制 |

这部分和 `04-兜底机制` 的分工：工具抛异常之后怎么分类、重试、回灌、算不算最终答案，写在那篇。这里只到"MCP 把什么东西交出去"为止。

## 10. 连接的生命周期

`MCPToolResolver` 名义上持有连接，`cleanup` 负责断（`tool_resolver.py:106-121`，用 `asyncio.run(_disconnect_all())`，异常只写日志）。但 native 路径的 `_clients` 恒为空：`_resolve_native` 两个返回点都是 `(tools, [])`（第 452、496 行），注释写的是"clients 现在按调用创建"（第 344-346 行）。所以 `cleanup` 对 native 工具基本是空操作，真正的断开发生在每次调用自己的 `finally` 里。

`agent._cleanup_mcp_clients` 在下次 `get_mcp_tools` 开头调一次（`agent/core.py:1633`），作用是把上一轮 resolver 清掉。没有后台连接池，也没有跨任务的连接复用。

stdio 子进程的收尾是 `terminate` → 等 5 秒 → `kill`（`stdio.py:135-149`）。断开失败只警告（第 151-156 行）。没有健康检查，也没有"断了自动重连"的策略：`connect` 只在 `not connected` 时重连（`client.py:169-170`），而 native 工具每次都是新对象，永远走冷启动。

这套设计换来的是并发安全和状态干净，付的是每次调用的握手成本。要压这个成本，只能靠 `cache_tools_list` 省发现，或者自己在工具层做缓存——框架没有提供连接复用。

## 11. 事件与可观测

MCP 有自己的一组事件，接得上就不用猜。

连接侧：`MCPConnectionStartedEvent` / `MCPConnectionCompletedEvent` / `MCPConnectionFailedEvent`，带 `server_name`、`server_url`、`transport_type`、`is_reconnect`、`error_type`、`status_code`（`client.py:177-186`、`216-227`、`338-362`）。`error_type` 的取值是 `import_error`、`timeout`、`cancelled`、`network`、`authentication`、`http_error`（`exceptions.py:118-130`，加前三个字面量）。

执行侧：`MCPToolExecutionStartedEvent` / `CompletedEvent` / `FailedEvent`，带工具名、清洗后的参数、耗时（`client.py:498-566`）。失败事件的 `error_type` 由 `tool_execution_error_type` 分类：`timeout`、`authentication`、`validation`、`http_error`、`server_error`（`exceptions.py:133-159`）。

平台侧：`MCPConfigFetchFailedEvent`，`error_type` 是 `not_connected` 或 `connection_failed`（`tool_resolver.py:156-182`）。

注意 `server_name` 在事件里和在工具名前缀里不是同一个字符串。事件里用 `_get_server_info`：stdio 是 `command + 空格 + args`，HTTP/SSE 是 URL 的 hostname（`client.py:130-153`、`66-67`）。工具名里是另一套清洗过的版本。对齐日志和工具名时别直接比。

## 12. 这次没在源码里确认的

- `to_mcp_server_parameters`、`create_parameters`：查过整个 `lib/crewai/src` 的 `rg`，没有这两个名字。参数拼装在 `_create_transport` 里直接做，没有中间转换函数。
- `prompt_filter`、`resource_filter`、`transport` 字段：`mcp/config.py` 全文和 `mcp/` 全目录搜索都没有。prompt 和 resource 在 `MCPClient` 上有读取方法，但没接进 agent 的工具表。
- `crew_agent_executor.py`、`crew_agent_executor_adapter`：目录里不存在，只有 `agents/agent_executor.py` 一个执行器。
- 工具名未清洗时会不会在查表处落空：只读到 `parse_tools` 和 `to_structured_tool` 保留原串，没把所有按名查表的点读完。
- `MCPServerSSE` 的实际连接行为：`transports/sse.py` 只确认存在，没逐行读。
- 项目 JSON 里 `mcps` 字典（含 `transport` 键）怎么变成配置对象：`project/json_loader.py:1188` 那段没读。
- `_env_filter_hook` 谁会去设（企业策略那条）：`stdio.py:13-20` 只看到钩子本身，没读设置方。

## 13. 60 秒口述

MCP 工具就是普通 `BaseTool`。`agent.mcps` 写配置对象、`https://` 地址或平台 slug，任务前解析一次：临时连接发现清单，断开，再包 `MCPNativeTool`，名字是服务器名加工具名。调用时每次新建连接，代价是一次调用一次握手。

失败分两段。发现阶段连不上直接抛，任务在模型输出前失败，多服务器首台坏就全挂。调用阶段才降级：超时重试三次变普通工具错误，`isError` 变 `ToolFailure`，默认只警告。`https://` 字符串那条相反，异常全吞成字符串。
