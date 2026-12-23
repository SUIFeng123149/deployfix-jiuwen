package release_test

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"strings"
	"testing"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/release"
)

// `releaseapply`（`release.py` 的应用那一段 600+ 行）金标重放（P4 第十一块）。
//
// 冻的是**更新/应用链**的四类判据：
//
//  1. **延时替换脚本的逐字节正文**（`\r\n`、`%~dp0`、纯 ASCII、末尾 `pause`）+
//     `.update/payload` 的**搬**（不是原地留）+ `_is_deferred_package` 的"不许清 `.update`"；
//  2. **先验后换**的第一步（`_stage_and_probe` 的 **zip 那条路**：摊开 → 找产物 →
//     真跑一次 `version` → 取最后一段版本号；不是产物就如实报错）；
//  3. **改名换位**的整条链（没有清单就拒 / 已经是最新就不动 / `app/` → `app.old-<旧版本>` /
//     **keep_root** 装法 / 版本对不上就**回滚**（含清单改回）/ 挪不动就放弃）；
//  4. **另外两种形态各做各的事**（AppImage = 换文件 + ELF 头结构检查 + 失败回滚；
//     deb = 只给 `sudo dpkg -i …`，**提权永不代跑**）。
//
// **注入面与 regen.py 一一对应**：假文件系统（三个 Path 命名空间 + **真 `shutil` 模块**的
// copy2/rmtree/move + `os.replace`）/ 假 `tempfile.mkdtemp`（确定路径）/ 假 `extract_zip` /
// 假 `read_manifest` / 假 `install` / 假 `inspect_deb` / 假 runner。
// 金标重放时 `GateEnv` 一律"全开"—— 走的是**注入的假件**，生产闸门由
// `assembly_test.go` 的哨兵单测与真机验收 `acceptance/57` 单独钉（别在金标里验闸门）。
func TestGoldenReleaseApply(t *testing.T) {
	// 与 cases.json 对账：改完 cases.json 记得同步改这里（少一条就是"用例被静默丢掉"）。
	const wantCases = 24

	cases, expected, err := golden.Load("releaseapply")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	cases = expandReleaseCase(cases)
	bucket := golden.Obj(golden.Value(expected, "cases"))
	if bucket == nil {
		t.Fatal("金标里没有 cases")
	}
	seen := 0
	for _, raw := range golden.Arr(cases, "cases") {
		c := golden.Obj(raw)
		id := golden.Str(c, "id")
		want := golden.Obj(golden.Value(bucket, id))
		if want == nil {
			t.Fatalf("用例 %s 在金标里没有期望值", id)
		}
		seen++
		got := maskReleaseResult(runReleaseApplyCase(t, c))
		gotCanon, wantCanon := pyjson.CanonicalString(got), pyjson.CanonicalString(want)
		if gotCanon != wantCanon {
			t.Errorf("%s 不一致\n  参考: %s\n  Go  : %s", id,
				shortenRelease(wantCanon, 1600), shortenRelease(gotCanon, 1600))
		}
	}
	if seen != wantCases {
		t.Errorf("金标里共有 %d 条用例，实际遍历到 %d 条", wantCases, seen)
	}
}

// ── 假件（`relFake` 的包装：只覆盖"目录级 / 带额外表"的那几条）──────────────
//
// 为什么要包一层：`relFake` 的 `Rename` / `RemoveAll` 只处理**文件**，而这一域的核心动作
// 恰好是**目录级改名换位**（`app/` → `app.old-*`、`staging` → `payload`）……
// 包一层 = 老域的行为**一个字节不变**（`relFake` 里那三条方法不动），
// 新域走包装层的目录语义。三条**新命名原语**里 `Move` / `Chmod` / `InstallManifest`
// 直接实现在 `relFake` 上（它们没有"文件 vs 目录"的分歧），`ExtractZip` 要额外的表 ⇒ 包装层。
type applyFake struct {
	*relFake
	extracts    map[string]map[string]string
	installs    map[string]string
	installFail map[string]bool
	debs        map[string]string
	debFail     map[string]bool
}

// ── `release.FileSystem` 在 P4 第十一块新增的四条命名原语 ────────────────────
//
// 加在 `relFake` 上是为了**满足接口**（老域那 125 条用例一条都走不到它们 ——
// 那些路径只有 `apply.go` 才有）。实现是真的，不是桩：`Move` 目录级、`Chmod` 记
// `unwritable`、`InstallManifest` 读虚拟表（容忍 BOM）；`ExtractZip` 需要用例声明的
// 解包表（在 `applyFake` 上）⇒ 这里**响亮报错**，绝不静默返回一个"看起来解开了"的空目录。
func (f *relFake) Move(source, target string) error {
	f.record(pyjson.F("move", []any{source, target}))
	if f.unwritable[source] {
		return applyPermissionError{}
	}
	return moveTreeOn(f, source, target)
}

func (f *relFake) Chmod(path string, mode uint32) error {
	f.record(pyjson.F("chmod", []any{path, int(mode)}))
	if f.unwritable[path] {
		return applyPermissionError{}
	}
	return nil
}

func (f *relFake) InstallManifest(root string) *pyjson.Object {
	f.record(pyjson.F("read_install_manifest", strings.TrimRight(root, "/")))
	text, present := f.files[strings.TrimRight(root, "/")+"/"+release.InstallManifestName]
	if !present {
		return nil
	}
	obj, err := pyjson.DecodeObject([]byte(strings.TrimPrefix(text, "\uFEFF")))
	if err != nil {
		return nil
	}
	return obj
}

func (f *relFake) ExtractZip(archive, target string) error {
	return errors.New("relFake.ExtractZip：解包表在 applyFake 上（老域的用例不该走到这里）")
}

// deps 组装注入面（`GateEnv` 全开；`ErrorType` 换成这一域那一份假件类名）。
func (f *applyFake) deps() release.Deps {
	d := f.relFake.deps()
	// **FS 必须是包装层**（`relFake.deps()` 塞的是内层实例）。
	d.FS = f
	d.ErrorType = applyErrorType
	return d
}

// applyPermissionError 复刻假件里那个 `PermissionError(13, "Permission denied")` 的
// 两个可观察面：类名（`deps.ErrorType` 归类）与 `str(exc)`（CPython 的 `OSError.__str__`）。
type applyPermissionError struct{}

func (applyPermissionError) Error() string { return "[Errno 13] Permission denied" }

func (applyPermissionError) Unwrap() error { return os.ErrPermission }

// applyInstallError 复刻 `client_installer.ClientInstallError`（假安装器抛的那一个）。
type applyInstallError struct{ Msg string }

func (e applyInstallError) Error() string { return e.Msg }

// applyErrorType 复刻 `type(exc).__name__`（**本域的异常全部来自假件**，所以能逐字对齐；
// 这与 `release` 域"只冻类名"的口径不同 —— 那里的异常来自 CPython stdlib）。
func applyErrorType(err error) string {
	if err == nil {
		return ""
	}
	var install applyInstallError
	if errors.As(err, &install) {
		return "ClientInstallError"
	}
	switch {
	case errors.Is(err, os.ErrPermission):
		return "PermissionError"
	case errors.Is(err, os.ErrNotExist):
		return "FileNotFoundError"
	}
	return "OSError"
}

func (f *applyFake) ExtractZip(archive, target string) error {
	f.record(pyjson.F("extract_zip", []any{archive, target}))
	entries, present := f.extracts[archive]
	if !present {
		return os.ErrNotExist
	}
	f.dirs[strings.TrimRight(target, "/")] = true
	for relative, text := range entries {
		f.files[strings.TrimRight(target, "/")+"/"+relative] = text
	}
	return nil
}

// Rename 复刻 `Path.rename`（**目录级也要成立** —— `app/` → `app.old-*`）。
func (f *applyFake) Rename(source, target string) error {
	f.record(pyjson.F("rename", []any{source, target}))
	if f.unwritable[source] {
		return applyPermissionError{}
	}
	return moveTreeOn(f.relFake, source, target)
}

// RemoveAll 复刻 `shutil.rmtree`（**连目录一起删** —— `fs` 视图里要看得出来）。
func (f *applyFake) RemoveAll(path string) error {
	f.record(pyjson.F("rmtree", path))
	if f.unwritable[path] {
		return applyPermissionError{}
	}
	dropTreeOn(f.relFake, path)
	return nil
}

// RemoveTemp 复刻 `shutil.rmtree(staging, ignore_errors=True)`（摊开失败 / 用完就删）。
//
// **记账**：`release` 域把临时目录排除在契约外（`RemoveTemp` 不记账），但这一域的
// `calls` 要能证明"用完的 staging 真的删了"（参考实现那次 `shutil.rmtree` 在
// `regen.py` 里**记进 `calls`**）—— 所以这里记 `rmtree`，与参考侧同形。
func (f *applyFake) RemoveTemp(path string) error {
	f.record(pyjson.F("rmtree", path))
	dropTreeOn(f.relFake, path)
	return nil
}

// moveTreeOn 在虚拟表上做"改名换位"（目录 + 其下所有条目）。
func moveTreeOn(f *relFake, source, target string) error {
	moved := false
	if text, present := f.files[source]; present {
		f.files[target] = text
		delete(f.files, source)
		moved = true
	}
	if data, present := f.binaries[source]; present {
		f.binaries[target] = data
		delete(f.binaries, source)
		moved = true
	}
	if f.dirs[source] {
		delete(f.dirs, source)
		f.dirs[target] = true
		moved = true
	}
	prefix := strings.TrimRight(source, "/") + "/"
	for _, key := range sortedRelKeys(f.files) {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		f.files[target+"/"+strings.TrimPrefix(key, prefix)] = f.files[key]
		delete(f.files, key)
		moved = true
	}
	for _, key := range sortedRelKeys(f.binaries) {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		f.binaries[target+"/"+strings.TrimPrefix(key, prefix)] = f.binaries[key]
		delete(f.binaries, key)
		moved = true
	}
	for _, key := range sortedRelTrue(f.dirs) {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		delete(f.dirs, key)
		f.dirs[target+"/"+strings.TrimPrefix(key, prefix)] = true
		moved = true
	}
	if !moved {
		return os.ErrNotExist
	}
	return nil
}

// dropTreeOn 删掉一个目录（含其下所有条目）。
func dropTreeOn(f *relFake, path string) {
	delete(f.files, path)
	delete(f.binaries, path)
	delete(f.dirs, path)
	prefix := strings.TrimRight(path, "/") + "/"
	for _, key := range sortedRelKeys(f.files) {
		if strings.HasPrefix(key, prefix) {
			delete(f.files, key)
		}
	}
	for _, key := range sortedRelKeys(f.binaries) {
		if strings.HasPrefix(key, prefix) {
			delete(f.binaries, key)
		}
	}
	for _, key := range sortedRelTrue(f.dirs) {
		if strings.HasPrefix(key, prefix) {
			delete(f.dirs, key)
		}
	}
}

// install 是 `apply_update(..., installer=…)` 那条缝的假件（**Go 侧必须显式注入**，
// 见 `apply.go` 文件头"有意差异 ①"）。
func (f *applyFake) install(deps release.Deps, source, root string, force, keepRoot bool) (release.InstallOutcome, error) {
	f.record(pyjson.F("install", []any{source, root, force, keepRoot}))
	if f.installFail[source] {
		return release.InstallOutcome{}, applyInstallError{Msg: "假的安装失败"}
	}
	return release.InstallOutcome{Version: f.installs[source]}, nil
}

// inspectDeb 是 `apply_deb_update(..., Inspector=…)` 那条缝的假件。
func (f *applyFake) inspectDeb(path string) (*pyjson.Object, error) {
	f.record(pyjson.F("inspect_deb", path))
	if f.debFail[path] {
		return nil, os.ErrNotExist
	}
	return pyjson.NewObjectFrom(pyjson.F("control", f.debs[path])), nil
}

func newApplyFake(c *pyjson.Object) *applyFake {
	fake := &applyFake{
		relFake:     newRelFake(c),
		extracts:    map[string]map[string]string{},
		installs:    relStringTable(c, "installs"),
		installFail: relStringSet(c, "install_fail"),
		debs:        relStringTable(c, "debs"),
		debFail:     relStringSet(c, "deb_fail"),
	}
	if table := golden.Obj(golden.Value(c, "extracts")); table != nil {
		for _, field := range table.Fields() {
			entries := map[string]string{}
			if inner := golden.Obj(field.Value); inner != nil {
				for _, entry := range inner.Fields() {
					entries[entry.Key] = asRelString(entry.Value)
				}
			}
			fake.extracts[field.Key] = entries
		}
	}
	return fake
}

// relStringSet 读一个"路径清单"字段（`["/a", …]` → set）。
func relStringSet(c *pyjson.Object, key string) map[string]bool {
	out := map[string]bool{}
	for _, raw := range golden.Arr(c, key) {
		out[asRelString(raw)] = true
	}
	return out
}

// ── 逐条用例（`fn` 分派：与 regen.py 的 DISPATCH **一一对应**）──────────────
//
// **外壳照 regen 的 `run_case`**：分派函数的返回体放在 `result` 下，`calls` 与它平级
// （`{"result": …, "calls": […]}`）—— 少了这一层，每条用例都会红在"Go 少了 calls"上。
func runReleaseApplyCase(t *testing.T, c *pyjson.Object) any {
	t.Helper()
	fake := newApplyFake(c)
	inner := runReleaseApplyInner(t, fake, fake.deps(), c)
	return pyjson.NewObjectFrom(pyjson.F("result", inner), pyjson.F("calls", fake.callsAny()))
}

func runReleaseApplyInner(t *testing.T, fake *applyFake, engine release.Deps, c *pyjson.Object) any {
	t.Helper()
	fn := golden.Str(c, "fn")
	switch fn {
	case "deferred_script_text":
		text := release.DeferredScriptText(golden.Str(c, "exe_rel"))
		digest := sha256.Sum256([]byte(text))
		ascii := true
		for _, r := range text {
			if r > 127 {
				ascii = false
			}
		}
		return pyjson.NewObjectFrom(
			pyjson.F("text", text),
			pyjson.F("is_ascii", ascii),
			pyjson.F("crlf_count", strings.Count(text, "\r\n")),
			pyjson.F("lf_only", strings.Count(strings.ReplaceAll(text, "\r\n", ""), "\n")),
			pyjson.F("sha256", hex.EncodeToString(digest[:])),
			pyjson.F("bytes", len(text)),
		)
	case "is_deferred_package":
		return pyjson.NewObjectFrom(pyjson.F("is_deferred",
			release.IsDeferredPackage(golden.Str(c, "root"), golden.Str(c, "package"))))
	case "cleanup_pending":
		return pyjson.NewObjectFrom(
			pyjson.F("cleaned", release.CleanupPending(engine, golden.Str(c, "root"))),
			pyjson.F("fs", fake.fsView()))
	case "cleanup_backups":
		removed := release.CleanupBackups(engine, golden.Str(c, "root"), golden.Str(c, "keep"))
		return pyjson.NewObjectFrom(pyjson.F("removed", stringsToAnyRel(removed)),
			pyjson.F("fs", fake.fsView()))
	case "prepare_deferred_apply":
		script := release.PrepareDeferredApply(engine, golden.Str(c, "root"), golden.Str(c, "staging"))
		value := any(nil)
		if script != "" {
			value = script
		}
		return pyjson.NewObjectFrom(pyjson.F("script", value), pyjson.F("fs", fake.fsView()))
	case "stage_and_probe":
		staging, version, note := release.StageAndProbe(engine, golden.Str(c, "package"),
			applyRunner(c), 180)
		staged := any(nil)
		if staging != "" {
			staged = staging
		}
		return pyjson.NewObjectFrom(
			pyjson.F("staging", staged), pyjson.F("version", version),
			pyjson.F("note", note), pyjson.F("fs", fake.fsView()))
	case "apply_update":
		result := release.ApplyUpdate(engine, golden.Str(c, "package"), release.ApplyOptions{
			Root:          golden.Str(c, "root"),
			ExpectVersion: golden.Str(c, "expect_version"),
			Runner:        applyRunner(c),
			Installer:     fake.install,
		})
		return pyjson.NewObjectFrom(pyjson.F("result", applyResultView(result)),
			pyjson.F("fs", fake.fsView()))
	case "apply_appimage_update":
		result := release.ApplyAppImageUpdate(engine, golden.Str(c, "current"),
			golden.Str(c, "package"), release.AppImageApplyOptions{
				ExpectVersion: golden.Str(c, "expect_version"),
				Runner:        applyRunner(c),
				Timeout:       300,
			})
		return pyjson.NewObjectFrom(pyjson.F("result", applyResultView(result)),
			pyjson.F("fs", fake.fsView()))
	case "apply_deb_update":
		result := release.ApplyDebUpdate(engine, golden.Str(c, "package"),
			release.ApplyDebOptions{
				ExpectVersion: golden.Str(c, "expect_version"),
				Inspector:     fake.inspectDeb,
			})
		return pyjson.NewObjectFrom(pyjson.F("result", applyResultView(result)),
			pyjson.F("fs", fake.fsView()))
	}
	t.Fatalf("未知 fn：%s（与 regen.py 的 DISPATCH 对不上了）", fn)
	return nil
}

// applyRunner 复刻 regen 侧的假 runner（`case.runner` 为真才给；输出逐字来自 `case.output`）。
func applyRunner(c *pyjson.Object) func([]string) string {
	if !golden.Bool(c, "runner") {
		return nil
	}
	output := golden.Str(c, "output")
	return func([]string) string { return output }
}

// applyResultView 复刻 regen 的 `_apply_result_view(result)`（键与形状逐字对齐）。
func applyResultView(result release.UpdateApplyResult) *pyjson.Object {
	cleaned := make([]any, 0, len(result.Cleaned))
	for _, item := range result.Cleaned {
		cleaned = append(cleaned, item)
	}
	steps := make([]any, 0, len(result.Steps))
	for _, item := range result.Steps {
		steps = append(steps, item)
	}
	return pyjson.NewObjectFrom(
		pyjson.F("ok", result.Ok()),
		pyjson.F("summary", result.Summary()),
		pyjson.F("package", result.Package),
		pyjson.F("root", result.Root),
		pyjson.F("applied", result.Applied),
		pyjson.F("version_before", result.VersionBefore),
		pyjson.F("version_after", result.VersionAfter),
		pyjson.F("cleaned", cleaned),
		pyjson.F("steps", steps),
		pyjson.F("error", result.Error),
		pyjson.F("pending", result.Pending),
		pyjson.F("delegate", result.Delegate),
	)
}

func stringsToAnyRel(items []string) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}
