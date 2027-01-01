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

const SamplePort = 18099

// samples 是内置样例本体（`//go:embed` 只能取本包目录树内的文件）。
//
//go:embed samples/mini-api
var samples embed.FS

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

func Resolve(deps Deps, location string) (string, error) {
	if location != Keyword {
		return "", nil
	}
	if deps.Exists != nil && deps.Exists(location) {
		return "", nil
	}
	return Materialize(deps)
}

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
