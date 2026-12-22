# 一键诊断包（`deployfix diag`）

> 状态：**内容核对到 v0.56.85**（首次落地 未标注）｜文档地图：[README.md](../README.md)
> **一句话：`deployfix diag` 把"排障所需的最小现场"打成一个 zip，用户点一下就发得出来；密钥一律脱敏。**
>
> **维护（改动时看这段）**：
> - 命令与五个开关的定义在 `src/internal/cli/tree.go` 的 `diag` 节点，命令体 `run_diag.go::commandDiag`；采集实现在 `src/internal/diag/diag.go`（`DefaultLogTailBytes = 200_000`、`DefaultSessions = 20`）；
> - ⚠ **新增采集项要同时改 §2 的清单**（清单是逐项对着 `diag.go` 的 collect 段核的）；
> - ⚠ **脱敏三道防线一层都不能少**：键名兜底 `isSecretKey` / 值形态 `secretValueRe` / 本轨加固 `tokenQueryValueRe`；
> - ⚠ 这个动作**不接受外部参数泄露**：`GET /api/v1/diagnostics` 的查询串只有 `selfcheck` / `sessions` / `anonymize` 三个参数（由 `src/internal/httpapi/wiring_test.go` 钉住）；
> - §2 的 13 KB 实测输出与 §3 的密钥条数计数是 **v0.14.2 年代的快照**（本轮没重跑）；要现状就自己跑一次 `deployfix diag`。

## 1. 用法

```bash
deployfix diag                       # 生成 deployfix-diag-<时间戳>.zip 到当前目录
deployfix diag --out ~/Desktop        # 指定输出目录
deployfix diag --selfcheck            # 额外收集部署前自检结论（较慢，多花十几秒）
deployfix diag --anonymize            # 抹掉路径里的用户名（对外分享前建议加）
deployfix diag --sessions 5           # 只收集最近 5 条会话摘要（默认 20）
deployfix diag --log-tail 500000      # 引擎日志收集尾部字节数（默认 200000 字节）
```

客户端壳走 HTTP：`GET /api/v1/diagnostics?selfcheck=false&sessions=20&anonymize=false`
（返回 JSON：`{meta, missing, files}`，壳可直接落盘成 zip 或上传给支持渠道）。

## 2. 包里有什么

| 文件 | 内容 | 边界 |
|---|---|---|
| `meta.json` | 版本 / `python` / 平台 / 生成时间 / 参数 | 路径中的用户名可 `--anonymize` 抹掉。**字段名 `python` 是冻结契约**（金标逐字节比对），它来自 `diag.Deps.RuntimeVersion`；⚠ **本轮核到的实况**（**在册缺口**，不是本页笔误）：引擎那条路只接了 `Version`（`src/internal/web/web.go:273`）⇒ `python` 会是默认值 `"unknown"`；CLI 那条路（`src/internal/cli/run_diag.go:63-66` 直接 `diag.System().Collect(…)`）两个字段都是默认值（`src/internal/diag/diag.go:304-305` 的 `"0.0.0"` / `"unknown"`）；只有真机验收程序自己填 `runtime.Version()`（`src/acceptance/diag/main.go:162`）。字段全集见 `diag.go:361-371` |
| `capabilities.json` | 能力表：能跑哪些形态、缺什么、容器后端、工具链、LLM 配置状态 | 本身不含密钥，仍过一遍脱敏 |
| `console.json` | 引擎进程的控制台状态（`engine_process` / `note`；窗口版产物"终端一直闪"那类问题的现场） | v0.39.0 起进包（`src/internal/diag/diag.go:382-391`） |
| `config.redacted.toml` | 你的配置原文 | **三道防线脱敏**（见下） |
| `engine.json` | 引擎连接信息（host/port/pid/版本） | **不含 token**（主动 `pop("token")`） |
| `engine.log` | 引擎日志尾部 | 默认最后 200000 字节，截断处有标记 |
| `toolchains.json` | 宿主工具链现状（`key` / `title` / `version` / `installed` / `host` / `shim` 六列） | — |
| `sessions.json` | 最近会话摘要（状态/时间/摘要/tokens） | **不含对话与命令全文** |
| `selfcheck.json` | 部署前自检结论（仅 `--selfcheck`） | 默认不收集（要跑 docker/端口探测）；**v0.56.71 起这一档是只读的**（`AutoFix: false`，不会改写你的工程文件；`src/internal/web/web.go:290`，守卫 `src/internal/web/diagnostics_readonly_internal_test.go`） |
| `manifest.json` | 文件清单 + 缺席项及原因 | 收包人先看这个 |
| `README.txt` | 给收包人看的说明 | — |

实测（本机，真配置；**快照 = v0.14.2 年代**，文件数/体积/缺席项都不是现状）：

```
$ deployfix diag --out /tmp/out --sessions 3
✓ 诊断包已生成：/tmp/out/deployfix-diag-20260910-092332.zip
7 个文件（约 13 KB）｜缺席 2 项：engine.json、selfcheck.json
  · 缺席 engine.json：引擎未运行（没有 engine.json）
  · 缺席 selfcheck.json：未启用（加 --selfcheck 收集）
```

## 3. 隐私：脱敏怎么做的（三道防线 + 实测）

1. **键名兜底**：`api_key` / `github_token` / `token` / `password` / `secret` / `access_key`
   （六个词，**子串**匹配；`src/internal/diag/diag.go:38` 的 `SecretKeys`）
   所在的行或字段 → `***`（值再短也兜得住）；**空值保持空**（收包人才能判断"根本没配"）。
2. **值形态**：任何字段里形如 `sk-…` / `sk_…` / `ghp_…` / `gho_…` / `ghu_…` / `ghs_…` /
   `github_pat_…` / `glpat-…` / `xoxb-…` 的字符串一律抹掉（即使出现在注释或自由文本里）。
3. **值形态（本轨加固，v0.56.85 复核：`src/internal/diag/diag.go:48-72` 的 `tokenQueryValueRe`）**：`token=<≥8 位 hex>` 的**值**抹成
   `token=***`（保留键名）。为什么要有它：引擎回环令牌是 32 位纯 hex，**没有前缀**可被第 2 条认出来；
   而界面 URL 把令牌放在查询串里（`…/?token=<32hex>`），于是 `engine.log` 会记下整条 ——
   而诊断包存在的意义就是**发给支持者**。规则刻意保守：只认 `token=` 后紧跟 ≥8 位 hex
   （`?token=abc` 这类短值两侧都不抹），也没有加 `Bearer` 一档（那个走请求头、日志不记）。
   逐条登记在 `src/testdata/golden/diag/allowed_differences.json` 的 `engine_log_url_token`。

实测验证（用真配置里的密钥反查整个包；**快照 = v0.14.2 年代**的计数）：

```
真配置里的密钥条数: 1
包内是否出现任何一条: ✅ 否
脱敏标记 '***' 出现次数: 3
```

另外：`engine.json` 会主动 `pop("token")`；会话只取摘要不取 transcript；
`engine.log` 的正文走的是**按值形态**那一道（第 2 / 3 条在这里生效，配置文件的**键名兜底**那一道
只作用于 `config.redacted.toml`）；`--anonymize` 把 `/home/<用户名>/…` 换成 `/home/<user>/…`。

## 4. 纪律（有测试钉住）

- **绝不打包密钥/token**：`tests/test_diagnostics.py::test_bundle_never_contains_secrets`
  （⚠ `tests/**` 现在测的是**已归档的参考实现**，要跑先 `bash python-reference/extract-in-repo.sh`）
  会把整包字节拼起来找密钥（含真配置形态的用例）—— 那一条守的是**冻结的 Python 实现**；
  Go 侧同一条纪律的判据是 `src/internal/diag/golden_test.go`（金标域 `diag`）加真机
  `src/acceptance/diag`（真配置 + 真日志 + 真 SQLite → 解包再扫一遍）与判别性探针
  `src/acceptance/diag/probe`（把加固规则摘掉，同一个 fixture 必须命中明文）；
- **永远产得出包**：任何一步失败（配置读不到、会话库锁住、能力探测炸了）都降级为
  `missing[{item, reason}]`，不抛异常 —— 用户点"导出诊断包"必须永远成功；
- **只读**：不写用户目录、不改配置、不装东西；唯一产物就是那个 zip。

## 5. 收包后怎么读（支持者视角）

1. `manifest.json` → 看缺了哪几项（例如 `engine.log` 缺席 = 引擎从未启动过）；
2. `capabilities.json` → `forms`（哪些形态可用）+ `capabilities_missing`（缺什么、怎么补）；
3. `config.redacted.toml` → 端口/路径/开关是否符合预期（**不含任何密钥**，所以可放心转发）；
4. `engine.log` 尾部 → 引擎起不来的第一现场（端口被占、依赖缺失、异常栈）；
5. `sessions.json` → 最近几次部署的状态与摘要，定位"卡在哪一步"。

## 6. 常见问题

| 问题 | 说明 |
|---|---|
| 包很小（几 KB） | 正常：只收现场快照，不含对话与命令全文 |
| `capabilities.json` 缺席 | 能力探测抛异常了（会在 `missing` 里给出异常类型）——这本身就是要修的问题 |
| 想连对话全文一起给 | 不建议（可能含项目敏感信息）；用 `deployfix report <session_id>` 生成单会话报告，人工过目后再发 |
| 引擎没运行过 | `engine.json`/`engine.log` 会缺席并说明原因，不影响其它内容 |
