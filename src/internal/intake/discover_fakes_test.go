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

// 本文件是 **P2 第十七块**（`discover` 本机面 + `k8s_parse`）在 Go 侧的那套假件：
// `Path.resolve` / `Path.expanduser` / `Path.mkdir` / `shutil.rmtree`（= `FS.RemoveAll`）/
// `subprocess.run`（`git rev-parse`）/ `netproxy.clone` / `config.APP_DIR`。
//
// 这些方法与 `detectTree`（形态识别面那套，见 `detect_golden_test.go`）共用一个 `calls` 流水 ——
// 两半合起来才是**一份完整的**"读了哪些机器"清单（与 regen 侧逐条对账）。

// discoverFS 是 `intake.FS` 的假件（**读写两面**）：`discover` 的 git URL 分支会
// `mkdir` 克隆缓存目录、失败时 `rmtree` 清半成品 —— 真跑就会**写这台机器**，所以必须注入。
//
// 注意它**没有独立状态**：一切都落在同一棵 `detectTree` 上（`mkdir`/`rmtree` 只记录，
// 不真建/真删 —— 金标冻的是"调了没有、参数是什么"）。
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

// RemoveAll = `shutil.rmtree(p, ignore_errors=True)`（记录里的第二格 `true` 就是这个语义）。
func (f discoverFS) RemoveAll(path string) error {
	f.tree.record(pyjson.F("rmtree", []any{path, true}))
	return nil
}

// Resolve = `Path(p).resolve()`（regen 侧的假件按"原样返回"实现，见那里的注释）。
func (d *detectTree) Resolve(path string) string {
	d.record(pyjson.F("resolve", path))
	return path
}

// expandUser = `Path(p).expanduser()`：`~` 落点由用例声明（`home`），**不进真 HOME**。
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

// run = 假 `subprocess.run`（`git -C <root> rev-parse HEAD`；P2 第十八块起也服务
// `reuse.same_origin` 那条链 —— 它会连问五条 `git -C …`，`runnerByArgv` 就是为它加的）。
//
// **argv 与 timeout 逐字进 calls** —— 这是"到底跑了哪条命令"的唯一观测点。
// `capture_output/text/errors/check` 是**调用约定**（注入点签名就是这套），不逐条进契约。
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

// clone = 假 `netproxy.clone`：**一个字节都不拉**，只回答用例声明的结果。
//
// `calls` 里记 `{url, dest, argv}`，`argv` 走 `netproxy.GitArgv`（参考实现自己那份构造）——
// 于是"**是否 `--depth`**"这条也进了契约（`--depth` 不在注入点的参数里）。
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

// assertNoExternalPrimitives 落痕哨兵（真机验收与单测都用它断言"闸门关着时一个原语都没碰"）。
//
// 它是**包级**的，所以放在这里只为复用一句文案；真正的判据在 `intake.ExternalCalls()`。
func assertNoExternalPrimitives(before int64) string {
	return fmt.Sprintf("ExternalCalls %d → %d", before, intake.ExternalCalls())
}
