# mini-api

一个**故意写坏**的小服务：`deployfix up demo` 拿它演示「部署 → 失败 → 自动排障 → 验绿」。

- 启动：`sh start.sh`（监听 `127.0.0.1:18099`）
- 现状：跑不起来（`app.py` 里少一个 import）
- 期望：修好之后 `curl http://127.0.0.1:18099/` 回 `mini-api ok`

就是这么多 —— 没有 docker-compose.yml、没有 Dockerfile，所以**没装 Docker 的机器也能跑通**。
