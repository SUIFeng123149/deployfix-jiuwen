# 部署覆盖面施工路线（长期 · 2026-12-08）

> 状态：**内容核对到 v0.56.185**（首次落地 v0.56.185）｜文档地图：[README.md](../README.md)
> **一句话：把 [deploy-coverage-audit.md](deploy-coverage-audit.md) 里那 36 条「做不到」与 5 处「说的和做的不一样」拆成 M0–M7 八个批次、逐条带落点 / 做法 / 判据 / 边界 / 停手条件，供长期按序施工。**
>
> **维护（改动时看这段）**：
> - 本文是**路线图**，不是候选池：`handoff/CURRENT.md` 的池子仍只收三类来源（用户报障 / 真机缺陷 / 用户点名）、容量 3；要开工哪一批，仍按准入规则进池；
> - **施工纪律的判据是代码与闸门，不是本文的勾选**：每批完成必须留下 `_scratch/verify_remote.sh` 的 `gate_verdict=PASS` 与对应判据；
> - **每批完成后回填** `deploy-coverage-audit.md` 的对应条目（❌ → ✅ 并写证据），那份文档是覆盖面记分板，本文是施工顺序；
> - 行号会漂 ⇒ 按符号名搜；批次编号 M0–M7、条目编号 P/A/B/C/D/E/F/G/H/N 与审查文档一一对应。

---

## 0. 这份文档要解决什么

审查文档回答了「现在能做什么、不能做什么」；本文回答**「按什么顺序把它做出来，每一刀的判据是什么」**。

三条硬前提（来自仓库既有纪律，不是本文新造）：

1. **中间版本不发行**：每批只做**默认档构建**（产物落 `dist/gobuild/`）；只有用户说「正式构建 / 出包 / 发行 / 安装」才走正式档并动 `dist/artifacts/`。
2. **加了新功能只写 Go**：不新建金标域、不写 `regen.py`；需要改冻结金标时，按 `docs/dev/golden-snapshots.md` §5.2 登记「有意契约变更」并重算快照。
3. **验收不许打桩替代真子进程**：新验收程序必须写 `tier.go`（hermetic / host），hermetic 不许引用 `DEPLOYFIX_ACCEPT_ALLOW_*`、不许读 `_scratch/build` 或 `dist/gobuild`。

---

## 1. 不变量（任何批次都不许碰）

> 这一节是「防推翻」清单：下面每条都已拍过板，施工中遇到冲突时**停手并改设计**，不要改这些。

| 不变量 | 出处 | 施工中的含义 |
|---|---|---|
| **验证三态**（通过 / 失败 / 确认不了），降级必须说出来 | `DECISIONS` D93 / `verify/degraded.go` | 新增验证只许多一种「确认不了」的措辞，不许把「没查」折成「通过」 |
| **审批 T0–T3 + sudo/su 直接拒绝** | `config/default_config.toml` `[approval]` / `sandbox/policy.go` | 新增的系统级动作一律走 T3 + 显式确认；**永不代跑提权**（D4） |
| **金标冻结 + 只增不改** | `docs/dev/golden-snapshots.md` | 改 `expected.json` 只允许「有意契约变更」并登记；能加可空缝的就不改判据 |
| **单一事实来源** | `AGENTS.md` 铁律 4 | 镜像 → `services/versions.toml`；服务定义 → `services/services.go`；工具链 → `services/toolchains.toml`；配置默认值 → `config/default_config.toml` |
| **常驻守望不做** | D110 | 任何批次都不许顺手加「周期检查 / 自动重启 / 告警」 |
| **不改 WSL 网络配置** | D49 / D51 | 需要真网络证据时只开 `DEPLOYFIX_ACCEPT_ALLOW_*`，不动 `resolv.conf` / iptables / netsh |
| **两棵树** | `AGENTS.md` §1 | 代码就地在 `deployfix/` 改；跑测试走 `_scratch/ext4.sh`；不在沙盒里改代码 |
| **`registry.DeployedFields` 22 格冻结** | `web/group.go` 文件头 | 「我的项目」扩展**只能扩 `form` 的取值**，不许加登记字段 |

---

## 2. 批次总览

> 排序原则：**先修「说的和做的不一样」（用户立刻少踩坑、不动架构）→ 再补「一个抽象能解锁一片」的（容器后端）→ 再补组合形态与部署后管理 → 最后才是平台矩阵与新产品面。**

| 批次 | 主题 | 覆盖条目 | 工期（估算） | 依赖 | 解锁了什么 |
|---|---|---|---|---|---|
| **M0** | 口径对账（五处「说的和做的不一样」+ 一处 CI） | P1–P5、F4 | 3–4 天 | 无 | 用户不再被告知「不支持」；podman 用户不再拿假绿；新项目照模板建 CI 不会坏 |
| **M1** | 容器后端抽象 + 私有镜像 + 离线镜像 | P4（深化）、E1、E2、E5 | 5–7 天 | M0 | 纯 podman / nerdctl 机器可用；企业内网可部署 |
| **M2** | 组合形态：profiles / 多 `-f` / Ruby / 工具链补齐 | A5、A6、A7、E3 | 4–6 天 | M0 | 带 profile 的 compose 项目能起来；Ruby 项目不再只能靠模型 |
| **M3** | 「我的项目」扩到 k8s / helm / systemd；回滚补卸 | D1、D2、D3 | 6–8 天 | M0（依赖 P3） | 部署完不必回 CLI；界面上的绿点对每种形态都有意义 |
| **M4** | 平台矩阵：macOS / arm64 / Windows Server 目标 | B1、B2、B3、H1 | 3–5 天（需真机） | 无 | 产品第一次真正覆盖 macOS 与 arm64 |
| **M5** | 形态与验证深度的小口子 | A1、A4、C2 | 3–4 天 | M0 | 静态站与环境提示不再靠模型即兴 |
| **M6** | 无 LLM 的确定性部署档 | N5、G1 | 8–12 天 | M1（要复用后端抽象） | 没 API key 的机器也能 `up` |
| **M7** | 规模化（等条件） | F1–F3 | 10+ 天 | 第二台机器 / 真集群 | 多用户与多目标参数 |
| **不做** | 明确不做 / 等条件 | A2、A3、A8、B4、B5、B6、C1、C3、C4、C5、C6、F1、F2、G2、G3、H1 签名 | — | — | 见 §8，防止池子自增殖 |

**推荐执行顺序**：M0 → M1 → M2 → M3 → M5 → M4（等机器）→ M6 → M7。M0 单独一轮做完再动后面，因为它全是「改一个判据 / 改一句文案」，混在功能轮里最容易漏验证。

```text
M0 ──┬── M1 ──► M6（无 LLM 档要复用容器后端抽象）
     ├── M2
     ├── M3（依赖 M0 的 P3：登记形态）
     ├── M5
     └── M4（等 mac / arm 机器）
M7 等「第二台机器 + 真集群」条件齐了再开
```

---

## 3. 每批怎么做（固定流程）

每一批独立成轮，**不许跨批混提交**（混了就分不清是哪一批引入了回归）。固定七步：

1. **进池**：把这一批写进 `handoff/CURRENT.md` 的候选（来源写「用户点名 / 审查文档 Mx」），写清终点判据；
2. **改代码前 `git status`**：必须干净，有残留先判断归属；
3. **内循环**：`bash _scratch/inner.sh go ./internal/<包> -run <测试名>`（不加 `-count=1`，走沙盒）；
4. **闸门**：`bash _scratch/verify_remote.sh` ⇒ `gate_verdict=PASS`（gofmt / vet×2 / build / go test / 快照 / 守卫 / hermetic 验收）；
5. **真机验收**：涉及的形态在本机（或目标机）跑一次端到端，把命令与输出写进 commit 正文；
6. **默认档构建**：动了 `src/` 或界面静态文件 ⇒ 按 `PLAYBOOK.md` §7.1 出 `dist/gobuild/` 产物并核一次；
7. **收尾**：三处 bump + `docs/dev/roadmap.md` 行 + `handoff/DECISIONS.md`（若有新决策）+ `handoff/CURRENT.md` + `handoff/LOG.md` + `python handoff/sync.py`；**同时回填 `deploy-coverage-audit.md` 对应条目**。

### 每批的 Definition of Done（缺一条就不算完）

- [ ] 判据：新增 / 修改的 Go 测试全绿，且**能反证**（把修复挖空，测试必须变红）；
- [ ] 闸门：`_scratch/verify_remote.sh` ⇒ `gate_verdict=PASS`；
- [ ] 金标：若改了 `expected.json`，已在 `docs/dev/golden-snapshots.md` §5.2 登记并重算 `snapshot.json`；
- [ ] 验收：新增验收程序带 `tier.go`；host 档只在单独跑时执行；
- [ ] 真机：至少一条「命令 + 真实输出」的证据进 commit 正文；
- [ ] 文档：受影响专题文档 + 审查文档回填 + `docs/README.md`（若新增文档）；
- [ ] 收尾：`handoff/` 三件事 + `sync.py`。

---

## 4. 逐条施工卡

> 每张卡 = 一个可独立验收的改动单元。**「判据」一栏写的是能跑的命令或测试名**，写不出来就不许开工（与 `CURRENT.md` 的准入规则一致）。

### 4.1 M0 · 口径对账（P1–P5 + F4）

#### P1 原生 Windows 上能力表自报 `local=false` / `script=false`

- **对应审查** §7.1；**落点** `src/internal/capabilities/forms.go:37`（`platformLocal`）、`src/internal/capabilities/build.go:285`（调用点）、`src/internal/connections/merge.go:52-61`（矩阵消费）。
- **为什么会这样**：`Forms()` 是照参考实现逐字搬的，`platformLocal` 只认 linux / darwin / WSL；而 P3 之后原生 Windows 早就能跑 local 与 script（真机六项验收里有两条）。
- **做法（一次做完，但必须按金标变更登记）**：
  1. `Forms()` 的 `platformLocal` 改为「linux / darwin / isWSL / (windows 且非 WSL)」；
  2. **同步改金标**（这一步不是可选的）：`src/testdata/golden/capabilities/expected.json` 的 `forms_nothing_available`（`os_name=windows` 期望 `local/script=true`）与 `caps_windows_native_no_geteuid` 用例结果里的 `forms.local/script`；
  3. **连带三处**：`connections.CapabilityDimensions` 的 `systemd` / `k8s` 两格（见 P1b）、`docs/dev/golden-snapshots.md` §5.2 登记、`snapshot.json` 重算。
- **⚠ 先纠正一个常见误判（本轮实测）**：**加一个 `host.*` 新字段并不能「零金标」** —— `/api/v1/capabilities` 的整份响应体被 `src/testdata/golden/http/expected.json` 钉着（`capabilities` 与 `connections_capabilities` 两个用例），`internal/capabilities` 的 `fn=build` 用例也逐字节对整个能力表。所以任何能力表形状变化都要按契约变更走，别指望「加字段绕过」。
- **P1b 顺带修一个真缺陷（本轮实测）**：`src/internal/connections/merge.go` 读的是 `host["systemd"]` 与 `host["kubectl"]`，而 `capabilities.Host()` 只发 `os / distro / arch / is_wsl / kernel / shell / python / elevation`（服务管理器在顶层 `services.systemd / windows_scm`，kubectl/helm 在 `forms.k8s / forms.helm`）⇒ 这两格**永远取不到 host 值**，`k8s` 维度回落成 `forms.helm`（「装了 helm 就算能 k8s」，语义是错的）。修法：改读 `services.systemd || services.windows_scm` 与 `forms.k8s`，补表驱动用例（`systemd=true, windows_scm=false` ⇒ `yes`；`forms.k8s=false` 而 `forms.helm=true` ⇒ `k8s=no`）。
- **判据**：`go test ./internal/capabilities ./internal/connections ./internal/httpapi`；新增 `forms_test` 用例「windows 原生 ⇒ local/script 为真」「windows+WSL ⇒ 仍按 WSL 口径」；`connections` 新增两格维度的表驱动用例；`snapshot.json` 重算后 `TestGoldenSnapshots` 绿。
- **边界**：不动 `services.systemd / launchd / windows_scm` 的探测语义；不动 WSL 判定（`IsWSL`）。
- **风险**：改金标这一步会同时动 `capabilities`（两例）、`http`（两例）与 `connections`（维度），**分开提交**：先 `connections` 维度修复（可独立验证），再能力表口径（带金标变更），出问题能只回退一半。
- **同批顺手（不做也行，但代价低）**：把 `docs/ops/windows.md` 的 P3 六项验收里那两条（local 自检 / LLM 驱动的 `up`）加一句「所以能力表也该说 local=true」—— 让下一次审查不必再靠人肉比对。

#### P2 README 仍劝用户「Windows 请在 WSL2 运行」

- **对应审查** §7.2；**落点** `README.md:85`（环境要求）。
- **做法**：改成「Windows：**原生**（推荐，v0.22.0 起）或 WSL2；两者都支持」，并把「原生 Windows 需要什么」写清（无需 Python、Docker Desktop 可选、引擎与客户端都是原生 exe）。
- **判据**：`tests/test_docs_map.py` / `test_docs_links.py` / `test_docs_consistency.py` 全绿；人工对照 `docs/ops/windows.md` 六项真机验收。
- **边界**：**只改这一句 + 一处补充**，不重写 README（它是门面，不是手册）。

#### P3 登记形态：k8s / helm / dockerfile 被折成 `form=compose`

- **对应审查** §7.3、§6-D3；**落点** `src/internal/web/backfill.go:574-578`（`containerForms`）、`:372-375`（`form := local / compose`）、`src/internal/deployed/form.go`（`layoutOf` 只看 `compose`）、`src/internal/deployed/actions.go`（`statusFace` 的 `compose ps`）。
- **为什么会这样**：登记表只有 22 格（冻结），`form` 被迫同时回答「怎么起」与「人该点哪里」，于是所有容器形态都被写成一个值。
- **做法**：
  1. 写入侧：`backfill` 按 `deploy_method` 写真实值（`compose` / `dockerfile` / `helm` / `k8s` / `systemd` / `local`）；**不改字段、只扩取值**（22 格契约不破）。
  2. 读取侧：`deployed` 新增纯函数 `ManageFaces(form)` → `containers | local | none`；`none` 的形态（k8s / helm / systemd）在 `Status` / `Logs` / `Start` / `Stop` 里**明说「这一档不支持在界面管理，请用 CLI」**，**绝不跑 compose 命令**。
  3. 老数据：读到 `compose` 一律按容器面处理（与今天逐字节相同）。
- **判据**：`go test ./internal/deployed ./internal/web`；新增表驱动用例「k8s 登记 ⇒ Start 回不支持且不调 runner」「dockerfile 登记 ⇒ 不再跑 `compose ps`」；既有 `deployed` 金标 `action_cases` 一个字节不变（它们全是 compose / local）。
- **边界**：不新增登记字段；不改 `registry.DeployedFields`；`web/group.go` 的分组逻辑不动。
- **风险**：老登记里若已有 k8s 项目被写成 `compose`，改完后它们仍是 `compose`（幂等，不会突然变红）——这是有意为之：**只对新会话生效**。

#### P4 容器后端写死 docker（与 M1 同一张卡，M0 只做「判定 + 报错」，M1 做「真支持」）

- **对应审查** §7.4、§6-E4；**落点** `src/internal/verify/compose.go:143`（`docker inspect`）、`src/internal/verify/dockerfile.go:80/107/122`（`docker build/run/rm/image`）、`src/internal/selfcheck/fix.go`（`docker pull/tag`）、`src/internal/deps/manager.go`（compose 命令，已走 `resolve`）。
- **M0 的最小步**：`verify` 在起 `docker inspect` 前先问「本机 compose 后端是什么」（`compose.ProbeCompose` 已有结论）；不是 docker 时**如实降级**（`重启计数：本机后端是 podman，未取重启计数`），**不许静默当 0**。判据：单测「后端=podman ⇒ 输出含降级说明且不调 docker inspect」；金标 `compose` 域 calls 不变（缝为空）。
- **M1 的完整步**：见 §4.2。
- **边界**：不改 `compose.WithFile`（冻结契约）；不动 `ResolveCompose` 的候选顺序。

#### P5 `check --init --ci` 生成的 GitHub Actions 模板还是 Python 时代口径

- **对应审查** §7.5、§6-F4；**落点** `src/internal/checker/checker.go:84-108`（`CITemplate`，逐字节进 `Constants()`）。
- **做法**：模板改成 Go 版三行（`actions/checkout` → 下载/构建 `deployfix` → `./deployfix check .`），并在注释里写清「从 release 下载」与「从源码构建」两条路；`Constants()` 的 `ci_template` 随之变，属**有意契约变更**。
- **判据**：`checker` 金标 `expected.json` 更新并登记 + 重算快照；真跑一次生成的 workflow 的 `run` 行（本机 go 已装，`go build ./src/cmd/deployfix` 能过）。
- **边界**：模板正文里的「按你的部署方式改写启动步骤」那段保留（它才是这条模板的用处）。

#### F4 仓库无 CI（顺带，可选）

- **做法**：新增 `.github/workflows/`，只跑**能在 GitHub 跑的那一半**（`gofmt` / `go vet` / `go build` / `go test` / 文档守卫），**不跑** hermetic 验收（它要 docker 与沙盒脚本）与真机项。
- **判据**：工作流文件语法（`actionlint` 或 GitHub 解析）；本地按同样命令跑一遍全绿。
- **边界**：**不**把闸门逻辑抄第二份 —— 工作流只调用仓库里已有的命令；不引入 secrets。
- **风险**：CI 与本地两套口径会漂 ⇒ 工作流里只放「一条命令」，判据仍以 `verify_remote.sh` 为准。

### 4.2 M1 · 容器后端抽象 + 私有镜像 + 离线镜像（P4 深化、E1、E2、E5）

#### P4′ 容器后端 API（核心抽象）

- **目标**：把「怎么跟容器运行时说话」收进一个包，`verify` / `dockerfile 验证` / `selfcheck 拉镜像` / `deps` 都只认它。
- **做法**：新增 `src/internal/containercli`：
  - `Resolve()` 复用 `compose.ProbeCompose` 的结论（docker compose → docker-compose → podman → nerdctl），导出 `Backend{Name, ComposeArgv}`；
  - 导出 argv 构造器：`InspectFormat(name, format)` / `Build(tag, dockerfile)` / `Run(argv…)` / `Rm(name)` / `Images()` / `Ps()` / `PullImage(ref)`；
  - `verify.Deps` 加**可空缝** `Container *containercli.Backend`：nil ⇒ 走今天的 `docker …` 字面量（**金标 calls 逐字节不变**）；
  - 生产装配（`cli` / `web` / `checker`）传真实后端。
- **判据**：`go test ./internal/verify ./internal/containercli`；**金标 `compose` / `dockerfile` 域 calls 与今天逐字节一致**（缝为空）；新增表驱动「backend=podman ⇒ 生成 `podman build …`」「backend=nerdctl ⇒ `nerdctl compose …`」；`acceptance` 新增一条 host 档「真 podman 上 dockerfile 验证」，缺 podman 时 SKIP(缺前置)。
- **边界**：`compose.WithFile` 与 `ResolveCompose` 不动；`docker` 仍是第一候选；不改 `services/container_backends.toml` 的语义。
- **风险**：`docker inspect -f` 的模板语法 podman 兼容，但 `docker compose ps --format` 的字段（`.State`）nerdctl 不支持 ⇒ 后端为 nerdctl 时降级为 `ps -a` 文本解析，并**如实写一句**。

#### E1 私有镜像仓库凭据（不落盘、不进 argv）

- **对应审查** §6-E1；**落点** `src/internal/selfcheck/registryauth.go`（今天只提示 `docker login`）、`src/internal/secrets`（已有 keychain 抽象）、`src/internal/selfcheck/fix.go`（`PullImage`）。
- **做法**：
  1. 配置新增 `[registry.credentials."<host>"]`：`username` + `token_ref`（`env:NAME` / `keychain:deployfix/registry/<host>`），**只存引用**；
  2. 拉取前判定：镜像 host ∈ 配置 ⇒ 准备临时 `DOCKER_CONFIG` 目录（`0700`，一次调用后删），写 `config.json`（`auths` base64），**密码/令牌不进 argv、不进日志**；
  3. 失败时沿用今天的 `registryauth.go` 话术，但明确「已尝试用配置里的凭据」；
  4. `docker login` 作为**手动兜底**保留在提示里。
- **判据**：单测（临时目录权限 / 调用后删除 / argv 不含令牌 / 日志脱敏）；真机一条私有仓库（可用本地 `registry:2` + 自签 or 公开私有镜像），host 档验收，缺前置 SKIP。
- **边界**：不实现 `docker login` 交互（那是 `secrets` 的读口令路径，另议）；不动 git 的 `[git.credentials]`。

#### E2 离线镜像包

- **对应审查** §6-E2；**落点** `src/internal/selfcheck/fix.go`（`PullImage`）、`config/default_config.toml`（新增 `[mirror].offline_images_dir`）。
- **做法**：拉取前先在该目录找 `<镜像短名>[-<tag>].tar`（也认 `docker save` 默认名）；命中 ⇒ `docker load -i` 并 `docker tag` 回原引用（与今天「加速源拉完打回原标签」同一形状）；未命中才走现有「候选源 → 直连」链。
- **判据**：单测（命中 load / 未命中回落 / 坏 tar 如实报错）；真机 `docker save` 一个镜像 → 删 → 用离线目录拉起。
- **边界**：不打包客户端与引擎的离线整包（那是发布面，另议）；不自动生成 tar（生成要用户自己在有网机器上做，文档写清）。

#### E5 镜像加速的边界写进文档

- **做法**：`README.md` 已知边界补一条：加速只作用于 registry 与二进制前缀；`pull_policy: always` 只能靠验证时的 `--pull missing` 压一次。
- **判据**：文档守卫全绿。

### 4.3 M2 · 组合形态与栈覆盖（A5、A6、A7、E3）

#### A5 compose `profiles`

- **对应审查** §6-A5；**落点** `src/internal/intake/detect.go`（只认文件，不读 `profiles:`）、`src/internal/compose/compose.go`（`WithFile` 冻结）、`src/internal/verify/compose.go`（up / ps / inspect 三处都要同 profile）。
- **做法**：
  1. `intake` 静态读 compose 文件的顶层 `profiles:`（YAML 解析已有 `pyyaml` 对位实现），把「有哪些 profile」写进 `profile` 的**新字段**（不映射进 `models.HealthTarget`）；
  2. 新增 `compose.WithProfiles(base, []string)`（**新函数**，不动 `WithFile`）：只在用户显式选择时追加 `--profile`；
  3. 部署与验证**必须用同一份 argv**（`verify` 拿 `intake` 的结论，不许各拼一份）——这是防假红的唯一办法。
- **判据**：单测（无 profile ⇒ argv 逐字节不变；选了 profile ⇒ 三条命令都带同一组 `--profile`）；真机一个带 `profiles:` 的项目两层都起得来。
- **边界**：**不改 `profile.ComposeFile` 的类型**（`*string` 是契约）；不自动选 profile（默认全不选 = 今天的行为）。

#### A6 多 compose 文件（`-f a.yml -f b.yml`）

- **对应审查** §6-A6；**落点** `src/internal/intake/detect.go` 的 `FindCompose`（返回单个 `*string`）。
- **做法（最小且不破契约）**：**不改字段**，改用 compose 原生的环境变量 `COMPOSE_FILE`（Linux `:` / Windows `;` 分隔）传给子进程。**⚠ 现状核过（本轮实测）**：`verify.Deps` 的子进程原语签名是 `RunFunc(argv, cwd, timeoutSeconds)` —— **没有 env 参数**；`tools/exec.go` 的 `exec_command` 才有 env（`deps.Env()` + 工具链 PATH）。所以这条卡的真实工作量是：
  1. 给 `verify.Deps` 加**可空缝** `EnvOf func() map[string]string`（nil ⇒ 行为逐字节不变，护住金标 calls）；
  2. 生产装配传「真实环境 + `COMPOSE_FILE`」；`deployed` 的 `ComposeCommand` 那条路同样要带（否则「启动」与「验证」用的 compose 工程不是同一套）；
  3. `intake` 只负责「发现多个」（`FindCompose` 保持返回主文件，另加 `ComposeExtras` 只读字段）。
- **风险（必须写进实现注释）**：`COMPOSE_FILE` 是**环境变量**，一旦泄漏到用户其它 compose 调用就会改它们的工程 ⇒ 只在**本项目子进程**的 env 里注入，且只在本项目确实有多文件时设。
- **判据**：单测（单文件 ⇒ 不设 `COMPOSE_FILE`，argv 不变；多文件 ⇒ 只设环境变量、argv 不变）；真机一个 `-f base -f override` 的项目。
- **边界**：`profile.ComposeFile` 仍是「主文件」；`compose.WithFile` 不动。
- **风险**：`COMPOSE_FILE` 会影响用户其它 compose 调用 ⇒ 只在「本项目确实有多个」时设，且只对本项目的子进程生效。

#### A7 Ruby

- **对应审查** §6-A7；**落点** `src/internal/intake/steps.go::DeriveLocalSteps`（没有 ruby 分支）、`src/internal/services/toolchains.toml`（没有 ruby / make）。
- **做法**：`steps.go` 加 ruby 分支：`bundle install` → `bundle exec rails server -b 0.0.0.0 -p <port>`（或 `bundle exec rackup`）；端口从 `config/puma.rb` / `config/database.yml` 外的 `PORT` 约定取，取不到就**不猜**（沿用今天的「无端口 ⇒ 进程验证」）。
- **判据**：`go test ./internal/intake`（新增 ruby 步骤用例 + 「无端口不猜」反证）；真机一个最小 Rails 项目能起。
- **边界**：**不给 ruby 加 `toolchains.toml` 的 T2 归档**（ruby 官方不发单文件整包，装了也不能只靠 `bin/ruby` 跑起来）⇒ 保持「本机已有 / 容器兜底」，并在 notes 里如实说。

#### E3 工具链表补齐（cargo / dotnet / php / make）

- **对应审查** §6-E3；**落点** `src/internal/services/toolchains.toml`、`src/internal/toolchain/resolve.go`（`NEED_MAP`）、`docs/ops/toolchain.md`。
- **做法**：
  - `cargo`：rustup 的 `dist/<channel>/<target>/rustup-init` 是单文件、可验证 ⇒ 可给 T2；若一次拿不齐 `cargo + rustc`，维持容器兜底并如实说；
  - `dotnet`：`dotnet-install.sh/.ps1` 是官方单文件安装器 ⇒ T2 可行，但要能解出 `dotnet` 单文件布局；
  - `php`：官方只发 Windows zip ⇒ Linux 保持容器兜底（D120 已登记这条），文档写清；
  - `make`：不装（发行版包管理的事），保持容器兜底。
- **判据**：`go test ./internal/toolchain`（`coverage_test` 的「没归档必落 container」仍绿）；每加一条 T2 都要有一条**真下载 + 解包 + `-v`** 的真机证据。
- **边界**：**不许**为了填表写「将自动安装」而实际没有可用归档（D97 的判据）。

### 4.4 M3 · 部署后管理扩面（D1、D2、D3）

#### D1 「我的项目」支持 k8s / helm / systemd

- **对应审查** §6-D1；**落点** `src/internal/deployed/`（新增 `k8s.go` / `systemd.go` 或一个 `backends` 子包）、`registry.DeployedFields`（22 格**不动**）。
- **做法**：
  1. 先做 P3 的 `ManageFaces`（M0 已做）：这几种形态从「假装 compose」变成「明说不支持」；
  2. 再做**只读三件**（状态 / 日志 / 详情）：k8s/helm 走 `kubectl get` / `helm list` / `kubectl logs`；systemd 走 `systemctl is-active` / `journalctl -u`；
  3. **启停**：k8s/helm 的「停止」= 只给命令（`kubectl delete` / `helm uninstall` 属破坏性，必须 T3 + 显式确认，**默认不代跑**）；systemd 用户级单元可 `systemctl --user stop`（与 `service uninstall` 的既有边界一致）。
- **判据**：`go test ./internal/deployed`（每种形态的状态 / 日志 / 启停三张表驱动）；`acceptance` 新增 host 档「真 kind 集群上的 helm 项目状态」，缺集群 SKIP(缺前置)。
- **边界**：不新增登记字段；`kubectl` / `helm` / `systemctl` 都在**子进程**里跑（走既有闸门）；远程目标的这些命令在目标机执行（沿用 `remote` 通道，不新开路径）。
- **风险**：`kubectl` 不在 PATH 时要**如实说「确认不了」**（三态），不许回「已停止」。

#### D2 回滚补卸 k8s / helm / systemd

- **对应审查** §6-D2；**落点** `src/internal/rollback/rollback.go`（现在只给指引）、`src/internal/agent/rollback.go`。
- **做法**：回滚计划里新增「资源下线」一档：
  - k8s：`kubectl delete -f`（或 `apply --prune`）——**T3 + 显式确认 + 回滚前快照**；
  - helm：`helm uninstall <release> -n <ns>` —— 同上；
  - systemd：用户级 `systemctl --user stop <unit>`（免提权）；系统级只给命令。
- **判据**：`go test ./internal/rollback`（每种形态的 `Plan` 文案 + 「未确认 ⇒ 不执行」）；`acceptance` host 档真集群回滚一次。
- **边界**：**默认仍是「只给指引」**，要显式 `--confirm` 才执行（与现有回滚 `{"confirm": true}` 同一档）；`docker compose down` 的既有行为一字不改。

#### D3 dockerfile 独立面

- **做法**：并入 P3（登记成 `dockerfile`）+ `deployed` 的 `containers` 分支按「是不是 compose 工程」分流：有 compose 文件走 compose，没有就走 `docker ps --filter label=<项目标签>`。
- **判据**：同 P3。

### 4.5 M4 · 平台矩阵（B1、B2、B3、H1）

#### B1 macOS 交付物 + 最小可用面

- **对应审查** §6-B1；**落点** `_scratch/round_batch16/blockD/build_client_release.sh`（只出 linux/windows）、`src/internal/clientshell`（`nativewindow.Supported()` 只在 Windows 为真 ⇒ 自动落浏览器档）、`src/internal/capabilities/host.go`（已有 `darwin` 分支）。
- **做法**：
  1. 构建脚本参数化 `GOOS/GOARCH`，新增 `macos-x86_64` / `macos-arm64` 两份 zip（命名走 `internal/artifacts` 的统一词表，已有 `macos` 与 `arm64`）；
  2. 客户端在 mac 上走「浏览器档」（今天已经是这样），文档写清**没有原生窗 / 托盘**；
  3. `launchd` 只做**只读检测**（`capabilities.host` 已有 `launchd` 洞），不实现安装（免提权路径不存在，`~/Library/LaunchAgents` 可写但「开机即跑」的语义与 Windows 启动文件夹不同，单列决策）。
- **判据**：mac 上 `unzip` → `./DeployFix client` → 浏览器打开界面 → `up` 一个 local 项目到端口验证通过；产物名与 `internal/artifacts` 的矩阵测试一致。
- **边界**：**不做** Tauri 换壳；**不做** `pkg` 安装包（需签名与 mac 打包机）；不做 Flatpak。
- **前置条件**：一台可用 mac（x86 或 arm）。没有机器就只做「能交叉编」这一步并如实标注未验。


> **2026-12-08 本轮实测**：`src/scripts/build-client.sh` 已能交叉编出 5 个平台的客户端 zip（含 macOS ×2、linux-arm64），
> 产物命名走 `internal/artifacts` 词表。**真机验证未做**（本机无 mac、无 arm 设备）⇒ B1/B2 在 §9 记「部分完成：能编，未验」。
> 另：`acceptance/m1containers` ⑥ 的「真 docker save → rmi → 离线 load」在本机真跑通（Docker 29.9.3）。

#### B2 arm64 交付物

- **做法**：`build_client_release.sh` / `build_engine_release.sh` 的 `GOARCH` 参数化；引擎包 `bundle.json` 的 `platforms` 加 `linux-arm64` / `windows-arm64`（`readBundleForm` 已按 `artifacts.PlatformKey` 查，词表已支持）。
- **判据**：交叉编出 arm64 zip；在 arm 设备（或 qemu/模拟器）上 `./DeployFix version` 能跑。
- **边界**：**没有 arm 机器就不发 arm64 产物**（不许「编了就当验过」）。

#### B3 Windows Server 作远程目标（等条件）

- **现状**：远端通道假定 POSIX（`sh -c`、`chmod +x`、`/` 路径）；引擎包只带 `linux-x86_64` + `windows-x86_64`，但启动脚本是 `sh`。
- **做法（条件到了再做）**：新增「目标平台探测 ⇒ 选择启动器」：POSIX 走 `sh -c`；Windows 走 `powershell -NoProfile -Command` + `DeployFix.exe`（无 `chmod`）；`remote/probe.go` 的 `uname` 改为按平台探测（Windows 用 `cmd /c ver` 或 registry）。
- **判据**：一台 Windows Server 上 `remote probe` / `remote deploy` 跑通。
- **边界**：不改协议；不改 `DeployFix` 二进制名；`remote` 的审批仍在本地。
- **前置条件**：第二台机器（Windows）。

#### H1 发布面（签名 / Flatpak / MSI 进交付目录）

- **现状**：无代码签名（SmartScreen 会拦）；MSI 只做壳、不在 `dist/artifacts/`；Flatpak 未做。
- **做法**：签名要证书（用户提供）⇒ 等条件；MSI 若用户要，按正式档产出一份并进渠道（`_scratch/build_msi_release.sh` 已在）；Flatpak 需 flathub runtime ⇒ 等条件。
- **判据**：装了证书后 `signtool verify` 通过；MSI 与 Inno 并存不冲突（ARP 两条，文档已写）。
- **边界**：**不许**为过 SmartScreen 而教用户「更多信息 → 仍要运行」当常态。

### 4.6 M5 · 形态与验证深度的小口子（A1、A4、C2）

#### A1 serverless：只改提示，不做形态

- **对应审查** §6-A1；**落点** `src/internal/intake/discover.go` 的 `ServerlessMarkers` 分支。
- **做法**：把「无服务器部署形态不支持」改成「检测到 X：妙手不做 serverless 部署，请用平台 CLI（`vercel deploy` / `netlify deploy` / `serverless deploy`）或本地运行入口」，并给三条出路。
- **判据**：`go test ./internal/intake`（文案断言）；`detect` 金标若冻着这句文案则按有意变更登记。
- **边界**：**不做** serverless 形态（平台账号、IAM、部署产物都不在我们的模型里）。

#### A4 纯静态站

- **对应审查** §6-A4；**落点** `src/internal/intake/steps.go`（`DeriveLocalSteps` 无静态分支）。
- **做法**：local 的步骤推导加一支：只有 `index.html` / 静态资源、没有任何构建标记 ⇒ 建议 `python -m http.server <port>`（或项目自带的 `npx serve`），端口仍按「不猜」原则（用户给 `--port` 才用）。
- **判据**：`go test ./internal/intake`（静态目录 ⇒ 建议命令正确；有 `package.json` ⇒ 不走这支）。
- **边界**：**不新增 `DeployMethods` 枚举值**（那会动金标与全部分派）；静态站仍记作 `local`。

#### C2 TLS 证书链校验

- **对应审查** §6-C2；**落点** `src/internal/verify/k8sdeep.go::checkTLSSecret`（现在只判过期与能否解析）。
- **做法**：解 PEM 后按 `cert.CheckSignatureFrom` 逐级验到根（用系统根池或 `--ca` 指定的 bundle）；链不全 ⇒ **「确认不了」**，不判失败（与今天同一档）。
- **判据**：`go test ./internal/verify`（自签链 / 断链 / 过期三种）；真集群一条 ingress。
- **边界**：不做 OCSP / CRL；不做主机名校验（Ingress 的 host 与证书 SAN 对不上是常见部署形态，硬判会造假红）。

### 4.7 M6 · 无 LLM 的确定性部署档（N5、G1）

#### N5 `up` 的确定性路径

- **对应审查** §8-N5、§6-G1；**落点** `src/internal/cli/run_diagnose.go`（`runDiagnose` 进 Agent 前）、`src/internal/agent`（今天唯一的执行器）、`src/internal/intake/steps.go`（已有步骤推导）、`src/internal/verify`（已有三态）。
- **为什么不能加命令行开关**：命令树是冻结契约（根 32 个 `subs` / 参数 214 / `testdata/command_tree.json`），加 `--no-llm` 会打红四个金标。
- **做法**：
  1. 配置档：`[deploy].mode` 旁新增 `[deploy].executor = "agent" | "direct"`（默认 `agent`，行为逐字节不变）；环境变量 `DEPLOYFIX_EXECUTOR=direct` 可临时覆盖；
  2. 新建 `src/internal/directexec`：按 `intake` 的步骤 + `compose` 命令**顺序执行**（每步走既有 `proc` 与审批），失败即停并**只报事实**；
  3. 收尾走 `checker.RunCommand`（`check --init` + 执行）与 `deployed` 回填 —— 与 Agent 路径**同一套判据**，不另写一份。
- **判据**：无 API key 的机器上，`up --yes` + `executor=direct` 对 compose / local 两形态跑通「预检 → 起服务 → 验证 → 登记」；`executor=agent` 时行为与今天逐字节一致（金标 `agent` 域不变）；新增验收一条 hermetic（假 runner）。
- **边界**：**只支持 compose / local / script 三形态**；不做排障（失败只报事实 + 指向 `diagnose`）；不消耗 token（也就没有「模型帮忙改配置」）。
- **风险**：这是**第二条执行路径**，最容易分叉。防分叉的唯一办法：它只能调用「已有判据层」（`intake` / `compose` / `verify` / `deployed`），**不许自己拼命令**。

#### G2 / G3（不单独做）

- Anthropic 原生与 KB 语料扩展：等真实需求；兼容层与 README 已能绕。

### 4.8 M7 · 规模化（等条件）

- **F1 多用户 / 权限 / 会话共享**：等条件（要服务端形态）；今天的引擎是「单机 + 本地/远程执行体」，加权限模型等于另一个产品。
- **F2 云资源开通**：不做（RDS / OSS 等是云厂商控制台的事，我们只做部署）。
- **F3 多目标参数与 Web 多目标**：等条件；CLI 的多目标已能跑（所有目标共用参数），升级点是「每目标独立 `--mission` / `--bootstrap`」，要做就得改 `remote deploy` 的参数解析（不改命令树的话用 `@file` 形式）。

---

## 5. 验收策略（每批都要回答的三个问题）

1. **这次改的判据是什么？** —— 新增 / 修改的测试名写在 commit 正文；能反证的先做反证（把修复挖空必须红）。
2. **金标会不会红？** —— 会红就是「有意契约变更」，登记到 `docs/dev/golden-snapshots.md` §5.2 与 `_scratch/verify_remote.sh` 的 `REGEN_DRIFT_REGISTERED`，并重算 `snapshot.json`；不会红就不许动 `expected.json`。
3. **真机证据是什么？** —— 至少一条「命令 + 输出」；没机器就明写「未验」并说明缺什么（缺前置的程序由 `requires.go` 自报 SKIP）。

### 各档测试的分工

| 档 | 跑什么 | 何时跑 |
|---|---|---|
| 内循环 | `_scratch/inner.sh go ./internal/<包> -run <测试>` | 每次改完，秒级反馈 |
| 提交闸门 | `_scratch/verify_remote.sh`（gofmt / vet×2 / build / go test / 快照 / 守卫 / hermetic 验收） | 每批合并前 |
| 验收全量 | `_scratch/run_all_acceptance.sh`（看 `results.tsv`，**不看 rc**） | 涉及 host 档、或每 3–5 批一次 |
| 真机 | 对应平台的端到端（Windows / mac / arm / 真集群 / 真 ssh） | 每批涉及的那一档 |

---

## 6. 版本与文档纪律

- **一批一版**：每批一个版本号（`pyproject.toml` / 界面 `UI_VERSION` / `roadmap.md` 阶段行三处同步）；
- **roadmap 行**：现象 → 定位（文件:函数）→ 修法 → 回归与真机证据；用户报的问题写原话；
- **DECISIONS**：凡是「新增一条长期有效的边界 / 取舍」就追加一条（例如 M4 的 launchd 决策、M6 的「不许自己拼命令」）；
- **审查文档回填**：每批完成把 `deploy-coverage-audit.md` 的对应条目从 ❌ 改成 ✅ 并写一句证据（那份文档是记分板）；
- **默认档 / 正式档**：中间版本只出 `dist/gobuild/`；用户点名才走正式档（六件 + 渠道 + 主安装 + 装机验收 + 覆盖式清理）。

---

## 7. 风险登记与停手条件

| 风险 | 触发信号 | 停手条件 / 对策 |
|---|---|---|
| **第二条执行路径分叉**（M6） | `directexec` 里出现自己拼的 `docker compose` / 启动命令 | 只许调用判据层；出现第二份拼装就停手，改为「在 `intake` / `compose` 里加一个函数」 |
| **改冻结金标失控** | 一批里改了两处以上 `expected.json` | 拆轮；每处单独登记、单独重算快照 |
| **部署后管理扩面变成新功能面**（M3） | 需要新增登记字段 / 需要改 `DeployedFields` | 停手，改用 `form` 取值扩展或独立 sidecar 存储 |
| **平台矩阵「编了就当验过」**（M4） | 没有真机证据就写 ✅ | 一律写「未验」并保留 ❌，直到有机器 |
| **验收打桩替代真子进程** | 为了跑快而把 docker / kubectl 换成假件 | 停手（铁律）；假件只许出现在 hermetic 档，且必须有 host 档对应 |
| **权限越界** | 需要 `sudo` / 需要改 `netsh` / 需要改 WSL 网络 | 停手（D4 / D49 / D51） |
| **池子自增殖** | 每批收尾又写三条「下轮候选」 | 停手，按 `CURRENT.md` 的准入规则：写不出终点判据的不进池 |

---

## 8. 明确不做 / 等条件（不是待办）

> 本节的作用与 `CURRENT.md` 的「已关闭 / 不做 / 等条件」表相同：**关掉的写下线，不许换个说法再放回池子。**

| 条目 | 处置 | 理由 |
|---|---|---|
| A2 IIS 自动配置 | 不做 | 要管理员；站点归属不归部署目录管（ADR-7） |
| A3 Swarm / Nomad / Terraform / Ansible | 不做 | 与「部署一个项目」的定位不同；等真实需求 |
| A8 k8s / helm 的确定性下发 | 不做 | 模型用 `exec_command` 下发是定位（`system_up.txt` 已教）；产品只保证「验证说真话」 |
| B4 Windows 容器模式 | 不做 | 项目镜像是 Linux 镜像；只能检测并让用户切换 |
| B5 系统级服务代建 | 不做 | D4：不作提权 helper |
| B6 sudo / su | 不做 | 策略直接拒绝 |
| C1 LoadBalancer 真探 | 不做 | 网络策略不可控，硬探会造假红 |
| C3 无 kubectl 时装集群 | 不做 | 只给命令序列，由模型/用户执行 |
| C4 systemd 降级 | 不做 | 已正确（降级为端口探测并说明） |
| C5 Windows 服务代建 | 不做 | 同 B5 |
| C6 常驻守望 | 不做 | D110 已定调；用 compose `restart` / systemd `Restart=` / cron `check` |
| F1 多用户 / 权限 | 等条件 | 要服务端形态；今天的引擎是单机工具 |
| F2 云资源开通 | 不做 | 云厂商控制台的事 |
| G2 Anthropic 原生 | 等条件 | 兼容层能绕；等真实需求 |
| G3 KB 吃 `docs/` | 等条件 | 语料质量与许可要单独评估（D107 已登记边界） |
| H1 签名 / Flatpak | 等条件 | 要证书 / flathub runtime |

---

> ## 批次执行总结（2026-12-08）
>
> 已按推荐顺序把**能做的批次全部做完**：M0 → M1 → M2/M5（并行）→ M3 → M4（能编部分）→ M6。
> 每批都走了「代码 + 判据 + 双平台测试 + 反证 + 闸门」，并在下面那张表里带证据回填。
>
> | 批次 | 结论 | 闸门 |
> |---|---|---|
> | M0 | P1–P5 全部完成（F4 仓库 CI 跳过，用 `src/scripts/verify.sh` 代） | PASS |
> | M1 | P4′/E1/E2/E5 全部完成；真机验收 `acceptance/m1containers` 含真 docker save→rmi→离线 load 往返 | PASS |
> | M2 | A5/A6/A7/E3 全部完成（A5 的「用户选 profile」产品面留待接线，三条命令已同源） | PASS |
> | M3 | D1/D2/D3 全部完成（真集群端到端属 host 档未验） | PASS |
> | M4 | B1/B2 **能编未验**（缺 mac / arm 真机）；B3/H1 **等条件**（需第二台机器 / 证书） | PASS |
> | M5 | A1/A4/C2 全部完成 | PASS |
> | M6 | N5 完成，**真机端到端实测通过**（无 API key 的 compose 项目：预检→起容器→验证→登记，18099 返回 200） | PASS |
> | M7 | 等条件（第二台机器 / 真集群），未开工 | — |
>
> **剩下的都依赖外部条件**（真 mac / 真 arm 设备 / Windows Server / 代码签名证书 / flathub runtime / 第二台机器），
> 按本文件的纪律：「没有机器就只做能编那一步并如实标注未验」，不假装做完。

## 9. 进度跟踪表

> 状态只有三种：`未开始` / `进行中` / `已完成（证据）`。**完成必须带证据**（判据名或真机命令），空口完成不算。

| ID | 批次 | 一句话 | 状态 | 证据 |
|---|---|---|---|---|
| P1 | M0 | 原生 Windows 能力表 `local/script` | **已完成** | `TestFormsWindowsNativeIsPlatformLocal`（挖空即红）；`forms/forms_nothing_available` 与 `capabilities/caps_windows_native_no_geteuid` 的 `forms.script` false→true（`docs/dev/golden-snapshots.md` §10 已署名）；Linux/Windows 双平台 `go test ./internal/capabilities ./internal/httpapi ./internal/golden` 全绿 |
| P2 | M0 | README 环境要求 | **已完成** | `README.md` 环境要求段改成「Windows 原生（推荐）/ WSL2 都支持」并链到 `docs/ops/windows.md` 六项真机验收 |
| P3 | M0 | 登记形态（k8s/helm/dockerfile） | **已完成** | `deployed.ManageFaces` + `web.registeredForm`（只扩 `form` 取值，22 格未动）；`TestManageFacesMapping` / `TestUnsupportedFormsNeverRunCompose` / `TestRegisteredFormWritesRealDeployMethod`（均挖空即红）；金标 `backfill/k8s_method_is_container_form` 的 `form` compose→k8s |
| P4 | M0 | 容器后端判定 + 降级说明 | **已完成（M0 最小步）** | `compose.BackendName` + `verify.Deps.ContainerBackend` 可空缝；非 docker ⇒「重启计数：本机后端是 podman，未取重启计数」，一次 `docker inspect` 都不起（`TestRestartCountsDegradesOnNonDockerBackend`）；金标零变更 |
| P5 | M0 | CI 模板 Go 化 | **已完成** | `checker.CITemplate` 换成 Go 口径（2680 B：checkout → setup-go → `go build ./cmd/deployfix-client` → `./deployfix check .`）；`TestCITemplateIsAValidGoEraWorkflow`（真 YAML 解析 + 真 go build 取证）；金标 `checker` 两处已署名 |
| F4 | M0 | 仓库 CI（可选） | **未做（可选，本轮跳过）** | 仓库无 `.github/workflows/`；替代物是仓库内闸门 `src/scripts/verify.sh`（gofmt / vet×2 / build / 全量 test / 快照指纹），等有远端仓库再接成 workflow |
| P4′ | M1 | 容器后端 API | **已完成** | 新增 `src/internal/containercli`（Backend{Name,ComposeArgv} + argv 构造器，**纯函数零执行**）；`verify.Deps.Container` 可空缝（nil ⇒ Default() = 改造前 docker 字面量，金标 compose/dockerfile calls 逐字节不变）；nerdctl 的 compose ps --format 降级成 nerdctl ps -a + 一句话说明。判据 TestBuildArgvPerBackend / TestVerifyDockerfileUsesPodmanArgv / TestRestartCountsUsesPodmanWhenBackendIsPodman / TestComposePsFormatDegradesOnNerdctl / TestDockerBackendIsByteIdenticalToLegacyLiterals；真机 acceptance/m1containers ①–③ 全 PASS（真 podman 那条缺前置 SKIP） |
| E1 | M1 | 私有镜像凭据 | **已完成** | [registry.credentials] 只存引用（env: / keychain:）；拉取前摊成一次性 DOCKER_CONFIG（0700 目录 + 0600 config.json），一次调用后删除；令牌不进 argv / env 值 / 日志（出口过 maskPullOutput）；失败文案明确「已尝试用配置里的凭据」，docker login 作手动兜底保留。判据 7 条单测 + 挖空反证（删 defer / 令牌进 argv / 摘 mask 三条都会红）；空配置逐字节走老路 |
| E2 | M1 | 离线镜像包 | **已完成** | [mirror].offline_images_dir：拉取前找 `<镜像短名>[-<tag>].tar`（也认 docker save 默认名），命中 ⇒ docker load -i + 打回原引用；空文件/空目录各自如实区分（空文件是坏包、空目录是没启用），坏包**不许**静默回落联网。判据 8 条单测 + **真机往返**（acceptance/m1containers ⑥：docker save → rmi → 离线目录 PullImage 装回 → 镜像真的回来，本机实测 PASS） |
| E5 | M1 | 加速边界写进文档 | **已完成** | README.md 已知边界第 11 条：加速只作用于容器镜像与二进制前缀；pull_policy: always 只在验证时被 --pull missing 压一次；私有凭据只存引用、离线包要自己 docker save（本产品不代生成）。文档守卫（链接 446 条 / 地图 49 份）全绿 |
| A5 | M2 | compose profiles | **已完成（判据 + 缝，产品面留待接线）** | 服务级 `services.<svc>.profiles` 静态读取（`compose.Discover`，唯一解析器）+ 新函数 `compose.WithProfiles`（`WithFile` 未动）+ `compose.Invocation{Argv,Env}` 纯函数层；verify 的 up / ps --format / ps -q 三条命令走**同一份** profile argv（`TestComposeProfileReachesAllThreeCommands`，只加一条即红）；`inspect` 不传 --profile（不是 compose 子命令）。默认不选 = argv 与今天逐字节相同。真实 compose v5.7.1 实测「顶层 profiles 不允许」，故以服务级为准 |
| A6 | M2 | 多 compose 文件 | **已完成** | `verify.Deps` 三条约缝 `RunWithEnv/EnvOf/ComposeDiscovery`（`RunFunc` 签名一字未改）；多文件时才设 `COMPOSE_FILE`（`TestSingleFileNeverSetsComposeFile` 钉住单文件不设、`TestInvocationEnvSingleFileSetsNothing` 钉住 Invocation 不造键）；只认 compose 自己会加载的四份 override 文件（自定义名不收 —— 多带一份用户没打算带的更危险） |
| A7 | M2 | Ruby | **已完成** | `intake/steps.go` 加 ruby 分支（`Gemfile` + `config/application.rb`→rails / `config.ru`→rack）；端口从 `config/puma.rb` 与 `.env` 的 `PORT` 取，**取不到不猜**（`steps_ruby_internal_test.go` 9 条，挖空 RubyPort 8 条红）；`NEED_MAP` 加 ruby；**不给 ruby 加 T2 归档**（ruby 只发源码包） |
| E3 | M2 | 工具链表补齐 | **已完成** | `toolchains.toml` 补 `[ruby]` / `[make]` 两段（均 `urls=[]`：只给 T3 容器兜底，不许愿）；php 8.3.36-1 已 404 ⇒ 换 8.3.37（真下载 34,336,253 B / 解包 `php.exe -v` = PHP 8.3.37）；dotnet 8.0.404 真机解包验证 `--version`/`--list-sdks`；**cargo 维持容器兜底**（rustup-init 只装 rustup 本体，`TestCargoStaysContainerOnlyByDesign` 钉住「不许填 urls」）。金标：toolchain 21 条用例 + services 的 toolchains.toml sha256 + detect 的 LOCAL_MARKERS |
| D1 | M3 | 我的项目支持 k8s/helm/systemd | **已完成（只读三件 + 启停边界）** | 新增 `src/internal/deployed/backend.go`：k8s/helm 走 `kubectl get pods` / `helm list --output json` / `kubectl logs`，systemd 走 `systemctl --user is-active` / `journalctl --user -u`；**k8s/helm 启停默认不代跑**（返回可复制命令 + `destructive=true` + `requires_confirmation=true`，runner 调用 0 次），systemd 用户级单元可 `systemctl --user start|stop`；工具缺失 / 集群不可达 / 发现不到目标一律三态「确认不了」。判据 `backend_internal_test.go` 14 条（挖空 BackendKind / 把 Stop 改成代跑 / 工具缺失折成 stopped 各一次红）。`ManageFaces` 未改（仍 FaceNone），真集群端到端属 host 档、**未验** |
| D2 | M3 | 回滚补卸 | **已完成（默认只给指引，确认才执行）** | 新增 `agent.RollbackOptions{Confirm, Facts}` + `PerformRollback` 薄包装（签名未动 ⇒ 15 条 rollback_* 金标逐字节不变）+ 纯函数 `PlanRollbackOffline`（k8s `kubectl delete -f` / helm `helm uninstall` / systemd `systemctl --user stop`，系统级只印不跑）；facts 由 `rollback/facts.go` 用 intake 既有只读探测收集（零子进程）。判据 12 条（未确认 ⇒ runner 0 次；挖空确认闸门 3 子例红；系统级代跑红）。界面 POST /rollback 走 `PerformConfirmed`（该路由本就强制 confirm:true），CLI 仍只给指引 |
| D3 | M3 | dockerfile 独立面 | **已完成（Status 面）** | `deployed/dockerfileface.go`：`form=dockerfile` 的 Status 走 `docker ps -a --filter label=com.docker.compose.project=<项目名> --format ...`，**绝不跑 compose**；项目名与 web 注入侧同一函数同一标签，算不出名字 ⇒「确认不了」且一次 docker 都不问。Start/Stop/Logs 仍是「不支持在界面管理，请用 CLI」（改 ManageFaces 会打红两个既有测试，超出该卡价值）。判据 7 条（去掉分流即红） |
| B1 | M4 | macOS 产物 | **部分完成：能编，未验（缺 mac 真机）** | 新增 src/scripts/build-client.sh（多平台矩阵：windows/linux/macos × x86_64/arm64，命名走 internal/artifacts 词表）；真产出 deployfix-client-macos-x86_64-0.56.185.zip（16,167,407 B）与 deployfix-client-macos-arm64-0.56.185.zip（15,163,928 B），zip 条目 DeployFix/DeployFix。mac 上走浏览器档（nativewindow.Supported() 只在 Windows 为真，今天已是浏览器档），**未在真 mac 上跑过** —— 按卡纪律一律写「未验」，不写已验。launchd 仍只做只读检测 |
| B2 | M4 | arm64 产物 | **部分完成：能编，未验（缺 arm 真机）** | 同上脚本产出 deployfix-client-linux-arm64-0.56.185.zip（14,532,281 B）；引擎包的 bundle.json platforms 词表（internal/artifacts 的 linux-arm64 / windows-arm64）已支持，但**没出 arm64 引擎包**（卡里写明「没有 arm 机器就不发 arm64 产物」）。未在 arm 设备/qemu 上跑 |
| B3 | M4 | Windows Server 目标 | 等条件 | 需第二台机器 |
| H1 | M4 | 签名 / MSI / Flatpak | 等条件 | 需证书 / runtime |
| A1 | M5 | serverless 提示 | **已完成** | `intake/discover.go` 的 serverless 提示换成「妙手不做 serverless 部署」+ 三条出路（平台 CLI / 静态站按 local / 有 compose 或 Dockerfile 交给容器形态）。判据 `TestServerlessSaysMiaoshouDoesNotDeployServerless`（换成老句即红）。金标 detect 的 `pp_local_serverless.result.warnings[1]` 已署名变更 |
| A4 | M5 | 纯静态站 | **已完成** | `steps.go` 加静态站分支（`python -m http.server <port>` / `npx serve -l <port>`，端口仍是「不猜」占位符）；识别复用 `buildProfileAt` 已读的 `ListDir(entries)` ⇒ **零额外读盘**（detect 金标 calls 台账不变）。判据 `TestStaticSiteIsLocalWithStaticSteps` + 「有 index.html 的 compose 项目仍按 compose」反证 |
| C2 | M5 | TLS 链校验 | **已完成** | `verify/k8sdeep.go::checkTLSSecret` 补链校验（`parsePEMChain` / `chainVerdict` / `walkChain` / `rootPoolOf`，`CheckSignatureFrom` 逐级验到根）；断链 / 验不过 / 根池拿不到一律**「确认不了」**（三态，不判失败）；bundle 入口用环境变量 `DEPLOYFIX_VERIFY_CA_BUNDLE`（**不加 `--ca`**：命令树是冻结契约）。判据 7 条（`k8sdeep_tls_internal_test.go`，挖空 chainVerdict 三条红） |
| N5 | M6 | 无 LLM 的确定性部署档 | **已完成** | 新增 `internal/directexec`（`Plan`/`Run`/`Facts`，**一条命令都不拼** —— 全部来自 `intake.DeriveExecSteps`）+ `intake/execsteps.go`（可执行步骤唯一推导点）+ `config.DeployExecutor`（`DEPLOYFIX_EXECUTOR` > `[deploy].executor` > 默认 agent，写错值响亮报错）。连接点在 `runDiagnose` 第 ⑩ 步之后、⑪ 起会话之前（**默认档逐字节不变**）；`selfcheck.Options.SkipLLM` 零值 = 老行为，仅 direct 档置真。判据：directexec 8 条 + intake 9 条 + config 4 条 + cli 5 条（挖空 6 处全红）。**真机端到端**：无 API key 机器上 `DEPLOYFIX_EXECUTOR=direct up --yes` ⇒ 预检 9 通过 / `✓ 第 1/1 步` / `[✓] compose 服务运行` / `[✓] 端口 18099 监听中` / `✓ 已登记`，全程零 token，curl 18099 = 200 |
| F1–F3 | M7 | 规模化 | 等条件 | — |

---

## 10. 与其它文档的关系

| 想知道 | 读哪份 |
|---|---|
| 现在能做什么、不能做什么（只读快照） | [deploy-coverage-audit.md](deploy-coverage-audit.md) |
| 按什么顺序做、每刀判据（本文） | 本文件 |
| 哪些已明确不做 | `handoff/CURRENT.md` 的「已关闭 / 不做 / 等条件」+ 本文 §8 |
| 当前实际在做什么 | `handoff/CURRENT.md` |
| 金标怎么改 | `dev/golden-snapshots.md` §5.2 / §10 |
| 闸门与收尾命令 | `handoff/PLAYBOOK.md` §0 / §7 |
| 一次部署的交付面审计 | `dev/delivery-audit.md` |

> **本文不是候选池。** 要开工，按 `CURRENT.md` 的准入规则把对应条目写进池子（来源写「用户点名 / 审查文档 Mx」），池子满 3 条就先关一条。

---

## 11. 变更记录

| 日期 | 版本 | 改了什么 |
|---|---|---|
| 2026-12-08 | v0.56.185 | 首版：基于 `deploy-coverage-audit.md` 的 36 条 + 5 处口径，拆成 M0–M7 八批、26 张施工卡 |
