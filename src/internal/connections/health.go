package connections

import (
	"fmt"
	"strings"
	"time"

	"deployfix/src/internal/remote"
)

type HealthResult struct {
	Name      string
	OK        bool
	Detail    string
	Advice    string
	ElapsedMS int
	Probe     map[string]any
}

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

func (d Deps) CheckHealth(entry Entry, timeoutSeconds int) HealthResult {
	keyNote := d.EnsureKeyPermissions(entry)
	started := d.monotonic()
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
		message := result.Error
		if message == "" {
			message = "不可达"
		}
		if keyNote != "" {
			suffix := ""
			if strings.Contains(keyNote, "已收紧") {
				suffix = "（已修，请再测一次）"
			}
			message += "｜" + keyNote + suffix
		}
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

func (d Deps) EnsureKeyPermissions(entry Entry) string {
	identity := entry.Credential.Identity
	if identity == "" {
		return ""
	}
	defer func() { _ = recover() }()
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

func LooksActionable(message string) bool {
	markers := []string{"ssh-copy-id", "--identity", "ssh-keygen", "--proxy-jump", "ping ",
		"sshd", "导出诊断包", "手工 ssh", "icacls"}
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
		_, _ = d.SaveRegistry(entries, opts)
	}
	return results, nil
}

func errorKind(err error) string {
	if err == nil {
		return "error"
	}
	if _, ok := err.(*remote.Error); ok {
		return "RemoteError"
	}
	return fmt.Sprintf("%T", err)
}

const ProbeTimeoutSeconds = 30

var _ = time.Duration(0)
