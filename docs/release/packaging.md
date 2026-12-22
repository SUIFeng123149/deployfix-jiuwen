# 引擎分发包（`deployfix-engine-<版本>.zip`）

> 状态：**内容核对到 v0.56.85**（首次落地 未标注）｜文档地图：[README.md](../README.md)
> ⚠ **2026-10-13 补记**：`dist/artifacts/` 里引擎包的实况（§2）已按 v0.56.90 / v0.56.91 / v0.56.93 更新
> —— **未做全页逐条重核**，页眉版本号照实保留。
> **一句话：引擎分发包（`deployfix-engine-<版本>.zip`）是什么形状、怎么编出来、谁消费它。**
>
> **维护（改动时看这段）**：
> - ⚠ 这个包**就是 Go 单文件**（包里 `bundle.json` 的 `runtime: "go"`），形态判据在 `src/internal/install/gobundle.go`（`BundleForm.IsGo()` / `RuntimeKindGo` / `GoEngineExe`）；
> - 构建脚本 `_scratch/round_batch16/blockD/build_engine_release.sh`，**默认落 `dist/gobuild/`**；
> - ✅ **该脚本已跟上 2026-10-07 的布局变更**（`MODROOT=$REPO/src` + `cd "$MODROOT"`，见脚本头注释）：现在直接跑就能出包，落 `dist/gobuild/`；§2 仍保留等价手工命令（脚本坏了时有退路）；
> - 两个消费者：① 安装器铺到安装根（见 [installer.md](installer.md)）；② 远程首次推送（推到目标机 `~/.deployfix/`，见 [remote.md](../remote/remote.md)）；
> - 客户端产物（另一种 zip）见 [client-packaging.md](client-packaging.md)。

## 1. 现在这一份是什么

**Go 单文件引擎**：包里就是引擎自己，**目标机不需要 Python**。

```text
deployfix-engine-<版本>.zip
├── bundle.json    {schema, version, created_at, runtime: "go",
│                   entrypoints: {posix: "DeployFix", windows: "DeployFix.exe"},
│                   platforms:   {"linux-x86_64": "DeployFix", "windows-x86_64": "DeployFix.exe"},
│                   file_count, size_bytes, tree_sha256, verified}
├── DeployFix      POSIX 可执行文件本体（0755）
└── DeployFix.exe  Windows 那一份（**控制台子系统**，不是 windowsgui）
```

**三条硬口径**（每条都是一手实测换来的）：

1. **形态判据只有一条**：`bundle.json` 的 `runtime == "go"`（`internal/install/gobundle.go` 的
   `BundleForm.IsGo()`）—— **不许**按"包里有没有 exe"这种侧面事实判；
2. **两份二进制必须叫 `DeployFix` / `DeployFix.exe`**：`engine stop` 的 **pid 复用防护**按 cmdline
   里的 `deployfix` 认人，第一版命名成 `engine` 时 `acceptance/67` ④ 当场抓到
   **"装上停不掉、端口还留着"**；
3. **用 `cmd/deployfix-client`（产品入口）编**，不用裸 CLI —— 裸 CLI 不给闸门补缺省，
   `<engine> engine serve` 第一步就回"闸门未开"。

**名字里不带平台**（守 `D18`）：包里**同时**带 `linux-x86_64` + `windows-x86_64` 两份
⇒ 它仍然"与平台无关"（"内含各平台"那个意思）。目标是别的 OS/架构时**响亮回错**并点名
包里带了哪些平台。

## 2. 构建

```bash
# 在 WSL 里跑；--verify = 真起一次 / 真停一次（临时 DEPLOYFIX_HOME）
bash /mnt/d/.new_project/_scratch/round_batch16/blockD/build_engine_release.sh --verify
#   → dist/gobuild/deployfix-engine-<版本>.zip
```

> ✅ **脚本已于 2026-10-08 跟上布局变更**（`MODROOT=$REPO/src` + `cd "$MODROOT"`），上面这条命令**直接可跑**。
> 下面这段手工命令是**退路**（脚本坏了 / 想只编一份时用），不是必须：
> 2026-10-07 起 Go 模块根在 `src/`（`src/go.mod`），`cd "$REPO"` 再 `go build` 会报
> `go: cannot find main module` —— **`cd src` 是唯一实质差别**：
>
> ```bash
> WS=/mnt/d/.new_project; REPO=$WS/deployfix
> source $WS/_scratch/goenv.sh
> VER=$(sed -n 's/^version *= *"\(.*\)"/\1/p' $REPO/pyproject.toml | head -1)
> cd $REPO/src
> GOOS=linux   GOARCH=amd64 go build -trimpath -ldflags "-X main.version=$VER" -o /tmp/DeployFix     ./cmd/deployfix-client
> GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-X main.version=$VER" -o /tmp/DeployFix.exe ./cmd/deployfix-client
> # 再把这两个文件 + 写好的 bundle.json 打成 deployfix-engine-$VER.zip（条目名与 0755 权限位
> # 与 install.ExtractZip 的口径对齐；脚本 L61–106 那段 python3 就是干这个的）
> ```

`--verify` 那一步是**回填 `verified` 的前提**：跑 `<解压出来的 DeployFix> engine start` →
轮询 `/api/v1/health` == 200 → `engine stop` → 确认端口不再应答；**起得来且停得掉**才把
`bundle.json.verified` 改成 `true`（"没验过就不许说验过"）。
`bundle.json` 里 `verified` 的出厂值是 `false`（脚本 L91），只有 `--verify` 走完才回填 `true`。

## 3. 落点（三个目录别混）

| 目录 | 是什么 |
|---|---|
| `dist/gobuild/` | **Go 侧开发产物**（默认档落这里，`D52` ④；`D54` ② 说它继续存"开发产物"） |
| `dist/artifacts/` | **交付物**：正式档才按标准名写进去（`deployfix-engine-<版本>.zip`） |
| `dist/build/` | **中间产物**（随时可删；Python 时代的 `engine/` 目录曾在这里；**2026-10-08 现场 `ls` 是空的/不存在**） |

> ⚠ `dist/artifacts/` 里现在（**2026-10-13 v0.56.93 正式档之后**）的引擎包是
> `deployfix-engine-0.56.93.zip`，与另外五件（两个平台客户端 zip / Go 单文件安装器 /
> `.deb` / AppImage）同版本、共 **15 个文件**。
> > **2026-10-08 那次的实况**（历史）：那里**只有一份引擎包** `deployfix-engine-0.56.61.zip`，
> > Python 时代留下的只有 `.deb` / `.AppImage` 两件。
> > 那两件**已由 2026-10-13 的 prune 删除**，备份在仓库外 `python-backup-0.56.61/`（`D52`）。

## 4. 安装 / 推送怎么用它

- **本地安装**：`src/internal/install` 解包 → 按 `platforms` 找本平台那一份 → 本地启动器模板
  （Go 形态专属的 `EngineLauncherSHGo` / `EngineLauncherCMDGo`，正文在
  `src/internal/install/texts.go` L134/L141，取值在 `src/internal/install/installer.go` L651/L661）
  → 装后自检（跑 `<root>/.../DeployFix version`）→ 失败回滚。
  `install.json` 里多一格 `runtime_kind: "go"`（`src/internal/install/gobundle.go` 的 `RuntimeKindGo`）。
  见 [installer.md](installer.md) §3。
- **远程首推**：Go 形态在 **`probe.Python == ""` 那道 `blocked` 之前**分叉 —— 推两个文件
  （`<root>/DeployFix` + `<root>/bundle.json`）+ `chmod +x` + 自检 `<root>/DeployFix version`，
  **不需要 Python、也不解压**（`D56` ⑤；判据在 `src/internal/remote/bootstrap.go` L69–87，
  实现在同文件 `pushGoBundleFiles`，回归 `src/internal/remote/gobundle_test.go`）。
  Python 形态的包仍走"远端 `python -m zipfile -e` 解压 + 自检 `<root>/engine version`"那条老路
  （同一文件 L88–97）。

## 5. 边界与已知限制

- **只带 `linux-x86_64` + `windows-x86_64`**（构建机能交叉编的只有这两个）；
- **`DeployFix.exe` 是控制台子系统**：引擎是命令行工具，`version` / `--help` 的输出要看得见
  （客户端 zip 里那个 exe 才是 GUI 子系统，两者别混）；
- **`verified` 默认是 `false`**：不跑 `--verify` 编出来的包不会自称验过；
- **两种形态在同一条 `install` 逻辑下共存**，判据就是 `bundle.json.runtime`
  （`src/internal/install/gobundle.go` 的 `BundleForm.IsGo()`）——
  Python 参考实现那份按 `D52` 归档在 `python-reference/`、一个字节都没改。
