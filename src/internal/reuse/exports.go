package reuse

import (
	"deployfix/src/internal/pyjson"
)

func ExtractEnv(text string) [][2]string { return extractEnv(text) }

func (d Deps) WalkNewestSource(root string) (float64, int, string) {
	return d.walkNewestSource(root)
}

func (d Deps) FirstLevelBases(root string) []string { return d.firstLevelBases(root) }

func (d Deps) Jars(root string) []JarFact { return d.jars(root) }

func (d Deps) WebDist(root string) (float64, string) { return d.webDist(root) }

func (d Deps) ScriptFiles(root string) []string { return d.scriptFiles(root) }

func Constants() *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("PRUNE_DIRS", sortedKeys(PruneDirs)),
		pyjson.F("SRC_EXT", sortedKeys(SrcExt)),
		pyjson.F("BUILD_FILES", sortedKeys(BuildFiles)),
		pyjson.F("JAR_SKIP", pyjson.AsList(jarSkip)),
		pyjson.F("JAR_SKIP_PREFIX", pyjson.AsList(jarSkipPrefix)),
		pyjson.F("ENV_KEYS", sortedKeys(EnvKeys)),
		pyjson.F("ENV_PREFIXES", pyjson.AsList(EnvPrefixes)),
		pyjson.F("SCRIPT_GLOBS", pyjson.AsList(ScriptGlobs)),
		pyjson.F("SCRIPT_DIRS", pyjson.AsList(ScriptDirs)),
		pyjson.F("REPO_URL_PREFIXES", pyjson.AsList(RepoURLPrefixes)),
		pyjson.F("WALK_FILE_CAP", WalkFileCap),
		pyjson.F("BASE_DIR_CAP", BaseDirCap),
		pyjson.F("SCRIPT_FILE_CAP", ScriptFileCap),
		pyjson.F("SCRIPT_BYTES_CAP", ScriptBytesCap),
		pyjson.F("COMMAND_CAP", CommandCap),
	)
}

// sortedKeys 给集合类常量一个确定性顺序（参考侧也是 `sorted(...)`）。
func sortedKeys(table map[string]bool) []any {
	keys := make([]string, 0, len(table))
	for key := range table {
		keys = append(keys, key)
	}
	sortStrings(keys)
	out := make([]any, 0, len(keys))
	for _, key := range keys {
		out = append(out, key)
	}
	return out
}
