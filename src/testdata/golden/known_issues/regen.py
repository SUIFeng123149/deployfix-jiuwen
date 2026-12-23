"""已知故障模式库金标的参考侧生成器（python: src/deployfix/known_issues.py）。

用法（ext4 沙盒里跑，输出写回 D:）：
  python3 testdata/golden/known_issues/regen.py \
      --out-dir /mnt/d/.new_project/deployfix/testdata/golden/known_issues \
      --data-dir /mnt/d/.new_project/deployfix/internal/kb/known

两个产物：
  - `internal/kb/known/issues.json`：**12 条模式的数据本体**（逐字节从 Python 导出，Go 侧 //go:embed）。
    为什么用数据文件而不是手抄成 Go 字面量：这 400 行是**内容**不是逻辑（同 services 的三个 TOML），
    抄一份必然漂移；sha256 写进 expected.json 守住"Go 嵌的就是参考实现那一份"。
  - `testdata/golden/known_issues/expected.json`：数据 sha + 行为面（match / render / checklist）。
"""
from __future__ import annotations

import argparse
import hashlib
import json
import pathlib
import sys

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix import known_issues as K  # noqa: E402

DATA_NAME = "issues.json"


def issue_dump(issue: K.KnownIssue) -> dict:
    """把一条模式折成可跨语言比对的对象（键序 = Python 的字段声明序）。"""
    return {
        "key": issue.key,
        "title": issue.title,
        "scope": issue.scope,
        "signals": list(issue.signals),
        "meaning": issue.meaning,
        "evidence": list(issue.evidence),
        "fixes": list(issue.fixes),
        "verify": list(issue.verify),
        "notes": issue.notes,
    }


def data_payload() -> dict:
    return {
        "note": "由 testdata/golden/known_issues/regen.py 从 src/deployfix/known_issues.py 导出，**不要手改**",
        "scopes": [[key, label] for key, label in K.SCOPES.items()],
        "issues": [issue_dump(issue) for issue in K.KNOWN_ISSUES],
        "evidence_checklist": list(K.EVIDENCE_CHECKLIST),
    }


def render_data(payload: dict) -> str:
    return json.dumps(payload, ensure_ascii=False, indent=2) + "\n"


def match_dump(matches: list[K.IssueMatch]) -> list[dict]:
    return [
        {
            "key": m.issue.key,
            "score": m.score,
            "line": m.line,
            # groups 是 dict（保序）→ 折成 [[k, v], ...]，跨语言比序
            "groups": [[k, v] for k, v in m.groups.items()],
        }
        for m in matches
    ]


def case_match(case: dict) -> object:
    try:
        found = K.match(case["text"], limit=case.get("limit", 3))
    except Exception as exc:                      # noqa: BLE001
        return {"result": "error", "error": type(exc).__name__}
    return {"result": "ok", "matches": match_dump(found)}


def case_render(case: dict) -> str:
    matches = K.match(case["text"], limit=case.get("limit", 3))
    if case.get("with_text"):
        return K.render(matches, text=case["text"])
    return K.render(matches)


def case_checklist(case: dict) -> str:
    return K.render_checklist(case.get("reason", ""))


def build(cases: dict) -> tuple[str, dict]:
    payload = data_payload()
    data_text = render_data(payload)
    expected = {
        "note": "由 regen.py 从 src/deployfix/known_issues.py 生成，**不要手改**",
        "data_file": DATA_NAME,
        "data_sha256": hashlib.sha256(data_text.encode("utf-8")).hexdigest(),
        "data_bytes": len(data_text.encode("utf-8")),
        "scopes": payload["scopes"],
        "issues": payload["issues"],
        "catalog": K.catalog(),
        "evidence_checklist": K.evidence_checklist(),
        "match": {c["id"]: case_match(c) for c in cases["match_cases"]},
        "render": {c["id"]: case_render(c) for c in cases["render_cases"]},
        "checklist": {c["id"]: case_checklist(c) for c in cases["checklist_cases"]},
    }
    return data_text, expected


def render(expected: dict) -> str:
    return json.dumps(expected, ensure_ascii=False, indent=2, sort_keys=True) + "\n"


def artifacts(cases: dict, *, out_dir: pathlib.Path | None = None,
              data_dir: pathlib.Path | None = None) -> dict:
    target = pathlib.Path(out_dir) if out_dir else HERE
    data_root = pathlib.Path(data_dir) if data_dir else (ROOT / "internal" / "kb" / "known")
    data_text, expected = build(cases)
    return {
        data_root / DATA_NAME: data_text,
        target / "expected.json": render(expected),
    }


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--out-dir", default=str(HERE))
    ap.add_argument("--data-dir", default=str(ROOT / "internal" / "kb" / "known"))
    ap.add_argument("--check", action="store_true")
    opts = ap.parse_args()

    cases = json.loads((HERE / "cases.json").read_text(encoding="utf-8"))
    files = artifacts(cases, out_dir=pathlib.Path(opts.out_dir),
                      data_dir=pathlib.Path(opts.data_dir))
    if opts.check:
        bad = [str(p) for p, want in files.items()
               if not p.exists() or p.read_text(encoding="utf-8") != want]
        if bad:
            print(f"与参考实现不一致：{bad}（跑 regen.py 重新生成）", file=sys.stderr)
            return 1
        print(f"金标与参考实现一致（{len(files)} 个文件）")
        return 0
    for path, content in files.items():
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(content, encoding="utf-8")
    expected = json.loads(files[pathlib.Path(opts.out_dir) / "expected.json"])
    print(f"已写 {DATA_NAME}（{expected['data_bytes']} 字节、{len(expected['issues'])} 条模式）"
          f" + expected.json（match {len(expected['match'])}、render {len(expected['render'])}、"
          f"checklist {len(expected['checklist'])}）")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
