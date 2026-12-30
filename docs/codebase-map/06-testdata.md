# testdata 黄金夹具与互操作测试

## 黄金夹具是什么

`src/testdata/golden` 不是一组随意 JSON。大多数域采用以下固定形状：

| 文件 | 字节数级别 | 实际职责 |
|---|---:|---|
| `cases.json` | 小到中 | 程序输入、假件、注入值和用例名 |
| `expected.json` | 可能很大 | 运行参考实现得到的精确期望结果，**程序化生成** |
| `regen.py` | 中 | Python 参考实现和生成 `expected.json` 的唯一权威生成器 |
| `snapshot.json` | 小到中 | 供审阅/聚合的用例快照，不替代 expected |
| `allowed_differences.json` | 小 | 有意的跨语言/实现差异及理由，不能将整域跳过来掩盖错误 |
| `readback.py` | 小 | 让 Python 真正读取 Go 写入的数据，验证双向兼容 |
| `make_py_db.py`、`_ops.py` | 小到中 | 数据库/存储夹具构造或操作帮助 |

Go 侧的 `internal/<包>/golden_test.go` 通常对照
`testdata/golden/<域>`。路径、Python 导入/虚拟环境、时间等机器相关值会被掩码；
其他内容逐字节比较。

## 现有黄金域

| 域目录 | 对应源码 | 主要验证 |
|---|---|---|
| `agent` | `internal/agent` | ReAct 状态、工具、预算和交付行为 |
| `agentstdio` | `internal/agentstdio` | stdio 会话和 JSON-RPC |
| `artifacts` | `internal/artifacts` | 跨平台产物命名 |
| `ask` | `internal/web` | 自然语言部署入口 |
| `backfill` | `internal/web` | 会话收尾登记回填 |
| `capabilities` | `internal/capabilities` | 容器/宿主/LLM/KB/工具链能力表 |
| `checker` | `internal/checker` | 检查清单和 CI 模板 |
| `cli` | `internal/cli` | 命令树、参数、帮助和输出 |
| `clientshell` | `internal/clientshell` | 客户端外壳和窗口降级 |
| `compose` | `internal/compose` | Compose 文件/命令解析 |
| `config` | `internal/config` | 默认配置、读取/编辑 |
| `connections` | `internal/connections` | 连接配置和远端能力 |
| `container_env` | `internal/containerenv` | WSL/Docker 前置事实 |
| `deployed` | `internal/deployed` | “我的项目”登记 |
| `deployopts` | `internal/deployopts` | 目录、端口、部署选项 |
| `deps` | `internal/deps` | 项目依赖与启动前置 |
| `detect` | `internal/intake` | 项目/技术栈识别 |
| `diag` | `internal/diag` | 诊断结果 |
| `dockersetup` | `internal/install/win` | Docker 安装/启动 |
| `doctor` | `internal/doctor` | 环境/Provider 检查 |
| `engine` | `internal/engine` | 引擎生命周期 |
| `envfp` | `internal/envfingerprint` | 环境指纹 |
| `envreq` | `internal/intake` | 环境要求 |
| `errs` | `internal/errs` | 错误表示 |
| `evalrun` | `internal/eval` | 评测执行 |
| `events` | `internal/events` | 事件载荷 |
| `folderpick` | `internal/folderpick` | 目录选择 |
| `gc` | `internal/gc` | 会话/产物清理 |
| `http` | `internal/httpapi` | HTTP 路由与响应 |
| `install` | `internal/install` | 引擎/客户端安装 |
| `intent` | `internal/intake` | 用户意图识别 |
| `k8s_env` | `internal/k8senv` | Kubernetes 环境 |
| `kb` | `internal/kb` | 知识案例搜索 |
| `kbharvest` | `internal/kb` | 案例收集 |
| `kbingest` | `internal/kb` | 文档入库 |
| `keychain` | `internal/secrets` | 凭据读写/askpass |
| `linux_package` | `internal/install/linux` | `.deb`/AppImage |
| `llm` | `internal/llm` | 模型请求、提示和状态 |
| `models` | `internal/models` | 数据模型 |
| `netproxy` | `internal/netproxy` | 代理和网络事实 |
| `packaging` | `internal/packaging` | 发行包内容 |
| `proc` | `internal/proc` | 进程运行/超时/输出 |
| `procs` | `internal/procs` | 进程登记 |
| `protocol` | `internal/protocol` | JSON-RPC 帧 |
| `pyjson` | `internal/pyjson` | Python 兼容 JSON |
| `registry` | `internal/registry` | 跨语言登记表 |
| `release` | `internal/release` | 发行生成 |
| `releaseapply` | `internal/release` | 更新/应用 |
| `remote` | `internal/remote` | 远端连接/记录 |
| `remotedeploy` | `internal/connections` | 远端部署 |
| `reuse` | `internal/reuse` | 可复用资源/环境 |
| `sandbox` | `internal/sandbox` | 风险分级、审批、回滚快照 |
| `secrets` | `internal/secrets` | 安全凭据 |
| `selfcheck` | `internal/selfcheck` | 部署前检查 |
| `services` | `internal/services` | 服务/镜像/端口资源 |
| `session` | `internal/agent` | Agent 会话 |
| `settings` | `internal/settings` | 设置目录/Overlay |
| `setupwizard` | `internal/setupwizard` | 新设置向导 |
| `shellenv` | `internal/shellenv` | Shell 命令/argv |
| `storage` | `internal/storage` | 数据目录选择 |
| `store` | `internal/store` | SQLite 会话 |
| `templates` | `internal/intake` | 部署模板 |
| `toolchain` | `internal/toolchain` | 工具链 |
| `tools` | `internal/tools` | 工具注册和调用 |
| `ui` | `internal/ui` | UI 输出/审批 |
| `uireport` | `internal/ui` | 会话 PDF/Markdown/报告 |
| `verify` | `internal/verify` | 部署后验证 |
| `webapi` | `internal/web` | Web 决策与响应 |
| `webstatic` | `internal/webstatic` | 内嵌前端 |
| `winhost` | `internal/winhost` | Windows 平台原语 |
| `wininstall` | `internal/install/win` | Windows 安装 |
| `winservice` | `internal/winservice` | 服务/自启 |
| `winsetup` | `internal/install/win` | Windows Setup |
| `yaml` | `internal/pyyaml` | Python Compatible YAML |

上表是阅读导航，**不能从“域存在”推导“当前测试通过”**。是否通过要看实际 Go
golden 测试的运行结果。

## 大文件为什么不应手工改

`agent/expected.json` 约 2.7 MiB，`detect/expected.json` 约 0.58 MiB，
`capabilities/expected.json` 约 0.4 MiB。它们是一个域的多条用例、多个假件返回、
结构调用与预期输出的生成结果。正确流程是：

```text
修改参考行为 / regen.py 或其复用代码
 -> 运行 regen.py 生成 expected.json
 -> 运行 Go golden 测试
 -> 不一致就修复 Go 或登记 allowed_differences
```

不要为让测试变绿直接编辑期望 JSON 中的一条字段。

## 允许差异

存在 `allowed_differences.json` 的域包括 `detect`、`diag`、`folderpick`、
`install`、`kbingest`、`llm`、`netproxy`、`protocol`、`release`、`selfcheck`、
`settings`、`tools`、`winservice`、`yaml`。每一项必须写明原因和精确范围；
差异表不是“整份忽略”，否则会把真实的跨语言不一致也藏掉。

## interop

| 文件 | 用途 |
|---|---|
| `src/testdata/interop/produce.py` | 生成跨实现互通数据。 |
| `src/testdata/interop/consume.py` | 读取 Go/另一侧产出，验证另一个实现能理解。 |

## 夹具中的 platform、时间、路径

黄金样本通常屏蔽用户主目录、时间戳、Unix/Windows 路径和平台默认值。阅读某个
`expected.json` 前先看同域 `regen.py` 顶部的说明及 Go 侧 `golden_test.go`
的替换函数，避免把占位值当作真实常量。

