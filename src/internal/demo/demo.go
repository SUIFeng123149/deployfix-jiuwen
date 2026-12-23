// Package demo 提供 `deployfix up demo` 的内置样例。
//
// 为什么要有它：新装一台机器，「这东西到底能干什么」那一步没有入口 —— `up .` 得先有一个
// 自己的项目跑得动。样例是**故意写坏**的一个小服务（`mini-api`：`app.py` 少一个 import，
// 启动即崩），一次 `up demo` 就把「接入 → 预检 → 部署失败 → 自动排障 → 改对 → 验绿」
// 整条链走完。
//
// 三条纪律：
//
//	① **零命令树改动**：位置参数不新增、也不改成「可选」。`up demo` 是**魔法值**（`Keyword`），
//	   规则是「路径真的存在就按路径；不存在、且恰好等于 demo 才用样例」。理由：命令树被
//	   `cli/testdata/command_tree.json` 冻着（32 个子命令），改一处就要重录金标（D106 先例）。
//	② **幂等**：样例落在 `<数据目录>/demo/mini-api`，已有文件**不覆盖** —— 用户改好的
//	   `app.py` 是排障成果，第二次 `up demo` 不能把它打回坏版本。
//	③ **不碰真项目**：只在数据目录里建目录、写文件。
package demo

import (
	"embed"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Keyword 是 `up` 位置参数里的魔法值。
const Keyword = "demo"

// SampleName 是内置样例的目录名（同时也是 `samples/` 下的目录名）。
const SampleName = "mini-api"

// SamplePort 是样例监听的端口 —— 与样例里 `start.sh` / `app.py` 的默认值一致。
const SamplePort = 18099

// samples 是内置样例本体（`//go:embed` 只能取本包目录树内的文件）。
//
//go:embed samples/mini-api
var samples embed.FS

// Deps 是这一层用到的四个原语（生产装配见 `System`；本包不自己调 `os`，测试才好钉）。
type Deps struct {
	// MkdirAll 建目录（`os.MkdirAll`）。
	MkdirAll func(path string, mode os.FileMode) error
	// WriteFile 写文件（`os.WriteFile`）。
	WriteFile func(path string, data []byte, mode os.FileMode) error
	// Exists 判存在（`os.Stat` 不报错即存在）。
	Exists func(path string) bool
	// Home 数据目录（`DEPLOYFIX_HOME` 或 `~/.deployfix`；生产由出口给）。
	Home func() (string, error)
}

// System 是生产装配。
func System() Deps {
	return Deps{
		MkdirAll:  os.MkdirAll,
		WriteFile: os.WriteFile,
		Exists: func(path string) bool {
			_, err := os.Stat(path)
			return err == nil
		},
		Home: os.UserHomeDir,
	}
}

// Root 返回样例的落地目录：`<home>/demo/mini-api`。
func Root(home string) string { return filepath.Join(home, "demo", SampleName) }

// Resolve 把 `up` 的位置参数翻成真实路径。返回 "" = 不是样例关键词（照旧按路径处理）。
//
// 三条判断按顺序：不是魔法值 ⇒ 不是；`location` 这个**路径真的存在** ⇒ 不是（用户可能
// 恰好有个叫 demo 的目录）；否则落地样例并返回它的路径。
func Resolve(deps Deps, location string) (string, error) {
	if location != Keyword {
		return "", nil
	}
	if deps.Exists != nil && deps.Exists(location) {
		return "", nil
	}
	return Materialize(deps)
}

// Materialize 把内置样例写到 `<home>/demo/mini-api` 并返回那个目录。
//
// 幂等：目录已在、文件已在都跳过（**不覆盖**）。`.sh` 落 0755（`sh start.sh` 与
// `./start.sh` 都要能跑），其余 0644。
func Materialize(deps Deps) (string, error) {
	home, err := deps.Home()
	if err != nil {
		return "", err
	}
	root := Root(home)
	if err := deps.MkdirAll(root, 0o755); err != nil {
		return "", err
	}
	entries, err := fs.ReadDir(samples, "samples/"+SampleName)
	if err != nil {
		return "", err
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		path := filepath.Join(root, name)
		if deps.Exists != nil && deps.Exists(path) {
			continue
		}
		data, err := fs.ReadFile(samples, "samples/"+SampleName+"/"+name)
		if err != nil {
			return "", err
		}
		mode := os.FileMode(0o644)
		if strings.HasSuffix(name, ".sh") {
			mode = 0o755
		}
		if err := deps.WriteFile(path, data, mode); err != nil {
			return "", err
		}
	}
	return root, nil
}
