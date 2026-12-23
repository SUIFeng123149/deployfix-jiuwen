package install

import "deployfix/src/internal/pyjson"

// 这一份是**对外公开面**（CLI / 客户端壳 / 更新器 / 金标重放 / 真机验收都从这里调）。
//
// 为什么单独一份而不是把业务函数直接大写：这一层的多数步骤（`_check_root_allowed` /
// `_extract_bundle` / `_write_launcher` / `_hash_files` / `_sha256` / `_run_clean` …）
// 在参考实现里是**下划线私有**的 —— Go 侧保持同名的私有函数 + 在这里给一层
// **同名去掉下划线**的公开包装，好处是"参考实现里有哪些步骤"与"Go 侧公开了哪些步骤"
// 一对一可查（§10.4 第 156 条：缝按"这个调用点用到了什么"划）。
//
// **公开不等于可以乱用**：这一层的每一个函数都要求调用方给一个**装好的 `Deps`**
// （`System(...).Require()` 或注入的假件），绝不在内部偷偷用真机器。

// EngineCheckRootAllowed 复刻 `installer._check_root_allowed`（拒绝系统目录 / 过浅根）。
func EngineCheckRootAllowed(deps Deps, root string) error { return engineCheckRootAllowed(deps, root) }

// RuntimeOK 复刻 `installer._runtime_ok`（这个解释器是不是 Python ≥3.10）。
func RuntimeOK(deps Deps, exe string, timeout int) bool { return runtimeOK(deps, exe, timeout) }

// ExtractBundle 复刻 `installer._extract_bundle`（把分发包铺到 `engine/` 下）。
func ExtractBundle(deps Deps, bundle string, engineTarget string,
	created *[]string, say func(string)) (*pyjson.Object, error) {
	if say == nil {
		say = func(string) {}
	}
	return extractBundle(deps, bundle, engineTarget, created, say)
}

// EngineWriteLauncher 复刻 `installer._write_launcher`。
//
// 形态那一位**固定给 `false`**：这个公开面重放的是**参考实现**那份行为（`Deps.BundleForm`
// 在这条路上是空缝 ⇒ 不认形态），也就是 Python 形态的启动器模板。Go 形态的启动器由
// `EngineInstall` 自己写（那里才知道包里的二进制叫什么）；真机验收在 `acceptance/67` ③.4。
func EngineWriteLauncher(deps Deps, root string, runtimeExe string) (string, error) {
	return engineWriteLauncher(deps, root, runtimeExe, false)
}

// EngineIterFiles 复刻 `installer._iter_files`。
func EngineIterFiles(deps Deps, root string) []string {
	out := []string{}
	_ = engineIterFiles(deps, root, func(path string) error {
		out = append(out, path)
		return nil
	})
	return out
}

// EngineHashFiles 复刻 `installer._hash_files`。
func EngineHashFiles(deps Deps, root string) (*pyjson.Object, error) {
	return engineHashFiles(deps, root)
}

// ClientLooksLikeTemplates 复刻 `client_installer._looks_like_templates`。
func ClientLooksLikeTemplates(output string, code int) bool { return looksLikeTemplates(output, code) }

// ClientRunClean 复刻 `client_installer._run_clean`。
func ClientRunClean(deps Deps, exe string, args []string, timeout int) (int, string) {
	return runClean(deps, exe, args, timeout)
}

// ClientInstalledVersion 复刻 `client_installer._installed_version`。
func ClientInstalledVersion(deps Deps, exe string) string { return installedVersion(deps, exe) }

// ClientCopyPayload 复刻 `client_installer._copy_payload`。
func ClientCopyPayload(deps Deps, sourceDir string, appTarget string, say func(string)) error {
	if say == nil {
		say = func(string) {}
	}
	return copyPayload(deps, sourceDir, appTarget, say)
}

// ClientInstallFiles 复刻 `client_installer._install_files`（跳过 `app.old-*` 与 `.update/`）。
func ClientInstallFiles(deps Deps, root string) []string { return clientInstallFiles(deps, root) }

// ClientHashFiles 复刻 `client_installer._hash_files`。
func ClientHashFiles(deps Deps, root string) (*pyjson.Object, error) {
	return clientHashFiles(deps, root)
}

// ClientBundleVersion 复刻 `client_installer._bundle_version`。
func ClientBundleVersion(deps Deps, root string) string { return bundleVersion(deps, root) }

// ClientFindInstalledExe 复刻 `client_installer._find_installed_exe`。
func ClientFindInstalledExe(deps Deps, root string, name string) string {
	return findInstalledExe(deps, root, name)
}

// ClientUninstallScriptName 复刻 `client_installer._uninstall_script_name`。
func ClientUninstallScriptName(deps Deps) string { return uninstallScriptName(deps) }
