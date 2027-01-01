package cli

import (
	"strings"

	"deployfix/src/internal/connections"
	"deployfix/src/internal/pyjson"
)

// commandRemoteSecret `cli/main.py::remote_secret`（1856–1930）。
func commandRemoteSecret(deps Deps, values map[string][]string) int {
	action := firstValue(values, "action")
	name := firstValue(values, "name")
	asJSON := flagValue(values, "as_json")

	if action == "status" {
		entries := []connections.Entry{}
		if name != "" {
			entry, err := deps.RemoteGet(name)
			if err != nil {
				writeConsole(deps, "✗ "+err.Error()+"\n")
				return ExitBusiness
			}
			entries = append(entries, entry)
		} else {
			all, err := deps.RemoteEntries()
			if err != nil {
				writeConsole(deps, "✗ "+err.Error()+"\n")
				return ExitBusiness
			}
			entries = all
		}
		if asJSON {
			rows := make([]any, 0, len(entries))
			for _, entry := range entries {
				rows = append(rows, secretStatusRow(entry, deps.RemoteSecretStatus(entry)))
			}
			return writeJSON(deps, rows)
		}
		for _, entry := range entries {
			status := deps.RemoteSecretStatus(entry)
			kind := pyStr(status["kind"])
			stored := truthy(status["stored"])
			// `mark = "✓" if (row["stored"] or row["kind"] in ("key","agent","none")) else "×"`
			mark := "×"
			if stored || kind == "key" || kind == "agent" || kind == "none" {
				mark = "✓"
			}
			backend, _ := status["backend"].(map[string]any)
			available := "不可用"
			if truthy(backend["available"]) {
				available = "可用"
			}
			line := mark + " " + entry.Name + "：凭据 " + kind +
				"｜后端 " + pyStr(backend["name"]) + "（" + available + "）" +
				"｜密码在库里：" + boolWord(stored)
			writeConsole(deps, line+"\n")
			if note := pyStr(status["note"]); note != "" {
				writeConsole(deps, "    "+note+"\n")
			}
		}
		return ExitOK
	}

	entry, err := deps.RemoteGet(name)
	if err != nil {
		writeConsole(deps, "✗ "+err.Error()+"\n")
		return ExitBusiness
	}

	if action == "clear" {
		ok := deps.RemoteKeychainPurge(entry.Credential.PasswordRef)
		prefix := "凭据库里没有（或后端不可用） "
		if ok {
			prefix = "✓ 已从凭据库删除 "
		}
		writeConsole(deps, prefix+entry.Name+"\n")
		return ExitOK
	}
	if action != "set" {
		writeConsole(deps, "✗ 不认识的动作："+action+"（用 set / clear / status）\n")
		return ExitUsage
	}

	// `if not entry.credential.password_ref: entry = cx.enable_password_credential(entry.name)`
	if entry.Credential.PasswordRef == "" {
		updated, err := deps.RemoteEnablePasswordCredential(entry.Name)
		if err != nil {
			writeConsole(deps, "✗ "+err.Error()+"\n")
			return ExitBusiness
		}
		entry = updated
	}

	secret := ""
	switch {
	case firstValue(values, "from_env") != "":
		secret = deps.EnvValue(firstValue(values, "from_env"))
		if secret == "" {
			writeConsole(deps, "✗ 环境变量 "+firstValue(values, "from_env")+" 是空的\n")
			return ExitBusiness
		}
	case flagValue(values, "stdin"):
		// `sys.stdin.read().strip()`
		secret = strings.TrimSpace(deps.ReadStdin())
	default:
		writeConsole(deps, "未执行：交互式密码输入要「"+RemoteSecretHideInputGap+"」的原语"+
			"（`typer.prompt(hide_input=True)` 的对位），Go 侧**没有**这一块"+
			"（终端原语的落点在 `internal/secrets`，本轮不在本轨写权内）—— "+
			"请改用 `deployfix remote secret set "+entry.Name+" --stdin`"+
			"（管道喂密码）或 `--from-env <环境变量名>`\n")
		return ExitNotMigrated
	}

	backend, err := deps.RemoteSetSecret(entry.Name, secret)
	if err != nil {
		writeConsole(deps, "✗ "+err.Error()+"\n")
		return ExitBusiness
	}
	writeConsole(deps, "✓ 已存入凭据库（"+backend.Name+"）："+
		entry.Credential.PasswordRef+"\n")
	writeConsole(deps, "密码不会写进注册表/日志/诊断包；"+
		"`deployfix remote secret clear "+entry.Name+"` 可删除\n")
	return ExitOK
}

func secretStatusRow(entry connections.Entry, status map[string]any) any {
	return pyjson.NewObjectFrom(
		pyjson.F("name", entry.Name),
		pyjson.F("kind", status["kind"]),
		pyjson.F("ref", status["ref"]),
		pyjson.F("identity", status["identity"]),
		pyjson.F("use_agent", status["use_agent"]),
		pyjson.F("backend", status["backend"]),
		pyjson.F("stored", status["stored"]),
		pyjson.F("note", status["note"]),
	)
}

func boolWord(value bool) string {
	if value {
		return "是"
	}
	return "否"
}

const RemoteSecretHideInputGap = "不回显读一行"
