"""敏感数据仓金标的参考侧生成器（python: src/deployfix/secrets_store.py）。

用法（ext4 沙盒里跑，输出写回 D:）：
  python3 testdata/golden/secrets/regen.py --out-dir /mnt/d/.new_project/deployfix/testdata/golden/secrets

注入点（`finally` 逐项还原 —— §11.1 的规矩）：
  - `_is_windows`（平台分支）→ 让 Windows 的 ACL 分支在 Linux 上也能逐条对账；
  - `subprocess.run`（**记录 argv + 按 argv 命中罐头输出**）→ whoami/icacls 的**命令形态**进契约；
  - `os.environ`（`USERDOMAIN`/`USERNAME`/`SYSTEMROOT`）与 `getpass.getuser`（回落路径）。

**POSIX 分支不注入**：真 chmod、真 stat —— 那部分本来就是真机行为。
"""
from __future__ import annotations

import argparse
import contextlib
import io
import json
import os
import pathlib
import re
import stat as stat_mod
import sys
import tempfile
import types

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

import deployfix.config as CFG  # noqa: E402
from deployfix import secrets_store as S  # noqa: E402

HOME_TOKEN = "<HOME>"
TMP_TOKEN = "<TMP>"


def subst(value, tmp: str):
    if isinstance(value, str):
        return value.replace(TMP_TOKEN, tmp)
    if isinstance(value, list):
        return [subst(item, tmp) for item in value]
    if isinstance(value, dict):
        return {key: subst(item, tmp) for key, item in value.items()}
    return value


def mask(value, tmp: str):
    if isinstance(value, str):
        out = value.replace(tmp, TMP_TOKEN)
        real_home = os.path.expanduser("~")
        out = out.replace(real_home, HOME_TOKEN)
        return ERR_TEXT_RE.sub(r"\1（<ERR>）", out)
    if isinstance(value, list):
        return [mask(item, tmp) for item in value]
    if isinstance(value, dict):
        return {str(key): mask(item, tmp) for key, item in value.items()}
    return value


# **报错文案不进契约**（§10.2 的老规矩）：这两条 `[secrets]` 提示里嵌着底层 OSError 的文案
# （`[Errno 13] Permission denied: '…'`），两侧异常体系不同、文案没必要逐字对齐 ——
# 只钉"说了哪件事"（读不到 / 旧文件不可读），细节掩成 `<ERR>`。Go 侧用同一条规则归一。
ERR_TEXT_RE = re.compile(r"((?:读不到|旧文件不可读)[^（）]*)（[^）]*）")


def jsonable(value):
    if isinstance(value, dict):
        return {str(key): jsonable(item) for key, item in value.items()}
    if isinstance(value, (list, tuple)):
        return [jsonable(item) for item in value]
    return value


@contextlib.contextmanager
def patched(facts: dict, tmp: str):
    """按 case 的 facts 换掉平台判定 / 命令执行 / 环境变量（全部还原）。"""
    facts = facts or {}
    pending = [dict(entry) for entry in (facts.get("canned") or [])]
    for entry in pending:
        entry["argv"] = [str(a) for a in subst(entry.get("argv") or [], tmp)]
        entry["out"] = subst(entry.get("out") or "", tmp)
    raise_argv0 = [str(name).lower() for name in (facts.get("raise_argv0") or [])]
    calls: list[list[str]] = []

    import subprocess as subprocess_mod

    real_run = subprocess_mod.run
    real_is_windows = S._is_windows
    saved_env = dict(os.environ)

    import getpass as getpass_mod

    real_getuser = getpass_mod.getuser

    def fake_run(argv, **kwargs):
        args = [str(a) for a in argv]
        calls.append(args)
        base = os.path.basename(args[0]).lower() if args else ""
        if base in raise_argv0:
            raise OSError(f"模拟：{base} 不可用")
        for index, entry in enumerate(pending):
            if entry["argv"] != args:
                continue
            # **默认可重复命中**（`whoami` 这类纯查询一次部署里会被问好几遍），
            # 要"按顺序给不同答案"的（`icacls <file>` 收紧前/收紧后）在 case 里标 `once`。
            if entry.get("once"):
                pending.pop(index)
            return types.SimpleNamespace(stdout=entry["out"], stderr="",
                                         returncode=int(entry.get("code", 0)))
        return types.SimpleNamespace(stdout="", stderr="", returncode=1)

    S._is_windows = lambda: bool(facts.get("windows"))
    subprocess_mod.run = fake_run
    if "env" in facts:
        for key, value in subst(facts["env"], tmp).items():
            os.environ[key] = str(value)
    if facts.get("patch_getpass"):
        getpass_mod.getuser = lambda: ""
    try:
        yield calls
    finally:
        S._is_windows = real_is_windows
        subprocess_mod.run = real_run
        getpass_mod.getuser = real_getuser
        os.environ.clear()
        os.environ.update(saved_env)


def write_file(spec: dict, tmp: str, *, content: str | None = None) -> pathlib.Path:
    path = pathlib.Path(subst(spec["path"], tmp))
    path.parent.mkdir(parents=True, exist_ok=True)
    body = content if content is not None else spec.get("content", "")
    path.write_text(body, encoding="utf-8")
    if "mode" in spec:
        os.chmod(path, int(spec["mode"]))
    if "chmod" in spec:
        os.chmod(path, int(spec["chmod"]))
    return path


def file_mode(path: pathlib.Path) -> str:
    with contextlib.suppress(OSError):
        return oct(stat_mod.S_IMODE(path.stat().st_mode))
    return "?"


def capture_stderr(fn, *args, **kwargs):
    buffer = io.StringIO()
    with contextlib.redirect_stderr(buffer):
        result = fn(*args, **kwargs)
    return result, buffer.getvalue()


def case_root(tmp: str, case_id: str) -> str:
    """**每条用例一个自己的子目录**：用例会 chmod/删文件，共用路径会互相干扰
    （第一版就踩了：上一条把 `<TMP>/k` 改成 0400，下一条写不进去）。"""
    path = os.path.join(tmp, case_id)
    os.makedirs(path, exist_ok=True)
    return path


def build(cases: dict) -> dict:
    saved_app_dir = CFG.APP_DIR
    out: dict = {}
    with tempfile.TemporaryDirectory(prefix="df-secrets-") as tmp:
        CFG.APP_DIR = pathlib.Path(tmp)          # `secrets_dir()` 的默认分支要用它
        try:
            out["constants"] = {"SECRETS_DIRNAME": S.SECRETS_DIRNAME,
                                "__all__": sorted(S.__all__)}
            out["dir"] = {c["id"]: mask(str(S.secrets_dir(subst(c.get("config") or {},
                                                               case_root(tmp, c["id"])))), tmp)
                          for c in cases["dir_cases"]}
            out["slug"] = {c["id"]: S.slug_for(c["root"], c.get("key", ""))
                           for c in cases["slug_cases"]}
            out["parse_env"] = {c["id"]: jsonable(S.parse_env(c.get("text", "")))
                                for c in cases["parse_env_cases"]}
            out["render_env"] = {c["id"]: S.render_env(c.get("values") or {})
                                 for c in cases["render_env_cases"]}
            out["loose"] = {}
            out["ensure"] = {}
            for case in cases["loose_cases"]:
                root = case_root(tmp, case["id"])
                with patched(subst(case.get("facts"), root), root):
                    if case.get("file"):
                        write_file(subst(case["file"], root), root)
                    out["loose"][case["id"]] = jsonable(
                        S.private_key_is_loose(subst(case["path"], root)))
            for case in cases["ensure_cases"]:
                root = case_root(tmp, case["id"])
                with patched(subst(case.get("facts"), root), root) as calls:
                    path = None
                    if case.get("file"):
                        path = write_file(subst(case["file"], root), root)
                    result, stderr = capture_stderr(
                        S.ensure_private_key, subst(case["path"], root))
                    # **整条都掩**（不只是 calls/stderr）：失败文案里内嵌着路径
                    # （"没能收紧 <p> 的权限…" / "私钥文件不存在：<p>"）。
                    out["ensure"][case["id"]] = mask(jsonable({
                        "result": result,
                        "calls": calls,
                        "stderr": stderr,
                        "final_mode": file_mode(path) if path else "",
                    }), tmp)
            out["save"] = {}
            for case in cases["save_cases"]:
                root = case_root(tmp, case["id"])
                config = subst(case.get("config") or {}, root)
                directory = pathlib.Path(config["secrets"]["dir"])
                directory.mkdir(parents=True, exist_ok=True)
                path = directory / case["slug"]
                if case.get("existing") is not None:
                    path.write_text(S.render_env(case["existing"]), encoding="utf-8")
                if "existing_file_chmod" in case:
                    os.chmod(path, int(case["existing_file_chmod"]))
                with patched(subst(case.get("facts"), root), root):
                    _, stderr = capture_stderr(
                        S.save, case["slug"], subst(case.get("values") or {}, root),
                        config=config, merge=bool(case.get("merge", True)))
                out["save"][case["id"]] = mask(jsonable({
                    "stderr": stderr,
                    "content": path.read_text(encoding="utf-8") if path.is_file() else "",
                    "mode": file_mode(path),
                }), tmp)
            out["load"] = {}
            for case in cases["load_cases"]:
                root = case_root(tmp, case["id"])
                config = subst(case.get("config") or {}, root)
                directory = pathlib.Path(config["secrets"]["dir"])
                directory.mkdir(parents=True, exist_ok=True)
                path = directory / case["slug"]
                if "content" in case:
                    path.write_text(case["content"], encoding="utf-8")
                if "chmod" in case:
                    os.chmod(path, int(case["chmod"]))
                value, stderr = capture_stderr(S.load, case["slug"], config=config)
                out["load"][case["id"]] = mask(jsonable({"values": value, "stderr": stderr}), tmp)
            out["is_path"] = {}
            for case in cases["is_path_cases"]:
                root = case_root(tmp, case["id"])
                config = subst(case.get("config") or {}, root)
                directory = pathlib.Path(config["secrets"]["dir"])
                if case.get("create_dir"):
                    directory.mkdir(parents=True, exist_ok=True)
                out["is_path"][case["id"]] = bool(
                    S.is_secrets_path(subst(case["path"], root), config=config))
            out["mask"] = {}
            for case in cases["mask_cases"]:
                if "secrets" in case:
                    value = S.mask_text(case.get("text", ""), subst(case["secrets"], tmp))
                else:
                    value = S.mask_patterns(case.get("text", ""))
                out["mask"][case["id"]] = value
        finally:
            CFG.APP_DIR = saved_app_dir
    return {
        "note": "由 regen.py 跑参考实现（平台判定/命令执行/环境变量注入，POSIX 走真 chmod/stat）生成，**不要手改**",
        **out,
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
    print("已写 expected.json：" + "、".join(
        f"{key} {len(expected[key])}" for key in
        ("dir", "slug", "parse_env", "render_env", "loose", "ensure", "save", "load", "is_path", "mask")))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
