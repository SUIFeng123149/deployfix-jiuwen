package httpapi

// 连接管理写接口（`web/app.py` 的 `v1_connection_add` / `v1_connection_update` /
// `v1_connection_probe` / `v1_connection_remove`；P3 第一块接线）。
//
// **为什么这四个端点的"路由体"在 httpapi**：参考实现里它们本来就是路由函数里的胶水
// （校验文案 + spec 拼装 + 凭据引用），而登记表读写 / spec 解析 / 名称归一 / 体检 / 探测写回
// 全在 `internal/connections`（P1 第九包已迁）。所以这一层只做 HTTP 胶水，
// 判据一律不重造（§10.4 第 105 条：闸门按"危险原语"划，不按模块名划）。
//
// ⚠ **探针端点会真连远端**（`ssh -V` / `ssh-keyscan` / `ssh`）—— 本机事故原型之一（第 55 条）。
// 闸门关着时**进门第一步**就如实回"未执行（闸门未开：…）"，绝不发起连接；
// 生产原语（`Run`）自己也再挂一道同样的闸门（关着时一个进程都不起）。

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"regexp"
	"strings"
	"time"

	"deployfix/src/internal/connections"
	"deployfix/src/internal/gateenv"
	"deployfix/src/internal/proc"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/secrets"
)

// ConnectionsSubprocessGate 探针用的子进程闸门（与 intake / compose / tools / verify /
// selfcheck / deps 那一批**逐字节同名** —— 装配守卫有相等断言）。
const ConnectionsSubprocessGate = "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS"

// RunResult 是一次**读类**子进程的结局（对应 `subprocess.run(capture_output=True)`）。
//
// 与 `selfcheck.Run` 的区别：那个只回"首行"（`_run` 签名），而 `ssh -V` 与 `ssh-keyscan`
// 需要**完整输出**（参考实现那两处用的就是 `capture_output=True`）。
type RunResult struct {
	Code     int
	Out      string
	Err      string
	NotFound bool   // 对应 `FileNotFoundError`
	FailText string // 对应"调用本身抛了"（TimeoutExpired / OSError）——探针把整段记进 note
}

// ConnectionsWiring 是连接写接口要的那组原语（全部来自已迁的 `internal/connections` /
// `internal/secrets`）。生产装配：`SystemConnections`（照 `System()` 模式 + `Require()` 点名）。
type ConnectionsWiring struct {
	// Deps 已迁的登记表 / 凭据引用 / 体检（`connections.System()`）。
	Deps connections.Deps
	// Run `ssh -V` / `ssh-keyscan` 的子进程原语（生产实现在闸门后面）。
	Run func(argv []string, timeoutSeconds int) RunResult
	// GateEnv 读闸门环境（nil → `os.Getenv`）。
	GateEnv func(string) string
	// ImportPrivateKey `_import_private_key`：落盘 `~/.deployfix/keys/<name>.pem` + 收紧权限。
	// 返回落盘路径；内容不是私钥 → error（对应参考实现的 `ValueError` → 400）。
	ImportPrivateKey func(keyName, pemText string) (string, error)
	// StoreSecret `_store_secret`：明文只进 OS 凭据库（存不进 → false，绝不假装成功）。
	StoreSecret func(ref, secret string) bool
}

// Require 逐项点名：缺哪个就 panic 报哪个。
//
// **必须逐项写 `== nil`**，不能装进 `any` 再判空（§10.4 第 69 条：值类型装箱进 `any`
// 之后永远不等于 nil）。`Deps` 是值类型，它自己的注入点由 `connections.Require`-式守卫管
// （见 connections 包的装配守卫）。
func (w *ConnectionsWiring) Require() *ConnectionsWiring {
	missing := []string{}
	add := func(absent bool, name string) {
		if absent {
			missing = append(missing, name)
		}
	}
	add(w == nil, "ConnectionsWiring")
	if w == nil {
		panic("httpapi: ConnectionsWiring 为空（连接写接口一个都接不上）")
	}
	add(w.Run == nil, "Run")
	add(w.GateEnv == nil, "GateEnv")
	add(w.ImportPrivateKey == nil, "ImportPrivateKey")
	add(w.StoreSecret == nil, "StoreSecret")
	// `connections.Deps` 里**是方法的**（LoadRegistry / AddRemote / …）永远不为 nil ——
	// 它们的缺口由 connections 自己的装配守卫管；这里只点名那个**最容易漂的字段**：
	// `AppDir` 为 nil 时注册表会落到默认目录（`$DEPLOYFIX_HOME` 或 `~/.deployfix`）——
	// 测试里就是"真写进用户目录"，所以它必须在装配期被点名。
	// （`Keychain` **不**在这里要求：nil 时 `connections` 自己有"落到 OS 凭据库"的默认实现 ——
	// 那是参考实现的行为，把它当成缺项会让生产装配永远 panic。）
	add(w.Deps.AppDir == nil, "Deps.AppDir")
	if len(missing) > 0 {
		panic("httpapi: ConnectionsWiring 装配不全，缺：" + strings.Join(missing, "、") +
			"（缺 Run / GateEnv 时探针会绕过闸门真去连远端；缺 AppDir 时登记表落点漂到" +
			"用户真实目录去；缺 ImportPrivateKey / StoreSecret 时凭据静默丢失）")
	}
	return w
}

// ConnectionsInjectionPointCount 是 `ConnectionsWiring` 的注入点个数（装配守卫用它钉
// "别悄悄少一个"）。
func ConnectionsInjectionPointCount() int { return 5 }

// SystemConnections 生产装配：已迁的 `connections` 面 + 私钥导入 + 凭据库写面 +
// **挂闸门的**子进程原语。
func SystemConnections(deps connections.Deps, gateEnv func(string) string) *ConnectionsWiring {
	if gateEnv == nil {
		gateEnv = defaultGetenv
	}
	wiring := &ConnectionsWiring{
		Deps:             deps,
		GateEnv:          gateEnv,
		Run:              gatedRun(gateEnv),
		ImportPrivateKey: systemImportPrivateKey(deps),
		StoreSecret:      systemStoreSecret(deps),
	}
	return wiring.Require()
}

// gatedRun 生产子进程原语：**闸门挂在它身上**（关着时一个进程都不起）。
func gatedRun(gateEnv func(string) string) func([]string, int) RunResult {
	return func(argv []string, timeoutSeconds int) RunResult {
		if !gateenv.On(gateEnv, ConnectionsSubprocessGate) {
			return RunResult{Code: 1, FailText: "命令未执行（闸门未开：" +
				ConnectionsSubprocessGate + "=1）"}
		}
		return connectionsRunPrimitive(argv, timeoutSeconds)
	}
}

// connectionsRunPrimitive 是"读类子进程"的唯一入口（`ssh -V` / `ssh-keyscan`）。
//
// **子进程只能从 `internal/proc` 起**（源码守卫 `TestNoBareExecOutsideProcPackage`：
// 容错解码 + 隐藏控制台 + 超时 + 杀子进程只有那一处实现）。三档映射逐条对齐参考实现：
// `FileNotFoundError → NotFound`、`TimeoutExpired → FailText`、其它 `OSError → FailText`。
func connectionsRunPrimitive(argv []string, timeoutSeconds int) RunResult {
	options := proc.Options{}
	if timeoutSeconds > 0 {
		options.Timeout = time.Duration(timeoutSeconds) * time.Second
	}
	result, err := proc.RunText(argv, options)
	if err != nil {
		if errors.Is(err, proc.ErrTimeout) {
			return RunResult{Code: 1, FailText: "TimeoutExpired: " + err.Error()}
		}
		if errors.Is(err, fs.ErrNotExist) ||
			strings.Contains(err.Error(), "executable file not found") {
			return RunResult{NotFound: true, FailText: err.Error()}
		}
		return RunResult{Code: 1, FailText: err.Error()}
	}
	return RunResult{Code: result.ReturnCode, Out: result.Stdout, Err: result.Stderr}
}

// systemImportPrivateKey 生产实现：`~/.deployfix/keys/<safe>.pem` + 收紧权限。
//
// 与参考实现逐条对齐的三件事：① 名字被清洗成 `[A-Za-z0-9._-]`（其余折成 `-`）、
// 没有 `.pem` 后缀就补上；② 内容里必须有 `PRIVATE KEY` 标记，否则 `ValueError`；
// ③ 权限**没收紧成功就如实说**（`ssh` 会拒用权限松的私钥）。
func systemImportPrivateKey(deps connections.Deps) func(string, string) (string, error) {
	return func(keyName, pemText string) (string, error) {
		safe := privateKeyNameRe.ReplaceAllString(strings.TrimSpace(keyName), "-")
		if safe == "" {
			safe = "id"
		}
		if !strings.HasSuffix(safe, ".pem") {
			safe += ".pem"
		}
		body := strings.TrimSpace(pemText)
		if !strings.Contains(body, "PRIVATE KEY") {
			return "", errors.New("这不是私钥内容（没看到 PRIVATE KEY 标记）")
		}
		directory := deps.AppDir() + string('/') + "keys"
		if err := mkdirAllPrivate(directory); err != nil {
			return "", err
		}
		path := directory + string('/') + safe
		if err := writeFilePrivate(path, body+"\n"); err != nil {
			return "", err
		}
		fix := secrets.EnsurePrivateKey(path, secrets.System())
		if !truthy(fix["ok"]) {
			return "", fmt.Errorf("私钥已保存到 %s，但权限没能收紧（ssh 会拒用这把私钥）：%v",
				path, fix["message"])
		}
		return path, nil
	}
}

var privateKeyNameRe = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// systemStoreSecret 生产实现：明文进 OS 凭据库（`keychain:<service>/<account>` 引用）。
func systemStoreSecret(deps connections.Deps) func(string, string) bool {
	return func(ref, secret string) bool {
		if ref == "" || secret == "" {
			return false
		}
		service, account, ok := parseKeychainRef(ref)
		if !ok {
			return false
		}
		if err := deps.KeychainImpl().SetSecret(account, secret, service); err != nil {
			return false
		}
		return true
	}
}

// parseKeychainRef 复刻 `keychain.parse_ref`（`keychain:<service>/<account>`）。
func parseKeychainRef(ref string) (string, string, bool) {
	const prefix = "keychain:"
	if !strings.HasPrefix(ref, prefix) {
		return "", "", false
	}
	body := ref[len(prefix):]
	index := strings.Index(body, "/")
	if index <= 0 || index == len(body)-1 {
		return "", "", false
	}
	return body[:index], body[index+1:], true
}

// authKind 复刻 `_auth_kind(credential)`（界面能显示的三种认证方式）。
//
// 注意它**不是** `Credential.Kind()`：那个对密码返回 `password-ref`，而界面口径是 `password`。
func authKind(credential connections.Credential) string {
	if credential.Identity != "" {
		return "key"
	}
	if credential.PasswordRef != "" {
		return "password"
	}
	return "agent"
}

// ── 端点 ─────────────────────────────────────────────────────────────────────

// connectionsCreate `POST /api/v1/connections`：登记一个远程目标。
func (s *Server) connectionsCreate(w http.ResponseWriter, r *http.Request) {
	wire := s.deps.Connections
	body, ok := decodeBodyObject(w, r)
	if !ok {
		return
	}
	spec := strings.TrimSpace(pyStrOr(mustGet(body, "spec")))
	if spec == "" {
		host := strings.TrimSpace(pyStrOr(mustGet(body, "host")))
		if host == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"message": "缺少 host（主机 IP/域名），或直接给 spec=user@host[:port]"})
			return
		}
		user := strings.TrimSpace(pyStrOr(mustGet(body, "user")))
		port := strings.TrimSpace(pyStrOr(mustGet(body, "port")))
		spec = host
		if user != "" {
			spec = user + "@" + host
		}
		if port != "" {
			spec += ":" + port
		}
	}
	portValue := strings.TrimSpace(pyStrOr(mustGet(body, "port")))
	if portValue != "" && !isPortText(portValue) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"message": "端口要是 1-65535 的数字"})
		return
	}
	proxyJump := strings.TrimSpace(pyStrOr(mustGet(body, "proxy_jump")))
	identity := strings.TrimSpace(pyStrOr(mustGet(body, "identity")))
	auth := strings.ToLower(strings.TrimSpace(pyStrOr(mustGet(body, "auth"))))
	if auth == "keyboard-interactive" {
		auth = "password"
	}
	password := pyStrOr(mustGet(body, "password"))
	keyPEM := pyStrOr(mustGet(body, "key_pem"))
	keyName := strings.TrimSpace(pyStrOr(mustGet(body, "key_name")))
	passphrase := pyStrOr(mustGet(body, "key_passphrase"))
	switch auth {
	case "key":
		if keyPEM != "" {
			imported, err := wire.ImportPrivateKey(keyName, keyPEM)
			if err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"message": err.Error()})
				return
			}
			identity = imported
		}
		if identity == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"message": "公钥认证要提供私钥：导入 .pem 内容（key_pem）或给已有路径（identity）"})
			return
		}
	case "agent":
		identity, password = "", ""
	case "password":
		if password == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"message": "密码认证要填密码（只写进系统凭据库，不落配置文件）"})
			return
		}
	}
	if proxyJump != "" && hasWhitespace(proxyJump) {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"message": "跳板机格式：user@bastion[:port]（多个用逗号分隔）"})
		return
	}
	entry, err := wire.Deps.AddRemote(spec, connections.AddOptions{
		Name:      pyStrOr(mustGet(body, "name")),
		Root:      pyStrOr(mustGet(body, "root")),
		Python:    pyStrOr(mustGet(body, "python")),
		Identity:  identity,
		ProxyJump: proxyJump,
		Password:  password,
	}, connections.Options{})
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"message": "登记失败：" + errorTypeName(err)})
		return
	}
	name := entry.Name
	if name == "" {
		if given := pyStrOr(mustGet(body, "name")); given != "" {
			name = given
		} else {
			name = spec
		}
	}
	stored := map[string]any{}
	ref := entry.Credential.PasswordRef
	if password != "" {
		stored["password"] = wire.StoreSecret(ref, password)
	}
	if passphrase != "" {
		keypassRef := ""
		if ref != "" {
			keypassRef = ref + ":keypass"
		}
		stored["key_passphrase"] = wire.StoreSecret(keypassRef, passphrase)
	}
	rows, err := wire.Deps.ListRemotes(connections.Options{})
	if err != nil {
		writeError(w, http.StatusInternalServerError, InternalErrorCode,
			fmt.Sprintf("%T: %v", err, err))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "name": name, "spec": spec, "proxy_jump": proxyJump,
		"auth": authKind(entry.Credential), "identity": identity,
		"secrets_stored": stored, "connections": rows,
	})
}

// connectionsUpdate `PATCH /api/v1/connections/{name}`：只改**显式传了**的字段。
//
// `auth` 可以切换三种认证方式；改名会连带搬凭据引用（在 `connections.UpdateRemote` 里）；
// 地址变了就清空上次探测结果并提示"重新测试连接"（`notes`）。
func (s *Server) connectionsUpdate(w http.ResponseWriter, r *http.Request) {
	wire := s.deps.Connections
	name := r.PathValue("name")
	body, ok := decodeBodyObject(w, r)
	if !ok {
		return
	}
	update := connections.UpdateOptions{}
	if _, present := body.Get("name"); present {
		update.NewName = strings.TrimSpace(firstNonEmpty(pyStrOr(mustGet(body, "new_name")),
			pyStrOr(mustGet(body, "name"))))
	} else if _, present := body.Get("new_name"); present {
		update.NewName = strings.TrimSpace(pyStrOr(mustGet(body, "new_name")))
	}
	for _, key := range []string{"host", "user", "python"} {
		if value, present := body.Get(key); present && value != nil {
			text := pyStrOr(value)
			switch key {
			case "host":
				update.Host = text
			case "user":
				update.User = text
			case "python":
				update.Python = text
			}
		}
	}
	if value, present := body.Get("port"); present && !isPyFalsy(value) {
		portValue := pyStr(value)
		if !isPortText(portValue) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"message": "端口要是 1-65535 的数字"})
			return
		}
		port, _ := parseIntText(portValue)
		update.Port = &port
	}
	if value, present := body.Get("root"); present {
		root := pyStrOr(value)
		update.Root = &root
	}
	if value, present := body.Get("proxy_jump"); present {
		jump := pyStrOr(value)
		if hasWhitespace(jump) {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"message": "跳板机格式：user@bastion[:port]（多个用逗号分隔）"})
			return
		}
		update.ProxyJump = &jump
	}
	if value, present := body.Get("tags"); present {
		tags := []string{}
		if list, ok := value.([]any); ok {
			for _, item := range list {
				tags = append(tags, pyStr(item))
			}
		}
		update.Tags = &tags
	}
	if value, present := body.Get("enabled"); present {
		enabled := truthy(value)
		update.Enabled = &enabled
	}

	auth := strings.ToLower(strings.TrimSpace(pyStrOr(mustGet(body, "auth"))))
	password := pyStrOr(mustGet(body, "password"))
	passphrase := pyStrOr(mustGet(body, "key_passphrase"))
	if auth != "" {
		if auth == "keyboard-interactive" {
			auth = "password"
		}
		switch auth {
		case "key":
			identity := strings.TrimSpace(pyStrOr(mustGet(body, "identity")))
			keyPEM := pyStrOr(mustGet(body, "key_pem"))
			if keyPEM != "" {
				imported, err := wire.ImportPrivateKey(pyStrOr(mustGet(body, "key_name")), keyPEM)
				if err != nil {
					writeJSON(w, http.StatusBadRequest, map[string]any{"message": err.Error()})
					return
				}
				identity = imported
			}
			if identity == "" && !truthy(mustGet(body, "keep_identity")) {
				writeJSON(w, http.StatusBadRequest, map[string]any{
					"message": "公钥认证要提供私钥：导入 .pem 内容（key_pem）、给已有路径" +
						"（identity），或勾「保持原私钥」"})
				return
			}
			update.Identity = &identity
			empty := ""
			update.PasswordRef = &empty
		case "agent":
			empty := ""
			update.Identity = &empty
			update.PasswordRef = &empty
		default: // password
			ref := connections.PasswordRefFor(firstNonEmpty(update.NewName, name))
			empty := ""
			update.Identity = &empty
			update.PasswordRef = &ref
			if password == "" && !truthy(mustGet(body, "keep_password")) {
				writeJSON(w, http.StatusBadRequest, map[string]any{
					"message": "切到密码登录要填新密码（只写进系统凭据库）"})
				return
			}
		}
	}
	entry, notes, err := wire.Deps.UpdateRemote(name, update, connections.Options{})
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"message": "修改失败：" + errorTypeName(err)})
		return
	}
	stored := map[string]any{}
	ref := entry.Credential.PasswordRef
	if password != "" {
		stored["password"] = wire.StoreSecret(ref, password)
	}
	if passphrase != "" {
		keypassRef := ""
		if ref != "" {
			keypassRef = ref + ":keypass"
		}
		stored["key_passphrase"] = wire.StoreSecret(keypassRef, passphrase)
	}
	rows, err := wire.Deps.ListRemotes(connections.Options{})
	if err != nil {
		writeError(w, http.StatusInternalServerError, InternalErrorCode,
			fmt.Sprintf("%T: %v", err, err))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "name": entry.Name, "notes": notes, "secrets_stored": stored,
		"auth": authKind(entry.Credential), "item": entry.ToDict(), "connections": rows,
	})
}

// connectionsRemove `DELETE /api/v1/connections/{name}`：只改本机登记表。
func (s *Server) connectionsRemove(w http.ResponseWriter, r *http.Request) {
	wire := s.deps.Connections
	name := r.PathValue("name")
	removed, err := wire.Deps.RemoveRemote(name, connections.Options{})
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"message": "删除失败：" + errorTypeName(err)})
		return
	}
	if !removed {
		writeJSON(w, http.StatusNotFound, map[string]any{"message": "没有这个连接：" + name})
		return
	}
	rows, err := wire.Deps.ListRemotes(connections.Options{})
	if err != nil {
		writeError(w, http.StatusInternalServerError, InternalErrorCode,
			fmt.Sprintf("%T: %v", err, err))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "connections": rows})
}

// connectionsProbe `POST /api/v1/connections/{name}/probe`：测试连接（只读）。
//
// 回答三件事：连通性 + 远端事实（`connections.CheckHealth`）、主机密钥 SHA256 指纹
// （`ssh-keyscan`）、指纹**变化即告警**（存进 `last_probe["host_key"]`）。
//
// ⚠ 闸门关着时**一步都不做**（不跑 `ssh -V`、不跑 `ssh-keyscan`、不连远端），
// 如实把闸门结论转成用户看得见的形状（`reachable=false` + 点名环境变量的 detail）——
// **绝不返回**"连不上"那种"像探过了"的结果（§10.4 第 72 条同族）。
func (s *Server) connectionsProbe(w http.ResponseWriter, r *http.Request) {
	wire := s.deps.Connections
	name := r.PathValue("name")
	entry, err := wire.Deps.GetRemote(name, connections.Options{})
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{
			"message": "没有这个连接：" + name + "（" + err.Error() + "）"})
		return
	}
	if strings.TrimSpace(entry.Host) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"message": "这个连接没有主机地址，先补齐再测"})
		return
	}
	target := entry.Host
	if entry.User != "" {
		target = entry.User + "@" + entry.Host
	}
	port := entry.Port
	if port == 0 {
		port = 22
	}
	previous := ""
	if entry.LastProbe != nil {
		previous = pyStrOr(mustGet(entry.LastProbe, "host_key"))
	}
	if !gateenv.On(wire.GateEnv, ConnectionsSubprocessGate) {
		note := "未执行（闸门未开：" + ConnectionsSubprocessGate + "=1）"
		writeJSON(w, http.StatusOK, map[string]any{
			"name": entry.Name, "ok": false, "elapsed_ms": 0, "probe": map[string]any{},
			"target": target, "port": port, "host": entry.Host, "user": entry.User,
			"elapsed_s": 0.0, "reachable": false,
			"detail": note, "advice": "妙手没去连远端：测连接会真起 ssh / ssh-keyscan。" +
				"确认可以出网/连远端后设 " + ConnectionsSubprocessGate + "=1 再点一次。",
			"ssh_local": "", "ssh_local_note": note, "fingerprint_note": note,
			"host_key": "", "host_key_type": "", "host_key_before": previous,
			"host_key_changed": false, "gate_closed": ConnectionsSubprocessGate,
		})
		return
	}

	// 本机 ssh 存活自检（`ssh -V` 最便宜，不打网络）：区分"目标连不上"与"本机 ssh 坏了"。
	sshLocal, sshLocalNote := "", ""
	version := wire.Run([]string{"ssh", "-V"}, 10)
	if version.NotFound {
		sshLocalNote = "本机没有 ssh 客户端：Windows 可在「设置 → 系统 → 可选功能」里" +
			"添加「OpenSSH 客户端」"
	} else if version.FailText != "" {
		sshLocalNote = "本机 ssh 自检异常：" + version.FailText
	} else {
		text := strings.TrimSpace(version.Err)
		if text == "" {
			text = strings.TrimSpace(version.Out)
		}
		sshLocal = text
		if version.Code != 0 || text == "" {
			sshLocal = ""
			sshLocalNote = fmt.Sprintf("本机 ssh 客户端跑不起来：`ssh -V` 退出码 %d "+
				"且没有任何输出。远程功能需要可用的 OpenSSH 客户端"+
				"（沙箱/杀软/组策略拦截，或装在「可选功能」里的那套坏了）", version.Code)
		}
	}

	health := wire.Deps.CheckHealth(entry, 20)
	out := map[string]any{}
	for key, value := range health.ToDict() {
		out[key] = value
	}
	out["target"], out["port"], out["host"], out["user"] = target, port, entry.Host, entry.User
	out["elapsed_s"] = round2(float64(health.ElapsedMS) / 1000.0)
	out["reachable"] = health.OK
	out["detail"], out["advice"] = health.Detail, health.Advice
	out["ssh_local"] = sshLocal
	if sshLocalNote != "" {
		out["ssh_local_note"] = sshLocalNote
	}
	reason := strings.TrimSpace(health.Detail)
	blankReason := reason == "" || blankReasonRe.MatchString(reason)
	if !health.OK && blankReason {
		manual := fmt.Sprintf("ssh 没给出任何错误信息。先在本机终端手工跑一次：ssh %s -p %d",
			target, port)
		if sshLocalNote != "" {
			manual += "；如果手工也没输出，问题在本机 ssh 客户端本身（见 ssh_local_note），" +
				"不是目标机。"
		} else {
			manual += "；手工能连上就是参数/凭据的问题。"
		}
		if advice := pyStrOr(out["advice"]); advice != "" && !strings.Contains(manual, advice) {
			manual += "（原先的建议：" + advice + "）"
		}
		out["advice"] = manual
	}

	// 主机密钥指纹（拿不到不影响连通性结论）。
	fingerprint, keyType := "", ""
	scan := wire.Run([]string{"ssh-keyscan", "-T", "8", "-p", itoa(port), entry.Host}, 20)
	if scan.NotFound {
		out["fingerprint_note"] = "本机没有 ssh-keyscan（Windows 可装「OpenSSH 客户端」）"
	} else if scan.FailText != "" {
		out["fingerprint_note"] = "取主机指纹失败：" + scan.FailText
	} else {
		found := map[string]string{}
		order := []string{}
		for _, line := range strings.Split(scan.Out, "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			parts := strings.Fields(line)
			index := -1
			for i, part := range parts {
				if strings.HasPrefix(part, "ssh-") || strings.HasPrefix(part, "ecdsa-") ||
					strings.HasPrefix(part, "sk-") {
					index = i
					break
				}
			}
			if index >= 0 && len(parts) > index+1 {
				if _, exists := found[parts[index]]; !exists {
					found[parts[index]] = parts[index+1]
					order = append(order, parts[index])
				}
			}
		}
		for _, preferred := range []string{"ssh-ed25519", "ecdsa-sha2-nistp256"} {
			if _, ok := found[preferred]; ok {
				keyType = preferred
				break
			}
		}
		if keyType == "" && len(order) > 0 {
			keyType = order[0]
		}
		if keyType != "" {
			blob := found[keyType]
			if padding := len(blob) % 4; padding != 0 {
				blob += strings.Repeat("=", 4-padding)
			}
			if raw, err := base64.StdEncoding.DecodeString(blob); err == nil {
				digest := sha256.Sum256(raw)
				fingerprint = "SHA256:" + strings.TrimRight(
					base64.StdEncoding.EncodeToString(digest[:]), "=")
			}
		}
	}
	if fingerprint == "" {
		if _, present := out["fingerprint_note"]; !present {
			out["fingerprint_note"] = "取不到主机指纹：ssh-keyscan 没拿到主机公钥" +
				"（目标不可达 / 该端口上没有 sshd / 本机 ssh 工具跑不起来这三种都可能，" +
				"看上面的结论）"
		}
	}
	out["host_key"], out["host_key_type"] = fingerprint, keyType
	out["host_key_before"] = previous
	out["host_key_changed"] = fingerprint != "" && previous != "" && fingerprint != previous

	// 写回登记表：探测快照 + 指纹（指纹要与快照一起留在 last_probe 里才能比对）。
	if len(health.Probe) > 0 {
		if _, err := wire.Deps.UpdateProbe(name, connections.ProbeFromDict(health.Probe),
			connections.Options{}); err != nil {
			out["save_note"] = "探测结果没能写回登记表：" + errorTypeName(err)
		} else if entries, err := wire.Deps.LoadRegistry(connections.Options{}); err == nil {
			if stored, ok := entries[name]; ok {
				if stored.LastProbe == nil {
					stored.LastProbe = pyjson.NewObject()
				}
				if fingerprint != "" {
					stored.LastProbe.Set("host_key", fingerprint)
				}
				if truthy(out["host_key_changed"]) {
					stored.LastProbe.Set("host_key_changed", true)
				}
				entries[name] = stored
				if _, err := wire.Deps.SaveRegistry(entries, connections.Options{}); err != nil {
					out["save_note"] = "探测结果没能写回登记表：" + errorTypeName(err)
				}
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// ── 小工具 ─────────────────────────────────────────────────────────────────────

// blankReasonRe 匹配"失败原因其实是空的"那种 ssh 输出（`… 退出码 255:` 结尾）。
var blankReasonRe = regexp.MustCompile(`(退出码 \d+)?[:：]\s*$`)

// isPortText 复刻 `port_value.isdigit() and 0 < int(port_value) < 65536`。
//
// **注意 `isdigit()` 不是 `Atoi`**：`"１２３"`（全角）在 Python 里 `isdigit()` 为真，
// 而 `int()` 也认它；`"+22"` / `" 22"` 则都不认。这里照 Python 的口径写。
func isPortText(text string) bool {
	if text == "" {
		return false
	}
	value := 0
	for _, r := range text {
		if r < '0' || r > '9' {
			return false
		}
		value = value*10 + int(r-'0')
		if value > 65535 {
			return false
		}
	}
	return value > 0 && value < 65536
}

// round2 复刻 `round(x, 2)`（`elapsed_s`）。
func round2(value float64) float64 {
	return float64(int64(value*100+0.5)) / 100
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

// decodeBodyObject 读请求体对象：空 body → 空对象（参考实现的 `dict(payload or {})`）；
// 解析失败 → FastAPI 的 422 `json_invalid` 形状（与 `/api/v1/detect` 同一族）。
func decodeBodyObject(w http.ResponseWriter, r *http.Request) (*pyjson.Object, bool) {
	raw := readBody(r)
	if len(strings.TrimSpace(string(raw))) == 0 {
		return pyjson.NewObject(), true
	}
	body, err := pyjson.DecodeObject(raw)
	if err != nil {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"detail": []any{
			map[string]any{"input": nil, "loc": []any{"body"}, "msg": "JSON decode error",
				"type": "json_invalid"}}})
		return nil, false
	}
	return body, true
}
