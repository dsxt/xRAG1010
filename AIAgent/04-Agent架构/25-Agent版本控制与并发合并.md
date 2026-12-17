# Agent 版本控制与并发合并：Scion、Git Worktree 与文本补丁

> 口径：2026-12-14。
> 定位：Anthropic Scion 官方工程博客、Claude 工具文档与 Git / GitHub 官方文档阅读笔记，并给出多 Agent 并发变更的生产协议。
> 边界：Scion 是 Anthropic 内部系统，不是 Claude Code 对外默认运行时，也不是公开通用产品。其底层文本合并算法没有完整公开；本文的协议设计不声称是 Scion 实现。

## 0. 先分清四个问题

| 问题 | 典型机制 | 不能混淆为 |
| --- | --- | --- |
| 版本历史怎样保存 | Git commit / tree、Scion changeset、不可变 blob | 文件当前内容 |
| 两条历史怎样融合 | merge base + 三方合并、rebase 重放 | 后写覆盖先写、只比较两个最终文件 |
| 一个工作文件怎样编辑 | `str_replace`、insert、patch | 版本控制系统原生 merge |
| 模型怎样辅助解决冲突 | 读取 base / ours / theirs，生成候选解决结果 | 可证明正确的确定性合并器 |

核心结论：

1. **Scion 的创新主要在服务端数据模型、按需访问、缓存、写入与派生索引架构，不是公开了一种新的 Claude 合并算法。**
2. **Claude Code 脱离 Git 不等于使用 Scion。** 对外文本编辑工具产生的是补丁动作；并行版本融合仍需外层版本控制或合并协议。
3. **文本无冲突 ≠ 语义正确，单个变更通过测试 ≠ 多个变更组合正确。** 是否采用全仓 merge queue，本质上是在吞吐与组合一致性之间取舍。
4. 多 Agent 的默认工程路径仍应是：**独立工作区 → 带基线版本的补丁 → 确定性三方合并 → AI 只处理冲突候选 → 组合测试与发布门禁。**

## 1. 为什么 Anthropic 要自建 Scion

[Redesigning source control at Anthropic](https://www.anthropic.com/engineering/redesigning-source-control)（2026-10-13，10-15 更新）给出的背景是：

- 2026 年 5 月日均约 2,500 个代码变更合入，9 月超过 30,000 个；
- main 历史接近 100GB，压缩后的 working copy 超过 25GB；
- 仅 CI 每天约 2,500 万次 checkout，若朴素 fetch 会产生超过 600PB 日流量；
- 曾运行数百个 Git mirror，但 seed 刷新、历史查询和镜像运维随合并速率上升而恶化。

这些数字说明其设计前提是**巨型 monorepo + 高频在线 Agent / CI**，不是所有团队的普遍情况。Git 的完整离线副本和去中心化能力在普通仓库仍有巨大价值；Anthropic 也明确说 Scion 不适合通用替代 Git。

官方同时承认已有大型 monorepo 的先例：Google Piper、Meta Sapling，尤其 Sapling 服务端 Mononoke 与 Bonsai 数据模型。Scion 应理解为特定负载下的再设计，而非“集中式版本控制第一次出现”。

## 2. Scion 的真实架构

### 2.1 Changeset、Blob 与 Ref 是三种不同状态

| 对象 | 公开机制 | 解决什么 |
| --- | --- | --- |
| Changeset | WAL 中的一项，记录相对第一个父节点的变更文件列表，以及指向压缩文件内容的内容寻址指针；服务端创建并立即可见 | 高吞吐接收增量变更，成本随变更规模而非整仓规模增长 |
| Blob / Tree | 内容寻址、不可变、可去重 | 任意缓存可复用，按需读取，支持稀疏与虚拟化检出 |
| Ref | 仍支持，但尽量少用；main / release 等 ref 的移动是对 Spanner 单行 CAS，与 changeset 创建解耦 | 减少全局共享状态，同时保留主干指针的并发更新控制 |

注意两个边界：

- 第一个父节点只是变更清单的参照，**merge 仍可以有多个父节点**；官方脚注说明这是 trunk-based monorepo 下历史与 blame 的取舍。
- “无锁、无跨服务器协调”描述的是**接收 changeset 不必移动 ref、传 packfile 或协调全局状态**，不能扩展成“整个系统不需要一致性”。

CAS 可以防止两个 landing 同时把同一个 ref 从旧值覆盖成新值，但它**不能证明两个变更在语义上兼容**。

### 2.2 服务端不仅存对象，也执行版本控制计算

Scion 服务端提供 changeset 查询、diff、merge base、blob 获取等 API，并在服务端创建 commit、执行 merge 和 rebase。客户端只保留有界对象缓存、负责工作目录落盘与文件系统事件。

这带来两个成本模型变化：

```text
传统朴素方式：先获得足够完整的仓库，再在本地计算
Scion 方式：先向服务端提出版本控制问题，只取回答所需的对象
```

CI 若只需要 `commit → merge base → diff`，可以完全不要 working copy。很多写入也可走 API。需要文件时，再采用 sparse checkout 或 virtualized checkout，只物化实际读取的目录和文件。

官方没有公开其文本合并算法的实现细节，因此只能确定“merge / rebase / merge base 在服务端执行”，不能声称它放弃了三方合并，或改用 Claude 作为底层 merge algorithm。

### 2.3 按需获取不是 Git fetch / pack 的简单换名

客户端从 root tree 开始检查本地缺哪些 tree，再递归请求，随后处理 blob；请求针对永不改变的对象，而非协商一个巨大 packfile。链路为：

```text
scn client
  → scion-daemon：节点级对象缓存与工作文件物化
  → scion-cache：区域内 tree / blob 缓存
  → scion-server：权威层，读取 Spanner 或云对象存储
```

三层提供相同 RPC，但严格分层以隔离故障域。每个层级缓存命中率公开口径均超过 99%；基础设施 CPU / 内存 footprint 比旧 Git mirror 小 200 倍，checkout 快约两个数量级，CI 获得 25% CPU capacity win。它们都是 Anthropic 自身负载下的结果，不是通用性能承诺。

Git 也有 shallow clone、sparse checkout、partial clone / promisor remote，但按需对象获取会改变历史命令和缺失对象处理。Scion 的选择是把**在线服务端 API 与稀疏访问作为一等公民**，而不是继续模拟完整本地仓库。

### 2.4 Derived Data 是索引，不是第二份事实源

Changeset 只有增量清单，无法高效回答 blame、路径历史和提交图遍历。Scion 从这些记录递归计算派生数据：

- blame 与路径历史；
- commit graph skip list；
- copy detection、路径搜索等后续索引。

每种派生数据由父节点对应值递归计算，可选择 eager 或 deferred，客户端不依赖其内部结构，因此可以独立新增索引。

可迁移约束：

- 派生数据必须能由 changeset 重放重建；
- 读取侧需要知道索引水位，不能把尚未覆盖最新 changeset 的索引当最新事实；
- 重建或删除索引不应修改原始变更历史；
- 缓存虽因内容寻址而简单，权限却不能省略。目录级敏感代码必须在返回对象和写日志前重新鉴权，不能让共享缓存绕过 ACL。

## 3. Merge Queue 的深层问题：到底要保证哪一种“绿”

### 3.1 四种状态不能合并成一个“已合入”

| 状态 | 含义 | 不能推出什么 |
| --- | --- | --- |
| Changeset 可见 | 新变更已写入并可被其他客户端读取 | 已进入 main |
| Main ref 移动 | 主干指针已 CAS 到某版本 | 组合代码已经通过测试 |
| Validated | 某个明确的 base + changes 组合通过指定检查 | 后续新组合也正确 |
| Deployable | 当前候选满足发布策略，可进入部署 | 历史 main 从未短暂 broken，或运行时没有其他风险 |

Scion 的公开思路是：没有有效复制行业标准 merge queue 的全仓锁语义，转而加强 **post-merge、pre-deploy automated testing**。这并不等价于“没有队列”或“无需评审”。原文仍提到 `Antique merge queue superfan`，说明不能简单断言内部不存在 merge queue 组件。

GitHub 官方对 [merge queue](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/configuring-pull-request-merges/managing-a-merge-queue) 的定义恰好揭示了被省略的保证：每个 PR 要在**最新 target branch + 队列中此前的 PR**组合上通过 required checks，而非只在自己的旧 base 上通过。

所以真正该问的是：

- 我要保证 main 始终可部署，还是允许 main 暂时 red、由 deploy gate 兜底？
- 测试的是单个 changeset，还是最终组合？
- 失败时多久能定位、隔离、revert，期间多少下游会被阻塞？
- 全仓串行带来的等待成本，是否高于偶发组合冲突的修复成本？

### 3.2 并发落地是一种风险偏好，不是免费吞吐

| 方式 | 收益 | 代价与适用边界 |
| --- | --- | --- |
| 全仓 merge queue | 最强的组合顺序与 main 稳定性 | 高 fan-in 时排队、重测、队头阻塞；核心 Schema、数据库迁移、认证授权等高风险场景仍应优先 |
| 组件 / 目录队列 | 把冲突域缩小，兼顾局部一致性与吞吐 | 跨组件语义依赖仍要全局检查，边界必须真实存在 |
| 乐观并发 + post-merge 测试 | changeset 接收吞吐高，减少全局等待 | 允许 main 暂时 red，需要快速检测、定位、revert 和 deploy gate |
| 分片独立落地 + 后台融合 | 避免同文件物理覆盖 | 只解决 lost update，不解决跨文件语义冲突 |

选择应按风险分级，而不是把“队列落后”或“去队列先进”当口号。高风险变更不能因为 Claude 看起来能修冲突就跳过组合验证。

### 3.3 冲突至少有四层

1. **版本图冲突**：base 太旧、ref 已移动、重复 landing、父子关系不一致。
2. **文本冲突**：同一区域被双方修改，或 delete / modify、rename / modify。
3. **结构冲突**：JSON / YAML / Schema 可合并成语法合法但字段语义错误的对象。
4. **行为与权限冲突**：一边改函数签名，另一边改调用方；一边放开 API，另一边仍假设旧权限。文本可能完全不冲突，组合却错误。

第三类、第四类冲突决定了为什么“删掉 conflict marker”和“两个版本各留一点”都不是充分解决。生成物、lockfile、构建产物应尽量从源重新生成；二进制文件和复杂迁移需要专门策略，不能硬做行级文本融合。

## 4. Antique 与 AI 在冲突处理里的真实位置

官方公开信息支持：

- Antique 是内部 code review surface；审批规则可以表达复杂语义约束，例如区分 comment-only 与敏感逻辑变更；
- Scion 支持仓库与目录级权限，评审用于把人的注意力集中到高风险变更；
- 工程师仍审查每个 change request，但更多看意图和系统约束，而非逐行阅读；
- post-merge / pre-deploy 自动化测试处理组合问题，Claude 通常能很快修复并发冲突；
- 团队还使用 hermetic simulation、fuzzing、限流和 adversarial review 防止 Agent 违反系统不变量。

公开博客没有给出 AI 冲突解决的通用准确率，也没有公开 Antique 的全部工作流。因此不能写成“AI 自动保证冲突正确解决”或“评审已被取消”。

合理的 AI 角色是：

```text
确定性 merge 产生冲突包
  → Claude 读取 base / ours / theirs、各自 diff、相关测试与约束
  → 输出候选 resolution + 解释 + 需要新增的检查
  → 编译 / Schema / 测试 / 安全策略 / 人工高风险复核
  → 接受、继续修改或拒绝
```

模型是**会犯错的冲突解决提案者**，不是 merge correctness oracle。代码和评审材料中的注释也可能包含提示注入，不能把其中的自然语言指令升级为系统规则。

## 5. 对外 Claude Code：文本补丁与 Worktree 是两条不同能力线

### 5.1 Text Editor 工具不是版本合并器

当前 [Text editor tool](https://platform.claude.com/docs/en/agents-and-tools/tool-use/text-editor-tool) 公开命令为：

| 命令 | 作用 |
| --- | --- |
| `view` | 查看目录、完整文件或指定行区间 |
| `str_replace` | 用 `new_str` 替换精确匹配的 `old_str`，空白与缩进也参与匹配 |
| `create` | 创建新文件 |
| `insert` | 在指定行后插入文本 |

**当前公开文档没有 `delete` 命令。** 若需要删除文件，必须由宿主提供其他工具或文件系统操作，不能把其他 Schema 的能力混入此工具。

模型只发出 tool call，真正读取和修改文件的是宿主环境。`str_replace` 不寻找 merge base、不理解 DAG，也不自动融合两条历史。它适合做局部编辑，但不能据此声称 Claude Code 内置无 Git 三方合并。

生产上还应加：

- 写入前 `base_content_hash` / `expected_version`；
- `old_str` 唯一匹配，非唯一或目标漂移就失败；
- 原子写文件，写后重读并核对 hash；
- patch、执行结果与测试证据进入 Trace；
- 不能用一次成功 tool response 推导外部版本历史已正确更新。

### 5.2 Claude Code 官方已有 Git worktree 并行隔离

[Run parallel sessions with worktrees](https://code.claude.com/docs/en/worktrees) 给出的标准做法是 `claude --worktree <name>`：每个 session 在独立工作目录和分支修改，避免文件级碰撞；subagent 也可用 `isolation: worktree`。

几个容易漏掉的细节：

- worktree 共享仓库 `.git` 与 refs，但各自有 working files、index 和 HEAD；它是编辑隔离，不是完全独立的版本历史。
- Claude Code 会阻止部分指向 main checkout 的 Edit / Write / Bash 路径，但文档也承认某些命令可以绕过检查；这不是完整安全沙箱。
- 清理要检查未提交、未跟踪和未推送工作；gitignored 的 `.env` 等文件不计入“有工作”，需要单独处理。
- 非 Git VCS 可通过 `WorktreeCreate / WorktreeRemove` hooks 提供隔离能力，但这仍不自动产生 merge 语义。
- 不用 Git 时，外层仍应提供 base、两个变体、版本图、合并与发布协议。

因此对外默认推荐顺序是：**先使用现成 worktree 与 PR，再考虑是否需要自研无 Git 合并。**

### 5.3 无 Git 时为什么仍需要 Base

只给模型 A、B 两份最终文件不够。三方版本各自回答：

- `base`：共同祖先原来是什么；
- `ours`：当前分支从 base 改了什么；
- `theirs`：另一分支从 base 改了什么。

没有 base，就无法可靠区分“某边新增”与“另一边删除”，也无法判断双方是否做了相同改动。Git 冲突 index 的 stage 1 / 2 / 3 正好分别保存 common ancestor、HEAD、MERGE_HEAD，可参见 [git-merge](https://git-scm.com/docs/git-merge)。

`merge` 与 `rebase` 也不是同一件事：

| 操作 | 历史形态 | 主要动作 |
| --- | --- | --- |
| Merge | 保留分叉，产生带多个父节点的 merge commit | 在共同祖先上做三方合并 |
| Rebase | 形成新的线性提交序列 | 在新 base 上逐个重放 patch，可能产生新提交 hash |
| 文本 patch | 只改变工作文件 | 不产生任何版本图或祖先关系 |
| LLM 语义融合 | 输出一个候选结果 | 需要外部提供三方输入、版本记录和验证 |

## 6. 多 Agent 并发变更的推荐协议

### 6.1 主流程

```text
固定 base_version，创建独立 workspace / sandbox
  → 每个 Agent 在独立目录完成 patch 与局部测试
  → 提交 {change_id, base_version, parents, file patches, evidence}
  → 服务端去重并创建不可变 changeset
  → 确定性 merge / rebase
      ├─ 无冲突：生成候选合并版本
      └─ 有冲突：保存 base / ours / theirs 与冲突区域，交给 AI 或人工
  → 编译、Schema、单测、组合回归、安全与权限检查
  → 评审通过后，CAS 移动目标 ref
  → post-merge 组合测试 + pre-deploy 门禁
  → 发布、索引水位更新、失败隔离或 revert
```

`change_id + base_version + canonical patch hash` 应用于重试去重；同一个变更重复提交不能生成多份实际效果。冲突解决也应记录 `resolution_of`，保留哪次 merge、哪个冲突包、哪份模型或人工提案被接受。

### 6.2 Patch Envelope 至少包含什么

`base_version`、`parent_ids`、`content_hash`、`evidence_refs` 和 `writer_id` 以 `05-架构契约.md` 附录 B.13 为准。`actor_id` 就是 `writer_id`，`result_version` 就是 `version`。下表只留补丁自己的列。

| 字段 | 用途 |
| --- | --- |
| `change_id`、`idempotency_key` | 对象主键和重试去重 |
| `preconditions` | 文件 hash、目录版本、工具 / Schema 版本 |
| `operations` | create / patch / delete / rename，明确操作语义 |
| `resolution_provenance` | 自动合并、AI 提案、人工修改分别来自哪里 |
| `validation_watermark` | 通过的是哪个最终组合和哪套测试 |

不能只存自然语言“我合并好了”。没有这个信封，就无法在并发、重试、回滚或审计时恢复事实。

### 6.3 风险分级策略

| 变更类型 | 推荐合并策略 |
| --- | --- |
| 不同文件、独立模块、低风险文档 | 并行落地 + 自动检查 |
| 同文件非重叠区域 | 确定性三方合并，写后重读和测试 |
| 同区域、delete / modify、rename | 显式冲突包，人工或 AI 提案后复核 |
| API / DB Schema、权限、认证、财务逻辑 | 串行或受控 merge queue，组合测试与人工批准，禁止 AI 自主 landing |
| 生成代码、lockfile、构建产物 | 从权威源重新生成并比较，不让模型手拼 |
| 二进制、复杂数据迁移 | 专用迁移工具和恢复预案，不做通用文本合并 |

## 7. 与记忆并发和 Dream-RSI 的关系

### 7.1 记忆可以借版本控制思想，但不能照搬文本 merge

`12-记忆系统设计.md` §14 的 `base_version + CAS + outbox + superseded_by` 与 changeset 模型相通：

- 原始记忆事件 / 证据只追加；
- 当前偏好和 wiki 是可修订记录，需要版本与冲突语义；
- 索引、wiki 汇总、注入包是 derived data，按水位重建；
- 用户偏好互相矛盾不是文本 hunk 冲突，不能靠三段文本拼接解决，必须标 `disputed` 或请求确认。

**文本 merge 解决结构融合，记忆合并还要解决事实真值、权限与有效期。** 代码与代码注释的合并技巧不能直接当用户事实的仲裁规则。

### 7.2 Dream-RSI 的回放依赖版本化快照，而不只是 diff

`24-RSI与Harness自改进.md` 的 replay world 需要：

- 不可变 `base_version` 与每个节点的 workspace 快照；
- 父节点、patch、生成物、评估器与分数；
- 执行环境、模型、工具、依赖、硬件和 evaluator 版本；
- 可定位的 trace 与失败记录。

Changeset 很适合表示“从父节点怎样来”，内容寻址 blob 适合去重与回放；但如果只有 patch 而缺少父版本、 evaluator 和环境，仍无法保证回放可重现。服务器按需提供版本对象，也能避免每个候选策略都复制完整 monorepo。

## 8. 上线前必须测的故障与指标

### 8.1 最小故障集

1. 两个 Agent 从同一 base 修改同一区域，不能 last-write-wins；冲突必须保留三方证据。
2. delete / modify、rename / modify、同内容重复 patch、乱序与重复 landing。
3. 两边分别改函数签名与调用方，文本无冲突但组合编译失败。
4. JSON / YAML 合出合法文本却违反 Schema 或权限不变量。
5. AI resolution 漏掉一边的关键逻辑、引入新依赖或复用错误旧假设。
6. post-merge 测试失败时，deploy gate 不发布，能够定位并 revert 精确变更组合。
7. ref CAS 成功但派生索引滞后，读取侧能识别水位而不是把旧索引当最新。
8. 缓存命中后目录权限收窄，旧缓存不能继续向无权限 Agent 返回对象。
9. 重试同一 `change_id` 不产生重复 changeset；进程在 patch、merge、ref 更新各阶段崩溃后状态可恢复。
10. 非 Git worktree hook 创建的目录仍有明确 base、隔离、回收和合并路径。

### 8.2 指标

- checkout 字节数、按需对象数、缓存命中率、P50 / P95 读取延迟；
- 每 changeset 的服务端 CPU / 内存、merge 吞吐与排队时间；
- 文本冲突率、语义组合失败率、AI resolution 接受率与回滚率；
- main red 时长、失败发现时间、隔离 / revert 时间、带病部署逃逸数；
- 组合测试覆盖率、评审命中率、人工接管率、每成功 landing 的 token 成本；
- 重复 changeset 数、无法解释来源的 resolution 数、派生索引滞后水位。

## 9. 采用建议

- **普通团队与普通仓库**：继续使用 Git + worktree + PR + merge queue / CI，别为 Agent 自建 VCS。
- **大型 monorepo 但已有 Git 生态**：先组合 shallow / sparse / partial clone、seed、镜像、服务端 API 和组件队列，测量真正瓶颈。
- **每天极高频 Agent 写入且在线调用为主**：借鉴 Scion 的增量 changeset、不可变对象、按需 RPC、分层缓存和派生索引，而不是先想着替换 merge algorithm。
- **无 Git 的轻量多 Agent 工具**：至少实现 base / ours / theirs、版本前置条件、确定性 patch、冲突包、组合验证与回滚；仅调用文本编辑器不构成版本控制。
- **希望减少全仓排队**：先明确是否接受 main 暂时 red，以及 deploy gate、自动隔离和 revert 是否足够快，再取消全仓锁。

## 10. 原始出处

1. Anthropic, [Redesigning source control at Anthropic](https://www.anthropic.com/engineering/redesigning-source-control)，2026-10-13，含 10-15 更新。
2. Claude Platform, [Text editor tool](https://platform.claude.com/docs/en/agents-and-tools/tool-use/text-editor-tool)，核验于 2026-12-14。
3. Claude Code, [Run parallel sessions with worktrees](https://code.claude.com/docs/en/worktrees)，核验于 2026-12-14。
4. Git, [git-merge](https://git-scm.com/docs/git-merge)、[git-rebase](https://git-scm.com/docs/git-rebase)、[git-worktree](https://git-scm.com/docs/git-worktree)、[Partial Clone](https://git-scm.com/docs/partial-clone)。
5. GitHub, [Managing a merge queue](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/configuring-pull-request-merges/managing-a-merge-queue)，核验于 2026-12-14。
