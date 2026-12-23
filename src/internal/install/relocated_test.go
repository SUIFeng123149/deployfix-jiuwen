package install_test

import (
	"strings"
	"testing"

	"deployfix/src/internal/install"
	"deployfix/src/internal/pyjson"
)

// 用户**把桌面那条入口挪进子目录**之后，产品还认不认得出它（在册候选 ⑦）。
//
// 用户 2026-10-15 亲手报的现象（`handoff/CURRENT.md` 候选 ⑦ 原文）：「把快捷方式挪进
// 子目录后产品再也刷不到它」—— 实测那条 lnk 停在 `D:\DeployFix\…` 的残留旧装 v0.56.85，
// 而产品每次更新只往**桌面根**新建一条，于是桌面上同时存在"跟随版本的那条（根）"
// 与"用户自己整理过的那条（子目录，永远旧）"。
//
// 这一组用例钉的是修法（`ClientShortcutOptions.RefreshRelocated`）的**三条判据**，
// 全都走注入的假件（金标那套 `insFake`）：**一次真子进程都不起**（`ShortcutWrite` 是假件，
// 本机事故原型见 §10.4 第 55 条）：
//
//  1. 置真时：先扫桌面**整棵树** → 找到就**就地**改指（写的还是**原来那个路径**），
//     并且**不再**往桌面根新建第二条（否则每次更新都往用户桌面再堆一个图标）。
//  2. 零值时：参考实现那份行为**逐字不变** —— 只写桌面根 + 开始菜单两条、
//     **一次 rglob 都不做**（金标重放与 `acceptance/43`/`66` 走的正是零值）。
//  3. 桌面上**别人的** `.lnk` 一个都不碰：只认产品自己写死的那个名字。
func TestClientShortcutRefreshesRelocatedEntry(t *testing.T) {
	const (
		target = "/home/tester/inst"
		exe    = "/home/tester/inst/app/DeployFix/DeployFix"

		desktop     = desktopDirForTest
		desktopRoot = desktop + "/" + shortcutLinkNameForTest
		relocated   = desktop + "/工具/" + shortcutLinkNameForTest
		foreign     = desktop + "/别人的快捷方式.lnk"
		startMenu   = "C:/Users/tester/AppData/Roaming/Microsoft/Windows/Start Menu/Programs/" +
			shortcutLinkNameForTest
	)

	// ── 判据 1：置真 ⇒ 就地刷新 + 不再往桌面根新建 ────────────────────────────
	// 现场就是**用户报的那个**：桌面根那条不在，它被挪进了 `工具\`。
	fake := newInsFake(relocatedShortcutCase([]string{relocated, foreign}))
	said := []string{}
	made, err := install.ClientMakeShortcut(depsThatCreateLinks(fake), target, exe,
		install.ClientShortcutOptions{
			Say:     func(line string) { said = append(said, line) },
			Desktop: true, StartMenu: true, RefreshRelocated: true})
	if err != nil {
		t.Fatalf("建快捷方式不该报错（全是假件）：%v", err)
	}
	if want := []string{startMenu, relocated}; !sameStrings(made, want) {
		t.Errorf("置真时该建/该刷的条目不对\n  got : %v\n  want: %v", made, want)
	}
	writes := shortcutWrites(fake)
	if want := []string{startMenu, relocated}; !sameStrings(writes, want) {
		t.Errorf("置真时碰过的捷径不对（桌面根那条**不该**出现）\n  got : %v\n  want: %v",
			writes, want)
	}
	for _, path := range writes {
		if path == desktopRoot {
			t.Errorf("置真时竟然又往桌面根新建了一条：%s（用户挪走 = 他不想它在那儿）", path)
		}
		if path == foreign {
			t.Errorf("置真时碰了别人的快捷方式：%s", path)
		}
	}
	// 探测走的是**已有那条缝**（`Rglob`），且扫的是桌面**整棵树**、只扫一次。
	if got := rglobRoots(fake); len(got) != 1 || got[0] != desktop {
		t.Errorf("置真时该恰好扫一次桌面整棵树，实际：%v", got)
	}
	joined := strings.Join(said, "\n")
	if !strings.Contains(joined, "发现被挪走的桌面入口") {
		t.Errorf("置真时该如实说一句「发现被挪走的桌面入口」：\n%s", joined)
	}
	if !strings.Contains(joined, relocated) {
		t.Errorf("那句话该点名**哪一条**（用户才知道说的是他的哪份整理）：\n%s", joined)
	}

	// ── 判据 1b：桌面根那条**也在**时（本机现状：两条并存）⇒ 两条都就地刷新 ────
	// 谁都不是"新建"：两条都早就在那儿，只是都还指着旧版本。
	fakeBoth := newInsFake(relocatedShortcutCase([]string{desktopRoot, relocated, foreign}))
	madeBoth, err := install.ClientMakeShortcut(depsThatCreateLinks(fakeBoth), target, exe,
		install.ClientShortcutOptions{Desktop: true, StartMenu: true, RefreshRelocated: true})
	if err != nil {
		t.Fatalf("两条并存时不该报错：%v", err)
	}
	if want := []string{startMenu, desktopRoot, relocated}; !sameStrings(madeBoth, want) {
		t.Errorf("两条并存时该把两条都刷到最新\n  got : %v\n  want: %v", madeBoth, want)
	}
	for _, path := range shortcutWrites(fakeBoth) {
		if path == foreign {
			t.Errorf("两条并存时碰了别人的快捷方式：%s", path)
		}
	}

	// ── 判据 2：零值 ⇒ 参考实现那份行为逐字不变（金标重放走的就是这条）────────
	fakeRef := newInsFake(relocatedShortcutCase([]string{relocated, foreign}))
	madeRef, err := install.ClientMakeShortcut(depsThatCreateLinks(fakeRef), target, exe,
		install.ClientShortcutOptions{Desktop: true, StartMenu: true})
	if err != nil {
		t.Fatalf("零值这条路不该报错：%v", err)
	}
	if want := []string{desktopRoot, startMenu}; !sameStrings(madeRef, want) {
		t.Errorf("零值时的条目形状必须与参考实现一致\n  got : %v\n  want: %v", madeRef, want)
	}
	if got := rglobRoots(fakeRef); len(got) != 0 {
		t.Errorf("零值**一次 rglob 都不该做**（多一次调用 = 金标 `calls` 逐条对账就红）：%v", got)
	}

	// ── 判据 3：`Desktop=False` 时不扫也不刷（那条入口本来就"不在桌面"的语义）──
	fakeNoDesktop := newInsFake(relocatedShortcutCase([]string{relocated, foreign}))
	madeNoDesktop, err := install.ClientMakeShortcut(depsThatCreateLinks(fakeNoDesktop), target, exe,
		install.ClientShortcutOptions{StartMenu: true, RefreshRelocated: true})
	if err != nil {
		t.Fatalf("只建开始菜单时不该报错：%v", err)
	}
	if want := []string{startMenu}; !sameStrings(madeNoDesktop, want) {
		t.Errorf("`Desktop=False` 时只该建开始菜单那条：%v", madeNoDesktop)
	}
	if got := rglobRoots(fakeNoDesktop); len(got) != 0 {
		t.Errorf("`Desktop=False` 时不该去扫桌面：%v", got)
	}
}

// desktopDirForTest 是假件里那台"机器"的桌面目录（用例自己给的，不是从机器上问的）。
const desktopDirForTest = "C:/Users/tester/Desktop"

// shortcutLinkNameForTest 是产品写死的那个名字（含中文全角括号）。
//
// 这里**抄一份字面量**而不是导出产品常量：它就是参考实现里那个字符串，
// 抄错一个字符这条用例就该红（导出常量反而会让"名字被改"这件事悄悄通过）。
const shortcutLinkNameForTest = "妙手（DeployFix）.lnk"

// relocatedShortcutCase 造一份"Windows + 装了 PowerShell + 桌面上就那几条 lnk"的假件现场。
// `desktopEntries` 是桌面**整棵树**的候选（顺序照 `Rglob` 的约定给，业务层会自己排）。
func relocatedShortcutCase(desktopEntries []string) *pyjson.Object {
	files := pyjson.NewObjectFrom(pyjson.F(desktopDirForTest+"/工具", ""))
	entries := []any{}
	for _, path := range desktopEntries {
		entries = append(entries, path)
		files.Set(path, "")
	}
	fs := pyjson.NewObjectFrom(
		pyjson.F("files", files),
		pyjson.F("dirs", []any{desktopDirForTest, desktopDirForTest + "/工具"}),
		pyjson.F("glob", []any{[]any{desktopDirForTest, "*", entries}}))
	return pyjson.NewObjectFrom(
		// `desktop_dir` 是第十二批 V 轨新增的注入点（不给就按机器 home 下的 `Desktop`）。
		pyjson.F("desktop_dir", desktopDirForTest),
		pyjson.F("env", pyjson.NewObjectFrom(
			pyjson.F("APPDATA", "C:/Users/tester/AppData/Roaming"))),
		pyjson.F("machine", pyjson.NewObjectFrom(
			pyjson.F("platform", "win32"), pyjson.F("osname", "nt"),
			pyjson.F("executable", "C:/Python312/python.exe"),
			pyjson.F("home", "C:/Users/tester"))),
		pyjson.F("which", pyjson.NewObjectFrom(
			pyjson.F("powershell",
				"C:/Windows/System32/WindowsPowerShell/v1.0/powershell.exe"))),
		pyjson.F("fs", fs))
}

// foreignShortcutNameForTest 是"桌面上别人的快捷方式"（产品一个都不许碰）。
const foreignShortcutNameForTest = desktopDirForTest + "/别人的快捷方式.lnk"

// depsThatCreateLinks 包一层 `ShortcutWrite`：**假件不落盘**（金标那份假件复刻的是参考实现
// 的形状，只在 `calls` 里记账），而产品建完条要 `Exists` 回读校验 —— 这里把
// "写下去"这一步补齐（**只补假件的落盘，不碰任何判据**）。
func depsThatCreateLinks(fake *insFake) install.Deps {
	deps := fake.deps()
	original := deps.ShortcutWrite
	deps.ShortcutWrite = func(request install.ShortcutRequest) (install.ShortcutResult, error) {
		result, err := original(request)
		if err == nil {
			fake.files[request.Link] = ""
			delete(fake.bins, request.Link)
		}
		return result, err
	}
	return deps
}

// shortcutWrites 取"假件里真被碰过的捷径路径"（顺序即调用次序）。
//
// 判据是**碰过哪些路径**，不是"碰了几次"：`acceptance/43` 那条只数个数
// （"应碰 2 次捷径原语"），数个数看不出"碰错了一条"。
func shortcutWrites(f *insFake) []string {
	out := []string{}
	for _, call := range f.calls {
		value, ok := call.Get("shortcut")
		if !ok {
			continue
		}
		row := asArr(value)
		if len(row) < 2 {
			continue
		}
		out = append(out, strOf(row[1]))
	}
	return out
}

// rglobRoots 取"假件里被 rglob 过的根"（探测面的**逐条**对账）。
func rglobRoots(f *insFake) []string {
	out := []string{}
	for _, call := range f.calls {
		value, ok := call.Get("rglob")
		if !ok {
			continue
		}
		row := asArr(value)
		if len(row) < 1 {
			continue
		}
		out = append(out, strOf(row[0]))
	}
	return out
}

func sameStrings(got []string, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for index := range got {
		if got[index] != want[index] {
			return false
		}
	}
	return true
}
