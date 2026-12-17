# 附录：七份材料的共同错误

> 口径：2026-12-17。性质：阅读笔记。由原先两套评价压成清单。评价 1 的综合首选是腾讯，评价 2 的主教材是 Kimi。两套结论不互相证明。
> 仓库外的七份原文无法核验。评分不再作为口径。下面只留会改变设计的共同错误。

1. seccomp-bpf 不能按路径字符串授权 `open`。七篇都暗示过可以。路径靠 mount namespace、Landlock 或 LSM。
2. Firecracker 不做通用 GPU 透传。选型细节在 `02-Rust-推理运行时.md` 第 6 节。
3. cgroup v2 没有 v1 的 `devices.allow`。设备可见不等于显存配额。硬隔离看 MIG。DCGM 是监控。
4. 主机 mmap 共享的是 page cache，不自动共享 GPU 显存。
5. kernel launch 通常是异步提交。阻塞来自同步，不是来自提交本身。
6. `cudaHostRegister` 做的是锁页，不取消 host 到 device 的拷贝。
7. Release 之前的写，要在配对的 Acquire 观察到这次释放之后，才对后面的读可见。
8. io_uring 的提交接口是 `io_uring_enter`，不是 `io_submit`。
9. 序列长度 4096 的注意力矩阵是 4096×4096，不是 16K×16K。
10. batch 提高的是总吞吐。一次前向的时间除以 batch，不是单请求看到的 token 间隔。算例在 `02-Rust-推理运行时.md` 第 7.3 节。
11. 吞吐、碎片率、锁延迟若没有模型、硬件、batch、长度、精度和软件版本，就不能当容量承诺。
12. 两篇大纲若互相重复，不能当成两次独立核验。
