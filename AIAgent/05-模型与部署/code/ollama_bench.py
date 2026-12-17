"""Ollama 固定题基准。只用标准库；输出含每次请求明细和聚合指标。"""

from __future__ import annotations

import json
import time
import urllib.request
from concurrent.futures import ThreadPoolExecutor
from datetime import UTC, datetime
from functools import partial
from pathlib import Path

URL = "http://127.0.0.1:11434/api/generate"
MODEL = "xrag-qwen3-14b:latest"
OUT = Path(__file__).with_name("ollama-bench-result.json")
PROMPT = "请用三个要点解释什么是检索增强生成，每点一句话。"


def request(index: int, concurrency: int, warmup: bool = False) -> dict:
    payload = {
        "model": MODEL,
        "prompt": PROMPT,
        "stream": True,
        "think": False,
        "keep_alive": "10m",
        "options": {
            "num_ctx": 16384,
            "num_predict": 16 if warmup else 64,
            "temperature": 0,
        },
    }
    req = urllib.request.Request(
        URL,
        data=json.dumps(payload).encode("utf-8"),
        headers={"Content-Type": "application/json"},
        method="POST",
    )
    started = time.perf_counter()
    ttft = None
    final = None
    chunks = 0
    with urllib.request.urlopen(req, timeout=300) as response:
        for raw in response:
            chunks += 1
            data = json.loads(raw)
            if ttft is None and (data.get("response") or data.get("thinking")):
                ttft = time.perf_counter() - started
            if data.get("done"):
                final = data
    ended = time.perf_counter()
    if final is None:
        raise RuntimeError("missing final response")
    if final.get("done_reason") not in {"stop", "length"}:
        raise RuntimeError(f"unexpected done_reason: {final.get('done_reason')}")
    return {
        "index": index,
        "concurrency": concurrency,
        "warmup": warmup,
        "wall_s": ended - started,
        "ttft_s": ttft,
        "chunks": chunks,
        "prompt_eval_count": final.get("prompt_eval_count"),
        "prompt_eval_cached_count": final.get("prompt_eval_cached_count"),
        "prompt_eval_duration_ns": final.get("prompt_eval_duration"),
        "eval_count": final.get("eval_count"),
        "eval_duration_ns": final.get("eval_duration"),
        "load_duration_ns": final.get("load_duration"),
        "total_duration_ns": final.get("total_duration"),
    }


def percentile(values: list[float], p: float) -> float | None:
    if not values:
        return None
    values = sorted(values)
    if len(values) == 1:
        return values[0]
    pos = (len(values) - 1) * p
    lo = int(pos)
    hi = min(lo + 1, len(values) - 1)
    return values[lo] + (values[hi] - values[lo]) * (pos - lo)


def summarize(runs: list[dict]) -> dict:
    ttft = [r["ttft_s"] * 1000 for r in runs if r["ttft_s"] is not None]
    tpot = [
        r["eval_duration_ns"] / r["eval_count"] / 1_000_000
        for r in runs
        if r["eval_duration_ns"] and r["eval_count"]
    ]
    sequential = [r["wall_s"] for r in runs if r["concurrency"] == 1]
    parallel = [r["wall_s"] for r in runs if r["concurrency"] > 1]
    wall = sum(sequential) if sequential else max(parallel)
    output_tokens = sum(r["eval_count"] or 0 for r in runs)
    prompts = sum(r["prompt_eval_count"] or 0 for r in runs)
    cached = sum(r["prompt_eval_cached_count"] or 0 for r in runs)
    return {
        "requests": len(runs),
        "ttft_p50_ms": percentile(ttft, 0.50),
        "ttft_p95_ms": percentile(ttft, 0.95),
        "tpot_p95_ms": percentile(tpot, 0.95),
        "aggregate_output_tokens": output_tokens,
        "wall_s": wall,
        "aggregate_output_tokens_per_s": output_tokens / wall,
        "prompt_eval_cached_ratio": cached / prompts if prompts else None,
    }


def main() -> None:
    warmup = request(0, 1, warmup=True)
    groups = {}
    runs = {}
    for concurrency, count in ((1, 3), (4, 4)):
        batch_started = time.perf_counter()
        with ThreadPoolExecutor(max_workers=concurrency) as pool:
            current = list(
                pool.map(partial(request, concurrency=concurrency), range(count))
            )
        batch_wall = time.perf_counter() - batch_started
        runs[concurrency] = current
        groups[str(concurrency)] = summarize(current)
        groups[str(concurrency)]["batch_wall_s"] = batch_wall
        groups[str(concurrency)]["batch_output_tokens_per_s"] = (
            sum(r["eval_count"] or 0 for r in current) / batch_wall
        )
    result = {
        "timestamp_utc": datetime.now(UTC).isoformat(),
        "url": URL,
        "model": MODEL,
        "prompt": PROMPT,
        "options": {"num_ctx": 16384, "num_predict": 64, "temperature": 0},
        "warmup": warmup,
        "summary": groups,
        "runs": runs,
    }
    OUT.write_text(json.dumps(result, ensure_ascii=False, indent=2), encoding="utf-8")
    print(json.dumps(groups, ensure_ascii=False, indent=2))


if __name__ == "__main__":
    main()
