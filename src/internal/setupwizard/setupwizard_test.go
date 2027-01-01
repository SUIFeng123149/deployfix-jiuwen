package setupwizard_test

import (
	"strings"
	"testing"

	"deployfix/src/internal/capabilities"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/setupwizard"
)

func TestManagerMissingBranchIsReachableOnlyViaRemoteRecipes(t *testing.T) {
	backends := capabilities.LoadBackends()
	if len(backends.Keys) == 0 {
		t.Fatal("容器后端表读不出来（这条判据会假绿）")
	}
	reachable := map[string]bool{}
	prose := 0
	recipes := 0
	for _, backend := range backends.Keys {
		install := stringMapOf(backends.Specs[backend]["install"])
		for _, osKey := range []string{"windows", "macos", "linux"} {
			command := install[osKey]
			if command == "" {
				continue
			}
			recipes++
			needsElevation := strings.Contains(command, "sudo") ||
				(osKey == "windows" && backend == "docker") ||
				(osKey == "macos" && strings.Contains(command, "cask"))
			fields := strings.Fields(command)
			if len(fields) == 0 {
				continue
			}
			binary := fields[0]
			if needsElevation || binary == setupwizard.PkgManager(osKey) {
				continue
			}
			if !isCommandWord(binary) {
				prose++
				continue
			}
			reachable[backend+"/"+osKey+" → "+binary] = true
		}
	}
	if recipes < 12 {
		t.Fatalf("只读到 %d 条配方（数据表塌了？这条判据会假绿）", recipes)
	}
	if prose == 0 {
		t.Error("一条说明文本配方都没有 —— 那条分支大概已经被别的形状绕过了，复核这张表")
	}
	want := map[string]bool{
		"remote/windows → setx": true,
		"remote/linux → export": true,
		"remote/macos → export": true,
	}
	for entry := range reachable {
		if !want[entry] {
			t.Errorf("`manager` 分支新出现的可达入口：%s —— 数据表变了 ⇒ "+
				"补一条 `provisioning_plan` 金标用例把它冻住（不许删这条守卫）", entry)
		}
	}
	for entry := range want {
		if !reachable[entry] {
			t.Errorf("`manager` 分支的可达入口 %s 消失了 —— "+
				"数据表变了 ⇒ 金标里那三条对应用例要重新对账（不许删这条守卫）", entry)
		}
	}
}

func TestInstallPickAlwaysHasRecipe(t *testing.T) {
	capsList := []*pyjson.Object{
		pyjson.NewObject(),
		pyjson.NewObjectFrom(pyjson.F("container", pyjson.NewObjectFrom(
			pyjson.F("candidates", []any{pyjson.NewObjectFrom(
				pyjson.F("backend", "nerdctl"), pyjson.F("present", false))})))),
		pyjson.NewObjectFrom(pyjson.F("container", pyjson.NewObjectFrom(
			pyjson.F("candidates", []any{
				pyjson.NewObjectFrom(pyjson.F("backend", "remote"), pyjson.F("present", false)),
				pyjson.NewObjectFrom(pyjson.F("backend", "docker"), pyjson.F("present", false)),
			})))),
		pyjson.NewObjectFrom(pyjson.F("container", pyjson.NewObjectFrom(
			pyjson.F("candidates", []any{pyjson.NewObjectFrom(
				pyjson.F("backend", "podman"), pyjson.F("present", true))})))),
	}
	picks := 0
	for index, caps := range capsList {
		for _, item := range capabilities.Missing(caps) {
			if stringOf(item, "key") != "container" {
				continue
			}
			for _, action := range anyList(valueOf(item, "actions")) {
				text, ok := action.(string)
				if !ok || !strings.HasPrefix(text, "install:") {
					continue
				}
				backend := strings.SplitN(text, ":", 2)[1]
				picks++
				install := stringMapOf(capabilities.LoadBackends().Specs[backend]["install"])
				for _, osKey := range []string{"windows", "macos", "linux"} {
					if install[osKey] == "" {
						t.Errorf("caps #%d：`install:%s` 在 %s 上没有配方 —— "+
							"`ContainerStep` 的 `plan == nil` 分支活了，必须补判据",
							index, backend, osKey)
					}
				}
			}
		}
	}
	if picks == 0 {
		t.Fatal("一条 `install:` 都没取到（这条判据会假绿）")
	}
}

func TestProvisionIsLoudWhenGatesAreClosed(t *testing.T) {
	deps := setupwizard.System(setupwizard.SystemOptions{
		Version: "9.9.9-test", Home: t.TempDir(),
		ConfigFile: t.TempDir() + "/config.toml",
		GateEnv:    func(string) string { return "" },
	})
	setupwizard.ResetSentinels()

	if ok, message := setupwizard.Provision(deps, map[string]any{}, "nope-backend", "",
		nil); ok {
		t.Error("没有配方的后端不该回 ok")
	} else if !strings.Contains(message, "没有 nope-backend 的安装配方") {
		t.Errorf("没有配方时的文案不对：%q", message)
	}

	ok, message := setupwizard.Provision(deps, map[string]any{}, "podman", "", nil)
	if ok {
		t.Error("闸门关着时不该回 ok")
	}
	if !strings.Contains(message, "执行失败") ||
		!strings.Contains(message, setupwizard.EnvAllowSubprocess) {
		t.Errorf("闸门关着时必须响亮回错并点名环境变量，实际 %q", message)
	}
	if setupwizard.ExternalCalls() != 0 || setupwizard.WriteCalls() != 0 {
		t.Errorf("闸门关着时原语落了痕：external=%d write=%d",
			setupwizard.ExternalCalls(), setupwizard.WriteCalls())
	}
}

// ── 小工具（守卫自用）──────────────────────────────────────────────────────

func isCommandWord(word string) bool {
	if word == "" {
		return false
	}
	for _, char := range word {
		switch {
		case char >= 'a' && char <= 'z', char >= 'A' && char <= 'Z', char >= '0' && char <= '9':
		case char == '-', char == '_', char == '.', char == '+', char == '/', char == '\\':
		default:
			return false
		}
	}
	return true
}

func stringMapOf(value any) map[string]string {
	out := map[string]string{}
	switch item := value.(type) {
	case map[string]any:
		for key, raw := range item {
			if text, ok := raw.(string); ok {
				out[key] = text
			}
		}
	case *pyjson.Object:
		if item != nil {
			for _, field := range item.Fields() {
				if text, ok := field.Value.(string); ok {
					out[field.Key] = text
				}
			}
		}
	}
	return out
}

func stringOf(value any, key string) string {
	text, _ := valueOf(value, key).(string)
	return text
}

func valueOf(value any, key string) any {
	switch item := value.(type) {
	case map[string]any:
		return item[key]
	case *pyjson.Object:
		if item == nil {
			return nil
		}
		raw, _ := item.Get(key)
		return raw
	}
	return nil
}

func anyList(value any) []any {
	switch item := value.(type) {
	case []any:
		return item
	case []string:
		out := make([]any, 0, len(item))
		for _, entry := range item {
			out = append(out, entry)
		}
		return out
	}
	return nil
}
