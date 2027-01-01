package release

import (
	"deployfix/src/internal/pyjson"
)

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
