# 演示：Dockerfile 构建失败（M4 验收场景 2）

`docker build` 会在 `RUN ls /app/required.txt` 处失败（文件缺失）。
修复：在项目根创建 `required.txt`，重新构建并验证容器存活。

```bash
uv run deployfix diagnose examples/failing-dockerfile
```

验证引擎（M4）：build 成功 → 容器启动存活 10s → 通过。
