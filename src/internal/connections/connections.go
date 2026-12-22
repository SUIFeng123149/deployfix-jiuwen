// Package connections 是「连接管理」的行为等价迁移（`src/deployfix/connections.py` 的第一片）：
// **目标注册表 + 凭据引用 + 健康检查 + 能力维度合并 + 审批桥**。
//
// 背景：v0.14.5 已经能把协议通道架到远端，但"有哪些目标、谁还活着、掉线了怎么接着看"这层一直缺 ——
// 用户每远程一次都要重新手打 `user@host`，也没有地方承载"本机 + N 台服务器"的并行视图。
//
// 纪律（与参考实现一字不差）：
//
//  1. **凭据只引用不落盘**：注册表（`~/.deployfix/remotes.json`，**0600**）里只有 `identity`
//     （私钥路径）/`proxy_jump`/`agent` 标记；带密码的目标记 `password_ref = "keychain:deployfix/<name>"`，
//     真值在 OS 凭据库 —— 明文密码**明确不支持**（`AddRemote` 只会生成引用）。
//  2. **健康检查要能说人话**：把 ssh 的几种失败翻成"下一步怎么办"；私钥权限太松要在**连之前**
//     先收紧（v0.56.46：ssh 会直接拒用，报错却长得像"认证失败"）。
//  3. **补发不许造假**（`ResumeResult.Replayable=False` 时调用方要退回 transcript 回放）——
//     这一半要 `AgentChannel`，随下一轮（见 docs §11.9）。
package connections

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/remote"
	"deployfix/src/internal/secrets"
)

// 注册表常量（与参考实现一字不差）。
const (
	RegistryName   = "remotes.json"
	RegistrySchema = 1
	LocalName      = "local" // 本机在合并视图里的固定名字
)

// keychainPrefix 凭据引用的前缀（与 `internal/secrets` 的 `RefPrefix` 同源）。
const keychainPrefix = "keychain:"

// Error 注册表读写失败（消息可直接展示给用户）。
type Error struct{ Message string }

func (e *Error) Error() string { return e.Message }

func errorf(format string, args ...any) *Error {
	return &Error{Message: fmt.Sprintf(format, args...)}
}

// Credential 一个目标的凭据**引用**（不是凭据本身）。
//
//   - `Identity`：私钥路径（推荐；ssh 自己会用它）
//   - `UseAgent`：走 ssh-agent（推荐，本机不落任何东西）
//   - `PasswordRef`：`keychain:deployfix/<name>` —— 真值在 OS 凭据库
type Credential struct {
	Identity    string
	UseAgent    bool
	PasswordRef string
}

// NewCredential 造一个默认凭据（`use_agent=True` —— 数据类默认值，不是 Go 零值）。
func NewCredential() Credential { return Credential{UseAgent: true} }

// Kind 用哪种凭据（顺序：私钥 > 密码引用 > agent/none）。
func (c Credential) Kind() string {
	if c.Identity != "" {
		return "key"
	}
	if c.PasswordRef != "" {
		return "password-ref"
	}
	if c.UseAgent {
		return "agent"
	}
	return "none"
}

// ToDict 外部视图（键名与参考实现的 `to_dict()` 一致）。
func (c Credential) ToDict() map[string]any {
	return map[string]any{"identity": c.Identity, "use_agent": c.UseAgent,
		"password_ref": c.PasswordRef, "kind": c.Kind()}
}

// CredentialFromDict 读一条凭据（缺字段用默认值；`use_agent` 是**真值判定**）。
func CredentialFromDict(data map[string]any) Credential {
	out := NewCredential()
	out.Identity = asString(data["identity"])
	out.PasswordRef = asString(data["password_ref"])
	if value, ok := data["use_agent"]; ok {
		out.UseAgent = truthy(value)
	}
	return out
}

// PasswordRefFor 引用里默认的服务名（`keychain:deployfix/<name>`）。
func PasswordRefFor(name string) string { return keychainPrefix + "deployfix/" + name }

// Entry 注册表里的一台目标机。
type Entry struct {
	Name      string
	Host      string
	User      string
	Port      int
	Root      string
	Python    string
	ProxyJump string
	Credential
	Tags       []string
	Enabled    bool
	CreatedAt  string
	LastSeenAt string
	LastProbe  *pyjson.Object
}

// NewEntry 造一个带数据类默认值的条目（`python="python3"`、`enabled=True`）。
func NewEntry() Entry {
	return Entry{Python: "python3", Enabled: true, Tags: []string{}, LastProbe: pyjson.NewObject(),
		Credential: NewCredential()}
}

// EntryFromDict 读一条登记（字段强制转换与参考实现逐条对齐）。
func EntryFromDict(data map[string]any) (Entry, error) {
	out := NewEntry()
	out.Name = asString(data["name"])
	out.Host = asString(data["host"])
	out.User = asString(data["user"])
	port, err := asInt(data["port"])
	if err != nil {
		return Entry{}, err
	}
	out.Port = port
	out.Root = asString(data["root"])
	if python := asString(data["python"]); python != "" {
		out.Python = python
	}
	out.ProxyJump = asString(data["proxy_jump"])
	out.Credential = CredentialFromDict(asMap(data["credential"]))
	out.Tags = asStringList(data["tags"])
	if value, ok := data["enabled"]; ok {
		out.Enabled = truthy(value)
	}
	out.CreatedAt = asString(data["created_at"])
	out.LastSeenAt = asString(data["last_seen_at"])
	out.LastProbe = asObject(data["last_probe"])
	return out, nil
}

// ToDict 外部视图（22/12 个字段一个不少，键名与参考实现一致）。
func (e Entry) ToDict() map[string]any {
	tags := make([]any, 0, len(e.Tags))
	for _, tag := range e.Tags {
		tags = append(tags, tag)
	}
	return map[string]any{
		"name": e.Name, "host": e.Host, "user": e.User, "port": e.Port,
		"root": e.Root, "python": e.Python, "proxy_jump": e.ProxyJump,
		"credential": e.Credential.ToDict(), "tags": tags,
		"enabled": e.Enabled, "created_at": e.CreatedAt,
		"last_seen_at": e.LastSeenAt, "last_probe": e.LastProbe,
	}
}

// Spec `[user@]host[:port]`（重新登记/展示用；不含凭据）。
func (e Entry) Spec() string {
	text := e.Host
	if e.User != "" {
		text = e.User + "@" + e.Host
	}
	if e.Port != 0 {
		return text + ":" + itoa(e.Port)
	}
	return text
}

// Target 转成 `remote.Target`（协议层只认它）。
//
// `withSecret=true`：按 `password_ref` 去 OS 凭据库取真值（取不到就**不加**密码，
// 让密钥/agent 继续试 —— 认证路径要能优雅退化，失败原因由 `SecretStatus` 说清楚）。
func (e Entry) Target(withSecret bool, kc Keychain) remote.Target {
	secret := ""
	if withSecret && e.Credential.PasswordRef != "" {
		secret, _ = kc.GetRef(e.Credential.PasswordRef)
	}
	root := e.Root
	if root == "" {
		root = remote.DefaultRemoteRoot
	}
	python := e.Python
	if python == "" {
		python = "python3"
	}
	return remote.Target{Host: e.Host, User: e.User, Port: e.Port,
		Identity: e.Credential.Identity, ProxyJump: e.ProxyJump,
		Root: root, Python: python, AskpassSecret: secret}
}

// Label `名字（目标标签）`（展示用）。
func (e Entry) Label() string { return e.Name + "（" + e.Target(false, nil).Label() + "）" }

// SecretStatus 凭据现状（**绝不含秘密本身**）：用哪种方式、密码在不在凭据库里、取不到的原因。
func (e Entry) SecretStatus(kc Keychain) map[string]any {
	info := kc.Backend()
	status := map[string]any{
		"kind": e.Credential.Kind(), "ref": e.Credential.PasswordRef,
		"identity": credentialIdentityHint(e.Credential.Identity), "use_agent": e.Credential.UseAgent,
		"backend": info.ToDict(), "stored": false, "note": "",
	}
	if e.Credential.PasswordRef == "" {
		if e.Credential.Kind() != "password-ref" {
			status["note"] = "用私钥/ssh-agent（推荐）：ssh 自己会拿，本程序不碰秘密"
		}
		return status
	}
	if !info.Available {
		status["note"] = "密码已在注册表登记，但本机没有可用的凭据库（" + info.Detail +
			"）→ 取不到密码。改用密钥/ssh-agent，或先装上凭据库再 " +
			"`deployfix remote secret set <名字>`"
		return status
	}
	_, stored := kc.GetRef(e.Credential.PasswordRef)
	status["stored"] = stored
	if stored {
		status["note"] = ""
	} else {
		status["note"] = "注册表里有引用（" + e.Credential.PasswordRef + "），" +
			"但凭据库里没有真值：跑 `deployfix remote secret set <名字>` 存一次"
	}
	return status
}

// credentialIdentityHint 私钥路径的**对外形态**：只留末段，不带主目录布局（D16，v0.56.180）。
//
// 空串仍然是空串（「没登记私钥」要说得出）；非空则回 `…/id_ed25519` 的形状 ——
// 那个省略号就是「这里被收窄过」的提示。与 `ListRemotes` 的 v0.21.0 口径对齐：
// 同一份数据，两个接口不能一个遮一个不遮。
func credentialIdentityHint(identity string) string {
	if identity == "" {
		return ""
	}
	base := identity
	if index := strings.LastIndexAny(base, "/\\"); index >= 0 {
		base = base[index+1:]
	}
	if base == "" {
		return "（已登记）"
	}
	return "…/" + base
}

// NormalizeName 目标名：只留字母数字与 `-_."`，其余→`-`（名字要能当文件名/URL 片段用）。
//
// 注意 `isalnum()` 是 **Unicode** 语义：中文会被保留（金标用例 `chinese_is_alnum`）。
func NormalizeName(text string) (string, error) {
	cleaned := strings.Builder{}
	for _, char := range strings.TrimSpace(text) {
		if isAlnum(char) || char == '-' || char == '_' || char == '.' {
			cleaned.WriteRune(char)
		} else {
			cleaned.WriteByte('-')
		}
	}
	out := strings.Trim(cleaned.String(), "-.")
	if out == "" {
		return "", errorf("目标名不能为空（用 --name 指定，例：--name prod-web）")
	}
	return out, nil
}

// SuggestName 从 `user@host:port` 推一个默认名字（`prod-web.example.com:22` → `prod-web.example.com`）。
func SuggestName(spec string) (string, error) {
	target, err := remote.ParseTarget(spec)
	if err != nil {
		return NormalizeName(spec)
	}
	return NormalizeName(target.Host)
}

// ── 注册表 ───────────────────────────────────────────────────────────────────

// Options 对应参考实现的 `config=` / `environ=` 两个关键字参数。
type Options struct {
	// Config 配置对象（`{"home": ...}` 优先）。
	Config map[string]any
	// Environ 环境变量（`DEPLOYFIX_HOME` 覆盖）；nil → 用 Deps.Environ/os.Environ。
	Environ map[string]string
}

// Deps 这一层的注入点（生产用 `System()`）。
type Deps struct {
	// AppDir 数据目录（对应 `config.APP_DIR`）—— **调用时解析**（§10.4 第 18 条：
	// 导入期常量会让同一个进程里换 home 就报出陈旧路径）。
	AppDir func() string
	// Environ 当前环境（`os.environ`）。
	Environ func() map[string]string
	// Now 当前时间（`time.strftime("%Y-%m-%dT%H:%M:%SZ", gmtime())`）。
	Now func() time.Time
	// Monotonic 量耗时的时钟（对应 Python 的 `time.monotonic()`）—— 与 `Now` **分开**：
	// 金标把"时间戳"钉成固定串、把"耗时"钉成每次 +250ms，两者互不干扰。
	Monotonic func() time.Time
	// Probe 远端探测（`remote.probe`）；默认走 `remote.Probe` + `RemoteEnv`。
	Probe func(target remote.Target) (remote.ProbeResult, error)
	// RemoteEnv 默认探测用的注入点（runner/timeout）。
	RemoteEnv remote.Env
	// EnsurePrivateKey 私钥权限收紧（`secrets.ensure_private_key`）。
	EnsurePrivateKey func(path string) map[string]any
	// RegistryWarn 权限没核验住时的那句话（D10）；nil → 写 stderr。
	//
	// 不放进返回值：核验失败**不是**"没存上"（条目已经落了盘），把它当错误上抛会让
	// `remote add` 报错、用户重试时又撞「目标名已存在」—— 比不说更糟。
	RegistryWarn func(string)
	// HardenEnv 注册表权限收紧用的注入面（D10）；nil → `secrets.System()`。
	//
	// 单独一个口子是为了能在 Linux 上驱动 **Windows 分支**（真 `icacls` 只在那边有），
	// 从而让"没能确认"这条路径也有判据 —— 否则它又是一条只写在文档里的分支。
	HardenEnv func() secrets.Env
	// Keychain 凭据库。
	Keychain Keychain
	// OpenChannel 开一条远端协议通道（默认走 `remote.OpenChannel` + `RemoteEnv`）。
	OpenChannel func(target remote.Target) (Channel, error)
	// LocalCapabilities 本机能力表（`capabilities.build_capabilities` 的注入点）。
	LocalCapabilities func(config map[string]any) (map[string]any, error)
}

// System 生产用注入点。
func System() Deps {
	return Deps{AppDir: defaultAppDir, Environ: environMap, Now: time.Now,
		EnsurePrivateKey: systemEnsurePrivateKey}
}

// SystemWithLocalCapabilities 生产装配的**第二种形态**：把"本机能力表"也接上。
//
// 为什么单独一个函数（而不是直接写进 `System()`）：`LocalCapabilities` 的实现是
// `capabilities.Build` + 生产装配 `capabilities.System(...)`，而后者需要**引擎版本与数据目录**
// （Go 侧没有 `__version__` 那样的模块级常量）—— 那两个只有启动处知道，所以由调用方以闭包传进来。
//
// **不接就是静默的空表**：`LocalCapabilitiesOf` 在 `LocalCapabilities == nil` 时回 nil，
// 于是 `/api/v1/connections/capabilities` 的 `names` 会是空数组、`by_remote` 会是 `{}` ——
// 界面顶部那张"哪台能干什么"的表**永远没有本机那一列**，而 HTTP 层一切正常（§10.4 第 43 条：
// 装配缺口 = 最危险的"看似成功"）。所以另配 `TestSystemWithLocalCapabilitiesWiresLocalColumn`。
func SystemWithLocalCapabilities(build func(config map[string]any) (map[string]any, error)) Deps {
	deps := System()
	deps.LocalCapabilities = build
	return deps
}

// systemEnsurePrivateKey 生产实现：走 `internal/secrets` 的私钥权限收紧（POSIX 0600 / Windows ACL）。
//
// **这条装配漏了就是静默降级**（P1 第九包的真机验收抓到的：`EnsurePrivateKey` 为 nil 时
// 只有一个"看起来成功、其实什么都没做"的兜底 → 私钥一直松着，ssh 一直拒用）。
func systemEnsurePrivateKey(path string) map[string]any {
	return secrets.EnsurePrivateKey(path, secrets.System())
}

func (d Deps) appDir() string {
	if d.AppDir == nil {
		return defaultAppDir()
	}
	return d.AppDir()
}

func (d Deps) environ() map[string]string {
	if d.Environ != nil {
		return d.Environ()
	}
	return environMap()
}

func (d Deps) now() time.Time {
	if d.Now == nil {
		return time.Now()
	}
	return d.Now()
}

// monotonic 量耗时的时钟（对应 `time.monotonic()`）；没注入就跟 `Now` 同源。
func (d Deps) monotonic() time.Time {
	if d.Monotonic != nil {
		return d.Monotonic()
	}
	return d.now()
}

func (d Deps) stamp() string { return d.now().UTC().Format("2006-01-02T15:04:05Z") }

func (d Deps) probe() func(remote.Target) (remote.ProbeResult, error) {
	if d.Probe != nil {
		return d.Probe
	}
	env := d.RemoteEnv
	return func(target remote.Target) (remote.ProbeResult, error) {
		return remote.Probe(target, env)
	}
}

func (d Deps) ensurePrivateKey(path string) map[string]any {
	if d.EnsurePrivateKey == nil {
		return map[string]any{"ok": true, "changed": false, "message": ""}
	}
	return d.EnsurePrivateKey(path)
}

func (d Deps) keychain() Keychain {
	if d.Keychain != nil {
		return d.Keychain
	}
	return SystemKeychain()
}

// KeychainImpl 这一层**实际会用的**凭据库（`Deps.Keychain` 没注入 → 生产实现）。
// 真机验收要拿它看"这台机器上凭据库到底能不能用"。
func (d Deps) KeychainImpl() Keychain { return d.keychain() }

// RegistryPath `$DEPLOYFIX_HOME/remotes.json`。
func (d Deps) RegistryPath(opts Options) string {
	if home := asString(opts.Config["home"]); home != "" {
		return filepath.Join(expandUser(home), RegistryName)
	}
	environ := opts.Environ
	if environ == nil {
		environ = d.environ()
	}
	base := d.appDir()
	if override := environ["DEPLOYFIX_HOME"]; override != "" {
		base = expandUser(override)
	} else {
		base = expandUser(base)
	}
	return filepath.Join(base, RegistryName)
}

// LoadRegistry 读注册表（文件不存在 → 空表；损坏 → 抛可读错误，别静默丢用户配置）。
func (d Deps) LoadRegistry(opts Options) (map[string]Entry, error) {
	path := d.RegistryPath(opts)
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return map[string]Entry{}, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, errorf("注册表读取失败：%s —— %v", path, err)
	}
	data, err := decodeObject(raw)
	if err != nil {
		return nil, errorf("注册表读取失败：%s —— %v", path, err)
	}
	entries := map[string]Entry{}
	for _, item := range asMapList(data["remotes"]) {
		entry, err := EntryFromDict(item)
		if err != nil {
			return nil, errorf("注册表读取失败：%s —— %v", path, err)
		}
		if entry.Name != "" {
			entries[entry.Name] = entry
		}
	}
	return entries, nil
}

// OrderedDict 按**参考实现的声明序**输出这一条凭据（`asdict()` 的字段顺序是字节契约：
// `remotes.json` 两侧互读，键序不能随手改）。
func (c Credential) OrderedDict() *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("identity", c.Identity),
		pyjson.F("use_agent", c.UseAgent),
		pyjson.F("password_ref", c.PasswordRef),
		pyjson.F("kind", c.Kind()),
	)
}

// OrderedDict 按**参考实现的声明序**输出这一条登记。
func (e Entry) OrderedDict() *pyjson.Object {
	tags := make([]any, 0, len(e.Tags))
	for _, tag := range e.Tags {
		tags = append(tags, tag)
	}
	return pyjson.NewObjectFrom(
		pyjson.F("name", e.Name),
		pyjson.F("host", e.Host),
		pyjson.F("user", e.User),
		pyjson.F("port", e.Port),
		pyjson.F("root", e.Root),
		pyjson.F("python", e.Python),
		pyjson.F("proxy_jump", e.ProxyJump),
		pyjson.F("credential", e.Credential.OrderedDict()),
		pyjson.F("tags", tags),
		pyjson.F("enabled", e.Enabled),
		pyjson.F("created_at", e.CreatedAt),
		pyjson.F("last_seen_at", e.LastSeenAt),
		pyjson.F("last_probe", e.LastProbe),
	)
}

// SaveRegistry 写注册表（**只有本人可读**：里面有主机名/用户名/私钥路径，属于"环境情报"）。
//
// D10（SSH 审计，v0.56.180）修的是这里的三处"假承诺"：
//
//  1. 目录原来是 `0o777` —— 同机别的用户能列目录、能看见有哪些目标机；
//  2. 文件先按 `0o644` 建出来再 `Chmod(0600)` —— 中间有一个**可被读到**的窗口；
//  3. `os.Chmod` 在 **Windows 上只切只读位**，所以那边的 "0600" 从来没成立过。
//
// 现在：目录 `0o700`、文件以 `0o600` 直接创建（不经过 0644）、再用 `secrets.HardenFile`
// 走平台原生那一套（POSIX chmod / Windows icacls）并**核验**。核验不过不回滚写入
// （用户的登记不能丢），而是把结论写进返回的错误 —— 调用方据此如实告诉用户"存了，但没锁住"。
func (d Deps) SaveRegistry(entries map[string]Entry, opts Options) (string, error) {
	path := d.RegistryPath(opts)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return path, err
	}
	names := make([]string, 0, len(entries))
	for name := range entries {
		names = append(names, name)
	}
	sort.Strings(names)
	rows := make([]any, 0, len(names))
	for _, name := range names {
		rows = append(rows, entries[name].OrderedDict())
	}
	// 键序 = `{"schema", "updated_at", "remotes"}`（Python 的 dict 插入序），
	// 且 `ensure_ascii=False` + `indent=2` + **无尾换行** —— 与 `internal/registry` 同一套写法。
	payload := pyjson.NewObjectFrom(
		pyjson.F("schema", RegistrySchema),
		pyjson.F("updated_at", d.stamp()),
		pyjson.F("remotes", rows),
	)
	text, err := pyjson.Indent(payload, "  ")
	if err != nil {
		return path, err
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		return path, err
	}
	// HardenFile 是**平台原生**的那一套（Windows 上 Chmod 不算数，D10）；
	// 它第二返回值是"核验过"的证据，不是"调过 chmod"。
	//
	// 核验不过**不回滚写入**：用户的登记不能因为权限收不收得紧而丢掉（丢了他还得重敲一遍
	// 主机名与私钥路径）。改成**如实说一句**——写进 stderr，同时交给注入面（测试与
	// Web 层可以接管它）。"写了但没锁住"和"没写"是两件事，都不许说成成功。
	if mode, ok := secrets.HardenFile(path, d.secretsEnv()); !ok {
		note := "注册表已写入 " + path + "，但没能确认它只有你本人可读（" + mode +
			"）：同机其它用户可能看得到目标机列表与私钥路径。请手工执行：" + hardeningHint(path)
		if d.RegistryWarn != nil {
			d.RegistryWarn(note)
		} else {
			fmt.Fprintln(os.Stderr, "[connections] "+note)
		}
	}
	return path, nil
}

// hardeningHint 权限没收住时给的那句"下一步"（按平台给真命令，别给一句泛泛的"检查权限"）。
func hardeningHint(path string) string {
	if runtime.GOOS == "windows" {
		return `icacls "` + path + `" /inheritance:r /grant:r "%USERNAME%:F" /grant:r "SYSTEM:F" /grant:r "Administrators:F"`
	}
	return "chmod 600 " + path
}

// secretsEnv 权限收紧用的注入面（生产 = `secrets.System()`）。
//
// 单独抽一个方法是为了让测试能**造出"收不紧"这一档** —— Windows 分支在 Linux 上跑不了，
// 而"没能确认"这条路径必须有判据（否则又是一个只写在文档里的分支）。
func (d Deps) secretsEnv() secrets.Env {
	if d.HardenEnv != nil {
		return d.HardenEnv()
	}
	return secrets.System()
}

// AddRemote 登记一台目标机。`password` 只用于生成 keychain 引用（**明文拒绝落盘**）。
func (d Deps) AddRemote(spec string, add AddOptions, opts Options) (Entry, error) {
	root := add.Root
	if root == "" {
		root = remote.DefaultRemoteRoot
	}
	python := add.Python
	if python == "" {
		python = "python3"
	}
	target, err := remote.ParseTarget(spec)
	if err != nil {
		return Entry{}, err
	}
	target.Root = root
	target.Python = python
	entryName := ""
	if add.Name != "" {
		entryName, err = NormalizeName(add.Name)
		if err != nil {
			return Entry{}, err
		}
	} else {
		entryName, err = SuggestName(spec)
		if err != nil {
			return Entry{}, err
		}
	}
	entries, err := d.LoadRegistry(opts)
	if err != nil {
		return Entry{}, err
	}
	if _, exists := entries[entryName]; exists {
		return Entry{}, errorf("目标名已存在：%s（换 --name，或先 remove）", entryName)
	}
	credential := NewCredential()
	credential.Identity = add.Identity
	credential.UseAgent = add.Identity == ""
	if add.Password != "" {
		credential.PasswordRef = PasswordRefFor(entryName)
	}
	entry := NewEntry()
	entry.Name = entryName
	entry.Host = target.Host
	entry.User = target.User
	entry.Port = target.Port
	entry.Root = target.Root
	entry.Python = target.Python
	entry.ProxyJump = add.ProxyJump
	entry.Credential = credential
	entry.Tags = append([]string{}, add.Tags...)
	entry.CreatedAt = d.stamp()
	entries[entryName] = entry
	if _, err := d.SaveRegistry(entries, opts); err != nil {
		return Entry{}, err
	}
	return entry, nil
}

// AddOptions `AddRemote` 的可选参数（对应参考实现的关键字参数）。
type AddOptions struct {
	Name      string
	Root      string
	Python    string
	Identity  string
	ProxyJump string
	Tags      []string
	Password  string
}

// EnablePasswordCredential 把一台**已有**目标标记为"密码登录"：**只补上 keychain 引用**。
//
// 为什么不复用 `AddRemote`：那是"新增"，同名会拒 —— 而 `remote secret set` 的语义是
// "给已有目标补凭据引用"（v0.27.0 实测踩到）。已经是 password-ref 的就原样返回（幂等）。
func (d Deps) EnablePasswordCredential(name string, opts Options) (Entry, error) {
	entries, err := d.LoadRegistry(opts)
	if err != nil {
		return Entry{}, err
	}
	key, err := NormalizeName(name)
	if err != nil {
		return Entry{}, err
	}
	entry, ok := entries[key]
	if !ok {
		return Entry{}, errorf("没有这个目标：%s（先 `deployfix remote add`）", name)
	}
	if entry.Credential.PasswordRef == "" {
		entry.Credential.PasswordRef = PasswordRefFor(entry.Name)
		entries[key] = entry
		if _, err := d.SaveRegistry(entries, opts); err != nil {
			return Entry{}, err
		}
	}
	return entry, nil
}

// UpdateOptions `UpdateRemote` 的可选参数。
//
// **语义与参考实现逐条对齐**（这里最容易错）：`""` 默认的字段"没给就不动"（Go 用 `*` 区分
// "没给"与"显式清空"）；`Host/User/Python` 是"非空才动"（给空串 = 不动）。
type UpdateOptions struct {
	NewName     string
	Host        string
	User        string
	Python      string
	Port        *int
	Root        *string
	Identity    *string
	ProxyJump   *string
	Tags        *[]string
	Enabled     *bool
	PasswordRef *string
}

// UpdateRemote 改一台**已登记**目标（v0.56.43：用户报的「登记过后没有编辑功能」）。
//
// 返回 `(entry, notes)`；找不到目标 → 返回 `*Error`（人话）。
func (d Deps) UpdateRemote(name string, update UpdateOptions, opts Options) (Entry, []string, error) {
	entries, err := d.LoadRegistry(opts)
	if err != nil {
		return Entry{}, nil, err
	}
	key, err := NormalizeName(name)
	if err != nil {
		return Entry{}, nil, err
	}
	entry, ok := entries[key]
	if !ok {
		return Entry{}, nil, errorf("没有这个目标：%s。已登记：%s", name, knownNames(entries))
	}

	notes := []string{}
	oldRef := entry.Credential.PasswordRef
	addressBefore := [3]any{entry.Host, entry.User, entry.Port}
	targetKey := key
	if update.NewName != "" {
		targetKey, err = NormalizeName(update.NewName)
		if err != nil {
			return Entry{}, nil, err
		}
		if targetKey != key {
			if _, exists := entries[targetKey]; exists {
				return Entry{}, nil, errorf("目标名已存在：%s（换一个名字）", targetKey)
			}
		}
	}

	if strings.TrimSpace(update.Host) != "" {
		entry.Host = strings.TrimSpace(update.Host)
	}
	if strings.TrimSpace(update.User) != "" {
		entry.User = strings.TrimSpace(update.User)
	}
	if update.Port != nil {
		entry.Port = *update.Port
	}
	if update.Root != nil {
		entry.Root = *update.Root
	}
	if strings.TrimSpace(update.Python) != "" {
		entry.Python = strings.TrimSpace(update.Python)
	}
	if update.ProxyJump != nil {
		entry.ProxyJump = *update.ProxyJump
	}
	if update.Tags != nil {
		entry.Tags = append([]string{}, (*update.Tags)...)
	}
	if update.Enabled != nil {
		entry.Enabled = *update.Enabled
	}
	if update.Identity != nil {
		entry.Credential.Identity = *update.Identity
		entry.Credential.UseAgent = *update.Identity == ""
	}
	if update.PasswordRef != nil {
		entry.Credential.PasswordRef = *update.PasswordRef
	}

	// 改名：keychain 引用跟着搬（引用里嵌着名字），并把旧条目删掉
	if targetKey != key {
		if entry.Credential.PasswordRef != "" && update.PasswordRef == nil {
			entry.Credential.PasswordRef = PasswordRefFor(targetKey)
		}
		if oldRef != "" && entry.Credential.PasswordRef != oldRef {
			moved, why := d.MoveSecret(oldRef, entry.Credential.PasswordRef)
			if moved {
				notes = append(notes, "改名：凭据引用已迁移")
			} else {
				notes = append(notes, "改名：凭据没能迁移（"+why+"）")
			}
		}
		entry.Name = targetKey
		notes = append(notes, "已改名为 "+targetKey)
	}

	if entry.Host != addressBefore[0] || entry.User != addressBefore[1] || entry.Port != addressBefore[2] {
		entry.LastProbe = pyjson.NewObject()
		entry.LastSeenAt = ""
		notes = append(notes, "地址变了：上次探测结果已清空，请重新「测试连接」")
	}

	if targetKey != key {
		delete(entries, key)
	}
	entries[targetKey] = entry
	if _, err := d.SaveRegistry(entries, opts); err != nil {
		return Entry{}, nil, err
	}
	return entry, notes, nil
}

// MoveSecret 把旧引用下的密码搬到新引用（改名时用）；搬不动就如实返回原因，绝不假装成功。
func (d Deps) MoveSecret(oldRef, newRef string) (bool, string) {
	if oldRef == "" || newRef == "" {
		return false, "没有旧引用"
	}
	kc := d.keychain()
	secret, _ := kc.GetRef(oldRef)
	if secret == "" {
		return true, "旧凭据本来就是空的" // 没东西要搬 = 搬完了
	}
	service, account, ok := parseRef(newRef)
	if !ok {
		return false, "新引用格式不对"
	}
	if err := kc.SetSecret(account, secret, service); err != nil {
		return false, "写新凭据失败：" + err.Error()
	}
	if !kc.PurgeRef(oldRef) {
		return true, "新凭据已写入，但旧凭据没删掉"
	}
	return true, ""
}

// RemoveRemote 删掉一台目标（本来就没有 → false）。
func (d Deps) RemoveRemote(name string, opts Options) (bool, error) {
	entries, err := d.LoadRegistry(opts)
	if err != nil {
		return false, err
	}
	key, err := NormalizeName(name)
	if err != nil {
		return false, err
	}
	if _, ok := entries[key]; !ok {
		return false, nil
	}
	delete(entries, key)
	if _, err := d.SaveRegistry(entries, opts); err != nil {
		return false, err
	}
	return true, nil
}

// GetRemote 取一台已登记目标（找不到 → 人话错误，附"已登记的有哪些"）。
func (d Deps) GetRemote(name string, opts Options) (Entry, error) {
	entries, err := d.LoadRegistry(opts)
	if err != nil {
		return Entry{}, err
	}
	key, err := NormalizeName(name)
	if err != nil {
		return Entry{}, err
	}
	entry, ok := entries[key]
	if !ok {
		return Entry{}, errorf("没有这个目标：%s。已登记：%s", name, knownNames(entries))
	}
	return entry, nil
}

// UpdateProbe 把一次探测结果写回注册表（下次 `list` 不必再连）。
func (d Deps) UpdateProbe(name string, result remote.ProbeResult, opts Options) (Entry, error) {
	entries, err := d.LoadRegistry(opts)
	if err != nil {
		return Entry{}, err
	}
	key, err := NormalizeName(name)
	if err != nil {
		return Entry{}, err
	}
	entry, ok := entries[key]
	if !ok {
		return Entry{}, errorf("没有这个目标：%s", name)
	}
	entry.LastProbe = result.OrderedDict()
	if result.Reachable {
		entry.LastSeenAt = d.stamp()
	}
	entries[key] = entry
	if _, err := d.SaveRegistry(entries, opts); err != nil {
		return Entry{}, err
	}
	return entry, nil
}

// ProbeFromDict `remote.RemoteProbe` ↔ dict 的还原（注册表存的快照 → 探测结果对象）。
func ProbeFromDict(data map[string]any) remote.ProbeResult {
	return remote.ProbeResult{
		Reachable:        truthy(data["reachable"]),
		OSName:           asString(data["os"]),
		Arch:             asString(data["arch"]),
		Python:           asString(data["python"]),
		PythonVersion:    asString(data["python_version"]),
		Installed:        truthy(data["installed"]),
		InstalledVersion: asString(data["installed_version"]),
		Error:            asString(data["error"]),
	}
}

// LastProbeDetail 把 `last_probe` 里**已经存着**的远端事实压成一行（只给人读，不进任何 JSON 契约）。
//
// 为什么放在这一层而不是 CLI：`internal/cli` 有一条硬守卫（`TestLayerOwnsNoPrimitive`）
// 连 `"os"` 这种 import 字符串都不许出现，而这一层的 `Entry.LastProbe` 本来就是它自己的数据。
//
// 用途（v0.56.177，D14）：`remote doctor` 原来只印「上次可达 是/否」，而 OS/架构/python/
// 已装引擎版本**一直存在 `remotes.json` 里** —— 用户为了确认「远端到底装没装引擎」还得再 probe 一次。
func (e Entry) LastProbeDetail() string {
	if e.LastProbe == nil || len(e.LastProbe.Fields()) == 0 {
		return ""
	}
	value := func(name string) string {
		raw, ok := e.LastProbe.Get(name)
		if !ok {
			return ""
		}
		return pyStr(raw)
	}
	detail := ""
	if osName := value("os"); osName != "" {
		detail = osName
		if arch := value("arch"); arch != "" {
			detail += "/" + arch
		}
	}
	if python := value("python_version"); python != "" {
		if detail != "" {
			detail += "｜"
		}
		detail += "python " + python
	}
	installed := value("installed_version")
	installedRaw, _ := e.LastProbe.Get("installed")
	switch {
	case installed != "":
		detail += "｜已装引擎 " + installed
	case truthy(installedRaw):
		detail += "｜已装引擎（版本未知）"
	case detail != "":
		detail += "｜未装引擎"
	}
	return detail
}

// ListRemotes 给 UI/CLI 的目标清单（含上次探测快照与凭据种类，**不含任何密钥**）。
//
// **刻意不返回 `identity` 路径**（v0.21.0）：私钥路径会暴露用户主目录布局，
// 而 UI 只需要知道"这个目标用什么凭据"（`credential_kind`）。
func (d Deps) ListRemotes(opts Options) ([]map[string]any, error) {
	entries, err := d.LoadRegistry(opts)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for name := range entries {
		names = append(names, name)
	}
	sort.Strings(names)
	rows := make([]map[string]any, 0, len(names))
	for _, name := range names {
		entry := entries[name]
		port := entry.Port
		if port == 0 {
			port = 22
		}
		tags := make([]any, 0, len(entry.Tags))
		for _, tag := range entry.Tags {
			tags = append(tags, tag)
		}
		rows = append(rows, map[string]any{
			"name": entry.Name, "label": entry.Label(), "host": entry.Host,
			"user": entry.User, "port": port, "root": entry.Root,
			"tags": tags, "enabled": entry.Enabled,
			"credential_kind": entry.Credential.Kind(),
			"last_seen_at":    entry.LastSeenAt,
			"last_probe":      entry.LastProbe,
		})
	}
	return rows, nil
}

// knownNames "已登记的有哪些"（排序后用 `、` 连接；空表给一句人话）。
func knownNames(entries map[string]Entry) string {
	if len(entries) == 0 {
		return "（还没有任何目标）"
	}
	names := make([]string, 0, len(entries))
	for name := range entries {
		names = append(names, name)
	}
	sort.Strings(names)
	return strings.Join(names, "、")
}

// parseRef `keychain:<service>/<account>` → `(service, account, ok)`（与 keychain 半边同源）。
func parseRef(ref string) (string, string, bool) {
	text := strings.TrimSpace(ref)
	if !strings.HasPrefix(text, keychainPrefix) {
		return "", "", false
	}
	rest := text[len(keychainPrefix):]
	service, account, _ := strings.Cut(rest, "/")
	if service == "" || account == "" {
		return "", "", false
	}
	return service, account, true
}
