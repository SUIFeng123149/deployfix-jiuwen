import importlib.util
import pathlib
import sys

REPO = pathlib.Path(__file__).resolve().parents[3]
errors = []
for name in ("test_docs_map.py", "test_docs_links.py"):
    path = REPO / "tests" / name
    if not path.is_file():
        continue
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

print(f"doc_guard_errors={len(errors)}")
for name, fn, msg in errors:
    print(f" - {name}::{fn}\n   {msg}")
sys.exit(0 if not errors else 1)
