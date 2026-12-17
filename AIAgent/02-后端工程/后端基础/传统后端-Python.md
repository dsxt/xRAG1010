# 传统后端学习笔记（Python）

> 口径：2026-12-16。除第 4、5 章和依据外，公共部分在 `00-通用机制.md`。性质：阅读笔记。

一份 Python 服务从请求进入到数据落地的知识体系。业务数据以 MySQL 为准，Redis 承担缓存、计数和原子扣减，Elasticsearch 承担搜索，消息队列承担异步和削峰，网关承担入口的鉴权和限流，容器和 Kubernetes 负责交付。进程里用 FastAPI 接请求，用 SQLAlchemy 2.0 访问数据库。

库以仍在维护的为准：`redis`（redis-py）、`elasticsearch` 8 的 DSL、`nacos-sdk-python` v2、`rocketmq-python-client` 5.x、SQLAlchemy 2.0、`asyncmy`、`mysql-replication`、`aio-pika`、`aiokafka` 或 `confluent-kafka`、`httpx`、OpenTelemetry 的 Python SDK。

一条写请求穿过这些层：

1. 连接在 Linux 上完成 TCP 握手，TLS 和 HTTP/2 在 Ingress 结束，Uvicorn 收到 HTTP/1.1。
2. 网关校验令牌、写入请求 id、按用户限流，再转到 Service。
3. FastAPI 把请求 id 放进 `contextvars`，参数由 Pydantic 校验。
4. 库存、限购这类读改写在 Redis 里用 Lua 一次做完。
5. 订单行和发件箱行在同一个 MySQL 事务里提交。提交同时落 redo 和 binlog。
6. 后台循环把发件箱推到队列。消费者建下游单据或更新搜索索引，按业务键幂等。
7. 日志、指标、trace 带同一个请求 id。副本挂了由 kubelet 拉起，扩容看饱和度。

读请求先看进程内短缓存，再看 Redis，最后查库并回填。强一致的读打主库。

下面先走完一次提交和一次读详情。

除第 4、5 章和依据外，公共部分在 `00-通用机制.md`，这里只留客户端差别。

开发流程和其余公共机制在 `00-通用机制.md`。这一份只留第 4 章 Linux 和第 5 章 FastAPI，以及依据里 Python 自己的链接。

---

## 4. 操作系统（Linux）

Python 进程跑在这套机制上：虚拟内存、页缓存、调度、epoll、信号、cgroup。容器是同一套机制划出来的视图，不是另一台虚拟机。

### 进程、线程与协程

进程有独立的地址空间、文件描述符表和 PID。线程共享地址空间，各自有栈和寄存器。协程是用户态的切换，操作系统看不到它，一次只在一个线程上往下执行。创建成本从高到低是进程、线程、协程。隔离性反过来。

CPython 默认有 GIL：同一时刻只有一个线程在执行 Python 字节码。线程在等网络、磁盘、Redis 时会放开 GIL，所以 IO 密集用线程或协程都有效。纯计算（压缩、加密、大循环）拿不到第二个核，要开进程。

3.13 起有 free-threaded 构建（`python3.13t`，编译选项 `--disable-gil`）。`sys._is_gil_enabled()` 看当前是否真的关掉了 GIL。没标成支持 free-threading 的 C 扩展一导入，GIL 会被重新打开。默认发布版仍然开着 GIL。上线按「默认有 GIL」设计，free-threaded 只作为可选加速，多进程仍然是 CPU 并行的办法。

三层并发，各管一件事：

- `asyncio` 在一个线程里切换协程。适合大量同时在等的连接：HTTP、Redis、数据库。一个事件循环卡住（同步的 `requests`、`time.sleep`、没释放的锁）会拖住这个循环上的所有请求。阻塞函数用 `asyncio.to_thread` 丢出去。
- `threading` 适合少量阻塞库，或者和协程混用。`threading.Lock` 保护复合操作。`RLock` 允许同一线程重复获取。标准库没有读写锁；free-threaded 下读多写少再用 `readerwriterlock` 这类包才有意义。GIL 还在时，一把普通锁通常够用。
- `multiprocessing` 或 `concurrent.futures.ProcessPoolExecutor` 做 CPU 密集。每个进程一份解释器和内存，传参走 pickle，大对象和连接池不能直接塞进子进程。进程数按核数的 1 到 2 倍，再多只是上下文切换。

可见性的实际规则：GIL 让单个字节码看起来原子，`i += 1` 这种复合操作仍然会丢更新。共享状态放进 `queue.Queue`，或者用锁包住一小段。

进程内同步：

| 要做的事 | 用法 |
| --- | --- |
| 互斥 | `threading.Lock`。协程之间用 `asyncio.Lock`，它只挡住同一个事件循环上的其他协程，线程仍然可以跑别的任务 |
| 限流，同时 n 个 | `threading.Semaphore(n)` 或 `asyncio.Semaphore(n)` |
| 等一组任务都完成 | `asyncio.gather`，或 `asyncio.Event` 加计数。3.11 起优先用 `TaskGroup` |
| 一组任务到齐再一起走，并且能重复用 | `threading.Barrier` |
| 有界队列，满了堵住 | `queue.Queue(maxsize=n)`，`n` 是正整数。协程用 `asyncio.Queue(maxsize=n)` |
| 不限制长度 | `maxsize=0`。这是不设上限，队列会一直堆积 |
| 带返回值的后台任务 | `concurrent.futures.Future`，或 `asyncio.create_task` |
| 停机 | 线程用 `threading.Event`，阻塞点用带超时的 `wait`，或往队列里放哨兵。协程取消 `Task`，在 `finally` 里清理 |

线程没有安全打断点。别的线程只能 `event.set()`，干活的线程在循环和每次阻塞返回后看这个标志，自己走完清理再退出。只设标志不够，因为线程可能正堵在 `queue.get()` 上，所以 get 要带超时，或者往队列里丢一个哨兵值。

请求进程不做大计算。计算丢给 `ProcessPoolExecutor`，或者丢进队列让独立 worker 做。请求进程只负责收下任务、返回「处理中」。

`fork` 用写时复制共享父进程的页，子进程一写才复制那一页。Linux 上进程启动方式默认仍可能是 `fork`。应用已经开了线程（Uvicorn、gRPC、客户端后台线程）之后再 fork，子进程只剩发起 fork 的那条线程，锁可能永远停在被占住的状态，子进程卡死。池子用 `multiprocessing.get_context("spawn")` 创建。spawn 会重新导入模块，启动更慢，没有继承来的锁。

生产上一个容器里跑一个服务进程，水平扩展交给副本数。一个 Pod 里要开多个 worker 时，用 Uvicorn 自带的 `--workers`（子进程是 spawn，Windows 也能用），或者 Gunicorn 预派生加上 `uvicorn-worker` 包里的 worker 类。`uvicorn.workers` 模块已标记为后续会删。每个 worker 是完整的一份应用：导入、连接池、本地缓存各有一份。副本数乘以 worker 数才是总进程数，内存按这个乘。CPU 密集的服务把 worker 数压到接近核数。纯异步 IO 常见做法是一个 Pod 一个 worker，靠副本数扩。

Gunicorn 的 master 是 arbiter，worker 挂了由它拉起。Uvicorn 多进程下，`SIGHUP` 逐个重启 worker 以便加载新代码，`SIGTTIN` / `SIGTTOU` 加减 worker 数量（Windows 上没有这组信号）。收到 `SIGTERM` 要停接收新请求、等在途请求结束再退出。`terminationGracePeriodSeconds` 要大于这段等待。

glibc 会按线程数开多个 malloc arena。多线程 worker 的虚拟内存和 RSS 会因此上去。容器里把 `MALLOC_ARENA_MAX` 设成 2，可以压住这份开销。Python 的分配器也不会把每块闲内存立刻还给操作系统，RSS 上去之后往往不下来。按内存做自动扩容时，阈值要按稳定后的 RSS 设，否则副本只会加不会减。

调度上，进程状态里 R 是可运行，S 是可中断睡眠（等网络、等锁），D 是不可中断睡眠（通常在等磁盘），Z 是僵尸。僵尸是子进程已经退出、父进程还没 `wait`，只剩进程表里的一条记录。Gunicorn 的 master 要回收 worker，避免僵尸堆积。load average 是可运行和不可中断睡眠的进程数的滑动平均，不等于 CPU 使用率。IO 堵住时 load 很高，CPU 可以很低。

### 事件循环

协程函数调用后只得到协程对象，要到 `await`、`asyncio.run` 或 `create_task` 才排进循环。`create_task` 把协程包成 `Task`（`Task` 是 `Future` 的一种），循环下一轮才开始执行，执行到第一个 `await` 把控制权交回去。同一时刻这个线程上只有一个协程在往下走，其余都停在某个 `await` 上。

循环背后是操作系统的多路复用（Linux 上是 epoll）。socket 还没可读就登记进去，线程去做别的就绪协程。所以等 Redis、等 MySQL、等 HTTP 能叠很多。`time.sleep`、`requests.get`、同步的 `redis.Redis`、大段纯 Python 计算不会登记，循环就停在那里。

`TaskGroup` 把一组任务收成一个作用域：其中一个抛错，其余被取消，退出 `async with` 时全部结束。`gather` 要自己传 `return_exceptions` 才不会漏掉失败任务。超时用 `asyncio.wait_for` 或 `asyncio.timeout`，超时之后任务会被取消。

`CancelledError` 继承 `BaseException`，`except Exception` 接不住。清理写在 `finally`，或者捕获之后再重新抛出。吞掉取消会让关闭过程停不下来。`asyncio.shield` 只保护内层任务不被外层取消带走，内层自己该停还是要停。

`contextvars` 会拷进新的 `Task`。请求 id、当前用户放这里。线程池里的函数拿不到这份上下文，除非用 `contextvars.copy_context().run`。

`asyncio.to_thread` 使用循环上的默认线程池，给偶尔的阻塞调用。压缩、加密、批量算特征进 `ProcessPoolExecutor`。

跨线程碰循环上的对象，用 `loop.call_soon_threadsafe`。`asyncio.Queue` 不是线程安全的。线程和协程之间用 `janus`，或者 `loop.call_soon_threadsafe(queue.put_nowait, item)`。

停机顺序固定为四步：先拒绝新请求，再等待已经进来的请求（带超时），然后关闭 Redis、数据库、搜索客户端，最后取消还挂着的任务。关连接放在取消之前，避免任务在 `finally` 里还去用一个已经关掉的客户端。

### 内存

每个进程有自己的虚拟地址空间。页表把虚拟页映射到物理页。缺页时内核分配物理页或从磁盘把文件页读进来。匿名页是堆和栈，文件页是映射进来的文件。`free` 里的 available 才是还能给应用用的内存，buff/cache 里的页缓存可以回收。看到 used 很高、available 也很高，是页缓存在干活。

页缓存是文件读写的中间层。`write` 返回只说明进了页缓存，`fsync` 才把脏页交给磁盘。数据库的提交要 fsync 日志。应用自己写文件，写完不 fsync 就报告成功，掉电会丢。容器的可写层更不适合放要保留的数据，文件放在卷上。

脏页由 `dirty_ratio`、`dirty_background_ratio` 和相关字节阈值控制。写得太猛时，进程会在 `balance_dirty_pages` 里停住，延迟突然变高。这和缓冲池刷脏页是同一类现象，一层在内核，一层在 InnoDB。

内存不够时触发 OOM Killer。它按 oom_score 挑进程，分值高的先被杀。容器里由 cgroup 的 memory.max 触发，杀的是这个 cgroup 里的进程，`dmesg` 或事件里能看到 `OOMKilled`。Kubernetes 的 memory limit 就是这个上限。Python 进程被杀掉之前往往没有 Python 异常，退出码是 137。

交换分区会把匿名页换出内存。数据库和 Redis 的机器关掉交换，避免一次换页把延迟打到毫秒以上。内核参数 `vm.swappiness` 调低只是减少换出倾向，要彻底没有交换就 `swapoff` 并确认 `free` 里 swap 为 0。容器节点同样关掉交换，否则内存限制和驱逐的判断会被交换搅乱。

### 磁盘和 IO 模型

一次 IO 有五种历史模型。阻塞 IO：进程停在 read 上直到数据到。非阻塞 IO：没有数据就立刻返回，由应用自己轮询。IO 复用：用 select、poll 或 epoll 先等「哪些 fd 就绪」，再去读。信号驱动：就绪时发信号。异步 IO：内核完成后通知应用，Linux 上现在用的是 io_uring。

epoll 在 fd 很多时用事件回调，不用像 select 那样每次拷贝整张 fd 集合。水平触发是只要缓冲区里还有数据，下次 epoll_wait 仍会返回。边沿触发是状态从无到有时通知一次，应用必须一直读到 `EAGAIN`，否则剩下的数据没有下一次通知。asyncio 使用的是能把「可读」持续交付的方式，应用代码只在 `await` 上等待，不用自己写边沿触发的循环。

磁盘上的文件描述符也可以放进 epoll，但默认的磁盘 read 在数据进页缓存之前，进程仍可能进入不可中断睡眠。真正不挡住线程的磁盘 IO 用 io_uring，或者把读写丢进线程池。请求路径上的大文件下载交给 Nginx 的 `sendfile`，由内核在页缓存和套接字之间拷贝，应用进程不碰文件内容。

inode 是文件的元数据，目录项把名字指到 inode。硬链接是另一个名字指向同一个 inode，只能在同一个文件系统里。软链接是一个单独的文件，里面存目标路径，可以跨文件系统，目标消失后就悬空。删除打开着的文件只是拿掉目录项，进程还握着 fd 时空间不会释放。日志切割之后，进程如果继续写已经删除的 fd，磁盘还在涨，`ls` 却看不到文件。切日志要让进程重新打开文件，或者直接把日志打到 stdout，由容器运行时收集。

文件描述符上限在 `/proc/<pid>/limits` 里。每个连接、每个打开的文件各占一个。`Too many open files` 先看是连接泄漏还是上限太低。容器里还要看 cgroup 的 pids 和节点的 fs.file-max。

### 信号和停机

`SIGTERM` 是请进程退出，处理函数里可以做清理。`SIGKILL` 不能捕获，内核直接回收。`SIGSTOP` 也不能捕获。容器停止先发 `SIGTERM`，宽限时间到了再 `SIGKILL`。PID 1 负责收这个信号。shell 形式的启动命令会让 shell 成为 PID 1，信号打在 shell 上，Uvicorn 收不到，最后被强杀，在途请求被掐断。

信号处理函数里只能调用异步信号安全的函数。Python 的信号在主线程下一次字节码边界上执行。循环被一个不释放 GIL 的 C 扩展占住时，信号处理会推迟。停机逻辑放在信号里只做一件事：设一个标志，或者往事件循环丢一个回调。清理放在正常的协程路径上。

### 看一台机器

| 现象 | 看什么 |
| --- | --- |
| CPU 打满还是在等 | `vmstat 1` 的 us、sy、id、wa、st。st 是被宿主机抢走的时间 |
| 哪个进程在用 | `pidstat -u -r 1`，`top` 里按 CPU 或内存排 |
| 磁盘是否饱和 | `iostat -x 1` 的 await 和 `%util` |
| 连接堆在哪 | `ss -s`，`ss -tan` 按状态数。TIME-WAIT、ESTAB、SYN-SENT 分开看 |
| 是不是被 OOM | `dmesg` 里的 Out of memory，或容器的 OOMKilled |
| 文件描述符 | `/proc/<pid>/limits` 和 `/proc/<pid>/fd` |

`st` 持续大于 0，是 CPU 限额或邻居把时间抢走了。`wa` 高是在等磁盘。us 高且是 Python 进程，先看是不是把计算放进了请求进程。

### cgroup

cgroup 限制和统计一组进程的 CPU、内存、IO 和进程数。cgroup v2 是一棵统一的树。Kubernetes 的 requests 用来调度，limits 写成 cgroup 上限。CPU limit 是 `cpu.max` 里的配额，用完这个周期的配额，进程被节流，延迟变高，平均 CPU 可以看起来不高。被节流的时间在 `container_cpu_cfs_throttled_seconds_total` 里。内存 limit 是 `memory.max`，超了就 OOM。超内存是杀进程，超 CPU 是变慢。

namespace 划出进程能看见的资源：PID、挂载点、网络栈、主机名、用户、IPC。容器里的 PID 1 在宿主机上只是一个普通进程。网络 namespace 有自己的网卡、路由和端口。Service 的 ClusterIP 是集群网络里的地址，由 kube-proxy 或 eBPF 转成 Pod IP。这些机制的用法放在容器那一节。

---

## 5. 开发框架

框架负责把 HTTP 变成一次函数调用，并管好参数、依赖和生命周期。业务规则留在服务自己的模块里。Python 服务这里以 FastAPI 为准，Django 和 Flask 只说明它们适合的边界。

### WSGI 和 ASGI

WSGI 是同步的调用约定：服务器调用一个函数，传入环境字典和开始响应的回调，函数返回响应体。一个请求占住一个线程，直到函数返回。Flask 和 Django 的传统视图是这条路径。并发靠进程数或线程数。

ASGI 是异步的调用约定：服务器把连接和消息传给一个异步可调用对象。HTTP 和 WebSocket 都走它。FastAPI 建在 Starlette 上，Starlette 是 ASGI 框架。Uvicorn 和 Hypercorn 是 ASGI 服务器。Gunicorn 是进程管理器，用 Uvicorn 的 worker 类去跑 ASGI 应用。

一条请求在 FastAPI 里的路径是：Uvicorn 读完 HTTP，Starlette 依次穿过中间件，路由匹配路径和方法，依赖的 `Depends` 按依赖图执行，Pydantic 校验路径、查询和正文，路由函数运行，响应模型再校验出去的对象，然后按相反顺序走出中间件。

同步的 `def` 路由会丢进线程池执行，池子默认大约四十个线程。池子被慢的同步调用占满时，后面的同步路由排队，异步路由仍然可以跑。真正要并发的 IO 写成 `async def`，并使用异步客户端。`async def` 里调用 `requests`、`time.sleep` 或同步的数据库驱动，会把整个事件循环停住，这个 worker 上的所有请求一起等。

### 应用怎么组织

进程级的客户端在生命周期里创建和关闭。`on_event` 已经过时，用 lifespan：

```python
@asynccontextmanager
async def lifespan(app: FastAPI):
    app.state.redis = redis.asyncio.from_url(settings.redis_url)
    app.state.http = httpx.AsyncClient(timeout=timeout, limits=limits)
    yield
    await app.state.http.aclose()
    await app.state.redis.aclose()

app = FastAPI(lifespan=lifespan)
```

路由按资源拆成 `APIRouter`，每个路由文件只引用自己的服务。服务函数接收已经建好的会话和客户端，不在函数里新建连接。配置用 `pydantic-settings` 从环境变量读，启动时校验一次，缺字段就起不来：

```python
class Settings(BaseSettings):
    model_config = SettingsConfigDict(env_prefix="APP_")
    mysql_dsn: str
    redis_url: str
```

依赖注入用 `Depends`。一次请求里同一个依赖默认只算一次。需要清理的依赖用 `yield`。清理时机随版本变过，不要记成一句永远成立的话：0.106 之前，响应发出并且后台任务跑完之后才执行 `yield` 后面的代码；0.106 到 0.118 之前，路径函数返回后、响应发出前就清理，这段时间里流式响应不能再使用这次交出来的会话；0.118 起默认又改回响应发出之后清理；0.121 起 `Depends(..., scope="function")` 在路径函数返回后、响应发出前清理，默认 `scope="request"` 在响应发出后清理。关会话、释放锁写在 `yield` 后面：

```python
async def get_session():
    async with Session() as session:
        yield session
```

`yield` 之后的清理在异常时也会走到，清理里自己的异常会盖住原来的业务异常，清理要接住并记日志。依赖可以挂在路由、路由器或整个应用上。鉴权这种每个接口都要的检查挂在路由器上。只跟某一个资源有关的检查留在这个路由上。

中间件包住所有请求，适合请求 id 和访问日志。后添加的中间件在更外层，请求先进入它。CORS 放在最外层，里面的错误响应才带得上跨域头。中间件要接住异常并仍然打出访问日志，否则 500 没有统一格式，也没有耗时。纯 ASGI 中间件可以直接处理流式响应。`BaseHTTPMiddleware` 会先把请求体读完，流式上传和一些后台任务的行为会变，访问日志用它足够，改写正文时用 ASGI 中间件。

请求 id 从网关的头读进来，没有就自己生成，放进 `contextvars`，日志和下游调用都带上。下游的头里继续传这个 id，trace 的 `traceparent` 由 OpenTelemetry 的注入器写。

参数和响应用 Pydantic v2 的模型。`model_validate` 从字典或对象构建，`model_dump` 再变回字典。字段约束写在模型上，路由函数里拿到的已经是合法对象。对外响应用 `response_model` 收口，多出来的字段不会漏出去。校验失败是 422，正文里带字段位置。业务上的「这笔订单不属于这个用户」在函数里显式返回 403 或 404，不借校验异常来表达。

后台任务 `BackgroundTasks` 在响应发送之后、仍在这个进程里执行。进程在任务跑完前被杀掉，任务就丢了。发邮件、写搜索索引这种必须做完的事放进消息队列。`BackgroundTasks` 只用来做丢了也能接受的收尾，例如打一条统计。

异常处理按类型注册。业务异常带稳定的错误码，未捕获的异常统一成 500，日志里留栈，响应里不留栈。把内部异常的消息原样返回，会把 SQL 和路径暴露给调用方。

### 和其他框架的边界

Django 适合管理后台、服务端渲染和一张业务库上的完整应用。ORM、迁移、权限和 Admin 是一套。它的传统视图是同步的，并发靠 Gunicorn 的进程和线程。WebSocket 和长连接走 Channels，那是另一条进程模型。一个内部系统、一个团队、数据模型还在一张库里时，Django 把交付速度做上去。

Flask 是薄的 WSGI 工具包。路由和请求对象是核心，数据库、迁移和结构由项目自己选。适合很小的同步服务。新的 IO 密集服务用 FastAPI，少维护一套线程池尺寸。

选择看阻塞点和团队边界。大量同时在等的外部调用用 ASGI。CPU 密集不靠框架解决，靠进程池或队列。服务要拆开时，每个服务一个小的 FastAPI 应用，共用的只有日志格式、错误码和追踪上下文这些内部包。

### 测试和运行

接口测试用 `httpx.ASGITransport` 直接打应用，不先起端口。依赖用 `app.dependency_overrides` 换成测试里的假实现，测完清掉。数据库测试用事务回滚，每个用例结束回到起点。迁移和真实 SQL 的差异在单独的集成测试里打测试库。

本地用 Uvicorn 的 reload。生产用前面写的多进程或单 worker 加副本，关闭 reload。访问日志打到 stdout，格式在日志那一节统一。健康检查拆成存活和就绪，路径和 Kubernetes 探针那一节对上。

---

## 依据

与另外两份笔记相同的链接在 `00-通用机制.md` 的依据。这里只留这一语言的客户端和运行时。

- [InnoDB 锁](https://dev.mysql.com/doc/refman/8.4/en/innodb-locking.html)，[MVCC](https://dev.mysql.com/doc/refman/8.4/en/innodb-multi-versioning.html)，[doublewrite](https://dev.mysql.com/doc/refman/8.4/en/innodb-doublewrite-buffer.html)，[change buffer](https://dev.mysql.com/doc/refman/8.4/en/innodb-change-buffer.html)，[半同步](https://dev.mysql.com/doc/refman/8.4/en/replication-semisync-interface.html)
- [SQLAlchemy 2.0 连接与隔离级别](https://docs.sqlalchemy.org/en/20/core/engines_connections.html)
- [redis-py Lock](https://github.com/redis/redis-py/blob/master/redis/lock.py)
- [CPython free-threading](https://docs.python.org/3/howto/free-threading-python.html)，[asyncio 任务](https://docs.python.org/3/library/asyncio-task.html)
- [Uvicorn 部署](https://uvicorn.dev/deployment/)，[Gunicorn 进程模型](https://gunicorn.org/design/)，[FastAPI](https://fastapi.tiangolo.com/)
- [RocketMQ 客户端](https://github.com/apache/rocketmq-clients)，包名 `rocketmq-python-client`
- [Kubernetes Pod 生命周期](https://kubernetes.io/docs/concepts/workloads/pods/pod-lifecycle/)，[持久卷](https://kubernetes.io/docs/concepts/storage/persistent-volumes/)，[HPA](https://kubernetes.io/docs/concepts/workloads/autoscaling/)
- [Nacos Python SDK](https://github.com/nacos-group/nacos-sdk-python)
- [OpenTelemetry Python](https://opentelemetry.io/docs/languages/python/)
- [python-mysql-replication](https://github.com/julien-duponchelle/python-mysql-replication)，[elasticsearch-py DSL](https://www.elastic.co/docs/reference/elasticsearch/clients/python/dsl_how_to_guides)
