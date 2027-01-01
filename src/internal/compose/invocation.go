package compose

import (
	"runtime"
	"strings"
)

const ComposeEnvName = "COMPOSE_FILE"

func ComposeFileSeparator() string {
	if runtime.GOOS == "windows" {
		return ";"
	}
	return ":"
}

func ComposeFileList(files []string, separator string) string {
	kept := make([]string, 0, len(files))
	for _, file := range files {
		file = strings.TrimSpace(file)
		if file == "" {
			continue
		}
		kept = append(kept, file)
	}
	return strings.Join(kept, separator)
}

type Invocation struct {
	// File 主文件（`profile.ComposeFile` 是契约；空串 = 不带 `-f`）。
	File     string
	Extras   []string
	Profiles []string
}

func (i Invocation) Argv(base []string) []string {
	return WithProfiles(WithFile(base, i.File), i.Profiles)
}

func (i Invocation) HasMultipleFiles() bool {
	if strings.TrimSpace(i.File) == "" {
		return false
	}
	for _, extra := range i.Extras {
		extra = strings.TrimSpace(extra)
		if extra == "" || extra == i.File {
			continue
		}
		return true
	}
	return false
}

func (i Invocation) Files() []string {
	files := []string{}
	if file := strings.TrimSpace(i.File); file != "" {
		files = append(files, file)
	}
	for _, extra := range i.Extras {
		extra = strings.TrimSpace(extra)
		if extra == "" || extra == i.File {
			continue
		}
		files = append(files, extra)
	}
	return files
}

func (i Invocation) Env(base map[string]string) map[string]string {
	out := make(map[string]string, len(base)+1)
	for key, value := range base {
		out[key] = value
	}
	if !i.HasMultipleFiles() {
		return out
	}
	out[ComposeEnvName] = ComposeFileList(i.Files(), ComposeFileSeparator())
	return out
}

func (i Invocation) EnvIsEmpty() bool { return !i.HasMultipleFiles() }

func SameArgv(a []string, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for index := range a {
		if a[index] != b[index] {
			return false
		}
	}
	return true
}
