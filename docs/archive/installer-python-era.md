# 归档：`installer.md` 的 Python 时代内容（截至 v0.56.44 前后）

> 归档时间：2026-09-29 ｜ 归档来源：`docs/installer.md` ｜ 现行文档：[docs/client-install.md](../client-install.md)、[docs/client-packaging.md](../client-packaging.md)
> 归档原因：这一层是 **PyInstaller 时代**的"引擎分发包 + 自举 CPython"安装逻辑（`python -m deployfix.installer`）。发行链换 Go 之后（`D54`/`D55`/`D56`）：安装器是 `cmd/deployfix-setup` 产的 **Go 单文件**、载荷是 **Go 客户端 zip**、引擎包是 **Go 单文件**，**不再需要 `uv python install` / `DEPLOYFIX_PYTHON`**。
> 说明：本文件只作历史留档，**不再随代码更新**；Python 版按 `DECISIONS` `D52` 仍作为保留备份（`src/deployfix/installer.py` 一个字节都没动），只是不再进发行链。
> 整理口径：原 `docs/installer.md` 的**正文全在这里**（标题已降一级、指向同级活文档的相对链接已改成 `../`）。**五条纪律本身仍然成立** —— 它们已逐条落在 Go 的 `internal/install` 上（活文档里说的是同一份纪律的 Go 落点）。

---

## 1. 用法

```bash
# 安装（免管理员；缺省装到当前平台的用户目录）
# 引擎分发包的交付物名见 packaging.md / client-packaging.md §2.1（老路径 dist/engine.zip 仍认）
python -m deployfix.installer install --bundle dist/artifacts/deployfix-engine-<版本>.zip
python -m deployfix.installer install --bundle dist/build/engine --root /custom/dir  # 指定目录
python -m deployfix.installer install --bundle dist/artifacts/deployfix-engine-<版本>.zip --from-uv
python -m deployfix.installer install --bundle dist/artifacts/deployfix-engine-<版本>.zip --dry-run

python -m deployfix.installer status        # 装了没 / 版本 / 运行时 / 文件缺失与被改动
python -m deployfix.installer verify        # 干净环境跑一次 engine version（装完是否真能用）
python -m deployfix.installer uninstall     # 卸载（保留数据目录）
python -m deployfix.installer uninstall --purge   # 连数据目录一起删
```

安装根目录（免管理员位置，`DEPLOYFIX_INSTALL_ROOT` 可覆盖）：

| 平台 | 默认位置 |
|---|---|
| Windows | `%LOCALAPPDATA%\DeployFix` |
| macOS | `~/Library/Application Support/DeployFix` |
| Linux | `~/.local/share/deployfix`（尊重 `XDG_DATA_HOME`） |

安装后的目录：

```
<root>/
├── engine/            分发包内容（app/ + site-packages/ + engine 启动器）
├── deployfix          用户可见入口（Windows 下是 DeployFix.cmd）
├── uninstall.sh       卸载脚本（等价于 installer uninstall --root <root>）
├── README.txt         给用户看的说明（含"怎么加 PATH"的手动命令）
└── install.json       安装清单：版本/运行时/每个文件的 sha256/数据目录/bundle 树哈希
```

## 2. 五条纪律（都有测试钉住）

| # | 纪律 | 为什么 | 测试 |
|---|---|---|---|
| 1 | **不越界写**：拒绝 `--root /usr`、`/opt`、`/etc`、`C:\Program Files`…，也拒绝过浅的根（`/`） | 那些位置需要管理员，正是"免管理员"要绕开的 | `test_refuses_system_paths` |
| 2 | **不动用户环境**：不写 PATH、不改 shell 启动文件、不写注册表 | 改 PATH 是安装器最容易把用户机器搞坏的动作（`setx` 还有 1024 字符截断坑）；README 里给手动命令，由用户自己决定 | `test_install_directory_bundle`（README 含 PATH 说明）、代码注释 |
| 3 | **不删用户数据**：卸载默认只删安装目录；`~/.deployfix`（会话/知识库/配置）要 `--purge` 才动 | 用户跑过的会话与沉淀的案例是资产 | `test_uninstall_keeps_data_and_is_idempotent`、`test_uninstall_purge_removes_data` |
| 4 | **装什么记什么**：`install.json` 记录每个文件的 sha256；卸载按清单核对，**被用户改过的文件默认保留并告警**；非空且无清单的目录拒绝安装（要 `--force`） | 卸载不能变成"删你没装的东西" | `test_uninstall_refuses_modified_files_without_force`、`test_install_rejects_foreign_directory`、`test_status_reports_missing_and_changed` |
| 5 | **装完必须验**：用安装后的运行时在**干净环境**跑 `engine version`；验不过**回滚**（删掉本次写入） | 不给用户留半成品 —— 装完不能用比装不上更糟 | `test_install_rolls_back_on_verify_failure`、`test_verify_install_reports_usable` |

另外：zip 解压**手工还原权限位**（Python 的 `extractall` 不还原 Unix 权限，v0.14.3 踩过），
并拒绝 zip-slip 路径（`../escape.txt`）。

## 3. 实测（本机 WSL，真实分发包 v0.14.3）

```
=== 真实安装（免管理员：全部写入 /tmp/df-install）===
  分发包：/tmp/df-engine-v0143.zip
  安装到：/tmp/df-install
  运行时：/…/.venv/bin/python3.10
  数据目录（不动）：/tmp/df-data-installed
  ✓ 安装自检通过：妙手（DeployFix）v0.14.3
  ✓ 已安装到 /tmp/df-install（1247 个文件，20.1 MB）

=== 安装状态 ===  installed: True  version: 0.14.3  runtime_ok: True  healthy: True
                  missing: []  changed: []

=== 用安装后的入口跑引擎（env -i，无 venv、无继承 PYTHONPATH）===
  妙手（DeployFix）v0.14.3
  协议面: http://127.0.0.1:8988/api/v1/capabilities
  health → {'ok': True, 'version': '0.14.3', 'protocol': 1}
  ✓ 引擎已停止

=== 卸载（默认保留数据目录）===  ✅ 安装目录已删  ✅ 数据目录仍在
=== 再装 + --purge ===           ✅ 数据目录已随 --purge 删除
```

## 4. 运行时从哪来（安装器的第二个必答题）

`install` 会按顺序找：`--runtime` → `$DEPLOYFIX_PYTHON` → `python3.12/3.11/3.10/3` → 当前解释器，
并要求 **≥3.10**（跑一次 `import sys; print(version)` 验证）。三条出路写在错误信息里：

1. 机器上已有 Python → 自动用（上面的顺序）；
2. `--runtime /path/to/python` 显式指定；
3. `--from-uv` → `uv python install 3.12` 自举一份独立 CPython（**需联网一次**，装在 uv 的托管目录，
   我们只在 `install.json` 里记路径，省 60MB 拷贝）。

> 注意：直接从"装在某 venv 里"的环境运行安装器时，它会把**那个 venv 的 Python**记为运行时
> （上表实测就是）。发布用的安装包应显式传 `--from-uv` 或捆绑运行时；`status` 会报 `runtime_ok`
> 供客户端壳在运行时缺失时提示重装。

## 5. 与客户端壳的关系（P1 剩余）

壳要做的只有三件：① 把安装器逻辑包成平台安装包（Windows `.exe`/MSI 包装、macOS `.pkg`）；
② 生成用户可见入口（开始菜单/桌面快捷方式 → `<root>/DeployFix.cmd`）；③ 调 `installer verify`
做安装后自检并把结果展示给用户。**这三件都不改引擎、不改协议**（P0 的冻结契约在这里再次生效）。

## 6. 已知边界

- **不含签名**：`SmartScreen`/`Gatekeeper` 的拦截要靠代码签名解决（外部依赖，见
  [client-roadmap.md](../client-roadmap.md) §3.1 第 8 项）；
- **不改 PATH**：全局可用需要用户手动加（README 给了命令）——这是有意的取舍；
- **这条 install 已被更新器复用**（v0.34.0）：`update --download --apply` 就是
  "摊开新包 → 先验 → 旧目录改名挪走 → 调这条 install 铺进来 → 验版本 → 失败回滚"，
  见 [release.md](../release.md) §5；
- **卸载不删 uv 托管的运行时**（可能被多个安装共享）：只删我们自己的目录与 `--purge` 的数据目录。
