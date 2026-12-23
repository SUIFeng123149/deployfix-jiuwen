package toolchain

import (
	"deployfix/src/internal/pyjson"
)

// 清点与增删 —— `list_installed` / `remove`（`deployfix tools list` / `tools remove` 的数据面）。
//
// 两处**照抄**的口径：
//
//   - `list_installed` 的 `shim` 列取"两种名字里**第一个存在**的"（Windows 是 `.cmd`、
//     POSIX 是无扩展名；换平台后旧文件也该被发现）—— 第一个命中就**不再问**第二个；
//   - `remove` 只删**用户级安装目录 + shim**，绝不动本机 PATH 上的东西，也**不动项目文件**。

// ListInstalled 复刻 `list_installed(config)`：每个工具一行
// `{key, title, version, installed, host, shim}`（顺序 = 工具链表的**文件顺序**）。
//
// 返回 `[]any`（元素是保序对象）而不是结构体切片：这一份**直接进用户可见的表格**
// （`deployfix tools list`），字段顺序是界面契约（§10.4 第 49/77 条）。
func ListInstalled(deps Deps, config map[string]any) ([]any, error) {
	deps.Require()
	table, err := deps.Specs.Specs()
	if err != nil {
		return nil, err
	}
	out := []any{}
	for _, key := range table.Keys {
		spec := table.Items[key]
		base := ptrText(InstalledTool(deps, spec, config))
		shim := ""
		for _, candidate := range []string{
			ShimPath(deps, spec, config, ""),
			PosixJoin(ShimDir(deps, config), spec.Executable),
		} {
			if deps.FS.Exists(candidate) {
				shim = candidate
				break
			}
		}
		host := ""
		if deps.Which(spec.Executable) != "" {
			host = ptrText(HostTool(deps, spec).Version)
		}
		out = append(out, pyjson.NewObjectFrom(
			pyjson.F("key", spec.Key),
			pyjson.F("title", spec.Title),
			pyjson.F("version", spec.Version),
			pyjson.F("installed", base),
			pyjson.F("host", host),
			pyjson.F("shim", shim),
		))
	}
	return out, nil
}

// Remove 复刻 `remove(key, config)`：删用户级安装 + shim（不动本机/项目文件）。
//
// 参考实现遍历的是一个 **set 字面量**（`{shim_path(...), shim_dir()/exe, shim_dir()/exe.cmd}`），
// 迭代顺序由哈希决定、进程间**不确定** → 金标那一组按 `sort_calls` 冻"集合"而不是顺序。
// Go 这边取一个**确定的**顺序（首次出现的次序，去重），于是行为可复现。
func Remove(deps Deps, key string, config map[string]any) (bool, error) {
	deps.Require()
	spec, err := deps.Specs.Get(key)
	if err != nil {
		return false, err
	}
	if spec == nil {
		return false, nil
	}
	changed := false
	if base := InstallDir(deps, spec, config); deps.FS.Exists(base) {
		_ = deps.WriteFS.RemoveAll(base)
		changed = true
	}
	candidates := []string{}
	seen := map[string]bool{}
	for _, candidate := range []string{
		ShimPath(deps, spec, config, ""),
		PosixJoin(ShimDir(deps, config), spec.Executable),
		PosixJoin(ShimDir(deps, config), spec.Executable+".cmd"),
	} {
		if seen[candidate] {
			continue
		}
		seen[candidate] = true
		candidates = append(candidates, candidate)
	}
	for _, candidate := range candidates {
		if deps.FS.Exists(candidate) {
			_ = deps.WriteFS.Remove(candidate)
			changed = true
		}
	}
	return changed, nil
}
