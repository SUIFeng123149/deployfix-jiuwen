package intake_test

import (
	"fmt"
	"strings"
	"time"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/netproxy"
	"deployfix/src/internal/pyjson"
)

type discoverFS struct{ tree *detectTree }

func (f discoverFS) Exists(path string) bool { return f.tree.Exists(path) }

func (f discoverFS) IsDir(path string) bool { return f.tree.IsDir(path) }

func (f discoverFS) ListDir(path string) ([]string, error) { return f.tree.ListDir(path), nil }

// MkdirAll = `Path(p).mkdir(parents=True, exist_ok=True)`（regen 侧的记录是 `[路径, true, true]`）。
func (f discoverFS) MkdirAll(path string) error {
	f.tree.record(pyjson.F("mkdir", []any{path, true, true}))
	return nil
}

// WriteText 本域用不到（`discover` 不写文件），留着是为了满足接口。
func (f discoverFS) WriteText(path, content string) error {
	f.tree.content[path] = content
	f.tree.put(path, "file")
	return nil
}

func (f discoverFS) ReadText(path string) (string, error) { return f.tree.ReadText(path) }

func (f discoverFS) RemoveAll(path string) error {
	f.tree.record(pyjson.F("rmtree", []any{path, true}))
	return nil
}

// Resolve = `Path(p).resolve()`（regen 侧的假件按"原样返回"实现，见那里的注释）。
func (d *detectTree) Resolve(path string) string {
	d.record(pyjson.F("resolve", path))
	return path
}

func (d *detectTree) expandUser(path string) string {
	d.record(pyjson.F("expanduser", path))
	if path == "~" {
		return d.home
	}
	if strings.HasPrefix(path, "~/") {
		return d.home + path[1:]
	}
	return path
}

func (d *detectTree) run(argv []string, timeout time.Duration) (netproxy.RunResult, error) {
	d.record(pyjson.F("run", anyStrings(argv)),
		pyjson.F("timeout", int(timeout.Seconds())))
	if d.runnerRaise == "oserror" {
		return netproxy.RunResult{}, fmt.Errorf("runner 起不来（金标里冻结的异常分支）")
	}
	spec := d.runner
	if byArgv := d.runnerByArgv[strings.Join(argv, " ")]; byArgv != nil {
		spec = byArgv
	}
	result := netproxy.RunResult{}
	if spec != nil {
		result.Code = int(golden.Int(spec, "returncode"))
		result.Stdout = golden.Str(spec, "stdout")
		result.Stderr = golden.Str(spec, "stderr")
	}
	return result, nil
}

func (d *detectTree) clone(url, dest string, say func(string)) netproxy.CloneResult {
	argv := netproxy.GitArgv(url, dest, "")
	d.record(pyjson.F("clone", pyjson.NewObjectFrom(
		pyjson.F("url", url),
		pyjson.F("dest", dest),
		pyjson.F("argv", anyStrings(argv)),
	)))
	result := netproxy.CloneResult{}
	if d.cloneResult == nil {
		return result
	}
	result.OK = golden.Bool(d.cloneResult, "ok")
	result.Proxy = golden.Str(d.cloneResult, "proxy")
	result.Err = golden.Str(d.cloneResult, "error")
	for _, raw := range golden.Arr(d.cloneResult, "attempts") {
		item := golden.Obj(raw)
		if item == nil {
			continue
		}
		attempt := netproxy.Attempt{Proxy: golden.Str(item, "proxy"),
			OK: golden.Bool(item, "ok"), Detail: golden.Str(item, "detail")}
		result.Attempts = append(result.Attempts, attempt)
	}
	return result
}

func assertNoExternalPrimitives(before int64) string {
	return fmt.Sprintf("ExternalCalls %d → %d", before, intake.ExternalCalls())
}
