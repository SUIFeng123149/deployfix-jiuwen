"""Load bundled PyWin32 DLLs before the MCP SDK imports its Windows backend."""
from __future__ import annotations

import importlib
import os
import sys


def preload() -> bool:
    if os.name != "nt":
        return False
    win32 = os.path.join(sys.prefix, "Lib", "site-packages", "win32")
    system32 = os.path.join(
        sys.prefix, "Lib", "site-packages", "pywin32_system32")
    if not os.path.isdir(win32) or not os.path.isdir(system32):
        return False
    additions = []
    dll_handles = []
    for path in (system32, win32):
        if path not in sys.path:
            sys.path.append(path)
            additions.append(path)
        if hasattr(os, "add_dll_directory"):
            dll_handles.append(os.add_dll_directory(path))
    try:
        for name in ("pywintypes", "win32api", "win32con", "win32job"):
            importlib.import_module(name)
    except (ImportError, OSError):
        return False
    finally:
        for path in additions:
            try:
                sys.path.remove(path)
            except ValueError:
                pass
        for handle in dll_handles:
            handle.close()
    return True
