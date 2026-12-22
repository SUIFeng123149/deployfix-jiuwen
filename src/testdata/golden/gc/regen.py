"""会话资源回收金标的参考侧生成器（python: src/deployfix/gc.py）。

用法（ext4 沙盒里跑，输出写回 D:）：
  python3 testdata/golden/gc/regen.py --out-dir /mnt/d/.new_project/deployfix/testdata/golden/gc

注入点（全部 monkeypatch，`finally` 还原 —— §11.1 的规矩）：
  - `datetime.now`（注入固定 `now`，否则「超期」判据随日历漂移）；
  - `winhost.native_windows` / `winhost.process_command`（`_cmdline_first` 的 Windows 分支）；
  - `winhost.pid_alive` / `winhost.kill_pid`（Windows 分支的存在性/终止）；
  - `gc.os`（**只**含 `kill` 的替身：POSIX 分支的存在性探测与 SIGTERM —— 不碰真的 os 模块，
    否则会影响同进程里其它东西）；
  - `gc._cmdline_first`（kill_pids 的"还是不是原来那个进程"校验，此处只喂原始 argv）。

会话库是**鸭子类型的假 store**（`list`/`delete`），两侧同一批行 —— 不必起 sqlite。
其余全是**真实现**：`read_bg_pids`/`_bg_pids_from_logs`/`prune_orphan_dirs`/`prune_sessions`/
`collect_stale_bg_pids`/`_cmdline_first`/`kill_pids` 的判定与话术都照跑。

顺序不是契约：Python 的 `iterdir`/`glob` 无序，涉及它们的返回值这里已 `sorted`。
"""
from __future__ import annotations

import argparse
import json
import pathlib
import sys
import tempfile
import types
from datetime import datetime

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix import gc as G  # noqa: E402
from deployfix import winhost as W  # noqa: E402

# 注意：`gc.py` 里的 `from deployfix import winhost` 写在**函数体内**，
# 所以 `G.winhost` 不存在 —— 要 monkeypatch 的是 `deployfix.winhost` 这个模块本身。


class FakeStore:
    """`gc` 对会话库的全部要求：`list(limit)` + `delete(sid)`（鸭子类型）。"""

    def __init__(self, rows: list[dict]) -> None:
        self.rows = [dict(row) for row in rows]
        self.deleted: list[str] = []

    def list(self, limit: int = 1000) -> list[dict]:
        return [dict(row) for row in self.rows[:limit]]

    def delete(self, session_id: str) -> None:
        self.deleted.append(session_id)
        self.rows = [row for row in self.rows if row["id"] != session_id]


def frozen_datetime(now: datetime):
    """只替换 `now`（`fromisoformat` 照旧），避免 `_parse_iso` 被换掉。"""

    class _Frozen:
        @staticmethod
        def now(tz=None):
            return now

        @staticmethod
        def fromisoformat(text: str):
            return datetime.fromisoformat(text)

    return _Frozen


def make_logs(session_dir: pathlib.Path, names: list[str]) -> None:
    logs = session_dir / "logs"
    logs.mkdir(parents=True, exist_ok=True)
    for name in names:
        (logs / name).write_text("", encoding="utf-8")


def write_cases(cases: dict) -> dict:
    out: dict[str, dict] = {}
    for case in cases["write_cases"]:
        with tempfile.TemporaryDirectory(prefix="df-gc-w-") as tmp:
            session_dir = pathlib.Path(tmp) / "s"
            if not case.get("no_dir"):
                session_dir.mkdir(parents=True)
            G.write_bg_pids(session_dir, case["pids"])
            path = session_dir / "bg_pids.json"
            out[case["id"]] = {
                "content": path.read_text(encoding="utf-8") if path.exists() else None,
            }
    return out


def bg_pids_cases(cases: dict) -> dict:
    out: dict[str, dict] = {}
    for case in cases["bg_pids_cases"]:
        with tempfile.TemporaryDirectory(prefix="df-gc-b-") as tmp:
            session_dir = pathlib.Path(tmp) / "s"
            session_dir.mkdir(parents=True)
            if case.get("pids_json") is not None:
                (session_dir / "bg_pids.json").write_text(case["pids_json"], encoding="utf-8")
            if not case.get("no_logs_dir"):
                make_logs(session_dir, case["log_names"])
            out[case["id"]] = {
                "read": G.read_bg_pids(session_dir),
                # Python glob 无序 → 排序后才进金标
                "from_logs": sorted(G._bg_pids_from_logs(session_dir)),
            }
    return out


def orphan_cases(cases: dict) -> dict:
    out: dict[str, dict] = {}
    for case in cases["orphan_cases"]:
        with tempfile.TemporaryDirectory(prefix="df-gc-o-") as tmp:
            sessions = pathlib.Path(tmp) / cases["sessions_dir"]
            if not case.get("no_dir"):
                sessions.mkdir(parents=True)
                for name in case["dirs"]:
                    (sessions / name).mkdir()
                for name in case.get("files", []):
                    (sessions / name).write_text("", encoding="utf-8")
            removed = G.prune_orphan_dirs(sessions, set(case["known"]))
            out[case["id"]] = {
                "removed": sorted(removed),
                "dirs_left": sorted(entry.name for entry in sessions.iterdir()
                                    if entry.is_dir()) if sessions.is_dir() else [],
                "files_left": sorted(entry.name for entry in sessions.iterdir()
                                     if entry.is_file()) if sessions.is_dir() else [],
            }
    return out


def prune_cases(cases: dict) -> dict:
    out: dict[str, dict] = {}
    now = datetime.fromisoformat(cases["now"])
    saved_datetime = G.datetime
    G.datetime = frozen_datetime(now)
    try:
        for case in cases["prune_cases"]:
            with tempfile.TemporaryDirectory(prefix="df-gc-p-") as tmp:
                sessions = pathlib.Path(tmp) / cases["sessions_dir"]
                sessions.mkdir(parents=True)
                for name in case["dirs"]:
                    (sessions / name).mkdir()
                store = FakeStore(case["rows"])
                removed = G.prune_sessions(store, sessions, keep=case["keep"],
                                           max_age_days=case["max_age_days"])
                out[case["id"]] = {
                    "removed": removed,
                    "deleted": store.deleted,
                    "remaining": [row["id"] for row in store.rows],
                    "dirs_left": sorted(entry.name for entry in sessions.iterdir()
                                        if entry.is_dir()),
                }
    finally:
        G.datetime = saved_datetime
    return out


def collect_cases(cases: dict) -> dict:
    out: dict[str, dict] = {}
    for case in cases["collect_cases"]:
        with tempfile.TemporaryDirectory(prefix="df-gc-c-") as tmp:
            sessions = pathlib.Path(tmp) / cases["sessions_dir"]
            sessions.mkdir(parents=True)
            for sid, text in (case.get("pids_json") or {}).items():
                session_dir = sessions / sid
                session_dir.mkdir()
                (session_dir / "bg_pids.json").write_text(text, encoding="utf-8")
            for sid, names in (case.get("log_names") or {}).items():
                make_logs(sessions / sid, names)
            store = FakeStore(case["rows"])
            found = G.collect_stale_bg_pids(sessions, store, set(case.get("active") or []))
            out[case["id"]] = {sid: sorted(pids) for sid, pids in found.items()}
    return out


def cmdline_cases(cases: dict) -> dict:
    out: dict[str, dict] = {}
    saved = (W.native_windows, W.process_command)
    W.native_windows = lambda: True
    try:
        for case in cases["cmdline_cases"]:
            W.process_command = lambda pid, raw=case["raw"]: raw
            out[case["id"]] = {"first": G._cmdline_first(4321)}
    finally:
        (W.native_windows, W.process_command) = saved
    return out


def kill_cases(cases: dict) -> dict:
    out: dict[str, dict] = {}
    saved = (W.native_windows, W.pid_alive, W.kill_pid, G._cmdline_first, G.os)
    try:
        for case in cases["kill_cases"]:
            with tempfile.TemporaryDirectory(prefix="df-gc-k-") as tmp:
                session_dir: pathlib.Path | None = pathlib.Path(tmp) / "s"
                if case.get("session_dir", "given") is None:
                    session_dir = None
                else:
                    assert session_dir is not None
                    session_dir.mkdir(parents=True)
                    if case.get("logs") is not None:
                        make_logs(session_dir, case["logs"])

                alive = {int(pid) for pid in case["alive"]}
                killable = {int(pid) for pid in case["kill_ok"]}
                cmdlines = {int(pid): text for pid, text in case["cmdline"].items()}

                W.native_windows = lambda platform=case["platform"]: platform == "windows"
                W.pid_alive = lambda pid, a=alive: pid in a
                W.kill_pid = lambda pid, force=False, k=killable: pid in k
                G._cmdline_first = lambda pid, c=cmdlines: c.get(pid, "")

                def fake_kill(pid, sig, a=alive, k=killable):
                    if sig == 0:
                        if pid not in a:
                            raise ProcessLookupError(pid)
                        return None
                    if pid not in k:
                        raise ProcessLookupError(pid)   # OSError 子类（终止失败）
                    return None

                G.os = types.SimpleNamespace(kill=fake_kill)
                result = G.kill_pids(list(case["pids"]), session_dir)
                out[case["id"]] = {"killed": {str(pid): bool(ok) for pid, ok in result.items()}}
    finally:
        (W.native_windows, W.pid_alive, W.kill_pid, G._cmdline_first, G.os) = saved
    return out


def build(cases: dict) -> dict:
    return {
        "note": "由 regen.py 跑参考实现（平台、时间与进程探测注入）生成，**不要手改**",
        "write": write_cases(cases),
        "bg_pids": bg_pids_cases(cases),
        "orphan": orphan_cases(cases),
        "prune": prune_cases(cases),
        "collect": collect_cases(cases),
        "cmdline": cmdline_cases(cases),
        "kill": kill_cases(cases),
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
    print("已写 expected.json：" + "、".join(f"{key} {len(val)}" for key, val in expected.items()
                                            if isinstance(val, dict)))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
