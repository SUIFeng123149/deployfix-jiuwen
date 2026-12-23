# Compose 构建失败示例

`docker compose build` 因 Dockerfile 中的 `COPY ./missing-file.txt` 指向不存在的
文件而失败。修复方式是在 `examples/failing-compose/` 中创建
`missing-file.txt`，再重新构建并启动服务。

该示例需要 Docker 与 Docker Compose。在仓库根目录构建 DeployFix：

```bash
go build -C src -o ../bin/deployfix ./cmd/deployfix
./bin/deployfix diagnose examples/failing-compose
```

DeployFix 会复现构建失败、检查 Dockerfile 与 Compose 配置并定位缺失的构建输入。
修复操作需要经过审批，完成后会重新构建并验证服务。

恢复初始失败状态：

```bash
docker compose -f examples/failing-compose/docker-compose.yml down
rm -f examples/failing-compose/missing-file.txt
```
