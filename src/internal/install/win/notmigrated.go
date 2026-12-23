package win

import (
	"errors"
	"strings"
)

// 未迁移登记（**响亮**、可断言）与"Go 版不需要"登记。
//
// 两张表的判据不同，**不许合并**：
//
//   - `NotMigratedModules` = 参考实现里**有、我们还没有**的东西 —— 走到那里必须
//     `*NotMigratedError`（**绝不静默返回一个成功值**，也不返回「看起来摊开了」的空目录）；
//   - `NotNeededModules` = 参考实现里那一步**在 Go 版根本不存在** —— 例如
//     「把 CPython 解释器塞进 exe」（PyInstaller onefile）。这一类**不是欠账**，
//     也不该为它造一个空壳步骤充数（造了就是「看起来做过了」的假账）。

// NotMigratedError 是**响亮**的「这一步没做」（不是静默返回成功值的桩）。
//
// 为什么要一个专门的错误类型（而不是 `errors.New`）：金标与真机验收要能**断言**
// 「这条路走到的确实是未迁移，而不是恰好也失败了」 —— 文本会漂，类型不会。
type NotMigratedError struct {
	// Function 是参考实现里的函数名（**逐字**，便于在 Python 侧搜到）。
	Function string
	// Depends 是它依赖的、还没迁的模块 / 面。
	Depends string
	// Why 是「为什么不在这里自造一个替代品」。
	Why string
}

func (e *NotMigratedError) Error() string {
	return "未迁移：" + e.Function + "（依赖 " + e.Depends + "）——" + e.Why
}

// IsNotMigrated 认出「这一步没做」这一类错误。
func IsNotMigrated(err error) bool {
	var typed *NotMigratedError
	return err != nil && errors.As(err, &typed)
}

// NotMigrated 是一行登记。
type NotMigrated struct {
	// Function 是参考实现里的函数名（**逐字**）。
	Function string
	// Depends 是它依赖的、还没迁的模块 / 面。
	Depends string
	// Why 是「为什么不在这里自造一个替代品」/「为什么 Go 版不需要它」。
	Why string
}

// NotMigratedModules 是**这一层还没迁移的参考实现面**（诚实登记，别让它隐身）。
//
// 判据（D29）：那几段要么依赖**别的还没迁的模块**、要么是「改用户环境 / 提权」那一类
// 动作（D4：提权步骤只给可复制的命令，**永不代跑**）。自造一个替代品 = 造一条参考实现里
// 不存在的判据。
//
// **2026-10-08 销账一条**（第十七批 · T6 轨）：原第 ② 条
// `client_installer._make_shortcut / _shortcut_paths / desktop_dir` 已删 ——
// 它**早就落地了**（父层 `internal/install/notmigrated.go` 在第十二批 V 轨就把同一条销了：
// `internal/install/shortcut.go` + `ClientMakeShortcut` + 闸门
// `DEPLOYFIX_INSTALL_ALLOW_SHORTCUT`，判据在 `acceptance/64`）。留在这里是**陈旧矛盾**：
// 同一件事，父层说"已落地"、本层说"未迁移"。本层现在是**薄转发**
// （`PerformInstall` 把 `Shortcut` 原样传给父层 `ClientInstall`），
// 落点由父层决定 ⇒ 没有本层自己的未迁移面。
//
// **2026-10-11 销账一条**（候选 ②「`dist/gobuild/` 五个新工具接发行脚本」）：原第 ④ 条
// `win_installer.main（build|manifest 的命令体）` 已删 —— 命令体落在本包的 `RunMain`
// （`main.go`）：`manifest` 接的是早已迁完的 `WingetManifests` / `ValidateManifest`，
// `build` 响亮回**下一条**（`win_installer.build_setup`）而不是静默成功。
// 入口是 `src/cmd/deployfix-win-installer`。销账判据写进了 `acceptance/49` 的 ⑤.2
// （`!has("win_installer.main")`）与 `main_internal_test.go` 的那几条。
//
// 于是本表**3 条**（原 5 条）：① tkinter 图形向导（有意不迁）② 提权（D4 永不代跑）
// ③ `win_installer.build_setup` 编排（属 `internal/packaging`）。
var NotMigratedModules = []NotMigrated{
	{Function: "win_setup_gui.gui_available / run_gui（图形安装向导）",
		Depends: "tkinter",
		Why: "Go 侧的界面是客户端壳那一条链（`internal/clientshell` / web 界面），" +
			"不是 tkinter 的移植。本层**只迁向导的问答判据**（`InteractiveWizard`）+ " +
			"`main` 里**怎么决定走不走界面**那一段（`Deps.GUIAvailable` / `Deps.RunGUI` 两条缝），" +
			"生产实现**响亮回 `*NotMigratedError`**：没迁就退到控制台（与参考实现" +
			"`except Exception: use_gui = False` 同形），显式 `--gui` 时**原样交回**，" +
			"绝不假装打开过窗口。渲染与控件树不在这里（形态要先定）"},
	{Function: "docker_setup.relaunch_as_admin（提权重跑自己）",
		Depends: "Windows `ShellExecuteW(NULL, \"runas\", sys.executable, params, NULL, 1)`（提权原语）",
		Why: "**D4：提权步骤永不代跑**。非 Windows 那一支**已迁**（照参考实现回 False，" +
			"金标 `relaunch_posix` 钉着）；Windows 那一支要真弹 UAC —— 本轮**不落地提权原语**" +
			"（`§13.27`② 把「以管理员身份重跑」登记为 P2 的契约扩展），于是 `RelaunchAsAdmin` " +
			"在 Windows 上**响亮回 `*NotMigratedError`**，绝不假装「已经以管理员身份重开了」。" +
			"**销账口径**：`docker_setup.plan_docker / detect_docker / install_docker` 三条**已迁完**" +
			"（见 `docker.go` 与 `docker_assembly_test.go` 的可断言销账），这条只剩提权那一支"},
	{Function: "win_installer.build_setup（编排：起打包器 + 拷交付物 + steps 文案）",
		Depends: "`internal/packaging`（Go 侧的构建编排那一层）",
		Why: "Go 版的构建编排（拷贝 / 落 `dist/build` / 出交付物 / 打渠道）属于 `internal/packaging`；" +
			"本层只提供 **D18 的产物名与落点**（`SetupArtifactPath` / `SetupBuildDir`，" +
			"薄转发 `internal/artifacts`）。在这里再写一遍构建编排就是第二实现。" +
			"**2026-10-11 起它也是 `win_installer build` 那条路的出口**：命令体" +
			"（`main.go` 的 `RunMain`）收到 `build` 就回这一条 —— 参考实现在那里起 PyInstaller，" +
			"Go 版没有也不造那一步（见 `NotNeededModules`），于是**响亮回未迁移**而不是静默成功。" +
			"发行链的安装器由 `_scratch/build_setup_release.sh` 编（Go 单文件、真载荷）"},
}

// NotNeededModules 是**Go 版不需要**的参考实现步骤（不是欠账，也不许造空壳步骤）。
//
// 为什么单列一张表（而不是塞进「未迁移」）：把「不需要」写成「未迁移」会让登记表越来越长、
// 真欠账被淹没；把「不需要」写成「已迁移」更是假账。所以它自己一张表，**逐条写清为什么**。
var NotNeededModules = []NotMigrated{
	{Function: "win_installer.find_pyinstaller",
		Depends: "PyInstaller（`uv sync --group dev`）",
		Why: "Go 版**不需要打包器**：`go build` 出来的就是原生 exe —— " +
			"参考实现里「把 CPython 解释器与 deployfix 包一起塞进一个文件」这件事**根本不存在**" +
			"（`go:embed` 只嵌资源，不嵌解释器）"},
	{Function: "win_installer.render_setup_spec（setup.spec）+ MANIFEST_XML 的 manifest= 参数",
		Depends: "PyInstaller 的 spec 文件格式",
		Why: "spec 是**写给 PyInstaller 的构建脚本**；Go 版没有它。" +
			"**订正（2026-10-08 · 第十七批 T6 轨）**：这里原先写「那份 PerMonitorV2 DPI 清单本身" +
			"**仍然欠着**」—— 那是**陈旧残留**：它**早就落地了**，" +
			"`internal/winres/winres.go:78-98 ManifestBytes()` 生成的就是含 " +
			"`<dpiAwareness …>permonitorv2,permonitor</dpiAwareness>` 的真清单，" +
			"由 `.syso` 作为 `RT_MANIFEST`（`rtManifest = 24`）资源写进 exe，" +
			"守卫在 `internal/winres/winres_test.go:95-106`（断言清单正文里出现 " +
			"`permonitorv2` / `dpiAware` / `true/pm`）。⇒ 本层**不搬** MANIFEST_XML 这个字符串" +
			"（搬来也无处可用 = 空壳），但**它不是欠账**"},
	{Function: "win_installer.build_setup 里那次 subprocess.run([pyinstaller, spec, --distpath …]) 与 --add-data（onefile）",
		Depends: "PyInstaller 的 onefile 打包",
		Why: "同上。**判据没变的是**：产物 zip 必须存在、只在 Windows 上构建、中间产物落 " +
			"`dist/build/setup-<平台>/`、交付物落 `dist/artifacts/` —— 那四条已经落在 " +
			"`SetupArtifactPath` / `SetupBuildDir`（D18 薄转发）里"},
	{Function: "win_installer._default_icon（assets/deployfix.ico → 打包器的 icon=）",
		Depends: "PyInstaller 的 icon= 参数",
		Why:     "图标在 Go 版是**资源**（`.syso` / rc），不是打包器参数 —— 同上归 `internal/packaging`"},
	{Function: "win_setup.payload_zip 里的 sys._MEIPASS",
		Depends: "PyInstaller onefile 的运行时解包目录",
		Why: "Go 版没有 `_MEIPASS`。**但判据没丢**：`Deps.EmbeddedBase` 这条缝保留着，" +
			"`payload_zip` / `bundled_engine_zip` 的两条判据（先按我们的命名找、再按里面有 " +
			"DeployFix.exe 确认；引擎包按版本倒序取最新）与「东西摊在哪」无关"},
	{Function: "win_installer.SetupResult（含 exe_mb = PyInstaller 原始产物大小）",
		Depends: "PyInstaller 的产物",
		Why: "`exe_mb` 量的是**打包器产物**；Go 版的对应量是 `go build` 的输出，" +
			"由 `internal/packaging` 报。本层不搬这个数据类（搬了就得配一个不产生它的构建步骤）"},
	{Function: "ui.console_safe.harden_streams（`win_setup.main` 的第一行）",
		Depends: "CPython 的 `sys.stdout.reconfigure(errors=…)`",
		Why: "**Go 版不需要**（不是欠账）：它把 CPython 文本流的**编码错误策略**改成 `replace`" +
			"（不可编码字符降级成 `?` 而不抛）。Go 的 `os.Stdout` 是**直接写字节**，" +
			"没有「可重配的错误策略」这个对象 —— 造一条等价的空步骤就是「看起来做过了」的假账。" +
			"**符号降级那一半是真的**（`safe_text`：GBK 控制台把 `✓` 换成 `OK`），" +
			"它归 `ui/*` 那一轮；本层入口的输出通道是 `EntryOptions.Say`（`Run` 逐个调用点传下去）"},
}

// NotMigratedFor 按函数名取登记（生产实现回错时用它拿 Why）。
//
// **匹配口径（2026-10-11 修）**：登记表里的 `Function` 是**给人看的**，名字后面挂着
// `（…）` 说明、多个函数用 ` / ` 并在一格（例：`win_setup_gui.gui_available / run_gui（…）`）；
// 而调用点写的是**裸函数名**（`NotMigratedFor("docker_setup.relaunch_as_admin")`）。
// 原来是 `==` 逐字比 ⇒ 裸名**一条都匹配不上**，一律掉进"（未登记）"兜底
// ⇒ 用户看到的是「这个函数没有进 NotMigratedModules」，而它明明登记着。
// 现在按「逐字相等 **或** 落在 `（` 之前的名字段里（` / ` 分隔）」匹配。
func NotMigratedFor(function string) *NotMigratedError {
	for _, item := range NotMigratedModules {
		if item.Function == function || isListedAs(item.Function, function) {
			return &NotMigratedError{Function: item.Function, Depends: item.Depends, Why: item.Why}
		}
	}
	return &NotMigratedError{Function: function, Depends: "（未登记）",
		Why: "这个函数没有进 NotMigratedModules —— 先登记再回错"}
}

// isListedAs 判断 `function` 是不是登记名 `listed` 里点到的**某一个**裸函数名。
//
// 登记名的形状是 `<裸名> [ / <裸名>]…（<给人看的说明>）` ⇒ 先切掉 `（…）` 那一段，
// 再按 `/` 拆开逐段比。**第一段带模块前缀**（`win_setup_gui.gui_available`），
// 后面几段常常只写方法名（`/ run_gui`）⇒ 那几段按第一段的模块前缀补全再比
// （`system.go` 的 `notMigratedGUI("win_setup_gui.run_gui")` 就是这么点的名）。
func isListedAs(listed string, function string) bool {
	head := listed
	if index := strings.Index(head, "（"); index >= 0 {
		head = head[:index]
	}
	prefix := ""
	parts := strings.Split(head, "/")
	if len(parts) > 0 {
		first := strings.TrimSpace(parts[0])
		if dot := strings.LastIndex(first, "."); dot >= 0 {
			prefix = first[:dot+1]
		}
	}
	for _, part := range parts {
		name := strings.TrimSpace(part)
		if name == function {
			return true
		}
		if prefix != "" && !strings.Contains(name, ".") && prefix+name == function {
			return true
		}
	}
	return false
}

// NotMigratedFunctions 返回登记在案的函数名清单（金标 / 验收按它点名）。
func NotMigratedFunctions() []string { return functionNames(NotMigratedModules) }

// NotMigratedIsEmpty 让「归零」**可断言**（现在还不是空的 —— 上面那张表逐项都有名字）。
func NotMigratedIsEmpty() bool { return len(NotMigratedModules) == 0 }

// NotMigratedNames 把登记表折成一行（验收打印用）。
func NotMigratedNames() string { return strings.Join(NotMigratedFunctions(), " / ") }

// NotNeededFunctions 返回「Go 版不需要」的函数名清单。
func NotNeededFunctions() []string { return functionNames(NotNeededModules) }

// NotNeededNames 把「不需要」表折成一行（验收打印用）。
func NotNeededNames() string { return strings.Join(NotNeededFunctions(), " / ") }

// NotNeededIsEmpty 让「这张表没被清空」可断言（清空 = 有人删了「为什么不需要」的理由）。
func NotNeededIsEmpty() bool { return len(NotNeededModules) == 0 }

func functionNames(items []NotMigrated) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, item.Function)
	}
	return out
}
