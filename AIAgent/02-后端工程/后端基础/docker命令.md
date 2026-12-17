# 本机环境命令

> 口径：2026-12-16。性质：阅读笔记。这是一台机器上的命令便签，不是通用教程。
> 口令用环境变量占位，不把可用口令写进库。内网地址、本机路径和镜像加速地址都是示例，标了风险。

## 1. GPU 监控

AMD 显卡。命令只在装了对应驱动的机器上有用。

```bash
amd-smi static
amd-smi monitor -q
```

`monitor` 用 Ctrl+C 退出。

## 2. Python 虚拟环境

给上面的显卡检查脚本单独用一个环境，不装进系统 Python。

```bash
python3 -m venv ~/amdsmi-venv
source ~/amdsmi-venv/bin/activate
python check_gpu.py
deactivate
```

本机解析一份 PDF 的示例命令。路径是这台机器上的，换机器要改：

```bash
mineru -p D:\python\doc\hak180产品安全手册.pdf -o D:\python\output --backend pipeline
```

## 3. Docker 引擎

后台拉起当前目录的编排：

```bash
docker compose up -d
```

用编辑器打开编排文件：`code docker-compose.yml`。

镜像加速写在守护进程配置里。下面这几条是第三方镜像站，可能失效，也可能被换成别的内容。只在这台机器上用过，不作为默认源。

```bash
sudo tee /etc/docker/daemon.json <<-'EOF'
{
  "registry-mirrors": [
    "https://docker.1ms.run",
    "https://docker.xuanyuan.me",
    "https://docker.m.daocloud.io",
    "https://dockerpull.org",
    "https://docker.1panel.live"
  ]
}
EOF
```

## 4. Windows 端口转发

把 Windows 上的端口转到另一台内网机器。`192.168.3.17` 是当时那台机器的地址，不是固定值。`listenaddress=0.0.0.0` 会让这些端口对这台 Windows 能连到的网络开放，用完应删掉对应规则。

```powershell
$ports = @(7000, 9000, 9002, 9003, 19530, 9091, 27017)
foreach ($port in $ports) {
    netsh interface portproxy add v4tov4 listenport=$port listenaddress=0.0.0.0 connectport=$port connectaddress=192.168.3.17
    Write-Host "已将 Windows 端口 $port 转发至 192.168.3.17:$port"
}
```

## 5. Milvus GPU 编排

一份 GPU 版 Milvus 的编排备份。风险：`seccomp:unconfined` 关掉了容器的系统调用过滤；`/dev/kfd` 和 `/dev/dri` 把 GPU 设备交给容器；`/root/milvus` 是宿主机路径；19530 和 9091 发布到宿主机。口令不写死，运行前在环境里设置 `MINIO_ACCESS_KEY` 和 `MINIO_SECRET_KEY`。

```yaml
services:
  etcd:
    container_name: milvus-etcd
    image: quay.io/coreos/etcd:v3.5.18
    environment:
      - ETCD_AUTO_COMPACTION_MODE=revision
      - ETCD_AUTO_COMPACTION_RETENTION=1000
      - ETCD_QUOTA_BACKEND_BYTES=4294967296
      - ETCD_SNAPSHOT_COUNT=50000
    volumes:
      - ${DOCKER_VOLUME_DIRECTORY:-.}/volumes/etcd:/etcd
    command: etcd -advertise-client-urls=http://127.0.0.1:2379 -listen-client-urls http://0.0.0.0:2379 --data-dir /etcd
    healthcheck:
      test: ["CMD", "etcdctl", "endpoint", "health"]
      interval: 30s
      timeout: 20s
      retries: 3

  minio:
    container_name: milvus-minio
    image: minio/minio:RELEASE.2023-03-20T20-16-18Z
    environment:
      MINIO_ACCESS_KEY: ${MINIO_ACCESS_KEY}
      MINIO_SECRET_KEY: ${MINIO_SECRET_KEY}
    ports:
      - "9003:9001"
      - "9002:9000"
    volumes:
      - ${DOCKER_VOLUME_DIRECTORY:-.}/volumes/minio:/minio_data
    command: minio server /minio_data --console-address ":9001"
    healthcheck:
      test: ["CMD", "curl", "-f", "http://localhost:9000/minio/health/live"]
      interval: 30s
      timeout: 20s
      retries: 3

  standalone:
    container_name: milvus-standalone
    image: milvusdb/milvus:v2.5.5-gpu
    command: ["milvus", "run", "standalone"]
    security_opt:
      - seccomp:unconfined
    environment:
      ETCD_ENDPOINTS: etcd:2379
      MINIO_ADDRESS: minio:9000
      USE_GPU: "true"
    volumes:
      - ${DOCKER_VOLUME_DIRECTORY:-.}/volumes/milvus:/var/lib/milvus
    devices:
      - /dev/kfd:/dev/kfd
      - /dev/dri:/dev/dri
    healthcheck:
      test: ["CMD", "curl", "-f", "http://localhost:9091/healthz"]
      interval: 30s
      start_period: 90s
      timeout: 20s
      retries: 3
    ports:
      - "19530:19530"
      - "9091:9091"
    depends_on:
      - "etcd"
      - "minio"

  attu:
    container_name: milvus-attu
    image: zilliz/attu:v2.5.10
    environment:
      - MILVUS_URL=standalone:19530
      - ATTU_LOG_LEVEL=info
      - SERVER_NAME=auto_gui
      - SERVER_PORT=7000
    ports:
      - "7000:7000"
    volumes:
      - /root/milvus:/app/tls
    depends_on:
      - standalone

networks:
  default:
    name: milvus
```
