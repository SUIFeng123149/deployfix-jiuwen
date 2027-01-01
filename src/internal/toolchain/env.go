package toolchain

import (
	"sort"
	"strings"

	"deployfix/src/internal/pyjson"
)

func ToolchainEnv(deps Deps, config map[string]any) (*pyjson.Object, error) {
	deps.Require()
	prefix := []string{}
	extra := pyjson.NewObjectFrom()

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

func javaDirKeys(obj *pyjson.Object) []string {
	out := make([]string, 0, obj.Len())
	for _, field := range obj.Fields() {
		out = append(out, field.Key)
	}
	return out
}

func optString(value any) *string {
	text := orEmpty(value)
	return &text
}
