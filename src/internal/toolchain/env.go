package toolchain

import (
	"sort"
	"strings"

	"deployfix/src/internal/pyjson"
)

// 注入给 DeployFix 派发的子进程的 PATH —— `toolchain_env`。
//
// **不改用户全局环境**（这是这一层从 v0.12.0 起就写死在文档里的承诺）：不写 `~/.bashrc`、
// 不动 `/usr`、不 `sudo`；只在 DeployFix 自己派发的子进程环境里注入 PATH。
//
// 三件事都**照抄**：
//
//   - shim 目录 + 每个"已装工具"的 `bin`（注意 `base/bin` 会被**append 两次** —— 一次来自
//     `base / spec.bin`、一次来自 `if (base / "bin").is_dir()`；参考实现就是这样，
//     用户看到的 PATH 里那一段确实重复，别"顺手去重"）；
//   - `JAVA_HOME` 指向**被选中**的那个 JDK，其余已装 JDK 的 `bin` 按版本**从高到低**跟在后
//     （用户显式 `java --version` 时能挑对）；
//   - 什么都不装 → 返回**空表**（不是"只有一个 PATH"）。
//
// 返回值用**保序对象**：键序（`PATH` → `JAVA_HOME`）与参考实现的 dict 字面量一致，
// 后续要变成 JSON / 界面就不用再兜一层（§10.4 第 77 条）。
func ToolchainEnv(deps Deps, config map[string]any) (*pyjson.Object, error) {
	deps.Require()
	prefix := []string{}
	extra := pyjson.NewObjectFrom()

	// 注意：`shim_dir(config)` 在这里被**求值两次**（`is_dir()` 一次、取值一次）——
	// "读了几次机器"是契约（金标 calls 里那两条 `expanduser`）。
	if deps.WriteFS.IsDir(ShimDir(deps, config)) {
		prefix = append(prefix, ShimDir(deps, config))
	}
	table, err := deps.Specs.Specs()
	if err != nil {
		return nil, err
	}
	for _, key := range table.Keys {
		spec := table.Items[key]
		base := InstalledTool(deps, spec, config)
		if base == nil {
			continue
		}
		prefix = append(prefix, PosixJoin(*base, spec.Bin))
		if deps.WriteFS.IsDir(PosixJoin(*base, "bin")) {
			prefix = append(prefix, PosixJoin(*base, "bin"))
		}
	}

	// v0.56.36：**版本化**安装的 JDK（tools/java-17 等）也要可用，并且要选中对的版本 ——
	// 否则装了 17、项目却仍跑到本机 8 上（那就白装了）。
	javaDirs := InstalledJavaDirs(deps, config)
	if javaDirs.Len() > 0 {
		section := sectionOf(config, "toolchain")
		// 选哪个：`[toolchain].java_version` 显式指定 > 项目声明能对上的 > 最高的已装版本。
		wanted := NormalizeJavaVersion(optString(section["java_version"]))
		pick := ""
		if wanted != "" {
			if _, ok := javaDirs.Get(wanted); ok {
				pick = wanted
			}
		}
		if pick == "" {
			declared := NormalizeJavaVersion(optString(section["_project_java"]))
			if declared != "" {
				if _, ok := javaDirs.Get(declared); ok {
					pick = declared
				}
			}
		}
		if pick == "" {
			covered := sortVersions(javaDirKeys(javaDirs))
			pick = covered[len(covered)-1]
		}
		chosen, _ := javaDirs.Get(pick)
		chosenPath, _ := chosen.(string)
		prefix = append(prefix, PosixJoin(chosenPath, "bin"))
		extra.Set("JAVA_HOME", chosenPath)
		descending := sortVersions(javaDirKeys(javaDirs))
		sort.SliceStable(descending, func(i, j int) bool {
			return tupleCompare(ParseVersion(&descending[i]), ParseVersion(&descending[j])) > 0
		})
		for _, version := range descending {
			if version == pick {
				continue
			}
			other, _ := javaDirs.Get(version)
			otherPath, _ := other.(string)
			prefix = append(prefix, PosixJoin(otherPath, "bin"))
		}
	}
	if len(prefix) == 0 {
		return pyjson.NewObjectFrom(), nil
	}
	env := pyjson.NewObjectFrom(
		pyjson.F("PATH", strings.Join(append(prefix, deps.Environ("PATH")), deps.PathSep)))
	for _, field := range extra.Fields() {
		env.Set(field.Key, field.Value)
	}
	return env, nil
}

// javaDirKeys 取 `installed_java_dirs` 的键（保序对象 → 切片）。
func javaDirKeys(obj *pyjson.Object) []string {
	out := make([]string, 0, obj.Len())
	for _, field := range obj.Fields() {
		out = append(out, field.Key)
	}
	return out
}

// optString 复刻 `str(cfg.get(key) or "")`。
func optString(value any) *string {
	text := orEmpty(value)
	return &text
}
