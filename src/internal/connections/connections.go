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

type Credential struct {
	Identity    string
	UseAgent    bool
	PasswordRef string
}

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

func (c Credential) ToDict() map[string]any {
	return map[string]any{"identity": c.Identity, "use_agent": c.UseAgent,
		"password_ref": c.PasswordRef, "kind": c.Kind()}
}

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

func SuggestName(spec string) (string, error) {
	target, err := remote.ParseTarget(spec)
	if err != nil {
		return NormalizeName(spec)
	}
	return NormalizeName(target.Host)
}

// ── 注册表 ───────────────────────────────────────────────────────────────────

type Options struct {
	// Config 配置对象（`{"home": ...}` 优先）。
	Config  map[string]any
	Environ map[string]string
}

// Deps 这一层的注入点（生产用 `System()`）。
type Deps struct {
	AppDir func() string
	// Environ 当前环境（`os.environ`）。
	Environ func() map[string]string
	// Now 当前时间（`time.strftime("%Y-%m-%dT%H:%M:%SZ", gmtime())`）。
	Now       func() time.Time
	Monotonic func() time.Time
	// Probe 远端探测（`remote.probe`）；默认走 `remote.Probe` + `RemoteEnv`。
	Probe func(target remote.Target) (remote.ProbeResult, error)
	// RemoteEnv 默认探测用的注入点（runner/timeout）。
	RemoteEnv remote.Env
	// EnsurePrivateKey 私钥权限收紧（`secrets.ensure_private_key`）。
	EnsurePrivateKey func(path string) map[string]any
	RegistryWarn     func(string)
	HardenEnv        func() secrets.Env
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

func SystemWithLocalCapabilities(build func(config map[string]any) (map[string]any, error)) Deps {
	deps := System()
	deps.LocalCapabilities = build
	return deps
}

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

func (c Credential) OrderedDict() *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("identity", c.Identity),
		pyjson.F("use_agent", c.UseAgent),
		pyjson.F("password_ref", c.PasswordRef),
		pyjson.F("kind", c.Kind()),
	)
}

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

func (d Deps) secretsEnv() secrets.Env {
	if d.HardenEnv != nil {
		return d.HardenEnv()
	}
	return secrets.System()
}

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

type AddOptions struct {
	Name      string
	Root      string
	Python    string
	Identity  string
	ProxyJump string
	Tags      []string
	Password  string
}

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
