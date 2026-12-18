# 06 · 权重加载、量化与 LoRA

> 源码快照：`C:\xProject\vllm`，git `bbeefbde4d0914d96e92674cce4458e0bcce4b22`（2026-12-18）。行号只对这一个 commit 有效。
> 相关篇目：[`04-模型执行与注意力后端.md`](04-模型执行与注意力后端.md)（`nn.Module` 构造、KV cache 绑定）、[`05-并行与分布式执行.md`](05-并行与分布式执行.md)（`weight_loader` 里的 TP 切片、EP 专家过滤）、[`03-KV缓存与前缀复用.md`](03-KV缓存与前缀复用.md)（显存 profiling 的结果怎么变成 KV 块数）、[`10-性能基准与调优.md`](10-性能基准与调优.md)（`--load-format` 与 `--quantization` 旋钮）。

---

## 结论（先看这三条）

1. **权重加载是「建空壳 → 流式灌 → 后处理」三步，磁盘格式只是第一步的一个分支。** `BaseModelLoader.load_model`（`vllm/model_executor/model_loader/base_loader.py:131`）在 `set_default_torch_dtype(model_config.dtype)` + `target_device` 两个上下文里先 `create_model`（模型此时全是空 Parameter），再 `load_weights`（一个 `(name, tensor)` 迭代器），最后 `process_weights_after_loading`（量化重排、KV scale 归位、词表重新 tie）。16 种 `load_format` 决定的是**迭代器从哪来**，模型侧完全一样。
2. **量化不是"选一个 kernel"，是一个 `QuantizationConfig` 决定每个层用哪个 `QuantizeMethodBase`。** 注册表在 `vllm/model_executor/layers/quantization/__init__.py:163`（30+ 方法）；解析在 `ModelConfig._verify_quantization`（`vllm/config/model.py:1494`），会按**优先级顺序**调各家的 `override_quantization_method` 探测 checkpoint 格式（`:1552-1573`），用户显式指定的与 checkpoint 不符会直接报错（`:1580-1585`）。在线量化（`--quantization fp8_per_tensor` 之类）不是替代而是**叠加**在 checkpoint 方法之上（`resolve_quant_method`，`vllm/model_executor/layers/quantization/base_config.py:317`）。
3. **LoRA 的多适配器并发靠"槽位 + 每 token 索引"实现。** `LoRAModelManager`（`vllm/lora/model_manager.py:76`）按 `max_loras` 分配 GPU 槽位，`lora_index_to_id`（`:121`）是槽位到 adapter id 的映射；每个 step `convert_mapping`（`vllm/lora/punica_wrapper/utils.py:52`）把每 token 的 adapter id 翻译成槽位索引，punica kernel 按索引在 `lora_a_stacked[slot]` 里取权重。CPU 侧另有一个 `max_cpu_loras` 的 LRU 缓存。

---

## 索引表

| 问题 | 一句话答案 | 落点 |
| --- | --- | --- |
| 权重从哪来？ | `load_format`（16 种）决定迭代器；默认从 HF Hub 下载或本地目录读 safetensors | 「权重从哪来」 |
| 怎么下载与校验？ | `download_weights_from_hf` 先列文件、把 `allow_patterns` 收窄成 index 里的具体文件名，再用文件锁串行 `snapshot_download` | 「下载与校验」 |
| 名字对不上怎么办？ | `AutoWeightsLoader` 按 `.` 逐级下钻，子模块有自己的 `load_weights` 就交给它；找不到模块/参数直接 `ValueError` | 「从迭代器到 Parameter」 |
| dtype 怎么定？ | `--dtype auto` 时按 checkpoint 的 `torch_dtype`，降级到平台支持的第一个；fp32 会被降级；fp16↔bf16 转换只 warn | 「dtype」 |
| 显存怎么估？ | `request_memory`（预算上限）+ `determine_available_memory`（跑一次 dummy forward 量峰值）+ `profile_cudagraph_memory` | 「显存估算」 |
| 量化方法怎么注册？ | `register_quantization_config` 装饰器 + `QUANTIZATION_METHODS` 列表 | 「量化」 |
| 量化怎么选？ | checkpoint 的 `quantization_config.quant_method` + 优先级 override 探测 + 平台 `verify_quantization` | 「量化」 |
| LoRA 怎么加载？ | `WorkerLoRAManager._load_adapter` 读 `adapter_config.json` + `adapter_model.safetensors`，校验后 `activate_adapter` 拷进 GPU 槽位 | 「LoRA」 |
| LoRA 怎么切换？ | 换槽位：`remove_adapter` + `add_adapter` + `activate_adapter`；`set_lora` 拷权重、`reset_lora` 清零 | 「LoRA」 |
| 多个 LoRA 怎么并发？ | 一个 batch 里每个 token 有一个槽位索引，kernel 按索引取；`max_loras` 个槽位、`max_cpu_loras` 个 CPU 缓存 | 「多 LoRA 并发」 |
| 加载失败怎么办？ | 严格模式下 `track_weights_loading` 列出未初始化的参数并 `ValueError`；失败时仍会打后端日志 | 「失败与不匹配」 |
| 版本不匹配怎么办？ | 量化方法被删 → `DEPRECATED_QUANTIZATION_METHODS` 报错（可用 `--allow-deprecated-quantization` 绕过）；LoRA 用了不支持的 PEFT 特性 → `PEFTHelper.validate_legal` 报错 | 「失败与不匹配」 |

---

## 定位

这一篇讲「模型的字节从磁盘到显存」的整条路，以及两条挂在模型上的旁路：量化（改权重格式）和 LoRA（加旁路权重）。分四块：

- **加载**：`load_format` 家族、下载与校验、`AutoWeightsLoader` 的名字解析、`weight_loader` 的切片。
- **dtype 与显存**：dtype 怎么解析、显存预算怎么算（这一节和 [03](03-KV缓存与前缀复用.md) 的 KV 容量规划衔接）。
- **量化**：注册表、解析顺序、在线量化叠加、层怎么拿到 method。
- **LoRA**：adapter 文件格式、校验、槽位管理、per-token 路由、CUDA graph 与 LoRA 的耦合。

不覆盖：各量化方法的 kernel 实现（`quantization/` 下几十个文件）、`vllm/lora/ops/triton_ops/` 的 kernel、权重热更新（RL）的完整协议。

---

## 文件地图

```
vllm/config/
├── load.py:26             class LoadConfig（load_format / safetensors_load_strategy / …）
├── model.py:1494          _verify_quantization
├── model.py:2718          _is_valid_dtype / :2735 _resolve_auto_dtype / :2779 _get_and_verify_dtype
└── quantization.py:296    _ONLINE_SHORTHANDS / :359 resolve_quantization_config
                           :404 merge_quantization_config / :461 user_activation_override

vllm/model_executor/model_loader/
├── __init__.py:44         LoadFormats（16 种） / :62 _LOAD_FORMAT_TO_MODEL_LOADER
├── __init__.py:82         register_model_loader / :144 get_model_loader
├── base_loader.py:34      class BaseModelLoader / :105 create_model / :131 load_model
├── base_loader.py:199     bind_model_loader（loader 记在模型上，sleep/wake 用）
├── utils.py:80            initialize_model
├── utils.py:215           process_weights_after_loading
├── utils.py:447           configure_quant_config
├── default_loader.py:59   class DefaultModelLoader
├── default_loader.py:154  _prepare_weights（决定 allow_patterns / index / 下载）
├── default_loader.py:302  _get_weights_iterator
├── default_loader.py:418  get_all_weights（primary + secondary_weights）
├── default_loader.py:565  load_weights / :600 track_weights_loading
├── default_loader.py:468  _init_ep_weight_filter
├── weight_utils.py:172    get_quant_config（从 checkpoint 解析量化配置）
├── weight_utils.py:408    download_weights_from_hf
├── weight_utils.py:588    filter_duplicate_safetensors_files
├── weight_utils.py:1108   safetensors_weights_iterator
├── weight_utils.py:1565   finalize_model_weights / :1604 default_weight_loader
├── weight_utils.py:1826   maybe_remap_kv_scale_name
├── ep_weight_filter.py:37 compute_local_expert_ids / :104 should_skip_weight
├── dummy_loader.py:21     DummyModelLoader
├── weight_tying.py:76     maybe_retie_word_embeddings
├── weight_checksum.py:46  compute_tensor_digests / :140 zero_weights
├── checkpoint_weight_patch.py:250  load_checkpoint_weight_patches
└── reload/（inplace.py:43 reload_weights / direct.py:1 direct reload）

vllm/model_executor/models/utils.py:229   class AutoWeightsLoader
vllm/model_executor/models/utils.py:387   _load_module / :310 _load_param / :460 load_weights

vllm/model_executor/layers/quantization/
├── __init__.py:15         QuantizationMethods（Literal，30+ 名字）
├── __init__.py:65         register_quantization_config
├── __init__.py:116        get_quantization_config（method → config 类）
├── base_config.py:26      class QuantizeMethodBase
├── base_config.py:121     class QuantizationConfig
├── base_config.py:317     resolve_quant_method（checkpoint 方法 + 在线叠加）
└── kv_cache.py            BaseKVCacheMethod

vllm/lora/
├── request.py             LoRARequest / _TensorLoRARequest
├── peft_helper.py:21      class PEFTHelper / :198 validate_legal
├── lora_model.py:39       class LoRAModel / :242 from_local_checkpoint
├── lora_weights.py        LoRALayerWeights / LoRAFullModuleWeights
├── model_manager.py:76    class LoRAModelManager
├── model_manager.py:355   activate_adapter / :414 _deactivate_adapter
├── model_manager.py:433   _set_adapter_mapping
├── model_manager.py:476   _create_lora_modules
├── worker_manager.py:27   class WorkerLoRAManager / :106 _load_adapter
├── worker_manager.py:277  LRUCacheWorkerLoRAManager
├── utils.py:351           get_adapter_absolute_path
├── utils.py:60            get_captured_lora_counts
├── layers/base_linear.py:110  create_lora_weights / :163 reset_lora / :168 set_lora
├── layers/base_linear.py:226  _apply_lora_to_output / :251 _apply_async_impl
├── punica_wrapper/utils.py:52   convert_mapping（adapter id → 槽位索引）
└── punica_wrapper/punica_gpu.py:81  update_metadata

vllm/config/lora.py:35     class LoRAConfig
vllm/v1/worker/lora_model_runner_mixin.py:25  load_lora_model / :42 _set_active_loras
vllm/v1/worker/gpu/lora_utils.py:19  get_lora_capture_cases
vllm/v1/worker/utils.py:68         class LoraState
vllm/v1/worker/gpu_worker.py:695   load_model（release_weight_page_cache 的 barrier）
vllm/v1/worker/gpu_worker.py:821   determine_available_memory
```

---

## 1. 权重从哪来

### 1.1 `load_format`：16 种，但只有 6 个 loader 类

`vllm/model_executor/model_loader/__init__.py:44`：

```python
LoadFormats = Literal["auto", "hf", "dummy", "fastsafetensors", "instanttensor",
    "ipc_cache", "mistral", "model_share", "modelexpress", "npcache", "pt",
    "runai_streamer", "runai_streamer_sharded", "safetensors", "sharded_state", "tensorizer"]
```

映射表在 `:62`：

| load_format | loader 类 |
| --- | --- |
| `auto` / `hf` / `fastsafetensors` / `instanttensor` / `mistral` / `npcache` / `pt` / `safetensors` | `DefaultModelLoader` |
| `dummy` | `DummyModelLoader` |
| `ipc_cache` | `IpcWeightCacheLoader` |
| `model_share` | `ModelShareLoader` |
| `modelexpress` | `ModelExpressModelLoader` |
| `runai_streamer` | `RunaiModelStreamerLoader` |
| `runai_streamer_sharded` / `sharded_state` | `ShardedStateLoader` |
| `tensorizer` | `TensorizerLoader` |

`register_model_loader`（`:82`）允许插件注册新的 format。`get_model_loader`（`:144`）就是查表 + 实例化。

### 1.2 `DefaultModelLoader`：先决定「读哪些文件」

`_prepare_weights`（`default_loader.py:154`）的顺序：

1. `maybe_download_from_modelscope`（`weight_utils.py:136`）—— 设了 `VLLM_USE_MODELSCOPE` 就优先 ModelScope；
2. `load_format == "auto"` 时，看 repo 里有没有 `consolidated*.safetensors`，有就是 `"mistral"` 否则 `"hf"`（`:177-189`）；
3. 按 format 决定 `allow_patterns`（`:192-210`）：`hf` → `["*.safetensors", "*.bin"]`；`safetensors`/`fastsafetensors`/`instanttensor` → `["*.safetensors"]`；`mistral` → `["consolidated*.safetensors"]` + index 名换成 `consolidated.safetensors.index.json`；`pt` → `["*.pt"]`；`npcache` → `["*.bin"]`；
4. **不 fall back 到 `.pt` 的显式 safetensors 格式**（`:214-215`，注释：否则 `.pt` 会被当 safetensors 打开）；
5. 非本地就 `download_weights_from_hf`（`:221`）；
6. glob 找文件；找不到且 pattern 是 `*.safetensors` 就去读 index（`:243-263`）；
7. safetensors 走 `filter_duplicate_safetensors_files`（`:289`，避免 sharded 和 consolidated 同时被用）；非 safetensors 走 `filter_files_not_needed_for_inference`（`:293`）；
8. 一个都没有 → `RuntimeError(f"Cannot find any model weights with ...")`（`:295-298`）。

`_get_weights_iterator`（`:302`）再按 format 选具体的迭代器：

| 情况 | 迭代器 |
| --- | --- |
| `npcache` | `np_cache_weights_iterator`（`:343`） |
| `fastsafetensors` | `fastsafetensors_weights_iterator`（`:352`） |
| `instanttensor` | `instanttensor_weights_iterator`（`:359`） |
| safetensors + `enable_multithread_load` | `multi_thread_safetensors_weights_iterator`（`:370`） |
| safetensors 默认 | `safetensors_weights_iterator`（`:381`） |
| `.bin`/`.pt` | `pt_weights_iterator` / `multi_thread_pt_weights_iterator`（`:398`、`:407`） |

`get_all_weights`（`:418`）先跑 primary source，再跑模型声明的 `secondary_weights`（`:433-438`）——多模态模型用这个挂第二个 checkpoint。

### 1.3 下载与校验

`download_weights_from_hf`（`weight_utils.py:408`）有个优化：先 `fs.ls` 列文件，如果 `allow_patterns` 里有 `*.safetensors` 且 repo 里有 `model.safetensors.index.json`，就把 `allow_patterns` 收窄成 **index 的 `weight_map` 里那些具体文件名**（`:452-468`），避免下到 `original/` 之类用不到的目录。失败就退回逐个 pattern 试（`:475-482`）。

下载本身在 `get_lock(model_name_or_path, cache_dir)` 里串行（`:487`），注释说"防止多进程同时下同一份权重"。`HF_HUB_OFFLINE` 打开时 `local_files_only=True`。

`safetensors_weights_iterator`（`:1108`）还有一套 I/O 策略：

- 探测文件系统类型（`_get_fs_type`，`:944`）和网络 FS（NFS / Lustre / WekaFS）；
- checkpoint 总大小 ≤ 可用 RAM 的 90% 时，网络 FS 上**自动开 prefetch**（`:1148-1149`），本地 FS 上不开并说明原因（`:1160-1166`）；
- `shuffle_safetensors_files=True` 时按 rank 打乱文件顺序，减少多 rank 抢同一文件（`:1194-1195`，配置说明在 `vllm/config/load.py:127`）。

`LoadConfig.release_weight_page_cache`（`vllm/config/load.py:108`）打开时，`Worker.load_model` 会在**所有 rank 都加载完**之后才 `release_checkpoint_page_cache()`（`vllm/v1/worker/gpu_worker.py:714-722`，前面有一次 `get_world_group().barrier()`）——注释说"要等 drafter（可能读同一批文件）也加载完，也要等每个 rank"。

### 1.4 备用 loader 一览

| loader | 做什么 |
| --- | --- |
| `DummyModelLoader`（`dummy_loader.py:21`） | 全部 `initialize_single_dummy_weight` 填随机值，用于 profiling；在线量化的层走 `_process_online_quant_layer`（`:50`）先 materialize 再量化 |
| `ShardedStateLoader` | 读预分片的 checkpoint（`save_sharded_state` 的产物），TP 模型加载最快 |
| `TensorizerLoader` | CoreWeave tensorizer 格式 |
| `RunaiModelStreamerLoader` | Run:ai Model Streamer |
| `IpcWeightCacheLoader` | 从本地 weight cache daemon 经 CUDA IPC 映射**已量化**的权重，加速引擎重启 |
| `ModelShareLoader` | 从对端引擎经 Mooncake RDMA 拷权重 |
| `ModelExpressModelLoader` | ModelExpress |

这些我只在注册表和 docstring 层面核对了，没有读实现。

---

## 2. 从迭代器到 Parameter

### 2.1 `AutoWeightsLoader`：名字解析是一棵递归下降

`vllm/model_executor/models/utils.py:229` 的 `AutoWeightsLoader`：

- `load_weights`（`:460`）先叠 mapper：模型自己的 `hf_to_vllm_mapper`、quant config 的 `get_cache_scale_mapper()` / `get_checkpoint_weight_mapper()`（`:476-477`）、以及丢弃老式 rotary 缓存的 `REMOVE_UNUSED_ROTARY_EMBEDS_MAPPER`（`:246-253`）；并把 `".bias"` 加进 `ignore_unexpected_suffixes`（`:467`，"通常是 GPTQ 模型的意外 bias"）；
- `_load_module`（`:387`）按 `.` 切第一段做 groupby（`_groupby_prefix`，`:274`）：
  - 子模块有自己的 `load_weights` 就交给它（`:399-410`）；
  - 命中 `PPMissingLayer` / `StageMissingLayer` 直接 return（`:393-394`，PP 的权重就是这么丢掉的）；
  - 命中 child module 递归；命中 child param 走 `_load_param`（`:310`）；
  - 都对不上且不在 ignore 列表 → `ValueError`，消息里列出该模块下所有可用参数名（`:448-458`）；
- `_load_param`（`:310`）取 `param.weight_loader`（没有就用 `default_weight_loader`）然后 `weight_loader(param, weight_data)`。dtype 不匹配时：fp16/bf16/fp32 → fp32/fp64 的**精确加宽**打 debug，其余打 warning（`:335-350`）；
- **权重 tying 的别名只加载一次**：`_get_tied_embedding_params`（`:215`）找出指向同一个 `nn.Parameter` 的多个名字，`_can_skip`（`:302`）跳过其余。

`load_weights` 返回**已加载参数名的集合**，这个集合在 `DefaultModelLoader.track_weights_loading`（`default_loader.py:600`）里用来做严格校验。

### 2.2 `weight_loader` 家族

| 位置 | 作用 |
| --- | --- |
| `weight_utils.py:1604` `default_weight_loader` | 形状必须相等，`copy_weight_`；标量特判 |
| `linear.py:600` `ColumnParallelLinear.weight_loader` | 按 `output_dim` + `tp_rank` `narrow` |
| `linear.py:1841` `RowParallelLinear.weight_loader` | 按 `input_dim` + `tp_rank` `narrow` |
| `linear.py:1287` `QKVParallelLinear.weight_loader` | 按 `loaded_shard_id`（q/k/v）查 offset/size |
| `vocab_parallel_embedding.py:504` | 按词表分片索引切，尾部填 0 |
| `routed_experts.py:1034` `RoutedExperts.load_weights` | 按 expert id 匹配，支持 fused / per-expert 两种布局 |
| `weight_utils.py:1826` `maybe_remap_kv_scale_name` | 把 checkpoint 里的 KV scale 名字映射到 vLLM 名字 |

统一模式：**形状在 `create_weights` 时就按 rank 定了，loader 只做 `narrow` + `copy_`**。这是 [05](05-并行与分布式执行.md) 里"每个 rank 独立读同一文件取自己那段"的实现基础。

### 2.3 三步走里的第三步

`process_weights_after_loading`（`model_loader/utils.py:215`）：

```python
maybe_retie_word_embeddings(model, model_config)      # :235
for name, module in model.named_modules():
    quant_method = getattr(module, "quant_method", None)
    if isinstance(quant_method, QuantizeMethodBase):
        with device_loading_context(...), timing_context(...):
            quant_method.process_weights_after_loading(module)   # :276
finalize_model_weights(model, target_device)          # :288
```

`finalize_model_weights`（`weight_utils.py:1565`）是 children-first 遍历，跑每个模块自己的 `process_weights_after_loading` 钩子，**跳过有 quant_method 的模块**（它们的钩子由上面那步统一跑）。

`maybe_retie_word_embeddings`（`weight_tying.py:76`）处理一个常见情况：config 说 `tie_word_embeddings=True` 但 checkpoint 里存了一份冗余的 `lm_head`——如果内容真的相同就重新 tie，省一份显存（`:83-84`）；不同就打 warning（`:100-106`）。它只处理"恰好一个 `ParallelLMHead` + 一个 `VocabParallelEmbedding`、且都是未量化"的情况（`:40-73`）。

---

## 3. dtype 与显存估算

### 3.1 dtype 解析

`_get_and_verify_dtype`（`vllm/config/model.py:2779`）：

```python
config_dtype = ModelArchConfigConvertorBase.get_torch_dtype(config, model_id, ...)
if dtype == "auto":
    torch_dtype = _resolve_auto_dtype(model_type, config_dtype, is_pooling_model=...)
else:
    torch_dtype = _STR_DTYPE_TO_TORCH_DTYPE[dtype]
_check_valid_dtype(model_type, torch_dtype)
if torch_dtype != config_dtype:
    if torch_dtype == torch.float32:      logger.info("Upcasting ...")        # :2820-2822
    elif config_dtype == torch.float32:   logger.info("Downcasting ...")      # :2823-2825
    else:                                 logger.warning("Casting ...")       # :2827-2828
```

`_resolve_auto_dtype`（`:2735`）：

- 候选 = `current_platform.supported_dtypes`（CUDA 是 `[bfloat16, float16, float32]`，`vllm/platforms/cuda.py:299`）过滤掉 `_FLOAT16_NOT_SUPPORTED_MODELS`（`:2719`）；
- pooling 模型优先 fp16（`:2747-2748`），否则取第一个（CUDA 上是 bfloat16）；
- **checkpoint 是 fp32 时强制降级**（`:2753-2754`）；
- checkpoint dtype 不在支持列表 → warning + 用 preferred（`:2769-2776`）。

所以 `auto` 的结果通常是：**checkpoint 是 bf16 就 bf16，是 fp32 就降成 bf16**。

### 3.2 显存估算三段

**第一段：预算上限。** `request_memory`（`vllm/v1/worker/utils.py:871`）：

```python
requested_memory = math.ceil(init_snapshot.total_memory * gpu_memory_utilization)   # :880
```

`init_snapshot` 是 `Worker.init_device` 在建完通信组、外部权重就绪之后取的 `MemorySnapshot`（`gpu_worker.py:642-643`）。预算超了 free memory 就 `ValueError`（`:920-926`），除非开了 extensible KV cache（那时预算只是上限）。

**第二段：跑一次量峰值。** `Worker.determine_available_memory`（`gpu_worker.py:821`）：

```python
with memory_profiling(self.init_snapshot, weights_memory=self.model_runner.model_memory_usage) as profile_result:
    self.model_runner.profile_run(randomize_inputs=...)     # :881
cudagraph_memory_estimate = self.model_runner.profile_cudagraph_memory()   # :897（默认开）
self.available_kv_cache_memory_bytes = (self.requested_memory
    - profile_result.non_kv_cache_memory - cudagraph_memory_estimate)     # :940-944
```

`model_memory_usage` 来自 `GPUModelRunner.load_model` 里的 `DeviceMemoryProfiler`（`model_runner.py:444`、`:485`）。`profile_run`（`model_runner.py:1179`）跑一次最大 batch 的 dummy forward。

`randomize_inputs` 很关键（`model_runner.py:2128-2130`）：全零 `input_ids` 会把所有 token 路由到同一批专家，随机化才能把 MoE 显存测准。

`maybe_rocm_profiling_fallback`（`gpu_worker.py:186`）处理 ROCm 上 profiling 期间别的进程释放显存导致负值的情况。

**第三段：CUDA graph 显存。** 默认开启（env `VLLM_MEMORY_PROFILER_ESTIMATE_CUDAGRAPHS`），关掉会打 warning 说"CUDA graph 显存没算进 KV 分配，可能要调低 `--gpu-memory-utilization`"（`:985-999`）。开了会打一条"当前 util 相当于多少 / 建议调到多少"的日志（`:964-984`）。

**第四段（warmup 后）：** `compile_or_warm_up_model`（`:1256-1262`）真正捕获 graph，然后比较实际 vs 预估（`:1264-1278`），并给出"要占满显存该用多少 `--kv-cache-memory`"的建议（`:1280-1336`），其中留了 150 MiB 冗余（`:1294`）。

---

## 4. 量化

### 4.1 注册表

`vllm/model_executor/layers/quantization/__init__.py:15` 的 `QuantizationMethods` 是一个 `Literal`，列出所有合法名字；`QUANTIZATION_METHODS = list(get_args(...))`（`:55`）。`register_quantization_config`（`:65`）是插件入口：

```python
@register_quantization_config("my_quant")
class MyQuantConfig(QuantizationConfig): ...
```

注册时如果名字不在列表里就 append，并且自动加进 `current_platform.supported_quantization`（`:101-104`）。

`get_quantization_config`（`:116`）是**懒 import**（注释：避免过早触发 `torch.compile`），返回 `method → config 类` 的映射。关键别名（`:163-194`）：

| 名字 | Config 类 |
| --- | --- |
| `awq` / `awq_marlin` / `auto_awq` | `AutoAWQConfig` |
| `gptq` / `gptq_marlin` / `auto_gptq` | `AutoGPTQConfig` |
| `fp8` | `Fp8Config` |
| `modelopt` / `modelopt_fp4` / `modelopt_mxfp8` / `modelopt_int8` / `modelopt_mixed` | 对应 `ModelOpt*Config` |
| `compressed-tensors` | `CompressedTensorsConfig` |
| `mxfp4` / `gpt_oss_mxfp4` | `Mxfp4Config` / `GptOssMxfp4Config` |
| `quark` | `QuarkConfig` |
| `moe_wna16` | `MoeWNA16Config` |
| `torchao` | `TorchAOConfig` |
| `experts_int8` | `ExpertsInt8Config` |
| `inc` | `INCConfig` |
| `humming` / `inkling2` / `deepseek_v4_fp8` | 各自专用 |
| `online` + 9 个在线简写 | `OnlineQuantizationConfig` |

`DEPRECATED_QUANTIZATION_METHODS = ["fbgemm_fp8"]`（`:57`）。

### 4.2 解析顺序（checkpoint 侧）

`ModelConfig._verify_quantization`（`vllm/config/model.py:1494`）：

1. 从 HF config 读 `quant_cfg["quant_method"]`（`:1514`）；
2. 有一个**优先级列表** `overrides`（`:1518-1539`，GPTQ 系 → AWQ 系 → INC → moe_wna16 → ModelOpt 系 → MXFP4 系 → humming），注释说"重后端放最后探，避免不必要的 import"；如果用户显式指定 `humming` 就把它提到最前（`:1541-1542`）；
3. 把 `overrides` 放到候选列表末尾（`:1543-1549`，自定义 override 优先）；
4. 逐个调 `method.override_quantization_method(quant_cfg, self.quantization, hf_config)`（`:1552-1556`），第一个返回非 None 的胜出；
5. 用户显式指定的和 checkpoint 探测出的不一致 → `ValueError`（`:1580-1585`）；
6. 名字不在 `QUANTIZATION_METHODS` → `ValueError`（`:1625-1629`）；
7. 平台校验 `current_platform.verify_quantization(self.quantization)`（`:1647`）——**但如果同时有在线量化权重，就推迟**（`:1645-1646`，因为 checkpoint 方法可能只当反量化源，不需要 kernel）。

### 4.3 `get_quant_config`：从文件读

`weight_utils.py:172` 的 `get_quant_config` 顺序：

1. `hf_config.quantization_config`（或 `text_config` 里的，或 `compression_config`，`:217-224`）；
2. `modelopt_mixed` / `inkling2` 缺字段时 fall through 到文件（`:250-257`）；
3. `hf_overrides` 里的 `quantization_config_file` / `quantization_config_dict_json`（`:274-297`）；
4. 纯在线量化且有 `online_args` → 直接 `OnlineQuantizationConfig(args=...)`（`:306-320`），并校验每个 spec 都设了 weight key；
5. 下载 `*.json` 找 `quant_cls.get_config_filenames()`（`:346-374`）；找到多个 → `ValueError`（`:385-389`）；一个都没有且不是在线简写 → `ValueError`（`:384`）；
6. `--quantization fp8` 已废弃，自动转 `fp8_per_tensor`（`:350-359`）。

**在线量化是叠加而不是替代**：`maybe_compose_online_quantization`（`:196`）把 `OnlineQuantizationConfig` 挂到 checkpoint config 的 `online_quantization_config` 属性上。

### 4.4 层怎么拿到 method

`resolve_quant_method`（`base_config.py:317`）：

```python
online_config = quant_config.online_quantization_config
is_online_supported_layer = isinstance(layer, (LinearBase, RoutedExperts, ParallelLMHead))   # :347
if online_config is not None and is_online_supported_layer:
    online_target = online_config.resolve_quant_method_cls(type(layer), prefix)
    target_spec = ...   # per-layer `targets` 覆盖
if online_target is not None:
    current_platform.verify_quantization("online")
with skip_checkpoint_backend_selection() if online_target else nullcontext(), layer_target_spec_scope(...):
    base_quant_method = quant_config.get_quant_method(layer, prefix)     # :379
if online_config is None:
    return base_quant_method                                             # :382
```

`QuantizeMethodBase`（`:26`）的接口：`create_weights`（`:47`）/ `apply`（`:56`）/ `embedding`（`:63`）/ `tie_weights`（`:70`）/ `process_weights_after_loading`（`:83`）/ `dequantize_weight`（`:90`）。

**注意**：在线量化只支持 `LinearBase` / `RoutedExperts` / `ParallelLMHead`，embedding 保留 checkpoint 的量化方法（`:345-349`）。

### 4.5 在线量化的简写

`vllm/config/quantization.py:296` 的 `_ONLINE_SHORTHANDS`：

| 简写 | linear | moe |
| --- | --- | --- |
| `fp8_per_tensor` | per-tensor static | 同 |
| `fp8_per_block` | 128×128 block static | 同 |
| `fp8_per_channel` | per-channel static | 同 |
| `mxfp8` / `mxfp4` | static | 同 |
| `mxfp4_hadamard32` | MXFP4 + 32 宽 Hadamard 旋转 | 不量化 |
| `int8_per_channel_weight_only` | 不量化 | int8 per-channel |
| `nvfp4_per_token` | 不量化 | NVFP4 + per-token 动态激活 |
| `nvfp4_weight_only` | NVFP4 W4A16 | 不量化 |
| `lut_b_moe` | 不量化 | LUT-B |

`QuantSpec`（`:114`）用 `fields_set` 区分"没设"和"显式设成 None"（`:153-164`）——显式 `activation: null` 表示"不要激活量化"。`merge_quantization_config`（`:404`）按 `fields_set` 合并 shorthand 和用户覆盖，Hadamard 旋转的 weight 不允许被覆盖（`:418-427`）。

`quantization_config.targets`（`:209`）支持精确层名、`re:` 正则、fnmatch 模式，与 `linear`/`moe`/`lm_head` **互斥**（`:275-291`）。

### 4.6 KV cache 量化

`Attention` 层构造时（`vllm/model_executor/layers/attention/attention.py:310-356`）：

- `kv_cache_dtype == "auto"` 且 quant config 声明了 checkpoint 的 KV dtype → 用 checkpoint 的（`:310-313`）；
- llm-compressor 的 `kv_cache_scheme` 存在且仍是 auto → 强制 `fp8`（`:321-325`）；
- `kv_cache_dtype_skip_layers` 可以按层号或 `"sliding_window"` 跳过（`:341-356`）。

`_init_kv_cache_quant`（`:184`）注册 `_q_scale` / `_k_scale` / `_v_scale` / `_prob_scale` 四个 buffer 并初始化为 1.0（`:215`）。注释（`:202-214`）解释了一个坑：**这些 scale 注册进 state_dict 是为了让 `model.to(device)` 能搬动它们**；如果 checkpoint 里没有这些 scale（weight-only 量化），`process_weights_after_loading` 会把它们重置回 1.0（`:658-670`），否则"先 dummy load 再真 load"会留下错误的 scale。

---

## 5. LoRA

### 5.1 配置

`vllm/config/lora.py:35` 的 `LoRAConfig`：

| 字段 | 默认 | 行 | 说明 |
| --- | --- | --- | --- |
| `max_lora_rank` | 16 | `:38` | 只能是 `1/8/16/32/64/128/256/320/512` |
| `max_expert_lora_rank` | None | `:40` | MoE 专家槽位的 rank 上限，必须 ≤ `max_lora_rank` |
| `max_loras` | 1 | `:44` | **一个 batch 里最多几个适配器**（GPU 槽位数） |
| `max_cpu_loras` | None→`max_loras` | `:60` | CPU 缓存容量，必须 ≥ `max_loras` |
| `fully_sharded_loras` | False | `:55` | TP 下把 LoRA 也切分 |
| `lora_dtype` | `"auto"` | `:63` | auto → base model dtype（`:248-249`） |
| `target_modules` | None | `:65` | 部署期限制 |
| `enable_embedding_modules` | False | `:68` | embed_tokens / lm_head 默认跳过 |
| `specialize_active_lora` | False | `:87` | 按活跃 LoRA 数分别捕获 CUDA graph |
| `split_k_reduction` | `"atomic"` | `:46` | Triton shrink 的 split-K 归并方式 |

`verify_with_parallel_config`（`:176`）：**EPLB 与 LoRA 不兼容**（`:180-185`，冗余专家不支持、rebalance 时不搬 LoRA 权重）；batch-sharded sampling 与 lm_head LoRA 不兼容（`:187-198`）。

`verify_with_compilation_config`（`:209`）：`enable_tower_connector_lora` 与 `cudagraph_mm_encoder` 互斥。

### 5.2 加载：读两个文件

`WorkerLoRAManager._load_adapter`（`vllm/lora/worker_manager.py:106`）：

1. 算出 `expected_lora_modules`（`:110-118`）：模型支持的模块名 + packed 映射展开；
2. 解析路径：`get_adapter_absolute_path`（`vllm/lora/utils.py:351`）——绝对路径直接用；相对路径存在就用；否则当 HF repo id 下载，下载失败返回原路径（`:396-402`）；
3. 读 `adapter_config.json` → `PEFTHelper.from_local_dir`（`peft_helper.py:186`）；
4. **`peft_helper.validate_legal(lora_config)`**（`peft_helper.py:198`）：校验 rank ≤ `max_lora_rank`、`bias == "none"`、以及一堆 vLLM 不支持的 PEFT 特性（DoRA、`lora_bias`、aLoRA、`layer_replication`、BD-LoRA、QALoRA、PiSSA/OLoRA/CorDA/LoftQ 类的 `init_lora_weights`）；
5. 读权重：`LoRAModel.from_local_checkpoint`（`lora_model.py:242`）优先 `adapter_model.safetensors`，其次 `.bin` / `.pt`，都没有就 `ValueError(f"{lora_dir} doesn't contain tensors")`（`:342`）；
6. `_validate_lora_modules`（`lora_model.py:102`）校验 checkpoint 里的模块名都在 `expected_lora_modules` 里，否则 `ValueError` 并列出意外的模块（`:139-145`）；
7. `from_lora_tensors`（`:148`）把张量填进 `LoRALayerWeights`，CPU 上会 `pin_memory()`（`:215-216`）。

`_TensorLoRARequest`（`worker_manager.py:119-133`）是私有接口：直接从张量加载，注释说"调用方必须自己同步更新并失效陈旧 KV cache"。

### 5.3 槽位：GPU 上只有 `max_loras` 份

`LoRAModelManager.__init__`（`vllm/lora/model_manager.py:79`）：

```python
self._registered_adapters = AdapterLRUCache(self.capacity, self.deactivate_adapter)   # CPU 侧，capacity = max_cpu_loras
self._active_adapters = AdapterLRUCache(self.lora_slots, self._deactivate_adapter)   # GPU 侧，lora_slots = max_loras
self.lora_index_to_id: list[int | None] = [None] * self.lora_slots                    # :121 槽位 → adapter id
```

`activate_adapter`（`:355`）：

1. 找一个空槽位（`:362-369`），没有就 `ValueError("No free lora slots")`（`:370-371`）；
2. 遍历所有 LoRA 模块，`module.set_lora(index, lora_a, lora_b)`（`:396`）或 `module.reset_lora(index)`（`:390`，这个 adapter 没有这个模块的权重）；
3. 记录 `_active_adapters[lora_id] = None`、`lora_index_to_id[index] = lora_model.id`；
4. 如果一个模块都没应用上，打 debug（`:403-409`）："这在 PP 或 EP 下可能是预期的"。

`set_lora`（`vllm/lora/layers/base_linear.py:168`）：

```python
self.reset_lora(index)                          # 先清零
if self.tp_size > 1:
    lora_a = self.slice_lora_a(lora_a); lora_b = self.slice_lora_b(lora_b)   # TP 切片
self.lora_a_stacked[0][index, 0, :lora_a.shape[0], :lora_a.shape[1]].copy_(lora_a, non_blocking=True)
```

**权重形状**（`create_lora_weights`，`:110`）：`lora_a_stacked[s]` 是 `[max_loras, 1, lora_a_out_size, input_size]`，`lora_b_stacked[s]` 是 `[max_loras, 1, lora_b_out_size, max_lora_rank]`。**所以 LoRA 的显存占用是 `max_loras × (rank × in + out × rank) × n_slices × dtype_size`，与实际加载了几个 adapter 无关**——这是 `max_loras` 调大要付的固定成本。

`fully_sharded_loras=True` 时 `lora_a_out_size = max_lora_rank / tp_size`（Column）或 `lora_b_out_size = output_size / tp_size`（Row）（`:121-135`）。

### 5.4 切换

`LRUCacheWorkerLoRAManager.add_adapter`（`worker_manager.py:321`）：

```python
if lora_request.lora_int_id not in self.list_adapters() or lora_request.load_inplace:
    lora = self._load_adapter(lora_request)        # 先加载，保证有效再淘汰
    self._adapter_manager.remove_adapter(lora.id)
    if len(self._adapter_manager) + 1 > self._adapter_manager.capacity:
        self._adapter_manager.remove_oldest_adapter()   # LRU 淘汰
    loaded = self._adapter_manager.add_adapter(lora)
else:
    loaded = self._adapter_manager.get_adapter(...) is not None   # 只 touch
self._adapter_manager.activate_adapter(lora_request.lora_int_id)
```

注释（`:322-325`）说这个方法**不是线程安全的**，多 API server 时同一个 adapter 可能被重复调用，但因为只在单线程的 core engine loop 里调用所以没问题。

**先加载后淘汰**的顺序（`:332-334`）意味着 CPU 缓存可能短暂超过 `max_cpu_loras`。

`remove_all_adapters`（`model_manager.py:468`）清空一切——warmup/capture 之后调（`vllm/v1/worker/gpu_worker.py:1220`）。

### 5.5 多 LoRA 并发：per-token 索引

每个 step `model_runner.py:2085-2093`：

```python
lora_inputs = self.lora_state.make_lora_inputs(input_batch.req_ids, input_batch.idx_mapping_np,
                                               input_batch.num_scheduled_tokens, np.diff(input_batch.cu_num_logits_np))
self._set_active_loras(*lora_inputs)
```

`_set_active_loras`（`vllm/v1/worker/lora_model_runner_mixin.py:42`）造 `LoRAMapping(token_lora_mapping, prompt_lora_mapping, is_prefill=True, type=...)` 交给 `lora_manager.set_active_adapters`，后者调 `_apply_adapters` + `set_adapter_mapping`（`worker_manager.py:227-230`）。

`set_adapter_mapping` → `_set_adapter_mapping`（`model_manager.py:433`）→ `punica_wrapper.update_metadata(mapping, self.lora_index_to_id, self.lora_slots + 1, self.vocab_size)`。

`convert_mapping`（`vllm/lora/punica_wrapper/utils.py:52`）是关键：

```python
lora_id_to_index = {lora_id: index for index, lora_id in enumerate(lora_index_to_id) if lora_id is not None}  # :92
prompt_mapping = [lora_id_to_index[x] if x > 0 else -1 for x in mapping.prompt_mapping]                        # :98
for i in range(len(index_mapping_indices)):
    lora_idx = lora_id_to_index[index_mapping_indices[i]] if index_mapping_indices[i] > 0 else -1
    embedding_indices[i] = lora_idx if index_mapping_indices[i] > 0 else 0
    lora_indices[i] = lora_idx                                                                          # :102-109
```

- `base_indices`（`= lora_indices`）：**每个 token 一个槽位索引**，`-1` 表示"这个 token 不加 LoRA"；
- `sampler_indices`：每个请求一个；
- `sampler_indices_padded`：把 `-1` 换成 `max_loras - 1` 后做偏移（`:124-130`）；
- `embeddings_indices`：`0` 表示无 LoRA（embedding 用 0 号槽位当 dummy）。

`PunicaWrapperGPU.update_metadata`（`vllm/lora/punica_wrapper/punica_gpu.py:81`）把索引拷进常驻缓冲并 `prepare_tensors`。

kernel 侧：`add_shrink`（`:98`）和 `add_expand`（`:132`）把 `lora_a_stacked` / `lora_b_stacked` 和 `token_mapping_meta.meta_args(...)` 一起传给 `lora_shrink` / `lora_expand`。**这就是"一个 batch 里不同请求用不同 LoRA"的实现：权重按槽位堆叠，kernel 按 token 索引取。**

`BaseLinearLayerWithLoRA._apply_lora_to_output`（`vllm/lora/layers/base_linear.py:226`）在 base 之后调 `punica_wrapper.add_lora_linear`；CUDA 上还可能走 `_apply_async_impl`（`:251`）——**base 和 LoRA 在两条 CUDA stream 上并行**（`maybe_execute_in_parallel`），token 数超过 `LORA_DUAL_STREAM_MAX_TOKENS` 时退回同步路径（`:260-261`）。

### 5.6 LoRA 与 CUDA graph

`get_lora_capture_cases`（`vllm/v1/worker/gpu/lora_utils.py:19`）：

- LoRA 关 → `[0]`；
- `cudagraph_specialize_lora=True`（默认，`vllm/config/compilation.py:842`）→ `[0] + get_captured_lora_counts(max_loras, specialize)`，其中 `specialize=True` 时是 2 的幂 + `max_loras + 1`（`vllm/lora/utils.py:60-73`）；
- 否则 → `[0, max_loras + 1]`。

`get_num_active_loras_for_dispatch`（`lora_utils.py:37`）算运行时值：**有 no-LoRA 请求与 adapter 混在一个 batch 时，活跃数 +1**（`:50-53`），注释说"LoRA kernel 也是这么算的"。这个值进 `BatchExecutionDescriptor.num_active_loras`，进而决定用哪张图（[04](04-模型执行与注意力后端.md) 的 `_is_compatible`）。

capture 时用 `create_lora_capture_hook`（`lora_utils.py:60`）造 dummy LoRA mapping，`maybe_select_dummy_loras`（`lora_model_runner_mixin.py:107`）会**循环分配 LoRA id 模拟最坏情况**（`:161`）。

### 5.7 其他 LoRA 校验

`LoRAConfig.verify_with_model_config`（`lora.py:238`）：模型必须实现 `SupportsLoRA`（`:240-246`）；Inkling 架构要求 `INKLING_MULTIMEM_AR=0`（`:255-264`）；`enable_tower_connector_lora` 与 `mm_encoder_tp_mode="data"` 不兼容（`:270-276`）。

`verify_with_speculative_config`（`:218`）：自适应验证与 LoRA 不兼容（`:231-236`，"per-token LoRA mapping 是从 CPU 占位边界建的，而裁剪后的 batch 的真实边界在 GPU 上定"）。

`verify_with_kernel_config`（`:200`）：MegaMoE 后端不支持 LoRA。

---

## 6. 加载失败与版本不匹配

### 6.1 严格校验：哪些参数没被 checkpoint 初始化

`DefaultModelLoader.load_weights`（`default_loader.py:565`）：

```python
loaded_weights = model.load_weights(self.get_all_weights(model_config, model))
default_enable_weights_track = (model_config.quantization is None and loaded_weights is not None)   # :587
enable_weights_track = self.enable_weights_track if ... else default_enable_weights_track
if enable_weights_track:
    self.track_weights_loading(model, loaded_weights, quantized=model_config.quantization is not None)
```

**默认只对非量化模型开**（`:585-589`）。`track_weights_loading`（`:600`）：

```python
weights_to_load = {name for name, _ in model.named_parameters()}
# StackedColumnParallelLinear 的 pop_missing_shards 也算
...
weights_not_loaded = weights_to_load - loaded_weights
if weights_not_loaded:
    raise ValueError(f"Following weights were not initialized from checkpoint: {weights_not_loaded}")
```

对量化模型有精细豁免（`:635-645`）：在线量化（`uses_meta_device`）、KV cache scale（`BaseKVCacheMethod`）、空占位参数（`numel() == 0`，如对称 GPTQ 的 qzeros）、config 构建的参数（`_CONFIG_BUILT_PARAMS = ("input_scale_ub",)`，`default_loader.py:56`）都允许缺失。可以用 `model_loader_extra_config.enable_weights_track` 强制开关（`default_loader.py:108-112` 的 `allowed_keys`）。

### 6.2 加载失败的日志

`base_loader.py:182-186`：加载抛异常时调 `log_layer_backends(model, model_config, load_failed=True)`——**失败也要把已选的层后端打出来**。`log_layer_backends`（`model_loader/utils.py:470`）的注释说"只记日志，这里任何东西都不能让加载失败或掩盖加载错误"（`:480`）。

### 6.3 版本不匹配

| 情况 | 行为 | 位置 |
| --- | --- | --- |
| 量化方法已废弃（`fbgemm_fp8`） | `ValueError`；`--allow-deprecated-quantization` 降级为 warning | `model.py:1649-1662` |
| 量化方法不在注册表 | `ValueError`，列出支持列表 | `model.py:1625-1629` |
| 用户指定的量化方法与 checkpoint 不符 | `ValueError` | `model.py:1580-1585` |
| 平台不支持该量化方法 | `current_platform.verify_quantization` 报错 | `model.py:1647` |
| 找不到量化配置文件 | `ValueError(f"Cannot find the config file for {quantization}")` | `weight_utils.py:384` |
| 找到多个量化配置文件 | `ValueError` | `weight_utils.py:385-389` |
| 模型架构曾经支持、现在删了 | `ValueError`，提示用旧版 vLLM | `registry.py:1389-1397` |
| 模型架构迁到 out-of-tree 插件 | `ValueError`，给插件 URL | `registry.py:1398-1405` |
| checkpoint 里的模块名在模型里不存在 | `ValueError`，列出该模块下所有可用参数 | `models/utils.py:448-458` |
| LoRA rank 超过 `max_lora_rank` | `ValueError` | `peft_helper.py:203-208` |
| LoRA 用了 vLLM 不支持的 PEFT 特性 | `ValueError`，逐条列出原因 | `peft_helper.py:54-88`、`:198-212` |
| LoRA checkpoint 的模块不在 `expected_lora_modules` | `ValueError` | `lora_model.py:139-145` |
| LoRA 目录里没有权重文件 | `ValueError(f"{lora_dir} doesn't contain tensors")` | `lora_model.py:342` |
| LoRA 找不到（本地没有、Hub 也没有） | `LoRAAdapterNotFoundError` | `worker_manager.py:194-202` |
| embedding LoRA 比 base 词表大 | `RuntimeError` | `lora_model.py:205-213` |
| `--quantization fp8` 当在线量化用 | warning + 自动转 `fp8_per_tensor` | `weight_utils.py:350-359` |

### 6.4 权重校验和（用于验证权重更新）

`compute_tensor_digests`（`weight_checksum.py:46`）给每个参数算 SHA256：

- 处理 `SharedWeightParameter`（按 partition 拆）和 tensor subclass（按 `__tensor_flatten__` 拆）（`:24-33`）；
- 16 线程并行（`:20`、`:136`），GPU 张量用**两个 pinned buffer 流水**——拷 chunk i+1 的同时 hash chunk i（`:89`、`:117-130`）；
- 不 contiguous 或 pin memory 不可用时退回同步路径（`:87-88`、`:99-106`）。

`Worker.compute_weight_checksums`（`gpu_worker.py:437`）给每个 digest 加 `dp{d}:pp{pp}:pcp{pcp}:tp{tp}:` 前缀（`:429-435`）——因为不同 rank 持有不同分片。

`zero_weights`（`weight_checksum.py:140`）把权重清零，用于"从零开始重载"的验证。

### 6.5 稀疏权重补丁

`load_checkpoint_weight_patches`（`checkpoint_weight_patch.py:250`）支持在 checkpoint 坐标系上做稠密或稀疏更新。稀疏补丁用 **NaN 标记"未改动的元素"**（`:335-347`），然后 monkeypatch `torch.Tensor.copy_` 成 `copy_non_nan_`（`:62-88`），让模型自己的 `load_weights` 走正常路径但跳过 NaN。

契约很严（`:262-267`）：只支持"同形状浮点 `Tensor.copy_` 的最终写入"，不支持变换存储参数的 loader、不支持多阶段 loader、不支持自定义写路径。**并且不保证回滚**（`:275-277`）："如果 loader 在一次写入后失败，部分目标可能已被改动，在恢复到已知基线或重启 worker 之前不要对外服务。"

`validate_sparse_batch`（`:142`）拒绝 NaN 值、越界索引、以及（可选）补丁内重复索引。

### 6.6 权重热重载

`Worker.reload_weights`（`gpu_worker.py:784`）有两条路：checkpoint 格式（`is_checkpoint_format=True`）会先看能不能借 KV cache 的显存（`kv_cache_lent_for_weight_update`，`:791-800`）；kernel 格式的权重是原地拷贝，不需要额外空间。

`BaseModelLoader.reload_model`（`base_loader.py:76`）默认走 `reload_weights_from_iterator`（`reload/inplace.py`）。`VLLM_RELOAD_MODE=direct` 时走 `reload/direct.py`，docstring（`:1-23`）说：冷启动记录每个张量的 checkpoint 布局，热重载时把重排过的张量**按存储视图还原成 checkpoint 布局**、原地写入、再重跑后处理——**必须保持地址不变（CUDA graph 已捕获）**。"begin 到成功的 finish 之间模型不能跑，没有回滚"。

这两个子系统我只读了入口和 docstring，实现没深入。

---

## 坑与不变量

- **模型先建空壳再灌权重**。`BaseModelLoader.load_model` 里 `create_model` 在 `set_default_torch_dtype(model_config.dtype)` 和 `target_device` 两个上下文里跑（`base_loader.py:141-148`）——所有 `torch.empty` 都用对的 dtype 和设备。
- **strict 校验默认只对非量化模型开**（`default_loader.py:585-589`）。量化模型缺 scale 是正常的。
- **KV 的 q/k/v/prob scale 注册进 state_dict 是为了 `model.to(device)` 能搬动**（`attention.py:202-214`）。不注册会让 CUDA kernel 拿到 CPU 张量报 IMA 错误。
- **`AutoWeightsLoader` 遇到 `PPMissingLayer` 直接 return**（`models/utils.py:393`）——PP 下不属本 stage 的权重是这样被丢弃的。
- **`AutoWeightsLoader.load_weights` 会把 `".bias"` 加进 ignore 列表**（`models/utils.py:467`），所以 checkpoint 里多出来的 bias 不会报错。
- **tied embedding 的别名只加载一次**（`models/utils.py:302`）。重复写同一块 storage 是浪费。
- **LoRA 显存与实际加载几个 adapter 无关**。`create_lora_weights` 按 `max_loras` 预分配（`vllm/lora/layers/base_linear.py:139-160`）。调大 `max_loras` 是固定成本。
- **`max_cpu_loras` 必须 ≥ `max_loras`**（`vllm/config/lora.py:161-165`），否则启动就报错。
- **LoRA 的 no-LoRA token 在 batch 里算一个"活跃 adapter"**（`vllm/v1/worker/gpu/lora_utils.py:50-53`），这会影响选哪张 CUDA graph。
- **LoRA 与 EPLB 互斥**（`vllm/config/lora.py:180-185`）：冗余专家不支持，rebalance 时也不搬 LoRA 权重。
- **`_load_adapter` 是先加载后淘汰**（`worker_manager.py:332-334`），所以 CPU 缓存可能短暂超容量。
- **在线量化只支持 `LinearBase` / `RoutedExperts` / `ParallelLMHead`**（`base_config.py:347`）。embedding 保留 checkpoint 的方法。
- **`--quantization fp8` 当在线量化用已废弃**，自动转 `fp8_per_tensor` 并 warning（`weight_utils.py:350-359`）。
- **`quantization_config.targets` 与 `linear`/`moe`/`lm_head` 互斥**（`vllm/config/quantization.py:275-291`）。
- **`release_weight_page_cache` 的 barrier 是 world group 上的**（`gpu_worker.py:721`），必须所有 rank 都加载完才释放 page cache。
- **`enable_ep_weight_filter` 不跳 scale 张量**（`vllm/model_executor/model_loader/ep_weight_filter.py:116-120`）：某些后端要全部专家的 scale 算全局 max。
- **`profile_run` 的 `randomize_inputs`**（`model_runner.py:2128-2130`）：全零 `input_ids` 会把所有 token 路由到同一批专家，MoE 显存测不准。

---

## 这次没在源码里确认

- `vllm/model_executor/layers/quantization/` 下各方法的具体实现（`fp8.py`、`awq/`、`gptq/`、`compressed_tensors/`、`modelopt/`、`mxfp4/`、`quark/`、`torchao.py`、`online/`…）都只读了注册表条目和 `base_config.py` 的接口，没有读 kernel 与重排逻辑。
- `vllm/lora/ops/triton_ops/`（`lora_shrink_op.py`、`lora_expand_op.py`、`fused_moe_lora_op.py` 等）没读，punica kernel 的 grid/tiling 不清楚。
- `vllm/lora/layers/` 下各 LoRA 包装层（`column_parallel_linear.py` 668 行、`fused_moe.py` 581 行、`vocab_parallel_embedding.py`、`logits_processor.py`…）只读了 `base_linear.py`；`QKVParallelLinearWithLoRA` 的 slice 逻辑、MoE LoRA 的 expert 布局没读。
- `vllm/model_executor/model_loader/reload/` 全部 14 个文件只读了 `inplace.py` / `direct.py` 的 docstring 与 `__all__`，layerwise / meta / plan / sanitize / staging / trace / bake / geometry 的实现没读。
- `vllm/model_executor/model_loader/` 下 `tensorizer_loader.py`、`runai_streamer_loader.py`、`ipc_weight_cache_loader.py`、`model_share_loader.py`、`modelexpress_loader.py`、`sharded_state_loader.py` 只核对了注册表条目和 `LoadConfig` 的 docstring。
- `vllm/model_executor/parameter.py`（`BasevLLMParameter` / `PackedvLLMParameter` / `BlockQuantScaleParameter` / `SharedWeightParameter`）没读，`weight_loader_v2` 那条路只读到调用点。
- `vllm/utils/mem_utils.py` 的 `MemorySnapshot` / `memory_profiling` / `PeakTracker` 没读，只通过 `gpu_worker.py` 的调用点知道接口。
- `vllm/v1/worker/startup_plan.py`（`maybe_apply_startup_plan` / `maybe_save_startup_plan`）没读。
- `vllm/model_executor/model_loader/weight_utils.py` 里 `maybe_remap_moe_expert_param_name`（`:1938`）、`remap_moe_expert_weights`（`:2014`）、`transformed_weight_loader`（`:1685`）没读。
- `vllm/v1/worker/utils.py:68` 的 `LoraState`（`make_lora_inputs` / `get_activate_loras`）没读。
- `vllm/lora/dp_manager.py`（`resolve_dp_lora_mode`）没读。
- `_lazy` / `eager` / `prefetch` / `torchao` 四种 safetensors 加载策略里，`torchao` 路径（`weight_utils.py:1210`）只读了前 30 行。

---

## 自检问题

1. `BaseModelLoader.load_model` 的三步是什么？为什么 `create_model` 要包在 `set_default_torch_dtype` 和 `target_device` 两个上下文里？
2. 16 种 `load_format` 映射到几个 loader 类？`"auto"` 在 `_prepare_weights` 里怎么变成 `"hf"` 或 `"mistral"`？
3. `download_weights_from_hf` 怎么把 `allow_patterns` 收窄？为什么要用文件锁？
4. `safetensors_weights_iterator` 的自动 prefetch 条件是什么？为什么本地 FS 上不开？
5. `AutoWeightsLoader._load_module` 遇到 `PPMissingLayer` 会怎样？遇到既不是子模块也不是参数的名字会怎样？
6. `--dtype auto` 在 checkpoint 是 fp32 时会得到什么？fp16→bf16 的转换会报错吗？
7. `determine_available_memory` 的可用 KV 显存是怎么算出来的？`randomize_inputs` 为什么重要？
8. `_verify_quantization` 里 `overrides` 列表的顺序为什么重要？用户指定的和 checkpoint 探测出的不一致会怎样？
9. `resolve_quant_method` 在有在线量化时做了什么？"叠加"具体指什么？
10. `LoRAModelManager` 的 `capacity` 和 `lora_slots` 分别对应哪个配置项？LoRA 的显存占用跟实际加载几个 adapter 有关吗？
11. `convert_mapping` 产出的四个索引张量分别给谁用？`-1` 和 `0` 在 `base_indices` / `embeddings_indices` 里含义有什么不同？
12. `get_num_active_loras_for_dispatch` 为什么要给 no-LoRA 请求算一个活跃 adapter？
13. `track_weights_loading` 默认对哪些模型开？量化模型有哪些豁免？
14. 稀疏权重补丁为什么用 NaN 做哨兵？它的"不可回滚"意味着什么？

---

## 60 秒口述

权重加载是三步：先建空壳，再流式灌，最后后处理。`BaseModelLoader.load_model` 在正确的 dtype 和设备上下文里构造模型——此时所有 Parameter 都是空的；然后 `load_weights` 拿一个 `(name, tensor)` 迭代器往里灌；最后 `process_weights_after_loading` 让每个量化方法把权重重排成 kernel 格式，并处理词表重新 tie。磁盘格式只是第一步的一个分支：`load_format` 有 16 种取值，映射到 6 个 loader 类，默认路径是 `DefaultModelLoader`，它负责决定下载哪些文件（会读 safetensors index 把 glob 收窄成具体文件名）、用文件锁串行下载、按文件系统类型决定要不要 prefetch。

名字解析靠 `AutoWeightsLoader`：按 `.` 逐级下钻，子模块有自己的 `load_weights` 就交给它，遇到 `PPMissingLayer` 直接丢（这是 PP 丢弃权重的方式），对不上就报错并列出该模块下所有可用参数。真正的搬运靠各层挂的 `weight_loader`，它们按 TP rank 做 `narrow`——形状在 `create_weights` 时就定了，所以"切权重"其实是每个 rank 独立读同一文件取自己那段。

dtype 方面，`auto` 会按 checkpoint 的 `torch_dtype`，fp32 强制降级成 bf16，fp16 和 bf16 之间转换只 warn。显存估算是三段：先按 `gpu_memory_utilization` 算出预算上限，再跑一次最大 batch 的 dummy forward 量峰值（随机化 input_ids 才测得准 MoE），最后扣掉 CUDA graph 的预估占用，剩下的才是 KV cache。

量化是一个 `QuantizationConfig` 决定每层用哪个 `QuantizeMethodBase`。注册表有 30 多个方法，解析时按优先级逐个调 `override_quantization_method` 探测 checkpoint 格式，用户显式指定的和 checkpoint 不符直接报错。在线量化是叠加不是替代：`resolve_quant_method` 先看有没有在线目标，有就跳过 checkpoint 方法的 backend 选择，checkpoint 方法退化成反量化源。

LoRA 的多适配器并发靠槽位加 per-token 索引。`LoRAModelManager` 按 `max_loras` 在 GPU 上预分配槽位——注意显存占用只跟 `max_loras` 有关，跟实际加载几个 adapter 无关。每个 step `convert_mapping` 把每个 token 的 adapter id 翻译成槽位索引，没有 LoRA 的 token 是 -1；punica kernel 按索引在堆叠的权重里取。CPU 侧另有 `max_cpu_loras` 的 LRU，加载时先加载后淘汰。CUDA graph 也会为不同的活跃 LoRA 数分别捕获，no-LoRA 请求混在 batch 里要额外算一个。

失败与不匹配这块：严格校验默认只对非量化模型开，会列出所有没被 checkpoint 初始化的参数；量化模型豁免在线量化 scale、KV scale、空占位参数。量化方法被删会报错并提示 `--allow-deprecated-quantization`；LoRA 用了 vLLM 不支持的 PEFT 特性（DoRA、PiSSA、aLoRA 等）会在 `validate_legal` 里逐条列出原因。加载失败时仍会打已选的层后端日志——这点在排查时很有用。
