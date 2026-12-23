package cli

import (
	"strings"

	"deployfix/src/internal/connections"
	"deployfix/src/internal/pyjson"
)

// ── `remote secret`（第十二批 · S 轨）──────────────────────────────────────────
//
// 参考实现 `cli/main.py::remote_secret`（1856–1930）：三个动作
//（`set` 存/更新 · `status` 这台目标用什么凭据 · `clear` 从凭据库删掉）。
//
// 判据层**是齐的**，分两处（`internal/connections` + `internal/secrets`）：
//
//	entry.secret_status()      → `connections.Entry.SecretStatus(kc)`（**绝不含秘密本身**）
//	cx.enable_password_credential(name) → `connections.Deps.EnablePasswordCredential`
//	keychain.purge_ref(ref)    → `internal/secrets` 的 `PurgeRef`（按引用删）
//	keychain.set_secret(name, secret)   → `internal/secrets` 的 `SetSecret`（回 Backend）
//
// ⚠ **一处如实登记的原语缺口**（见下面 `set` 的交互那一支）：本机 Go 侧**没有**
// 「不回显读一行」的原语（`typer.prompt(hide_input=True)` 的对位）—— 所以 `set` 的
// 交互输入这一档**响亮回"未执行"并给脚本化替代**，**绝不**用一个回显的提示去顶替
//（那会把用户的登录密码打到终端上，是**安全回退**，不是"少个功能"）。
// 脚本化的两条（`--stdin` / `--from-env`）**真跑**。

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
				// 参考实现 `except (cx.RegistryError, keychain.KeychainError)` → 红字 + 退出码 1。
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
			// `console.print_json(json.dumps(rows, ensure_ascii=False))`：字段序就是
			// 参考实现那个 `{"name": …, **status}`（`secret_status()` 的键序）。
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
		// 参考实现 `raise typer.Exit(code=2)`（用法错误 —— 与"业务失败"的 1 分开）。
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
		// **这一档办不到**（见文件头）：不回显读一行在 Go 侧没有原语。
		// 响亮 + 非 0 + 给出可用的替代 —— **不碰凭据库**（一次都不写）。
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

// secretStatusRow 按 `secret_status()` 的**键序**折成保序对象
// （`{"name": …, **status}`；Go 的 map 没有插入序 ⇒ 与 `run_remote.go::healthOrdered` 同一手法）。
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

// boolWord 复刻 f-string 里的 `{'是' if x else '否'}`。
func boolWord(value bool) string {
	if value {
		return "是"
	}
	return "否"
}

// RemoteSecretHideInputGap 是"交互式输入这一档办不到"的**机器可 grep**的定位串
// （接线单测与真机 `acceptance/61` 都断言它，且要求退出码 `ExitNotMigrated` ——
// 这一档是"这一步没做"，不是"做了但失败"）。
const RemoteSecretHideInputGap = "不回显读一行"
