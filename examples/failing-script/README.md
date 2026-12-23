# Shell 脚本部署失败示例

`deploy.sh` 因缺少 `config/app.env` 以非零状态退出。修复需要在
`examples/failing-script/` 中创建 `config/app.env`，再重新执行脚本。

该示例不需要 Docker。在仓库根目录构建并运行 DeployFix：

```bash
go build -C src -o ../bin/deployfix ./cmd/deployfix
./bin/deployfix diagnose examples/failing-script
```

DeployFix 会检查脚本及其文件依赖、复现失败、请求修复审批，并重新执行以验证结果。
