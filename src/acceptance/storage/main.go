// Command storage 是 **P1 第十一包的真机验收（上）：存储位置 / 清理 / 迁移**（`internal/storage`）。
//
// 为什么必须真机：金标冻住了"清单形状 + 文案 + 大小算得对不对"，但**冻不住装配** ——
// 「残留是不是真的被删了」「搬走的是真文件、字节一模一样吗」「指针文件真的改成新目录了吗」
// 「有进程在用的残留会不会被误删」这四件事只有真文件系统判（v0.56.43 用户报的
// "输出都落在 C 盘" 就发生在"数据目录到底指哪、指针改没改"这条路上）。
//
// 判据：
//  1. **真占用**：真建目录树 → `Footprint()` 的 size/children/junk 与**独立真算**（本程序自己走一遍）
//     完全一致；`home_source` 的 env/pointer/default 三条真判；note 的"；当前约 X"后缀无条件在；
//  2. **真清理**：预演不删、真删删净、**第三方目录一根汗毛都不动**、有进程在用的残留**不删**并说原因；
//  3. **真迁移**：拒绝三场景（同目录/目标是文件/目标非空）**一步不动**；真搬 → 逐项字节一致
//     （含 `sessions.db-wal`）→ 源按 move 语义删/留 → **指针文件真的改成了新目录**；
//  4. Windows 上真问一次 CIM（"哪些残留正被占用"），拿不到就 `WARN` 带原文（绝不假装）。
//
// 用法：`storage-accept.exe`（全通过 → `ACCEPT_RESULT=PASS`，退出码 0）
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"deployfix/src/internal/config"
	"deployfix/src/internal/storage"
)

var failures int

func main() { os.Exit(run()) }

func run() int {
	fmt.Println("== internal/storage · 存储位置 / 清理 / 迁移（真机验收）==")
	fmt.Printf("  平台    : %s/%s\n", runtime.GOOS, runtime.GOARCH)
	fmt.Printf("  临时目录: %s\n\n", os.TempDir())

	root, err := os.MkdirTemp("", "df-accept-store-")
	if err != nil {
		fmt.Println("FAIL  建临时目录失败:", err)
		return 1
	}
	defer os.RemoveAll(root)

	env := fixture(root)
	checkFootprint(env)
	checkCleanup(env)
	checkMigrate(env)
	checkPureHelpers()

	if runtime.GOOS == "windows" {
		checkRealBusyNames()
	}

	fmt.Println()
	if failures == 0 {
		fmt.Println("ACCEPT_RESULT=PASS")
		return 0
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 条不通过）\n", failures)
	return 1
}

// homeFiles 真造树用的文件（大小常量与金标同一批数字，便于对账）。
// `keep.txt` **不在** `MigrateItems` 里 —— 迁移后它必须还在（不许整目录搬空）。
var homeFiles = map[string]string{
	"sessions/run1.log": strings.Repeat("0", 10),
	"sessions/run2.log": strings.Repeat("x", 5),
	"config.toml":       "[llm]\nport = 8760\n",
	"projects/p1/a.bin": strings.Repeat("p", 64),
	"remotes.json":      "{}",
	"sessions.db":       strings.Repeat("d", 30),
	"sessions.db-wal":   "wal",
	"keep.txt":          "keep",
}

// env 一次造好的现场：真目录、真字节数、真残留、真指针位置。
type env struct {
	root     string
	home     string // 数据目录（真目录树）
	temp     string // 临时目录（真残留在里面）
	install  string // 客户端安装目录（真目录，LOCALAPPDATA 指向它）
	pointer  string // 指针文件（**临时位置**：绝不碰开发机真实的 ~/.deployfix/home.txt）
	fallback string // "默认数据目录"（展示用，真目录）
	deps     storage.Deps
}

func fixture(root string) *env {
	home := filepath.Join(root, "home")
	temp := filepath.Join(root, "temp")
	install := filepath.Join(root, "localappdata", "DeployFix")
	pointer := filepath.Join(root, "pointer", "home.txt")
	fallback := filepath.Join(root, "default-home")
	for path, text := range homeFiles {
		writeFile(filepath.Join(home, filepath.FromSlash(path)), text)
	}
	// 临时残留：两个妙手相关的 + 一个第三方的（清理不许碰它）。
	writeFile(filepath.Join(temp, "_MEI123456", "a.bin"), strings.Repeat("a", 7))
	writeFile(filepath.Join(temp, "deployfix-update-1", "b.bin"), strings.Repeat("b", 11))
	writeFile(filepath.Join(temp, "third-party", "c.bin"), "keep me")
	_ = os.MkdirAll(fallback, 0o777)
	writeFile(filepath.Join(install, "app", "DeployFix.exe"), strings.Repeat("e", 100))
	writeFile(pointer, fallback+"\n")

	deps := storage.System()
	deps.Environ = func() map[string]string {
		return map[string]string{"LOCALAPPDATA": filepath.Dir(install)}
	}
	deps.TempDir = func() string { return temp }
	deps.AppDir = func() string { return home }
	deps.HomePointer = pointer
	deps.DefaultHome = fallback
	return &env{root: root, home: home, temp: temp, install: install, pointer: pointer,
		fallback: fallback, deps: deps}
}

func checkFootprint(env *env) {
	fp := env.deps.Footprint()
	homeSize := treeSize(env.home)
	gotHome, _ := fp["home"].(string)
	check("1.1 数据目录就是那个真目录", gotHome == env.home, "home="+gotHome)

	rows := listOf(fp["rows"])
	if len(rows) != 3 {
		check("1.2 三行（data/install/temp）", false, fmt.Sprintf("rows=%d keys=%s",
			len(rows), keysOf(rows)))
		return
	}
	check("1.2 三行（data/install/temp）", true, keysOf(rows))
	data, install, temp := mapOf(rows[0]), mapOf(rows[1]), mapOf(rows[2])

	check("1.3 data 行大小 == 独立真算", intOf(data["size"]) == homeSize,
		fmt.Sprintf("footprint=%d 真算=%d", intOf(data["size"]), homeSize))
	check("1.4 install 行大小 == 独立真算", intOf(install["size"]) == treeSize(env.install),
		fmt.Sprintf("footprint=%d 真算=%d path=%v", intOf(install["size"]),
			treeSize(env.install), install["path"]))

	note, _ := data["note"].(string)
	// v0.56.191（去 AI 味）：后缀只剩「；当前约 X」—— 原来还拖半句「sessions 占大头时点
	// 「清理」前先看会话历史」，说的是这张卡上没有的按钮。
	check("1.5 note 带「；当前约 X」后缀（无条件）",
		strings.HasSuffix(note, "；当前约 "+storage.Human(homeSize)), note)

	// children：真造的两个目录（projects 64 > sessions 15）必须按大小倒序
	children := listOf(data["children"])
	order := ""
	previous := int64(1 << 62)
	ordered := true
	for _, item := range children {
		child := mapOf(item)
		size := intOf(child["size"])
		order += fmt.Sprintf("%v:%d ", child["name"], size)
		if isDir, _ := child["dir"].(bool); isDir {
			if size > previous {
				ordered = false
			}
			previous = size
		}
	}
	check("1.6 children 的目录按大小倒序", ordered && len(children) > 0, trim(order))
	check("1.7 数据目录子项都列出来了", len(children) == 7, fmt.Sprintf("children=%d", len(children)))

	junkCount := intOf(fp["junk_count"])
	junkSize := intOf(fp["junk_size"])
	check("1.8 残留数 == 真的两个（第三方不算）", junkCount == 2,
		fmt.Sprintf("junk_count=%d children=%v", junkCount, mapOf(temp)["children"]))
	check("1.9 残留总大小 == 独立真算(18)", junkSize == 18, fmt.Sprintf("junk_size=%d", junkSize))
	check("1.10 temp 行 note 说清几个残留",
		strings.HasPrefix(fmt.Sprint(temp["note"]), "2 个妙手相关残留"), trim(temp["note"]))

	// home_source：env > pointer > default（三条真判；指针文件是真写出来的）
	withEnv := env.deps
	withEnv.Environ = func() map[string]string {
		return map[string]string{"DEPLOYFIX_HOME": env.home, "LOCALAPPDATA": filepath.Dir(env.install)}
	}
	check("1.11 DEPLOYFIX_HOME 在 → env", withEnv.Footprint()["home_source"] == "env",
		fmt.Sprint(withEnv.Footprint()["home_source"]))
	check("1.12 指针文件在 → pointer", env.deps.Footprint()["home_source"] == "pointer",
		fmt.Sprintf("pointer=%s 内容=%s", env.pointer, trim(readFile(env.pointer))))
	none := env.deps
	none.HomePointer = filepath.Join(env.root, "不存在的指针.txt")
	check("1.13 什么都没 → default", none.Footprint()["home_source"] == "default",
		fmt.Sprint(none.Footprint()["home_source"]))
}

func checkCleanup(env *env) {
	junk := filepath.Join(env.temp, "_MEI123456")
	update := filepath.Join(env.temp, "deployfix-update-1")
	third := filepath.Join(env.temp, "third-party")
	const totalJunk = 18

	preview := env.deps.CleanupTemp(true)
	check("2.1 预演：报得出要删的东西", intOf(preview["freed"]) == totalJunk,
		fmt.Sprintf("freed=%d 期望=%d message=%s", intOf(preview["freed"]), totalJunk,
			preview["message"]))
	check("2.2 预演：一个都没删", exists(junk) && exists(update) && exists(third),
		fmt.Sprintf("junk=%v update=%v third=%v", existsText(junk), existsText(update),
			existsText(third)))

	busy := env.deps
	busy.BusyNames = func() map[string]string {
		return map[string]string{"_MEI123456": "DeployFix.exe pid=4321"}
	}
	result := busy.CleanupTemp(false)
	check("2.3 有进程在用 → 那一个不删、其余照删",
		len(listOf(result["skipped"])) == 1 && exists(junk) && !exists(update) &&
			intOf(result["freed"]) == 11,
		fmt.Sprintf("skipped=%v freed=%d junk=%v update=%v", result["skipped"],
			intOf(result["freed"]), existsText(junk), existsText(update)))

	result = env.deps.CleanupTemp(false)
	check("2.4 真删：残留没了、第三方还在、释放字节 == 真算",
		!exists(junk) && !exists(update) && exists(third) && intOf(result["freed"]) == 7,
		fmt.Sprintf("freed=%d removed=%d 第三方=%v message=%s", intOf(result["freed"]),
			len(listOf(result["removed"])), exists(third), result["message"]))
	again := env.deps.CleanupTemp(false)
	check("2.5 删完再清一次：0 个、0 字节", intOf(again["freed"]) == 0 && exists(third),
		again["message"])
}

func checkMigrate(env *env) {
	source := filepath.Join(env.root, "move-src")
	copyTreeFixture(source)
	baseline := treeSize(source)
	target := filepath.Join(env.root, "move-dst")
	moving := env.deps
	moving.AppDir = func() string { return source }

	// 拒绝三场景：一步不动
	plan := moving.Migrate(source, true, false)
	check("3.1 目标 == 源 → 拒绝", plan["ok"] == false, plan["message"])
	asFile := filepath.Join(env.root, "a-file.txt")
	writeFile(asFile, "x")
	plan = moving.Migrate(asFile, true, false)
	check("3.2 目标是文件 → 拒绝", plan["ok"] == false, plan["message"])
	nonEmpty := filepath.Join(env.root, "not-empty")
	writeFile(filepath.Join(nonEmpty, "已有.txt"), "别覆盖我")
	plan = moving.Migrate(nonEmpty, true, false)
	check("3.3 目标非空 → 拒绝", plan["ok"] == false && exists(filepath.Join(nonEmpty, "已有.txt")),
		plan["message"])
	check("3.4 三次拒绝后源一个字节没变", treeSize(source) == baseline && !exists(target) &&
		!exists(filepath.Join(asFile, "sessions")),
		fmt.Sprintf("源=%d 基线=%d 目标建了吗=%v", treeSize(source), baseline, exists(target)))

	preview := moving.Migrate(target, true, true)
	check("3.5 预演不建目标、不动源", preview["ok"] == true && !exists(target) &&
		treeSize(source) == baseline, preview["message"])

	// 真搬：指针文件走**真实代码路径**（`config.SetHomePointer`），但把包级变量临时指向
	// 临时位置 —— 纪律同 Python 侧「patch 模块级全局必须 finally 还原」。
	realPointer := config.HomePointer
	config.HomePointer = env.pointer
	defer func() { config.HomePointer = realPointer }()

	out := moving.Migrate(target, true, false)
	// 该搬的（`MigrateItems` 命中的）逐项都在；**不该搬的**（keep.txt）一个都不许动。
	migrated := []string{"sessions", "sessions.db", "sessions.db-wal", "config.toml",
		"remotes.json", "projects"}
	missing := []string{}
	for _, name := range migrated {
		if !exists(filepath.Join(target, name)) {
			missing = append(missing, name)
		}
	}
	check("3.6 真搬：该搬的逐项到位、不该搬的没动", out["ok"] == true && len(missing) == 0 &&
		!exists(filepath.Join(target, "keep.txt")),
		fmt.Sprintf("copied=%v 缺=%v keep.txt=%v message=%s", out["copied"], missing,
			existsText(filepath.Join(target, "keep.txt")), out["message"]))
	check("3.7 真搬：字节一致（含 sessions.db-wal；keep.txt 那 4 字节不算在内）",
		readFile(filepath.Join(target, "sessions.db-wal")) == "wal" &&
			treeSize(target) == baseline-4,
		fmt.Sprintf("目标=%d 源基线=%d wal=%q", treeSize(target), baseline,
			readFile(filepath.Join(target, "sessions.db-wal"))))
	check("3.8 move=true：源里旧项删了、无关文件留着",
		!exists(filepath.Join(source, "sessions")) && !exists(filepath.Join(source, "config.toml")) &&
			exists(filepath.Join(source, "keep.txt")),
		fmt.Sprintf("keep.txt=%v sessions=%v", existsText(filepath.Join(source, "keep.txt")),
			existsText(filepath.Join(source, "sessions"))))
	check("3.9 指针文件真的改成了新目录", trim(readFile(env.pointer)) == target,
		fmt.Sprintf("指针=%s 期望=%s", trim(readFile(env.pointer)), target))

	// move=false：源保留
	source2 := filepath.Join(env.root, "copy-src")
	copyTreeFixture(source2)
	target2 := filepath.Join(env.root, "copy-dst")
	keepSrc := env.deps
	keepSrc.AppDir = func() string { return source2 }
	out = keepSrc.Migrate(target2, false, false)
	check("3.10 move=false：复制了但源保留",
		out["ok"] == true && exists(filepath.Join(source2, "sessions.db")) &&
			exists(filepath.Join(target2, "sessions.db")) && readFile(env.pointer) != "" &&
			trim(readFile(env.pointer)) == target2,
		fmt.Sprintf("ok=%v 源在=%v 目标在=%v 指针=%s", out["ok"],
			existsText(filepath.Join(source2, "sessions.db")),
			existsText(filepath.Join(target2, "sessions.db")), trim(readFile(env.pointer))))
}

// copyTreeFixture 造一份可搬的数据目录（与 `homeFiles` 同形）。
func copyTreeFixture(dir string) {
	for path, text := range homeFiles {
		writeFile(filepath.Join(dir, filepath.FromSlash(path)), text)
	}
}

func checkPureHelpers() {
	cases := []struct {
		size int64
		want string
	}{{0, "0 B"}, {1023, "1023 B"}, {1024, "1 KB"}, {1536, "2 KB"},
		{5368709120, "5 GB"}}
	bad := ""
	for _, item := range cases {
		if got := storage.Human(item.size); got != item.want {
			bad += fmt.Sprintf("%d→%s(期望%s) ", item.size, got, item.want)
		}
	}
	check("4.1 Human 真机抽样", bad == "", "bad="+bad)

	// JunkDirs 真机：只认 `_MEI*` / `deployfix-*`
	dir := filepath.Join(os.TempDir(), "df-accept-junk")
	_ = os.RemoveAll(dir)
	writeFile(filepath.Join(dir, "_MEI9", "a"), "a")
	writeFile(filepath.Join(dir, "deployfix-x", "b"), "b")
	writeFile(filepath.Join(dir, "other", "c"), "c")
	found := storage.JunkDirs(dir)
	check("4.2 JunkDirs 真机只认妙手残留", len(found) == 2,
		fmt.Sprintf("found=%v", shortPaths(found)))
	_ = os.RemoveAll(dir)
}

// checkRealBusyNames 真问一次 CIM（"哪些残留正在被进程使用"）。
func checkRealBusyNames() {
	busy := storage.System().BusyNames()
	if reason, failed := busy["*"]; failed {
		warn("5.1 Windows：查不到占用进程（保守不删）", "原因="+reason)
		return
	}
	check("5.1 Windows：真问了一次 CIM（链路通）", true,
		fmt.Sprintf("命中 %d 个妙手残留占用", len(busy)))
}

// ── 小工具 ───────────────────────────────────────────────────────────────────

func writeFile(path, text string) {
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
		fmt.Println("FAIL  建目录失败:", path, err)
		os.Exit(1)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		fmt.Println("FAIL  写文件失败:", path, err)
		os.Exit(1)
	}
}

func readFile(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(raw)
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func existsText(path string) string {
	if exists(path) {
		return "在"
	}
	return "不在"
}

// treeSize 本程序自己走一遍目录（**独立真算**：不复用被测代码的 DirSize）。
func treeSize(path string) int64 {
	total := int64(0)
	_ = filepath.Walk(path, func(_ string, info os.FileInfo, err error) error {
		if err != nil || info == nil || info.IsDir() {
			return nil
		}
		total += info.Size()
		return nil
	})
	return total
}

func intOf(value any) int64 {
	switch item := value.(type) {
	case int:
		return int64(item)
	case int64:
		return item
	case float64:
		return int64(item)
	}
	return -1
}

func listOf(value any) []any {
	if items, ok := value.([]any); ok {
		return items
	}
	return nil
}

func mapOf(value any) map[string]any {
	if item, ok := value.(map[string]any); ok {
		return item
	}
	return map[string]any{}
}

func keysOf(rows []any) string {
	out := []string{}
	for _, row := range rows {
		out = append(out, fmt.Sprint(mapOf(row)["key"]))
	}
	return strings.Join(out, ",")
}

func shortPaths(paths []string) []string {
	out := []string{}
	for _, path := range paths {
		out = append(out, filepath.Base(path))
	}
	return out
}

func check(name string, ok bool, evidence any) {
	if ok {
		fmt.Printf("PASS  %s — %s\n", name, trim(evidence))
		return
	}
	failures++
	fmt.Printf("FAIL  %s — %s\n", name, trim(evidence))
}

// warn 不计入失败（PLAYBOOK §2.3），但必须带证据。
func warn(name string, evidence any) {
	fmt.Printf("WARN  %s — %s\n", name, trim(evidence))
}

func trim(value any) string {
	joined := strings.Join(strings.Fields(strings.ReplaceAll(fmt.Sprint(value), "\n", " ")), " ")
	if len([]rune(joined)) > 200 {
		return string([]rune(joined)[:200]) + "…"
	}
	return joined
}
