# -*- coding: utf-8 -*-
"""只读扫描 AIAgent/，不改文件。

检查项对应《改进方案-2026-12-16》工作包 P0：
1. 反引号和 Markdown 链接里的 .md / .py 路径是否存在
2. 各模块 00 地图的直接子文件是否被点名，地图里的路径是否存在；总纲 §2.3 的编号范围是否盖住磁盘上的编号文件
3. 超过 1500 行的文件。素材目录不计入。写明理由的长文见 LONG_EXEMPT
4. 禁用模式：第 N 周、N/N/N 天、N～N 周、薪资区间
5. 文首 10 行内没有「口径」或「核验」（素材目录豁免）
6. 同一父标题下重复的标题编号。`13.NEW` 这类点号后紧接字母的标记不是章节号
7. 表格行之间夹了引用块

素材目录（面经、视频转写、力扣、机制素材、HR 面）不查 3、4、5、6：那些是原文，方案要求不改写。
依赖目录和构建产物不扫描。
《改进方案-2026-12-16.md》本身含这些模式的说明，整篇豁免。
"""

from __future__ import annotations

import argparse
import re
import sys
from collections import defaultdict
from pathlib import Path

REPO = Path(__file__).resolve().parents[1]
AIAGENT = REPO / "AIAgent"
LINE_LIMIT = 1500
# 方案第 7 节的验收是约 2000 行。这些文件超过扫描线，理由写在这里，不拆。
LONG_EXEMPT = {
    "10-面试/02-题库/01-面试题汇总.md": "347 题序号连续，拆开就断号。超过约 2000 行，仍不拆。",
    "10-面试/02-题库/02-面试题汇总-初级.md": "219 题序号连续，拆开就断号。超过约 2000 行，仍不拆。",
    "10-面试/01-手册/03-营销科技业务与项目.md": "同一岗位稿。第 2 部分已迁走，再拆会把自查和实战拆离。约 2090 行。",
    "10-面试/01-手册/07-Agent后端核心.md": "手册，低于约 2000 行。不删独有题。",
    "10-面试/01-手册/06-Django.md": "手册，低于约 2000 行。不删独有题。",
    "05-模型与部署/推理与部署/02-Rust-推理运行时.md": "课程正文，低于约 2000 行。不删公式和练习。",
    "04-Agent架构/学习路线/02-手写Agent与架构模式.md": "1510 行。独有内容保留，不为扫描线删 10 行。",
}

EXEMPT_FILES = {"改进方案-2026-12-16.md"}
MATERIAL_PREFIXES = (
    "10-面试/05-面经/",
    "10-面试/06-视频转写/",
    "10-面试/07-力扣/",
    "10-面试/03-机制与素材/",
    "10-面试/04-HR面/",
)

BACKTICK = re.compile(r"`([^`\n]+)`")
MD_LINK = re.compile(r"\[[^\]]*\]\(([^)\s]+\.(?:md|py))(?:#[^)\s]*)?\)", re.I)
EXTERNAL_ROOTS = {
    "docs",
    "packages",
    "skills",
    "src",
    "app",
    "backend",
    "node_modules",
    "references",
    "scripts",
}
MODULE_ROOTS = {f"{number:02d}-{name}" for number, name in (
    (1, "工程实践"),
    (2, "后端工程"),
    (3, "数据与知识"),
    (4, "Agent架构"),
    (5, "模型与部署"),
    (6, "评测与治理"),
    (7, "安全与权限"),
    (8, "工业与机器人"),
    (9, "方法论"),
    (10, "面试"),
)}
KNOWN_SUBDIRS = {
    "框架",
    "后端基础",
    "模型基础",
    "推理与部署",
    "AI提效与FDE",
    "规则提示词",
    "01-手册",
    "02-题库",
    "03-机制与素材",
    "04-HR面",
    "05-面经",
    "06-视频转写",
    "07-力扣",
    "学习路线",
    "code",
    "Pi源码",
    "面试题实战",
    "doc",
}
HEADING_ANY = re.compile(r"^(#{1,6})\s+(\S.*)$")
HEADING = re.compile(
    r"^(#{1,6})\s+(\d+(?:\.\d+)*)(?:\.(?:\s|$)|[\u3001](?:\s|$)|[ \t]|$)"
)
RANGE = re.compile(r"`(\d{2})`\s*[–—\-]+\s*`(\d{2})`")
FRAMEWORK_COUNT = re.compile(r"`框架/`（(\d+)\s*份）")
FORBIDDEN = (
    ("第N周", re.compile(r"第\s*\d+\s*周")),
    ("N/N/N天", re.compile(r"\d+/\d+/\d+\s*天")),
    ("N～N周", re.compile(r"\d+\s*[~～\-]\s*\d+\s*周")),
    ("薪资区间", re.compile(r"\d+\s*[~～\-]\s*\d+\s*[Kk]")),
)
SKIP_DIR_NAMES = {
    "node_modules",
    ".venv",
    "venv",
    "site-packages",
    "__pycache__",
    "dist",
    "build",
    ".pytest_cache",
    ".git",
}
SKIP_PATH_PARTS = (
    "backend/",
    "backend\\",
    "/app/",
    "\\app\\",
    "src/",
    "src\\",
    "node_modules",
    "components/",
    "pages/",
    "site-packages",
)


def rel(path: Path) -> str:
    try:
        return path.relative_to(AIAGENT).as_posix()
    except ValueError:
        return str(path)


def is_material(rel_path: str) -> bool:
    return rel_path.startswith(MATERIAL_PREFIXES)


def strip_fences(lines: list[str]) -> list[str]:
    out: list[str] = []
    in_fence = False
    for line in lines:
        if line.lstrip().startswith("```"):
            in_fence = not in_fence
            out.append("")
            continue
        out.append("" if in_fence else line)
    return out


def read_text(path: Path) -> str:
    return path.read_text(encoding="utf-8", errors="replace")


def iter_docs() -> list[Path]:
    docs = []
    for path in AIAGENT.rglob("*"):
        if not path.is_file():
            continue
        if any(part in SKIP_DIR_NAMES for part in path.parts):
            continue
        if path.suffix.lower() not in {".md", ".py"}:
            continue
        if path.name in EXEMPT_FILES:
            continue
        docs.append(path)
    return docs


def build_index(docs: list[Path]) -> dict[str, list[Path]]:
    index: dict[str, list[Path]] = defaultdict(list)
    for path in docs:
        index[path.name].append(path)
    return index


def module_dirs() -> list[Path]:
    return [p for p in AIAGENT.iterdir() if p.is_dir()]


def clean_token(token: str) -> str:
    token = token.strip().strip("\"'“”")
    token = re.split(r"\s+§", token)[0].strip()
    return token.rstrip(".,;:，。；：、）)")


def is_library_ref(token: str) -> bool:
    """只检查库内路径。外部仓库文档、缩写和带省略号的标题不算断链。"""
    if (
        not token
        or "*" in token
        or "…" in token
        or "..." in token
        or "<" in token
        or ">" in token
        or token.startswith("-")
    ):
        return False
    if not re.search(r"\.(md|py)$", token, re.I):
        return False
    norm = token.replace("\\", "/")
    if re.match(r"^[A-Za-z]:/", norm):
        return "xRAG" in token or "AIAgent" in token
    first = norm.split("/")[0]
    if first.lower() in EXTERNAL_ROOTS:
        return False
    if any(part in norm or part in norm.lower() for part in SKIP_PATH_PARTS):
        return False
    if "/" in norm:
        return first in MODULE_ROOTS or first in KNOWN_SUBDIRS or first == "doc"
    return bool(
        re.match(r"^\d{2}-.+\.(md|py)$", norm, re.I)
        or norm.startswith("传统后端-")
        or norm.startswith("大纲-")
    )


def resolve_path(token: str, source: Path, index: dict[str, list[Path]]) -> bool:
    token = clean_token(token)
    if not is_library_ref(token):
        return True
    candidate = Path(token)
    if candidate.is_absolute():
        return candidate.exists()
    rel_token = token.replace("\\", "/")
    options = [
        source.parent / rel_token,
        AIAGENT / rel_token,
        REPO / rel_token,
    ]
    options.extend(module / rel_token for module in module_dirs())
    if any(option.exists() for option in options):
        return True
    if "/" not in rel_token and "\\" not in token:
        return bool(index.get(Path(rel_token).name))
    return False


def extract_refs(text: str) -> list[tuple[int, str]]:
    refs: list[tuple[int, str]] = []
    for lineno, line in enumerate(text.splitlines(), 1):
        for match in BACKTICK.finditer(line):
            token = clean_token(match.group(1))
            if is_library_ref(token):
                refs.append((lineno, token))
        for match in MD_LINK.finditer(line):
            token = clean_token(match.group(1))
            if is_library_ref(token):
                refs.append((lineno, token))
        for match in re.finditer(r"[A-Za-z]:\\[^\s`\"'<>]+?\.(?:md|py)", line):
            token = clean_token(match.group(0))
            if ("xRAG" in token or "AIAgent" in token) and not Path(token).exists():
                refs.append((lineno, token))
    return refs


def check_refs(docs: list[Path], index: dict[str, list[Path]]) -> list[str]:
    hits: list[str] = []
    for path in docs:
        raw = read_text(path)
        stripped = "\n".join(strip_fences(raw.splitlines()))
        for lineno, token in extract_refs(stripped):
            if not resolve_path(token, path, index):
                hits.append(f"{rel(path)}:{lineno}: {clean_token(token)}")
    return hits


def check_maps(docs: list[Path], index: dict[str, list[Path]]) -> list[str]:
    hits: list[str] = []
    maps = [p for p in docs if p.name.startswith("00-") and p.suffix.lower() == ".md"]
    for map_path in maps:
        text = read_text(map_path)
        for child in sorted(map_path.parent.iterdir()):
            if not child.is_file():
                continue
            if child.suffix.lower() not in {".md", ".py"}:
                continue
            if child.name == map_path.name or child.name in EXEMPT_FILES:
                continue
            if child.name not in text:
                hits.append(f"地图未点名 {rel(map_path)} -> {child.name}")
        for lineno, token in extract_refs(text):
            if not resolve_path(token, map_path, index):
                hits.append(f"地图指向不存在的文件 {rel(map_path)}:{lineno}: {clean_token(token)}")
    hits.extend(check_overview())
    return hits


def check_overview() -> list[str]:
    overview_path = AIAGENT / "个人知识系统.md"
    if not overview_path.exists():
        return ["总纲不存在"]
    text = read_text(overview_path)
    start = text.find("### 2.3 ")
    end = text.find("### 2.4 ")
    if start < 0 or end < 0:
        return ["总纲找不到 §2.3"]
    section = text[start:end]
    hits: list[str] = []
    for module in module_dirs():
        marker = f"**`{module.name}/`**"
        pos = section.find(marker)
        if pos < 0:
            hits.append(f"总纲 §2.3 未登记模块 {module.name}")
            continue
        next_pos = section.find("\n**`", pos + len(marker))
        paragraph = section[pos: next_pos if next_pos > 0 else len(section)]
        hits.extend(uncovered_numbers(module, paragraph, module.name))
        for sub in sorted(p for p in module.iterdir() if p.is_dir()):
            if f"`{sub.name}/`" not in paragraph and f"{sub.name}/" not in paragraph:
                continue
            sub_pos = paragraph.find(sub.name + "/")
            window = paragraph[sub_pos: sub_pos + 240]
            hits.extend(uncovered_numbers(sub, window, f"{module.name}/{sub.name}"))
        count = FRAMEWORK_COUNT.search(paragraph)
        framework = module / "框架"
        if count and framework.is_dir():
            actual = len([p for p in framework.glob("*.md")])
            stated = int(count.group(1))
            if actual != stated:
                hits.append(f"总纲 §2.3 写 {module.name}/框架/ {stated} 份，磁盘上 {actual} 份")
    return hits


def uncovered_numbers(directory: Path, paragraph: str, label: str) -> list[str]:
    covered: set[int] = set()
    for match in RANGE.finditer(paragraph):
        covered.update(range(int(match.group(1)), int(match.group(2)) + 1))
    for match in re.finditer(r"`(\d{2})`", paragraph):
        covered.add(int(match.group(1)))
    for match in re.finditer(r"`(\d{2})-[^`/]+\.(?:md|py)`", paragraph):
        covered.add(int(match.group(1)))
    if not covered:
        return []
    hits = []
    for path in directory.glob("[0-9][0-9]-*.md"):
        number = int(path.name[:2])
        if number == 0 or number in covered:
            continue
        hits.append(f"总纲 §2.3 未登记 {label}/{path.name}")
    return hits


def check_long(docs: list[Path]) -> list[str]:
    hits = []
    for path in docs:
        rel_path = rel(path)
        if is_material(rel_path) or rel_path in LONG_EXEMPT:
            continue
        count = len(read_text(path).splitlines())
        if count > LINE_LIMIT:
            hits.append(f"{count}\t{rel_path}")
    hits.sort(key=lambda item: int(item.split("\t", 1)[0]), reverse=True)
    return hits


def check_forbidden(docs: list[Path]) -> list[str]:
    hits = []
    for path in docs:
        if is_material(rel(path)):
            continue
        lines = strip_fences(read_text(path).splitlines())
        for lineno, line in enumerate(lines, 1):
            for name, pattern in FORBIDDEN:
                if pattern.search(line):
                    hits.append(f"{rel(path)}:{lineno}: {name}: {line.strip()[:120]}")
    return hits


def check_headers(docs: list[Path]) -> list[str]:
    hits = []
    for path in docs:
        if path.suffix.lower() != ".md" or is_material(rel(path)):
            continue
        head = "\n".join(read_text(path).splitlines()[:10])
        if "口径" not in head and "核验" not in head:
            hits.append(rel(path))
    return hits


def check_duplicate_headings(docs: list[Path]) -> list[str]:
    hits = []
    for path in docs:
        if path.suffix.lower() != ".md" or is_material(rel(path)):
            continue
        seen: dict[tuple, list[int]] = defaultdict(list)
        stack: list[tuple[int, str]] = []
        for lineno, line in enumerate(strip_fences(read_text(path).splitlines()), 1):
            raw = line.strip()
            any_heading = HEADING_ANY.match(raw)
            if not any_heading:
                continue
            level = len(any_heading.group(1))
            while stack and stack[-1][0] >= level:
                stack.pop()
            parent = tuple(item[1] for item in stack)
            stack.append((level, any_heading.group(2)[:48]))
            match = HEADING.match(raw)
            if match:
                seen[(parent, match.group(1), match.group(2))].append(lineno)
        for (_parent, level, number), lines in seen.items():
            if len(lines) > 1:
                shown = ",".join(str(n) for n in lines[:8])
                hits.append(f"{rel(path)}: {level} {number} 重复于 {shown}")
    return hits


def check_tables(docs: list[Path]) -> list[str]:
    hits = []
    for path in docs:
        if path.suffix.lower() != ".md":
            continue
        lines = read_text(path).splitlines()
        for index, line in enumerate(lines):
            if not line.strip().startswith(">"):
                continue
            prev = previous_nonempty(lines, index)
            nxt = next_nonempty(lines, index)
            if prev is None or nxt is None:
                continue
            if lines[prev].strip().startswith("|") and lines[nxt].strip().startswith("|"):
                hits.append(f"{rel(path)}:{index + 1}: 表格行之间有引用块")
    return hits


def previous_nonempty(lines: list[str], index: int) -> int | None:
    cursor = index - 1
    while cursor >= 0 and not lines[cursor].strip():
        cursor -= 1
    return cursor if cursor >= 0 else None


def next_nonempty(lines: list[str], index: int) -> int | None:
    cursor = index + 1
    while cursor < len(lines) and not lines[cursor].strip():
        cursor += 1
    return cursor if cursor < len(lines) else None


def render(sections: list[tuple[str, list[str]]]) -> str:
    parts = ["kb_lint 基线", "扫描范围: AIAgent 下的 .md / .py，跳过依赖目录和构建产物", ""]
    for title, hits in sections:
        parts.append(f"## {title} ({len(hits)})")
        if hits:
            parts.extend(hits)
        else:
            parts.append("（无）")
        parts.append("")
    return "\n".join(parts).rstrip() + "\n"


def main() -> int:
    parser = argparse.ArgumentParser(description="只读检查 AIAgent 知识库")
    parser.add_argument("--out", type=Path, help="把报告写到这个文件（UTF-8）")
    args = parser.parse_args()
    if not AIAGENT.is_dir():
        print(f"找不到 {AIAGENT}", file=sys.stderr)
        return 2
    docs = iter_docs()
    index = build_index(docs)
    sections = [
        ("1 失效路径", check_refs(docs, index)),
        ("2 地图与总纲", check_maps(docs, index)),
        ("3 超过1500行", check_long(docs)),
        ("4 禁用模式", check_forbidden(docs)),
        ("5 文首缺口径或核验", check_headers(docs)),
        ("6 重复标题编号", check_duplicate_headings(docs)),
        ("7 表格中的引用块", check_tables(docs)),
    ]
    report = render(sections)
    exempt_lines = ["", "## 行数豁免（不计入第 3 项）"]
    for path, reason in LONG_EXEMPT.items():
        exempt_lines.append(f"{path}：{reason}")
    report = report.rstrip() + "\n" + "\n".join(exempt_lines) + "\n"
    if args.out:
        args.out.write_text(report, encoding="utf-8")
        print(f"wrote {args.out}")
    summary = [f"files={len(docs)}"]
    summary.extend(f"{title.split()[0]}={len(hits)}" for title, hits in sections)
    print(" ".join(summary))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
