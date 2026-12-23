package secrets_test

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/secrets"
)

// 敏感数据仓金标（P1 第六包）。
//
// 这一层是「密钥永不落盘」与「私钥 0600 / Windows ACL」的落地处，三条真机事故在这里：
// v0.49.1（Windows 收紧权限把用户自己锁在外面）、v0.56.46（`USERNAME` 为空时 icacls 静默把
// `BUILTIN\BUILTIN` 授成完全控制 → OpenSSH 拒用私钥）、以及"松不松要看主体不看权限字母"。
//
// 注入面：平台判定（`_is_windows`）+ 命令执行（whoami/icacls，**记录 argv**）——于是
// **命令形态**在 Linux 上也能逐字对账；**POSIX 分支跑真 chmod/stat**（金标里就是真文件权限）。
func TestGoldenSecrets(t *testing.T) {
	cases, expected, err := golden.Load("secrets")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	// **整个域共用一个临时根**：用例各自的目录是 `<root>/<id>`，掩码只把 `root` 换成 `<TMP>`
	// —— 与 regen 的 `case_root()` 完全一致（每条用例一个子目录，避免 chmod/删文件互相干扰）。
	root := t.TempDir()

	t.Run("constants", func(t *testing.T) {
		constants := golden.Obj(golden.Value(expected, "constants"))
		if got := golden.Str(constants, "SECRETS_DIRNAME"); got != secrets.Dirname {
			t.Fatalf("SECRETS_DIRNAME 不一致：参考 %q / Go %q", got, secrets.Dirname)
		}
		if names := golden.Arr(constants, "__all__"); len(names) == 0 {
			t.Fatal("金标里没有 __all__（参考实现没导出任何东西？）")
		}
	})

	t.Run("dir", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "dir"))
		for _, raw := range golden.Arr(cases, "dir_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			tmp := caseRoot(t, root, id)
			config := toMap(deepSubst(golden.Value(c, "config"), tmp))
			compareJSON(t, id, maskPath(secrets.SecretsDir(config, root), root),
				golden.Value(want, id))
		}
	})

	t.Run("slug", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "slug"))
		for _, raw := range golden.Arr(cases, "slug_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			got := secrets.SlugFor(golden.Str(c, "root"), golden.Str(c, "key"))
			compareJSON(t, id, got, golden.Value(want, id))
		}
	})

	t.Run("parse_env", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "parse_env"))
		for _, raw := range golden.Arr(cases, "parse_env_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			compareJSON(t, id, secrets.ParseEnv(golden.Str(c, "text")), golden.Value(want, id))
		}
	})

	t.Run("render_env", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "render_env"))
		for _, raw := range golden.Arr(cases, "render_env_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			compareJSON(t, id, secrets.RenderEnv(toStringMap(golden.Value(c, "values"))),
				golden.Value(want, id))
		}
	})

	t.Run("loose", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "loose"))
		for _, raw := range golden.Arr(cases, "loose_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			t.Run(id, func(t *testing.T) {
				tmp := caseRoot(t, root, id)
				env, _ := envFor(t, golden.Obj(deepSubst(golden.Value(c, "facts"), tmp)), tmp)
				if spec := golden.Obj(deepSubst(golden.Value(c, "file"), tmp)); spec != nil {
					writeCaseFile(t, spec)
				}
				loose, known := secrets.PrivateKeyIsLoose(substText(c, "path", tmp), env)
				var got any
				if known {
					got = loose
				}
				compareJSON(t, id, got, golden.Value(want, id))
			})
		}
	})

	t.Run("ensure", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "ensure"))
		for _, raw := range golden.Arr(cases, "ensure_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			t.Run(id, func(t *testing.T) {
				tmp := caseRoot(t, root, id)
				env, cap := envFor(t, golden.Obj(deepSubst(golden.Value(c, "facts"), tmp)), tmp)
				path := ""
				if spec := golden.Obj(deepSubst(golden.Value(c, "file"), tmp)); spec != nil {
					path = writeCaseFile(t, spec)
				}
				result := secrets.EnsurePrivateKey(substText(c, "path", tmp), env)
				got := maskDeep(map[string]any{
					"result":     result,
					"calls":      cap.calls,
					"stderr":     normalizeErr(cap.stderr.String()),
					"final_mode": fileMode(path),
				}, root)
				compareJSON(t, id, got, golden.Value(want, id))
			})
		}
	})

	t.Run("save", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "save"))
		for _, raw := range golden.Arr(cases, "save_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			t.Run(id, func(t *testing.T) {
				tmp := caseRoot(t, root, id)
				env, cap := envFor(t, golden.Obj(deepSubst(golden.Value(c, "facts"), tmp)), tmp)
				config := toMap(deepSubst(golden.Value(c, "config"), tmp))
				store := secrets.Store{Env: env, Config: config, AppDir: root}
				path := filepath.Join(store.Dir(), golden.Str(c, "slug"))
				if existing := golden.Obj(golden.Value(c, "existing")); existing != nil {
					writeText(t, path, secrets.RenderEnv(toStringMap(existing)))
				}
				if golden.Has(c, "existing_file_chmod") {
					chmod(t, path, int(golden.Int(c, "existing_file_chmod")))
				}
				_, err := store.Save(golden.Str(c, "slug"), toStringMap(golden.Value(c, "values")),
					!golden.Has(c, "merge") || golden.Bool(c, "merge"))
				if err != nil {
					t.Fatalf("Save 失败：%v", err)
				}
				got := maskDeep(map[string]any{
					"stderr":  cap.stderr.String(),
					"content": readText(path),
					"mode":    fileMode(path),
				}, root)
				compareJSON(t, id, got, golden.Value(want, id))
			})
		}
	})

	t.Run("load", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "load"))
		for _, raw := range golden.Arr(cases, "load_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			t.Run(id, func(t *testing.T) {
				tmp := caseRoot(t, root, id)
				env, cap := envFor(t, golden.Obj(deepSubst(golden.Value(c, "facts"), tmp)), tmp)
				config := toMap(deepSubst(golden.Value(c, "config"), tmp))
				store := secrets.Store{Env: env, Config: config, AppDir: root}
				path := filepath.Join(store.Dir(), golden.Str(c, "slug"))
				if golden.Has(c, "content") {
					writeText(t, path, golden.Str(c, "content"))
				}
				if golden.Has(c, "chmod") {
					chmod(t, path, int(golden.Int(c, "chmod")))
				}
				got := maskDeep(map[string]any{
					"values": store.Load(golden.Str(c, "slug")),
					"stderr": cap.stderr.String(),
				}, root)
				compareJSON(t, id, got, golden.Value(want, id))
			})
		}
	})

	t.Run("is_path", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "is_path"))
		for _, raw := range golden.Arr(cases, "is_path_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			tmp := caseRoot(t, root, id)
			config := toMap(deepSubst(golden.Value(c, "config"), tmp))
			store := secrets.Store{Env: secrets.Env{Goos: "linux"}, Config: config, AppDir: root}
			if golden.Bool(c, "create_dir") {
				if err := mkdir(store.Dir()); err != nil {
					t.Fatalf("建目录失败：%v", err)
				}
			}
			got := store.IsPath(substText(c, "path", tmp))
			compareJSON(t, id, got, golden.Value(want, id))
		}
	})

	t.Run("mask", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "mask"))
		for _, raw := range golden.Arr(cases, "mask_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			var got string
			if golden.Has(c, "secrets") {
				got = secrets.MaskText(golden.Str(c, "text"), secretValues(golden.Value(c, "secrets")))
			} else {
				got = secrets.MaskPatterns(golden.Str(c, "text"))
			}
			compareJSON(t, id, got, golden.Value(want, id))
		}
	})
}

// ── 注入点的装配 ─────────────────────────────────────────────────────────────

type capture struct {
	calls  [][]string
	stderr *bytes.Buffer
}

func envFor(t *testing.T, facts *pyjson.Object, home string) (secrets.Env, *capture) {
	t.Helper()
	cap := &capture{calls: [][]string{}, stderr: &bytes.Buffer{}}
	if facts == nil {
		facts = pyjson.NewObject()
	}
	pending := []*pyjson.Object{}
	for _, raw := range golden.Arr(facts, "canned") {
		pending = append(pending, golden.Obj(deepSubst(raw, home)))
	}
	raise := map[string]bool{}
	for _, raw := range golden.Arr(facts, "raise_argv0") {
		if name, ok := raw.(string); ok {
			raise[strings.ToLower(name)] = true
		}
	}
	patchedEnv := map[string]string{}
	if table := golden.Obj(golden.Value(facts, "env")); table != nil {
		for _, field := range table.Fields() {
			patchedEnv[field.Key] = mustString(field.Value)
		}
	}
	patchedGetpass := golden.Bool(facts, "patch_getpass")

	env := secrets.Env{
		Windows: golden.Bool(facts, "windows"),
		Goos:    "linux",
		Stderr:  cap.stderr,
		Getenv: func(key string) string {
			if value, ok := patchedEnv[key]; ok {
				return value
			}
			return ""
		},
		GetUser: func() string {
			if patchedGetpass {
				return ""
			}
			return "suifeng"
		},
	}
	env.Run = func(argv []string, timeout time.Duration) (int, string, error) {
		args := append([]string{}, argv...)
		cap.calls = append(cap.calls, args)
		base := strings.ToLower(filepath.Base(args[0]))
		if raise[base] {
			return -1, "", fs.ErrPermission
		}
		for index, entry := range pending {
			if !sameArgs(golden.StrList(entry, "argv"), args) {
				continue
			}
			if golden.Bool(entry, "once") {
				pending = append(pending[:index], pending[index+1:]...)
			}
			return int(golden.Int(entry, "code")), golden.Str(entry, "out"), nil
		}
		return 1, "", nil
	}
	return env, cap
}

func sameArgs(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

// ── 用例文件操作 ─────────────────────────────────────────────────────────────

func caseRoot(t *testing.T, root, id string) string {
	t.Helper()
	path := filepath.Join(root, id)
	if err := mkdir(path); err != nil {
		t.Fatalf("建用例目录失败：%v", err)
	}
	return path
}

func writeCaseFile(t *testing.T, spec *pyjson.Object) string {
	t.Helper()
	path := golden.Str(spec, "path")
	writeText(t, path, golden.Str(spec, "content"))
	if golden.Has(spec, "mode") {
		chmod(t, path, int(golden.Int(spec, "mode")))
	}
	if golden.Has(spec, "chmod") {
		chmod(t, path, int(golden.Int(spec, "chmod")))
	}
	return path
}

func fileMode(path string) string {
	if path == "" {
		return ""
	}
	info, err := statFile(path)
	if err != nil {
		return "?"
	}
	return "0o" + strconv.FormatInt(int64(info.Mode().Perm()), 8)
}

// normalizeErr 与 regen 的 `ERR_TEXT_RE` **同一条规则**：报错文案不进契约（§10.2），
// 只钉"说了哪件事"（读不到 / 旧文件不可读），细节掩成 `<ERR>`。
var errTextRe = regexp.MustCompile(`((?:读不到|旧文件不可读)[^（）]*)（[^）]*）`)

func normalizeErr(text string) string {
	return errTextRe.ReplaceAllString(text, "${1}（<ERR>）")
}

// ── 占位符 / 掩码 / 小工具 ───────────────────────────────────────────────────

func deepSubst(value any, home string) any {
	switch x := value.(type) {
	case string:
		return strings.ReplaceAll(x, "<TMP>", home)
	case []any:
		out := make([]any, 0, len(x))
		for _, item := range x {
			out = append(out, deepSubst(item, home))
		}
		return out
	case *pyjson.Object:
		out := pyjson.NewObject()
		for _, field := range x.Fields() {
			out.Set(strings.ReplaceAll(field.Key, "<TMP>", home), deepSubst(field.Value, home))
		}
		return out
	}
	return value
}

// maskPath 与 regen 的 `mask()` 同一套：临时根 → `<TMP>`、真实 home → `<HOME>`
// （`dir_override_tilde` 会把 `~` 展开成真实 home，不掩就会把本机用户名带进仓库）。
func maskPath(text, home string) string {
	out := strings.ReplaceAll(text, home, "<TMP>")
	if real, err := os.UserHomeDir(); err == nil && real != "" && real != "/" {
		out = strings.ReplaceAll(out, real, "<HOME>")
	}
	return normalizeErr(out)
}

// maskDeep 递归掩码（失败文案里内嵌着路径，只掩 calls/stderr 是不够的）。
func maskDeep(value any, home string) any {
	switch x := value.(type) {
	case string:
		return maskPath(x, home)
	case map[string]any:
		out := map[string]any{}
		for key, item := range x {
			out[key] = maskDeep(item, home)
		}
		return out
	case map[string]string:
		out := map[string]string{}
		for key, item := range x {
			out[key] = maskPath(item, home)
		}
		return out
	case []any:
		out := make([]any, 0, len(x))
		for _, item := range x {
			out = append(out, maskDeep(item, home))
		}
		return out
	case [][]string:
		return maskAny(x, home)
	}
	return value
}

// substText 把 case 里的 `<TMP>` 占位符换成真实临时目录（取字符串字段用）。
func substText(c *pyjson.Object, key, home string) string {
	text, _ := deepSubst(golden.Str(c, key), home).(string)
	return text
}

// toStringMap 把金标里的对象折成 `map[string]string`（`values`/`existing` 这类键值对）。
func toStringMap(value any) map[string]string {
	out := map[string]string{}
	for key, item := range toMap(value) {
		if text, ok := item.(string); ok {
			out[key] = text
		}
	}
	return out
}

func maskAny(value [][]string, home string) [][]string {
	out := make([][]string, 0, len(value))
	for _, row := range value {
		item := make([]string, 0, len(row))
		for _, token := range row {
			item = append(item, maskPath(token, home))
		}
		out = append(out, item)
	}
	return out
}

func toMap(value any) map[string]any {
	obj, ok := value.(*pyjson.Object)
	if !ok {
		return map[string]any{}
	}
	out := map[string]any{}
	for _, field := range obj.Fields() {
		switch inner := field.Value.(type) {
		case *pyjson.Object:
			out[field.Key] = toMap(inner)
		case []any:
			list := make([]any, 0, len(inner))
			for _, item := range inner {
				if child, ok := item.(*pyjson.Object); ok {
					list = append(list, toMap(child))
				} else {
					list = append(list, item)
				}
			}
			out[field.Key] = list
		default:
			out[field.Key] = field.Value
		}
	}
	return out
}

func stringList(value any) []string {
	items, _ := value.([]any)
	out := make([]string, 0, len(items))
	for _, item := range items {
		if text, ok := item.(string); ok {
			out = append(out, text)
		}
	}
	return out
}

// secretValues 金标里的 `secrets` 既可能是数组（一组值）也可能是对象（`{键: 值}`）。
func secretValues(value any) []string {
	if obj, ok := value.(*pyjson.Object); ok {
		out := []string{}
		for _, field := range obj.Fields() {
			if text, ok := field.Value.(string); ok {
				out = append(out, text)
			}
		}
		return out
	}
	return stringList(value)
}

func compareJSON(t *testing.T, label string, got any, want any) {
	t.Helper()
	gotText := pyjson.CanonicalString(got)
	wantText := pyjson.CanonicalString(want)
	if gotText != wantText {
		t.Errorf("%s 与参考实现不一致\n  参考: %s\n  Go  : %s", label, wantText, gotText)
	}
}

func mustString(value any) string {
	text, _ := value.(string)
	return text
}
