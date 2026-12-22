# 设置（v0.43.0）：客户端设置页 / API / CLI 的三个入口，同一份 spec

> 状态：**内容核对到 v0.56.85**（首次落地 v0.43.0）｜文档地图：[README.md](../README.md)
> **一句话：客户端设置页 / API / CLI 三个入口共用同一份 spec —— 能改哪些、三条纪律、边界在哪。**
>
> **维护（改动时看这段）**：
> - **单一事实来源 = `src/internal/settings/catalog.json`**（白名单 spec）；CLI 侧在 `src/internal/cli/tree.go` 的 `config` 节点，行级写入在 `src/internal/config/edit.go`；
> - ⚠ **数是两套，别混**：spec 里是 **5 组 / 35 项**；产品里另有 **2 个 Go-only 组**（`src/internal/settings/overlay.go` 的 `history`「历史会话」+ `client`「客户端窗口」）⇒ **7 组 / 37 项**；
> - 存储位置事实（`config.DataHome` 三级、搬家、清理）在 `src/internal/config/home.go` + `src/internal/storage/storage.go`；
> - §4 的「28 项 / 5 组」是 v0.43.0 的现场记录（整段已归档，只留判据）：[archive/settings-legacy.md](../archive/settings-legacy.md)。

## 1. 三个入口，一份 spec

| 入口 | 用法 |
|---|---|
| 客户端 | 左侧 **设置**（或深链 `?token=…#settings`）：七组、每项可改、保存前自动备份 |
| HTTP | `GET /api/v1/settings`（读）· `PATCH /api/v1/settings`（写，body `{"items":[{"path":…,"value":…}]}`） |
| CLI | `deployfix config list [--json]` · `config get <path>` · `config set <path>=<value> [又一项]` |

三者共用 `src/internal/settings/catalog.json` 里的**白名单 spec**（加上 Go-only 的
`src/internal/settings/overlay.go`）——所以"界面能改什么"与"命令行能改什么"永远一致，
不会出现一套口径两套实现。

> **可交互配图（架构图工作台）**：[图：设置系统三个入口与写入链（架构图）](../.archify/architecture-settings-sources-20261014-153000/settings-sources.html)
> —— 把"三个入口 → 一份白名单 → 校验 → 行级写入"这条链画成 standalone HTML，含暗色主题与存储位置分支。

## 2. 能改哪些（spec 里 35 项、5 组；产品里多两个 Go-only 组 ⇒ 7 组 37 项）

| 组 | 内容 |
|---|---|
| 模型（LLM） | provider 列表编辑器（name / model / base_url / 优先级 / 密钥，可增删）+ 单次请求超时 |
| 部署方式与工程 | **部署方式（auto / container / local）**、工程工作区目录、镜像加速开关与加速源、二进制下载加速前缀、compose 稳定观察窗口 |
| 部署前自检 | 启用自检、有阻断项就不部署、自动修复总开关、自动拉镜像、端口冲突自动改写、自动拉起 Docker Desktop、等待就绪上限、单张镜像拉取预算 |
| 运行与审批 | 三级审批档位、审批超时、单会话最大轮数（v0.47.0 起不是硬墙，可同会话续期：另有 token 预算、预算提醒阈值、预算询问阈值、收口段预留、每次续期追加轮数、最多续期次数）、单条命令超时、日志回看行数、允许提权、自动安装工具链 |
| 客户端更新 | 更新检查开关、清单地址、检查间隔、渠道标记 |
| **历史会话**（Go-only，`history.detail_days`） | 会话结束后**完整对话**还留多久才变成「摘要 + ▶ 回放轨迹」的压缩态：3 / 7 / 14 / 30 天，默认 **7**（v0.56.184；`GET /api/sessions` 每行现算 `detail` / `detail_days` / `detail_until`） |
| **客户端窗口**（Go-only，`client.close_action`） | 关窗时收进托盘 / 彻底退出（v0.56.65；定义在 `src/internal/settings/overlay.go`，参考实现里没有这一组） |

**生效范围**逐项标注（界面直接显示）：`新会话生效`（引擎每次请求重读配置，绝大多数项）/
`需重启引擎/客户端`。没有含糊的"可能需要重启"。

### 2.1 存储位置（v0.56.43，独立卡片）

**用户问的**：「部署过程中的很多输出都输出到了 C 盘，看一下都是哪些文件输出到了 C 盘，
当前是否支持用户更改输出位置」。答案落在设置页的「存储位置」卡片（数据来自 `GET /api/v1/storage`）：

| 位置 | 谁写的 | 正常部署会不会写 |
|---|---|---|
| `~/.deployfix`（**引擎数据目录，可改**） | 会话日志与库、克隆的项目、知识库、凭据引用 | ✅ 长期增长的主要就是它 |
| `%LOCALAPPDATA%\DeployFix`（安装根） | 客户端本体（app + engine.zip） | ✅ 安装/更新 |
| `%TEMP%\_MEI*`（临时残留，**可清**） | **历史**安装器（PyInstaller onefile）的解包目录；进程被强杀会留下 | ❌ 与部署无关（现行安装器已是 Go 单文件，不再产生新的，但清理仍会收拾旧的） |
| `%TEMP%\deployfix-update-*`（更新 staging） | 更新通道下载解包（成功自清，失败残留） | ✅ 偶尔 |
| 被部署项目的目录 | 构建产物 | ✅ 在你指定的盘 |

> 这张表的单一来源是 `src/internal/storage/storage.go:6-10`（`Footprint()` 逐项现算大小）。

- **改数据目录**：`config.DataHome()`（`src/internal/config/home.go:80`）=
  `DEPLOYFIX_HOME`（环境变量）> `~/.deployfix/home.txt`
  （一行路径的**指针文件**）> `~/.deployfix`。用指针而不是配置项，是因为 `config.toml` 本身就在
  数据目录里（先有鸡还是先有蛋）；`config.BootstrapHome()`（`home.go:101`）在**启动最早期**
  把它落到启动器的常量与子进程环境。
- **搬家**：`POST /api/v1/storage/data-dir {path, migrate:true}` = 复制 → 校验 → 改指针 →（成功后）删旧；
  **任何一步失败都不动原数据**，目标必须为空目录或不存在。搬完**需要重启客户端/引擎**才生效。
- **清理**：`POST /api/v1/storage/cleanup` 只删 `_MEI*` / `deployfix-*` 残留（有进程在用的跳过），
  返回释放字节数，**绝不碰**第三方目录；支持 `dry_run` 预演。
- **卡片上的三个开关必须带 token 调**（v0.56.46 修的真 bug）：界面里「打开目录」走
  `v1("/open-folder")`、「搬到别的盘…」/「只改位置（不搬）」走 `v1("/pick-folder")` ——
  `/api/v1/*` 除 health 外都要 `X-DeployFix-Token`。现在有一条**整文件扫描**的
  守卫（`tests/test_ui_views.py::test_no_bare_fetch_on_v1_api_anywhere`）挡住新写的裸 `fetch`
  （v0.56.43 那三处裸 `fetch` → 必然 401 → 「存储位置下面的按钮全部无效」的经过见归档）。

> 路由落点：`src/internal/httpapi/httpapi.go:335`（`GET /api/v1/storage`）、
> `:489`（`POST /api/v1/storage/data-dir`）、`:338`（`POST /api/v1/storage/cleanup`）、
> `:495`（`POST /api/v1/open-folder`）。

## 3. 三条纪律（写进代码与测试）

1. **不毁用户的文件**：`config.toml` 是可能被手改过、带注释的文档 —— 写入一律**行级替换**
   （`src/internal/config/edit.go` 的 `WriteConfigValues` / `SetConfigValue` / `SetLLMAPIKey`），
   只改那一行的值，**保留注释与格式**；键不存在就插到段内，段不存在才新建段；
   写前备份为 `config.toml.bak`（**只留最早那份**原始配置，后续改动不覆盖它）；
   值没变就**不写文件**（幂等，`git diff` 友好：改动为空时直接返回，连备份都不做）。
   > 为什么不用"解析→序列化"：Go 标准库**没有** TOML 读写，第三方库又都是有损重排 ——
   > 结构化重写会把注释、顺序、空行全抹掉（用户手写的说明就没了）。
2. **密钥纪律**：所有响应（含错误信息）**永不回显完整 key**，只回掩码与"是否已配置"；
   提交空值表示**不改** —— 绝不用空值覆盖已配好的 key（这条在真机上验过：改模型名后 key 还在）。
3. **白名单 + 人话校验**：未知路径 / 类型不符 / 超范围 / 供应商缺 name 或 model 一律
   400 并说清原因；**校验失败不落盘**。

## 4. 真机验收

那一次（v0.43.0，Windows + 真 LLM 配置，写的是临时 HOME 里的副本）的现场记录整段归档：
[archive/settings-legacy.md](../archive/settings-legacy.md)。**留一条判据**：写配置要能证明
"改了真的生效 + 注释还在 + 备份生成了 + key 没被空值覆盖"，坏输入一律 400 + 人话，
**校验失败不落盘**。回归位置：`tests/test_settings.py`（写配置内核 / spec / 校验 / 供应商与密钥）+
`tests/test_web_settings_api.py`（鉴权 / GET / PATCH / 密钥不回显 / 失败不落盘 / meta 入口 /
前端接线 / CLI list·get·set）—— ⚠ 这两份 `tests/**` 现在测的是**已归档的参考实现**
（要跑先 `bash python-reference/extract-in-repo.sh`）；**跑起来的那套**的判据是 Go 侧的
`src/internal/settings`（catalog + overlay 守卫）、`src/internal/config` 的写入内核测试与
`src/internal/httpapi` 的路由接线测试。

## 5. 边界

- 引擎监听端口不在设置页里：它是**引擎启动参数**（客户端壳传入），改它要重启进程 ——
  与其做一个"改了不生效"的开关，不如不做；
- `[embedding]` / `[kb]` / `[rerank]`（向量检索、GitHub 摄取）暂未进设置页：属于开发/离线
  能力，需要额外依赖与下载，放进来会让"基础设置"变复杂（要开单独一轮做）；
- 设置写的是**本机**配置；远程目标各自有配置，不在这里改。

## 6. 相关文件

- `src/internal/settings/catalog.json`：白名单 spec（5 组 35 项；**从参考实现导出后冻结**，sha256 在金标里）
- `src/internal/settings/overlay.go`：Go-only 组 `history`（`history.detail_days`）与 `client`（`client.close_action`）+ 目录装配 / 校验
- `src/internal/config/edit.go`：`WriteConfigValues` / `SetConfigValue` / `SetLLMAPIKey`（行级写入内核）
- `src/internal/httpapi/httpapi.go`：`/api/v1/settings` GET/PATCH（`:353` / `:356`）
- `src/internal/cli/tree.go`（`config` 节点在 `:4569`）+ `src/internal/cli/run_config.go`：`config list|get|set`
- `src/internal/webstatic/static/index.html`：设置视图（`.set-group/.set-row/.set-prov`）+ 深链 `applyHashView`
- `src/internal/storage/storage.go`：存储位置清单 / 搬家 / 清理（v0.56.43 新增，配套 `config.DataHome`/`BootstrapHome`）
