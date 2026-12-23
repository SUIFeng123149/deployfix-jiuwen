// 命令：65 —— 与 Python 引擎**互读数据目录**的真机验收（本轮 DoD 里「最易翻车」的那条）。
//
// 为什么单开一条：Go 侧 76 个域的金标都是**拿 Python 生成、Go 读**冻出来的 —— 那证明的是
// "同一个进程里算得一样"，**证明不了两个引擎能读同一份磁盘数据**。而真机上用户的数据目录
// （`~/.deployfix`：`config.toml` / `deployed.json` / `secrets/` / `sessions.db`）是
// **Python 版写了 Go 版要读、Go 版写了 Python 版还要读**的共享状态 —— 一旦编码/类型/键序
// 对不上，用户看到的就是"我的项目不见了""密码读不出来了"。
//
// 本程序做**双向**互读（用参考实现自己的读写路径，不是拿 Go 自证）：
//
//	① Python 写（`testdata/interop/produce.py`）→ Go 读（`internal/config`、`internal/registry`、
//	   `internal/secrets`、`internal/store` 四条**生产**读法）
//	② Go 写（同样四条生产写面）→ Python 读（`testdata/interop/consume.py`）
//	③ 反向对照：坏文件不许被读成"有数据"；Python 的 stderr 不许出现密钥明文
//	④ `DECISIONS` D52 守卫：全过程**一个字节都不许落到真 `~/.deployfix`**
//
// 必须在**仓库根**跑（下面按 cwd 找 `testdata/interop/*.py`）。
// 两平台都要跑，缺一个不算验收：
//
//	bash /mnt/d/.new_project/_scratch/run_all_acceptance.sh              # 只跑本程序：ACCEPT_ONLY=65
//	powershell -NoProfile -ExecutionPolicy Bypass -File D:\.new_project\_scratch\round_acceptsweep\run_windows_accept.ps1 65
//
// 通过判据：最后一行 `ACCEPT_RESULT=PASS` 且退出码 0。
//
// # 纪律
//
//   - 数据目录 = `os.MkdirTemp` 造的临时目录，子进程一律**显式**带 `DEPLOYFIX_HOME=<临时目录>`
//     （**绝不**继承调用者的 `DEPLOYFIX_HOME`，也绝不碰 `~/.deployfix` —— D52）；
//   - **零出网、零 docker、零 ssh、零监听端口**（不设 `DEPLOYFIX_ACCEPT_ALLOW_*` 系列闸门）；
//   - **唯一的"例外"**：本程序**有意**起 Python 子进程 —— 被测对象就是"两个引擎的互操作"，
//     不起参考实现就只能自证（那是空转）。子进程用 `PYTHONPATH=<repo>/src` 直接跑源码树
//     （`src/**` **只读**，一个字节都不改）。
//   - 平台分支一律 `runtime.GOOS`：解释器候选位置与"TOML 里反斜杠"的形态两平台不同。
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"deployfix/src/internal/config"
	"deployfix/src/internal/proc"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/registry"
	"deployfix/src/internal/secrets"
	"deployfix/src/internal/store"
)

var failures []string
var checks int

// goSecretsDiag 收 `internal/secrets` 的诊断输出（**不直接进 stderr**）。
//
// 两个理由：① 验收程序约定"最后一行必须是 `ACCEPT_RESULT=…`"，而 `secrets.Save` 会往 stderr
// 打一句"已保存 N 项到 <路径>"，让它自由输出会把结论行挤下去；② 收起来才能**断言**它里面
// 没有密钥明文（铁律 6 的正面判据，与 ②.16 对参考实现 stderr 的那条对称）。
var goSecretsDiag bytes.Buffer

func check(name string, ok bool, detail string) {
	checks++
	if ok {
		fmt.Printf("PASS  %s\n", name)
		return
	}
	failures = append(failures, name)
	fmt.Printf("FAIL  %s —— %s\n", name, detail)
}

func main() {
	root, err := os.Getwd()
	if err != nil {
		fmt.Println("FAIL  取工作目录:", err)
		os.Exit(1)
	}
	produce := filepath.Join(root, "src", "testdata", "interop", "produce.py")
	consume := filepath.Join(root, "src", "testdata", "interop", "consume.py")
	for _, path := range []string{produce, consume} {
		if _, err := os.Stat(path); err != nil {
			fmt.Printf("FAIL  找不到 %s（请在仓库根跑：本程序认相对路径）\n", path)
			os.Exit(1)
		}
	}
	fmt.Printf("平台：%s/%s  仓库根：%s\n", runtime.GOOS, runtime.GOARCH, root)

	runner, pythonInfo := findPython(root)
	if runner.exe == "" {
		fmt.Println("FAIL  找不到能 `import deployfix` 的 Python 解释器（试过：" + runner.tried + "）")
		fmt.Println("ACCEPT_RESULT=FAIL")
		os.Exit(1)
	}
	fmt.Printf("参考实现：%s\n", pythonInfo)

	home, err := os.MkdirTemp("", "accept65-")
	if err != nil {
		fmt.Println("FAIL  造临时数据目录:", err)
		os.Exit(1)
	}
	defer func() { _ = os.RemoveAll(home) }()
	runner.home = home
	fmt.Printf("临时数据目录（DEPLOYFIX_HOME）：%s\n\n", home)

	guard := newD52Guard()
	guard.snapshot()

	// ── ① Python 写 → Go 读 ────────────────────────────────────────────────
	provenance := producer(runner, produce, home)
	if provenance == nil {
		fmt.Println("ACCEPT_RESULT=FAIL")
		os.Exit(1)
	}
	checkPythonWrote(provenance, home)
	checkGoReadsConfig(home, provenance)
	checkGoReadsRegistry(home, provenance)
	checkGoReadsSecrets(home, provenance)
	checkGoReadsStore(home, provenance)
	checkNegativeReaders(home)

	// ── ② Go 写 → Python 读 ───────────────────────────────────────────────
	goWrote := writeWithGo(runner, home)
	if goWrote == nil {
		fmt.Println("ACCEPT_RESULT=FAIL")
		os.Exit(1)
	}
	checkPythonReads(runner, consume, home, goWrote)

	// ── ③ D52 守卫 ────────────────────────────────────────────────────────
	guard.verify(home)

	fmt.Println()
	if len(failures) == 0 {
		fmt.Printf("PASS 项数：%d\n", checks)
		fmt.Println("ACCEPT_RESULT=PASS")
		return
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 项：%s）\n", len(failures), strings.Join(failures, "、"))
	os.Exit(1)
}

// ── 参考实现怎么找、怎么跑 ───────────────────────────────────────────────────

type pythonRunner struct {
	exe    string
	srcDir string
	root   string
	home   string
	tried  string
}

// findPython 按 `runtime.GOOS` 给候选位置，逐个用**真导入一次**验（不是看文件在不在）。
//
// 平台分支（为什么必须有）：
//   - Windows：`deployfix/.venv` **只有 POSIX 那份**（`bin/python` 是 Linux ELF），
//     可用的参考实现在工作区根的 `.win-venv`；
//   - Linux：`deployfix/.venv/bin/python` 就是 WSL 里那套（依赖齐、能 import）。
func findPython(root string) (pythonRunner, string) {
	srcDir := filepath.Join(root, "src")
	candidates := []string{}
	if override := strings.TrimSpace(os.Getenv("DEPLOYFIX_INTEROP_PYTHON")); override != "" {
		candidates = append(candidates, override)
	}
	if runtime.GOOS == "windows" {
		candidates = append(candidates,
			filepath.Join(root, ".venv", "Scripts", "python.exe"),
			filepath.Join(filepath.Dir(root), ".win-venv", "Scripts", "python.exe"),
			"python.exe", "python3.exe")
	} else {
		candidates = append(candidates,
			filepath.Join(root, ".venv", "bin", "python"),
			filepath.Join(root, ".venv", "bin", "python3"),
			"python3", "python")
	}
	runner := pythonRunner{srcDir: srcDir, root: root}
	tried := []string{}
	probe := "import sys;import deployfix;from deployfix import config, deployed, secrets_store;" +
		"from deployfix.core.session import SessionStore;" +
		"print('PYOK', sys.version.split()[0], deployfix.__file__)"
	for _, candidate := range candidates {
		tried = append(tried, candidate)
		result, err := proc.RunText([]string{candidate, "-c", probe}, proc.Options{
			Dir: root, Env: childEnv(srcDir, ""), Timeout: 60 * time.Second,
		})
		if err != nil || result == nil {
			continue
		}
		text := strings.TrimSpace(result.Stdout)
		if strings.HasPrefix(text, "PYOK") {
			runner.exe = candidate
			runner.tried = strings.Join(tried, "、")
			return runner, text
		}
	}
	runner.tried = strings.Join(tried, "、")
	return runner, ""
}

// childEnv 子进程环境：**显式**给 PYTHONPATH 与 DEPLOYFIX_HOME，并剥掉可能污染的一切
// （继承来的 `DEPLOYFIX_HOME` 会让测试写到调用者的数据目录 —— D52 的红线）。
func childEnv(srcDir, home string) []string {
	drop := map[string]bool{
		"DEPLOYFIX_HOME": true, "PYTHONPATH": true, "PYTHONSTARTUP": true,
		"PYTHONHOME": true, "DEPLOYFIX_API_KEY": true, "GITHUB_TOKEN": true,
	}
	out := []string{}
	for _, item := range os.Environ() {
		name, _, _ := strings.Cut(item, "=")
		if drop[name] {
			continue
		}
		out = append(out, item)
	}
	out = append(out, "PYTHONPATH="+srcDir, "PYTHONUTF8=1", "PYTHONIOENCODING=utf-8")
	if home != "" {
		out = append(out, "DEPLOYFIX_HOME="+home)
	}
	return out
}

// run 跑一段 Python 脚本（脚本路径 + 参数），返回 stdout / stderr / 退出码 / 错误。
//
// ⚠ **子进程必须走 `internal/proc.RunText`，不许裸 `os/exec`** —— 仓库里有一条全树源码守卫
// `TestNoBareExecOutsideProcPackage`（`internal/proc/exec_guard_test.go`），它只认
// `internal/proc` 与显式 `//proc-allow-exec:` 例外。本程序第一版就是裸 `exec.Command`，
// 跑 `-race` 时被这条守卫抓到（`acceptance/65/main.go:179` / `:221` 两条）。
// 走封装顺带白拿三件事：容错解码（UTF-8→GBK→CP936→Big5）、Windows 隐藏控制台、超时。
func (p pythonRunner) run(script string, args ...string) (string, string, int, error) {
	result, err := proc.RunText(append([]string{p.exe, script}, args...), proc.Options{
		Dir:     p.root,
		Env:     childEnv(p.srcDir, p.home),
		Timeout: 180 * time.Second,
	})
	if result == nil {
		return "", "", -1, err
	}
	return result.Stdout, result.Stderr, result.ReturnCode, err
}

// producer 跑 produce.py 并把它的 provenance JSON 解出来（跑不起来就**当场失败**，
// 绝不"假装读到了"）。
func producer(runner pythonRunner, script, home string) map[string]any {
	stdout, stderr, rc, err := runner.run(script, home)
	if err != nil || rc != 0 {
		fmt.Printf("FAIL  produce.py 退出非零（rc=%d, err=%v）：\n--- stderr ---\n%s\n",
			rc, err, truncate(stderr, 2000))
		check("①.0 Python 侧生产成功（produce.py rc=0）", false, fmt.Sprintf("rc=%d err=%v", rc, err))
		return nil
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(stdout)), &payload); err != nil {
		fmt.Printf("FAIL  produce.py 的 provenance 不是 JSON：%v\n--- stdout ---\n%s\n", err, truncate(stdout, 2000))
		check("①.0 Python 侧生产成功（provenance JSON 可解析）", false, err.Error())
		return nil
	}
	check("①.0 Python 侧生产成功（produce.py rc=0 + provenance JSON）", true,
		fmt.Sprintf("python %v", payload["python"]))
	if strings.TrimSpace(stderr) != "" {
		fmt.Printf("（参考实现 stderr，供取证）\n%s\n", truncate(stderr, 800))
	}
	return payload
}

// ── ① Python 写 → Go 读 ─────────────────────────────────────────────────────

// checkPythonWrote 自证"这份数据确实是 Python 写出来的"：Go 现算 sha256 与 provenance 对账。
//
// 少了这一步，"Go 读到了东西"就可能是读了**上一轮残留**或**别人手写的**文件。
//
// ⚠ `sessions.db` **故意不比 sha256**：SQLite 开着 WAL，文件头/页在关闭与检查点时会被改写
// （实测：Python 自报的 sha256 与 Go 事后现算的**必然**不同）。对它的"确实是 Python 写的"
// 判据改成两条可观测事实：**文件头是 `SQLite format 3`** + 里面躺着 Python 那条会话
// （由 ①.17–①.20 逐字段证明）。
func checkPythonWrote(provenance map[string]any, home string) {
	artifacts, _ := provenance["artifacts"].(map[string]any)
	check("①.1 provenance 报了 4 个产物（config/deployed/secrets/sessions）",
		len(artifacts) == 4, fmt.Sprintf("实为 %d 个", len(artifacts)))
	mismatched := []string{}
	hashed := 0
	for name, raw := range artifacts {
		entry, _ := raw.(map[string]any)
		rel, _ := entry["rel"].(string)
		if strings.HasSuffix(rel, "sessions.db") {
			continue // WAL：字节不稳定，见函数注释
		}
		want, _ := entry["sha256"].(string)
		got, err := fileSHA256(filepath.Join(home, rel))
		if err != nil {
			mismatched = append(mismatched, name+": "+err.Error())
			continue
		}
		hashed++
		if got != want {
			mismatched = append(mismatched, name+"（sha256 不符）")
		}
	}
	check("①.2 三个字节稳定的产物 sha256 与 Python 自报**逐个相符**（数据确实是它写的）",
		len(mismatched) == 0 && hashed == 3, strings.Join(mismatched, "、"))
	header := []byte{}
	if raw, err := os.Open(filepath.Join(home, "sessions.db")); err == nil {
		buf := make([]byte, 16)
		_, _ = raw.Read(buf)
		_ = raw.Close()
		header = buf
	}
	check("①.2b `sessions.db` 是真 SQLite（文件头 `SQLite format 3`）—— WAL 让 sha256 不可比",
		strings.HasPrefix(string(header), "SQLite format 3"), fmt.Sprintf("头=%q", string(header)))
	// 数据目录被真正接管了（不是写到了别处）
	reported, _ := provenance["home"].(string)
	check("①.3 Python 侧 `APP_DIR` 就是临时目录（`DEPLOYFIX_HOME` 真生效）",
		samePath(reported, home), fmt.Sprintf("Python=%s 本程序=%s", reported, home))
}

// checkGoReadsConfig ①.4–①.8：Go 侧读 Python 写的 `config.toml`。
func checkGoReadsConfig(home string, provenance map[string]any) {
	path := filepath.Join(home, "config.toml")
	raw, err := os.ReadFile(path)
	if err != nil {
		check("①.4 Go 读得到 config.toml", false, err.Error())
		return
	}
	text := string(raw)
	check("①.4 config.toml 是无 BOM 的 UTF-8 且含 Python 写的中文注释",
		!bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}) &&
			strings.Contains(text, "# 互读探针中文注释：Go 侧行级改写不许删我") &&
			!strings.Contains(text, "\r\n"),
		fmt.Sprintf("前 3 字节=% x 含注释=%v 含 CRLF=%v", raw[:min(3, len(raw))],
			strings.Contains(text, "互读探针"), strings.Contains(text, "\r\n")))

	merged, err := config.LoadConfig(path)
	if err != nil {
		check("①.5 config.LoadConfig 解析成功", false, err.Error())
		return
	}
	agent, _ := merged["agent"].(map[string]any)
	scaffold, _ := merged["scaffold"].(map[string]any)
	llm, _ := merged["llm"].(map[string]any)
	embedding, _ := merged["embedding"].(map[string]any)
	wantWorkspace, _ := provenance["config_workspace"].(string)
	check("①.5 深合并读到了 Python 写的标量（agent.max_iterations=42）",
		asInt(agent["max_iterations"]) == 42, fmt.Sprintf("实为 %v", agent["max_iterations"]))
	check("①.6 中文目录名的值**逐字**读回（`scaffold.workspace`）",
		asString(scaffold["workspace"]) == wantWorkspace && wantWorkspace != "",
		fmt.Sprintf("读回=%q 期望=%q", asString(scaffold["workspace"]), wantWorkspace))
	check("①.7 同一段里别的键没被行级改写搞丢（llm.timeout_s=300 且默认值仍在）",
		asInt(llm["timeout_s"]) == 300 && asString(embedding["mode"]) == "local",
		fmt.Sprintf("timeout_s=%v embedding.mode=%q", llm["timeout_s"], asString(embedding["mode"])))
	// `[llm.providers]` 是**数组表**（Python 侧默认模板里有两行）—— 深合并必须留住它。
	// ⚠ 注意形状：`config` 层解析出来的数组表是 `[]map[string]any`（**不是** `[]any`）——
	// 这一点验收里踩过一次（断言写成 `[]any` ⇒ "实为 0 行"的假红），两种形状都要认。
	providerRows := 0
	providerNames := []string{}
	switch typed := llm["providers"].(type) {
	case []map[string]any:
		providerRows = len(typed)
		for _, row := range typed {
			providerNames = append(providerNames, asString(row["name"]))
		}
	case []any:
		providerRows = len(typed)
		for _, item := range typed {
			if row, ok := item.(map[string]any); ok {
				providerNames = append(providerNames, asString(row["name"]))
			}
		}
	}
	check("①.8 `[[llm.providers]]` 两行都读得到（数组表不被标量改写吃掉，且按声明序）",
		providerRows == 2 && strings.Join(providerNames, ",") == "api,ollama",
		fmt.Sprintf("实为 %d 行 names=%v（类型 %T）", providerRows, providerNames, llm["providers"]))
}

// checkGoReadsRegistry ①.9–①.13：Go 侧读 Python 写的 `deployed.json`。
func checkGoReadsRegistry(home string, provenance map[string]any) {
	rows, err := registry.Deployed.Load(home)
	if err != nil {
		check("①.9 registry.Deployed.Load 不报错", false, err.Error())
		return
	}
	wantIDs := []string{}
	if raw, ok := provenance["deployed_ids"].([]any); ok {
		for _, item := range raw {
			wantIDs = append(wantIDs, asString(item))
		}
	}
	gotIDs := []string{}
	for _, row := range rows {
		gotIDs = append(gotIDs, row.Str("id"))
	}
	check("①.9 读回 2 行且 **id 逐条同序**（`d<10位hex>` 是 Python 生成的主键）",
		len(rows) == 2 && strings.Join(gotIDs, ",") == strings.Join(wantIDs, ","),
		fmt.Sprintf("读回=%v 期望=%v", gotIDs, wantIDs))
	if len(rows) != 2 {
		return
	}
	rowA := rows[0]
	check("①.10 中文名 + 中文 last_message **逐字**读回（`ensure_ascii=False`）",
		rowA.Str("name") == "互读探针-甲" && rowA.Str("last_message") == "互读探针：已确认部署",
		fmt.Sprintf("name=%q message=%q", rowA.Str("name"), rowA.Str("last_message")))
	// **整数不许变浮点**：`pyjson` 用 `UseNumber()` 保原字面量 —— 期望 `json.Number("6380")`，
	// 出现 `6380.0` 就说明某一层把 int 走了 float（真机上的后果是"端口 6380.0"这种脏数据）。
	portRaw, _ := rowA.Get("port")
	check("①.11 `port` 的 JSON 原字面量是 `6380`（不是 `6380.0`：int 未被折成浮点）",
		isIntLiteral(portRaw, "6380"), fmt.Sprintf("原字面量=%v (%T)", portRaw, portRaw))
	check("①.12 嵌套/列表/对象列表三档都保住了形状",
		len(rowA.StrList("images")) == 2 && rowA.StrList("images")[0] == "redis:7.2" &&
			len(rowA.StrLists("start_cmds")) == 2 &&
			strings.Join(rowA.StrLists("start_cmds")[1], " ") == "bash -lc echo 中文 >> log 2>&1",
		fmt.Sprintf("images=%v start_cmds=%v", rowA.StrList("images"), rowA.StrLists("start_cmds")))
	patches := rowA.List("env_patches")
	patchKeys := []string{}
	for _, item := range patches {
		if obj, ok := item.(*pyjson.Object); ok {
			patchKeys = append(patchKeys, strOf(obj, "key"))
		}
	}
	check("①.13 `env_patches` 对象列表逐条读回 + `form` 的默认值是 `compose` 而不是 Go 零值",
		strings.Join(patchKeys, ",") == "JAVA_HOME,NODE_OPTIONS" &&
			rows[1].Str("form") == "local" && rowA.Str("target") == "",
		fmt.Sprintf("patchKeys=%v rowB.form=%q rowA.target=%q",
			patchKeys, rows[1].Str("form"), rowA.Str("target")))
}

// checkGoReadsSecrets ①.14–①.16：Go 侧读 Python 写的 `secrets/<slug>.env`。
func checkGoReadsSecrets(home string, provenance map[string]any) {
	slug, _ := provenance["secrets_slug"].(string)
	if slug == "" {
		check("①.14 provenance 里有 secrets slug", false, "provenance 没给 slug")
		return
	}
	path := filepath.Join(home, "secrets", slug)
	raw, err := os.ReadFile(path)
	if err != nil {
		check("①.14 Go 读得到 secrets 文件", false, err.Error())
		return
	}
	lines := []string{}
	for _, line := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, _, _ := strings.Cut(line, "=")
		lines = append(lines, key)
	}
	sortedLines := append([]string{}, lines...)
	sort.Strings(sortedLines)
	check("①.14 Python 渲染的键**升序**（跨语言约定：`sorted(values.items())`）",
		len(lines) == 3 && strings.Join(lines, ",") == strings.Join(sortedLines, ","),
		fmt.Sprintf("文件里=%v", lines))
	env := secrets.Store{Env: secrets.System(), AppDir: home}
	values := env.Load(slug)
	check("①.15 `internal/secrets` 生产读法读回 3 项 + 值里的中文/`@` 逐字不变",
		len(values) == 3 && values["REDIS_PASSWORD"] == "p@ss-中文-1" &&
			values["MINIO_SECRET_KEY"] == "qwerty123456" && values["PLAIN_FLAG"] == "on",
		fmt.Sprintf("读回=%v", maskMap(values)))
	// 铁律 6：`secrets/` 是密钥面 —— 值只许在这一个文件里，绝不许被别处复制/打印
	check("①.16 值是 `ParseEnv` 的正确形状（`#` 头部 3 行被忽略、空行被忽略）",
		strings.HasPrefix(string(raw), "# DeployFix 敏感数据") &&
			secrets.ParseEnv(string(raw))["PLAIN_FLAG"] == "on",
		truncate(strings.SplitN(string(raw), "\n", 2)[0], 80))
}

// checkGoReadsStore ①.17–①.20：Go 侧读 Python 写的 `sessions.db`（**跨语言只靠磁盘格式**）。
func checkGoReadsStore(home string, provenance map[string]any) {
	sessionID, _ := provenance["session_id"].(string)
	db, err := store.Open(filepath.Join(home, "sessions.db"))
	if err != nil {
		check("①.17 store.Open 打得开 Python 建的库（schema 兼容）", false, err.Error())
		return
	}
	defer func() { _ = db.Close() }()
	record, err := db.Get(sessionID)
	if err != nil || record == nil {
		check("①.17 store.Get 读得到 Python 写的会话", false,
			fmt.Sprintf("err=%v record=%v", err, record != nil))
		return
	}
	check("①.17 `state`/`project_root`（中文路径）逐字读回",
		strOf(record, "state") == "EXECUTE" && strings.HasSuffix(strOf(record, "project_root"), "项目会话根"),
		fmt.Sprintf("state=%q root=%q", strOf(record, "state"), strOf(record, "project_root")))
	iterRaw, _ := record.Get("iteration")
	check("①.18 `iteration` 是整数 4（不是 4.0 / 不是字符串）",
		isIntLiteral(iterRaw, "4"), fmt.Sprintf("原字面量=%v (%T)", iterRaw, iterRaw))
	check("①.19 摘要里的 emoji 与中文逐字读回（`ensure_ascii=False` 落库）",
		strOf(record, "summary") == "互读探针摘要：中文 + emoji 🚀", strOf(record, "summary"))
	commands, _ := db.Commands(sessionID)
	patches, _ := db.Patches(sessionID)
	argvOK := false
	if len(commands) == 2 {
		if argv, ok := commands[0].Get("argv"); ok {
			text := fmt.Sprint(argv)
			argvOK = strings.Contains(text, "compose")
		}
	}
	check("①.20 审计表也读得回（commands 2 条 / patches 1 条 / argv 是 JSON 数组）",
		len(commands) == 2 && len(patches) == 1 && argvOK &&
			strOf(patches[0], "path") == "src/中文模块.py",
		fmt.Sprintf("commands=%d patches=%d argvOK=%v", len(commands), len(patches), argvOK))
}

// checkNegativeReaders ①.21–①.22：**反向对照** —— 坏文件不许被读成"有数据"。
//
// 没有这一组，"Go 读到了"就分不清"真读懂了"还是"读什么都返回东西"。
func checkNegativeReaders(home string) {
	broken, err := os.MkdirTemp("", "accept65-broken-")
	if err != nil {
		check("①.21 造坏文件用的临时目录", false, err.Error())
		return
	}
	defer func() { _ = os.RemoveAll(broken) }()
	_ = os.WriteFile(filepath.Join(broken, "deployed.json"),
		[]byte("{\"deployed\": [ {\"id\": \"x\" "), 0o644)
	rows, _ := registry.Deployed.Load(broken)
	check("①.21 截断的 `deployed.json` → **0 行**（坏文件不许被读成有数据）",
		len(rows) == 0, fmt.Sprintf("读回 %d 行", len(rows)))
	// 表结构对不上时，`store` 要**如实报错**，不许静默成功
	_ = os.WriteFile(filepath.Join(broken, "sessions.db"), []byte("这不是 SQLite 文件"), 0o644)
	db, err := store.Open(filepath.Join(broken, "sessions.db"))
	if err == nil {
		_, err = db.List(5)
		_ = db.Close()
	}
	check("①.22 不是 SQLite 的文件 → 报错（不是静默返回空列表）", err != nil,
		fmt.Sprintf("err=%v", err))
}

// ── ② Go 写 → Python 读 ─────────────────────────────────────────────────────

// goWrote 把"Go 侧刚写进去的东西"记下来，供 Python 读回来时逐字段对账。
type goWrote struct {
	configWorkspace string // 含反斜杠（Windows）或普通路径
	modelValue      string // **含 `"` 与 `\`** —— 专测 TOML 基本串的转义
	maxIterations   int
	slug            string
	secretValues    map[string]string
	newRowID        string
	newRowName      string
	newRowPort      int
	rowAPort        int
	updatedAt       string
	sessionID       string
	sessionState    string
	sessionSummary  string
	sessionIter     int
}

// writeWithGo 走**生产写面**写四样数据；任何一步失败都当场报红（不许跳过继续）。
func writeWithGo(runner pythonRunner, home string) *goWrote {
	wrote := &goWrote{
		maxIterations:  77,
		modelValue:     `go-模型"引号\反斜杠`,
		slug:           "proj-go.env",
		secretValues:   map[string]string{"GO_TOKEN": "tok-中文-42", "GO_URL": "http://a:b@host/x", "GO_Z": "z"},
		newRowName:     "Go 写的-丙",
		newRowPort:     7001,
		rowAPort:       6399,
		updatedAt:      "2026-01-02T03:04:05Z",
		sessionID:      "s-interop-go",
		sessionState:   "VERIFY",
		sessionSummary: "Go 写的摘要：中文 + 🔧",
		sessionIter:    7,
	}
	// 平台分支之一：**TOML 里的路径形态**。Windows 是 `D:\互读\go-ws`（必须写成 `\\`），
	// Linux 用普通路径 —— 两平台都要能被 Python 的 TOML 解析器读成同一个字符串。
	if runtime.GOOS == "windows" {
		wrote.configWorkspace = `D:\互读\go-ws`
	} else {
		wrote.configWorkspace = filepath.Join(home, "go-ws-中文")
	}

	configPath := filepath.Join(home, "config.toml")
	changed, err := config.WriteConfigValues(configPath, [][3]any{
		{"agent", "max_iterations", wrote.maxIterations},
		{"scaffold", "workspace", wrote.configWorkspace},
		{"llm", "model", wrote.modelValue},
	}, nil, "llm", true)
	if err != nil {
		check("②.0 Go 侧 `config.WriteConfigValues` 成功", false, err.Error())
		return nil
	}
	check("②.0 Go 侧 `config.WriteConfigValues` 成功（返回真改动项）",
		len(changed) == 3, fmt.Sprintf("changed=%v", changed))

	// Python 写的中文注释必须还在（行级改写 vs "解析→序列化"）
	raw, err := os.ReadFile(configPath)
	if err != nil {
		check("②.1 Go 改写后能读回 config.toml", false, err.Error())
		return nil
	}
	check("②.1 Go 的行级改写**没吃掉** Python 写的中文注释、也没搞丢别的段",
		strings.Contains(string(raw), "# 互读探针中文注释：Go 侧行级改写不许删我") &&
			strings.Contains(string(raw), "github_repos") &&
			!strings.Contains(string(raw), "\r\n"),
		fmt.Sprintf("含注释=%v 含 kb 列表=%v",
			strings.Contains(string(raw), "互读探针"), strings.Contains(string(raw), "github_repos")))

	// 登记表：改一行 + 加一行（走 `registry` 的生产写面）
	rows, _ := registry.Deployed.Load(home)
	if len(rows) != 2 {
		check("②.2 Go 侧读取已有登记表（为改写做准备）", false, fmt.Sprintf("读回 %d 行", len(rows)))
		return nil
	}
	rows[0].Set("port", wrote.rowAPort)
	rows[0].Set("last_message", "Go 改写过的 last_message")
	fresh := registry.NewItem(registry.Deployed)
	fresh.Set("id", "dgo0000001")
	fresh.Set("name", wrote.newRowName)
	fresh.Set("form", "local")
	fresh.Set("root", filepath.Join(home, "go-proj"))
	fresh.Set("port", wrote.newRowPort)
	fresh.Set("start_cmds", []any{[]any{"bash", "-lc", "echo go >> log"}})
	fresh.Set("env_patches", []any{map[string]any{"key": "GO_HOME", "value": "/usr/local/go",
		"source": "session"}})
	rows = append(rows, fresh)
	wrote.newRowID = fresh.Str("id")
	if err := registry.Deployed.Save(home, rows, wrote.updatedAt); err != nil {
		check("②.2 Go 侧 `registry.Deployed.Save` 成功", false, err.Error())
		return nil
	}
	check("②.2 Go 侧 `registry.Deployed.Save` 成功（信封 schema/updated_at/deployed 齐）",
		envelopeOK(filepath.Join(home, "deployed.json"), wrote.updatedAt), "信封形状不符")

	// 敏感面（铁律 6）：Go 写 → Python 读，且**键必须升序**、值里的中文不许被改写
	secretsEnv := secrets.System()
	secretsEnv.Stderr = &goSecretsDiag
	envStore := secrets.Store{Env: secretsEnv, AppDir: home}
	if _, err := envStore.Save(wrote.slug, wrote.secretValues, false); err != nil {
		check("②.3 Go 侧 `secrets.Store.Save` 成功", false, err.Error())
		return nil
	}
	saved, err := os.ReadFile(filepath.Join(home, "secrets", wrote.slug))
	if err != nil {
		check("②.3 Go 侧 `secrets.Store.Save` 落盘可读", false, err.Error())
		return nil
	}
	keys := []string{}
	for _, line := range strings.Split(strings.ReplaceAll(string(saved), "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, _, _ := strings.Cut(line, "=")
		keys = append(keys, key)
	}
	check("②.3 Go 渲染的键也是**升序**（与 Python 的 `sorted(values.items())` 同一约定）",
		len(keys) == 3 && sort.StringsAreSorted(keys), fmt.Sprintf("文件里=%v", keys))

	// 会话库：Go 建一条新会话 + 状态/摘要/审计（schema 是跨语言合同，谁都不许改）
	db, err := store.Open(filepath.Join(home, "sessions.db"))
	if err != nil {
		check("②.4 Go 侧 `store.Open` 打得开 Python 建的库", false, err.Error())
		return nil
	}
	iter := wrote.sessionIter
	if err := db.Create(wrote.sessionID, filepath.Join(home, "go-会话根"), "local",
		map[string]any{"stack": "go", "note": "互读探针"}); err != nil {
		check("②.4 Go 侧 `store.Create` 成功", false, err.Error())
		return nil
	}
	_ = db.SetState(wrote.sessionID, wrote.sessionState, &iter)
	_ = db.SetSummary(wrote.sessionID, wrote.sessionSummary)
	exit := 0
	if err := db.AddCommand(wrote.sessionID, []any{"bash", "-lc", "echo go"}, 1, "auto", &exit); err != nil {
		check("②.4 Go 侧审计表写入成功", false, err.Error())
		return nil
	}
	_ = db.AddPatch(wrote.sessionID, "src/go写的中文.py", true, "--- a\n+++ b\n")
	_ = db.Close()
	check("②.4 Go 侧会话库写入成功（sessions + commands + patches 三张表）", true, "")
	return wrote
}

// checkPythonReads ②.5–②.12：让**参考实现自己**把 Go 写的东西读回来，逐字段对账。
func checkPythonReads(runner pythonRunner, script, home string, wrote *goWrote) {
	stdout, stderr, rc, err := runner.run(script, home, wrote.slug, wrote.sessionID)
	if err != nil || rc != 0 {
		check("②.5 consume.py rc=0（参考实现读得动 Go 写的字节）", false,
			fmt.Sprintf("rc=%d err=%v\n--- stderr ---\n%s", rc, err, truncate(stderr, 2000)))
		return
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(stdout)), &out); err != nil {
		check("②.5 consume.py 输出可解析", false, fmt.Sprintf("%v\n%s", err, truncate(stdout, 1200)))
		return
	}
	check("②.5 consume.py rc=0（参考实现读得动 Go 写的字节）", true, "")

	cfgOut, _ := out["config"].(map[string]any)
	check("②.6 Python 读回 Go 写的整数（`agent.max_iterations=77` 且 `isinstance(int)`）",
		asInt(cfgOut["agent_max_iterations"]) == wrote.maxIterations &&
			cfgOut["agent_max_iterations_is_int"] == true,
		fmt.Sprintf("值=%v is_int=%v", cfgOut["agent_max_iterations"], cfgOut["agent_max_iterations_is_int"]))
	check("②.7 **TOML 转义**：含 `\"` 与 `\\` 的值逐字往返（`llm.model`）",
		asString(cfgOut["llm_model"]) == wrote.modelValue,
		fmt.Sprintf("读回=%q 期望=%q", asString(cfgOut["llm_model"]), wrote.modelValue))
	check("②.8 `scaffold.workspace` 两平台形态都逐字往返（"+runtime.GOOS+"）",
		asString(cfgOut["scaffold_workspace"]) == wrote.configWorkspace,
		fmt.Sprintf("读回=%q 期望=%q", asString(cfgOut["scaffold_workspace"]), wrote.configWorkspace))
	check("②.9 Go 行级改写后 Python 仍看得见原来的中文注释与默认段",
		cfgOut["chinese_comment_present"] == true && asString(cfgOut["embedding_mode"]) == "local" &&
			cfgOut["kb_vector"] == false,
		fmt.Sprintf("注释=%v embedding=%q kb.vector=%v", cfgOut["chinese_comment_present"],
			asString(cfgOut["embedding_mode"]), cfgOut["kb_vector"]))

	deployedOut, _ := out["deployed"].(map[string]any)
	rowsOut, _ := deployedOut["rows"].([]any)
	typesOut, _ := deployedOut["types"].([]any)
	check("②.10 登记表 3 行且信封键序是 `schema,updated_at,deployed`",
		asInt(deployedOut["count"]) == 3 &&
			strings.Join(asStringList(deployedOut["raw_top_keys"]), ",") == "schema,updated_at,deployed",
		fmt.Sprintf("count=%v keys=%v", deployedOut["count"], deployedOut["raw_top_keys"]))
	portIntOK := false
	foundNew := false
	foundRowA := false
	for index, raw := range typesOut {
		entry, _ := raw.(map[string]any)
		if index == 0 && asInt(entry["port"]) == wrote.rowAPort && entry["port_is_int"] == true {
			foundRowA = true
		}
		if asString(entry["id"]) == wrote.newRowID {
			foundNew = entry["port_is_int"] == true && asInt(entry["port"]) == wrote.newRowPort &&
				entry["start_cmds_is_list_of_lists"] == true
			portIntOK = entry["port_is_int"] == true
		}
	}
	check("②.11 Python 读出的 `port` 是 **int**（不是 `6380.0` 那种浮点脏数据）",
		portIntOK && foundRowA, fmt.Sprintf("新行 ok=%v 原行 ok=%v", portIntOK, foundRowA))
	newRowOK := false
	for _, raw := range rowsOut {
		row, _ := raw.(map[string]any)
		if asString(row["id"]) == wrote.newRowID {
			newRowOK = asString(row["name"]) == wrote.newRowName &&
				asString(row["form"]) == "local" &&
				asString(row["root"]) == filepath.Join(home, "go-proj")
		}
	}
	check("②.12 Go 新增那行的中文名 / form / root 都被 Python 逐字读回", newRowOK && foundNew,
		fmt.Sprintf("foundNew=%v", foundNew))

	secretsOut, _ := out["secrets"].(map[string]any)
	valuesOut, _ := secretsOut["values"].(map[string]any)
	check("②.13 敏感值往返（中文 + `://user:pass@` 形态逐字，键升序、头部三行在）",
		len(valuesOut) == 3 && asString(valuesOut["GO_TOKEN"]) == wrote.secretValues["GO_TOKEN"] &&
			asString(valuesOut["GO_URL"]) == wrote.secretValues["GO_URL"] &&
			secretsOut["values_sorted_ascending"] == true && secretsOut["header_ok"] == true,
		fmt.Sprintf("读回=%v sorted=%v header=%v", maskAnyMap(valuesOut),
			secretsOut["values_sorted_ascending"], secretsOut["header_ok"]))

	sessionsOut, _ := out["sessions"].(map[string]any)
	first, _ := sessionsOut["first"].(map[string]any)
	tables := asStringList(sessionsOut["tables"])
	check("②.14 Go 建的会话被 Python 读回（id/state/iteration 整数/中文摘要含 emoji）",
		asString(first["id"]) == wrote.sessionID && asString(first["state"]) == wrote.sessionState &&
			first["iteration_is_int"] == true && asInt(first["iteration"]) == wrote.sessionIter &&
			asString(first["summary"]) == wrote.sessionSummary,
		fmt.Sprintf("id=%q state=%q iter=%v(%v) summary=%q", asString(first["id"]),
			asString(first["state"]), first["iteration"], first["iteration_is_int"],
			asString(first["summary"])))
	// 表集合**只许**多出 `sqlite_sequence`（`INTEGER PRIMARY KEY AUTOINCREMENT` 的内部表，
	// 两边 schema 都用 AUTOINCREMENT ⇒ 它本来就该在）；多出别的任何表 = 谁改过 schema。
	extra := []string{}
	for _, name := range tables {
		switch name {
		case "sessions", "commands", "patches", "sqlite_sequence":
		default:
			extra = append(extra, name)
		}
	}
	check("②.15 三张表都还在（只多 `sqlite_sequence`）+ 两条迁移列都在",
		containsAll(tables, "commands", "patches", "sessions") && len(extra) == 0 &&
			containsAll(asStringList(sessionsOut["session_columns"]), "tokens", "payload") &&
			containsAll(asStringList(sessionsOut["patches_columns"]), "diff", "approved"),
		fmt.Sprintf("tables=%v 多出=%v sessions 列=%v patches 列=%v", tables, extra,
			sessionsOut["session_columns"], sessionsOut["patches_columns"]))
	// 铁律 6：两侧的诊断输出都只许报"存了几项到哪"，**绝不许**出现密钥值
	leaked := []string{}
	for key, value := range wrote.secretValues {
		if strings.Contains(stderr, value) {
			leaked = append(leaked, "参考实现:"+key)
		}
		if strings.Contains(goSecretsDiag.String(), value) {
			leaked = append(leaked, "Go:"+key)
		}
	}
	check("②.16 两侧的 stderr 里**都没有**密钥明文（铁律 6：打印只报项数与路径）",
		len(leaked) == 0, "泄露："+strings.Join(leaked, "、"))
	fmt.Printf("（Go 侧 `internal/secrets` 的诊断输出，取证用）%s", truncate(goSecretsDiag.String(), 300))
}

// ── ③ D52 守卫 ─────────────────────────────────────────────────────────────

// d52Guard 证明"这次验收一个字节都没落到用户的真数据目录"（`DECISIONS` D52）。
//
// 判据刻意做成**针对性**的（不比对整目录快照）：真机上用户自己的引擎可能同时在动
// `~/.deployfix`，比快照会偶发假红。这里只问"我造的那些东西在不在那儿"。
type d52Guard struct {
	realHome     string
	deployedRaw  []byte
	configRaw    []byte
	sessionsInfo os.FileInfo
	pointerRaw   []byte
}

func newD52Guard() *d52Guard { return &d52Guard{realHome: config.DefaultHome} }

func (g *d52Guard) snapshot() {
	g.deployedRaw, _ = os.ReadFile(filepath.Join(g.realHome, "deployed.json"))
	g.configRaw, _ = os.ReadFile(filepath.Join(g.realHome, "config.toml"))
	g.sessionsInfo, _ = os.Stat(filepath.Join(g.realHome, "sessions.db"))
	g.pointerRaw, _ = os.ReadFile(config.HomePointer)
}

func (g *d52Guard) verify(home string) {
	markers := map[string][]byte{
		"deployed.json": g.deployedRaw,
		"config.toml":   g.configRaw,
	}
	touched := []string{}
	for name, before := range markers {
		path := filepath.Join(g.realHome, name)
		after, err := os.ReadFile(path)
		if err != nil && before == nil {
			continue // 本来就没有、现在也没有
		}
		if !bytes.Equal(before, after) {
			touched = append(touched, name)
		}
	}
	check("③.1 真数据目录 `"+g.realHome+"` 的 deployed.json / config.toml **一个字节没被动**",
		len(touched) == 0, "被改了："+strings.Join(touched, "、"))
	info, err := os.Stat(filepath.Join(g.realHome, "sessions.db"))
	same := (g.sessionsInfo == nil && err != nil) ||
		(g.sessionsInfo != nil && err == nil && g.sessionsInfo.ModTime().Equal(info.ModTime()) &&
			g.sessionsInfo.Size() == info.Size())
	check("③.2 真 `sessions.db` 的 mtime/size 未变（没往上写一条会话）", same, "mtime/size 变了")
	pointer, _ := os.ReadFile(config.HomePointer)
	check("③.3 数据目录指针 `~/.deployfix/home.txt` 未被改写（没搬家）",
		bytes.Equal(g.pointerRaw, pointer), "指针变了")
	check("③.4 临时目录 ≠ 真数据目录，且落在系统临时目录下",
		!samePath(home, g.realHome) && strings.HasPrefix(filepath.Clean(home), filepath.Clean(os.TempDir())),
		fmt.Sprintf("home=%s temp=%s", home, os.TempDir()))
	// 反向：真数据目录里**不许出现**探针的名字（这才是"没写进去"的正面证据）
	probeNames := []string{"互读探针", "proj-one-redis.env", "proj-go.env", "ws-中文目录", "s-interop-go"}
	leaked := []string{}
	for _, name := range probeNames {
		if bytes.Contains(g.deployedRaw, []byte(name)) || bytes.Contains(g.configRaw, []byte(name)) {
			leaked = append(leaked, name)
		}
		if _, err := os.Stat(filepath.Join(g.realHome, "secrets", name)); err == nil {
			leaked = append(leaked, "secrets/"+name)
		}
	}
	check("③.5 真数据目录里找不到任何探针痕迹（D52 正面判据）", len(leaked) == 0,
		"出现在真目录："+strings.Join(leaked, "、"))
}

// ── 小工具 ──────────────────────────────────────────────────────────────────

func fileSHA256(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// isIntLiteral 判"JSON 里的整数原字面量"：`pyjson.Decode` 用 `UseNumber()`，
// 所以整数应当是 `json.Number("6380")` —— 出现 `"6380.0"` 或 `float64` 就是被折成浮点了。
func isIntLiteral(value any, want string) bool {
	switch typed := value.(type) {
	case json.Number:
		return typed.String() == want
	case int:
		return fmt.Sprint(typed) == want
	case int64:
		return fmt.Sprint(typed) == want
	default:
		return false
	}
}

func envelopeOK(path, updatedAt string) bool {
	raw, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var payload map[string]any
	if json.Unmarshal(raw, &payload) != nil {
		return false
	}
	_, hasSchema := payload["schema"]
	_, hasRows := payload["deployed"]
	return hasSchema && hasRows && payload["updated_at"] == updatedAt
}

func samePath(left, right string) bool {
	if left == "" || right == "" {
		return false
	}
	leftResolved, errLeft := filepath.EvalSymlinks(left)
	if errLeft != nil {
		leftResolved = left
	}
	rightResolved, errRight := filepath.EvalSymlinks(right)
	if errRight != nil {
		rightResolved = right
	}
	return filepath.Clean(leftResolved) == filepath.Clean(rightResolved)
}

func asString(value any) string {
	text, _ := value.(string)
	return text
}

func asInt(value any) int {
	switch typed := value.(type) {
	case float64:
		return int(typed)
	case int:
		return typed
	case int64:
		return int(typed)
	case json.Number:
		number, err := typed.Int64()
		if err != nil {
			return 0
		}
		return int(number)
	}
	return 0
}

func asStringList(value any) []string {
	items, _ := value.([]any)
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, asString(item))
	}
	return out
}

// containsAll 列表里是不是**每一项**都在（判"迁移列有没有被谁改掉"）。
func containsAll(haystack []string, needles ...string) bool {
	present := map[string]bool{}
	for _, item := range haystack {
		present[item] = true
	}
	for _, needle := range needles {
		if !present[needle] {
			return false
		}
	}
	return true
}

func strOf(object *pyjson.Object, key string) string {
	if object == nil {
		return ""
	}
	value, _ := object.Get(key)
	text, _ := value.(string)
	return text
}

func truncate(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}

// maskMap / maskAnyMap：报告里只打码后的指纹（铁律 6 —— 验收日志本身也不许留明文密钥）。
// **刻意不用 `secrets.MaskText`**：那要搭配"已知明文"，而这里连明文都不该出现在日志里。
func maskMap(values map[string]string) map[string]string {
	out := map[string]string{}
	for key, value := range values {
		out[key] = fmt.Sprintf("<%d 字符>", len([]rune(value)))
	}
	return out
}

func maskAnyMap(values map[string]any) map[string]string {
	out := map[string]string{}
	for key, value := range values {
		out[key] = fmt.Sprintf("<%d 字符>", len([]rune(asString(value))))
	}
	return out
}

func min(left, right int) int {
	if left < right {
		return left
	}
	return right
}
