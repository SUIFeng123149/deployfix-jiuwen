package main

import (
	"os"
	"strings"

	"deployfix/src/internal/config"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/release"
	"deployfix/src/internal/ui"
)

// version 由构建期注入（`-ldflags "-X main.version=0.56.85"`）。
var version = "0.0.0-dev"

func main() {
	environ := map[string]string{}
	for _, entry := range os.Environ() {
		if index := strings.Index(entry, "="); index > 0 {
			environ[entry[:index]] = entry[index+1:]
		}
	}
	configFile := config.ConfigPathOf(environ)
	deps := release.System(release.SystemOptions{GateEnv: os.Getenv})
	out := ui.SafeWriter(ui.System(ui.SystemOptions{Stdout: os.Stdout}), os.Stdout)
	os.Exit(release.RunMain(deps, os.Args[1:], out, release.MainOptions{
		PackageVersionString: version,
		LoadConfig:           func() (*pyjson.Object, error) { return loadConfigObject(configFile) },
	}))
}

func loadConfigObject(configFile string) (*pyjson.Object, error) {
	table, err := config.LoadConfig(configFile)
	if err != nil {
		return nil, err
	}
	return objectOfMap(table), nil
}

func objectOfMap(table map[string]any) *pyjson.Object {
	object := pyjson.NewObject()
	for key, value := range table {
		object.Set(key, objectValueOf(value))
	}
	return object
}

func objectValueOf(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		return objectOfMap(typed)
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, objectValueOf(item))
		}
		return out
	}
	return value
}
