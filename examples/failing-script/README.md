# 演示：脚本部署失败（M4 验收场景 3）

`./deploy.sh` 因缺少 `config/app.env` 退出码 1。
修复：创建 `config/app.env` 后重新执行脚本。

```bash
uv run deployfix diagnose examples/failing-script
```
