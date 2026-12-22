# `cmd/deployfix-setup/payload/` —— 打进 `DeployFix-Setup.exe` 的载荷

这个目录被 `cmd/deployfix-setup/payload.go` 的 `//go:embed payload` **整个打进 exe**。

## 放什么

| 文件名 | 是什么 | 谁给的 |
|---|---|---|
| `deployfix-client-windows-x86_64-<版本>.zip` | **客户端产物（安装本体）** | `python -m deployfix.client_packaging build --windowed` |
| `deployfix-engine-<版本>.zip` | 引擎分发包（远程部署首次推送用） | `python -m deployfix.packaging build` |

两个 zip 都是**可选**的：`/S` 之外的产品路径只要求客户端那一份；一个 zip 都没有时编出来的
exe 仍然是一个**合法**的开发产物（`--selftest` 会把 `payload.embedded` 报成 `warn`，
安装时在「找不到内嵌产物」处**响亮**停下 —— 绝不假装装得动）。

## 怎么放（不要提交 zip）

```bash
# 构建脚本会自己拷进来、编完再删（见 _scratch/round_batch12/U/build_setup.sh）
cp /path/to/deployfix-client-windows-x86_64-0.56.55.zip cmd/deployfix-setup/payload/
GOOS=windows GOARCH=amd64 go build -ldflags '-H=windowsgui' -o dist/gobuild/DeployFix-Setup.exe ./cmd/deployfix-setup
```

**`*.zip` 不进版本库**（同目录的 `.gitignore` 挡着）：产物 zip 是几十 MB 的二进制，
该由构建步骤拷进来，而不是躺在 git 里。

## 认法（照参考实现的两条判据，别简化）

1. **先按我们的命名找**：`deployfix-client-*.zip` 优先，再退到任意 `*.zip`；
2. **再按内容确认**：zip 里必须有以 `DeployFix.exe` 结尾的条目。

第 ② 条是踩出来的：按 `*.zip` 排序抓到的第一份很可能**不是**我们的产物
（PyInstaller 的 `base_library.zip` 就是那一次的真凶），拿到它去装会得到一句
完全指不到病因的报错。判据在 `payload.go` 的 `FindEmbeddedClient` / `looksLikeClientPayload`，
`internal/install/win/payload.go` 把同一件事冻成了金标。
