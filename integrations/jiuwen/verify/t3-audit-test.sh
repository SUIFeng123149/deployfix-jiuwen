#!/usr/bin/env bash
# Verify that the T3 audit cannot accept substring counters or a missing test.
set -euo pipefail
ROOT=$(cd "$(dirname "$0")/../../.." && pwd) || exit 1
AUDIT="$ROOT/integrations/jiuwen/verify/t3-audit.sh"
TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT

cat >"$TMP/go" <<'GO'
#!/usr/bin/env bash
if [ "${N3_FAKE_MODE:-}" = "substring" ]; then
  echo "--- PASS: TestProductionMCPTier3NeverCallsSandboxOrHost (0.01s)"
  echo "t3_production_executions_foo=0"
  exit 0
fi
if [ "${N3_FAKE_MODE:-}" = "stale" ]; then
  echo "--- PASS: TestSomeOtherTest"
  echo "t3_production_executions=0"
  exit 0
fi
if [ "${N3_FAKE_MODE:-}" = "success" ]; then
  echo "--- PASS: TestProductionMCPTier3NeverCallsSandboxOrHost (0.01s)"
  echo "    t3_production_executions=0"
  exit 0
fi
if [ "${N3_FAKE_MODE:-}" = "all-pass" ]; then
  case "$*" in
    *TestProductionMCPTier3NeverCallsSandboxOrHost*)
      echo "--- PASS: TestProductionMCPTier3NeverCallsSandboxOrHost (0.01s)"
      echo "    t3_production_executions=0" ;;
    *TestT3RefusedBeforeHostWhenSandboxSinkDisabled*)
      echo "--- PASS: TestT3RefusedBeforeHostWhenSandboxSinkDisabled (0.01s)"
      echo "    t3_legacy_executions=0" ;;
    *TestBridgeRefusesTier3WithoutStartingPython*)
      echo "--- PASS: TestBridgeRefusesTier3WithoutStartingPython (0.01s)"
      echo "    t3_bridge_executions=0" ;;
    *TestT3SnapshotEvidenceDoesNotExecute*)
      echo "--- PASS: TestT3SnapshotEvidenceDoesNotExecute (0.01s)"
      echo "    t3_snapshot_executions=0" ;;
    *)
      echo "unexpected audit selector: $*" >&2
      exit 2 ;;
  esac
  echo "PASS"
  echo "ok fixture"
  exit 0
fi
exit 1
GO
chmod +x "$TMP/go"

set +e
output=$(cd "$ROOT" && PATH="$TMP:$PATH" N3_FAKE_MODE=substring \
  bash "$AUDIT" 2>&1)
status=$?
set -e
if [ "$status" -eq 0 ] || ! printf '%s\n' "$output" | grep -Fq 't3_verdict=FAIL'; then
  printf '%s\n%s\n' "$output" "substring counter was accepted"
  exit 1
fi
echo "t3_audit_anchor_smoke=PASS"

set +e
output=$(cd "$ROOT" && PATH="$TMP:$PATH" N3_FAKE_MODE=stale \
  bash "$AUDIT" 2>&1)
status=$?
set -e
if [ "$status" -eq 0 ] || ! printf '%s\n' "$output" | grep -Fq 't3_verdict=FAIL'; then
  printf '%s\n%s\n' "$output" "stale selector was accepted"
  exit 1
fi
echo "t3_audit_pass_marker_smoke=PASS"

set +e
output=$(cd "$ROOT" && PATH="$TMP:$PATH" N3_FAKE_MODE=success \
  bash "$AUDIT" 2>&1)
status=$?
set -e
if [ "$status" -ne 1 ] || ! printf '%s\n' "$output" | grep -Fq 't3_production_executions=0'; then
  printf '%s\n%s\n' "$output" "real Go PASS output shape was not accepted"
  exit 1
fi
echo "t3_audit_go_file_line_smoke=PASS"

set +e
output=$(cd "$ROOT" && PATH="$TMP:$PATH" N3_FAKE_MODE=all-pass \
  bash "$AUDIT" 2>&1)
status=$?
set -e
if [ "$status" -ne 0 ] ||
   ! printf '%s\n' "$output" | grep -Fxq 't3_executed=0' ||
   ! printf '%s\n' "$output" | grep -Fxq 't3_verdict=PASS'; then
  printf '%s\n%s\n' "$output" "complete four-path audit did not pass"
  exit 1
fi
echo "t3_audit_all_four_pass_smoke=PASS"
