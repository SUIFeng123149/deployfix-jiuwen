#!/bin/sh
if [ ! -f ./config/app.env ]; then
  echo "缺少 config/app.env，部署中止" >&2
  exit 1
fi
echo "deployed from script"
