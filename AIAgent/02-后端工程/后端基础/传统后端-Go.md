# 传统后端学习笔记（Go）

> 口径：2026-12-16。除第 4、5 章和依据外，公共部分在 `00-通用机制.md`。性质：阅读笔记。

一份 Go 服务从请求进入到数据落地的知识体系。业务数据以 MySQL 为准，Redis 承担缓存、计数和原子扣减，Elasticsearch 承担搜索，消息队列承担异步和削峰，网关承担入口的鉴权和限流，容器和 Kubernetes 负责交付。进程用 Gin 接请求，用 GORM 访问数据库，连接池是标准库的 `database/sql`。运行时的基线是 Go 1.27，Go 1.26 仍在支持窗口内。1.24 的 Swiss Table map、1.25 起按 cgroup 的 CPU limit 设置 `GOMAXPROCS`、1.26 起默认启用的 Green Tea GC，在这条基线上都已经是现状。1.27 起，具体类型上的方法可以再带自己的类型参数。

组件按仍在维护的线来写：MySQL 8.4、Redis 7、Gin、GORM、`go-sql-driver/mysql`、`go-redis` v9、`grpc-go`、`amqp091-go`、RocketMQ 5 的 `rocketmq-clients/golang`、Kafka 的 `franz-go`、NATS 的 `nats.go`、`nacos-sdk-go` v2、OpenTelemetry Go、Prometheus 的 `client_golang`。单机 MySQL 写满、查询又带不上分片键时，分布式 SQL 用 TiDB，驱动仍然是这条 MySQL 驱动。

一条写请求穿过这些层：

1. 连接在 Linux 上完成 TCP 握手。TLS 在 Ingress 结束，`net/http` 收到 HTTP/1.1。每个连接一个 goroutine 在读，每个请求再进处理函数，阻塞在网络上时让出线程。
2. 网关校验令牌、写入请求 id、按用户限流，再转到 Service。
3. Gin 的中间件把请求 id 放进 `context`，参数由绑定和校验器检查。
4. 库存、限购这类读改写在 Redis 里用 Lua 一次做完。
5. 订单行和发件箱行在同一个 MySQL 事务里提交。提交同时落 redo 和 binlog。
6. 事务提交之后，后台循环把发件箱推到队列。消费者建下游单据或更新搜索索引，按业务键幂等。
7. 日志、指标、trace 带同一个请求 id。副本挂了由 kubelet 拉起。Go 的内存软上限和 cgroup 内存耗尽是两种退出。

读请求先看进程内缓存，再看 Redis，最后查库并回填。强一致的读打主库。

下面先走完一次提交和一次读详情。

除第 4、5 章和依据外，公共部分在 `00-通用机制.md`，这里只留客户端差别。

开发流程、分布式理论和其余公共机制在 `00-通用机制.md`。这一份留下操作系统与 Go 运行时、Gin，以及各章的客户端差异：网络里的 gRPC 和 WebSocket/SSE，Kubernetes 的控制器，MySQL 的分库分表和 TiDB，消息队列的 JetStream，运行时的泛型。

---

## 一次请求

### 客户端与差异

连接池是 `database/sql`，上限参数叫 `MaxOpenConns`。空闲和寿命见 database/sql 那一节。

`ristretto` 做进程内短缓存。同一个键同时过期时用 `singleflight`。第一个调用取消会把等待者一起带成失败，截止时间取这批调用里最宽的那个。这把合并只在本进程里。

## 1. MySQL

### 客户端与差异

业务行存在 InnoDB 里。驱动负责连接、事务和 SQL。应用侧的入口是 GORM，底层池是 `database/sql`，驱动是 `go-sql-driver/mysql`。连接串形如 `user:pass@tcp(mysql:3306)/app?charset=utf8mb4&parseTime=true&loc=UTC&timeout=200ms&readTimeout=2s&writeTimeout=2s&rejectReadOnly=true`。MySQL 8 的库、表、连接都用 `utf8mb4`。名为 `utf8` 的字符集是 `utf8mb3` 的别名，最多三字节，生僻字和 emoji 会在写入时失败。

脏页写回数据文件之前会先写 doublewrite。一页 16KB，磁盘不一定一次写完，写到一半掉电，页就撕开了。redo 要应用在完整的页上。doublewrite 先把这批脏页顺序写到专门区域并 fsync，再写各自的数据页。恢复时页校验失败，就从这块区域把整页拷回来，再应用 redo。`innodb_doublewrite` 默认开着。

二级索引的页不在缓冲池里时，修改可以先记在 change buffer，等这页被读入或后台合并时再合进真正的页。唯一索引要立刻检查唯一性，用不上这条路径。缓冲池已经装得下工作集时，change buffer 帮不上忙。

GORM 和 `database/sql` 的占位符是 `?`。值由驱动绑定，不进 SQL 文本。用 `fmt.Sprintf` 把用户输入拼进字符串再交给 `Raw`，解析器看到的就是攻击者写的语句。

`id` 相同的是同一层，数字更大的子查询先执行。`select_type` 里 `SIMPLE` 是单表或简单连接，`PRIMARY` 是最外层，`SUBQUERY` 是标量子查询，`DERIVED` 是 `FROM` 里的子查询，会先落成临时表。`filtered` 是估算里还能留下的百分比。要看优化器比较了哪些代价，打开这一会话的 `optimizer_trace`，执行语句，再查 `information_schema.OPTIMIZER_TRACE`。

有索引的等值连接多是嵌套循环，被驱动表走索引，小表做驱动。`INNER JOIN` 里谁驱动看 `EXPLAIN`。没索引时，8.0 对大表连接经常改用哈希连接。`IN` 适合外表大、子查询结果小。`EXISTS` 适合外表小。两边连接列都有索引时，优化器常常把它们改写成连接。

同一个事务里如果先做了快照读，再做当前读，当前读仍可能看见并修改别人刚刚提交的新行。库存和余额用单条条件更新，不依赖先 `SELECT` 再在 Go 里减。

```go
err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
    res := tx.Exec(
        "UPDATE inventory SET stock = stock - 1 WHERE id = ? AND stock > 0",
        skuID,
    )
    if res.Error != nil {
        return res.Error
    }
    if res.RowsAffected == 0 {
        return errStockNotEnough
    }
    return nil
}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
```

死锁是两笔事务各自占着对方下一步需要的锁。InnoDB 检测到环之后回滚代价较小的那一笔。锁等待超时是 `innodb_lock_wait_timeout`（默认 50 秒）到了还没拿到锁。MySQL 错误码 1213 是死锁，1205 是锁等待超时。驱动把它们包成 `*mysql.MySQLError`，用 `errors.As` 取出 `Number` 再决定重试。

两条 `SELECT` 都成功。真正插入时两边互相等待。InnoDB 回滚其中一笔，应用看到 1213 后重试整笔事务，设次数上限和抖动。先插入、靠唯一键冲突去重，可以不先做这句 `FOR UPDATE`。范围更新按同一顺序加锁，例如都按主键从小到大。事务里只留必须原子的 SQL。HTTP、Redis 和发消息放在事务外面。行锁会一直占到提交，外部调用一慢，就挡住别人，也占着池里的一条连接。

GORM 的 `dbresolver` 插件可以按语句把读打到副本。只读标志本身不会把语句送到副本，路由要写在应用里。刚写完的查询继续走主库。`rejectReadOnly=true` 让驱动丢掉已经被切成只读的连接，故障转移后旧主变成从库时，池里的连接不会继续往上写。

### database/sql 与 GORM

`*sql.DB` 可以同时被很多 goroutine 使用，它就是池。`*sql.Tx`、`*sql.Conn`、`*sql.Rows` 不能并发使用。一个请求一个事务，请求结束就提交或回滚。把 `*sql.Tx` 放进全局，会把连接和事务串到下一次请求。

```go
sqlDB, err := gormDB.DB()
sqlDB.SetMaxOpenConns(20)
sqlDB.SetMaxIdleConns(20)
sqlDB.SetConnMaxLifetime(25 * time.Minute)
sqlDB.SetConnMaxIdleTime(5 * time.Minute)
```

`SetMaxOpenConns` 的默认是 0，表示不限制。流量一上来会把 `max_connections` 打满。`SetMaxIdleConns` 的默认是 2。只把最大连接设成 20、空闲仍留 2 时，突发过后多出来的连接被关掉，下一波又重新握手。生产把两者设成同一个数，再用空闲时间把长时间不用的连接收掉。

池子借光之后，后来的 goroutine 堵在借连接上，直到有连接归还，或者它带着的 `context` 被取消。标准库没有单独的「借连接超时」。处理函数如果拿 `context.Background()` 去查库，池空了就会一直等。请求的 `context` 就是这道预算，要短于网关超时。`DB.Stats` 里的 `WaitCount`、`WaitDuration`、`InUse` 做成指标。总数是副本数 × `MaxOpenConns`，要小于 `max_connections` 的八成左右。Go 服务一个容器一个进程，没有多 worker 再乘一次。

`SetConnMaxLifetime` 必须短于数据库 `wait_timeout`、云负载均衡和防火墙的空闲断开时间，并留出几分钟余量。池子不会在借出前主动 ping。空闲连接被对端掐掉之后，下一次使用如果驱动返回 `driver.ErrBadConn`，`database/sql` 会丢掉这条连接再换一条，但只在语句还没真正发出去的时候。已经发出去的语句超时，结果不确定，不能靠换连接再执行一遍。

`parseTime=true` 把 `DATE` 和 `DATETIME` 扫进 `time.Time`。`loc=UTC` 把会话时区固定住，容器的本地时区一变，扫出来的时刻不会跟着漂。`timeout`、`readTimeout`、`writeTimeout` 是驱动自己的拨号和读写截止时间，和 `context` 一起生效，以先到的为准。

占位符默认走预处理。`interpolateParams=true` 改成驱动在客户端转义后拼进 SQL，用在不支持预处理的代理上。业务代码两边都写 `?`，不自己拼值。预处理语句挂在连接上，不同 SQL 太多会顶到 `max_prepared_stmt_count`。GORM 的 `PrepareStmt: true` 会在进程里缓存预处理语句，代理不支持时不要开。

GORM 对单条 `Create`、`Update`、`Delete` 默认再包一层事务：`BEGIN`、语句、`COMMIT`。多一次往返，也多占一会儿连接。初始化时 `SkipDefaultTransaction: true`，单条写入不再隐式开事务；真正要原子的几条语句用 `Transaction` 显式包住。

`*gorm.DB` 初始化之后可以共享。请求里用 `WithContext` 拿出带截止时间的会话，取消才能传到驱动。在全局的 `*gorm.DB` 上改语句状态，会串到别的请求。`Rows` 必须 `Close`，循环之后还要看 `rows.Err()`。

列表接口避免 N+1。`Preload` 是主查询之后按外键一次 `IN`。`Joins` 适合多对一、只要关联表少数几列的情况。循环里对每行 `First` 会把一次列表变成几百次查询。事务里的对象没有身份映射，改了字段要自己 `Save` 或 `Updates`，不会在提交时自动把改过的字段刷出去。

`Find` 找不到行不是错误，拿到的是空切片。`First` 找不到行会返回 `gorm.ErrRecordNotFound`。用 `errors.Is` 判断，不要比较错误字符串。

SQL 本身就是合同、表也不靠关联预加载时，用 sqlc：查询写在 SQL 文件里，生成带 `context` 的函数和具体结构体，参数仍然是 `?`，底层还是同一个 `*sql.DB`。没有 `Preload`，第二次查询就是你写出来的第二条 SQL。N+1 藏不住。迁移仍用 golang-migrate 或 goose，sqlc 不改表。一个服务选一种访问方式。GORM 的事务对象和 sqlc 的生成函数不要混在同一条业务路径上，连接和提交点会分成两套。

- 代理（Vitess、ShardingSphere-Proxy）对外说 MySQL 协议。应用拿普通连接串连代理，分片规则在代理上。
- 应用内分片：按分片键选择一个 `*sql.DB` 或一个 GORM 实例。少一跳网络，分片规则跟着应用发布。分片键不在查询里就要扇出到所有库。

### 分布式 SQL

分片键选不出来，或者一次写入经常要改多个分片时，把分片从应用里拿掉，换成一套仍说 MySQL 协议的分布式数据库。这条笔记展开 TiDB：SQL 层是 Go 写的，存储层是 TiKV，应用继续用 `go-sql-driver/mysql` 和 GORM，连接串指向 TiDB 服务器或前面的负载均衡，不在代码里做取模。

| 组件 | 做什么 |
| --- | --- |
| TiDB 服务器 | 无状态。解析、优化、生成分布式执行计划，自己不存行。可以水平加节点 |
| PD | 集群的元数据和调度。分配事务时间戳。至少三节点、奇数个 |
| TiKV | 行数据。一段左闭右开的 key 区间是一个 Region，默认三副本，副本之间走 Raft |
| TiFlash | 列存副本，给分析查询。订单的写入路径不经过它 |

一笔事务的时钟在 PD 上。开始时拿一个 `start_ts`，提交时再拿一个 `commit_ts`。时间戳是一个 int64：高位是物理时间的毫秒，低 18 位是这一毫秒里的逻辑计数，一毫秒最多大约 26 万个。PD 的领导者是这把钟的唯一分配点。每笔事务至少两次问 PD，再加上下面的两阶段提交。同一个机房里这是一小段固定开销；TiDB 和 PD 分在两个地域时，每笔订单都要付这个往返。

存储上的事务是 Percolator 的两阶段提交。TiDB 服务器是协调者。

1. 写入先留在这台 TiDB 的内存里。
2. 预写：变更按 Region 分组，发给各个 Region 的 leader。其中一个 key 是主键（primary）。
3. 主键带着 `commit_ts` 提交成功，事务就已经提交。这时可以给客户端返回成功。
4. 其余 key 的提交是异步的。协调者在这一步之前停了，后来的读取发现锁，就去看主键：主键提交了就把从键提交掉，主键回滚了就把从键清掉。

3.0.8 起，新建集群默认是悲观事务。`SELECT` 是快照读，读 `start_ts` 能看见的版本，不加锁。`UPDATE`、`DELETE`、`INSERT` 和 `SELECT FOR UPDATE` 是当前读：读最新已提交的版本，并在 TiKV 上落下悲观锁，锁要等 Raft 确认。别的事务改同一行会等这把锁。普通的 `SELECT` 走多版本，不会被这把锁堵住。乐观事务把冲突留到提交：预写时发现行在 `start_ts` 之后被别人提交过，整笔回滚。

TiDB 把隔离级别标成 `REPEATABLE READ`，实现是快照隔离。事务开始之后，别的事务提交的版本不会出现在这次快照里。它不拿 InnoDB 那种间隙锁。快照隔离允许写偏斜：两个事务各读各的快照，各自插入，提交时都以为自己没和对方冲突。悲观锁能挡住「两个人同时改同一行」，挡不住「两个人根据同一个快照插入本该互斥的两行」，这种互斥仍要数据库唯一键。同一笔悲观事务里，后面的 `SELECT FOR UPDATE` 看的是当前已提交版本，和开头那次快照读可以不一致。先快照读库存、再 `FOR UPDATE` 扣减，中间要以第二次读到的数为准。

3.0 起事务的自动重试默认关闭。冲突或等锁失败时，应用把整段事务重做，只重发最后一条语句会在一个已经回滚的事务上继续。乐观冲突的错误号是 `9007`。等锁超时会看到和 InnoDB 同类的 `1205`。打开数据库侧的自动重试有机会把隔离打穿，保持关闭。

```go
const attempts = 3

func place(ctx context.Context, db *gorm.DB, in Order) error {
    var err error
    for i := 0; i < attempts; i++ {
        err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
            return insertOrder(tx, in)
        })
        if err == nil || !retryable(err) {
            return err
        }
    }
    return err
}
```

`retryable` 只认写冲突和锁等待超时。唯一键冲突、参数错误重做也是同一个结果。

TiKV 可以把「锁还没走完 Raft apply」提前答复给 TiDB，锁的落盘异步完成，用来削掉悲观锁的一段延迟。这个窗口里 Region 的 leader 停了，语句已经往下走，锁可能没落上。业务把「语句返回」当成「多数派已经拿着这把锁」，就会在这个窗口里判错。真正要互斥的不变量仍然落在唯一键或主键提交上。

单行上限 6MB。单笔事务默认不超过 100MB（`txn-total-size-limit`，配置上限可以放到 1TB），TiDB 进程的内存会涨到事务体积的两三倍。批量导入拆成多笔。4.0 之前还有单事务 30 万个键值对的限制，这个条数限制已经去掉，体积限制还在。GORM 默认给单条写入再包一层事务，在这里每一层都是一次 TSO 加一次两阶段提交，`SkipDefaultTransaction` 仍然要开。

自增主键在单个 TiDB 服务器上递增，全局唯一，跨服务器不是一把连续的序列，也不能假设下一号是 `max(id)+1`。连续的主键会打在同一个 Region 的 leader 上，写热点在 Raft 上，不在 InnoDB 的页锁上。把热点拆开用 `BIGINT AUTO_RANDOM`，或者继续用前面的雪花 id。默认的读写都在 Region leader 上。一个 SKU 的库存行无论集群有多少节点，仍然只有一个 leader。秒杀的扣减还是 Redis 里的 Lua，不是把热点行交给 TiDB 就水平扩展了。

外键从 6.6 起支持，8.5 起一般可用。悲观事务里检查父行，相当于对父行做 `SELECT FOR UPDATE`。子表高并发都引用同一父行时，锁会堆在这一行上。订单这种路径的参照完整性放在服务里校验，热表不靠外键串行。

CockroachDB 是另一条分布式 SQL：协议是 PostgreSQL，驱动换成 `pgx`，时钟用混合逻辑钟，默认隔离是可串行化。这套笔记的驱动和 SQL 方言是 MySQL，接入不换协议时走 TiDB。

## 2. Redis 与缓存

### 客户端与差异

go-redis 把多个 goroutine 的命令写进连接池里的连接。Redis 服务端仍是单线程执行。`BLPOP` 这类阻塞命令会占住一条连接，池的大小要按阻塞调用单独留。`Watch` 需要一条独占连接，用 `TxPipelined` 或连接上的事务，不要和别的命令混在从池里借来的短连接上碰运气。

超时要拆开。`DialTimeout` 管握手，`ReadTimeout` 和 `WriteTimeout` 管一条命令的读写。当前 v9 把读写超时的默认从 3 秒改成了 5 秒，重试退避的默认也变过。生产把这些数写进配置，不依赖库的默认。超时后这条命令的结果不确定，服务器可能已经执行了 `INCR`。扣库存靠 Lua 的返回值判断，超时就用请求 id 再查一次。

`MaxRetries` 的默认是 3。字段写成 0 仍然是默认 3，要关掉必须写成 -1。重试发生在超时和连接错误上，非幂等的写会被多执行一次。扣减和发号把重试关掉，读可以留少量重试和抖动。

管道把多条命令一次写出。`Pipeline` 不包 `MULTI`/`EXEC`，某一条失败，其他命令仍然执行。`TxPipelined` 才包事务。Redis 事务没有回滚。管道和事务都做不到「先读再按结果写」的原子。这种读改写用 Lua。`Watch` 加上事务是乐观锁，写之前键变了就整事务失败，由客户端重试。Lua 在主线程上原子执行，脚本里不要写循环去扫大集合。

`PoolSize` 的默认是 `10 * GOMAXPROCS`。它是池里连接的基线，不是硬顶。`MaxActiveConns` 默认 0，忙的时候还会超出 `PoolSize` 继续建连接。集群客户端对每个节点各有一份池，总连接约是节点数乘以单节点上限，再乘副本数。这个积要小于 `maxclients` 的八成。`PoolTimeout` 默认是读超时再加 1 秒，池空了等到这个时间就返回错误，调用方要把它和「键不存在」分开。

```go
rdb := redis.NewClient(&redis.Options{
    Addr:         "redis:6379",
    DialTimeout:  200 * time.Millisecond,
    ReadTimeout:  200 * time.Millisecond,
    WriteTimeout: 200 * time.Millisecond,
    PoolSize:     20,
    MaxActiveConns: 20,
    PoolTimeout:  200 * time.Millisecond,
    ConnMaxIdleTime: 5 * time.Minute,
    MaxRetries:   -1,
})
```

`MONITOR` 会把每条命令打出来，生产上会把主线程拖慢。热 key 在代理或业务侧对 key 打点。

集群客户端收到 `MOVED` 会更新槽表并跳到持有该槽的节点，`ASK` 只对这一次请求临时跳转。新版本把集群状态的周期刷新默认拉长到了 60 秒，更早是 10 秒。主从切换之后、下一条重定向到来之前，连接可能还指着旧主。刷新间隔显式写成 10 到 30 秒这一档，地址不写死成某一台。

哨兵监视主节点。quorum 是多少个哨兵同意才算主失效，一般是哨兵数的一半加一。真正执行故障转移还要有多数哨兵可达。客户端用 `NewFailoverClient`，地址写哨兵，不写死某一台主。故障切换有几秒到十几秒不可写。从节点复制有延迟。扣减、锁、限购走主节点。

单机上加锁是一条命令：`SET key token NX PX 毫秒`。token 是随机值。`SetNX` 的过期时间必须大于 0，才会带上 TTL。传 0 时命令不设过期，进程死后锁还在。释放时只有值仍是自己的 token 才 `DEL`，用一段 Lua 比较再删。两条命令拆开做，会把别人刚拿到的锁删掉。

```go
ok, err := rdb.SetNX(ctx, key, token, 10*time.Second).Result()
if err != nil || !ok {
    return errBusy
}
defer rdb.Eval(ctx, unlockScript, []string{key}, token)
```

```lua
if redis.call("GET", KEYS[1]) == ARGV[1] then
    return redis.call("DEL", KEYS[1])
end
return 0
```

业务必须在 TTL 之前结束。需要续期时，用同一段「先比对 token 再 `PEXPIRE`」的 Lua，由持有者的 goroutine 周期调用。进程被杀死后续期也停了，锁会在 TTL 后释放。`context` 取消不能自动释放锁，释放放在 `defer` 里，并且用一个不受请求取消影响的短 context，避免请求一断就把 Lua 也取消掉、锁一直留到 TTL。

业务耗时和锁超时重叠时，两个人可能都以为自己持有锁，所以临界区再检查一次资源状态。主从切换时锁可能丢：写在主上，还没复制到从，主挂了，新主没有这把锁。看门狗用的是 Redis 服务器的过期时间，客户端时钟跳了不会直接让这把锁提前过期。多主投票的 Redlock 要求多个独立主节点、时钟偏差有上界、实例会在超时后放锁。网络延迟和时钟跳变会破坏这些假设。

只比对 token 也挡不住「锁过期之后，原持有者还在往下写」。它醒过来时锁已经属于别人，它仍把后面的数据库更新发出去。资源侧要再认一个只增不减的 fencing token：每次成功加锁发一个更大的序号，写入时带上，序号更小的写入直接拒绝。etcd 选主里的 revision 就是这种序号。数据库行上的版本号也能当。库存扣减用 Lua 直接改数字。锁只包住「从数据库装载库存进缓存」这种重建过程。真正不能丢的互斥，用数据库唯一键或行锁。

本地缓存挡在 Redis 前面。进程内用 ristretto 这类带准入的缓存，设最大条数和 TTL。每个进程有自己的一份，失效不会自动广播。本地 TTL 用秒级，Redis TTL 用分钟级。没有失效通知时就靠短 TTL。要主动失效，就在更新后发一条 Redis Pub/Sub；Pub/Sub 不留存，进程刚启动时本地是空的，第一批请求打到 Redis。Redis 6 的客户端缓存可以在键变更时收到失效通知，go-redis 能打开 tracking。

强一致的数据留在数据库里。缓存这条链路做到最终一致：先写库，事务提交成功后再删 Redis。提交前删除会让并发的读把旧行又装回缓存。GORM 的事务回调放在函数返回 `nil`、事务已经提交之后；函数里中途删缓存，回滚了缓存也已经被删掉。

```go
err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
    if err := tx.Model(&Detail{}).Where("id = ?", id).Updates(detail).Error; err != nil {
        return err
    }
    return nil
})
if err != nil {
    return err
}
_ = rdb.Del(context.Background(), "detail:v3:"+id).Err()
```

多副本各自回源时，同一个冷 key 会把数据库打 N 次。groupcache 的做法是两层合在一起：一致性哈希决定这个 key 归哪一台，归它的那台用 `singleflight` 只回源一次，别的副本向这台要。它按容量淘汰，不靠 TTL，适合算完就不变的派生数据。商品详情这种会改的对象仍用带版本的短 TTL。热点 key 还是会打在负责它的那一台上，秒杀的写不走这条路径。

## 3. 计算机网络

### 客户端与差异

DNS 把名字解析成地址。纯 Go 的解析器（`CGO_ENABLED=0` 时就是它）按自己的方式读 `resolv.conf`，不走 cgo 那条 glibc 解析。Kubernetes 里 Pod 的 `resolv.conf` 常见 `ndots:5`：名字里的点少于 5 个时，先拼上搜索域再问绝对名字。`mysql.xxx.com` 这种外部名字也会先走一遍搜索域，多几次 NXDOMAIN，延迟就加在每次新建连接上。集群内服务用服务名，集群外地址用完整域名。连接池把「解析加握手」摊到很多请求上。

`net.Resolver` 的同步解析会堵住当前 goroutine。堵在网络上时，运行时的网络轮询器会把这个 goroutine 停住，线程可以去跑别的 goroutine。不要在持有 runtime 锁的地方做解析。自己写的解析要带 `context`。

`net/http` 在 accept 循环里每接受一条连接就启动一个 goroutine。这个 goroutine 负责读请求、调用 `Handler`、写响应。HTTP/1.1 上，一条连接同时只处理一个请求，下一个请求要等这一次响应写完。并发来自连接数和这些 goroutine，没有 Tomcat 那种固定的工作线程上限。上限在后面：`database/sql` 的池、下游的连接数、自己加的信号量。accept 队列堆高，说明这个进程接受连接的速度跟不上，先看是不是卡在启动，或者机器已经在节流。

发送方实际能发出去的数据量取拥塞窗口和接收窗口里较小的那个。

流量控制保护接收方。接收方在 ACK 里通告 `rwnd`。缓冲满了就通告 0，发送方停住，之后用窗口探测问窗口有没有恢复。应用读得慢、响应体堆在写缓冲里，对端就会因为 `rwnd` 变成 0 而停发。

TCP 是字节流。一次 `Read` 可能拿到半条消息，也可能拿到两条消息粘在一起。HTTP 用 `Content-Length` 或分块编码做帧边界，`net/http` 已经把帧拆好再交给 `Handler`。自己写的协议要有长度字段或分隔符，先攒够一帧再交给业务。按一次 `Read` 当一条消息，就会在压力一大时解析错位。`bufio.Scanner` 默认的单行上限是 64KB，超过会直接报错，长行要换缓冲或者改用长度前缀。

`context` 取消不会自动打断一次已经堵在 `net.Conn.Read` 上的调用。`net/http` 和数据库驱动在取消时会把截止时间拨到过去，`SetReadDeadline` 对正在进行的读也生效，读才会带着 `os.ErrDeadlineExceeded` 返回。自己握着的连接要做同样的事：`context.AfterFunc` 里把读截止时间设成 `time.Now()`，读返回之后如果取消已经发生，再把截止时间清掉，避免这条连接上之后的读都立刻超时。只 `select` `ctx.Done()`、不拨截止时间，goroutine 会一直停在内核里。

`http.Server` 的超时默认全是 0，也就是不限制。慢客户端可以一直占着连接和 goroutine。四个字段分开设：

| 字段 | 管什么 |
| --- | --- |
| `ReadHeaderTimeout` | 读完请求头的上限，用来挡慢速头 |
| `ReadTimeout` | 读完整个请求（含正文）的上限 |
| `WriteTimeout` | 从读完请求头开始，到响应写完。处理函数跑得久、还没开始写，也会被它切断 |
| `IdleTimeout` | 保活连接上，两个请求之间最多空多久 |

流式响应不要和普通接口共用一个很短的 `WriteTimeout`。`http.ResponseController` 可以按这条连接延长写截止时间。做不到时，流式接口单独听一个端口，那个端口的写超时放开，由应用层心跳决定连接还活着没有。

```go
srv := &http.Server{
    Addr:              ":8080",
    Handler:           router,
    ReadHeaderTimeout: 2 * time.Second,
    ReadTimeout:       10 * time.Second,
    WriteTimeout:      15 * time.Second,
    IdleTimeout:       60 * time.Second,
}
```

客户端按进程持有一份 `*http.Client`。`http.DefaultClient` 的 `Timeout` 是 0，会无限等。默认 `Transport` 的 `MaxIdleConnsPerHost` 是 2，一个热点下游上大部分连接被用完就关掉，下一跳又握手。`MaxConnsPerHost` 默认不限制。

```go
client := &http.Client{
    Timeout: 2 * time.Second,
    Transport: &http.Transport{
        DialContext: (&net.Dialer{Timeout: 200 * time.Millisecond, KeepAlive: 30 * time.Second}).DialContext,
        MaxIdleConns:          100,
        MaxIdleConnsPerHost:   20,
        MaxConnsPerHost:       50,
        IdleConnTimeout:       90 * time.Second,
        TLSHandshakeTimeout:   2 * time.Second,
        ResponseHeaderTimeout: 2 * time.Second,
        ExpectContinueTimeout: time.Second,
    },
}
```

`Client.Timeout` 覆盖拨号、重定向和读完正文的全部时间。一次调用要更短的预算时，用请求的 `context`。`Timeout` 和 `context` 以先到的为准。读正文用 `io.LimitReader` 或 `http.MaxBytesReader`，对端不关连接时不能一直读下去。`resp.Body` 必须 `Close`，否则连接回不到空闲池。

`grpc.NewClient` 按进程建一条通道，stub 从通道生成。它默认不等待连接完成，第一次 RPC 才真正握手。截止时间放在 `context` 里，写进 `grpc-timeout`，沿调用链往下传。每一跳用剩余时间，剩余时间不够就返回 `DEADLINE_EXCEEDED`，不再往下调用。调用方没设截止时间时，服务端给一个自己的上限。

```go
conn, err := grpc.NewClient(
    "dns:///order.prod.svc:50051",
    grpc.WithTransportCredentials(insecure.NewCredentials()),
    grpc.WithDefaultServiceConfig(`{"loadBalancingConfig":[{"round_robin":{}}]}`),
)
ctx, cancel := context.WithTimeout(ctx, time.Second)
defer cancel()
resp, err := stub.CreateOrder(ctx, req)
```

一元 RPC 看起来像一次函数调用，实际占着当前 goroutine 直到返回。这个 goroutine 堵在网络上时，线程可以去跑别的 goroutine。不要在 gRPC 的回调里再去做会阻塞很久的本地计算。

元数据用来传认证和 `traceparent`，不把它们塞进业务消息。默认单条消息大约 4MB，大文件走对象存储，RPC 里只传地址。拦截器按进程挂在通道上，做认证、日志和传播追踪。业务错误在返回值里用 status 表达，拦截器不吞掉它。

```go
func events(w http.ResponseWriter, r *http.Request) {
    flusher, ok := w.(http.Flusher)
    if !ok {
        http.Error(w, "stream unsupported", http.StatusInternalServerError)
        return
    }
    w.Header().Set("Content-Type", "text/event-stream")
    w.Header().Set("Cache-Control", "no-cache")
    w.Header().Set("X-Accel-Buffering", "no")
    lastID := r.Header.Get("Last-Event-ID")
    for {
        item, err := nextItem(r.Context(), lastID)
        if err != nil {
            return
        }
        lastID = item.ID
        fmt.Fprintf(w, "id: %s\ndata: %s\n\n", item.ID, item.Body)
        flusher.Flush()
    }
}
```

`Flusher` 把缓冲刷到客户端。中间没有这下调用，数据会堆到缓冲满或者处理函数返回。`r.Context().Done()` 在客户端断开时关闭，循环要看它，不然 goroutine 会一直写一个已经没人读的响应。`WriteTimeout` 会把这条长响应切断，流式端口按上一节把写超时放开，心跳间隔短于网关的空闲断开。

## 4. 操作系统（Linux）与 Go 运行时

Go 进程跑在这套机制上：虚拟内存、页缓存、调度、epoll、信号、cgroup。容器是同一套机制划出来的视图。运行时在上面再加一层 goroutine、网络轮询和垃圾回收。用户态看到的并发单位是 goroutine，操作系统看到的仍是少量线程。

### 进程、线程与 goroutine

进程有独立的地址空间、文件描述符表和 PID。线程共享地址空间，各自有栈和寄存器。goroutine 是运行时调度的协程，起始栈大约 2KB，不够时按倍拷贝到一块更大的连续栈，上限默认 1GB，可以用 `debug.SetMaxStack` 改。运行时还会按历史增长情况，把新 goroutine 的起点抬高，避免每个请求都马上扩一次栈。创建成本从高到低是进程、操作系统线程、goroutine。隔离性反过来。

调度用三个东西：

| 名字 | 是什么 |
| --- | --- |
| G | goroutine。栈、寄存器现场、状态 |
| M | 操作系统线程。真正在 CPU 上跑 |
| P | 逻辑处理器，个数是 `GOMAXPROCS`。本地运行队列挂在它上面 |

能同时跑用户代码的 G 不超过 P 的个数。一个 G 堵在通道、锁或网络上时，不占着 M。堵在系统调用上时，这根 M 会跟进内核，P 可以解绑到另一根 M 上，继续跑别的 G。cgo 调用占着一根 M，和阻塞系统调用是同一类成本。`GOMAXTHREADS` 默认大约一万，线程数顶到这里进程会崩。

G 的状态就这几档：可运行、正在某个 M 上跑、在系统调用里、在等待（通道、锁、网络、定时器、睡眠）、已退出。等待中的 G 不占用 P。操作系统里的 R、S、D、Z 是线程和进程的状态。load average 是可运行和不可中断睡眠的进程数的滑动平均，不等于 CPU 使用率。一个 Go 进程可能只有几根线程，里面有几十万个在等网络的 goroutine，load 可以不高。

本地运行队列空了，P 会从别的 P 偷一半过来，也会去全局队列拿。大约每 61 次调度会看一眼全局队列，避免只进全局队列的 G 饿死。`sysmon` 不占 P，负责把在系统调用里待太久的 P 抢回来，也负责给跑了太久的 G 发抢占信号。

Go 1.14 起，抢占是异步的。紧循环里没有函数调用，运行时仍可以用信号把 G 从 M 上拿下来。抢占点之外仍有一小段不能被抢走：运行时正持有自己的锁、栈正在拷贝、写屏障的关键段落。`runtime.Gosched` 只是主动让出一次，不能拿它当公平调度。

网络调用走到运行时的 netpoller，Linux 上是 epoll。连接还没可读，G 被挂起，M 去跑别的 G。所以一个进程可以扛很多同时在等的连接，线程数接近 `GOMAXPROCS` 再加少数阻塞在系统调用里的 M。这和「一个请求一条操作系统线程」不是同一条成本曲线。真正的上限是连接池、文件描述符和下游，不是线程栈。

CPU 密集的计算仍会占满 P。请求路径上的压缩、加密、大循环会把 P 占住，别的 goroutine 要等抢占。这种工作放进单独的、带上限的 worker，或者丢进队列。并行度按 P 的个数，再多只是在运行队列里排队。

1.22 起，`for` 的循环变量每次迭代一份，闭包里捕获的是这一次的值。更早的版本要先把变量拷到循环体内再启动 goroutine。基线是 1.27，按每次迭代一份来写。循环里启动的 goroutine 仍要有退出条件，请求取消时要能停下来。

`go` 出去的函数如果 panic 没人接，整个进程退出。`net/http` 只接住自己调用的 `Handler` 里的 panic，打出栈并拆掉连接，进程还在，响应也不一定是整齐的 500。Gin 的 Recovery 在还没写出响应时补 500。自己启动的 goroutine 要在入口接住 panic，或者保证里面不会 panic。

### 内存模型与同步

Go 的内存模型用 happens-before 规定什么时候一个 goroutine 的写入对另一个可见。没有这层关系的普通读写，另一个 goroutine 可以一直看见旧值，编译器和 CPU 也可以重排。

这些关系可以直接用：

- 通道上的发送 happens-before 对应的接收完成。
- 关闭通道 happens-before 收到零值的那次接收。
- `Mutex` 的 `Unlock` happens-before 下一次成功的 `Lock` 返回。
- `Once.Do` 里函数的返回 happens-before 任何一次 `Do` 返回。
- `sync/atomic` 的操作带有明确的顺序。普通的 `bool` 标志没有。

`i++` 这种复合动作仍然会丢更新。计数用 `atomic.Int64`，或者在更高竞争下把计数拆开再汇总。原子变量适合标志和计数，不适合要读改写一组字段的临界区。

`-race` 按 happens-before 检查并发访问。它会多占内存和 CPU，放在测试和预发，不放进生产二进制。报了竞争就说明两个 goroutine 碰了同一块内存且没有同步，先补同步，再谈要不要用通道重写。

`sync.Mutex` 不可重入。同一 goroutine 再 `Lock` 一次，会把自己堵死，也没有别的 goroutine 能进来解。没有竞争时用原子操作在用户态拿到锁。竞争激烈时先短暂自旋，再进入运行时的等待队列。等锁超过大约一毫秒会进入饥饿模式，把锁直接交给队头，避免新来的 goroutine 一直插队。

`RWMutex` 在已经有写者等待时，新的读者排在写者后面，避免写者饿死。它同样不可重入。持有读锁时再去拿这把锁的写锁，会和自己死锁。读多写少、临界区又比一次原子操作长时，读写锁才划算。

| 要做的事 | 用法 |
| --- | --- |
| 互斥 | `sync.Mutex` |
| 读多写少 | `sync.RWMutex` |
| 等一组任务做完 | `sync.WaitGroup`，或者 `errgroup` |
| 只做一次初始化 | `sync.Once`。`Do` 里的函数 panic 了，Once 仍算做完 |
| 同时只放 n 个进入 | `golang.org/x/sync/semaphore` |
| 有界并发任务 | `errgroup` 的 `SetLimit` |
| 同一 key 只算一次 | `singleflight` |
| 短命的临时对象 | `sync.Pool`。GC 会清掉，不能当连接池 |
| 并发 map，键基本不重叠或读远多于写 | `sync.Map`。一般的缓存用普通 map 加锁 |

`sync.Map` 内部分成一把很少上锁的 read 和一把需要锁的 dirty。读多、键稳定时，读走原子路径。键一直在增删时，它会反复提升 dirty，比一把 `Mutex` 加普通 map 更贵。

`sync.Pool` 按 P 分本地池，GC 时把当前池挪成 victim，再下一次 GC 清掉。拿出来的对象要重置状态再放回去。它用来复用临时缓冲，连接、请求上下文、带业务数据的结构不要放进去。

通道用来传递所有权：送出去之后，发送方不再碰这块数据。

- 无缓冲通道是一次会合，发送方和接收方都到了才继续。
- 有缓冲通道在缓冲没满时，发送方不用等接收方。
- 向已经关闭的通道发送会 panic，关闭已经关闭的通道会 panic，关闭 nil 通道会 panic。
- 从已经关闭的通道接收，会先把缓冲里剩下的值取完，然后一直得到零值和 `ok == false`。
- nil 通道上的发送和接收永远堵着。放进 `select` 时，这个分支永远不会被选中，用来临时关掉一条分支。
- `select` 在多个已经就绪的分支里伪随机挑一个。有 `default` 时，没有分支就绪就走 `default`。

`select` 不保证公平到「谁等得久选谁」。要优先级就分成两次 `select`，第一次只放高优先级的分支和 `default`。

通道在运行时是一把锁加一个环形缓冲：发送下标、接收下标、发送等待队列、接收等待队列。等在队列里的 goroutine 包成 sudog。无缓冲通道的缓冲长度是 0，发送方和接收方在这把锁里配对后一起被唤醒。`select` 要同时等多个通道时，按通道地址的顺序加锁，避免两个 goroutine 各锁一个然后死锁。就绪分支先打乱再挑，所以没有固定优先级。

`context` 的取消是一次性的。父取消，从它派生的子都取消。`WithValue` 的键用未导出的类型，避免和别的包撞键。值只放请求范围内的数据：请求 id、已经验过的用户。用它传可选参数，调用链会变成一串隐式输入。`context` 不放进结构体里长期保存，随函数参数往下传。`http.Request` 自己带着 context，是这条规则的入口，不是反例。

`errgroup` 把一组 goroutine 收成一次 `Wait`。`WithContext` 在第一个错误出现时取消共享的 context，其他 goroutine 要看这个 context 才能停下来。不看的那个会继续占着连接，直到自己的调用超时。

### 内存与 GC

每个进程有自己的虚拟地址空间。页表把虚拟页映射到物理页。缺页时内核分配物理页或从磁盘把文件页读进来。`free` 里的 available 才是还能给应用用的内存，buff/cache 里的页缓存可以回收。

页缓存是文件读写的中间层。`write` 返回只说明进了页缓存，`fsync` 才把脏页交给磁盘。数据库的提交要 fsync 日志。容器的可写层不适合放要保留的数据。

脏页由 `dirty_ratio` 和相关阈值控制。写得太猛时，进程会在 `balance_dirty_pages` 里停住。这和 InnoDB 刷脏页是同一类现象，一层在内核，一层在缓冲池。

Go 的堆由逃逸分析决定谁上去。编译器能证明一个变量在函数返回后不再被引用，它就留在栈上，随 goroutine 一起回收。返回指针、放进接口、被闭包捕获、送到通道、放进切片后切片本身逃逸，这个变量就会到堆上。`go build -gcflags=-m` 能看到逃逸结论。热路径上少把短命对象送进接口和通道，分配速率会下来，GC 的压力跟着下来。

堆上的小对象不直接向操作系统要。分配器按页管理，一页 8KB。不超过 32KB 的对象向上取整到某个 size class，大约七十档。每个 size class 再分成「含指针」和「不含指针」两种 span，GC 只扫描含指针的那一种。当前 P 的 mcache 里这个 span 还有空位，分配不加锁。没有空位就向 mcentral 要一整段 span。mcentral 也没有，就向 mheap 要页。mheap 没有足够的页，再向操作系统要至少大约 1MB，把要一次页的成本摊开。超过 32KB 的对象跳过 mcache 和 mcentral，直接在 mheap 上找连续的页。

不含指针、并且小于 16 字节的对象走 tiny allocator：几个小对象拼进同一个 16 字节的块，整块都不可达才回收。它主要收短字符串和逃逸出去的小变量。这种对象不能单独 `free`，所以显式释放的路径不会走这里。

`string` 和 `[]byte` 互相转换，语言语义是拷贝。编译器只在能证明结果不逃逸、并且之后没有被改时才省掉这一次。热路径上能留在一种表示里就不要来回转。结构体字段按对齐从大到小排，否则字段之间会插入填充，切片里每个元素都多占这份填充。先用 allocs profile 确认分配在这里，再改布局。

切片是一块底层数组加上长度和容量。`append` 在容量够时就地写，不够时分配一块新数组再拷贝。容量小的时候大约翻倍，大了以后增长比例降到大约四分之一，再向上对齐到分配器的尺寸等级。循环之前能知道长度，就 `make` 出来再按下标填。两个切片共享底层数组时，一个的 `append` 可能覆盖另一个还在看的元素。

map 从 1.24 起用 Swiss Table。一张 map 拆成多张表，每张表由 8 个槽位的组组成，组头用一段控制字节记录空、删除和哈希的低位，查找时可以一次比一组。单张表大约装到 1024 个元素就拆开，一次插入的扩容上限是搬走这一张表，不会把整张 map 一次拷完。1.24 之前是 8 个槽位的桶加溢出链，写入时渐进搬迁。两种实现都不允许并发读写。并发的写，或者一边写一边读，运行时直接 `fatal error: concurrent map writes`，`recover` 接不住，进程退出。要并发就加锁，或者用 `sync.Map`。遍历 map 的顺序每次都不同。遍历时可以删除当前键，插入的新键可能被访问到，也可能不会。

接口有两种。空接口是类型指针加数据指针。带方法的接口是 itab 加数据指针。itab 里有类型和方法表。一个值为 nil 的指针放进接口之后，接口本身不是 nil，因为类型信息还在。错误返回最容易踩中：函数声明返回 `error`，里面 `return (*MyError)(nil)`，调用方的 `err != nil` 为真。返回错误时，没有错误就 `return nil`，不要返回带类型的空指针。

方法集决定一个类型能不能赋给接口。值的方法集只有值接收者。指针的方法集包含值接收者和指针接收者。接口方法是指针接收者时，赋进去的必须是指针；赋一个值，编译期就失败。可寻址的值在直接调用时，编译器会自动取地址，这一步不会发生在赋给接口的时候。大结构体用值接收者，每次调用都拷贝一份。存在接口里之后，具体类型要到断言或类型开关才拿得回来。

`defer` 按后进先出执行，参数在 `defer` 这一行就求值。`recover` 只在直接由 `defer` 调用的函数里生效，而且只接当前 goroutine 的 panic。1.14 起，次数确定、不在循环里的 `defer` 多数会改写成打开的代码，不再为每次调用单独分配。循环里的 `defer` 要等到函数返回才执行，循环很长时资源会一直占着，改为在循环体内用匿名函数包住，让 `defer` 在每次迭代结束时运行。

回收是并发的三色标记加清扫，不分代，也不把对象挪来挪去压紧。标记从根出发：全局变量、各 goroutine 的栈、寄存器。走不到的对象才是垃圾。

1. 标记开始时有一次很短的停顿，打开写屏障。
2. 标记和业务 goroutine 一起跑。堆上的指针写要过混合写屏障：既挡住「把已经扫描过的对象里的指针改掉」，也挡住「新写入的指针指向还没扫描的对象」。栈上的写不过写屏障，goroutine 停下来时整段栈被扫描。
3. 分配太快的 goroutine 要做标记辅助，分配速率被标记速率拉住。接口变慢、CPU 花在 GC 上，经常就是辅助在干活。
4. 标记结束再一次短停顿。
5. 清扫是并发的，和分配绑在一起：要新的 span 时顺手把旧页清干净。

`GOGC` 默认 100：堆比上一轮标记结束时的活对象大约再长一倍，就再触发一轮。`GOMEMLIMIT` 从 1.19 起是软上限，环境变量和 `debug.SetMemoryLimit` 都能设。离上限远时按 `GOGC` 的比例触发，靠近上限时 GC 更勤，把还没使用的堆收回来。它是软的：GC 有自己的 CPU 份额，不会为了卡死上限把所有 P 都拿去回收；活对象本身已经超过这个值时，堆也收不回去。容器里把它设在 memory limit 的八到九成，给 goroutine 栈、cgo 和运行时之外的占用留余量。只关 `GOGC`、只靠内存上限，流量一低内存会停在上限附近，下一次脉冲就没有余量。

1.26 起默认的收集器是 Green Tea。它改进的是小对象的标记和扫描，让这一步更照顾缓存局部性，官方给的范围是 GC 开销大约下降一到四成。构建时 `GOEXPERIMENT=nogreenteagc` 可以退回，1.26 的说明预计这个开关以后会去掉。业务侧要调的仍是分配速率、`GOGC` 和 `GOMEMLIMIT`。网关是否正确不看这一项，见 `12-高性能网关.md` 第 9.2 节。

空出来的堆由 scavenger 还给操作系统。Linux 上默认用 `MADV_DONTNEED`，RSS 会下来，但不是在 GC 结束的同一瞬间归零。按内存使用率做自动扩容时，阈值按稳定后的 RSS 设。用一块不使用的大切片去抬高 GC 目标，是 `GOMEMLIMIT` 出现之前的做法，现在不要再留这块配重。

cgroup 内存用尽由内核杀进程，退出码 137，Go 的 panic 来不及抛。Pod 状态里是 `OOMKilled`。`GOMEMLIMIT` 设得太接近 limit，GC 已经在拼命收，仍可能和内核的杀死赛跑。堆外的 cgo、直接 `mmap` 的缓存不在这个软上限的账上。

交换分区会把匿名页换出内存。数据库、Redis 和这台应用的机器关掉交换。容器节点同样关掉交换，否则内存限制和驱逐的判断会被交换搅乱。

切片、map、接口的分配走同一套 size class。小对象（几十到一百字节以内）在 1.27 里有按尺寸特化的分配路径，分配本身更便宜。这不改变逃逸和 GC 的关系：短命对象少逃逸，仍然比换一条分配路径更有效。

### 泛型

类型参数用来写「算法不关心元素具体类型」的函数和类型。行为会变的依赖仍然用接口：支付、仓储、下游客户端。把元素从 `interface{}` 改成类型参数，是为了去掉断言，并且让错误的类型在编译期失败。标准库里的 `slices`、`maps`、`cmp` 已经覆盖排序、查找和拷贝，业务代码先用这几个包。

约束是一个类型集合。`any` 是所有类型。`comparable` 是能用 `==` 的类型，做 map 的键时需要它。`int64 | string` 这种联合是集合的并。`~int` 表示底层类型是 `int`，于是 `type Money int` 能匹配 `~int`，匹配不了写成 `int` 的约束。排序用 `cmp.Ordered`。

```go
type List[E any] struct {
    elem E
    next *List[E]
}

func (l List[E]) Map[R any](f func(E) R) List[R] {
    // 1.27 起方法可以再声明自己的类型参数
    return List[R]{}
}
```

1.18 就能写泛型类型和泛型函数。方法当时不能再带类型参数，`Map` 只能做成包级函数，调用是从里往外套。1.27 起具体类型上的方法可以声明自己的类型参数，`Map` 留在类型旁边，调用从左往右。标准库的例子是 `math/rand/v2` 的 `(*Rand).N[Int intType](n Int) Int`。泛型方法在调用前必须实例化，实参写出来或者由参数推断。1.27 同时放宽了函数类型的推断：把泛型函数赋给一个已经写明参数类型的函数变量时，类型参数可以推断出来。

接口方法不能声明类型参数，编译器直接拒绝。泛型方法也不能用来实现一个接口方法，哪怕某一次实例化之后的签名刚好一样。要满足接口，就写一个没有类型参数、签名完全一致的方法。模拟和替换依赖仍然针对接口，不针对一个泛型方法。

实现上不是每种具体类型各生成一份机器码，也不是把类型擦掉只留一份。编译器按 GC shape 生成函数体：两个具体类型的底层类型相同，或者两者都是指针，就共用一份。所有指针类型共用一个 shape。`int` 和 `*int` 不共用，`int` 和 `int32` 也不共用。每次调用带着一本编译期生成的字典，里面是这个具体类型的大小、对齐，以及函数体要调用的方法。泛型函数内部的方法调用走这本字典，是一次间接调用。PGO 能把热的间接调用收成直接调用，前提是 profile 里这个类型真的热。热路径上永远只有一个具体类型时，直接写这个类型。类型参数留给排序、集合、对象池这种算法。HTTP 的边界仍然是结构体和 JSON，给每个处理函数加类型参数不会让协议变快。

约束写成 `any`、函数体内再做类型开关，类型参数没有带来信息，接口更直接。联合约束堆出一棵继承树，调用方要读完整个集合才知道能传什么。

### 磁盘、IO 与网络轮询

一次 IO 有五种历史模型。阻塞 IO：线程停在 read 上直到数据到。非阻塞 IO：没有数据就立刻返回。IO 复用：用 epoll 先等哪些 fd 就绪，再去读。信号驱动：就绪时发信号。异步 IO：内核完成后通知应用，Linux 上现在用的是 io_uring。

Go 的网络走 netpoller。goroutine 发起读，fd 还没就绪，G 被挂到 netpoller 上，M 继续跑别的 G。水平触发的语义由运行时消化，业务代码阻塞在 `Read` 上即可。磁盘上的普通 `Read` 仍可能让这根 M 进入不可中断睡眠，P 会被解绑。请求路径上对大文件做阻塞读写，会多占线程。大文件下载交给网关或对象存储，应用只签发地址。真正不挡住线程的磁盘 IO 用 io_uring 的库，或者放进单独的 worker。

epoll 在 fd 很多时用事件回调，不用像 select 那样每次拷贝整张 fd 集合。一个进程里的网络 fd 可以很多，线程数仍然接近 P 的个数。在请求里做一段不让出的大计算，效果和把 netpoller 停住类似：P 被占着，就绪的连接没有人读。

零拷贝里，`sendfile` 由内核在页缓存和套接字之间拷贝，数据不进用户缓冲区。Nginx 把静态文件发给客户端走的是这条。应用自己 `Read` 进切片再 `Write` 出去，是两次多余的拷贝。`mmap` 把文件映射进地址空间，适合按页随机读。

inode 是文件的元数据，目录项把名字指到 inode。删除打开着的文件只是拿掉目录项，进程还握着 fd 时空间不会释放。日志切割之后，进程如果继续写已经删除的 fd，磁盘还在涨，`ls` 却看不到文件。Go 服务把日志打到 stdout，由容器运行时收集。

文件描述符上限在 `/proc/<pid>/limits` 里。每个连接、每个打开的文件各占一个。`too many open files` 先看是连接泄漏还是上限太低。`http.Client` 的空闲连接、数据库池、Redis 池各算各的。`resp.Body` 不关、`Rows` 不关，是泄漏的常见来源。

### 信号和停机

`SIGTERM` 是请进程退出。`signal.NotifyContext` 接到之后开始关闭。Go 运行时默认会在 `SIGTERM` 上退出；一旦 `Notify` 把信号接走，就要自己走完关闭再 `return`，否则进程会一直留到宽限时间耗尽，被 `SIGKILL`。`SIGKILL` 不能捕获。`SIGSTOP` 也不能捕获。容器停止先发 `SIGTERM`，宽限时间到了再 `SIGKILL`。

二进制自己做 PID 1 时，Go 的信号处理仍然有效。shell 形式的 `ENTRYPOINT /app` 会让 shell 成为 PID 1，信号打在 shell 上，进程收不到，最后被强杀。用 exec 形式。业务进程不拉子进程时，不需要再套一层 init。要拉子进程，由 PID 1 负责 `Wait`，否则会留下僵尸。

关闭顺序：先 `Shutdown` 拒绝新连接、等已经进来的请求，再关闭数据库、Redis、消息客户端，最后等后台 goroutine。`Shutdown` 不等待被 `Hijack` 走的连接。宽限时间要盖住这段等待。`http.ErrServerClosed` 是正常退出，不要当成启动失败。

Kubernetes 的滚动更新用新 Pod 替换旧 Pod，监听端口跟着 Pod 走。虚拟机上要原地换二进制时，新进程用 `SO_REUSEPORT`，或者继承旧进程交出来的 listener，开始 accept；旧进程把已经接住的请求处理完再退出。两个进程会同时活着，数据库连接数按两个进程算。容器里再做一次端口继承，是在和 kubelet 的替换抢同一个端口。

### 看一台机器

| 现象 | 看什么 |
| --- | --- |
| CPU 打满还是在等 | `vmstat 1` 的 us、sy、id、wa、st。st 是被宿主机抢走的时间 |
| 哪个线程在用 | `top -H -p <pid>` |
| goroutine 堵在哪 | `curl localhost:6060/debug/pprof/goroutine?debug=1` |
| 堆 | `go tool pprof` 的 heap，`GODEBUG=gctrace=1` |
| 泄漏的 goroutine | 1.27 的 `/debug/pprof/goroutineleak` |
| 磁盘是否饱和 | `iostat -x 1` 的 await 和 `%util` |
| 连接堆在哪 | `ss -s`，`ss -tan` 按状态数 |
| 是不是被 OOM | Pod 的 `OOMKilled`，或 `dmesg` |
| 文件描述符 | `/proc/<pid>/limits` 和 `/proc/<pid>/fd` |

pprof 的端口只绑在本机或内网的管理端口上，不和业务端口混在同一个公网入口。CPU profile 采样大约 30 秒，heap 看的是当前存活的对象，`allocs` 才是累计分配。锁和通道的阻塞 profile 要先把 `SetMutexProfileFraction`、`SetBlockProfileRate` 打开，否则采样是空的。

`st` 持续大于 0，是 CPU 限额或邻居把时间抢走了。`wa` 高是在等磁盘。goroutine 数一直涨、CPU 却不高，先看是不是下游超时太长，每个请求都堵着不返回。

1.25 起有执行轨迹的 flight recorder，在内存里留一段滑动窗口。出错时把这段窗口倒出来，比事后再去打一份 profile 更接近现场。导出的文件同样不要放到公网。

### cgroup

cgroup 限制和统计一组进程的 CPU、内存、IO 和进程数。cgroup v2 是一棵统一的树。Kubernetes 的 requests 用来调度，limits 写成 cgroup 上限。CPU limit 是 `cpu.max` 里的配额，用完这个周期的配额，进程被节流。被节流的时间在 `container_cpu_cfs_throttled_seconds_total` 里。内存 limit 是 `memory.max`，超了就 OOM。超内存是杀进程，超 CPU 是变慢。

1.25 之前，`GOMAXPROCS` 默认等于机器的逻辑 CPU 数，不看容器的 limit。GC 和标记辅助会按这个数起线程，配额很小的 Pod 会被节流一整段周期，尾延迟抬高。1.25 起，Linux 上默认取逻辑 CPU 数、CPU 亲和性掩码和 cgroup CPU limit 里较小的那个。limit 按 quota/period 算出吞吐上限，带小数时向上取整。只要机器上至少有 2 个逻辑 CPU，这个默认值就不会低于 2：limit 是 0.5 或 1，`GOMAXPROCS` 仍是 2。CPU request 不参与。limit 或核数变化时，运行时大约每秒看一次并更新。

这两件事在手动设过 `GOMAXPROCS` 之后都会停，包括环境变量和 `runtime.GOMAXPROCS` 的调用。`runtime.SetDefaultGOMAXPROCS` 能把自动行为装回来。`GODEBUG=containermaxprocs=0` 和 `updatemaxprocs=0` 可以分别关掉。1.25 之前用来在启动时按 limit 设一次的 `automaxprocs`，内部就会调用 `runtime.GOMAXPROCS`。升到 1.25 之后还留着它，周期更新就不再发生。没有特殊原因就不要再设。

`GOMAXPROCS` 限制的是同时跑的 G 的个数。CPU limit 限制的是一个周期里的 CPU 时间。两者接近时，节流会少很多。特别尖的突发会因为 P 的个数上不去而排队，这是用尾延迟换掉「整段被暂停」。

namespace 划出进程能看见的资源：PID、挂载点、网络栈、主机名、用户、IPC。容器里的 PID 1 在宿主机上只是一个普通进程。Service 的 ClusterIP 是集群网络里的地址，由 kube-proxy 或 eBPF 转成 Pod IP。

---

## 5. 开发框架

框架负责把 HTTP 变成一次函数调用，并管好参数和生命周期。业务规则留在服务自己的包里。这里以标准库 `net/http` 为服务器，Gin 为路由和中间件。小服务可以直接用 1.22 以后的 `http.ServeMux`。

### 服务器怎么把应用拉起来

依赖在 `main` 里按顺序构造：配置、日志、数据库、Redis、HTTP 客户端，最后是路由和 `http.Server`。缺一项就起不来。接口定义在使用它的包旁边，实现放在知道具体驱动的包里。`google/wire` 只是生成这段构造代码，不在请求路径上做反射装配。

```go
func main() {
    cfg := loadConfig()
    logger := newLogger()
    db := openDB(cfg.MySQL)
    rdb := openRedis(cfg.Redis)
    router := newRouter(logger, db, rdb)
    srv := &http.Server{
        Addr:              cfg.Addr,
        Handler:           router,
        ReadHeaderTimeout: 2 * time.Second,
        ReadTimeout:       10 * time.Second,
        WriteTimeout:      15 * time.Second,
        IdleTimeout:       60 * time.Second,
    }
    // 监听信号，Shutdown，然后按相反顺序关闭 rdb 和 db
}
```

配置在启动时读完并校验，缺字段就退出。环境变量适合非机密的开关。业务开关进配置中心，不靠重新编译。进程已经读进内存的配置不会因为环境变量改了就变，换地址要重建池，跟着滚动更稳妥。

Go 1.22 起，标准库的 `ServeMux` 能按方法和路径注册，路径里可以写 `{id}`，用 `r.PathValue` 取值。它没有中间件栈，包一层 `func(http.Handler) http.Handler` 就是中间件。Gin 在这之上提供分组、绑定和一份用起来固定的上下文。

Gin 的默认引擎带 Logger 和 Recovery。生产用 `gin.New()`，自己挂 Recovery 和访问日志，避免调试日志把正文打出来。`gin.SetMode(gin.ReleaseMode)` 关掉调试输出。默认信任所有代理，`ClientIP` 会采信客户端自己带的 `X-Forwarded-For`。启动时把可信代理设成入口网关的网段。

`*gin.Context` 在请求结束后会被放回池里复用。不能把它传给一个会活过这次处理函数的 goroutine。要带走的是 `c.Request.Context()`、路径参数的字符串拷贝，以及已经绑定好的结构体。`c.Copy` 也只适合还在这次请求里用的场景。

### 请求怎么走到函数

一条请求的路径是：`net/http` 读完 HTTP，Gin 按注册顺序穿过中间件。中间件里的 `c.Next()` 把请求交给后面的链，函数返回后才执行 `Next` 后面的代码，用来记耗时和状态码。`c.Abort` 不再调用后面的处理函数，已经写过的响应头还在。后注册的中间件在更外层还是更内层，以这条引擎实际的注册顺序为准，鉴权和请求 id 放在业务处理函数之前。

```go
func requestID() gin.HandlerFunc {
    return func(c *gin.Context) {
        id := c.GetHeader("X-Request-Id")
        if id == "" {
            id = newID()
        }
        ctx := context.WithValue(c.Request.Context(), reqIDKey{}, id)
        c.Request = c.Request.WithContext(ctx)
        c.Header("X-Request-Id", id)
        c.Next()
    }
}
```

绑定用 `ShouldBindJSON`。校验失败时由处理函数返回 400。`BindJSON` 会自己写 400 并 `Abort`，中间件容易把它和业务错误混在一起。字段约束写在结构体的 `binding` 标签上，处理函数里拿到的已经是形状合法的对象。校验只证明形状合法，订单归属和状态机留在服务里。

对外的 JSON 用结构体，不要用 `map[string]any` 再把内部字段一股脑编码出去。未知字段在 `encoding/json` 的 v1 行为里会被忽略。1.27 的 `encoding/json` 实现已经换到 v2 引擎上，v1 的 API 和行为还在；`encoding/json/v2` 默认拒绝非法 UTF-8 和重复字段名。对外合同要不要拒绝重复字段，在网关或绑定这一层显式定，不靠某一次升级的默认值。

错误按类型返回。业务错误带稳定的错误码，用 `errors.Is` 和 `errors.As` 判断。`fmt.Errorf("%w", err)` 包一层，调用方还能匹配到里面的哨兵错误。`errors.Join` 把多个错误收成一个，`errors.Is` 对里面每一个都有效；业务失败和清理失败要一起交出去时用它，只留后一个会把前一个吞掉。未捕获的异常由 Recovery 收成 500，日志里留栈，响应里不留栈。把内部错误的消息原样返回，会把 SQL 和路径暴露给调用方。业务上的「这笔订单不属于这个用户」在函数里显式返回 404。

请求 id 从网关的头读进来，没有就自己生成，放进 context。日志用 `slog` 的 `InfoContext`，从 context 里取出请求 id。下游调用继续传这个头。trace 的 `traceparent` 由 OpenTelemetry 的传播器写，和业务自己的请求 id 可以是同一个值，也可以并存。

后台任务如果用 `go` 启动，进程在它跑完前被杀掉，这个任务就没了。发邮件、写搜索索引这种必须做完的事放进消息队列。`go` 只用来做丢了也能接受的收尾，并且入口要接住 panic、使用脱离请求取消的 context，避免请求一结束就把收尾取消掉。`context.WithoutCancel` 能保留请求里的值，同时不受取消影响，超时要自己再设一个上限。

### 事务放在哪

GORM 的事务是一段函数，不是代理。调用必经这层函数，提交还是回滚看返回值。返回 `nil` 就提交，返回错误就回滚。没有「同一个结构体上的方法互相调用所以事务丢了」这层间接。要进事务的查询和写入，参数里传 `*gorm.DB` 的事务对象，不要在事务函数里又去用全局的 `db`，那条语句会落到另一条连接上。

```go
func (s *Service) Place(ctx context.Context, in Order) error {
    return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
        if err := insertOrder(tx, in); err != nil {
            return err
        }
        return insertOutbox(tx, in)
    })
}
```

事务提交之后的动作放在 `Transaction` 返回 `nil` 之后：删缓存、唤醒一个内存里的通知。放在函数内部、返回之前，事务还可能失败，外部系统会先看到一次还没提交的变更。不要在事务函数里发 HTTP。行锁和连接会占到函数返回，外部调用一慢，池就空了。

隔离级别在 `sql.TxOptions` 里，于事务开始时设到这条连接上。只读事务不会自动走到从库，读副本用 `dbresolver` 或单独的库句柄。

### 和其他运行时的边界

Gin 和 `net/http` 是一个请求一个 goroutine，处理函数可以阻塞在数据库调用上，网络等待不会占住线程。CPU 密集的段落会占住 P。网关和长连接如果放在同一个进程里，给它们单独的超时和并发上限，不要和短请求抢同一个数据库池。

Kratos、go-zero、Hertz 把路由、注册、超时和代码生成收成一套。团队已经在那套治理上时，跟着那套走。这里的主路径是 Gin 加标准库服务器，注册和限流放在网关或 Nacos，避免一个进程里两套服务发现。

`chi` 和 `echo` 也是中间件模型，和 Gin 的差别主要在绑定和上下文的类型。标准库 `ServeMux` 够用时就不要再加一层。选框架看的是中间件、绑定和团队已经有的生成代码，不看谁的路由树在微基准里更快。路由匹配在整个请求里只占很小一段，时间花在数据库和下游上。

定时任务在每个副本上都会跑。必须只跑一份时，用数据库唯一键、租约，或者改成只在一个 Job 里跑。`time.Ticker` 的通道从 1.23 起是无缓冲的，`Stop` 和 `Reset` 与接收同步。1.27 去掉了退回旧行为的 `asynctimerchan`。循环里用 `NewTimer` 加 `Reset`，不要在循环里 `time.After`，哪怕短计时器现在可以被回收，重置一只已经在用的计时器仍然更清楚。

### 测试和运行

测试用表驱动。HTTP 用 `httptest.NewRecorder` 和 `httptest.NewRequest` 打处理函数，不先起端口。需要看真实超时和关闭时，用 `httptest.Server`。依赖换成接口的假实现。数据库测试用 testcontainers 起 MySQL，事务回滚让每个用例结束回到起点。SQL 方言的差异在集成测试里打真库。

`go test -race` 覆盖会碰共享状态的包。1.25 的 `testing/synctest` 可以在测试里控制时间和 goroutine 的推进，用来写超时和重试，不在测试里 `Sleep`。竞态和数据测试分开跑，`-race` 会把套件拉长。

解析、解码和一切「输入来自外面」的函数用 `go test -fuzz`。语料进 `testdata`，崩溃和超时会留下可以复现的输入。基准用 `go test -bench -benchmem -count`，多次结果交给 `benchstat` 比，单次数字会把噪声当成优化。`-benchmem` 里的 allocs/op 升高，先看是不是逃逸，而不是先改算法。

1.21 起，主包目录里有 `default.pgo` 时，`go build` 默认按这份 CPU profile 做 PGO（`-pgo=auto`）。它让热路径上的接口调用有机会改成直接调用，再进一步内联。profile 要来自生产或和图接近的压测，微基准的 profile 喂进去，线上几乎没有收益。profile 和源码一起进仓库，构建才能复现。不需要时用 `-pgo=off`。

模块用 `go.mod` 和 `go.sum`。`GOPROXY` 指向内部代理，`GOSUMDB` 保持校验，私有模块放进 `GOPRIVATE`，既不走公共代理，也不把路径发给校验和数据库。`govulncheck` 在流水线里看已经编进二进制的漏洞，不只看 `go.mod` 里写着的版本。

本地直接 `go run ./cmd/order`。生产用下一节的静态二进制，关掉 Gin 的调试模式。健康检查拆成存活和就绪，路径和 Kubernetes 探针那一节对上。访问日志打到 stdout。

---

## 6. 消息队列

### 客户端与差异

生产者只对交换机发，消费者只对队列收。队列没绑定交换机就收不到消息。客户端用 `amqp091-go`。连接可以跨 goroutine 使用，通道不行。一个 goroutine 一个通道。处理完再 `Ack`。失败则 `Nack`，并决定要不要重新入队。库本身不会在断线后把拓扑和消费者自动装回去，重连和重新声明要写在应用里，并且要有退避。

4.x 的部署里，NameServer 保存 Broker 路由，生产者先问 NameServer，再写到 Master Broker 上对应 topic 的队列。5.x 的新客户端走 gRPC，连 Proxy，由 Proxy 找 Broker。Go 的 5.x 客户端在 `apache/rocketmq-clients` 的 golang 目录，4.x 的存量客户端是 `rocketmq-client-go`。两套协议的语义相同，客户端不能混在同一个调用栈里假装互通。

同一笔订单的创建、支付、取消用同一个消息组（sharding key），Broker 把它们放进同一个队列。顺序只在一个队列里成立。扩容之后，新的 key 才会落到新队列。顺序消费时，这个队列上同时只跑一个处理流程，不要再按消息启动不受限的 goroutine。

纯 Go 的客户端用 `franz-go`。需要和 librdkafka 的行为严格对齐时再用带 cgo 的 confluent 客户端，那条路径要跟着 glibc 基础镜像走，不能进 `distroless/static`。它的默认分配策略已经是 cooperative-sticky。默认大约每 5 秒自动提交，提交的是上一次 `PollFetches` 拿到的位点：再 poll 一次，上一批才变成可提交。处理函数还没跑完就进入下一次 poll，上一批会被提交。要等数据库事务成功再前进，就关掉自动提交，处理完调用 `CommitRecords`。

```go
cl, err := kgo.NewClient(
    kgo.SeedBrokers("kafka:9092"),
    kgo.ConsumerGroup("inventory"),
    kgo.ConsumeTopics("order"),
    kgo.DisableAutoCommit(),
)
fetches := cl.PollFetches(ctx)
// 处理成功后再 CommitRecords；交出分区时在 OnPartitionsRevoked 里提交
```

两次 poll 的间隔有上限。处理太慢会被踢出组，分区分给别人。一次拉取的条数按处理速度设。处理函数里再同步调一个慢下游，很容易超过这个间隔。拉下来的这一批如果每条再 `go` 出去且不加限制，恢复时会把数据库池打满。并发度用信号量卡住，位点按这批里已经连续成功的前缀提交，不能只提交最大的那条而把前面失败的跳过。

副本按分区组织，通常三个，落在三台 Broker 上。leader 负责这个分区的读写。follower 只做一件事：不停发 fetch，请求里带着下一条从哪个 offset 开始。leader 由此知道每个 follower 复制到了哪里。这和消费者拉消息是同一条批量读取路径。

生产者用 `acks` 选择等多少确认。`acks=0` 发出去就算成功。`acks=1` 是 leader 写完就返回，这是异步复制，leader 在复制前宕机会丢掉已经返回成功的消息。`acks=all` 要等消息进入当前全部 ISR。生产配置里写上 `acks=all` 并打开幂等，不靠记忆中的客户端默认。Java 客户端从 Kafka 3.0 起这两项已经是默认；`franz-go` 按它自己的配置走。幂等生产者用生产者 id 加分区内序列号，在 Broker 端去掉同一次会话里的重试重复。

旧 leader 恢复后，日志尾巴上可能有从未提交、和新 leader 不一致的记录。每一任 leader 有递增的 leader epoch，日志记下这一任从哪个 offset 开始。旧 leader 先问新 leader 自己这一任到哪结束，截掉分叉点之后的日志，再把正确的数据拉回来。截掉的是超过前任 HW、从未对消费者可见的部分。

这套设计省在副本数量：f+1 份就能在 f 台故障下保住已提交数据，比多数派少占磁盘。`acks` 和 `min.insync.replicas` 按主题配置，埋点可以追求速度，扣款把两项都拧紧。follower 批量拉取，复制走和消费者同一条读路径。代价也明确：`acks=all` 的延迟取决于 ISR 里最慢的副本，跨机房更明显；下限设高了，ISR 一收缩写入就失败，设成 1 又会在只剩 leader 时确认成功；三副本就是大约三倍的磁盘和复制带宽；一个分区的写入只打 leader，2.4 起消费者可以就近读 follower，热点分区的 leader 仍然是写入的压力点。为了快点恢复而打开 unclean 选举，就要接受已确认消息被截掉。

扣款、借书这种丢一条就要对账的主题，生产配置是三副本、`acks=all`、`min.insync.replicas=2`、关闭 unclean 选举。任意一台宕机，已确认的消息还在，其余副本仍能写入。消费者处理成功但提交位点失败，仍会再投一次。失败次数到顶后发到死信主题，位点不要向前跳过失败的那条。

### NATS 与 JetStream

NATS 是一套纯 Go 的主题系统，客户端是 `nats.go`。它分成两层，两层的投递承诺不一样。

核心 NATS 不把消息落盘。发布返回，只说明到了服务器；当时没有订阅者，消息就没了。慢的订阅者会被断开，服务器不会为它把消息堆在磁盘上。队列组让一组订阅者竞争同一条消息，仍然没有持久化，进程停了，还没处理的就丢了。请求-应答用一个临时的收件主题把响应送回来，调用方设超时。它适合延迟很短的内部询问，不代替订单路径上的 gRPC，也不当发件箱。

JetStream 在主题上面加一条流。生产用文件存储，内存存储跟服务器进程一起消失。集群里一条流按配置的副本数走 Raft，发布者收到成功时，这条消息已经进了多数派。副本数用 3。客户端用 `jetstream.New`，消费者用 `CreateOrUpdateConsumer`，处理走 pull：`Consume` 或 `Messages`。push 还在，是为了迁旧代码。

流的保留策略决定消息什么时候可以走。三条里只能选一条，限额在三条上都会生效。

| 策略 | 消息何时离开 | 适合 | 会怎么坏 |
| --- | --- | --- | --- |
| Limits，默认 | 碰到 `MaxMsgs`、`MaxBytes` 或 `MaxAge` | 要回放的事件，和 Kafka 的保留窗口同类 | ack 了也不删。窗口太长会把磁盘占满 |
| Interest | 每一个关心这条 subject 的消费者都 ack 之后 | 几个服务都要处理一次、处理完就可以忘 | 一个慢消费者把所有消息留住，直到碰上限额 |
| WorkQueue | 第一个 ack 就从流里删掉 | 一件工作只交给一个工人 | 消息 ack 之后不能再回放。新来的消费者看不到已经做完的 |

Interest 上如果还没有任何消费者的过滤盖住这条 subject，消息会被马上删掉。消费者必须先建好再发布。WorkQueue 上的多个消费者，过滤的 subject 不能重叠。两个工人要抢同一批 subject，就建一个消费者，由它并发拉取。建两个过滤相同的消费者，服务器会拒绝。搜索和库存都要看「订单已创建」时，用 Limits，各建一个持久消费者。这和 Kafka 里两个消费组各有一份位点是同一件事。用 WorkQueue 会让先 ack 的那个把另一个的消息删掉。

消费者的进度记在持久名字上。换一个名字等于换一组新进度。新消费者的投递策略默认是 `all`：从流里还留着的第一条开始。只要新消息时写成 `new`。这和 Kafka 默认从 latest 开始相反，接上去就会把整个保留窗口再处理一遍。

应答默认按显式 ack 来写。`AckWait` 默认 30 秒，这段时间里没有 ack、没有 nak、也没有 `InProgress`，服务器就再投一次。`MaxDeliver` 默认 `-1`，会一直重投。处理超过 30 秒就先 `InProgress` 续上计时，或者把 `AckWait` 放到比数据库事务上限更长。`Nak` 会立刻重投，消费者上配置的退避间隔只作用于 `AckWait` 超时，不作用于一次裸的 `Nak`。要推迟就用 `NakWithDelay`。

JetStream 没有内置死信主题。`MaxDeliver` 到了，这条消息从该消费者的待投递里拿掉，不再投给它，消息本身还在 Limits 流里。服务器同时往 `$JS.EVENT.ADVISORY.CONSUMER.MAX_DELIVERIES.<stream>.<consumer>` 发一条咨询。要留住毒消息，就订阅这条咨询，或者在最后一次失败时自己发布到死信 subject，再用 `Term` 告诉服务器这个消费者不要再试。没人订阅咨询、也没有 `Term` 之前的记录，毒消息就是静默停在流里。

同一个消费者上并发拉取时，两条相同 subject 的消息可以落到两个 worker 上。顺序不会按 subject 自动保持。`MaxAckPending` 默认 1000，限制的是还没 ack 的条数，不是顺序。要严格按流的顺序处理，用有序消费者：它不 ack，发现序号有缺口就从缺口重建，适合回放和巡检，不适合「数据库提交之后再确认」。要按订单号顺序做有副作用的处理，就把订单号编进 subject，一个消费者、`MaxAckPending` 设成 1，或者接受并发然后靠数据库唯一键。

```go
cons, err := js.CreateOrUpdateConsumer(ctx, "ORDERS", jetstream.ConsumerConfig{
    Durable:       "inventory",
    AckPolicy:     jetstream.AckExplicitPolicy,
    FilterSubject: "orders.created",
    DeliverPolicy: jetstream.DeliverNewPolicy,
    MaxDeliver:    5,
    AckWait:       30 * time.Second,
})
cc, err := cons.Consume(func(msg jetstream.Msg) {
    if err := handle(msg.Data()); err != nil {
        _ = msg.NakWithDelay(time.Second)
        return
    }
    _ = msg.DoubleAck(context.Background())
})
defer cc.Stop()
```

`handle` 里先提交自己的数据库事务。`DoubleAck` 等服务器确认这次 ack。`Ack` 写进客户端缓冲就返回，进程停在中间时，`AckWait` 到了会重投。重投仍然靠前面的幂等表。

发件箱要被多个下游各自回放、保留以天计，继续用 Kafka 的分区日志。JetStream 的 Limits 能覆盖「留一个窗口、几个消费者各处理一次」。核心 NATS 覆盖不了这两件事。

## 7. Docker 与 Kubernetes

### 客户端与差异

`CGO_ENABLED=0` 打出来的是不依赖 libc 的静态二进制，可以放进 `distroless/static` 或 scratch。默认打开 cgo 时，二进制动态链接 glibc，拷到 Alpine 上会起不来，因为 Alpine 用的是 musl。需要 cgo 的依赖（例如 librdkafka）就改用带 glibc 的基础镜像，并把 C 库的运行时留在最终镜像里。纯 Go 的 DNS 解析在 `CGO_ENABLED=0` 时生效，企业网里如果依赖 nsswitch 的特殊解析，要在预发验证一次名字能解析到。

```dockerfile
FROM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/app ./cmd/order

FROM gcr.io/distroless/static-debian12
COPY --from=build /out/app /app
USER nonroot:nonroot
EXPOSE 8080
ENTRYPOINT ["/app"]
```

`distroless/static` 带 CA 证书和时区数据，没有 shell。scratch 连证书都没有，访问 HTTPS 会在校验证书时失败。`USER` 放在入口前面，进程不要用 root。拷文件用 `COPY`。`ADD` 还会拉 URL、解压缩包，构建结果会跟着网络变。`EXPOSE` 只是文档。exec 形式让二进制成为 PID 1，才能收到 `SIGTERM`。镜像里没有 shell，健康检查不要写 `curl`，由 kubelet 直接打 HTTP。`.dockerignore` 去掉 `.git`、本地 `.env` 和测试数据。镜像标签用 git 提交号。生产不用 `latest` 作为唯一标识。

日志打到 stdout。需要留存的上传文件进对象存储。只读根文件系统上，真正要写的临时目录用 emptyDir。pprof 的导出文件写到这块盘上，避免写进可写层把节点磁盘打满。

Compose 把应用、MySQL、Redis、队列写在一份 YAML 里，给本地和测试用。服务之间用服务名当主机名。`depends_on` 只保证启动顺序。数据库写 `healthcheck`，应用用 `condition: service_healthy`。健康检查通过只说明端口开了，迁移是否跑完由应用自己重试。生产不用 `network_mode: host`。

### 控制器

Controller Manager 里的控制器，和业务自己写的 Operator，是同一个循环：读期望，看现状，补上差的那一块。再跑一遍如果已经对齐，就什么都不做。订单服务不是这种进程。订单的期望在 MySQL 的行里，用事务和发件箱往前推。控制器的期望在 API Server 里，etcd 存的是集群对象，不存订单行。要写控制器的场合，是期望本身就是一个 CRD：把一份自定义对象落实成 Deployment、Service 或云上的资源。

触发用水平，不用边沿。「收到一次更新就做一次副作用」会在事件丢失或重复时漏掉。调谐函数每次从缓存读出现在的对象，算出世界应该变成什么样，只补这一次的差。函数要能重复执行。

一条对象从 API Server 到调谐函数，经过四段：

1. Reflector 先 List，再从这一次的 `resourceVersion` 接着 Watch。Watch 断了就重新 List。
2. DeltaFIFO 按对象的键把变化积起来。类型有 Added、Updated、Deleted、Sync。一次 Pop 拿到的是上次处理之后发生的这一串，不是一条容量为 1 的通道里被挤掉的单个事件。
3. Informer 把变化写进本地索引，再通知处理函数。Lister 读的是这个索引，不是 API Server。缓存比集群晚一拍。同一个进程里一种资源只建一个 SharedInformer，很多控制器挂在同一次 Watch 上。每个请求新建一个 Watch，会把 API Server 打满。
4. 处理函数只把键放进工作队列。键是 `命名空间/名字`。删除事件如果已经赶不上最后状态，对象会包在 `DeletedFinalStateUnknown` 里，用 `DeletionHandlingMetaNamespaceKeyFunc` 仍能取出键。在 `OnAdd` 里直接调谐，用的是事件里那份已经过时的对象。

工作队列里是三份集合。dirty 是还需要对齐的键。processing 是正被某个 worker 拿着的键。queue 是可以取走的顺序。同一个键加一百次，队列里只有一条。worker 正拿着它时又来了新事件，不会再开一个 worker，`Done` 的时候再放回队列。所以一个键同时只有一个调谐在跑，更新风暴会被收成「再对齐一次」。

```go
func (c *Controller) process(key string) {
    defer c.queue.Done(key)
    obj, exists, err := c.indexer.GetByKey(key)
    if err != nil {
        c.queue.AddRateLimited(key)
        return
    }
    if !exists {
        c.queue.Forget(key)
        return
    }
    if err := c.reconcile(obj); err != nil {
        c.queue.AddRateLimited(key)
        return
    }
    c.queue.Forget(key)
}
```

`GetByKey` 拿到的是索引里的最新对象。成功时 `Forget` 把这个键的退避清零，下一次失败从最短的间隔重新算。失败时 `AddRateLimited`，间隔按这个键指数拉长。`Done` 放在 `defer` 里，包含 panic 被接住的路径。漏了 `Done`，键一直留在 processing 里，后面的事件都不会再被取出来。`AddRateLimited` 发生在 `Done` 之前：键还在 processing 中，只是被标回 dirty，`Done` 时入队一次。

resync 周期走的是本地索引，不会向 API Server 再要一份全量。它给还没在队列里的键补一条 Sync。处理函数看到的更新，旧对象和新对象可以是同一个。处理函数仍然只入队。这个周期是「刚才的 `Done` 漏了、或者处理函数当时出错」的安全网，不是刷新 etcd。`resyncPeriod` 为 0 就没有这张网。对账若要按自己的节奏做，在调谐里 `AddAfter`。

`WaitForCacheSync` 之前不要调谐。初始 List 还没进索引时，缓存是空的，按「对象不存在」去删真实资源，会把集群清掉。

副本跑两个是为了进程挂了还有人接。同时写的只能有一个。选主用 `coordination.k8s.io/v1` 的 Lease：持有者在 `renewTime` 之前续约，`leaseDurationSeconds` 过去之后别人才能拿走。只有领导者启动工作队列。失去领导时，先把 worker 停干净，再取消租约。官方示例要求被租约保护的循环在取消之前结束。先放租约、worker 还在写，下一任已经开始，两个人一起调谐。

这把租约没有 fencing token。旧进程在租约过期之后、自己发现之前，仍可能发出 `Update`。挡住它的是对象上的 `resourceVersion`：拿着旧版本去更新，API Server 拒绝，处理函数重新 Get 再算。租约负责「尽量只有一个写者」，`resourceVersion` 负责「过期的写入失败」。

`controller-runtime` 把上面这套收成 `Reconcile(ctx, Request) error`。返回错误会按退避重新入队，返回 nil 就结束这一轮。要看见队列和索引时用 client-go，要写一个 CRD 的 Operator 时用这一层。两种都不要进订单 API 的进程。

磁盘快照是崩溃一致性，MySQL 可能正写着一页。库的备份仍用 `xtrabackup` 或带 GTID 的逻辑备份。非 root 用户要能写挂载点，Pod 的 `securityContext.fsGroup` 设成镜像里那个用户的组。`distroless` 的 `nonroot` 是 65532，fsGroup 和它对上。

内存按 `GOMEMLIMIT` 加上栈、cgo 和页缓存之外的余量估算，写进 `resources.requests` 和 `limits`。`GOMEMLIMIT` 设在 limit 的八到九成。CPU 的 limit 会触发节流。1.25 起 `GOMAXPROCS` 会跟着 limit 走，GC 不再按整机核数把配额打满；limit 仍然是吞吐量上限，突发会被 P 的个数卡住。IO 型的服务把 CPU limit 设得明显高于 request，或者只设 request、用命名空间的 LimitRange 兜住上限。内存 limit 仍然要设。

HPA 看 CPU 时，进程经常在等数据库，CPU 很低但连接池已经满了。更有用的是正在处理的请求数、`database/sql` 的等待时间、Redis 池的占用。这些做成自定义指标再交给 HPA。队列堆积用 KEDA 按 lag 扩消费者。堆使用率不适合当扩容信号，GC 之后 RSS 也不会立刻回到零。goroutine 数可以当饱和度的参考，它涨往往是下游变慢，扩容之前先确认下游还能接。

Pod 进入 Terminating 之后，端点摘除和 `preStop` 并行发生。摘除要等 kube-proxy 或 eBPF 刷新，这段时间新请求还会进来。`preStop` 里先等几秒，再让进程处理 `SIGTERM`。镜像里没有 shell，不能写 `sh -c sleep`。用生命周期自带的 sleep：

`terminationGracePeriodSeconds` 从停机流程开始算，到点还没退出就 `SIGKILL`。preStop 的等待加上 `Shutdown` 的超时要小于这个值。默认宽限 30 秒，preStop 睡 10 秒、优雅停机再要 30 秒，就会在事务还没结束时被强杀。

## 8. 微服务

### 客户端与差异

进程之间有两条常用的调用方式。HTTP 加 JSON 用进程级的 `http.Client`，网关、外部伙伴和语言不同的调用方都走它。内部、字段稳定、调用频繁时用 gRPC。对外的 API 仍留在 HTTP。

- 超时：每次下游调用都有上限，拨号、读响应头、整次调用分开。上下文的截止时间从入口的剩余时间往下传，不再用自己原来的一整段。
- 重试：有次数、有抖动，只打幂等接口。重试会放大流量。
- 熔断：连续失败或慢调用比例过高之后暂时不再调用。半开时放少量探测。打开期间返回缓存里的旧数据，或一个明确的稍后再试。
- 舱壁：每个下游一把 `semaphore.Weighted` 和一份 `MaxConnsPerHost`。支付慢只占满支付的额度，查询还剩自己的连接。
- 限流：在入口按用户和接口收住，在服务里按自己的容量再收一层。`golang.org/x/time/rate` 是进程内的令牌桶。
- 过载拒绝：正在处理的请求数到了上限就直接 503，带 `Retry-After`，不再排队。

Go 没有固定大小的工作线程池。请求一多，goroutine 会一直创建，然后堵在借数据库连接上。延迟已经变高时还继续排队，在途请求按「并发 ≈ 到达率 × 停留时间」继续涨，把后面的请求一起拖死。上限按连接池和可接受的等待时间来定，不按机器还能再开多少 goroutine 来定。

计数在进程内时，每个副本各算各的。入口限流放在网关，效果对所有副本同时生效。分布式的令牌桶放在 Redis，用一段 Lua 做完取令牌。进程内的桶只挡突发，不代替全局配额。

sentinel-golang 可以把流控、熔断和热点参数收成规则，和 Java 侧的 Sentinel 是同一套概念。已经在用那套规则时再引入。网关的限流和服务里的信号量同时存在是正常的，两套熔断同时对同一个下游计数，阈值会对不上，只留一处。

```go
func (c *PayClient) Pay(ctx context.Context, key string, body []byte) (*http.Response, error) {
    if err := c.sem.Acquire(ctx, 1); err != nil {
        return nil, err
    }
    defer c.sem.Release(1)
    req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/pay", bytes.NewReader(body))
    if err != nil {
        return nil, err
    }
    req.Header.Set("Idempotency-Key", key)
    return c.client.Do(req)
}
```

`nacos-sdk-go` v2 走 gRPC，端口是 HTTP 端口加 1000，8848 旁边是 9848。Data Id 用「应用名-环境.后缀」。共享配置和扩展配置分成不同 Data Id，后读到的覆盖先读到的。命名空间或分组写错时读到空内容。监听回调里替换进程内的配置对象。已经建立的数据库连接池不会因为配置文本变了就自动换主机，换地址要重建 `*sql.DB`。

回调不一定跑在处理请求的 goroutine 上。回调里只解析文本、换上一个不可变配置对象。解析失败保持旧配置。本地缓存目录在连不上服务器时用来启动。容器根文件系统只读时，把这个目录指到可写的 emptyDir。

注册用临时实例：心跳在，实例就在；心跳没了，服务器超时后摘掉。持久实例没有心跳，崩溃后会一直留在列表里。调用方使用订阅来的健康实例，按权重选。进程退出要反注册。在 Kubernetes 里，就绪探针已经在做摘除，再注册一份 Nacos 就会有两套实例列表。

Kubernetes 自己的协调是 etcd，不经过 Nacos。业务要做选主、配置的有序变更、或者一把带租约的锁时，直接用 etcd 的数据面，不再套一层注册中心。

每次修改让集群的 revision 加一，这是一把只增的逻辑钟。Watch 从上次看见的 revision 接着收；这个 revision 已经被压缩，服务端会取消这次 Watch 并返回 compacted，客户端要先按当前 revision 做一次全量读，再从新的位置看。租约带 TTL，客户端大约按 TTL 的三分之一续约。进程停了，挂在这个租约上的键一起消失。

选主用 `concurrency.Session` 和 `Election`。候选人在同一个前缀下写键，创建 revision 最小的那个是主。`Election.Rev` 是这任领导的 fencing token。写下游时带上它，序号更小的写入拒绝。只等租约过期，旧主在过期前仍可能把更新写出去。Redis 那一节的 token 比对解决的是「别删掉别人的锁」；跨进程的资源还要这把只增的序号。

## 10. 系统设计

### 客户端与差异

### 金额和时间

金额不用 `float64`。二进制浮点表示不了大多数十进制小数，`0.1` 加一千次对不上 `100`。库里的金额用整数的最小货币单位，例如分，列类型是 `BIGINT`。需要小数运算（税率、汇率）时用十进制类型，结果再按业务规则舍入到分。MySQL 的 `DECIMAL` 扫进 `float64` 会把精度丢掉，驱动侧扫成字符串或整数再解析。币种和数值放在一起，避免一个服务按元、另一个服务按分解读同一个字段。

时间用 `time.Time` 和 `time.Duration`，不要用裸的 `int` 表示「过多少毫秒」，字段名里也写上单位。`time.Now` 同时带墙上时钟和单调钟。`time.Since`、两边都有单调读数时的 `Sub`，不看墙上时钟，NTP 把时间拨回去也不会算出负的耗时。比较两个时刻用 `Equal`。`==` 还会比 Location 和单调读数，JSON 往返会丢掉单调读数，于是 `==` 失败、`Equal` 成功。日历上的「下一天」用 `AddDate`，固定的 24 小时用 `Add`。夏令时和月末都让「加 24 小时」和「加一天」不是同一件事。订单过期写清楚是哪一种。

## 11. 可观测性

### 客户端与差异

```go
logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
slog.SetDefault(logger)
```

请求 id 放在 context 里，`InfoContext` 从上下文取。OpenTelemetry 的当前 span 里有 trace_id，和日志字段对齐，日志平台才能从一条错误跳到整条追踪。`Error` 带上 `err`，栈在日志系统里，不在 HTTP 响应里。`slog` 的默认文本格式不适合采集，生产用 JSONHandler。

`promhttp.Handler` 暴露在管理端口的 `/metrics`，由采集器拉取，不和业务端口一起对公网。Go 进程是一个，没有多 worker 各算各的问题。运行时自带的指标（堆、GC、goroutine、调度延迟）和业务指标放在一起看。

Go 用 OpenTelemetry SDK。`TracerProvider` 加上 `BatchSpanProcessor`，导出到 OTLP 收集器。收集器再送到后端。导出放在进程外的收集器上，应用不直接对后端的地址负责。`otelhttp`、Gin 的 instrumentation、数据库和 Redis 的包装会读进来的头、给出去的调用注入头。进程退出时 `Shutdown`，把还没导出的 span 刷出去，宽限时间要留这一步。

```go
tp := sdktrace.NewTracerProvider(
    sdktrace.WithBatcher(otlpExporter),
)
otel.SetTracerProvider(tp)
otel.SetTextMapPropagator(propagation.TraceContext{})
```

span 上只放定位需要的属性：订单 id、下游地址、重试次数。SQL 可以记语句模板，不记绑定进去的隐私参数。1.25 的 flight recorder 补的是进程内的调度和 GC，和这条跨服务的追踪是两份材料，慢请求先看追踪，怀疑运行时再倒 recorder。

每个告警带一个下一步：看哪张仪表盘，先查哪个下游。没有下一步的告警会在几次之后被关掉。就绪失败和存活重启分开告，前者是依赖，后者是进程自己。`OOMKilled` 和「GC 把 CPU 打满但进程还在」分开告，前者加内存或查泄漏，后者先看分配速率和 `GOMEMLIMIT`。

然后看饱和，而不是先重启。正在处理的请求数、goroutine 数、连接池里正在用的连接、池等待时间。池等待升高，请求堆在应用里，原因在池子后面的数据库、Redis 或下游。goroutine 数升高、CPU 不高，多半是都堵在 IO 上。CPU 升高且栈集中在 `runtime.gc` 和标记辅助，是分配太快或 `GOMEMLIMIT` 太紧。

## 12. 云平台

### 客户端与差异

连接被重置后，下一次使用会碰到 `driver.ErrBadConn`，池会丢掉这条连接再换。`ConnMaxLifetime` 让旧主上的连接在切换后不会留太久。`rejectReadOnly=true` 避免继续往已经变成只读的旧主上写。

## 13. 安全底线

### 客户端与差异

`database/sql` 的 `?` 是占位符，驱动负责绑定。GORM 的 `Where("id = ? AND user_id = ?", orderID, userID)` 同样走绑定。`fmt.Sprintf` 把路径参数拼进 `Raw`，解析器会把用户的引号当成语法。`IN` 列表用占位符展开，不把一串 id 连成一段 SQL。`ORDER BY` 的列名只能来自白名单，不能从查询参数直接拼进去。

```go
var order Order
err := db.WithContext(ctx).
    Where("id = ? AND user_id = ?", orderID, userID).
    Take(&order).Error
if errors.Is(err, gorm.ErrRecordNotFound) {
    http.Error(w, "not found", http.StatusNotFound)
    return
}
```

登录失败和账号不存在返回同一句话。日志里不写密码、验证码和完整令牌。令牌和分布式锁的 token 用 `crypto/rand` 生成，`math/rand` 的序列可以预测。令牌的签发和注销按网关那一节。内部服务之间用单独的身份，不把用户的访问令牌转发到和这次请求无关的下游。

pprof、`/metrics` 和调试路由只绑在内网管理端口，和业务端口的认证分开。Gin 的 Release 模式关掉调试输出。错误响应不带栈和 SQL。`html/template` 会转义，拼 HTML 时不用 `text/template` 直接把用户内容嵌进去。密钥用角色的临时凭证，不进镜像。依赖在流水线里跑 `govulncheck`。

## 依据

与另外两份笔记相同的链接在 `00-通用机制.md` 的依据。这里只留这一语言的客户端和运行时。

- [database/sql 连接池](https://go.dev/doc/database/manage-connections)，[GORM 事务](https://gorm.io/docs/transactions.html)，[sqlc](https://docs.sqlc.dev/)，[TiDB 架构](https://docs.pingcap.com/tidb/stable/tidb-architecture/)，[TiDB 隔离级别](https://docs.pingcap.com/tidb/stable/transaction-isolation-levels/)，[TiDB 悲观事务](https://docs.pingcap.com/tidb/stable/pessimistic-transaction/)
- [Go 1.27 发布说明](https://go.dev/doc/go1.27)，[泛型方法](https://go.dev/blog/generic-methods)，[泛型的字典和 GC shape](https://go.googlesource.com/proposal/+/master/design/generics-implementation-dictionaries-go1.18.md)，[Go 1.26 发布说明](https://go.dev/doc/go1.26)（Green Tea GC 默认开启，goroutine leak profile 当时还是实验），[Go 1.25 发布说明](https://go.dev/doc/go1.25)，[容器里的 GOMAXPROCS](https://go.dev/blog/container-aware-gomaxprocs)
- [Go 1.24 发布说明](https://go.dev/doc/go1.24)，[Swiss Table map](https://go.dev/blog/swisstable)，[Go 内存模型](https://go.dev/ref/mem)，[GC 指南](https://go.dev/doc/gc-guide)，[分配器](https://go.dev/src/runtime/malloc.go)（8KB 页、32KB 以下走 size class、tiny 块 16 字节），[PGO](https://go.dev/doc/pgo)，[单调钟](https://pkg.go.dev/time#hdr-Monotonic_Clocks)
- [net/http](https://pkg.go.dev/net/http)，[Gin](https://gin-gonic.com/docs/)
- [Redis 持久化](https://redis.io/docs/latest/operate/oss_and_stack/management/persistence/)，[集群规格](https://redis.io/docs/latest/operate/oss_and_stack/reference/cluster-spec/)，[分布式锁](https://redis.io/docs/latest/develop/clients/patterns/distributed-locks/)，[HEXPIRE](https://redis.io/docs/latest/commands/hexpire/)，[BF.ADD](https://redis.io/docs/latest/commands/bf.add/)，[go-redis](https://github.com/redis/go-redis)，[锁过期后的 fencing token](https://martin.kleppmann.com/2016/02/08/how-to-do-distributed-locking.html)
- [gRPC 核心概念](https://grpc.io/docs/what-is-grpc/core-concepts/)，[gRPC Go](https://grpc.io/docs/languages/go/)，[JWT](https://datatracker.ietf.org/doc/html/rfc7519)
- [RocketMQ 客户端](https://github.com/apache/rocketmq-clients)，[JetStream 保留策略](https://docs.nats.io/learn/jetstream/retention-policies)，[JetStream 应答](https://docs.nats.io/learn/jetstream/acknowledgment)，[nats.go](https://github.com/nats-io/nats.go)
- [Kubernetes Pod 生命周期](https://kubernetes.io/docs/concepts/workloads/pods/pod-lifecycle/)，[持久卷](https://kubernetes.io/docs/concepts/storage/persistent-volumes/)，[client-go DeltaFIFO](https://github.com/kubernetes/client-go/blob/master/tools/cache/delta_fifo.go)，[client-go 选主示例](https://github.com/kubernetes/client-go/blob/master/examples/leader-election/main.go)
- [Nacos Go SDK](https://github.com/nacos-group/nacos-sdk-go)，[etcd 的 revision、Watch 和租约](https://etcd.io/docs/v3.7/learning/api/)，[groupcache](https://github.com/golang/groupcache)
- [OpenTelemetry Go](https://opentelemetry.io/docs/languages/go/)，[Uber Go 风格指南里的时间](https://github.com/uber-go/guide/blob/master/style.md)
