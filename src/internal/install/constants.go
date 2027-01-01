package install

import "deployfix/src/internal/pyjson"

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
