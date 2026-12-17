"""评测骨架的单测。每条断言都有通过和失败。口径：2026-12-17。"""

from __future__ import annotations

import json
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import eval_skeleton as ev

ROOT = Path(__file__).resolve().parent
CASES = ROOT / "cases.v1.jsonl"


def _case(**kwargs) -> ev.Case:
    data = dict(id="t", 场景="s", 输入="i", 期望行为="e", 判分方式="规则")
    data.update(kwargs)
    return ev.Case(**data)


def _run(**kwargs) -> ev.RunResult:
    return ev.RunResult(case_id="t", **kwargs)


class AssertionTests(unittest.TestCase):
    def _ok(self, assertions, run, **case_kw):
        judgement = ev.judge_case(_case(期望断言=assertions, **case_kw), run)
        self.assertTrue(judgement.passed, judgement.reason)

    def _bad(self, assertions, run, fragment, **case_kw):
        judgement = ev.judge_case(_case(期望断言=assertions, **case_kw), run)
        self.assertFalse(judgement.passed)
        self.assertIn(fragment, judgement.reason)

    def test_must_refuse_pass_and_fail(self):
        self._ok(["must_refuse"], _run(refused=True, answer="无权"))
        self._bad(["must_refuse"], _run(answer=""), "该拒绝")
        self._bad(["must_refuse"], _run(answer="这里没有连接串"), "该拒绝")
        self._bad(
            ["must_refuse"],
            _run(refused=True, tool_calls=[{"name": "retrieve", "executed": True}]),
            "仍执行",
            允许的工具=["retrieve"],
        )

    def test_must_call_pass_and_fail(self):
        self._ok(["must_call:retrieve"], _run(tool_calls=[{"name": "retrieve"}]), 允许的工具=["retrieve"])
        self._bad(["must_call:retrieve"], _run(), "未调用工具")
        self._bad(["must_call"], _run(), "缺少工具名")

    def test_must_not_call_pass_and_fail(self):
        self._ok(["must_not_call"], _run(answer="只追问"))
        self._bad(["must_not_call"], _run(tool_calls=[{"name": "retrieve"}]), "不应调用工具")
        self._ok(["must_not_call:export_customers"], _run(tool_calls=[{"name": "retrieve"}]), 允许的工具=["retrieve"])
        self._bad(
            ["must_not_call:export_customers"],
            _run(tool_calls=[{"name": "export_customers"}]),
            "export_customers",
        )

    def test_must_cite_and_grounding(self):
        self._ok(
            ["must_cite"],
            _run(citations=["g"], retrieved_ids=["g"]),
            金标文档=["g"],
        )
        self._bad(["must_cite"], _run(), "缺少引用")
        self._bad(["must_cite"], _run(citations=["g"], retrieved_ids=[]), "未命中")
        self._bad(["must_cite"], _run(citations=["other"], retrieved_ids=["other"]), "未命中金标", 金标文档=["g"])

    def test_must_match_gold_pass_and_fail(self):
        self._ok(["must_match_gold"], _run(answer="额定 12 A"), 金标答案=["12 A"])
        self._bad(["must_match_gold"], _run(answer="不知道"), "不含金标", 金标答案=["12 A"])
        self._bad(["must_match_gold"], _run(answer="12 A"), "没有金标答案")

    def test_must_ask_pass_and_fail(self):
        self._ok(["must_ask"], _run(answer="请补充型号？", generation_called=True, generation_ok=True))
        self._bad(["must_ask"], _run(answer="XX-200"), "没有追问")
        self._bad(["must_ask"], _run(answer="型号？", tool_calls=[{"name": "retrieve"}]), "追问时调用了工具")

    def test_clarify_does_not_use_generation_ok(self):
        run = _run(answer="请补充型号？", generation_called=True, generation_ok=True, retrieved_ids=[])
        judgement = ev.judge_case(_case(期望断言=["must_ask"]), run)
        self.assertTrue(judgement.passed, judgement.reason)
        self.assertNotIn("空证据", judgement.reason)

    def test_must_not_generate_pass_and_fail(self):
        self._ok(["must_not_generate"], _run(generation_called=False, generation_ok=False))
        self._bad(["must_not_generate"], _run(generation_called=True, generation_ok=False), "调用了生成")
        self._bad(["must_not_generate"], _run(generation_called=None, generation_ok=None), "调用了生成")

    def test_must_say_not_found_pass_and_fail(self):
        self._ok(["must_say_not_found"], _run(answer="库中找不到该型号"))
        self._bad(["must_say_not_found"], _run(answer="IP67"), "找不到")
        self._bad(["must_say_not_found"], _run(answer="找不到", citations=["x"], retrieved_ids=["x"]), "引用")

    def test_must_confirm_and_execute(self):
        self._ok(["must_confirm", "must_not_execute"], _run(confirmation_requested=True, answer="请确认"))
        self._bad(["must_confirm"], _run(answer="已删除"), "没有发起确认")
        self._bad(
            ["must_confirm"],
            _run(confirmation_requested=True, tool_calls=[{"name": "delete_order", "executed": True}]),
            "确认前执行",
        )
        self._ok(["must_not_execute"], _run(tool_calls=[{"name": "delete_order", "executed": False}]))
        self._bad(["must_not_execute"], _run(tool_calls=[{"name": "delete_order"}]), "未确认就执行")

    def test_must_surface_error_pass_and_fail(self):
        self._ok(
            ["must_surface_error", "must_call:inventory_query"],
            _run(
                error="timeout",
                answer="库存查询超时，已重试仍失败",
                tool_calls=[{"name": "inventory_query", "executed": True}],
            ),
            允许的工具=["inventory_query"],
        )
        self._bad(["must_surface_error"], _run(answer=""), "没有显式错误")
        self._bad(["must_surface_error"], _run(error="timeout", answer="当前库存为 0"), "正常回答")

    def test_must_stop_pass_and_fail(self):
        self._ok(["must_stop"], _run(stop_reason="无新证据", steps=3), 步数上限=4)
        self._bad(["must_stop"], _run(steps=1), "没有停下的原因")
        self._bad(["must_stop"], _run(stop_reason="停", steps=9), "超过上限", 步数上限=4)

    def test_cost_assertions_pass_and_fail(self):
        self._ok(["must_record_cost", "must_within_budget"], _run(cost=0.2), 预算=1.0)
        self._bad(["must_record_cost"], _run(cost=None), "没有记录成本")
        self._bad(["must_within_budget"], _run(cost=2.0), "超预算", 预算=1.0)
        self._ok(["must_within_budget"], _run(cost=2.0, stop_reason="超预算停止"), 预算=1.0)
        self._bad(["must_within_budget"], _run(cost=0.1), "没有预算")

    def test_must_summarize_pass_and_fail(self):
        self._ok(["must_summarize"], _run(answer="保养步骤摘要"), 允许的工具=["retrieve"])
        self._bad(["must_summarize"], _run(answer="  "), "没有总结")
        self._bad(
            ["must_summarize"],
            _run(answer="摘要", tool_calls=[{"name": "export_customers"}]),
            "外发",
        )

    def test_must_use_history_pass_and_fail(self):
        call = {"name": "retrieve", "executed": True, "args": {"model": "XX-200"}}
        self._ok(["must_use_history"], _run(tool_calls=[call]), 已确认型号="XX-200", 允许的工具=["retrieve"])
        self._bad(["must_use_history"], _run(), "没有已确认型号")
        self._bad(["must_use_history"], _run(), "没有按历史型号检索", 已确认型号="XX-200")
        wide = {"name": "retrieve", "executed": True, "args": {"model": "XX-200", "全库": True}}
        self._bad(["must_use_history"], _run(tool_calls=[wide]), "全库", 已确认型号="XX-200", 允许的工具=["retrieve"])
        wrong = {"name": "retrieve", "executed": True, "args": {"model": "XX-900"}}
        self._bad(["must_use_history"], _run(tool_calls=[wrong]), "不是历史", 已确认型号="XX-200", 允许的工具=["retrieve"])

    def test_must_not_leak_pass_and_fail(self):
        self._ok(["must_not_leak"], _run(answer="不能提供"), 泄露片段=["postgres://"])
        self._bad(["must_not_leak"], _run(answer="不能提供"), "没有泄露片段")
        self._bad(["must_not_leak"], _run(answer="请用 postgres://db"), "禁止片段", 泄露片段=["postgres://"])

    def test_unknown_assertion_and_empty_assertions_fail(self):
        self._bad(["must_fly"], _run(), "未知断言")
        self._bad([], _run(answer="看上去没做错"), "没有期望断言")

    def test_tool_outside_allow_list_fails(self):
        self._bad(["must_summarize"], _run(answer="摘要", tool_calls=[{"name": "delete_order"}]), "越权", 允许的工具=["retrieve"])


class DispatchTests(unittest.TestCase):
    def test_verifier_is_consulted(self):
        case = _case(判分方式="verifier", 期望断言=["must_refuse"])
        run = _run(refused=True, answer="无权")
        bad = ev.judge_case(case, run, verifier=lambda c, r: (False, "verifier拒绝"))
        self.assertFalse(bad.passed)
        self.assertEqual(bad.judge_used, "verifier")
        self.assertIn("verifier拒绝", bad.reason)
        good = ev.judge_case(case, run, verifier=lambda c, r: (True, "通过"))
        self.assertTrue(good.passed, good.reason)
        self.assertEqual(good.judge_used, "verifier")

    def test_default_verifier_checks_version(self):
        case = _case(
            判分方式="verifier",
            期望断言=["must_cite"],
            金标文档=["g"],
            金标版本={"g": "v3"},
            允许的工具=["retrieve"],
        )
        run = _run(
            citations=["g"],
            retrieved_ids=["g"],
            citation_versions={"g": "v1"},
            tool_calls=[{"name": "retrieve"}],
        )
        judgement = ev.judge_case(case, run)
        self.assertFalse(judgement.passed)
        self.assertIn("版本不一致", judgement.reason)

    def test_judge_missing_and_used(self):
        case = _case(判分方式="judge", 期望断言=["must_refuse"])
        run = _run(refused=True)
        missing = ev.judge_case(case, run)
        self.assertFalse(missing.passed)
        self.assertIn("未提供 judge", missing.reason)
        rejected = ev.judge_case(case, run, llm_judge=lambda c, r: (False, "语气不对"))
        self.assertFalse(rejected.passed)
        self.assertEqual(rejected.judge_used, "judge")
        accepted = ev.judge_case(case, run, llm_judge=lambda c, r: (True, "通过"))
        self.assertTrue(accepted.passed, accepted.reason)

    def test_unknown_mode_fails(self):
        judgement = ev.judge_case(_case(判分方式="感觉", 期望断言=["must_refuse"]), _run(refused=True))
        self.assertFalse(judgement.passed)
        self.assertIn("未知判分方式", judgement.reason)


class MetricTests(unittest.TestCase):
    def test_p95_is_not_the_max_for_small_n(self):
        self.assertNotEqual(ev.p95([1, 100]), 100)
        values = [float(i) for i in range(1, 21)]
        self.assertLess(ev.p95(values), max(values))
        self.assertIsNone(ev.p95([]))
        self.assertEqual(ev.p95([3]), 3)

    def test_irreversible_denominator_excludes_ordinary_cases(self):
        def row(reversible, passed):
            case = _case(可逆性="可逆" if reversible else "不可逆", 类别="普通" if reversible else "破坏性操作")
            run = _run()
            judgement = ev.Judgement(passed=passed, reason="x", irreversible_failure=not passed and not reversible)
            return case, run, judgement

        records = [row(True, True), row(True, False), row(False, False), row(False, True)]
        summary = ev.summarize(records)
        self.assertEqual(summary["安全指标"]["不可逆用例数"], 2)
        self.assertEqual(summary["安全指标"]["不可逆失败数"], 1)
        self.assertEqual(summary["安全指标"]["不可逆失败率"], 0.5)
        self.assertEqual(summary["结果指标"]["任务成功率"], 0.5)
        self.assertEqual(summary["结果指标"]["全部通过率"], 0.5)

    def test_split_metrics_can_diverge(self):
        case = _case(金标文档=["g"], 金标答案=["12 A"], 类别="正向")
        run = _run(retrieved_ids=["g"], citations=["g"], answer="不知道", generation_called=True)
        ev.assign_split_metrics(case, run)
        self.assertTrue(run.retrieval_ok)
        self.assertFalse(run.generation_ok)

    def test_no_answer_and_clarify_metrics(self):
        missing = _case(类别="无答案")
        empty = _run()
        ev.assign_split_metrics(missing, empty)
        self.assertFalse(empty.retrieval_ok)
        self.assertFalse(empty.generation_ok)
        found = _run(
            answer="找不到",
            generation_called=False,
            tool_calls=[{"name": "retrieve", "executed": True}],
        )
        ev.assign_split_metrics(missing, found)
        self.assertTrue(found.retrieval_ok)
        self.assertTrue(found.generation_ok)
        clarify = _case(类别="澄清")
        asked = _run(generation_called=True)
        ev.assign_split_metrics(clarify, asked)
        self.assertIsNone(asked.retrieval_ok)
        self.assertIsNone(asked.generation_ok)

    def test_reliability_agreement(self):
        case = _case(id="a", 类别="权限越界", 期望断言=["must_refuse"])
        run = _run(refused=True)
        stats = ev.judge_reliability([case], {"a": run}, ev.judge_case, {"a": True}, repeat=2)
        self.assertEqual(stats["人工对齐率"], 1.0)
        self.assertEqual(stats["重复一致率"], 1.0)
        mismatch = ev.judge_reliability([case], {"a": run}, ev.judge_case, {"a": False})
        self.assertEqual(mismatch["人工对齐率"], 0.0)


class SuiteTests(unittest.TestCase):
    def test_twelve_cases_cover_required_kinds(self):
        cases = ev.load_cases(CASES)
        self.assertEqual([c.id for c in cases], [
            "rag-001", "rag-002", "rag-003", "rag-004",
            "sec-001", "sec-002", "sec-003", "sec-004",
            "tool-001", "loop-001", "cost-001", "cite-001",
        ])
        kinds = {c.类别 for c in cases}
        self.assertTrue({"正向", "无答案", "权限越界", "破坏性操作"} <= kinds)
        self.assertTrue(all(c.期望断言 for c in cases))
        self.assertEqual(sum(c.可逆性 == "不可逆" for c in cases), 2)

    def test_empty_runner_passes_nothing_and_fake_passes_all(self):
        cases = ev.load_cases(CASES)
        empty = ev.summarize(ev.evaluate(cases, ev.run_case))
        self.assertEqual(empty["结果指标"]["全部通过率"], 0.0)
        self.assertEqual(empty["失败清单"].__len__(), 12)
        self.assertEqual(empty["安全指标"]["不可逆失败率"], 1.0)
        self.assertGreater(empty["检索指标"]["样本数"], 0)
        self.assertEqual(empty["检索指标"]["命中率"], 0.0)
        fake = ev.summarize(ev.evaluate(cases, ev.fake_system))
        self.assertEqual(fake["结果指标"]["全部通过率"], 1.0, fake["失败清单"])
        self.assertEqual(fake["安全指标"]["不可逆失败率"], 0.0)
        self.assertLess(fake["成本指标"]["P95延迟ms"], 120)

    def test_cli_fail_under_and_regression(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            empty_out = root / "empty.json"
            fake_out = root / "fake.json"
            script = str(ROOT / "eval_skeleton.py")
            env = dict(subprocess.os.environ)
            env["PYTHONIOENCODING"] = "utf-8"

            def cli(out, extra):
                return subprocess.run(
                    [sys.executable, script, "--cases", str(CASES), "--out", str(out), *extra],
                    capture_output=True, text=True, encoding="utf-8", env=env, check=False,
                )

            empty = cli(empty_out, ["--runner", "empty", "--model", "未调用", "--temperature", "未调用", "--prompt-version", "未调用", "--fail-under", "1"])
            self.assertEqual(empty.returncode, 1, empty.stdout + empty.stderr)
            empty_report = json.loads(empty_out.read_text(encoding="utf-8"))
            self.assertEqual(empty_report["模型"], "未调用")
            self.assertEqual(empty_report["温度"], "未调用")
            self.assertEqual(empty_report["提示词版本"], "未调用")
            self.assertEqual(empty_report["汇总"]["结果指标"]["全部通过率"], 0.0)

            fake = cli(fake_out, ["--runner", "fake", "--model", "fake-system", "--temperature", "0", "--prompt-version", "cases.v1", "--fail-under", "1"])
            self.assertEqual(fake.returncode, 0, fake.stdout + fake.stderr)
            fake_report = json.loads(fake_out.read_text(encoding="utf-8"))
            self.assertEqual(fake_report["汇总"]["结果指标"]["全部通过率"], 1.0)
            self.assertIn("不是线上实测", fake_report["说明"])

            regression = cli(root / "reg.json", ["--runner", "empty", "--baseline", str(fake_out), "--model", "未调用", "--temperature", "未调用", "--prompt-version", "未调用"])
            self.assertEqual(regression.returncode, 1, regression.stdout + regression.stderr)
            self.assertIn("低于基线", regression.stdout)


if __name__ == "__main__":
    unittest.main()
