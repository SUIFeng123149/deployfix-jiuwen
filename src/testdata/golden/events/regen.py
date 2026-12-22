"""事件总线金标的参考侧生成器（python: src/deployfix/core/events.py）。

用法（ext4 沙盒里跑，输出写回 D:）：
  python3 testdata/golden/events/regen.py --out-dir /mnt/d/.new_project/deployfix/testdata/golden/events
"""
from __future__ import annotations

import argparse
import json
import pathlib
import sys

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix.core.events import Event, EventBus  # noqa: E402


class Scenario:
    """把用例里的 handler 名实例化成真的订阅者：每个 handler 有自己的行为与日志格式。"""

    def __init__(self, spec: dict) -> None:
        self.spec = spec
        self.log: list[str] = []
        self.bus = EventBus()
        self.handlers: dict[str, object] = {}

    def _make(self, name: str, on_event: str = "", record: str = ""):
        def handler(event: Event) -> None:
            if name == "boom":
                self.log.append(f"{name}:{event.type}")
                raise RuntimeError("handler boom")
            if record == "payload_keys":
                self.log.append(f"{name}:{event.type}:" + ",".join(event.payload.keys()))
            else:
                self.log.append(f"{name}:{event.type}")
            if on_event:
                action, _, target = on_event.partition(":")
                if action == "unsubscribe":
                    self.bus.unsubscribe(self.handlers[target])
                elif action == "subscribe":
                    if target not in self.handlers:
                        self.handlers[target] = self._make(target, "", "")
                    self.bus.subscribe(self.handlers[target])

        return handler

    def run(self, ops: list[dict]) -> dict:
        error = None
        for op in ops:
            kind = op["op"]
            if kind == "subscribe":
                fn = self._make(op["handler"], op.get("on_event", ""), op.get("record", ""))
                self.handlers[op["handler"]] = fn
                self.bus.subscribe(fn)
            elif kind == "unsubscribe":
                fn = self.handlers.get(op["handler"])
                if fn is None:
                    fn = self._make(op["handler"])
                self.bus.unsubscribe(fn)
            elif kind == "emit":
                try:
                    self.bus.emit(Event(op["type"], dict(op.get("payload") or {})))
                except Exception as exc:          # noqa: BLE001 — 错误传播：记下"哪一条 emit 抛了"再继续
                    error = f"{type(exc).__name__}:{exc}"
            else:
                raise ValueError(f"未知 op：{kind}")
        return {"log": self.log, "error": error}


def build(cases: dict) -> dict:
    out = {}
    for case in cases["scenarios"]:
        out[case["id"]] = Scenario(case).run(case["ops"])
    return {
        "note": "由 regen.py 从 src/deployfix/core/events.py 生成，**不要手改**",
        "scenario": out,
    }


def render(expected: dict) -> str:
    return json.dumps(expected, ensure_ascii=False, indent=2, sort_keys=True) + "\n"


def artifacts(cases: dict, *, out_dir: pathlib.Path | None = None) -> dict:
    target = pathlib.Path(out_dir) if out_dir else HERE
    return {target / "expected.json": render(build(cases))}


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--out-dir", default=str(HERE))
    ap.add_argument("--check", action="store_true")
    opts = ap.parse_args()

    cases = json.loads((HERE / "cases.json").read_text(encoding="utf-8"))
    files = artifacts(cases, out_dir=pathlib.Path(opts.out_dir))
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
    print(f"已写 expected.json：{len(expected['scenario'])} 个场景")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
