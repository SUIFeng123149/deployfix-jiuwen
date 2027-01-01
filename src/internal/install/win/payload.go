package win

import (
	"strings"

	"deployfix/src/internal/pyjson"
)

func PayloadNamePatterns() []string {
	return []string{"deployfix-client-*.zip", "payload/*.zip", "payload/*/*.zip", "*.zip"}
}

// EmbeddedEnginePattern 是引擎分发包的标准名 glob（`win_setup.bundled_engine_zip`）。
const EmbeddedEnginePattern = "deployfix-engine-*.zip"

func EmbeddedEngineLegacyNames() []string {
	return []string{"engine.zip", "deployfix-engine.zip"}
}

func LooksLikePayload(deps Deps, path string) bool {
	names, err := deps.ZIP.Names(path)
	if err != nil {
		return false
	}
	for _, name := range names {
		if strings.HasSuffix(name, "DeployFix.exe") {
			return true
		}
	}
	return false
}

func PayloadZip(deps Deps) (string, bool) {
	base := deps.EmbeddedBase()
	candidates := []string{}
	for _, pattern := range PayloadNamePatterns() {
		candidates = append(candidates, globSorted(deps, base, pattern)...)
	}
	for _, candidate := range candidates {
		if LooksLikePayload(deps, candidate) {
			return candidate, true
		}
	}
	return "", false
}

func BundledEngineZip(deps Deps) (string, bool) {
	base := deps.EmbeddedBase()
	found := globSorted(deps, base, EmbeddedEnginePattern)
	for _, name := range EmbeddedEngineLegacyNames() {
		candidate := joinPath(base, name)
		if deps.FS.IsFile(candidate) {
			found = append(found, candidate)
		}
	}
	if len(found) == 0 {
		return "", false
	}
	return maxByVersionKey(found), true
}

func VersionFromZip(deps Deps, archive string) (string, error) {
	names, err := deps.ZIP.Names(archive)
	if err != nil {
		return "", err
	}
	for _, name := range names {
		if !strings.HasSuffix(name, "client-bundle.json") {
			continue
		}
		data, readErr := deps.ZIP.Read(archive, name)
		if readErr != nil {
			continue
		}
		parsed, parseErr := pyjson.DecodeObject(data)
		if parseErr != nil {
			continue
		}
		if value := pyStr(parsed, "version"); value != "" {
			return value, nil
		}
	}
	found := ""
	work, mkErr := deps.Mkdtemp("deployfix-setup-ver-")
	if mkErr == nil {
		if extractErr := deps.ExtractZip(archive, work); extractErr == nil {
			if exe := rglobFirst(deps, work, "DeployFix.exe"); exe != "" {
				result, runErr := deps.Run([]string{exe, "version"},
					RunOptions{TimeoutSeconds: 120})
				if runErr == nil && result != nil {
					found = VersionMatchesLast(result.Stdout + result.Stderr)
				}
			}
		}
		_ = deps.FS.RemoveAll(work)
	}
	if found != "" {
		return found, nil
	}
	return VersionMatchesFirst(baseNameOf(archive)), nil
}

func FileSHA256(deps Deps, path string) (string, error) { return deps.FS.SHA256Stream(path) }
