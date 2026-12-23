// group.go 「我的项目」的**项目级分组键**（侧车，不是 deployed.json 的第 23 格）。
//
// 背景（用户报的：前后端分两仓、先部署后端、稍后再接前端，希望「我的项目」里记成
// **一个项目**、一键启动时前后端一起起）：
//
//	界面按 `deployed.json` 登记行的 `session_id` 折叠成一张卡（`index.html::groupDeployedRows`）。
//	这够用 —— 但只在"两次登记发生在同一条会话里"时成立。用户后来**单独**重新部署其中
//	一个组件（新会话 ⇒ 新 `session_id`）时，那一行会带着新号裂成第二张卡。
//
// 为什么不把 `group` / `role` 加进 `deployed.json`：那张表是
// `registry.DeployedFields` 的**冻结 22 字段**（`registry.go:48`），而 `deployed` 金标域
// 的期望值由 `regen.py` 跑 **Python 参考实现**生成 —— 参考实现结构上永远吐不出这两个键
// ⇒ 加一格就是两域金标必红、且 `regen` 修不回来。这条纪律在 `internal/web/middleware.go:27`
// 与 `internal/web/accesspoints.go` 里已经写过两遍，本文件是同一个答案。
//
// 形状：`<home>/deployed_groups.json` = `{"<根的归一形态>": "<这一组的主根>"}`。
// **按根存、不按会话存** —— 这正是"单独重新部署其中一个组件也仍归到同一组"的关键：
// 组键跟着**目录**走，不跟着会话号走。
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

// groupKeyOfRoot 把根折成稳定的表键（`hostpath.Resolve` 词法归一 + 主机侧大小写口径）。
//
// 为什么不能直接用原样的 root：同一台机器上的同一个目录可能写成 `C:\x` / `c:\x` /
// 带 `..` 的形状 —— 表键不一致就分组不中（`deployed.Register` 判重名用的也是这一族原语）。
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

// readDeployedGroups 读整张表；**任何一处读不动都回空表**（这是锦上添花的线索，
// 坏文件不该把「我的项目」整页打崩 —— 与 `ReadComponents` 同一个失败口径）。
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

// sortedGroupKeys 稳定输出顺序（保序对象要可复现，否则每次写盘都产生无意义 diff）。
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

// rememberGroup 记一条"这个根属于哪一组"。
//
// **先到先得**：已经记过的根一个字都不改 —— 这正是"单独重新部署其中一个组件仍归同一组"
// 的机制（组件根早在接入那一刻就被记到主根名下了，后来的新会话不该把它抢走）。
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
	// 写盘失败**不报错**（这是给界面折叠用的加法线索，不该让接入/收尾整条路失败）。
	_ = writeDeployedGroups(w.Home, groups)
}

// groupOfRoot 查一个根属于哪一组；没记过 → 空串（调用方回落老口径 `session_id`）。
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

// deployedRowGroup 给「我的项目」列表的**一行**算分组键；非空才会挂到响应上。
//
// 主根在侧车里没记过就回空串 —— 界面据"这一格在不在"决定按 group 折叠还是回落
// `session_id`（老行为逐字节不变）。
func deployedRowGroup(home string, row map[string]any) string {
	return groupOfRoot(home, pyStrOr(row["root"]))
}
