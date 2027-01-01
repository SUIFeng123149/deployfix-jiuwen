package web

import (
	"os"
	"strings"

	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/pyjson"
)

// DeployedGroupsFile 是分组侧车的文件名（放在 deployfix home 下、与 `deployed.json` 同级）。
const DeployedGroupsFile = "deployed_groups.json"

// DeployedGroupsPath 侧车文件的全路径。
func DeployedGroupsPath(home string) string {
	return hostpath.Concat(home, DeployedGroupsFile)
}

func groupKeyOfRoot(root string) string {
	if root == "" {
		return ""
	}
	key := hostpath.Resolve(hostpath.Str(root))
	if hostpath.IsWindows() {
		key = strings.ToLower(key)
	}
	return key
}

func readDeployedGroups(home string) map[string]string {
	groups := map[string]string{}
	if home == "" {
		return groups
	}
	raw, err := os.ReadFile(DeployedGroupsPath(home))
	if err != nil {
		return groups
	}
	decoded, err := pyjson.Decode(raw)
	if err != nil {
		return groups
	}
	obj, ok := decoded.(*pyjson.Object)
	if !ok {
		return groups
	}
	for _, field := range obj.Fields() {
		if text := pyStrOr(field.Value); text != "" {
			groups[field.Key] = text
		}
	}
	return groups
}

// writeDeployedGroups 整份重写（表小、幂等）。
func writeDeployedGroups(home string, groups map[string]string) error {
	if home == "" {
		return nil
	}
	fields := make([]pyjson.Field, 0, len(groups))
	for _, key := range sortedGroupKeys(groups) {
		fields = append(fields, pyjson.F(key, groups[key]))
	}
	text, err := pyjson.Indent(pyjson.NewObjectFrom(fields...), "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(DeployedGroupsPath(home), []byte(text), 0o644)
}

func sortedGroupKeys(groups map[string]string) []string {
	keys := make([]string, 0, len(groups))
	for key := range groups {
		keys = append(keys, key)
	}
	for index := 1; index < len(keys); index++ {
		for cursor := index; cursor > 0 && keys[cursor] < keys[cursor-1]; cursor-- {
			keys[cursor], keys[cursor-1] = keys[cursor-1], keys[cursor]
		}
	}
	return keys
}

func (w *Workers) rememberGroup(root string, group string) {
	key := groupKeyOfRoot(root)
	if key == "" || group == "" {
		return
	}
	groups := readDeployedGroups(w.Home)
	if _, present := groups[key]; present {
		return
	}
	groups[key] = group
	_ = writeDeployedGroups(w.Home, groups)
}

func groupOfRoot(home string, root string) string {
	if home == "" {
		return ""
	}
	key := groupKeyOfRoot(root)
	if key == "" {
		return ""
	}
	if group, present := readDeployedGroups(home)[key]; present {
		return group
	}
	return ""
}

func deployedRowGroup(home string, row map[string]any) string {
	return groupOfRoot(home, pyStrOr(row["root"]))
}
