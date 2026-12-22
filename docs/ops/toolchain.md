# 工具链环境对齐（宿主工具链：Maven / Gradle / …）

> 状态：**内容核对到 v0.56.169**（首次落地 未标注）｜文档地图：[README.md](../README.md)
> **一句话：缺 `mvn` 不该让用户自己 `sudo apt install` —— 宿主工具链按四级策略自动对齐（T4 才中止）。**
>
> **维护（改动时看这段）**：
> - **单一事实来源 = `src/internal/services/toolchains.toml`**（`go:embed` 进 `internal/services`，由 `internal/toolchain/specs.go` 读）；
> - 四级判定顺序 `internal/toolchain/resolve.go::Resolve`；wrapper 名单分两平台：POSIX `resolve.go` 的 `WrapperFiles`、Windows `shim.go` 的 `WrapperFilesWindows`（**只对 maven/gradle**）；
> - ⚠ 对齐级别**只有四级**（T4 是"中止"），别写成"五级"；
> - ⚠ "清华 → 阿里 → 官方"只对 `[maven]` 成立（Gradle / Node / Go 各是别的镜像，见 §5）；
> - 要看**现在**的事实：跑 `deployfix tools list` 或直接读那份 toml（旧 v0.12.0 快照已归档：[archive/toolchain-legacy.md](../archive/toolchain-legacy.md)）。

> **可交互配图（架构图工作台）**：[图：宿主工具链四级对齐（工作流图）](../.archify/workflow-toolchain-ladder-20261014-153000/toolchain-ladder.html)
> —— wrapper → 本机 → 用户级安装 → 容器兜底 的判定链画成 standalone HTML，含 shim 注入与"不碰系统"边界。

## 1. 为什么需要它

`local` 形态（源码直接在宿主机跑）依赖宿主工具链。此前只有两条路：

1. 本机已装 —— 但常常**版本不符**：Ubuntu 仓库的 Maven 是 3.6.3，而多数 Spring Boot 项目要求 3.8+/3.9+；
2. 让用户自己装 —— `sudo` 被策略禁止，等于**死路**。

结果：`deployfix up` 在第一步构建就炸，然后转排障、最后告诉你"请手动装 Maven"。
这与"部署托底"的承诺直接矛盾，所以把工具链对齐收进项目能力。

## 2. 四级策略

（v0.56.85 复核：下面这张表里有 **T0–T4 五行**，但**对齐级别是四级**（T0–T3）；T4 是"以上都不行"
之后的**中止**动作，不是第五级对齐手段。表头留着 T4 是为了保留"都不行时怎么办"这一行；
末列 "Go 落点" 是 2026-10-08 补的，行号都现场核过。）

| 级别 | 触发条件 | 做什么 | 用户感知 | Go 落点 |
|---|---|---|---|---|
| **T0 项目自带 wrapper** | 项目根有 `mvnw` / `gradlew`（Windows 上是 `mvnw.cmd` / `gradlew.bat`；**只对 maven / gradle 有**） | 用 `./mvnw` 构建（版本由项目决定，最准） | 零安装，构建命令里显示 `./mvnw …` | `resolve.go:177-184`；名单 `resolve.go:18 WrapperFiles` / `shim.go:21 WrapperFilesWindows` |
| **T1 本机** | PATH 上有且版本 ≥ `min_version` | 直接用 | 无感 | `resolve.go:186-198` + `version.go::HostTool` / `VersionOK` |
| **T2 用户级自动安装** | 允许自动安装（默认开）且运行时（java）就绪 | 下载官方归档 → **sha512 校验** → 解包到 `~/.deployfix/tools/maven-3.9.9`；装好后由 `toolchain_env` 只把它的 `bin` 注入 DeployFix 派发命令的 `PATH`（**shim 是 T3 的事**） | 自检里出现「已自动安装」；**不动 `/usr`、不改 `~/.bashrc`** | `resolve.go:236-243` 标 `install`（`Kind="install"`，`OK()` 为假）；`install.go::Install` / `env.go::ToolchainEnv` |
| **T3 容器兜底** | 不允许安装 / 运行时缺 / 安装失败（且本机有 `docker` + 该工具有 `container_image`） | 写 shim：`mvn …` 自动变成 `docker run --rm -i -u "$(id -u):$(id -g)" -e HOME=/tmp -e MAVEN_CONFIG=/tmp/.m2 -v "$PWD":/workspace [-v "$HOME/.m2":/tmp/.m2] -w /workspace maven:3.9-eclipse-temurin-21 mvn …`（`~/.m2` 存在才挂） | 自检里出现「已准备容器构建 shim」 | `resolve.go:245-256` 只给**结论** `container`；真写 shim = `shim.go::PrepareContainerShim` → `WriteShim`，由 `selfcheck/toolchain.go:105-118` 触发 |
| **T4 中止 + 手动步骤** | 以上都不行（无 docker、无外网、无离线包） | 明确列出需要你执行的命令 | 「需要你手动完成」分区 | `resolve.go:258-260`（`Kind="none"` + `Detail` 文案）；自检侧 `selfcheck/toolchain.go:124-128`（`Manual: true`） |

**优先级为什么这样排**：wrapper 是项目作者指定的版本（最不可能出错）；本机安装最省事；
用户级安装比容器快（无镜像拉取、无挂载开销、`~/.m2` 缓存直用）；容器兜底解决
"本机 JDK 版本不对/什么都没有"的极端情况。

> v0.56.85 复核的判定顺序（`internal/toolchain/resolve.go::Resolve`，与参考实现逐条对齐）：
> ① 项目 wrapper（`resolve.go:177-184`）→ ② 本机 PATH 且版本达标（`:186-198`）→
> ③ 已装好的用户级目录（`:200-209`）→ ④ `auto_install` 开 **且** 运行时齐 → 标 `install` 交给调用方去装
> （`:236-243`）→ ⑤ 有 docker 且有 `container_image` → 标 `container`（`:245-256`）→
> ⑥ 否则 `none` + 明确文案（`:258-260`）。注意 `Resolve` 返回的 `container` 只是**结论**；
> 真写 shim 发生在 `internal/selfcheck/toolchain.go:105-118`（`:113` 那一行调
> `PrepareContainerShim`）。

## 3. 用户怎么用

```bash
deployfix tools list                     # 看本机/用户级安装/shim/容器兜底各自状态
deployfix tools install maven            # 手动装（免 root，装到 ~/.deployfix/tools）
deployfix tools install maven --offline-dir /path/to/archives   # 内网/离线
deployfix tools install java --version 17   # 多版本工具（JDK / Node / Go / Python）指定版本
deployfix tools remove maven             # 删除用户级安装 + shim
deployfix gc --tools                     # 顺手清掉所有用户级工具链

deployfix selfcheck /path/to/project     # 部署前自检：缺什么当场装/兜底
deployfix doctor                         # 顺带打印工具链表格（有工具链时才打）
```

（v0.56.85 复核：命令全在 —— `tools list` / `tools install`（含 `--offline-dir`、`--version`）/
`tools remove` / `gc --tools` / `selfcheck` / `doctor` 都对着 CLI 命令树核过。
`--version` 是原文没有的一条 —— v0.56.37 起多版本工具有它，装到 `tools/java-17`、各版本共存，
定义在 `internal/cli/tree.go:2938-2957`，命令体在 `internal/cli/run_tools.go::commandToolsInstall`（:19）
与 `commandToolsRemove`（:81）；`gc --tools` 在 `internal/cli/tree.go:1205`；
`doctor` 那张工具链表是**非空才打印**，见 `internal/doctor/command.go:16`、`:68`。）

配置（`~/.deployfix/config.toml`）：

```toml
[toolchain]
auto_install = true               # 缺 mvn/gradle 时自动装（默认开）
dir = "~/.deployfix/tools"        # 安装目录（可删可迁）
verify = true                     # 下载后校验 sha512
offline_dir = ""                  # 内网：把官方归档放这里，优先本地取
```

## 4. 实测（本机真实环境）

> 旧内容（v0.12.0 那次本机实测的输出快照）已归档：[archive/toolchain-legacy.md](../archive/toolchain-legacy.md)。
> 要看**现在**的四级策略与注册表事实：`deployfix tools list` 自己跑一遍，或读
> `internal/services/toolchains.toml`（单一事实来源）。

## 5. 安全与边界

- **校验**：归档下载后校验 sha512（模板未写死则取同源 `.sha512` 侧车；取不到会**明确提示跳过**
  —— `internal/toolchain/install.go:231-251`）；
- **不碰系统**：只写 `~/.deployfix/tools/`，不 `sudo`、不写 `/usr`、不改 shell 启动文件
  （PATH 只在 DeployFix 派发的子进程环境里注入，`internal/toolchain/env.go:10-13`）；
- **可回滚**：`deployfix tools remove <key>` / `gc --tools` 一键删除；
- **来源固定**：下载地址写在本仓库的 `internal/services/toolchains.toml`（`go:embed` 进引擎，
  `internal/services/services.go:26-27`；它与归档的 Python 参考实现
  `python-reference/src/deployfix/services/toolchains.toml` 目前**逐字节相同**
  —— 2026-10-08 实测两份 sha256 都是 `E9F3A5A9D6AFFEB7E72B31E8095D69F75BA76A824F991748BCE5402745E52B21`，
  后者按 `D52` 冻结成保留备份），与 `versions.toml` 同风格；每个工具**自己**带一份 `urls`，
  顺序即尝试顺序 —— **不是统一的"清华 → 阿里 → 官方"**：
  `[maven]` 清华 → 阿里 → Apache 官方；`[gradle]` 腾讯云 → Gradle 官方；
  `[node]` / `[go]` nodejs.org / go.dev → 阿里云；
  `[java]` 是 Adoptium 官方 API 直链（**不支持 `mirror.binary_prefix` 前缀加速**，
  `internal/services/toolchains.toml:66`）；
- **离线/内网**：`[toolchain].offline_dir` 放官方归档即离线安装（先按官方归档名找、再按
  `*<key>*<ver>*` 通配找，`internal/toolchain/install.go:169-183`）；无归档无网络时回落到 T4 并列出命令；
  **注意**：T3 容器兜底用的是 Docker Hub 上的官方镜像名（如 `maven:3.9-eclipse-temurin-21`），
  它的拉取**不受** `config.toml` 里的镜像加速源（`mirror.container_registries`）影响；
- **两条闸门**（生产装配默认关着，"真出网/真起子进程"这两件事不默认做）：
  `DEPLOYFIX_TOOLCHAIN_ALLOW_INSTALL=1` 才真下载 / 真解包 / 真写盘
  （常量 `internal/toolchain/install.go:37`，`Install` 进门第一步就查它，`:142-144`），
  `DEPLOYFIX_TOOLCHAIN_ALLOW_PROBE=1` 才真跑 `<tool> -v` 探版本
  （常量 `internal/toolchain/system.go:46-47`；包注释里两个名字并列在
  `internal/toolchain/toolchain.go:28-29`）。
  产品入口（双击 / 装出来的客户端）会替人补上这些缺省值 —— 见
  `cmd/deployfix-client/main.go::productGateNames`（:224 起，工具链那两项在 `:255-256`，
  由 `productGateDefaults`（:198）真正写进环境）；
- **不做的事**：不代填密钥、不装系统服务、不装需要 root 的包（apt/dnf）。

## 6. 新增一个工具链

在 `internal/services/toolchains.toml` 加一段即可（`urls` + `container_image` 是必填 ——
没有 `urls` 时安装会点名这份表报错，见 `internal/toolchain/install.go:166-168`；
`container_image` 留空则该工具**没有** T3 兜底）：

```toml
[go]
title = "Go"
version = "1.23"
min_version = "1.21"
requires = []                     # 无运行时依赖
archive = "zip"                   # windows 是 .zip、linux 是 .tar.gz（按版本表覆盖）
strip_components = 1              # 归档顶层是 go/ → 去掉一层，于是 go/bin/go
bin = "bin"
executable = "go"
version_re = "go(\\S+)"
probe = ["go", "version"]
sha512 = ""                       # 留空 → 尝试 <url>.sha512 侧车
urls = []                         # 单版本地址；多版本用 [go.versions."1.23"] 各写一段
container_image = "golang:1.23-alpine"
container_tool = "go"
```

再补两处：

1. `internal/toolchain/resolve.go:27-37` 的 `NeedMap`（`map[string]Need`；`Need` = 
   `{Requires, Tools}`，`local` 子类 → 该子类要查的运行时与工具链），
   如 `"go": {Requires: []string{"go"}, Tools: []string{}}`。
   **历史口径订正**：原文写的 `deployfix/toolchain.py::NEED_MAP` 是 Python 那份，
   现存的唯一副本在归档里（`python-reference/src/deployfix/toolchain.py`，
   解包见 `python-reference/README.md`）—— `src/**` 里**已经没有** `deployfix/` 包，
   现行落点只有 `src/internal/toolchain/`；
2. 版本探针的解析用例（Go 侧 = `internal/toolchain/version.go` 的 `ParseVersion` / `VersionOK` /
   `ProbeVersion` 与它们的 `*_test.go`；被测的 `pkg` 还要进 `src/testdata/golden/toolchain` 那一域，
   加新功能只写 Go，不新建金标域，见 [golden-snapshots.md](../dev/golden-snapshots.md)）。
   Python 侧那份 `tests/test_toolchain.py` 仍在，但按 `D52` 只是**参考套件**、不是发行链判据。

`env_plan` / `selfcheck` / `tools` 命令会自动带上它（都在 `internal/toolchain` 的同一份表上跑）。

> v0.56.85 复核：上面这段 TOML 是照着 `internal/services/toolchains.toml` 里**真实的
> `[go]` 段**（`:151-181`，`urls` 为空、多版本地址在 `[go.versions."1.22"]` / `[go.versions."1.23"]`）改的
> —— 原文那份是 v0.12.0 的示意（`version = "1.23.4"`、`archive = "tar.gz"`、`urls` 直接写单条地址、
> `container_image = "golang:1.23"`），与现在的表**不一致**。字段默认值见
> `internal/toolchain/specs.go:145-168`（`specFromTable`；`title` 缺省 = key、
> `archive` 缺省 = `tar.gz`、`bin` 缺省 = `bin`（**显式空串要留住**，v0.56.39 的 Python embeddable 靠它）、
> `executable` 缺省 = key、`version_re` 缺省 = `(\S+)`、`container_tool` 缺省 = key、
> `container_home` 缺省 = `/tmp`）。表里 `[java]` / `[node]` / `[go]` / `[python]` 四段是
> v0.56.35–v0.56.39 加的多版本工具（`version` 是默认大版本，各版本 URL 写在各
> `[<key>.versions."<ver>"]` 段里，`SupportedVersions` 按文件声明序输出）。

## 下载地址会烂：按产品自己的请求头体检（v0.56.169）

镜像轮转是常态：2026-10-28 实测 `[maven]` 登记的三个源全挂（清华 403 / 阿里云 `apache/` 404 / `dlcdn` 404）—— `dlcdn` 只放「当前版本」，spec 里钉的版本一过气就永久 404。

体检脚本（可重跑，在仓库根执行）：

- `python3 _scratch/probe_toolchain_urls.py` —— 全表，默认探首块
- `python3 _scratch/probe_toolchain_urls.py maven go` —— 只看这几个 spec
- `python3 _scratch/probe_toolchain_urls.py --full` —— 真下整包并按 `Content-Length` 核对（慢）

三条判据，少一条就会得出假结论：

1. **用产品自己的 UA**（`Go-http-client/1.1`）：华为云对别的 UA 回 206、对产品 UA 回 418，用 curl 默认 UA 探会得到「源活着」的假象。
2. **默认只探首块，所以结论只能说「至少能取到首块」**：`archive.apache.org` 首字节 1.3 秒就回来，整包 70 秒只下了 1MB —— 「首块快」不等于「能装完」。
3. **判据是一个 spec 至少一个源能下，不是每个源都活**：同一台机器两次实测结果就不一样（java 8/8 vs 0/8、gradle 2/2 vs 1/2）。

写 spec 的规矩：钉死版本的 `urls` 优先用**上游的永久坐标**（Maven 走 `org/apache/maven/apache-maven/<ver>/…`，即 `maven.aliyun.com/repository/public/…` 或 `repo1.maven.org/maven2/…`），不要写 `dlcdn` —— 它只放当前版本，版本一过就被清。
