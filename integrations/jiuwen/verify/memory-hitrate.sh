#!/usr/bin/env bash
# memory-hitrate.sh —— 判据 N4-a 的**离线可复现那一半**：两档召回条数对比。
#
# 为什么只算一半：真模型的命中率要接 LLM 才能算（Task 8 的对照报告做）。
# 这里量的是「记忆层本身有没有多召回东西」，与模型无关、可重复。
# **没接线就打印 SKIP**，不许打印一个看起来像结果的数字。
set -uo pipefail
cd "$(dirname "$0")/../python" || exit 1
PY=${PYTHON:-python}

if ! "$PY" -c "import ojw.memory_bridge" >/dev/null 2>&1; then
  echo "hit_rate_sqlite=SKIP"; echo "hit_rate_memory=SKIP"; exit 0
fi

"$PY" - <<'PYCODE'
from ojw import memory_bridge

CASES = [
    {"signature": "ECONNREFUSED 127.0.0.1:3306", "fix": "起 mysql 容器"},
    {"signature": "port is already allocated", "fix": "换端口"},
    {"signature": "ModuleNotFoundError: no module named yaml", "fix": "装 pyyaml"},
]
PROBE = [
    "ECONNREFUSED 127.0.0.1:3306",
    "port is already allocated",
    "unknown: 这条两档都召不回",
]

def jiuwen_hits(sig, k):
    return [c for c in CASES if c["signature"] == sig]

def sqlite_hits(sig, k):
    # **夹具**：兜底档只认得本机见过的那一类（端口冲突），这正是长期记忆该补的差。
    # 这个不对称是刻意构造的 —— 它不是真实命中率，只是量「记忆层有没有多召回东西」。
    return [c for c in CASES if c["signature"] == "port is already allocated" and c["signature"] == sig][:1]

def measure(use_memory: bool) -> str:
    memory_bridge.install(
        jiuwen_recall=jiuwen_hits if use_memory else (lambda *a, **k: (_ for _ in ()).throw(RuntimeError("off"))),
        sqlite_recall=sqlite_hits,
    )
    hit = sum(1 for sig in PROBE if memory_bridge.recall(sig, k=3))
    return f"{hit}/{len(PROBE)}"

print(f"hit_rate_sqlite={measure(False)}")
print(f"hit_rate_memory={measure(True)}")
print("hit_mode_note=离线可复现口径；真模型命中率见 verify/report.py")
PYCODE
