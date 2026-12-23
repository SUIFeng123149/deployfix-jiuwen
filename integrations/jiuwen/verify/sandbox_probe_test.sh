#!/usr/bin/env bash
# Smoke-test the probe wrapper's PASS, FAIL, unavailable, and skipped-probe
# branches. The fake interpreter proves the wrapper reached its probe
# subprocess and did not run the command on the host.
set -euo pipefail
ROOT=$(cd "$(dirname "$0")/../../.." && pwd) || exit 1
SCRIPT="$ROOT/integrations/jiuwen/verify/sandbox-probe.sh"
TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT

cat >"$TMP/python-fail" <<'PY'
#!/usr/bin/env bash
if [ "$1" = "-c" ]; then exit 0; fi
if [ "$2" = "--probe" ] && [ "$3" = "--gate-open" ]; then
  printf '\377localized gateway detail\n'
fi
echo "sandbox_probe=FAIL detail=fake unavailable"
exit 1
PY
cat >"$TMP/python-missing" <<'PY'
#!/usr/bin/env bash
if [ "$1" = "-c" ]; then exit 0; fi
exit 3
PY
cat >"$TMP/python-pass" <<'PY'
#!/usr/bin/env bash
if [ "$1" = "-c" ]; then exit 0; fi
echo "sandbox_probe=PASS detail=fake available"
exit 0
PY
chmod +x "$TMP/python-fail" "$TMP/python-missing" "$TMP/python-pass"

set +e
output=$(
  cd "$ROOT" || exit 1
  DEPLOYFIX_JIUWEN_SANDBOX=1 \
  PYTHON="$TMP/python-pass" \
  bash "$SCRIPT" 2>&1
)
status=$?
set -e
if [ "$status" -ne 0 ] || ! printf '%s\n' "$output" | grep -Fq 'sandbox_probe=PASS'; then
  printf '%s\n%s\n' "$output" "probe smoke status=$status, want PASS status 0"
  exit 1
fi
echo "sandbox_probe_pass_branch=PASS"

set +e
output=$(
  cd "$ROOT" || exit 1
  DEPLOYFIX_JIUWEN_SANDBOX=1 \
  PYTHON="$TMP/python-fail" \
  bash "$SCRIPT" 2>&1
)
status=$?
set -e
if [ "$status" -ne 1 ]; then
  printf '%s\n%s\n' "$output" "probe smoke status=$status, want 1"
  exit 1
fi
if ! printf '%s\n' "$output" | grep -aFq 'sandbox_probe=FAIL'; then
  printf '%s\n' "$output"
  exit 1
fi
echo "sandbox_probe_fail_branch=PASS"

set +e
output=$(
  cd "$ROOT" || exit 1
  PYTHON="$TMP/python-missing" \
  bash "$SCRIPT" 2>&1
)
status=$?
set -e
if [ "$status" -ne 2 ]; then
  printf '%s\n%s\n' "$output" "probe smoke status=$status, want 2"
  exit 1
fi
if ! printf '%s\n' "$output" | grep -Eq '^sandbox_probe=SKIP( reason=.*)?$'; then
  printf '%s\n' "$output"
  exit 1
fi
echo "sandbox_probe_unavailable_branch=PASS"

set +e
output=$(
  cd "$ROOT" || exit 1
  PYTHON="$TMP/python-fail" \
  bash "$SCRIPT" 2>&1
)
status=$?
set -e
if [ "$status" -ne 2 ] ||
   ! printf '%s\n' "$output" | grep -Fq 'reason=DEPLOYFIX_JIUWEN_SANDBOX 未打开'; then
  printf '%s\n%s\n' "$output" "probe skipped-probe status=$status, want SKIP status 2"
  exit 1
fi
echo "sandbox_probe_skipped_probe_branch=PASS"

# Candidate selection is exercised in an isolated root so the real project
# environment is never modified.
SELECT_ROOT="$TMP/select-root"
mkdir -p "$SELECT_ROOT/integrations/jiuwen/python/.venv-ojw/bin" \
         "$SELECT_ROOT/integrations/jiuwen/python/.venv/bin" \
         "$SELECT_ROOT/integrations/jiuwen/verify" \
         "$TMP/fake-bin"
cp "$SCRIPT" "$SELECT_ROOT/integrations/jiuwen/verify/sandbox-probe.sh"
cat >"$SELECT_ROOT/integrations/jiuwen/python/.venv-ojw/bin/python" <<'PY'
#!/usr/bin/env bash
if [ "$1" = "-c" ]; then exit 0; fi
echo "sandbox_probe=PASS detail=selected-venv-ojw"
exit 0
PY
cat >"$SELECT_ROOT/integrations/jiuwen/python/.venv/bin/python" <<'PY'
#!/usr/bin/env bash
if [ "$1" = "-c" ]; then exit 0; fi
echo "sandbox_probe=PASS detail=selected-legacy-venv"
exit 0
PY
cat >"$TMP/fake-bin/python" <<'PY'
#!/usr/bin/env bash
if [ "$1" = "-c" ]; then exit 0; fi
echo "sandbox_probe=PASS detail=selected-unrelated-python"
exit 0
PY
chmod +x "$SELECT_ROOT/integrations/jiuwen/python/.venv-ojw/bin/python" \
         "$SELECT_ROOT/integrations/jiuwen/python/.venv/bin/python" \
         "$TMP/fake-bin/python"

set +e
output=$(
  cd "$SELECT_ROOT" || exit 1
  PATH="$TMP/fake-bin:$PATH" \
  DEPLOYFIX_JIUWEN_SANDBOX=1 \
  bash integrations/jiuwen/verify/sandbox-probe.sh 2>&1
)
status=$?
set -e
if [ "$status" -ne 0 ] ||
   ! printf '%s\n' "$output" | grep -Fq 'detail=selected-venv-ojw' ||
   printf '%s\n' "$output" | grep -Fq 'detail=selected-unrelated-python'; then
  printf '%s\n%s\n' "$output" "probe did not prefer project .venv-ojw"
  exit 1
fi
echo "sandbox_probe_venv_ojw_preference=PASS"
