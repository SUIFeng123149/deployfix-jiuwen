// Command 67 —— **Go 单文件引擎包**（`deployfix-engine-<版本>.zip`）的真机验收（第十七条轨道）。
//
// 这一条验的是**产物本身**：那个 zip 里的东西能不能在**没有 Python** 的机器上装起来、跑起来。
// 参考实现那份引擎包做不到这一点（`EnginePlanInstall` 会回「找不到可用的 Python ≥3.10」、
// 远端首推在 `probe.Python == ""` 时直接 blocked）—— 本程序把「不需要 Python」判成**事实**。
//
// 五块判据：
//
//	① **包内形态**：`bundle.json` 的 `runtime == "go"`、`schema == 1`、`version` 与仓库一致、
//	   `entrypoints` / `platforms` **就是契约里那两个名字**（`DeployFix` / `DeployFix.exe`）、
//	   `verified == true`（自证过了才回填）；
//	② **包里的二进制自己跑得起来**（**不装也能跑**）：把本平台那一份解到临时文件上执行 `version`；
//	③ **真装**（`install.EngineInstall`，临时 root、`Verify: true`）：清单是 Go 形态
//	   （`runtime_kind == "go"`）、启动器真的能敲；
//	④ **真起引擎**：装好的那份 `<root>/engine/DeployFix engine start` ⇒ `/api/v1/health` 200
//	   ⇒ `engine stop` **真的停得掉**（**用临时 DEPLOYFIX_HOME**，D52 ⑤）。
//	   ⚠ 名字是承重的：叫 `engine` 就会被 `internal/engine/lifecycle.go` 的 pid 复用防护拒绝终止
//	   —— 第一版正是这样红的（端口一直留着）；
//	⑤ **卸得掉**：`EngineUninstall` 之后安装根没了、数据目录还在。
//
// 纪律：只碰 `os.MkdirTemp` 造的一次性目录；`DEPLOYFIX_HOME` / `HOME` 全被顶到临时目录，
// 绝不写用户的真数据目录。通过判据：最后一行 `ACCEPT_RESULT=PASS` 且退出码 0。
package main

import (
	"archive/zip"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"deployfix/src/internal/install"
	"deployfix/src/internal/proc"
)

var failures int

func main() { os.Exit(run()) }

func check(name string, ok bool, detail string) {
	if ok {
		fmt.Println("PASS  " + name)
		return
	}
	failures++
	fmt.Println("FAIL  " + name + " —— " + detail)
}

func warn(name string, detail string) { fmt.Println("WARN  " + name + " —— " + detail) }

func run() int {
	fmt.Println("== 第十七条轨道 · Go 单文件引擎包（不需要 Python）==")
	fmt.Printf("  平台：%s/%s\n\n", runtime.GOOS, runtime.GOARCH)

	root, err := os.Getwd()
	if err != nil {
		fmt.Println("FAIL  取不到工作目录：", err)
		return 1
	}
	version := repoVersion(root)
	if version == "" {
		fmt.Println("FAIL  读不到 pyproject.toml 里的版本号（本程序要在仓库根跑）")
		return 1
	}
	zipPath := filepath.Join(root, "dist", "gobuild", "deployfix-engine-"+version+".zip")
	if !fileExists(zipPath) {
		check("①.1 引擎包在 dist/gobuild/", false, zipPath+" 不存在（先跑 build_engine_release.sh --verify）")
		fmt.Println("\nACCEPT_RESULT=FAIL（引擎包不在，判据的对象缺失）")
		return 1
	}

	// 临时数据目录（子进程继承环境 ⇒ 直接改本进程环境，与其它验收程序同一条口径）。
	// ⚠ **改环境之前**先记下用户真数据目录的样子 —— ④.4 的判据就是"这一趟没碰它"（D52 ⑤）。
	realHome, _ := os.UserHomeDir()
	realEngineJSON := filepath.Join(realHome, ".deployfix", "engine", "engine.json")
	realBefore := statStamp(realEngineJSON)
	work, mkErr := os.MkdirTemp("", "df67-")
	if mkErr != nil {
		fmt.Println("FAIL  建临时目录：", mkErr)
		return 1
	}
	defer func() { _ = os.RemoveAll(work) }()
	dataDir := filepath.Join(work, "home")
	_ = os.MkdirAll(dataDir, 0o755)
	_ = os.Setenv("DEPLOYFIX_HOME", dataDir)
	_ = os.Setenv("HOME", work)
	_ = os.Setenv("USERPROFILE", work)

	checkForm(zipPath, version)
	checkZipRuns(zipPath, work)
	installedRoot := checkInstall(zipPath, work, version)
	checkServe(installedRoot, dataDir)
	check("④.4 没碰用户真数据目录（D52 ⑤）", statStamp(realEngineJSON) == realBefore,
		realEngineJSON+" 变了")
	checkUninstall(installedRoot, dataDir)

	fmt.Println()
	if failures == 0 {
		fmt.Println("ACCEPT_RESULT=PASS")
		return 0
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 条不通过）\n", failures)
	return 1
}

// ── ① 包内形态 ─────────────────────────────────────────────────────────────

func checkForm(zipPath string, version string) {
	fmt.Println("① 包内形态（bundle.json 是 Go 形态 + 两个平台都在）")
	raw, err := readEntry(zipPath, "bundle.json")
	if err != nil {
		check("①.1 bundle.json 在包里", false, err.Error())
		return
	}
	var meta struct {
		Schema      int               `json:"schema"`
		Version     string            `json:"version"`
		Runtime     string            `json:"runtime"`
		Entrypoints map[string]string `json:"entrypoints"`
		Platforms   map[string]string `json:"platforms"`
		Verified    bool              `json:"verified"`
	}
	if decodeErr := json.Unmarshal(raw, &meta); decodeErr != nil {
		check("①.1 bundle.json 是合法 JSON", false, decodeErr.Error())
		return
	}
	check("①.1 schema == 1 且 version 与仓库一致", meta.Schema == 1 && meta.Version == version,
		fmt.Sprintf("schema=%d version=%q", meta.Schema, meta.Version))
	check(`①.2 runtime == "go"（形态判据只有这一条）`, meta.Runtime == "go", "runtime="+meta.Runtime)
	check("①.3 entrypoints 两份都在、且**就是契约里那两个名字**（posix=DeployFix / windows=DeployFix.exe）",
		meta.Entrypoints["posix"] == "DeployFix" && meta.Entrypoints["windows"] == "DeployFix.exe",
		fmt.Sprintf("%v", meta.Entrypoints))
	check("①.4 platforms 两个平台都在（linux-x86_64 / windows-x86_64），条目名同上",
		meta.Platforms["linux-x86_64"] == "DeployFix" &&
			meta.Platforms["windows-x86_64"] == "DeployFix.exe",
		fmt.Sprintf("%v", meta.Platforms))
	check("①.5 verified == true（构建脚本跑过自证才回填）", meta.Verified,
		"verified=false：这份包没跑过自证（build_engine_release.sh --verify）")
	// 安装器那一层的读面（同一份事实，但走**产品自己的注入面** —— 判据不该只读原始 JSON）。
	deps := install.System(install.SystemOptions{GateEnv: func(string) string { return "1" }})
	form, known := deps.BundleForm(zipPath)
	check("①.6 产品自己的 BundleForm 也认这是 Go 包（缝接上了）",
		known && form.IsGo() && form.Version == version,
		fmt.Sprintf("known=%v runtime=%q version=%q", known, form.Runtime, form.Version))
}

// ── ② 包里的二进制自己不装也能跑 ────────────────────────────────────────────

func checkZipRuns(zipPath string, work string) {
	fmt.Println("\n② 包里的二进制自己跑得起来（**不装也能跑**）")
	name := "DeployFix"
	if runtime.GOOS == "windows" {
		name = "DeployFix.exe"
	}
	data, err := readEntry(zipPath, name)
	if err != nil {
		check("②.1 包里有本平台那一份（"+name+"）", false, err.Error())
		return
	}
	target := filepath.Join(work, name)
	if writeErr := os.WriteFile(target, data, 0o755); writeErr != nil {
		check("②.1 摊出本平台那一份", false, writeErr.Error())
		return
	}
	result, runErr := proc.RunText([]string{target, "version"}, proc.Options{Dir: work, Timeout: 60 * time.Second})
	if runErr != nil {
		check("②.2 直接执行它（version）", false, runErr.Error())
		return
	}
	output := ""
	if result != nil {
		output = result.Stdout + result.Stderr
	}
	check("②.2 直接执行它（version）：输出里有 DeployFix",
		result != nil && result.ReturnCode == 0 && strings.Contains(output, "DeployFix"),
		fmt.Sprintf("rc=%d out=%q", returnCode(result), strings.TrimSpace(output)))
}

// ── ③ 真装 ─────────────────────────────────────────────────────────────────

func checkInstall(zipPath string, work string, version string) string {
	fmt.Println("\n③ 真装（install.EngineInstall，临时 root、Verify: true）")
	deps := install.System(install.SystemOptions{GateEnv: func(string) string { return "1" }})
	root := filepath.Join(work, "engine-install")
	manifest, err := install.EngineInstall(deps, zipPath, install.EngineInstallOptions{
		Root: root, Force: true, Verify: true,
	})
	if err != nil {
		check("③.1 装得上（**这台机器上没有 Python 也能装**）", false, err.Error())
		return root
	}
	check("③.1 装得上（**不需要 Python**）", true, "")
	check("③.2 清单是 Go 形态（runtime_kind == go）",
		fieldText(manifest, "runtime_kind") == "go", "runtime_kind="+fieldText(manifest, "runtime_kind"))
	check("③.3 清单版本来自 bundle.json", fieldText(manifest, "version") == version,
		"version="+fieldText(manifest, "version"))
	launcher := filepath.Join(root, "deployfix")
	if runtime.GOOS == "windows" {
		launcher = filepath.Join(root, "DeployFix.cmd")
	}
	if !fileExists(launcher) {
		check("③.4 启动器在盘上", false, launcher)
		return root
	}
	argv := []string{launcher, "version"}
	if runtime.GOOS == "windows" {
		argv = []string{"cmd", "/c", launcher, "version"}
	}
	result, runErr := proc.RunText(argv, proc.Options{Dir: root, Timeout: 60 * time.Second})
	output := ""
	if result != nil {
		output = result.Stdout + result.Stderr
	}
	check("③.4 启动器敲得动（version）",
		runErr == nil && result != nil && result.ReturnCode == 0 && strings.Contains(output, "DeployFix"),
		fmt.Sprintf("err=%v rc=%d out=%q", runErr, returnCode(result), strings.TrimSpace(output)))
	verifyOK, verifyDetail := install.EngineVerifyInstall(deps, root, 60)
	check("③.5 装后自检（判据层那条）自己也是绿的", verifyOK, verifyDetail)
	return root
}

// ── ④ 真起引擎 ─────────────────────────────────────────────────────────────

// checkServe 走**产品自己的** start / stop（而不是自己 serve 一个进程）：
//
//   - `engine start` 会写 `engine.json` + `token`（`engine serve` **不写**——一手实测：
//     直接 serve 之后数据目录里只有 `engine/token` 与 `sessions.db*`，于是 `engine stop`
//     会回「没有在运行的引擎」而**停不掉**，收尾就漏了一个常驻进程）；
//   - 于是这一块顺带把"用户会敲的那两条命令"端到端跑一遍，并判**stop 真的停掉了**。
func checkServe(root string, dataDir string) {
	fmt.Println("\n④ 真起引擎（装好的那份自己 start → health → stop，临时 DEPLOYFIX_HOME）")
	name := filepath.Join(root, "engine", "DeployFix")
	if runtime.GOOS == "windows" {
		name = filepath.Join(root, "engine", "DeployFix.exe")
	}
	if !fileExists(name) {
		check("④.1 装好的引擎在 <root>/engine/ 下", false, name)
		return
	}
	start, startErr := proc.RunText([]string{name, "engine", "start"},
		proc.Options{Dir: root, Timeout: 180 * time.Second})
	startOut := ""
	if start != nil {
		startOut = start.Stdout + start.Stderr
	}
	if startErr != nil || start == nil || start.ReturnCode != 0 {
		check("④.1 engine start 成功", false,
			fmt.Sprintf("err=%v rc=%d out=%q", startErr, returnCode(start), strings.TrimSpace(startOut)))
		return
	}
	check("④.1 engine start 成功（临时 HOME，不需要 Python）", true, "")
	check("④.2 它写下了 engine.json（start 那条路的产物）",
		fileExists(filepath.Join(dataDir, "engine", "engine.json")), dataDir)
	port := enginePort(filepath.Join(dataDir, "engine", "engine.json"))
	if port == 0 {
		check("④.3 engine.json 里有端口", false, "读不到 port")
		return
	}
	code := 0
	deadline := time.Now().Add(40 * time.Second)
	for time.Now().Before(deadline) {
		code = httpCode(fmt.Sprintf("http://127.0.0.1:%d/api/v1/health", port))
		if code == 200 {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	check("④.3 /api/v1/health == 200（引擎真的在服务）", code == 200,
		fmt.Sprintf("HTTP %d（端口=%d）", code, port))
	stop, stopErr := proc.RunText([]string{name, "engine", "stop"},
		proc.Options{Dir: root, Timeout: 60 * time.Second})
	check("④.5 engine stop 成功（用户会敲的那一条）",
		stopErr == nil && stop != nil && stop.ReturnCode == 0,
		fmt.Sprintf("err=%v rc=%d", stopErr, returnCode(stop)))
	stopped := false
	for attempt := 0; attempt < 20; attempt++ {
		if httpCode(fmt.Sprintf("http://127.0.0.1:%d/api/v1/health", port)) == 0 {
			stopped = true
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	check("④.6 stop 之后端口真的没了（不留常驻进程）", stopped,
		fmt.Sprintf("端口 %d 还在应答", port))
}

// ── ⑤ 卸得掉 ───────────────────────────────────────────────────────────────

func checkUninstall(root string, dataDir string) {
	fmt.Println("\n⑤ 卸得掉（安装根没了、数据目录还在）")
	deps := install.System(install.SystemOptions{GateEnv: func(string) string { return "1" }})
	if _, err := install.EngineUninstall(deps, install.EngineUninstallOptions{Root: root}); err != nil {
		check("⑤.1 EngineUninstall 成功", false, err.Error())
		return
	}
	check("⑤.1 安装根被删掉", !dirExists(root), root+" 还在")
	check("⑤.2 数据目录**没被**删（没加 --purge）", dirExists(dataDir), dataDir+" 不见了")
}

// ── 小工具 ─────────────────────────────────────────────────────────────────

func repoVersion(root string) string {
	data, err := os.ReadFile(filepath.Join(root, "pyproject.toml"))
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		if line != strings.TrimLeft(line, " \t") || !strings.HasPrefix(line, "version") {
			continue
		}
		rest := strings.TrimSpace(strings.TrimPrefix(line, "version"))
		if !strings.HasPrefix(rest, "=") {
			continue
		}
		return strings.Trim(strings.TrimSpace(strings.TrimPrefix(rest, "=")), `"'`)
	}
	return ""
}

func readEntry(zipPath string, name string) ([]byte, error) {
	archive, err := zip.OpenReader(zipPath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = archive.Close() }()
	for _, entry := range archive.File {
		if entry.Name != name {
			continue
		}
		handle, openErr := entry.Open()
		if openErr != nil {
			return nil, openErr
		}
		defer func() { _ = handle.Close() }()
		return io.ReadAll(handle)
	}
	return nil, fmt.Errorf("包里没有 %s", name)
}

func fieldText(obj interface{ Get(string) (any, bool) }, key string) string {
	value, present := obj.Get(key)
	if !present {
		return ""
	}
	text, _ := value.(string)
	return text
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// dirExists 是**目录**判据（`fileExists` 对目录恒假 —— 用它判目录会得到一条假红，第一版就踩了）。
func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// statStamp 给一个路径拍个"存不存在 + mtime"的戳（④.4 判"没碰用户真数据目录"用它）。
func statStamp(path string) string {
	info, err := os.Stat(path)
	if err != nil {
		return "absent"
	}
	return fmt.Sprintf("%d/%d", info.Size(), info.ModTime().UnixNano())
}

// enginePort 从 `engine.json` 里读端口（读不到回 0）。
func enginePort(path string) int {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	var info struct {
		Port int `json:"port"`
	}
	if decodeErr := json.Unmarshal(raw, &info); decodeErr != nil {
		return 0
	}
	return info.Port
}

func returnCode(result *proc.Result) int {
	if result == nil {
		return -1
	}
	return result.ReturnCode
}

func httpCode(url string) int {
	client := &http.Client{Timeout: 5 * time.Second}
	response, err := client.Get(url)
	if err != nil {
		return 0
	}
	defer func() { _ = response.Body.Close() }()
	_, _ = io.Copy(io.Discard, response.Body)
	return response.StatusCode
}
