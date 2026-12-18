# 07 MCP 客户端

这一篇只问一件事：**`agent.mcps` 里写的东西，是怎么变成模型能调的工具的，以及这中间哪些是客户端自己说了算、哪些不是。**

三条结论先放：

1. **传输有四种枚举值，但配置类只有三个。** `TransportType` 有 `stdio` / `http` / `streamable-http` / `sse`；配置侧是 `MCPServerStdio` / `MCPServerHTTP` / `MCPServerSSE` 三个 Pydantic 模型的联合。选哪条传输由**实例类型**决定，没有统一的 `transport` 字段。`MCPServerHTTP.streamable` 默认 `True`，所以默认走 Streamable HTTP。
2. **工具过滤是客户端筛，不是协议级权限。** 过滤发生在 `list_tools()` 返回之后，服务器完全不知道。模型看不到那个工具，但服务器照样导出它、别人照样能调它。
3. **没有「Host 管理多个长连接 Client」这回事。** 最接近 Host 的 `MCPToolResolver` 确实有 `clients` 列表和 `cleanup()`，但原生路径的两个返回点都给空列表 —— 连接是「发现时连一次、每次调用再连一次」。

本篇所有引用来自 GitHub main 分支；标「旧稿行号，本次未复核」的是从 `03-MCP.md` 搬来、这次没重新对的行号。

## 问题 / 一句话答案 / 落点

| 问题 | 一句话答案 | 落点 |
| --- | --- | --- |
| 支持哪些传输 | 枚举四种：`stdio` / `http` / `streamable-http` / `sse` | `mcp/transports/base.py` |
| 怎么选传输 | 靠配置对象的实例类型，三个 `isinstance` 分支；没有 `transport` 字段 | `mcp/config.py`、`mcp/tool_resolver.py` 的 `_create_transport` |
| `MCPServerHTTP.streamable` 默认值 | `True` | `mcp/config.py` |
| SSE 还在吗 | 在，`MCPServerSSE` 仍是正式配置类，`SSETransport` 仍被 `_create_transport` 实例化 | `mcp/config.py`、`mcp/tool_resolver.py` |
| 静态过滤怎么写 | `create_static_tool_filter(allowed, blocked)`，`blocked` 优先于 `allowed` | `mcp/filters.py` |
| 动态过滤能拿到什么 | `ToolFilterContext` 的 `agent`、`server_name`，`run_context` 目前写死 `None` | `mcp/filters.py`、`mcp/tool_resolver.py` |
| 过滤是权限控制吗 | 不是。客户端筛，服务器不知道，连接成本也省不掉 | `mcp/tool_resolver.py` 的 `_resolve_native` |
| Host 怎么管多个 Client | 没有长连接注册表；resolver 顺序遍历服务器，每台一个临时发现连接 | `mcp/tool_resolver.py` 的 `resolve` / `_resolve_native` / `cleanup` |
| 装配路径是什么 | `Crew._prepare_tools` → `_add_mcp_tools` → `_inject_mcp_tools` → `agent.get_mcp_tools` | `crew.py`、`agent/core.py` |
| 工具名怎么来 | `f"{server_name}_{tool_name}"`，`server_name` 按传输分叉推导 | `mcp/tool_resolver.py` 的 `_create_transport` / `_extract_server_name` |
| 一台服务器挂了会怎样 | 原生路径整批失败；只有 AMP slug 那条逐台 try/except 后继续 | `mcp/tool_resolver.py` 的 `resolve` / `_resolve_amp` |

## 定位

范围划清楚：

- **讲**：传输类型现状、配置类字段、过滤机制、客户端筛与协议权限的区别、resolver 作为「Host」的实际形态、crew 里的装配路径。
- **不讲**：MCP 工具被调用之后失败怎么分类回灌（`03-工具与失败回灌.md`）；连接/执行阶段的重试与超时细节（旧稿 `03-MCP.md` 9 节，本次未复核）；事件定义（`08-事件总线与可观测.md`）。
- **判定标准**：字段、默认值、分支要能指到源码；「没有的东西」要说明是怎么确认的（读了哪个文件全文）。

和 `03-工具与失败回灌.md` 的分工：这篇到「MCP 把什么东西交出去」为止，那篇从「工具抛异常之后」开始。

## 文件地图

| 文件 | 在本篇里的职责 |
| --- | --- |
| `lib/crewai/src/crewai/mcp/transports/base.py` | `TransportType` 枚举、`BaseTransport` 抽象接口 |
| `lib/crewai/src/crewai/mcp/config.py` | 三个配置模型与 `MCPServerConfig` 联合类型 |
| `lib/crewai/src/crewai/mcp/filters.py` | `ToolFilterContext`、`ToolFilter`、`StaticToolFilter`、两个工厂函数 |
| `lib/crewai/src/crewai/mcp/__init__.py` | 导出面与懒加载 |
| `lib/crewai/src/crewai/mcp/tool_resolver.py` | 三条解析路径、传输构造、过滤应用、AMP slug、清理 |
| `lib/crewai/src/crewai/crew.py` | `_prepare_tools` → `_add_mcp_tools` → `_inject_mcp_tools` → `_merge_tools` |
| `lib/crewai/src/crewai/agent/core.py` | `get_mcp_tools`、`_cleanup_mcp_clients`、`_finalize_task_execution` |
| `lib/crewai/src/crewai/mcp/client.py` | 连接、清单缓存、调用（本次未重读，见「这次没在源码里确认」） |

## 一、传输类型：四个枚举值，三个配置类

### 1.1 枚举

`mcp/transports/base.py`（GitHub main 分支）：

```python
class TransportType(str, Enum):
    STDIO = "stdio"
    HTTP = "http"
    STREAMABLE_HTTP = "streamable-http"
    SSE = "sse"
```

`BaseTransport` 是 ABC，抽象成员是 `transport_type` 属性、`connect()`、`disconnect()`、`__aenter__`、`__aexit__`。读写流通过 `read_stream` / `write_stream` 属性暴露，没连上时 `raise RuntimeError("Transport not connected. Call connect() first.")`；`_set_streams` / `_clear_streams` 是子类用来翻 `_connected` 标志的。

**`http` 和 `streamable-http` 是两个独立的枚举值**，但配置侧只有一个类靠布尔字段区分：

```python
class MCPServerHTTP(BaseModel):
    model_config = ConfigDict(arbitrary_types_allowed=True)
    url: str
    headers: dict[str, str] | None = None
    streamable: bool = Field(
        default=True,
        description="Whether to use streamable HTTP transport (default: True).",
    )
    auth: httpx.Auth | None = Field(default=None, exclude=True, repr=False, ...)
    tool_filter: ToolFilter | None = None
    cache_tools_list: bool = False
```

所以 `MCPServerHTTP(streamable=True)`（默认）走 `streamable-http`，`streamable=False` 走 `http`。**SSE 没有被废弃**：`MCPServerSSE` 仍是正式配置类，`_create_transport` 里仍然 `isinstance(mcp_config, MCPServerSSE)` → `SSETransport(url=..., headers=...)`。

### 1.2 三个配置类的字段对照

| 字段 | Stdio | HTTP | SSE | 说明 |
| --- | --- | --- | --- | --- |
| `command` | 必填 | — | — | 要执行的程序 |
| `args` | 默认 `[]` | — | — | 程序参数 |
| `env` | 默认 `None` | — | — | 传给进程的环境变量 |
| `url` | — | 必填 | 必填 | 服务器地址 |
| `headers` | — | 默认 `None` | 默认 `None` | 鉴权头等 |
| `streamable` | — | 默认 `True` | — | 是否用 Streamable HTTP |
| `auth` | — | 默认 `None` | — | `httpx.Auth`，`exclude=True`、`repr=False`，不进序列化 |
| `tool_filter` | 默认 `None` | 默认 `None` | 默认 `None` | 发现后按工具定义过滤 |
| `cache_tools_list` | 默认 `False` | 默认 `False` | 默认 `False` | 缓存**工具清单** |

`MCPServerConfig` 不是类，是联合类型别名：

```python
MCPServerConfig = MCPServerStdio | MCPServerHTTP | MCPServerSSE
```

**没有 `transport` 字段。** 传输由实例类型决定，`_create_transport` 里就是三个 `isinstance` 分支，第四个分支 `raise ValueError(f"Unsupported MCP server config type: {type(mcp_config)}")`。文档里那种 `{"transport": "stdio", ...}` 的字典在这一层不存在。

**没有 `prompt_filter` / `resource_filter`。** 这次读了 `mcp/config.py` 全文和 `mcp/filters.py` 全文，三个模型都只有 `tool_filter` 一个过滤钩子。

### 1.3 导出面是懒加载的

`mcp/__init__.py`（GitHub main 分支）的模块 docstring 直接写了动机：

> Heavy imports (MCPClient, MCPToolResolver, BaseTransport, TransportType) are lazy-loaded on first access to avoid pulling in the `mcp` SDK (~400ms) when only lightweight config/filter types are needed.

实现是一个 `_LAZY` 字典加模块级 `__getattr__`，第一次访问时 `importlib.import_module` 并写回 `globals()` 缓存。**配置类和过滤器是 eager 导入的**，所以只写配置不连服务器时不会付那 400ms。

## 二、三条解析路径

`MCPToolResolver.resolve(mcps)` 是一个顺序 `for`（GitHub main 分支，`mcp/tool_resolver.py`）：

```python
for mcp_config in mcps:
    if isinstance(mcp_config, str) and mcp_config.startswith("https://"):
        all_tools.extend(self._resolve_external(mcp_config))
    elif isinstance(mcp_config, str):
        amp_refs.append(self._parse_amp_ref(mcp_config))
    else:
        tools, clients = self._resolve_native(mcp_config)
        all_tools.extend(tools)
        self._clients.extend(clients)
```

| | 配置对象 | `https://` 字符串 | 平台 slug |
| --- | --- | --- | --- |
| 进哪个函数 | `_resolve_native` | `_resolve_external` | `_resolve_amp` → `_resolve_native` |
| 能带 headers / auth | 能 | 不能（只有 `{"url": ...}`） | 平台侧鉴权 |
| 支持 `tool_filter` | 支持 | **不支持**（函数签名里没有 filter 参数） | 支持（走 `_resolve_native`） |
| 工具清单缓存 | 受 `cache_tools_list` 控制 | resolver 自己的 `_mcp_schema_cache`，TTL 300 秒 | 同配置对象 |
| 单台失败 | 整批抛出 | `MCPConnectionError` 重抛，其它异常吞成空列表 | 发 `MCPConfigFetchFailedEvent` 后 `continue` |

字符串引用由前缀区分：以 `https://` 开头 → `_resolve_external`；其它字符串 → `_parse_amp_ref`，接受 `"notion"`、`"notion#search"` 和旧写法 `"crewai-amp:notion"`（`removeprefix` 后按 `#` 切）。

`_resolve_external` 有个特殊之处：它**不走 crewAI 自己的 transport**。`_discover_mcp_tools` 直接 `from mcp.client.streamable_http import streamablehttp_client` + `ClientSession`，绕开 `HTTPTransport`。而且只有这条路径的重试用上了 `MCP_MAX_RETRIES`（`_retry_mcp_discovery`，3 次，`2 ** attempt` 退避）。

## 三、工具名怎么推出来

`_create_transport` 同时返回 `(transport, server_name)`，名字规则按传输分叉（GitHub main 分支）：

- **Stdio**：`f"{command}_{'_'.join(args)}"`，再过 `_ensure_letter_prefix`。`python` + `["mcp_server.py"]` → `python_mcp_server.py`。
- **HTTP / SSE**：`_extract_server_name(url)` —— 取 `netloc` 去掉 `user:pass@`（注释：「Drop "user:pass@" so URL credentials stay out of tool names」）、点换下划线，`path` 斜杠换下划线并 strip，两段拼起来；再过 `_ensure_letter_prefix`。`https://mcp.example.com/api` → `mcp_example_com_api`。
- **AMP slug**：`server_name` 仍然从 URL 推，slug 只作为 `server_reference` 挂在工具上。`_resolve_native` 的 docstring 明说「the tool name is derived from the URL and cannot be traced back to it」。按 `#tool` 选具体工具时用 `t.name.endswith(f"_{sanitized}")`。

`_ensure_letter_prefix` 的理由写在 docstring 里：

> Provider function names must start with a letter, so a server name such as an IP address would make every tool from that server invalid.

所以 `http://127.0.0.1:8000/mcp` 的服务器名会变成 `mcp_127_0_0_1_8000_mcp`。**只有这一种情况会多出 `mcp_` 前缀。**

工具全名是 `f"{server_name}_{tool_name}"`（旧稿 `03-MCP.md` 记录在 `mcp_native_tool.py:48`，本次未复核）。同一个工具经 stdio 和 HTTP 接进来，名字形态不一样，写正则匹配时别假设统一。

## 四、工具过滤：三种写法

### 4.1 类型与上下文

`mcp/filters.py`（GitHub main 分支）：

```python
class ToolFilterContext(BaseModel):
    agent: Any = Field(..., description="The agent requesting tools.")
    server_name: str = Field(..., description="Name of the MCP server.")
    run_context: dict[str, Any] | None = Field(
        default=None,
        description="Optional run context for additional filtering logic.",
    )

ToolFilter = (
    Callable[[ToolFilterContext, dict[str, Any]], bool]
    | Callable[[dict[str, Any]], bool]
)
```

`ToolFilter` 是个二选一的可调用类型：一个吃 `(context, tool)`，一个只吃 `(tool)`。

### 4.2 静态过滤

```python
class StaticToolFilter:
    def __init__(self, allowed_tool_names=None, blocked_tool_names=None) -> None:
        self.allowed_tool_names = set(allowed_tool_names or [])
        self.blocked_tool_names = set(blocked_tool_names or [])

    def __call__(self, tool: dict[str, Any]) -> bool:
        tool_name = tool.get("name", "")
        # Blocked tools take precedence over allowed tools
        if self.blocked_tool_names and tool_name in self.blocked_tool_names:
            return False
        if self.allowed_tool_names:
            return tool_name in self.allowed_tool_names
        return True
```

三条语义：

- `allowed` 为 `None`（空集合）时**全放行**，只看 `blocked`。
- `allowed` 非空时是白名单。
- `blocked` 命中直接拒，**优先于 `allowed`**。

`create_static_tool_filter(allowed, blocked)` 就是返回这个实例（签名是单参 `(tool)`）。

### 4.3 动态过滤

`create_dynamic_tool_filter(filter_func)` 是个**透传**，直接 `return filter_func`，docstring 说它 wraps 一个能拿到 context 的函数。真正决定怎么调的是 `_resolve_native` 里的这段：

```python
if mcp_config.tool_filter:
    filtered_tools = []
    for tool in tools_list:
        if callable(mcp_config.tool_filter):
            try:
                from crewai.mcp.filters import ToolFilterContext
                context = ToolFilterContext(
                    agent=self._agent,
                    server_name=server_name,
                    run_context=None,
                )
                if mcp_config.tool_filter(context, tool):
                    filtered_tools.append(tool)
            except (TypeError, AttributeError):
                if mcp_config.tool_filter(tool):
                    filtered_tools.append(tool)
        else:
            filtered_tools.append(tool)
    tools_list = filtered_tools
```

两个要点：

- **先按两参试，抛 `TypeError` / `AttributeError` 再按一参试。** 这是靠异常做重载，副作用是过滤器内部自己抛 `TypeError` 会被误当成「签名不对」，然后被按单参再调一次 —— 如果它本来就吃两参，第二次调用会再抛一次，那次没人接。
- **`run_context` 写死 `None`。** 字段存在，但源码里没有任何地方给它传值。所以动态过滤实际能用的只有 `agent` 和 `server_name`。

### 4.4 过滤发生在发现之后

`tools_list` 是 `await discovery_client.list_tools()` 的返回值。过滤在连接已经建立、清单已经拉回来之后才跑。

这意味着：

- **被滤掉的工具，服务器照样被连过一次，清单照样拉过。** 过滤省的是模型看到的函数数量，不是连接成本。
- **过滤是客户端行为，服务器不知道。** 服务器的 `tools/list` 照样导出全部工具，任何别的客户端都能看到并调用它们。
- **它不是权限控制。** 真正的权限要在服务器侧做（服务器决定某个 token 能看到哪些工具），或者在 HTTP 层做（`headers` / `auth`）。`tool_filter` 只是「这一个 agent 的函数表里不放它」。

`https://` 字符串那条路不支持过滤 —— `_resolve_external` 的签名里没有 filter 参数，它只处理 `#tool` 后缀。AMP 那条走 `_resolve_native`，所以支持。

## 五、Host 怎么管多个 Client

这一节回答的是「有没有一个 Host 对象持有若干个长连接 Client」。结论是：**有 API，没有实际内容。**

`MCPToolResolver` 名义上是那个 Host（GitHub main 分支，`mcp/tool_resolver.py`）：

```python
def __init__(self, agent: Any, logger: Logger) -> None:
    self._agent = agent
    self._logger = logger
    self._clients: list[Any] = []

@property
def clients(self) -> list[Any]:
    return list(self._clients)

def cleanup(self) -> None:
    if not self._clients:
        return
    async def _disconnect_all() -> None:
        for client in self._clients:
            if client and hasattr(client, "connected") and client.connected:
                await client.disconnect()
    try:
        asyncio.run(_disconnect_all())
    except Exception as e:
        self._logger.log("error", f"Error during MCP client cleanup: {e}")
    finally:
        self._clients.clear()
```

`resolve` 也确实把 `_resolve_native` / `_resolve_amp` 返回的 clients 累加进 `self._clients`。**但是** `_resolve_native` 的 docstring 写得很清楚：

> Returns ``(tools, clients)`` where *clients* is always empty for native tools (clients are now created on-demand per invocation). A ``client_factory`` closure is passed to each ``MCPNativeTool`` so every call -- even concurrent calls to the *same* tool -- gets its own ``MCPClient`` + transport with no shared mutable state.

两个返回点都是 `(tools, [])`。所以：

- **`_clients` 在原生路径下恒为空，`cleanup()` 对原生工具是空操作。**
- **每个工具拿到一个 `client_factory` 闭包**：

```python
def _client_factory() -> MCPClient:
    transport, _ = self._create_transport(mcp_config)
    return MCPClient(transport=transport, cache_tools_list=mcp_config.cache_tools_list)
```

每次调用工具都新建 transport + client，调用完自己在 `finally` 里断。

- **多台服务器之间是顺序的，没有并发。** `resolve` 是个普通 `for`，一台一台解析。第一台抛了就出循环，后面几台的清单都拿不到。

设计取舍：`client_factory` 换来了「并发调同一个工具也不会撞 anyio 的 cancel scope」，代价是「一次调用一次握手」。框架没有连接池、没有 keep-alive、没有跨任务的连接复用。

清理的触发点（GitHub main 分支，`agent/core.py`）：

```python
def get_mcp_tools(self, mcps: list[str | MCPServerConfig]) -> list[BaseTool]:
    self._cleanup_mcp_clients()
    from crewai.mcp.tool_resolver import MCPToolResolver
    self._mcp_resolver = MCPToolResolver(agent=self, logger=self._logger)
    return self._mcp_resolver.resolve(mcps)

def _cleanup_mcp_clients(self) -> None:
    if self._mcp_resolver is not None:
        self._mcp_resolver.cleanup()
        self._mcp_resolver = None
```

另外 `_finalize_task_execution` 结尾也调一次 `_cleanup_mcp_clients()`。**同一个 agent 在一个 crew 里跑三个任务，就是三次发现、三次握手。**

## 六、装配路径：从 `agent.mcps` 到执行器

### 6.1 crew 路径

`Crew._prepare_tools`（GitHub main 分支，`crew.py`）在加完委派、代码执行、多模态、平台工具之后：

```python
if agent and (hasattr(agent, "mcps") and getattr(agent, "mcps", None)):
    tools = self._add_mcp_tools(task, tools)
```

往下：

```python
def _add_mcp_tools(self, task: Task, tools: list[BaseTool]) -> list[BaseTool]:
    if task.agent:
        tools = self._inject_mcp_tools(tools, task.agent)
    return tools or []

def _inject_mcp_tools(self, tools, task_agent) -> list[BaseTool]:
    mcps = getattr(task_agent, "mcps", None) or []
    if hasattr(task_agent, "get_mcp_tools") and mcps:
        mcp_tools = task_agent.get_mcp_tools(mcps=mcps)
        return self._merge_tools(tools, mcp_tools)
    return tools
```

三个观察：

- **`_add_mcp_tools` 只看 `task.agent`，不看 manager。** 层级流程里 manager agent 的 MCP 工具走不到这条路。
- **两个 `hasattr` / `getattr` 守卫**，所以任何没有 `mcps` 字段的 agent 实现都能安全跳过。
- **`_merge_tools` 是「新覆盖旧」**：

```python
new_tool_map = {sanitize_tool_name(tool.name): tool for tool in new_tools}
tools = [tool for tool in existing_tools if sanitize_tool_name(tool.name) not in new_tool_map]
tools.extend(new_tools)
```

键是清洗后的名字，所以 `My Tool` 和 `my_tool` 视为同一个。MCP 工具和 agent 自带工具重名时，**MCP 那个赢**。

### 6.2 `Agent.kickoff` 路径

`agent/core.py`（GitHub main 分支）里单独有一处：

```python
mcp_tools = self.get_mcp_tools(self.mcps) if self.mcps else []
```

它把 MCP 工具**留在局部变量里**，不写回 `self.tools`。crew 路径则是每任务重新解析一次。

### 6.3 执行器不碰 MCP

`create_agent_executor` 只接收外面传进来的 `tools`（`agent/core.py` 的 `create_agent_executor(tools=None, task=None)`），它自己不去连任何 MCP 服务器。MCP 工具是在更早的 `_prepare_tools` 或 `Agent.kickoff` 里加进列表的。**谁先谁后搞反，会以为执行器自己去连服务器。**

### 6.4 一步装配的完整链路

| 阶段 | 发生什么 | 落点 |
| --- | --- | --- |
| 声明 | `Agent.mcps` 收字符串或配置对象 | `agent/core.py` 的 `mcps` 字段 |
| 触发 | `_prepare_tools` 看到 `agent.mcps` 非空 | `crew.py` |
| 收口 | `_add_mcp_tools` → `_inject_mcp_tools` → `agent.get_mcp_tools` | `crew.py`、`agent/core.py` |
| 清旧 | 先 `_cleanup_mcp_clients()` 断上一轮 | `agent/core.py` |
| 建 resolver | `MCPToolResolver(agent=self, logger=self._logger)` | `agent/core.py` |
| 分派 | 按字符串前缀 / 实例类型选三条路之一 | `mcp/tool_resolver.py` 的 `resolve` |
| 建传输 | `_create_transport` 造 transport，同时算出 `server_name` | `mcp/tool_resolver.py` |
| 发现 | 临时连一次：`connect` → `list_tools` → `disconnect` + `sleep(0.1)` | `mcp/tool_resolver.py` 的 `_setup_client_and_list_tools` |
| 过滤 | 有 `tool_filter` 就逐条判，两参优先 | `mcp/tool_resolver.py` |
| 空清单 | 警告 + 返回空列表，agent 正常跑 | `mcp/tool_resolver.py` |
| 包工具 | 每个工具定义造 `MCPNativeTool`，带 `client_factory` 闭包；`inputSchema` 转 Pydantic 失败就 `None` 加警告 | `mcp/tool_resolver.py` 的 `_json_schema_to_pydantic` |
| 合并 | 与已有工具按清洗后的名字合并，新覆盖旧 | `crew.py` 的 `_merge_tools` |
| 调用 | 每次新建 `MCPClient` + transport | `client_factory` 闭包 |

发现阶段跑异步的方式值得记一笔：`_resolve_native` 是同步函数，先探测当前线程有没有 running loop —— 有就 `contextvars.copy_context()` 加 `ThreadPoolExecutor` 把协程丢进工人线程跑，没有就直接 `asyncio.run`。两条分支的异常最后都归到 `raise_connection_failure`。

## 七、AMP slug 那条路的两个细节

`_resolve_amp`（GitHub main 分支）：

```python
unique_slugs = list(dict.fromkeys(slug for slug, _ in amp_refs))
amp_configs_map = self._fetch_amp_mcp_configs(unique_slugs)
...
for slug in unique_slugs:
    config_dict = amp_configs_map.get(slug)
    if not config_dict:
        crewai_event_bus.emit(self, MCPConfigFetchFailedEvent(slug=slug, error=..., error_type="not_connected"))
        continue
    mcp_server_config = self._build_mcp_config_from_dict(config_dict)
    try:
        tools, clients = self._resolve_native(mcp_server_config, server_reference=slug)
        resolved_cache[slug] = (tools, clients)
        all_clients.extend(clients)
    except Exception as e:
        crewai_event_bus.emit(self, MCPConfigFetchFailedEvent(slug=slug, error=str(e), error_type="connection_failed"))
```

- **同一个 slug 只解析一次**（`dict.fromkeys` 去重 + `resolved_cache`），再按每个 ref 的 `#tool` 后缀从缓存里挑。这是三条路里唯一「一台坏了还能继续」的。
- **`_build_mcp_config_from_dict` 只认两种类型**：`config_dict.get("type", "http") == "sse"` → `MCPServerSSE`，否则一律 `MCPServerHTTP`，并且 `streamable=config_dict.get("streamable", True)` —— 平台侧不下发时同样默认 True。
- **平台配置拉取失败返回 `{}`**，不是抛：`_fetch_amp_mcp_configs` 里 `httpx.HTTPError` 和其它异常都只 `logger.log("debug", ...)` 然后 `return {}`。于是每个 slug 都会各发一条 `error_type="not_connected"` 的事件。

## 坑与不变量

### 不变量

1. **传输由实例类型决定，没有 `transport` 字段。** 写配置时不要指望 `{"transport": "stdio"}` 这种字典在这一层生效。
2. **`MCPServerHTTP.streamable` 默认 `True`。** 平台侧配置不下发时也是 True。
3. **`tool_filter` 在发现之后跑。** 它只影响模型看到的函数表，不影响连接，也不影响服务器导出什么。
4. **原生路径的 `_clients` 恒为空。** `cleanup()` 对原生工具是空操作，真正的断开在每次调用自己的 `finally` 里。
5. **`_merge_tools` 新覆盖旧。** 清洗后的名字相同就算冲突，MCP 工具赢。

### 坑

- **坑一：`run_context` 永远是 `None`。** `ToolFilterContext` 有这个字段，但 `tool_resolver.py` 里构造时写死 `None`，源码里没有第二个构造点。想按运行期上下文过滤，目前没有入口。
- **坑二：过滤器内部抛 `TypeError` 会被当成签名不对。** 然后按单参重调一次，那次没人接。
- **坑三：多台服务器是顺序解析，第一台挂了就全挂。** 只有 AMP slug 那条有逐台 try/except。
- **坑四：`https://` 字符串不支持 `tool_filter`，也不支持 headers / auth。** 只能靠 `#tool` 后缀挑单个工具。
- **坑五：`https://` 字符串绕过 crewAI 自己的 transport。** `_discover_mcp_tools` 直接用 mcp SDK 的 `streamablehttp_client`，所以 `HTTPTransport` 的行为（鉴权、`streamable` 开关）在它身上不生效。
- **坑六：`_add_mcp_tools` 只看 `task.agent`。** 层级流程里 manager agent 的 `mcps` 不会被解析。
- **坑七：过滤全滤掉不等于失败。** 拿到空清单只打一条 warning，agent 照常跑，只是没这些工具。排查「工具为什么不见了」时先看过滤。
- **坑八：`inputSchema` 转不出 Pydantic 模型时 `args_schema=None`。** 工具能调，但参数不校验、不描述（`_json_schema_to_pydantic` 的 warning 文案写明了）。
- **坑九：`auth` 会把工具标成永不缓存。** `_resolve_native` 里 `if getattr(mcp_config, "auth", None) is not None: native_tool.cache_function = _never_cache_function`，注释理由是「A signed result belongs to its caller, like a signed tool list」。
- **坑十：`env` 之外的环境变量不会被替换。** 旧稿 `03-MCP.md` 记录 `env` 是追加到 SDK 默认环境之上，不是替换（`transports/stdio.py` 的行号，本次未复核）。

## 这次没在源码里确认

- **`mcp/client.py` 的全部细节。** 这次没重读。连接超时、`list_tools` 的清单缓存键、`_retry_operation` 的叠层超时、`_clean_tool_arguments` 的参数清洗、`content.py` 的结果拍平、`MCPNativeTool._run` 的行为 —— 都沿用旧稿 `03-MCP.md`，行号未复核。
- **`mcp/transports/stdio.py` / `http.py` / `sse.py` 的实现。** 只在 `tool_resolver.py` 里看到它们的构造参数，没逐行读。`SSETransport` 的实际连接行为（旧稿也标了未确认）仍然未确认。
- **`MCPToolWrapper`（`https://` 那条路的工具类）。** 旧稿记录它把所有异常吞成字符串、且用丢掉 `isError` 的 `call_tool`。本次没读。
- **`mcp/exceptions.py`。** `raise_connection_failure`、`error_for_status`、`find_http_status` 只在 import 里看到，没读实现。
- **`Agent.mcps` 的字段校验。** 旧稿记录在 `agents/agent_builder/base_agent.py:562-595`（字符串必须是 `https://` 或匹配 slug 正则）。本次没读 `base_agent.py`。
- **项目 JSON 里 `mcps` 字典怎么变成配置对象。** 旧稿指向 `project/json_loader.py:1188`，本次没读。
- **`_env_filter_hook` 谁会设。** 旧稿 `03-MCP.md` 提到 `transports/stdio.py:13-20` 有这个钩子但没找到设置方，本次仍未确认。
- **prompt / resource 侧能力。** 旧稿确认 `MCPClient` 有 `list_prompts` / `get_prompt`，但没有代码把 prompt 装进 agent 的工具表。这次读的 `config.py`、`filters.py`、`tool_resolver.py` 都没有相关字段或调用，与旧稿一致。
- **并发调同一台服务器的工具时的真实行为。** 源码的设计意图是「每次调用独立连接，所以安全」，但没有跑过。

## 自检问题

<details><summary>1. `TransportType` 有四个值，为什么配置类只有三个？</summary>

因为 `http` 和 `streamable-http` 由 `MCPServerHTTP.streamable` 这个布尔字段区分，共用一个配置类。`TransportType` 是传输层自己的枚举（`mcp/transports/base.py`），配置层是三个 Pydantic 模型的联合（`mcp/config.py`）。`sse` 有独立的 `MCPServerSSE` 类。

</details>

<details><summary>2. `MCPServerHTTP(streamable=False)` 走的是哪条传输？</summary>

`http`。`_create_transport` 里 HTTP 分支把 `streamable=mcp_config.streamable` 传给 `HTTPTransport`，由它决定。默认 `True` 时是 `streamable-http`。

</details>

<details><summary>3. SSE 被废弃了吗？</summary>

从源码看没有。`MCPServerSSE` 仍是 `mcp/config.py` 里的正式类，仍在 `MCPServerConfig` 联合里，`_create_transport` 仍会为它实例化 `SSETransport`。`_build_mcp_config_from_dict` 也仍然处理平台下发的 `type == "sse"`。

</details>

<details><summary>4. 静态过滤器同时给了 `allowed=["read_file"]` 和 `blocked=["read_file"]`，结果是什么？</summary>

被拒。`StaticToolFilter.__call__` 先查 `blocked`，命中直接 `return False`，注释写明「Blocked tools take precedence over allowed tools」。只有没被 block 时才看 `allowed` 白名单。

</details>

<details><summary>5. 动态过滤器能拿到运行期上下文吗？</summary>

拿不到。`ToolFilterContext` 有 `run_context` 字段，但 `_resolve_native` 里构造时写死 `run_context=None`，源码里没有第二个构造点。实际能用的只有 `agent` 和 `server_name`。

</details>

<details><summary>6. `tool_filter` 能当权限控制用吗？</summary>

不能。它是客户端筛：过滤在 `list_tools()` 返回之后跑，服务器不知道被筛掉了什么，`tools/list` 照样导出全部工具，别的客户端照样能调。它也省不掉连接成本 —— 服务器照样被连过一次、清单照样拉过。真正的权限要在服务器侧或 HTTP 层（`headers` / `auth`）做。

</details>

<details><summary>7. resolver 是怎么「管理多个 Client」的？</summary>

名义上 `MCPToolResolver` 有 `_clients` 列表、`clients` 属性和 `cleanup()`（会遍历断连），`resolve` 也确实累加返回的 clients。但 `_resolve_native` 的两个返回点都是 `(tools, [])`，docstring 明说 clients 现在按调用创建。所以原生路径下 `_clients` 恒空、`cleanup()` 是空操作。每个工具拿一个 `client_factory` 闭包，调用时新建 transport + client。

</details>

<details><summary>8. 一个 agent 在一个 crew 里跑三个任务，MCP 服务器被连几次？</summary>

至少 6 次握手：三个任务各解析一次（每次解析一条临时发现连接），加上每次实际调用工具再各连一次。crew 路径每任务重新调 `_prepare_tools` → `_add_mcp_tools` → `get_mcp_tools`，而 `get_mcp_tools` 开头会先 `_cleanup_mcp_clients()` 清掉上一轮的 resolver。没有跨任务的连接复用。

</details>

<details><summary>9. MCP 工具和 agent 自带工具重名会怎样？</summary>

MCP 那个覆盖 agent 自带的。`_merge_tools` 用 `sanitize_tool_name(tool.name)` 做键，把 `existing_tools` 里同名的剔掉，再把 `new_tools`（MCP 工具）整体追加。清洗把 `My Tool` 和 `my_tool` 视为同一个名字。

</details>

<details><summary>10. 执行器会去连 MCP 服务器吗？</summary>

不会。`create_agent_executor(tools=None, task=None)` 只接收外面传进来的工具列表。MCP 工具在更早的 `Crew._prepare_tools` 或 `Agent.kickoff` 里加进列表。

</details>

<details><summary>11. `https://` 字符串引用和配置对象有什么能力差？</summary>

三处：不能带 `headers` / `auth`（`server_params` 只有 `{"url": ...}`）；不支持 `tool_filter`（`_resolve_external` 签名里没有 filter 参数，只能用 `#tool` 后缀挑单个工具）；工具清单缓存走 resolver 自己的 `_mcp_schema_cache`（键就是 URL，TTL 300 秒），不受 `cache_tools_list` 控制。另外它绕过 crewAI 的 `HTTPTransport`，直接用 mcp SDK 的 `streamablehttp_client`。

</details>

<details><summary>12. 多台 MCP 服务器里有一台连不上，会怎样？</summary>

看走哪条路。配置对象和 `https://` 字符串：`resolve` 是顺序 `for`，第一台抛了就出循环，后面几台不解析，整批失败。AMP slug：`_resolve_amp` 逐台 try/except，失败发 `MCPConfigFetchFailedEvent`（`error_type` 是 `not_connected` 或 `connection_failed`）后 `continue`，其余照常。

</details>

## 60 秒口述

MCP 客户端这块，传输枚举有四个（stdio / http / streamable-http / sse），配置类只有三个，传输由实例类型决定，没有 `transport` 字段。`MCPServerHTTP.streamable` 默认 True，SSE 仍是正式配置类。

`agent.mcps` 在任务前被 `Crew._prepare_tools` 看到，走 `_add_mcp_tools` → `_inject_mcp_tools` → `agent.get_mcp_tools`，解析成一组普通 `BaseTool` 塞进工具列表，模型看不到 MCP 这个概念。解析是同步、串行、一次性的：先建一条临时连接做发现，拿到清单就断开，再给每个工具包一个 `client_factory` 闭包，真正调用时每次新建连接。

过滤有静态和动态两种。静态是名字白名单加黑名单，黑名单优先。动态能拿到 agent 和服务器名，`run_context` 目前写死 None。过滤发生在发现之后，是客户端筛，不是协议级权限：服务器照样被连过、照样导出那个工具。

Host 那块没有长连接注册表。`MCPToolResolver` 有 `clients` 列表和 `cleanup()`，但原生路径返回空列表，所以 cleanup 是空操作。多台服务器顺序解析，第一台挂了就全挂，只有平台 slug 那条会发事件后跳过继续。
