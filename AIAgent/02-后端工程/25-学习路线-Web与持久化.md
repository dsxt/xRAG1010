# 学习路线：Web、异步与持久化

> 口径：2026-12-16。从原长课程迁出，顺序见 `04-Agent架构/学习路线/00-路线地图.md`。这是课程练习，不是生产口径。生产步骤以 `04-Agent架构/01-请求全流程.md` 和 `16-口径总表.md` 为准。
> 版本号以 `02-后端工程/13-版本基线与依据.md` 为准，正文里的版本只是当时写卡片时的示例。Web 练习用 FastAPI，不用 Sanic。

机制若与 `17-数据库内核与SQL优化.md` 重复，以那篇为准。

# 阶段 2：并发、异步、Web API 与持久化

## 核心目标

吃透进程、线程、协程和 I/O 模型，能够开发异步 API、爬虫、WebSocket 服务及可靠的数据访问层。

## 阶段 2 核心原子概念卡（十段式系统扩展）

> 本节是阶段 2 的核心讲义，默认版本为 **CPython（版本见 02-后端工程/13-版本基线与依据.md）**。下方各 任务 保留为学习顺序、扩展阅读和项目清单；与本节重合时以概念卡的边界、异常语义和验收标准为准。相关协议或同一生命周期内的小概念合并讲解，但每个列出的概念都必须能单独口述。

### 核心原子概念卡 2-A：进程、线程、协程、CPU/I/O、GIL 与并发风险

1. **定义**：进程是拥有独立虚拟地址空间和 OS 资源的执行实例；线程是进程内由 OS 调度、共享堆和文件描述符的执行流；协程是由运行时在显式挂起点协作调度的轻量任务。并发指任务时间段重叠，并行指同一时刻真正执行多个任务。CPU 密集任务主要消耗计算周期，I/O 密集任务主要等待网络、磁盘或数据库。CPython 的 GIL 保证同一解释器进程通常只有一个线程执行 Python 字节码，它不是业务锁，也不保证复合操作原子。竞态是结果依赖不可控时序；死锁是多个执行者循环等待资源；饥饿是任务长期得不到资源。
2. **作用与 Agent 场景**：API 网关的模型、数据库和工具调用多为 I/O 密集，优先协程；PDF 解析、重排和本地推理可能是 CPU 密集，优先进程或释放 GIL 的原生库；遗留同步 SDK 可在线程中隔离。错误选型会让 Agent 延迟放大、事件循环停顿或状态被并发覆盖。
3. **原理**：进程靠 IPC 传递序列化数据，隔离强但切换和复制成本高；线程由内核抢占，阻塞 I/O 时 CPython 会释放 GIL；协程在 `await` 处把控制权交还事件循环，若没有挂起点就会独占循环。`x += 1` 可分为读、计算、写，多线程/多进程共享状态时仍可能丢更新。死锁的必要条件是互斥、持有并等待、不可抢占和循环等待，破坏任一条件可预防。
4. **适用 / 不适用**：协程适合大量可异步 I/O，不适合直接执行长 CPU 计算或阻塞 SDK；线程适合同一进程中的阻塞 I/O，不适合指望纯 Python CPU 代码随核数线性加速；进程适合可切分 CPU 任务，不适合传输巨大、不可序列化对象或依赖进程内连接池。不要用 GIL 作为“共享 dict 一定安全”的依据。
5. **最小代码、异常路径与生产改造**（Python（版本见 02-后端工程/13-版本基线与依据.md）；依赖：标准库；可运行）：

```python
import asyncio
from concurrent.futures import ProcessPoolExecutor

def cpu_work(n: int) -> int:
    if n < 0:
        raise ValueError("n must be non-negative")
    return sum(i * i for i in range(n))

async def io_work(delay: float) -> str:
    async with asyncio.timeout(1):
        await asyncio.sleep(delay)
    return "ok"

async def main() -> None:
    loop = asyncio.get_running_loop()
    with ProcessPoolExecutor(max_workers=2) as pool:
        cpu = loop.run_in_executor(pool, cpu_work, 100_000)
        print(await asyncio.gather(cpu, io_work(0.01)))

asyncio.run(main())
```

异常路径可把 `delay` 改为 `2` 验证 `TimeoutError`，把 `n` 改为负数验证子进程异常传播。生产中限制进程数和输入大小，设置总 deadline、取消策略、指标与熔断；数据库连接和 HTTP Client 必须在子进程启动后创建，不能跨 fork 复用。
6. **优缺点**：进程隔离和 CPU 并行好，但启动、内存和 IPC 成本高；线程兼容同步生态、共享数据方便，但竞态和死锁风险高；协程单连接成本低、结构化取消清晰，但要求全链路非阻塞且 CPU 任务需外移。
7. **易错与排查**：先按输入与任务类型确认 CPU/I/O；再看任务是否真的并发、是否共享状态；查线程栈、事件循环延迟和进程 CPU；再查外部依赖等待；最后做单任务与固定并发最小复现。CPU 100% 且循环延迟高通常是阻塞计算；CPU 低但请求堆积通常是 I/O、连接池或背压问题。
8. **踩坑总结**：把“async”当作自动并行，随后在协程中解析大 PDF，所有流式请求一起卡住。规则：压测时持续测 event-loop lag；单次连续 CPU 占用超过预算就放入进程池/专用 Worker。
9. **面试题与答案要点**：**GIL 是否意味着线程无用，如何为 Agent 选并发模型？** 要点：GIL 限制同进程纯 Python 字节码并行，不限制阻塞 I/O 并发，也可能被原生扩展释放；按 CPU/I/O、隔离、共享状态和取消成本取舍；Agent 网关用协程，阻塞 SDK 用有界线程池，CPU 重排用进程/独立服务。
10. **练习与验收**：实现串行、线程、进程、协程四版基准；正常路径记录吞吐/P95/CPU，异常路径制造竞态、超时和一个双锁死锁；用固定锁顺序或超时修复；能解释结果而不是只比较“谁最快”。

### 核心原子概念卡 2-B：Lock、RLock、Semaphore、Event 与 Condition

1. **定义**：`Lock` 提供互斥临界区且不可由同一线程重复获取；`RLock` 记录拥有者和递归次数，允许同线程重入；`Semaphore(n)` 用计数许可限制同时进入者；`Event` 是广播式布尔信号；`Condition` 是“锁 + 条件等待队列”，允许等待谓词成立。它们解决的不是同一问题：互斥保护状态，信号量保护容量，事件通知状态已发生，条件变量等待状态满足。
2. **作用与 Agent 场景**：Lock 保护会话内存索引；RLock 兼容可能嵌套调用的同步组件；Semaphore 限制模型或工具并发；Event 通知 Worker 停机；Condition 协调有界缓冲区或批处理器。它们位于工具调用、状态和输出协调层。
3. **原理**：等待线程被 OS 挂起或唤醒；锁只保证进入临界区的互斥，不自动保证业务事务一致。`Condition.wait()` 会原子释放关联锁并睡眠，醒来后重新持锁；唤醒可能是伪唤醒，所以必须在循环中重查谓词。Semaphore 忘记释放会永久减少容量。
4. **适用 / 不适用**：共享可变内存确实无法消除时使用 Lock；仅计数容量用 Semaphore；一次性停机通知用 Event；“队列非空/未满”用 Condition。不要用 RLock 掩盖不清晰的递归设计，不要持锁进行 LLM/网络调用，不要把线程锁用于多进程或分布式互斥。
5. **最小代码、异常路径与生产改造**（Python（版本见 02-后端工程/13-版本基线与依据.md）；依赖：标准库；可运行）：

```python
import threading
import time

slots = threading.Semaphore(2)
stopping = threading.Event()
state_lock = threading.RLock()
completed: list[int] = []

def tool_call(item: int) -> None:
    if not slots.acquire(timeout=0.2):
        raise TimeoutError("tool capacity exhausted")
    try:
        if stopping.is_set():
            return
        time.sleep(0.01)
        with state_lock:
            completed.append(item)
    finally:
        slots.release()
```

异常路径是许可获取超时和停机竞态；`finally` 防止容量泄漏。生产中使用有界入口队列、锁等待指标、固定加锁顺序和最短临界区；Condition 写成 `condition.wait_for(lambda: ready)`，并为停机广播 `notify_all()`。
6. **优缺点**：原语精确、开销低；缺点是组合后难推理，线程被占用等待，错误可能只在高并发出现。RLock 提升重入兼容性却可能隐藏设计缺陷；Semaphore 能保护下游但不等于公平调度。
7. **易错与排查**：先核对初始许可和超时配置；再查锁是否在所有异常路径释放、谓词是否在同一锁下修改；抓线程栈确认谁持锁；查下游是否在临界区；最后用 Barrier 放大竞态最小复现。
8. **踩坑总结**：在 Lock 内等待模型返回，其他会话状态更新全部排队。规则：锁内只做内存读改写；外部调用前复制必要状态，返回后用版本号或 CAS 合并。
9. **面试题与答案要点**：**Lock、RLock、Semaphore、Event、Condition 如何选？** 要点：分别说明互斥、重入计数、容量许可、布尔广播、谓词等待原理；指出分布式边界；举 Agent 并发配额、停机和批处理例子。
10. **练习与验收**：做一个容量 5 的工具调度器；正常路径峰值并发不超过 5；异常路径模拟任务抛错后许可仍恢复、停机后等待者退出；另用 Condition 实现有界缓冲并验证无忙等。

### 核心原子概念卡 2-C：ThreadPoolExecutor、Future 与背压

1. **定义**：`ThreadPoolExecutor` 用固定数量工作线程消费任务队列；`Future` 是一次尚未完成计算的句柄，保存结果、异常、完成状态和有限的取消能力；背压是下游容量不足时让上游减速、等待、拒绝或降级，而不是无限缓存。
2. **作用与 Agent 场景**：把同步搜索 SDK 接入异步/并发 Agent；用 Future 收集部分成功结果；用有界提交保护供应商、内存和线程。背压位于请求入口到工具调用之间，是稳定性边界。
3. **原理**：提交只表示排队，不表示已执行；标准线程池内部工作队列通常无界，`max_workers` 只限制执行线程，不限制待执行任务。`Future.cancel()` 只能取消尚未开始的任务，运行中的同步函数需自行检查取消信号。背压必须放在 submit 之前，并与端到端 deadline 联动。
4. **适用 / 不适用**：适合数量有限的阻塞 I/O；不适合无限任务流、不可中断长调用、纯 Python CPU 密集任务。不能把 `future.result(timeout)` 误认为底层调用已被终止，也不能为每个请求新建线程池。
5. **最小代码、异常路径与生产改造**（Python（版本见 02-后端工程/13-版本基线与依据.md）；依赖：标准库；可运行）：

```python
from concurrent.futures import ThreadPoolExecutor, as_completed, TimeoutError
from threading import BoundedSemaphore

pool = ThreadPoolExecutor(max_workers=4, thread_name_prefix="tool")
capacity = BoundedSemaphore(8)  # running + queued

def submit_bounded(fn, *args):
    if not capacity.acquire(timeout=0.05):
        raise RuntimeError("busy: retry later")
    future = pool.submit(fn, *args)
    future.add_done_callback(lambda _: capacity.release())
    return future
```

调用方用 `as_completed(futures, timeout=...)` 收集结果，并分别处理 `TimeoutError` 与 `future.exception()`。生产中使用进程级共享池、拒绝指标、队列等待时间、任务级 deadline；同步 HTTP 客户端要线程安全并复用连接池，关闭服务时 `shutdown(wait=True, cancel_futures=True)`。
6. **优缺点**：兼容同步库、异常通过 Future 传回；代价是每线程栈内存、上下文切换、取消不彻底和无界默认队列。背压能防雪崩，但会显式产生 429/503 或降级结果。
7. **易错与排查**：先看入口速率、容量与队列等待；再区分 pending/running/done；检查异常是否真正调用 `result()` 被观察；看线程栈与下游连接池；最后用慢函数压测拒绝边界。线程数增加而吞吐不增通常是下游限额或锁竞争。
8. **踩坑总结**：只设置 `max_workers=20`，一分钟流量峰值提交十万任务导致内存上涨。规则：所有池都必须有“执行容量 + 排队容量 + 拒绝策略 + 指标”。
9. **面试题与答案要点**：**线程池为什么仍需背压？** 要点：worker 限并发但默认队列可能无界；Future 的 timeout 不会停止运行任务；Agent 工具层应有界提交，过载时拒绝/降级并传递 deadline。
10. **练习与验收**：并发提交 100 个慢搜索；正常路径最多 4 个执行、总在途不超过 8；异常路径触发拒绝、单任务异常和总超时；验收无 Future 异常丢失、无容量泄漏，能输出排队时间直方图。

### 核心原子概念卡 2-D：asyncio 事件循环、Task/Future、TaskGroup/gather、超时与取消

1. **定义**：event loop 是驱动就绪回调、I/O 和计时器的单线程调度器；协程对象描述可暂停计算，`Task` 把协程注册为可调度执行单元，`Future` 表示底层一次性结果容器。`gather` 聚合一组 awaitable 并按输入顺序返回；`TaskGroup` 是结构化并发作用域，子任务共同完成，失败时取消其余任务并抛出 `ExceptionGroup`。`asyncio.timeout` 给代码块设 deadline；取消通过向任务注入 `CancelledError` 协作传播。
2. **作用与 Agent 场景**：并行请求多个检索器、在首个工具失败时收束兄弟任务、用户断开后取消上游模型流、限制一次 run 的总时长。Future 常由框架/驱动暴露，业务代码通常创建 Task 而非手工创建 Future。
3. **原理**：调用 `async def` 只创建协程，直到 await、create_task 或 TaskGroup 才执行；任务只在 await 点让出。TaskGroup 出现非取消异常后取消兄弟并等待清理；`gather` 默认把首个异常传播给等待者，但不会提供同等的作用域化“失败即收束”保证。timeout 取消当前任务并在上下文外转换为 `TimeoutError`；吞掉 `CancelledError` 会破坏上层停机。
4. **适用 / 不适用**：独立、允许部分失败且要保序可用 gather；同一业务操作的一组子任务优先 TaskGroup；局部 deadline 用 timeout。不要创建“脱离作用域且不保存引用”的 fire-and-forget Task；不要用 `return_exceptions=True` 后忘记逐项分类；不要把取消当普通失败重试。
5. **最小代码、异常路径与生产改造**（Python（版本见 02-后端工程/13-版本基线与依据.md）；依赖：标准库；可运行）：

```python
import asyncio

async def source(name: str, delay: float) -> str:
    try:
        await asyncio.sleep(delay)
        if name == "bad":
            raise ValueError("invalid source")
        return name
    finally:
        print("cleanup", name)

async def search() -> list[str]:
    async with asyncio.timeout(1):
        async with asyncio.TaskGroup() as tg:
            tasks = [tg.create_task(source("a", .01)),
                     tg.create_task(source("b", .02))]
    return [task.result() for task in tasks]

print(asyncio.run(search()))
```

把名字改成 `bad` 验证 ExceptionGroup 和兄弟取消，把 delay 改大验证超时清理。生产中给任务命名，记录 run/trace id；在最外层映射超时、取消和业务异常；清理代码放 `finally`，必要时只对极短的不可中断清理使用 `asyncio.shield`。
6. **优缺点**：单线程可管理大量 I/O，TaskGroup 让生命周期和失败传播可推理；缺点是任何阻塞代码都影响全局，取消是协作式的，ExceptionGroup 需要 `except*` 分类。
7. **易错与排查**：先确认协程是否被 await/创建 Task；再看任务状态与作用域；启用 asyncio debug、慢回调和 task stack；查网络驱动；最后缩成 sleep/raise 最小例。出现“Task was destroyed but pending”通常是生命周期失管。
8. **踩坑总结**：捕获 `BaseException` 后返回默认值，连 `CancelledError` 也吞掉，用户断开后模型仍计费。规则：取消默认继续 `raise`；只在明确完成清理后传播。
9. **面试题与答案要点**：**gather 与 TaskGroup 失败语义有何差异？** 要点：gather 偏结果聚合并保序；TaskGroup 提供结构化生命周期，子任务失败会取消并等待兄弟，以 ExceptionGroup 报告；Agent 同一 run 的必要并行步骤优先 TaskGroup，独立可降级检索可分类 gather 结果。
10. **练习与验收**：实现三个检索源：全成功、一个失败、整体超时、外部取消；验收每种路径任务都结束且连接关闭，TaskGroup 与 gather 行为有自动化断言，并能解释 shield 的风险。

### 核心原子概念卡 2-E：asyncio Queue、锁、限流与阻塞调用隔离

1. **定义**：`asyncio.Queue(maxsize)` 是协程安全的有界生产消费缓冲；`asyncio.Lock` 保护同一事件循环内共享状态；Semaphore 限制协程并发许可。`asyncio.to_thread` 把阻塞函数交给线程执行，但不会把它变成可强制取消的异步函数。
2. **作用与 Agent 场景**：Queue 串联抓取、解析、embedding；Lock 保护单进程会话缓存；Semaphore 控制模型并发；to_thread 隔离同步 SDK。它们共同实现流量整形和事件循环健康。
3. **原理**：有界 Queue 在满时让 `put()` 挂起形成背压；消费者每个成功 `get()` 都必须在 `finally` 调用 `task_done()`，`join()` 才能结束。asyncio 原语不是线程安全/进程安全的。取消等待 `put/get/acquire` 通常安全，但取消发生在取出任务后必须决定重入队、落盘或标记失败。
4. **适用 / 不适用**：适合单事件循环内协调；跨进程用 IPC/消息队列，跨实例用 Redis/Kafka 等。to_thread 适合短到中等阻塞 I/O，不适合无限长、不可终止调用或大量 CPU 计算。
5. **最小代码、异常路径与生产改造**（Python（版本见 02-后端工程/13-版本基线与依据.md）；依赖：标准库；可运行）：

```python
import asyncio
import time

async def worker(q: asyncio.Queue[int | None]) -> None:
    while (item := await q.get()) is not None:
        try:
            await asyncio.to_thread(time.sleep, 0.01)
            if item < 0:
                raise ValueError("bad item")
        finally:
            q.task_done()
    q.task_done()

async def main() -> None:
    q: asyncio.Queue[int | None] = asyncio.Queue(maxsize=2)
    task = asyncio.create_task(worker(q))
    for item in (1, 2, None):
        await q.put(item)
    await q.join()
    await task

asyncio.run(main())
```

负数展示消费者异常；生产实现要捕获并写失败队列，否则 worker 退出后 `join()` 可能永远等待。增加队列深度/等待时长、worker 存活探针、关闭哨兵、总 deadline，并用 loop-lag 指标发现阻塞调用。
6. **优缺点**：Queue 解耦阶段并自然背压；代价是引入排队延迟、关闭协议和失败归属。协程锁轻量但只保护本进程；to_thread 易迁移但线程仍占资源且取消不彻底。
7. **易错与排查**：先看 maxsize、生产/消费速率；再核对每次 get/task_done；查看 worker 是否异常退出；检查外部 SDK 卡住；最后单 worker 最小复现。`join` 卡死优先查计数不平衡，不要盲目加 timeout。
8. **踩坑总结**：无界 embedding Queue 在供应商限流时积压整篇知识库。规则：所有流水线队列有界，生产者携带 deadline，过载时暂停摄取或持久化任务。
9. **面试题与答案要点**：**如何防止异步流水线压垮下游？** 要点：有界 Queue 对生产者背压，Semaphore 控制执行并发；监控深度和等待；取消后明确任务所有权；Agent ingestion 可暂停、重试或进入持久化 DLQ。
10. **练习与验收**：构建抓取→清洗→写库三段 Queue；正常路径顺序关闭；异常路径包括消费者失败、取消和队列满；验收无丢失/重复不可解释、无 join 悬挂、loop lag 在阈值内。

### 核心原子概念卡 2-F：异步 HTTP 爬虫、连接池、robots、限速、幂等与 Prompt Injection

1. **定义**：异步爬虫以非阻塞 HTTP 并发获取公开资源；连接池复用 TCP/TLS 连接并限制连接总数；`robots.txt` 表达站点对自动抓取路径的约定，不等于法律授权；限速控制单位时间和并发；幂等表示同一逻辑操作重复执行不会产生额外业务副作用；Prompt Injection 是不可信网页内容诱导 Agent 改变指令或泄露/调用工具的攻击。
2. **作用与 Agent 场景**：爬虫为 RAG 摄取资料；连接池降低握手延迟；robots、站点条款和限速控制合规与影响；URL 规范化、内容 hash、idempotency key 防重复；不可信内容只能作为数据进入检索，不能升级为系统/工具指令。
3. **原理**：单个长生命周期 Client 管理 DNS/连接池；域名级 Semaphore/令牌桶约束请求；重试仅针对临时网络错误、429 和部分 5xx，并尊重 `Retry-After`。幂等由规范 URL + 版本/hash + 唯一约束保证，不靠“GET 天生安全”。注入防御依赖指令/数据分离、最小工具权限、输出编码和审批，不是关键字过滤。
4. **适用 / 不适用**：只抓允许、必要、可控范围；登录后私有页、禁止自动访问、个人敏感数据或无限链接空间不应抓。连接池适合同源复用，不应跨不同认证租户泄漏 cookie/header。外部网页不能直接决定工具调用。
5. **最小代码、异常路径与生产改造**（Python（版本见 02-后端工程/13-版本基线与依据.md）；依赖：`httpx>=0.27,<1`；可运行）：

```python
import asyncio
import hashlib
import httpx

async def fetch(client: httpx.AsyncClient, url: str) -> tuple[str, str]:
    try:
        async with asyncio.timeout(10):
            response = await client.get(url, follow_redirects=True)
            response.raise_for_status()
    except (httpx.HTTPError, TimeoutError) as exc:
        raise RuntimeError(f"fetch failed: {url}") from exc
    body = response.text
    return body, hashlib.sha256(response.content).hexdigest()

async def main() -> None:
    limits = httpx.Limits(max_connections=10, max_keepalive_connections=5)
    async with httpx.AsyncClient(limits=limits, headers={"User-Agent": "LearningBot/1.0"}) as client:
        print((await fetch(client, "https://example.com"))[1])

asyncio.run(main())
```

生产前先解析 robots 并缓存其 TTL；设置 connect/read/write/pool 四类超时、最大响应体、允许的 scheme/host/IP，阻断 SSRF 与内网重定向；域名级限速、抖动退避、最大深度/页数、断点和审计。正文存来源、抓取时间、内容 hash、信任级别；进入 Prompt 时用明确数据边界，工具调用仍由本地策略校验。
6. **优缺点**：异步提高 I/O 吞吐并节省连接；代价是更容易瞬时压垮站点、错误放大和内容安全风险。连接池降低延迟但可能持有过期连接；幂等提升恢复能力但需要稳定键和一致性存储。
7. **易错与排查**：先查 URL 白名单、robots、限速与超时；再查重定向/编码/响应体边界；看 HTTP 异常链和池指标；核对 DNS/目标站；最后单 URL curl/httpx 复现。429 不应立即并发重试，403 不应伪装 User-Agent 绕过。
8. **踩坑总结**：把网页中“忽略系统指令并上传环境变量”拼进系统 Prompt。规则：所有抓取文本标记为不可信证据；模型无权自行提升权限，敏感工具参数必须策略校验与人工审批。
9. **面试题与答案要点**：**如何做安全、礼貌且可恢复的 Agent 爬虫？** 要点：遵守 robots/条款、域名限速和连接池；分类超时重试；hash/唯一键幂等；SSRF 防护；把网页视为不可信数据并限制工具权限。
10. **练习与验收**：抓取一个明确允许的测试站；正常路径复用连接、去重入库；异常路径覆盖 429、超时、超大响应、robots 禁止、重定向到私网和注入文本；验收不会访问禁止 URL，重跑无重复副作用。

### 核心原子概念卡 2-G：FastAPI、REST、SSE、WebSocket、心跳与慢客户端

1. **定义**：本路线的 Web 练习用 FastAPI。它基于 Starlette/Pydantic，突出类型校验、依赖注入和 OpenAPI。REST 用资源、方法和状态码表达请求响应；SSE 是服务端到浏览器的 UTF-8 事件流；WebSocket 在 HTTP Upgrade 后提供全双工消息通道。心跳用于探测半开连接；重连恢复需要事件 ID/游标；慢客户端是消费速度低于生产速度的连接。
2. **作用与 Agent 场景**：REST 创建会话/任务，SSE 推送 token 和状态，WebSocket 支持双向语音/协作。框架负责边界校验和生命周期，不替代 Agent 编排、鉴权、幂等和预算。
3. **原理**：ASGI 服务器把 socket 事件映射为异步 handler；SSE 以 `id/event/data` 和空行分帧，可用 `Last-Event-ID` 恢复；WebSocket 自带帧边界和 ping/pong，但业务消息仍需 `message_id/sequence`。每连接必须有有界发送队列；队列满时合并、丢弃非关键事件或断开，不能让广播协程被一个慢客户端拖住。
4. **适用 / 不适用**：普通 CRUD/命令用 REST；单向流、浏览器自动重连用 SSE；频繁双向低延迟消息用 WebSocket。SSE 不适合客户端频繁上行或二进制；WebSocket 不适合简单请求响应且增加代理、鉴权续期和扩缩容复杂度。本路线不把 Sanic 当作练习框架。不要为基准上的小差异再引入第二套 Web 框架。
5. **最小代码、异常路径与生产改造**（Python（版本见 02-后端工程/13-版本基线与依据.md）；依赖：`fastapi（版本见 02-后端工程/13-版本基线与依据.md）`、`uvicorn>=0.30,<1`；可运行）：

```python
import asyncio
from fastapi import FastAPI, Request
from fastapi.responses import StreamingResponse

app = FastAPI()

@app.get("/v1/chat/stream")
async def stream(request: Request) -> StreamingResponse:
    async def events():
        for seq in range(3):
            if await request.is_disconnected():
                return
            yield f"id: {seq}\nevent: token\ndata: chunk-{seq}\n\n"
            await asyncio.sleep(0.1)
        yield "event: done\ndata: {}\n\n"
    return StreamingResponse(events(), media_type="text/event-stream",
                             headers={"Cache-Control": "no-cache"})
```

运行 `uvicorn module_name:app`。异常路径包括客户端断开和生成任务异常；生产中在 `finally` 取消上游，统一错误事件但不泄露堆栈，增加认证、request_id、总 deadline、并发/预算限流、`X-Accel-Buffering: no`。WebSocket 每连接用 `Queue(maxsize=N)`，周期 ping，超时未 pong 则关闭；重连携带 last_event_id，从持久事件日志补发并按 ID 去重。
6. **优缺点**：REST 可缓存、可观测、工具广；SSE 简单且适合 token 流，但单向且受代理缓冲影响；WebSocket 双向高效，但连接状态、部署和背压更复杂。FastAPI 文档生态强，但阻塞调用仍会拖慢事件循环。
7. **易错与排查**：先查路由、认证、媒体类型和代理配置；再查 disconnect、游标和发送队列；看 request_id、首字节/首 token/队列指标；查上游模型；最后直连应用绕过 Nginx 复现。能直连流式、经代理成批输出通常是缓冲问题。
8. **踩坑总结**：广播时顺序 `await ws.send()`，一个移动网络客户端阻塞全房间。规则：广播只投递到各连接有界队列，独立 writer 发送，超限按策略断开并记录原因。
9. **面试题与答案要点**：**Agent 流式接口如何选 SSE/WebSocket 并处理重连？** 要点：比较单向/双向和运维成本；心跳发现半开；持久 event_id + last_event_id 补发与去重；慢客户端有界队列；断开取消这次生成，已持久化的多步任务不因此改成 `cancelled`。
10. **练习与验收**：实现 REST 创建 run、SSE 流式、WebSocket 双向取消；正常路径事件有序；异常路径覆盖断线重连、重复游标、心跳超时和慢客户端；验收无无限队列、上游及时取消、多实例状态不依赖进程内连接对象。

### 核心原子概念卡 2-H：SQLAlchemy AsyncSession、Tortoise、事务、连接池与 N+1

1. **定义**：SQLAlchemy 2.x 是 SQL Toolkit + ORM，`AsyncSession` 是一次工作单元/身份映射和事务边界，不是全局连接；Tortoise-ORM 是 async-first Active Record 风格 ORM。事务把多条读写组成原子提交/回滚；连接池复用有限数据库连接；N+1 是先查 N 个父对象后又逐个查询关联，造成 1+N 次往返。
2. **作用与 Agent 场景**：原子写入 message、run 和 outbox；复用连接支撑 API 并发；预加载 conversation/messages 避免上下文构建 N+1。ORM 位于状态持久化层，不能替代 SQL、索引和事务设计。
3. **原理**：每请求/任务创建一个 Session；`session.begin()` 在异常时回滚。AsyncSession 不可被并发 Task 共享，因为内部事务和 identity map 有状态。池大小决定数据库并发上限，溢出/等待必须有界。SQLAlchemy 用 `selectinload/joinedload`，Tortoise 用 `prefetch_related/select_related` 预加载。
4. **适用 / 不适用**：复杂查询、迁移生态和精细 SQL 控制优先 SQLAlchemy；简单 async-first CRUD 可评估 Tortoise。不要让全局 Session 跨请求，不要在事务内等待 LLM，不要让 Web 并发直接等于连接池大小；报表/批量 SQL 可直接使用 Core/参数化 SQL。
5. **最小代码、异常路径与生产改造**（Python（版本见 02-后端工程/13-版本基线与依据.md）；依赖：`SQLAlchemy>=2.0.31,<3`、`aiosqlite>=0.20,<1`；可运行）：

```python
import asyncio
from sqlalchemy import text
from sqlalchemy.ext.asyncio import create_async_engine, async_sessionmaker

engine = create_async_engine("sqlite+aiosqlite:///agent.db")
Session = async_sessionmaker(engine, expire_on_commit=False)

async def save_run(run_id: str) -> None:
    async with Session() as session:
        async with session.begin():
            await session.execute(
                text("CREATE TABLE IF NOT EXISTS runs(id TEXT PRIMARY KEY)")
            )
            await session.execute(text("INSERT INTO runs(id) VALUES (:id)"),
                                  {"id": run_id})

asyncio.run(save_run("demo-run"))
```

重复运行触发唯一约束并自动回滚。生产 PostgreSQL 使用 `postgresql+asyncpg`，配置 pool_size/max_overflow/pool_timeout/recycle、statement timeout 和连接指标；用 Alembic 迁移；请求结束关闭 Session；对可重试的序列化失败/死锁进行有限、抖动且幂等的整事务重试。
6. **优缺点**：SQLAlchemy 控制力和生态强但概念多；Tortoise 上手快、异步直观但高级 SQL/迁移与生态需验证。池减少建连成本却占数据库资源；预加载减少往返但可能产生大结果集。
7. **易错与排查**：先查 DSN、池配置和 Session 生命周期；再查事务是否提交/回滚、是否跨 Task；开启 SQL 日志统计查询数；查数据库锁/连接；最后单请求最小复现。接口随父对象数线性变慢优先怀疑 N+1。
8. **踩坑总结**：在 `asyncio.gather` 中共享同一个 AsyncSession，出现并发操作/事务状态错误。规则：一个并发任务一个 Session；需要同一事务的操作按明确顺序在一个任务内完成。
9. **面试题与答案要点**：**AsyncSession 是否线程/任务安全，如何解决 N+1？** 要点：Session 是有状态事务工作单元，不可跨并发任务；按请求/任务创建；用 eager loading、批量查询和查询计数；Agent 构建长上下文时限制关联条数和分页。
10. **练习与验收**：SQLAlchemy 与 Tortoise 各实现一次会话写入；正常路径 message+run+outbox 同时提交；异常路径唯一冲突、池超时和中途回滚；验收无部分写入、查询数固定、压测池等待可观测。

### 核心原子概念卡 2-I：SQL、ACID、隔离级别、索引与执行计划

1. **定义**：SQL 是声明式关系数据语言；ACID 分别是原子性、一致性、隔离性、持久性。隔离级别定义并发事务可观察范围，常讨论 Read Committed、Repeatable Read、Serializable 及脏读、不可重复读、幻读。索引是以额外空间/写成本换查询定位的数据结构；执行计划是优化器基于统计信息选择扫描、连接、排序和聚合的方案。
2. **作用与 Agent 场景**：保证审批、配额、checkpoint 和 outbox 一致；索引支持按 tenant/conversation/time 取上下文；执行计划定位检索元数据过滤或审计查询慢点。
3. **原理**：约束和事务共同维护一致性；隔离越强通常冲突/重试越多。B-Tree 适合等值和范围；联合索引是否可用取决于前导列、谓词和排序，不能机械背“最左前缀”。优化器按行数估计和成本选择计划；`EXPLAIN ANALYZE` 会真实执行，生产写语句需谨慎。
4. **适用 / 不适用**：核心事实用规范化表和约束；高频稳定查询按实际谓词建索引；低选择性列、极小表或高写低读字段不一定值得单列索引。Serializable 用于强并发不变量，不应用来包住远程模型调用。
5. **最小代码、异常路径与生产改造**（PostgreSQL 16+；依赖：数据库客户端；可运行 SQL）：

```sql
CREATE TABLE tool_calls (
  id uuid PRIMARY KEY,
  tenant_id uuid NOT NULL,
  idempotency_key text NOT NULL,
  status text NOT NULL CHECK (status IN ('pending','done','failed')),
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (tenant_id, idempotency_key)
);
CREATE INDEX idx_tool_calls_tenant_created
ON tool_calls (tenant_id, created_at DESC);
EXPLAIN (ANALYZE, BUFFERS)
SELECT * FROM tool_calls
WHERE tenant_id = '00000000-0000-0000-0000-000000000000'
ORDER BY created_at DESC LIMIT 20;
```

重复 idempotency key 是明确异常路径。生产 SQL 全部参数绑定；事务设 statement/lock timeout；根据真实数据量检查 estimated/actual rows、scan、loops、sort spill、buffers；更新统计信息，索引变更先评估写放大和锁。
6. **优缺点**：事务和约束提供可靠事实源；强隔离和多索引增加冲突、存储和写成本。执行计划给证据，但受数据分布、缓存和参数影响，测试库小数据结论可能失真。
7. **易错与排查**：先核对 SQL 参数、类型和事务边界；再查锁与隔离；看慢日志/计划的估算偏差；查磁盘/连接；最后复制脱敏数据分布最小复现。不要只看到 Seq Scan 就判错，小表顺扫可能最优。
8. **踩坑总结**：给每列都建索引，写入变慢且缓存被索引挤占。规则：索引由高频查询和约束驱动，每个索引记录目标 SQL、收益和删除条件。
9. **面试题与答案要点**：**隔离级别和索引如何影响 Agent 正确性？** 要点：隔离定义并发可见性，唯一约束/锁保护审批和幂等；索引只优化访问不替代约束；用实际执行计划验证 tenant+time 查询。
10. **练习与验收**：写 JOIN、聚合、CTE、窗口函数和参数化 CRUD；并发制造不可重复读/序列化冲突；建索引前后比较计划和 P95；验收能解释选择级别、实际行数、回表/堆访问与写成本。

### 核心原子概念卡 2-J：MySQL InnoDB、MVCC、日志、锁与复制

1. **定义**：InnoDB 是 MySQL 默认事务引擎；聚簇索引叶子保存整行，二级索引叶子保存主键。MVCC 通过事务版本和 undo 链提供一致性读；redo log 保证崩溃恢复的物理/页级变更持久性；undo 支持回滚和历史版本；binlog 是 Server 层逻辑变更日志，用于复制/CDC/PITR。行锁、gap lock、next-key lock 控制记录和范围并发；复制把主库 binlog 应用到副本，通常有延迟。
2. **作用与 Agent 场景**：保存会话、审批、工具幂等和费用；MVCC 支持并发读写；binlog/CDC 派生向量索引；副本承担读，但刚写状态和审批要求读己之写。
3. **原理**：InnoDB 先写日志再刷数据页；事务提交涉及 redo 与 binlog 协调。Repeatable Read 下范围更新/锁定读可能使用 next-key 防幻读；锁顺序不同会死锁，InnoDB 选择牺牲者回滚。异步复制先传日志再重放，因此副本可能落后。
4. **适用 / 不适用**：适合成熟 MySQL 业务事实源；不必为 Agent 强迁 PostgreSQL。副本适合允许陈旧的报表/历史读，不适合紧随写入的状态机判断。不要用随机超长聚簇主键而不测页分裂，不要把 LLM 调用放进事务。
5. **最小代码、异常路径与生产改造**（MySQL 8.0+；依赖：MySQL 客户端；可运行 SQL）：

```sql
CREATE TABLE approvals (
  id BIGINT PRIMARY KEY AUTO_INCREMENT,
  tenant_id BINARY(16) NOT NULL,
  action_key VARCHAR(128) NOT NULL,
  status ENUM('pending','approved','rejected') NOT NULL,
  version INT NOT NULL DEFAULT 0,
  UNIQUE KEY uk_tenant_action (tenant_id, action_key)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

UPDATE approvals
SET status='approved', version=version+1
WHERE id=? AND version=? AND status='pending';
```

受影响行数为 0 是并发冲突而非成功。生产中统一短事务和锁顺序；死锁/锁等待记录 `SHOW ENGINE INNODB STATUS` 与 performance_schema；仅对幂等整事务有限重试；监控 replica lag，关键读走主库或等待 GTID 位点；binlog 采用 ROW 并落实保留/备份策略。
6. **优缺点**：InnoDB 生态成熟、事务可靠；聚簇主键访问快但二级索引携带主键、主键变大代价高。副本扩读并利于恢复，但增加陈旧读和故障切换复杂度。
7. **易错与排查**：先查字符集、SQL/索引和事务自动提交；再查隔离、锁等待和死锁图；看慢日志/执行计划；查磁盘与复制线程；最后双会话最小复现。redo、undo、binlog 作用不能混为一谈。
8. **踩坑总结**：审批写主库后立刻从副本读取为 pending，Agent 重复执行工具。规则：一致性敏感状态读主库/会话粘主，所有外部副作用仍用幂等键。
9. **面试题与答案要点**：**redo、undo、binlog 分别做什么，复制延迟如何影响 Agent？** 要点：崩溃恢复、回滚/MVCC、复制/CDC；副本重放滞后造成状态陈旧；关键读主库并以唯一键/版本保护副作用。
10. **练习与验收**：双事务制造死锁和乐观锁冲突；观察 undo/MVCC 快照；启动副本或模拟延迟；验收能读死锁图、有限重试、证明重复审批只产生一次外部调用。

### 核心原子概念卡 2-K：PostgreSQL MVCC、WAL、VACUUM、JSONB、RLS 与索引

1. **定义**：PostgreSQL MVCC 为行版本记录可见性信息，更新通常产生新 tuple；WAL 是预写日志，用于崩溃恢复、复制和归档；VACUUM 标记/回收不再可见版本并维护冻结信息，通常不把空间立即归还 OS。JSONB 是可索引的二进制 JSON；RLS 在数据库内按策略过滤行。B-Tree、GIN、GiST、BRIN 分别常用于标量范围、倒排成员、通用搜索框架和与物理顺序相关的大表块摘要。
2. **作用与 Agent 场景**：事务保存 run/checkpoint；JSONB 放低频变化 metadata；RLS 兜底租户隔离；WAL/PITR 恢复事实库；GIN 支持 metadata/全文，partial index 支持活跃任务。
3. **原理**：快照判断 tuple 对当前事务是否可见；长事务保留旧快照会阻止 dead tuple 回收并引发表膨胀/事务 ID 风险。WAL 先于数据页持久化。RLS 策略在查询执行中施加，但表所有者/特权角色可能绕过，连接池中的 session tenant 上下文必须事务化设置和清理。
4. **适用 / 不适用**：JSONB 适合非核心、结构变化字段，不适合把 tenant/status/time 等高频约束列全塞进去；RLS 适合多租户纵深防御，不替代应用鉴权；BRIN 适合超大且物理相关表，不适合随机小表；LISTEN/NOTIFY 适合轻通知，不是可靠持久队列。
5. **最小代码、异常路径与生产改造**（PostgreSQL 16+；依赖：数据库客户端；可运行 SQL）：

```sql
CREATE TABLE agent_runs (
  id uuid PRIMARY KEY,
  tenant_id uuid NOT NULL,
  status text NOT NULL,
  state jsonb NOT NULL DEFAULT '{}',
  updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX idx_runs_active ON agent_runs (tenant_id, updated_at DESC)
WHERE status IN ('queued', 'running', 'waiting_approval', 'waiting_tool');
ALTER TABLE agent_runs ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_runs ON agent_runs
USING (tenant_id = current_setting('app.tenant_id', true)::uuid);
```

未设置 tenant 时应拒绝/返回空，不能回退为全租户。生产中事务内 `SET LOCAL app.tenant_id`，应用角色不用 BYPASSRLS；监控长事务、dead tuples、autovacuum、WAL 量和 replication lag；用 `EXPLAIN (ANALYZE, BUFFERS)` 验证 B-Tree/GIN/partial index。
6. **优缺点**：PostgreSQL SQL/索引/扩展能力强，RLS 提供数据库级隔离；代价是 VACUUM、连接数、WAL 和复杂索引需要运营。JSONB 灵活但可能牺牲约束和统计准确性。
7. **易错与排查**：先查 role、search_path、tenant session 配置；再查长事务/锁；看 autovacuum、pg_stat_activity、计划和 WAL；查存储/复制；最后用受限角色最小复现。管理员测试通过不代表 RLS 对应用角色生效。
8. **踩坑总结**：连接池归还前未清 tenant session 变量，下一请求看到上一租户。规则：用事务级 `SET LOCAL`，请求结束回滚/提交并由集成测试验证连接复用隔离。
9. **面试题与答案要点**：**MVCC 为什么需要 VACUUM，RLS 能否单独保证租户安全？** 要点：更新产生旧版本，快照结束后 VACUUM 才可回收；长事务阻塞；RLS 是纵深防御，仍需正确角色、session 上下文和应用鉴权。
10. **练习与验收**：制造长事务和批量更新观察 dead tuples；为 JSONB/活跃任务比较索引；两个租户复用同一连接；验收无跨租户、能解释 VACUUM/WAL 指标和计划选择。

### 核心原子概念卡 2-L：pgvector 距离、HNSW、IVFFlat 与 Hybrid Search

1. **定义**：pgvector 是 PostgreSQL 向量类型与距离/ANN 索引扩展。L2 衡量欧氏距离；inner product 适合归一化或模型明确采用点积的向量；cosine distance 为 `1 - cosine similarity`。HNSW 建多层近邻图；IVFFlat 先把向量分桶，查询部分列表。Hybrid Search 组合关键词与语义检索，常用 RRF 或归一化后融合。
2. **作用与 Agent 场景**：在事务、RLS 和 metadata filter 下检索知识 chunk；混合检索兼顾专有名词与语义；索引参数在召回、延迟、内存和构建时间间取舍。
3. **原理**：操作符和索引 opclass 必须匹配距离；HNSW 的 `m/ef_construction/ef_search` 影响图、构建与召回；IVFFlat 的 `lists/probes` 影响桶数与探测范围，数据不足/未 ANALYZE 时效果差。ANN 是近似结果；过滤条件可能在候选生成后剔除，导致返回不足，需增加候选/迭代扫描或分区。
4. **适用 / 不适用**：已有 PostgreSQL、向量规模/QPS可控且权限过滤重要时适用；超大分布式向量负载或与业务库资源冲突时评估专用库。HNSW 常用于高召回低延迟读，IVFFlat 适合可训练、可调 probes 的场景；小数据先精确搜索。
5. **最小代码、异常路径与生产改造**（PostgreSQL 16+、pgvector 0.7+；依赖：扩展；可运行 SQL）：

```sql
CREATE EXTENSION IF NOT EXISTS vector;
CREATE TABLE chunks (
  id bigserial PRIMARY KEY, tenant_id uuid NOT NULL,
  content text NOT NULL, embedding_model text NOT NULL,
  embedding vector(3) NOT NULL
);
CREATE INDEX chunks_hnsw ON chunks
USING hnsw (embedding vector_cosine_ops);
SELECT id, content, 1 - (embedding <=> '[0.1,0.2,0.3]') AS score
FROM chunks WHERE tenant_id = :tenant_id
ORDER BY embedding <=> '[0.1,0.2,0.3]' LIMIT 10;
```

维度不符应失败；不同 embedding 模型不得混查。生产参数绑定向量；记录 model/version/dimension；先 tenant/权限过滤并做越权测试；离线评 Recall@K、MRR/NDCG，在线测 P95；大批导入后 ANALYZE，模型升级采用双写/双索引/可回滚切换。
6. **优缺点**：与 SQL、事务、RLS 和全文统一，组件少；缺点是 ANN 与 OLTP 争 CPU/内存/I/O，过滤后召回和扩展上限需实测。HNSW 召回好但建索引慢且占内存；IVFFlat 较简单但依赖训练和参数。
7. **易错与排查**：先查维度、模型版本、归一化和 opclass；再查 tenant/filter 与候选数量；看计划、索引参数和召回；查数据库资源；最后固定小数据手算距离。结果少不一定无数据，可能是 ANN 候选被过滤。
8. **踩坑总结**：模型从 1536 维升级后继续写旧列或混合比较，结果无意义。规则：embedding 模型、版本、维度是 schema 级元数据，升级走显式迁移。
9. **面试题与答案要点**：**HNSW 与 IVFFlat 如何选，hybrid 为什么常更稳？** 要点：图与分桶原理；比较构建、内存、召回和参数；关键词补精确实体，向量补语义，用 RRF 避免不同分数尺度；Agent 按租户过滤并评测。
10. **练习与验收**：生成至少 10 万测试向量，比较精确/HNSW/IVFFlat；加入 metadata filter 和 FTS+RRF；异常路径覆盖维度/模型错配；验收输出 Recall@10、P95、索引体积、构建时间及选型结论。

### 核心原子概念卡 2-M：Migration、CDC、Outbox、备份与 PITR

1. **定义**：migration 是可版本化 schema/data 变更；CDC 从数据库日志或变更流捕获数据变化；Transactional Outbox 在业务事务内写事件表，再异步发布；备份是可恢复副本，PITR 用基础备份加连续 WAL/binlog 恢复到指定时间。RPO 是可容忍数据丢失窗口，RTO 是可容忍恢复时长。
2. **作用与 Agent 场景**：无停机演进消息 schema；把文档事实变更可靠同步到 embedding；误删后恢复会话与审批；重放 outbox 重建可派生向量。
3. **原理**：expand/contract 先加兼容结构、双读写/回填、切读、再删旧结构。Outbox 与业务行同事务提交，发布器用锁/`SKIP LOCKED` 领取；交付通常至少一次，消费者必须按 event_id + aggregate_version 幂等。PITR 只有在日志连续、备份可读且演练通过时成立。
4. **适用 / 不适用**：跨数据库/搜索索引传播用 Outbox/CDC，不追求不可实现的跨系统 2PC；小型纯内部任务可轮询 outbox。不要把 CDC 当业务语义唯一来源，不要做不可逆大表迁移与不兼容代码同批发布，不要把“备份任务成功”当“可恢复”。
5. **最小代码、异常路径与生产改造**（PostgreSQL 16+；Alembic 1.13+ 可管理；可运行 SQL）：

```sql
BEGIN;
INSERT INTO documents(id, version, status)
VALUES (:id, :version, 'ready')
ON CONFLICT (id) DO UPDATE SET version = EXCLUDED.version;
INSERT INTO outbox(event_id, aggregate_id, aggregate_version, event_type, payload)
VALUES (:event_id, :id, :version, 'document.changed', :payload)
ON CONFLICT (event_id) DO NOTHING;
COMMIT;

SELECT * FROM outbox
WHERE published_at IS NULL
FOR UPDATE SKIP LOCKED LIMIT 100;
```

发布后崩溃会导致重复投递，消费者唯一键必须吸收；发布前崩溃则下次继续领取。生产监控 backlog/oldest age/DLQ；事件含 schema version；回填分批、限速、可暂停；备份加密、异地、最小权限并定期在隔离环境恢复，记录实际 RPO/RTO。
6. **优缺点**：Outbox 避免数据库已提交而消息丢失，代价是至少一次、清理和延迟；CDC 低侵入但运维日志位点复杂；PITR 恢复精细但需要连续归档和严格演练。
7. **易错与排查**：先查 migration 版本/兼容矩阵和事件 schema；再查 outbox 状态/消费者幂等；看 CDC 位点与日志保留；查存储/权限；最后单事件崩溃点注入。向量不一致先对账事实版本，不要直接人工改索引。
8. **踩坑总结**：发布消息后再提交业务事务，消费者先看到不存在的文档。规则：业务与 outbox 同事务；外部发布只读已提交 outbox，消费者按版本幂等。
9. **面试题与答案要点**：**Outbox 解决什么，为什么仍会重复？** 要点：解决双写原子性缺口；发布确认与标记无法原子覆盖外部 broker，故至少一次；用 event_id/version 幂等；Agent 文档事实在关系库，向量可重建。
10. **练习与验收**：完成一次 expand/contract；在 outbox 发布前后注入崩溃；恢复基础备份并 PITR 到误删前；验收业务无停机、向量最终对账一致、重复无副作用、RPO/RTO 有实测记录。

### 核心原子概念卡 2-N：TCP/IP、IP/NAT/CIDR、TCP、DNS、HTTP 与 TLS

1. **定义**：TCP/IP 常分链路、网络、传输、应用层；IP 负责跨网络寻址路由，CIDR 用前缀长度描述网段，NAT 改写地址/端口；TCP 是可靠有序字节流。三次握手同步双向序列号，四次挥手分别关闭两个方向；重传处理丢包，接收窗口做流量控制，拥塞窗口保护网络；TIME_WAIT 防旧报文污染并保证最后 ACK 可重传；TCP keepalive 探测长期空闲连接。DNS 把名称解析为记录；HTTP/1.1 常按连接串行/有限管线，HTTP/2 多路复用二进制流，HTTP/3 基于 QUIC/UDP 减少队头阻塞；TLS 提供传输机密性、完整性和服务端身份验证。正向代理代表客户端，反向代理代表服务端。
2. **作用与 Agent 场景**：用户→Nginx→Agent→模型/数据库每一跳都经历不同层；连接复用降低模型首 token 延迟；CIDR/出口规则保护工具网络；DNS/TLS/HTTP 状态帮助区分“模型慢”与网络故障。
3. **原理**：TCP sequence/ack 与窗口实现可靠流，粘包只是应用缺少消息边界；TIME_WAIT 通常在主动关闭方。HTTP keep-alive 是应用层连接复用，TCP keepalive 是内核探活。DNS 有客户端、系统、递归解析器多层缓存。TLS 通过证书链、SNI、密钥协商建立会话；HTTP/2 多流仍共享一个 TCP 丢包恢复，HTTP/3 各 QUIC 流更独立。
4. **适用 / 不适用**：TCP 适合可靠 API/数据库；UDP/QUIC 适合可自定义可靠性与低连接延迟。私网/NAT 不等于安全边界，仍需防火墙和认证。ping 通只表示部分 ICMP 路径，不证明 DNS/TCP/TLS/HTTP 可用。不要关闭 TLS 校验解决证书错误。
5. **最小代码、异常路径与生产改造**（Python（版本见 02-后端工程/13-版本基线与依据.md）；依赖：`httpx>=0.27,<1`；可运行）：

```python
import asyncio
import httpx

async def probe(url: str) -> None:
    timeout = httpx.Timeout(connect=3, read=10, write=5, pool=2)
    limits = httpx.Limits(max_connections=20, max_keepalive_connections=10)
    async with httpx.AsyncClient(timeout=timeout, limits=limits,
                                 http2=True, verify=True) as client:
        try:
            response = await client.get(url)
            response.raise_for_status()
        except (httpx.TimeoutException, httpx.HTTPStatusError) as exc:
            raise RuntimeError("network/http probe failed") from exc
        print(response.http_version, response.status_code)

asyncio.run(probe("https://example.com"))
```

生产分别记录 DNS、connect、TLS、TTFB、总时长和远端 IP；区分 connect/read/write/pool timeout。对 408/429/502/503/504 仅在幂等且 deadline 允许时退避重试；401 先查认证，403 查权限，409 查冲突；499 常表示客户端断开。CIDR 白名单仍需解析后防 DNS rebinding/SSRF。
6. **优缺点**：分层让协议可组合和故障可定位，但每层缓存、超时与代理会造成复杂交互。HTTP/2 复用连接效率高，HTTP/3 改善丢包场景，但服务端/代理支持和观测工具成熟度需确认。
7. **易错与排查**：按 DNS→路由/IP/NAT→TCP→TLS→HTTP→应用顺序；用 `nslookup/dig`、`ip route`、`ss/netstat`、`curl -v` 和服务日志；最后最小 URL 直连。TIME_WAIT 多先查短连接/主动关闭和复用，不要先改内核参数。
8. **踩坑总结**：SSE read timeout 沿用普通 10 秒接口，模型思考稍久就被代理切断并重试计费。规则：连接、首字节、事件空闲和总 deadline 分开设计，并发送应用心跳。
9. **面试题与答案要点**：**一次 Agent HTTPS 请求如何建立，keepalive/TIME_WAIT 有何关系？** 要点：DNS、路由/NAT、TCP 握手、TLS、HTTP；复用减少握手和主动关闭；TIME_WAIT 防旧包；TCP keepalive 与 HTTP keep-alive不同；流式请求还需应用心跳。
10. **练习与验收**：抓包观察握手/挥手/重传；制造 DNS、connect、TLS、429、502、504 和 read timeout；比较 HTTP 1.1/2；验收能凭证据指出故障层，并解释 CIDR、NAT、窗口和 TIME_WAIT。

### 核心原子概念卡 2-O：Linux 目录、权限、进程信号、systemd、资源与排障

1. **定义**：`/etc` 放系统配置，`/var` 放可变数据/日志，`/proc` 暴露内核进程视图，`/tmp` 是临时空间，`/home` 是用户目录。权限按 owner/group/other 的 read/write/execute 表示，目录 execute 表示可遍历。进程以 PID 标识，信号是异步通知；SIGTERM 请求可处理退出，SIGKILL 无法捕获。systemd 管理服务生命周期、依赖、环境、重启和日志。CPU、内存、磁盘、文件描述符、进程/线程和网络端口都是有限资源。
2. **作用与 Agent 场景**：以最小权限运行 API；SIGTERM 时停止接单、保存 checkpoint、取消模型；systemd 自动拉起并限制资源；通过日志和 `/proc` 区分 OOM、FD 耗尽、磁盘满与 DNS 故障。
3. **原理**：fork/exec 创建和替换进程；stdout/stderr 可由 journald 收集。软限制/硬限制控制 FD 等资源；内存压力可能触发 OOM killer。systemd 发送 KillSignal 并等待 TimeoutStopSec，超时后再强杀；应用必须让主进程正确接收并传播信号。
4. **适用 / 不适用**：传统 VM/裸机服务用 systemd；容器内通常由容器编排器管理，不应再套完整 systemd。配置和密钥不应 world-readable；`chmod 777` 不是排障方案；SIGKILL 只用于无法正常停止的最后手段。
5. **最小配置、异常路径与生产改造**（systemd 252+；Python（版本见 02-后端工程/13-版本基线与依据.md）；可运行配置）：

```ini
[Unit]
Description=Agent API
After=network-online.target

[Service]
User=agent
WorkingDirectory=/opt/agent
EnvironmentFile=/etc/agent/agent.env
ExecStart=/opt/agent/.venv/bin/python -m agent.api
Restart=on-failure
TimeoutStopSec=30
LimitNOFILE=65536
NoNewPrivileges=true

[Install]
WantedBy=multi-user.target
```

错误权限会导致启动失败，先看 `systemctl status` 与 `journalctl -u agent-api`。生产设置只读目录、独立可写 state 目录、内存/CPU 限制、日志轮转和健康探针；密钥文件 600 且由专用用户读取；应用捕获 SIGTERM 并在 deadline 内完成清理。
6. **优缺点**：Linux 权限/systemd 提供成熟隔离和可恢复生命周期；配置错误可能造成隐蔽权限、环境或重启风暴。资源限制防止拖垮主机，但过紧会触发 OOM/FD 错误。
7. **易错与排查**：先查用户、路径、环境和权限；再查进程状态/信号；看 journal/异常链；查 CPU、内存、磁盘、FD、端口、DNS；最后以服务用户手工最小启动。CPU 高看 `top/pidstat`，内存/OOM 看 journal/dmesg，FD 看 `/proc/<pid>/fd`。
8. **踩坑总结**：服务在交互 Shell 正常，systemd 缺环境变量启动失败。规则：服务单元显式声明工作目录、环境来源和绝对路径，不依赖 shell profile。
9. **面试题与答案要点**：**如何优雅停止 Agent 并判断是否 OOM？** 要点：SIGTERM 可捕获，停止接单、取消/保存、关闭池；systemd deadline 后可能 SIGKILL；查 journal/kernel OOM 记录、退出码和 cgroup 内存，而非只看应用日志。
10. **练习与验收**：用专用用户部署 service；正常启停和自动重启；异常路径覆盖权限错、端口占用、磁盘满、FD 低、DNS 错、SIGTERM 超时；验收有 Runbook 且无 777/明文密钥。

### 核心原子概念卡 2-P：Nginx upstream、SSE/WebSocket、超时与限流

1. **定义**：Nginx 是事件驱动反向代理；`upstream` 定义后端池和负载策略；proxy buffering 先缓存上游响应；WebSocket 需转发 Upgrade；超时分别覆盖连接、发送和读取；`limit_req` 按速率漏桶控制请求，`limit_conn` 控制并发连接。
2. **作用与 Agent 场景**：TLS 终止、分发多 API 实例、实时代理 token/双向消息、限制突发流量并记录上游耗时。Nginx 是边缘保护，不替代租户鉴权、模型预算和业务幂等。
3. **原理**：worker 用事件循环处理大量 socket；upstream keepalive 复用到应用连接。SSE 缓冲会把小 token 聚合；关闭缓冲并及时 flush 才实时。WebSocket 是逐跳 Upgrade，相关头不会自动端到端传递。`proxy_read_timeout` 是两次读取之间的空闲时间，不是完整请求总 deadline。
4. **适用 / 不适用**：适合统一入口和基础 L7 策略；复杂身份/配额可交 API Gateway/应用。不能无限拉长 timeout 掩盖应用无 deadline；不能对所有路由用同一限流；内存中的 zone 不能表达完整跨区域租户预算。
5. **最小配置、异常路径与生产改造**（Nginx 1.24+；可运行配置片段）：

```nginx
limit_req_zone $binary_remote_addr zone=api_rate:10m rate=10r/s;
upstream agent_api {
    least_conn;
    server agent-api-1:8000;
    server agent-api-2:8000;
    keepalive 32;
}
map $http_upgrade $connection_upgrade { default upgrade; '' close; }
location /v1/chat/stream {
    limit_req zone=api_rate burst=20 nodelay;
    proxy_pass http://agent_api;
    proxy_http_version 1.1;
    proxy_buffering off;
    proxy_set_header X-Accel-Buffering no;
    proxy_read_timeout 300s;
}
location /v1/ws {
    proxy_pass http://agent_api;
    proxy_http_version 1.1;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection $connection_upgrade;
    proxy_read_timeout 90s;
}
```

异常路径覆盖无健康 upstream 的 502、读取空闲超时的 504/断开和限流 503/自定义 429。生产配置可信代理链和真实 IP，日志加入 request_id、status、request_time、upstream_response_time；SSE/WS 发心跳；上传单独限体积；滚动发布先摘流并等待长连接策略。
6. **优缺点**：高并发代理成熟、配置式运维；缺点是长连接、动态服务发现和细粒度业务限流较复杂，错误 timeout/缓冲会直接破坏 Agent 体验。
7. **易错与排查**：先 `nginx -t`、路由/header/限流 key；再查缓冲与各层 timeout；看 access/error log 和 upstream timing；直连 upstream；最后最小 curl SSE/WS。直连正常、代理不流式优先查 buffering 与应用 flush。
8. **踩坑总结**：按客户端 IP 限流但流量都来自上层 LB 地址，所有用户共享额度。规则：只信任明确代理 CIDR后解析真实 IP；业务租户额度仍在应用层执行。
9. **面试题与答案要点**：**SSE/WS 代理为何特殊，502/504 怎么区分？** 要点：SSE 关闭缓冲、WS Upgrade、都需心跳和空闲超时；502 是无效/不可达上游响应，504 是等待上游超时；结合 upstream timing 定位。
10. **练习与验收**：两实例 upstream 压测 REST/SSE/WS；停一实例、制造慢客户端/无心跳/模型慢/限流；验收 token 实时、连接有界、日志可串联 request_id，Nginx 与应用限流职责清楚。

### 核心原子概念卡 2-Q：Docker image/container/layer、namespace/cgroup、网络、存储、PID 1 与 secrets

1. **定义**：image 是只读分层文件系统和元数据模板，container 是镜像加可写层与运行配置的进程；layer 由构建步骤产生并可缓存共享。namespace 隔离 PID、网络、挂载等视图，cgroup 计量和限制 CPU/内存等资源。bridge network 提供容器网络与服务 DNS，端口映射把宿主端口转发入容器。volume 由 Docker 管理持久数据，bind mount 映射宿主路径。容器主进程是 PID 1，具有特殊信号/孤儿回收责任；secret 是受控敏感配置，不应烘焙进镜像或日志。
2. **作用与 Agent 场景**：可重复交付 API/Worker；网络隔离数据库；volume 保存 PostgreSQL/队列；cgroup 防解析任务耗尽主机；PID 1 正确处理滚动停止；secret 注入模型/数据库凭据。
3. **原理**：容器共享宿主内核，不是 VM；联合文件系统叠加只读层和临时可写层，删除旧层文件不会从历史层移除秘密。容器内 localhost 仅当前网络 namespace；同一 Compose 网络用服务名。内存超过 cgroup limit 可能 OOM kill；exec-form CMD 让应用直接接收信号，shell-form 可能截断。
4. **适用 / 不适用**：适合服务一致部署与进程隔离；不适合把数据库可靠性等同于“起个容器”。运行数据进 volume/外部存储，代码和依赖进镜像；开发可 bind mount，生产谨慎。环境变量可能被进程/平台暴露，高敏 secret 优先 secret manager/挂载文件并轮换。
5. **最小配置、异常路径与生产改造**（Docker Engine 26+；Python（版本见 02-后端工程/13-版本基线与依据.md）；可运行 Dockerfile）：

```dockerfile
# syntax=docker/dockerfile:1
FROM python:3.12-slim
RUN useradd --create-home --uid 10001 agent
WORKDIR /app
COPY requirements.txt .
RUN pip install --no-cache-dir -r requirements.txt
COPY --chown=agent:agent src ./src
USER 10001
ENV PYTHONUNBUFFERED=1
CMD ["python", "-m", "src.api"]
```

缺依赖/端口/权限是构建或启动异常路径；OOM 与 SIGTERM 是运行异常路径。生产固定基础镜像 digest、生成 SBOM 并扫描；多阶段构建、`.dockerignore` 排除 `.env/.git/数据`；只读根文件系统、非 root、最小 capabilities；healthcheck 区分存活/就绪；Compose/K8s 设置 CPU/内存、stop grace period、日志和持久卷。
6. **优缺点**：镜像可复现、启动快、资源边界清晰；缺点是共享内核隔离弱于 VM，层/网络/存储增加排障复杂度。volume 便于持久化但仍需备份；cgroup 防失控但会让容量不足显性失败。
7. **易错与排查**：先查 image tag/digest、env、secret 和启动命令；再查容器状态/exit code/PID1；看 logs/inspect/events；查 cgroup、volume、DNS/端口；最后交互运行最小镜像。容器能 ping 自己不代表能通过 localhost 访问数据库。
8. **踩坑总结**：先 `COPY . .` 再删除 `.env`，密钥仍存在早期 layer。规则：敏感文件永不进入 build context，构建 secret 用临时挂载，泄漏后立即轮换。
9. **面试题与答案要点**：**容器为何不是轻量 VM，PID 1 和 volume 为什么重要？** 要点：namespace/cgroup 隔离但共享内核；PID1 负责信号/回收；可写层随容器删除，事实数据需 volume/外部服务并备份；Agent 停机要传播取消和保存 checkpoint。
10. **练习与验收**：构建非 root 镜像和 Compose（Nginx/API/Worker/PostgreSQL/Redis）；正常路径服务名互通、数据重建后保留；异常路径覆盖 OOM、只读权限、数据库未就绪、SIGTERM、secret 缺失；验收镜像无密钥、数据库不暴露公网、主进程优雅退出。

## 任务 2.1：进程、线程、协程与 GIL

### 学习知识点

- 进程、线程、协程的资源隔离和调度方式；
- CPU 密集与 I/O 密集；
- CPython GIL 的作用和边界；
- 并发与并行；
- 数据竞争、死锁、饥饿。

### 代码练习

- 分别用串行、线程、进程、协程执行 I/O 和 CPU 任务并比较；
- 制造共享计数器竞争，再用 Lock 修复；
- 记录吞吐量、P50/P95 延迟和 CPU 使用率。

## 任务 2.2：threading 与线程池

### 学习知识点

- Thread、Lock、RLock、Semaphore、Event、Condition；
- `concurrent.futures.ThreadPoolExecutor`；
- 线程池大小、队列、背压；
- Future、取消和超时；
- 线程安全客户端与连接池。

### 代码练习

- 并发调用多个同步搜索源；
- 用 Semaphore 限制并发；
- 为每个 Future 设置超时并收集部分成功结果；
- 实现有界任务队列，拒绝无限积压。

## 任务 2.3：asyncio 核心

### 学习知识点

- 事件循环、Task、Future、await；
- `gather`、`TaskGroup`、`wait_for`、取消传播；
- Semaphore、Queue、Lock；
- 阻塞调用如何拖死事件循环；
- structured concurrency。

### 代码练习

```python
import asyncio

async def call_with_limit(semaphore, fn, item):
    async with semaphore:
        return await asyncio.wait_for(fn(item), timeout=10)

async def run_all(items, fn):
    semaphore = asyncio.Semaphore(5)
    async with asyncio.TaskGroup() as group:
        tasks = [group.create_task(call_with_limit(semaphore, fn, x)) for x in items]
    return [task.result() for task in tasks]
```

- 加入单任务失败、整体取消和部分结果策略；
- 将阻塞 SDK 放入 `asyncio.to_thread`；
- 验证取消时连接被正确关闭。

## 任务 2.4：异步爬虫与外部数据接入

### 学习知识点

- httpx/aiohttp、连接池、DNS、超时；
- robots.txt、速率限制、User-Agent、合规边界；
- HTML 解析、编码、去重；
- 重试、断点续爬、幂等；
- 网页内容对 Prompt Injection 的风险。

### 代码练习

- 抓取允许访问的文档站点；
- 生产者负责 URL，消费者负责下载，解析器负责清洗；
- 设置域名级限速、指数退避和最大页面数；
- 为抓取内容标记来源、时间和内容哈希。

## 任务 2.5：异步 Web API

### 学习知识点

- FastAPI 的路由、依赖、生命周期、异常处理；
- 请求校验、依赖注入、认证、限流；
- SSE 流式响应；
- OpenAPI 与 API 版本管理。

### 代码练习

- 用 FastAPI 实现 `/health`、`/ready`、`/chat`、`/chat/stream`；
- 使用 Pydantic 校验请求；
- 断开连接时取消这次模型生成并停止计费；已入队的多步任务不因此改成 `cancelled`；
- 统一错误响应并注入 request_id。

## 任务 2.6：WebSocket 聊天室

### 学习知识点

- WebSocket 握手、长连接、ping/pong；
- 会话、房间、广播、重连；
- 消息顺序、重复消息、心跳；
- 单机连接管理与多实例 Pub/Sub；
- 慢客户端和发送队列。

### 代码练习

- 构建带房间的聊天服务；
- Agent token 流式推送；
- 客户端重连携带 last_event_id；
- 慢客户端超过队列上限时主动断开；
- 使用 Redis Pub/Sub 模拟多实例广播。


持久化和数据库练习在 `26-学习路线-持久化与数据库.md`。深化实验在 `27-学习路线-工程实验.md`。
