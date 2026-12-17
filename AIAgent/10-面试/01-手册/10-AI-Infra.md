# AI Infra

> 口径：2026-12-17。性质：阅读笔记。由 `01-面试手册-后端到Infra.md` 第 37、38、39、40、41、42、43、44 节移入，章节号保留。
> 生产步骤仍以架构模块为准。旧节号对照见 `01-面试手册-后端到Infra.md`。


## 37. K8s GPU 调度 ★★

### 37.1 GPU 如何进入 K8s

- **Device Plugin**：DaemonSet，在每个 GPU 节点向 kubelet 注册扩展资源 `nvidia.com/gpu`，Pod 通过 `resources.limits` 申请**整数张** GPU，调度器按数量调度，kubelet 分配具体设备并通过容器运行时挂载。
- **NVIDIA GPU Operator**：一键部署驱动、Container Toolkit、Device Plugin、**DCGM Exporter**（GPU 指标）、**GFD**（GPU Feature Discovery，自动给节点打标签如 `nvidia.com/gpu.product=NVIDIA-H100-80GB-HBM3`、`nvidia.com/gpu.memory`）、MIG Manager。
- **DRA（Dynamic Resource Allocation）**：K8s 1.34 起 GA 的新一代设备分配机制（API `resource.k8s.io/v1`），用 `ResourceClaim` 按属性（显存大小、型号、架构、拓扑）声明需求，用 CEL 表达式筛选设备，支持多个 Pod 共享同一个设备。截至 K8s 1.36（2026-04）：管理员访问、优先级候选列表（`firstAvailable`，例如"优先 H200，没有就用两张 H20"）已 GA；可分区设备（动态切 MIG）、按容量消费（多个工作负载按显存份额共享一张卡）、设备污点、设备健康状态为 Beta 并默认开启。NVIDIA 已提供 DRA 驱动，CNCF 的 Kubernetes AI 一致性认证也把 DRA 列为必选项。Device Plugin 仍可用，但新建的 GPU 平台应优先评估 DRA（YAML 见 37.7）。
- 默认调度器的不足：不懂 gang（一组 Pod 要么全部调度、要么都不调度）、不懂 GPU 拓扑、没有队列与配额、GPU 碎片。

### 37.2 调度增强：Volcano 与 Kueue

| | Volcano | Kueue |
|---|---|---|
| 定位 | 替换/补充调度器的批处理调度系统（CNCF） | K8s 官方 SIG 的作业排队系统，**不替换调度器** |
| 核心能力 | Gang 调度（PodGroup `minAvailable`）、队列、公平共享、抢占、binpack、拓扑感知、任务依赖 | 队列（LocalQueue → ClusterQueue）、配额、借用（cohort）、抢占、ResourceFlavor（不同 GPU 型号）、按配额"准入"作业 |
| 工作方式 | 自己调度 Pod | 先把 Job 设为 suspend，满足配额后解除挂起，由默认调度器调度 |
| 适用 | 分布式训练、多机推理（必须同时启动）、AI 批处理平台 | 多团队共享 GPU 集群的配额治理 |

**Gang 调度为什么重要**：一个 16 卡的分布式任务只调度上 12 卡时，这 12 卡会一直空等剩下的 4 卡（还可能和另一个任务互相占用形成死锁），浪费资源。

### 37.3 弹性伸缩：HPA / KEDA

- CPU 利用率对推理服务没有意义，要按**推理指标**扩缩容：排队请求数 `vllm:num_requests_waiting`、KV Cache 使用率、TTFT P95、每副本 QPS。
- 方案：Prometheus Adapter 把 Prometheus 指标暴露为 custom metrics 给 HPA；或用 **KEDA**（支持 Prometheus、Kafka/RabbitMQ 队列长度等触发器，支持缩容到 0）。
- **冷启动难题**：拉取几十 GB 镜像和权重、加载模型、CUDA Graph 捕获，可能需要几分钟。对策：保留最小副本数、预测性扩容（按历史潮汐提前扩）、镜像预热、权重放节点本地 NVMe 或分布式缓存、减少 CUDA Graph 捕获尺寸、扩容策略激进 + 缩容策略保守（稳定窗口）。

### 37.4 拓扑感知、节点亲和与隔离

- **节点亲和/选择**：按 GPU 型号把大模型调度到 H100、小模型调度到 L20。
- **污点与容忍**：GPU 节点打 `nvidia.com/gpu=present:NoSchedule`，防止普通 Pod 占用 GPU 节点的 CPU/内存。
- **拓扑感知**：
  - 张量并行要求 GPU 之间有 NVLink，同一台机器的 8 卡通过 NVSwitch 全互联；PCIe 机器上要选同一 PCIe Switch 下的卡。
  - NUMA：GPU、CPU、网卡在同一 NUMA 节点（kubelet Topology Manager `single-numa-node` 策略）；GPUDirect RDMA 要求 GPU 与网卡在同一 PCIe Switch 下。
  - 多机任务：调度到同一个网络拓扑域（同一叶交换机/同一 rail），Volcano 和 Kueue 都在支持网络拓扑感知调度。
- **GPU 碎片**：大量 1 卡任务分散在各节点，导致 8 卡任务无节点可用 → binpack 策略（优先填满节点）、按任务规格划分节点池、定期碎片整理（重调度）。

### 37.5 GPU 共享：MIG、时间分片、MPS

| 方式 | 原理 | 隔离性 | 适用 |
|---|---|---|---|
| **MIG**（Multi-Instance GPU） | A100/H100/H200 等在硬件层面切分 SM、显存、L2 和带宽，最多 7 个实例（如 H100 80GB：`1g.10gb`、`2g.20gb`、`3g.40gb`、`4g.40gb`、`7g.80gb`） | 强（故障和性能隔离） | 小模型推理、embedding/rerank 服务、开发环境、多租户 |
| **时间分片**（Time-Slicing） | Device Plugin 把一张卡虚拟成 N 份，多个进程轮流使用 GPU | 无显存隔离，一个进程 OOM 会影响他人；有上下文切换开销 | 开发测试、低负载服务 |
| **MPS**（Multi-Process Service） | 多个进程的 kernel 并发执行在同一 GPU 上 | 弱，可限制显存和 SM 比例 | 多个小推理进程提高利用率 |
| vGPU / HAMi | 软件层显存与算力切分（HAMi 是国内常用开源方案） | 中 | 国内私有化场景、混合型号集群 |

### 37.6 实战 YAML

**vLLM 推理服务 Deployment**

```yaml
apiVersion: apps/v1
kind: Deployment
metadata:
  name: vllm-qwen38-27b
spec:
  replicas: 2
  selector: { matchLabels: { app: vllm-qwen38-27b } }
  template:
    metadata:
      labels: { app: vllm-qwen38-27b }
    spec:
      nodeSelector:
        nvidia.com/gpu.product: NVIDIA-H100-80GB-HBM3
      tolerations:
        - { key: nvidia.com/gpu, operator: Exists, effect: NoSchedule }
      containers:
        - name: vllm
          image: vllm/vllm-openai:latest
          args: ["--model", "/models/Qwen3.8-27B-FP8", "--served-model-name", "qwen3.8-27b",
                 "--gpu-memory-utilization", "0.9", "--max-model-len", "32768", "--language-model-only",
                 "--reasoning-parser", "qwen3", "--enable-auto-tool-choice", "--tool-call-parser", "qwen3_coder"]
          ports: [{ containerPort: 8000 }]
          resources:
            limits: { nvidia.com/gpu: 1, cpu: "8", memory: 64Gi }
          volumeMounts:
            - { name: models, mountPath: /models, readOnly: true }
            - { name: shm, mountPath: /dev/shm }      # 多进程/张量并行需要足够大的共享内存
          startupProbe:                              # 模型加载慢，给足启动时间
            httpGet: { path: /health, port: 8000 }
            periodSeconds: 10
            failureThreshold: 60
          readinessProbe:
            httpGet: { path: /health, port: 8000 }
            periodSeconds: 5
      volumes:
        - name: models
          persistentVolumeClaim: { claimName: model-cache }
        - name: shm
          emptyDir: { medium: Memory, sizeLimit: 16Gi }
```

**KEDA 按排队请求数扩缩容**

```yaml
apiVersion: keda.sh/v1alpha1
kind: ScaledObject
metadata: { name: vllm-qwen38-27b }
spec:
  scaleTargetRef: { name: vllm-qwen38-27b }
  minReplicaCount: 2
  maxReplicaCount: 16
  cooldownPeriod: 600
  advanced:
    horizontalPodAutoscalerConfig:
      behavior:
        scaleDown: { stabilizationWindowSeconds: 600 }
  triggers:
    - type: prometheus
      metadata:
        serverAddress: http://prometheus.monitoring:9090
        query: sum(vllm:num_requests_waiting{model_name="qwen3.8-27b"})
        threshold: "10"       # 平均每副本排队超过 10 个就扩容
```

**Volcano Gang 调度的多机任务**

```yaml
apiVersion: batch.volcano.sh/v1alpha1
kind: Job
metadata: { name: llm-train }
spec:
  schedulerName: volcano
  minAvailable: 4            # 4 个 Pod 必须同时调度成功才启动
  queue: research
  tasks:
    - name: worker
      replicas: 4
      template:
        spec:
          containers:
            - name: trainer
              image: registry.example.com/megatron:latest
              resources: { limits: { nvidia.com/gpu: 8, rdma/hca: 1 } }
```

**时间分片配置（Device Plugin ConfigMap）**

```yaml
apiVersion: v1
kind: ConfigMap
metadata: { name: time-slicing-config, namespace: gpu-operator }
data:
  any: |-
    version: v1
    sharing:
      timeSlicing:
        resources:
          - name: nvidia.com/gpu
            replicas: 4       # 每张物理卡对外暴露为 4 个 nvidia.com/gpu
```

**面试题**

1. **推理服务为什么不能用 CPU 利用率做 HPA？** GPU 服务 CPU 往往不高，真正的饱和信号是排队数、KV 使用率和延迟。
2. **GPU 集群利用率低，你会怎么提升？** 先度量（分配率 vs 实际 SM 利用率）；小模型用 MIG/共享；binpack 减少碎片；在线服务按负载弹性伸缩；空闲时段跑离线任务（潮汐）；队列与配额借用（Kueue cohort）；推理侧提高批大小与缓存命中。
3. **MIG 和时间分片的区别？** MIG 硬件隔离、资源固定、互不干扰；时间分片只是轮流使用，没有显存隔离，适合非关键负载。
4. **多机推理/训练 Pod 一部分调度成功一部分 Pending 怎么办？** 用 Volcano Gang 调度或 Kueue 的全量准入，保证全有或全无。
5. **扩容后新 Pod 要 5 分钟才能提供服务，怎么优化？** 镜像预热（DaemonSet 预拉或镜像加速）、权重放本地盘/分布式缓存、并行流式加载、减少启动时编译与 CUDA Graph 捕获、保留暖备副本、预测性扩容。

### 37.7 2026 新动向：DRA 申请 GPU、推理网关与 llm-d ★★

**用 DRA 申请"显存不少于 80GB 的 NVIDIA GPU"**（需要集群安装 NVIDIA DRA 驱动；设备属性名以驱动实际发布的为准）：

```yaml
apiVersion: resource.k8s.io/v1
kind: ResourceClaimTemplate
metadata: { name: gpu-80g }
spec:
  spec:
    devices:
      requests:
        - name: gpu
          exactly:
            deviceClassName: gpu.nvidia.com
            selectors:
              - cel:
                  expression: device.capacity["gpu.nvidia.com"].memory.compareTo(quantity("80Gi")) >= 0
---
# Pod 里引用 claim，而不是写 nvidia.com/gpu: 1
spec:
  resourceClaims:
    - name: gpu
      resourceClaimTemplateName: gpu-80g
  containers:
    - name: vllm
      resources:
        claims: [{ name: gpu }]
```

**Gateway API Inference Extension（推理网关）**：普通 Service 按连接轮询，不知道哪个副本的 KV Cache 快满了、哪个副本已经缓存了这段前缀。Inference Extension 在 Gateway API 上增加 `InferencePool`（一组模型服务 Pod，API `inference.networking.k8s.io/v1` 已 GA）和 **EPP（Endpoint Picker）**：网关收到请求后询问 EPP，EPP 根据各副本的排队长度、KV Cache 使用率、前缀缓存命中、LoRA 适配器是否已加载来选择目标 Pod。Envoy Gateway、Istio、kgateway、GKE 网关等都已支持。

```yaml
apiVersion: inference.networking.k8s.io/v1
kind: InferencePool
metadata: { name: qwen38-pool }
spec:
  selector:
    matchLabels: { app: vllm-qwen38-27b }
  targetPorts: [{ number: 8000 }]
  endpointPickerRef:
    name: qwen38-epp
    port: { number: 9002 }
---
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata: { name: llm-route }
spec:
  parentRefs: [{ name: inference-gateway }]
  rules:
    - backendRefs:
        - { group: inference.networking.k8s.io, kind: InferencePool, name: qwen38-pool }
```

**llm-d**（Red Hat、Google、IBM 等发起，CNCF Sandbox 项目）：在 K8s 上做分布式推理的参考架构，组合了 vLLM、推理网关（EPP 的实现已移到 llm-d 仓库）、PD 分离、KV Cache 感知路由、分层 KV 卸载和面向 MoE 的宽专家并行。面试时可以这样概括它的定位：vLLM 解决单实例的推理效率，llm-d 和推理网关解决集群层面的路由与调度。

**AI 一致性认证（CNCF Certified Kubernetes AI Conformance）**：要求集群支持 DRA、gang 调度（Kueue / Volcano 等）、GPU 指标暴露、按推理指标自动扩缩容等能力，主流云厂商的托管 K8s 都已通过。

**面试题**

6. **DRA 和 Device Plugin 的本质区别？** Device Plugin 只能申请"N 个某类资源"，调度器看到的是一个整数，不知道设备属性；DRA 把设备属性（型号、显存、拓扑、可分区能力）发布为 `ResourceSlice`，调度器在调度时就能按条件匹配，还支持共享、按容量分配和优先级候选列表。对推理平台来说，最直接的好处是可以写出"至少 80GB 显存""同一 NVLink 域的 4 张卡"这样的需求，并且 MIG 切分可以按需动态完成。
7. **为什么大模型推理不能直接用 K8s Service 做负载均衡？** LLM 请求的成本差异极大（10 个 token 和 10 万 token），轮询会把长请求堆到同一个副本；Service 不知道各副本的 KV Cache 余量和前缀缓存内容，Agent 的多轮请求打到不同副本会反复重算前缀。推理网关按排队数、KV 使用率和前缀命中路由，能同时降低 TTFT 和成本。

---

## 38. 分布式推理 ★★

### 38.1 为什么要分布式

单卡放不下（72B BF16 需 144GB；DeepSeek-V3 671B FP8 约 700GB），或单卡算力/带宽不足以满足延迟要求。

### 38.2 张量并行（TP）

- 把每一层的权重矩阵切到多张卡上，每张卡计算一部分，再通过集合通信合并。
- Megatron 方式（每个 Transformer 层）：
  - **MLP**：第一个线性层按**列切**（每张卡得到一部分中间激活，GeLU/SiLU 可以在各卡独立计算），第二个线性层按**行切**（每张卡得到部分和），最后一次 **All-Reduce** 求和。
  - **Attention**：按注意力头切分（QKV 列切，每张卡负责若干个头），输出投影行切，一次 All-Reduce。
  - 所以每层前向有 **2 次 All-Reduce**，通信频繁且在关键路径上 → **TP 只适合在 NVLink 互联的单机内**（通常 TP ≤ 8）。
- 约束：注意力头数、KV 头数要能被 TP 整除（KV 头少于 TP 数时会复制 KV 头）。
- 效果：权重和 KV Cache 平分到各卡，单请求延迟降低。

### 38.3 流水线并行（PP）

- 按层切分：卡 1 负责第 1–20 层，卡 2 负责 21–40 层……只在相邻阶段之间点对点传递激活，通信量小 → **适合跨机**。
- 问题：**流水线气泡**——单个请求在各阶段串行执行，其他阶段空闲。通过 micro-batch 让多个请求在不同阶段同时执行来填充，气泡比例约 \( (p-1)/(m+p-1) \)（p 为阶段数，m 为 micro-batch 数）。
- 推理中 PP 主要提高吞吐，不降低单请求延迟（反而略增）。

### 38.4 数据并行（DP）、专家并行（EP）、序列/上下文并行

- **DP**：多个完整副本各自处理不同请求，最简单的扩容方式。
- **EP（MoE 模型）**：MoE 层有很多专家（DeepSeek-V3：每层 256 个路由专家 + 1 个共享专家，每个 token 选 Top-8），把专家分布到不同 GPU；每层需要两次 **All-to-All**：dispatch（把 token 发给其专家所在的卡）和 combine（结果发回）。
  - 挑战：负载不均衡（热门专家所在卡成为瓶颈 → 冗余专家/EPLB 动态复制热点专家）、All-to-All 通信开销（DeepEP 等高性能通信库、通信与计算重叠）。
  - 常见组合：Attention 部分用 DP（DP Attention，避免 MLA 的 KV 在 TP 下被复制），MoE 部分用 EP。
- **SP/CP（序列/上下文并行）**：把超长序列按长度切到多卡（Ring Attention），用于百万 token 级上下文的 prefill。

### 38.5 组合策略经验

- 先看能否单卡（量化后）放下 → 多副本 DP 最简单高效。
- 单机放得下：**TP = 单机卡数**（如 72B 用 TP=4 或 8）。
- 单机放不下：**机内 TP + 机间 PP**（如 2 机 × 8 卡：TP=8、PP=2），或 MoE 用 EP + DP Attention。
- PD 分离时 prefill 与 decode 集群可采用不同并行策略。

```bash
# 多机部署（vLLM + Ray）：在每台机器上启动 Ray
ray start --head --port=6379                 # 主节点
ray start --address=<head-ip>:6379           # 其他节点
# 在主节点启动服务：机内 TP=8，跨 2 机 PP=2
vllm serve deepseek-ai/DeepSeek-V3 --tensor-parallel-size 8 --pipeline-parallel-size 2 \
  --distributed-executor-backend ray
```

> 上面以 DeepSeek-V3 为例，因为它的结构参数（671B / 激活 37B、MLA、256 专家）最广为人知。2026 年同级别的部署对象是 DeepSeek V4.1、Kimi K3.1（2.8T 总参数 / 104B 激活）、GLM-5.3 等超大 MoE，生产方案通常不再是简单的 TP + PP，而是 **DP Attention + 宽 EP（跨机专家并行）+ PD 分离 + 分层 KV 缓存**，由 SGLang、vLLM（配合 llm-d）或 NVIDIA Dynamo 编排；Blackwell 机柜（GB200/GB300 NVL72，72 卡 NVLink 全互联）让一个 NVLink 域就能放下整个模型，EP 的 All-to-All 不必再跨 InfiniBand。

### 38.6 NCCL 通信

- NVIDIA 集合通信库：AllReduce、AllGather、ReduceScatter、Broadcast、Reduce、AllToAll、Send/Recv。
- 算法：**Ring**（带宽最优，每张卡通信量 \( 2(N-1)/N \times \) 数据量，与卡数基本无关；延迟随卡数线性增长）、**Tree**（延迟低，适合小消息和大规模）、NVLS（利用 NVSwitch 的硬件规约）。
- AllReduce = ReduceScatter + AllGather。
- 传输通道优先级：NVLink > PCIe P2P > 共享内存 > InfiniBand/RoCE（GPUDirect RDMA）> TCP Socket。
- 常用环境变量与排查：

```bash
export NCCL_DEBUG=INFO                 # 打印拓扑、选择的通道（看是否走了 NVLink / IB）
export NCCL_SOCKET_IFNAME=eth0         # 指定 bootstrap 网卡（多网卡机器常见问题）
export NCCL_IB_HCA=mlx5_0,mlx5_1       # 指定 IB 网卡
export NCCL_IB_DISABLE=1               # 没有 IB 时禁用（排查用）
export NCCL_P2P_DISABLE=1              # 某些 PCIe 机器 P2P 有问题时禁用（排查用）
# 性能测试
./build/all_reduce_perf -b 8 -e 4G -f 2 -g 8   # nccl-tests，看 busbw 是否接近理论带宽
```

**常见问题**：多机 hang 住（防火墙、网卡选错、各 rank 调用集合通信的顺序不一致）、带宽很低（走了 TCP 而不是 IB、PCIe 拓扑差、没开 GPUDirect RDMA）、NCCL timeout（某个 rank 崩溃或卡住）。

### 38.7 实战代码：张量并行原理验证（torchrun）

```python
# torchrun --nproc_per_node=2 tp_demo.py
import os

import torch
import torch.distributed as dist

def main():
    dist.init_process_group("nccl")
    rank, world = dist.get_rank(), dist.get_world_size()
    torch.cuda.set_device(int(os.environ["LOCAL_RANK"]))
    torch.manual_seed(0)

    hidden, inter = 1024, 4096
    x = torch.randn(8, hidden, device="cuda")
    w1 = torch.randn(hidden, inter, device="cuda") / hidden ** 0.5   # 列切
    w2 = torch.randn(inter, hidden, device="cuda") / inter ** 0.5    # 行切

    ref = torch.relu(x @ w1) @ w2                                    # 单卡结果

    shard = inter // world
    w1_local = w1[:, rank * shard:(rank + 1) * shard]               # 每卡持有 w1 的一部分列
    w2_local = w2[rank * shard:(rank + 1) * shard, :]               # 每卡持有 w2 的对应行
    partial = torch.relu(x @ w1_local) @ w2_local                    # 激活函数可在本地计算
    dist.all_reduce(partial, op=dist.ReduceOp.SUM)                   # 唯一一次通信

    if rank == 0:
        print("最大误差:", (partial - ref).abs().max().item())       # 应接近 0
    dist.destroy_process_group()

if __name__ == "__main__":
    main()
```

**面试题**

1. **TP 和 PP 的区别与选择？** TP 切矩阵、每层两次 All-Reduce、通信量大，降低延迟，适合机内 NVLink；PP 切层、点对点通信量小，适合跨机，主要提升吞吐，有气泡。
2. **为什么 MLP 第一层列切、第二层行切？** 列切后各卡得到中间激活的不同部分，非线性激活可以独立计算无需通信；再行切，各卡直接用本地激活计算部分和，只需一次 All-Reduce。如果第一层行切，在激活函数之前就要通信。
3. **在 8 张 4090（PCIe，无 NVLink）上跑 TP=8 效果如何？** 通信走 PCIe，带宽低（且消费级卡 P2P 受限），All-Reduce 成为瓶颈，扩展性差；更好的方式是量化后用 TP=2 或多副本 DP，或 PP。
4. **MoE 推理的主要挑战？** 显存大（全部专家都要加载）但每个 token 计算量小；All-to-All 通信；专家负载不均衡；批次中专家激活稀疏导致 GEMM 效率低。
5. **Ring All-Reduce 的通信量为什么与卡数基本无关？** 数据被分成 N 份，经过 N−1 步 ReduceScatter 和 N−1 步 AllGather，每张卡总共发送 \( 2(N-1)/N \) 倍数据量，N 很大时趋近 2 倍。

---

## 39. C++ / CUDA 基础 ★

### 39.1 CUDA 编程模型

- **层次**：Grid（一次 kernel 启动）→ Block（线程块，最多 1024 个线程，同一 block 内可共享内存和同步）→ Thread。
- **Warp**：32 个线程为一组，以 SIMT 方式执行同一条指令；同一 warp 中线程走不同分支（**warp divergence**）会被串行化。
- **SM**（Streaming Multiprocessor）：GPU 的计算单元（H100 SXM 有 132 个 SM），block 被调度到 SM 上执行。
- **内存层次**（从快到慢）：寄存器 → 共享内存/L1（每个 SM 片上，H100 每 SM 最多约 228KB 共享内存）→ L2（H100 50MB）→ HBM 显存（80GB，3.35TB/s）。

### 39.2 性能优化要点

1. **合并访存（Coalescing）**：同一 warp 的线程访问连续地址，一次事务完成；跨步访问会浪费带宽。
2. **共享内存分块（Tiling）**：把数据从 HBM 搬到共享内存后反复使用（矩阵乘法的核心优化）。
3. **避免 bank conflict**：共享内存分 32 个 bank，同一 warp 访问同一 bank 的不同地址会串行。
4. **占用率（Occupancy）**：每个 SM 上活跃 warp 数，受寄存器和共享内存用量限制；足够的 warp 可以隐藏访存延迟。
5. **使用 Tensor Core**：矩阵乘法用 WMMA/MMA 指令或 cuBLAS/CUTLASS，比 CUDA Core 快一个数量级。Hopper 引入 TMA（张量内存加速器，异步搬运）和 WGMMA。
6. **减少 kernel 启动开销**：每次启动约几微秒，decode 阶段一步有几百个小 kernel → **CUDA Graph** 把整串 kernel 录制后一次重放；**算子融合**减少 kernel 数量。
7. **Stream 与异步**：计算与数据拷贝、计算与通信重叠。

### 39.3 FlashAttention（必须能讲清楚）

- 标准注意力：\( S = QK^T \)（N×N）写入 HBM → softmax 读写 HBM → 乘 V。显存占用 O(N²)，**瓶颈是 HBM 读写，而不是计算**。
- FlashAttention：
  - **分块（Tiling）**：把 Q、K、V 切块加载到片上 SRAM，在 SRAM 中完成一块的 \( QK^T \)、softmax、乘 V。
  - **在线 softmax**：softmax 需要整行的最大值和求和，分块计算时维护**运行中的最大值 m 和归一化和 l**，每处理一个新块就对之前的结果做缩放修正，最终结果与标准 softmax 完全一致（精确算法，不是近似）。
  - **不存储 N×N 矩阵**，反向传播时重新计算 → 显存 O(N)，HBM 访问次数大幅减少，速度提升 2–4 倍。
- FlashAttention-2：优化并行划分（沿序列长度并行）和 warp 分工；FlashAttention-3：针对 Hopper 的异步（TMA、WGMMA、warp 专用化）与 FP8。
- **Flash-Decoding**：decode 时 Q 只有 1 个 token，按 batch 和头并行不够填满 GPU，于是沿 KV 序列长度切分并行计算再规约，提升长上下文 decode 速度。

### 39.4 读懂推理引擎源码：vLLM 代码地图

| 路径 | 内容 |
|---|---|
| `vllm/entrypoints/openai/` | OpenAI 兼容 API Server |
| `vllm/v1/engine/core.py` | EngineCore：调度 → 执行 → 输出的主循环 |
| `vllm/v1/core/sched/scheduler.py` | 调度器（token 预算、抢占、chunked prefill） |
| `vllm/v1/core/kv_cache_manager.py` | KV block 分配与前缀缓存 |
| `vllm/v1/worker/gpu_model_runner.py` | 准备输入张量、执行模型、CUDA Graph、采样 |
| `vllm/model_executor/models/` | 各模型实现（如 `llama.py`、`qwen2.py`） |
| `vllm/model_executor/layers/` | 线性层（TP 切分）、量化层、MoE、旋转位置编码 |
| `vllm/v1/attention/backends/` | 注意力后端（FlashAttention、FlashInfer、Triton） |
| `csrc/` | 自定义 CUDA kernel（PagedAttention、激活、LayerNorm、量化、MoE） |

**阅读路径建议**：从一个请求出发——API Server 收到请求 → 发送到 EngineCore → Scheduler 把它加入 waiting 队列 → 分配 KV block → ModelRunner 构造输入 → 模型前向 → 采样 → 输出回 API Server 做 detokenize → 流式返回。

**定位算子瓶颈的方法**：

```bash
# Nsight Systems：看时间线，找 GPU 空闲间隙（CPU 瓶颈）、kernel 耗时分布、NCCL 通信占比
nsys profile -o vllm_profile --trace=cuda,nvtx,osrt python bench.py
# Nsight Compute：分析单个 kernel 的访存吞吐、计算吞吐、占用率，判断是带宽瓶颈还是计算瓶颈
ncu --set full -k regex:attention -o attn_report python bench.py
```

```python
import torch
from torch.profiler import ProfilerActivity, profile

with profile(activities=[ProfilerActivity.CPU, ProfilerActivity.CUDA], record_shapes=True) as prof:
    model(inputs)
print(prof.key_averages().table(sort_by="cuda_time_total", row_limit=15))
prof.export_chrome_trace("trace.json")   # 用 chrome://tracing 或 Perfetto 查看
```

### 39.5 实战代码

**CUDA：向量加法 + 共享内存规约**

```cpp
// nvcc -O3 -o demo demo.cu
#include <cstdio>
#include <cuda_runtime.h>

__global__ void vec_add(const float* a, const float* b, float* c, int n) {
    int i = blockIdx.x * blockDim.x + threadIdx.x;   // 全局线程下标，相邻线程访问相邻地址（合并访存）
    if (i < n) c[i] = a[i] + b[i];
}

__inline__ __device__ float warp_reduce_sum(float v) {
    for (int offset = 16; offset > 0; offset >>= 1)
        v += __shfl_down_sync(0xffffffff, v, offset); // warp 内寄存器交换，不经过共享内存
    return v;
}

__global__ void reduce_sum(const float* in, float* out, int n) {
    __shared__ float warp_sums[32];
    float v = 0.f;
    for (int i = blockIdx.x * blockDim.x + threadIdx.x; i < n; i += gridDim.x * blockDim.x)
        v += in[i];                                   // grid-stride loop
    v = warp_reduce_sum(v);
    int lane = threadIdx.x % 32, warp = threadIdx.x / 32;
    if (lane == 0) warp_sums[warp] = v;
    __syncthreads();
    if (warp == 0) {
        v = (lane < blockDim.x / 32) ? warp_sums[lane] : 0.f;
        v = warp_reduce_sum(v);
        if (lane == 0) atomicAdd(out, v);
    }
}

int main() {
    const int n = 1 << 24;
    float *a, *b, *c, *sum;
    cudaMallocManaged(&a, n * sizeof(float));
    cudaMallocManaged(&b, n * sizeof(float));
    cudaMallocManaged(&c, n * sizeof(float));
    cudaMallocManaged(&sum, sizeof(float));
    for (int i = 0; i < n; ++i) { a[i] = 1.f; b[i] = 2.f; }
    *sum = 0.f;

    int threads = 256, blocks = (n + threads - 1) / threads;
    vec_add<<<blocks, threads>>>(a, b, c, n);
    reduce_sum<<<1024, threads>>>(c, sum, n);
    cudaDeviceSynchronize();
    printf("sum = %.0f (expect %d)\n", *sum, 3 * n);
    cudaFree(a); cudaFree(b); cudaFree(c); cudaFree(sum);
}
```

**Triton：融合的 Add + RMSNorm（推理中常见的融合算子）**

```python
import torch
import triton
import triton.language as tl

@triton.jit
def add_rmsnorm_kernel(x_ptr, res_ptr, w_ptr, out_ptr, n_cols, eps, BLOCK: tl.constexpr):
    row = tl.program_id(0)
    cols = tl.arange(0, BLOCK)
    mask = cols < n_cols
    x = tl.load(x_ptr + row * n_cols + cols, mask=mask, other=0.).to(tl.float32)
    r = tl.load(res_ptr + row * n_cols + cols, mask=mask, other=0.).to(tl.float32)
    h = x + r
    tl.store(res_ptr + row * n_cols + cols, h.to(res_ptr.dtype.element_ty), mask=mask)  # 更新残差
    rms = tl.sqrt(tl.sum(h * h, axis=0) / n_cols + eps)
    w = tl.load(w_ptr + cols, mask=mask, other=0.).to(tl.float32)
    tl.store(out_ptr + row * n_cols + cols, (h / rms * w).to(out_ptr.dtype.element_ty), mask=mask)

def add_rmsnorm(x: torch.Tensor, residual: torch.Tensor, weight: torch.Tensor, eps: float = 1e-6):
    out = torch.empty_like(x)
    rows, cols = x.shape
    add_rmsnorm_kernel[(rows,)](x, residual, weight, out, cols, eps, BLOCK=triton.next_power_of_2(cols))
    return out

x = torch.randn(4096, 4096, device="cuda", dtype=torch.float16)
res = torch.randn_like(x)
w = torch.ones(4096, device="cuda", dtype=torch.float16)
ref_h = (x + res).float()
ref = (ref_h * torch.rsqrt(ref_h.pow(2).mean(-1, keepdim=True) + 1e-6) * w.float()).half()
out = add_rmsnorm(x, res, w)
print("最大误差:", (out - ref).abs().max().item())
```

未融合时：加法读 2 次写 1 次，RMSNorm 再读 1 次写 1 次；融合后读 2 次写 2 次，且只启动 1 个 kernel——**访存密集型算子的融合收益来自减少 HBM 读写和 kernel 启动**。

### 39.6 C++ 必备

- RAII（资源获取即初始化，析构函数释放资源）、智能指针（`unique_ptr` 独占、`shared_ptr` 引用计数、`weak_ptr` 打破循环）、移动语义（`std::move`、右值引用，避免深拷贝）、模板、`const&` 传参、虚函数与多态（虚表）。
- Python 绑定：pybind11、PyTorch C++ 扩展（`torch.utils.cpp_extension.load_inline`）、`TORCH_LIBRARY` 注册自定义算子。

**面试题**

1. **为什么 decode 阶段要用 CUDA Graph？** decode 每步计算很少，几百个小 kernel 的 CPU 启动开销（每个几微秒）占比很高，GPU 等 CPU；CUDA Graph 预先录制整步的 kernel 序列，一次提交，显著降低开销。代价是输入形状要固定（按 batch size 分档捕获多个 graph）、占用额外显存。
2. **FlashAttention 为什么快？它减少了计算量吗？** 没有减少（反向传播甚至重计算了更多）；它通过分块和在线 softmax 避免了 N×N 中间矩阵的 HBM 读写，注意力是访存瓶颈，所以更快。
3. **怎么判断一个 kernel 是计算瓶颈还是访存瓶颈？** 计算算术强度并与硬件拐点比较（Roofline）；用 Nsight Compute 看 SM 吞吐与显存吞吐哪个接近峰值。
4. **warp divergence 是什么？** 同一 warp 内线程执行不同分支时，硬件依次执行每个分支并屏蔽不相关线程，导致吞吐下降。

---

## 40. 硬件架构 ★

### 40.1 主流 GPU 参数（近似值，用于估算）

| GPU | 显存 | 显存带宽 | BF16 稠密算力 | FP8 稠密算力 | 卡间互联 | 备注 |
|---|---|---|---|---|---|---|
| A100 SXM 80GB | 80GB HBM2e | 2.0 TB/s | 312 TFLOPS | 不支持 | NVLink 3：600 GB/s | 上一代主力 |
| H100 SXM | 80GB HBM3 | 3.35 TB/s | ~989 TFLOPS | ~1979 TFLOPS | NVLink 4：900 GB/s | 当前训练/推理主力 |
| H200 SXM | 141GB HBM3e | 4.8 TB/s | 同 H100 | 同 H100 | 900 GB/s | 显存和带宽升级，推理更划算 |
| B200 | 约 180–192GB HBM3e | ~8 TB/s | ~2.25 PFLOPS | ~4.5 PFLOPS（支持 FP4） | NVLink 5：1.8 TB/s | Blackwell；GB200 NVL72 整柜 72 卡一个 NVLink 域 |
| B300（Blackwell Ultra） | 288GB HBM3e | ~8 TB/s | 与 B200 相近 | 与 B200 相近，FP4 稠密算力约为 B200 的 1.5 倍 | NVLink 5：1.8 TB/s | 2026 年海外新建推理集群主力，GB300 NVL72 整柜 |
| RTX PRO 6000 Blackwell | 96GB GDDR7 | ~1.8 TB/s | — | 支持 FP8 / FP4 | PCIe | 工作站 / 边缘推理，单卡可跑 27B–32B 级模型 |
| H20 | 96GB HBM3 | 4.0 TB/s | ~148 TFLOPS | ~296 TFLOPS | 900 GB/s | 国内特供：**算力低、带宽高**；2026 年仍在售 |
| L20 | 48GB GDDR6 | 864 GB/s | ~120 TFLOPS | 支持 FP8 | PCIe | 国内常见的中小模型推理卡 |
| RTX 4090 | 24GB GDDR6X | 1.0 TB/s | ~165 TFLOPS | 支持 FP8 | PCIe（无 NVLink） | 开发/小模型 |
| AMD MI300X | 192GB HBM3 | 5.3 TB/s | ~1307 TFLOPS | ~2615 TFLOPS | Infinity Fabric | 大显存，ROCm 生态（后续 MI325X / MI355X 显存 256–288GB，支持 FP4） |
| 昇腾 910B | 64GB HBM2e | ~1.6 TB/s | ~300+ TFLOPS（FP16） | — | HCCS | 国产，CANN 生态，vLLM-Ascend |
| 昇腾 910C | 128GB HBM | ~3.2 TB/s | 约为 910B 的 2 倍 | — | HCCS | 双 Die 封装，国内大模型推理主力之一 |
| 昇腾 950PR / 950DT | 128GB / 144GB 自研 HBM | ~1.6 / ~4 TB/s | — | 约 1 PFLOPS（FP8），支持 FP4 / HiF8 | 新一代互联 | 950PR（2026-03）偏 prefill 与推荐场景，950DT（2026 Q4）偏 decode 与训练 |

> 硬件和出口政策变化快，表中数据是公开资料的近似值。国内的现状（2026-11）：H20 仍可采购；美国 2025-12 批准 H200 对华个案出口，交付量有限；B30A 等 Blackwell 特供版未获批准。NVIDIA 下一代 Rubin（HBM4）2026 年下半年开始交付。国内岗位越来越多要求有昇腾适配经验（CANN、vLLM-Ascend、MindIE、SGLang 的 NPU 后端）。

**面试金句**：**H20 的算力只有 H100 的约 15%，但带宽是 H100 的 1.2 倍、显存更大**——所以它在 decode（访存瓶颈）上表现不错、prefill（计算瓶颈）很弱，适合做 PD 分离中的 decode 节点、长输出场景；不适合长 prompt、高并发 prefill 重的场景。用 Roofline 分析，它的拐点约 148/4.0 ≈ 37，比 H100（≈ 295）低很多，意味着批不需要很大就会转为计算瓶颈。

### 40.2 GPU 内部结构

- SM 内有 CUDA Core（标量 FP32/INT32）、**Tensor Core**（矩阵乘加，支持 FP16/BF16/TF32/FP8/INT8，Blackwell 支持 FP4）、寄存器堆、共享内存/L1、warp 调度器。
- Hopper 的 **Transformer Engine**：在 FP8 和 FP16 之间按层动态选择精度并管理缩放因子。
- **HBM（高带宽内存）**：多层 DRAM 芯片通过硅通孔（TSV）堆叠，和 GPU 一起封装在硅中介层上（CoWoS），位宽极宽（每堆 1024 bit），带宽远高于 GDDR，但容量受限、成本高、产能紧张。

### 40.3 互联：NVLink / PCIe / RDMA

- **PCIe**：Gen4 x16 单向约 32 GB/s，Gen5 x16 单向约 64 GB/s。CPU↔GPU 数据拷贝、没有 NVLink 的卡间通信走这里。
- **NVLink + NVSwitch**：单机 8 卡全互联，H100 每卡 900 GB/s 总带宽（约为 PCIe Gen5 的 7 倍），**张量并行的基础**。GB200 NVL72 把 NVLink 域扩展到整个机柜 72 卡。
- **RDMA（远程直接内存访问）**：网卡直接读写远端内存，绕过操作系统内核和 CPU，零拷贝、低延迟。
  - **InfiniBand**：原生 RDMA 网络，NDR 400 Gb/s 每端口，延迟低，训练集群首选。
  - **RoCE v2**：在以太网上跑 RDMA，成本低，需要无损网络配置（PFC、ECN），国内云厂商常用。
  - **GPUDirect RDMA**：网卡直接读写 GPU 显存，不经过 CPU 内存中转。
  - 典型训练节点：8 GPU + 8 张 400G 网卡（每卡配一张，rail 优化拓扑）。

**面试题**

1. **为什么推理更看重显存带宽，训练更看重算力？** 推理 decode 是访存瓶颈（每步读取全部权重）；训练是大批量矩阵乘，计算密集。
2. **单机 8 卡 H100 跑 70B 模型推理，TP=8 一定比 TP=4 × 2 副本好吗？** 不一定。TP=8 单请求延迟更低，但通信开销占比上升、每卡计算效率下降；TP=4 × 2 副本总吞吐往往更高。按 SLO 选择：延迟优先选 TP=8，吞吐优先选 TP=4 × 2。
3. **RoCE 和 InfiniBand 的区别？** IB 是专用网络协议栈，原生无损、延迟更低、需要专用交换机；RoCE 基于以太网，成本低、可复用现有运维体系，但需要 PFC/ECN 配置无损网络，调优复杂。

---

## 41. 编译与图优化 ★

### 41.1 为什么需要编译

PyTorch eager 模式逐个执行算子：Python 开销、大量小 kernel 启动、每个算子的中间结果都要写回 HBM。编译器看到整个计算图后可以：**算子融合**、内存规划、选择最优 kernel、消除 Python 开销、生成 CUDA Graph。

### 41.2 PyTorch 2 编译栈（torch.compile）

```text
Python 代码 → TorchDynamo（捕获 FX 图）→ AOTAutograd（生成前向与反向图）→ TorchInductor（生成 Triton/C++ kernel）
```

- **TorchDynamo**：通过 CPython 的帧评估钩子（PEP 523）在字节码层面拦截函数执行，把 PyTorch 操作提取成 FX 图，并生成 **guards**（输入的形状、类型、某些值的检查条件），guards 不满足时重新编译。
- **Graph Break**：遇到无法追踪的代码（`print`、调用不支持的第三方库、依赖张量值的 Python 控制流、`.item()`、`.tolist()`）时，图在此处断开，前后分别编译，中间回到 eager 执行。图断裂越多，优化效果越差。
- **TorchInductor**：把 FX 图降低为循环级 IR，做融合和调度，GPU 上生成 **Triton** kernel，CPU 上生成 C++/OpenMP。
- 模式：`default`、`reduce-overhead`（使用 CUDA Graph，适合小 batch 推理）、`max-autotune`（对矩阵乘等做自动调优，编译慢）。
- 动态形状：`dynamic=True` 或 `torch._dynamo.mark_dynamic(x, 0)`，避免每种 batch size 都重新编译。
- vLLM 使用 torch.compile + 自定义融合 pass + 分段 CUDA Graph（注意力部分不进 graph）。

```python
import time

import torch

def gelu_mlp(x, w1, w2):
    h = x @ w1
    h = 0.5 * h * (1 + torch.tanh(0.79788456 * (h + 0.044715 * h ** 3)))   # 多个逐元素算子
    return h @ w2

x = torch.randn(64, 4096, device="cuda", dtype=torch.float16)
w1 = torch.randn(4096, 11008, device="cuda", dtype=torch.float16)
w2 = torch.randn(11008, 4096, device="cuda", dtype=torch.float16)

compiled = torch.compile(gelu_mlp, mode="max-autotune")

def bench(fn, n=100):
    for _ in range(10):
        fn(x, w1, w2)
    torch.cuda.synchronize()
    t = time.perf_counter()
    for _ in range(n):
        fn(x, w1, w2)
    torch.cuda.synchronize()
    return (time.perf_counter() - t) / n * 1000

print(f"eager {bench(gelu_mlp):.3f} ms, compiled {bench(compiled):.3f} ms")

# 排查图断裂与重编译
explanation = torch._dynamo.explain(gelu_mlp)(x, w1, w2)
print(explanation.graph_break_count, explanation.break_reasons)
# 运行时环境变量：TORCH_LOGS="graph_breaks,recompiles" python app.py
```

### 41.3 TVM、MLIR、其他编译器

- **TVM**（Apache）：端到端深度学习编译器。图级 IR（Relay → Relax）做图优化与融合；算子级 IR（TensorIR/TE）描述计算，**计算与调度分离**（同一计算可以有不同的分块、向量化、并行调度）；自动调优（AutoTVM → Ansor → MetaSchedule）搜索最优调度；目标后端覆盖 GPU、CPU、移动端、各种 NPU。MLC-LLM 基于 TVM 把 LLM 部署到手机、浏览器（WebGPU）。
- **MLIR**（LLVM 项目）：不是一个具体编译器，而是**构建编译器的基础设施**。核心概念是可扩展的 **Dialect（方言）**——高层的 `linalg`、`tensor`，中层的 `affine`、`scf`，底层的 `gpu`、`llvm`，通过**逐级下降（progressive lowering）**把高层计算转换为机器代码。Triton（Triton IR → TritonGPU IR → LLVM IR → PTX）、IREE、StableHLO/XLA、Mojo、众多国产 AI 芯片编译器都基于 MLIR。
- **XLA**：JAX/TensorFlow/TPU 的编译器；**TensorRT**：NVIDIA 推理优化器（层融合、精度校准、kernel 自动选择）。

### 41.4 算子融合类型

| 类型 | 示例 | 收益 |
|---|---|---|
| 逐元素融合 | bias + GeLU + dropout | 中间结果不写 HBM |
| 规约融合 | 残差 Add + RMSNorm/LayerNorm | 一次读写完成 |
| GEMM 尾部融合（epilogue） | MatMul + bias + 激活 / 反量化 | 矩阵乘结果在寄存器中直接处理 |
| 注意力融合 | FlashAttention（QKᵀ + softmax + ×V） | 避免 N×N 矩阵 |
| 量化融合 | 反量化融合进 GEMM（W4A16 kernel） | 不需要先还原整个权重 |
| 横向融合 | Q/K/V 三个投影合成一个 GEMM；gate 与 up 投影合并 | 更大的矩阵乘，更高效率 |

**面试题**

1. **torch.compile 的图断裂是什么，怎么减少？** 见上；用 `explain`/`TORCH_LOGS` 定位，把 `.item()` 和 Python 分支改为张量操作（`torch.where`），把不可追踪的代码移出被编译的函数。
2. **为什么算子融合能加速？** 大多数非矩阵乘算子是访存瓶颈，融合消除了中间结果的 HBM 往返，同时减少 kernel 启动次数。
3. **TVM 和 MLIR 是什么关系？** TVM 是完整的深度学习编译器（有自己的 IR 体系）；MLIR 是构建编译器的框架，很多新编译器基于它实现。它们解决的问题有交叉，定位不同。

---

## 42. 微调基础（LoRA / SFT / DPO / GRPO）★★

> Agent 后端岗位不要求你训练大模型，但常问："什么时候该微调？数据怎么来？效果怎么评？微调后怎么部署？"

### 42.1 什么时候微调

| 需求 | 首选方案 |
|---|---|
| 需要最新/私有知识、需要引用来源 | RAG |
| 固定输出格式、风格、话术 | 先 prompt + few-shot，不够再 SFT |
| 领域任务的准确率（分类、抽取、工具调用）上不去 | SFT（用业务数据） |
| 降本降延迟：用小模型达到大模型效果 | **蒸馏式 SFT**（用大模型生成高质量数据训练小模型） |
| 让模型更符合人类偏好（更有帮助、更安全） | DPO 等偏好对齐 |
| 提升可验证任务的推理能力（数学、代码、工具调用成功率） | RL（GRPO 等） |

**判断原则**：先把 prompt 和 RAG 做到位，用评测集证明"瓶颈确实在模型能力"再微调；微调要有持续的数据和评测能力支撑，否则模型会随基座升级而落后。

### 42.2 LoRA 与 QLoRA

- **LoRA**：冻结原权重 W，只训练低秩增量：\( W' = W + \frac{\alpha}{r} BA \)，其中 \( B \in \mathbb{R}^{d \times r} \)、\( A \in \mathbb{R}^{r \times k} \)，r 通常取 8–64。B 初始化为 0（训练开始时等价于原模型）。
  - 参数量：一个 4096×4096 的矩阵全量 1677 万参数；r=16 的 LoRA 只有 4096×16×2 ≈ 13 万，约 0.8%。
  - 目标模块：注意力的 q/k/v/o 投影，加上 MLP 的 gate/up/down 投影效果通常更好。
  - 优点：显存和存储小（一个适配器几十 MB）、可多适配器共享基座部署（第 36.3 节）、训练后可合并进原权重，推理零开销。
- **QLoRA**：基座模型用 4bit（NF4）量化加载 + 双重量化（对 scale 再量化）+ 分页优化器，在量化模型上训练 LoRA。单张 24GB 卡可以微调 7B–14B 模型。代价：训练更慢，量化带来少量精度损失。
- **全参微调 vs LoRA**：全参上限更高但需要大量显存（第 43.1 节，每参数约 16 字节），容易灾难性遗忘；LoRA 足以满足大部分格式、风格、领域任务。

### 42.3 SFT 数据工程 ★★★

- **格式**：多轮 `messages`（system/user/assistant/tool），必须使用与推理时**一致的 chat template**。
- **只对 assistant 部分计算 loss**（loss mask）：system 和 user 的 token 不参与损失计算，否则模型会学着"生成用户的话"。
- **质量远比数量重要**：几千条高质量、多样化数据往往优于几十万条噪声数据。
- 数据来源：
  1. 线上日志中用户满意的对话（脱敏、清洗）。
  2. 业务专家编写和修改。
  3. **大模型蒸馏**：用强模型生成回答，再人工或规则筛选。
  4. **Agent 轨迹的拒绝采样**：让 Agent 在评测环境中对每个任务跑 N 次，只保留成功且轨迹合规的样本作为训练数据。
- 清洗：去重（精确 + 近似去重如 MinHash）、过滤过短/过长/格式错误、去除与评测集重复的数据（防止数据泄漏导致评测虚高）。
- **防止灾难性遗忘**：混入一定比例的通用数据（如 10%–30%）；用较小学习率；评估通用能力是否下降。
- 工具调用 SFT：数据中包含 `assistant(tool_calls)` → `tool` → `assistant` 的完整链路，工具 schema 放在系统提示或 tools 字段中，与推理时格式完全一致。

### 42.4 偏好对齐与强化学习

- **RLHF（PPO）**：先训练奖励模型（RM），再用 PPO 优化策略模型；需要策略、参考、奖励、价值四个模型，复杂、昂贵、不稳定。
- **DPO**：直接用偏好对 `(prompt, chosen, rejected)` 训练，不需要奖励模型和在线采样：
  \[ \mathcal{L} = -\log \sigma\Big(\beta \big[\log \tfrac{\pi_\theta(y_w|x)}{\pi_{ref}(y_w|x)} - \log \tfrac{\pi_\theta(y_l|x)}{\pi_{ref}(y_l|x)}\big]\Big) \]
  直觉：相对参考模型，提高好回答的概率、降低差回答的概率；β 控制偏离参考模型的程度。偏好数据来源：人工标注、线上点赞/点踩、用强模型评审两个回答。
- **GRPO**（DeepSeek-Math / R1 使用）：对每个 prompt 采样一组（G 个）回答，用奖励函数打分，**优势 = (该回答奖励 − 组内平均) / 组内标准差**，不需要价值模型（critic），显存和工程复杂度比 PPO 低很多；加 KL 约束防止偏离参考模型太远。
  - 特别适合**可验证奖励（RLVR）**：数学答案是否正确、代码是否通过测试、工具调用 JSON 是否合法且执行成功、输出格式是否符合要求。
  - rollout 用 vLLM 生成（第 43.4 节），框架：TRL、verl、OpenRLHF。

### 42.5 训练超参与评估

- LoRA 学习率常用 1e-4 ~ 2e-4，全参 1e-5 ~ 2e-5；2–3 个 epoch；warmup + cosine 衰减；有效 batch size 通过梯度累积达到 64–128。
- 过拟合信号：训练 loss 持续下降而验证 loss 上升；输出变得模板化、重复。
- 评估：业务评测集（与训练集严格隔离）+ 通用能力回归（C-Eval、MMLU 等）+ 工具调用准确率 + 人工抽检。
- 工具：LLaMA-Factory、ms-swift（国内常用，支持模型多）、TRL（Hugging Face）、Unsloth（单卡快）、verl（RL）。

### 42.6 实战代码（TRL）

**LoRA SFT**

```python
# uv add trl peft datasets transformers accelerate
from datasets import load_dataset
from peft import LoraConfig
from trl import SFTConfig, SFTTrainer

# 每行：{"messages": [{"role": "system", ...}, {"role": "user", ...}, {"role": "assistant", ...}]}
dataset = load_dataset("json", data_files={"train": "sft_train.jsonl", "eval": "sft_eval.jsonl"})

peft_config = LoraConfig(
    r=16, lora_alpha=32, lora_dropout=0.05, task_type="CAUSAL_LM",
    target_modules=["q_proj", "k_proj", "v_proj", "o_proj", "gate_proj", "up_proj", "down_proj"],
)
args = SFTConfig(
    output_dir="out/qwen-sft-lora",
    num_train_epochs=2,
    per_device_train_batch_size=4,
    gradient_accumulation_steps=16,
    learning_rate=2e-4,
    lr_scheduler_type="cosine",
    warmup_ratio=0.03,
    bf16=True,
    max_length=4096,
    assistant_only_loss=True,      # 只对 assistant 回复计算 loss
    eval_strategy="steps", eval_steps=200, logging_steps=20, save_steps=200,
)
trainer = SFTTrainer(model="Qwen/Qwen3-8B", args=args, peft_config=peft_config,
                     train_dataset=dataset["train"], eval_dataset=dataset["eval"])
trainer.train()
trainer.save_model()   # 保存 LoRA 适配器，可用 vLLM --lora-modules 直接加载
```

**DPO 数据格式**

```json
{"prompt": [{"role": "user", "content": "退款多久到账？"}],
 "chosen": [{"role": "assistant", "content": "原路退回，一般 1–3 个工作日到账；信用卡以银行入账为准。"}],
 "rejected": [{"role": "assistant", "content": "很快就到账了，请耐心等待。"}]}
```

**GRPO：用可验证奖励训练工具调用格式**

```python
import json

from datasets import load_dataset
from trl import GRPOConfig, GRPOTrainer

def format_reward(completions, **kwargs) -> list[float]:
    """输出必须是合法 JSON，且包含 name 和 arguments 字段"""
    rewards = []
    for c in completions:
        try:
            obj = json.loads(c.strip())
            rewards.append(1.0 if {"name", "arguments"} <= obj.keys() else 0.3)
        except json.JSONDecodeError:
            rewards.append(0.0)
    return rewards

def correctness_reward(completions, expected_tool, **kwargs) -> list[float]:
    """expected_tool 来自数据集同名列，会自动作为关键字参数传入"""
    out = []
    for c, exp in zip(completions, expected_tool):
        try:
            out.append(1.0 if json.loads(c.strip()).get("name") == exp else 0.0)
        except json.JSONDecodeError:
            out.append(0.0)
    return out

dataset = load_dataset("json", data_files="tool_prompts.jsonl", split="train")  # 列：prompt, expected_tool
trainer = GRPOTrainer(
    model="Qwen/Qwen3-1.7B",
    reward_funcs=[format_reward, correctness_reward],
    args=GRPOConfig(output_dir="out/grpo", num_generations=8, max_completion_length=256,
                    learning_rate=1e-6, per_device_train_batch_size=8, bf16=True),
    train_dataset=dataset,
)
trainer.train()
```

**面试题**

1. **RAG 和微调怎么选？能一起用吗？** 知识类用 RAG，能力/格式类用微调；可以一起用：微调让模型更会"使用检索结果"（如学会引用、学会拒答），RAG 提供知识。
2. **LoRA 的 r 和 alpha 怎么选？** r 越大表达能力越强、参数越多，常用 8–64；alpha 一般取 r 的 1–2 倍，实际缩放系数是 alpha/r。任务越复杂、数据越多，r 可以越大。
3. **为什么 SFT 只对 assistant 部分算 loss？** 训练目标是学会"怎么回答"，用户输入不是模型要生成的内容；对它算 loss 浪费学习能力，还可能让模型学会模仿用户说话。
4. **SFT 后模型通用能力下降了怎么办？** 混入通用数据、降低学习率和 epoch、用 LoRA 而不是全参、减小 r、评估通用基准，必要时只在特定任务路由时使用微调模型。
5. **DPO 和 GRPO 的区别？** DPO 离线使用固定的偏好对，不需要奖励模型，简单稳定；GRPO 在线采样一组回答，用奖励函数（可以是规则）计算组内相对优势，适合有可验证结果的任务，能持续探索提升。
6. **怎么用微调降低 Agent 成本？** 用大模型跑出成功轨迹（拒绝采样）作为数据，SFT 一个 7B 小模型专门处理高频意图，用评测集确认效果接近后，通过路由把这部分流量切到小模型。

---

## 43. 训推一体化 ★

### 43.1 训练显存估算

混合精度 + Adam，每个参数约 **16 字节**：FP16/BF16 参数 2 + 梯度 2 + FP32 主参数 4 + 一阶动量 4 + 二阶动量 4。另加激活值（与 batch、序列长度、层数相关）。

例：7B 模型全参数训练 ≈ 7 × 16 = 112GB（不含激活），单张 80GB 卡放不下 → 需要 ZeRO/FSDP 切分。

### 43.2 数据并行与 ZeRO

- **DDP**：每张卡完整复制模型，各自算梯度后 All-Reduce 同步。显存没有节省。
- **ZeRO（DeepSpeed）**：消除数据并行中的冗余存储。
  - **Stage 1**：切分优化器状态（每参数 12 字节部分）。
  - **Stage 2**：再切分梯度。
  - **Stage 3**：再切分参数本身，前向/反向时按需 All-Gather 参数，用完即释放。每卡约 16Ψ/N（Ψ 为参数量，N 为卡数）。通信量约为 DDP 的 1.5 倍。
  - **ZeRO-Offload / Infinity**：把优化器状态、参数卸载到 CPU 内存或 NVMe。
- **FSDP / FSDP2**：PyTorch 原生的 ZeRO-3 等价实现。

```json
{
  "train_micro_batch_size_per_gpu": 2,
  "gradient_accumulation_steps": 8,
  "bf16": { "enabled": true },
  "zero_optimization": {
    "stage": 3,
    "overlap_comm": true,
    "contiguous_gradients": true,
    "stage3_gather_16bit_weights_on_model_save": true,
    "offload_optimizer": { "device": "none" }
  },
  "gradient_clipping": 1.0
}
```

### 43.3 Megatron-LM 与 3D 并行

- **TP**（机内）+ **PP**（机间，1F1B 调度、交错式 virtual pipeline 减少气泡）+ **DP**（最外层，可叠加 ZeRO-1 切分优化器）= **3D 并行**。
- **SP（序列并行）**：与 TP 配合，把 LayerNorm、Dropout 等在 TP 中被重复计算的部分沿序列维度切分，减少激活显存。
- **CP（上下文并行）**：长序列训练沿序列切分注意力计算。
- **EP**：MoE 专家并行。
- **激活重计算（Activation Checkpointing）**：只保存部分层的激活，反向时重算，用约 30% 的额外计算换大量显存。
- 经验排布：TP ≤ 单机卡数；PP 跨机；剩余为 DP；先保证放得下，再最大化 MFU。

### 43.4 训推一体：RL 后训练中的推理

- RLHF/GRPO 等强化学习后训练流程：**rollout（用当前策略模型生成大量回答，本质是推理）→ 奖励计算 → 训练更新 → 把新权重同步到推理引擎 → 下一轮**。rollout 往往占总时间的 50%–80%，所以必须用 vLLM/SGLang 这样的高性能推理引擎。
- 两种部署方式：
  - **共置（Colocated）**：训练和推理共享同一组 GPU，交替使用（推理引擎 sleep 释放显存 → 训练 → 同步权重 → 推理引擎 wake up）。利用率高，需要高效的显存切换和权重重分片（训练用 FSDP/Megatron 切分，推理用 TP 切分）。
  - **分离（Disaggregated）**：训练集群与推理集群分开，权重通过 NCCL/RDMA 广播同步，可做异步 RL（推理使用稍旧的权重）。
- 框架：**verl**（字节，HybridFlow）、OpenRLHF（Ray + vLLM）、slime（基于 SGLang + Megatron）、AReaL（异步 RL）。
- 资源层面的训推一体：同一 GPU 池中**白天推理高峰、夜间训练**（潮汐调度）；推理弹性缩容释放的卡给训练和离线任务；统一的调度平台（Volcano/Kueue + 优先级抢占）。

### 43.5 异构算力调度

- 集群中同时有 H100、H20、L20、4090、昇腾等不同硬件：
  - 按负载特征匹配硬件：prefill/训练放算力强的卡，decode 放带宽高、显存大的卡（H20），小模型/embedding 放 L20 或 MIG 切片。
  - 异构 PD 分离：prefill 用 H100，decode 用 H20。
  - 调度层抽象：Kueue 的 ResourceFlavor 描述不同卡型，配额按卡型分配并允许借用；在作业中声明可接受的卡型列表。
  - 软件栈适配：同一服务在不同硬件上用不同镜像与配置（CUDA / ROCm / CANN，vLLM 的硬件插件机制）。
  - 成本归一：按"等效算力"或"单位 token 成本"统一计价。

**面试题**

1. **ZeRO-3 和 TP 都切分了参数，区别是什么？** ZeRO-3 是数据并行的变体，计算时把参数 All-Gather 回完整的层再计算（切分的是存储）；TP 是计算本身被切分，每张卡只计算矩阵的一部分。ZeRO-3 通信量与参数量相关，TP 通信量与激活相关。
2. **70B 模型全参训练，大概需要多少卡？** 参数、梯度、优化器约 70 × 16 = 1120GB，加激活，至少需要 16–32 张 80GB 卡（ZeRO-3/3D 并行 + 激活重计算），具体取决于序列长度和 batch。
3. **RL 训练中为什么要用 vLLM 做 rollout？** 生成是自回归的，用训练框架的 `generate` 非常慢；vLLM 的连续批处理和 PagedAttention 能把 rollout 吞吐提升一个数量级。难点是权重频繁同步和训练/推理并行策略不同导致的重分片。

---

## 44. FinOps 成本治理 ★★

### 44.1 核心指标

| 指标 | 含义 |
|---|---|
| 单位 token 成本 | 每百万 token 的成本（区分输入/输出/缓存命中） |
| 单 GPU 吞吐 | 每卡每秒 token 数（在满足 SLO 的前提下） |
| GPU 分配率 vs 利用率 | 分配出去的卡占比 vs 实际 SM 活跃度（分配了不用 = 浪费） |
| MFU / MBU | 模型算力利用率（实际 FLOPs / 峰值 FLOPs）/ 带宽利用率 |
| 缓存命中率 | 前缀缓存、语义缓存、答案缓存 |
| 单请求/单会话/单用户成本 | 业务维度成本，用于定价和发现异常 |
| 预算执行率 | 各租户/项目实际费用 vs 预算 |

### 44.2 成本计算示例

**自建推理成本**：假设一张 H100 租金约 2.5 美元/小时，部署 8B 模型，在满足 SLO 时输出吞吐 2500 token/s：

- 每小时输出 2500 × 3600 = 900 万 token
- 每百万输出 token 成本 = 2.5 / 9 ≈ 0.28 美元
- 若平均利用率只有 30%（夜间空闲），实际成本 ≈ 0.28 / 0.3 ≈ 0.93 美元 → **利用率是自建成本的关键**

**自建 vs API 的盈亏平衡**：日均 token 量 × API 单价 与 GPU 固定成本 + 运维成本比较；流量小且波动大用 API，流量大且稳定、有数据合规要求用自建；可以混合（基础流量自建、峰值溢出到 API）。

### 44.3 降本手段（按投入产出比排序）

1. **模型路由**：简单请求用小模型（第 26 节）。能省多少按流量构成压测，不要写成固定的 40%–70%。
2. **缓存**：前缀缓存靠稳定前缀，语义缓存和答案缓存要防误命中。厂商对缓存 token 的标价以合同为准，不背一个固定折扣。语义缓存不报“固定省下三到七成”。
3. **控制 token 用量**：精简系统提示、限制 RAG 块数和长度、压缩对话历史、限制 `max_tokens`、要求简洁输出、避免 Agent 无效循环（最大步数）。
4. **量化**：FP8/INT4 用更少的卡跑同样的模型。
5. **批处理**：离线任务走 Batch API（通常半价）或在低峰期集中跑。
6. **弹性伸缩**：按排队数扩缩容；长尾模型缩容到 0（接受冷启动）或合并到多 LoRA 服务。
7. **资源池化**：各团队的卡统一入池，按队列和配额共享，避免"各自囤卡、各自闲置"；小模型用 MIG/HAMi 切分。
8. **潮汐调度**：白天在线推理、夜间训练/离线；在线缩容释放的资源给离线。
9. **硬件选型**：decode 重的业务用 H20 等高带宽卡；小模型用 L20；离线任务用 spot/抢占式实例。
10. **成本可见与问责**：showback/chargeback，按租户出账单，预算告警与超额自动降级。

### 44.4 Token 成本看板设计

```text
数据链路：模型网关（每次调用一条明细）→ Kafka → ClickHouse → Grafana / BI
明细字段：时间、request_id、trace_id、租户、项目、应用、用户、模型、部署、输入 token、缓存命中 token、输出 token、单价、费用、延迟、状态码、是否降级
看板：今日/本月费用及趋势、按租户/项目/模型拆分、Top 消耗用户与会话、单位请求成本、缓存命中率、错误请求浪费的费用、预算执行率
告警：日费用环比突增（如超过 7 日均值 2 倍）、单会话 token 异常（Agent 死循环）、单用户调用频率异常（盗刷）
```

```sql
CREATE TABLE llm_usage (
    ts DateTime64(3),
    request_id String,
    tenant LowCardinality(String),
    project LowCardinality(String),
    model LowCardinality(String),
    prompt_tokens UInt32,
    cached_tokens UInt32,
    completion_tokens UInt32,
    cost Decimal(18, 6),
    latency_ms UInt32,
    status LowCardinality(String)
) ENGINE = ReplacingMergeTree
PARTITION BY toYYYYMM(ts)
ORDER BY (tenant, model, ts, request_id);

-- 按租户和模型统计本月费用与缓存命中率
SELECT tenant, model,
       sum(cost) AS cost,
       sum(prompt_tokens + completion_tokens) AS tokens,
       sum(cached_tokens) / sum(prompt_tokens) AS cache_hit_ratio,
       sum(cost) / count() AS cost_per_request
FROM llm_usage
WHERE ts >= toStartOfMonth(now())
GROUP BY tenant, model
ORDER BY cost DESC;
```

**面试题**

1. **老板说大模型账单太高，你怎么分析和优化？** 先看数据（看板）：按业务、模型、调用方拆解，找出 Top 消耗；分析每请求 token 构成（系统提示、RAG 上下文、历史、输出各占多少）；再按上面的手段逐个评估收益和对效果的影响，用评测集守住质量；最后建立预算和告警机制防止反弹。
2. **GPU 显示 100% 分配但业务说资源不够，同时财务说利用率低，怎么回事？** 分配率高但实际利用率低：卡被占着但空闲（开发机长期不释放、在线服务按峰值配置、小模型独占整卡）。对策：度量实际利用率、闲置回收策略、弹性伸缩、共享/切分、队列化。
3. **如何评估一个降本方案是否可行？** 同时看三个维度：成本下降幅度、效果变化（评测集 + 线上指标）、延迟/稳定性变化；灰度上线，A/B 对比。
