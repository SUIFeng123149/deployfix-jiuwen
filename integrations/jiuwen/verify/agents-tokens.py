from __future__ import annotations

import argparse
import json
import pathlib
import re

PROMPT_RE = re.compile(r"prompt_tokens=(\d+)")
COMPLETION_RE = re.compile(r"completion_tokens=(\d+)")


ROTATED_SUFFIXES = ("", ".1", ".2", ".3", ".4")


def _count_since(path: pathlib.Path, since: str, out: str = "") -> int:
    prompt = completion = calls = 0
    scanned = []
    in_window = False
    ordered = [s for s in reversed(ROTATED_SUFFIXES)]
    for suffix in ordered:
        candidate = path.with_name(path.name + suffix)
        if not candidate.is_file():
            continue
        scanned.append(candidate.name)
        for line in candidate.read_text(encoding="utf-8", errors="replace").splitlines():
            stamp = line[:19]
            if _looks_like_ts(stamp):
                in_window = stamp >= since
            if not in_window:
                continue
            match_p, match_c = PROMPT_RE.search(line), COMPLETION_RE.search(line)
            if not match_p or not match_c:
                continue
            prompt += int(match_p.group(1))
            completion += int(match_c.group(1))
            calls += 1
    scanned.reverse()
    result = {
        "log": str(path),
        "since": since,
        "scanned": scanned,
        "calls": calls,
        "prompt_tokens": prompt,
        "completion_tokens": completion,
        "total_tokens": prompt + completion,
        "mean_tokens": round((prompt + completion) / calls, 1) if calls else None,
    }
    text = json.dumps(result, ensure_ascii=False, indent=2)
    if out:
        pathlib.Path(out).write_text(text + "\n", encoding="utf-8")
    print(f"calls={calls} prompt={prompt} completion={completion} total={result['total_tokens']}")
    return 0

def _looks_like_ts(text: str) -> bool:
    """行首是不是 `YYYY-MM-DD HH:MM:SS`（openjiuwen 的日志前缀）。"""
    return (len(text) == 19 and text[4] == "-" and text[7] == "-"
            and text[10] == " " and text[13] == ":" and text[16] == ":"
            and text[:4].isdigit())

def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="从 llm.log 量 token")
    parser.add_argument("--log", required=True)
    parser.add_argument("--out", default="")
    parser.add_argument("--since", default="",
                        help="只数这个时间戳之后的调用（YYYY-MM-DD HH:MM:SS）。"
                             "⚠ 比 --from-byte 可靠：openjiuwen 会在跑到一半时把 llm.log 轮转成"
                             "llm.log.1，字节偏移就失效了（2026-11-30 实测踩到：偏移 16.9MB，"
                             "轮转后日志只剩 3.8MB）")
    parser.add_argument("--from-byte", type=int, default=0,
                        help="只数这个字节偏移之后的调用。llm.log 是**追加**写的，"
                             "一整批跑完后里面还留着之前几批的账；不从偏移开始数，"
                             "就会把历史批次算进这一档的成本（假数据）")
    args = parser.parse_args(argv)

    path = pathlib.Path(args.log)
    if not path.is_file():
        print(f"tokens=SKIP（没有日志：{path}）")
        return 0

    # --since 走「按时间戳过滤」，能跨轮转文件；--from-byte 只对当次那份有效。
    if args.since:
        return _count_since(path, args.since, args.out)

    raw = path.read_bytes()
    if args.from_byte > len(raw):
        print(f"tokens=SKIP（偏移 {args.from_byte} 超过日志长度 {len(raw)}）")
        return 0
    body = raw[args.from_byte:].decode("utf-8", "replace")

    prompt = completion = calls = 0
    for line in body.splitlines():
        # 每行可能有多次调用；同名的第一个才是这条 usage 的（后面的来自 messages 回显）
        match_p = PROMPT_RE.search(line)
        match_c = COMPLETION_RE.search(line)
        if not match_p or not match_c:
            continue
        prompt += int(match_p.group(1))
        completion += int(match_c.group(1))
        calls += 1

    result = {
        "log": str(path),
        "from_byte": args.from_byte,
        "calls": calls,
        "prompt_tokens": prompt,
        "completion_tokens": completion,
        "total_tokens": prompt + completion,
        "mean_tokens": round((prompt + completion) / calls, 1) if calls else None,
    }
    text = json.dumps(result, ensure_ascii=False, indent=2)
    if args.out:
        pathlib.Path(args.out).write_text(text + "\n", encoding="utf-8")
    print(f"calls={calls} prompt={prompt} completion={completion} total={result['total_tokens']}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())


