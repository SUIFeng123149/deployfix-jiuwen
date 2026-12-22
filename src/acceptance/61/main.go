// acceptance/61 —— **第十二批 · S 轨的真机验收**（`report` / `replay` / `rollback` +
// `remote secret` / `remote doctor` / `remote deploy` 六条命令体）。
//
// 跑法：**必须在仓库根**（本程序按相对路径读源码与 `testdata/`）：
//
//	cd /mnt/d/.new_project/deployfix && go run ./acceptance/61
//	（两平台：Linux 侧同源跑 + Windows 原生 `run_windows_accept.ps1 61`）
//
// 数组判据（每组都**现算**，不靠人记）：
//
//	① **账本**：这六条在 `ImplementedCommands()` 里、**不在** `NotMigratedCommands()` 里；
//	   注入面三方对账（`reflect` 现算 == 清单 == 自报数）。
//	② **`report`**：真会话库（`store.Create` + `AddCommand` + `AddPatch`）→ 真读出报告正文；
//	   子进程闸门**关着** ⇒ 响亮 + 非 0；闸门**开着**（注入的 `Environ`）+ 真 `git`
//	   仓库 ⇒ `git diff --stat` 那一段**真的出现**（真起子进程、真读到 diff 统计）。
//	③ **`replay`**：真写 `transcript.jsonl` → `--fast` 回放**真的逐条重演**；
//	   会话目录里没有轨迹 ⇒ 参考实现原话 + 退出码 1。
//	④ **`rollback`**：真 `snapshots.jsonl` + 真备份文件 ⇒ 跑完**文件内容真的变回旧值**
//	  （这是"回滚真的落地"唯一的一手证据）；闸门关着 ⇒ 响亮 + 非 0。
//	⑤ **`remote secret`**：真登记表（临时 `DEPLOYFIX_HOME`）→ `status` 逐行；
//	   三个动作的**边界**（不认识的动作 → 2；交互式输入缺原语 → 3 且一个字节都不写）。
//	⑥ **`remote doctor`**：五项自检 + `--json` 的键序（`ready`/`checks`/`targets`）。
//	⑦ **`remote deploy`**：登记表错误路径（确定性）+ 对一台**不可达**目标的真 ssh 尝试
//	  （真起 ssh；两条平台都必须以 `ok=false` + 退出码 1 收场，**不许挂住**）。
//
// 一条**如实说明**：本程序**不读** `testdata/golden/**`（go-lessons 第 227 条：验收程序认
// **运行时相对路径**，别用编译期路径）；这一轨的判据全在"接线真的通"上，金标域
// （`session` 25 / `uireport` 35 / `remotedeploy` 27）的对账在各域自己的 regen --check 里。
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"time"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/cli"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/proc"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/sandbox"
	"deployfix/src/internal/secrets"
	"deployfix/src/internal/shellenv"
	"deployfix/src/internal/store"
)

var failures []string
var warnings []string
var checks int

func check(name string, ok bool, detail string) {
	checks++
	if ok {
		fmt.Printf("PASS  %s\n", name)
		return
	}
	failures = append(failures, name)
	fmt.Printf("FAIL  %s —— %s\n", name, detail)
}

func warn(name, detail string) {
	warnings = append(warnings, name)
	fmt.Printf("WARN  %s —— %s\n", name, detail)
}

// tempRoots 记下造过的临时目录，退出前统一删（**不能用 defer**：本程序收尾走 os.Exit，
// 而 os.Exit 不跑 defer —— 老账：`acceptance/32` 就因为这个在 /tmp 留了一堆家目录）。
var tempRoots []string

func cleanupTempRoots() {
	for _, path := range tempRoots {
		_ = os.RemoveAll(path)
	}
	tempRoots = nil
}

func exitWith(code int) {
	cleanupTempRoots()
	os.Exit(code)
}

func makeTempRoot(prefix string) string {
	path, err := os.MkdirTemp("", prefix)
	if err != nil {
		fmt.Println("FAIL  造临时目录失败:", err)
		exitWith(1)
	}
	tempRoots = append(tempRoots, path)
	return path
}

func main() {
	fmt.Printf("平台：%s/%s  包目录：internal/cli（第十二批 · S 轨）\n", runtime.GOOS, runtime.GOARCH)
	// **panic 那条路也要收尾**：`os.Exit` 不跑 defer，但 panic **会**跑 —— 万一装配里
	// 有 panic（例如某个 `System(...)` 缺必填项），临时目录也不许留在 /tmp。
	defer cleanupTempRoots()
	root, err := os.Getwd()
	if err != nil {
		fmt.Println("FAIL  取工作目录:", err)
		exitWith(1)
	}
	fmt.Printf("工作目录（**必须是仓库根**）：%s\n", root)
	if _, err := os.Stat(filepath.Join(root, "src", "internal", "cli", "cli.go")); err != nil {
		fmt.Println("FAIL  不在仓库根跑（找不到 internal/cli/cli.go）：", err)
		exitWith(1)
	}

	checkLedger()
	checkInjectionSurface()
	checkReport()
	checkReplay()
	checkRollback()
	checkRemoteSecret()
	checkRemoteDoctor()
	checkRemoteDeploy()
	// 第十二批 · S2 轨：会话三条（`diagnose` / `resume` / `up`）+ C 组四条
	checkSessionCommands()
	checkClientCommands()
	// 第十三批 · S3 轨：两块交互原语 + `ask` 的四段对话框
	checkAskPrimitives()
	checkAsk()

	fmt.Println()
	if len(warnings) > 0 {
		fmt.Printf("WARN 项数：%d（不计入失败，逐条带理由，见上）\n", len(warnings))
	}
	if len(failures) == 0 {
		fmt.Printf("PASS 项数：%d\n", checks)
		fmt.Println("ACCEPT_RESULT=PASS")
		cleanupTempRoots()
		return
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 项）：%s\n", len(failures), strings.Join(failures, "、"))
	exitWith(1)
}

// ── ① 账本 + 注入面 ────────────────────────────────────────────────────────

// trackSCommands 是本轮真接上的六条（**精确登记**口径：有自己命令体的命令必须精确落在
// 一张表里 —— 不许靠"父组回退"）。
var trackSCommands = []string{"report", "replay", "rollback",
	"remote secret", "remote doctor", "remote deploy"}

// trackS2Commands 是第十二批 · S2 轨真接上的七条（把 CLI 剩下的命令体接完）。
//
// ⚠ `ask` **不在**这里：它仍在未迁移表里，理由是**缺两块交互原语**
// （带 EOF 语义的读行原语 / 不回显读一行），见 `internal/cli/notmigrated.go` 那条登记。
// 那一条由 ①.9 单独钉（"未迁移表里有且只有它"）。
var trackS2Commands = []string{"diagnose", "up", "resume", "client", "update",
	"install-client", "uninstall-client"}

// trackS3Commands 是第十三批 · S3 轨接上的那一条（**CLI 的最后一块拼图**）。
//
// 它原来是未迁移表里**唯一**剩下的条目，理由是**缺两块交互原语**（带 EOF 语义的读行 /
// 不回显读一行）—— 本轨先把原语补出来（`internal/secrets/readline.go`）、再接线，
// 于是 `NotMigratedCommands()` **清零**（①.10 那条已清空分支因此第一次真的被走到）。
var trackS3Commands = []string{"ask"}

func checkLedger() {
	implemented := map[string]bool{}
	for _, path := range cli.ImplementedCommands() {
		implemented[path] = true
	}
	notMigrated := map[string]bool{}
	for _, path := range cli.NotMigratedCommands() {
		notMigrated[path] = true
	}
	missing := []string{}
	registered := []string{}
	for _, path := range trackSCommands {
		if !implemented[path] {
			missing = append(missing, path)
		}
		if notMigrated[path] {
			registered = append(registered, path)
		}
	}
	check("①.1 本轮六条都在 `ImplementedCommands()` 里", len(missing) == 0,
		"缺："+strings.Join(missing, "、"))
	check("①.2 本轮六条**一条都不在**未迁移登记里（销账了）", len(registered) == 0,
		"仍在册："+strings.Join(registered, "、"))
	// 反向：登记表里剩下的每一条都必须**精确**在册（`ResolveNotMigrated` 有逐级回退，
	// 靠回退登记 = 记账不精确）。
	imprecise := []string{}
	for _, path := range cli.NotMigratedCommands() {
		if !cli.CommandHasOwnBody(path) {
			continue
		}
		if !notMigrated[path] {
			imprecise = append(imprecise, path)
		}
	}
	check("①.3 未迁移表里的每一条都是精确登记（不靠父组回退）", len(imprecise) == 0,
		strings.Join(imprecise, "、"))
	// 账本**两半不重叠**（现存算，不靠人记）。
	both := []string{}
	for _, path := range cli.ImplementedCommands() {
		if notMigrated[path] {
			both = append(both, path)
		}
	}
	check("①.4 「已实现」与「未迁移」两半不重叠", len(both) == 0, strings.Join(both, "、"))
	// ── 第十二批 · S2 轨：七条新销账的命令 ──────────────────────────────────────
	missing2 := []string{}
	registered2 := []string{}
	for _, path := range trackS2Commands {
		if !implemented[path] {
			missing2 = append(missing2, path)
		}
		if notMigrated[path] {
			registered2 = append(registered2, path)
		}
	}
	check("①.8 第十二批 · S2 轨七条都在 `ImplementedCommands()` 里", len(missing2) == 0,
		"缺："+strings.Join(missing2, "、"))
	check("①.9 S2 轨七条**一条都不在**未迁移登记里（销账了）", len(registered2) == 0,
		"仍在册："+strings.Join(registered2, "、"))
	// ── 第十三批 · S3 轨：最后一条 `ask`（`notMigrated` 就此清零）──────────────────
	missing3 := []string{}
	registered3 := []string{}
	for _, path := range trackS3Commands {
		if !implemented[path] {
			missing3 = append(missing3, path)
		}
		if notMigrated[path] {
			registered3 = append(registered3, path)
		}
	}
	check("①.14 S3 轨 `ask` 在 `ImplementedCommands()` 里（**它自己**在，不靠父组）",
		len(missing3) == 0, "缺："+strings.Join(missing3, "、"))
	check("①.15 `ask` **不在**未迁移登记里（销账了）—— 两块交互原语补出来之后",
		len(registered3) == 0, "仍在册："+strings.Join(registered3, "、"))
	// 未迁移表**剩下的那些**：两条路都**显式**断言，不留"循环 0 次所以 PASS"的空转形状。
	left := cli.NotMigratedCommands()
	if len(left) == 0 {
		// 空表 = 显式断言"这一组已无对象"（而不是让 ①.9 与 ② 组去空转）。
		check("①.10 未迁移表已清空（**显式断言「空」**，不是空转）", true,
			"未迁移表为空：这一档已无对象")
		fmt.Println("      未迁移表：空（这一组已无对象）")
	} else {
		impreciseLeft := []string{}
		for _, path := range left {
			if cli.CommandHasOwnBody(path) && !notMigrated[path] {
				impreciseLeft = append(impreciseLeft, path)
			}
		}
		check("①.10 未迁移表里每一条都是精确登记（不靠父组回退）", len(impreciseLeft) == 0,
			strings.Join(impreciseLeft, "、"))
		fmt.Printf("      未迁移表：%s（共 %d 条）\n", strings.Join(left, "、"), len(left))
	}
	fmt.Printf("      （已实现 %d 条、未迁移 %d 条）\n",
		len(cli.ImplementedCommands()), len(cli.NotMigratedCommands()))
}

func checkInjectionSurface() {
	typ := reflect.TypeOf(cli.Deps{})
	funcFields := []string{}
	for index := 0; index < typ.NumField(); index++ {
		field := typ.Field(index)
		if field.Type.Kind() == reflect.Func {
			funcFields = append(funcFields, field.Name)
		}
	}
	points := cli.InjectionPoints()
	check("①.5 函数字段数 == 注入点清单条数 == `InjectionPointCount()`",
		len(funcFields) > 0 && len(funcFields) == len(points) &&
			len(points) == cli.InjectionPointCount(),
		fmt.Sprintf("字段 %d / 清单 %d / 自报 %d",
			len(funcFields), len(points), cli.InjectionPointCount()))
	known := map[string]bool{}
	for _, point := range points {
		known[point.Name] = true
	}
	unknown := []string{}
	for _, name := range funcFields {
		if !known[name] {
			unknown = append(unknown, name)
		}
	}
	check("①.6 清单里的名字逐字等于字段名（一个都不漏）", len(unknown) == 0,
		strings.Join(unknown, "、"))
	// 本轮新加的那 20 个必须都在清单里（防止"加了钩子忘了登记"）。
	wanted := []string{"SessionGet", "SessionCommands", "SessionPatches", "SessionDir",
		"TranscriptIsFile", "ReplayRun", "GitDiffStat", "ReportCase", "WriteUserFile",
		"RollbackRun", "RemoteSecretStatus", "RemoteKeychainPurge",
		"RemoteEnablePasswordCredential", "RemoteSetSecret", "EnvValue", "ReadStdin",
		"RemoteKeychain", "WhichCommand", "EngineBundlePath", "RemoteDeploy"}
	absent := []string{}
	for _, name := range wanted {
		if !known[name] {
			absent = append(absent, name)
		}
	}
	check("①.7 本轮 20 个新钩子全在注入点清单里", len(absent) == 0, strings.Join(absent, "、"))
	// 第十二批 · S2 轨新加的 18 个（会话三条 6 + `client` 1 + 安装/卸载 3 + 更新链 8）。
	wantedS2 := []string{"AgentSessionStart", "AgentSessionRun", "DeployOptionsNormalize",
		"DeployOptionsSuggest", "DeployOptionsPortInUse", "DeployReuse", "ClientShellRun",
		"ClientPlanInstall", "ClientInstall", "ClientUninstall", "UpdateEnabled",
		"UpdateInstallationForm", "UpdateReadInstallManifest", "UpdateCheck", "UpdateDownload",
		"UpdateApply", "UpdateApplyAppImage", "UpdateApplyDeb"}
	absentS2 := []string{}
	for _, name := range wantedS2 {
		if !known[name] {
			absentS2 = append(absentS2, name)
		}
	}
	check("①.11 S2 轨 18 个新钩子全在注入点清单里", len(absentS2) == 0,
		strings.Join(absentS2, "、"))
	// 第十三批 · S3 轨新加的 9 个（两块交互原语 + `ask` 的七缝判据面）。
	wantedS3 := []string{"ReadLineEOF", "ReadSecretHidden", "ClassifyIntent",
		"LooksLikeProject", "AskTemplates", "ScaffoldTarget", "GenerateProject",
		"GenerateWithLLM", "ExtractRequirements"}
	absentS3 := []string{}
	for _, name := range wantedS3 {
		if !known[name] {
			absentS3 = append(absentS3, name)
		}
	}
	check("①.13 S3 轨 9 个新钩子全在注入点清单里", len(absentS3) == 0,
		strings.Join(absentS3, "、"))
	// ⚠ 这一条**现算**（别再手抄一个数字）：94（P5+第十批之前 + v0.56.156 的 DemoProject + v0.56.171 的 ToolKeys）
	// + 18（S2 轨）+ `len(wantedS3)`（S3 轨）—— 上面三张名字表就是这条断言的**输入**，
	// 少登记一个钩子 ①.7/①.11/①.13 会先红，改错数这里会再红一次。
	check("①.12 注入点个数就是 94 + 18 + len(S3 的 9 个) = 121（**现算**，不手抄）",
		cli.InjectionPointCount() == 94+18+len(wantedS3),
		fmt.Sprintf("实际 %d（94 + 18 + %d）", cli.InjectionPointCount(), len(wantedS3)))
}

// ── 真机装配 ────────────────────────────────────────────────────────────────

// streamDeps 是一份"装配好的生产 deps + 它绑定的两条流"。
//
// ⚠ **流必须在 `cli.System(...)` 里给**，不能事后换 `deps.Stdout`：有几条钩子
// （`ReplayRun` 就是）在**装配期**就把 `Stdout` 捕获进闭包了 —— 事后换只会换掉
// 命令体自己写的那一半，回放那一半仍写向旧缓冲（实测：输出看着是空的）。
type streamDeps struct {
	deps   cli.Deps
	stdout *bytes.Buffer
	stderr *bytes.Buffer
}

// acceptDeps 造一份**生产装配**（`cli.System`）：数据目录/连接表/配置都落在临时目录里。
//
// `gateOpen`：只影响 `Environ` 对子进程闸门那一个变量的回答（**不改环境、不改 WSL 网络配置**，
// 见 DECISIONS D49/D51）—— 两档都要跑，才能把"闸门关着 ⇒ 响亮 + 非 0"与
// "闸门开着 ⇒ 那一段真的出来"分开钉住。
func acceptDeps(home string, gateOpen bool) streamDeps {
	configFile := filepath.Join(home, "config.toml")
	if _, err := os.Stat(configFile); err != nil {
		if err := os.WriteFile(configFile, []byte("[llm]\n"), 0o644); err != nil {
			fmt.Println("FAIL  写配置失败:", err)
			exitWith(1)
		}
	}
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	deps := cli.System(cli.SystemOptions{
		Version: "9.9.9-acc61", ProgName: "deployfix", Home: home, ConfigFile: configFile,
		Environ: func(name string) string {
			if gateOpen && name == sandbox.EnvAllowSubprocess {
				return "1"
			}
			return ""
		},
		Stdout: stdout, Stderr: stderr,
		// 连接层的登记表也落在临时目录（**不碰用户真的 `~/.deployfix`**）。
		ConnectionsEnv: map[string]string{"DEPLOYFIX_HOME": home},
	})
	return streamDeps{deps: deps, stdout: stdout, stderr: stderr}
}

// run 跑一条命令并回收（退出码, stdout, stderr）—— 读的是**装配期绑定的**那两条流。
func (s streamDeps) run(argv ...string) (int, string, string) {
	s.stdout.Reset()
	s.stderr.Reset()
	code := cli.Run(s.deps, argv)
	return code, s.stdout.String(), s.stderr.String()
}

// seedSession 在临时家目录里造一条**真**会话记录（返回会话 id 与项目根）。
func seedSession(home string, projectRoot string, deployMethod string) string {
	db, err := store.Open(filepath.Join(home, "sessions.db"))
	if err != nil {
		fmt.Println("FAIL  建会话库失败:", err)
		exitWith(1)
	}
	defer db.Close()
	const sessionID = "acc61-session"
	if err := db.Create(sessionID, projectRoot, deployMethod, map[string]any{}); err != nil {
		fmt.Println("FAIL  写会话失败:", err)
		exitWith(1)
	}
	if err := db.SetState(sessionID, "DONE", nil); err != nil {
		fmt.Println("FAIL  写状态失败:", err)
		exitWith(1)
	}
	if err := db.SetSummary(sessionID, "compose 起不来"); err != nil {
		fmt.Println("FAIL  写摘要失败:", err)
		exitWith(1)
	}
	if err := db.AddCommand(sessionID, []any{"git", "status"}, 1, "auto", nil); err != nil {
		fmt.Println("FAIL  写命令审计失败:", err)
		exitWith(1)
	}
	if err := db.AddPatch(sessionID, "docker-compose.yml", true,
		"--- a/docker-compose.yml\n+++ b/docker-compose.yml\n-ports: 8080\n+ports: 9090\n"); err != nil {
		fmt.Println("FAIL  写补丁失败:", err)
		exitWith(1)
	}
	return sessionID
}

// ── ② `report` ─────────────────────────────────────────────────────────────

func checkReport() {
	home := makeTempRoot("df-acc61-home-")
	projectRoot := makeTempRoot("df-acc61-proj-")
	sessionID := seedSession(home, projectRoot, "compose")

	// ②.1 闸门关着：报告正文照打全 + **响亮** + **非 0**。
	env := acceptDeps(home, false)
	code, out, errText := env.run("report", sessionID)
	if code == cli.ExitOK {
		check("②.1 子进程闸门关着 ⇒ 报告 `report` 非 0 退出", false,
			fmt.Sprintf("退出码 %d", code))
	} else {
		check("②.1 子进程闸门关着 ⇒ 报告 `report` 非 0 退出", true, "")
	}
	// ⚠ **形态类坑（教训 235）**：路径断言不能整行比 —— `writeConsole` 会在 80 格处折行，
	// 而 Windows 的临时路径比 Linux 长得多（实测：`恢复: <长路径>` 被折成两行）。
	// 所以"值"与"标签"分开断。
	for _, want := range []string{
		"# 妙手（DeployFix）会话报告 — " + sessionID,
		"- 项目: `", projectRoot,
		"- 部署方式: compose | 状态: DONE",
		"## 执行命令",
		"## 文件修改",
		"docker-compose.yml",
	} {
		if !strings.Contains(out, want) {
			check("②.2 报告正文里有 "+want, false, out)
			return
		}
	}
	check("②.2 报告正文（摘要/命令审计/补丁三段的真内容）", true, "")
	check("②.3 闸门关着时**响亮**打出「未执行（闸门未开：…）」",
		strings.Contains(errText, "未执行（闸门未开："+sandbox.EnvAllowSubprocess+"=1）"), errText)
	check("②.4 闸门关着时不许出现「改动摘要」那一段（与「工作区干净」同形）",
		!strings.Contains(out+errText, "## 改动摘要"), out+errText)

	// ②.5 闸门开着 + **真 git 仓库**：那一段真的出来（真起子进程、真读到 diff 统计）。
	gitRepo := makeGitRepoWithChange()
	if gitRepo == "" {
		warn("②.5 `git` 不在 PATH 上", "跳过「改动摘要」那一段的真机判据（其余判据不受影响）")
	} else {
		gitHome := makeTempRoot("df-acc61-home2-")
		gitSession := seedSession(gitHome, gitRepo, "compose")
		gitEnv := acceptDeps(gitHome, true)
		code, out, errText = gitEnv.run("report", gitSession)
		check("②.5 闸门开着 + 真 git 仓库 ⇒ `## 改动摘要（git diff --stat）` 真的出现",
			code == cli.ExitOK && strings.Contains(out, "## 改动摘要（git diff --stat）") &&
				strings.Contains(out, "1 file changed") && errText == "",
			fmt.Sprintf("退出码 %d / stderr=%q\n%s", code, errText, out))
	}
}

// makeGitRepoWithChange 造一个**真的 git 仓库**并留下一条未暂存的改动（`git diff --stat`
// 因此有内容）。`git` 不在 PATH 上 → 回空串（调用方 WARN，不让它变成失败）。
//
// 为什么用 `git add` 而不 commit：`git diff --stat` 比的是"工作区 vs 索引"，
// 有暂存过的初版就够，**不需要用户名/邮箱**（`git commit` 才需要）。
//
// ⚠ **子进程必须走 `internal/proc`**（全树守卫 `TestNoBareExecOutsideProcPackage`：
// 裸 `os/exec` 会让 `go test ./internal/proc` 红）。`shutil.which` 的对位 = `shellenv.LookPath`。
func makeGitRepoWithChange() string {
	if shellenv.LookPath("git") == "" {
		return ""
	}
	dir := makeTempRoot("df-acc61-git-")
	target := filepath.Join(dir, "docker-compose.yml")
	if err := os.WriteFile(target, []byte("ports: 8080\n"), 0o644); err != nil {
		return ""
	}
	for _, argv := range [][]string{
		{"git", "-C", dir, "init", "-q"},
		{"git", "-C", dir, "add", "docker-compose.yml"},
	} {
		result, err := proc.RunText(argv, proc.Options{Timeout: 60 * time.Second})
		if err != nil || result == nil || result.ReturnCode != 0 {
			detail := ""
			if result != nil {
				detail = result.Stdout + result.Stderr
			}
			warn("②.6 `git init`/`git add` 失败", detail+" "+fmt.Sprint(err))
			return ""
		}
	}
	if err := os.WriteFile(target, []byte("ports: 9090\n"), 0o644); err != nil {
		return ""
	}
	return dir
}

// ── ③ `replay` ─────────────────────────────────────────────────────────────

func checkReplay() {
	home := makeTempRoot("df-acc61-home-")
	sessionID := seedSession(home, makeTempRoot("df-acc61-proj-"), "compose")
	env := acceptDeps(home, false)

	// ③.1 没有轨迹 ⇒ 参考实现原话 + 退出码 1。
	code, out, _ := env.run("replay", sessionID)
	check("③.1 会话没有 `transcript.jsonl` ⇒ 原话 + 退出码 1",
		code == cli.ExitBusiness && strings.Contains(out, "会话轨迹不存在: "+sessionID),
		fmt.Sprintf("退出码 %d out=%q", code, out))

	// ③.2 真写一份轨迹 ⇒ `--fast` 逐条重演（三档 kind 各一条 + 一条坏行）。
	sessionDir := agent.SessionDirOf(home, sessionID)
	if err := os.MkdirAll(sessionDir, 0o755); err != nil {
		check("③.2 造会话目录", false, err.Error())
		return
	}
	lines := []string{
		`{"kind": "run_start", "session_id": "` + sessionID + `", "project": "/srv/app"}`,
		`{"kind": "llm", "content": "先看 compose 配置", "tool_calls": [{"name": "read_file", "args": "{\"path\": \"docker-compose.yml\"}"}]}`,
		`{"kind": "tool", "name": "read_file", "ok": true, "output_tail": "ports: 8080"}`,
		`{ 坏行，必须被跳过 }`,
	}
	if err := os.WriteFile(agent.TranscriptPath(sessionDir),
		[]byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		check("③.2 写 transcript.jsonl", false, err.Error())
		return
	}
	code, out, _ = env.run("replay", sessionID, "--fast")
	// ⚠ `✓` / `⚠` 那一族符号在**表示不了的编码**下会被降级成 ASCII（`✓`→`OK`、`⚠`→`!`，
	// `internal/ui` 的三档降级链）—— Windows 的控制台/ANSI 代码页就是这一档。
	// 所以"标"不许写死：两档都收（这条本身就是"两平台真跑"才看得见的东西）。
	marks := []string{"✓ read_file ports: 8080", "OK read_file ports: 8080"}
	foundMark := false
	for _, candidate := range marks {
		if strings.Contains(out, candidate) {
			foundMark = true
		}
	}
	if !foundMark {
		check("③.2 逐条回放（`tool` 那一行的标 + 尾部）", false, out)
		return
	}
	for _, want := range []string{
		"── 会话 " + sessionID + " · 项目 /srv/app ──",
		"LLM 先看 compose 配置",
		"→ read_file",
		"── 共 3 条记录回放完毕 ──",
	} {
		if !strings.Contains(out, want) {
			check("③.2 逐条回放（缺 "+want+"）", false, out)
			return
		}
	}
	check("③.2 真轨迹逐条回放（三档 kind + 坏行跳过 ⇒ 3 条）", code == cli.ExitOK,
		fmt.Sprintf("退出码 %d\n%s", code, out))
}

// ── ④ `rollback` ───────────────────────────────────────────────────────────

func checkRollback() {
	home := makeTempRoot("df-acc61-home-")
	projectRoot := makeTempRoot("df-acc61-proj-")
	sessionID := seedSession(home, projectRoot, "local")
	env := acceptDeps(home, false)

	// ④.1 闸门关着 ⇒ 响亮 + 非 0 + **一行过程行都不打**。
	code, out, _ := env.run("rollback", sessionID)
	check("④.1 `rollback` 闸门关着 ⇒ 响亮 + 非 0",
		code != cli.ExitOK && strings.Contains(out, "未执行（闸门未开：") &&
			!strings.Contains(out, "恢复:"),
		fmt.Sprintf("退出码 %d out=%q", code, out))

	// ④.2 真快照 + 真备份：闸门开着 ⇒ **文件内容真的变回旧值**。
	sessionDir := agent.SessionDirOf(home, sessionID)
	backupDir := filepath.Join(sessionDir, "backup")
	if err := os.MkdirAll(backupDir, 0o755); err != nil {
		check("④.2 造会话目录", false, err.Error())
		return
	}
	target := filepath.Join(projectRoot, "docker-compose.yml")
	backup := filepath.Join(backupDir, "docker-compose.yml")
	if err := os.WriteFile(backup, []byte("ports: 8080\n"), 0o644); err != nil {
		check("④.2 写备份文件", false, err.Error())
		return
	}
	if err := os.WriteFile(target, []byte("ports: 9090\n"), 0o644); err != nil {
		check("④.2 写被改过的文件", false, err.Error())
		return
	}
	entry := fmt.Sprintf(`{"kind": "patch_backup", "path": %q, "backup_path": %q, "payload": {}, "ts": "2026-01-02T03:04:05Z"}`,
		target, backup)
	if err := os.WriteFile(filepath.Join(sessionDir, "snapshots.jsonl"),
		[]byte(entry+"\n"), 0o644); err != nil {
		check("④.2 写 snapshots.jsonl", false, err.Error())
		return
	}
	openEnv := acceptDeps(home, true)
	code, out, _ = openEnv.run("rollback", sessionID)
	restored, readErr := os.ReadFile(target)
	// ⚠ 同样是**形态类**：长路径会被折到下一行 ⇒ `恢复:` 与路径分开断（教训 235）。
	check("④.2 真快照回滚：文件内容变回旧值（`恢复:` 那一行 + 内容核对）",
		code == cli.ExitOK && strings.Contains(out, "恢复:") && strings.Contains(out, target) &&
			readErr == nil && string(restored) == "ports: 8080\n",
		fmt.Sprintf("退出码 %d 内容=%q err=%v\n%s", code, string(restored), readErr, out))
	check("④.3 `local` 形态给出后台进程那一段指引（bg_pids.json 不存在 ⇒ 无残留那一条）",
		strings.Contains(out, "（无后台进程记录；本地服务如需停止请按项目入口手动处理）"), out)
	check("④.4 最后那句提醒（git 工作区人工确认 / 回滚不覆盖命令历史）",
		strings.Contains(out, "注意：git 工作区变更请用 git status/diff 人工确认；回滚不覆盖命令历史。"),
		out)
}

// ── ⑤ `remote secret` ──────────────────────────────────────────────────────

func checkRemoteSecret() {
	home := makeTempRoot("df-acc61-remote-")
	env := acceptDeps(home, false)

	// ⑤.1 登记表空：`status` 不带名字 → 没有行、退出码 0。
	code, out, _ := env.run("remote", "secret", "status")
	check("⑤.1 登记表空时 `secret status` 退出码 0（`all([])` 也是真）",
		code == cli.ExitOK && strings.TrimSpace(out) == "", fmt.Sprintf("%d %q", code, out))

	// ⑤.2 目标不存在 ⇒ 退出码 1 + 红字。
	code, out, _ = env.run("remote", "secret", "status", "nope")
	check("⑤.2 目标不存在 ⇒ 退出码 1 + 点名",
		code == cli.ExitBusiness && strings.Contains(out, "✗"), fmt.Sprintf("%d %q", code, out))

	// ⑤.3 真登记一台（走已实现的 `remote add`），再 `status` 它。
	if code, out, errText := env.run("remote", "add", "deploy@10.255.255.1:2202", "--name", "acc61"); code != cli.ExitOK {
		check("⑤.3 `remote add` 真登记一台", false, fmt.Sprintf("%d %q %q", code, out, errText))
		return
	}
	code, out, _ = env.run("remote", "secret", "status", "acc61")
	check("⑤.3 `secret status acc61` 逐行（凭据方式 / 后端 / 密码在不在库里）",
		code == cli.ExitOK && strings.Contains(out, "acc61：凭据") &&
			strings.Contains(out, "｜后端 ") && strings.Contains(out, "｜密码在库里："),
		fmt.Sprintf("%d\n%s", code, out))

	// ⑤.4 不认识的动作 ⇒ 退出码 2（用法错误）。
	code, out, _ = env.run("remote", "secret", "nope", "acc61")
	check("⑤.4 不认识的动作 ⇒ 用法错误（退出码 2）+ 那句提示",
		code == cli.ExitUsage && strings.Contains(out, "✗ 不认识的动作：nope（用 set / clear / status）"),
		fmt.Sprintf("%d %q", code, out))

	// ⑤.5 **交互式输入这一档缺原语** ⇒ 退出码 3（这一步没做）+ 点名缺什么 + 给替代。
	code, out, _ = env.run("remote", "secret", "set", "acc61")
	check("⑤.5 交互式密码输入缺原语 ⇒ 退出码 3 + 点名 + 给 `--stdin`/`--from-env`",
		code == cli.ExitNotMigrated && strings.Contains(out, cli.RemoteSecretHideInputGap) &&
			strings.Contains(out, "--stdin") && strings.Contains(out, "--from-env"),
		fmt.Sprintf("%d %q", code, out))

	// ⑤.6 `--from-env` 指到空变量 ⇒ 退出码 1 + **不写库**。
	code, out, _ = env.run("remote", "secret", "set", "acc61", "--from-env", "DEPLOYFIX_ACC61_EMPTY")
	check("⑤.6 `--from-env` 为空 ⇒ 退出码 1（不许把空密码写进凭据库）",
		code == cli.ExitBusiness && strings.Contains(out, "✗ 环境变量 DEPLOYFIX_ACC61_EMPTY 是空的"),
		fmt.Sprintf("%d %q", code, out))

	// ⑤.7 `set --stdin` + `clear`：**真跑**（后端可用 ⇒ 真写一次再真删掉；不可用 ⇒ 退出码 1）。
	//
	// ⚠ 用**专用名字**（`acc61-probe`）并**立刻 clear**：凭据库是**全局**的
	//（不像登记表那样落在临时 DEPLOYFIX_HOME 里）—— 绝不许碰用户真的目标名。
	probe := "acc61-probe"
	if code, out, _ := env.run("remote", "add", "deploy@10.255.255.2:2203", "--name", probe); code != cli.ExitOK {
		check("⑤.7 登记探针目标", false, fmt.Sprintf("%d %q", code, out))
		return
	}
	// `sys.stdin.read()` 的对位：临时把进程标准输入换成一条管道（**用完立刻还回去**）。
	originalStdin := os.Stdin
	pipeRead, pipeWrite, pipeErr := os.Pipe()
	if pipeErr == nil {
		os.Stdin = pipeRead
		_, _ = pipeWrite.WriteString("acc61-oneshot\n")
		_ = pipeWrite.Close()
	}
	code, setOut, _ := env.run("remote", "secret", "set", probe, "--stdin")
	if pipeErr == nil {
		os.Stdin = originalStdin
		_ = pipeRead.Close()
	}
	switch code {
	case cli.ExitOK:
		check("⑤.7 `set --stdin` 真写入凭据库（后端可用）",
			strings.Contains(setOut, "✓ 已存入凭据库（"), setOut)
		code, out, _ = env.run("remote", "secret", "clear", probe)
		check("⑤.8 `clear` 真把它删掉",
			code == cli.ExitOK && strings.Contains(out, "✓ 已从凭据库删除 "+probe),
			fmt.Sprintf("%d %q", code, out))
	case cli.ExitBusiness:
		// 后端不可用（Linux 无 secret-tool / 无 keyring）⇒ 如实回 1，**没有**写成功这一说。
		warn("⑤.7 `set --stdin` 那一档后端不可用",
			fmt.Sprintf("退出码 1（这是**如实**的：`%s`）", strings.TrimSpace(setOut)))
		code, out, _ = env.run("remote", "secret", "clear", probe)
		check("⑤.8 `clear` 后端的如实回答（删掉了 / 本来就没有，都是退出码 0）",
			code == cli.ExitOK && strings.Contains(out, probe),
			fmt.Sprintf("%d %q", code, out))
	default:
		check("⑤.7 `set --stdin` 的退出码只该是 0（写成功）或 1（后端不可用）", false,
			fmt.Sprintf("退出码 %d out=%q", code, setOut))
	}
}

// ── ⑥ `remote doctor` ──────────────────────────────────────────────────────

func checkRemoteDoctor() {
	home := makeTempRoot("df-acc61-doctor-")
	env := acceptDeps(home, false)
	code, out, _ := env.run("remote", "doctor")
	// ⚠ **形态类坑（教训 235 的同族，2026-10-21 实测）**：`writeConsole` 在 80 格处折行，
	// 而 `EngineBundlePath` 找到的可能是**绝对路径**
	// （`/mnt/d/.new_project/deployfix/dist/artifacts/deployfix-engine-0.56.107.zip`，75 字符）
	// ⇒ 那一行被折成 `  ✓ 引擎分发包（bootstrap` + `用）：/mnt/…`，于是按整词
	// `引擎分发包（bootstrap 用）` 找就**找不到** —— 判据红在"折行"上、与产品无关。
	// 修法：把**换行与空格**统统抹掉再找（只用于"标签在不在"这一档，报错信息仍打原文）。
	// 只抹换行不够：折行点是空格 ⇒ `bootstrap` 与 `用）` 之间会缺掉那个空格。
	squash := func(text string) string {
		return strings.NewReplacer(" ", "", "\t", "", "\r", "", "\n", "").Replace(text)
	}
	squashed := squash(out)
	for _, want := range []string{
		"远程部署就绪自检（本机侧）：",
		"  ✓ ssh 客户端：", "  ! ssh 客户端：未找到",
		"ssh 密码交付能力（SSH_ASKPASS_REQUIRE）",
		"凭据库（OS keychain）",
		"askpass 助手（密码交付）",
		"引擎分发包（bootstrap 用）",
		"还没有登记目标：`deployfix remote add user@host --name prod`",
		"真机验收清单见 docs/remote/remote-accept.md（一条命令跑完全链路）",
	} {
		// 两条 ssh 项只可能中一条（有 / 没有 ssh 客户端）。
		if strings.HasPrefix(want, "  ✓ ssh 客户端：") || strings.HasPrefix(want, "  ! ssh 客户端：") {
			if !strings.Contains(squashed, squash("ssh 客户端：")) {
				check("⑥.1 五项自检都在（缺 ssh 客户端那一项）", false, out)
				return
			}
			continue
		}
		if !strings.Contains(squashed, squash(want)) {
			check("⑥.1 五项自检都在（缺 "+want+"）", false, out)
			return
		}
	}
	// v0.56.177（SSH 审计 D14）：`ready=false` 的退出码**不再是 0** —— `ready` 的唯一用途
	// 就是「能不能真机验收」，以前算出来、打印了却恒 return 0，脚本与 CI 会把「有缺项」
	// 当成功。所以这里钉的是**一致性**：打印「有缺项」⇔ 退出码 1；打印「就绪」⇔ 退出码 0。
	// （判据不写死某一边：这台机器上 `secret-tool` 在不在决定它落在哪一档。）
	wantCode := cli.ExitOK
	if strings.Contains(out, "有缺项") {
		wantCode = cli.ExitBusiness
	}
	check("⑥.1 本机侧五项 + 没有目标时那句引导 + 清单指路（退出码与「就绪/有缺项」一致）",
		code == wantCode, fmt.Sprintf("退出码 %d（应为 %d）\n%s", code, wantCode, out))

	// ⑥.2 `--json`：三个顶层键的**顺序** + `checks` 五条 + `targets` 是表。
	code, out, _ = env.run("remote", "doctor", "--json")
	var payload map[string]any
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		check("⑥.2 `--json` 是合法 JSON", false, err.Error()+"\n"+out)
		return
	}
	raw := []string{}
	for _, key := range []string{"\"ready\"", "\"checks\"", "\"targets\""} {
		raw = append(raw, key)
	}
	orderOK := true
	last := -1
	for _, key := range raw {
		index := strings.Index(out, key)
		if index < 0 || index < last {
			orderOK = false
			break
		}
		last = index
	}
	items, _ := payload["checks"].([]any)
	check("⑥.2 `--json` 的键序（ready/checks/targets）+ `checks` 五条",
		orderOK && len(items) == 5, fmt.Sprintf("条数 %d\n%s", len(items), out))

	// ⑥.3 有目标时：那一行里带上"凭据方式 / 上次可达 / 下一步"。
	if code, out, _ := env.run("remote", "add", "deploy@10.255.255.3:2204", "--name", "acc61doc"); code != cli.ExitOK {
		check("⑥.3 登记一台目标", false, fmt.Sprintf("%d %q", code, out))
		return
	}
	code, out, _ = env.run("remote", "doctor")
	// 同 ⑥.1：退出码跟着 `ready` 走（D14）。
	wantCode = cli.ExitOK
	if strings.Contains(out, "有缺项") {
		wantCode = cli.ExitBusiness
	}
	check("⑥.3 目标那一行（凭据方式 + 上次可达 + 下一步）",
		code == wantCode && strings.Contains(out, "目标（真机验收就绪度）") &&
			strings.Contains(out, "acc61doc（deploy@10.255.255.3:2204）") &&
			strings.Contains(out, "凭据 "),
		fmt.Sprintf("%d\n%s", code, out))
}

// ── ⑦ `remote deploy` ──────────────────────────────────────────────────────

func checkRemoteDeploy() {
	home := makeTempRoot("df-acc61-deploy-")
	env := acceptDeps(home, false)

	// ⑦.1 目标不存在 ⇒ 退出码 1 + 点名（**确定性的那一条**，不起 ssh）。
	code, out, _ := env.run("remote", "deploy", "nope", "/tmp/x", "--yes")
	check("⑦.1 目标不存在 ⇒ 退出码 1 + 点名",
		code == cli.ExitBusiness && strings.Contains(out, "✗"), fmt.Sprintf("%d %q", code, out))

	if code, out, _ := env.run("remote", "add", "deploy@127.0.0.1:1", "--name", "acc61dep"); code != cli.ExitOK {
		check("⑦.2 登记一台不可达目标", false, fmt.Sprintf("%d %q", code, out))
		return
	}
	// ⑦.2 `--mission ""` 那一档（`auto_deploy=False`）也是真跑：结果 JSON 的键序是契约。
	//
	// ⚠ 参考实现的 `say`（进度句）与 `print_json` **都走 stdout**（`--json` 之前会先有
	// 一行"打开通道失败：…"）—— 所以这里按**第一个 `{`** 切出 JSON 段再解析
	//（照抄参考实现的行为，**不**"顺手修好"）。
	started := time.Now()
	code, out, _ = env.run("remote", "deploy", "acc61dep", "/tmp/x", "--yes",
		"--mission", "", "--json")
	elapsed := time.Since(started)
	var payload map[string]any
	jsonText := out
	if brace := strings.Index(out, "{"); brace >= 0 {
		jsonText = out[brace:]
	}
	jsonErr := json.Unmarshal([]byte(jsonText), &payload)
	if elapsed > 60*time.Second {
		warn("⑦.2 真 ssh 尝试耗时过长",
			fmt.Sprintf("%.1fs（localhost:1 本该立刻被拒；如实记录，不当失败）", elapsed.Seconds()))
	}
	check("⑦.2 对不可达目标的**真 ssh 尝试**：退出码 1 + `--json` 里 ok=false",
		code == cli.ExitBusiness && jsonErr == nil && payload["ok"] == false,
		fmt.Sprintf("退出码 %d 耗时 %.1fs jsonErr=%v\n%s", code, elapsed.Seconds(), jsonErr, out))
	check("⑦.3 结果 JSON 的键序（name/session_id/location/mission/state/…/ok）",
		orderedKeys(out, []string{"\"name\"", "\"session_id\"", "\"location\"", "\"mission\"",
			"\"state\"", "\"summary\"", "\"event_count\"", "\"last_seq\"", "\"approvals\"",
			"\"reconnects\"", "\"replayed_events\"", "\"replayable\"", "\"bootstrap\"",
			"\"end_reason\"", "\"error\"", "\"elapsed_s\"", "\"ok\""}), out)
	check("⑦.4 `mission=\"\"` ⇒ `auto_deploy=False`（回显里的 mission 是空串）",
		fmt.Sprint(payload["mission"]) == "", fmt.Sprintf("%v", payload["mission"]))
}

// orderedKeys 检查 out 里这些键**按给定顺序**出现（`json.dumps` 的插入序是契约）。
func orderedKeys(out string, keys []string) bool {
	last := -1
	for _, key := range keys {
		index := strings.Index(out, key)
		if index < 0 || index < last {
			return false
		}
		last = index
	}
	return true
}

// ── ⑧ 会话三条（`diagnose` / `resume` / `up`）────────────────────────────────
//
// 这一组是**生产装配真跑**（`cli.System`），判据全部落在"闸门关着 ⇒ 响亮 + 非 0"
// 与"参考实现那几行文案真的出来"上 —— **一次真会话都不跑**（写闸门
// `DEPLOYFIX_AGENT_ALLOW_WRITE` 默认关着，`agent.StartSession` 在**建目录之前**就回
// `GateClosedError`），所以本组**零出网、零子进程、零真 LLM**。
//
// ⑧.5 的 `up` 有一条**如实说明**：它可能停在三处（自检闸门阻断 / 形态冲突 / 会话写闸门），
// 取决于这台机器上 docker 的真实状态 ⇒ 判据写成"**三处都必须是响亮 + 非 0**"，
// 并把实际落在哪一处打出来（**不猜、也不放宽**）。
func checkSessionCommands() {
	home := makeTempRoot("df-acc61-session-")

	// 一个"看起来能部署"的临时项目：compose 形态（`prepare_project` 认它）。
	project := makeTempRoot("df-acc61-proj-")
	compose := "services:\n  web:\n    image: nginx:1.27\n    ports:\n      - \"8081:80\"\n"
	if err := os.WriteFile(filepath.Join(project, "docker-compose.yml"), []byte(compose), 0o644); err != nil {
		fmt.Println("FAIL  写临时 compose 失败:", err)
		exitWith(1)
	}

	// ⑧.1 `diagnose`：真接项目 → 真打画像表 → 会话写闸门关着 ⇒ 响亮 + 非 0。
	//
	// ⚠ **断言必须"标签与值分开断、标的两档都收"**（教训 235，这一条 Windows 原生首次跑就红过）：
	//   · rich 的表格标题按**表格内容宽度**折行 ⇒ 长路径（Linux `/tmp/…`、Windows
	//     `C:\Users\…\AppData\Local\Temp\…`）会被切开，整串 `Contains` 必然假红；
	//   · 所以"这张表说的是**我们这个**项目"改用**内容**判：`web:8081` 只可能来自
	//     我们刚写的那份 compose。
	env := acceptDeps(home, false)
	code, out, _ := env.run("diagnose", project)
	check("⑧.1 `diagnose`：画像表 + 会话写闸门关着 ⇒ 响亮 + 退出码 1",
		code == cli.ExitBusiness && strings.Contains(out, "项目画像 — ") &&
			strings.Contains(out, "web:8081") &&
			strings.Contains(out, "DEPLOYFIX_AGENT_ALLOW_WRITE=1") &&
			strings.Contains(out, "未执行") &&
			!strings.Contains(out, "开始诊断（Agent 循环）："),
		fmt.Sprintf("%d %q", code, out))
	check("⑧.2 `diagnose` 排障档**不打**部署预检表（mission=\"\" 不碰 bringup 那四块）",
		!strings.Contains(out, "部署预检 — "), out)

	// ⑧.3 `resume` 一个不存在的会话 ⇒ 参考实现原话 + 退出码 1（**不起会话**）。
	code, out, _ = env.run("resume", "acc61-nope")
	check("⑧.3 `resume` 会话不存在 ⇒ 「会话不存在: …」+ 退出码 1",
		code == cli.ExitBusiness && strings.Contains(out, "会话不存在: acc61-nope"),
		fmt.Sprintf("%d %q", code, out))

	// ⑧.4 `resume` 一条**真会话**（`store.Create`）⇒ 续诊那两行，然后同样停在写闸门。
	// （标签与值分开断：Windows 上那行会被折成 `项目:` + 换行 + 路径。）
	sessionID := seedSession(home, project, "compose")
	code, out, _ = env.run("resume", sessionID)
	check("⑧.4 `resume` 真会话 ⇒ 「续诊自 <id>（<state>）—— 项目: <root>」+ 非 0",
		code == cli.ExitBusiness &&
			strings.Contains(out, "续诊自 "+sessionID+"（DONE）—— 项目:") &&
			strings.Contains(out, filepath.Base(project)) &&
			strings.Contains(out, "DEPLOYFIX_AGENT_ALLOW_WRITE=1"),
		fmt.Sprintf("%d %q", code, out))

	// ⑧.5 `up`：部署要求（显式给 `--deploy-dir`，非交互那一档）+ 画像表；三处落脚都必须非 0。
	//
	// ⚠ **参考实现的顺序**是：自检闸门 → 建会话目录 →（local）依赖编排 → **预检表** → 进循环。
	// 所以"自检阻断"那一档**看不到**预检表 —— ⑧.6 按落点分两支断言（**不猜、也不放宽**）。
	deployDir := makeTempRoot("df-acc61-target-")
	code, out, _ = env.run("up", project, "--deploy-dir", deployDir, "--port", "18080")
	stoppedAtSelfcheck := strings.Contains(out, "已中止，未进入部署循环")
	stoppedAtGate := strings.Contains(out, "DEPLOYFIX_AGENT_ALLOW_WRITE=1")
	check("⑧.5 `up`：部署要求 + 画像表 + 非 0（自检闸门 / 写闸门 / 形态冲突三处之一）",
		code == cli.ExitBusiness &&
			strings.Contains(out, "部署要求：") &&
			strings.Contains(out, "项目画像 — ") &&
			strings.Contains(out, "web:8081") &&
			(stoppedAtSelfcheck || stoppedAtGate ||
				strings.Contains(out, "开始部署（Agent 循环）：目标 = 成功部署并运行")),
		fmt.Sprintf("%d selfcheck=%v gate=%v\n%s", code, stoppedAtSelfcheck, stoppedAtGate, out))
	if stoppedAtSelfcheck {
		check("⑧.6 自检阻断 ⇒ **不打**部署预检表（闸门在预检表之前，顺序是契约）",
			!strings.Contains(out, "部署预检 — "), out)
		fmt.Println("      ⑧.5 落在：自检闸门阻断（这台机器上 docker 的现状）—— **响亮 + 非 0**")
	} else {
		check("⑧.6 过了自检闸门 ⇒ 预检表 + 那句「开始部署（Agent 循环）：目标 = 成功部署并运行」",
			strings.Contains(out, "部署预检 — ") &&
				strings.Contains(out, "开始部署（Agent 循环）：目标 = 成功部署并运行"), out)
		fmt.Println("      ⑧.5 落在：会话写闸门 / 形态冲突（预检表已经打出来了）—— **响亮 + 非 0**")
	}

	// ⑧.7 **如实说明**（不是判据，是一条覆盖边界）：本组的"会话本体"那一段
	//（`web.NewLocalSession` → `RunToCompletion` → 终局面板 → `prune_sessions`）
	// **没有**在真机上跑到。理由：要跑到 Agent 循环就得把
	// `DEPLOYFIX_AGENT_ALLOW_WRITE` 打开，而 LLM 出网闸门关着时 `internal/agent`
	// 会**指数退避重试 4 次（10/20/40/80s = 150s）**才升级人工（`agent.go:320-332`）——
	// 那会让本程序从 10s 变成 160s+，不值得。
	// 那一段的判据分别在：T 轨的 `acceptance/62`（本地会话装配：装配期零副作用 / 策略 /
	// 事件出口）+ `internal/cli/run_diagnose_test.go`（命令体把 `Mission`/`DeployMode`/
	// `DeployOptions`/`ResumeOf`/`Yes` 逐项交给钩子、以及"闸门关着 ⇒ 不跑会话"）。
	warn("⑧.7 会话本体（`web.NewLocalSession` → `RunToCompletion`）未在本程序里真跑",
		"要跑到 Agent 循环就得开写闸门，而 LLM 闸门关着时 agent 会退避重试 4 次共 150s "+
			"⇒ 那是 `acceptance/62`（T 轨）与 `internal/cli` 接线单测的面；本组钉的是"+
			"命令体那一半（画像表 / 预检表 / 三处响亮落脚）")
}

// ── ⑨ C 组四条（`client` / `update` / `install-client` / `uninstall-client`）────
//
// 全部**生产装配真跑**，且**一律用临时 `--root` / 临时源目录**：
// **绝不许碰用户的真安装目录**，也**绝不许**碰 `dist/artifacts/**`（D52）。
//
// 三条会真写安装目录的命令在**写闸门关着**时各自回闸门原文 + 非 0（本组的主力判据）；
// `install-client --dry-run` 是**只读**的（`plan_install` 一个字节都不写）⇒ 它在闸门
// 全关时**必须成功**，那正是"干跑不碰盘"的一手证据。
func checkClientCommands() {
	home := makeTempRoot("df-acc61-client-")
	// 配置里给一个更新源：`update --no-check` 那一档要先过 `is_enabled`（== 配了地址）。
	configFile := filepath.Join(home, "config.toml")
	if err := os.WriteFile(configFile,
		[]byte("[llm]\n[update]\nmanifest_url = \"https://example.invalid/versions.json\"\n"),
		0o644); err != nil {
		fmt.Println("FAIL  写临时配置失败:", err)
		exitWith(1)
	}
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	deps := cli.System(cli.SystemOptions{
		Version: "9.9.9-acc61", ProgName: "deployfix", Home: home, ConfigFile: configFile,
		// **所有闸门都关着**（一个环境变量都不放行）。
		Environ:        func(string) string { return "" },
		Stdout:         stdout,
		Stderr:         stderr,
		ConnectionsEnv: map[string]string{"DEPLOYFIX_HOME": home},
	})
	run := func(argv ...string) (int, string, string) {
		stdout.Reset()
		stderr.Reset()
		code := cli.Run(deps, argv)
		return code, stdout.String(), stderr.String()
	}

	// ⑨.1 形态白名单是**用法错误**（退出码 2），一个机器原语都不碰。
	code, out, _ := run("update", "--form", "rpm")
	check("⑨.1 `update --form rpm` ⇒ 退出码 2 + 白名单（用法错误，不碰机器）",
		code == cli.ExitUsage &&
			strings.Contains(out, "✗ 不认识的形态：rpm（可选 auto/zip/deb/appimage）"),
		fmt.Sprintf("%d %q", code, out))

	// ⑨.2 配了更新源 + `--no-check` ⇒ 那句"已跳过检查" + 退出码 0（**不出网**）。
	code, out, _ = run("update", "--no-check")
	check("⑨.2 `update --no-check` ⇒ 「已跳过检查（--no-check）」+ 退出码 0",
		code == cli.ExitOK && strings.Contains(out, "已跳过检查（--no-check）"),
		fmt.Sprintf("%d %q", code, out))

	// ⑨.3 默认那条路要真出网 ⇒ 网络闸门关着：**原样**打印闸门原文 + 非 0。
	code, out, _ = run("update")
	check("⑨.3 `update`（要出网）⇒ 网络闸门原文 + 退出码 1（**不折成「已是最新」**）",
		code == cli.ExitBusiness &&
			strings.Contains(out, "更新检查未执行（闸门未开：DEPLOYFIX_RELEASE_ALLOW_NETWORK=1）") &&
			!strings.Contains(out, "已是最新"),
		fmt.Sprintf("%d %q", code, out))

	// ⑨.4 `update --from <本地包>` 要写盘 ⇒ 写闸门关着：闸门原文 + 非 0。
	code, out, _ = run("update", "--from", filepath.Join(home, "none.zip"))
	check("⑨.4 `update --from <包>` ⇒ 写盘闸门原文 + 退出码 1",
		code == cli.ExitBusiness && strings.Contains(out, "DEPLOYFIX_RELEASE_ALLOW_WRITE=1"),
		fmt.Sprintf("%d %q", code, out))

	// ⑨.5 `install-client --dry-run`：**只读**（`plan_install` 不写盘）⇒ 闸门全关也必须成功。
	source := makeTempRoot("df-acc61-src-")
	if err := os.WriteFile(filepath.Join(source, "DeployFix"), []byte("#!/bin/sh\nexit 0\n"),
		0o755); err != nil {
		fmt.Println("FAIL  写临时产物失败:", err)
		exitWith(1)
	}
	installRoot := filepath.Join(makeTempRoot("df-acc61-inst-"), "client")
	code, out, _ = run("install-client", source, "--root", installRoot, "--dry-run")
	// ⚠ **路径形态两档都收**（教训 235）：`internal/install` 打印的是 **posix** 形状
	//（`C:/Users/…`），而 `filepath.Join` 在 Windows 上给的是反斜杠 ⇒ 比之前先归一。
	check("⑨.5 `install-client --dry-run` ⇒ 安装计划逐行 + 退出码 0（**一个字节都不写**）",
		code == cli.ExitOK && strings.Contains(out, "安装计划（未做任何改动）：") &&
			strings.Contains(posixOf(out), "  · 安装到："+posixOf(installRoot)) &&
			!pathExists(installRoot),
		fmt.Sprintf("%d %q 目录存在=%v", code, out, pathExists(installRoot)))

	// ⑨.6 真装（写闸门关着）⇒ 「✗ 安装失败：写盘未执行（闸门未开：…）」+ 非 0。
	code, out, _ = run("install-client", source, "--root", installRoot)
	check("⑨.6 `install-client`（真装）⇒ 写盘闸门原文 + 退出码 1",
		code == cli.ExitBusiness &&
			strings.Contains(out, "✗ 安装失败：") &&
			strings.Contains(out, "DEPLOYFIX_INSTALL_ALLOW_WRITE=1"),
		fmt.Sprintf("%d %q", code, out))

	// ⑨.7 `uninstall-client`：目标不存在/没清单 ⇒ 「未安装（检查位置：…）」+ 非 0
	//（或写闸门关着时的闸门原文 —— 两条都是**响亮 + 非 0**）。
	code, out, _ = run("uninstall-client", "--root", installRoot)
	notInstalled := strings.Contains(out, "未安装（检查位置：")
	gated := strings.Contains(out, "DEPLOYFIX_INSTALL_ALLOW_WRITE=1")
	check("⑨.7 `uninstall-client` ⇒ 非 0（「未安装」那一档或写闸门原文）",
		code == cli.ExitBusiness && (notInstalled || gated),
		fmt.Sprintf("%d notInstalled=%v gated=%v %q", code, notInstalled, gated, out))

	// ⑨.8 `client --url-only`：要起引擎（子进程闸门关着）⇒ **不许**假装界面开了。
	code, out, _ = run("client", "--url-only")
	check("⑨.8 `client --url-only`（引擎起不来）⇒ 非 0 且**不许**出现「✓ 界面地址」",
		code != cli.ExitOK && !strings.Contains(out, "✓ 界面地址"),
		fmt.Sprintf("%d %q", code, out))
}

// pathExists 只读探测（`Path.exists()`）。
func pathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// posixOf 把路径 / 输出里的反斜杠折成正斜杠（**只为跨平台比字符串**：
// `internal/install` 打印的一律是 posix 形状，而 `filepath.Join` 在 Windows 上给反斜杠）。
func posixOf(text string) string { return strings.ReplaceAll(text, `\`, "/") }

// ── ⑩ 第十三批 · S3 轨：`ask` + 两块交互原语 ────────────────────────────────────
//
// 分两半，与那一层的两块判据面对齐：
//
//	⑩.a **原语**（`internal/secrets`）：不回显的自证（真终端 / 真控制台）+ 真文件上的
//	     "空行 != EOF"分档 + 非终端上的"一个字节都不读"。**两平台都跑** ——
//	     Windows 那半的 `CONIN$` 证据只有原生跑才有（教训 235 那族）。
//	⑩.b **命令体**（`internal/cli`）：四段对话框的**注入假件**路径 + 三档收场语义。
//
// ⚠ 这一组跑之前先把进程 stdin 换成 `/dev/null`（见 `askDeps`）：验收**不喂输入**，
// 而真 TTY 会让对话框等一个永远不来的换行（那是 TIMEOUT，不是判据）。

// askScript 是"喂给 `ReadLineEOF` 的答案" + 记下每一次提示语（判"重问没重问"）。
type askScript struct {
	answers []string
	prompts []string
	secrets []string
}

// patch 把脚本装到 `Deps` 的两条读行钩子上（其余九格仍是**生产**装配）。
func (s *askScript) patch(deps *cli.Deps) {
	deps.ReadLineEOF = func(prompt string) secrets.LineResult {
		s.prompts = append(s.prompts, prompt)
		if len(s.answers) == 0 {
			// 脚本耗尽 = **输入流关了**（`LineEOF`），不是"回了空行" ——
			// 这一格就是本轨存在的理由（回空行会把对话框拖进死循环）。
			return secrets.LineResult{Kind: secrets.LineEOF}
		}
		answer := s.answers[0]
		s.answers = s.answers[1:]
		return secrets.LineResult{Text: answer, Kind: secrets.LineInput}
	}
	deps.ReadSecretHidden = func(prompt string) secrets.LineResult {
		s.prompts = append(s.prompts, prompt)
		s.secrets = append(s.secrets, prompt)
		if len(s.answers) == 0 {
			return secrets.LineResult{Kind: secrets.LineEOF}
		}
		answer := s.answers[0]
		s.answers = s.answers[1:]
		return secrets.LineResult{Text: answer, Kind: secrets.LineInput}
	}
}

// askDeps 造一份**生产装配**，但装配那一刻进程的 stdin 是 `/dev/null`。
//
// 为什么：`cli.System` 在装配期就把 `os.Stdin` 捕进 `secrets.Stream`（那是**唯一**
// 缓冲读入器），之后换 `os.Stdin` 是没用的 —— 所以必须在 `System(...)` **之前**换。
func askDeps(home string, patch func(*cli.Deps)) (streamDeps, error) {
	saved := os.Stdin
	devNull, err := os.Open(os.DevNull)
	if err != nil {
		return streamDeps{}, err
	}
	os.Stdin = devNull
	bundle := acceptDeps(home, false)
	os.Stdin = saved
	_ = devNull.Close()
	if patch != nil {
		patch(&bundle.deps)
	}
	return bundle, nil
}

// checkAskPrimitives ⑩.a：两块原语的**真机**证据（两平台都跑）。
func checkAskPrimitives() {
	// ① 不回显：真终端（POSIX 真 PTY / Windows `CONIN$`）上"关得掉 + 恢复得回来"。
	if ok, detail := secrets.EchoRoundTrip(); ok {
		check("⑩.a1 回显真的关得掉、也真的恢复得回来（"+runtime.GOOS+" 原生自证）", true, "")
		fmt.Println("       " + detail)
	} else {
		// 做不了自证 ≠ 被测代码错（例如 Windows 上进程没挂控制台）⇒ WARN，如实带原因。
		warn("⑩.a1 回显自证", "这一环境做不了（**不是**判 FAIL 的理由）："+detail)
	}

	// ② 真文件上的三档：`alice\n` / 空行 / `bob`（末行无换行）/ 真 EOF。
	dir := makeTempRoot("df-ask-")
	path := filepath.Join(dir, "answers.txt")
	if err := os.WriteFile(path, []byte("alice\n\nbob"), 0o600); err != nil {
		check("⑩.a2 造真文件（空行/EOF 分档）", false, err.Error())
		return
	}
	file, err := os.Open(path)
	if err != nil {
		check("⑩.a2 造真文件（空行/EOF 分档）", false, err.Error())
		return
	}
	defer func() { _ = file.Close() }()
	promptOut := &bytes.Buffer{}
	stream := secrets.Stream{In: file, Reader: bufio.NewReader(file), Out: promptOut,
		TTY: true, Interactive: true}
	want := []secrets.LineKind{secrets.LineInput, secrets.LineInput, secrets.LineInput,
		secrets.LineEOF, secrets.LineEOF}
	got := []secrets.LineKind{}
	for range want {
		got = append(got, secrets.ReadLineEOF(stream, "问题> ").Kind)
	}
	same := len(got) == len(want)
	for index := range want {
		if same && got[index] != want[index] {
			same = false
		}
	}
	check("⑩.a2 真文件上：空行与 EOF **分得开**（LineInput/LineEOF 逐档对）+ "+
		"提示语每问一次写一次（写向调用方那条流）",
		same && promptOut.String() == strings.Repeat("问题> ", 5),
		fmt.Sprintf("拿到 %v，期望 %v；提示落点=%q", got, want, promptOut.String()))

	// ③ 非终端上 `ReadSecretHidden` **一个字节都不读**（读了就是把密值念到屏幕上）。
	secretPath := filepath.Join(dir, "secret.txt")
	if err := os.WriteFile(secretPath, []byte("hunter2\n"), 0o600); err != nil {
		check("⑩.a3 非终端上不读密值", false, err.Error())
		return
	}
	secretFile, err := os.Open(secretPath)
	if err != nil {
		check("⑩.a3 非终端上不读密值", false, err.Error())
		return
	}
	defer func() { _ = secretFile.Close() }()
	reader := bufio.NewReader(secretFile)
	result := secrets.ReadSecretHidden(secrets.Stream{In: secretFile, Reader: reader,
		Out: io.Discard}, "密码（输入不回显）> ")
	rest, _ := io.ReadAll(reader)
	check("⑩.a3 非终端上 `ReadSecretHidden` 回 LineNoTerminal 且一个字节都不读",
		result.Kind == secrets.LineNoTerminal && strings.TrimSpace(string(rest)) == "hunter2",
		fmt.Sprintf("kind=%s 剩余=%q err=%v", result.Kind, string(rest), result.Err))
}

// checkAsk ⑩.b：`ask` 命令体的四段对话框 + 三档收场。
func checkAsk() {
	home := makeTempRoot("df-askhome-")

	// ── ②.a **注入 EOF**：立刻收场、退出码非 0、**不重问**（提示只问了一次）────────
	script := &askScript{}
	bundle, err := askDeps(home, script.patch)
	if err != nil {
		check("⑩.b1 装配 ask 的生产 deps", false, err.Error())
		return
	}
	code, out, _ := bundle.run("ask", "帮我把这个项目部署起来")
	askedOnce := len(script.prompts) == 1
	check("⑩.b1 输入流关了（EOF）⇒ 立刻收场：退出码非 0 + 文案点明"+
		"「未提供项目路径」+ **只问了一次**（不重问）",
		code != cli.ExitOK && strings.Contains(out, "未提供项目路径（可用 --project 指定）") &&
			askedOnce,
		fmt.Sprintf("code=%d 提示次数=%d out=%q", code, len(script.prompts), out))

	// ── ②.b **真 `/dev/null`**（生产原语，一个钩子都不注入）⇒ 不 hang、非 0 ────────
	realBundle, err := askDeps(home, nil)
	if err != nil {
		check("⑩.b2 装配 ask 的生产 deps（真 stdin）", false, err.Error())
		return
	}
	code, out, _ = realBundle.run("ask", "帮我把这个项目部署起来")
	check("⑩.b2 真 `< /dev/null`：生产原语认出「没有交互终端」并**立刻收场**（不 hang）",
		code != cli.ExitOK && strings.Contains(out, "没有交互终端") &&
			strings.Contains(out, "未提供项目路径（可用 --project 指定）"),
		fmt.Sprintf("code=%d out=%q", code, out))

	// ── ③.a **对话框 ①**（`_prompt_project_path`）：喂一个 git URL ⇒ 被接住 ───────
	scriptA := &askScript{answers: []string{"https://github.com/a/b"}}
	bundleA, err := askDeps(home, scriptA.patch)
	if err != nil {
		check("⑩.b3 装配 ask 的生产 deps（对话框①）", false, err.Error())
		return
	}
	code, out, _ = bundleA.run("ask", "帮我把这个项目部署起来")
	// ⚠ 提示语不在这里的 stdout 里：这一档 `ReadLineEOF` 是**注入的假件**
	//（它的职责只到"记下提示 + 给药方"），所以提示形状从 `scriptA.prompts` 断言；
	// stdout 里看的是"喂进去的 URL **真的被接下去用了**"（走到项目接入那一步）。
	check("⑩.b3 对话框①`_prompt_project_path`：提示形状（click 的 `[default]: `）+"+
		"喂进来的 git URL 被接住（走到「项目接入」才收场）",
		len(scriptA.prompts) == 1 &&
			scriptA.prompts[0] == "请提供项目路径或 git URL []: " &&
			strings.Contains(out, "项目接入失败") && code != cli.ExitOK,
		fmt.Sprintf("code=%d 提示=%q out=%q", code, scriptA.prompts, out))

	// ── ③.b **对话框 ②③**（`_ask_params` + `_confirm_scaffold`）：注入落盘假件 ────
	scriptB := &askScript{answers: []string{"", "", "y"}}
	generated := (*intake.ScaffoldResult)(nil)
	patched := func(deps *cli.Deps) {
		scriptB.patch(deps)
		deps.ScaffoldTarget = func(string, map[string]any, string) (string, bool, bool) {
			return filepath.Join(home, "ws", "redis"), false, false
		}
		deps.GenerateProject = func(tpl *intake.Template, params *intake.Params, outDir string,
			force bool, config map[string]any) (*intake.ScaffoldResult, error) {
			generated = &intake.ScaffoldResult{Root: outDir, Files: []string{"docker-compose.yml",
				".deployfix/meta.json"}}
			generated.Project = &intake.RenderedProject{
				Files:  pyjson.NewObjectFrom(pyjson.F("docker-compose.yml", "services:\n  redis:\n")),
				Images: []string{"redis:7-alpine"}, Notes: []string{"数据持久化在命名卷 redis-data"}}
			return generated, nil
		}
	}
	bundleB, err := askDeps(home, patched)
	if err != nil {
		check("⑩.b4 装配 ask 的生产 deps（对话框②③）", false, err.Error())
		return
	}
	code, out, _ = bundleB.run("ask", "装一个 redis", "--template", "redis")
	// 提示形状从**假件记下来的** `scriptB.prompts` 断言（注入的 `ReadLineEOF` 不写 stdout）；
	// stdout 里断言的是"参数回车取了默认（`宿主端口 [6379]`）+ 落盘面板 + 文件清单"。
	check("⑩.b4 对话框②③：`_ask_params`（模板参数回车用默认 6379）+ 落盘面板 + "+
		"`_confirm_scaffold`（rich 的 ` (Y/n) `）",
		generated != nil && len(scriptB.prompts) == 3 &&
			scriptB.prompts[0] == "宿主端口 [6379]: " &&
			strings.HasPrefix(scriptB.prompts[1], "生成目录 [") &&
			strings.HasPrefix(scriptB.prompts[2], "用这个工程开始部署（") &&
			strings.HasSuffix(scriptB.prompts[2], "？ (Y/n) ") &&
			strings.Contains(out, "匹配组件模板：Redis") &&
			strings.Contains(out, "已生成部署工程") &&
			strings.Contains(out, "镜像：redis:7-alpine") &&
			strings.Contains(out, "  · docker-compose.yml") &&
			strings.Contains(out, "ℹ 数据持久化在命名卷 redis-data") && code != cli.ExitOK,
		fmt.Sprintf("code=%d 提示=%q out=%q", code, scriptB.prompts, out))

	// ── ③.c **对话框 ④**（`_ask_auto_deploy`）：preflight 意图 + 真 `go.mod` ──────
	project := makeTempRoot("df-askproj-")
	if err := os.WriteFile(filepath.Join(project, "go.mod"),
		[]byte("module demo\n\ngo 1.22\n"), 0o644); err != nil {
		check("⑩.b5 造只读靶项目（go.mod）", false, err.Error())
		return
	}
	scriptC := &askScript{answers: []string{""}} // 回车 = 用默认值（是否自动部署 = 是）
	bundleC, err := askDeps(home, scriptC.patch)
	if err != nil {
		check("⑩.b5 装配 ask 的生产 deps（对话框④）", false, err.Error())
		return
	}
	code, out, _ = bundleC.run("ask", "部署这个项目需要什么环境", "--project", project)
	// 同样：`(Y/n)` 的形状从假件记下来的提示断言；stdout 里断言的是**表 + 流程**。
	check("⑩.b5 对话框④`_ask_auto_deploy`：preflight 意图 ⇒ 环境需求对比表 + "+
		"`(Y/n)` 回车取默认（是）⇒ 进部署托底",
		code != cli.ExitOK && len(scriptC.prompts) == 1 &&
			scriptC.prompts[0] == "是否自动部署（进入部署托底流程）？ (Y/n) " &&
			strings.Contains(out, "部署前环境体检") &&
			strings.Contains(out, "环境需求对比（项目需求 vs 本机）") &&
			strings.Contains(out, "需要准备：go 1.22") &&
			strings.Contains(out, "进入部署托底流程…"),
		fmt.Sprintf("code=%d 提示=%q out=%q", code, scriptC.prompts, out))

	// ── ④ `--yes`（非交互档）：一个提示都不问，直接走部署托底（不 hang）───────────
	scriptD := &askScript{}
	bundleD, err := askDeps(home, scriptD.patch)
	if err != nil {
		check("⑩.b6 装配 ask 的生产 deps（--yes）", false, err.Error())
		return
	}
	code, out, _ = bundleD.run("ask", "把 redis 部署起来", "--project", project, "--yes")
	check("⑩.b6 `--yes` 非交互档：**一次提示都不问**（读行钩子一次都没调）+ 非 0 收场",
		len(scriptD.prompts) == 0 && len(scriptD.secrets) == 0 && code != cli.ExitOK,
		fmt.Sprintf("code=%d 提示=%q out=%q", code, scriptD.prompts, out))
}
