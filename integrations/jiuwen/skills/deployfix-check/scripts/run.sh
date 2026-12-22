#!/usr/bin/env bash
# Freeze one Compose spec, confirm it, then issue a receipt for the separately
# verified launcher. Possession of this receipt is not signing authority.
set -uo pipefail
export MSYS_NO_PATHCONV=1
export MSYS2_ARG_CONV_EXCL='*'

HERE="$(cd "$(dirname "$0")" && pwd)"
ROOT="$(cd "$HERE/../../.." && pwd)"
HERE_NATIVE="$(cd "$HERE" && pwd -W)" || exit 1
ROOT_NATIVE="$(cd "$ROOT" && pwd -W)" || exit 1
BIN="$ROOT/bin/deployfix-mcp"
[ -f "$BIN.exe" ] && BIN="$BIN.exe"
PROJECT=""

while [ "$#" -gt 0 ]; do
  case "$1" in
    --project)
      [ "$#" -ge 2 ] || { echo "run.sh: --project missing path" >&2; exit 2; }
      PROJECT="$2"
      shift 2
      ;;
    *)
      echo "run.sh: unknown argument $1" >&2
      exit 2
      ;;
  esac
done
[ -n "$PROJECT" ] || { echo "usage: run.sh --project <directory>" >&2; exit 2; }
case "$PROJECT" in
  [A-Za-z]:[\\/]*) PROJECT="/${PROJECT:0:1}${PROJECT:2}"; PROJECT="$(printf '%s' "$PROJECT" | tr '\\' '/')" ;;
esac
[ -d "$PROJECT" ] || { echo "PROJECT_NOT_FOUND" >&2; exit 2; }
PROJECT="$(cd "$PROJECT" && pwd -W)" || { echo "PROJECT_NOT_FOUND" >&2; exit 2; }
[ -f "$BIN" ] || { echo "MCP_UNAVAILABLE" >&2; exit 1; }

to_native_path() {
  local path="$1" windows
  if [[ "$path" =~ ^/[A-Za-z]/ ]]; then
    path="${path:1:1}:${path:2}"
    printf '%s' "$path"
    return
  fi
  case "$path" in
    [A-Za-z]:[\\/]*) printf '%s' "$path" ;;
    /*)
      windows="$(cd "$path" && cmd.exe /d /c cd 2>/dev/null | tr -d '\r')"
      [ -n "$windows" ] || return 1
      printf '%s' "$windows"
      ;;
    *) printf '%s' "$path" ;;
  esac
}

HARNESS="${DEPLOYFIX_N5_TEST_HARNESS:-0}"
TOKEN_PATH="${DEPLOYFIX_N5_TEST_TOKEN_FILE:-}"
[ -n "$TOKEN_PATH" ] || TOKEN_PATH="$("$BIN" --test-token-path | tr -d '\r')"
[ -n "$TOKEN_PATH" ] || { echo "TEST_TOKEN_PATH_UNAVAILABLE" >&2; exit 2; }
case "$TOKEN_PATH" in
  /[A-Za-z]/*) NATIVE_TOKEN_PATH="${TOKEN_PATH:1:1}:${TOKEN_PATH:2}" ;;
  *) NATIVE_TOKEN_PATH="$TOKEN_PATH" ;;
esac
export DEPLOYFIX_N5_TEST_TOKEN_FILE="$NATIVE_TOKEN_PATH"
export DEPLOYFIX_N5_TEST_APPROVAL_DIR="$(dirname "$NATIVE_TOKEN_PATH")"
export APPROVAL_HOME="$DEPLOYFIX_N5_TEST_APPROVAL_DIR"
if [[ "$TOKEN_PATH" =~ ^/[A-Za-z]/ ]]; then
  CHILD_TOKEN_PATH="/$(printf '%s' "$NATIVE_TOKEN_PATH" | sed -E 's#^([A-Za-z]):#\1/#')"
else
  CHILD_TOKEN_PATH="$NATIVE_TOKEN_PATH"
fi
PENDING="$(cd "$PROJECT"; "$BIN" --project-root "$PROJECT" --issue-approval-spec-path)" || {
  echo "APPROVAL_SPEC_FAILED" >&2
  exit 1
}
[ -s "$PENDING" ] || { echo "APPROVAL_SPEC_FAILED" >&2; exit 1; }
python -c 'import json,sys; d=json.load(open(sys.argv[1],encoding="utf-8")); print("action:",d["action"]); print("target:",d["target"]); print("argv:"," ".join(d["argv"])); print("expires_at:",d["expires_at"]); print("execute this exact one-time action only after inspection? type yes:",end=" ",flush=True)' "$PENDING" >&2
IFS= read -r ANSWER || ANSWER=""
if [ "$HARNESS" = "1" ] && [ -n "${DEPLOYFIX_N5_APPROVAL_ANSWER:-}" ]; then
  ANSWER="$DEPLOYFIX_N5_APPROVAL_ANSWER"
fi
[ "$ANSWER" = "yes" ] || { echo "APPROVAL_DECLINED" >&2; exit 3; }

mkdir -p "$(dirname "$NATIVE_TOKEN_PATH")" || {
  echo "APPROVAL_SIGN_FAILED: approval cache unavailable" >&2
  exit 1
}
if [ ! -f "$NATIVE_TOKEN_PATH" ]; then
  "$BIN" --issue-test-token --test-token-path-value "$NATIVE_TOKEN_PATH" >/dev/null || {
    echo "APPROVAL_SIGN_FAILED: test key unavailable" >&2
    exit 1
  }
fi

LAUNCHER_ROOT="$ROOT_NATIVE"
LAUNCHER_PYTHON="${DEPLOYFIX_PYTHON:-python}"
case "$LAUNCHER_PYTHON" in
  [A-Za-z]:[\\/]*|/*)
    LAUNCHER_PYTHON="$(to_native_path "$LAUNCHER_PYTHON")"
    ;;
  *) LAUNCHER_PYTHON="$(command -v "$LAUNCHER_PYTHON" 2>/dev/null || printf '%s' "$LAUNCHER_PYTHON")" ;;
esac
case "$BIN" in
  /*)
    NATIVE_BIN="$(to_native_path "$BIN")" || { echo "MCP_UNAVAILABLE" >&2; exit 1; }
    CHILD_BIN="$(dirname "$NATIVE_BIN")/$(basename "$BIN")"
    ;;
  *) CHILD_BIN="$(to_native_path "$BIN")" ;;
esac
CHILD_PROJECT="$(to_native_path "$PROJECT")" || { echo "PROJECT_NOT_FOUND" >&2; exit 1; }
LAUNCHER_SCRIPT="$ROOT_NATIVE\\python\\ojw\\approval_launcher.py"
for value in "$LAUNCHER_PYTHON" "$LAUNCHER_SCRIPT" "$CHILD_BIN" "$CHILD_PROJECT"; do
  case "$value" in
    *\;*|*$'\n'*|*$'\r'*) echo "APPROVAL_COMMAND_INVALID: malformed native path" >&2; exit 1 ;;
  esac
done
[ -f "$ROOT/python/ojw/approval_launcher.py" ] || {
  echo "APPROVAL_COMMAND_INVALID: launcher script unavailable" >&2; exit 1
}
LAUNCHER_ARGS="$LAUNCHER_PYTHON"$'\n'"$LAUNCHER_SCRIPT"$'\n'"$CHILD_BIN"$'\n'"--project-root"$'\n'"$CHILD_PROJECT"
DEPLOY_ARGS="docker"$'\n'"compose"
DEPLOY_FILES="$(python -c 'import json,sys; d=json.load(open(sys.argv[1],encoding="utf-8")); print("\n".join(a for i,a in enumerate(d["argv"]) if i > 0 and d["argv"][i-1] == "-f"))' "$PENDING")"
while IFS= read -r FILE; do
  [ -n "$FILE" ] || continue
  DEPLOY_ARGS+=$'\n'"-f"$'\n'"$FILE"
done <<< "$DEPLOY_FILES"
LAUNCHER_ARGS+=$'\n'"$DEPLOY_ARGS"$'\n'"up"$'\n'"-d"$'\n'"--build"

export PYTHONUTF8=1
export DEPLOYFIX_N5_TEST_HARNESS=1
LAUNCHER_SIGNED="$("$BIN" --project-root "$PROJECT" --approval-dir "$APPROVAL_HOME" \
  --approval-spec-file "$PENDING" \
  --approval-argv "$LAUNCHER_ARGS" --issue-launcher-receipt)" || {
  echo "APPROVAL_SIGN_FAILED: launcher receipt generation failed" >&2
  exit 1
}
DEPLOY_RECEIPT_FILE="$APPROVAL_HOME/approval-spec.json"
DEPLOY_RECEIPT="$(cat "$DEPLOY_RECEIPT_FILE")"
APPROVAL_PROOF="$("$BIN" --project-root "$PROJECT" --approval-dir "$APPROVAL_HOME" \
  --approval-spec-file "$DEPLOY_RECEIPT_FILE" --issue-proof-session)" || {
  echo "APPROVAL_SIGN_FAILED: proof session generation failed" >&2
  exit 1
}

export DEPLOYFIX_N5_DEPLOY_RECEIPT="$DEPLOY_RECEIPT"
export DEPLOYFIX_N5_SIGNED_LAUNCH="$LAUNCHER_SIGNED"
export DEPLOYFIX_JIUWEN_MCP_APPROVAL="$LAUNCHER_SIGNED"
export DEPLOYFIX_N5_PROOF_SESSION="$APPROVAL_PROOF"
export DEPLOYFIX_N5_KEYFILE="$CHILD_TOKEN_PATH"
export DEPLOYFIX_N5_DEPLOY_RECEIPT_PATH="$DEPLOY_RECEIPT_FILE"
export DEPLOYFIX_N5_LAUNCHER_ARGS="$LAUNCHER_ARGS"
export DEPLOYFIX_PYTHON="$LAUNCHER_PYTHON"
export DEPLOYFIX_JIUWEN_MCP_APPROVAL_LEDGER="$CHILD_TOKEN_PATH.ledger"
export DEPLOYFIX_N5_MCP_BINARY="$CHILD_BIN"
export DEPLOYFIX_JIUWEN_MCP_WRITE=1
export DEPLOYFIX_JIUWEN_PROBE_ONLY=1
export DEPLOYFIX_JIUWEN_SANDBOX=1
export DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS=1
export DEPLOYFIX_VERIFY_ALLOW_NETWORK=1
echo "APPROVAL_READY: one launcher receipt issued" >&2
exec "$LAUNCHER_PYTHON" "$HERE_NATIVE\\skill_run.py" --project "$PROJECT" --binary "$CHILD_BIN" \
  --root "$ROOT_NATIVE" --approved
