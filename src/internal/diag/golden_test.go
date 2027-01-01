package diag_test

import (
	"archive/zip"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/diag"
	"deployfix/src/internal/golden"
	"deployfix/src/internal/pyjson"
)

func TestGoldenDiag(t *testing.T) {
	cases, expected, err := golden.Load("diag")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	allowed, err := golden.LoadAllowed("diag")
	if err != nil {
		t.Fatalf("装载允许差异清单失败：%v", err)
	}
	root := t.TempDir()

	t.Run("constants", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "constants"))
		compareJSON(t, "DEFAULT_LOG_TAIL_BYTES", diag.DefaultLogTailBytes,
			int(golden.Int(want, "DEFAULT_LOG_TAIL_BYTES")))
		compareJSON(t, "DEFAULT_SESSIONS", diag.DefaultSessions,
			int(golden.Int(want, "DEFAULT_SESSIONS")))
		compareJSON(t, "SECRET_KEYS", stringsToAny(diag.SecretKeys), golden.Value(want, "SECRET_KEYS"))
		compareJSON(t, "REDACTED", diag.Redacted, golden.Str(want, "REDACTED"))
		compareJSON(t, "README_SHA256", golden.Sha256Hex([]byte(diag.README)),
			golden.Str(want, "README_SHA256"))
	})

	t.Run("redact_toml", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "redact_toml"))
		for _, raw := range golden.Arr(cases, "redact_toml_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			compareJSON(t, id, diag.RedactTomlText(golden.Str(c, "text")), golden.Value(want, id))
		}
	})

	t.Run("redact", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "redact"))
		for _, raw := range golden.Arr(cases, "redact_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			got := diag.Redact(asAny(golden.Value(c, "value")))
			compareJSON(t, id, got, golden.Value(want, id))
		}
	})

	t.Run("anonymize", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "anonymize"))
		for _, raw := range golden.Arr(cases, "anonymize_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			got := diag.AnonymizePaths(golden.Str(c, "text"), golden.Str(c, "username"))
			compareJSON(t, id, got, golden.Value(want, id))
		}
	})

	t.Run("tail_bytes", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "tail_bytes"))
		for _, raw := range golden.Arr(cases, "tail_bytes_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			caseDir := caseRoot(t, root, "tb-"+id)
			path := filepath.Join(caseDir, "engine.log")
			if text := golden.Str(c, "hex"); text != "" {
				raw, err := hex.DecodeString(text)
				if err != nil {
					t.Fatalf("%s：hex 解不开：%v", id, err)
				}
				writeBytes(t, path, raw)
			} else {
				writeText(t, path, golden.Str(c, "text"))
			}
			limit := 200000
			if golden.Has(c, "limit") {
				limit = int(golden.Int(c, "limit"))
			}
			text, err := diag.TailBytes(path, limit)
			if err != nil {
				t.Fatalf("%s：读尾部失败：%v", id, err)
			}
			compareJSON(t, id, maskConn(text, root), golden.Value(want, id))
		}
	})

	t.Run("collect", func(t *testing.T) {
		bucket := golden.Obj(golden.Value(expected, "collect"))
		for _, raw := range golden.Arr(cases, "collect_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			caseDir := caseRoot(t, root, "co-"+id)
			home := filepath.Join(caseDir, "home")
			if err := os.MkdirAll(home, 0o777); err != nil {
				t.Fatalf("建 home 失败：%v", err)
			}
			configPath := filepath.Join(home, "config.toml")
			if text := golden.Str(c, "config_text"); text != "" {
				writeText(t, configPath, text)
			}
			logPath := filepath.Join(home, "engine.log")
			if text := golden.Str(c, "engine_log_text"); text != "" {
				writeText(t, logPath, text)
			}
			store := &fakeStore{rows: golden.Arr(c, "sessions")}
			deps := injectedDeps(c, configPath, logPath, caseDir)
			deps.ListSessions = store.list
			opts := diag.CollectOptions{
				Config:        asMap(golden.Obj(golden.Value(c, "config"))),
				WithSelfcheck: golden.Bool(c, "with_selfcheck"),
				Sessions:      20,
				LogTailBytes:  diag.DefaultLogTailBytes,
				Anonymize:     golden.Bool(c, "anonymize"),
			}
			if golden.Has(c, "sessions_limit") {
				opts.Sessions = int(golden.Int(c, "sessions_limit"))
			}
			if golden.Has(c, "log_tail_bytes") {
				opts.LogTailBytes = int(golden.Int(c, "log_tail_bytes"))
			}
			bundle := deps.Collect(opts)
			files := map[string]any{}
			for name, payload := range bundle.Files {
				files[name] = string(payload)
			}
			missing := []any{}
			for _, item := range bundle.Missing {
				reason := item["reason"]
				reason = excPrefixRe.ReplaceAllString(reason, "${1}<ERR>: ")
				missing = append(missing, map[string]any{"item": item["item"], "reason": reason})
			}
			got := map[string]any{
				"bundle": map[string]any{"files": files, "missing": missing,
					"meta": bundle.Meta},
				"summary":     diag.Summary(bundle),
				"store_limit": store.limitSeen,
			}
			checkScrubRuleIsLive(t, allowed, id, got)
			want := applyAllowedSwaps(t, allowed, id, golden.Value(bucket, id))
			got = swapRegisteredToken(t, id, got).(map[string]any)
			compareJSON(t, id, maskConn(got, root), want)
		}
	})

	t.Run("write_bundle", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "write_bundle"))
		for _, raw := range golden.Arr(cases, "write_bundle_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			bundle := diag.NewBundle()
			bundle.Meta = pyjson.NewObjectFrom(pyjson.F("deployfix", "9.9.9"))
			if spec := golden.Obj(golden.Value(c, "files")); spec != nil {
				for _, field := range spec.Fields() {
					bundle.AddText(field.Key, golden.Str(spec, field.Key))
				}
			}
			for _, item := range golden.Arr(c, "missing") {
				entry := golden.Obj(item)
				bundle.Skip(golden.Str(entry, "item"), golden.Str(entry, "reason"))
			}
			outDir := caseRoot(t, root, "wb-"+id)
			path, err := diag.WriteBundle(bundle, outDir, golden.Str(c, "name"),
				time.Date(2026, 9, 19, 0, 0, 0, 0, time.UTC))
			if err != nil {
				t.Fatalf("%s：写 zip 失败：%v", id, err)
			}
			names, manifest := readZip(t, path)
			kind := "custom"
			if golden.Str(c, "name") == "" {
				kind = "stamped"
			}
			got := map[string]any{"filename_kind": kind, "names": names,
				"manifest": manifest, "exists": pathExists(path)}
			compareJSON(t, id, maskConn(got, root), golden.Value(want, id))
		}
	})

	t.Run("summary", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "summary"))
		for _, raw := range golden.Arr(cases, "summary_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			bundle := diag.NewBundle()
			if spec := golden.Obj(golden.Value(c, "files")); spec != nil {
				for _, field := range spec.Fields() {
					text := golden.Str(spec, field.Key)
					if golden.Int(c, "pad") > 0 && field.Key == "a.txt" {
						text = text + strings.Repeat("x", int(golden.Int(c, "pad")))
					}
					bundle.AddText(field.Key, text)
				}
			}
			for _, item := range golden.Arr(c, "missing") {
				entry := golden.Obj(item)
				bundle.Skip(golden.Str(entry, "item"), golden.Str(entry, "reason"))
			}
			compareJSON(t, id, diag.Summary(bundle), golden.Value(want, id))
		}
	})

	t.Run("is_empty_dir", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "is_empty_dir"))
		for _, raw := range golden.Arr(cases, "is_empty_dir_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			caseDir := caseRoot(t, root, "ed-"+id)
			if golden.Bool(c, "file") {
				writeText(t, filepath.Join(caseDir, "f.txt"), "x")
			}
			target := caseDir
			if golden.Bool(c, "missing") {
				target = filepath.Join(caseDir, "nope")
			}
			compareJSON(t, id, diag.IsEmptyDir(target), golden.Value(want, id))
		}
	})

	t.Run("env_hint", func(t *testing.T) {
		want := golden.Value(expected, "env_hint")
		deps := diag.System()
		deps.PlatformSystem = "FrozenOS"
		deps.PlatformRelease = "9.9"
		deps.RuntimeVersion = "3.10.12"
		got := deps.EnvHint(map[string]string{})
		compareJSON(t, "env_hint", got, want)
	})
}

const (
	goldenRawToken    = "deadbeefdeadbeefdeadbeefdeadbeef"
	goldenMaskedToken = "***"
)

func applyAllowedSwaps(t *testing.T, allowed golden.AllowedDifferences, id string, want any) any {
	t.Helper()
	if _, registered := allowed[id]; !registered {
		return want
	}
	return swapRegisteredToken(t, id, want)
}

// swapRegisteredToken 递归把 `goldenRawToken` 换成 `goldenMaskedToken`，并修正派生出来的 KB。
func swapRegisteredToken(t *testing.T, id string, value any) any {
	t.Helper()
	swapped := swapTokenValue(t, value)
	regenerateSizeKB(t, swapped)
	return swapped
}

// swapTokenValue 递归把 `goldenRawToken` 换成 `goldenMaskedToken`（纯值替换，不动 summary）。
func swapTokenValue(t *testing.T, value any) any {
	t.Helper()
	switch item := value.(type) {
	case string:
		return strings.ReplaceAll(item, goldenRawToken, goldenMaskedToken)
	case *pyjson.Object:
		out := pyjson.NewObject()
		for _, field := range item.Fields() {
			out.Set(field.Key, swapTokenValue(t, field.Value))
		}
		return out
	case map[string]any:
		// Go 侧的组织形态（`bundle.Files` 折成 map 之后）也要钻进去。
		out := map[string]any{}
		for key, entry := range item {
			out[key] = swapTokenValue(t, entry)
		}
		return out
	case []any:
		out := make([]any, 0, len(item))
		for _, entry := range item {
			out = append(out, swapTokenValue(t, entry))
		}
		return out
	}
	return value
}

func regenerateSizeKB(t *testing.T, value any) {
	t.Helper()
	record := golden.Obj(value)
	if record == nil {
		// Go 侧那一半是 `map[string]any`（`got`），也要能修。
		mapped, ok := value.(map[string]any)
		if !ok {
			return
		}
		regenerateSizeKBInMap(t, mapped)
		return
	}
	summary, ok := record.Get("summary")
	if !ok {
		return
	}
	text, ok := summary.(string)
	if !ok {
		return
	}
	files := filesOfRecord(record)
	size := 0
	for _, payload := range files {
		size += len(payload)
	}
	wantKB := size / 1024
	match := sizeKBRe.FindStringSubmatch(text)
	if match == nil {
		return
	}
	gotKB := 0
	if _, err := fmt.Sscanf(match[1], "%d", &gotKB); err != nil {
		return
	}
	if gotKB == wantKB {
		return
	}
	t.Logf("summary 的 KB 按脱敏后的包内内容重算：参考 %d KB → %d KB（字节和 %d）",
		gotKB, wantKB, size)
	record.Set("summary", sizeKBRe.ReplaceAllString(text, "（约 "+fmt.Sprint(wantKB)+" KB）"))
}

// regenerateSizeKBInMap 同上，但对象是 Go 侧的 `map[string]any` 形态。
func regenerateSizeKBInMap(t *testing.T, record map[string]any) {
	t.Helper()
	text, ok := record["summary"].(string)
	if !ok {
		return
	}
	size := 0
	if bundle, ok := record["bundle"].(map[string]any); ok {
		if files, ok := bundle["files"].(map[string]any); ok {
			for _, payload := range files {
				if body, ok := payload.(string); ok {
					size += len(body)
				}
			}
		}
	}
	wantKB := size / 1024
	match := sizeKBRe.FindStringSubmatch(text)
	if match == nil {
		return
	}
	gotKB := 0
	if _, err := fmt.Sscanf(match[1], "%d", &gotKB); err != nil {
		return
	}
	if gotKB == wantKB {
		return
	}
	t.Logf("summary 的 KB 按脱敏后的包内内容重算：Go %d KB → %d KB（字节和 %d）",
		gotKB, wantKB, size)
	record["summary"] = sizeKBRe.ReplaceAllString(text, "（约 "+fmt.Sprint(wantKB)+" KB）")
}

func filesOfRecord(record *pyjson.Object) map[string]string {
	out := map[string]string{}
	bundle, ok := record.Get("bundle")
	if !ok {
		return out
	}
	filesObj := golden.Obj(golden.Value(golden.Obj(bundle), "files"))
	if filesObj == nil {
		return out
	}
	for _, field := range filesObj.Fields() {
		if payload, ok := field.Value.(string); ok {
			out[field.Key] = payload
		}
	}
	return out
}

// sizeKBRe 认 `summary` 里那一段「（约 N KB）」。
var sizeKBRe = regexp.MustCompile(`（约 (\d+) KB）`)

func checkScrubRuleIsLive(t *testing.T, allowed golden.AllowedDifferences, id string, got any) {
	t.Helper()
	if _, registered := allowed[id]; !registered {
		return
	}
	text := pyjson.CanonicalString(got)
	if strings.Contains(text, "token="+goldenRawToken) {
		t.Errorf("%s 已登记有意差异（日志里的裸 token 应当被抹），但 Go 产出的结果里仍有 "+
			"`token=%s` 的原始形态：脱敏规则没生效（见 internal/diag/diag.go 的 tokenQueryValueRe）",
			id, goldenRawToken)
	}
	if !strings.Contains(text, "token="+goldenMaskedToken) {
		t.Errorf("%s 已登记有意差异，但 Go 结果里看不到 %q —— 替换文案变了或规则没被走到",
			id, "token="+goldenMaskedToken)
	}
	// 保守性：不在目标形态里的普通文本不许被误伤（契约里那条 `?token=abc` 就是判据）。
	if !strings.Contains(text, "token=abc") {
		t.Errorf("%s 的保守性判据没了：Go 结果里看不到 `token=abc`（不该被误伤的普通文本）", id)
	}
}

// ── 注入点的装配 ─────────────────────────────────────────────────────────────

// injectedDeps 把"读这台机器"的那些输入全换掉（与 regen 的 `patched` 一一对应）。
func injectedDeps(c *pyjson.Object, configPath, logPath, caseDir string) diag.Deps {
	deps := diag.System()
	deps.Environ = func() map[string]string { return map[string]string{} }
	deps.Now = func() time.Time { return time.Date(2026, 9, 19, 0, 0, 0, 0, time.UTC) }
	deps.Version = "9.9.9"
	deps.RuntimeVersion = "3.10.12"
	deps.Platform = "FrozenOS-9.9-x86_64"
	deps.PlatformSystem = "FrozenOS"
	deps.PlatformRelease = "9.9"
	deps.Executable = "/opt/py/python3"
	deps.Username = "tester"
	deps.LoadConfig = func() map[string]any { return map[string]any{} }
	deps.AppDir = func() string { return filepath.Join(caseDir, "home") }
	deps.ConfigPath = func() string { return configPath }
	deps.EngineLogPath = func() string { return logPath }
	if spec := golden.Obj(golden.Value(c, "caps")); spec != nil {
		deps.BuildCaps = func(map[string]any) (any, error) { return spec, nil }
	} else {
		deps.BuildCaps = func(map[string]any) (any, error) {
			return nil, &plainError{Message: "本机能力表在金标里被冻结成「取不到」"}
		}
	}
	console := golden.Value(c, "console")
	if console == nil {
		console = pyjson.NewObjectFrom(
			pyjson.F("platform", "posix"), pyjson.F("frozen", false),
			pyjson.F("has_console", false), pyjson.F("window_visible", false))
	}
	deps.ConsoleState = func() any { return console }
	if engine := golden.Value(c, "engine"); engine != nil {
		deps.EngineInfo = func() any { return engine }
	}
	toolchains := golden.Arr(c, "toolchains")
	deps.ListToolchains = func(map[string]any) (any, error) { return toolchains, nil }
	if counts := golden.Value(c, "selfcheck_counts"); counts != nil {
		report := pyjson.NewObjectFrom(pyjson.F("counts", counts),
			pyjson.F("checks", golden.Arr(c, "selfcheck_checks")))
		deps.RunSelfcheck = func(map[string]any) (any, error) { return report, nil }
	} else {
		deps.RunSelfcheck = func(map[string]any) (any, error) {
			return pyjson.NewObjectFrom(pyjson.F("counts", pyjson.NewObject()),
				pyjson.F("checks", []any{})), nil
		}
	}
	return deps
}

type fakeStore struct {
	rows      []any
	limitSeen int
}

func (f *fakeStore) list(limit int) (any, error) {
	f.limitSeen = limit
	if limit > len(f.rows) {
		limit = len(f.rows)
	}
	return f.rows[:limit], nil
}

type plainError struct{ Message string }

func (e *plainError) Error() string { return e.Message }

// ── 小工具 ───────────────────────────────────────────────────────────────────

// excPrefixRe 与 regen 的 `EXC_PREFIX_RE` 同一条规则（只掩异常类名，保留分隔符）。
var excPrefixRe = regexp.MustCompile(`(^|[：:])[A-Za-z_*][A-Za-z0-9_.*]*: `)

func compareJSON(t *testing.T, label string, got any, want any) {
	t.Helper()
	gotText := pyjson.CanonicalString(got)
	wantText := pyjson.CanonicalString(want)
	if gotText == wantText {
		return
	}
	t.Errorf("%s 与参考实现不一致\n  %s\n  参考: %s\n  Go  : %s",
		label, firstDiff(wantText, gotText), excerpt(wantText, gotText), excerpt(gotText, wantText))
}

func firstDiff(want, got string) string {
	limit := len(want)
	if len(got) < limit {
		limit = len(got)
	}
	at := 0
	for at < limit && want[at] == got[at] {
		at++
	}
	start := at - 120
	if start < 0 {
		start = 0
	}
	end := at + 120
	if end > limit {
		end = limit
	}
	return fmt.Sprintf("首处差异 @%d\n  参考: …%s…\n  Go  : …%s…",
		at, want[start:end], got[start:end])
}

// excerpt 取 `other` 在首处差异附近的一段（用来对照）。
func excerpt(text, other string) string {
	limit := len(text)
	if len(other) < limit {
		limit = len(other)
	}
	at := 0
	for at < limit && text[at] == other[at] {
		at++
	}
	start := at - 60
	if start < 0 {
		start = 0
	}
	end := at + 180
	if end > len(text) {
		end = len(text)
	}
	return text[start:end]
}

func maskConn(value any, root string) any {
	switch x := value.(type) {
	case string:
		out := strings.ReplaceAll(x, root, "<TMP>")
		if real, err := os.UserHomeDir(); err == nil && real != "" && real != "/" {
			out = strings.ReplaceAll(out, real, "<HOME>")
		}
		return out
	case map[string]any:
		out := map[string]any{}
		for key, item := range x {
			out[key] = maskConn(item, root)
		}
		return out
	case *pyjson.Object:
		// 保序对象也要钻进掩码里（否则 meta 里的临时目录就漏进比对文本了）。
		out := pyjson.NewObject()
		for _, field := range x.Fields() {
			out.Set(field.Key, maskConn(field.Value, root))
		}
		return out
	case []any:
		out := make([]any, 0, len(x))
		for _, item := range x {
			out = append(out, maskConn(item, root))
		}
		return out
	}
	return value
}

func asAny(value any) any {
	switch item := value.(type) {
	case *pyjson.Object:
		return asMap(item)
	case []any:
		out := make([]any, 0, len(item))
		for _, entry := range item {
			out = append(out, asAny(entry))
		}
		return out
	}
	return value
}

func asMap(obj *pyjson.Object) map[string]any {
	if obj == nil {
		return nil
	}
	out := map[string]any{}
	for _, field := range obj.Fields() {
		out[field.Key] = asAny(field.Value)
	}
	return out
}

func asMapList(items []any) []map[string]any {
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		if mapped := asMap(golden.Obj(item)); mapped != nil {
			out = append(out, mapped)
		}
	}
	return out
}

func toAnyList(rows []map[string]any) []any {
	out := make([]any, 0, len(rows))
	for _, row := range rows {
		out = append(out, row)
	}
	return out
}

func readZip(t *testing.T, path string) ([]any, map[string]any) {
	t.Helper()
	archive, err := zip.OpenReader(path)
	if err != nil {
		t.Fatalf("打开 zip 失败：%v", err)
	}
	defer archive.Close()
	names := []string{}
	manifest := map[string]any{}
	for _, entry := range archive.File {
		names = append(names, entry.Name)
		if entry.Name != "manifest.json" {
			continue
		}
		handle, err := entry.Open()
		if err != nil {
			t.Fatalf("读 manifest 失败：%v", err)
		}
		raw, err := io.ReadAll(handle)
		handle.Close()
		if err != nil {
			t.Fatalf("读 manifest 失败：%v", err)
		}
		value := asAny(decodeAny(raw))
		if mapped, ok := value.(map[string]any); ok {
			manifest = mapped
		}
	}
	sort.Strings(names)
	out := make([]any, 0, len(names))
	for _, name := range names {
		out = append(out, name)
	}
	return out, manifest
}

func decodeAny(raw []byte) any {
	value, err := pyjson.Decode(raw)
	if err != nil {
		return string(raw)
	}
	return value
}

func stringsToAny(items []string) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

func caseRoot(t *testing.T, root, id string) string {
	t.Helper()
	path := filepath.Join(root, id)
	if err := os.MkdirAll(path, 0o777); err != nil {
		t.Fatalf("建用例目录失败：%v", err)
	}
	return path
}

func writeText(t *testing.T, path, content string) {
	t.Helper()
	writeBytes(t, path, []byte(content))
}

func writeBytes(t *testing.T, path string, payload []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
		t.Fatalf("建父目录失败：%v", err)
	}
	if err := os.WriteFile(path, payload, 0o644); err != nil {
		t.Fatalf("写 %s 失败：%v", path, err)
	}
}

func pathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

var _ = json.Marshal
