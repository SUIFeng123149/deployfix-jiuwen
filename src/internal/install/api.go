package install

import "deployfix/src/internal/pyjson"

func EngineCheckRootAllowed(deps Deps, root string) error { return engineCheckRootAllowed(deps, root) }

func RuntimeOK(deps Deps, exe string, timeout int) bool { return runtimeOK(deps, exe, timeout) }

func ExtractBundle(deps Deps, bundle string, engineTarget string,
	created *[]string, say func(string)) (*pyjson.Object, error) {
	if say == nil {
		say = func(string) {}
	}
	return extractBundle(deps, bundle, engineTarget, created, say)
}

func EngineWriteLauncher(deps Deps, root string, runtimeExe string) (string, error) {
	return engineWriteLauncher(deps, root, runtimeExe, false)
}

func EngineIterFiles(deps Deps, root string) []string {
	out := []string{}
	_ = engineIterFiles(deps, root, func(path string) error {
		out = append(out, path)
		return nil
	})
	return out
}

func EngineHashFiles(deps Deps, root string) (*pyjson.Object, error) {
	return engineHashFiles(deps, root)
}

func ClientLooksLikeTemplates(output string, code int) bool { return looksLikeTemplates(output, code) }

func ClientRunClean(deps Deps, exe string, args []string, timeout int) (int, string) {
	return runClean(deps, exe, args, timeout)
}

func ClientInstalledVersion(deps Deps, exe string) string { return installedVersion(deps, exe) }

func ClientCopyPayload(deps Deps, sourceDir string, appTarget string, say func(string)) error {
	if say == nil {
		say = func(string) {}
	}
	return copyPayload(deps, sourceDir, appTarget, say)
}

func ClientInstallFiles(deps Deps, root string) []string { return clientInstallFiles(deps, root) }

func ClientHashFiles(deps Deps, root string) (*pyjson.Object, error) {
	return clientHashFiles(deps, root)
}

func ClientBundleVersion(deps Deps, root string) string { return bundleVersion(deps, root) }

func ClientFindInstalledExe(deps Deps, root string, name string) string {
	return findInstalledExe(deps, root, name)
}

func ClientUninstallScriptName(deps Deps) string { return uninstallScriptName(deps) }
