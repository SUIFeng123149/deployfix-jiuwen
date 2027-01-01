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

type applyFake struct {
	*relFake
	extracts    map[string]map[string]string
	installs    map[string]string
	installFail map[string]bool
	debs        map[string]string
	debFail     map[string]bool
}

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
	d.FS = f
	d.ErrorType = applyErrorType
	return d
}

type applyPermissionError struct{}

func (applyPermissionError) Error() string { return "[Errno 13] Permission denied" }

func (applyPermissionError) Unwrap() error { return os.ErrPermission }

type applyInstallError struct{ Msg string }

func (e applyInstallError) Error() string { return e.Msg }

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

func (f *applyFake) Rename(source, target string) error {
	f.record(pyjson.F("rename", []any{source, target}))
	if f.unwritable[source] {
		return applyPermissionError{}
	}
	return moveTreeOn(f.relFake, source, target)
}

func (f *applyFake) RemoveAll(path string) error {
	f.record(pyjson.F("rmtree", path))
	if f.unwritable[path] {
		return applyPermissionError{}
	}
	dropTreeOn(f.relFake, path)
	return nil
}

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

func relStringSet(c *pyjson.Object, key string) map[string]bool {
	out := map[string]bool{}
	for _, raw := range golden.Arr(c, key) {
		out[asRelString(raw)] = true
	}
	return out
}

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

func applyRunner(c *pyjson.Object) func([]string) string {
	if !golden.Bool(c, "runner") {
		return nil
	}
	output := golden.Str(c, "output")
	return func([]string) string { return output }
}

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
