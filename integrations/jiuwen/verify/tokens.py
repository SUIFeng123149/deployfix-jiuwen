from __future__ import annotations

import argparse
import json
import pathlib
import sqlite3


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="汇总评测 session 的 token 用量")
    parser.add_argument("--workdir", required=True, help="评测工作目录（含 .eval-session/）")
    parser.add_argument("--out", default="")
    args = parser.parse_args(argv)

    root = pathlib.Path(args.workdir)
    per_scenario: dict[str, dict[str, int]] = {}
    for scenario_dir in sorted(root.iterdir()):
        db = scenario_dir / ".eval-session" / "sessions.db"
        if not db.is_file():
            continue
        try:
            with sqlite3.connect(f"file:{db}?mode=ro", uri=True) as conn:
                rows = conn.execute("SELECT tokens FROM sessions").fetchall()
        except sqlite3.Error as exc:
            per_scenario[scenario_dir.name] = {"error": str(exc)}
            continue
        prompt = completion = 0
        seen = 0
        for (raw,) in rows:
            if not raw:
                continue
            try:
                data = json.loads(raw) if isinstance(raw, str) else raw
            except (TypeError, ValueError):
                continue
            if not isinstance(data, dict):
                continue
            seen += 1
            prompt += int(data.get("prompt_tokens") or 0)
            completion += int(data.get("completion_tokens") or 0)
        per_scenario[scenario_dir.name] = {
            "prompt_tokens": prompt,
            "completion_tokens": completion,
            "sessions": seen,
        }

    usable = {k: v for k, v in per_scenario.items() if "error" not in v and v["sessions"]}
    total = sum(v["prompt_tokens"] + v["completion_tokens"] for v in usable.values())
    result = {
        "workdir": str(root),
        "scenarios": per_scenario,
        "total_tokens": total,
        "mean_tokens": round(total / len(usable), 1) if usable else None,
        "counted": len(usable),
    }
    text = json.dumps(result, ensure_ascii=False, indent=2)
    if args.out:
        pathlib.Path(args.out).write_text(text + "\n", encoding="utf-8")
    print(f"tokens_total={total} mean={result['mean_tokens']} scenarios={result['counted']}")
    for name, value in sorted(per_scenario.items()):
        if "error" in value:
            print(f"  {name:<34} ERROR {value['error'][:60]}")
        else:
            print(f"  {name:<34} {value['prompt_tokens']:>7} / {value['completion_tokens']:>6}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
