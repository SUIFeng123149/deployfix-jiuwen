package install

import "deployfix/src/internal/pyjson"

// Constants 是这一层**会被用户看见 / 会被别的工具读到**的口径常量表。
//
// 为什么要一张显式的表：`installer.py` / `client_installer.py` 的模块级常量是**跨进程契约**
// （客户端壳 / 更新器 / 用户手里的 `uninstall.sh` 都按它们读），散在代码里的字面量改一个字
// 就是一个静默漂移入口（v0.37.0 那个"卸载假成功"就是一行命令写错）。
// 金标 `constants` 那条用例**逐项对账**这张表（§10.4 第 133 条：测试要走**生产那一份**表）。
//
// **两个模块的常量都在这张表里**（`ENGINE_*` / `CLIENT_*` 前缀）：两张名单有一条真实差异 ——
// `installer._FORBIDDEN_ROOTS` **没有** Windows 那四项、而且比对时**不做小写归一**
// （`client_installer` 有、也做）。这条差异是契约（金标各有一条用例冻它），所以两个名单
// **都要留着**，不许"顺手统一一下"。
func Constants() *pyjson.Object {
	return pyjson.NewObjectFrom(
		// engine installer（installer.py）
		pyjson.F("INSTALL_SCHEMA", InstallSchema),
		pyjson.F("MANIFEST_NAME", ManifestName),
		pyjson.F("BUNDLE_MANIFEST", BundleManifest),
		pyjson.F("ENGINE_DIR", EngineDir),
		pyjson.F("RUNTIME_DIR", RuntimeDir),
		pyjson.F("ENGINE_FORBIDDEN_ROOTS", pyjson.AsList(EngineForbiddenRoots)),
		pyjson.F("ENGINE_LAUNCHER_SH", engineLauncherSHTemplate),
		pyjson.F("ENGINE_LAUNCHER_CMD", engineLauncherCMDtemplate),
		pyjson.F("ENGINE_UNINSTALL_SH", engineUninstallSHTemplate),

		// client installer（client_installer.py）
		pyjson.F("CLIENT_BUNDLE_MANIFEST", ClientBundleManifest),
		pyjson.F("APP_DIR", AppDir),
		pyjson.F("LOG_NAME", LogName),
		pyjson.F("CLIENT_FORBIDDEN_ROOTS", pyjson.AsList(ClientForbiddenRoots)),
		pyjson.F("CLIENT_MARKERS", pyjson.AsList(ClientMarkers)),
		pyjson.F("CLIENT_LAUNCHER_CMD", clientLauncherCMDtemplate),
		pyjson.F("CLIENT_LAUNCHER_SH", clientLauncherSHTemplate),
		pyjson.F("CLIENT_LAUNCHER_VBS", clientLauncherVBStemplate),
		pyjson.F("CLIENT_UNINSTALL_SH", clientUninstallSHTemplate),
		pyjson.F("CLIENT_UNINSTALL_CMD", clientUninstallCMDtemplate),
		pyjson.F("RUNNER_FROZEN", runnerFrozenTemplate),
		pyjson.F("RUNNER_SOURCE", runnerSourceTemplate),
		pyjson.F("CMD_DIR", cmdDirToken),
		pyjson.F("SH_DIR", shDirToken),
		pyjson.F("UNINSTALL_SH_NAME", UninstallSHName),
		pyjson.F("UNINSTALL_CMD_NAME", UninstallCMDName),
	)
}
