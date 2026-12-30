# 50 条“相近主题无答案”候选

状态：**已由 AI 联网核查并完成当前 kb.db 对照；来源为 `ai_web_verified`，不冒充人工金标。**

评测器已加入只读诊断字段：首位原始 BM25 候选的查询词覆盖率、匹配词、
原始 BM25 分数与首/次位间隔。覆盖率使用与生产 FTS5 相同的词项集合。
当前冻结规则只看“至少 2 个匹配词且覆盖率严格高于 2/3”；分数间隔只展示，
不参与弃答判定。

核查分三层：公开证据是否支持现实机制、题面是否准确描述该机制、当前 `kb.db`
是否已有能直接回答该完整组合的内容。只命中产品名、单个机制词或相近但不同的故障，
不算有答案。题面与公开证据不一致时先修正题面，再写入标签。

## 用途

- `no-answer-calibration.jsonl`：25 条，用于比较覆盖率、排名间隔和最小匹配证据等规则；
- `no-answer-holdout.jsonl`：25 条，只在规则和阈值冻结后验收，不能参与调参。

## 校准集 25 条

| 编号 | 中文题面 |
|---|---|
| `cal-no-01` | gVisor runsc 在 cgroup v2 freeze/thaw 后报 stopped，但 sandbox 进程不退出 |
| `cal-no-02` | Docker Compose 自定义 IPv6 桥接网络报找不到网关路由 |
| `cal-no-03` | buildx 跨架构构建 s390x 镜像时 QEMU 报 `exec format error` |
| `cal-no-04` | 容器重启后 Compose healthcheck 的 `start_interval` 被忽略 |
| `cal-no-05` | WSL2 bind mount 上的原子重命名报 `device or resource busy` |
| `cal-no-06` | Traefik mirror middleware 转发 WebSocket 升级时触发 recovered panic |
| `cal-no-07` | nginx ingress 的 mTLS 客户端证书链不完整并与 OCSP stapling 组合 |
| `cal-no-08` | kubeadm worker 因 TLS bootstrap token 过期或非法无法加入集群 |
| `cal-no-09` | Docker Swarm 加密 overlay 网络与内核 offload 组合导致严重丢包 |
| `cal-no-10` | Portainer Edge Agent 在证书变更后无法连接 |
| `cal-no-11` | PostgreSQL 逻辑复制槽在订阅端断连后保留 WAL 并撑满磁盘 |
| `cal-no-12` | MariaDB Galera 网络分区后脑裂，如何恢复 quorum |
| `cal-no-13` | MinIO 扩容后的 rebalance 不释放锁 |
| `cal-no-14` | S3 预签名 URL 因反向代理与 Host 头失效 |
| `cal-no-15` | Nextcloud S3 分片上传在时钟偏移后签名不一致 |
| `cal-no-16` | PostgreSQL `pg_upgrade` 后出现 ICU collation 版本不匹配警告 |
| `cal-no-17` | Jellyfin 容器内 VAAPI 的 `renderD128` 因 render 组权限不可访问 |
| `cal-no-18` | Jellyfin WebSocket 消息在反向代理重连时丢失 |
| `cal-no-19` | Immich 后台任务的 S3 缩略图去重哈希发生碰撞 |
| `cal-no-20` | Ollama 在 ROCm gfx1030 上模型加载报非法内存访问 |
| `cal-no-21` | Ollama 的 Qwen embedding 模型 tokenizer 重复添加 BOS |
| `cal-no-22` | Dify 的 Python worker 在 Redis 队列积压时超过内存限制 |
| `cal-no-23` | Dify 的 pgvector 索引膨胀导致检索超时 |
| `cal-no-24` | Outline 在 Redis failover 后出现 WebSocket 文档同步冲突 |
| `cal-no-25` | Home Assistant 的 IPv6 前缀委派过期后出现 MQTT 重连风暴 |

## 留出集 25 条

这 25 条暂时只列题面，不参与调参。规则冻结后再检查它们，避免对留出集过拟合。

| 编号 | 中文题面 |
|---|---|
| `holdout-no-01` | Compose Swarm 栈中 secrets 文件权限模式被忽略 |
| `holdout-no-02` | Compose 构建时 containerd overlayfs lowerdir 路径过长 |
| `holdout-no-03` | Compose 网络别名与外部 DNS search domain 冲突 |
| `holdout-no-04` | Traefik HTTP/3 在网卡 offload 改变后出现 QUIC 接收缓冲区错误 |
| `holdout-no-05` | Traefik forward auth 跨站预检被 Cookie SameSite 拒绝 |
| `holdout-no-06` | Kubernetes NodeLocal DNS 在节点重启后保留陈旧 TCP 连接 |
| `holdout-no-07` | Kubernetes PodSecurity baseline 拒绝 hostPort |
| `holdout-no-08` | Kubernetes CSI attach/detach 因已删除节点留下的卷 in-use 状态卡住 |
| `holdout-no-09` | Portainer Kubernetes 代理 WebSocket 被命名空间 RBAC 拒绝 |
| `holdout-no-10` | Portainer GitSSH 凭据轮换后仍受陈旧 known_hosts 影响 |
| `holdout-no-11` | Gogs 仓库迁移因 Git LFS batch API 超时而挂起 |
| `holdout-no-12` | Gogs webhook 的 HMAC 时间戳重放被接收端拒绝 |
| `holdout-no-13` | PostgreSQL autovacuum truncate 锁被空闲事务阻塞 |
| `holdout-no-14` | MySQL GTID purged 后副本无法在 binlog 轮换后重连 |
| `holdout-no-15` | MinIO 分布式锁在 etcd 网络延迟下超时 |
| `holdout-no-16` | MinIO 对启用对象锁的 bucket 拒绝 `ExpiredObjectAllVersions` 生命周期规则 |
| `holdout-no-17` | Nextcloud OIDC backchannel logout 因签名校验时钟偏差失败 |
| `holdout-no-18` | Nextcloud AppAPI 的 Docker 代理只解析 IPv6，导致应用不可达 |
| `holdout-no-19` | Jellyfin Intel QSV 硬解在 libva 驱动主版本变化后失败 |
| `holdout-no-20` | Jellyfin 媒体库扫描与元数据刷新重叠导致计划任务死锁 |
| `holdout-no-21` | Immich 移动端备份在反向代理返回 413 后无限重试 |
| `holdout-no-22` | Immich 人脸识别模型回滚后 embedding 维度不一致 |
| `holdout-no-23` | Dify sandbox 的 seccomp 阻止 Python worker 使用 `clone3` |
| `holdout-no-24` | Outline 文档导入在 S3 区域迁移后剥离内容引用 |
| `holdout-no-25` | Home Assistant 内核升级后 Zigbee 协调器 USB 路径改变 |

## 核查结论

- 50 条均标为 `source: "ai_web_verified"`，没有标成 `human`；
- 每条 `evidence` 都包含至少一个公开证据 URL 和当前 `kb.db` 的无完整答案说明；
- 对原稿中不成立或不够准确的机制已改写，主要是 `start_period`、Gateway mirror、
  Plex/Jellyfin 归属、Celery/Redis Streams、PodSecurity/unsafe sysctl 与 MinIO/etcd；
- 外部案例真实不等于本地库有答案。本轮标签只描述当前装机 `kb.db` 的覆盖情况。
