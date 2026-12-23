# mini-api

这是一个故意保留启动故障的轻量 HTTP 服务，用于 `deployfix up demo` 的端到端演示。

- 启动命令：`sh start.sh`
- 监听地址：`127.0.0.1:18099`
- 初始状态：`app.py` 缺少必要导入，服务无法启动
- 修复结果：访问 `http://127.0.0.1:18099/` 返回 `mini-api ok`

该示例不依赖 Docker。
