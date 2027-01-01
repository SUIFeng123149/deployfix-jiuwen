package selfcheck

import (
	"bytes"
	"sort"

	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/pyjson"
)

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
