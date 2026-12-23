package artifacts_test

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"

	"deployfix/src/internal/artifacts"
	"deployfix/src/internal/golden"
	"deployfix/src/internal/pyjson"
)

// 产物命名金标对账（阶段二）：同一批输入 → Python 参考实现（artifacts.py）的行为 vs Go 实现。
//
// 这一层大多是**纯函数**，所以判据可以直接"逐字相同"（没有时间戳/路径噪声）；
// 路径类用例在临时根下跑，两侧都按同一套"相对根前缀"记录规则折成字符串。
func TestGoldenArtifacts(t *testing.T) {
	cases, expected, err := golden.Load("artifacts")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}

	t.Run("constants", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "constants"))
		if got := golden.Str(want, "product"); got != artifacts.Product {
			t.Errorf("Product=%q，参考 %q", artifacts.Product, got)
		}
		if got := golden.Str(want, "artifacts_dir"); got != artifacts.ArtifactsDir {
			t.Errorf("ArtifactsDir=%q，参考 %q", artifacts.ArtifactsDir, got)
		}
		if got := golden.Str(want, "build_dir"); got != artifacts.BuildDir {
			t.Errorf("BuildDir=%q，参考 %q", artifacts.BuildDir, got)
		}
		wantKinds := golden.StrList(want, "kinds")
		if strings.Join(artifacts.Kinds, ",") != strings.Join(wantKinds, ",") {
			t.Errorf("Kinds=%v，参考 %v", artifacts.Kinds, wantKinds)
		}
		wantAliases := golden.Obj(golden.Value(want, "platform_aliases"))
		if wantAliases.Len() != len(artifacts.PlatformAliases) {
			t.Fatalf("PlatformAliases 条目数 %d，参考 %d", len(artifacts.PlatformAliases), wantAliases.Len())
		}
		for _, f := range wantAliases.Fields() {
			if got := artifacts.PlatformAliases[f.Key]; got != f.Value {
				t.Errorf("PlatformAliases[%q]=%q，参考 %v", f.Key, got, f.Value)
			}
		}
	})

	t.Run("arch", func(t *testing.T) {
		for _, item := range golden.Arr(cases, "arch_cases") {
			c := golden.Obj(item)
			id := golden.Str(c, "id")
			want := golden.Str(mustRecord(t, expected, "arch", id), "key")
			if got := artifacts.ArchKey(golden.Str(c, "machine")); got != want {
				t.Errorf("[%s] ArchKey(%q)=%q，参考 %q", id, golden.Str(c, "machine"), got, want)
			}
		}
	})

	t.Run("platform", func(t *testing.T) {
		for _, item := range golden.Arr(cases, "platform_cases") {
			c := golden.Obj(item)
			id := golden.Str(c, "id")
			want := golden.Str(mustRecord(t, expected, "platform", id), "key")
			got := artifacts.PlatformKey(golden.Str(c, "system"), golden.Str(c, "machine"))
			if got != want {
				t.Errorf("[%s] PlatformKey(%q,%q)=%q，参考 %q", id, golden.Str(c, "system"),
					golden.Str(c, "machine"), got, want)
			}
		}
		// "当前平台"也要一致（两侧都在同一台机器上跑；Go 用 GOOS/GOARCH，Python 用 platform.*）
		wantNow := golden.Str(expected, "summary_platform_now")
		if got := artifacts.PlatformKey("", ""); got != wantNow {
			t.Errorf("当前平台 = %q，参考 %q（GOOS=%s GOARCH=%s）", got, wantNow, runtime.GOOS, runtime.GOARCH)
		}
	})

	t.Run("normalize", func(t *testing.T) {
		for _, item := range golden.Arr(cases, "normalize_cases") {
			c := golden.Obj(item)
			id := golden.Str(c, "id")
			want := golden.Str(mustRecord(t, expected, "normalize", id), "key")
			if got := artifacts.NormalizePlatform(golden.Str(c, "key")); got != want {
				t.Errorf("[%s] NormalizePlatform(%q)=%q，参考 %q", id, golden.Str(c, "key"), got, want)
			}
		}
	})

	t.Run("candidates", func(t *testing.T) {
		for _, item := range golden.Arr(cases, "candidates_cases") {
			c := golden.Obj(item)
			id := golden.Str(c, "id")
			want := golden.StrList(mustRecord(t, expected, "candidates", id), "keys")
			got := artifacts.PlatformCandidates(golden.Str(c, "key"))
			if strings.Join(got, ",") != strings.Join(want, ",") {
				t.Errorf("[%s] PlatformCandidates(%q)=%v，参考 %v", id, golden.Str(c, "key"), got, want)
			}
		}
	})

	t.Run("name", func(t *testing.T) {
		for _, item := range golden.Arr(cases, "name_cases") {
			c := golden.Obj(item)
			id := golden.Str(c, "id")
			want := mustRecord(t, expected, "name", id)
			got, err := artifacts.ArtifactName(golden.Str(c, "kind"), golden.Str(c, "version"),
				strOrEmpty(c, "platform"), strOrEmpty(c, "ext"))
			if golden.Str(want, "result") == "error" {
				var artifactErr *artifacts.ArtifactError
				if !errors.As(err, &artifactErr) {
					t.Fatalf("[%s] 期望 *ArtifactError，拿到 %T（%v）", id, err, err)
				}
				continue
			}
			if err != nil {
				t.Fatalf("[%s] Go 报错 %v，参考成功", id, err)
			}
			if got != golden.Str(want, "name") {
				t.Errorf("[%s] 产物名 %q，参考 %q", id, got, golden.Str(want, "name"))
			}
		}
	})

	t.Run("path", func(t *testing.T) {
		roots := newRoots(t)
		for _, item := range golden.Arr(cases, "path_cases") {
			c := golden.Obj(item)
			id := golden.Str(c, "id")
			want := golden.Str(mustRecord(t, expected, "path", id), "path")
			root := roots[golden.Str(c, "root")]
			var got string
			switch {
			case strings.HasPrefix(id, "path_build"):
				got = artifacts.BuildPath(golden.Str(c, "kind"), strOrEmpty(c, "platform"), root)
			case id == "path_artifacts_dir":
				got = artifacts.ArtifactsDirPath(root)
			default:
				var err error
				got, err = artifacts.ArtifactPath(golden.Str(c, "kind"), strOrEmpty(c, "version"),
					strOrEmpty(c, "platform"), strOrEmpty(c, "ext"), root)
				if err != nil {
					t.Fatalf("[%s] ArtifactPath 报错：%v", id, err)
				}
			}
			if recorded := recordPath(got, roots); recorded != want {
				t.Errorf("[%s] 记录路径 %q，参考 %q", id, recorded, want)
			}
		}
	})

	t.Run("find", func(t *testing.T) {
		for _, item := range golden.Arr(cases, "find_cases") {
			c := golden.Obj(item)
			id := golden.Str(c, "id")
			want := golden.StrList(mustRecord(t, expected, "find", id), "found")
			repo := t.TempDir()
			artifactsDir := filepath.Join(repo, "dist", "artifacts")
			if err := os.MkdirAll(artifactsDir, 0o755); err != nil {
				t.Fatal(err)
			}
			for _, name := range golden.StrList(c, "files") {
				if err := os.WriteFile(filepath.Join(artifactsDir, name), []byte("x"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			for _, name := range golden.StrList(c, "old_layout_files") {
				if err := os.WriteFile(filepath.Join(repo, "dist", name), []byte("x"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			found, err := artifacts.FindArtifacts(golden.Str(c, "kind"), repo, strOrEmpty(c, "version"))
			if err != nil {
				t.Fatalf("[%s] FindArtifacts 报错：%v", id, err)
			}
			gotNames := make([]string, len(found))
			for i, item := range found {
				gotNames[i] = filepath.Base(item)
			}
			if strings.Join(gotNames, ",") != strings.Join(want, ",") {
				t.Errorf("[%s] 找到 %v，参考 %v", id, gotNames, want)
			}
		}
	})

	t.Run("summary", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "summary"))
		got := artifacts.Summary()
		for _, f := range want.Fields() {
			switch f.Key {
			case "kinds":
				wantKinds := golden.StrList(want, "kinds")
				gotKinds, _ := got["kinds"].([]string)
				if strings.Join(gotKinds, ",") != strings.Join(wantKinds, ",") {
					t.Errorf("summary.kinds=%v，参考 %v", gotKinds, wantKinds)
				}
			default:
				if got[f.Key] != f.Value {
					t.Errorf("summary[%q]=%v，参考 %v", f.Key, got[f.Key], f.Value)
				}
			}
		}
	})
}

// ── 工具（与 regen.py 的记录规则一致）─────────────────────────────────────

func strOrEmpty(c *pyjson.Object, key string) string {
	if v, ok := c.Get(key); ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

// newRoots 造出与 regen.py 同名同形的三个根（REPO / REPO_DEEP / ARTIFACTS）。
func newRoots(t *testing.T) map[string]string {
	t.Helper()
	base := t.TempDir()
	roots := map[string]string{
		"REPO":      filepath.Join(base, "repo"),
		"REPO_DEEP": filepath.Join(base, "deep", "nested", "repo"),
		"ARTIFACTS": filepath.Join(base, "repo", "dist", "artifacts"),
	}
	for _, path := range roots {
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return roots
}

// recordPath 与 regen.py 的 relative_or_absolute 同规则：命中最长的根 → `<根名>/相对路径`。
func recordPath(path string, roots map[string]string) string {
	names := make([]string, 0, len(roots))
	for name := range roots {
		names = append(names, name)
	}
	sort.Slice(names, func(i, j int) bool {
		if len(roots[names[i]]) != len(roots[names[j]]) {
			return len(roots[names[i]]) > len(roots[names[j]])
		}
		return names[i] < names[j]
	})
	for _, name := range names {
		rel, err := filepath.Rel(roots[name], path)
		if err == nil && !strings.HasPrefix(rel, "..") {
			return "<" + name + ">/" + filepath.ToSlash(rel)
		}
	}
	return path
}

func mustRecord(t *testing.T, expected *pyjson.Object, group, id string) *pyjson.Object {
	t.Helper()
	groupObj := golden.Obj(golden.Value(expected, group))
	if groupObj == nil {
		t.Fatalf("expected.json 里没有分组 %q", group)
	}
	record := golden.Obj(golden.Value(groupObj, id))
	if record == nil {
		t.Fatalf("expected.json 的 %s 里没有用例 %q", group, id)
	}
	return record
}
