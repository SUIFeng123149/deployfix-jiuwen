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

const (
	DefaultLogTailBytes = 200_000
	DefaultSessions     = 20
	Redacted            = "***"
)

var SecretKeys = []string{"api_key", "github_token", "token", "password", "secret", "access_key"}

// secretValueRe 形如 sk-xxx / ghp_xxx / github_pat_xxx 的值，无论出现在哪个字段都抹掉。
var secretValueRe = regexp.MustCompile(
	`\b(?:sk|ghp|gho|ghu|ghs|github_pat|xoxb|glpat)[-_][A-Za-z0-9_\-]{8,}\b`)

var tomlSecretLineRe = regexp.MustCompile(
	`(?im)^(\s*(?:` + strings.Join(SecretKeys, "|") + `)\s*=\s*)(.*)$`)

var tokenQueryValueRe = regexp.MustCompile(`(?i)\btoken=[0-9A-Fa-f]{8,}\b`)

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

func scrubValues(text string) string {
	text = secretValueRe.ReplaceAllString(text, Redacted)
	return tokenQueryValueRe.ReplaceAllString(text, "token="+Redacted)
}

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
	Meta    *pyjson.Object
}

// NewBundle 造一个空包。
func NewBundle() *Bundle {
	return &Bundle{Files: map[string][]byte{}, Missing: []map[string]string{},
		Meta: pyjson.NewObject()}
}

// AddText 放进一个文本文件。
func (b *Bundle) AddText(name, text string) { b.Files[name] = []byte(text) }

func (b *Bundle) AddJSON(name string, payload any) {
	text, err := pyjson.Indent(reflectToPyJSON(payload), "  ")
	if err != nil {
		text = fmt.Sprint(payload)
	}
	b.AddText(name, text)
}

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
	Username   string
	AppDir     func() string
	ConfigPath func() string
	// LoadConfig 读配置。
	LoadConfig func() map[string]any
	BuildCaps  func(cfg map[string]any) (any, error)
	// ConsoleState 引擎进程的控制台状态（`winhost.console_state()`）。
	ConsoleState func() any
	EngineInfo   func() any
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

	if d.BuildCaps == nil {
		bundle.Skip("capabilities.json", "<ERR>: 本机能力表未接线")
	} else if caps, err := d.BuildCaps(cfg); err != nil {
		bundle.Skip("capabilities.json", errorKind(err)+": "+err.Error())
	} else {
		bundle.AddJSON("capabilities.json", scrubObj(caps))
	}

	if d.ConsoleState == nil {
		bundle.Skip("console.json", "<ERR>: 控制台状态未接线")
	} else {
		bundle.AddJSON("console.json", scrubObj(map[string]any{
			"engine_process": d.ConsoleState(),
			"note": "has_console=false 且平台是 nt 时，控制台子进程（tasklist/netstat/sc/" +
				"powershell）会各弹一个终端窗口 —— 见 winhost.ensure_hidden_console()",
		}))
	}

	configPath := d.configPath(environ)
	if raw, err := os.ReadFile(configPath); err == nil {
		bundle.AddText("config.redacted.toml", scrub(RedactTomlText(string(raw))))
	} else if os.IsNotExist(err) {
		bundle.Skip("config.redacted.toml", "配置文件不存在（未跑 deployfix init）")
	} else {
		bundle.Skip("config.redacted.toml", errorKind(err)+": "+err.Error())
	}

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
