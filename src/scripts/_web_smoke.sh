#!/bin/bash
# 临时：Web API 冒烟（执行后删除）
set -u
BASE=http://127.0.0.1:8988
echo "empty-loc: $(curl -s -m 5 -o /dev/null -w '%{http_code}' -X POST $BASE/api/sessions -H 'Content-Type: application/json' -d '{"location": ""}')"
RESP=$(curl -s -m 5 -X POST $BASE/api/sessions -H 'Content-Type: application/json' -d '{"location": "tests/fixtures/projects/compose-basic"}')
echo "create: $RESP"
SID=$(echo "$RESP" | sed -n 's/.*"session_id":"\([^"]*\)".*/\1/p')
sleep 4
echo "status: $(curl -s -m 5 "$BASE/api/sessions/$SID" | head -c 160)"
echo "bad-session: $(curl -s -m 5 -o /dev/null -w '%{http_code}' "$BASE/api/sessions/nope/events")"
