// Package diag 是「一键诊断包」的行为等价迁移（`src/deployfix/diagnostics.py`，v0.14.2 / P1 交付物 7）：
// 把"排障需要的现场"打成一个可发送的 zip。
//
// **为什么要有它**：客户端产品最怕"用户说用不了，你这边什么都看不到"。安装包形态下没有 SSH、
// 没有远程日志，用户能提供的只有一句话。这个包把**诊断所需的最小集合**收集起来：
//
//	meta.json / capabilities.json / config.redacted.toml / engine.json + engine.log（尾部）/
//	toolchains.json / sessions.json / selfcheck.json（可选）/ README.txt
//
// **纪律（有金标钉住）**：**绝不打包密钥/token**（三道防线：按值形态抹 —— 含本轨加固的
// `token=<hex>` 一档，见 `tokenQueryValueRe` —— 加按**键名**逐行兜底，后者只作用于
// `config.redacted.toml` 那一路，与参考实现的分工一致）；
// 路径里的用户名可用 `--anonymize` 抹掉；所有收集步骤失败都降级成"该项缺席 + 原因"，
// 绝不因为某个文件读不到就产不出包。
package diag

import (
	"archive/zip"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"deployfix/src/internal/pyjson"
)

// 默认值与密钥词表（与参考实现一字不差）。
const (
	DefaultLogTailBytes = 200_000
	DefaultSessions     = 20
	Redacted            = "***"
)

// SecretKeys 敏感的键名（**子串**匹配：`access_key_id` 也中，`secretary` 也中 —— 照抄）。
var SecretKeys = []string{"api_key", "github_token", "token", "password", "secret", "access_key"}

// secretValueRe 形如 sk-xxx / ghp_xxx / github_pat_xxx 的值，无论出现在哪个字段都抹掉。
var secretValueRe = regexp.MustCompile(
	`\b(?:sk|ghp|gho|ghu|ghs|github_pat|xoxb|glpat)[-_][A-Za-z0-9_\-]{8,}\b`)

// tomlSecretLineRe TOML 行级兜底：`api_key = "…"` → `api_key = "***"`。
var tomlSecretLineRe = regexp.MustCompile(
	`(?im)^(\s*(?:` + strings.Join(SecretKeys, "|") + `)\s*=\s*)(.*)$`)

// tokenQueryValueRe **本轨有意加固**（参考实现同源缺陷，见 docs/dev/go-architecture.md §13.19
// 与 `testdata/golden/diag/allowed_differences.json`）：自由文本里 `token=<值>` 的**值**也抹掉。
//
// **为什么既有两道防线都漏**：`secretValueRe` 只认 `sk-`/`ghp_`/… 这类**前缀式**值形态，而引擎
// 回环 token 是 `secrets.token_hex(16)` = **32 位纯 hex**（`src/deployfix/engine.py:147`）——
// 没有任何前缀可认；`tomlSecretLineRe` 是**行级**规则，只用在 `config.redacted.toml` 那一路
// （`diagnostics.py:181`），`engine.log` 走的是 `scrub()`（`diagnostics.py:200`），压根不过它。
//
// **产品里它真的会出现**（取证，一手）：`src/deployfix/client.py:64` 的
// `ui_url()` 把 token 作为查询参数拼进 URL（`f"{base}/?token={token}"`），客户端壳用这个
// 地址打开界面；于是 uvicorn 的 access log 会把整条 URL 记进 `engine.log`：
//
//	INFO:     127.0.0.1:5765 - "GET /?token=<32hex> HTTP/1.1" 200 OK
//
// 本机真实 `~/.deployfix/engine/engine.log` 实测命中 **3 条**（同一形态；值与 `engine/token`
// 文件逐字节相同）；而诊断包**存在的意义就是发给支持者**（README 第 3 行）。
//
// **为什么保守**：只认 `token=` 后面**紧跟 ≥8 位 hex** 的值。产品里这一档的取值形态只有
// `token_hex` 一种（`engine.py:147` 是唯一生成点，`web/app.py:1229` 按值比对），所以
// **不需要**放宽成"任意非空白串"——那会误伤日志/文档里的普通 `token=abc` 文本。
// 也刻意**不加** `Bearer` 一档：产品里 `Authorization: Bearer`（`kb/ingest.py:49` /
// `llm/gateway.py:301` / `kb/search.py:80` / `rag/store.py:142`）走的是**请求头**，
// uvicorn access log 不记头，且那几个 key 的形态已被 `secretValueRe` 覆盖 —— 没有取证就不加。
// 替换文案保留键名（`token=***`），与既有 `***` 约定一致，且让人看得见"这里被抹过"。
var tokenQueryValueRe = regexp.MustCompile(`(?i)\btoken=[0-9A-Fa-f]{8,}\b`)

// README 给收包人看的"这是什么、怎么用"（逐字照抄参考实现；金标里钉 sha256）。
const README = `DeployFix 诊断包
=================

这是什么：由 ` + "`deployfix diag`" + ` 生成的现场快照，用于排查"装不上/部署失败/引擎起不来"。

请发给支持者时说明：① 你做了什么操作；② 期望结果；③ 实际结果（报错原文更好）。

内容：
- meta.json          版本 / Python / 平台 / 生成时间（--anonymize 时路径中的用户名已抹成 <user>）
- capabilities.json  本机能力表：能跑哪些部署形态、缺什么、容器后端、工具链、LLM 配置状态
- config.redacted.toml  你的配置（**所有密钥已替换为 *** **）
- engine.json        引擎连接信息（**不含 token**）
- engine.log         引擎日志尾部（默认最后 200KB）
- toolchains.json    宿主工具链现状（本机 / 用户级安装 / 容器兜底）
- sessions.json      最近会话摘要（状态/耗时/摘要；不含对话全文）
- selfcheck.json     部署前自检结论（仅在生成时加 --selfcheck）

隐私：不含 API key / GitHub token / 引擎 token / 会话对话全文；--anonymize 会进一步抹掉路径中的用户名。
`

// scrubValues 按**值形态**抹一遍自由文本（参考实现只跑 `_SECRET_VALUE_RE` 一条；
// Go 侧按本轨的有意加固多跑一条 `tokenQueryValueRe`，见它的注释）。
//
// **纯增益**：既有 `secretValueRe` 的判定与替换一字未改，只在它**之后**追加一层。
func scrubValues(text string) string {
	text = secretValueRe.ReplaceAllString(text, Redacted)
	return tokenQueryValueRe.ReplaceAllString(text, "token="+Redacted)
}

// RedactTomlText TOML 文本脱敏：先按值形态抹，再按**键名**逐行兜底（两道防线）。
func RedactTomlText(text string) string {
	text = scrubValues(text)
	return tomlSecretLineRe.ReplaceAllStringFunc(text, func(line string) string {
		groups := tomlSecretLineRe.FindStringSubmatch(line)
		if groups == nil {
			return line
		}
		value := strings.TrimSpace(groups[2])
		if value == `""` || value == "''" || value == "" {
			return groups[1] + `""`
		}
		return groups[1] + `"` + Redacted + `"`
	})
}

// Redact 递归脱敏：敏感键 → `***`；任何字段里像密钥的值 → `***`。
func Redact(value any) any {
	switch item := value.(type) {
	case map[string]any:
		out := map[string]any{}
		for key, entry := range item {
			if isSecretKey(key) {
				if isTruthy(entry) {
					out[key] = Redacted
				} else {
					out[key] = "" // 空值保持空（便于判断"没配"）
				}
				continue
			}
			out[key] = Redact(entry)
		}
		return out
	case *pyjson.Object:
		out := pyjson.NewObject()
		for _, field := range item.Fields() {
			if isSecretKey(field.Key) {
				if isTruthy(field.Value) {
					out.Set(field.Key, Redacted)
				} else {
					out.Set(field.Key, "")
				}
				continue
			}
			out.Set(field.Key, Redact(field.Value))
		}
		return out
	case []any:
		out := make([]any, 0, len(item))
		for _, entry := range item {
			out = append(out, Redact(entry))
		}
		return out
	case string:
		return scrubValues(item)
	}
	return value
}

// dropToken 去掉引擎连接信息里的 `token`（**token 绝不进包**），并保留字段顺序。
// 注意：Python 是 `payload.pop("token", None)` —— 键不在时也不报错。
func dropToken(value any) any {
	switch item := value.(type) {
	case nil:
		return nil
	case *pyjson.Object:
		out := pyjson.NewObject()
		for _, field := range item.Fields() {
			if field.Key == "token" {
				continue
			}
			out.Set(field.Key, field.Value)
		}
		return out
	case map[string]any:
		out := map[string]any{}
		for key, entry := range item {
			if key == "token" {
				continue
			}
			out[key] = entry
		}
		return out
	}
	return value
}

// AnonymizePaths 把绝对路径里的用户名替换成 `<user>`（默认用当前用户名）。
func AnonymizePaths(text, username string) string {
	if username == "" {
		return text
	}
	return strings.ReplaceAll(text, username, "<user>")
}

// TailBytes 读文件尾部（超过 limit 时带一行"省略前面 N 字节"的说明）。
func TailBytes(path string, limit int) (string, error) {
	if _, err := os.Stat(path); err != nil {
		return "", err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	if len(raw) <= limit {
		return decodeReplace(raw), nil
	}
	size := len(raw)
	window := raw[size-limit:]
	// Python 原文：`head = fh.read(200)` 从**截断点**开始读 200 字节，再 `head[:80]`；
	// 随后 `body = fh.read()` —— 文件指针已被 head 推走，所以 body 是**这 200 字节之后**
	// 的剩余部分（尾部不足 200 字节时 body 为空串）。这是参考实现的实际行为，照抄。
	headBytes := min(200, len(window))
	head := decodeReplace(window[:headBytes])
	runes := []rune(head)
	if len(runes) > 80 {
		runes = runes[:80]
	}
	body := decodeReplace(window[headBytes:])
	return fmt.Sprintf("…（省略前面 %d 字节）\n（截断点附近：%s…）\n%s",
		size-limit, string(runes), body), nil
}

// Bundle 收集结果：`Files` 是要写进 zip 的文本/字节；`Missing` 记录缺席项与原因。
type Bundle struct {
	Files   map[string][]byte
	Missing []map[string]string
	// Meta 包的元信息（**保序对象**：写进 manifest.json / meta.json 的是文本，字段顺序是契约）。
	Meta *pyjson.Object
}

// NewBundle 造一个空包。
func NewBundle() *Bundle {
	return &Bundle{Files: map[string][]byte{}, Missing: []map[string]string{},
		Meta: pyjson.NewObject()}
}

// AddText 放进一个文本文件。
func (b *Bundle) AddText(name, text string) { b.Files[name] = []byte(text) }

// AddJSON 放进一个 JSON 文件（`ensure_ascii=False, indent=2` —— 与参考实现同形）。
func (b *Bundle) AddJSON(name string, payload any) {
	text, err := pyjson.Indent(reflectToPyJSON(payload), "  ")
	if err != nil {
		text = fmt.Sprint(payload)
	}
	b.AddText(name, text)
}

// Skip 记一项缺席（**绝不因为某个文件读不到就产不出包**）。
func (b *Bundle) Skip(name, reason string) {
	b.Missing = append(b.Missing, map[string]string{"item": name, "reason": reason})
}

// Deps 这一层"读这台机器"的注入点（生产用 `System()`）。
type Deps struct {
	// Environ 当前环境（`DEPLOYFIX_HOME` 等）。
	Environ func() map[string]string
	// Now 当前时间（`datetime.now(timezone.utc)`）。
	Now func() time.Time
	// Version 引擎版本（`deployfix.__version__`）。
	Version string
	// RuntimeVersion 引擎跑在什么运行时上（对应 `sys.version.split()[0]`）。
	RuntimeVersion string
	// Platform 平台串（对应 `platform.platform()`）。
	Platform string
	// PlatformSystem / PlatformRelease 对应 `platform.system()` / `platform.release()`
	// （`_env_hint()` 用的是这两个，不是整串）。
	PlatformSystem  string
	PlatformRelease string
	// Executable 引擎自己的可执行文件路径（对应 `sys.executable`）。
	Executable string
	// Username 当前用户名（对应 `getpass.getuser()`）。
	Username string
	// AppDir 应用数据目录（对应被 patch 的 `config.APP_DIR`；nil → 按环境变量推）。
	AppDir func() string
	// ConfigPath 配置文件路径（对应被 patch 的 `config.CONFIG_FILE`；nil → 按环境变量推）。
	ConfigPath func() string
	// LoadConfig 读配置。
	LoadConfig func() map[string]any
	// BuildCaps 本机能力表（`capabilities.build_capabilities`）。
	// 返回 `any`：写进包里的文件是**文本**，字段顺序也是文本的一部分 ——
	// 要跟参考实现一字不差就得给 `*pyjson.Object`（map 会被按键排序）。
	BuildCaps func(cfg map[string]any) (any, error)
	// ConsoleState 引擎进程的控制台状态（`winhost.console_state()`）。
	ConsoleState func() any
	// EngineInfo 引擎连接信息（nil → 引擎没在跑）。
	EngineInfo func() any
	// EngineLogPath 引擎日志路径。
	EngineLogPath func() string
	// ListToolchains 宿主工具链现状。
	ListToolchains func(cfg map[string]any) (any, error)
	// ListSessions 最近会话摘要（不含 transcript）。
	ListSessions func(limit int) (any, error)
	// RunSelfcheck 部署前自检（可能很慢，默认不跑）。
	RunSelfcheck func(cfg map[string]any) (any, error)
}

// System 生产用注入点（能力表/工具链/会话/自检由引擎启动时接上）。
func System() Deps {
	return Deps{Environ: environMap, Now: time.Now, Version: "0.0.0",
		RuntimeVersion: "unknown", Platform: "unknown",
		LoadConfig: func() map[string]any { return map[string]any{} }}
}

// CollectOptions `Collect` 的可选参数。
type CollectOptions struct {
	Config        map[string]any
	WithSelfcheck bool
	Sessions      int
	LogTailBytes  int
	Anonymize     bool
}

// Collect 收集诊断现场（**只读**；任何一步失败都降级为 `missing`，不抛异常）。
func (d Deps) Collect(opts CollectOptions) *Bundle {
	cfg := opts.Config
	if cfg == nil {
		if d.LoadConfig != nil {
			cfg = d.LoadConfig()
		} else {
			cfg = map[string]any{}
		}
	}
	sessions := opts.Sessions
	if sessions == 0 {
		sessions = DefaultSessions
	}
	tail := opts.LogTailBytes
	if tail == 0 {
		tail = DefaultLogTailBytes
	}
	user := ""
	if opts.Anonymize {
		user = d.username()
	}
	scrub := func(text string) string {
		out := scrubValues(text)
		if opts.Anonymize {
			out = AnonymizePaths(out, user)
		}
		return out
	}
	scrubObj := func(payload any) any {
		out := Redact(payload)
		if opts.Anonymize {
			raw, err := pyjson.Serialize(out)
			if err == nil {
				out = decodeAny(AnonymizePaths(raw, user))
			}
		}
		return out
	}

	bundle := NewBundle()
	environ := d.environ()
	// ① meta（**字段顺序 = 参考实现 dict 字面量的顺序**：meta.json 是逐字节比对的契约）
	bundle.Meta = pyjson.NewObjectFrom(
		pyjson.F("generated_at", d.now().UTC().Format("2006-01-02T15:04:05Z")),
		pyjson.F("deployfix", d.Version),
		pyjson.F("python", d.RuntimeVersion),
		pyjson.F("platform", d.Platform),
		pyjson.F("executable", scrub(d.Executable)),
		pyjson.F("home", scrub(d.appDir(environ))),
		pyjson.F("anonymized", opts.Anonymize),
		pyjson.F("sessions_limit", sessions),
		pyjson.F("log_tail_bytes", tail),
	)

	// ② capabilities（本身不含密钥；仍然过一遍脱敏以防将来加字段）
	if d.BuildCaps == nil {
		bundle.Skip("capabilities.json", "<ERR>: 本机能力表未接线")
	} else if caps, err := d.BuildCaps(cfg); err != nil {
		bundle.Skip("capabilities.json", errorKind(err)+": "+err.Error())
	} else {
		bundle.AddJSON("capabilities.json", scrubObj(caps))
	}

	// ②.5 控制台状态（v0.39.0：窗口版产物里"终端一直闪"的那种问题）
	if d.ConsoleState == nil {
		bundle.Skip("console.json", "<ERR>: 控制台状态未接线")
	} else {
		bundle.AddJSON("console.json", scrubObj(map[string]any{
			"engine_process": d.ConsoleState(),
			"note": "has_console=false 且平台是 nt 时，控制台子进程（tasklist/netstat/sc/" +
				"powershell）会各弹一个终端窗口 —— 见 winhost.ensure_hidden_console()",
		}))
	}

	// ③ 用户配置（脱敏后）
	configPath := d.configPath(environ)
	if raw, err := os.ReadFile(configPath); err == nil {
		bundle.AddText("config.redacted.toml", scrub(RedactTomlText(string(raw))))
	} else if os.IsNotExist(err) {
		bundle.Skip("config.redacted.toml", "配置文件不存在（未跑 deployfix init）")
	} else {
		bundle.Skip("config.redacted.toml", errorKind(err)+": "+err.Error())
	}

	// ④ 引擎状态与日志尾部
	var info any
	if d.EngineInfo != nil {
		info = dropToken(d.EngineInfo())
	}
	if info != nil {
		bundle.AddJSON("engine.json", scrubObj(info))
	} else {
		bundle.Skip("engine.json", "引擎未运行（没有 engine.json）")
	}
	if d.EngineLogPath != nil {
		logPath := d.EngineLogPath()
		if _, err := os.Stat(logPath); err == nil {
			if text, err := TailBytes(logPath, tail); err == nil {
				bundle.AddText("engine.log", scrub(text))
			} else {
				bundle.Skip("engine.log", errorKind(err)+": "+err.Error())
			}
		} else {
			bundle.Skip("engine.log", "尚无引擎日志")
		}
	} else {
		bundle.Skip("engine.log", "尚无引擎日志")
	}

	// ⑤ 工具链现状
	if d.ListToolchains == nil {
		bundle.Skip("toolchains.json", "<ERR>: 工具链探测未接线")
	} else if rows, err := d.ListToolchains(cfg); err != nil {
		bundle.Skip("toolchains.json", errorKind(err)+": "+err.Error())
	} else {
		bundle.AddJSON("toolchains.json", scrubObj(rows))
	}

	// ⑥ 最近会话摘要（不含 transcript / 命令全文）
	if d.ListSessions == nil {
		bundle.Skip("sessions.json", "<ERR>: 会话库未接线")
	} else if rows, err := d.ListSessions(max(1, sessions)); err != nil {
		bundle.Skip("sessions.json", errorKind(err)+": "+err.Error())
	} else {
		bundle.AddJSON("sessions.json", scrubObj(rows))
	}

	// ⑦ 部署前自检（可选：要跑 docker/端口探测，慢）
	if opts.WithSelfcheck {
		if d.RunSelfcheck == nil {
			bundle.Skip("selfcheck.json", "<ERR>: 自检未接线")
		} else if report, err := d.RunSelfcheck(cfg); err != nil {
			bundle.Skip("selfcheck.json", errorKind(err)+": "+err.Error())
		} else {
			bundle.AddJSON("selfcheck.json", scrubObj(report))
		}
	} else {
		bundle.Skip("selfcheck.json", "未启用（加 --selfcheck 收集）")
	}

	bundle.AddJSON("meta.json", scrubObj(bundle.Meta))
	bundle.AddText("README.txt", README)
	return bundle
}

// WriteBundle 把收集结果写成 zip；返回 zip 路径（目录不存在则创建）。
func WriteBundle(bundle *Bundle, outDir, name string, now time.Time) (string, error) {
	if err := os.MkdirAll(outDir, 0o777); err != nil {
		return "", err
	}
	filename := name
	if filename == "" {
		filename = "deployfix-diag-" + now.UTC().Format("20060102-150405") + ".zip"
	}
	path := filepath.Join(outDir, filename)
	names := make([]string, 0, len(bundle.Files))
	for entry := range bundle.Files {
		names = append(names, entry)
	}
	sort.Strings(names)
	missing := make([]any, 0, len(bundle.Missing))
	for _, item := range bundle.Missing {
		missing = append(missing, pyjson.NewObjectFrom(
			pyjson.F("item", item["item"]), pyjson.F("reason", item["reason"])))
	}
	fileNames := make([]any, 0, len(names))
	for _, entry := range names {
		fileNames = append(fileNames, entry)
	}
	manifest := pyjson.NewObjectFrom(
		pyjson.F("meta", bundle.Meta),
		pyjson.F("files", fileNames),
		pyjson.F("missing", missing),
	)
	manifestText, err := pyjson.Indent(manifest, "  ")
	if err != nil {
		return "", err
	}
	handle, err := os.Create(path)
	if err != nil {
		return "", err
	}
	defer handle.Close()
	writer := zip.NewWriter(handle)
	for _, entry := range names {
		item, err := writer.Create(entry)
		if err != nil {
			return "", err
		}
		if _, err := item.Write(bundle.Files[entry]); err != nil {
			return "", err
		}
	}
	item, err := writer.Create("manifest.json")
	if err != nil {
		return "", err
	}
	if _, err := item.Write([]byte(manifestText)); err != nil {
		return "", err
	}
	if err := writer.Close(); err != nil {
		return "", err
	}
	return path, nil
}

// Summary 人类可读的一行摘要（CLI 打印用）。
func Summary(bundle *Bundle) string {
	size := 0
	for _, payload := range bundle.Files {
		size += len(payload)
	}
	parts := []string{fmt.Sprintf("%d 个文件（约 %d KB）", len(bundle.Files), size/1024)}
	if len(bundle.Missing) > 0 {
		items := []string{}
		for index, item := range bundle.Missing {
			if index >= 4 {
				break
			}
			items = append(items, item["item"])
		}
		parts = append(parts, fmt.Sprintf("缺席 %d 项：%s", len(bundle.Missing),
			strings.Join(items, "、")))
	}
	return strings.Join(parts, "｜")
}

// IsEmptyDir 目录是否为空（CLI 选择默认输出目录时用；读不了当成空）。
func IsEmptyDir(path string) bool {
	entries, err := os.ReadDir(path)
	if err != nil {
		return true
	}
	return len(entries) == 0
}
