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

// 一键诊断包（`diagnostics.py`）的金标（P1 第十一包）。
//
// **这一域的判据重心是"绝不打包密钥"**：脱敏两道防线（按值形态抹 + 按键名逐行兜底）、
// 递归脱敏、`--anonymize` 抹用户名，以及 `collect()` 的**降级**
// （任何一步失败 → 记 `missing`，绝不因为某个文件读不到就产不出包）。
func TestGoldenDiag(t *testing.T) {
	cases, expected, err := golden.Load("diag")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	// 本域**有**一份 `allowed_differences.json`（1 条：本轨有意加固的 `token=<hex>` 脱敏）。
	// 早期 diag 域没有这份清单，所以这里原来不装载它 —— 等于把登记的有意差异**当没登记**
	// （清单形同虚设，且红的是"参考值 vs Go"这种没法收敛的比对）。现在照 `internal/llm` /
	// `internal/protocol` 的既有做法装载并按登记**换算**参考值。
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
			// 参考值先按**登记在案的有意差异**换算一次（见 allowed_differences.json），
			// 再逐字节比对 —— 换算之外的一切差异照样算 bug。
			//
			// ⚠ **换算对两侧是对称的**，于是它本身**对规则不敏感**：把加固规则摘掉，
			// `got` 也退化成未脱敏，两侧照样相等 ⇒ 这一句不会红。所以规则是否真在干活，
			// 靠下一句 `checkScrubRuleIsLive` 在**换算之前**的 `got` 上判（那是唯一能区分
			// "规则在" 与 "规则不在" 的地方）。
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

// ── 登记在案的有意差异（`allowed_differences.json`）────────────────────────────
//
// 目前只有一条：**引擎回环 token 出现在 URL 查询串里**（`client.py:64` 的 `?token=<32hex>`，
// 落进 uvicorn 的 access log ⇒ `engine.log`）。参考实现只按**值形态**（`sk-`/`ghp_`/…）抹，
// 认不出纯 hex 的 token，于是它原样进包；Go 侧按本轨的有意加固多抹一层（`token=***`）。
//
// 换算必须**只动登记过的那一处**、并且**必须真的动**（否则规则被摘掉后判据会静默变绿 ——
// 那正是"登记"变成"放宽"的方式）。所以两个方向都锁：① 换算后的参考值与 Go 逐字节相等；
// ② `checkScrubRuleIsLive` 反过来断言 Go 结果里**那段值真的没了**。
const (
	// goldenRawToken 用例里**故意用的假值**（32 hex，形如 `secrets.token_hex(16)`）：
	// 契约文件里只许出现它这种一眼假的形态（真 token 永不落盘，铁律 6）。
	goldenRawToken = "deadbeefdeadbeefdeadbeefdeadbeef"
	// goldenMaskedToken 加固后的**值**形态（规则保留键名，只换值 ⇒ 文本里是 `token=***`，
	// 看得见"这里被抹过"）。换算时替的是**值**那一截，不是整段 `token=…`。
	goldenMaskedToken = "***"
)

// applyAllowedSwaps 把参考值里**登记过**的形态换算成 Go 侧该有的形态（未登记 → 原样返回）。
//
// 三步：① 换掉登记过的那段值形态；② 包一层"写进文件的那些格子"；③ 修正**由它派生**的
// `summary` 里那个 KB 数字（见 regenerateSizeKB；两侧口径本来就不同，这一步是把它拉到可比）。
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

// regenerateSizeKB 修正 `summary` 里那个「约 N KB」。
//
// **为什么必须单独修**：那个数字是 `size/1024`，而两侧的"包内字节和"**本来就不同源** ——
// 参考侧的 `summary` 是在 `regen.py` 的 `mask()` **之前**算的，算的是**未掩码**的内容
// （`home` 还是真临时目录路径）；Go 侧算的是**掩码 + 脱敏之后**落进包里的内容。本轨的
// 新用例恰好跨过了 2048 门限：参考侧 2051 字节 → `2 KB`，掩码 −17、脱敏 −87 之后 1947 字节
// → `1 KB`。既有六条用例两侧都在同一个 1024–2047 区间里，所以这条派生差异**到本轨才第一次现形**
// （不是新引入的行为差异，是既有口径差被 2048 门限放大）。
//
// 做法：按**换算后**的包内文件内容重算 `size/1024`（与 Go 的 `diag.Summary` 同一算法，
// 包括"文件数 + 缺席项"那两段都直接照抄参考值），只把数字换掉；**换了就报出来**，
// 免得它悄悄吞掉别的差异。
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

// filesOfRecord 取一条 collect 记录里**写进包的那些文件**的文本（`bundle.files`）。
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

// checkScrubRuleIsLive 反向断言：登记过的那条用例，**Go 自己产出的**结果里
//
//	① 不许再有"`token=` 后面跟着那串 hex"的原始形态；
//	② 必须能看见 `token=***` 的替换痕迹。
//
// **为什么必须在"换算之前"的 `got` 上判**：`applyAllowedSwaps` 对参考值与 Go 值是**对称**的
// （两边都把那段值换成 `***`），所以换算之后的比对**对规则不敏感** —— 规则被摘掉时两侧一起
// 退化成未脱敏，照样逐字节相等。**这一条是唯一能区分"规则在"与"规则不在"的地方**
// （老实说：这条断言本身只是"存在性"判据，真正端到端的判别性在 `acceptance/diag/probe`
// 与 `acceptance/diag` 的 2.2/2.3 —— 摘掉规则那两处会红）。
//
// 反证：`_scratch/round_diaghard/probe_diag_hard.sh` 摘掉 `diag.go` 的 `tokenQueryValueRe`
// 那一层 ⇒ 这里立刻红。
func checkScrubRuleIsLive(t *testing.T, allowed golden.AllowedDifferences, id string, got any) {
	t.Helper()
	if _, registered := allowed[id]; !registered {
		return
	}
	text := pyjson.CanonicalString(got)
	// 只有"`token=` + 那段 hex"才归本轨这条规则管 —— 单看 hex 本身不行：
	// 契约里那条**刻意不归它管**的 `?token=abc`（非 hex、短值）是"保守性"的判据，
	// 用裸 hex 去判会把它误报成泄漏。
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
	// 下面这些值最终会变成**包里的 JSON 文本**，比较是逐字节的 —— 一律把金标里
	// 的保序对象原样交出去（`*pyjson.Object`），别折成 map（map 会被按键排序）。
	if spec := golden.Obj(golden.Value(c, "caps")); spec != nil {
		deps.BuildCaps = func(map[string]any) (any, error) { return spec, nil }
	} else {
		deps.BuildCaps = func(map[string]any) (any, error) {
			return nil, &plainError{Message: "本机能力表在金标里被冻结成「取不到」"}
		}
	}
	console := golden.Value(c, "console")
	if console == nil {
		// regen 的 `patched` 在 case 没给 console 时也会塞一份**冻结的**默认值。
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

// fakeStore 会话库替身（`list(limit)`）；行是**保序**对象（摘要文件比字节）。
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

// firstDiff 指出第一处差异的位置与附近内容（金标是一行长 JSON，直接打全文没法看）。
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

// asAny 把金标值原样交出去（对象折成 `map[string]any`，数组保持 `[]any`）。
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
