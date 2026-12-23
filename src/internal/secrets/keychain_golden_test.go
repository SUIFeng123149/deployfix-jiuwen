package secrets_test

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/secrets"
)

// 凭据真值接线金标（P1 第七包）。
//
// 三条纪律在这里：**明文不落盘**（只进 OS 凭据库或 0600 临时文件）、**不进进程表**
// （argv 里永远看不到密码：macOS 走 `security -i` 的 stdin、Linux 走 `secret-tool` 的 stdin）、
// **askpass 要认题**（ssh 把所有提示都交给同一个助手，只有问密码/口令才给秘密，其它一律答 `no`）。
//
// Windows 凭据管理器那段（`advapi32`）在 Linux 上跑不了 → 判据归**真机验收**（acceptance/wincreds），
// 这里只钉"平台名说 win 但进程不在 Windows"与"本构建不含该实现"两种**如实降级**的形状。
func TestGoldenKeychain(t *testing.T) {
	cases, expected, err := golden.Load("keychain")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	root := t.TempDir()

	t.Run("constants", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "constants"))
		if got := golden.Str(want, "SERVICE"); got != secrets.KeychainService {
			t.Fatalf("SERVICE 不一致：参考 %q / Go %q", got, secrets.KeychainService)
		}
		if got := golden.Str(want, "REF_PREFIX"); got != secrets.RefPrefix {
			t.Fatalf("REF_PREFIX 不一致：参考 %q / Go %q", got, secrets.RefPrefix)
		}
		if got := golden.Str(want, "NON_PASSWORD_ANSWER"); got != secrets.NonPasswordAnswer {
			t.Fatalf("NON_PASSWORD_ANSWER 不一致：参考 %q / Go %q", got, secrets.NonPasswordAnswer)
		}
	})

	t.Run("backend", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "backend"))
		for _, raw := range golden.Arr(cases, "backend_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			env := keychainEnv(c, nil)
			got := maskKeychain(env.Backend(golden.Str(c, "platform")).ToDict(), root, env.Program)
			compareJSON(t, id, got, golden.Value(want, id))
		}
	})

	t.Run("ref", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "ref"))
		for _, raw := range golden.Arr(cases, "ref_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			service := golden.Str(c, "service")
			if service == "" {
				service = secrets.KeychainService
			}
			compareJSON(t, id, secrets.RefFor(golden.Str(c, "name"), service), golden.Value(want, id))
		}
	})

	t.Run("parse_ref", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "parse_ref"))
		for _, raw := range golden.Arr(cases, "parse_ref_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			service, account, ok := secrets.ParseRef(golden.Str(c, "ref"))
			var got any
			if ok {
				got = []any{service, account}
			}
			compareJSON(t, id, got, golden.Value(want, id))
		}
	})

	t.Run("secret", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "secret"))
		for _, raw := range golden.Arr(cases, "secret_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			calls := []any{}
			env := keychainEnv(c, &calls)
			service := golden.Str(c, "service")
			if service == "" {
				service = secrets.KeychainService
			}
			platform := golden.Str(c, "platform")
			// `calls` 是**追加型**切片：必须在跑完之后再塞进 out（先塞 = 记住空头）。
			out := map[string]any{"result": nil, "error": nil}
			switch golden.Str(c, "fn") {
			case "set":
				info, err := env.SetSecret(golden.Str(c, "account"), golden.Str(c, "secret"),
					service, platform)
				if err != nil {
					out["error"] = keychainErrText(err)
				} else {
					out["result"] = info.ToDict()
				}
			case "get":
				value, ok := env.GetSecret(golden.Str(c, "account"), service, platform)
				if ok {
					out["result"] = value
				}
			case "delete":
				out["result"] = env.DeleteSecret(golden.Str(c, "account"), service, platform)
			}
			out["calls"] = calls
			compareJSON(t, id, maskKeychain(out, root, env.Program), golden.Value(want, id))
		}
	})

	t.Run("ref_io", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "ref_io"))
		for _, raw := range golden.Arr(cases, "ref_io_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			calls := []any{}
			env := keychainEnv(c, &calls)
			platform := golden.Str(c, "platform")
			out := map[string]any{"result": nil}
			if strings.HasPrefix(id, "purge") {
				out["result"] = env.PurgeRef(golden.Str(c, "ref"), platform)
			} else if value, ok := env.GetRef(golden.Str(c, "ref"), platform); ok {
				out["result"] = value
			}
			out["calls"] = calls
			compareJSON(t, id, maskKeychain(out, root, env.Program), golden.Value(want, id))
		}
	})

	t.Run("answer", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "answer"))
		for _, raw := range golden.Arr(cases, "answer_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			compareJSON(t, id, secrets.AskpassAnswer(golden.Str(c, "prompt"), golden.Str(c, "secret")),
				golden.Value(want, id))
		}
	})

	t.Run("askpass", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "askpass"))
		for _, raw := range golden.Arr(cases, "askpass_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			t.Run(id, func(t *testing.T) {
				caseDir := caseRoot(t, root, id)
				directory := deepSubst(golden.Str(c, "directory"), caseDir).(string)
				env := keychainEnv(c, nil)
				// askpass 用例的事实键叫 `windows`（与 `backend` 的 `native_windows` 不同名）。
				if golden.Has(c, "windows") {
					env.Windows = golden.Bool(c, "windows")
				}
				prepared, err := env.Askpass(golden.Str(c, "secret"),
					directory, golden.Str(c, "program"))
				out := map[string]any{"result": nil, "error": nil, "files": map[string]any{}}
				if err != nil {
					out["error"] = keychainErrText(err)
				} else {
					temporary := make([]any, 0, len(prepared.Temporary))
					for _, path := range prepared.Temporary {
						temporary = append(temporary, path)
					}
					out["result"] = map[string]any{
						"program": prepared.Program, "env": prepared.Env,
						"detail": prepared.Detail, "temporary": temporary,
					}
				}
				// 参考侧记的是 **askpass 目录**（`directory.glob("*")`，按名字排序），
				// 不是用例根目录 —— 记错一层就会把 `ap` 这个目录本身算成一个“文件”。
				files := map[string]any{}
				if entries, err := os.ReadDir(directory); err == nil {
					for _, entry := range entries {
						files[entry.Name()] = fileState(filepath.Join(directory, entry.Name()))
					}
				}
				out["files"] = files
				compareJSON(t, id, maskKeychain(out, root, testProgram), golden.Value(want, id))
			})
		}
	})

	t.Run("mode", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "mode"))
		for _, raw := range golden.Arr(cases, "mode_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			caseDir := caseRoot(t, root, id)
			value := deepSubst(golden.Str(c, "env_file"), caseDir).(string)
			env := secrets.KeychainEnv{Getenv: func(key string) string {
				if key == "DEPLOYFIX_ASKPASS_FILE" {
					return value
				}
				return ""
			}}
			compareJSON(t, id, env.AskpassMode(), golden.Value(want, id))
		}
	})

	t.Run("main", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "main"))
		for _, raw := range golden.Arr(cases, "main_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			t.Run(id, func(t *testing.T) {
				caseDir := caseRoot(t, root, id)
				path := filepath.Join(caseDir, "askpass-secret")
				if golden.Has(c, "secret") && !isNull(c, "secret") {
					writeText(t, path, golden.Str(c, "secret"))
					chmod(t, path, 0o600)
				}
				buffer := &bytes.Buffer{}
				env := secrets.KeychainEnv{Stdout: buffer, Getenv: func(key string) string {
					if key == "DEPLOYFIX_ASKPASS_FILE" {
						return path
					}
					return ""
				}}
				argv := []string{}
				if !isNull(c, "prompt") {
					argv = append(argv, golden.Str(c, "prompt"))
				}
				code := env.AskpassMain(argv)
				got := map[string]any{"rc": code, "stdout": buffer.String()}
				compareJSON(t, id, maskKeychain(got, root, ""), golden.Value(want, id))
			})
		}
	})

	t.Run("supported", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "supported"))
		for _, raw := range golden.Arr(cases, "supported_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			caseDir := caseRoot(t, root, id)
			if spec := golden.Obj(golden.Value(c, "file")); spec != nil {
				path := deepSubst(golden.Str(spec, "path"), caseDir).(string)
				writeText(t, path, golden.Str(spec, "content"))
			}
			path := deepSubst(golden.Str(c, "ssh_path"), caseDir).(string)
			value, known := secrets.AskpassSupported(path, int(golden.Int(c, "max_bytes")))
			var got any
			if known {
				got = value
			}
			compareJSON(t, id, got, golden.Value(want, id))
		}
	})

	t.Run("version", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "version"))
		for _, raw := range golden.Arr(cases, "version_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			got := secrets.FormatFileVersion(uint32(golden.Int(c, "ms")), uint32(golden.Int(c, "ls")))
			compareJSON(t, id, got, golden.Value(want, id))
		}
	})

	t.Run("sshver", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "sshver"))
		for _, raw := range golden.Arr(cases, "sshver_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			caseDir := caseRoot(t, root, id)
			calls := []any{}
			env := keychainEnv(deepSubst(c, caseDir).(*pyjson.Object), &calls)
			path := deepSubst(golden.Str(c, "ssh_path"), caseDir).(string)
			got := env.SSHVersion(path)
			compareJSON(t, id, maskKeychain(got, root, ""), golden.Value(want, id))
		}
	})

	t.Run("summary", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "summary"))
		for _, raw := range golden.Arr(cases, "summary_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			env := keychainEnv(c, nil)
			got := maskKeychain(env.Summarize(golden.Str(c, "platform")), root, env.Program)
			compareJSON(t, id, got, golden.Value(want, id))
		}
	})
}

// ── 注入点的装配 ─────────────────────────────────────────────────────────────

// testProgram 是"产物自身"的替身：金标里它对应 Python 的 `sys.executable`，
// 两侧都归一成 `<PYTHON>`（**冻结键**：python 路径没有跨语言意义）。
const testProgram = "deployfix-frozen-binary"

// keychainEnv 按 case 的 facts 造注入版 KeychainEnv；`calls` 非空时用"罐头 runner"。
func keychainEnv(c *pyjson.Object, calls *[]any) secrets.KeychainEnv {
	env := secrets.KeychainEnv{
		Windows: golden.Bool(c, "native_windows"),
		Program: testProgram,
		Which: func(name string) string {
			if table := golden.Obj(golden.Value(c, "which")); table != nil {
				return golden.Str(table, name)
			}
			return ""
		},
	}
	if golden.Has(c, "frozen") {
		env.Frozen = golden.Bool(c, "frozen")
	}
	if calls == nil {
		return env
	}
	pending := []*pyjson.Object{}
	for _, raw := range golden.Arr(c, "canned") {
		pending = append(pending, golden.Obj(raw))
	}
	env.Run = func(argv []string, input string) (int, string) {
		entry := map[string]any{"argv": toAnyStrings(argv), "input": input}
		*calls = append(*calls, entry)
		for index, item := range pending {
			if !sameArgs(golden.StrList(item, "argv"), argv) {
				continue
			}
			if golden.Bool(item, "once") {
				pending = append(pending[:index], pending[index+1:]...)
			}
			return int(golden.Int(item, "code")), golden.Str(item, "out")
		}
		return 1, ""
	}
	return env
}

func toAnyStrings(items []string) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

// isNull 判断金标里这个键是不是显式的 `null`（区分"没写"与"写了 null"）。
func isNull(c *pyjson.Object, key string) bool {
	value, ok := c.Get(key)
	return !ok || value == nil
}

// keychainErrText 与参考实现的异常记录同形（`KeychainError: <消息>`）。
func keychainErrText(err error) string {
	return "KeychainError: " + err.Error()
}

// fileState 记一个文件的"存在 / 权限 / 内容"（askpass 的临时文件就是这么钉住的）。
func fileState(path string) map[string]any {
	info, err := os.Stat(path)
	if err != nil {
		return map[string]any{"exists": false, "mode": "", "content": ""}
	}
	raw, _ := os.ReadFile(path)
	return map[string]any{"exists": true,
		"mode": "0o" + octal(info.Mode().Perm()), "content": string(raw)}
}

func octal(mode fs.FileMode) string {
	const digits = "01234567"
	value := int(mode)
	out := []byte{}
	for value > 0 {
		out = append([]byte{digits[value&7]}, out...)
		value >>= 3
	}
	if len(out) == 0 {
		return "0"
	}
	return string(out)
}

// keychainErrRe 与 regen 的 `ERR_RE` **同一条规则**：只钉"哪一步失败了"（加载 advapi32），
// 错误细节（含它后面的 `：原因`）整段掩成 `<ERR>` —— 两侧的异常体系不同，文案不进契约（§10.2）。
var keychainErrRe = regexp.MustCompile(`(加载 advapi32 失败)（[^（）]*）(：.*)?`)

// maskKeychain 与 regen 的 `mask()` 同一套：临时根 → `<TMP>`、产物自身 → `<PYTHON>`、
// 真实 home → `<HOME>`、advapi32 的错误细节 → `<ERR>`。
func maskKeychain(value any, home, program string) any {
	switch x := value.(type) {
	case string:
		out := strings.ReplaceAll(x, home, "<TMP>")
		if program != "" {
			out = strings.ReplaceAll(out, program, "<PYTHON>")
		}
		if real, err := os.UserHomeDir(); err == nil && real != "" && real != "/" {
			out = strings.ReplaceAll(out, real, "<HOME>")
		}
		return keychainErrRe.ReplaceAllString(out, "${1}（<ERR>）")
	case map[string]any:
		out := map[string]any{}
		for key, item := range x {
			out[key] = maskKeychain(item, home, program)
		}
		return out
	case map[string]string:
		// askpass 的 `env` 是这个类型（`map[string]string`）—— 漏掉它就会把临时路径原样漏进比对。
		out := map[string]any{}
		for key, item := range x {
			out[key] = maskKeychain(item, home, program)
		}
		return out
	case []any:
		out := make([]any, 0, len(x))
		for _, item := range x {
			out = append(out, maskKeychain(item, home, program))
		}
		return out
	}
	return value
}

var _ = time.Second
