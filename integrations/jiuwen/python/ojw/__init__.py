from __future__ import annotations

import os
import sys
import time

__version__ = "0.1.0"


def _install_openjiuwen_filelock_compat() -> None:
    soft = sys.modules.get("filelock._soft")
    marker = sys.modules.get("filelock._marker")
    if soft is None or marker is None or hasattr(soft, "_read_lock_file"):
        return

    def read_lock_file(lock_file: str):
        content, status = marker._read_lock_file(lock_file)
        mtime = getattr(status, "st_mtime", status)
        if not isinstance(mtime, (int, float)):
            try:
                mtime = os.stat(lock_file).st_mtime
            except OSError:
                mtime = time.time()
        return content or "", mtime

    setattr(soft, "_read_lock_file", read_lock_file)


_install_openjiuwen_filelock_compat()
from ojw import pywin32 as _pywin32  # noqa: E402

_pywin32.preload()


def jiuwen_available() -> bool:
    try:
        import openjiuwen  # noqa: F401
    except BaseException:  # noqa: BLE001 - 探测不许抛（含 SystemExit/ImportError）
        return False
    return True
