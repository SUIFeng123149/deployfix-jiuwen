from __future__ import annotations

import argparse
import json
import os
import pathlib
import shutil
import sys
import time


CASES = [
    {
        "signature": "docker compose 起不来：port is already allocated",
        "root_cause": "宿主端口 8080 被另一个容器占着",
        "fix": "把 compose 里的 ports 改成 8081:8080，或停掉占端口的容器",
        "probe": "端口被占用",
        "expect": "端口",
    },
    {
        "signature": "容器启动即退出：exec: python executable file not found",
        "root_cause": "busybox 镜像里没有 python 可执行文件",
        "fix": "把 command 改成 busybox 里有的程序，例如 sh -c echo ok",
        "probe": "容器起来就退出了",
        "expect": "busybox",
    },
    {
        "signature": "这个仓库的 CI 在哪个分支跑",
        "root_cause": "与部署无关的问题",
        "fix": "无（本轮不涉及）",
        "probe": "CI 跑在哪个分支",
        "expect": "CI",
    },
]


def main(argv=None):
    parser = argparse.ArgumentParser(description="N4-a 真模型记忆命中率")
    parser.add_argument("--k", type=int, default=5)
    parser.add_argument("--out", default="")
    parser.add_argument("--timeout", type=float, default=15.0,
                        help="单次召回的预算（秒）。默认 15s 是为了**测得出**后端能力；"
                             "线上 bridge 的默认预算是 1.5s（宁可降级也不卡 DIAGNOSE），"
                             "两者口径不同，报告里要分开写")
    args = parser.parse_args(argv)

    if not os.environ.get("DEPLOYFIX_API_KEY"):
        print("hit_rate_real=SKIP（没有 DEPLOYFIX_API_KEY：未跑不算通过）")
        return 0

    # verify/ -> jiuwen/ -> integrations/ -> 仓库根（三层，别写成两层）
    root = pathlib.Path(__file__).resolve().parents[3]
    sys.path.insert(0, str(root / "integrations" / "jiuwen" / "python"))
    os.environ["DEPLOYFIX_JIUWEN_MEMORY"] = "1"

    from ojw import memory_backend, memory_bridge

    if not memory_backend.available():
        print(f"hit_rate_real=SKIP（记忆后端不可用：{memory_backend.last_error()[:160]}）")
        return 0

    home = pathlib.Path(os.environ.get("DEPLOYFIX_HOME") or
                        pathlib.Path.home() / ".deployfix") / "jiuwen-memory"
    if home.is_dir():
        shutil.rmtree(home, ignore_errors=True)
        memory_backend.reset()

    memory_bridge.install(jiuwen_recall=memory_backend.recall,
                          jiuwen_remember=memory_backend.remember)

    written = 0
    for case in CASES:
        started = time.monotonic()
        ok = memory_backend.remember(case)
        written += 1 if ok else 0
        print(f"  remember {case['signature'][:40]:<42} ok={ok} "
              f"{round(time.monotonic() - started, 1)}s")

    if written == 0:
        print("hit_rate_real=FAIL（一条都没写进去：后端可用但写入全失败）")
        return 1

    memory_backend.reset()
    memory_bridge.install(jiuwen_recall=memory_backend.recall,
                          jiuwen_remember=memory_backend.remember)

    hits = 0
    detail = []
    for case in CASES:
        started = time.monotonic()
        got = memory_bridge.recall(case["probe"], k=args.k,
                                   timeout_s=args.timeout)
        elapsed = round(time.monotonic() - started, 1)
        text = " ".join(str(h.get("fix", "")) + " " + str(h.get("signature", ""))
                        for h in got)
        hit = case["expect"].lower() in text.lower()
        hits += 1 if hit else 0
        detail.append({"probe": case["probe"], "hit": hit, "n": len(got),
                       "mode": memory_bridge.last_mode(), "elapsed_s": elapsed})
        print(f"  recall   {case['probe'][:40]:<42} hit={hit} n={len(got)} "
              f"mode={memory_bridge.last_mode()} {elapsed}s")

    print(f"hit_rate_real={hits}/{len(CASES)} written={written}/{len(CASES)}")
    if args.out:
        pathlib.Path(args.out).write_text(
            json.dumps({"cases": detail, "hits": hits, "written": written},
                       ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    verdict = "PASS" if hits * 2 >= written else "FAIL"
    print(f"hit_rate_real_verdict={verdict}")
    return 0 if verdict == "PASS" else 1


if __name__ == "__main__":
    raise SystemExit(main())
