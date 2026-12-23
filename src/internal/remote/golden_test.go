package remote_test

import (
	"archive/zip"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
	"deployfix/src/internal/remote"
)

// 远程目标/传输层的金标（P1 第八包）。
//
// 三条纪律在这里：**ssh 绝不交互提问**（`BatchMode=yes`，认证失败要快速失败）、
// **密码不进 argv**（只经 `SSH_ASKPASS` 助手 + 0600 临时文件）、
// **失败要能说下一步**（把 ssh 的几种失败翻译成"怎么办"，而不是抛原文）。
//
// Windows 凭据管理器/真 ssh 那两条在 Linux 上跑不了 → 判据归**真机验收**（acceptance/remote）。
func TestGoldenRemote(t *testing.T) {
	cases, expected, err := golden.Load("remote")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	root := t.TempDir()

	t.Run("constants", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "constants"))
		compareJSON(t, "DEFAULT_REMOTE_ROOT",
			remote.DefaultRemoteRoot, golden.Str(want, "DEFAULT_REMOTE_ROOT"))
		compareJSON(t, "SSH_BASE_OPTS",
			stringsToAny(remote.BaseOpts()), golden.Value(want, "SSH_BASE_OPTS"))
		compareJSON(t, "SSH_ASKPASS_OPTS",
			stringsToAny(remote.PasswordOpts()), golden.Value(want, "SSH_ASKPASS_OPTS"))
	})

	t.Run("without_opt", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "without_opt"))
		for _, raw := range golden.Arr(cases, "without_opt_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			got := remote.WithoutOpt(golden.StrList(c, "opts"), golden.Str(c, "value"))
			compareJSON(t, id, stringsToAny(got), golden.Value(want, id))
		}
	})

	t.Run("target", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "target"))
		for _, raw := range golden.Arr(cases, "target_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			target, err := remote.ParseTarget(golden.Str(c, "spec"))
			out := map[string]any{"result": nil, "error": nil}
			if err != nil {
				out["error"] = remoteErrText(err)
			} else {
				applyTargetOptions(&target, c)
				out["result"] = map[string]any{
					"dest": target.Dest(), "label": target.Label(),
					"uses_password": target.UsesPassword(),
					"to_dict":       target.ToDict(),
				}
			}
			compareJSON(t, id, maskRemote(out, root), golden.Value(want, id))
		}
	})

	t.Run("ssh_argv", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "ssh_argv"))
		for _, raw := range golden.Arr(cases, "ssh_argv_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			target := mustTarget(t, c)
			got := stringsToAny(target.SSHArgv(golden.Str(c, "command")))
			compareJSON(t, id, map[string]any{"argv": got}, golden.Value(want, id))
		}
	})

	t.Run("ssh_env", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "ssh_env"))
		for _, raw := range golden.Arr(cases, "ssh_env_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			target := mustTarget(t, c)
			env := remote.Env{Environ: func() map[string]string {
				return stringMap(golden.Obj(golden.Value(c, "environ")))
			}}
			got := target.SSHEnv(stringMap(golden.Obj(golden.Value(c, "extra"))),
				stringMap(golden.Obj(golden.Value(c, "base"))), env)
			compareJSON(t, id, map[string]any{"env": nullableMap(got)}, golden.Value(want, id))
		}
	})

	t.Run("probe_parse", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "probe_parse"))
		for _, raw := range golden.Arr(cases, "probe_parse_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			got := remote.ParseProbe(golden.Str(c, "output")).ToDict()
			compareJSON(t, id, got, golden.Value(want, id))
		}
	})

	t.Run("probe", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "probe"))
		for _, raw := range golden.Arr(cases, "probe_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			caseDir := caseRoot(t, root, id)
			target := mustTarget(t, c)
			calls := []any{}
			env := cannedEnv(c, &calls, caseDir)
			out := map[string]any{"probe": nil, "raw": "", "error": nil}
			result, err := remote.Probe(target, env)
			if err != nil {
				out["error"] = remoteErrText(err)
			} else {
				out["probe"] = result.ToDict()
				out["raw"] = result.Raw
			}
			out["calls"] = calls
			compareJSON(t, id, maskRemote(out, root), golden.Value(want, id))
		}
	})

	t.Run("explain", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "explain"))
		for _, raw := range golden.Arr(cases, "explain_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			target := mustTarget(t, c)
			got := remote.ExplainSSHFailure(int(golden.Int(c, "code")), golden.Str(c, "output"), target)
			compareJSON(t, id, map[string]any{"text": got}, golden.Value(want, id))
		}
	})

	t.Run("bundle_version", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "bundle_version"))
		for _, raw := range golden.Arr(cases, "bundle_version_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			path := makeBundle(t, caseRoot(t, root, id), c)
			compareJSON(t, id, map[string]any{"version": remote.BundleVersion(path)},
				golden.Value(want, id))
		}
	})

	t.Run("plan", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "plan"))
		for _, raw := range golden.Arr(cases, "plan_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			target := mustTarget(t, c)
			path := makeBundle(t, caseRoot(t, root, id), c)
			plan := remote.PlanBootstrap(target, path, probeFromCase(c), golden.Bool(c, "force"))
			got := map[string]any{"action": plan.Action, "reason": plan.Reason,
				"steps": stringsToAny(plan.Steps), "to_dict": plan.ToDict()}
			compareJSON(t, id, maskRemote(got, root), golden.Value(want, id))
		}
	})

	t.Run("bootstrap", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "bootstrap"))
		for _, raw := range golden.Arr(cases, "bootstrap_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			caseDir := caseRoot(t, root, id)
			target := mustTarget(t, c)
			path := makeBundle(t, caseDir, c)
			calls := []any{}
			pushed := []any{}
			said := []any{}
			env := cannedEnv(c, &calls, caseDir)
			env.Say = func(line string) { said = append(said, line) }
			env.Push = func(_ remote.Target, local, remotePath string, _ remote.Env) error {
				pushed = append(pushed, map[string]any{"local": filepath.Base(local),
					"remote": remotePath})
				if text := golden.Str(c, "push_raises"); text != "" {
					return remoteErrFromText(text)
				}
				return nil
			}
			out := map[string]any{"error": nil, "plan": nil, "steps": nil}
			plan, err := remote.Bootstrap(target, path, golden.Bool(c, "force"), env)
			if err != nil {
				out["error"] = remoteErrText(err)
			} else {
				out["plan"] = plan.ToDict()
				out["steps"] = stringsToAny(plan.Steps)
			}
			out["say"] = said
			out["calls"] = calls
			out["pushed"] = pushed
			compareJSON(t, id, maskRemote(out, root), golden.Value(want, id))
		}
	})

	t.Run("run_ssh", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "run_ssh"))
		for _, raw := range golden.Arr(cases, "run_ssh_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			recorded := []any{}
			canned := golden.Obj(golden.Value(c, "run_text"))
			env := remote.Env{
				Which: func(name string) string {
					return golden.Str(golden.Obj(golden.Value(c, "which")), name)
				},
				RunText: func(argv []string, timeout time.Duration,
					environ map[string]string) (int, string, string, error) {
					recorded = append(recorded, map[string]any{"argv": stringsToAny(argv),
						"timeout": int(timeout / time.Second), "env": nullableMap(environ)})
					if canned == nil {
						return -1, "", "", nil
					}
					return int(golden.Int(canned, "code")), golden.Str(canned, "stdout"),
						golden.Str(canned, "stderr"), nil
				},
			}
			environ := stringMap(golden.Obj(golden.Value(c, "env")))
			out := map[string]any{"result": nil, "error": nil}
			code, text, err := remote.RunSSHOnce(golden.StrList(c, "argv"),
				time.Duration(golden.Int(c, "timeout"))*time.Second, environ, env)
			if err != nil {
				out["error"] = remoteErrText(err)
			} else {
				out["result"] = map[string]any{"code": code, "out": text}
			}
			out["run_text_calls"] = recorded
			compareJSON(t, id, maskRemote(out, root), golden.Value(want, id))
		}
	})

	t.Run("quote", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "quote"))
		for _, raw := range golden.Arr(cases, "quote_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			compareJSON(t, id, pytext.Quote(golden.Str(c, "text")), golden.Value(want, id))
		}
	})

	t.Run("channel", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "channel"))
		remote.ClientVersion = "9.9.9" // 金标里注入的客户端版本（别钉真版本号）
		for _, raw := range golden.Arr(cases, "channel_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			target := mustTarget(t, c)
			fake := newFakeStream(golden.Arr(c, "frames"))
			spawns := []any{}
			env := remote.Env{
				Which: func(name string) string {
					return golden.Str(orEmpty(golden.Obj(golden.Value(c, "which"))), name)
				},
				Spawn: func(argv []string, environ map[string]string) (remote.Stream, error) {
					spawns = append(spawns, map[string]any{"argv": stringsToAny(argv),
						"env": nullableMap(environ)})
					if text := golden.Str(c, "spawn_error"); text != "" {
						return nil, &plainError{Message: text}
					}
					return fake, nil
				},
				ProbeTimeout: int(golden.Int(c, "timeout")),
			}
			if spec := golden.Obj(golden.Value(c, "askpass")); spec != nil {
				helper := stringMapSubst(spec, caseRoot(t, root, id))
				env.Askpass = func(string) (map[string]string, func(), error) {
					return helper, func() {}, nil
				}
			}
			if spec := golden.Obj(golden.Value(c, "environ")); spec != nil {
				frozen := stringMapSubst(spec, caseRoot(t, root, id))
				env.Environ = func() map[string]string { return frozen }
			}

			out := map[string]any{"result": nil, "error": nil, "events": []any{},
				"approval": nil, "frames_written": []any{}, "spawns": spawns,
				"closed": false}
			channel, err := remote.OpenChannel(target, env)
			if err != nil {
				out["error"] = remoteErrText(err)
			} else {
				payload := map[string]any{"capabilities": channel.Capabilities}
				method := golden.Str(c, "method")
				if method == "" {
					method = "session.replay"
				}
				result, callErr := channel.Call(method, golden.Obj(golden.Value(c, "params")))
				if callErr != nil {
					out["error"] = remoteErrText(callErr)
					out["result"] = payload
				} else {
					payload["call_result"] = result
					events := []any{}
					for index := 0; index < int(golden.Int(c, "read_events")); index++ {
						item, ok, readErr := channel.ReadEvent()
						if readErr != nil || !ok {
							events = append(events, nil)
							break
						}
						events = append(events, item)
					}
					out["events"] = events
					if spec := golden.Obj(golden.Value(c, "respond_approval")); spec != nil {
						_ = channel.RespondApproval(asMap(spec), golden.Bool(c, "allow"))
					}
					approval := channel.OnApproval(asMap(golden.Obj(golden.Value(c, "approval_params"))))
					payload["close_code"] = channel.Close()
					out["result"] = payload
					out["approval"] = approval
				}
			}
			out["frames_written"] = fake.writesOut()
			out["closed"] = fake.closedFlag()
			out["spawns"] = spawns
			if text, ok := out["error"].(string); ok && text != "" {
				// 异常类名不进契约（§10.2）：与 regen 的 `CHANNEL_EXC_RE` 同一条规则。
				out["error"] = channelExcRe.ReplaceAllString(text, "<ERR>: ")
			}
			compareJSON(t, id, maskRemote(out, root), golden.Value(want, id))
		}
		remote.ClientVersion = "0.0.0"
	})
}

// ── 注入点的装配 ─────────────────────────────────────────────────────────────

// cannedEnv 按 case 的 `canned` 顺序作答，并记录 `(argv, timeout, env)`。
//
// `caseDir` 用来把金标里的 `<TMP>` 占位替换成这条用例自己的目录（与 regen 的 `subst` 同一件事）。
func cannedEnv(c *pyjson.Object, calls *[]any, caseDir string) remote.Env {
	pending := golden.Arr(c, "canned")
	index := 0
	env := remote.Env{
		Which: func(name string) string {
			return golden.Str(golden.Obj(golden.Value(c, "which")), name)
		},
		ProbeTimeout:     int(golden.Int(c, "timeout")),
		BootstrapTimeout: int(golden.Int(c, "timeout")),
		Run: func(argv []string, timeout time.Duration,
			environ map[string]string) (int, string, error) {
			*calls = append(*calls, map[string]any{"argv": stringsToAny(argv),
				"timeout": int(timeout / time.Second), "env": nullableMap(environ)})
			if index < len(pending) {
				entry := golden.Obj(pending[index])
				index++
				if golden.Bool(entry, "raise_remote") {
					return -1, "", remoteErrFromText(golden.Str(entry, "out"))
				}
				if golden.Bool(entry, "raise") {
					return -1, "", &plainError{Message: golden.Str(entry, "out")}
				}
				return int(golden.Int(entry, "code")), golden.Str(entry, "out"), nil
			}
			return 1, "", nil
		},
	}
	if spec := golden.Obj(golden.Value(c, "askpass")); spec != nil {
		helper := stringMapSubst(spec, caseDir)
		env.Askpass = func(string) (map[string]string, func(), error) {
			return helper, func() {}, nil
		}
	}
	if text := golden.Str(c, "askpass_error"); text != "" {
		env.Askpass = func(string) (map[string]string, func(), error) {
			return nil, nil, &plainError{Message: text}
		}
	}
	if spec := golden.Obj(golden.Value(c, "environ")); spec != nil {
		frozen := stringMapSubst(spec, caseDir)
		env.Environ = func() map[string]string { return frozen }
	}
	return env
}

// plainError 只用来演"runner 自己抛了别的异常"（异常类型名不进契约 → 会被掩成 `<ERR>`）。
type plainError struct{ Message string }

func (e *plainError) Error() string { return e.Message }

// remoteErrFromText 造一个 `*remote.Error`（金标说"要原样上抛"的那些）。
func remoteErrFromText(text string) error { return &remote.Error{Message: text} }

// mustTarget 按 case 造目标（spec + kwargs）。
func mustTarget(t *testing.T, c *pyjson.Object) remote.Target {
	t.Helper()
	target, err := remote.ParseTarget(golden.Str(c, "spec"))
	if err != nil {
		t.Fatalf("解析目标 %q 失败：%v", golden.Str(c, "spec"), err)
	}
	applyTargetOptions(&target, c)
	return target
}

// applyTargetOptions 把 case 里的 `kwargs` 覆盖到目标上（**逐字段显式赋值**：
// Go 没有 `**kwargs`，而"没写"与"写了空串"必须能区分 —— 见 `remote.Target` 的注释）。
func applyTargetOptions(target *remote.Target, c *pyjson.Object) {
	kwargs := golden.Obj(golden.Value(c, "kwargs"))
	if kwargs == nil {
		return
	}
	if golden.Has(kwargs, "root") {
		target.Root = golden.Str(kwargs, "root")
	}
	if golden.Has(kwargs, "python") {
		target.Python = golden.Str(kwargs, "python")
	}
	if golden.Has(kwargs, "identity") {
		target.Identity = golden.Str(kwargs, "identity")
	}
	if golden.Has(kwargs, "proxy_jump") {
		target.ProxyJump = golden.Str(kwargs, "proxy_jump")
	}
	if golden.Has(kwargs, "askpass_secret") {
		target.AskpassSecret = golden.Str(kwargs, "askpass_secret")
	}
	if golden.Has(kwargs, "askpass_env") {
		target.AskpassEnv = stringMap(golden.Obj(golden.Value(kwargs, "askpass_env")))
	}
}

// probeFromCase 造一个 `ProbeResult`（`plan` 组直接用金标里手写的事实）。
func probeFromCase(c *pyjson.Object) remote.ProbeResult {
	spec := golden.Obj(golden.Value(c, "probe"))
	if spec == nil {
		return remote.ProbeResult{}
	}
	return remote.ProbeResult{
		Reachable:        golden.Bool(spec, "reachable"),
		OSName:           golden.Str(spec, "os_name"),
		Arch:             golden.Str(spec, "arch"),
		Python:           golden.Str(spec, "python"),
		PythonVersion:    golden.Str(spec, "python_version"),
		Installed:        golden.Bool(spec, "installed"),
		InstalledVersion: golden.Str(spec, "installed_version"),
		Error:            golden.Str(spec, "error"),
		Raw:              golden.Str(spec, "raw"),
	}
}

// makeBundle 按 case 的 `bundle` 规格**造真文件**（与 regen 的 `make_bundle` 一一对应）。
func makeBundle(t *testing.T, caseDir string, c *pyjson.Object) string {
	t.Helper()
	spec := golden.Obj(golden.Value(c, "bundle"))
	if spec == nil {
		return filepath.Join(caseDir, "bundle.zip")
	}
	name := golden.Str(spec, "name")
	if name == "" {
		name = "bundle.zip"
	}
	path := filepath.Join(caseDir, name)
	kind := golden.Str(spec, "kind")
	switch kind {
	case "missing":
		return path
	case "dir":
		if err := os.MkdirAll(path, 0o777); err != nil {
			t.Fatalf("建目录失败：%v", err)
		}
		if !isNull(spec, "version") {
			writeText(t, filepath.Join(path, "bundle.json"),
				`{"version": `+jsonQuote(golden.Str(spec, "version"))+`}`)
		}
		return path
	case "raw":
		raw := make([]byte, golden.Int(spec, "size"))
		if err := os.WriteFile(path, raw, 0o644); err != nil {
			t.Fatalf("写文件失败：%v", err)
		}
		return path
	case "badzip":
		writeText(t, path, "not a zip at all")
		return path
	}
	handle, err := os.Create(path)
	if err != nil {
		t.Fatalf("建 zip 失败：%v", err)
	}
	defer handle.Close()
	writer := zip.NewWriter(handle)
	write := func(name, content string) {
		entry, err := writer.Create(name)
		if err != nil {
			t.Fatalf("写 zip entry 失败：%v", err)
		}
		if _, err := entry.Write([]byte(content)); err != nil {
			t.Fatalf("写 zip 内容失败：%v", err)
		}
	}
	switch kind {
	case "badjson":
		write("bundle.json", "{not json")
	case "noversion":
		write("bundle.json", `{"name": "x"}`)
	case "null_version":
		write("bundle.json", `{"version": null}`)
	case "noentry":
		write("other.json", "{}")
	default:
		write("bundle.json", `{"version": `+jsonQuote(golden.Str(spec, "version"))+`}`)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("关闭 zip 失败：%v", err)
	}
	return path
}

// ── 小工具 ───────────────────────────────────────────────────────────────────

// remoteErrText 与参考实现的异常记录同形（`RemoteError: <消息>`）。
func remoteErrText(err error) string { return "RemoteError: " + err.Error() }

// errRe 与 regen 的 `ERR_RE` **同一条规则**：Go 没有 Python 的异常类名，
// "SSH 调用失败：" 之后的细节整段掩成 `<ERR>`（§10.2 报错文案不进契约）。
var errRe = regexp.MustCompile(`(SSH 调用失败：).*`)

// channelExcRe 与 regen 的 `CHANNEL_EXC_RE` 同一条规则（只掩**开头**的异常类名）。
var channelExcRe = regexp.MustCompile(`^[A-Za-z_*][A-Za-z0-9_.*]*: `)

// maskRemote 与 regen 的 `mask()` 同一套：临时根 → `<TMP>`、真实 home → `<HOME>`、错误细节 → `<ERR>`。
func maskRemote(value any, root string) any {
	switch x := value.(type) {
	case string:
		out := strings.ReplaceAll(x, root, "<TMP>")
		if real, err := os.UserHomeDir(); err == nil && real != "" && real != "/" {
			out = strings.ReplaceAll(out, real, "<HOME>")
		}
		return errRe.ReplaceAllString(out, "${1}<ERR>")
	case map[string]any:
		out := map[string]any{}
		for key, item := range x {
			out[key] = maskRemote(item, root)
		}
		return out
	case map[string]string:
		out := map[string]any{}
		for key, item := range x {
			out[key] = maskRemote(item, root)
		}
		return out
	case []any:
		out := make([]any, 0, len(x))
		for _, item := range x {
			out = append(out, maskRemote(item, root))
		}
		return out
	}
	return value
}

// nullableMap `nil` 环境表要序列化成 `null`（"继承当前环境"），空表才是 `{}`。
func nullableMap(table map[string]string) any {
	if table == nil {
		return nil
	}
	out := map[string]any{}
	for key, value := range table {
		out[key] = value
	}
	return out
}

// stringMap 读金标里的字符串对象（缺失 / null → nil）。
func stringMap(obj *pyjson.Object) map[string]string {
	if obj == nil {
		return nil
	}
	out := map[string]string{}
	for _, field := range obj.Fields() {
		if text, ok := field.Value.(string); ok {
			out[field.Key] = text
		}
	}
	return out
}

// stringMapSubst 读金标里的字符串对象，并把 `<TMP>` 换成这条用例自己的目录（regen 的 `subst`）。
func stringMapSubst(obj *pyjson.Object, caseDir string) map[string]string {
	table := stringMap(obj)
	for key, value := range table {
		table[key] = strings.ReplaceAll(value, "<TMP>", caseDir)
	}
	return table
}

func stringsToAny(items []string) []any {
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

func writeText(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("写 %s 失败：%v", path, err)
	}
}

func jsonQuote(text string) string {
	raw, err := json.Marshal(text)
	if err != nil {
		return `""`
	}
	return string(raw)
}

// caseRoot 每条用例一个自己的目录（金标里 `<TMP>` 就是它）。
func caseRoot(t *testing.T, root, id string) string {
	t.Helper()
	path := filepath.Join(root, id)
	if err := os.MkdirAll(path, 0o777); err != nil {
		t.Fatalf("建用例目录失败：%v", err)
	}
	return path
}
