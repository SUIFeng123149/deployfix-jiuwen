#!/usr/bin/env bash
# Build the self-contained openJiuwen runtime shipped with the competition installer.
#
# Inputs:
#   Python 3.11 installation (PYTHON_BASE)
#   integrations/jiuwen/python/.venv  (validated openJiuwen environment)
#   integrations/jiuwen/cmd/deployfix-mcp
#
# Output:
#   dist/gobuild/jiuwen-runtime/
#     jiuwen-runtime.zip
#
# The archive is produced once by the staging script. The outer Inno Setup
# payload embeds that single file and extracts it directly to the D: install
# directory instead of expanding tens of thousands of Python files in C:\Temp.
# Its root contains python/, ojw/, deployfix-mcp.exe and BUILD-INFO.txt.
set -eu

REPO=$(cd "$(dirname "$0")/../.." && pwd)
INTEGRATION=$REPO/integrations/jiuwen
VENV=$INTEGRATION/python/.venv
SITE=$VENV/Lib/site-packages
OUT=$REPO/dist/gobuild
RUNTIME=$OUT/jiuwen-runtime
PYTHON_BASE=${PYTHON_BASE:-/mnt/c/Users/22768/AppData/Local/Programs/Python/Python311}
GO_EXE=${GO_EXE:-$(command -v go.exe || command -v go || printf '%s' /mnt/e/go/bin/go.exe)}
VER=${DEPLOYFIX_VERSION:-$(sed -n 's/^version *= *"\(.*\)"/\1/p' "$REPO/pyproject.toml" 2>/dev/null | head -1 | tr -d '\r')}
[ -n "$VER" ] || { echo "DEPLOYFIX_VERSION is required" >&2; exit 1; }

[ -f "$PYTHON_BASE/python.exe" ] ||
  { echo "missing Python 3.11 runtime: $PYTHON_BASE/python.exe" >&2; exit 1; }
[ -f "$VENV/pyvenv.cfg" ] ||
  { echo "missing integration virtual environment: $VENV" >&2; exit 1; }
[ -d "$SITE/openjiuwen" ] ||
  { echo "openJiuwen is not installed in $SITE" >&2; exit 1; }
[ -d "$SITE/chromadb" ] && [ -d "$SITE/aiosqlite" ] &&
  [ -d "$SITE/Crypto" ] && [ -d "$SITE/onnxruntime" ] ||
  { echo "openJiuwen memory dependencies are incomplete in $VENV" >&2; exit 1; }
[ "$(find "$SITE" -maxdepth 1 -type d -name 'filelock-*.dist-info' | wc -l)" -eq 1 ] &&
  [ -d "$SITE/filelock" ] && [ -d "$SITE/filelock-3."*.dist-info ] ||
  { echo "openJiuwen requires exactly one filelock 3.x distribution" >&2; exit 1; }
[ -d "$INTEGRATION/cmd/deployfix-mcp" ] ||
  { echo "missing deployfix-mcp source" >&2; exit 1; }

if [ "${RUNTIME_VALIDATION_REUSE:-0}" != "1" ] &&
  [ "${RUNTIME_STAGED:-0}" != "1" ] &&
  [ ! -x "$INTEGRATION/deployfix-mcp.exe" ]; then
  echo "-- building deployfix-mcp"
  (cd "$INTEGRATION" && GOOS=windows GOARCH=amd64 "$GO_EXE" build -trimpath \
    -buildvcs=false -ldflags "-X main.version=$VER" \
    -o deployfix-mcp.exe ./cmd/deployfix-mcp) ||
    { echo "deployfix-mcp.exe was not produced" >&2; exit 1; }
fi

if [ "${RUNTIME_STAGED:-0}" != "1" ]; then
  echo "-- staging and archiving $RUNTIME"
  if command -v powershell.exe >/dev/null 2>&1; then
    PYTHON_BASE_WIN=$(wslpath -w "$PYTHON_BASE")
    PYTHON_BASE="$PYTHON_BASE_WIN" powershell.exe -NoProfile \
      -ExecutionPolicy Bypass -File "$(wslpath -w "$REPO/src/scripts/build-jiuwen-runtime.ps1")"
  else
    echo "build-jiuwen-runtime requires Windows PowerShell and tar.exe" >&2
    exit 1
  fi
fi

RUNTIME_ZIP=$RUNTIME/jiuwen-runtime.zip
[ -s "$RUNTIME_ZIP" ] ||
  { echo "runtime archive was not produced: $RUNTIME_ZIP" >&2; exit 1; }
WORK=$OUT/jiuwen-runtime-work
if [ "${RUNTIME_VALIDATION_REUSE:-0}" = "1" ] &&
  [ -x "$WORK/python/python.exe" ] && [ -s "$WORK/deployfix-mcp.exe" ]; then
  echo "-- reusing extracted runtime for isolated validation"
else
  echo "-- unpacking $RUNTIME_ZIP for isolated validation"
  rm -rf "$WORK"
  mkdir -p "$WORK"
  # Windows PowerShell 5 lacks .NET's extraction overload; ZipFile::OpenRead
  # works consistently on Windows and WSL-hosted Python.
  python.exe - "$(wslpath -w "$RUNTIME_ZIP")" "$(wslpath -w "$WORK")" <<'PY'
import sys
from pathlib import Path
from zipfile import ZipFile

archive, destination = Path(sys.argv[1]), Path(sys.argv[2])
with ZipFile(archive) as package:
    package.extractall(destination)
PY
  [ -f "$WORK/python/python.exe" ] && [ -f "$WORK/deployfix-mcp.exe" ] ||
    { echo "failed to extract runtime archive" >&2; exit 1; }
fi
[ -f "$WORK/python/python.exe" ] ||
  { echo "runtime archive has an unexpected root layout" >&2; exit 1; }
# Never overlay a new filelock package on files left by an older copy. The
# source venv can itself contain mixed namespace residue after upgrades.
rm -rf "$WORK/python/Lib/site-packages/filelock"
cp -R "$SITE/filelock" "$WORK/python/Lib/site-packages/"
# A damaged source venv can leave both filelock 3.x and 4.x dist-info behind.
# The package payload itself cannot distinguish their ABI, so packaging a
# single declaration is the only way to keep the runtime deterministic.
rm -rf "$WORK/python/Lib/site-packages/filelock-"*.dist-info
cp -R "$SITE/filelock-3."*.dist-info "$WORK/python/Lib/site-packages/"
[ ! -d "$WORK/python/Lib/site-packages/filelock-4."*.dist-info ] ||
  { echo "packaged runtime contains filelock 4 metadata" >&2; exit 1; }
rm -rf \
  "$WORK/python/Lib/site-packages/pip" \
  "$WORK/python/Lib/site-packages/pip-"*.dist-info \
  "$WORK/python/Lib/site-packages/pytest" \
  "$WORK/python/Lib/site-packages/pytest-"*.dist-info \
  "$WORK/python/Lib/site-packages/_pytest" \
  "$WORK/python/Lib/site-packages/iniconfig" \
  "$WORK/python/Lib/site-packages/iniconfig-"*.dist-info \
  "$WORK/python/Lib/site-packages/pluggy" \
  "$WORK/python/Lib/site-packages/pluggy-"*.dist-info
rm -rf \
  "$WORK/python/Lib/site-packages/__editable__."* \
  "$WORK/python/Lib/site-packages/__editable___"*
find "$WORK/python/Lib/site-packages" "$WORK/python/Lib/__pycache__" \
  -maxdepth 2 -iname '__editable__*' -exec rm -rf {} + 2>/dev/null || true
# Exclude unrelated GUI, OCR and media packages. openJiuwen's memory parser
# imports pandas/pdfplumber/python-docx/openpyxl eagerly, so those stay.
for package in \
  PySide6 PySide6-*.dist-info shiboken6 shiboken6-*.dist-info \
  cv2 opencv_python-*.dist-info opencv_python_headless-*.dist-info \
  imageio_ffmpeg imageio_ffmpeg-*.dist-info \
  av av-*.dist-info av.libs \
  ctranslate2 ctranslate2-*.dist-info \
  rapidocr_onnxruntime rapidocr_onnxruntime-*.dist-info \
  matplotlib matplotlib-*.dist-info mpl_toolkits \
  capstone capstone-*.dist-info \
  pikepdf pikepdf.libs pikepdf-*.dist-info \
  tcl86t.dll tk86t.dll _tkinter.pyd tkinter tcl tkdnd2.8; do
  rm -rf "$WORK/python/Lib/site-packages/$package"
  rm -rf "$WORK/python/Lib/$package"
  rm -rf "$WORK/python/DLLs/$package"
done
find "$WORK" -type d -name '__pycache__' -prune -exec rm -rf {} +
find "$WORK" -type f \( -name '*.pyc' -o -name '*.pyo' \) -delete

echo "-- copying ojw runtime"
rm -rf "$WORK/ojw"
cp -R "$INTEGRATION/python/ojw" "$WORK/"
find "$WORK/ojw" -type d -name '__pycache__' -prune -exec rm -rf {} +
find "$WORK/ojw" -type f \( -name '*.pyc' -o -name '*.pyo' \) -delete

if [ "${RUNTIME_VALIDATION_REUSE:-0}" != "1" ]; then
  echo "-- copying deployfix-mcp"
  cp -f "$INTEGRATION/deployfix-mcp.exe" "$WORK/deployfix-mcp.exe"
  [ -s "$WORK/deployfix-mcp.exe" ] ||
    { echo "deployfix-mcp.exe was not produced" >&2; exit 1; }
fi
rm -rf "$WORK/python/Lib/site-packages/deployfix_ojw-"*.dist-info
rm -f "$WORK/deployfix-mcp.exe"
cp -f "$INTEGRATION/python/pyproject.toml" "$WORK/pyproject.toml"
cp -f "$INTEGRATION/deployfix-mcp.exe" "$WORK/deployfix-mcp.exe"

echo "-- validating isolated runtime"
if grep -R -l -F "$REPO" "$WORK/python/Lib/site-packages" >/dev/null 2>&1; then
  echo "packaged site-packages still references the workspace source" >&2
  exit 1
fi
[ "$(find "$WORK/python/Lib/site-packages" \
  -maxdepth 1 -type d -name 'filelock-*.dist-info' | wc -l)" -eq 1 ] ||
  { echo "packaged runtime has conflicting filelock metadata" >&2; exit 1; }
cat > "$WORK/runtime_selftest.py" <<'PY'
import importlib.util
import openjiuwen
import ojw.runtime

required = (
    "chromadb", "aiosqlite", "Crypto", "filelock", "onnxruntime",
    "pandas", "pdfplumber", "docx", "openpyxl", "agent_sandbox",
)
missing = [name for name in required if importlib.util.find_spec(name) is None]
if missing:
    raise RuntimeError("missing runtime dependencies: " + ", ".join(missing))
print("runtime_import=ok")
print("dependency_probe=ok")
PY
WIN_WORK=$(wslpath -w "$WORK")
WIN_PYTHON="$WIN_WORK\\python\\python.exe"
WIN_MCP="$WIN_WORK\\deployfix-mcp.exe"
SELFTEST=$(cd "$WORK" && DEPLOYFIX_HOME="$WIN_WORK" PYTHONPATH="$WIN_WORK" \
  "$WIN_PYTHON" runtime_selftest.py 2>&1) || {
  echo "$SELFTEST" >&2
  echo "isolated Python import failed" >&2
  rm -f "$WORK/runtime_selftest.py"
  exit 1
}
rm -f "$WORK/runtime_selftest.py"
printf '%s\n' "$SELFTEST"
printf '%s\n' "$SELFTEST" | grep -q 'dependency_probe=ok' ||
  { echo "runtime dependency probe did not complete" >&2; exit 1; }
PROBE=$(cd "$WORK" && DEPLOYFIX_HOME="$WIN_WORK" PYTHONPATH="$WIN_WORK" \
  "$WIN_PYTHON" -m ojw.runtime probe --binary "$WIN_MCP" 2>&1) || {
  echo "$PROBE" >&2
  echo "runtime probe failed" >&2
  exit 1
}
printf '%s\n' "$PROBE" | grep -q '"event": "status"' ||
  { echo "$PROBE" >&2; echo "runtime probe emitted no status" >&2; exit 1; }

cat > "$WORK/BUILD-INFO.txt" <<EOF
DeployFix openJiuwen runtime
Python: 3.11
openJiuwen: 0.1.21
Built from: integrations/jiuwen
EOF

echo "-- repacking validated runtime"
POWERSHELL_WORK=$(wslpath -w "$WORK")
POWERSHELL_ZIP=$(wslpath -w "$OUT/jiuwen-runtime-validation.zip")
DOTNET_EXE=${DOTNET_EXE:-/mnt/c/Program\ Files/dotnet/dotnet.exe}
"$DOTNET_EXE" run --project \
  "$(wslpath -w "$REPO/src/scripts/runtime-zip/runtime-zip.csproj")" \
  --configuration Release -- --source "$POWERSHELL_WORK" \
  --destination "$POWERSHELL_ZIP" ||
  { echo "failed to repack validated runtime" >&2; exit 1; }
mv -f "$POWERSHELL_ZIP" "$RUNTIME_ZIP"
[ -s "$RUNTIME_ZIP" ] || { echo "repacked runtime archive is empty" >&2; exit 1; }
rm -rf "$WORK"
if [ "${RUNTIME_PRESERVE_MCP:-0}" != "1" ]; then
  rm -f "$INTEGRATION/deployfix-mcp.exe"
fi

echo "-- runtime archive size: $(du -h "$RUNTIME_ZIP" | cut -f1)"
echo "BUILD_JIUWEN_RUNTIME_OK"
