// Command 66 —— **发行链的「产物名 → 形态 → 真装 → 布局 → 入口 → 安装器肚子」真机验收**
// （第十三批 · 第 66 号）。
//
// 这一条钉的**不是某个包里的函数**，而是**交付物本身**：用户手里拿到的那两个 zip、
// 那个 Setup.exe，以及"装完之后盘上到底长什么样"。
//
// # 为什么这六件事必须一起钉（每一条的由来都是真事故或真契约）
//
//	① **产物命名（D18）**：`internal/artifacts` 是命名的**唯一事实来源**。名字里少一段平台、
//	   多一个 `v`、扩展名换个小写，发行链（校验和清单 / 更新器按名字找包 / 渠道脚本）就会
//	   "找不到这个版本"或者更糟 —— 拿上一个版本的包当这一个装。所以名字要**算出来再比**，
//	   不是"文件在不在"。
//	② **形态（包内布局 + PE 子系统）**：包内**恰好一条** `DeployFix/DeployFix[.exe]`。
//	   多套一层目录 / 摊平成根级，安装器仍然能"找到"那个 exe（`find_payload` 有兜底），
//	   于是**不报错**、只是装到一个随机临时名底下 —— 用户点开才炸（见 ④ 的回归守卫）。
//	   ⚠ 包内那一层是 **`DeployFix/`（一层）**，不是 `app/DeployFix/`（两层）—— 这是块 D6 的
//	   真机 A/B 订正过来的：两层布局在**更新器**那条路上找不到 exe（`release.FindArtifactExe`
//	   的候选 + `filepath.Glob` 的 `**` 只当一层），会回「更新包里没有可执行文件」。
//	   PE 子系统 == 2 是"双击不弹黑框"的**机械证据**：编错链接器开关不会报错，只会弹一个
//	   控制台窗口（`acceptance/63` ④.3 同一条道理）。
//	③ **真装真产物**：命名与形态都对，也可能"装上去跑不起来"（缺文件 / 权限位丢了 /
//	   自检环境不干净）。只有真跑一次 `version` + `templates --json` 才算数。
//	④ **布局是承重的**：**装完**那条路径 `<root>/app/DeployFix/DeployFix.exe` 是**合同** ——
//	   安装器（`client_installer`）、更新器（改名换位 `app.old-*`）、ARP 卸载器、
//	   快捷方式的工作目录、用户手里的 `uninstall.cmd` **全都按它算**。这里用两个合成 zip
//	   把"标准布局 ⇒ 装到标准路径""根级布局 ⇒ 装到**非**标准路径"两侧都真装一遍：
//	   后一条就是"有人把产物摊平重打了一次包"的回归守卫。
//	⑤ **入口（本轮修的那个用户可见缺口）**：老版本只在开始菜单建快捷方式，而安装界面写的是
//	   「在**桌面**创建」—— 用户去桌面找当然没有。这里钉两半：闸门关着时**一个字节都不许落**
//	   在桌面/开始菜单；闸门开着（且目录注入到临时盘）时**真建成 2 条**并**逐条回读** `.lnk`
//	   的目标路径 —— "文件在"不等于"目标对"。
//	⑥ **安装器的肚子**：Setup.exe 单文件的价值全在"肚子里有没有那个客户端 zip"。
//	   自检报告里 `payload.embedded == warn` **就是失败** —— 那是"响亮回 2 却看不见"的
//	   （双击没反应的）那种交付物，正是这一条要拦下的东西。
//
// # 纪律（本程序只碰临时目录）
//
//   - **绝不写用户的真桌面 / 真开始菜单**：⑤ 的 `DesktopDir` 与 `APPDATA` 都注入到
//     `os.MkdirTemp` 造的一次性目录里；本程序也**从不**打开"真桌面那一次"（`acceptance/64`
//     ③.6 才有一条显式授权的单跑入口）。
//   - **绝不写 `%USERPROFILE%\.deployfix` / `~/.deployfix`**：所有装配的 `HOME` /
//     `USERPROFILE` / `DEPLOYFIX_HOME` 全被顶到临时目录 ⇒ 连"装好的 exe 被跑起来时"
//     也不会去碰真数据目录（D52）。
//   - **闸门按判据开，不图省事**：③ 只开**写盘** + **子进程**两道（真装 + 装后自检需要它们）；
//     **捷径闸门只在 ⑤.2 开**；①②④⑤.1/5.1a⑥ 一律**不开**。产品侧三道闸门 =
//     `DEPLOYFIX_INSTALL_ALLOW_WRITE` / `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS` /
//     `DEPLOYFIX_INSTALL_ALLOW_SHORTCUT`（`internal/install/gates.go`）。
//   - **不重建任何产物**：⑥ 只**看**、只 `--selftest`，绝不"产物旧了就自己编一份"
//     （本地编出来的那份肚子是空的 ⇒ 会把"该红"判成"绿"，那是反证假绿）。
//   - 子进程一律走 `internal/proc`（全树守卫 `TestNoBareExecOutsideProcPackage`）。
//
// # 平台分支（`runtime.GOOS` 显式写清，形态类缺陷在单平台上结构性不可见）
//
//	Linux（本程序的原生跑法，`run_all_acceptance.sh` 只原生跑这一侧）：
//	  ①②③④⑤.1/5.1a⑥ 全部是真判据；②.2 **跨平台读** Windows zip 里那个 exe 的 PE 头
//	  （跨编产物一样能解析）；⑤.2 打印**平台注记**（POSIX 没有 `.lnk` 这回事，
//	  参考实现在那里第一句就是平台判定）。
//	Windows：⑤.2 才是真判据（真起 powershell COM 建 `.lnk` 并回读）；
//	  原生跑法 `powershell -File _scratch\round_acceptsweep\run_windows_accept.ps1 66`。
//
// 必须在**仓库根**跑（按 cwd 读 `pyproject.toml` 与 `dist/gobuild/`）。
// 通过判据：最后一行 `ACCEPT_RESULT=PASS` 且退出码 0；`WARN` 不计失败但必须带证据。
package main

import (
	"archive/zip"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"deployfix/src/internal/artifacts"
	"deployfix/src/internal/install"
	"deployfix/src/internal/proc"
	"deployfix/src/internal/pyjson"
)

// goBuildDir 是 Go 侧**开发产物**的落点（不是交付物目录 `dist/artifacts`）。
//
// 为什么不复用 `artifacts.ArtifactsDir`：那是**交付物**目录（D18 / D54 的正式包落在那儿），
// 而本条验收跑的是另一条工作流刚编出来的 `dist/gobuild/**` 开发产物。两者名字不同是事实，
// 别把它们合并（合并之后"开发产物"和"已发布交付物"就再也分不开了）。
const goBuildDir = "dist/gobuild"

var failures int

func main() { os.Exit(run()) }

func run() int {
	root, err := os.Getwd()
	if err != nil {
		fmt.Println("FAIL  取工作目录:", err)
		return 1
	}
	version, versionErr := projectVersion(filepath.Join(root, "pyproject.toml"))
	if versionErr != nil {
		fail("0.0 从 pyproject.toml 读出仓库版本（验收程序按 cwd = 仓库根跑）", versionErr)
		version = "0.0.0-unknown"
	}
	platformKey := artifacts.PlatformKey("", "")
	view := newArtifactsView(root, version, platformKey)

	fmt.Println("== 第十三批 66 · 发行链（命名 / 形态 / 真装 / 布局 / 入口 / 安装器载荷）==")
	fmt.Printf("  平台: %s/%s（产物平台键 %s）\n", runtime.GOOS, runtime.GOARCH, platformKey)
	fmt.Printf("  仓库根: %s\n", root)
	fmt.Printf("  仓库版本: %s（读自 pyproject.toml）\n", version)
	fmt.Printf("  本平台客户端 zip: %s\n", view.clientName)

	sandboxRoot, err := newSandbox("df66-")
	if err != nil {
		fmt.Println("FAIL  造临时根:", err)
		return 1
	}
	defer os.RemoveAll(sandboxRoot.root)
	fmt.Printf("  临时根（本程序**只**往这里写）: %s\n\n", sandboxRoot.root)

	checkNaming(view)
	checkShape(view, sandboxRoot)
	real := checkRealInstall(sandboxRoot, view)
	checkLayoutGuard(sandboxRoot, view)
	checkEntryPoints(sandboxRoot, view, real)
	checkSetupPayload(view)

	fmt.Println()
	if failures == 0 {
		fmt.Println("ACCEPT_RESULT=PASS")
		return 0
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 条不通过）\n", failures)
	return 1
}

// ── ① 产物命名（单一事实来源 = `internal/artifacts`，D18）─────────────────────

// artifactsView 是本程序对"这一版该有哪些产物"的**一次算清**（后面 ②③⑤⑥ 都从它取路径）。
type artifactsView struct {
	root        string
	dir         string
	version     string
	platformKey string
	// nameErr 是 `artifacts.ArtifactName` 的任何一次报错（版本为空 / 平台为空都会报）。
	nameErr error

	exeName string // 本平台产物里的可执行文件名（Windows 带 `.exe`）
	// entryName 是**包内**标准条目名：`DeployFix/<exeName>`。
	//
	// ⚠ **不是** `app/DeployFix/<exeName>` —— 这一层是第十六条轨道（块 D6）用**真机 A/B**
	// 订正过来的，两件事别混：
	//   · **包内**（zip 里）一层 `DeployFix/`：这是**既有契约**（参考实现那份客户端 zip 也是
	//     `DeployFix/DeployFix.exe` + `DeployFix/_internal/…`），而且是**更新器**唯一认得的那一层
	//     （`release.FindArtifactExe` 候选第一项 `root/DeployFix/DeployFix.exe`；兜底的
	//     `Glob(root, "**/DeployFix.exe")` 在生产实现里是 `filepath.Glob`，`**` 只当一层 ⇒
	//     `app/DeployFix/…` 那条两层布局在更新路上**根本找不到 exe**）；
	//   · **装完**（安装根里）才是 `<root>/app/DeployFix/DeployFix.exe`（`install.ClientInstall`
	//     把 `parentOf(exe)` 那棵树拷进 `<root>/app/`）—— 下游（ARP 卸载串 / 延迟替换脚本 /
	//     启动器）认的是这一条，判据在 ③.1。
	entryName string

	clientName string   // 本平台客户端 zip 的**标准名**
	clientZip  string   // 本平台客户端 zip 的标准落点
	clientHits []string // 同平台同版本的 glob 命中（用来判"名字漂了没有"）

	windowsName string
	windowsZip  string
	windowsHits []string

	setupName      string // 本平台安装器产物名（Go 侧 dev 名，见 D54）
	setupPath      string
	crossSetupName string // 跨编的 Windows 安装器（在非 Windows 上做补充判据）
	crossSetupPath string
}

func newArtifactsView(root string, version string, platformKey string) *artifactsView {
	view := &artifactsView{
		root: root, dir: filepath.Join(root, goBuildDir),
		version: version, platformKey: platformKey,
	}
	view.exeName = "DeployFix"
	if runtime.GOOS == "windows" {
		view.exeName = "DeployFix.exe"
	}
	view.entryName = "DeployFix/" + view.exeName

	view.clientName = mustArtifactName(&view.nameErr, "client", version, platformKey, "zip")
	view.clientZip = filepath.Join(view.dir, view.clientName)
	view.clientHits = globClientZips(view.dir, platformKey, version)

	view.windowsName = mustArtifactName(&view.nameErr, "client", version, "windows-x86_64", "zip")
	view.windowsZip = filepath.Join(view.dir, view.windowsName)
	view.windowsHits = globClientZips(view.dir, "windows-x86_64", version)

	// 安装器产物：**Go 侧 dev 构建名**（D54 的正式交付物才被改名成 D18 标准名落到
	// `dist/artifacts/`）—— 本条只判"这一份开发产物"存在且肚子里有货。
	if runtime.GOOS == "windows" {
		view.setupName = "DeployFix-Setup.exe"
		view.crossSetupName = "DeployFix-Setup.exe"
	} else {
		view.setupName = "deployfix-setup-linux"
		view.crossSetupName = "DeployFix-Setup.exe"
	}
	view.setupPath = filepath.Join(view.dir, view.setupName)
	view.crossSetupPath = filepath.Join(view.dir, view.crossSetupName)
	return view
}

// mustArtifactName 算标准名；算不出来就**如实记下**（不吞）。
func mustArtifactName(errOut *error, kind, version, platform, ext string) string {
	name, err := artifacts.ArtifactName(kind, version, platform, ext)
	if err != nil {
		if *errOut == nil {
			*errOut = err
		}
		return ""
	}
	return name
}

// globClientZips 找"同平台 + 同版本"的客户端 zip 候选（**故意留后缀通配**：
// 名字被加上 `-v2` / `-rc1` 这类尾巴时，1.2 才能看得见 —— 精确 os.Stat 看不见漂移）。
func globClientZips(dir string, platformKey string, version string) []string {
	matches, _ := filepath.Glob(filepath.Join(dir, "deployfix-client-"+platformKey+"-"+version+"*.zip"))
	sort.Strings(matches)
	return matches
}

func checkNaming(view *artifactsView) {
	fmt.Println("① 产物命名（D18：`internal/artifacts.ArtifactName` 是唯一事实来源）")

	problems := []string{}
	if view.nameErr != nil {
		problems = append(problems, "标准名算不出来："+view.nameErr.Error())
	}
	if !fileExists(view.clientZip) {
		problems = append(problems, "标准落点不存在："+view.clientZip)
	}
	check("1.1 本平台客户端 zip 按标准名落在 `"+goBuildDir+"/`", len(problems) == 0,
		strings.Join(problems, "、")+"；同平台同版本 glob 命中 "+fmt.Sprint(baseNames(view.clientHits)))

	// 1.2 名字比对 —— **算出来再比**，不是"文件在不在"（①.1 已经判过存在性）。
	problems = []string{}
	if len(view.clientHits) == 0 {
		problems = append(problems, "一个候选都没有（glob `deployfix-client-"+view.platformKey+"-"+
			view.version+"*.zip`）")
	}
	for _, item := range view.clientHits {
		if filepath.Base(item) != view.clientName {
			problems = append(problems, filepath.Base(item)+" ≠ 标准名 "+view.clientName)
		}
	}
	check("1.2 文件名 == artifacts.ArtifactName(\"client\", "+view.version+", "+
		view.platformKey+", \"zip\")", len(problems) == 0, strings.Join(problems, "、"))

	// 同目录里的**其它**客户端 zip 逐条印出来（名字漂了 / 旧版本没清掉时，这一行就是线索）。
	for _, item := range listClientZips(view.dir) {
		warn("1.2a `"+goBuildDir+"` 里的客户端 zip（含别的版本/平台，供对照）", item)
	}
	// 安装器产物是**开发名**，不是 D18 名（正式交付物才改名落到 `dist/artifacts/`，见 D54）。
	if standard := mustArtifactName(&view.nameErr, "setup", view.version, "windows-x86_64", "exe"); standard != "" {
		warn("1.2b 安装器的开发产物名与 D18 标准名的关系",
			"dev: `"+goBuildDir+"/"+view.crossSetupName+"`；D18 标准名（正式交付物用）：`"+standard+"`")
	}
	fmt.Println()
}

// ── ② 形态：包内布局 + PE 子系统 ─────────────────────────────────────────────

func checkShape(view *artifactsView, s *sandbox) {
	fmt.Println("② 形态：包内布局（**恰好一条**）+ Windows 那份 exe 的 PE 子系统")

	// zip 原语用**生产那一份**（`internal/install` 的 `ZIPArchive`）：这样"条目名"这个判据
	// 与安装器解包时看到的是同一份实现，不会出现"验收用 stdlib 看绿、安装器解析却不同"。
	deps := s.deps(gates{})

	problems := []string{}
	names, err := zipEntries(deps, view.clientZip)
	if err != nil {
		problems = append(problems, "读不了本平台 zip："+err.Error())
	} else if len(names) != 1 || names[0] != view.entryName {
		problems = append(problems, fmt.Sprintf("条目 = %v（要求**恰好一条** %s：不多不少、不多套一层）",
			names, view.entryName))
	}
	check("2.1 本平台 zip 的条目恰好是 ["+view.entryName+"]", len(problems) == 0,
		strings.Join(problems, "、"))

	// 2.2 Windows 那份：在 Windows 上它就是本平台 zip；在 Linux 上它是**跨编产物** ——
	// 也要看，因为交付给用户双击的正是它（PE 头是纯字节结构，跨平台一样能解析）。
	crossEntry := "DeployFix/DeployFix.exe"
	problems = []string{}
	if !fileExists(view.windowsZip) {
		problems = append(problems, "找不到 "+view.windowsZip+"（同平台同版本 glob 命中 "+
			fmt.Sprint(baseNames(view.windowsHits))+"）—— 判据的对象不在，这一条无法成立")
	} else {
		names, err := zipEntries(deps, view.windowsZip)
		if err != nil {
			problems = append(problems, "读不了 Windows zip："+err.Error())
		} else if len(names) != 1 || names[0] != crossEntry {
			problems = append(problems, fmt.Sprintf("条目 = %v（要求恰好一条 %s）", names, crossEntry))
		}
	}
	if len(problems) == 0 {
		data, readErr := deps.ZIP.Read(view.windowsZip, crossEntry)
		if readErr != nil {
			problems = append(problems, "读不出嵌在 zip 里的 exe："+readErr.Error())
		} else {
			subsystem, peErr := peSubsystemBytes(data)
			switch {
			case peErr != nil:
				problems = append(problems, "PE 解析失败："+peErr.Error())
			case subsystem != 2:
				problems = append(problems, fmt.Sprintf("子系统 = %d（2=GUI 双击不弹黑框，3=控制台；"+
					"3 必须红）", subsystem))
			}
		}
	}
	check("2.2 `"+view.windowsName+"` 里嵌的 exe 的 PE 子系统 == 2（GUI）", len(problems) == 0,
		strings.Join(problems, "、"))
	fmt.Println()
}

// ── ③ 真装真产物 ────────────────────────────────────────────────────────────

// realInstall 是 ③ 的结果（⑤ 要拿它当"装好的 exe"，所以带出来）。
type realInstall struct {
	root string
	exe  string
	ok   bool
}

func checkRealInstall(s *sandbox, view *artifactsView) realInstall {
	fmt.Println("③ 真装本平台真产物（`install.ClientInstall`，临时 `--root`，Verify: true）")

	// **只开两道**：写盘（真装要写）+ 子进程（装后自检要起 exe）。捷径闸门**不开**
	// （`Shortcut: false`，这条路径一次都不该碰桌面/开始菜单）。
	deps := s.deps(gates{write: true, subprocess: true})
	target := filepath.Join(s.root, "install")
	expectedExe := filepath.Join(target, install.AppDir, "DeployFix", view.exeName)

	install.ResetSentinels()
	said := []string{}
	result, err := install.ClientInstall(deps, view.clientZip, install.ClientInstallOptions{
		Root: target, Force: true, Shortcut: false, Verify: true, Timeout: 120,
		Say: func(message string) { said = append(said, message) },
	})
	for _, message := range said {
		warn("3.0 安装过程说了什么（`say` 回调原文）", message)
	}
	warn("3.0 落痕哨兵（证明真写了盘、真起了子进程）", fmt.Sprintf("WriteCalls=%d ExternalCalls=%d ShortcutCalls=%d",
		install.WriteCalls(), install.ExternalCalls(), install.ShortcutCalls()))

	if err != nil {
		// 自检失败的那一段原文**逐字打印**（`warn` 会把 300 字之后的尾巴吃掉，而"为什么"
		// 恰好在那条尾巴上：`$ DeployFix templates --json → 0: …`）。
		for _, message := range said {
			if strings.Contains(message, "自检") {
				warnRaw("3.0a 装后自检失败的原文（这一段就是说「为什么」的那一段）", message)
			}
		}
		fail("3.1 `result.Exe` == 标准安装路径", "安装失败，拿不到结果："+err.Error())
		fail("3.2 `result.Verified` == true", "安装失败，没走到装后自检（原文见 3.0a）")
		fail("3.3 `result.Version` == 仓库版本 "+view.version, "安装失败")
		fail("3.4 启动器落在盘上", "安装失败")
		fail("3.5 `install.json` 的 exe / version / file_count", "安装失败")
		fmt.Println()
		return realInstall{root: target, exe: expectedExe, ok: false}
	}

	check("3.1 `result.Exe` == `<root>/app/DeployFix/"+view.exeName+"`（**承重**的那条路径）",
		samePath(result.Exe, expectedExe), fmt.Sprintf("Exe=%s", result.Exe))
	check("3.2 `result.Verified` == true（装好的 exe 真跑了 `version` + `templates --json`）",
		result.Verified, fmt.Sprintf("Verified=%v；自检输出=%s", result.Verified,
			trimText(result.VerifyOutput)))
	check("3.3 `result.Version` == 仓库版本（"+view.version+"）", result.Version == view.version,
		fmt.Sprintf("Version=%q", result.Version))

	// 3.4 启动器：Windows 是 `.cmd` + `.vbs`，POSIX 是 `deployfix`（用户可见的入口）。
	wantLaunchers := []string{"DeployFix.cmd", "DeployFix.vbs"}
	if runtime.GOOS != "windows" {
		wantLaunchers = []string{"deployfix"}
	}
	problems := []string{}
	for _, name := range wantLaunchers {
		onDisk := filepath.Join(target, name)
		if !fileExists(onDisk) {
			problems = append(problems, "盘上没有 "+name)
			continue
		}
		named := false
		for _, item := range result.Launchers {
			if samePath(item, onDisk) {
				named = true
			}
		}
		if !named {
			problems = append(problems, "`result.Launchers` 没点名 "+name)
		}
	}
	check("3.4 启动器 "+strings.Join(wantLaunchers, " + ")+" 真的在盘上（且 `result.Launchers` 点了名）",
		len(problems) == 0, strings.Join(problems, "、")+"；Launchers="+fmt.Sprint(baseNames(result.Launchers)))

	// 3.5 `install.json`：**跨进程契约**（更新器 / ARP 卸载器 / `status` 都读它）。
	manifest := install.ClientReadManifest(deps, target)
	problems = []string{}
	switch {
	case manifest == nil:
		problems = append(problems, "读不出 "+filepath.Join(target, "install.json")+
			"（`ClientReadManifest` 回 nil）")
	default:
		if got := pyStrOf(manifest, "exe"); !samePath(got, result.Exe) {
			problems = append(problems, fmt.Sprintf("exe=%q（要 %q）", got, result.Exe))
		}
		if got := pyStrOf(manifest, "version"); got != view.version {
			problems = append(problems, fmt.Sprintf("version=%q（要 %q）", got, view.version))
		}
		if count, present := asInt(manifest, "file_count"); !present || count <= 0 {
			problems = append(problems, fmt.Sprintf("file_count=%v（必须 > 0）", count))
		}
	}
	check("3.5 写下的 `install.json` 里 exe / version 对得上，且 file_count > 0",
		len(problems) == 0, strings.Join(problems, "、")+fmt.Sprintf("；file_count=%d size=%d",
			result.FileCount, result.SizeBytes))
	fmt.Println()
	return realInstall{root: target, exe: result.Exe, ok: len(problems) == 0 && result.Verified}
}

// checkMachineOutput 把 ③ 那条自检的**隐含前提**单独量一遍。
//
// 为什么单开一条：`client_installer.verify_install` 里 `_run_clean` 回的是
// **`stdout + stderr`**（Python 参考实现与 Go 移植**逐字同形**），而 `_looks_like_templates`
// 是"从**第一个 `[`** 起到**字符串结尾**"解析 —— 所以「机器可读输出必须只走 stdout」
// 是那条自检成立的前提。红了的时候，这一条能把"为什么"钉在**载荷**身上，而不是让报错
// 停在"安装后自检失败，已回滚"。
//
// 跑法与 `_run_clean` 逐项对齐（同一套干净环境、同一条 `Deps.Run` 生产原语），
// 但**两股流分开量**（`RunResult` 本来就分开），并把 stderr 的正文原样印出来。
func checkMachineOutput(s *sandbox, view *artifactsView) {
	fmt.Println("③.6 载荷的机器输出通道（③ 那条自检的前提）")

	deps := s.deps(gates{write: true, subprocess: true})
	payload, staging, err := install.FindPayload(deps, view.clientZip, "DeployFix")
	if err != nil {
		fail("3.6 载荷的 `templates --json` 输出能被 `_looks_like_templates` 解析",
			"解不开 zip："+err.Error())
		fmt.Println()
		return
	}
	if staging != "" {
		defer os.RemoveAll(staging)
	}
	env := []string{
		"PATH=" + deps.Environ("PATH"),
		"HOME=" + s.home,
		"DEPLOYFIX_NO_UPDATE_CHECK=1",
		"PYTHONNOUSERSITE=1",
		"PYTHONDONTWRITEBYTECODE=1",
	}
	if runtime.GOOS == "windows" { // 与 `_run_clean` 一样：Windows 上产物需要这几条才起得来
		temp := orDefault(deps.Environ("TEMP"), deps.TempDir())
		env = append(env,
			"SYSTEMROOT="+orDefault(deps.Environ("SYSTEMROOT"), `C:\Windows`),
			"USERPROFILE="+orDefault(deps.Environ("USERPROFILE"), s.home),
			"TEMP="+temp, "TMP="+temp)
	}
	run, runErr := deps.Run([]string{payload, "templates", "--json"},
		install.RunOptions{TimeoutSeconds: 120, Env: env, HiddenConsole: true})
	if runErr != nil || run == nil {
		fail("3.6 载荷的 `templates --json` 输出能被 `_looks_like_templates` 解析",
			"起不来："+errText(runErr))
		fmt.Println()
		return
	}
	joined := run.Stdout + run.Stderr // ← `_run_clean` 的拼法（顺序也是它定的：stdout 在前）
	problems := []string{}
	if run.Code != 0 {
		problems = append(problems, fmt.Sprintf("rc=%d", run.Code))
	}
	index := strings.Index(joined, "[")
	if index < 0 {
		problems = append(problems, "输出里没有 `[` ⇒ `_looks_like_templates` 直接回 False")
	} else if value, decodeErr := pyjson.Decode([]byte(joined[index:])); decodeErr != nil {
		problems = append(problems, "从第一个 `[` 起到**结尾**解析失败："+decodeErr.Error())
	} else if items, ok := value.([]any); !ok || len(items) < 2 {
		problems = append(problems, fmt.Sprintf("不是长度 ≥ 2 的数组：%T", value))
	}
	check("3.6 `stdout + stderr` 从第一个 `[` 起能解析成 ≥2 项的数组（机器输出只走 stdout）",
		len(problems) == 0, strings.Join(problems, "、")+fmt.Sprintf("；stdout=%d 字节 stderr=%d 字节",
			len(run.Stdout), len(run.Stderr)))
	if strings.TrimSpace(run.Stderr) != "" {
		warnRaw("3.6a stderr 上的正文（`_run_clean` 会把它**拼在 JSON 后面** ⇒ 解析必炸）", run.Stderr)
	}
	fmt.Println()
}

// ── ④ 布局是承重的（两个合成 zip 真装一遍）───────────────────────────────────

func checkLayoutGuard(s *sandbox, view *artifactsView) {
	fmt.Println("④ 布局承重：标准布局 vs 根级布局（同一份安装器，两个合成 zip）")

	stage := filepath.Join(s.root, "synthetic")
	if err := os.MkdirAll(stage, 0o755); err != nil {
		fail("4.0 造合成 zip 的目录", err)
		fail("4.1 标准布局 ⇒ 装到标准路径", "4.0 失败")
		fail("4.2 根级布局 ⇒ 装到**非**标准路径", "4.0 失败")
		fmt.Println()
		return
	}
	// 合成件用**任意字节**即可：这两条判的是"安装器把 exe 认在哪、铺到哪"，
	// 不是"它能不能跑"（所以 `Verify: false`）。
	dummy := []byte("MZ 占位字节（布局判据不跑它，只看安装器把它铺到哪）\n")
	zipStandard := filepath.Join(stage, "layout-standard.zip")
	zipFlat := filepath.Join(stage, "layout-flat.zip")
	writeErr := writeZip(zipStandard, map[string][]byte{"DeployFix/" + view.exeName: dummy})
	if writeErr == nil {
		writeErr = writeZip(zipFlat, map[string][]byte{view.exeName: dummy})
	}
	if writeErr != nil {
		fail("4.0 造两个合成 zip", writeErr)
		fmt.Println()
		return
	}

	deps := s.deps(gates{write: true}) // Verify: false ⇒ 子进程闸门不必开
	standardRoot := filepath.Join(s.root, "layout-standard")
	flatRoot := filepath.Join(s.root, "layout-flat")
	standardExe := filepath.Join(standardRoot, install.AppDir, "DeployFix", view.exeName)

	standard, standardErr := install.ClientInstall(deps, zipStandard, install.ClientInstallOptions{
		Root: standardRoot, Force: true, Verify: false, Shortcut: false})
	check("4.1 标准布局（`DeployFix/"+view.exeName+"`，**包内**一层）⇒ 装到的**就是**标准路径",
		standardErr == nil && standard != nil && samePath(standard.Exe, standardExe),
		fmt.Sprintf("err=%s Exe=%s 期望=%s", errText(standardErr), exeOf(standard), standardExe))

	flat, flatErr := install.ClientInstall(deps, zipFlat, install.ClientInstallOptions{
		Root: flatRoot, Force: true, Verify: false, Shortcut: false})
	problems := []string{}
	if flatErr != nil || flat == nil {
		problems = append(problems, "根级布局竟然装不起来（err="+errText(flatErr)+"）—— 那说明兜底定位也丢了")
	} else {
		if samePath(flat.Exe, standardExe) {
			problems = append(problems, "根级布局**也**装成了标准路径 ⇒ 回归守卫失效（exe="+flat.Exe+"）")
		}
		parent := path.Base(path.Dir(flat.Exe))
		if !strings.HasPrefix(parent, "deployfix-client-stage-") {
			problems = append(problems, "父目录不是随机 stage 临时名："+parent)
		}
	}
	check("4.2 根级布局（`"+view.exeName+"` 在 zip 根）⇒ 装到的**不是**标准路径（父目录是随机 stage 名）",
		len(problems) == 0, strings.Join(problems, "、")+fmt.Sprintf("；Exe=%s（标准路径是 %s）",
			exeOf(flat), standardExe))
	fmt.Println()
}

// ── ⑤ 入口：快捷方式（用户可见的那个缺口）────────────────────────────────────

func checkEntryPoints(s *sandbox, view *artifactsView, real realInstall) {
	fmt.Println("⑤ 入口：快捷方式闸门 + 真建 2 条 `.lnk` 并回读目标")

	// ⑤ 的目标 exe：优先用 ③ 真装出来的那个（真产物）；③ 没成，就造一个占位件 ——
	// `.lnk` 的判据是**回读 TargetPath 与目标路径逐字相等**，不要求目标真是可执行体。
	target, exe := real.root, real.exe
	if !real.ok || !fileExists(exe) {
		target = filepath.Join(s.root, "lnk-root")
		exe = filepath.Join(target, install.AppDir, "DeployFix", view.exeName)
		if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
			fail("5.0 造 ⑤ 的占位 exe", err)
			fmt.Println()
			return
		}
		if err := os.WriteFile(exe, []byte("MZ 占位（回读判据只比路径字符串）\n"), 0o755); err != nil {
			fail("5.0 写 ⑤ 的占位 exe", err)
			fmt.Println()
			return
		}
		warn("5.0 ⑤ 的目标是占位件（③ 没装成）", exe)
	} else {
		warn("5.0 ⑤ 的目标 = ③ 真装出来的 exe", exe)
	}

	// 5.1 闸门**关着**：一个字节都不许落在桌面/开始菜单，原语一个都不许碰。
	closed := s.deps(gates{})
	install.ResetSentinels()
	made, err := install.ClientMakeShortcut(closed, target, exe,
		install.ClientShortcutOptions{Desktop: true, StartMenu: true})
	problems := []string{}
	if runtime.GOOS == "windows" {
		if err == nil {
			problems = append(problems, "闸门关着竟然没报错（= 会真去建捷径）")
		} else if !gateMentions(err, install.EnvAllowShortcut) {
			problems = append(problems, "不是捷径那道闸门、也没点名环境变量："+err.Error())
		}
	} else {
		// **平台注记**（不是失败）：`ClientMakeShortcut` 第一句就是平台判定（参考实现同形），
		// **在闸门之前**就 return 了 ⇒ "闸门关着"这件事在 POSIX 上结构性看不到。
		// 但"零落点 / 原语零落痕"两句在 POSIX 上照样是硬判据，而且 5.1a 会把那道闸门
		// 直接钉在**生产原语**上（`systemShortcutWrite` 先查闸门、后查平台）。
		if err != nil {
			problems = append(problems, "POSIX 上不该报错（参考实现只 say 一句就回空表）："+err.Error())
		}
		if len(made) != 0 {
			problems = append(problems, fmt.Sprintf("POSIX 上不该建任何入口，实为 %v", made))
		}
		warn("5.1 平台注记（"+runtime.GOOS+"）", "POSIX 上没有 `.lnk` 这回事：`ClientMakeShortcut` "+
			"先做平台判定、在闸门之前就回空表 ⇒ 那道闸门在非 Windows 上只能由 5.1a 钉（两个平台都跑）")
	}
	if calls := install.ShortcutCalls(); calls != 0 {
		problems = append(problems, fmt.Sprintf("捷径原语被碰了 %d 次", calls))
	}
	if calls := install.ExternalCalls(); calls != 0 {
		problems = append(problems, fmt.Sprintf("起了 %d 个真进程", calls))
	}
	if stray := listFiles(s.desktop, s.appData); len(stray) != 0 {
		problems = append(problems, fmt.Sprintf("注入的临时桌面/开始菜单里有落点：%v", stray))
	}
	label := "5.1 捷径闸门关着 ⇒ 回 `GateClosedError` 且点名 " + install.EnvAllowShortcut +
		"、注入目录**零落点**、原语零落痕"
	if runtime.GOOS != "windows" {
		label = "5.1 捷径闸门关着 ⇒ POSIX 按参考实现回空表（平台注记见上）+ 注入目录**零落点**、原语零落痕"
	}
	check(label, len(problems) == 0, strings.Join(problems, "、"))

	// 5.1a 那道闸门本身（**跨平台可见**）：生产原语 `systemShortcutWrite` 先查闸门、后查平台，
	// 所以非 Windows 上也能断言"关着时响亮回、且一个原语都不碰"。
	install.ResetSentinels()
	probeLink := filepath.Join(s.desktop, "acc66-probe.lnk")
	_, probeErr := closed.ShortcutWrite(install.ShortcutRequest{Where: "桌面", Link: probeLink,
		Exe: exe, Target: target, PowerShell: "powershell"})
	problems = []string{}
	if !gateMentions(probeErr, install.EnvAllowShortcut) {
		problems = append(problems, "没回点名 "+install.EnvAllowShortcut+" 的闸门错误："+errText(probeErr))
	}
	if calls := install.ShortcutCalls(); calls != 0 {
		problems = append(problems, fmt.Sprintf("捷径原语被碰了 %d 次", calls))
	}
	if calls := install.ExternalCalls(); calls != 0 {
		problems = append(problems, fmt.Sprintf("起了 %d 个进程（闸门关着时一个都不许起）", calls))
	}
	if fileExists(probeLink) {
		problems = append(problems, "闸门关着竟然落了 `.lnk`："+probeLink)
	}
	check("5.1a 生产捷径原语自己在闸门关着时响亮回 `"+install.EnvAllowShortcut+
		"`（`systemShortcutWrite` 跨平台可见）", len(problems) == 0, strings.Join(problems, "、"))

	// 5.2 闸门**开着** + 桌面/APPDATA 注入临时目录 ⇒ 真建 2 条并逐条回读。
	if runtime.GOOS != "windows" {
		warn("5.2 平台注记（"+runtime.GOOS+"）：`ClientMakeShortcut` 的"+
			"「建两条 + 回读目标」只在 Windows 上成立", "`.lnk` 是 Windows 专有物；"+
			"POSIX 上参考实现只说一句「跳过快捷方式（自行软链或用桌面环境菜单）」。"+
			"Windows 侧原生跑法：`powershell -NoProfile -ExecutionPolicy Bypass -File "+
			`D:\.new_project\_scratch\round_acceptsweep\run_windows_accept.ps1 66`+"`")
		fmt.Println()
		return
	}
	open := s.deps(gates{write: true, subprocess: true, shortcut: true})
	powerShell := open.Which("powershell")
	if powerShell == "" {
		powerShell = open.Which("pwsh")
	}
	if powerShell == "" {
		warn("5.2 真机回读已跳过（本机 PATH 上没有 powershell / pwsh）",
			"参考实现在找不到 PowerShell 时也是「跳过快捷方式」——这一条本次**没有被钉住**")
		fmt.Println()
		return
	}
	install.ResetSentinels()
	said := []string{}
	made, err = install.ClientMakeShortcut(open, target, exe, install.ClientShortcutOptions{
		Say: func(message string) { said = append(said, message) }, Desktop: true, StartMenu: true})
	for _, message := range said {
		warn("5.2 建的过程中说了什么（`say` 回调原文）", message)
	}
	problems = []string{}
	if err != nil {
		problems = append(problems, "建捷径报错："+err.Error())
	}
	if len(made) != 2 {
		problems = append(problems, fmt.Sprintf("应建成 2 条（桌面 + 开始菜单），实为 %v", made))
	}
	if afterMake := install.ShortcutCalls(); afterMake != 2 {
		problems = append(problems, fmt.Sprintf("`ClientMakeShortcut` 应碰 2 次捷径原语，实为 %d", afterMake))
	}
	for _, link := range made {
		if !strings.HasPrefix(normPath(link), normPath(s.desktop)) &&
			!strings.HasPrefix(normPath(link), normPath(s.appData)) {
			problems = append(problems, "写到了注入目录**之外**："+link)
		}
		if info, statErr := os.Stat(link); statErr != nil || info.Size() == 0 {
			problems = append(problems, "`.lnk` 不存在或是空的："+link)
		}
	}
	for _, message := range said {
		if strings.Contains(message, "目标不对") {
			problems = append(problems, "回读发现目标不对："+message)
		}
	}
	// **独立回读**（关键）：`ClientMakeShortcut` 只在 `Resolved != ""` 时才比目标 ——
	// 回读为空它照样把那条算"建成"。所以"两条都在 made 里"**不构成**"目标真的是那个 exe"
	// 的证据，这里逐条直接问原语要 `TargetPath`。
	for _, link := range made {
		result, readErr := open.ShortcutWrite(install.ShortcutRequest{Where: "桌面", Link: link,
			Exe: exe, Target: target, PowerShell: powerShell})
		if readErr != nil {
			problems = append(problems, "独立回读报错："+readErr.Error())
			continue
		}
		if result.Code != 0 {
			problems = append(problems, fmt.Sprintf("独立回读退出码 %d", result.Code))
		}
		if !samePath(result.Resolved, exe) {
			problems = append(problems, fmt.Sprintf("回读到的目标 %q ≠ %q", result.Resolved, exe))
		}
	}
	if calls := install.ShortcutCalls(); calls != 4 {
		problems = append(problems, fmt.Sprintf("捷径原语总计应 4 次（2 建 + 2 回读），实为 %d", calls))
	}
	check("5.2 闸门开着 + 桌面/APPDATA 注入临时目录 ⇒ 真建成 2 条 `.lnk`，**逐条回读**目标 == 装好的 exe",
		len(problems) == 0, strings.Join(problems, "、")+"；Links="+fmt.Sprint(baseNames(made)))
	fmt.Println()

	// 5.3 / 5.4 是**在册候选 ⑦** 的真机判据（见 `checkRelocatedEntry` 的函数头）。
	// 非 Windows 在 5.2 那里就 `return` 了 ⇒ 这一段天然只跑在真 Windows 上。
	checkRelocatedEntry(target, exe, powerShell)
}

// checkRelocatedEntry 是 ⑤.3 / ⑤.4：**在册候选 ⑦** 的真机判据。
//
// 现象（用户 2026-10-15 报「把桌面上的快捷方式指向的版本替换为最新版」时暴露）：
// 把桌面那条入口**挪进子目录**（`桌面\工具\妙手（DeployFix）.lnk`）之后，产品再也刷不到它
// —— 原来的 `shortcutPaths` 只算"桌面根 + 开始菜单根"两个**固定**路径，用户一整理桌面，
// 产品就看不见自己那条入口了（于是要么建一条新的堆在桌面根，要么什么都不管）。
//
// 修法（`ClientShortcutOptions.RefreshRelocated`，Go 侧**有意新增**、参考实现里没有）：
// 更新时先按**名字**在桌面整棵树里找自己那条（`install.FindAnyOf`，走已有的 `FS.Rglob` 缝），
// 找到就**就地**把目标改指到本次装好的 exe（路径一个字节不动），
// 并且**不再**往桌面根新建第二条（"把它挪走"这个动作本身就是在说"我不想它在那儿"）。
//
// 为什么这一条必须是真机：`internal/install/relocated_test.go` 用注入假件钉的是**判据层**，
// 而那份假件**不落盘** ⇒「产品扫的是真实文件系统上的真 `.lnk`」只有真机能钉。
// 本段全程只动**注入的临时桌面**，用户真桌面一个字节都不碰。
func checkRelocatedEntry(target string, exe string, powerShell string) {
	// 汇总用：把两段的结论分别报出来（每段内部自己判红）。
	runRelocated(relocatedCase{
		label:   "5.3 ⑦ 被挪进子目录的入口：真 Windows 上扫真 `.lnk` ⇒ **原地**刷新目标、桌面根**不再**堆第二条",
		note:    "置真 `RefreshRelocated`（= 生产那两条路）",
		refresh: true,
		target:  target, exe: exe, powerShell: powerShell,
	})
	runRelocated(relocatedCase{
		label:   "5.4 ⑦ 对照：**不置** `RefreshRelocated`（= 参考实现那条路）⇒ 桌面根新起一条、被挪走的那条**原封不动**",
		note:    "零值就是参考实现的行为（金标重放走的就是这条）",
		refresh: false,
		target:  target, exe: exe, powerShell: powerShell,
	})
	fmt.Println()
}

// relocatedCase 是 ⑤.3 / ⑤.4 共用的一份布局脚本（只有 `refresh` 一格不同）。
type relocatedCase struct {
	label      string
	note       string
	refresh    bool
	target     string
	exe        string
	powerShell string
}

// runRelocated 造一份"用户把入口挪进了子目录"的真机桌面，跑一次 `ClientMakeShortcut`，
// 然后按 `refresh` 那一格分别断言。两份都在**各自的临时根**里，互不干扰。
func runRelocated(c relocatedCase) {
	root, err := newSandbox("df66-reloc-")
	if err != nil {
		fail(c.label+"：造临时根", err)
		return
	}
	defer os.RemoveAll(root.root)

	open := root.deps(gates{write: true, subprocess: true, shortcut: true})

	// 布局：桌面根**空**，用户在子目录里放了我们那条（目标指到**旧版**占位 exe）；
	// 同一个子目录里再放一条**别人的** `.lnk`（判据：一个字节都不许碰）。
	const linkName = "妙手（DeployFix）.lnk"
	subDir := filepath.Join(root.desktop, "工具（用户自己整理的）")
	relocated := filepath.Join(subDir, linkName)
	foreign := filepath.Join(subDir, "别人的快捷方式.lnk")
	staleExe := filepath.Join(root.root, "old-version", "DeployFix.exe")
	if err := os.MkdirAll(filepath.Dir(staleExe), 0o755); err != nil {
		fail(c.label+"：造旧版占位 exe 的目录", err)
		return
	}
	// 子目录也得先建出来：生产那一段是 `ClientMakeShortcut` 自己 `MkdirAll` 的，
	// 而这里**绕开业务层**直接调原语造旧入口 ⇒ 父目录不存在时 PowerShell 的
	// `CreateShortcut` 会静默不落盘（实测：`.lnk` 空 ⇒ 后面的差分两边都空 = 假绿）。
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		fail(c.label+"：造用户子目录", err)
		return
	}
	if err := os.WriteFile(staleExe, []byte("MZ 旧版占位（回读判据只比路径字符串）\n"), 0o755); err != nil {
		fail(c.label+"：写旧版占位 exe", err)
		return
	}
	for _, link := range []string{relocated, foreign} {
		if _, err := open.ShortcutWrite(install.ShortcutRequest{Where: "造旧入口",
			Link: link, Exe: staleExe, Target: root.root, PowerShell: c.powerShell}); err != nil {
			fail(c.label+"：造被挪走的旧入口", err)
			return
		}
	}
	beforeRelocated := readBytes(relocated)
	beforeForeign := readBytes(foreign)
	if len(beforeRelocated) == 0 || len(beforeForeign) == 0 {
		fail(c.label+"：旧入口没写出来（`.lnk` 是空的）", "假绿风险：后面的差分会两边都空")
		return
	}

	install.ResetSentinels()
	said := []string{}
	made, err := install.ClientMakeShortcut(open, c.target, c.exe, install.ClientShortcutOptions{
		Say:     func(message string) { said = append(said, message) },
		Desktop: true, StartMenu: true, RefreshRelocated: c.refresh})
	for _, message := range said {
		warn(c.label+" · 建的过程中说了什么（`say` 回调原文）", message)
	}

	desktopRootLink := filepath.Join(root.desktop, linkName)
	afterRelocated := readBytes(relocated)
	problems := []string{}
	if err != nil {
		problems = append(problems, "报错："+err.Error())
	}
	if len(made) != 2 {
		problems = append(problems, fmt.Sprintf("应碰 2 条入口，实为 %v", baseNames(made)))
	}
	// **独立回读**（⑦ 的落点判据）：把目标问一遍，必须是本次装好的那个 exe。
	// （`ShortcutScript` 的末句就是回读 `TargetPath`；这一次单独发起，不走业务层。）
	readBack, readErr := open.ShortcutWrite(install.ShortcutRequest{Where: "独立回读",
		Link: relocated, Exe: c.exe, Target: c.target, PowerShell: c.powerShell})
	if readErr != nil {
		problems = append(problems, "独立回读报错："+readErr.Error())
	} else {
		if readBack.Code != 0 {
			problems = append(problems, fmt.Sprintf("独立回读退出码 %d", readBack.Code))
		}
		if !samePath(readBack.Resolved, c.exe) {
			problems = append(problems, fmt.Sprintf("回读到的目标 %q ≠ %q", readBack.Resolved, c.exe))
		}
	}
	// **非自证的旁证**：回读那一步自己会写一遍，光看它等于自己证明自己；
	// 这里比的是"跑之前 vs 跑之后"的**原始字节**，它只反映产品有没有动过这个文件。
	relocatedTouched := string(beforeRelocated) != string(afterRelocated)
	foreignTouched := string(beforeForeign) != string(readBytes(foreign))

	if c.refresh {
		// ── 5.3 置真：就地刷新 + 桌面根不新增 ──────────────────────────────────
		if !hasPath(made, relocated) {
			problems = append(problems, "被挪走的那条**没进**返回值（产品没认出来它）："+relocated)
		}
		if hasPath(made, desktopRootLink) {
			problems = append(problems, "桌面根那条被算成了成果 —— 与 `RefreshRelocated` 的取舍矛盾")
		}
		if !fileExists(relocated) {
			problems = append(problems, "被挪走的那条**没了**（应该原地还在）："+relocated)
		}
		if !relocatedTouched {
			problems = append(problems, "被挪走的那条**一个字节都没变** ⇒ 产品根本没刷新它")
		}
		if fileExists(desktopRootLink) {
			problems = append(problems, "桌面根**又新建**了一条（取舍是「已有就不在根上再堆一个」）："+desktopRootLink)
		}
		if !saidMentions(said, "发现被挪走的桌面入口") {
			problems = append(problems, "没在 `say` 里如实说一句「发现被挪走的桌面入口」")
		}
		if calls := install.ShortcutCalls(); calls != 3 {
			problems = append(problems, fmt.Sprintf("捷径原语应 3 次（1 建开始菜单 + 1 就地刷新 + 1 独立回读），实为 %d", calls))
		}
	} else {
		// ── 5.4 零值（参考实现那条路）：桌面根新起一条、被挪走的不动 ─────────────
		if !hasPath(made, desktopRootLink) {
			problems = append(problems, "桌面根那条**没进**返回值："+desktopRootLink)
		}
		if hasPath(made, relocated) {
			problems = append(problems, "被挪走的那条被算成了成果 —— 零值不该扫到它")
		}
		if !fileExists(desktopRootLink) {
			problems = append(problems, "桌面根那条**没建**（零值就该按两个固定路径来）："+desktopRootLink)
		}
		if relocatedTouched {
			problems = append(problems, "被挪走的那条**被改了** —— 零值不该扫、更不该动它")
		}
		if !saidMentions(said, "桌面快捷方式") {
			problems = append(problems, "没在 `say` 里报桌面根那条的落点")
		}
	}
	if foreignTouched {
		problems = append(problems, "**别人的**那条 `.lnk` 被改了（判据是只认我们自己那个名字）"+foreign)
	}
	check(c.label+"（"+c.note+"）", len(problems) == 0,
		strings.Join(problems, "、")+"；made="+fmt.Sprint(baseNames(made)))
}

// saidMentions 判 `say` 回调里有没有哪一句含这段文字（判"用户看得见这一句"）。
func saidMentions(said []string, text string) bool {
	for _, message := range said {
		if strings.Contains(message, text) {
			return true
		}
	}
	return false
}

// hasPath 判 `path` 在不在 `paths` 里（**逐字相等**，不是前缀：⑦ 判的是"同一个文件"）。
func hasPath(paths []string, path string) bool {
	for _, item := range paths {
		if samePath(item, path) {
			return true
		}
	}
	return false
}

// readBytes 读原始字节（⑦ 的旁证用：`.lnk` 一个字节都没变 ⇒ 产品没碰过它）。
func readBytes(file string) []byte {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	return data
}

// ── ⑥ 安装器肚子里的载荷 ────────────────────────────────────────────────────

// selftest 是一次 `--selftest --json` 的结局（报告里本程序要的那几格）。
type selftest struct {
	ran       bool
	rc        int
	verdict   string
	state     string
	detail    string
	warnLines []string
	startErr  error
	parseErr  error
}

func checkSetupPayload(view *artifactsView) {
	fmt.Println("⑥ 安装器：存在 + `--selftest --json` 的 `payload.embedded == ok`（**warn 算不过**）")

	check("6.1 本平台安装器产物在 `"+goBuildDir+"/"+view.setupName+"`", fileExists(view.setupPath),
		view.setupPath)

	report := selftest{rc: -1}
	if fileExists(view.setupPath) {
		// **只跑自检**（只读通路：不起界面、不弹对话框、不真装、不提权）。**绝不**重建产物。
		report = runSelftest(view.setupPath, view.root)
	}
	problems := []string{}
	if !fileExists(view.setupPath) {
		problems = append(problems, "没有产物 ⇒ 跑不了自检")
	} else if !report.ran {
		problems = append(problems, "起不来："+errText(report.startErr))
	} else {
		if report.rc != 0 {
			problems = append(problems, fmt.Sprintf("rc=%d", report.rc))
		}
		if report.verdict != "SETUP_SELFTEST=PASS" {
			problems = append(problems, "结论行 = "+orNone(report.verdict))
		}
		if report.parseErr != nil {
			problems = append(problems, "报告不是合法 JSON："+report.parseErr.Error())
		}
		if report.state != "ok" {
			problems = append(problems, fmt.Sprintf("`payload.embedded` = %q —— 要 **ok**；"+
				"**warn 也算不过**（肚子里没有安装包的 Setup.exe 双击就是「响亮回 2 却看不见」）",
				report.state))
		}
	}
	check("6.2 真跑 `<setup> --selftest --json`：rc=0 + `SETUP_SELFTEST=PASS` + "+
		"`payload.embedded == ok`", len(problems) == 0, strings.Join(problems, "、"))
	for _, line := range report.warnLines {
		warn("6.2 产品自检的 WARN（逐条印出来，不许静默）", line)
	}

	// 6.4 报告点名的内嵌客户端 zip 名（有就判、没有就说清"本条不成立"）。
	// 注意：Setup.exe 的肚子装的是 **Windows** 客户端那一份 —— Linux 侧跑的是同一份
	// `cmd/deployfix-setup` 的跨平台构建，`payload/` 目录里的 zip 是同一份。
	embedded := regexp.MustCompile(`deployfix-client-[A-Za-z0-9._-]+\.zip`).FindAllString(report.detail, -1)
	if len(embedded) == 0 {
		warn("6.4 自检报告没有点名内嵌载荷的名字（这一条本次**不成立**，不是通过）",
			"`payload.embedded` 的 detail = "+orNone(report.detail))
	} else {
		problems = []string{}
		for _, name := range embedded {
			if name != view.windowsName {
				problems = append(problems, name+" ≠ "+view.windowsName)
			}
			if !fileExists(filepath.Join(view.dir, name)) {
				warn("6.4a 报告点名的载荷在 `"+goBuildDir+"` 里找不到（可能是正式打包后才有的名字）",
					filepath.Join(view.dir, name))
			}
		}
		check("6.4 报告点名的内嵌客户端 zip == `"+view.windowsName+"`（Setup.exe 装的是 Windows 那份）",
			len(problems) == 0, strings.Join(problems, "、")+"；detail = "+trimText(report.detail))
	}

	// 6.3 PE 子系统：Windows 上是**本判据**；非 Windows 上是**补充**证据（跨编产物一样能解析，
	// 但"产物陈旧/正在被另一条工作流重写"在这里不该把一个平台判据带红 ⇒ 缺/读不了只说清）。
	if runtime.GOOS == "windows" {
		subsystem, err := peSubsystemFile(view.setupPath)
		check("6.3 `DeployFix-Setup.exe` 的 PE 子系统 == 2（GUI：双击不弹黑框）",
			err == nil && subsystem == 2,
			fmt.Sprintf("子系统=%d err=%s", subsystem, errText(err)))
	} else if fileExists(view.crossSetupPath) {
		subsystem, err := peSubsystemFile(view.crossSetupPath)
		check("6.3 跨编 `DeployFix-Setup.exe` 的 PE 子系统 == 2（"+runtime.GOOS+" 上的**补充**证据）",
			err == nil && subsystem == 2, fmt.Sprintf("子系统=%d err=%s", subsystem, errText(err)))
	} else {
		warn("6.3 跨编 `DeployFix-Setup.exe` 不在 ⇒ PE 形态这条在 "+runtime.GOOS+
			" 上无从判（6.3 本是 Windows 判据）", view.crossSetupPath)
	}
	fmt.Println()
}

// runSelftest 真跑一次 `<setup> --selftest --json` 并把报告里本程序要的几格取出来。
//
// 子进程**只能**从 `internal/proc` 起（全树守卫）。环境**继承**：自检是只读通路，
// 产品自己会报落痕哨兵；本程序不去替它造环境（造了就不是"产品自己说的"了）。
func runSelftest(exePath string, dir string) selftest {
	out := selftest{rc: -1}
	result, err := proc.RunText([]string{exePath, "--selftest", "--json"},
		proc.Options{Dir: dir, Timeout: 150 * time.Second})
	if err != nil {
		out.startErr = err
		return out
	}
	if result == nil {
		out.startErr = errors.New("空结果")
		return out
	}
	out.ran = true
	out.rc = result.ReturnCode
	verdict, jsonText := splitSelftest(result.Stdout)
	out.verdict = verdict
	report, parseErr := pyjson.DecodeObject([]byte(jsonText))
	if parseErr != nil {
		out.parseErr = parseErr
		return out
	}
	out.state = reportState(report, "payload.embedded")
	out.detail = reportDetail(report, "payload.embedded")
	out.warnLines = reportWarnLines(report)
	return out
}

// splitSelftest 从自检输出里取出（结论行, JSON 正文）。
func splitSelftest(stdout string) (string, string) {
	lines := strings.Split(strings.TrimRight(stdout, "\r\n"), "\n")
	for index := len(lines) - 1; index >= 0; index-- {
		if strings.HasPrefix(strings.TrimSpace(lines[index]), "SETUP_SELFTEST=") {
			return strings.TrimSpace(lines[index]), strings.Join(lines[:index], "\n")
		}
	}
	return "", strings.TrimRight(stdout, "\r\n")
}

// reportState 在自检报告里找某一条判据的状态（找不到 ⇒ 空串，**不算过**）。
func reportState(report *pyjson.Object, name string) string {
	entry := reportEntry(report, name)
	if entry == nil {
		return ""
	}
	state, _ := entry.Get("state")
	text, _ := state.(string)
	return text
}

// reportDetail 取自检报告里某一条判据的 detail（找不到 ⇒ 空串）。
func reportDetail(report *pyjson.Object, name string) string {
	entry := reportEntry(report, name)
	if entry == nil {
		return ""
	}
	detail, _ := entry.Get("detail")
	text, _ := detail.(string)
	return text
}

func reportEntry(report *pyjson.Object, name string) *pyjson.Object {
	if report == nil {
		return nil
	}
	value, present := report.Get("checks")
	if !present {
		return nil
	}
	items, ok := value.([]any)
	if !ok {
		return nil
	}
	for _, item := range items {
		entry, ok := item.(*pyjson.Object)
		if !ok {
			continue
		}
		if key, _ := entry.Get("name"); key == name {
			return entry
		}
	}
	return nil
}

func reportWarnLines(report *pyjson.Object) []string {
	out := []string{}
	if report == nil {
		return out
	}
	value, present := report.Get("checks")
	if !present {
		return out
	}
	items, ok := value.([]any)
	if !ok {
		return out
	}
	for _, item := range items {
		entry, ok := item.(*pyjson.Object)
		if !ok {
			continue
		}
		state, _ := entry.Get("state")
		if text, _ := state.(string); text != "warn" {
			continue
		}
		name, _ := entry.Get("name")
		detail, _ := entry.Get("detail")
		out = append(out, fmt.Sprintf("%v — %v", name, detail))
	}
	return out
}

// ── 临时沙盒（本程序的**全部**写面都在这里面）──────────────────────────────

// sandbox 是一份"注入到临时目录"的机器状态：安装根之外的每一个位置（HOME / 数据目录 /
// 桌面 / APPDATA）都在 `root` 底下。**这是本程序"绝不碰用户真机器"的全部依据。**
type sandbox struct {
	root    string
	home    string
	data    string
	appData string
	desktop string
}

func newSandbox(prefix string) (*sandbox, error) {
	root, err := os.MkdirTemp("", prefix)
	if err != nil {
		return nil, err
	}
	s := &sandbox{
		root: root,
		home: filepath.Join(root, "home"), data: filepath.Join(root, "data"),
		appData: filepath.Join(root, "appdata"), desktop: filepath.Join(root, "desktop"),
	}
	// **预先建出来**：这样 ⑤.1 的"零落点"是"目录在、里面是空的"（更强），
	// 而不是"目录不存在所以什么都没看见"。
	for _, dir := range []string{s.home, s.data, s.appData, s.desktop} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// gates 是本程序对产品侧三道闸门的**显式开关**（按判据开，不图省事）。
type gates struct {
	write      bool // DEPLOYFIX_INSTALL_ALLOW_WRITE
	subprocess bool // DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS
	shortcut   bool // DEPLOYFIX_INSTALL_ALLOW_SHORTCUT
}

// deps 造一份**只往临时目录写**的生产装配。
//
// 两条实测踩过的坑写在这里：
//
//	① `install.System` 把 `GateEnv` **同时**当成 `Environ`（两条缝在那一处合成了一条）
//	   ⇒ "注入临时 HOME / APPDATA" 必须**显式覆盖** `Deps.Environ`，否则读到的还是真环境
//	   （`acceptance/64` ③.6 第一版真机就是被这一格绊住的：真机上明明有 APPDATA，
//	   却报"没有 APPDATA：跳过开始菜单"）。本程序把环境读面**整体**换成注入版。
//	② 闸门关着的那一份要**无条件**回空串（不能 `os.Getenv` 兜底）：调用者的环境里若恰好
//	   设了 `DEPLOYFIX_INSTALL_ALLOW_*`，"关着的"装配就不成立了（判据会假绿）。
func (s *sandbox) deps(switchOn gates) install.Deps {
	gate := func(name string) string {
		switch name {
		case install.EnvAllowWrite:
			return gateValue(switchOn.write)
		case install.EnvAllowSubprocess:
			return gateValue(switchOn.subprocess)
		case install.EnvAllowShortcut:
			return gateValue(switchOn.shortcut)
		}
		return os.Getenv(name)
	}
	deps := install.System(install.SystemOptions{GateEnv: gate})
	base := deps.Environ
	deps.Environ = func(name string) string {
		switch name {
		case "APPDATA":
			return s.appData
		case "DEPLOYFIX_HOME":
			return s.data
		case "HOME", "USERPROFILE":
			return s.home
		}
		return base(name)
	}
	// 只读原语（不挂闸门），但**必须**顶掉：真实现会去问 Windows 已知文件夹 API，
	// 拿不到再拼 `%USERPROFILE%\Desktop` —— 那就是用户的真桌面。
	deps.DesktopDir = func() string { return s.desktop }
	return deps
}

func gateValue(on bool) string {
	if on {
		return "1"
	}
	return ""
}

// ── 小工具 ───────────────────────────────────────────────────────────────────

// projectVersion 从 pyproject.toml 里取 `version = "X.Y.Z"`（**验收程序按 cwd = 仓库根跑**，
// 版本号只能在那儿读；不读就变成"把版本写死在验收里"，下一版必然假红）。
func projectVersion(file string) (string, error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	pattern := regexp.MustCompile(`(?m)^version\s*=\s*"([^"]+)"`)
	if match := pattern.FindSubmatch(raw); match != nil {
		return strings.TrimSpace(string(match[1])), nil
	}
	return "", errors.New(file + ` 里没找到 ` + "`version = \"X.Y.Z\"`")
}

// writeZip 造一个只含给定义条目的合成 zip（纯 stdlib，**不碰仓库里任何文件**）。
func writeZip(file string, entries map[string][]byte) error {
	handle, err := os.Create(file)
	if err != nil {
		return err
	}
	writer := zip.NewWriter(handle)
	names := make([]string, 0, len(entries))
	for name := range entries {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		header := &zip.FileHeader{Name: name, Method: zip.Deflate}
		header.SetMode(0o755) // 可执行位：Install 的 Access 兜底路径会看它
		entry, err := writer.CreateHeader(header)
		if err != nil {
			_ = handle.Close()
			return err
		}
		if _, err := entry.Write(entries[name]); err != nil {
			_ = handle.Close()
			return err
		}
	}
	if err := writer.Close(); err != nil {
		_ = handle.Close()
		return err
	}
	return handle.Close()
}

// zipEntries 用**生产那份** zip 原语列条目名（安装器解包时看到的就是这一份）。
func zipEntries(deps install.Deps, archive string) ([]string, error) {
	entries, err := deps.ZIP.Infolist(archive)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(entries))
	for _, item := range entries {
		out = append(out, item.Filename)
	}
	return out, nil
}

// peSubsystemBytes 从字节里读 PE 可选头的 `Subsystem`（`2` = GUI，`3` = 控制台）。
//
// 为什么必须有这一条（而不是只看"文件在不在"）：`-H=windowsgui` 是**链接器开关**，
// 编错了不报错、只会"双击弹黑框"（`acceptance/63` ④.3 同一族）。
func peSubsystemBytes(data []byte) (uint16, error) {
	if len(data) < 0x40 || data[0] != 'M' || data[1] != 'Z' {
		return 0, errors.New("不是 PE（找不到 MZ）")
	}
	offset := int(binary.LittleEndian.Uint32(data[0x3c:0x40]))
	if offset <= 0 || offset+24 > len(data) || string(data[offset:offset+4]) != "PE\x00\x00" {
		return 0, errors.New("PE 头不对（e_lfanew 指向的不是 `PE\\0\\0`）")
	}
	optional := offset + 24
	if optional+70 > len(data) {
		return 0, errors.New("可选头被截断（产物是不是正在被写？）")
	}
	return binary.LittleEndian.Uint16(data[optional+68 : optional+70]), nil
}

func peSubsystemFile(file string) (uint16, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return 0, err
	}
	return peSubsystemBytes(data)
}

// gateMentions 判"这个 error 是不是点名了那道闸门"（不是"随便什么 error 就算过"）。
func gateMentions(err error, env string) bool {
	if err == nil {
		return false
	}
	var closed install.GateClosedError
	if !errors.As(err, &closed) {
		return false
	}
	return closed.Env == env
}

// listFiles 递归列出若干目录下的文件（相对路径）—— ⑤.1 的"零落点"证据。
func listFiles(dirs ...string) []string {
	out := []string{}
	for _, dir := range dirs {
		_ = filepath.Walk(dir, func(item string, info os.FileInfo, err error) error {
			if err != nil || info == nil || info.IsDir() {
				return nil
			}
			relative, relErr := filepath.Rel(dir, item)
			if relErr != nil {
				relative = item
			}
			out = append(out, relative)
			return nil
		})
	}
	sort.Strings(out)
	return out
}

func listClientZips(dir string) []string {
	matches, _ := filepath.Glob(filepath.Join(dir, "deployfix-client-*.zip"))
	out := make([]string, 0, len(matches))
	for _, item := range matches {
		out = append(out, filepath.Base(item))
	}
	sort.Strings(out)
	return out
}

func baseNames(paths []string) []string {
	out := make([]string, 0, len(paths))
	for _, item := range paths {
		out = append(out, filepath.Base(item))
	}
	return out
}

func fileExists(file string) bool {
	info, err := os.Stat(file)
	return err == nil && !info.IsDir()
}

// normPath 把路径归一到"可比较"的形态。
//
// 为什么需要它：`internal/install` 的路径契约是 **posix**（`/`），而本程序里的注入目录是
// `filepath.Join` 出来的宿主形态（Windows 上是 `\`）—— 直接比会因为**形态**差异假红
// （`acceptance/64` 3.3 第一次真机运行就是这么红的）。
func normPath(text string) string {
	text = strings.TrimSpace(text)
	text = strings.ReplaceAll(text, "/", string(os.PathSeparator))
	text = strings.ReplaceAll(text, `\`, string(os.PathSeparator))
	if runtime.GOOS == "windows" {
		return strings.ToLower(text)
	}
	return text
}

func samePath(left string, right string) bool { return normPath(left) == normPath(right) }

func exeOf(result *install.ClientInstallResult) string {
	if result == nil {
		return "（nil）"
	}
	return result.Exe
}

func pyStrOf(object *pyjson.Object, key string) string {
	if object == nil {
		return ""
	}
	value, present := object.Get(key)
	if !present {
		return ""
	}
	text, _ := value.(string)
	return text
}

// asInt 取一个整数格（`pyjson.Decode` 出来的数字是 `json.Number`；注入假件可能是别的整数类型）。
func asInt(object *pyjson.Object, key string) (int, bool) {
	if object == nil {
		return 0, false
	}
	value, present := object.Get(key)
	if !present {
		return 0, false
	}
	switch typed := value.(type) {
	case int:
		return typed, true
	case int64:
		return int(typed), true
	case float64:
		return int(typed), true
	case json.Number:
		parsed, err := typed.Int64()
		if err != nil {
			return 0, false
		}
		return int(parsed), true
	}
	return 0, false
}

func orNone(text string) string {
	if strings.TrimSpace(text) == "" {
		return "（空）"
	}
	return text
}

// orDefault 取非空值（空串 / 全空白 → 兜底）—— 与 `_run_clean` 里 `os.environ.get(k, 默认)`
// 的**保守口径**一致（参考实现的 `dict.get` 只在"键不存在"时用默认值，键存在但为空串会得到
// 空路径；Go 侧把"缺失"与"空"同等看待，绝不往空路径上写）。
func orDefault(value string, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

func errText(err error) string {
	if err == nil {
		return "（nil）"
	}
	return err.Error()
}

func check(name string, ok bool, evidence any) {
	if ok {
		fmt.Printf("PASS  %s — %s\n", name, trimText(fmt.Sprint(evidence)))
		return
	}
	failures++
	fmt.Printf("FAIL  %s — %s\n", name, trimText(fmt.Sprint(evidence)))
}

// warn 不计入失败（PLAYBOOK §2.3），但必须带证据。
func warn(name string, evidence any) {
	fmt.Printf("WARN  %s — %s\n", name, trimText(fmt.Sprint(evidence)))
}

// warnRaw 逐字打印（**不截断**）：失败原文本身就是证据，而 `trimText` 会把 300 字之后的
// 尾巴吃掉 —— 自检失败那一段最有用的恰好在尾巴上（`$ DeployFix templates --json → 0: …`）。
func warnRaw(name string, text string) {
	fmt.Printf("WARN  %s\n", name)
	for _, line := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
		fmt.Printf("      | %s\n", line)
	}
}

func fail(name string, evidence any) {
	failures++
	fmt.Printf("FAIL  %s — %s\n", name, trimText(fmt.Sprint(evidence)))
}

func trimText(value string) string {
	joined := strings.Join(strings.Fields(strings.ReplaceAll(value, "\n", " ")), " ")
	if len([]rune(joined)) > 300 {
		return string([]rune(joined)[:300]) + "…"
	}
	return joined
}
