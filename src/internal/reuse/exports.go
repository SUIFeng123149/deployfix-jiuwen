package reuse

import (
	"deployfix/src/internal/pyjson"
)

// 本文件只做一件事：把**契约面**需要的那几个内部原语导出（金标重放与诊断要按
// 参考实现的名字逐个调用它们）。
//
// 为什么不直接把内部函数改成导出名：内部那些名字（`extractEnv` / `jars` / `walkNewestSource`）
// 是参考实现里的"私有"步骤，生产代码只经 `Inspect` / `BuildFacts` / `GitFacts` 等入口；
// 导出这一层薄包装让"哪些是给外面看的"一眼可辨（与 `internal/intake` 的做法一致）。

// ExtractEnv 复刻 `reuse._extract_env(text)`（只认白名单键的环境变量抽取）。
func ExtractEnv(text string) [][2]string { return extractEnv(text) }

// WalkNewestSource 复刻 `reuse._walk_newest_source(root)`：(mtime, 文件数, 相对路径)。
func (d Deps) WalkNewestSource(root string) (float64, int, string) {
	return d.walkNewestSource(root)
}

// FirstLevelBases 复刻 `reuse._first_level_bases(root)`（根 + 一级子目录，按名字排序）。
func (d Deps) FirstLevelBases(root string) []string { return d.firstLevelBases(root) }

// Jars 复刻 `reuse._jars(root)`（jar 产物，按 mtime 降序）。
func (d Deps) Jars(root string) []JarFact { return d.jars(root) }

// WebDist 复刻 `reuse._web_dist(root)`（前端产物里最新的一处）。
func (d Deps) WebDist(root string) (float64, string) { return d.webDist(root) }

// ScriptFiles 复刻 `reuse._script_files(root)`（要扫的脚本，带上限）。
func (d Deps) ScriptFiles(root string) []string { return d.scriptFiles(root) }

// Constants 返回本层照抄参考实现的常量表（金标 `constants` 段对账用）。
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
