package install_test

import (
	"strings"
	"testing"

	"deployfix/src/internal/install"
	"deployfix/src/internal/pyjson"
)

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

const shortcutLinkNameForTest = "妙手（DeployFix）.lnk"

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
