package release

import (
	"deployfix/src/internal/pyjson"
)

// Constants 是这一层**会被用户看见 / 会被别的工具读到**的口径常量表。
//
// 为什么要一张显式的表：`release.py` / `release_repo.py` 的模块级常量是**跨进程契约**
// （客户端的更新器、apt 自己、发布脚本都按它们读），散在代码里的字面量改一个字
// 就是一个静默漂移入口。金标 `constants` 那条用例**逐项对账**这张表
// （§10.4 第 133 条：测试要走**生产那一份**表，不许自己造一张）。
func Constants() *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("MANIFEST_SCHEMA", ManifestSchema),
		pyjson.F("MANIFEST_NAME", ManifestName),
		pyjson.F("STATE_NAME", StateName),
		pyjson.F("DEFAULT_CHANNEL", DefaultChannel),
		pyjson.F("DEFAULT_TTL_S", DefaultTTLS),
		pyjson.F("ARTIFACT_NAME", ArtifactDirName),
		pyjson.F("PENDING_DIR", PendingDir),
		pyjson.F("FORMATS", pyjson.AsList(Formats)),
		pyjson.F("DEB_PACKAGE_NAME", DebPackageName),
		pyjson.F("DEB_PAYLOAD_DIR", DebPayloadDir),
		pyjson.F("DEFAULT_SUITE", DefaultSuite),
		pyjson.F("DEFAULT_COMPONENT", DefaultComponent),
		pyjson.F("DEFAULT_ORIGIN", DefaultOrigin),
		pyjson.F("DEFAULT_LABEL", DefaultLabel),
		pyjson.F("DEFAULT_DESCRIPTION", DefaultDescription),
		pyjson.F("REPO_KIND", RepoEntryKind),
		pyjson.F("APP_SUBDIR", AppSubDir),
		pyjson.F("INSTALL_MANIFEST_NAME", InstallManifestName),
		pyjson.F("GATE_NETWORK", EnvAllowNetwork),
		pyjson.F("GATE_WRITE", EnvAllowWrite),
		pyjson.F("GATE_SUBPROCESS", EnvAllowSubprocess),
	)
}
