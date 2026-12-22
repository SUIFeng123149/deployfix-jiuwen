# 归档：`packaging.md` 的 Python 时代内容（截至 v0.56.44 前后）

> 归档时间：2026-09-29 ｜ 归档来源：`docs/packaging.md` ｜ 现行文档：[docs/client-packaging.md](../client-packaging.md)、[docs/client-install.md](../client-install.md)
> 归档原因：引擎分发包已按 `D56` 换成 **Go 单文件**（`bundle.json` 的 `runtime: "go"`），"纯 Python 包 + 依赖闭包 + 由安装器自举 CPython" 这条路随 `D45`/`D54` 退出**发行链**；当前那份 zip 由 `_scratch/round_batch16/blockD/build_engine_release.sh` 编出。
> 说明：本文件只作历史留档，**不再随代码更新**；Python 版按 `DECISIONS` `D52` 仍作为保留备份 —— `src/**` 与 `dist/artifacts/**`（含那份 `deployfix-engine-0.56.55.zip`）**一个字节都没动**，只是不再进发行链。
> 整理口径：原 `docs/packaging.md` 的**正文全在这里**（标题已降一级、指向同级活文档的相对链接已改成 `../`），活文档只留"现在是什么"。标题行与状态页眉不重复收进来。

---

## 1. 用法（开发/发布用）

```bash
python -m deployfix.packaging build                # 构建 + 干净环境自检（落 dist/build/engine/）
python -m deployfix.packaging build --zip          # 另外打成交付物 zip
python -m deployfix.packaging verify               # 自检既有包（默认找 dist/build/engine/）
python -m deployfix.packaging verify --dir <目录>   # 自检别处的包
```

**名字与落点（v0.56.44 命名标准，见 [client-packaging.md](../client-packaging.md) §2.1）**：

| | 路径 |
|---|---|
| 中间产物（可随时删） | `dist/build/engine/` |
| **交付物** | `dist/artifacts/deployfix-engine-<版本>.zip` |

引擎分发包**不带平台与架构**（`deployfix-engine-0.56.44.zip`）：它是纯 Python 包 +
依赖闭包，跟平台无关，一份就够（解释器由安装器/目标机提供）。`--out` 可显式覆盖中间产物目录。

产物结构：

```
dist/build/engine/            （--out 指到哪就是哪）
├── app/deployfix/…        本项目源码（不含 __pycache__）
├── site-packages/…        运行时依赖闭包（26 个包）
├── engine                 POSIX 启动器（sh，0755）
├── engine.cmd             Windows 启动器（CRLF）
└── bundle.json            清单：版本/Python 要求/包版本/文件数/体积/树哈希/自检结果
```

## 2. 三条设计纪律

1. **依赖闭包来自 `uv.lock`，不靠人肉列表**：从 `[[package]] name="deployfix"` 的 `dependencies`
   做传递闭包 —— **可选 extras 自然被排除**（与 v0.13.1 的"KB 减重"结论一致：
   默认包不含 `chromadb/fastembed/onnxruntime`）。实测 26 个包，`pytest`/`chromadb` 都不在包里。
2. **取文件以 `RECORD` 为准**：`.dist-info/RECORD` 列出了该包实际安装的每个文件（命名空间包、
   多顶层目录、数据文件都能覆盖），比"按包名猜目录"可靠；跳过 `__pycache__`/`*.pyc`/绝对路径/
   指向 `site-packages` 之外的脚本（`../../../bin/...`）/`RECORD` 自身（避免哈希自指）。
3. **构建完必须自检**：在**干净环境**（`env -i` 式的显式环境：不带 `VIRTUAL_ENV`、不继承
   `PYTHONPATH`、`PYTHONNOUSERSITE=1`）里跑 `python -m deployfix version`。自检不过 → 报错，
   宁可不产出，也不要给用户一个"装上去跑不起来"的包。

## 3. 实测（本机 WSL，v0.14.2 引擎）

```
$ python -m deployfix.packaging build --out /tmp/engine-bundle --zip
✓ 分发包已生成：/tmp/engine-bundle
  版本 0.14.2｜依赖 26 个包｜1242 文件｜20.1 MB
  树哈希 b0566dce04934929…｜自检：妙手（DeployFix）v0.14.2
✓ zip：/tmp/engine-bundle.zip
```

> 不写 `--out` 时落点是 `dist/build/engine/`，`--zip` 的交付物是
> `dist/artifacts/deployfix-engine-<版本>.zip`（v0.56.44 标准；上面这条是当次的临时目录）。

自检之外，还做了**干净环境端到端**（解压到别处 → `env -i` 运行，不继承开发 venv）：

```
=== zip 是否记录了可执行位 ===   engine 权限位: 0o755  ✅
=== 干净环境 version   ===       妙手（DeployFix）v0.14.2
=== 干净环境 setup     ===       ⚠ LLM（只有 Ollama 兜底） / ✔ 容器后端 docker 29.7.2
=== 干净环境起真引擎   ===       ✓ 引擎已就绪 http://127.0.0.1:8988（pid 182468，v0.14.2）
                                health → {'ok': True, 'version': '0.14.2', 'protocol': 1}
                                capabilities → protocol 1｜forms.compose True｜container docker
                                ✓ 引擎已停止
=== 体积对比 ===                分发包 ~24MB ｜ 开发 venv 401MB
```

**踩过的坑（已修 + 有回归测试）**：`ZipFile.write` 默认不写 Unix 权限位 → 解压后
`engine: Permission denied`。现在 `zip_bundle` 自己构造 `ZipInfo` 并设置 `external_attr`，
测试断言 zip 里 `engine` 的权限位含 `0o111`。

## 4. 与安装器/远程 agent 的关系

| 消费方 | 怎么用 |
|---|---|
| Windows 安装器（P1） | 把分发包落到 `%LOCALAPPDATA%\DeployFix\`；再用 `uv` 自举一份 CPython 作为运行时（`DEPLOYFIX_PYTHON` 指向它）；**免管理员** |
| 远程 agent（P2） | 把这个 zip 推到目标机的 `~/.deployfix/`，解压后 `./engine agent --stdio`；用 `bundle.json` 的 `tree_sha256` 校验完整性 |
| 客户端壳 | 只用 `engine start/stop/status`（P0 已就绪），不管包里是什么 |

**运行时从哪来**（两条路，安装器负责）：
① 目标机已有 Python ≥3.10 → 直接用（启动器会自动找 `python3`/`python`，或读 `DEPLOYFIX_PYTHON`）；
② 没有 → 安装器用 `uv python install` 拉一份独立 CPython（需网络一次），拷进安装目录并设 `DEPLOYFIX_PYTHON`。

## 5. 边界与已知限制

- **不含运行时**：包里是"代码 + 依赖"，Python 解释器由安装器提供（这样才能同时覆盖"用户已有 Python"
  与"完全没有"两种情况，且避免把 30MB 解释器塞进每个平台的包）；
- **不含可选向量依赖**：要向量检索时用户显式 `pip install 'deployfix[vector]'` 或安装器加装
  （与"默认纯 BM25"的产品决策一致）；
- **构建目前离线可用**：从**当前 venv** 取文件（`_current_site_packages()`），所以构建机的 venv
  必须是 `uv sync` 后的干净状态；CI 上应"先 `uv sync` 再 build"；
- 首次运行会在包里写 `__pycache__`（更快启动）；若安装目录只读，Python 会静默跳过，不影响功能。
