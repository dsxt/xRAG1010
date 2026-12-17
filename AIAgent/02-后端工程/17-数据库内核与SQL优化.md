# 数据库内核与 SQL 优化

> 口径：2026-12-11。`02-后端工程/` 的深化篇之四。
> 定位：补 `后端基础/传统后端-Go.md` 第 1 章（MySQL）之外的**内核与优化细节**：索引失效、深分页、EXPLAIN、事务与锁、WAL、B+ 树并发。

## 1. 索引失效场景

| 场景 | 为什么失效 |
| --- | --- |
| 对索引列做函数 / 计算 | `WHERE DATE(create_time) = '...'`、`WHERE a+1 = 5` |
| 隐式类型转换 | 字符串列写数字、字符集 / 排序规则不一致 |
| 最左前缀被破坏 | 联合索引 `(a,b,c)` 只按 `b` 或 `c` 查 |
| 前导通配 | `LIKE '%abc'`；`LIKE 'abc%'` 可以用 |
| `OR` 的一侧无索引 | 优化器可能全表扫描 |
| 范围过大 | 优化器认为全表更便宜，主动放弃索引 |
| `!=` / `NOT IN` / `NOT LIKE` | 通常不走索引 |
| `ORDER BY` 与 `WHERE` 用的不是同一组索引 | 要额外 filesort |

**判据**：不是「有没有索引」，是「优化器估出来的代价走索引划不划算」。看 `EXPLAIN`，不要背口诀。

## 2. EXPLAIN 各字段

| 字段 | 看什么 |
| --- | --- |
| `type` | 访问方式：`const` / `eq_ref` / `ref` / `range` / `index` / `ALL`，越靠后越差 |
| `key` | 实际用了哪个索引；`NULL` 表示没用 |
| `key_len` | 用了索引的多少列；判断联合索引用到第几列 |
| `rows` | 估计要扫多少行；和实际行数对照看估计准不准 |
| `filtered` | 过滤后剩下的比例 |
| `Extra` | `Using index`（覆盖索引）、`Using where`、`Using temporary`、`Using filesort`、`Using index condition` |

**`EXPLAIN ANALYZE`**（MySQL 8.0.18+）给的是**实际执行**的行数和时间，比估计值可靠。优化慢查询时先看实际值再改索引。

**覆盖索引**：查询需要的列都在索引里，`Extra` 出现 `Using index`，不用回表。

## 3. 深分页

| 做法 | 适用 | 代价 |
| --- | --- | --- |
| `LIMIT n, m` | 页很浅 | 越深越慢：要扫并丢弃前 n 行 |
| **游标（seek）**：`WHERE id > last_id ORDER BY id LIMIT m` | 主键或有序索引列 | 不能用在前一页跳页；深分页快且稳定 |
| 子查询先取主键再回表 | 必须按非主键排序 | 多一次子查询，但回表只回少量行 |
| 业务上禁止深翻 | 搜索 / 列表场景 | 最省事 |

**核心**：深分页慢在「扫完前 n 行再丢」，不是「返回 m 行」。游标把「扫 n 行」变成「从某个位置继续走」。

## 4. 事务与 MVCC

| 隔离级别 | 读什么 | 问题 |
| --- | --- | --- |
| READ UNCOMMITTED | 未提交 | 脏读 |
| READ COMMITTED | 已提交，每次读新快照 | 不可重复读 |
| REPEATABLE READ（默认） | 事务**第一次一致性读**时生成的 Read View（`BEGIN` 本身不生成视图） | 幻读（InnoDB 用 next-key lock 解决大部分） |
| SERIALIZABLE | 加锁读 | 最高一致性，最低并发 |

**MVCC 解决的是「读不阻塞写」**：读走历史版本（undo log 链），写走当前版本。可见性由事务快照决定，不是「读到最新」。

**幻读 vs 不可重复读**：不可重复读是「同一行两次读值不同」；幻读是「同一条件两次查行数不同」。InnoDB 在 REPEATABLE READ 下用 next-key lock（记录锁 + 间隙锁）解决。

## 5. 锁与死锁

| 点 | 说明 |
| --- | --- |
| 记录锁 | 锁某一行 |
| 间隙锁 | 锁一个区间，防插入，解决幻读 |
| next-key lock | 记录锁 + 间隙锁 |
| 意向锁 | 表级，表明「我要锁某些行」，和表级锁互斥判断 |
| 自增锁 | 自增列的并发写 |

**死锁检测**：等待图成环即死锁。回滚时选**代价最小**的事务（按回滚成本评估），不是随机挑一个。

**减少死锁**：访问顺序一致、事务尽量短、索引合理（减少锁范围）、避免长时间持有间隙锁。

## 6. WAL 与崩溃恢复

| 日志 | 作用 |
| --- | --- |
| redo log | **先写日志再改数据**；崩溃后重放已提交的修改 |
| undo log | 记录旧值；用于 MVCC 和回滚 |
| binlog | 逻辑日志，用于复制和时间点恢复 |

**崩溃恢复**：redo 重放日志里**全部**记录（含未提交的），提交与否靠 binlog 与引擎的 prepare / commit 标记判定，然后 undo 回滚未提交。**日志先行（WAL）是持久性的根**：数据页可以后写，日志必须先落盘。

**为什么 redo 比直接改页便宜**：把「随机写 16KB 的页」换成「顺序追加几十字节的日志」，再配合组提交把多次 `fsync` 合并。

## 7. B+ 树与并发

| 点 | 说明 |
| --- | --- |
| 非叶子只存键和指针 | 一页 16KB 能放上千个索引项，树高通常 3–4 层 |
| 叶子存全量数据 | 聚簇索引里，主键索引的叶子就是行 |
| 双向链表 | 叶子间有前后指针，范围查询顺序扫 |
| 节点分裂 | 插入导致页满时分裂；并发下要加页级锁（latch） |
| 锁耦合（latch crabbing） | 从根往下逐级加锁、到目标层再释放上层，减少并发冲突 |

**回表**：二级索引先拿到主键，再回聚簇索引取整行。覆盖索引可以避免回表。

## 8. 提交的两阶段与页的可靠性

### 8.1 redo 与 binlog 的两阶段提交

```text
prepare（redo 落盘，标记 prepare）
  → 写 binlog 并落盘
    → commit（redo 标记 commit）
```

**为什么需要**：redo 是引擎内物理日志，binlog 是逻辑日志，两者要一致才能保证主从一致和崩溃恢复正确。崩溃后按「prepare + binlog 完整」判定提交，「prepare 但 binlog 不完整」判定回滚。

### 8.2 doublewrite、change buffer、Buffer Pool

| 机制 | 解决什么 |
| --- | --- |
| doublewrite | 写数据页时先写一份连续的双写缓冲，防止「页写了一半」的 torn page |
| change buffer | 非唯一二级索引的修改先缓存，页被读到时再合并，减少随机读 |
| Buffer Pool 的 old / young LRU | 新读入的页先进 old 区，间隔一段时间再次被访问才进 young 区，防止全表扫描冲掉热数据 |

### 8.3 Read View 可见性判断

判断一条记录对当前事务是否可见，看四个值：

| 值 | 含义 |
| --- | --- |
| `m_ids` | 生成 Read View 时仍活跃的事务 id |
| `min_trx_id` | 活跃事务里最小的 id |
| `max_trx_id` | 下一个将要分配的事务 id |
| `creator_trx_id` | 生成这个 Read View 的事务 id |

规则：`trx_id < min_trx_id` 可见；`trx_id >= max_trx_id` 不可见；落在中间则看是否在 `m_ids` 里——在则不可见，不在则可见。

### 8.4 元数据锁（MDL）与插入意向锁

| 锁 | 说明 |
| --- | --- |
| MDL | DDL 要拿表的元数据锁；**长事务持有 MDL 读锁时，DDL 会排队，后面的 DML 也一起被堵住** |
| 插入意向锁 | 插入前在间隙上加的意向锁，多个插入意向锁之间不互斥，只和间隙锁冲突 |

**长事务 + DDL 是经典事故**：一个没提交的长查询占着 MDL 读锁，此时一条 `ALTER TABLE` 排队，后面所有对该表的写入全部排队。要避免：DDL 前先看长事务；给 DDL 设 `lock_wait_timeout`。

## 9. 常见坑

- **以为有索引就快**：优化器估全表更便宜时照样全表。
- **对索引列做函数**：`WHERE DATE(t)`、`WHERE a+1`，索引直接失效。
- **深分页用 `LIMIT n, m`**：n 一大就扫爆。
- **长事务持有间隙锁**：把并发全堵住。
- **把 binlog 当 redo**：一个是逻辑复制，一个是物理恢复，不是一回事。
- **只看估计值不看实际值**：`EXPLAIN` 的 `rows` 是估计，`EXPLAIN ANALYZE` 才是实际。

## 10. 自检问题

- `WHERE a = 1 OR b = 2` 为什么可能不走索引？
- `Using index` 和 `Using index condition` 差在哪？
- 深分页为什么慢？游标怎么写？
- 幻读和不可重复读差在哪？InnoDB 怎么解决幻读？
- 死锁时回滚哪个事务？
- redo 和 binlog 分别解决什么？

## 11. 依据

- `后端基础/传统后端-Go.md` 第 1 章（MySQL）：索引、事务、隔离与锁、复制与高可用、SQLAlchemy / GORM / MyBatis 与连接、分库分表。
- `后端基础/传统后端-Java.md` 第 1 章、`后端基础/传统后端-Python.md` 第 1 章：同一套机制的三语言落地。
- `06-容错与降级.md`（锁与超时）、`08-消息队列与幂等.md`（发件箱与唯一约束）。

## 依据

PostgreSQL 的页面于 2026-12-17 打开。MySQL 8.4 手册对本次请求返回 403，下面仍是官方手册路径。

- MySQL 8.4 EXPLAIN：<https://dev.mysql.com/doc/refman/8.4/en/explain.html>
- InnoDB 锁：<https://dev.mysql.com/doc/refman/8.4/en/innodb-locking.html>
- PostgreSQL MVCC：<https://www.postgresql.org/docs/current/mvcc.html>
