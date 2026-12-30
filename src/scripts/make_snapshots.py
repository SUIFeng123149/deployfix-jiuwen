#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""make_snapshots.py —— 重算每个金标域的 snapshot.json（**冻结契约快照**的指纹清单）。

纪律（docs/dev/golden-snapshots.md §5）：改 cases.json / expected.json **必须**跑本脚本，
把 diff 写进提交；Go 侧 TestGoldenSnapshots 会红，防止"改数据不改指纹"。

    python3 src/scripts/make_snapshots.py          # 生成/更新
    python3 src/scripts/make_snapshots.py --check  # 只校验（闸门用）

进指纹的文件：域目录下除 snapshot.json 自身与 *.py（退役的 regen.py）之外的一切。
"""
from __future__ import annotations

import hashlib
import json
import os
import sys


def repo_root() -> str:
    here = os.path.dirname(os.path.abspath(__file__))     # <repo>/src/scripts
    return os.path.dirname(os.path.dirname(here))          # <repo>


GOLDEN = os.path.join(repo_root(), "src", "testdata", "golden")
SNAP = "snapshot.json"
SKIP_EXT = {".py", ".pyc"}
SKIP_NAME = {SNAP}


def domain_files(domain_dir: str) -> list[str]:
    out: list[str] = []
    for dp, dns, fns in os.walk(domain_dir):
        dns[:] = [d for d in dns if d != "__pycache__"]
        for fn in fns:
            if fn in SKIP_NAME or os.path.splitext(fn)[1] in SKIP_EXT:
                continue
            out.append(os.path.relpath(os.path.join(dp, fn), domain_dir).replace(os.sep, "/"))
    return sorted(out)


def digest(path: str) -> str:
    h = hashlib.sha256()
    with open(path, "rb") as fh:
        for chunk in iter(lambda: fh.read(1 << 16), b""):
            h.update(chunk)
    return h.hexdigest()


def build(domain_dir: str) -> dict:
    files = domain_files(domain_dir)
    return {
        # note 正文与已入库的 76 份 snapshot.json 逐字一致 —— 换掉它会让 76 个域全部
        # 出现无意义 diff，而它只是一句说明（不进指纹：snapshot.json 自己在 SKIP_NAME 里）。
        # 本仓库是独立派生仓库，工作区的 _scratch/ 不存在 ⇒ 同名脚本另有仓库内副本
        # src/scripts/make_snapshots.py（docs/dev/golden-snapshots.md §5 已写明）。
        "_note": (
            "冻结契约快照的指纹清单（唯一准据 = 本目录下的 cases.json / expected.json）。"
            "改数据必须跑 _scratch/round_src/make_snapshots.py 显式重算并把 diff 写进提交；"
            "Go 侧 TestGoldenSnapshots 会红。*.py（退役的 regen.py）不进指纹。"
        ),
        "files": {rel: digest(os.path.join(domain_dir, rel)) for rel in files},
    }


def main() -> int:
    check = "--check" in sys.argv
    if not os.path.isdir(GOLDEN):
        raise SystemExit(f"没找到金标根：{GOLDEN}")
    domains = sorted(d for d in os.listdir(GOLDEN)
                     if os.path.isdir(os.path.join(GOLDEN, d)) and d != "__pycache__")
    drift: list[str] = []
    written = 0
    for dom in domains:
        dd = os.path.join(GOLDEN, dom)
        want = build(dd)
        path = os.path.join(dd, SNAP)
        if check:
            if not os.path.exists(path):
                drift.append(f"{dom}: 缺 {SNAP}")
                continue
            got = json.load(open(path, encoding="utf-8"))
            if got.get("files") != want["files"]:
                only_want = set(want["files"]) - set(got.get("files", {}))
                only_got = set(got.get("files", {})) - set(want["files"])
                changed = [k for k in set(want["files"]) & set(got.get("files", {}))
                           if want["files"][k] != got["files"][k]]
                drift.append(f"{dom}: 指纹不一致（新增 {sorted(only_want)} / 删除 {sorted(only_got)}"
                             f" / 改动 {sorted(changed)}）")
            continue
        text = json.dumps(want, ensure_ascii=False, indent=1, sort_keys=False) + "\n"
        old = open(path, encoding="utf-8").read() if os.path.exists(path) else None
        if old != text:
            with open(path, "w", encoding="utf-8", newline="\n") as fh:
                fh.write(text)
            written += 1

    if check:
        if drift:
            print(f"SNAPSHOT_VERDICT=DRIFT（{len(drift)} 个域）")
            for d in drift:
                print("  ", d)
            return 1
        print(f"SNAPSHOT_VERDICT=OK（{len(domains)} 个域）")
        return 0

    print(f"domains={len(domains)} written_or_updated={written}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
