package config_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/config"
	"deployfix/src/internal/golden"
	"deployfix/src/internal/pyjson"
)

func TestDefaultTemplateHasNoRemovedLimits(t *testing.T) {
	template := config.DefaultConfigTOML()
	for _, removed := range []string{"timeout_s = 300", "max_iterations =", "continuation_rounds =", "max_continuations ="} {
		if strings.Contains(template, removed) {
			t.Errorf("默认模板不应重新启用已移除的轮次/审批超时限制：%s", removed)
		}
	}
	if strings.Contains(template, "budget_tokens = 1500000") {
		t.Error("默认模板不应重新启用 token 预算")
	}
}

// 配置金标对账（阶段二）：同一批输入 → Python 参考实现的输出 vs Go 实现。
//
// 判定口径（与协议层一致，见 docs/dev/go-architecture.md §10.2）：
//   - **写操作**：输出文件文本**逐字节**一致（注释/缩进/空行都必须原样）+ 改动清单一致 +
//     备份内容一致（`.bak` 只在第一次写时生成，内容是**原始**文本）；
//   - **默认模板**：`default_config.toml` 与 Python 的 `DEFAULT_CONFIG_TOML` 逐字节相同，
//     且解析后的结构规范化文本一致（TOML 解析语义）；
//   - **目录解析**：`DEPLOYFIX_HOME` > 指针文件 > 默认，三种来源与"坏指针回默认"都要一致。
func TestGoldenConfig(t *testing.T) {
	cases, expected, err := golden.Load("config")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}

	t.Run("default_template_bytes", func(t *testing.T) {
		want := golden.Str(expected, "default_toml_sha256")
		got := golden.Sha256Hex([]byte(config.DefaultConfigTOML()))
		if got != want {
			t.Errorf("默认模板 sha256 不一致：\n  参考 %s\n  Go   %s（%d 字节 / 参考 %d 字节）",
				want, got, len(config.DefaultConfigTOML()), golden.Int(expected, "default_toml_bytes"))
		}
	})

	t.Run("defaults_parsed_semantics", func(t *testing.T) {
		want := golden.Str(expected, "defaults_canon")
		got := pyjson.CanonicalString(config.Defaults())
		if got != want {
			t.Errorf("默认配置解析后的规范化文本不一致：%s", firstDiff(want, got))
		}
	})

	t.Run("edit_cases", func(t *testing.T) {
		for _, item := range golden.Arr(cases, "edit_cases") {
			c := golden.Obj(item)
			id := golden.Str(c, "id")
			want := mustRecord(t, expected, "edit", id)
			t.Run(id, func(t *testing.T) {
				dir := t.TempDir()
				path := filepath.Join(dir, "config.toml")
				if err := os.WriteFile(path, []byte(golden.Str(c, "input")), 0o644); err != nil {
					t.Fatal(err)
				}

				changed, err := applyCase(c, path)
				if golden.Str(want, "result") == "error" {
					var cfgErr *config.ConfigError
					if !errors.As(err, &cfgErr) {
						t.Fatalf("期望 *config.ConfigError，拿到 %T（%v）", err, err)
					}
					return
				}
				if err != nil {
					t.Fatalf("Go 报错 %v，参考实现成功", err)
				}

				gotText, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if string(gotText) != golden.Str(want, "text") {
					t.Errorf("文件文本不一致\n  参考: %q\n  Go  : %q", golden.Str(want, "text"), string(gotText))
				}
				wantChanged := golden.StrList(want, "changed")
				if !equalStrings(changed, wantChanged) {
					t.Errorf("改动清单不一致：参考 %v，Go %v", wantChanged, changed)
				}
				backupPath := path + ".bak"
				backupBytes, readErr := os.ReadFile(backupPath)
				wantBackup := golden.Str(want, "backup")
				switch {
				case wantBackup == "" && readErr == nil:
					t.Errorf("参考实现没有备份，Go 却写了：%q", string(backupBytes))
				case wantBackup != "" && readErr != nil:
					t.Errorf("参考实现有备份（%q），Go 没有", truncate(wantBackup))
				case wantBackup != "" && string(backupBytes) != wantBackup:
					t.Errorf("备份内容不一致\n  参考: %q\n  Go  : %q", wantBackup, string(backupBytes))
				}
			})
		}
	})

	t.Run("home_cases", func(t *testing.T) {
		oldPointer, oldDefault := config.HomePointer, config.DefaultHome
		defer func() { config.HomePointer, config.DefaultHome = oldPointer, oldDefault }()

		for _, item := range golden.Arr(cases, "home_cases") {
			c := golden.Obj(item)
			id := golden.Str(c, "id")
			want := mustRecord(t, expected, "home", id)
			t.Run(id, func(t *testing.T) {
				dir := t.TempDir()
				config.HomePointer = filepath.Join(dir, "home.txt")
				config.DefaultHome = filepath.Join(dir, "default-home")
				if pointer := golden.Str(c, "pointer"); pointer != "" || golden.Has(c, "pointer") {
					if err := os.WriteFile(config.HomePointer, []byte(pointer), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				env := map[string]string{}
				if envObj := golden.Obj(golden.Value(c, "env")); envObj != nil {
					for _, f := range envObj.Fields() {
						if s, ok := f.Value.(string); ok {
							env[f.Key] = s
						}
					}
				}
				got := config.DataHome(env)
				wantResolved := golden.Str(want, "resolved")
				if wantResolved == "DEFAULT" {
					wantResolved = config.DefaultHome
				} else {
					wantResolved = config.ExpandUser(wantResolved)
				}
				if got != wantResolved {
					t.Errorf("解析数据目录不一致：参考 %s，Go %s", wantResolved, got)
				}
			})
		}
	})
}

// applyCase 按用例字段调对应 API（与 regen.py 的 run_edit 一一对应）。
func applyCase(c *pyjson.Object, path string) ([]string, error) {
	if apiKey := golden.Str(c, "api_key"); apiKey != "" {
		_, err := config.SetLLMAPIKey(apiKey, path, golden.Str(c, "provider_name"))
		return nil, err
	}
	scalars := [][3]any{}
	for _, raw := range golden.Arr(c, "scalars") {
		row, _ := raw.([]any)
		if len(row) != 3 {
			continue
		}
		scalars = append(scalars, [3]any{row[0], row[1], row[2]})
	}
	providers := providerRows(golden.Value(c, "providers"))
	createSections := true
	if golden.Has(c, "create_sections") {
		createSections = golden.Bool(c, "create_sections")
	}
	var scalarsArg [][3]any
	if len(scalars) > 0 {
		scalarsArg = scalars
	}
	changed, err := config.WriteConfigValues(path, scalarsArg, providers, "llm", createSections)
	if err != nil {
		return nil, err
	}
	if thenRaw := golden.Arr(c, "then_scalars"); len(thenRaw) > 0 {
		thenScalars := [][3]any{}
		for _, raw := range thenRaw {
			row, _ := raw.([]any)
			if len(row) == 3 {
				thenScalars = append(thenScalars, [3]any{row[0], row[1], row[2]})
			}
		}
		more, err := config.WriteConfigValues(path, thenScalars, nil, "llm", true)
		if err != nil {
			return nil, err
		}
		changed = append(changed, more...)
	}
	return changed, nil
}

func providerRows(value any) []map[string]any {
	if value == nil {
		return nil
	}
	rows, _ := value.([]any)
	if len(rows) == 0 {
		return nil
	}
	out := make([]map[string]any, 0, len(rows))
	for _, raw := range rows {
		obj, _ := raw.(*pyjson.Object)
		if obj == nil {
			continue
		}
		row := map[string]any{}
		for _, f := range obj.Fields() {
			row[f.Key] = f.Value
		}
		out = append(out, row)
	}
	return out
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

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func truncate(s string) string {
	if len(s) > 200 {
		return s[:200] + "…"
	}
	return s
}

// firstDiff 定位两段文本的第一处差异（含上下文），比"两坨 8KB 文本"好读。
func firstDiff(want, got string) string {
	limit := len(want)
	if len(got) < limit {
		limit = len(got)
	}
	at := -1
	for i := 0; i < limit; i++ {
		if want[i] != got[i] {
			at = i
			break
		}
	}
	if at < 0 {
		at = limit
	}
	lo := at - 80
	if lo < 0 {
		lo = 0
	}
	hi := at + 80
	if hi > limit {
		hi = limit
	}
	return fmt.Sprintf("第 %d 字节起不同（参考长度 %d，Go 长度 %d）\n  参考 …%s…\n  Go   …%s…",
		at, len(want), len(got), want[lo:hi], got[lo:hi])
}
