// 命令：57 —— P4 第十一块（更新/应用链 + 客户端命令体）的**真机验收**。
//
// 金标能冻住"判据"，但**冻不住装配**（闸门在不在生产原语上、跳闸措辞对不对、真机上的
// 字节形状、真 zip 解出来的权限位）—— 那部分只能在真机上验：
//
//	bash /mnt/d/.new_project/_scratch/round_batch11/E/build_57.sh
//	powershell -NoProfile -File D:\.new_project\_scratch\round_batch11\E\accept_57.ps1
//
// 通过判据：最后一行 ACCEPT_RESULT=PASS 且退出码 0。**在仓库根跑**（认运行时相对路径）。
//
// # 这一轮验什么
//
//	① 生产装配：18 个注入点逐项非 nil（`assemblyguard.InjectionMissing` 真判据）
//	   + **四条新命名原语**（`InstallManifest` / `Move` / `Chmod` / `ExtractZip`）都挂上了闸门；
//	② 闸门：三道默认关着；`ApplyUpdate` / `ApplyAppImageUpdate` 关着时回
//	   「未执行（闸门未开：…=1）」**且哨兵恒 0**（一个字节都没落）；
//	③ 金标账目：`testdata/golden/releaseapply/expected.json` **24 条**、每条有 result + calls、
//	   掩码自查（金标里出现过 `<HOME>` 且没有这台机器的真值）；
//	④ 真机上复算判据（**这一半才是"真机"**）：
//	   · 延时替换脚本的 **sha256 与金标逐字节一致**（再和原文比一次）；
//	   · 真目录上的 `IsDeferredPackage` / `CleanupBackups`（**顺序**）/ `CleanupPending` /
//	     `PrepareDeferredApply`（写出来的 `apply.cmd` **读回逐字节相同**）；
//	   · **端到端**：真 zip（带权限位）→ 本地 `httptest` 真 HTTP 下载 → **sha256 必校** →
//	     `ApplyUpdate` 用**生产桥** `ClientInstallBridge` 真装 → `app.old-*` 让位与清理
//	     （Linux 侧跑；Windows 侧如实 SKIP 并写理由）。
//
// # 纪律
//
//	· **真写盘只发生在 `os.MkdirTemp` 出来的临时目录里**（`t.TempDir` 那套）；
//	· 需要真写 / 真起子进程 / 真连本机端口的那几段**显式打开** `release` 的三道闸门
//	  （`openEnv` 只对这三个名字回 "1"，其余一律空）—— 这是**被测面**，不是"无条件扫全"；
//	· **不碰公网**：下载那一趟连的是 `httptest` 起的 `127.0.0.1` 回环服务；
//	· Windows 侧缺 POSIX 语义的判据**如实 WARN/SKIP**（带理由），不伪装成 PASS。
package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"deployfix/src/internal/assemblyguard"
	"deployfix/src/internal/install"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/release"
)

var failures []string
var checks int
var warnings []string

func check(name string, ok bool, detail string) {
	checks++
	if ok {
		fmt.Printf("PASS  %s\n", name)
		return
	}
	failures = append(failures, name)
	fmt.Printf("FAIL  %s —— %s\n", name, detail)
}

// warn 只用于"这个平台压根没有这条判据"的情形（带理由，且**不**算通过）。
func warn(name, why string) {
	warnings = append(warnings, name+"："+why)
	fmt.Printf("WARN  %s —— %s\n", name, why)
}

// closed 是"闸门全关"的注入面（只跑"没做"那条路）。
func closed(string) string { return "" }

// openEnv 是**只**打开这一路真的需要的那几道闸门（其余一律空 —— 不无条件放开）。
//
// **跨层闸门账**（这一条是 E 轨真机跑出来的）：`apply_update` 的 zip 那条路会落到安装器
// 的原语上（`install.ExtractZip` / `install.ClientInstall`），而**安装器有自己的写闸门**
// `DEPLOYFIX_INSTALL_ALLOW_WRITE` —— 只开本层那一道时，用户看到的是
// 「更新包打不开：…写盘未执行（闸门未开：DEPLOYFIX_INSTALL_ALLOW_WRITE=1）」。
// 谁的原语谁挂闸门（§10.4 第 108 条），两层都要开才走得下去。
func openEnv(name string) string {
	switch name {
	case release.EnvAllowWrite, release.EnvAllowNetwork, release.EnvAllowSubprocess,
		install.EnvAllowWrite:
		return "1"
	}
	return ""
}

func main() {
	root, err := os.Getwd()
	if err != nil {
		fmt.Println("FAIL  取工作目录:", err)
		os.Exit(1)
	}
	goldenDir := filepath.Join(root, "src", "testdata", "golden", "releaseapply")
	fmt.Printf("平台：%s/%s  金标：%s\n", runtime.GOOS, runtime.GOARCH, goldenDir)

	expected := loadExpected(goldenDir)
	checkAssembly()
	checkGatesClosed()
	checkGoldenAccount(goldenDir, expected)
	checkScriptBytes(expected)
	checkRealFileJudgements()
	checkEndToEnd()
	checkNoLeak(goldenDir)

	fmt.Println()
	for _, item := range warnings {
		fmt.Println("WARN ", item)
	}
	if len(failures) == 0 {
		fmt.Printf("PASS 项数：%d（WARN %d 条，逐条列在上面）\n", checks, len(warnings))
		fmt.Println("ACCEPT_RESULT=PASS")
		return
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 项）\n", len(failures))
	for _, item := range failures {
		fmt.Println("  ✗", item)
	}
	os.Exit(1)
}

// ── ① 生产装配（逐项非 nil + 四条新命名原语都挂闸门）────────────────────────
func checkAssembly() {
	system := release.System(release.SystemOptions{GateEnv: closed})
	points := []struct {
		name  string
		value any
	}{
		{"FS", system.FS}, {"HTTPGet", system.HTTPGet}, {"HTTPDownload", system.HTTPDownload},
		{"Environ", system.Environ}, {"Time", system.Time}, {"GMTime", system.GMTime},
		{"Strftime", system.Strftime}, {"Sleep", system.Sleep}, {"PlatformKey", system.PlatformKey},
		{"Executable", system.Executable}, {"Argv0", system.Argv0},
		{"DefaultInstallRoot", system.DefaultInstallRoot},
		{"LookupInstallRoot", system.LookupInstallRoot}, {"Which", system.Which},
		{"ErrorType", system.ErrorType}, {"DpkgHasPackage", system.DpkgHasPackage},
		{"Run", system.Run}, {"GateEnv", system.GateEnv},
	}
	if len(points) != release.InjectionPointCount() {
		check("①.1 注入点个数与包自报一致", false,
			fmt.Sprintf("验收列了 %d、包自报 %d", len(points), release.InjectionPointCount()))
	} else {
		check("①.1 注入点个数与包自报一致（18）", true, "")
	}
	missing := []string{}
	for _, point := range points {
		// **真判据**：装箱进 `any` 之后 `== nil` 恒假（`docs/dev/go-architecture.md` §10.4 第 69 条）。
		if assemblyguard.InjectionMissing(point.value) {
			missing = append(missing, point.name)
		}
	}
	check("①.2 生产装配逐项非 nil（assemblyguard.InjectionMissing）", len(missing) == 0,
		"缺 "+strings.Join(missing, "、"))

	// 四条**新命名原语**：写面前三条必须挂在写闸门上（关着时**不许**碰机器）。
	moveErr := system.FS.Move("/tmp/ac57-none", "/tmp/ac57-none2")
	chmodErr := system.FS.Chmod("/tmp/ac57-none", 0o755)
	extractErr := system.FS.ExtractZip("/tmp/ac57-none.zip", "/tmp/ac57-none")
	named := []string{}
	if moveErr == nil || !strings.Contains(moveErr.Error(), release.EnvAllowWrite) {
		named = append(named, fmt.Sprintf("Move=%v", moveErr))
	}
	if chmodErr == nil || !strings.Contains(chmodErr.Error(), release.EnvAllowWrite) {
		named = append(named, fmt.Sprintf("Chmod=%v", chmodErr))
	}
	if extractErr == nil || !strings.Contains(extractErr.Error(), release.EnvAllowWrite) {
		named = append(named, fmt.Sprintf("ExtractZip=%v", extractErr))
	}
	check("①.3 Move/Chmod/ExtractZip 三条写面原语都挂在写闸门上", len(named) == 0,
		strings.Join(named, "、"))
	// 读面那条（`InstallManifest`）不许有副作用：关着闸门也应当**只是回 nil**。
	check("①.4 InstallManifest 是读面（关着闸门也不需要写闸门）",
		system.FS.InstallManifest("/tmp/ac57-none") == nil, "竟然读出清单来了")
}

// ── ② 三道闸门：默认关 / 措辞 / 零落痕 ─────────────────────────────────────
func checkGatesClosed() {
	release.ResetSentinels()
	system := release.System(release.SystemOptions{GateEnv: closed})

	closedAll := release.GateClosedNetwork(closed) && release.GateClosedWrite(closed) &&
		release.GateClosedSubprocess(closed)
	check("②.1 三道闸门默认关着", closedAll, "有一道默认就是开的")

	applied := release.ApplyUpdate(system, "/tmp/ac57-none.zip", release.ApplyOptions{})
	appImage := release.ApplyAppImageUpdate(system, "/tmp/ac57-a", "/tmp/ac57-b",
		release.AppImageApplyOptions{})
	want := "未执行（闸门未开：" + release.EnvAllowWrite + "=1）"
	check("②.2 apply_update / apply_appimage：关着时文案逐字是「未执行（闸门未开：…=1）」",
		applied.Error == want && appImage.Error == want,
		fmt.Sprintf("apply=%q appimage=%q", applied.Error, appImage.Error))
	check("②.3 关着时不许落进「试过了但失败」的形状",
		!strings.Contains(applied.Error, "没有安装记录") &&
			!strings.Contains(appImage.Error, "找不到当前正在用的 AppImage"),
		applied.Error+" / "+appImage.Error)
	check("②.4 关着时零落痕（出网 / 写盘 / 子进程三个哨兵恒 0）",
		release.NetworkCalls() == 0 && release.WriteCalls() == 0 && release.ExternalCalls() == 0,
		fmt.Sprintf("network=%d write=%d external=%d",
			release.NetworkCalls(), release.WriteCalls(), release.ExternalCalls()))

	// `apply_deb_update` 只读（提权命令交给用户）：关着闸门也必须能给出那条命令。
	deb := release.ApplyDebUpdate(system, "/tmp/ac57-none.deb", release.ApplyDebOptions{})
	check("②.5 apply_deb_update 不需要写闸门（它只给命令，不代跑提权）",
		strings.Contains(deb.Error, "更新包不存在") && release.WriteCalls() == 0, deb.Error)
}

// ── ③ 金标账目（**只读，不重放**；重放由 `go test` 负责）────────────────────
func loadExpected(goldenDir string) *pyjson.Object {
	raw, err := os.ReadFile(filepath.Join(goldenDir, "expected.json"))
	if err != nil {
		return nil
	}
	obj, err := pyjson.DecodeObject(raw)
	if err != nil {
		return nil
	}
	return obj
}

func checkGoldenAccount(goldenDir string, expected *pyjson.Object) {
	if expected == nil {
		check("③.1 读并解析 expected.json", false, "读不到或解析不了 "+goldenDir)
		return
	}
	bucket := asObj(valueOf(expected, "cases"))
	rows := bucket.Fields()
	check("③.1 expected.json 有 24 条用例", len(rows) == 24, strconv.Itoa(len(rows)))
	broken := []string{}
	for _, field := range rows {
		row := asObj(field.Value)
		if row == nil {
			broken = append(broken, field.Key)
			continue
		}
		if _, present := row.Get("calls"); !present {
			broken = append(broken, field.Key+"(缺 calls)")
			continue
		}
		if _, present := row.Get("result"); !present {
			broken = append(broken, field.Key+"(缺 result)")
		}
	}
	check("③.2 每条用例都有 calls 与 result", len(broken) == 0, strings.Join(broken, "、"))
}

// ── ④.1 延时替换脚本：真机上重算字节（sha256 与金标对账）────────────────────
func checkScriptBytes(expected *pyjson.Object) {
	if expected == nil {
		return
	}
	text := release.DeferredScriptText("DeployFix/DeployFix.exe")
	digest := sha256.Sum256([]byte(text))
	sum := hex.EncodeToString(digest[:])
	want := goldenScriptField(expected, "script_text_nested", "sha256")
	check("④.1 延时脚本的 sha256 与金标逐字节一致（"+sum[:16]+"…）", want != "" && sum == want,
		"参考 "+want+" / 本次 "+sum)
	check("④.2 正文是纯 ASCII 且只有 CRLF 换行",
		isASCII(text) && strings.Count(text, "\r\n") == 20 &&
			!strings.Contains(strings.ReplaceAll(text, "\r\n", ""), "\n"),
		fmt.Sprintf("ascii=%v crlf=%d", isASCII(text), strings.Count(text, "\r\n")))
	check("④.3 `_deferred_supported()` 与 GOOS 自洽（Windows 专属兜底）",
		release.DeferredSupported() == (runtime.GOOS == "windows"),
		fmt.Sprintf("GOOS=%s supported=%v", runtime.GOOS, release.DeferredSupported()))
}

func goldenScriptField(expected *pyjson.Object, caseID string, key string) string {
	row := asObj(valueOf(asObj(valueOf(expected, "cases")), caseID))
	result := asObj(valueOf(row, "result"))
	if text, ok := valueOf(result, key).(string); ok {
		return text
	}
	return ""
}

// ── ④.2 真目录上的四件事（顺序 / 逐字节 / 真删）─────────────────────────────
func checkRealFileJudgements() {
	home, err := os.MkdirTemp("", "deployfix-accept57-")
	if err != nil {
		check("④.4 造临时根", false, err.Error())
		return
	}
	defer func() { _ = os.RemoveAll(home) }()
	// 只在这三个名字上开写闸门（本程序自报：真写盘只在 os.MkdirTemp 里）。
	system := release.System(release.SystemOptions{GateEnv: openEnv})

	root := filepath.Join(home, "root")
	for _, name := range []string{"app.old-0.2.0", "app.old-0.1.0", ".update/payload"} {
		if err := os.MkdirAll(filepath.Join(root, filepath.FromSlash(name)), 0o755); err != nil {
			check("④.4 造临时目录树", false, err.Error())
			return
		}
	}

	// **跨层闸门账**（真 zip + 只开本层那一道）：解包要落盘 ⇒ 必须**响亮点名安装器那道**，
	// 而且**一个字节都不许落**（独立复核）。这条如果漏了，"两层闸门都真实存在"就只是说法。
	gateZip := filepath.Join(home, "gate.zip")
	if err := writeZip(gateZip, map[string]string{"DeployFix/DeployFix": "x"}); err != nil {
		check("④.4 造闸门样例 zip", false, err.Error())
		return
	}
	gateOut := filepath.Join(home, "gate-out")
	halfOpen := release.System(release.SystemOptions{GateEnv: func(name string) string {
		if name == release.EnvAllowWrite {
			return "1"
		}
		return ""
	}})
	halfErr := halfOpen.FS.ExtractZip(gateZip, gateOut)
	_, gateDir := os.Stat(gateOut)
	check("④.4 跨层闸门：只开本层写闸门时，zip 解包响亮点名安装器那道闸门且零落点",
		halfErr != nil && strings.Contains(halfErr.Error(), install.EnvAllowWrite) && gateDir != nil,
		fmt.Sprintf("err=%v stat=%v", halfErr, gateDir))
	if err := os.WriteFile(filepath.Join(root, ".update", "apply.cmd"), []byte("old"), 0o644); err != nil {
		check("④.4 造旧 apply.cmd", false, err.Error())
		return
	}

	// `_cleanup_backups`：**顺序是 sorted(glob)**、`keep=` 跳过那一份、真删。
	removed := release.CleanupBackups(system, root, "app.old-0.2.0")
	_, gone := os.Stat(filepath.Join(root, "app.old-0.1.0"))
	_, kept := os.Stat(filepath.Join(root, "app.old-0.2.0"))
	check("④.5 cleanup_backups：keep 的那份留着、另一份真删（独立复核 os.Stat）",
		len(removed) == 1 && removed[0] == "app.old-0.1.0" && gone != nil && kept == nil,
		fmt.Sprintf("removed=%v gone=%v kept=%v", removed, gone, kept))

	// `_is_deferred_package`：`.update` 里的包**不算**"从别处来的"。
	inside := release.IsDeferredPackage(root, filepath.Join(root, ".update", "payload", "DeployFix"))
	outside := release.IsDeferredPackage(root, filepath.Join(home, "pkg.zip"))
	check("④.6 is_deferred_package：.update 里的算内、外面的算外", inside && !outside,
		fmt.Sprintf("inside=%v outside=%v", inside, outside))

	// `_cleanup_pending`：真删 `.update`。
	cleaned := release.CleanupPending(system, root)
	_, stillThere := os.Stat(filepath.Join(root, ".update"))
	check("④.7 cleanup_pending：真删掉 .update（独立复核 os.Stat）", cleaned && stillThere != nil,
		fmt.Sprintf("cleaned=%v stat=%v", cleaned, stillThere))

	// `_prepare_deferred_apply`：真搬 + 写出来的 `apply.cmd` **读回逐字节相同**。
	//
	// **产物名按平台**（不是放宽判据，是把夹具做成"真产物长什么样"）：Windows 的客户端
	// 产物是 `DeployFix.exe`（`FindArtifactExe` 的 `.exe` 候选就是给它准备的），POSIX 上
	// 是不带后缀的 `DeployFix` —— 这样两条候选分支各被一个平台**真跑过**。
	exeName := "DeployFix"
	if runtime.GOOS == "windows" {
		exeName = "DeployFix.exe"
	}
	stageRoot := filepath.Join(home, "stage")
	stage := filepath.Join(stageRoot, "DeployFix")
	if err := os.MkdirAll(stage, 0o755); err != nil {
		check("④.8 造 staging", false, err.Error())
		return
	}
	exe := filepath.Join(stage, exeName)
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o755); err != nil {
		check("④.8 造 staging 产物", false, err.Error())
		return
	}
	// **只读探测**（不改任何状态）：生产的"找产物"这一步在**真实输入形态**下必须找得到。
	probeFound := release.FindArtifactExe(system, stageRoot)
	script := release.PrepareDeferredApply(system, root, stageRoot)
	body, readErr := os.ReadFile(script)
	payload := filepath.Join(root, ".update", "payload", "DeployFix", exeName)
	_, payloadStat := os.Stat(payload)
	check("④.8 prepare_deferred_apply：脚本读回逐字节相同 + 包真的搬进 .update/payload",
		script != "" && readErr == nil && probeFound != "" &&
			string(body) == deferredScriptFor(stageRoot, exe) && payloadStat == nil,
		fmt.Sprintf("script=%q readErr=%v payload=%v | %s",
			script, readErr, payloadStat,
			deferredDiagnostics(system, home, stageRoot, probeFound)))

	// ④.13 **等价路径形态**（这一条就是 Windows 真机抓出来的那个缺陷的回归判据）：
	// 把 `root` 与 `staging` 都换成 **posix 形态**再跑一遍同一条链。
	//
	// 为什么它必须单独钉：参考实现 `exe_rel = str(exe.relative_to(staging))` 在 Windows 上
	// **两种分隔符写法都认**（`pathlib` 的语义）；而 `FindArtifactExe` 返回的是 **posix 形态**、
	// 调用方（命令行参数 / 下载落点）给的常常是**宿主形态** —— 两个形态混在一起时，
	// 「算相对路径」那一步旧实现会回空串 ⇒ `_prepare_deferred_apply` 静默返回 None、
	// 「退出后自动替换」整条失效（用户只看到"挪不动旧安装"）。这一条在 Linux 上与 ④.8
	// 等价（`ToSlash` 是恒等），在 Windows 上是**真正的坏形态**。
	formStage := filepath.Join(home, "form-stage")
	if err := os.MkdirAll(filepath.Join(formStage, "DeployFix"), 0o755); err != nil {
		check("④.13 造 staging（等价形态）", false, err.Error())
		return
	}
	formExe := filepath.Join(formStage, "DeployFix", exeName)
	if err := os.WriteFile(formExe, []byte("#!/bin/sh\n"), 0o755); err != nil {
		check("④.13 造 staging 产物（等价形态）", false, err.Error())
		return
	}
	formScript := release.PrepareDeferredApply(system, filepath.ToSlash(root), filepath.ToSlash(formStage))
	formBody, formErr := os.ReadFile(formScript)
	_, formPayloadStat := os.Stat(filepath.Join(root, ".update", "payload", "DeployFix", exeName))
	check("④.13 prepare_deferred_apply 认**等价路径形态**（posix 形态的 root + staging）",
		formScript != "" && formErr == nil &&
			string(formBody) == deferredScriptFor(formStage, formExe) && formPayloadStat == nil,
		fmt.Sprintf("script=%q readErr=%v payload=%v exeRel=%q",
			formScript, formErr, formPayloadStat, mustRel(formStage, formExe)))
}

// mustRel 是失败信息里的"期望的相对路径"（只用于展示）。
func mustRel(root string, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return "<rel 算不出来：" + err.Error() + ">"
	}
	return rel
}

// deferredScriptFor 是 ④.8 的**期望正文**：`DeferredScriptText(<exe 相对 staging 的路径>)`，
// 其中相对路径由**标准库**独立算出来（`filepath.Rel`）—— 不是拿生产代码的输出当期望。
//
// 为什么要这样写（而不是写死 `"DeployFix/DeployFix"`）：参考实现那一行是
// `f'set "EXE=%PAYLOAD%\\{exe_rel}"'`，而 `exe_rel = str(exe.relative_to(staging))`
// —— **在 Windows 上 `str()` 给的就是反斜杠形态**（`DeployFix\DeployFix`）。
// 判据一个字没放宽：`.cmd` 正文仍然必须**逐字节**等于 `DeferredScriptText(exe_rel)`，
// 而 `exe_rel` 由 stdlib 独立算；Linux 上它仍然是 `DeployFix/DeployFix`（与写死等价）。
func deferredScriptFor(stageRoot string, exePath string) string {
	rel, err := filepath.Rel(stageRoot, exePath)
	if err != nil {
		return ""
	}
	return release.DeferredScriptText(rel)
}

// deferredDiagnostics 是 ④.8 失败时的**逐步定位**（把每一步的中间值打出来）。
//
// 为什么要它：`PrepareDeferredApply` 对每一步失败都只回 `""`（那是参考实现的口径 ——
// 它不承诺哪个环节断的），所以"script 是空串"这个结果本身分不清病因。
// **它的价值有实测**：Windows 那一次就是靠它把病因锁到"`FindArtifactExe` 找到了、
// 但 staging 还在、`.update` 没建" ⇒ 断在"算相对路径"那一步（见 `apt.go::relativeTo`
// 的注释）。判据本身不看它，只在失败信息里带上。
func deferredDiagnostics(system release.Deps, home string, stageRoot string,
	probeFound string) string {
	// 后置痕迹：这一次真实调用到底走到哪一步（只读）。
	_, stageLeft := os.Stat(stageRoot)
	_, updirLeft := os.Stat(filepath.Join(home, "root", ".update"))
	_, payloadLeft := os.Stat(filepath.Join(home, "root", ".update", "payload"))
	// 三个原语各自能不能过（另一套路径，免得踩到上面那次调用的残留）。
	replayStage := filepath.Join(home, "replay-stage")
	if err := os.MkdirAll(filepath.Join(replayStage, "DeployFix"), 0o755); err != nil {
		return "replay: mkdir 失败 " + err.Error()
	}
	if err := os.WriteFile(filepath.Join(replayStage, "DeployFix", "DeployFix"),
		[]byte("x"), 0o755); err != nil {
		return "replay: 写假产物失败 " + err.Error()
	}
	updir := filepath.Join(home, "replay-root", ".update")
	mkErr := system.FS.MkdirAll(updir)
	mvErr := system.FS.Move(replayStage, filepath.Join(updir, "payload"))
	wrErr := system.FS.WriteText(filepath.Join(updir, "apply.cmd"), "x")
	return fmt.Sprintf(
		"diag[probeFound=%q stageLeft=%v updirLeft=%v payloadLeft=%v "+
			"replay mkdir=%v move=%v write=%v]",
		probeFound, stageLeft, updirLeft, payloadLeft, mkErr, mvErr, wrErr)
}

// ── ④.3 端到端：真 zip → 本机 httptest 真 HTTP → sha256 必校 → 真装 ─────────
func checkEndToEnd() {
	if runtime.GOOS == "windows" {
		warn("④.9 端到端（真 zip → 真下载 → 真装）",
			"这段用一个 `#!/bin/sh` 的假产物当客户端（`<exe> version` 必须真跑起来）——"+
				"Windows 上没有 /bin/sh，另加 POSIX 权限位（zip 里的 0755）语义也不同；"+
				"Linux 侧同源验收里跑过（`_scratch/round_batch11/E/evidence.log`）")
		return
	}
	home, err := os.MkdirTemp("", "deployfix-accept57-e2e-")
	if err != nil {
		check("④.9 造端到端临时根", false, err.Error())
		return
	}
	defer func() { _ = os.RemoveAll(home) }()

	script := "#!/bin/sh\n" +
		"case \"$1\" in\n" +
		"  version) echo \"DeployFix 0.99.0\" ;;\n" +
		"  templates) echo '[{\"name\":\"a\"},{\"name\":\"b\"}]' ;;\n" +
		"  *) echo ok ;;\n" +
		"esac\n"
	archive := filepath.Join(home, "pkg.zip")
	if err := writeZip(archive, map[string]string{
		"DeployFix/DeployFix":          script,
		"DeployFix/_internal/note.txt": "payload",
	}); err != nil {
		check("④.9 造真 zip（带权限位）", false, err.Error())
		return
	}
	raw, err := os.ReadFile(archive)
	if err != nil {
		check("④.9 读回 zip", false, err.Error())
		return
	}
	digest := sha256.Sum256(raw)
	server := serveBytes(raw)
	defer server.Close()

	// 老安装：`install.json` 说 0.1.0，`app/` 里有一份旧产物。
	root := filepath.Join(home, "root")
	if err := os.MkdirAll(filepath.Join(root, "app", "DeployFix"), 0o755); err != nil {
		check("④.9 造旧安装", false, err.Error())
		return
	}
	manifest := `{"schema": 1, "version": "0.1.0", "root": "` + root + `"}`
	if err := os.WriteFile(filepath.Join(root, "install.json"), []byte(manifest), 0o644); err != nil {
		check("④.9 写旧清单", false, err.Error())
		return
	}
	if err := os.WriteFile(filepath.Join(root, "app", "DeployFix", "DeployFix"), []byte("old"), 0o755); err != nil {
		check("④.9 写旧产物", false, err.Error())
		return
	}

	system := release.System(release.SystemOptions{GateEnv: openEnv})
	info := &release.UpdateInfo{
		Current: "0.1.0", Available: "0.99.0", Channel: release.DefaultChannel,
		URL: server.URL + "/pkg.zip", SHA256: hex.EncodeToString(digest[:]),
	}
	downloaded, detail := release.DownloadPackage(system, info, filepath.Join(home, "dl"), 30, nil)
	check("④.9 真 HTTP 下载 + sha256 必校（本机 httptest，不出公网）", downloaded != "",
		detail)

	// 故意改坏一个字节：**必须拒绝并删掉临时文件**。
	bad := &release.UpdateInfo{URL: server.URL + "/pkg.zip", SHA256: strings.Repeat("0", 64)}
	badPath, badDetail := release.DownloadPackage(system, bad, filepath.Join(home, "dl-bad"), 30, nil)
	_, badStat := os.Stat(filepath.Join(home, "dl-bad", "pkg.zip"))
	check("④.10 sha256 不匹配：拒绝 + 只报前 16 位 + 删掉临时文件",
		badPath == "" && strings.Contains(badDetail, strings.Repeat("0", 16)+"…") && badStat != nil,
		badDetail)

	result := release.ApplyUpdate(system, downloaded, release.ApplyOptions{
		Root:          root,
		ExpectVersion: "0.99.0",
		Installer:     release.ClientInstallBridge, // **生产桥**（不是假件）
	})
	newExe, exeErr := os.Stat(filepath.Join(root, "app", "DeployFix", "DeployFix"))
	_, backupGone := os.Stat(filepath.Join(root, "app.old-0.1.0"))
	check("④.11 apply_update 端到端：真摊开（+x 由 ExtractZip 还原）→ 让位 → 真装 → 清理",
		result.Ok() && result.VersionBefore == "0.1.0" && result.VersionAfter == "0.99.0" &&
			exeErr == nil && newExe.Mode().Perm()&0o111 != 0 && backupGone != nil &&
			len(result.Cleaned) == 1 && result.Cleaned[0] == "app.old-0.1.0",
		fmt.Sprintf("ok=%v %s→%s exe=%v backup=%v cleaned=%v err=%q",
			result.Ok(), result.VersionBefore, result.VersionAfter, exeErr, backupGone,
			result.Cleaned, result.Error))
	check("④.12 应用链的步骤文案与措辞（用户看到的那三句）",
		len(result.Steps) == 3 && strings.Contains(result.Steps[0], "新包已摊开并自检") &&
			result.Steps[1] == "旧版本挪到 app.old-0.1.0" &&
			result.Steps[2] == "已更新到 0.99.0",
		fmt.Sprint(result.Steps))
}

func writeZip(path string, files map[string]string) error {
	buffer := &bytes.Buffer{}
	writer := zip.NewWriter(buffer)
	for name, body := range files {
		header := &zip.FileHeader{Name: name, Method: zip.Deflate}
		header.SetMode(0o755)
		handle, err := writer.CreateHeader(header)
		if err != nil {
			return err
		}
		if _, err := handle.Write([]byte(body)); err != nil {
			return err
		}
	}
	if err := writer.Close(); err != nil {
		return err
	}
	return os.WriteFile(path, buffer.Bytes(), 0o644)
}

func serveBytes(body []byte) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		response.Header().Set("Content-Type", "application/zip")
		_, _ = response.Write(body)
	}))
}

// ── ⑤ 掩码自查（金标里不许有这台机器的真值）─────────────────────────────────
func checkNoLeak(goldenDir string) {
	raw, err := os.ReadFile(filepath.Join(goldenDir, "expected.json"))
	if err != nil {
		check("⑤.1 读 expected.json", false, err.Error())
		return
	}
	text := string(raw)
	secrets := []string{}
	if home, homeErr := os.UserHomeDir(); homeErr == nil {
		secrets = append(secrets, home)
	}
	if user := os.Getenv("USERNAME") + os.Getenv("USER"); user != "" {
		secrets = append(secrets, user)
	}
	if host, hostErr := os.Hostname(); hostErr == nil {
		secrets = append(secrets, host)
	}
	leaked := []string{}
	for _, secret := range secrets {
		if len(secret) >= 4 && strings.Contains(text, secret) {
			leaked = append(leaked, "<敏感值 "+strconv.Itoa(len(secret))+" 字符>")
		}
	}
	check("⑤.1 已提交金标里没有这台机器的 home/用户名/主机名", len(leaked) == 0,
		strings.Join(leaked, "、"))
	check("⑤.2 掩码真的生效过（金标里出现过 <HOME>）", strings.Contains(text, "<HOME>"), "")
}

// ── 小工具（`pyjson` 的读法收在一处）────────────────────────────────────────
func valueOf(obj *pyjson.Object, key string) any {
	if obj == nil {
		return nil
	}
	value, _ := obj.Get(key)
	return value
}

func asObj(value any) *pyjson.Object {
	if obj, ok := value.(*pyjson.Object); ok {
		return obj
	}
	return nil
}

func isASCII(text string) bool {
	for _, r := range text {
		if r > 127 {
			return false
		}
	}
	return true
}
