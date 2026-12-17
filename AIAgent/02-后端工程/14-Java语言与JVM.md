# Java 语言与 JVM

> 口径：2026-12-11。`02-后端工程/` 的深化篇之一。
> 定位：补 `后端基础/传统后端-Java.md` 第 4 章（JVM）之外的**语言与运行时细节**。这些是面经高频、而笔记里只提一句或没有的部分。
> 用法：按主题查，不必顺序读；每条给出「机制 → 容易错在哪 → 怎么验」。

## 1. 集合框架

### 1.1 HashMap

| 点 | 机制 | 容易错在哪 |
| --- | --- | --- |
| 结构 | 数组 + 链表 + 红黑树 | 只答「数组加链表」会漏掉树化 |
| 树化 | 链表长度 ≥ 8 且数组容量 ≥ 64 转红黑树 | 两个条件都要，只有长度不够不树化 |
| 退化 | 红黑树节点 ≤ 6 退化回链表 | 与树化阈值不同，别记混 |
| 扩容 | 容量翻倍（2 的幂），默认负载因子 0.75 | 容量必须是 2 的幂，影响 `(n-1) & hash` 的定位 |
| 树化后查询 | 红黑树 O(log n) | 链表 O(n)，哈希冲突多时差距明显 |

**为什么扩容要 2 的幂**：用 `(n-1) & hash` 代替取模，速度快且分布均匀；容量不是 2 的幂时这个优化不成立。

### 1.2 ArrayList / LinkedList / HashSet

- **ArrayList**：数组，默认扩容约 1.5 倍；随机访问快，中间插入要搬移。
- **LinkedList**：双向链表；插入删除快，随机访问慢，缓存局部性差。
- **HashSet**：底层是 HashMap 的 key；**`equals` 和 `hashCode` 必须一起重写**，只重写一个会导致「相等却存两份」或「找不到」。

**`equals` / `hashCode` 契约**：相等对象必须 hashCode 相同；hashCode 相同不一定 equals。可变字段参与 hashCode 计算时，放进 Set 后再改字段会找不到。

### 1.3 ConcurrentHashMap

- JDK 8 起是 **CAS + synchronized（锁桶/锁节点）**，不是分段锁（那是 JDK 7 的 Segment）。
- 读操作大多不加锁；写操作对桶头或节点加锁。
- `size()` 不是原子的精确值（`mappingCount` 同样是近似值）。要精确计数用 `AtomicLong` 或数据库；`LongAdder` 适合高竞争统计，**不是精确值**，也不适合当版本号。

## 2. String、常量池与装箱

| 点 | 机制 |
| --- | --- |
| `String` 不可变 | 复用安全、可作 HashMap key、天然线程安全 |
| `intern()` | 把字符串放进常量池并返回池内引用；池里已有则返回同一个 |
| `new String("a")` 与 `"a"` | 前者一定新对象；后者可能复用常量池 |
| `StringBuilder` | 可变、非线程安全；`StringBuffer` 是同步版 |
| `Integer` 缓存 | **默认缓存 -128 ~ 127**；超出范围 `==` 为 false，应 `equals` |

**最容易错**：`Integer a = 127, b = 127` → `a == b` 为 true；`Integer a = 128, b = 128` → 为 false。比较装箱类型用 `equals`。

## 3. 面向对象与关键字

| 点 | 说明 |
| --- | --- |
| 接口 vs 抽象类 | 接口可多实现、默认方法；抽象类单继承、可带状态和部分实现 |
| `final` 变量 | 基本类型不可改值；引用类型不可改指向，**对象内容仍可改** |
| `final` 方法 / 类 | 不可重写 / 不可继承 |
| `static` | 属于类不属于实例；静态块在类加载时执行一次 |
| 多态 | 编译期看引用类型，运行期看实际对象；**成员变量没有多态**，看声明类型 |

## 4. JVM 运行时数据区

| 区域 | 线程 | 放什么 | 常见错误 |
| --- | --- | --- | --- |
| 程序计数器 | 私有 | 当前执行到哪一条字节码 | 唯一不会 OOM 的区域 |
| Java 虚拟机栈 | 私有 | 栈帧：局部变量、操作数栈、动态链接、返回地址 | 深度不够 → `StackOverflowError` |
| 本地方法栈 | 私有 | native 方法 | 同上 |
| 堆 | 共享 | 对象实例 | `OutOfMemoryError: Java heap space` |
| 方法区（元空间） | 共享 | 类信息、常量、静态变量 | `OutOfMemoryError: Metaspace`（JDK 8 起用本地内存，不再是永久代） |
| 代码缓存（Code Cache） | 共享 | JIT 编译后的本地代码 | 少见但可配 `-XX:ReservedCodeCacheSize` |
| 直接内存 | 共享 | NIO 的堆外缓冲 | 不在堆内，但仍会 OOM |

**元空间不是永久代**：JDK 8 起永久代被移除，类元数据放本地内存的元空间，默认只受物理内存限制。

## 5. GC

### 5.1 三种基础算法

| 算法 | 做什么 | 代价 |
| --- | --- | --- |
| 标记-清除 | 标记后清掉垃圾 | 产生内存碎片 |
| 复制 | 存活对象搬到另一块 | 内存利用率减半，但无碎片；新生代常用 |
| 标记-整理 | 存活对象向一端移动 | 无碎片，适合老年代；移动成本高 |

**分代假设**：大部分对象朝生夕死。新生代用复制（From / To 两块 Survivor），老年代用标记-清除或标记-整理。

### 5.2 收集器

| 收集器 | 定位 | 现状 |
| --- | --- | --- |
| Serial / Parallel | 单线程 / 多线程 stop-the-world | 简单场景 |
| CMS | 并发标记清除，追求低停顿 | **JDK 9 标记废弃、JDK 14 移除**，面经里仍在考 |
| G1 | 分区（Region）+ 可预测停顿 | 当前默认 |
| ZGC | 并发整理，停顿极短 | 大堆低延迟 |
| Shenandoah | 与 ZGC 同类目标 | 另一实现 |

**G1 的关键**：把堆划成等大的 Region，按回收价值排序回收，不是整块新生代 / 老年代一刀切。

## 6. 类加载

| 阶段 | 做什么 |
| --- | --- |
| 加载 | 读字节流，生成 Class 对象 |
| 验证 | 格式、语义、字节码、符号引用 |
| 准备 | 给静态变量分配内存并设默认值 |
| 解析 | 符号引用转直接引用 |
| 初始化 | 执行 `<clinit>`：静态块和静态变量赋值 |

**双亲委派**：先交给父加载器，父不行才自己加载。作用是避免核心类被替换，不是为了「省加载」。

**`ClassNotFoundException` vs `NoClassDefFoundError`**：前者是加载阶段找不到，后者是编译期有、运行期没有。

## 7. 线程与并发

| 点 | 说明 |
| --- | --- |
| 六种状态 | NEW / RUNNABLE / BLOCKED / WAITING / TIMED_WAITING / TERMINATED |
| `wait` vs `sleep` | `wait` 释放锁，`sleep` 不释放 |
| `synchronized` vs `ReentrantLock` | 后者可中断、可超时、可公平、可多条件；偏向锁 JDK 15 起默认关闭，后续版本删除实现 |
| `volatile` | 保证可见性和禁止指令重排，**不保证原子性** |
| `ThreadLocal` | 每线程一份副本；**用完必须 `remove()`**，尤其在线程池里，否则泄漏且串数据 |

**ThreadLocal 在线程池里的两个坑**：内存泄漏（Entry 弱引用但 value 强引用）和数据串（上一个请求的值被下一个请求读到）。

## 8. 虚拟线程、Scoped Values 与 JMM

### 8.1 虚拟线程（JEP 444 / JEP 491）

| 点 | 说明 |
| --- | --- |
| 是什么 | 由运行时调度、挂起时不占 OS 线程的轻量线程；阻塞 I/O 时自动卸载（unmount） |
| 卸载条件 | 阻塞在 JDK 支持的 I/O 上才卸载；**`synchronized` 块内阻塞会钉住载体线程** |
| JDK 变化 | JDK 21–23 在 `synchronized` 上钉住；**JDK 24（JEP 491）起不再钉住** |
| 不适合 | CPU 密集计算（没有卸载收益）；需要线程局部状态且依赖线程身份的旧代码 |
| 适用 | 大量阻塞 I/O 的服务；`Executors.newVirtualThreadPerTaskExecutor()` |

**最容易被追问**：为什么 `synchronized` 会钉住？因为虚拟线程挂起时需要保留 monitor 状态，早期实现选择在块内不卸载。

### 8.2 Scoped Values（JEP 506）

不可变的、绑定到调用范围的值传递方式，用来替代 `ThreadLocal` 的两个老问题：可变性（任何人都能改）和继承（线程池里不清理就泄漏）。绑定在 `Runnable` / `Callable` 的作用域上，作用域结束自动失效。

### 8.3 JMM happens-before

| 规则 | 含义 |
| --- | --- |
| 程序次序 | 同一线程内，前面的操作先于后面的 |
| 监视器锁 | 解锁先于后续对同一锁的加锁 |
| volatile | 对一个 volatile 变量的写先于后续对它的读 |
| 线程启动 | `Thread.start()` 先于该线程内的任何操作 |
| 线程终止 | 线程内的所有操作先于 `join()` 返回 |

**`volatile` 的边界**：保证可见性和禁止重排，**不保证原子性**；`long` / `double` 的非 volatile 读写在 32 位平台上不保证原子。

## 9. 自检问题

- `HashMap` 什么时候树化、什么时候退化？两个阈值一样吗？
- `Integer a = 128` 和 `Integer b = 128` 为什么 `==` 是 false？
- 元空间和永久代差在哪？
- CMS 现在还能用吗？默认收集器是什么？
- `synchronized` 和 `ReentrantLock` 在可中断、超时、公平性上差在哪？
- 线程池里用 `ThreadLocal` 忘记 `remove()` 会发生什么？

## 10. 依据

- `后端基础/传统后端-Java.md` 第 4 章（操作系统与 JVM）：可见性与锁、线程池、类加载、磁盘 IO 与零拷贝。
- Go 侧对照：`16-Go运行时深挖.md`。
- 面经里这一组的出现频率见 `10-面试/05-面经/00-面经索引.md`。

## 依据

以下页面于 2026-12-17 核对。

- HashMap：<https://docs.oracle.com/en/java/javase/21/docs/api/java.base/java/util/HashMap.html>
- 虚拟线程（JEP 444）：<https://openjdk.org/jeps/444>
- 垃圾回收调优导论：<https://docs.oracle.com/en/java/javase/21/gctuning/introduction-garbage-collection-tuning.html>
