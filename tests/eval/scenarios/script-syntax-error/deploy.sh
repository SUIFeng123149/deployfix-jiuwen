#!/bin/sh
# 演示：脚本语法错误（M5 评测场景 14）
if [ -f ./data/input.txt ]; then
  echo "input exists"
echo "missing fi 导致语法错误"
