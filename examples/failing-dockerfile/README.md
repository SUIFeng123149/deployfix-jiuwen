# Dockerfile 构建失败示例

`docker build` 在 `RUN ls /app/required.txt` 处失败，因为构建上下文中缺少
`required.txt`。修复需要在 `examples/failing-dockerfile/` 中创建该文件，然后
重新构建。

该示例需要 Docker。在仓库根目录构建并运行 DeployFix：

```bash
go build -C src -o ../bin/deployfix ./cmd/deployfix
./bin/deployfix diagnose examples/failing-dockerfile
```

DeployFix 会读取 Dockerfile、复现构建失败、请求修复审批，并在构建成功后验证容器
运行状态。
