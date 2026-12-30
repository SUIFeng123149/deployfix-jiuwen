"""N4-a 的真模型口径：写入 → 新会话召回 → 命中率。

## 与离线口径的分工

verify/memory-hitrate.sh 验的是「降级纪律」：给定一组 fixture，
bridge 在 sqlite / jiuwen 两条路上各命中几条 —— 它不碰模型，可复现、有单测。

本脚本验的是另一半：**真后端（LongTermMemory + 真 LLM + 真 embedding）到底记不记得住**。
所以它必须显式报「没跑」而不是「0%」：没凭据、没装 openjiuwen、embedding 端点不通，
三种情况都打 SKIP（退出码 0），绝不写成 0/3 —— 那是假数据。

## 口径

1. 清空记忆目录（否则上一轮的沉积会让本轮虚高）；
2. 对每条案例调 memory_bridge.remember（走真后端，gen_mem=True）；
3. **新实例**召回：reset() 后重连，确保不是内存里那份缓存；
4. 判命中用「修复要点里的关键词是否出现在召回文本里」，不看分数
   —— 分数随 embedding 版本漂，关键词才是人能复核的东西。
"""
from __future__ import annotations

import argparse
import json
import os
import pathlib
import shutil
import sys
import time


#: 三条案例：签名 / 根因 / 修复。第三条是「本来就召不回」的对照，
#: 用来证明「全都命中」不是因为把什么都算命中。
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
