# 传统后端学习笔记（Java）

> 口径：2026-12-16。除第 4、5 章和依据外，公共部分在 `00-通用机制.md`。性质：阅读笔记。

一份 Java 服务从请求进入到数据落地的知识体系。业务数据以 MySQL 为准，Redis 承担缓存、计数和原子扣减，Elasticsearch 承担搜索，消息队列承担异步和削峰，网关承担入口的鉴权和限流，容器和 Kubernetes 负责交付。进程用 Spring Boot 3.4 / 3.5 接请求，用 MyBatis 访问数据库，连接池用 HikariCP。运行时的基线是 Java 21；虚拟线程在 `synchronized` 上的行为单独注明 JDK 24 以后的变化。

组件按仍在维护的线来写：MySQL 8.4、Redis 7、Spring Boot 3.5、MyBatis 3、HikariCP、Lettuce、Redisson、Spring Cloud Gateway、Nacos 2、Sentinel、Seata、RocketMQ（4.x Remoting 与 5.x gRPC 两套模型）、Kafka 3、Micrometer Tracing、OpenTelemetry Java。

一条写请求穿过这些层：

1. 连接在 Linux 上完成 TCP 握手。TLS 在 Ingress 结束，Tomcat 的 NIO 连接器收到 HTTP/1.1，请求交给平台线程或虚拟线程。
2. 网关校验令牌、写入请求 id、按用户限流，再转到 Service。
3. `DispatcherServlet` 匹配路由。过滤器把请求 id 放进 MDC，Bean Validation 校验参数。
4. 库存、限购这类读改写在 Redis 里用 Lua 一次做完。
5. 订单行和发件箱行在同一个 Spring 事务里提交。提交同时落 redo 和 binlog。
6. 事务提交之后，后台循环把发件箱推到队列。消费者建下游单据或更新搜索索引，按业务键幂等。
7. 日志、指标、trace 带同一个请求 id。副本挂了由 kubelet 拉起。堆内存耗尽和 cgroup 内存耗尽是两种退出。

读请求先看进程内的 Caffeine，再看 Redis，最后查库并回填。强一致的读打主库。

下面先走完一次提交和一次读详情。

除第 4、5 章和依据外，公共部分在 `00-通用机制.md`，这里只留客户端差别。

开发流程和其余公共机制在 `00-通用机制.md`。这一份留下 Linux 与 JVM、Spring，以及各章的客户端差异：网络里的 gRPC 和 WebSocket/SSE，Kubernetes 的持久卷，安全底线一节的 Java 写法。Paxos 在通用机制里。

---

## 一次请求

### 客户端与差异

参数用 Bean Validation。地址是否属于这个用户由服务判断，网关不知道订单属主。

`HikariCP` 里对应的上限是 `maximum-pool-size`。寿命和探活见 HikariCP 那一节。

`Caffeine` 的 `expireAfterWrite` 做进程内短缓存。`get(key, loader)` 在一个 JVM 里同一个键只加载一次。

## 1. MySQL

### 客户端与差异

业务行存在 InnoDB 里。驱动负责连接、事务和 SQL。应用侧的入口是 MyBatis 的 Mapper，连接池是 HikariCP。MySQL 8 的库、表、连接都用 `utf8mb4`。名为 `utf8` 的字符集是 `utf8mb3` 的别名，最多三字节，生僻字和 emoji 会在写入时失败。查询缓存已在 8.0 移除，旧答案里的 Query Cache 不再存在。

分析器做语法分析和名字解析。优化器决定索引、连接顺序和是否下推条件下推。执行器按这个计划调用存储引擎。`EXPLAIN` 看到的是优化器的计划，`EXPLAIN ANALYZE`（8.0.18 起）能看到实际行数和耗时。

二次索引的页不在缓冲池里时，修改可以先记在 change buffer，空闲时再合并。唯一索引要立刻检查唯一性，用不上这条路径。脏页写回数据文件之前会先写 doublewrite，避免半页写入把页撕坏；redo 恢复要基于完整的页。

有索引的等值连接多是嵌套循环，被驱动表走索引，小表做驱动，循环次数才小。`INNER JOIN` 里谁驱动看 `EXPLAIN`。没索引时，更早的版本走块嵌套循环：驱动表按 `join_buffer` 分块，每块和被驱动表全表比。8.0 对这种大表连接经常改用哈希连接，用较小的一侧建哈希表。`IN` 适合外表大、子查询结果小。`EXISTS` 适合外表小。两边连接列都有索引时，优化器常常把它们改写成连接。

同一个事务里如果先做了快照读，再做当前读，当前读仍可能看见并修改别人刚刚提交的新行。可重复读挡住的是「同一条快照读语句前后看到的行集合」，当前读走的是另一条路径。库存和余额用单条条件更新，不依赖先 `SELECT` 再在 Java 里减。

```java
@Transactional(rollbackFor = Exception.class, isolation = Isolation.READ_COMMITTED)
public void deduct(long skuId) {
    int rows = inventoryMapper.deduct(skuId);
    if (rows == 0) {
        throw new StockNotEnoughException(skuId);
    }
}
```

```xml
<update id="deduct">
  UPDATE inventory
  SET stock = stock - 1
  WHERE id = #{id} AND stock > 0
</update>
```

死锁是两笔事务各自占着对方下一步需要的锁。InnoDB 检测到环之后回滚代价较小的那一笔。锁等待超时是 `innodb_lock_wait_timeout`（默认 50 秒）到了还没拿到锁。MySQL 错误码 1213 是死锁，1205 是锁等待超时。

两条 `SELECT` 都成功。真正插入时，插入意向锁和对方的间隙锁冲突，两边都在等一个还不存在的唯一键。InnoDB 回滚其中一笔，应用看到 1213 后重试整笔事务。先插入、靠唯一键冲突去重，可以不先做这句 `FOR UPDATE`。范围更新按同一顺序加锁，例如都按主键从小到大，环会少很多。Spring 把它们翻成 `CannotAcquireLockException` 一类的数据访问异常，应用把整笔事务重试，设次数上限和抖动。锁的顺序按主键固定。事务里只留必须原子的 SQL。HTTP、Redis 和发消息放在事务外面。行锁会一直占到提交，外部调用一慢，就挡住别人。

`readOnly = true` 只是让驱动在这条连接上声明只读事务，Hikari 和 Spring 都不会因此把语句送到副本。读写分离要自己做路由：`AbstractRoutingDataSource` 按事务是否只读选择数据源，或者把路由交给代理。刚写完的查询继续走主库。

### HikariCP、JDBC 与 MyBatis

Spring Boot 默认的池是 HikariCP。一个请求一个 `SqlSession`，请求结束就关。`SqlSession` 不是线程安全的。`SqlSessionTemplate` 用 JDK 动态代理把每次调用绑到当前线程：有 Spring 事务时复用事务里的那一个会话，没有事务时用完即关。把 `SqlSession` 放进单例字段，会把连接和缓存串到下一次请求。

```yaml
spring:
  datasource:
    url: jdbc:mysql://mysql:3306/app?sslMode=REQUIRED&characterEncoding=UTF-8&rewriteBatchedStatements=true&cachePrepStmts=true
    hikari:
      maximum-pool-size: 20
      minimum-idle: 10
      connection-timeout: 300ms
      max-lifetime: 1740000
      keepalive-time: 60000
      leak-detection-threshold: 5000
```

`connection-timeout` 是从池里借连接的等待上限，默认 30 秒。池耗尽时，Tomcat 线程会在这里堵住，接口超时要短于网关超时，才能把「池空了」变成明确的失败。`maximum-pool-size` 默认只有 10。总数是副本数 ×（`maximum-pool-size`），要小于 `max_connections` 的八成左右，给管理连接、复制和在线变更留位置。

`minimum-idle` 默认等于 `maximum-pool-size`，这时 `idle-timeout` 不生效，池会一直维持满编。把 `minimum-idle` 调低，空闲连接才会被收回。`max-lifetime` 默认 30 分钟，必须短于数据库 `wait_timeout`、云负载均衡和防火墙的空闲断开时间，并留出几分钟余量。Hikari 会在这个寿命上加一点抖动，避免整池同时重连。`keepalive-time` 在空闲连接上发探测，最短 30 秒，用来对付「连接在池里是好的、对端已经掐了」的半开连接。故障转移之后，下一次借出前的探测能把死连接丢掉。

`leak-detection-threshold` 大于 0 时，连接借出超过这个时间还没还，Hikari 打一条栈。阈值要大于最慢的正常事务，否则正常的批处理会被当成泄漏。

`rewriteBatchedStatements=true` 把 JDBC 批处理改写成一条多值 `INSERT`。它在客户端预编译时生效；`useServerPrepStmts=true` 走服务端预编译时，这层改写经常不起作用。批量写入保持客户端预编译，再加上 `cachePrepStmts=true`。MyBatis 默认的执行器是 `SIMPLE`，要批处理就在 `ExecutorType.BATCH` 的会话里 `flushStatements`，更新计数要等刷出之后才完整。

`#{}` 是 `PreparedStatement` 的占位符。`${}` 是字符串拼接，只允许来自白名单的列名、表名，用户输入走它就是注入。

一级缓存是 `SqlSession` 级别，默认 `localCacheScope=SESSION`。同一次事务里再次查询同一条语句，MyBatis 直接返回缓存的对象，SQL 不会发出去，隔离级别也挡不住这份对象。没有事务时，`SqlSessionTemplate` 每次调用新建会话，缓存随会话关闭。需要在事务中看见别人刚提交的更新时，把作用域改成 `STATEMENT`，或在这条查询上 `flushCache`。二级缓存按 Mapper 命名空间跨会话共享，分布式部署里各进程一份，和 Redis 重复，生产通常关掉。

更新在默认执行器里会清空本会话的一级缓存。`PageHelper` 把分页参数放在 `ThreadLocal`，必须紧挨着目标查询调用。中间插了一次权限查询或计数查询，分页会套到那条 SQL 上。

列表接口避免 N+1。主查询之后按关联键一次 `IN` 查回来，在 Mapper 里写清楚，或者用嵌套查询配上延迟加载的边界。循环里对每行 `selectById` 会把一次列表变成几百次查询。

`@Transactional` 的传播、回滚和自调用放在框架那一节。这里只固定和连接有关的两件事：隔离级别在事务开始时设到这条连接上，中途改不了已经开始的事务；只读标志不会自动走到从库。

- 代理（ShardingSphere-Proxy、Vitess、ProxySQL）对外说 MySQL 协议。应用拿普通连接串连代理，分片规则在代理上。
- 应用内分片：ShardingSphere-JDBC 是一个 JDBC 驱动，SQL 在应用进程里改写。少一跳网络，分片规则和驱动版本跟着应用发布。分片算法、SQL 解析和路由按 SPI 插进去，规则配在逻辑表和分片键上。

## 2. Redis 与缓存

### 客户端与差异

Redis 在这条体系里做四件事：缓存、计数、分布式锁、原子脚本。Spring Boot 默认的客户端是 Lettuce，基于 Netty，一个连接上可以同时在途多条命令。Jedis 是阻塞客户端，一个线程一次借一条连接，池的大小就是并行度。新代码用 Lettuce；已经用 Jedis 把池大小算进 `maxclients` 即可。Redisson 在这两者之外提供锁、布隆过滤器和限流结构，底层仍是 Redis 协议。

应用关闭时让 `LettuceConnectionFactory` 跟着上下文销毁。Redis 7 起，小哈希、小有序集合和列表 quicklist 的节点用 listpack。Stream 可以做单机的轻量日志，堆积受内存限制，跨服务的事件总线仍用后面的消息队列。

Lettuce 默认和 Spring 共享连接，多路复用把多个线程的命令写进同一条连接。Redis 服务端仍是单线程执行。`BLPOP` 这类阻塞命令会占住连接，连接工厂会为它们单独借出连接。要让阻塞式 `RedisTemplate` 真正并行，再加上 commons-pool2，并设置 `spring.data.redis.lettuce.pool.enabled=true`。池的上限同样要小于 `maxclients`。

`RedisTemplate` 默认用 JDK 序列化，key 和 value 在 Redis 里不是原文，别的语言和其他服务都读不了。业务缓存用 `StringRedisTemplate`，值自己写成 JSON。`GenericJackson2JsonRedisSerializer` 会把 `@class` 写进 JSON，反序列化不可信的内容时能被利用来构造任意类型。缓存值用明确的 DTO，或者纯字符串。

超时要拆开。连接超时管握手，命令超时管一条命令最多等多久。超时后这条命令的结果不确定，服务器可能已经执行了 `INCR`。扣库存靠 Lua 的返回值判断，超时就用请求 id 再查一次。

管道把多条命令一次写出。`RedisTemplate.executePipelined` 拿到的是结果列表。管道里某一条失败，其他命令仍然执行。`MULTI`/`EXEC` 把一组命令收成一个事务，中途失败的处理取决于命令本身，Redis 事务没有回滚。管道和事务都做不到「先读再按结果写」的原子。这种读改写用 Lua。`WATCH` 加上 `MULTI` 是乐观锁，写之前键变了就整事务失败，由客户端重试。Lua 在主线程上原子执行，脚本里不要写循环去扫大集合。

Lettuce 收到 `MOVED` 会更新槽表并跳到持有该槽的节点，`ASK` 只对这一次请求临时跳转。Spring Boot 里 `spring.data.redis.lettuce.cluster.refresh.adaptive` 默认是 false，`period` 默认是空。两个都不打开时，拓扑变化主要靠下一条命令的重定向。主从切换之后、下一条命令到来之前，连接可能还指着旧主。生产把 adaptive 打开，并设一个 30 秒量级的 period：

```yaml
spring:
  data:
    redis:
      lettuce:
        cluster:
          refresh:
            adaptive: true
            period: 30s
```

Lettuce 7 自身把自适应触发器改成了默认全开。用 Spring Boot 时以 Boot 装配出来的 `ClusterTopologyRefreshOptions` 为准，把这两项显式写进配置，不依赖客户端默认值。

单机上加锁是一条命令：`SET key token NX PX 毫秒`。token 是随机值。释放时只有值仍是自己的 token 才 `DEL`，用一段 Lua 比较再删。两条命令拆开做，会把别人刚拿到的锁删掉。

Redisson 的 `RLock.lock()` 不指定租约时会开看门狗，默认 30 秒，大约每 10 秒续一次，进程还活着就把锁延长。`tryLock(waitTime, leaseTime, unit)` 一旦写了 leaseTime，看门狗就不再续期，业务超过租约之后锁会消失，第二个人进得来。等锁用只带等待时间的那个重载：

```java
RLock lock = redisson.getLock("lock:stock-load:" + skuId);
if (!lock.tryLock(200, TimeUnit.MILLISECONDS)) {
    throw new BusyException();
}
try {
    loadFromDatabase(skuId);
} finally {
    if (lock.isHeldByCurrentThread()) {
        lock.unlock();
    }
}
```

`timeout` 是锁的寿命，业务必须在这之前结束，或者依赖看门狗。进程被杀死后续期也停了，锁会在 TTL 后释放。业务耗时和锁超时重叠时，两个人可能都以为自己持有锁，所以临界区再检查一次资源状态。`unlock` 只能由持有者调用，当前线程没持有就去解，会抛错，也会打乱别人的重入计数。

本地缓存挡在 Redis 前面。Caffeine 设 `maximumSize` 和 `expireAfterWrite`。每个 JVM 有自己的一份，失效不会自动广播。本地 TTL 用秒级，Redis TTL 用分钟级。没有失效通知时就靠短 TTL。要主动失效，就在更新后发一条 Redis Pub/Sub；Pub/Sub 不留存，进程刚启动时本地是空的，第一批请求打到 Redis。Redis 6 的客户端缓存可以在键变更时收到失效通知，Lettuce 能打开 tracking。

强一致的数据留在数据库里。缓存这条链路做到最终一致：先写库，事务提交成功后再删 Redis。删缓存放在 `afterCommit`，提交前删除会让并发的读把旧行又装回缓存。

```java
@Transactional(rollbackFor = Exception.class)
public void updateDetail(long id, Detail detail) {
    detailMapper.update(detail);
    TransactionSynchronizationManager.registerSynchronization(new TransactionSynchronization() {
        @Override
        public void afterCommit() {
            stringRedisTemplate.delete("detail:v3:" + id);
        }
    });
}
```

## 3. 计算机网络

### 客户端与差异

DNS 把名字解析成地址。JVM 有自己的缓存，`networkaddress.cache.ttl` 在安全策略里常被设成永远缓存成功的解析。Kubernetes 里 Pod 的 IP 会变，TTL 设成几十秒，失败的解析用一个更短的 negative TTL。操作系统的 `resolv.conf` 常见 `ndots:5`：名字里的点少于 5 个时，先拼上搜索域再问绝对名字。`mysql.xxx.com` 这种外部名字也会先走一遍搜索域，多几次 NXDOMAIN，延迟就加在每次新建连接上。集群内服务用服务名，集群外地址用完整域名。连接池把「解析加握手」摊到很多请求上。

Java 的 `InetAddress` 解析会挡住调用线程。虚拟线程在这里可以卸载；平台线程会真的堵住。不要在 Netty 的 EventLoop 上做同步解析。

Tomcat NIO 在这两级队列之上还有自己的限额。Acceptor 接受连接，Poller 用 `Selector` 等可读，工作线程执行请求。`server.tomcat.max-connections` 默认 8192，是 Poller 登记的连接上限。到了这个数，Acceptor 停下来，新的已完成连接堆在 accept 队列里。`accept-count` 默认 100，就是这份 backlog。`threads.max` 默认 200，是真正执行业务的平台线程数。连接可以远多于工作线程：多数连接停在等下一个 keep-alive 请求。工作线程打满之后，请求在 Tomcat 内部排队，客户端看到的是读超时。打开虚拟线程之后，`threads.max` 不再限制请求并发，上限回到 `max-connections`、Hikari 和下游的舱壁。

发送方实际能发出去的数据量取两个窗口里较小的那个。

流量控制保护接收方。接收方在 ACK 里通告 `rwnd`，大小是自己套接字缓冲还剩多少。缓冲满了就通告 0，发送方停住，之后用窗口探测（一个字节）问窗口有没有恢复。应用读得慢、Tomcat 工作线程或虚拟线程把字节堆在接收缓冲里，对端就会因为 `rwnd` 变成 0 而停发。这和连接数打满是两条线：一个是这条连接的接收缓冲，一个是文件描述符和线程。

接收方缓冲还很大、链路已经在丢包时，先被 `cwnd` 卡住。链路是空的、应用却不读 socket 时，先被 `rwnd` 卡住。

半开连接是一端已经重启，另一端还拿着旧连接去写。写才会发现 RST，只读的连接要靠超时或 keepalive。所以读超时是必须的。Hikari 的 `keepalive-time` 和 Lettuce 的命令超时都是在补这一层。

TCP 是字节流。一次 `read` 可能拿到半条消息，也可能拿到两条消息粘在一起。HTTP 用 `Content-Length` 或分块编码做帧边界，Tomcat 已经把帧拆好再交给 Spring。自己写的 Netty 协议要有长度字段或分隔符，`LengthFieldBasedFrameDecoder` 先拆帧，业务线程再处理完整消息。按一次 `channelRead` 当一条消息，就会在压力一大时解析错位。

Spring 6.1 的 `RestClient` 和 Spring Cloud OpenFeign 按进程持有一份，关闭时跟着上下文走。每次请求新建客户端会反复握手。超时拆开：连接超时短，读超时按这个接口的正常耗时加余量，从池里借连接的等待单独设。

```java
RestClient client = RestClient.builder()
    .requestFactory(factoryWith(Duration.ofMillis(200), Duration.ofSeconds(2)))
    .build();
```

均衡算法：轮询适合实例能力相近的无状态服务。最少连接适合请求耗时差很多的场景。一致性哈希按某个键把同一类请求送到同一台，缓存节点或有本地状态时用。权重用来把新版本慢慢放进来。Spring Cloud LoadBalancer 默认在实例列表上轮询，列表来自 DiscoveryClient，并有一份短缓存。

健康检查失败才摘除。检查要打应用的就绪接口，只探 TCP 端口会把还没加载完的进程放进轮询。Spring Boot 在 Kubernetes 里会自动打开 `/actuator/health/liveness` 和 `/actuator/health/readiness`。就绪组默认只包含应用是否启动完成，不包含数据库。要把数据库放进就绪，得显式加进健康组。这一段的探针细节在容器那一节。

通道按进程建一条，stub 从通道生成。`ManagedChannel` 的关闭跟在应用停机里做。截止时间用 `withDeadlineAfter`，写进 `grpc-timeout`，沿调用链往下传。每一跳看剩余时间，不够就返回 `DEADLINE_EXCEEDED`，不再往下调用。调用方没设截止时间时，服务端给一个自己的上限。

```java
ManagedChannel channel = ManagedChannelBuilder.forAddress("order", 50051)
    .usePlaintext()
    .build();
OrderGrpc.OrderBlockingStub stub = OrderGrpc.newBlockingStub(channel)
    .withDeadlineAfter(1, TimeUnit.SECONDS);
```

阻塞 stub 会占住调用线程。挂在虚拟线程上可以，挂在 Netty EventLoop 上不行。异步用 `newStub` 的 `StreamObserver`。

WebSocket 从一条 HTTP 请求升级，成功是 101，之后双方都可以发帧：文本、二进制、ping、pong、关闭。它适合聊天、协同编辑这种两边都要主动写的场景。认证放在升级请求的 Cookie 或 `Authorization` 里。令牌放在查询串里会进访问日志。Spring 用 `WebSocketHandler`，`afterConnectionEstablished` 里登记这条会话，`handleTextMessage` 里处理帧，`afterConnectionClosed` 里摘掉。

一条事件以空行结束。`id` 是续传位置，`event` 是类型，`data` 是正文。浏览器的 `EventSource` 只会发 GET，会带 Cookie，不会带 `Authorization`。断线后它自动重连，并带上 `Last-Event-ID`。Nginx 默认会缓冲响应，代理侧关掉缓冲，事件才能立刻到客户端。

## 4. 操作系统（Linux）与 JVM

Java 进程跑在这套机制上：虚拟内存、页缓存、调度、epoll、信号、cgroup。容器是同一套机制划出来的视图。JVM 在上面再加一层自己的线程、内存和安全点。

### 进程、线程与虚拟线程

进程有独立的地址空间、文件描述符表和 PID。线程共享地址空间，各自有栈和寄存器。创建成本从高到低是进程、平台线程、虚拟线程。隔离性反过来。

Java 21 之前，HotSpot 把每个 `java.lang.Thread` 映射成一条操作系统线程。阻塞在 `read`、锁或 `sleep` 上时，这条操作系统线程一起停。请求一多，线程栈（`-Xss` 默认大约 1MB）和上下文切换先成为成本。

Java 21 的虚拟线程（JEP 444）由 JVM 调度，挂在少量载体平台线程上。阻塞在 I/O、`park`、`ReentrantLock` 时，虚拟线程可以卸载，载体去跑别的虚拟线程。JDK 21 到 23，虚拟线程进入 `synchronized` 或执行 native 方法时会钉在载体上，载体被占住。JDK 24 的 JEP 491 让 `synchronized` 里也能卸载。native 方法和外部函数仍会钉住。Spring Boot 3.5 的文档因此建议虚拟线程跑在 Java 24 或更新的版本上。钉住不会让结果算错，会让大量虚拟线程退化成少量平台线程。

```yaml
spring:
  threads:
    virtual:
      enabled: true
  main:
    keep-alive: true
```

打开之后，Tomcat 用虚拟线程处理请求，`server.tomcat.threads.max` 不再决定并发。并发改由 `max-connections`、Hikari 的池、下游限流和 Redis 的慢命令决定。虚拟线程是守护线程。如果进程里只剩定时任务这种虚拟线程，JVM 会退出。`spring.main.keep-alive=true` 用来保住这种进程。Web 容器自己的接受线程通常已经能让进程留着。

不要把虚拟线程放进一个固定大小的平台线程池里排队，那就回到了平台线程的并发上限。CPU 密集的计算仍用有界的平台线程池，并行度按核数。请求线程上做压缩、加密、大循环，会占住载体。

`ForkJoinPool.commonPool` 和许多并行流的并行度来自 `Runtime.availableProcessors()`。容器的 CPU limit 会被折成这个数字，而且经常向上取整。limit 很小而 GC 线程、公共池按这个数字开，会把配额打满，进程被节流。用 `-XX:ActiveProcessorCount` 把 JVM 看到的核数收住。

线程状态要分两层。JVM 里是 `NEW`、`RUNNABLE`、`BLOCKED`（等监视器）、`WAITING`、`TIMED_WAITING`、`TERMINATED`。操作系统里 R 是可运行，S 是可中断睡眠，D 是不可中断睡眠（通常在等磁盘），Z 是僵尸。`jstack` 里的 `BLOCKED` 是在等 Java 监视器，`WAITING` 里的 `parking` 多半是在等 AQS 或线程池队列。load average 是可运行和不可中断睡眠的进程数的滑动平均，不等于 CPU 使用率。IO 堵住时 load 很高，CPU 可以很低。

### 可见性与锁

JMM 用 happens-before 规定什么时候一个线程的写入对另一个线程可见。同一线程里的程序顺序、监视器的解锁对随后加锁、`volatile` 写对随后的读、`start` 之前的写入对新建线程、`join` 返回之后对已退出线程的写入，这些关系都可以传递。没有这层关系的普通读写，另一个线程可以一直看见旧值，编译器和 CPU 也可以重排。

`volatile` 保证可见性和有序性。复合动作 `i++` 仍然会丢更新。64 位 HotSpot 上普通 `long` 的一次写通常已经是原子的；`volatile` 补的是跨线程能看见这次写。原子自增用 `AtomicLong`，或者在更高竞争下用 `LongAdder` 把计数拆到多个 cell，读的时候再加总。`LongAdder` 适合统计，不适合要把当前值当作下一个版本号的场景。

`synchronized` 在当代 JDK 里是轻量级锁加重锁。无竞争时用 CAS 把对象头指向栈上的锁记录。有竞争并且自旋等不到，就膨胀成对象监视器，线程进入内核态的等待队列。偏向锁在 JDK 15 默认关闭，后续版本把实现删掉了，撤销偏向所需的安全点在现代机器上不划算。监视器是 MESA 模型：一个入口集做互斥，一个等待集做 `wait` / `notify`。`wait` 必须发生在已经持有监视器的时候，被唤醒后要重新检查条件，用 `while` 包住。

`ReentrantLock` 在 Java 层用 AQS 做同样的互斥。AQS 用一个 `state` 和一条 CLH 队列，获取失败就 `park`，释放时 `unpark` 后继。独占模式是锁，共享模式是信号量、倒计时门闩和读写锁里的读。非公平锁新来的线程先 CAS 一次，失败再入队。公平锁先看队列里有没有人。可中断、可超时、多个 `Condition`，这三件事 `synchronized` 做不到。`tryLock` 拿不到就走降级，避免请求线程无限等。

读写锁把读和写拆开。多个读可以同时持有，写互斥。读多写少、临界区又比一次哈希查找长时才划算。`StampedLock` 的乐观读不加锁，读完用戳校验，中间有写就升级成悲观读。它不可重入，虚拟线程和一般业务代码里 `ReentrantReadWriteLock` 更不容易用错。

`Semaphore` 做舱壁：同时只放 n 个调用进入同一个下游。`CountDownLatch` 等一组任务做完。`CyclicBarrier` 等一组线程到齐再一起放行。请求路径上更常见的是信号量，门闩和栅栏多在离线并行里。

线程没有安全打断点。`interrupt` 只是把标志设上，并唤醒睡在 `sleep`、`wait`、`park` 上的线程。对方要在循环里看 `Thread.currentThread().isInterrupted()`，或者让阻塞调用抛 `InterruptedException`。捕获之后如果还要继续退出，把中断标志设回去。线程池里的任务吞掉中断，池就关不干净。

`ConcurrentHashMap` 在 JDK 8 里是一张桶数组，桶里是链表或红黑树。空桶用 CAS 放进头节点。桶上已经有节点时，锁住这个桶的头节点，只串行化这一个桶上的写入。`get` 不再加锁，靠节点上的 `volatile` 读到新值。链表长度达到 8 并且数组长度达到 64 时，这个桶变成红黑树；数组还小就先扩容。计数拆成 `baseCount` 加若干 `CounterCell`，和 `LongAdder` 同一思路，`mappingCount` 是近似值。key 和 value 都不能是 null。JDK 7 是默认 16 个 `Segment`，每个 Segment 一把锁，锁的粒度比一个桶粗。

`ThreadLocal` 的值存在每个线程自己的 `ThreadLocalMap` 里。`Entry` 的 key 是对 `ThreadLocal` 的弱引用，value 是强引用。`ThreadLocal` 对象没有别的强引用时，下一次 GC 会把 key 清掉，value 还挂在线程的 map 上，变成 key 为 null 的脏 entry。之后的 `get`、`set` 会顺手清掉一部分脏 entry，时机不由业务控制。线程池里的线程不退出，value 会一直留到有人清理。`static` 的 `ThreadLocal` 被类强引用，key 不会被清掉，不 `remove` 的后果是下一个任务读到上一个请求的值。两种情况都在 `finally` 里 `remove`。虚拟线程数量可以很大，每个虚拟线程一份 map 会把堆顶上去。Java 25 的 `ScopedValue` 是不可变的、有作用域的值，方法结束就解除绑定，适合请求 id 这种只往下传的数据。Spring 的事务同步、`RequestContextHolder`、MDC 仍然是 `ThreadLocal`。把任务提交到另一个池子时，MDC 不会跟着走，要用 `TaskDecorator` 把 MDC 拷进工作线程，执行完再清掉。

### 线程池

`ThreadPoolExecutor` 的规则是：工作线程数小于核心数就新建线程；否则把任务放进队列；队列满了并且线程数小于最大数，再新建线程；还放不下就拒绝。无界的 `LinkedBlockingQueue` 永远不会满，最大线程数没有机会生效。

| 工厂方法 | 实际形状 | 后果 |
| --- | --- | --- |
| `newFixedThreadPool` | 固定线程，无界队列 | 任务堆积把堆撑满 |
| `newCachedThreadPool` | 线程数几乎不封顶，`SynchronousQueue` | 任务一慢就创建大量平台线程 |
| `newSingleThreadExecutor` | 单线程，无界队列 | 顺序执行，队列仍能撑满内存 |

生产用有界队列，明确核心数、最大数、存活时间和拒绝策略。默认的 `AbortPolicy` 抛 `RejectedExecutionException`，调用方可以失败或降级。`CallerRunsPolicy` 把任务退回调用线程，形成反压；调用线程如果是 Netty EventLoop，就会把整个事件循环堵住，这种地方改成有界拒绝。

队列自己的约定要和池的策略分开看。`add` 在满的时候抛异常，`offer` 返回 false。`remove` 在空的时候抛异常，`poll` 返回 null，`take` 会堵住直到有元素。`ArrayBlockingQueue` 是有界数组，入队出队共用一把锁。`LinkedBlockingQueue` 不写容量时是无界的，读写可以各用一把锁，池如果用它，最大线程数就没有机会生效。`SynchronousQueue` 没有缓冲，放入的线程必须等到另一个线程把这个元素取走。缓存线程池用它来做到「来一个任务就尽量开一个线程」。请求路径上的池用有界的 `ArrayBlockingQueue`。

```java
ThreadPoolExecutor pool = new ThreadPoolExecutor(
    8, 8, 0L, TimeUnit.MILLISECONDS,
    new ArrayBlockingQueue<>(1000),
    new ThreadFactoryBuilder().setNameFormat("order-%d").build(),
    new ThreadPoolExecutor.AbortPolicy());
```

CPU 密集的池，线程数按核数。IO 密集并且仍用平台线程时，线程数可以大于核数，上限是下游连接池能承受的并发，再多只是在池里排队。队列长度按「平均处理时间 × 可接受的排队延迟」估。拒绝次数做成指标。

Tomcat 自己的 `TaskQueue` 改了 `offer` 的行为：当前线程都忙、线程数还没到 `maxThreads` 时，`offer` 返回 false，迫使池先把线程扩到 `maxThreads`，然后再把请求放进队列。JDK 标准池是先填队列再扩到最大线程。所以「Tomcat 线程数一直涨到 max、队列却很空」是它的策略，不是泄漏。打开虚拟线程之后，这条策略让位给虚拟线程调度。

停机用 `shutdown` 拒绝新任务，再 `awaitTermination` 等队列里的任务做完。`shutdownNow` 会 `interrupt` 正在跑的任务并返回还没开始的列表。`terminationGracePeriodSeconds` 要盖住这段等待。

### 类加载

加载一个类的顺序是：加载字节码、链接（验证、准备、解析）、初始化（执行 `<clinit>`）。初始化发生在第一次 `new`、第一次读静态字段、第一次调用静态方法，或者被反射主动触发。父类先于子类初始化。

双亲委派指的是每个类加载器只有一个 `parent`，`loadClass` 先交给 parent，parent 加载不了再自己 `findClass`。习惯叫双亲，结构上是一条父指针。启动类加载器加载 `java.base`，平台类加载器和应用程序类加载器往下排。Spring Boot 的可执行 jar 再挂一个 `LaunchedURLClassLoader` 去读 `BOOT-INF`。同一份类由同一个加载器加载，`java.lang.String` 就不会被应用目录里的同名类换掉。

自定义加载器覆写 `findClass`。覆写 `loadClass` 会把父委派拆掉。有两类场景故意不走这条默认路径。JDBC 的接口在平台加载器里，MySQL 驱动在应用加载器里，父加载器看不见子加载器的 jar，`ServiceLoader` 用线程上下文类加载器去加载驱动。Tomcat 的 WebappClassLoader 对 `WEB-INF` 里的类先查自己，让两个应用带不同版本的同一个库。Java 标准库仍然交给 parent。

类卸载发生在加载它的类加载器不再被引用之后。元空间涨、又降不下来，先看是不是在循环里 `new` 新的类加载器或动态生成类，而不是先把堆加大。

### 内存

每个进程有自己的虚拟地址空间。页表把虚拟页映射到物理页。缺页时内核分配物理页或从磁盘把文件页读进来。`free` 里的 available 才是还能给应用用的内存，buff/cache 里的页缓存可以回收。

页缓存是文件读写的中间层。`write` 返回只说明进了页缓存，`fsync` 才把脏页交给磁盘。数据库的提交要 fsync 日志。容器的可写层不适合放要保留的数据。

脏页由 `dirty_ratio` 和相关阈值控制。写得太猛时，进程会在 `balance_dirty_pages` 里停住。这和 InnoDB 刷脏页是同一类现象，一层在内核，一层在缓冲池。

JVM 的内存不止堆：

| 区域 | 谁在用 | 容器里怎么留 |
| --- | --- | --- |
| 堆 | 对象。JDK 9 起默认收集器是 G1 | `MaxRAMPercentage` 留出非堆 |
| 元空间 | 类元数据，在本地内存 | 类加载泄漏会涨到 `MaxMetaspaceSize` |
| 线程栈 | 每条平台线程一份，约 1MB | 线程数 × 栈 |
| 直接内存 | NIO `DirectByteBuffer`、Netty | 默认上限约等于堆上限，单独设 `MaxDirectMemorySize` |
| 代码缓存 | JIT 编译后的代码 | 一般几十到一两百 MB |

回收从 GC Roots 出发，标记还能走到的对象。走不到的对象才是垃圾。Roots 包括：虚拟机栈和本地方法栈里的引用、静态字段、JNI 全局引用、被 `synchronized` 持有的监视器对象。一次 Full GC 之后老年代还在涨，先查 Roots 上挂着的大对象（静态集合、线程池里的任务、未关闭的类加载器），再谈换收集器。

引用有四种强度。强引用是普通赋值，有它就回收不了。软引用要到内存紧张时才被回收，适合可重建的缓存。弱引用在下一次 GC 就回收，只要没有更强的引用还指着它；`ThreadLocalMap.Entry` 的 key、`WeakHashMap` 的 key 都是弱引用。虚引用拿不到对象本身，对象被回收时通过引用队列得到通知，直接内存的 `Cleaner` 走这条路径。

G1 把堆分成区，年轻代回收走复制，老年代用混合回收。超过区一半的对象当大对象直接进老年代。停顿目标用 `-XX:MaxGCPauseMillis`，默认 200 毫秒。分代 ZGC 从 JDK 21 可用，JDK 23 起选 ZGC 时默认就是分代，停顿通常在亚毫秒到几毫秒，代价是吞吐和内存开销。默认收集器仍然是 G1。先看停顿和分配速率，再决定要不要换收集器。

容器里 `-XX:+UseContainerSupport` 默认开启，JVM 把 cgroup 的内存上限当作物理内存。没写 `-Xmx` 时，`MaxRAMPercentage` 默认 25，2Gi 的 limit 只有大约 512Mi 的堆，其余堆增长发生在第一次流量到来时。`InitialRAMPercentage` 默认很低，堆会在运行中扩张。把两者设成同一个值，启动时就把堆稳定下来：

```text
java -XX:InitialRAMPercentage=70.0 -XX:MaxRAMPercentage=70.0 -XX:+ExitOnOutOfMemoryError -jar app.jar
```

`-XX:+HeapDumpOnOutOfMemoryError` 能留下现场，dump 要写到卷上，大堆的 dump 会拖慢退出、写满磁盘。`-XX:+ExitOnOutOfMemoryError` 让堆 OOM 时进程退出，kubelet 才能按重启策略拉起。没有这个开关时，一次堆 OOM 往往只是那条线程抛出 `OutOfMemoryError`，进程还在，存活探针仍然成功，服务已经在丢请求。

cgroup 的内存用尽由内核杀进程，退出码 137，Java 异常来不及抛。`dmesg` 或 Pod 状态里是 `OOMKilled`。直接内存耗尽的信息是 `Direct buffer memory`，元空间耗尽会写明 Metaspace。三种要对着不同的区域加容量或收泄漏，不能只加大堆。

交换分区会把匿名页换出内存。数据库、Redis 和 JVM 的机器关掉交换。`vm.swappiness` 调低只是减少换出倾向。容器节点同样关掉交换，否则内存限制和驱逐的判断会被交换搅乱。

JDK 默认不会把空出来的堆立刻还给操作系统。G1 会在空闲时归还一部分，RSS 仍然经常停在高位。按内存使用率做自动扩容时，阈值要按稳定后的 RSS 设，并且不要用「堆已用 / 堆上限」当扩容信号，那条曲线在 Full GC 之后也不会回到零。

### 磁盘、IO 与零拷贝

一次 IO 有五种历史模型。阻塞 IO：线程停在 read 上直到数据到。非阻塞 IO：没有数据就立刻返回。IO 复用：用 epoll 先等哪些 fd 就绪，再去读。信号驱动：就绪时发信号。异步 IO：内核完成后通知应用，Linux 上现在用的是 io_uring。

Java NIO 的 `Selector` 在 Linux 上是 epoll，默认水平触发：缓冲区里还有数据，下一次 `select` 仍会返回。Netty 的本地 epoll 传输可以用边沿触发，必须一直读到 `EAGAIN`。`AsynchronousSocketChannel` 这条 AIO 路径在 Linux 上没有成为 Netty 和 Tomcat 的选择。生产网络 IO 是 NIO：Tomcat 的 Poller、Netty 的 EventLoop。磁盘读写放进线程池，或者用支持 io_uring 的库。请求线程上对大文件做阻塞读写，会把平台线程或载体占住。

epoll 在 fd 很多时用事件回调，不用像 select 那样每次拷贝整张 fd 集合。Tomcat 和 Netty 都是一个或少数几个线程跑 selector，工作线程只处理已经就绪的请求。在 EventLoop 里做 JDBC 或 `Thread.sleep`，这条循环上的所有连接一起停。

零拷贝分两条。`FileChannel.transferTo` 走 `sendfile`，内核在页缓存和套接字之间拷贝，数据不进用户缓冲区。Kafka 把日志段发给消费者、Nginx 把静态文件发给客户端，走的是这条。`mmap` 把文件映射进地址空间，适合按页随机读，数据仍要从内核拷到套接字。应用自己 `read` 进堆再 `write` 出去，是两次多余的拷贝。大文件下载交给网关或对象存储，应用只签发地址。

inode 是文件的元数据，目录项把名字指到 inode。删除打开着的文件只是拿掉目录项，进程还握着 fd 时空间不会释放。日志切割之后，进程如果继续写已经删除的 fd，磁盘还在涨，`ls` 却看不到文件。Java 服务把日志打到 stdout，由容器运行时收集，避免自己管滚动和 fd。

文件描述符上限在 `/proc/<pid>/limits` 里。每个连接、每个打开的文件各占一个。`Too many open files` 先看是连接泄漏还是上限太低。Hikari、Lettuce、HttpClient 各有一份连接，泄漏时常表现为池在借新连接、旧连接没关。

### 信号和停机

`SIGTERM` 是请进程退出。JVM 收到后跑关闭钩子，Spring 在钩子里关闭上下文。`SIGKILL` 不能捕获。`SIGSTOP` 也不能捕获。容器停止先发 `SIGTERM`，宽限时间到了再 `SIGKILL`。

shell 形式的 `ENTRYPOINT java -jar app.jar` 会让 shell 成为 PID 1，信号打在 shell 上，JVM 收不到，最后被强杀，在途请求被掐断。用 exec 形式，让 `java` 成为 PID 1。需要在 PID 1 上收割僵尸时，用 `tini` 作为入口，再由它拉起 Java。

Spring Boot 3.4 起，嵌入式 Tomcat、Jetty、Reactor Netty、Undertow 默认优雅停机。上下文关闭的早期会停止接收新请求，已经进来的请求可以做完，时限是 `spring.lifecycle.timeout-per-shutdown-phase`，默认 30 秒。Tomcat 在网络层停止 accept。要回到旧行为，设 `server.shutdown=immediate`。3.3 及更早的默认是 immediate，要自己打开 graceful。IDE 停进程时如果发的是杀进程而不是 `SIGTERM`，看起来会像优雅停机没生效。

关闭顺序：先拒绝新请求，再等待已经进来的请求，然后关闭数据源、Redis、消息客户端，最后等待线程池。`@PreDestroy` 里关连接。钩子里只做通知，长时间的清理放在 Spring 的生命周期里，钩子有自己的时间预算。

### 看一台机器

| 现象 | 看什么 |
| --- | --- |
| CPU 打满还是在等 | `vmstat 1` 的 us、sy、id、wa、st。st 是被宿主机抢走的时间 |
| 哪个线程在用 | `top -H -p <pid>`，再把 tid 转成十六进制对 `jstack` |
| 堆和 GC | `jcmd <pid> GC.heap_info`，`jstat -gcutil`，JFR |
| 磁盘是否饱和 | `iostat -x 1` 的 await 和 `%util` |
| 连接堆在哪 | `ss -s`，`ss -tan` 按状态数 |
| 是不是被 OOM | Pod 的 `OOMKilled`，或 `dmesg` |
| 文件描述符 | `/proc/<pid>/limits` 和 `/proc/<pid>/fd` |
| 虚拟线程钉住 | JFR 里的 pinning 事件，或 `jcmd Thread.dump_to_file` |

`jcmd` 从进程内部工作，容器里一般不需要额外的 ptrace 权限。async-profiler 和 `perf` 需要更开的权限，排障时再加。`st` 持续大于 0，是 CPU 限额或邻居把时间抢走了。`wa` 高是在等磁盘。

### cgroup

cgroup 限制和统计一组进程的 CPU、内存、IO 和进程数。cgroup v2 是一棵统一的树。Kubernetes 的 requests 用来调度，limits 写成 cgroup 上限。CPU limit 是 `cpu.max` 里的配额，用完这个周期的配额，进程被节流。GC 和 JIT 需要突发的 CPU，配额太紧时停顿会变长，平均 CPU 可以看起来不高。被节流的时间在 `container_cpu_cfs_throttled_seconds_total` 里。内存 limit 是 `memory.max`，超了就 OOM。超内存是杀进程，超 CPU 是变慢。

namespace 划出进程能看见的资源：PID、挂载点、网络栈、主机名、用户、IPC。容器里的 PID 1 在宿主机上只是一个普通进程。Service 的 ClusterIP 是集群网络里的地址，由 kube-proxy 或 eBPF 转成 Pod IP。

---

## 5. 开发框架

框架负责把 HTTP 变成一次方法调用，并管好对象的创建、事务和生命周期。业务规则留在服务自己的模块里。这里以 Spring Boot 3 和 Spring MVC 为准。WebFlux 用于网关和长连接，JPA 用于管理端的简单模型。

### 容器怎么把应用拉起来

`SpringApplication.run` 创建环境，加载 `application.yaml`、环境变量和命令行，激活 profile，然后 `refresh` 应用上下文。

`refresh` 里和业务有关的顺序是：`BeanFactoryPostProcessor` 先改 Bean 定义，`ConfigurationClassPostProcessor` 解析 `@Configuration`、`@ComponentScan`、`@Import` 和自动配置；然后注册 `BeanPostProcessor`；最后预实例化单例。自动配置的清单在 `META-INF/spring/org.springframework.boot.autoconfigure.AutoConfiguration.imports`。条件注解决定要不要生效：`@ConditionalOnClass` 看依赖在不在，`@ConditionalOnMissingBean` 看用户有没有自己声明。用户自己声明的 `DataSource` 会让 Boot 的数据源自动配置退开。

`@SpringBootApplication` 是三件事：`@Configuration`、`@EnableAutoConfiguration`、`@ComponentScan`。扫描范围是启动类所在的包及其子包。启动类放在过窄的包里，别的模块的 `@Component` 不会进容器。

一个单例的生命周期：

1. 构造器注入。依赖在构造参数里声明，字段上的 `@Autowired` 是后手，测试和不可变对象都更差。
2. `BeanPostProcessor` 处理 `@Autowired`、`@Value`。
3. `Aware` 回调，例如拿到 `ApplicationContext`。
4. `@PostConstruct`，然后 `InitializingBean.afterPropertiesSet`。
5. `BeanPostProcessor` 的后置方法。AOP 代理经常在这一步包上去。
6. 使用。
7. 容器关闭时 `@PreDestroy`。

作用域默认单例，整个容器一份。`prototype` 每次取一次新建，不要把原型注入进单例的字段，那样只会在单例创建时拿一次。请求级状态放在方法参数、`ScopedValue` 或请求属性里，不放进单例的字段。

循环依赖在字段注入或 setter 注入的单例上才能解开。构造器循环依赖解不开，对象还没构造出来，没有引用可给对方。Spring Boot 2.6 起默认禁止循环依赖，`spring.main.allow-circular-references` 保持 false。下面这套缓存是允许环的时候容器在用的机制。

三个缓存分工不同：

| 缓存 | 放什么 |
| --- | --- |
| `singletonObjects` | 已经完成注入和初始化的单例 |
| `earlySingletonObjects` | 提前暴露过的对象。如果这个 Bean 需要 AOP，这里放的就是代理 |
| `singletonFactories` | 一个 `ObjectFactory`。被调用时才决定要不要做早期代理 |

A 的构造器已经执行完、属性还没填，容器先放一个工厂进去，再去创建 A 依赖的 B。B 反过来要 A 时，工厂调用 `getEarlyBeanReference`。这一步会跑 `SmartInstantiationAwareBeanPostProcessor`，需要代理就把代理放进 `earlySingletonObjects`，并把工厂删掉，保证只包装一次。B 拿到的是代理。A 稍后走正常的 `postProcessAfterInitialization` 时，发现自己已经被提前暴露过，最终注册进 `singletonObjects` 的必须是同一个对象。

只放两级、在构造完就把原始对象塞进缓存，B 会拿着没被代理的 A，事务和切面都不在这次调用上。工厂把「要不要代理」推迟到第一次被循环依赖用到的时候，提前暴露的对象和最终的单例才是同一个。没有循环依赖时，工厂不会被调用，代理仍在初始化之后的那一步创建。

之后如果又有一个 `BeanPostProcessor` 把 A 包成另一个对象，容器会启动失败：别的 Bean 已经注入了早期那个引用。这是拆环的信号，不是把 `allow-circular-references` 打开。

`BeanFactory` 是容器，`getBean` 从它里面拿对象。`FactoryBean` 是容器里的一个 Bean，负责生产另一个对象。`getBean("sqlSessionFactory")` 拿到的是 `getObject()` 的产物，`getBean("&sqlSessionFactory")` 才是 `FactoryBean` 自己。MyBatis 的 `SqlSessionFactoryBean`、每个 Mapper 接口对应的 `MapperFactoryBean` 都是这种生产方式：接口本身没有实现类，代理由工厂在 `getObject` 里造出来。

`@Autowired` 按类型装配。同一类型有多个 Bean 时，用 `@Primary` 或 `@Qualifier` 指定。`@Resource` 来自 JSR-250，默认把字段名当作 Bean 名字去找，找不到再按类型。`name` 写死了却没有同名 Bean，就直接失败，不再按类型兜底。构造器注入把依赖写在参数上，缺 Bean 在启动时就失败。

### 请求怎么走到方法

一条请求的路径是：Tomcat 读完 HTTP，过滤器链先走，然后进入 `DispatcherServlet`。`HandlerMapping` 按路径和方法找到处理器，`HandlerInterceptor.preHandle` 再走，`RequestMappingHandlerAdapter` 用参数解析器绑定路径、查询、头和正文，Bean Validation 在绑定之后校验，控制器方法运行，返回值处理器把对象写成 JSON，拦截器 `postHandle`，最后过滤器按相反顺序退出。

过滤器和拦截器的位置不同。过滤器是 Servlet 规范的，在 `DispatcherServlet` 之外，可以换掉请求和响应、可以不把请求交给 Spring。拦截器是 Spring 的，只有找到处理器之后才运行，能拿到 `HandlerMethod`。鉴权如果要挡住静态资源和健康检查以外的全部流量，放在过滤器里更靠外。只针对控制器的日志和权限，放拦截器。CORS 的过滤器放在靠外的位置，里面的错误响应才带得上跨域头。

`@ControllerAdvice` 按异常类型收口。业务异常带稳定的错误码，未捕获的异常统一成 500，日志里留栈，响应里不留栈。把内部异常的消息原样返回，会把 SQL 和路径暴露给调用方。校验失败是 400，正文里带字段位置。业务上的「这笔订单不属于这个用户」在方法里显式返回 403 或 404。

`@RequestBody` 的校验靠参数上的 `@Valid`。方法参数上的约束（`@RequestParam @Min(1)`）要在类上加 `@Validated` 才会生效。校验只证明形状合法，订单归属和状态机留在服务里。

配置用 `@ConfigurationProperties` 绑定，启动时校验一次，缺字段就起不来。`@Value` 散落在各处，缺了要到第一次用才发现。profile 用来切环境，业务开关进配置中心，不靠重新编译。

请求 id 从网关的头读进来，没有就自己生成，放进 MDC。日志格式里留 `%X{traceId}`。下游调用继续传这个头。trace 的 `traceparent` 由 Micrometer Tracing 或 OpenTelemetry 的注入器写，和业务自己的请求 id 可以是同一个值，也可以并存，日志里两个都打。

### 事务代理

`@Transactional` 由 Spring AOP 实现，默认是代理。Boot 里 `spring.aop.proxy-target-class` 默认为 true，优先用 CGLIB 代理类。调用必须从容器外面打到代理上，事务拦截器才会在方法前后开关事务。

下面这些情况里注解不会按你想的生效：

- 同一个类里的方法互相调用。`this.placeOrder()` 不经过代理。把事务方法挪到另一个 Bean，或者从 `ApplicationContext` 取代理再调。
- 方法不是 `public`。Spring 的事务属性源默认只看 public 方法。
- 类或方法是 `final`。CGLIB 生成不了子类覆盖。
- 对象不是容器创建的。`new OrderService()` 没有代理。
- 异常在方法内部被吃掉。代理看到的是正常返回，事务提交。
- 抛出的是受检异常。默认只在 `RuntimeException` 和 `Error` 上回滚。业务异常如果是受检的，要写 `rollbackFor = Exception.class`。
- 传播行为是 `NOT_SUPPORTED` 或 `SUPPORTS`，并且外面没有事务。方法里的 SQL 会自动提交。
- 多数据源时，注解绑的是其中一个事务管理器。另一个库的连接不在这个事务里。

传播行为决定要不要加入外层事务：

| 传播 | 行为 |
| --- | --- |
| `REQUIRED` | 有事务就加入，没有就新建。默认 |
| `REQUIRES_NEW` | 挂起外层，新建一个独立事务。内层提交对外层可见，外层回滚不会撤内层 |
| `NESTED` | 外层存在时建保存点。内层失败可以只滚到保存点 |
| `MANDATORY` | 必须已经在事务里，否则抛错 |
| `NEVER` | 必须没有事务 |

`REQUIRES_NEW` 会从池里再借一条连接。内层和外层再去锁同一批行，容易和自己死锁。它适合「操作日志必须留下，即便业务回滚」这种真正独立的写入。嵌套保存点仍是同一条连接、同一个数据库事务。

事务提交之后的动作放进 `TransactionSynchronization.afterCommit`，例如删缓存、通知一个内存里的监听器。`@TransactionalEventListener(phase = AFTER_COMMIT)` 是同一件事的注解形式。监听器如果再去发网络请求，失败了事务已经提交，要有补偿。不要在 `afterCommit` 里假设还能用刚才那条连接做新的写入，连接可能已经还回池。

只读事务 `readOnly = true` 让驱动声明只读，优化器可以少做一些写相关的准备。它不负责把语句送到副本。

JPA 的 `open-in-view` 在 Boot 里默认开着：整个请求期间占着一条连接，视图渲染时还能懒加载。JSON 接口把 `spring.jpa.open-in-view=false`，事务结束就还连接，懒加载在事务外直接失败，问题在测试里暴露。复杂 SQL 用 MyBatis 写在 Mapper 里。JPA 适合管理后台、字段和表差不多一一对应的模型。

### 和其他运行时的边界

Spring MVC 是一个请求一条线程（或一条虚拟线程），业务方法可以阻塞在 JDBC 上。Spring WebFlux 和 Gateway 跑在 Netty 上，少量 EventLoop 扛很多连接。在 Gateway 的过滤器里调用阻塞的 `RestTemplate` 或 JDBC，会把 EventLoop 占住，所有经过这条循环的请求一起等。网关里用 WebClient。业务服务保持 MVC。已经打开虚拟线程的 MVC 服务，用阻塞的 JDBC 和 RedisTemplate 是预期的写法。

`@Async` 把方法提交到另一个执行器，返回值是 `Future` 或 `CompletableFuture`。它同样依赖代理，自调用不生效。默认执行器在打开虚拟线程之后会换掉。队列仍要有界。必须做完的事放进消息队列，`@Async` 只用来做丢了也能接受的收尾。进程在任务跑完前被杀掉，这个任务就没了。

定时任务 `@Scheduled` 默认单线程执行器，上一个任务没完，下一个触发会被推迟。多个任务互相独立时指定调度器的池大小。集群里每个副本都会触发，必须加分布式锁、数据库唯一键，或者改成只在一个 Job 里跑。`fixedRate` 按开始时间算，任务超时会堆积；`fixedDelay` 按结束时间算。

### 测试和运行

接口测试用 `MockMvc` 或 `WebTestClient` 打控制器，不先起端口。`@WebMvcTest` 只装 MVC 这一层，依赖用 `@MockBean` 换成假的。数据库测试用 Testcontainers 起 MySQL，事务回滚让每个用例结束回到起点。Mapper 的 SQL 差异在集成测试里打真库，H2 的方言和 MySQL 对不齐的地方会漏。

本地用 Boot 的 devtools 或直接跑 main。生产关闭 devtools，镜像里不要带它。健康检查拆成存活和就绪，路径和 Kubernetes 探针那一节对上。访问日志打到 stdout。

---

## 6. 消息队列

### 客户端与差异

生产者只对交换机发，消费者只对队列收。队列没绑定交换机就收不到消息。Spring AMQP 的监听器默认自动确认：方法正常返回就 ack，抛异常就拒绝。`defaultRequeueRejected` 为 true 时，失败的消息会立刻回到队列头，毒消息把消费者占满。把它关掉，让消息按死信策略走，或者用重试拦截器做有限次退避再进死信。

publisher confirm 打开之后，Broker 接受消息才给回执。`spring.rabbitmq.publisher-confirm-type=correlated`，回调里按 correlation id 把发件箱那一行标成已发送。没开 confirm 时，`convertAndSend` 返回只说明写进了客户端缓冲区。队列不存在且设置了 mandatory 时，走 return 回调，发件箱那一行保持未发送。`publisher-returns` 要和 mandatory 一起开。

4.x 的部署里，NameServer 保存 Broker 路由，生产者先问 NameServer，再写到 Master Broker 上对应 topic 的队列。5.x 的新客户端走 gRPC，连 Proxy，由 Proxy 找 Broker。两套协议的语义相同，客户端不能混在同一个调用栈里假装互通。国内存量系统大量仍是 4.x 的 Remoting 客户端和 `rocketmq-spring-boot`。

同一笔订单的创建、支付、取消用同一个消息组（sharding key），Broker 把它们放进同一个队列。顺序监听器对一个队列同时只跑一个线程。并发监听器不做这个保证。顺序只在一个队列里成立。扩容之后，新的 key 才会落到新队列，旧 key 的顺序不会因为加了消费者就并行。

Spring Kafka 把 `enable.auto.commit` 关掉，用容器的确认模式。默认 `AckMode.BATCH` 是这一批监听器都返回之后再提交。处理到一半进程停了，这一批会再投。`MANUAL` 要在代码里调用 `Acknowledgment.acknowledge()`，提交发生在监听器返回之后。`MANUAL_IMMEDIATE` 在调用当时就提交。自动提交等于拉到就算消费完，处理失败也会往前走。

```java
@KafkaListener(topics = "order", groupId = "inventory")
public void onOrder(ConsumerRecord<String, String> record, Acknowledgment ack) {
    inventoryService.apply(record.value());
    ack.acknowledge();
}
```

两次 `poll` 的间隔有上限 `max.poll.interval.ms`。处理太慢会被踢出组，分区分给别人。一次 poll 的条数 `max.poll.records` 按处理速度设。监听器里再同步调一个慢下游，很容易超过这个间隔。

每个副本有自己的 LEO（log end offset），指向下一条要写入的位置，所以它是这条副本日志的末尾。HW（high watermark）是 leader 认为已经复制到全部 ISR 的偏移。消费者只能读到 HW 之前的消息。leader 的 LEO 已经往前走、消息也在 leader 的磁盘上，只要还有一个 ISR 的 LEO 没到这个位置，HW 就停在最慢的那个副本上，消费者读不到。跟随者的下一次 Fetch 才会把自己的进度告诉 leader，HW 的推进因此还要再等一轮拉取。这就是「副本盘上已经有了，消费端却看不到」。

`acks=0` 发出去就算成功。`acks=1` 只等 leader，就是异步复制。Java 客户端从 Kafka 3.0 起默认 `acks=all`、`enable.idempotence=true`，更早的默认是 `acks=1`，升级时核对旧的配置文件。`acks=all` 要等消息进入当前全部 ISR，也就是 HW 跨过这条消息，生产者才收到成功。幂等生产者用生产者 id 加分区内序列号，去掉同一个生产者会话里的重试重复。

每一任 leader 有递增的 leader epoch，日志记下这一任从哪个 offset 开始。旧 leader 回来后，先问新 leader 自己这一任到哪结束，截掉分叉点之后的尾巴，再把正确的数据拉回来。leader 切换时，新 leader 也会把自己日志里超过前任 HW 的部分截掉，和已经承诺给消费者的范围对齐。截掉的是从未对消费者可见的部分。

`acks=all` 的延迟取决于 ISR 里最慢的副本。下限设高了，ISR 一收缩写入就失败；设成 1，又会在只剩 leader 时确认成功。三副本大约是三倍的磁盘和复制带宽。一个分区的写入只打 leader，2.4 起消费者可以就近读 follower，热点分区的 leader 仍然是写入的压力点。扣款这类主题用三副本、`acks=all`、`min.insync.replicas=2`、关闭 unclean 选举。任意一台宕机，已确认的消息还在，其余副本仍能写入。

消费者处理成功但提交位点失败，仍会再投一次。Spring 的 `DefaultErrorHandler` 在重试耗尽后默认记下错误并跳过这条，位点继续向前。业务消息要配 `DeadLetterPublishingRecoverer`，把失败的记录发到死信主题，位点不要向前跳过这条。

## 7. Docker 与 Kubernetes

### 客户端与差异

基础镜像用 `eclipse-temurin:21-jre`，标签钉死小版本。JDK 24 以上跑虚拟线程时换成对应的 JRE。多阶段构建：第一阶段用 JDK 打包，第二阶段只留 JRE 和已经分层的内容。Spring Boot 的 jar 默认带 `layers.idx`，用 `java -Djarmode=layertools -jar app.jar extract` 拆成四层，变化少的放前面：

1. `dependencies`：正式版本的依赖。
2. `spring-boot-loader`：启动器。
3. `snapshot-dependencies`：快照依赖。
4. `application`：自己的类和资源。

改一行业务代码只让最后一层失效。3.2 起启动类是 `org.springframework.boot.loader.launch.JarLauncher`。3.1 及更早是 `org.springframework.boot.loader.JarLauncher`，写错包名容器会起不来。

```dockerfile
FROM eclipse-temurin:21-jre AS build
WORKDIR /src
COPY app.jar app.jar
RUN java -Djarmode=layertools -jar app.jar extract

FROM eclipse-temurin:21-jre
WORKDIR /app
RUN useradd --system --user-group --shell /usr/sbin/nologin app
COPY --from=build /src/dependencies/ ./
COPY --from=build /src/spring-boot-loader/ ./
COPY --from=build /src/snapshot-dependencies/ ./
COPY --from=build /src/application/ ./
USER app
EXPOSE 8080
ENTRYPOINT ["java", "-XX:InitialRAMPercentage=70.0", "-XX:MaxRAMPercentage=70.0", "-XX:+ExitOnOutOfMemoryError", "org.springframework.boot.loader.launch.JarLauncher"]
```

`USER` 放在入口前面，进程不要用 root。拷文件用 `COPY`。`ADD` 还会拉 URL、解压缩包，构建结果会跟着网络变，镜像里不用它。`EXPOSE` 只是文档，映射靠 `-p` 或 Service。exec 形式让 `java` 成为 PID 1，才能收到 `SIGTERM`。shell 形式会多一层 shell。`.dockerignore` 去掉 `.git`、`target`、本地 `.env`。镜像标签用 git 提交号。生产不用 `latest` 作为唯一标识。

日志打到 stdout。`/tmp` 在只读根文件系统上会让 Tomcat 解压失败，给 `/tmp` 挂一块 emptyDir。堆 dump 也写到这块盘上，避免写进可写层把节点磁盘打满。需要留存的上传文件进对象存储，不进容器磁盘。

Spring Boot 3.3 起可以用 CDS：训练跑一次，把类数据归档打进镜像，启动时 `-XX:SharedArchiveFile` 读它。启动探针的窗口能短一截。归档和 classpath 必须一致，依赖变了要重新训练。

配置进 ConfigMap，密钥进 Secret。密钥不写进镜像层，也不进 Git。只改 ConfigMap 不会重启容器，进程已经读进环境变量的值也不会变。需要整进程重载时，给 Pod 模板加一个配置摘要注解，摘要变了就滚动。`@ConfigurationProperties` 如果来自文件并且应用自己监听了变更，可以只重建客户端；数据源 URL 变了必须重建池，跟着滚动更稳妥。

磁盘快照是崩溃一致性，MySQL 可能正写着一页。库的备份仍用 `xtrabackup` 或带 GTID 的逻辑备份。非 root 用户要能写挂载点，Pod 的 `securityContext.fsGroup` 设成镜像里那个用户的组。

清单的一级字段是 `apiVersion`、`kind`、`metadata`、`spec`、`status`。Deployment 的 `selector` 和 Pod 模板标签一致。`status` 由控制面写。

JVM 加载类、Hikari 建连、本地缓存预热要几十秒。`startupProbe` 给足失败次数，过了启动阶段才开始存活探针。就绪探针失败只是从 Service 摘掉，不重启。存活探针打 `/actuator/health/liveness`，只判断进程还能不能恢复。就绪探针打 `/actuator/health/readiness`。

Spring Boot 在 Kubernetes 环境里会自动打开这两组探针。存活组默认只有存活状态，就绪组默认只有就绪状态，数据库、Redis 都不在里面。数据源抖动如果被放进存活组，kubelet 会把 Pod 全部重启。需要「库不通就不接流量」时，只把 `db` 加进就绪组：

```yaml
management:
  endpoint:
    health:
      group:
        readiness:
          include: readinessState,db
```

管理端口和业务端口分开时，探针可能打在一个仍然健康的管理端口上，业务端口已经接不了连接。`management.endpoint.health.probes.add-additional-paths=true` 会在业务端口暴露 `/livez` 和 `/readyz`。探针打业务端口。

```yaml
startupProbe:
  httpGet: { path: /actuator/health/liveness, port: 8080 }
  periodSeconds: 5
  failureThreshold: 30
readinessProbe:
  httpGet: { path: /actuator/health/readiness, port: 8080 }
  periodSeconds: 5
livenessProbe:
  httpGet: { path: /actuator/health/liveness, port: 8080 }
  periodSeconds: 10
```

内存按堆加上元空间、线程栈、直接内存和代码缓存估算，写进 `resources.requests` 和 `limits`。`MaxRAMPercentage=70` 时，limit 的大约三成留给非堆。200 条平台线程 × 1MB 栈就是 200MB。打开虚拟线程之后，载体线程接近核数，栈的总量小很多，直接内存和堆仍然要算。CPU 的 limit 会触发节流，G1 的停顿会变长。IO 型的 Java 服务把 CPU limit 设得明显高于 request，或者只设 request、用命名空间的 LimitRange 兜住上限。内存 limit 仍然要设。

HPA 看 CPU 时，进程经常在等 JDBC，CPU 很低但连接池已经满了。更有用的是正在处理的请求数、Tomcat 忙碌线程、Hikari 活跃连接和等待线程。这些做成自定义指标再交给 HPA。队列堆积用 KEDA 按 lag 扩消费者。堆使用率不适合当扩容信号，GC 之后已提交的堆也不会回到零。

Pod 进入 Terminating 之后，端点摘除和 `preStop` 并行发生。摘除要等 kube-proxy 或 eBPF 刷新，这段时间新请求还会进来。`preStop` 里先等几秒，再让 JVM 处理 `SIGTERM`。`terminationGracePeriodSeconds` 从停机流程开始算，到点还没退出就 `SIGKILL`。preStop 的等待加上 `timeout-per-shutdown-phase` 要小于这个值。默认宽限 30 秒，preStop 睡 10 秒、优雅停机再要 30 秒，就会在事务还没结束时被强杀。把宽限调到 45 秒或更长。

## 8. 微服务

### 客户端与差异

Java 进程之间有两条常用的调用方式。HTTP 加 JSON 用 Spring Cloud OpenFeign 或 `RestClient`，网关、外部伙伴和语言不同的调用方都走它。内部 Java 服务、调用频繁、要复用连接时用 Dubbo 3 的 Triple（基于 HTTP/2）。Dubbo 的应用级服务发现按应用注册，不再为每个接口拉一份地址列表。对外的 API 仍留在 HTTP。

- 超时：每次下游调用都有上限，连接、读、从池里借连接分开。Feign 的 `connectTimeout` 和 `readTimeout` 按客户端分别设，默认值往往比网关还长。
- 重试：有次数、有抖动，只打幂等接口。OpenFeign 自己的 `Retryer.Default` 会重试多次；Spring Cloud OpenFeign 的自动配置把它换成了 `NEVER_RETRY`。LoadBalancer 在 classpath 里有 spring-retry 时还可以换实例再试。重试会放大流量。
- 熔断：连续失败或慢调用比例过高之后暂时不再调用。半开时放少量探测。打开期间返回缓存里的旧数据，或一个明确的稍后再试。
- 舱壁：每个下游一份信号量或一份连接限额。支付慢只占满支付的额度，查询还剩自己的连接。
- 限流：在入口按用户和接口收住，在服务里按自己的容量再收一层。

Sentinel 把这些落成规则。流控看 QPS 或并发线程数，直接拒绝、预热或匀速排队。熔断看慢调用比例、错误比例或错误数，时间窗之后放一个探测。热点参数限流按商品 id 收住某一个 SKU。系统规则看 load、CPU、平均 RT。`@SentinelResource` 圈住一个方法，阻塞时走 `blockHandler`，业务异常走 `fallback`。两者要分开：限流是保护，业务失败是另一种返回。Sentinel 的计数默认在进程内，每个副本各算各的。入口限流放在网关，效果对所有副本同时生效。集群限流要单独的 token server。

Resilience4j 是另一套实现，Spring Cloud CircuitBreaker 可以包住它。网关的 `CircuitBreaker` 过滤器、业务里的 Sentinel，只留一套。两套同时计数，阈值会对不上。

```java
@FeignClient(name = "pay")
public interface PayClient {
    @PostMapping("/pay")
    PayResult pay(@RequestHeader("Idempotency-Key") String key, @RequestBody PayRequest body);
}
```

- 能放在一个库里的，就还是一个库、一个事务。拆服务不强制拆库。
- 发件箱加事件。订单事务提交后，库存服务消费事件再扣。中间有一段时间两边不一致，用对账补。
- Saga 是一串本地事务加补偿。编排式由一个协调者按步骤调用，失败了按相反顺序执行补偿。编舞式由每个服务发出事件，下一个服务自己接着做。补偿要做成幂等。Saga 没有隔离性：步骤之间别人能看见中间状态，业务上要用状态机把「支付中」「已取消」显式写出来。
- TCC 把每个资源分成 Try、Confirm、Cancel。Try 预留，Confirm 确认，Cancel 释放。隔离性比 Saga 好，三个阶段都要写。空回滚是 Cancel 比 Try 先到，Cancel 要能当成无事发生。悬挂是 Cancel 之后迟到的 Try，Try 要拒绝。每个阶段按事务 id 幂等。
- Seata 的 AT 模式在本地事务里记录前后镜像，写进同一库的 `undo_log`，提交时一起落盘。全局提交后异步删掉 undo。全局回滚时按 undo 补偿。TC 管全局锁和分支状态，TM 是 `@GlobalTransactional` 所在的进程，RM 是每个数据源上的代理。默认隔离下，别的事务能读到已经本地提交、全局还没完成的行。要挡住这种脏读，查询走 `SELECT FOR UPDATE` 去检查全局锁。AT 对 SQL 有限制，批量更新、多表和不支持的语句要改成 TCC 或不要放进全局事务。全局锁会把热点行的并发打下来。

两阶段提交让所有参与者先准备再提交。协调者在准备之后宕机，参与者会一直占着锁等它。跨服务的业务事务不用数据库的 XA 来包 HTTP。Seata AT 的两阶段是在应用层补镜像，和 InnoDB 内部 redo、binlog 的两阶段不是同一件事。

鉴权、限流、黑名单放在入口，每个服务就不用各写一份。Spring Cloud Gateway 跑在 WebFlux 上：

- 路由：按谓词转到哪个上游。上游是负载均衡的服务名 `lb://order`，或一个固定 URL。
- 谓词：路径、Host、方法、头、查询、权重、时间窗。不满足就不转发。
- 过滤器：去掉前缀、改写路径、加请求 id、限流、熔断。全局过滤器和路由过滤器按 `Ordered` 排。

令牌校验放在全局过滤器里。通过之后把用户 id 写进头，转发给下游。这个头在进入网关时先清掉，调用方自己带的同名头进不了内网。下游信任的是网关写的头，并且只接受来自网关网段的连接。网关做所有服务都要的事：TLS、限流、鉴权、请求 id、访问日志、转发。进程里留和这个资源有关的事：参数校验、这笔订单是不是这个用户的、幂等。网关不知道订单属主。

登录态有两种放法。

JWT 由登录服务签发，载荷里是用户 id、过期时间和一个 `jti`。RS256 用私钥签名，网关只放公钥，本地验签，不查库。验签通过就把用户 id 写进头。令牌在过期之前一直有效，改密码和踢下线都不会让已经发出的令牌失效。要立刻作废，把还没过期的 `jti` 放进 Redis 黑名单，TTL 设成令牌剩余寿命；或者 access token 只有几分钟，刷新时再查服务端的会话状态。黑名单让每个请求多一次 Redis 读。验签失败是 401。过期和在黑名单里也是 401，不把这两种和「没有权限」混成 403。

服务端会话是登录时生成随机 id，Redis 里存用户和权限，Cookie 或头里只放这个 id。网关每次用 id 取出用户。作废就是删掉这个 key，下一次请求立即失效。代价是每个请求都读 Redis，Redis 不可用时登录态一起不可用。网关对 Redis 超时要有明确失败，不能在查不到 key 时放行。

接入方多、网关要水平扩展、退出登录可以等到令牌过期，用 JWT。权限变更和踢人要马上生效，用服务端会话，或 JWT 加黑名单。下游不再验一遍令牌。能绕过网关直接打到 Pod 的调用，要在网络策略上关掉，而不是让每个服务再实现一套验签。

过滤器里不要调用阻塞客户端。Redis 限流用 Reactive 的 Lettuce。`RequestRateLimiter` 配 Redis 令牌桶时，按用户 id 做键，没有登录态时用 IP。只按 IP 会误伤出口地址相同的一群人。

限流算法按窗口的毛病来选。固定窗口在边界两侧各放进一整窗的量。滑动窗口把当前时间附近的计数加起来。令牌桶按速率补充令牌，允许短突发。漏桶按固定速率放行。分布式计数用 Redis Lua。单机内存里的计数每个副本各算各的。

Nacos 2 的客户端走 gRPC。HTTP 端口是 8848 时，客户端 gRPC 是 9848，服务端互相同步还要 9849。临时实例靠心跳，默认是临时的，走 Distro，偏 AP：少数节点不可达时注册仍可用，实例列表可能短暂不一致。持久实例走 Raft，偏 CP。配置数据走 Raft。注册用临时实例：心跳没了，服务器超时后摘掉。进程退出要反注册，杀进程时靠心跳超时兜底，这段时间调用方还会打到已经死的 IP，所以调用方自己的连接超时不能省。

配置的 Data Id 用「应用名-环境.后缀」。加载顺序是共享配置、扩展配置，最后是应用自己的 Data Id，后加载的覆盖先加载的。应用自己的配置优先级最高。命名空间或分组写错时读到空，进程带着默认值启动，故障会表现为连到了错误的库。`@RefreshScope` 在变更时重建 Bean。`@ConfigurationProperties` 可以被重新绑定。已经建立的 Hikari 池不会因为配置文本变了就自动换主机，换地址要重建数据源或滚动。回调里解析失败就保持旧配置。

## 9. 分布式理论

### 客户端与差异

etcd、Nacos 里的持久实例和配置是 CP：没有多数派就不提交。Nacos 的临时实例和 Redis 集群在部分槽位上的继续服务更靠近 AP。分区恢复之后要有合并规则。

## 10. 系统设计

### 客户端与差异

id 在单库里用自增主键。要在应用里生成时用雪花 id，机器号用租约。时钟回拨时拒绝发号。

```java
DefaultRedisScript<Long> script = new DefaultRedisScript<>();
script.setScriptText(DECR_IF_POSITIVE);
script.setResultType(Long.class);
Long left = stringRedisTemplate.execute(script, List.of("stock:" + skuId));
```

有人绕过接口直接改库时，缓存不会跟着变。Canal 伪装成 MySQL 的副本去拉 binlog。MySQL 要 `binlog_format=ROW`、`binlog_row_image=FULL`，账号有复制权限，`server_id` 不和现有副本冲突。位点要自己存，断线从位点续上。也可以让 Canal 把变更推进 Kafka，应用只做消费者。解析到库存或价格变更后删缓存。这件事放在订阅进程里，不放在下单请求里。

## 11. 可观测性

### 客户端与差异

请求 id 放在 MDC 里。Micrometer Tracing 会把当前 span 的 trace_id 放进 MDC，日志平台才能从一条错误跳到整条追踪。异步线程和线程池要靠 `TaskDecorator` 把 MDC 拷过去。异常用带异常参数的 `error` 留下栈，栈在日志系统里，不在 HTTP 响应里。

异步 Appender 的队列满了可以阻塞或丢弃。`neverBlock=true` 会丢日志。审计类日志用同步写出，或者队列满了就阻塞调用方。进程被 `SIGKILL` 时，队列里还没刷出的行会丢。

指标是可聚合的数字。Micrometer 是门面，Prometheus 注册表把它们暴露在 `/actuator/prometheus`。三种类型就够用：

- Counter 只增。请求数、错误数。看速率用 `rate()`，看增长用 `increase()`。
- Gauge 可升可降。正在处理的请求数、Hikari 活跃连接、队列长度。
- Timer 观察耗时。分位用 Prometheus 的 `histogram_quantile`。要跨副本聚合，就打开 `publishPercentileHistogram`。客户端自己算的分位（`publishPercentiles`）不能在服务端相加，副本一多就失真。

Boot 的 HTTP 计时器只知道路由慢，不知道慢在下游还是慢在池。补上 Hikari 等待时间、Redis 命令超时次数、发件箱堆积行数、Lua 返回的售罄次数。JVM 的堆、GC 停顿、线程数用 Micrometer 的 JVM 绑定，和 cgroup 的内存、CPU 节流放在同一张图上。堆很满而 cgroup 还空，是 `MaxRAMPercentage` 设小了。cgroup 先 OOM 而堆还空，是直接内存或线程栈。

采集路径不要和业务抢同一个端口上的重活。Prometheus 拉取 `/actuator/prometheus` 的间隔按 15 秒到 1 分钟。管理端点和业务端点的认证分开，指标端口不对公网开放。

Spring Boot 3 用 Micrometer Tracing，不再使用 Spring Cloud Sleuth。桥可以是 OpenTelemetry，也可以是 Brave。采样概率是 `management.tracing.sampling.probability`，默认 0.1。上游已经采样时，下游跟着采样。导出到进程外的 OpenTelemetry Collector，应用不直接对后端的地址负责。

另一种接法是挂 OpenTelemetry 或 SkyWalking 的 Java agent，`-javaagent` 在启动时织入 JDBC、HTTP 和 Redis。agent 和 Micrometer Tracing 一起开，同一条调用会出现两份 span。选一个。国内存量系统里 SkyWalking 的 agent 仍然常见，新系统更常见的是 OTel agent 或 Micrometer Tracing。两个 agent 不要同时挂。

每个告警带一个下一步：看哪张仪表盘，先查哪个下游。就绪失败和存活重启分开告，前者是依赖，后者是进程自己。`OOMKilled` 和 Java 堆 OOM 分开告，对应的动作一个是加内存或查泄漏，一个是看堆 dump 和 `MaxRAMPercentage`。

然后看饱和。Hikari 活跃连接和等待线程、Tomcat 或虚拟线程的堆积、正在处理的请求数。池等待升高，请求堆在应用里，原因在池子后面的数据库、Redis 或下游。

线程堆在哪，用 `jstack` 或 `jcmd Thread.dump_to_file`。大量 `BLOCKED` 在等同一把监视器，是锁。大量 `WAITING` 在 `parking`，多半是池或 RPC。GC 停顿和堆占用放在同一张图上：停顿长而 cgroup 内存还空，是堆里的 GC；退出码 137 且原因是 OOMKilled，是 cgroup。`container_cpu_cfs_throttled_seconds_total` 在涨，同时延迟升高，是 CPU limit 在节流。

## 12. 云平台

### 客户端与差异

JVM 参数放在环境变量 `JDK_JAVA_OPTIONS` 或入口命令里，和业务配置分开，避免一次改配置把堆参数冲掉。

池里失效的连接要新建，不能继续用切走之前的那几条。

## 13. 安全底线

### 客户端与差异

MyBatis 的 `#{}` 是预编译参数，驱动负责绑定。`${}` 是字符串拼接，只用于已经白名单校验过的列名、表名，不能接用户输入。`IN` 列表用 `<foreach>` 配 `#{}`，不把一串 id 连成一段 SQL。

```java
Order order = orderMapper.selectByIdAndUser(orderId, userId);
if (order == null) {
    throw new ResponseStatusException(HttpStatus.NOT_FOUND);
}
```

密码只存单向哈希。`PasswordEncoder` 用 bcrypt 或 argon2，把一次校验调到几十毫秒。SHA-256、MD5 可以穷举，不能当密码哈希。校验用编码器的 `matches`，它按固定时间比较。

Actuator、交互式文档和默认管理端口在生产只对内网开放，和业务端口的认证分开。错误响应不带栈和 SQL。密钥用角色的临时凭证，不进镜像。

## 依据

与另外两份笔记相同的链接在 `00-通用机制.md` 的依据。这里只留这一语言的客户端和运行时。

- [HikariCP](https://github.com/brettwooldridge/HikariCP)，[MyBatis](https://mybatis.org/mybatis-3/zh_CN/index.html)
- [Spring 事务](https://docs.spring.io/spring-framework/reference/data-access/transaction.html)，[Spring MVC](https://docs.spring.io/spring-framework/reference/web/webmvc.html)
- [Spring Boot 3.4 发布说明](https://github.com/spring-projects/spring-boot/wiki/Spring-Boot-3.4-Release-Notes)（优雅停机改为默认），[优雅停机](https://docs.spring.io/spring-boot/reference/web/graceful-shutdown.html)，[虚拟线程](https://github.com/spring-projects/spring-boot/blob/v3.5.13/spring-boot-project/spring-boot-docs/src/docs/antora/modules/reference/pages/features/spring-application.adoc)，[Kubernetes 探针](https://docs.spring.io/spring-boot/reference/actuator/endpoints.html)
- [Lettuce 拓扑刷新](https://github.com/redis/lettuce/blob/master/src/main/java/io/lettuce/core/cluster/ClusterTopologyRefreshOptions.java)，Spring Boot 的 `spring.data.redis.lettuce.cluster.refresh` 默认不打开周期刷新
- [JEP 444 虚拟线程](https://openjdk.org/jeps/444)，[JEP 491](https://openjdk.org/jeps/491)（JDK 24，`synchronized` 不再钉住载体），[JEP 506 Scoped Values](https://openjdk.org/jeps/506)（JDK 25）
- [分层镜像与 JarLauncher](https://docs.spring.io/spring-boot/docs/3.2.x/reference/html/container-images.html)（3.2 起为 `org.springframework.boot.loader.launch.JarLauncher`）
- [ClassLoader](https://docs.oracle.com/en/java/javase/21/docs/api/java.base/java/lang/ClassLoader.html)
- [Kubernetes Pod 生命周期](https://kubernetes.io/docs/concepts/workloads/pods/pod-lifecycle/)，[持久卷](https://kubernetes.io/docs/concepts/storage/persistent-volumes/)
- [Sentinel](https://sentinelguard.io/zh-cn/docs/introduction.html)，[Seata AT](https://seata.apache.org/docs/dev/mode/at-mode/)
- [Nacos 2.x 端口](https://nacos.io/docs/latest/guide/admin/deployment/)
- [Micrometer Tracing](https://micrometer.io/docs/tracing)，[OpenTelemetry Java](https://opentelemetry.io/docs/languages/java/)
