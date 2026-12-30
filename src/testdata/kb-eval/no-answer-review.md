# 5 条无答案问题人工复核记录

状态：**已由数据提供者确认，5 条均无答案。**

你不需要搜索整个互联网，只需要判断：**下面列出的当前召回结果中，有没有一篇文档真正回答了左侧问题？**

- 都没有：勾“确认无答案”。
- 有一篇能回答：写下对应 URL，我们不能把它算作无答案。

## 1. Argo CD Redis TLS 证书续期

问题：Argo CD 的 Redis TLS 证书续期失败并报 `x509 unknown authority`，应该怎么处理？

当前召回：

- [ ] [Portainer #13261：Helm 安装时 Kubernetes 证书 SAN 不包含 localhost](https://github.com/portainer/portainer/issues/13261)

判定：

- [x] 确认无答案
- [ ] 有一篇能够回答，URL：________________

## 2. Jenkins Agent PVC 权限

问题：Jenkins 的 Kubernetes Agent Pod 无法挂载 PVC 并报权限拒绝，应该怎么处理？

当前召回：

- [ ] [Docker Compose #10553：Linux 本地开发中的 bind volume](https://github.com/docker/compose/issues/10553)
- [ ] [Traefik #14222：EndpointSlice 的 ready 条件问题](https://github.com/traefik/traefik/issues/14222)
- [ ] [Portainer #13150：Kubernetes 环境显示 cluster not reachable](https://github.com/portainer/portainer/issues/13150)
- [ ] [Dify #48683：sandbox 启动时无法绑定 proxy.sock](https://github.com/langgenius/dify/issues/48683)

判定：

- [x] 确认无答案
- [ ] 有一篇能够回答，URL：________________

## 3. MySQL 8 公钥获取错误

问题：MySQL 8 启动时出现 `caching_sha2_password` 公钥获取错误，应该怎么处理？

当前召回：

- [ ] 本地案例 `c41a084ee34`：Yudao 本地部署，不是 MySQL 认证问题
- [ ] [Gogs #6617：ed25519-sk SSH key 添加失败](https://github.com/gogs/gogs/issues/6617)
- [ ] [Gogs #6595：查询 SSH 公钥内容失败](https://github.com/gogs/gogs/issues/6595)

判定：

- [x] 确认无答案
- [ ] 有一篇能够回答，URL：________________

## 4. Spring Boot Actuator + Redis 集群

问题：Spring Boot Actuator 健康检查因 Redis 集群失去法定人数而返回 `DOWN`，应该怎么处理？

当前召回：

- [ ] 本地案例 `c1739ad9bca`：Spring Boot 项目的 `docker ps` 参数错误
- [ ] [Portainer #13150：Kubernetes 环境显示 cluster not reachable](https://github.com/portainer/portainer/issues/13150)
- [ ] 本地案例 `cfc808b32c7`：Node 项目本地部署
- [ ] [Portainer #1867：Agent 集群 fan-out 数据竞争](https://github.com/portainer/portainer/issues/1867)

判定：

- [x] 确认无答案
- [ ] 有一篇能够回答，URL：________________

## 5. Fedora SELinux bind mount

问题：Fedora 上 Docker Compose bind mount 因 SELinux `z` 参数被拒绝，应该怎么处理？

当前召回：

- [ ] [Docker Compose #10553：Linux 本地开发中的 bind volume](https://github.com/docker/compose/issues/10553)
- [ ] 本地案例 `cd2405682b6`：Flink Session 集群部署
- [ ] 本地案例 `cc2075060b4`：Flink Session 集群部署

判定：

- [x] 确认无答案
- [ ] 有一篇能够回答，URL：________________

## 已确认结果

数据提供者已逐组确认，当前召回结果均不能回答对应问题：

```text
1无 2无 3无 4无 5无
```

正式标签已写入 `human-labeled.jsonl`，来源为 `source: "human"`。
