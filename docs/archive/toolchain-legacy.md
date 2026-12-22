# 归档：`toolchain.md` 的"实测（本机真实环境）"一节（核对版本 v0.12.0）

> 归档时间：2026-09-29 ｜ 归档来源：`docs/toolchain.md` ｜ 现行文档：[`docs/toolchain.md`](../toolchain.md)
> 归档原因：这一节是**某台机器某一次运行**的快照（工具链注册表里的版本会随发布变，跑出来的表格与自检行也随之变），它既不构成判据、又容易被当成"现在的输出长这样"；判据在活文档的四级策略 + `internal/services/toolchains.toml`（**已逐条复核：`[maven]` 仍是 `version = "3.9.9"` / `min_version = "3.8"` / `container_image = "maven:3.9-eclipse-temurin-21"`，`[gradle]` 是 `8.10.2` / `gradle:8.10-jdk21`，与本节的表格一致**）。
> 说明：本文件只作历史留档，**不再随代码更新**；判据以现行文档与代码为准。
> 整理口径：以下正文**逐字**取自整理前的 `docs/toolchain.md` §4（只去了原来的 `## 4.` 编号）。

---

实测（本机真实环境）

本机 `mvn` 是 apt 装的 **3.6.3**（低于项目要求的 3.8）——这正是 T2 的典型触发场景：

```
$ deployfix tools list
┏━━━━━━━━┳━━━━━━━━━━━━━━┳━━━━━━━┳━━━━━━━━━━━━┳━━━━━━┳━━━━━━━━━━━━━━━━━━━━━━━━━━┓
┃ key    ┃ 工具         ┃ 本机  ┃ 用户级安装 ┃ shim ┃ 容器兜底                 ┃
┡━━━━━━━━╇━━━━━━━━━━━━━━╇━━━━━━━╇━━━━━━━━━━━━╇━━━━━━╇━━━━━━━━━━━━━━━━━━━━━━━━━━┩
│ maven  │ Apache Maven │ 3.6.3 │ —          │ —    │ maven:3.9-eclipse-temur… │
│ gradle │ Gradle       │ —     │ —          │ —    │ gradle:8.10-jdk21        │
└────────┴──────────────┴───────┴────────────┴──────┴──────────────────────────┘

$ deployfix selfcheck /tmp/maven-demo --no-fix
│ ⚠ 工具链 Apache Maven │ 警告 │ 将自动安装 maven 3.9.9 … │ deployfix tools install maven │

$ deployfix selfcheck /tmp/maven-demo          # 开自动修复
│ ✔ 工具链 Apache Maven │ 通过 │ 本机缺失，已自动安装 maven 3.9.9 → ~/.deployfix/tools/maven-3.9.9 │
```

装完后，Agent 执行的任何 `mvn …` 都会命中用户级版本（PATH 注入只在 DeployFix 派发的子进程里生效，
你自己的 shell 里 `mvn` 仍是 3.6.3）。

---

## 追加（2026-09-29 复核 v0.56.75）：这份归档自己的"已逐条复核"那半句也过时了

> 上面第 4 行说"判据在活文档的四级策略 + `internal/services/toolchains.toml`（**已逐条复核……**）"。
> 那句话里的**表内容**当时只点了 `[maven]` / `[gradle]` 两段 —— 复核 v0.56.75 时那张表已经有
> **六段**：`[maven]`（3.9.9 / `maven:3.9-eclipse-temurin-21`）、`[gradle]`（8.10.2 / `gradle:8.10-jdk21`）
> 之外还有 `[java]`（Temurin，多版本 8/11/17/21）、`[node]`（20，多版本 18/20/22）、
> `[go]`（1.23，多版本 1.22/1.23）、`[python]`（embeddable 3.12，多版本 3.11/3.12），
> 见 `internal/services/toolchains.toml:16-214`。
> **为什么写在这里**：下面这段实测快照本身没问题（`mvn 3.6.3` / T2 触发 / 装到
> `~/.deployfix/tools/maven-3.9.9` 都与代码一致），但它旁边那句"注册表已经核过了"的范围
> 会让读者以为表里只有 maven/gradle 两个工具。多版本工具（`--version`）那套是 v0.56.35–v0.56.39
> 才加进来的（`internal/services/toolchains.toml` 自己的版本注释：JDK v0.56.35、Node v0.56.38、
> Go / Python v0.56.39；`--version` 这个开关本身写的是 v0.56.37，见 `internal/cli/tree.go:2908`），
> **不在** v0.12.0 这次实测的范围内。
