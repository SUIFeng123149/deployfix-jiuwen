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
#     python/python.exe
#     python/Lib/...
#     python/Lib/site-packages/...
#     ojw/...
#     deployfix-mcp.exe
#
# The runtime intentionally excludes caches, pip, pytest and editable-install
# metadata. A fresh copy of ojw is placed on PYTHONPATH by the Go bridge.
set -eu

REPO=$(cd "$(dirname "$0")/../.." && pwd)
INTEGRATION=$REPO/integrations/jiuwen
VENV=$INTEGRATION/python/.venv
SITE=$VENV/Lib/site-packages
OUT=$REPO/dist/gobuild
RUNTIME=$OUT/jiuwen-runtime
PYTHON_BASE=${PYTHON_BASE:-/mnt/c/Users/22768/AppData/Local/Programs/Python/Python311}
GO_EXE=${GO_EXE:-$(command -v go.exe || command -v go || printf '%s' /mnt/e/go/bin/go.exe)}
VER=$(sed -n 's/^version *= *"\(.*\)"/\1/p' "$REPO/pyproject.toml" | head -1 | tr -d '\r')
[ -n "$VER" ] || { echo "missing the MCP version" >&2; exit 1; }

[ -f "$PYTHON_BASE/python.exe" ] ||
  { echo "missing Python 3.11 runtime: $PYTHON_BASE/python.exe" >&2; exit 1; }
[ -f "$VENV/pyvenv.cfg" ] ||
  { echo "missing integration virtual environment: $VENV" >&2; exit 1; }
[ -d "$SITE/openjiuwen" ] ||
  { echo "openJiuwen is not installed in $SITE" >&2; exit 1; }
[ -d "$INTEGRATION/cmd/deployfix-mcp" ] ||
  { echo "missing deployfix-mcp source" >&2; exit 1; }

echo "-- staging $RUNTIME"
rm -rf "$RUNTIME"
mkdir -p "$RUNTIME/python/Lib/site-packages"

echo "-- copying Python 3.11"
cp "$PYTHON_BASE/python.exe" "$PYTHON_BASE/python3.dll" \
  "$PYTHON_BASE/python311.dll" "$PYTHON_BASE/vcruntime140.dll" \
  "$PYTHON_BASE/vcruntime140_1.dll" "$RUNTIME/python/"
cp -R "$PYTHON_BASE/DLLs" "$RUNTIME/python/"
cp -R "$PYTHON_BASE/Lib/." "$RUNTIME/python/Lib/"

echo "-- copying installed openJiuwen dependencies"
cp -R "$SITE/." "$RUNTIME/python/Lib/site-packages/"
rm -rf \
  "$RUNTIME/python/Lib/site-packages/pip" \
  "$RUNTIME/python/Lib/site-packages/pip-"*.dist-info \
  "$RUNTIME/python/Lib/site-packages/pytest" \
  "$RUNTIME/python/Lib/site-packages/pytest-"*.dist-info \
  "$RUNTIME/python/Lib/site-packages/_pytest" \
  "$RUNTIME/python/Lib/site-packages/iniconfig" \
  "$RUNTIME/python/Lib/site-packages/iniconfig-"*.dist-info \
  "$RUNTIME/python/Lib/site-packages/pluggy" \
  "$RUNTIME/python/Lib/site-packages/pluggy-"*.dist-info
rm -f \
  "$RUNTIME/python/Lib/site-packages/__editable__."* \
  "$RUNTIME/python/Lib/site-packages/__editable___"*
# Packages installed for unrelated GUI, OCR, media and document-conversion
# experiments are not declared by openJiuwen and are not used by this runtime.
for package in \
  PySide6 PySide6-*.dist-info shiboken6 shiboken6-*.dist-info \
  cv2 opencv_python-*.dist-info opencv_python_headless-*.dist-info \
  imageio_ffmpeg imageio_ffmpeg-*.dist-info \
  av av-*.dist-info av.libs \
  ctranslate2 ctranslate2-*.dist-info \
  onnxruntime onnxruntime-*.dist-info \
  rapidocr_onnxruntime rapidocr_onnxruntime-*.dist-info \
  matplotlib matplotlib-*.dist-info mpl_toolkits \
  contourpy contourpy-*.dist-info cycler cycler-*.dist-info \
  kiwisolver kiwisolver-*.dist-info fontTools fonttools-*.dist-info \
  PIL pillow-*.dist-info \
  pandas pandas-*.dist-info pandas.libs \
  pdfplumber pdfplumber-*.dist-info pdfminer \
  pdfminer_six-*.dist-info pypdfium2 pypdfium2-*.dist-info pypdfium2_raw \
  python_docx-*.dist-info docx docx2txt docx2txt-*.dist-info \
  pptx python_pptx-*.dist-info \
  openpyxl openpyxl-*.dist-info et_xmlfile et_xmlfile-*.dist-info \
  xlrd xlrd-*.dist-info pyxlsb pyxlsb-*.dist-info \
  Crypto pycryptodome-*.dist-info \
  capstone capstone-*.dist-info \
  pikepdf pikepdf.libs pikepdf-*.dist-info \
  tcl86t.dll tk86t.dll _tkinter.pyd tkinter tcl tkdnd2.8; do
  rm -rf "$RUNTIME/python/Lib/site-packages/$package"
  rm -rf "$RUNTIME/python/Lib/$package"
  rm -rf "$RUNTIME/python/DLLs/$package"
done
find "$RUNTIME" -type d -name '__pycache__' -prune -exec rm -rf {} +
find "$RUNTIME" -type f \( -name '*.pyc' -o -name '*.pyo' \) -delete

echo "-- copying ojw runtime"
cp -R "$INTEGRATION/python/ojw" "$RUNTIME/"
find "$RUNTIME/ojw" -type d -name '__pycache__' -prune -exec rm -rf {} +
find "$RUNTIME/ojw" -type f \( -name '*.pyc' -o -name '*.pyo' \) -delete

echo "-- building deployfix-mcp"
(cd "$INTEGRATION" && GOOS=windows GOARCH=amd64 "$GO_EXE" build -trimpath \
  -buildvcs=false -ldflags "-X main.version=$VER" \
  -o deployfix-mcp.exe ./cmd/deployfix-mcp)
mv -f "$INTEGRATION/deployfix-mcp.exe" "$RUNTIME/deployfix-mcp.exe"
[ -s "$RUNTIME/deployfix-mcp.exe" ] ||
  { echo "deployfix-mcp.exe was not produced" >&2; exit 1; }

echo "-- validating isolated runtime"
cat > "$RUNTIME/runtime_selftest.py" <<'PY'
import openjiuwen
import ojw.runtime

print("runtime_import=ok")
PY
SELFTEST=$(cd "$RUNTIME" && cmd.exe /d /c \
  'set "PYTHONPATH=%CD%" && python\python.exe runtime_selftest.py' \
  2>&1) || {
  echo "$SELFTEST" >&2
  echo "isolated Python import failed" >&2
  rm -f "$RUNTIME/runtime_selftest.py"
  exit 1
}
rm -f "$RUNTIME/runtime_selftest.py"
printf '%s\n' "$SELFTEST"
PROBE=$(cd "$RUNTIME" && cmd.exe /d /c \
  'set "PYTHONPATH=%CD%" && python\python.exe -m ojw.runtime probe --binary deployfix-mcp.exe' \
  2>&1) || {
  echo "$PROBE" >&2
  echo "runtime probe failed" >&2
  exit 1
}
printf '%s\n' "$PROBE" | grep -q '"event": "status"' ||
  { echo "$PROBE" >&2; echo "runtime probe emitted no status" >&2; exit 1; }

cat > "$RUNTIME/BUILD-INFO.txt" <<EOF
DeployFix openJiuwen runtime
Python: 3.11
openJiuwen: 0.1.21
Built from: integrations/jiuwen
EOF

echo "-- runtime size: $(du -sh "$RUNTIME" | cut -f1)"
echo "BUILD_JIUWEN_RUNTIME_OK"
