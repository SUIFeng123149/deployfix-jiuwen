# 知识库检索机器预标注稿（中文复核版）

状态：**AI 生成的候选标签，还不是正式人工金标。**

`ai-prelabel.jsonl` 中有 10 条可回答问题和 5 条无答案问题，对应当前装机
知识库中的 GitHub 社区语料。所有记录都使用
`source: "ai_prelabel_human_review_required"`。人工复核完全部题目、证据链接和
无答案判断后，才应把来源改成 `human`。

## 为什么检索问题仍是英文

知识库目前收录的是英文 GitHub Issue。若把送检问题全改成中文，评测会同时测到
“中英文检索能力”和“相关文档排序”两个变量，难以判断分数变化来自哪里。因此：

- `query` 保留英文，用于真实检索；
- 本页提供中文题面、中文判定说明和 Issue 链接，供人工复核；
- JSONL 的 `evidence` 字段已经全部翻译成中文。

## 10 条可回答候选

| 编号 | 中文题面 | 当前英文检索问题 | 正确答案文档 |
|---|---|---|---|
| `prelabel-answer-01` | 依赖服务在应用启动前退出时，为什么 `docker compose up --abort-on-container-exit` 会一直卡住？ | docker compose up --abort-on-container-exit hangs when dependency exits before dependent service starts | [docker/compose#14426](https://github.com/docker/compose/issues/14426) |
| `prelabel-answer-02` | 多个服务共用同一个镜像时，为什么 `compose up` 会按服务重复拉取镜像？ | docker compose up pulls same shared image once per service | [docker/compose#14463](https://github.com/docker/compose/issues/14463) |
| `prelabel-answer-03` | 为什么 `compose up` 会把新建的网络和卷重复报告两次？ | docker compose up reports each created network and volume twice | [docker/compose#14465](https://github.com/docker/compose/issues/14465) |
| `prelabel-answer-04` | Portainer 2.39.4 中，为什么 Git 子目录栈的相对 `env_file` 会从项目根目录解析？ | Portainer 2.39.4 relative env_file in Git stack resolves from project root | [portainer/portainer#13226](https://github.com/portainer/portainer/issues/13226) |
| `prelabel-answer-05` | 为什么 Traefik 的 HTTP/3 响应会把多个 `Set-Cookie` 合并，浏览器只保留第一个 Cookie？ | Traefik HTTP/3 multiple Set-Cookie headers merged browser keeps first cookie | [traefik/traefik#14260](https://github.com/traefik/traefik/issues/14260) |
| `prelabel-answer-06` | 为什么 Outline Docker 上传文件会报权限拒绝，而且存储目录必须属于 UID 1001？ | Outline Docker upload permission denied requires storage ownership UID 1001 | [outline/outline#14524](https://github.com/outline/outline/issues/14524) |
| `prelabel-answer-07` | 为什么执行 `ollama serve` 时，`127.0.0.1:11434` 会报地址已被占用？ | Ollama serve listen tcp 127.0.0.1:11434 bind only one usage of socket address | [ollama/ollama#3575](https://github.com/ollama/ollama/issues/3575) |
| `prelabel-answer-08` | 为什么 Gogs 使用 Docker 和 PostgreSQL 初始化时，会在创建 `version` 表时报 `id already exists`？ | Gogs Docker PostgreSQL migration version relation id already exists | [gogs/gogs#6233](https://github.com/gogs/gogs/issues/6233) |
| `prelabel-answer-09` | 为什么 Immich 的 PostgreSQL 大版本升级会在老 Linux 内核上报 `copy_file_range: Invalid argument`？ | Immich Postgres major upgrade copy_file_range Invalid argument older Linux kernel | [immich-app/immich#34227](https://github.com/immich-app/immich/issues/34227) |
| `prelabel-answer-10` | 为什么 Dify 在 Linux 源码部署后安装插件失败，原因是 Compose 中间件让插件存储归 root 所有？ | Dify plugin installation fresh Linux source setup middleware Compose plugin storage owned by root | [langgenius/dify#48319](https://github.com/langgenius/dify/issues/48319) |

当前机器评测结果：这 10 条全部在第 1 位命中，`Recall@5 = 1.0`、`MRR = 1.0`。

## 5 条无答案候选

| 编号 | 中文题面 | 当前英文检索问题 | 为什么暂定为无答案 |
|---|---|---|---|
| `prelabel-no-answer-01` | Argo CD 的 Redis TLS 证书续期失败并报 `x509 unknown authority`，应该怎么处理？ | Argo CD Redis TLS certificate renewal fails with x509 unknown authority | 全库未找到 Argo CD 相关文本 |
| `prelabel-no-answer-02` | Jenkins 的 Kubernetes Agent Pod 无法挂载 PVC 并报权限拒绝，应该怎么处理？ | Jenkins Kubernetes agent pod cannot mount PVC permission denied | 全库未找到 Jenkins 相关文本 |
| `prelabel-no-answer-03` | MySQL 8 启动时出现 `caching_sha2_password` 公钥获取错误，应该怎么处理？ | MySQL 8 caching_sha2_password public key retrieval error on startup | 全库未找到对应认证错误文本 |
| `prelabel-no-answer-04` | Spring Boot Actuator 健康检查因 Redis 集群失去法定人数而返回 `DOWN`，应该怎么处理？ | Spring Boot Actuator health endpoint returns DOWN because Redis cluster quorum lost | 有 Spring Boot 案例，但没有这个 Redis 集群故障场景 |
| `prelabel-no-answer-05` | Fedora 上 Docker Compose bind mount 因 SELinux `z` 参数被拒绝，应该怎么处理？ | Docker Compose bind mount SELinux z flag denied on Fedora | 有 Compose 内容，但没有该 SELinux 故障场景 |

这 5 条经过只读 SQL 粗筛，但不能只凭“关键词没搜到”证明语义上绝对没有答案，
所以仍需人工确认。

当前机器评测结果：这 5 条全部被 OR 兜底误召回，无答案误报率为 `1.0`。这正好复现
了选择性弃答尚未校准的问题。**在人工确认之前，不要用这 5 条直接调整阈值。**

## 人工复核步骤

1. 点开 10 个 Issue，确认它们确实回答了左侧中文题面。
2. 检查 5 条无答案问题是否能被知识库中的任何现有文档回答。
3. 必要时修改问题或标签；确认无误后，把 `source` 改成 `human`。
4. 用下面的命令重新评测：

```powershell
cd src
go run ./cmd/kb-eval `
  --db "$env:USERPROFILE\deployfix-data\kb\kb.db" `
  --queries ./testdata/kb-eval/ai-prelabel.jsonl `
  --top-k 5
```
