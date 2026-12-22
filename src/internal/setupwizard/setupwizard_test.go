package setupwizard_test

// 两条**空转判据**的守卫（`go-lessons` 第 208 / 218 条同族：判据在、分支走不到）。
//
// `internal/setupwizard` 里有两条分支在**当前数据表下不可达**，参考实现同样如此 ——
// 本包照抄它们（不删代码、也不"顺手放宽"），并把"为什么现在走不到 / 什么会让它活过来"
// 做成**可证伪的判据**：
//
//	① `ProvisioningPlan` 的 `manager and which(manager) is None` 支；
//	② `ContainerStep` 的 `plan == nil`（当前平台没有安装配方）支。
//
// 判据不是"分支跑一遍"（跑不到才叫空转），而是**数据表的不变式**：表一旦变成让分支可达的形状，
// 这里立刻红 ⇒ 那时必须为它补判据（不是删掉这里）。

import (
	"strings"
	"testing"

	"deployfix/src/internal/capabilities"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/setupwizard"
)

// TestManagerMissingBranchIsReachableOnlyViaRemoteRecipes ① 的不变式（**这一条是实测改准的**）。
//
// 起草时的写法是"这一支在当前数据表下**不可达**"——**第一遍跑就红了**，红得对：
// `[remote.install]` 那三条配方（`setx DOCKER_HOST …` / `export DOCKER_HOST=…`）
// 首 token 既不是包管理器、也不需要提权，而 **Windows 上 `setx` 是真 exe**
// （`export` 是 shell 内建、真机上 `which` 找不到，但那是**输入**、不是这一层的判据）。
// `deployfix setup --backend remote` 是用户可以给的值 ⇒ 这一支**可达**，而且已经由金标冻住：
//
//	plan_win_remote_setx_no_winget        Windows + setx 在 PATH、winget 不在
//	plan_linux_remote_export_no_aptget    Linux   + 假 which 说 export 在（同一支）
//	plan_macos_remote_export_no_brew      macOS   + 同上
//
// 于是不变式改成**可达清单**（不是"不可达"）：除了 `remote` 那三条，其余配方都必须满足
// "首 token == 包管理器 或 需要提权 或 首 token 不是可执行文件名（说明文本）"。
// 新配方一旦在别处把它变可达（例如某后端写成 `curl … | sh`），这里立刻红 ⇒ 必须补金标用例。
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
			// 与 `ProvisioningPlan` 同一份口径（**逐字照抄**那三个条件）。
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
				// 说明文本（首 token 是中文）⇒ 先落进 `not is_command` 那一支。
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

// TestInstallPickAlwaysHasRecipe ② 的不变式：`container_step` 的 `pick` 永远取得到配方。
//
// `pick` 来自 `capabilities.Missing(caps)` 的 `install:<pick>`（挑不到就回落 `podman`），
// 而 docker / podman / nerdctl 在三个平台上**都有**配方 ⇒ `plan == nil` 那一支走不到。
// 表里一旦出现"某个后端在某个平台没有配方"，这一支就活了，这里立刻红。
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
		// 装了但没跑那一档**不该**产生 `install:`（走的是 `start:`），顺带判一下。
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

// TestProvisionIsLoudWhenGatesAreClosed 是 `acceptance/50` 那一条的**单测版**：
// 闸门全关时"真装后端"这一步必须**响亮回错**（点名闸门），且零落痕。
func TestProvisionIsLoudWhenGatesAreClosed(t *testing.T) {
	deps := setupwizard.System(setupwizard.SystemOptions{
		Version: "9.9.9-test", Home: t.TempDir(),
		ConfigFile: t.TempDir() + "/config.toml",
		GateEnv:    func(string) string { return "" },
	})
	setupwizard.ResetSentinels()

	// ① 不认识的 key → 如实说"没有安装配方"（**不是**静默成功）。
	if ok, message := setupwizard.Provision(deps, map[string]any{}, "nope-backend", "",
		nil); ok {
		t.Error("没有配方的后端不该回 ok")
	} else if !strings.Contains(message, "没有 nope-backend 的安装配方") {
		t.Errorf("没有配方时的文案不对：%q", message)
	}

	// ② 有配方（podman 在三个平台上都有）→ 真执行那一步被闸门拦住，**响亮**回错。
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

// isCommandWord 粗判"这个词像不像一个可执行文件名"（纯 ASCII 字母/数字/`-_.+/`）。
// 说明文本的首 token（中文）不满足 ⇒ 不会是 PATH 上的命令。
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

// valueOf 按键取**原值**（保序对象与普通 map 都认）。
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
