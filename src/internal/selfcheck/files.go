package selfcheck

import (
	"bytes"
	"sort"

	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/pyjson"
)

// CheckFiles 复刻 `_check_files(project_root, auto_fix)`：项目内 `.sh` 的换行卫生。
//
// 逐条照抄：
//
//   - `root` 为空 → 不产生任何结论（`[]`）；
//   - 遍历 `sorted(Path(root).rglob("*.sh"))[:50]` —— **排序是契约、上限 50 是契约**
//     （第 51 个之后的问题这一轮根本看不到）。排序**在这一层**做（`FS.GlobSH` 只保证
//     "枚举到哪些文件"，枚举顺序不是契约 —— §10.4 第 53 条）；
//   - 读不了的**跳过**（`except OSError: continue`）；
//   - 只有含 `\r\n` 的才算"脏"；`auto_fix` 时替换成 `\n` 并记进"已修复"，
//     写失败（或 `auto_fix=False`）记进"脏"；
//   - 有修好的 → OK + `fixed=True`；只有脏的 → WARN + 手动命令；都没有 → OK。
//
// `f"已自动修复 CRLF → LF：{', '.join(fixed)}"` 用的是**基名**（`path.name`），
// `f"...：{dirty}"` 用的是 **Python 的 list repr**（`['a.sh', 'b.sh']`）—— 两者都照抄。
func CheckFiles(d Deps, projectRoot string, autoFix bool) []Check {
	if projectRoot == "" {
		return []Check{}
	}
	fixed := []string{}
	dirty := []string{}
	files := append([]string{}, d.FS.GlobSH(projectRoot)...)
	sort.Strings(files)
	if len(files) > 50 {
		files = files[:50]
	}
	for _, path := range files {
		data, err := d.FS.ReadBytes(path)
		if err != nil {
			continue
		}
		if !bytes.Contains(data, []byte("\r\n")) {
			continue
		}
		if autoFix {
			normalized := bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
			if err := d.FS.WriteBytes(path, normalized); err != nil {
				dirty = append(dirty, hostpath.Name(path))
			} else {
				fixed = append(fixed, hostpath.Name(path))
			}
		} else {
			dirty = append(dirty, hostpath.Name(path))
		}
	}
	if len(fixed) > 0 {
		return []Check{{Key: "files", Title: "脚本换行", Status: OK,
			Detail: "已自动修复 CRLF → LF：" + joinStrings(fixed, ", "), Fixed: true}}
	}
	if len(dirty) > 0 {
		return []Check{{Key: "files", Title: "脚本换行", Status: WARN,
			Detail: "存在 CRLF 脚本（Linux 容器会报 no such file or directory）：" +
				pyStr(pyjson.AsList(dirty)),
			Fix: "dos2unix *.sh  或  sed -i 's/\\r$//' *.sh"}}
	}
	return []Check{{Key: "files", Title: "脚本换行", Status: OK, Detail: "项目内 .sh 均为 LF"}}
}

// joinStrings 是 `sep.join(items)`。
func joinStrings(items []string, separator string) string {
	out := ""
	for index, item := range items {
		if index > 0 {
			out += separator
		}
		out += item
	}
	return out
}
