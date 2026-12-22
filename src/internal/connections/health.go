package connections

import (
	"fmt"
	"strings"
	"time"

	"deployfix/src/internal/remote"
)

// HealthResult 一次体检的结果（`elapsed_ms` 由注入的时钟决定，金标里固定 250ms）。
type HealthResult struct {
	Name      string
	OK        bool
	Detail    string
	Advice    string
	ElapsedMS int
	Probe     map[string]any
}

// ToDict 外部视图（键名与参考实现的 `to_dict()` 一致）。
func (h HealthResult) ToDict() map[string]any {
	return map[string]any{"name": h.Name, "ok": h.OK, "detail": h.Detail,
		"advice": h.Advice, "elapsed_ms": h.ElapsedMS, "probe": copyMap(h.Probe)}
}

// Summary 一行摘要（`✓ 名字：详情（250ms）`）。
func (h HealthResult) Summary() string {
	mark := "✗"
	if h.OK {
		mark = "✓"
	}
	return fmt.Sprintf("%s %s：%s（%dms）", mark, h.Name, h.Detail, h.ElapsedMS)
}

// CheckHealth 探一台目标（复用 `remote.Probe`；失败原因翻成人话）。
//
// v0.56.46（用户报的「原来用私钥能连的机器突然连不上」）：**连之前先确认私钥权限**。
// 私钥文件权限太松时 ssh 会**直接拒用**它（`UNPROTECTED PRIVATE KEY FILE`），失败信息长得像
// "认证失败"，很容易被误诊成对方 authorized_keys 的问题。这里按 OpenSSH 的口径收紧一次
// （只在"真的松"时动手，幂等），并把"修过权限"如实带回给界面。
func (d Deps) CheckHealth(entry Entry, timeoutSeconds int) HealthResult {
	keyNote := d.EnsureKeyPermissions(entry)
	started := d.monotonic()
	// `timeoutSeconds` 以前**根本没被用**（D8，v0.56.177）：`remote probe --timeout 5` 这种
	// 用户明确写的值被静默丢掉，实际永远走 `remote.Env` 的 30 秒缺省。现在折成
	// `RemoteEnv.ProbeTimeout` 再探；注入了 `Probe` 假件时保持原样（那是金标/单测的那条路）。
	probe := d.probe()
	if d.Probe == nil && timeoutSeconds > 0 {
		env := d.RemoteEnv
		env.ProbeTimeout = timeoutSeconds
		probe = func(target remote.Target) (remote.ProbeResult, error) {
			return remote.Probe(target, env)
		}
	}
	result, err := probe(entry.Target(true, d.keychain()))
	elapsed := int(d.monotonic().Sub(started).Seconds() * 1000)
	if err != nil {
		detail := errorKind(err) + ": " + err.Error()
		if keyNote != "" {
			detail += "｜" + keyNote
		}
		return HealthResult{Name: entry.Name, OK: false, Detail: detail,
			Advice: "检查 ssh 是否可用（本机需要 ssh 客户端）", ElapsedMS: elapsed}
	}
	if !result.Reachable {
		// `remote.Probe` 已经把人话写进 `error`（认证/解析/拒绝/超时四类都翻过）——
		// 已经可执行就直接展示，不再翻译一遍（二次翻译会把好文案丢掉，v0.19.0 实测踩到）。
		message := result.Error
		if message == "" {
			message = "不可达"
		}
		if keyNote != "" {
			// 只有**真的修过**才说「已修，请再测一次」：`EnsureKeyPermissions` 在「拿不到证据」
			// 与「收不紧」两种结局下也会回一段话，那时候再加这句就是**假报成功**（D4，v0.56.177）。
			suffix := ""
			if strings.Contains(keyNote, "已收紧") {
				suffix = "（已修，请再测一次）"
			}
			message += "｜" + keyNote + suffix
		}
		// 认证失败 + 这个目标用的是密码 → 把"凭据到底怎么了"贴上去（v0.27.0：密码真值接线）
		if entry.Credential.PasswordRef != "" {
			secret := entry.SecretStatus(d.keychain())
			lowered := strings.ToLower(message)
			if note := asString(secret["note"]); note != "" &&
				(strings.Contains(lowered, "permission denied") || strings.Contains(message, "认证")) {
				message += "｜凭据：" + note
			}
		}
		advice := ""
		if !LooksActionable(message) {
			advice = ExplainFailure(message, entry)
		}
		return HealthResult{Name: entry.Name, OK: false, Detail: message, Advice: advice,
			ElapsedMS: elapsed, Probe: result.ToDict()}
	}
	osName := result.OSName
	if osName == "" {
		osName = "?"
	}
	arch := result.Arch
	if arch == "" {
		arch = "?"
	}
	detail := osName + "/" + arch
	if result.PythonVersion != "" {
		detail += "｜python " + result.PythonVersion
	}
	if result.Installed {
		version := result.InstalledVersion
		if version == "" {
			version = "？"
		}
		detail += "｜已装引擎 " + version
	} else {
		detail += "｜未装引擎"
	}
	if keyNote != "" {
		detail += "｜" + keyNote
	}
	return HealthResult{Name: entry.Name, OK: true, Detail: detail,
		ElapsedMS: elapsed, Probe: result.ToDict()}
}

// EnsureKeyPermissions 连之前把登记的私钥权限收一次（**只在真的松时**动手）；返回人话说明或空串。
//
// v0.56.46：私钥权限是"连不上"的一类**根因**（ssh 拒用私钥），而它的报错长得像认证失败。
// 在这里统一兜住：导入私钥时会收紧，历史遗留的坏 ACL 也在第一次「测试连接」时自动修好 ——
// 于是用户不必知道 icacls 是什么。
func (d Deps) EnsureKeyPermissions(entry Entry) string {
	identity := entry.Credential.Identity
	if identity == "" {
		return ""
	}
	defer func() { _ = recover() }() // 与参考实现的 `contextlib.suppress(Exception)` 同口径
	fix := d.ensurePrivateKey(identity)
	if truthy(fix["changed"]) {
		message := asString(fix["message"])
		if message == "" {
			message = "已收紧私钥权限"
		}
		return message
	}
	if !truthy(fix["ok"]) {
		message := asString(fix["message"])
		if message == "" {
			message = "私钥权限有问题"
		}
		return message
	}
	return ""
}

// LooksActionable 判断一段错误信息是否**已经包含可执行动作**（含 ssh-copy-id/--identity 等指引）。
func LooksActionable(message string) bool {
	markers := []string{"ssh-copy-id", "--identity", "ssh-keygen", "--proxy-jump", "ping ",
		"sshd", "导出诊断包", "手工 ssh", "icacls"} // v0.56.46：私钥权限的修法
	for _, marker := range markers {
		if strings.Contains(message, marker) {
			return true
		}
	}
	return false
}

// ExplainFailure 把 ssh 的失败信息翻成"下一步怎么办"。
func ExplainFailure(message string, entry Entry) string {
	text := strings.ToLower(message)
	if strings.Contains(text, "host key verification failed") ||
		strings.Contains(text, "remote host identification has changed") {
		return "主机密钥变了：确认这台机器可信后执行 ssh-keygen -R " + entry.Host + " 再试"
	}
	// v0.56.46（用户报的「原来用私钥能连的机器突然连不上」）：私钥权限太松 → ssh **拒用**私钥。
	// 这条必须排在"认证失败"前面，否则用户会被引去查 ssh-copy-id / 对方的 authorized_keys。
	if strings.Contains(text, "unprotected private key") ||
		strings.Contains(text, "bad permissions") ||
		strings.Contains(text, "permissions are too open") ||
		strings.Contains(message, "私钥被 ssh 拒绝使用") ||
		strings.Contains(message, "私钥权限太松") {
		who := entry.Credential.Identity
		if who == "" {
			who = "（登记里的私钥路径）"
		}
		return "私钥权限太松，ssh 拒绝使用它（" + who + "）：在「远程目标」里点「测试连接」" +
			"会自动收紧；也可以手工执行 " +
			`icacls "` + who + `" /inheritance:r /grant:r "%USERNAME%:F" ` +
			`/grant:r "SYSTEM:F" /grant:r "Administrators:F"`
	}
	if strings.Contains(text, "permission denied") || strings.Contains(text, "publickey") {
		if entry.Credential.Identity != "" {
			return "认证失败：确认私钥可用（ssh -i " + entry.Credential.Identity + " " +
				entry.Target(false, nil).Dest() + "）或改用 --password（记 keychain 引用）"
		}
		return "认证失败：把公钥加到目标机（ssh-copy-id " + entry.Target(false, nil).Dest() +
			"）或用 --identity 指定私钥"
	}
	if strings.Contains(text, "could not resolve hostname") ||
		strings.Contains(text, "name or service not known") {
		return "域名解析失败：检查 " + entry.Host + " 拼写与 DNS/VPN 是否连通"
	}
	if strings.Contains(text, "connection refused") {
		port := entry.Port
		if port == 0 {
			port = 22
		}
		return "连接被拒：目标机 " + entry.Host + ":" + itoa(port) + " 上 sshd 是否在跑、端口是否放通"
	}
	if strings.Contains(text, "timed out") || strings.Contains(text, "timeout") {
		return "超时：网络不通或被防火墙丢包（试试 ping " + entry.Host +
			" / 是否需要跳板机 --proxy-jump）"
	}
	if strings.Contains(text, "no route to host") {
		return "网络不可达：确认在同一个网段/VPN，或加 --proxy-jump 走堡垒机"
	}
	if text == "" {
		return "原因未知：先用 ssh 手工连一次看报什么错"
	}
	return "先手工 ssh 连一次看完整报错；仍不通时可导出诊断包"
}

// CheckAllOptions `CheckAll` 的可选参数。
type CheckAllOptions struct {
	OnlyEnabled bool
	WriteBack   bool
	Timeout     int
}

// CheckAll 探所有目标（默认跳过 `enabled=False` 的；`write_back` 时把快照写回注册表）。
func (d Deps) CheckAll(opts Options, check CheckAllOptions) ([]HealthResult, error) {
	entries, err := d.LoadRegistry(opts)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for name := range entries {
		names = append(names, name)
	}
	sortStrings(names)
	results := make([]HealthResult, 0, len(names))
	// 快照**攒起来一次写**（D15，v0.56.181）：原来每台都 `UpdateProbe` 一次 ⇒ 读一遍注册表、
	// 排序、序列化、落盘一遍 —— N 台就是 N 次整份重写。体检本身是串行探测（金标按调用序对账），
	// 但**写盘这一步没必要跟着探测走**。
	//
	// 判据不变：写回去的内容与"逐台写"逐字节相同（同一份 `entries`、同一个 `d.stamp()`、
	// 同样的键序），只是次数从 N 变成 1。
	dirty := false
	for _, name := range names {
		entry := entries[name]
		if check.OnlyEnabled && !entry.Enabled {
			continue
		}
		result := d.CheckHealth(entry, check.Timeout)
		results = append(results, result)
		if check.WriteBack && len(result.Probe) > 0 {
			record := ProbeFromDict(result.Probe)
			entry.LastProbe = record.OrderedDict()
			if record.Reachable {
				entry.LastSeenAt = d.stamp()
			}
			entries[name] = entry
			dirty = true
		}
	}
	if dirty {
		// `with contextlib.suppress(RegistryError, OSError)` —— 写不回去不该炸掉整轮体检
		_, _ = d.SaveRegistry(entries, opts)
	}
	return results, nil
}

// errorKind 给"调用本身失败"配一个人话类型名（对应 Python 的 `type(exc).__name__`）。
//
// 金标把这一段掩成 `<ERR>`（两侧的异常体系不同），所以这里只要**稳定**即可：
// `*remote.Error` 报 `RemoteError`（与参考实现同名），其余报 Go 的类型名。
func errorKind(err error) string {
	if err == nil {
		return "error"
	}
	if _, ok := err.(*remote.Error); ok {
		return "RemoteError"
	}
	return fmt.Sprintf("%T", err)
}

// ProbeTimeoutSeconds 体检的默认超时（参考实现 `check_health(..., timeout=30)`）。
const ProbeTimeoutSeconds = 30

// Now 只是为了让 `time` 在本文件被用到（`Deps.Now` 的类型）——
// 参考实现用 `time.monotonic()` 量耗时，Go 用注入的时钟做同一件事。
var _ = time.Duration(0)
