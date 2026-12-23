"""单独跑文档守卫（map + links）。

完整开发树会加载 tests/test_docs_map.py 与 tests/test_docs_links.py。
公开 DEMO 快照不含历史 tests/，此时守卫应 SKIP 而不是虚报通过。
"""
import importlib.util
import pathlib
import re
import sys

REPO = pathlib.Path(__file__).resolve().parents[3]
errors = []
loaded = 0
for name in ("test_docs_map.py", "test_docs_links.py"):
    path = REPO / "tests" / name
    if not path.is_file():
        continue
    loaded += 1
    spec = importlib.util.spec_from_file_location(name[:-3], path)
    mod = importlib.util.module_from_spec(spec)
    try:
        spec.loader.exec_module(mod)
    except BaseException as exc:  # noqa: BLE001
        errors.append((name, "<import>", repr(exc)))
        continue
    for fn in sorted(dir(mod)):
        if not fn.startswith("test_"):
            continue
        try:
            getattr(mod, fn)()
        except BaseException as exc:  # noqa: BLE001
            errors.append((name, fn, str(exc)[:800]))

if loaded == 0:
    entry_docs = (
        REPO / "README.md",
        REPO / "integrations" / "jiuwen" / "README.md",
        REPO / "docs" / "jiuwen-demo" / "README.md",
    )
    for path in entry_docs:
        for line_no, line in enumerate(path.read_text(encoding="utf-8").splitlines(), 1):
            for target in re.findall(r"\]\(([^)]+)\)", line):
                if target.startswith(("http://", "https://", "#", "mailto:")):
                    continue
                local = (path.parent / target.split("#", 1)[0]).resolve()
                if not local.exists():
                    errors.append((path.name, f"line {line_no}", target))
    if not errors:
        print("doc_guard_errors=0")
        sys.exit(0)

print(f"doc_guard_errors={len(errors)}")
for name, fn, msg in errors:
    print(f" - {name}::{fn}\n   {msg}")
sys.exit(0 if not errors else 1)
