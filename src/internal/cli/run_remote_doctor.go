package cli

import (
	"deployfix/src/internal/connections"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/secrets"
)

// check 是一行自检项（`checks` 里的一个 dict，键序即契约）。
type remoteDoctorCheck struct {
	Item  string
	OK    bool
	Value string
	Next  string
}

// remoteDoctorAskpassMaxBytes 是 `askpass_supported(..., max_bytes=8 << 20)` 的默认值。
const remoteDoctorAskpassMaxBytes = 8 << 20

// target 是一台目标的就绪度（`targets` 里的一个 dict）。
type remoteDoctorTarget struct {
	Name          string
	Dest          string
	Credential    string
	SecretOK      bool
	Note          string
	LastReachable any // nil = 从未体检（Python 的 `None`）
	Next          string
	ProbeDetail   string
}

// commandRemoteDoctor `cli/main.py::remote_doctor`（1933–2032）。
func commandRemoteDoctor(deps Deps, values map[string][]string) int {
	name := firstValue(values, "name")
	asJSON := flagValue(values, "as_json")

	keychain := deps.RemoteKeychain()
	platform := secrets.CurrentPlatform()
	ssh := deps.WhichCommand("ssh")
	version := ""
	supportsAskpass := any(nil) // Python 的 `None` = 无法判断（ssh 都没有时）
	if ssh != "" {
		version = keychain.SSHVersion(ssh)
		supported, known := secrets.AskpassSupported(ssh, remoteDoctorAskpassMaxBytes)
		if !known {
			supportsAskpass = nil
		} else {
			supportsAskpass = supported
		}
	}
	helper := keychain.Summarize(platform)
	available := keychain.Available(platform)
	backend := keychain.Backend(platform)

	askpassOK := false
	if value, ok := supportsAskpass.(bool); ok {
		askpassOK = value
	}
	askpassWord := "无法判断"
	switch value := supportsAskpass.(type) {
	case bool:
		if value {
			askpassWord = "支持"
		} else {
			askpassWord = "不支持（需 OpenSSH ≥ 8.4）"
		}
	}
	if version != "" {
		askpassWord += "｜" + version
	} else {
		askpassWord += "｜版本取不到（Windows 的 ssh -V 只写控制台）"
	}
	askpassNext := ""
	if !askpassOK {
		askpassNext = "密码登录需要 OpenSSH ≥ 8.4；否则请用密钥/ssh-agent"
	}

	checks := []remoteDoctorCheck{
		{Item: "ssh 客户端", OK: ssh != "", Value: pyStrOr(ssh, "未找到"),
			Next: conditional(ssh == "", "装 OpenSSH 客户端（Windows：设置 → 应用 → 可选功能）")},
		{Item: "ssh 密码交付能力（SSH_ASKPASS_REQUIRE）", OK: askpassOK,
			Value: askpassWord, Next: askpassNext},
		{Item: "凭据库（OS keychain）", OK: available,
			Value: backend.Name + conditional(available, "（可用）") + conditional(!available, "（不可用）"),
			Next:  conditional(!available, backend.Detail)},
		{Item: "askpass 助手（密码交付）", OK: truthy(helper["askpass_available"]),
			Value: pyStr(helper["askpass_helper"]),
			Next: conditional(!truthy(helper["askpass_available"]),
				"密码登录需要打包版客户端（`.exe` 自身即助手）；或改用密钥/ssh-agent")},
	}
	bundle, hasBundle := deps.EngineBundlePath()
	checks = append(checks, remoteDoctorCheck{Item: "引擎分发包（bootstrap 用）", OK: hasBundle,
		Value: conditional(hasBundle, bundle) + conditional(!hasBundle, "未找到（找过 dist/artifacts 与 dist/gobuild）"),
		Next: conditional(!hasBundle,
			"`bash _scratch/round_batch16/blockD/build_engine_release.sh`（Go 形态产物落 dist/gobuild/）")})

	var entries []connections.Entry
	if name != "" {
		entry, err := deps.RemoteGet(name)
		if err != nil {
			writeConsole(deps, "✗ "+err.Error()+"\n")
			return ExitBusiness
		}
		entries = []connections.Entry{entry}
	} else {
		all, err := deps.RemoteEntries()
		if err != nil {
			writeConsole(deps, "✗ "+err.Error()+"\n")
			return ExitBusiness
		}
		entries = all
	}
	var targets []remoteDoctorTarget
	for _, entry := range entries {
		status := deps.RemoteSecretStatus(entry)
		kind := entry.Credential.Kind()
		var reachable any
		if entry.LastProbe != nil && len(entry.LastProbe.Fields()) > 0 {
			value, _ := entry.LastProbe.Get("reachable")
			reachable = truthy(value)
		}
		targets = append(targets, remoteDoctorTarget{
			Name: entry.Name, Dest: entry.Target(false, nil).Label(), Credential: kind,
			SecretOK: truthy(status["stored"]), Note: pyStr(status["note"]),
			LastReachable: reachable,
			Next: conditional(kind != "key" && kind != "agent",
				"deployfix remote secret set "+entry.Name),
			ProbeDetail: entry.LastProbeDetail(),
		})
	}

	// `ready = all(c["ok"] for c in checks if c["item"] != "引擎分发包（bootstrap 用）")`
	ready := true
	for _, check := range checks {
		if check.Item == "引擎分发包（bootstrap 用）" {
			continue
		}
		if !check.OK {
			ready = false
		}
	}

	if asJSON {
		checkRows := make([]any, 0, len(checks))
		for _, check := range checks {
			checkRows = append(checkRows, pyjson.NewObjectFrom(
				pyjson.F("item", check.Item), pyjson.F("ok", check.OK),
				pyjson.F("value", check.Value), pyjson.F("next", check.Next)))
		}
		targetRows := make([]any, 0, len(targets))
		for _, target := range targets {
			targetRows = append(targetRows, pyjson.NewObjectFrom(
				pyjson.F("name", target.Name), pyjson.F("dest", target.Dest),
				pyjson.F("credential", target.Credential), pyjson.F("secret_ok", target.SecretOK),
				pyjson.F("note", target.Note), pyjson.F("last_reachable", target.LastReachable),
				pyjson.F("next", target.Next)))
		}
		return writeJSON(deps, pyjson.NewObjectFrom(
			pyjson.F("ready", ready), pyjson.F("checks", checkRows),
			pyjson.F("targets", targetRows)))
	}

	writeConsole(deps, "远程部署就绪自检（本机侧）："+conditional(ready, "就绪")+
		conditional(!ready, "有缺项")+"\n")
	for _, check := range checks {
		writeConsole(deps, "  "+conditional(check.OK, "✓")+conditional(!check.OK, "!")+
			" "+check.Item+"："+check.Value+"\n")
		if check.Next != "" {
			writeConsole(deps, "      下一步："+check.Next+"\n")
		}
	}
	if len(targets) > 0 {
		writeConsole(deps, "\n目标（真机验收就绪度）\n")
		for _, target := range targets {
			ok := target.Credential == "key" || target.Credential == "agent" || target.SecretOK
			writeConsole(deps, "  "+conditional(ok, "✓")+conditional(!ok, "!")+" "+target.Name+
				"（"+target.Dest+"）：凭据 "+target.Credential+"｜上次可达 "+
				reachableWord(target.LastReachable)+conditional(target.ProbeDetail != "",
				"｜"+target.ProbeDetail)+"\n")
			if target.Note != "" {
				writeConsole(deps, "      "+target.Note+"\n")
			}
			if target.Next != "" {
				writeConsole(deps, "      下一步："+target.Next+"\n")
			}
		}
	} else {
		writeConsole(deps, "\n还没有登记目标：`deployfix remote add user@host --name prod`\n")
	}
	writeConsole(deps, "\n真机验收清单见 docs/remote/remote-accept.md（一条命令跑完全链路）\n")
	if !ready {
		return ExitBusiness
	}
	return ExitOK
}

func conditional(condition bool, text string) string {
	if condition {
		return text
	}
	return ""
}

func reachableWord(value any) string {
	if truthy(value) {
		return "是"
	}
	return "否/未体检"
}
