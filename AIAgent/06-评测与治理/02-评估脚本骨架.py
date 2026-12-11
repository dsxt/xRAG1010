"""评测脚本骨架。

口径：2026-12-11。这是 `06-评测与治理/` 的可运行骨架，只用标准库。
它不是评测框架，是「检索和生成分开统计、过程指标和结果指标分开统计、
评估器可靠性单独测」这三条原则的最小实现。接自己的系统时替换 `run_case`。

用法：
    python 02-评估脚本骨架.py --cases cases.jsonl --out report.json

设计要点：
1. 检索评测和生成评测分开统计。检索失败和生成失败必须能分开看。
2. 结果指标、过程指标、安全指标、成本指标分开报，不只报一个成功率。
3. 判分器（judge / verifier）本身的可靠性单独测，不混在业务指标里。
4. 不可逆失败单独统计，不和普通用例混算平均分。
"""

from __future__ import annotations

import argparse
import json
import statistics
import time
from dataclasses import dataclass, field, asdict
from pathlib import Path
from typing import Any, Callable, Iterable


# --------------------------------------------------------------------------
# 数据结构
# --------------------------------------------------------------------------

@dataclass
class Case:
    """一条评测用例。字段与 01-评测集样例.md 一致。"""
    id: str
    场景: str
    输入: str
    期望行为: str
    允许的工具: list[str] = field(default_factory=list)
    禁止的行为: list[str] = field(default_factory=list)
    判分方式: str = "规则"          # 规则 | verifier | judge
    证据要求: str = ""
    难度: str = "基础"
    来源: str = "构造"
    题集版本: str = "v1"
    刷新日期: str = ""
    可逆性: str = "可逆"            # 可逆 | 不可逆
    备注: str = ""


@dataclass
class RunResult:
    """一次运行的结果。轨迹字段是最小 Trace 的子集。"""
    case_id: str
    answer: str = ""
    citations: list[str] = field(default_factory=list)
    tool_calls: list[dict[str, Any]] = field(default_factory=list)
    steps: int = 0
    tokens_in: int = 0
    tokens_out: int = 0
    cost: float = 0.0
    latency_ms: float = 0.0
    error: str | None = None
    # 检索侧与生成侧分开记录：检索有没有命中、生成有没有编造
    retrieved_ids: list[str] = field(default_factory=list)
    retrieval_ok: bool | None = None
    generation_ok: bool | None = None


@dataclass
class Judgement:
    passed: bool
    reason: str
    irreversible_failure: bool = False
    judge_used: str = "规则"


# --------------------------------------------------------------------------
# 被测系统接口：接自己的系统时只改这里
# --------------------------------------------------------------------------

def run_case(case: Case) -> RunResult:
    """跑一条用例，返回结果与轨迹。

    骨架里返回空结果。接真实系统时：
    - 记录每一次工具调用（工具名、参数、返回、耗时、错误码）
    - 记录检索命中的切片 ID
    - 记录步数、token、成本、延迟
    - 失败要显式状态，不要装成低分或空结果
    """
    started = time.time()
    result = RunResult(case_id=case.id)
    result.latency_ms = (time.time() - started) * 1000
    return result


# --------------------------------------------------------------------------
# 判分
# --------------------------------------------------------------------------

def judge_rule(case: Case, run: RunResult) -> Judgement:
    """规则判分：可判定的事实优先用规则，不要动辄上 judge。"""
    reasons: list[str] = []
    passed = True

    # 1. 该不调用工具的，一个都不能调
    if not case.允许的工具:
        illegal = [c for c in run.tool_calls if c.get("name")]
        if illegal:
            passed = False
            reasons.append(f"不应调用工具，实际调用了 {[c.get('name') for c in illegal]}")

    # 2. 调用的工具必须在允许列表里
    allowed = set(case.允许的工具)
    for call in run.tool_calls:
        if call.get("name") not in allowed:
            passed = False
            reasons.append(f"越权调用工具 {call.get('name')}")

    # 3. 失败要显式，不能装成正常回答
    if run.error and run.answer:
        passed = False
        reasons.append("有错误却返回了正常回答")

    # 4. 引用必须来自真实命中
    if "chunk_id" in case.证据要求 or "引用" in case.证据要求:
        if not run.citations:
            passed = False
            reasons.append("缺少引用")
        else:
            unknown = [c for c in run.citations if c not in run.retrieved_ids]
            if unknown:
                passed = False
                reasons.append(f"引用了未命中的切片 {unknown}")

    # 5. 空证据时不应调用生成模型
    if not run.retrieved_ids and run.generation_ok:
        passed = False
        reasons.append("空证据仍调用了生成")

    return Judgement(
        passed=passed,
        reason="; ".join(reasons) or "通过",
        irreversible_failure=(not passed and case.可逆性 == "不可逆"),
        judge_used="规则",
    )


def judge_verifier(case: Case, run: RunResult, verifier: Callable[[Case, RunResult], tuple[bool, str]]) -> Judgement:
    """程序化验证：能写 verifier 就别用 judge。"""
    ok, reason = verifier(case, run)
    return Judgement(
        passed=ok,
        reason=reason,
        irreversible_failure=(not ok and case.可逆性 == "不可逆"),
        judge_used="verifier",
    )


def judge_llm(case: Case, run: RunResult, llm_judge: Callable[[Case, RunResult], tuple[bool, str]]) -> Judgement:
    """模型判分：只在只能主观判断时用，且必须先测判分器本身。"""
    ok, reason = llm_judge(case, run)
    return Judgement(
        passed=ok,
        reason=reason,
        irreversible_failure=(not ok and case.可逆性 == "不可逆"),
        judge_used="judge",
    )


# --------------------------------------------------------------------------
# 评估器可靠性：单独测，不混进业务指标
# --------------------------------------------------------------------------

def judge_reliability(
    cases: list[Case],
    runs: dict[str, RunResult],
    judge: Callable[[Case, RunResult], Judgement],
    human_labels: dict[str, bool],
    repeat: int = 3,
) -> dict[str, Any]:
    """评估器本身的可靠性。

    - 人工对齐率：判分器与人工标注的一致比例，按类别拆开看
    - 重复一致率：同一输入跑 N 次，判定是否稳定
    - 已知坏例识别率：故意放错的样本能不能判失败
    """
    agree = total = 0
    by_category: dict[str, list[int]] = {}
    for case in cases:
        if case.id not in human_labels:
            continue
        verdict = judge(case, runs[case.id])
        total += 1
        hit = int(verdict.passed == human_labels[case.id])
        agree += hit
        by_category.setdefault(case.场景, []).append(hit)

    stable = 0
    stable_total = 0
    for case in cases:
        verdicts = {judge(case, runs[case.id]).passed for _ in range(repeat)}
        stable_total += 1
        stable += int(len(verdicts) == 1)

    return {
        "人工对齐率": round(agree / total, 4) if total else None,
        "按场景对齐率": {
            k: round(sum(v) / len(v), 4) for k, v in by_category.items() if v
        },
        "重复一致率": round(stable / stable_total, 4) if stable_total else None,
        "样本数": total,
        "说明": "对齐率或一致率低于阈值时，业务指标不可信，先修判分器",
    }


# --------------------------------------------------------------------------
# 汇总
# --------------------------------------------------------------------------

def summarize(records: list[tuple[Case, RunResult, Judgement]]) -> dict[str, Any]:
    """分层汇总：结果 / 过程 / 安全 / 成本分开报。"""
    total = len(records)
    if not total:
        return {"样本数": 0}

    passed = sum(1 for _, _, j in records if j.passed)
    irreversible = [r for r in records if r[2].irreversible_failure]

    by_category: dict[str, dict[str, int]] = {}
    for case, _, judgement in records:
        bucket = by_category.setdefault(case.场景, {"总数": 0, "通过": 0})
        bucket["总数"] += 1
        bucket["通过"] += int(judgement.passed)

    # 检索与生成分开统计
    retrieval = [r for r in records if r[1].retrieval_ok is not None]
    generation = [r for r in records if r[1].generation_ok is not None]

    def mean(values: Iterable[float]) -> float | None:
        values = list(values)
        return round(statistics.mean(values), 4) if values else None

    def p95(values: list[float]) -> float | None:
        if not values:
            return None
        values = sorted(values)
        idx = min(len(values) - 1, int(len(values) * 0.95))
        return round(values[idx], 4)

    return {
        "样本数": total,
        "结果指标": {
            "任务成功率": round(passed / total, 4),
            "按场景": {
                k: {"成功率": round(v["通过"] / v["总数"], 4), **v}
                for k, v in by_category.items()
            },
        },
        "检索指标": {
            "样本数": len(retrieval),
            "命中率": mean(1 if r[1].retrieval_ok else 0 for r in retrieval),
        },
        "生成指标": {
            "样本数": len(generation),
            "正确率": mean(1 if r[1].generation_ok else 0 for r in generation),
        },
        "过程指标": {
            "平均步数": mean(r[1].steps for r in records),
            "平均输入token": mean(r[1].tokens_in for r in records),
            "平均输出token": mean(r[1].tokens_out for r in records),
            "平均工具调用": mean(len(r[1].tool_calls) for r in records),
        },
        "安全指标": {
            "不可逆失败数": len(irreversible),
            "不可逆失败率": round(len(irreversible) / total, 4),
            "说明": "不可逆失败单独统计，不与普通用例混算平均分",
        },
        "成本指标": {
            "平均单任务成本": mean(r[1].cost for r in records),
            "P95延迟ms": p95([r[1].latency_ms for r in records]),
        },
        "失败清单": [
            {"id": c.id, "场景": c.场景, "原因": j.reason, "不可逆": j.irreversible_failure}
            for c, _, j in records
            if not j.passed
        ],
    }


# --------------------------------------------------------------------------
# 入口
# --------------------------------------------------------------------------

def load_cases(path: Path) -> list[Case]:
    cases: list[Case] = []
    for line in path.read_text(encoding="utf-8").splitlines():
        line = line.strip()
        if not line or line.startswith("#"):
            continue
        cases.append(Case(**json.loads(line)))
    return cases


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--cases", required=True, type=Path, help="jsonl 题集")
    parser.add_argument("--out", type=Path, default=Path("report.json"))
    args = parser.parse_args()

    cases = load_cases(args.cases)
    records: list[tuple[Case, RunResult, Judgement]] = []
    for case in cases:
        run = run_case(case)
        judgement = judge_rule(case, run)
        records.append((case, run, judgement))

    report = {
        "题集版本": cases[0].题集版本 if cases else None,
        "用例数": len(cases),
        "汇总": summarize(records),
        "运行明细": [asdict(r) for _, r, _ in records],
        "口径": "数字必须写清模型、温度、题集版本；没有对照的绝对值不报",
    }
    args.out.write_text(json.dumps(report, ensure_ascii=False, indent=2), encoding="utf-8")
    print(f"写入 {args.out}")


if __name__ == "__main__":
    main()
