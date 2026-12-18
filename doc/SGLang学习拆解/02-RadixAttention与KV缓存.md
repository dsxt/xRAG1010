# 02 RadixAttention 与 KV 缓存

> 源码快照：`C:\xProject\sglang`，git `adda3cac780823613a2cc06d548063242a81ca63`（2026-12-18）。所有行号只对这一棵树有效。
> 下面的匹配、分裂、锁和淘汰读的是 `mem_cache/radix_cache.py`。默认构造已经不是这个类，见下一节。`unified_radix_cache.py` 本体这次没读。

---

## 默认构造的是哪一个类

`build_kv_cache` 只在一处造树：`kv_cache_builder.py:591` 调用 `create_tree_cache`。`registry.py:283-298` 在 `--radix-cache-backend` 为空时走 `default_radix_cache_factory`（`:86-154`）。未设 backend、也没开下面这些开关时，落点是 `create_unified_radix_cache`，里面 `cache = UnifiedRadixCache(params)`（`:232`）。

例外：

- 关掉 radix，且是纯 SWA，并且 decode retraction 不是 `host_pool`：`PureSWARadixCache`（`:94-101`）。关掉 radix 的其余情况仍走 unified（`:102`）。
- `enable_lmcache`：`LMCacheUnifiedRadixCache`（`:104-130`）。
- `enable_unified_cache_external_linker`：unified（`:132-133`）。
- 缓存开着且是纯 SWA：`PureSWARadixCache`（`:135-138`）。
- `enable_flexkv`：flexkv 工厂（`:140-152`），那个类继承 `RadixCache`（`storage/flexkv/flexkv_radix_cache.py:74`）。

`radix_cache.py` 仍是旧树的节点、锁和淘汰。unified 的句柄是 `NodeId`，那部分留在未读清单。

## 结论（先看这三条）

1. **radix tree 存的不是 KV，是「token 前缀 → KV 槽位下标」的映射**。`TreeNode.value` 是一个 `int64` 张量，装着这条边上每个 token 对应的物理槽位号（`radix_cache.py:557` 的 `.to(dtype=torch.int64, copy=True)`）。节点分裂时 clone 的也是这个下标张量（`:776`、`:779`），**KV 数据一个字节都不复制**。这是「共享前缀」便宜的根源。
2. **「能不能被淘汰」由引用计数决定，不是由树结构决定**。`lock_ref > 0` 的节点永远进不了 `evictable_leaves`（`radix_cache.py:880-893`）；`inc_lock_ref`（`:672`）沿父链一路加，`dec_lock_ref`（`:687`）沿父链减。一个在跑的请求锁住的是「根到它那个节点的整条路径」，所以**忘记 unlock 就是永久泄漏**。
3. **「显存预算」有三层，不是一层**。① 池子有多大：由 `mem_fraction_static` 和每 token 字节数算出来（`kv_cache_configurator.py:3685`、`model_executor/pool_configurator.py:936`）；② 这一批还能塞几个请求：`PrefillBudget` 的 `total_offset` / `current_offset`（`prefill_budget.py:177-448`）；③ 真的不够时谁负责腾空间：`capacity.py:206` 的 `discipline()` 决定是「每个池各自 evict」还是「共享内存整体 reclaim」。

---

## 索引表

| 问题 | 一句话答案 | 落点 |
| --- | --- | --- |
| radix tree 长什么样？ | `TreeNode{children: defaultdict, key: RadixKey, value: int64 张量, lock_ref, last_access_time, hit_count, priority}`，边是 token 序列，值是 KV 槽位号 | 「树的结构」 |
| 命中怎么查？ | 从根按 `child_key(page_size)` 逐层下探，`RadixKey.match` 用指数搜索找第一个分叉点；落在节点中间就 split | 「命中查找」 |
| 为什么查找会改树？ | 命中点落在某条边的中间时必须劈开节点，才能拿到精确边界；劈开只复制下标张量 | 「节点分裂」 |
| 分配怎么给？ | 分页分配器从 `free_pages` 取页；`alloc_extend` 用三段式 kernel 把「当前页剩余 + 中间整页 + 尾页」拼出来 | 「分页分配器」 |
| 淘汰怎么选？ | 只从叶子开始；用 `eviction_strategy.get_priority` 建堆，默认 LRU；释放时走 `free_segment` | 「淘汰」 |
| 跨请求复用怎么发生？ | `match_kv_cache` 拿到 `device_prefix_len` 和 `last_node` → 准入时 `tree_cache.lock(last_node)` → `alloc_for_extend` 把路径上的槽位号写进请求行 → 请求结束 `checkpoint` 把新算的 KV 交给树 | 「跨请求复用」 |
| 显存预算怎么算？ | 三层：池子字节预算 → 每 token cell size → `PrefillBudget` 的 offset 账 | 「显存预算」 |
| 比不分页的连续 KV 贵在哪？ | 索引间接层、分配要跑 kernel、匹配长度按页取整、释放要按页去重；换来的是零外部碎片和前缀零拷贝共享 | 「代价」 |

---

## 定位

这一篇讲**KV 缓存的三个角色**：

- **radix tree**：决定「哪些 KV 还能被复用、哪些可以淘汰」；
- **allocator**：决定「下一个 token 的 KV 写在哪个物理槽位」；
- **budget**：决定「这一批还能不能再塞一个请求」。

边界：不讲注意力后端怎么读 KV（那是 05），不讲调度策略（那是 03），不讲 HiCache 的 host/disk 分层（那是 07 的边缘，本篇只在必要处提一句接口）。

---

## 文件地图

```
python/sglang/srt/mem_cache/
├─ README.md                          分层约定；:40-44 说明 radix 变体在收敛
├─ radix_cache.py
│  ├─ class RadixKey                  :70    token 数组 + extra_key / cache_salt / limit / bigram
│  │  ├─ __len__ / __getitem__        :146 / :165
│  │  ├─ page_aligned()               :204
│  │  ├─ match() / match_at()         :235 / :239   指数搜索找分叉点
│  │  └─ child_key() / child_key_at() :281 / :285   子节点字典键
│  ├─ class TreeNode                  :330
│  ├─ class RadixCache(BasePrefixCache) :361
│  │  ├─ reset()                      :429
│  │  ├─ match_prefix()               :450
│  │  ├─ touch_prefix()               :505   只刷 LRU，不分配不加载
│  │  ├─ insert()                     :514
│  │  ├─ _insert_cache()              :536   插入 + 释放重复段
│  │  ├─ checkpoint(req, up_to)       :594   运行中请求把 KV 交给树
│  │  ├─ evict()                      :642
│  │  ├─ inc_lock_ref() / dec_lock_ref() :672 / :687
│  │  ├─ path_device_indices()        :731
│  │  ├─ _match_prefix_helper()       :741
│  │  ├─ _split_node()                :767
│  │  ├─ _insert_helper()             :795
│  │  ├─ _delete_leaf()               :870
│  │  ├─ _update_leaf_status()        :880
│  │  └─ _total_size_helper()         :895
├─ base_prefix_cache.py
│  ├─ MatchPrefixParams / InsertParams / EvictParams   :74 / :89 / :210
│  ├─ class MatchResult(NamedTuple)   :353   device_prefix_len / last_device_node /
│  │                                        last_host_node / best_match_node / host_hit_length …
│  ├─ class BasePrefixCache           :489   lock()/unlock() :744 / :748
│  ├─ free_kv_row()                   :612
│  ├─ evict_for_alloc()               :644
│  ├─ reclaim_jointly()               :652
│  ├─ evict_pool_shortfalls()         :678
│  └─ prefix_device_indices(req)      :765
├─ evict_policy.py                    9 种淘汰策略 :17–:137
├─ utils.py                           get_eviction_strategy :52、get_num_new_pages :238
├─ common.py
│  ├─ _req_radix_key()                :148
│  ├─ match_kv_cache()                :217
│  ├─ checkpoint_kv_cache()           :286
│  ├─ evict_from_tree_cache()         :304
│  └─ release_kv_cache()              :443
├─ allocation.py
│  ├─ write_cache_indices()           :74    把「前缀槽位 + 新槽位」写进 req_to_token
│  ├─ alloc_token_slots()             :223   page_size == 1 路径
│  ├─ alloc_paged_token_slots_extend() :245
│  ├─ alloc_req_slots()               :342   fail-loud
│  ├─ alloc_for_extend()              :445
│  └─ alloc_for_decode()              :890
├─ allocator/
│  ├─ base.py    BaseTokenToKVPoolAllocator :35   free_segment :450、free_segments :461
│  ├─ token.py   TokenToKVPoolAllocator    :28   page_size == 1
│  ├─ paged.py   alloc_extend_naive        :38   三段式
│  │             PagedTokenToKVPoolAllocator :133
│  │             alloc :196 / alloc_extend :219 / alloc_decode :293
│  │             free :365 / free_segment :377 / _release_page_ids :412
│  ├─ swa.py     SWATokenToKVPoolAllocator :37
│  └─ page_interleave.py  PageInterleavePoolAllocator :76
├─ memory_pool.py  class ReqToTokenPool    :494
├─ prefill_budget.py
│  ├─ class PrefillBudget              :177
│  ├─ class SWAPrefillBudget           :450
│  └─ class ChainPrefillBudget         :703
├─ capacity.py   discipline()              :206
├─ kv_cache_configurator.py
│  ├─ configure()                     :654
│  ├─ _profile_available_bytes()      :3685
│  ├─ _apply_token_constraints()      :3809
│  ├─ resolve_max_num_reqs()          :3852
│  ├─ _resolve_memory_pool_config()   :3918
│  └─ config_from_budget()            :3959
├─ allocation_sizing.py               get_alloc_page_size :25、spec_decode_headroom_pages :96
└─ kv_cache_builder.py  build_kv_cache  :439

python/sglang/srt/model_executor/pool_configurator.py
├─ class MemoryPoolConfig             :91
├─ DefaultPoolConfigurator._compute_cell_size :543
└─ DefaultPoolConfigurator.calculate_pool_sizes :936
```

---

## 一、树的结构

### `RadixKey`：一条边的内容

`radix_cache.py:70`。字段（`__slots__` 在 `:73-81`）：

| 字段 | 作用 |
| --- | --- |
| `token_ids` | `array("q")`，原始 token id |
| `extra_key` | 命名空间。**不同的 `extra_key` 绝不共享节点**（`:456-462` 的 docstring：隔离 LoRA / adapter / 采样盐 / 检索上下文） |
| `cache_salt` | 引擎侧的命名空间，参与匹配和存储 |
| `request_cache_salt` | 请求侧命名空间，**只是事件元数据，不参与匹配**（`:99`） |
| `is_bigram` | EAGLE 投机解码用：token 按 bigram 配对，`N` 个 bigram 需要 `N+1` 个 raw token（`:71`） |
| `limit` | 「假装 token_ids 被切到 `[:limit]`」而不做 O(n) 拷贝（`:107-109`） |
| `media_identity` | 多模态前缀身份，带 `boundaries` |

三个关键方法：

- **`child_key(page_size)`**（`:281`）：取前 `page_size` 个逻辑单元当 dict 键。`page_size == 1` 时就是**一个 int**（`:302`），所以 `TreeNode.children` 是 `defaultdict(TreeNode)`，键是单个 token id；有 `cache_salt` / `extra_key` / 媒体边界时包成元组（`:304-313`）。
- **`match_at(other, offset, page_size)`**（`:239`）：**指数搜索 + 二分**找第一个分叉 token（`:252-270`），注释说这是为了「不在长共享前缀上跑 per-token Python 循环」。结果向下取整到 `page_size`（`:279`）。
- **`page_aligned(page_size)`**（`:204`）：把长度砍到 `page_size` 的整数倍。

### `TreeNode`：一个节点

`radix_cache.py:330`：

```python
self.children = defaultdict(TreeNode)   # 键 = child_key
self.parent = None
self.key = None                        # RadixKey，这条边的 token 序列
self.value = None                      # int64 张量：这条边上每个 token 的 KV 槽位号
self.lock_ref = 0
self.last_access_time = time.monotonic()
self.creation_time = time.monotonic()
self.hit_count = 0
self.hash_value = None                 # 每页一个 hash（KV 事件 / 外部存储用），惰性算
self.event_hash_value = None
self.priority = 0
```

`evicted` 属性就是 `value is None`（`:353-355`）。

**`value` 是 int64 的槽位号，不是 KV 张量**。KV 数据在池子里（`memory_pool.py`），树只记「哪个 token 的 KV 在哪个槽」。

### `RadixCache` 的顶层状态

`radix_cache.py:361`：

- `req_to_token_pool` / `token_to_kv_pool_allocator` / `page_size` / `is_eagle` / `eviction_policy`（`:366-370`）；
- `kv_events`（`:374`）：**树被禁用时不产生 KV 事件**；
- `eviction_strategy`（`:397`）：禁用时强制 `lru`；
- `evictable_leaves: set`（`:402`）：可淘汰叶子集合；
- `reset()`（`:429`）建根节点：根的 `priority = -sys.maxsize`（`:431`，任何真实优先级都能覆盖它）、`lock_ref = 1`（`:434`，根永远不可淘汰）、`value = []`。

`evictable_size_` / `protected_size_`（`:436-437`）是两个计数器，`inc_lock_ref` / `dec_lock_ref` 维护它们。

---

## 二、命中查找

### 入口：`match_prefix`

`radix_cache.py:450`。流程：

```
key.maybe_to_bigram_view(self.is_eagle)     :487   EAGLE 时 O(1) 翻标志位
if self.disable or len(key) == 0: return 空  :489
key = key.page_aligned(self.page_size)      :492   长度砍到页整数倍
value, last_node = self._match_prefix_helper(self.root_node, key)  :497
return MatchResult(device_prefix_len=sum(len(v) for v in value), ...)  :498
```

**注意 `device_prefix_len` 是把各层 `value` 的长度加起来**，也就是命中了多少个 token 的 KV。

### 内部：`_match_prefix_helper`

`radix_cache.py:741`：

```python
access_time = time.monotonic()
node.last_access_time = access_time          # 刷新 LRU
child_key = key.child_key(self.page_size)

value = []
while len(key) > 0 and child_key in node.children:
    child = node.children[child_key]
    child.last_access_time = access_time
    prefix_len = child.key.match(key, page_size=self.page_size)
    if prefix_len < len(child.key):
        new_node = self._split_node(child.key, child, prefix_len)  # 落在边中间 → 劈开
        value.append(new_node.value)
        node = new_node
        break                                     # 分叉点就是终点
    else:
        value.append(child.value)                 # 整条边命中
        node = child
        key = key[prefix_len:]
        if len(key):
            child_key = key.child_key(self.page_size)
return value, node
```

三个要点：

1. **一次查找的代价**是「沿树走几层」，每层一次 `child_key` 构造（取前 `page_size` 个 token 做 tuple）+ 一次 `match()`（指数搜索）。**长共享前缀只花 O(log) 次 C 级切片比较**。
2. **查找会刷新 `last_access_time`**，这就是 LRU 的「访问」信号。
3. **命中落在边中间就 `_split_node`**，然后 `break`。

### `_split_node`：劈开

`radix_cache.py:767`：

```python
new_node = TreeNode(priority=child.priority)
new_node.hit_count = child.hit_count
new_node.children = {key[split_len:].child_key(page_size): child}
new_node.parent = child.parent
new_node.lock_ref = child.lock_ref           # 继承锁计数
new_node.key = child.key[:split_len]
new_node.value = child.value[:split_len].clone()
child.parent = new_node
child.key = child.key[split_len:]
child.value = child.value[split_len:].clone()
new_node.parent.children[key.child_key(page_size)] = new_node
```

**clone 的是 int64 下标张量**（两段各一次），KV 数据不动。`hash_value` 也按 `split_node_hash_value`（`utils.py:211`）切开。

`lock_ref` 被继承 —— 这很重要：**劈开不会让已经锁住这条路径的请求漏锁**。

### 页对齐的后果

`page_size > 1` 时 `match()` 的返回值是 `(matched_tokens // page_size) * page_size`（`:279`）。**半页不共享**。如果两个请求的前缀只差最后一页的一半，第二个请求拿到的 `device_prefix_len` 会少一整页。

### 拿槽位号：`path_device_indices`

`radix_cache.py:731`：从 `node` 沿 `parent` 走到根，把每层的 `value` 收集起来 reverse 后 `torch.cat`。**这是「把命中前缀的 KV 槽位号取出来」的唯一入口**，`BasePrefixCache.prefix_device_indices(req)`（`base_prefix_cache.py:765`）再截到 `req.prefix_len`。

---

## 三、插入与 checkpoint

### `insert` → `_insert_helper`

`radix_cache.py:514` / `:795`。`_insert_helper` 和 `_match_prefix_helper` 结构很像，区别：

- **边走边更新 `priority`**（`:809`、`:826`、`:829`：取 max，把高优先级向上传播）；
- 走完之后如果 `key` 还有剩，就**新建一个叶子**（`:836-849`）：`new_node.value = value.clone()`、`node.children[child_key] = new_node`、`evictable_size_ += len(key)`、`_update_leaf_status` 两个节点、`kv_events.record_store(new_node)`；
- **`inserted_len` 用来避免重复计数命中**（`:830-832`、`:841-842`）：`total_prefix_length > inserted_len` 才 `_inc_hit_count`。

### `_insert_cache`：插入 + 释放重复段

`radix_cache.py:536`。这是**跨请求复用的关键一步**：

```python
kv_indices = self.req_to_token_pool.req_to_token[req.kv.req_pool_idx, :len(token_ids)]  # :546
radix_key  = RadixKey.from_req(req, token_ids, is_bigram=self.is_eagle).page_aligned(...)  # :549
values     = kv_indices[:key_len].to(dtype=torch.int64, copy=True)   # :557  树的 value 是拷贝
result     = self.insert(InsertParams(key=..., value=values, inserted_len=..., priority=...))  # :561
req.kv.record_insert(key_len, result.prefix_len)                     # :569
if split_prompt:                                                     # :570
    # 在 prompt 边界再插一次，priority + 1
    # 这样淘汰时可以只丢 output 的 KV 而不丢 prompt（:571-572 的注释）
self.token_to_kv_pool_allocator.free_segment(
    kv_indices[req.kv.cache_protected_len : result.prefix_len],
    start_pos=req.kv.cache_protected_len,
)   # :588-591  树已经接管的部分，请求自己那一份必须释放，否则双份占用
```

**最后那段 `free_segment` 是最容易看漏的不变量**：树插入后，命中部分在树和请求行里各有一份槽位号，物理上只有一份，但请求必须把「自己那一行的引用」释放掉，否则 allocator 会以为这些页还在用。

### `checkpoint`：运行中的请求把 KV 交给树

`radix_cache.py:594`。`BasePrefixCache.checkpoint` 的 docstring（`base_prefix_cache.py:596-605`）说它「在每个 checkpoint 和请求结束时各调一次」。

```python
token_ids = req.full_untruncated_fill_ids[:up_to]      # :601
key_limit = ceil_align(window_evict_floor, page_size) if ... else None  # :604  SWA 只缓存窗口没踢掉的部分
radix_key, _, _ = self._insert_cache(req, token_ids, key_limit=key_limit, split_prompt=True)  # :609

match_result = self.match_prefix(MatchPrefixParams(key=radix_key))   # :614  重新匹配拿到新节点
new_indices  = self.path_device_indices(match_result.last_device_node)  # :616
assert len(new_indices) == len(radix_key)                              # :617
self.req_to_token_pool.write((req.kv.req_pool_idx, slice(cache_protected_len, len(new_indices))),
                             new_indices[cache_protected_len:])        # :621  请求行改指向树的槽位
req.kv.protect_prefix(len(new_indices))                                 # :629
self.unlock(req.lock); req.lock = self.lock(new_last_node); req.last_node = new_last_node  # :631-633
```

**它做了四件事**：插入树 → 把请求行的槽位号换成树的那一份 → 推进 `cache_protected_len` → 换锁（旧节点解锁、新节点上锁）。

---

## 四、锁：引用计数

```python
def inc_lock_ref(self, node):        # :672
    while node != self.root_node:
        if node.lock_ref == 0:
            self.evictable_size_ -= len(node.key)
            self.protected_size_  += len(node.key)
        node.lock_ref += 1
        self._update_leaf_status(node)
        node = node.parent
```

`dec_lock_ref`（`:687`）对称。`_update_leaf_status`（`:880`）：

```python
if node.evicted or node.lock_ref > 0:      # 被锁或已驱逐 → 移出可淘汰集合
    discard; return
for child in node.children.values():
    if not child.evicted:                  # 还有活着的孩子 → 不是叶子
        discard; return
add to evictable_leaves
```

**「可淘汰」= 已缓存 + 没被锁 + 所有孩子都已驱逐**。中间节点永远不会进这个集合，所以淘汰只从叶子开始。

`BasePrefixCache.lock(node)` / `unlock(lock)`（`base_prefix_cache.py:744-750`）把 `inc_lock_ref` 的返回包成 `TreeLock{node, receipt, swa_released}`。**unlock 必须用同一个 node**，`dec_lock_ref` 的 assert（`radix_cache.py:701-704`）会检查「This request holds the node from another tree」。

---

## 五、淘汰

### `evict`

`radix_cache.py:642`：

```python
leaves = list(self.evictable_leaves)
eviction_heap = [(self.eviction_strategy.get_priority(node), node) for node in leaves]
heapq.heapify(eviction_heap)

num_evicted = 0
while num_evicted < num_tokens and eviction_heap:
    _priority, x = heapq.heappop(eviction_heap)
    self.token_to_kv_pool_allocator.free_segment(x.value, start_pos=0)   # :659
    num_evicted += len(x.value)
    self._delete_leaf(x)                                                # :661
    if len(x.parent.children) == 0 and x.parent.lock_ref == 0:           # :663
        heapq.heappush(eviction_heap, (self.eviction_strategy.get_priority(x.parent), x.parent))
    self.kv_events.record_remove(x)
```

要点：

- **只弹叶子**；删完一个叶子，父节点如果变成「没有孩子且没锁」，就压回堆继续参与淘汰；
- `free_segment(x.value, start_pos=0)` —— 树的 value 是页对齐的拷贝，所以 `start_pos=0` 天然满足 `free_segment` 的页对齐断言；
- 循环条件是 `num_evicted < num_tokens`，**是「至少腾出这么多」而不是「精确腾出」**。

### 九种淘汰策略

`evict_policy.py`：

| 策略 | `get_priority` 返回 | 行 |
| --- | --- | --- |
| `LRUStrategy` | `last_access_time` | `:17` |
| `LFUStrategy` | `(hit_count, last_access_time)` | `:22` |
| `FIFOStrategy` | `creation_time` | `:27` |
| `MRUStrategy` | `-last_access_time` | `:32` |
| `FILOStrategy` | `-creation_time` | `:37` |
| `PriorityStrategy` | `(priority, last_access_time)`，低优先级先走 | `:42` |
| `TLRUStrategy` | `(-1 if tel_safe else 0, last_access_time)` | `:50` |
| `StateCostStrategy` | `last_access_time`（只给 recurrent state 用） | `:85` |
| `SLRUStrategy` | `(is_protected, last_access_time)` | `:121` |

**注意 `TreeNode.__lt__`（`:357`）比的是 `last_access_time`，和淘汰顺序无关** —— 淘汰走的是 `eviction_strategy.get_priority`。

**默认是 `lru`**（`arg_groups/fields/memory.py:25-51`）。命令行可选的只有 `lru`/`lfu`/`slru`/`priority`/`tlru`/`joint_lru`/`state_cost`（`arg_groups/choices.py`）——`fifo`/`mru`/`filo` **代码里有、命令行选不到**。

`TLRUStrategy` 的注释（`:51-64`）解释了它的思路：一段对话的历史长度 L，下一次 prompt 预计只加 Q̂ token，所以只需要留 `L + Q̂ - threshold` 个 token 就能守住 TTFT 预算，**超出的部分是「TEL-safe」，可以免费丢**。实现上把这类节点报成「无限老」，让现有淘汰驱动先排干它们再回到普通 recency 顺序。

---

## 六、分页分配器

### `ReqToTokenPool`：请求 → 槽位

`memory_pool.py:494`：

```python
self._alloc_size = size + 1        # :530  第 0 行是 padding 行：cuda graph 的 padded batch 默认 req_pool_indices=0
self.req_to_token = torch.zeros((self._alloc_size, row_width), dtype=torch.int32, device=device)  # :533
self.free_slots = list(range(1, self._alloc_size))   # :536
```

- `alloc(reqs)`（`:554`）：已经持有行的请求（比如 chunked prefill 的续块）**复用原行**（`:557`）；
- `alloc_rows(need_size)`（`:572`）：**从尾部弹**（`:582-583`，注释说前缀弹是 O(len(free_slots))），并给行的 `req_generation` 加一（`:584`）。

### `PagedTokenToKVPoolAllocator`

`allocator/paged.py:133`。核心状态：

- `free_pages`：空闲页 id 张量；
- `staged_pages` + `num_staged_pages`：刚释放、还没并回来的页；
- `available_size()`（`:172`）= `(len(free_pages) + num_staged_pages) * page_size`。

**`alloc(need_size)`**（`:196`）：

```python
num_pages = need_size // self.page_size
if num_pages > len(self.free_pages): self.merge_and_sort_free()
if num_pages > len(self.free_pages): return None
out_pages = self.free_pages[:num_pages]; self.free_pages = self.free_pages[num_pages:]
out_indices = (out_pages[:, None] * self.page_size + torch.arange(self.page_size)).reshape(-1)
```

**一页之内的槽位在物理上连续**（`page_id * page_size + 0..page_size-1`），页与页之间不保证。

**`alloc_extend`**（`:219`）：用一个 Triton kernel（`alloc_extend_kernel[(bs,)]`，`:261`）或 `alloc_extend_naive`（`:38`）一次算完所有请求的槽位。`alloc_extend_naive` 把一个请求的 extend 拆成三段（`:74-111`）：

| 段 | 含义 | 槽位来源 |
| --- | --- | --- |
| phase 1 | 把**当前页剩余的空间**填满 | `last_loc + 1 + local`（**不消耗新页**） |
| phase 2 | 中间的**整页** | `free_pages[page_idx] * page_size + pos_in_page` |
| phase 3 | **最后一页的尾部** | `free_pages[end_new_pages - 1] * page_size + rel3` |

`num1 / num2 / num3` 就是这三段的长度（`:74-77`）。**这就是「分页但尽量连续」的实现**：只要不跨页，就接着上一个槽位写，注意力后端可以把它当成连续区间。

**`alloc_decode`**（`:293`）：每个请求一个 token，只有当 `seq_lens % page_size == 1` 时才需要新页（`utils.py:251-254` 的 `get_num_new_pages(decode=True)`）。

**释放**：

- `free(free_index)`（`:365`）：`torch.unique(free_index // page_size)` 去重后释放 —— **需要一次 device 同步**；
- `free_segment(free_index, start_pos)`（`:377`）：`assert start_pos % ps == 0`，然后 `reps = free_index[::ps]`、`free_page_ids(reps // ps)`。**靠「页对齐起点 + 页内连续」的形状保证每页只命中一次，不需要 `unique`**（`:378-379` 的 docstring）。

**释放不是立刻可用**：`_release_page_ids`（`:412`）在 `need_sort` 时把页 id 放进 `staged_pages` 并记下 `_staged_guard_event`；`merge_and_sort_free`（`:186`）里先 `synchronize()` 再并回。`set_reuse_guard_event`（`:178`）的 docstring 说这是为了「PD 传输不是 stream-ordered 的，释放的页要等 KV 写完才能被复用」。

### 不分页的分配器

`allocator/token.py:28` 的 `TokenToKVPoolAllocator`（`page_size == 1`）：

- `alloc(need_size)`（`:54`）= `free_pages[:need_size]`，纯切片；
- `free()`（`:65`）在 `need_sort` 时把下标 cat 到 `release_pages`；
- **它没有 `alloc_extend` / `alloc_decode`**（`allocator/base.py:421-425` 直接 `raise NotImplementedError("alloc_extend is only for paged allocator")`）。

所以 `alloc_for_extend`（`allocation.py:512-520`）在 `alloc_page_size == 1` 时走 `alloc_token_slots`（`:223`）→ `take_tokens` → `alloc`。

---

## 七、跨请求前缀复用怎么发生

把 01 的链路接上，完整流程：

1. **匹配**。`req.init_next_round_input`（`managers/req.py:1160`）→ `match_kv_cache`（`common.py:217`）→ `tree_cache.match_prefix`（`radix_cache.py:450`）。结果写回 `req`：

   ```python
   req.prefix_len = match_result.device_prefix_len          # common.py:260
   req.last_node / last_host_node / best_match_node = ...    # :261-273
   req.num_matched_prefix_tokens = min(prefix_len + host_hit_length, max_len)  # :276
   ```

   `max_len` 来自 `req._compute_max_prefix_len`（`req.py:1246`）：**至少比输入长度少 1**（`:1248`，为了能算 logprob），还要被 `logprob_start_len`、`bidir_prefix_len` 等再压。

2. **准入时上锁**。`PrefillAdder._commit_prefill_admission`（`prefill_admission.py:1662`）里 `req.lock = self.tree_cache.lock(req.last_node)`（`:1667`）。**从这一刻起，命中前缀不会被淘汰。**

3. **把槽位号写进请求行**。`alloc_for_extend`（`allocation.py:445`）→ `_prefix_kv_indices`（`:379`）拿到路径上的槽位号 → `write_cache_indices`（`:74`）：

   ```python
   req_to_token_pool.write((req_idx, slice(0, prefix_len)), prefix_tensors[i])       # :137-140
   req_to_token_pool.write((req_idx, slice(prefix_len, seq_len)), out_cache_loc[...]) # :141-144
   ```

   Triton 路径（`:99-127`）用一个 kernel 一次写完，`prefix_pointers` 是各请求前缀张量的 `data_ptr()`（`in_place` 的请求传 0 跳过）。

4. **前向只算 `[prefix_len, extend_end)`**。注意力后端通过 `req_to_token` 间接寻址读 KV。

5. **运行中 / 结束时交给树**。`checkpoint_kv_cache`（`common.py:286`）或 `release_kv_cache`（`:443`）调 `tree_cache.checkpoint(req, up_to=...)`（`radix_cache.py:594`）。

6. **释放**。`release_kv_cache`（`common.py:443`）：

   ```python
   if checkpoint: tree_cache.checkpoint(req, up_to=owned_kv_len)     # :486
   tree_cache.free_kv_row(req.kv, [(req.kv.cache_protected_len, owned_kv_len)], ...)  # :496
   tree_cache.unlock(req.lock); req.lock = None                      # :501-502
   ```

   **树拥有的部分 `[0, cache_protected_len)` 不释放，自己的部分 `[cache_protected_len, owned_kv_len)` 释放。**

### `ReqKvInfo` 的边界

`managers/req.py:150`：

- `cache_protected_len`（`:158`）：**树拥有 `[0, here)`**（匹配到的或插入的）；
- `kv_allocated_len`：请求自己的 KV 是 `[cache_protected_len, kv_allocated_len)`（`:156-157`）。

**这两个数决定了「谁释放哪一段」**，是理解 02 和 03 交界的关键。

---

## 八、显存预算如何计算

### 第 1 层：池子有多大

**字节预算**（`kv_cache_configurator.py:3685` 的 `_profile_available_bytes`）：

```python
gc.collect()                                        # :3694  先回收，否则 free memory 被低估
available_gpu_memory = get_available_gpu_memory(...)  # :3696
slack_gb = pre_model_load_memory * (1 - mem_fraction_static)  # :3703
mm_reservation_gb = mm_runtime_reservation_gb(...)    # :3733
rest_memory = available_gpu_memory - slack_gb - mm_reservation_gb  # :3737
rest_memory -= draft_kv_ring_gb                       # :3743
if rest_memory <= 0: raise ValueError(...)            # :3746-3766  报错里会给出建议的 mem_fraction_static
return int(rest_memory * (1 << 30))                   # :3768
```

**token 预算**（`model_executor/pool_configurator.py:936` 的 `calculate_pool_sizes`）：

```python
available_bytes = max(available_bytes - self._fixed_overhead_bytes, 0)
max_total_num_tokens = available_bytes // self._cell_size          # :952
max_total_num_tokens = max_total_num_tokens // page_size * page_size  # :957  页对齐
```

`_cell_size`（`:543`）是「每 token 的 KV 字节数」，由层数、KV dtype、TP size、是否 MLA 决定。

**外部约束**（`kv_cache_configurator.py:3809` 的 `_apply_token_constraints`）：`--max-total-tokens` 取 min（超出 profiled 值会打 warning，`:3820-3823`）；PP > 1 时跨 rank all-reduce 取 MIN（`:3827-3834`）。

**请求数上限**（`:3852` 的 `resolve_max_num_reqs`）：

```python
estimated = int(token_capacity / self.model_config.context_len * 512)   # :3858
estimated = max(min(estimated, 4096), 2048)                             # :3859
max_num_reqs = min(estimated, token_capacity // 2)                      # :3867
```

不设 `--max-running-requests` 时按这个估算；设了就 `min(requested_per_worker, token_capacity // 2)`（`:3864`）。

### 第 2 层：这一批还能塞几个（`PrefillBudget`）

`prefill_budget.py:177`。核心是两个 offset：

```python
self.total_offset   = num_mixed_decode_tokens   # :221  「总数」账：包含 decode 预留
self.current_offset = num_mixed_decode_tokens   # :222  「当前」账：只算这一步真要分配的
self.swa_offset     = 0

@property
def remaining_total(self):   return self._available_and_evictable() - self.total_offset   # :257
@property
def remaining_current(self): return self._available_and_evictable() - self.current_offset # :261
```

`_available_and_evictable()`（`:245`）= `allocator.available_size() + tree_cache.evictable_size()`。**注意它把「可淘汰的树」也算成可用** —— 预算层面「够」，不代表分配时不用 evict。

`reserve()`（`:404`）记账：

```python
immediate = ceil_paged_tokens(extend_input_len) + page_size + extra_tokens + state_slots * state_slot_cost
self.total_offset   += immediate + max_new_tokens    # :435  decode 预留进总数
self.current_offset += immediate                     # :436  只算当前
```

**`+ page_size` 是页对齐的余量**（`:430`），`max_new_tokens` 是「这个请求将来 decode 还要多少」。所以 `total_offset` 是一个**保守上界**：`remaining_total` 是「把所有请求的 decode 都算进去还剩多少」。

`check_prefill`（`:313`）返回 `(能否准入, 这一 chunk 的内存上限)`：

```python
if self._future_fits(total_tokens, state_slots, decode_projection) and self.state_slots_fit(state_slots):
    return (True, chunk_limit)
return (False, None)
```

`_future_fits`（`:342`）在没给 `decode_projection` 时是 `total_tokens + state_slots * state_slot_cost < remaining_total`（`:350-353`）；给了 `decode_projection`（请求长度确定时，`prefill_admission.py:515-520`）就用「逐个跑完 decode」的峰值（`:354-357`）。

`PrefillAdder._prefill_charge`（`prefill_admission.py:1477`）算的 `total_tokens`：

```python
total_tokens = (len(req.full_untruncated_fill_ids) - req.prefix_len
                + self._swa_new_tokens(req)          # decode 预留
                + self.per_req_token_overhead         # 页对齐余量（:354-358）
                + self._request_slot_reserve_for_req(req))
```

### 第 3 层：不够时谁腾空间

`capacity.py:206` 的 `discipline(allocator)`：

- **`_OwnPools`**（`:105`）：每个池自己管，`evict_for_alloc` → `cache.evict_pool_shortfalls(demand)`（`:109-110`）—— 按各池的缺口分别 evict；
- **`_SharedMemory`**（`:147`）：多个子池共享一块内存，`evict_for_alloc` → `cache.reclaim_jointly(demand, windows_first=...)`（`:151-152`）—— 整体 reclaim，窗口条目可以先于 token 条目（`windows_reclaimed_first()` `:81`）。

`BasePrefixCache.reclaim_jointly`（`base_prefix_cache.py:652`）用**倍增**驱逐：每次 evict `tokens` 个，失败就 `tokens *= 2`（`:668-675`），注释说「代价是最多驱逐两倍需求」。

`capacity.py` 还有一个强约束：标了 `@capacity_decision` 的函数里**读共享内存池的标量 available 是违规**（`:45-57`、`:60-78` 的 `observe_only_read`），因为「子池互相抢字节，一个标量读数只是给观察者的估计」。

### 调用点

`evict_from_tree_cache`（`common.py:304`）→ `capacity.evict_to_free_tokens`（`capacity.py:282`）。`alloc_token_slots`（`allocation.py:223`）和 `alloc_paged_token_slots_extend`（`:245`）都通过 `_room_in(tree_cache)`（`:218`）把它当 `make_room` 回调传下去。

---

## 九、与「不分页的连续 KV」相比代价在哪

先澄清一个常见混淆：**「分页」和「前缀复用」是两件事**。`page_size == 1` 时 SGLang 照样有 radix tree、照样共享前缀（只是共享粒度是 token）。所以这里比较的是**分配/寻址方式**，不是复用能力。

| 维度 | `page_size == 1`（`TokenToKVPoolAllocator`） | `page_size > 1`（`PagedTokenToKVPoolAllocator`） |
| --- | --- | --- |
| 分配 | `free_pages[:need_size]` 纯切片（`token.py:61-63`） | `alloc_extend` 跑 Triton kernel（`paged.py:261`），要先给 `last_loc` |
| 空闲检查 | `need_size > len(free_pages)` 一次比较 | 先用上界 `extend_num_tokens // page_size + bs + 1` 试，不够再算精确值（`paged.py:237-254`，注释解释两个 kernel 越界行为不同） |
| 释放 | `free()` 直接 cat（`token.py:65-75`） | `free_segment` 靠形状跳 `unique`（`paged.py:377-394`），但 `free()` 仍要 `torch.unique` |
| 匹配粒度 | 逐 token（`child_key` 是单个 int，`radix_cache.py:302`） | 逐页，长度向下取整（`:279`） |
| 内部碎片 | 无 | 每请求每序列最多浪费不到一页 |
| 树的值 | 每 token 一个 int64 | 每 token 一个 int64（不变），但页边界决定能否复用 |
| 注意力寻址 | 同样要过 `req_to_token` 查表 | 同样要过 `req_to_token` 查表 |

**两边都要过 `req_to_token` 间接寻址** —— 这不是分页带来的代价，是「KV 槽位可以任意重排」带来的代价。真正的分页额外代价是：

1. **分配要跑 kernel**。`alloc_extend_kernel` 一次 launch 处理整批，但它是 GPU kernel + 若干 CPU 张量准备（`prefix_lens_cpu` / `seq_lens_cpu` 必须是 CPU 张量，`utils.py:238-261` 的 `get_num_new_pages` 有 `assert seq_lens.device == cpu_device`）。
2. **匹配长度向下取整到页**，短前缀的共享率会掉。
3. **释放要按页去重**，形状不对就得回退到 `torch.unique`（device 同步）。
4. **释放的页要等事件**（`staged_pages` + `_reuse_guard_event`），不是立刻可用。

换来的是：**没有外部碎片**（页可以任意重排）+ **前缀零拷贝共享**（多个请求的行指向同一批页）+ **decode 步只有跨页时才分配**（`get_num_new_pages(decode=True)`：`seq_lens % page_size == 1`）。

---

## 坑与不变量

- **`match_prefix` 会改树**。`_split_node`（`:767`）会插入新节点、改父指针、clone 两段 `value`。**查找不是只读的**（docstring `:475-478` 自己写了）。
- **`evict` 只从叶子开始，中间节点永远不会被直接删**（`:663-665` 只在父节点变成「无孩 + 无锁」时才把它压回堆）。
- **`lock_ref` 是引用计数不是互斥锁**。`inc_lock_ref` / `dec_lock_ref` 都沿父链走到底。**unlock 必须用 `lock()` 返回的那个 node**，否则 `dec_lock_ref` 的 assert（`:701-704`）会炸。
- **树插入后必须释放请求行里的重复段**（`_insert_cache` 的 `free_segment`，`:588-591`）。漏了就是双份占用。
- **`free_segment` 要求 `start_pos % page_size == 0`**（`paged.py:384`）。树的 value 天然满足（`start_pos=0`），请求行的那一段靠 `cache_protected_len` 保证（`common.py:496-500`）。
- **释放的页不是立刻可用**（`paged.py:412-421` 的 `staged_pages` + `_staged_guard_event`）。
- **`_available_and_evictable()` 把可淘汰的树算成可用**（`prefill_budget.py:245-254`）。预算说「够」不代表分配时不用 evict；分配失败会 **fail-loud 抛 RuntimeError**（`allocation.py:342-365`）。
- **`TreeNode.__lt__` 和淘汰顺序无关**（`:357` vs `:649-652`）。
- **`extra_key` / `cache_salt` 不同时绝不共享**（`:456-462`）；`RadixKey._check_compatible`（`:223-233`）会直接抛 `ValueError`。
- **`--disable-radix-cache` 让整条链路短路**：`match_prefix` / `insert` / `evict` / `inc_lock_ref` / `dec_lock_ref` 全部直接返回空（`:489`、`:515`、`:643`、`:673`、`:688`），而且不产生 KV 事件（`:374`）。
- **`fifo` / `mru` / `filo` 策略代码里有但命令行选不到**（`evict_policy.py:27/32/37` vs `arg_groups/choices.py`）。
- **共享内存池的标量 `available_size()` 只能给观察者用**。在 `@capacity_decision` 里读它会 raise 或 warn（`capacity.py:45-78`）。

---

## 这次没在源码里确认

- `mem_cache/unified_radix_cache.py`（281 KB）**没读本体**。它在 `base_prefix_cache.py` 里的引用显示它的节点句柄是 `NodeId` 而不是节点对象（`:570-577`），还有 `rotation_base`（逻辑页 KV 分片，`:585-594`）等 `radix_cache.py` 没有的概念。
- `build_kv_cache` 里池子大小和 SWA 参数的前半段没逐行读。树的选择已经读过：它在 `:591` 交给 `create_tree_cache`。
- `mem_cache/memory_pool.py`（302 KB）只读了 `ReqToTokenPool`（`:494-593`）。`MHATokenToKVPool` / `MLATokenToKVPool` 的物理布局没读。
- `allocator/swa.py`（37 KB）、`page_interleave.py`（26 KB）、`hisparse.py`（21 KB）只读了函数列表。
- `mem_cache/prefill_budget.py` 的 `SWAPrefillBudget`（`:450`）和 `ChainPrefillBudget`（`:703`）**没读实现**，只读了基类 `PrefillBudget`。
- `kv_cache_configurator.py` 的 `_compute_cell_size`（`pool_configurator.py:543`）只读了前 60 行，MLA 分支没读完。
- `mem_cache/static_kv_storage.py`（65 KB）、`hicache_storage.py`（65 KB）没读 —— HiCache 的 host/disk 分层本篇不覆盖。
- `mem_cache/events.py` 的 `KVCacheEventRecorder` 没读。
- `allocation_sizing.py` 只读了函数列表。

---

## 自检问题

1. `TreeNode.value` 里存的是什么？为什么节点分裂不会复制 KV 数据？
2. `_match_prefix_helper` 里的 `child_key` 是什么？为什么 `page_size == 1` 时它是单个 int？
3. `RadixKey.match_at` 为什么用「指数搜索 + 二分」而不是逐 token 比较？
4. 一个节点什么条件下才进 `evictable_leaves`？为什么中间节点永远不会被直接淘汰？
5. `_insert_cache` 结尾的 `free_segment` 释放的是哪一段？不释放会怎样？
6. `checkpoint` 做了哪四件事？为什么要「重新 match 一次」？
7. `alloc_extend_naive` 的三段（phase 1/2/3）分别填哪部分槽位？哪一段不消耗新页？
8. `free_segment` 为什么能省掉 `torch.unique`？它对调用方的形状要求是什么？
9. `PrefillBudget.total_offset` 和 `current_offset` 有什么区别？`reserve()` 里 `max_new_tokens` 加在哪个上？
10. `_available_and_evictable()` 为什么把可淘汰的树算成可用？这样做的风险是什么？
11. `capacity.py` 的两种 discipline 怎么选？共享内存下为什么不能读标量 `available_size()`？
12. 分页相比不分页，额外代价有哪几条？哪一条其实和分页无关？

---

## 60 秒口述

RadixAttention 的核心是：radix tree 存的不是 KV，而是「token 前缀 → KV 槽位号」的映射。`TreeNode.value` 是一个 int64 张量，节点分裂时 clone 的也是它，KV 数据一个字节都不复制。查找从根按 `child_key(page_size)` 逐层下探，每层用 `RadixKey.match` 做一次指数搜索找分叉点；命中落在某条边中间就 `_split_node` 劈开，所以查找会改树结构。淘汰只从叶子开始，能不能被淘汰由引用计数 `lock_ref` 决定：准入时 `tree_cache.lock(req.last_node)` 沿父链一路加，请求结束时 `unlock` 一路减，`lock_ref > 0` 的节点永远进不了 `evictable_leaves`。分页分配器的关键是把一次 extend 拆成三段：先把当前页剩余填满（不消耗新页）、再取中间整页、最后填尾页，所以「分页但尽量连续」。显存预算有三层：池子大小由 `mem_fraction_static` 和每 token 字节数算出；这一批能塞几个由 `PrefillBudget` 的 `total_offset` / `current_offset` 记账，其中 `total_offset` 还把每个请求将来的 decode 算进去；真不够时由 `capacity.py` 的 discipline 决定是各池分别 evict 还是共享内存整体 reclaim。分页的额外代价是分配要跑 kernel、匹配长度按页取整、释放要按页去重，换来的是零外部碎片和前缀零拷贝共享。
