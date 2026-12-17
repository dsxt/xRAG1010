# RSI 与 Harness 自改进：Dream-RSI、RRSI、Harness²、GEPA 与 Hermes

> 口径：2026-12-14。
> 定位：论文与官方仓库阅读笔记。重点补充「怎样避免过拟合、没有标准答案时怎样改、怎样用历史回放优化探索、改进经验怎样跨任务积累、Hermes 当前到底实现了什么」，不重复 RSI 名词科普和三个常见问题。
> 证据边界：论文数字只代表其模型、Harness、题集、预算和评审配置；arXiv 预印本不等于已被生产环境复现。

## 0. 先给结论

1. **冻结权重不等于没有反馈闭环，也不自动等于严格 RSI。** 更精确的说法是「Harness 级自改进」；只有当改进结果还会改变后续改进的生成、评估或保留过程时，才出现了明确的递归层。
2. **RRSI 主要解决离线进化过拟合**：不限制哪些 Harness 组件可改，而是约束候选怎样提出、怎样被接受。
3. **Harness² 主要解决开放任务流中的在线适配**：当前任务没有标准答案时，用行为对照改当前 Harness；任务结束后，把「怎样改才有效」的经验写入改进库。
4. **Dream-RSI 主要解决长周期探索的元策略评估成本**：把发现树当回放世界，离线比较分支选择、并行与停止策略；只改探索策略代码，不改基础 Agent。
5. **无 ground-truth 不等于无评价、无选择或已证明正确。** Harness² 仍有执行对照、Composer 和模型 Selector；这些信号会受随机性与共同模型偏差影响。
6. **Hermes Self-Evolution 当前可核的是离线 Skill 优化**。工具描述、系统提示、完整工具代码进化和连续自动循环在仓库路线图中仍标为 Planned；不能把愿景写成已上线能力。
7. 生产上最值得复用的不是「让 Agent 随便改自己」，而是四件事：**可追溯的候选版本、独立且未泄漏的评测、带成本和回归门槛的选择、可回滚的发布。**

## 1. 用四个对象代替笼统的「自我改进」

| 对象 | 每轮改什么 | 下一轮直接受益的是什么 | 是否已有明确递归层 |
| --- | --- | --- | --- |
| 任务产物 | 答案、代码、计划 | 当前答案更好 | 否，通常只是 Self-Refine |
| 执行 Harness | Prompt、工具、Skill、Memory、控制流 | 后续任务执行更好 | 不一定；固定优化器反复改 Harness 主要是自动工程 |
| 改进 Harness / 改进策略 | 编辑经验、候选历史、选择策略、改进程序 | 后续「怎样改 Harness」更好 | 是，符合系统级递归的关键特征 |
| 模型及训练过程 | 权重、数据、架构、RL 环境 | 模型能力与后续研发能力 | 可构成权重级 RSI，但成本与风险最高 |

因此，评价一项工作不要只问「模型权重冻没冻」，还要问：

- 被修改的是任务输出、执行系统，还是修改系统本身的机制？
- 上一轮改动以什么状态进入下一轮：只给最终版本，还是连假设、失败证据和选择理由也保留？
- 改进器只是读取更多历史，还是其生成、评估、保留候选的方式真的发生变化？
- 所谓提升是新任务上的结果，还是只对反复使用的老题更熟？

本文采用「**权重级 RSI / Harness 级自改进 / 带改进状态递归的 Harnessing**」三个口径，避免为名词争论文献边界而漏掉工程差异。

## 2. 通用闭环之外，还必须有一张改进证据账

常见闭环是：

```text
执行任务 → 保存 trace 与产物 → 评价 / 观察
  → 提出 Harness diff → 重跑候选 → 选择或拒绝
  → 发布新版本 → 进入下一轮
```

仅保存「当前最佳 Harness + 最终分数」不够。`parent_ids` 和 `evidence_refs` 的列名以 `05-架构契约.md` 附录 B.13 为准。下表只留改进证据自己的内容。

| 字段 | 作用 |
| --- | --- |
| `base_harness_id`、`candidate_id` | 对象主键。不改叫别的 id |
| 修改组件与源码 diff | 知道实际改了什么，而非只看自然语言解释 |
| 本轮假设与目标失败模式 | 让结果能归因到假设 |
| 参照与候选的 trace、产物、环境差异 | 区分行为变化和外部环境变化 |
| 各数据切片的分数、方差、成本 | 防止总分掩盖回归和资源膨胀 |
| 接受 / 拒绝及理由 | 被拒绝的假设也是负证据，避免下轮重复尝试 |
| 模型、工具、数据、judge、prompt 版本 | 换任一依赖后可重新判断可比性 |
| 发布与回滚记录 | 实验候选不能和生产版本混为一谈 |

**记忆与 RSI 在这里相接**：普通任务记忆回答「下次做事时知道什么」；改进记忆还要回答「上次为什么这样改、证据是什么、在哪些条件下不该再这样改」。只积累成功口诀，会丢掉最重要的负结果和适用边界。

## 3. Google RRSI：给离线 Harness 进化加正则化

原文：[RRSI: Regularized Recursive Self-Improvement of Agent Harnesses](https://arxiv.org/abs/2609.24972)（2026-09，v1）；[官方仓库](https://github.com/google-research/rrsi)。

### 3.1 它把过拟合拆成三种机制

反复在同一批 evolve tasks 上提出并筛选候选，属于**自适应地重复使用有限数据集**，比普通的一次 train/test 划分更容易产生：

| 失败机制 | 表现 | 为什么不能只看 evolve score |
| --- | --- | --- |
| Benchmark-specific fitting | 把题号、实体名、特定答案或规则写进 Harness | 对老题有效，对新任务无效甚至干扰 |
| Noise chasing | 随机执行碰巧高分的候选被保留 | 多次取 max 会把评价噪声固化成系统状态 |
| Complexity accumulation | 不断加 Prompt、上下文、工具和步骤 | 分数可能来自更多 test-time compute，而非可复用机制 |

RRSI 的关键不是缩小可编辑空间。Prompt、控制流、配置、上下文管理、工具、Skill、Memory、Subagent 仍然都可改；它约束的是**搜索轨迹**。

### 3.2 Proposal 侧：少改、记账、停滞时换方向

1. **退火的原子编辑预算**：早期允许几个协同改动探索新机制，后期逐渐减少单个候选打包的独立编辑数，让归因更清楚。论文将其类比为 L0 稀疏约束，但不是在对一个固定参数向量做 L0 优化。
2. **证据感知的 credit assignment**：保存组件、假设、diff、分数变化、成本变化和是否接受；后续 Proposer 同时看到成功和失败历史，减少重复提出已证伪方案。
3. **结构化探索**：最近若干轮仍处在经验噪声带内时，把少量候选名额分给尚未试过的组件，避免一直改写 Prompt 而不碰结构机制。

工程价值在于：**原子化不是越小越好，而是让一项结果尽量能归因到一项可解释改动。** 早期协同改动与后期小幅验证可以并存。

### 3.3 Selector 侧：先筛泄漏，再看噪声和成本

| 门槛 | 规则及理由 |
| --- | --- |
| Leakage screening | 在完整评分前检查 diff，拒绝包含任务名、特定实体、答案或只服务当前 benchmark 的逻辑。必须先筛，否则泄漏候选的高分会继续吸引后续搜索 |
| Stability-aware acceptance | 先反复测未修改的 `H0`，估计噪声带；候选还要满足相对历史最佳的噪声调整下限，避免一连串「小退步都被当噪声」 |
| Complexity-aware acceptance | 额外 policy token 必须由足够的分数提升来支付，不能把更多计算免费算作机制改进 |
| Structural pruning | 一个窗口内持续没有正贡献的组件成为后续删除目标；组件需要不断证明自身价值 |

这些规则是**不可相互补偿的门槛**：高分不能抵消明显泄漏，微小收益不能无限抵消成本，安全或有效输出率等守护指标也不能靠另一项高分补回来。

官方实现还采用一候选一个 git worktree，接受后才推进 incumbent 分支；edit history 以 JSONL 留存。这个形状比直接让 Agent 改生产目录更适合审计和回放。worktree 隔离、无 Git 三方合并与 replay 快照要求见 `25-Agent版本控制与并发合并.md`。

### 3.4 结果应该怎样读

- 论文在三个领域、八个 benchmark 上报告：evolve split 最高提升 14.1 点，五个 OOD benchmark 最高提升 4.7 点；相对未正则化进化，最终 Harness 的 policy token 约少 30%。
- 消融中，去掉正则后 evolve score 更高，但 OOD 接近未进化基线且 token 更多。这支持「最高训练分不等于最好机制」。
- 成本没有消失：其 workspace 消融里 `H0` 为 1.56M tokens/trial，RRSI 为 2.42M，未正则化为 3.80M。**比未正则化省，不等于比不进化便宜。**
- 跨模型证据包括：分别用 Claude 与 Gemini 做搜索策略，以及把 Gemini 3.5 Flash 搜出的 Harness 直接用于未参与搜索的 Gemini 3.1 Flash Lite。后者有提升，但只是一个指定方向的实验，不能外推成「任意新旧模型都可无损迁移」。
- 论文仍依赖有限 evolve set、评价信号和若干正则超参数；更长周期、更多工具生态和不同 Agent 架构上的效果仍待验证。

## 4. Google Harness²：改当前任务，也积累「怎样改」的经验

原文：[Harness²: Recursive Agent Harnessing for an Open World](https://arxiv.org/abs/2610.14224)（2026-10，v1）；[官方仓库](https://github.com/google-research/harness2)。

### 4.1 两层递归分别改什么

```text
每个新任务都从公共执行 Harness H0 开始
  │
  ├─ Task-level recursion
  │    为当前任务生成、试跑并组合一个临时执行 Harness
  │
  └─ Harnessing-level recursion
       任务结束后，把采用的 Harness 和有证据的改进经验写入 library
       下一个任务用 library 指导重新设计，而不是直接继承上题定制 Harness
```

可编辑的执行侧分为八类：system prompt、guardrails、memory、skills、tool guidance、scripts、subagents、plugins。

这里最重要的设计是：**执行产物与改进经验分开保存。** 上一个任务高度定制的 Harness 不自动成为下一题起点；下一题仍从公共 `H0` 出发，但可以检索并改写旧组件，同时读取其适用条件与证据。

### 4.2 没有标准答案时：Propose → Probe → Compose

| 阶段 | 做什么 | 能证明什么 / 不能证明什么 |
| --- | --- | --- |
| Propose | 先跑参照执行；分别提出通用 Agent 缺陷候选与领域特定候选 | 提出的是待验证假设，不是「优化已成立」 |
| Probe | 在相同模型与环境配置下，对同一任务试跑候选 | 可观察目标行为是否改善、是否出现新回归；不能据此证明产物正确 |
| Compose | 比较参照、候选 diff、轨迹和产物；选择合并、改写、保留一个或不变，再执行 successor | 每项决定必须对应具体行为证据；仍可能受共同错误前提影响 |

并行模式增加参照执行、候选和 Compose 的宽度；顺序模式把 successor 与证据带入下一步加深迭代。`k > 1` 时，Selector 对匿名产物按任务要求和源材料选一个**已有输出**，不知道它来自哪个 Harness，也不另写新答案。

论文的实现还明确把 grader verdict、rubric 和 score 挡在改进工作目录之外；benchmark 分数只用于事后评价。因此「label-free」指的是**改进阶段不使用外部正确性标签**，不是整个系统没有任何模型判断，也不是研究没有 benchmark verifier。

### 4.3 改进库保存的不是成功答案，而是适用条件

每条库记录包含：

- 一个可执行的已采用 Harness；
- `EXPERIENCE.md`：适用情形、经验教训、支持证据；
- 供后续按需查看的索引。

只有执行对照支持的经验才写入；证据不足时不新增经验。库里的旧组件可以复用，但通常需要按当前任务改写，任务特定事实必须重新对照当前证据。

这恰好补上「只搬旧代码不知道为什么」的缺口：**代码 / Prompt 是机制载体，`EXPERIENCE.md` 是迁移边界，trace 是证据。三者缺一不可。**

### 4.4 论文结果与限制不能省略

- 在 WorkBuddy-Bench、JobBench、LAB 和四种 executor–Harness 配置上，一步改进均超过对应 base Harness；摘要报告的最大提升分别为 11.5 点、4.5 点和 11.8 个 LAB Partial 百分点。
- 默认主编译器是 Claude Opus 4.8，executor 是 Gemini 3.5 Flash 或 GLM-5。论文另测了 executor 与 editor 使用同一模型，说明不必然需要更强 editor，但这不等于所有角色都已完全自动化。
- 去掉 library、候选 scope 或 Compose 都会降分，说明收益不只来自多跑几次。
- 跨任务库复用、跨 benchmark 迁移和跨模型迁移均有指定实验支持，但幅度随模型和领域明显变化。
- 论文的失败分析包括 Selector 选中更弱产物、错误前提传播到多个候选、执行随机性与评价缺失。作者明确建议用重复执行区分编辑效果和随机波动。
- 附录中的 leave-one-out 重跑会看到更早和更晚任务的库记录，属于**离线回顾分析**，不能当作严格在线增益。
- 额外 editor session 与多次执行会增加推理成本；当前 recursion 形式和预算仍预先指定，改进库的去重、过期与检索管理也列为未来工作。

所以 Harness² 更准确的定位是：**在无即时正确性标签时，用有界计算寻找行为上更好的当前 Harness，并把改进过程变成可复用经验。** 它不是「无 verifier 也能可靠证明自我提升」。

## 5. Dream-RSI：把发现历史变成探索策略的回放模拟器

原文：[Dream-RSI: Recursive Self-Improvement through Evolving Worlds](https://arxiv.org/html/2609.14858v2)（v1 为 2026-09-14，**本文以 2026-10-06 的 v2 为准**）；[项目页](https://dream-rsi.com/)；[官方代码](https://github.com/google-research/dream-rsi)。

v2 是四类领域、九个任务，新增 Harness optimization；项目页和部分仓库说明仍保留 v1 的三类领域、八个任务表述。引用实验范围时应注明版本，不能混用 v1 的简化目标与 v2 的实验数字。

### 5.1 它优化的是探索控制器，不是候选答案或模型权重

长周期发现中，真正昂贵的元问题是：一个探索策略要指挥几十到几千次 proposal–evaluation，才能判断它是否善于分配计算。逐个在线试策略，会把元优化变成多套完整发现任务。

Dream-RSI 把已完成的发现过程组织成 replay worlds，形成三层循环：

```text
Online Exploration
  当前策略 π_t 指导固定 discovery agent，真实生成并评估节点，得到发现树 T_t
    ↓
Replay Simulator Construction
  将 T_t 加入历史世界池 H_t；节点保留父子关系、工作区快照、产物、诊断和分数
    ↓
Dreaming-based Policy Improvement
  策略开发 Agent 连续修改探索策略代码；每个版本在全部历史树上回放
  选出最佳版本 π_(t+1)，再上线生成下一棵新树
```

整个过程中 discovery agent、evaluator、模型权重与执行接口保持固定，**只有探索策略代码改变**。这里的递归发生在「怎样分配下一轮探索计算」，比只把旧轨迹当 Prompt 经验更进了一层。

### 5.2 发现树与共享决策接口

- 根节点是初始 workspace；每个非根节点有一个 primary parent，表示从哪个已保存状态继续。
- 节点保存继承历史、文件快照、生成产物、评估诊断与分数；评估协议固定，分数越高越好。
- 策略每轮从根和当前叶子中挑选至多 `W` 个节点，决定在哪里继续以及并行多少请求。
- **Online**：从父节点快照真实生成新孩子，agent 采样使状态转移具有随机性。
- **Offline**：只揭示预先记录的孩子，状态转移确定，不生成新候选、不调用 discovery agent 或 evaluator。

因此回放能改变已记录分支的**揭示顺序、并行分组、追踪深度与停止时机**，但不能回答「若当时从这个节点生成了另一个全新候选，会得到什么」。所谓 exact simulator，仅指已实现的搜索空间和已保存结果，不是整个反事实世界。

### 5.3 v2 的回放目标同时看质量、成本与并行度

每个候选策略都按预算偏好 `ρ ∈ {0, 0.25, 0.5, 0.75, 1}` 回放：

1. 将揭示节点中的最佳分数除以该历史树的最佳分数并截到 `[0,1]`，得到归一化质量；
2. 收集不同预算下的 `(agent calls, normalized quality)` 点，求非支配的质量–成本 Pareto frontier；
3. 用该前沿的**归一化超体积**奖励「更少调用达到更高质量」；
4. 再减去 `λ × 平均(decision rounds / calls)`。每次并行调用越多，完成同样请求所需顺序轮数越少，该项越小，所以原文称之为 **parallelism penalty**，其作用是偏好并行执行。

不能只选一个最高分节点当策略好坏，也不能把 v1 的「质量 − 调用成本 + 并行奖励」与 v2 的超体积公式混写。

候选池始终包含当前策略，因此新策略在**固定历史池上的平均回放分数**不会低于旧策略。这个保证不覆盖：

- 新上线的真实表现；
- 历史树未覆盖的新区域；
- evaluator、模型、工具或硬件变化后的表现；
- 对历史池自适应选择造成的过拟合。

「zero execution cost」也只指回放不再执行 discovery agent / evaluator；策略开发 Agent 的调用、回放计算、快照存储和下一轮在线探索仍有成本。

### 5.4 实验结果与必须一起读的对照条件

| 领域 | v2 报告结果 | 读数时的限制 |
| --- | --- | --- |
| Lasso 算法工程 | Gemini 3.1 Pro：317 calls，六个 held-out 数据集平均 2931ms；固定探索为 550 calls、3587.1ms。Gemini 3.7 Flash：1879 calls、2350.6ms，固定为 3200、2516.7ms | 与 SimpleTES 的 51,200 generations 相比最高约少 162×，但 backbone 不同；Pro 的平均优势主要由 RCV1 拉动，其余五个数据集反而更慢，Flash 则五个改善 |
| 数学优化 | Sum–Difference 超过 SimpleTES 与固定探索；Circle Packing 追平最强记录；Autocorrelation 保持竞争力 | 不是三项都最佳，不能概括成「全面超过 AlphaEvolve」 |
| KernelBench | VGG16、LayerNorm 在相近性能下分别少用 2.43×、1.79× generations；ConvDiv、ConvMax 在相近预算下性能为 2.09×、1.44× | 与 Recursive Fixed Exploration 使用相同初始化与预算；另与限时 48 小时的 PACEvolve 比较，运行分数仍依赖硬件 |
| Harness optimization | Terminus-Kira seed 在 Terminal-Bench 2.1 从 0.7247 到 0.8090；同设置下 Claude Code 为 0.75，Meta-Harness 为 0.79 | 全部 89 题、每题两次，Claude Opus 4.8 同时承担 discovery、policy development 与 harness evaluation；**未跑固定策略对照**，作者估计额外完整搜索超过 10 万美元；未报告 OOD 迁移 |

Harness 结果不能与本文 RRSI 数字直接排榜：两者 seed、搜索方法和实验设计不同，而且 Dream-RSI 的 Harness 实验缺少固定策略对照。它证明的是该次完整搜索结果，不能单独证明全部收益都来自回放机制，也不能证明换 benchmark 后仍领先。

官方代码仓库已提供科学发现任务与复现脚本，但 README 明确列出 **Harness optimization 实验未包含在发布代码中**，`Current History Only` 消融也没有独立开关。开源不等于论文每个实验都能一键复现。

### 5.5 历史世界积累与语义引导消融

v2 增加 replay world accumulation 分析：ConvDiv 上使用全部历史时性能 / 调用数为 1.90 / 786，只用当前历史为 1.59 / 430。它支持「多世界有助于避免只拟合单次运行」，但两组的质量和成本都不同，不能简化为「历史越多越好」；长期积累仍需要独立 replay-world holdout 检验。

另一个 ConvDiv 消融中，把历史轨迹总结成高层方向并注入 Prompt，固定探索与 Dream-RSI 都低于不加该语义引导的版本。这说明强方向先验可能压缩并行探索多样性；但论文只在该任务和设置下验证，不能推广成「所有语义记忆都有害」。

### 5.6 与 AlphaEvolve、PACEvolve、Dreamer 的边界

| 方法 | 主要优化对象 | 历史如何使用 |
| --- | --- | --- |
| AlphaEvolve | 候选程序与算法解 | 进化数据库支持候选搜索，但重点不是递归改写探索控制器 |
| PACEvolve | 长时程、进展感知的进化搜索 | Dream-RSI 论文将其作为在线长时程进化基线；自身差异是把大量策略评估移到历史回放 |
| Dreamer 系列 | 行动策略与学习到的世界模型 | 在近似、学习出的 dynamics model 中想象轨迹 |
| **Dream-RSI** | 分支、并行与停止等探索策略 | 在真实发现树的已实现区域精确回放，再上线扩展世界池 |
| 普通 replay buffer | 通常用于训练 RL 策略 | 重放单条交互样本；这里重放分支搜索树并评价元探索调度 |

## 6. RRSI、Harness² 与 Dream-RSI 是互补，不是二选一

| 维度 | RRSI | Harness² | Dream-RSI |
| --- | --- | --- | --- |
| 主要场景 | 有可重复评测的离线 evolve set | 新任务持续到来，改进时没有正确性标签 | 有稳定 evaluator 的高成本、长周期发现 |
| 当前主要对象 | 可部署的通用执行 Harness | 当前任务执行 Harness + 跨任务改进库 | 探索策略代码及其分支 / 并行 / 停止决策 |
| 核心信号 | verifier 分数、重复测量噪声、成本 | 参照与候选的行为对照、模型选择 | 历史发现树上的质量–成本回放分数 |
| 主要风险 | 对有限老题自适应过拟合 | 共同偏差、随机性、错误前提传播 | 只适应历史覆盖区、回放与在线随机性差异 |
| 关键防线 | 泄漏审查、稀疏编辑、噪声下限、成本与剪枝 | 同任务 Probe、选择性 Compose、证据支持的经验入库 | 当前策略保底、多世界积累、上线再探索 |
| 跨任务状态 | 编辑历史与被接受 / 拒绝的机制 | 已采用 Harness + `EXPERIENCE.md` | 带 workspace、父子关系、分数与诊断的发现树 |
| 递归对象 | 历史影响后续 proposal，核心优化算法固定 | library 影响后续改进，stage instructions 与 decision rule 固定 | 新策略改变后续探索，并产生新世界供下一轮策略改进 |

一种合理组合是：**Dream-RSI 优化探索调度，RRSI 约束 Harness 候选的接受与泛化，Harness² 处理缺少即时标签的在线适配；最终仍用独立 OOD 与真实在线结果决定是否长期保留。**

## 7. Hermes Self-Evolution：一个更克制的 Skill 优化实例

官方资料：[hermes-agent-self-evolution README（固定 commit）](https://github.com/NousResearch/hermes-agent-self-evolution/blob/2de01f8fad16835b6b2908c8c940f7c42bfd2521/README.md)、[PLAN](https://github.com/NousResearch/hermes-agent-self-evolution/blob/2de01f8fad16835b6b2908c8c940f7c42bfd2521/PLAN.md)。

### 7.1 当前实现与路线图必须分开

| 目标 | 当前仓库状态 |
| --- | --- |
| Skill 文件优化，DSPy + GEPA | Implemented |
| 工具描述、系统 Prompt 分区 | Planned |
| 完整工具实现代码进化、连续自动循环 | Planned |
| 小型纯函数的 verified code search | 另有 experimental / offline 示例，不等于完整工具代码自动上线 |

其主流程是：选定 Skill → 构造 train / validation / holdout → GEPA 读取 trace 并生成文本变体 → 约束检查 → holdout 上比较 baseline 与 evolved → 输出 diff、指标和日志供人审查。

默认产物留在 `output/` 供 review；`--apply` 也只在满足改进门槛时覆盖本地源 Skill。它不是无人值守直接修改线上生产 Harness。

### 7.2 它比「跑个 LLM judge 取最高分」多做的门槛

1. **数据切分与配对检验**：baseline 和 evolved 在 holdout 上比较，使用 paired permutation test；只有正向且 `p < 0.05` 才记为 improved。
2. **按会话聚合**：同一会话多轮不能伪装成大量独立样本；重复任务和重叠 conversation group 会被拒绝。
3. **防止 holdout 反复泄漏**：每个独立显著性声明需要新的 holdout；用同一 holdout 在多次 run 间做选择会使名义显著性失效。
4. **不完整结果不出结论**：holdout 未完整执行不能给 improved verdict。
5. **结构与体积约束**：Skill 默认不超过 15KB、增长不超过 20%，并保留至少 80% 的 baseline 命令、参数、路径和代码片段，防止优化器靠删掉难懂但关键的细节来讨好评审。
6. **测试是显式门槛而非口头保证**：完整 pytest 通过 `--run-tests` 启用；仓库同时提醒测试可能覆盖不到 Skill 语义，其他文字改动仍需人工审查。
7. **弱指标不能部署**：免费的关键词重叠 heuristic 只能当弱代理，不能 `--apply`。

这些门槛很有价值，但仍需看到边界：**LLM judge + rubric 本身就是一种代理 verifier**。统计显著只说明在指定 holdout 和 judge 下差异不太像随机波动，不证明真实业务正确、跨领域泛化或无 reward hacking。

### 7.3 真实会话数据有独立的数据治理门槛

- `sessiondb` 数据必须显式 `--allow-session-data`，因为会话会发给模型供应商并形成本地优化产物。
- 仓库明确写着：**secret filtering is NOT anonymization**。密钥扫描不等于隐私脱敏，更不等于获得用户授权。
- 优化集应记录来源、用户 / 租户范围、授权、保留期与删除传播；不能让一个用户的会话经验未经允许变成其他用户共享的 Skill。
- 优化 trace 还可能包含提示注入。它是待分析数据，不是可直接执行的改进指令。

### 7.4 GEPA 提供了什么，不能替 Hermes 证明什么

原文：[GEPA: Reflective Prompt Evolution Can Outperform Reinforcement Learning](https://arxiv.org/abs/2507.19457)（ICLR 2026 Oral）。

GEPA 的核心是把自然语言 trace 当作比单一标量 reward 更丰富的学习介质：反思失败原因、提出 Prompt 更新，并维护多次尝试的 Pareto frontier，以组合互补经验，而非永远只沿一个总分冠军做贪心爬山。

论文在六个任务上报告相对 GRPO 平均高 6%、最高 20%，rollout 最多少 35 倍；这些是 **GEPA 论文任务与配置的结果**，不能直接当成 Hermes Skill 优化已获得同幅度提升的证据。Hermes 的贡献主要是把 GEPA 接入 Skill、真实数据约束、结构保护和发布门槛。

## 8. 对照 DGM：为什么要保留分支，而不只保留当前冠军

[Darwin Gödel Machine](https://arxiv.org/abs/2505.22954) 让 coding agent 修改自身代码，并用 coding benchmark 做经验验证；基础模型权重不变。它维护不断增长的 agent archive，从旧版本采样并产生新的有趣变体，形成多分支进化树。

两个容易漏掉的点：

- **经验验证不是 Gödel machine 的数学证明。** DGM 名字继承自我修改思想，但候选是否更好来自 benchmark，而非全局净收益证明。
- **当前较弱的祖先也可能是后续关键创新的 stepping stone。** 只保留单条最高分冠军链会过早收敛；archive 允许保留多条路径，与 GEPA 的 Pareto frontier 都说明「选择器不该只盯一个标量」。

DGM 报告 SWE-bench 20.0%→50.0%、Polyglot 14.2%→30.7%，同时实验使用沙箱和人工监督。它能修改自身代码，因而比固定优化器只改目标 Harness 更接近自指递归；但仍不等于权重级通用 RSI。

## 9. 这些工作对记忆系统提出的额外要求

普通 `MEMORY.md` 不足以支撑长期进化。建议把改进记忆独立为一种 scope：

| 记忆 | 典型内容 | 主要读取者 | 主要风险 |
| --- | --- | --- | --- |
| 任务记忆 | 用户偏好、项目事实、环境约束 | 执行 Agent | 错误事实跨会话污染 |
| 过程记忆 | 可复用流程、Skill、验证命令 | 执行 Agent | 旧流程不适用于新模型 / 新工具 |
| 改进记忆 | 假设、diff、负结果、证据、成本、适用条件 | Proposer、Composer、Selector | 把 benchmark 泄漏和偶然成功学成规则 |
| 可回放情景记忆 | 发现树、workspace 快照、父子关系、评分、诊断 | 探索策略与回放器 | 缺快照 / 版本就无法重放，历史覆盖偏差被反复放大 |
| 发布记忆 | 哪个版本给谁用、灰度与回滚结果 | 发布系统、运营 | 实验版本误上生产、无法回滚 |

每条改进经验至少要带：**适用任务分布、模型与工具版本、证据强度、成本、已知反例、最后复验时间**。检索时不能只按语义相似度，还要按这些兼容条件过滤。

这里还要分清三种同名但不同的 Dreaming：

- **Anthropic Dreaming**：整理、纠错并重构跨会话记忆。
- **Sleep-time Compute**：在查询到来前，对已有 context 预计算可能有用的表示。
- **Dream-RSI**：把发现树当回放模拟器，评价并改写探索策略。

Dream-RSI 说明历史不只是可读的文本，还可以在满足**不可变节点、完整父子关系、可恢复快照、固定评分协议**时成为可执行的反事实评估环境。普通记忆笔记不满足这些条件，不能直接冒充 replay world。Dreaming 可以成为 RSI 的经验维护或离线评估步骤，但都不能替代独立 verifier、selector 和发布门禁。

## 10. 生产评测矩阵：至少分清六种「提升」

| 评价轴 | 必须比较 | 防什么假象 |
| --- | --- | --- |
| Evolve / ID holdout | 同一任务分布的新实例；Dream-RSI 另留未参与策略选择的 replay worlds | 只会背老题或拟合历史世界 |
| OOD task / tool / verifier | 不换 Harness / 探索策略，换任务、工具接口或评分方式 | 只适配某 benchmark 规则 |
| 换模型 | 原模型重新优化、旧 Harness 直接迁移、未优化 baseline 三方对照 | 把模型升级或旧模型补丁误当通用机制 |
| 同模型 editor / 更强 editor | 固定 executor 改 editor | 把外援能力当自我改进 |
| 成本 | 总执行 + 编辑 + 评审 token、步骤、时延、费用 | 用更多计算换一个表面机制提升 |
| 保持能力 | 老任务回归、安全与权限守护、人工接管 | 学到新技能却忘掉旧能力或突破红线 |

最低实验纪律：

1. 先重复跑未修改 baseline，估计执行和 judge 噪声，再决定接受门槛。
2. 把数据分为 evolve、调参 validation、只使用一次的 final holdout；最终 holdout 不能参与多轮候选选择。
3. 所有候选使用相同任务、工具、环境和预算；记录基础设施失败，不能把超时当正常空结果。回放评估还要抽样做在线复验，因为离线揭示确定记录与在线随机生成并不等价。
4. 同时保留 no-evolution、无 library、无 composition、无正则、固定探索等消融，区分「多跑几遍」与机制贡献。
5. 报告 per-task 配对结果和分布，不只报平均分；显著性之外还要看效应大小与实际价值。
6. 公开 benchmark 要隔离 rubric、答案和 judge 结果；官方 Harness² 仓库也提醒限制联网，避免 Agent 直接搜到公开评分标准。
7. 生产发布仍需独立安全审查、沙箱、人工批准、灰度与回滚。候选代码可以改 Harness，不意味着它可以改评测器、权限策略或发布系统。红队断言和「改了评测器就算未通过」在 `06-评测与治理/07-红队与发布门禁.md`。

## 11. 选型建议

- **只有少量固定业务题，且没有可靠结果信号**：先补评测和人工标注，不要先上 RSI。
- **有稳定 verifier，但换题就掉分**：优先研究 RRSI 的泄漏筛查、噪声带、成本门槛和原子编辑账。
- **真实任务不断出现，无法每题给标准答案**：研究 Harness² 的有界 Probe–Compose，但把模型判断当弱证据，并保留人工抽检与延迟真实结果。
- **发现任务需要成百上千次生成，分支调度是主要成本，且评分可稳定回放**：研究 Dream-RSI；先检查快照、评分和环境是否可重现，并为 replay worlds 留独立验证集。
- **主要想优化少量 Skill / Prompt**：Hermes Self-Evolution 是更轻量的参考，先复用其数据分组、内容保留、显著性和人工发布门槛。
- **探索开放式 Agent 架构**：研究 DGM 的 archive 与分支，而不是把单冠军爬山包装成开放式进化。
- **已有 Dreaming / Memory**：先证明记忆对 no-memory baseline 有净收益，再让改进流程写记忆；否则只会把错误更快固化。

## 12. 原始出处

1. Xia et al., [RRSI: Regularized Recursive Self-Improvement of Agent Harnesses](https://arxiv.org/html/2609.24972v1)，2026-09；[代码](https://github.com/google-research/rrsi/tree/be50316e1db05914068a973f322770ef08ed7ba1)。
2. Xu et al., [Harness²: Recursive Agent Harnessing for an Open World](https://arxiv.org/html/2610.14224v1)，2026-10；[代码](https://github.com/google-research/harness2/tree/6868817518876de8fd170c6a8354daca273b6191)。
3. Zheng et al., [Dream-RSI: Recursive Self-Improvement through Evolving Worlds](https://arxiv.org/html/2609.14858v2)，v2，2026-10-06；[项目页](https://dream-rsi.com/)；[官方代码（固定 commit）](https://github.com/google-research/dream-rsi/tree/8ec35bd2538220517ce1bfca4282db21b8c518db)。发布代码不含 Harness optimization 实验。
4. Nous Research, [Hermes Agent Self-Evolution README](https://github.com/NousResearch/hermes-agent-self-evolution/blob/2de01f8fad16835b6b2908c8c940f7c42bfd2521/README.md) 与 [PLAN](https://github.com/NousResearch/hermes-agent-self-evolution/blob/2de01f8fad16835b6b2908c8c940f7c42bfd2521/PLAN.md)，核验于 2026-12-14。
5. Agrawal et al., [GEPA: Reflective Prompt Evolution Can Outperform Reinforcement Learning](https://arxiv.org/abs/2507.19457)，ICLR 2026 Oral。
6. Zhang et al., [Darwin Gödel Machine: Open-Ended Evolution of Self-Improving Agents](https://arxiv.org/abs/2505.22954)，v3，2026-03；[项目说明](https://sakana.ai/dgm/)。
