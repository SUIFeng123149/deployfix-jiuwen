package storage

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"deployfix/src/internal/config"
	"deployfix/src/internal/proc"
)

// MigrateItems 数据目录里需要搬走的东西（顺序无所谓；`home.txt` 指针不在数据目录里）。
var MigrateItems = []string{"sessions", "sessions.db", "config.toml", "remotes.json",
	"deployed.json", "procs.json", "projects", "kb", "keys", "secrets", "tools", "engine",
	"deploy-logs", "backup"}

// Deps 这一层的注入点（生产用 `System()`）。
type Deps struct {
	// Environ 当前环境（`os.environ`；`LOCALAPPDATA` 与 `DEPLOYFIX_HOME` 从这里读）。
	Environ func() map[string]string
	// TempDir 系统临时目录（`tempfile.gettempdir()`）。
	TempDir func() string
	// BusyNames 哪些残留正被进程使用（Windows 用 CIM 看命令行/可执行路径；其它平台空表）。
	BusyNames func() map[string]string
	// SetHomePointer 改数据目录指针（成功后才会调用）。
	SetHomePointer func(target string) error
	AppDir         func() string
	// HomePointer / DefaultHome 指针文件与默认数据目录（展示用）。
	HomePointer string
	DefaultHome string
}

// System 生产用注入点。
func System() Deps {
	return Deps{Environ: environMap, TempDir: os.TempDir, BusyNames: systemBusyNames,
		SetHomePointer: func(target string) error {
			_, err := config.SetHomePointer(target)
			return err
		}}
}

func (d Deps) environ() map[string]string {
	if d.Environ == nil {
		return environMap()
	}
	return d.Environ()
}

func (d Deps) tempDir() string {
	if d.TempDir == nil {
		return os.TempDir()
	}
	return d.TempDir()
}

func (d Deps) busyNames() map[string]string {
	if d.BusyNames == nil {
		return systemBusyNames()
	}
	return d.BusyNames()
}

func (d Deps) appDir() string {
	if d.AppDir != nil {
		return d.AppDir()
	}
	return config.AppDirOf(d.environ())
}

func (d Deps) homePointer() string {
	if d.HomePointer != "" {
		return d.HomePointer
	}
	return config.HomePointer
}

func (d Deps) defaultHome() string {
	if d.DefaultHome != "" {
		return d.DefaultHome
	}
	return config.DefaultHome
}

func (d Deps) setHomePointer(target string) error {
	if d.SetHomePointer == nil {
		_, err := config.SetHomePointer(target)
		return err
	}
	return d.SetHomePointer(target)
}

func environMap() map[string]string {
	out := map[string]string{}
	for _, item := range os.Environ() {
		if name, value, found := strings.Cut(item, "="); found {
			out[name] = value
		}
	}
	return out
}

func DirSize(path string) int64 {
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

func Human(size int64) string {
	units := []string{"B", "KB", "MB", "GB"}
	value := float64(size)
	for _, unit := range units {
		if value < 1024 || unit == "GB" {
			return fmt.Sprintf("%.0f %s", value, unit)
		}
		value = value / 1024
	}
	return fmt.Sprintf("%.0f GB", value)
}

// InstallRoot 客户端安装根（装好的产物在哪；源码态跑时可能不存在）。
func InstallRoot(environ map[string]string) string {
	if local := environ["LOCALAPPDATA"]; local != "" {
		return filepath.Join(local, "DeployFix")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join("~", "Library", "Application Support", "DeployFix")
	}
	return filepath.Join(home, "Library", "Application Support", "DeployFix")
}

// JunkDirs 妙手相关的临时残留候选（`_MEI*` + `deployfix-*`）。
func JunkDirs(tempDir string) []string {
	entries, err := os.ReadDir(tempDir)
	if err != nil {
		return []string{}
	}
	out := []string{}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		if strings.HasPrefix(entry.Name(), "_MEI") || strings.HasPrefix(entry.Name(), "deployfix-") {
			out = append(out, filepath.Join(tempDir, entry.Name()))
		}
	}
	sort.Strings(out)
	return out
}

// systemBusyNames 哪些残留正被进程使用（Windows 走 CIM；其它平台返回空表）。
func systemBusyNames() map[string]string {
	if runtime.GOOS != "windows" {
		return map[string]string{}
	}
	result, err := proc.RunText([]string{"powershell.exe", "-NoProfile", "-NonInteractive",
		"-Command", "Get-CimInstance Win32_Process | Select-Object ProcessId,Name,ExecutablePath," +
			"CommandLine | ConvertTo-Json -Compress"}, proc.Options{Timeout: 90 * time.Second})
	if err != nil && result == nil {
		return map[string]string{"*": "占用检查失败"}
	}
	text := ""
	if result != nil {
		text = result.Stdout
	}
	return busyNamesFromCIM(text)
}

func ParseBusyNames(cimText string) map[string]string { return busyNamesFromCIM(cimText) }

// busyNamesFromCIM 解析 CIM JSON（`ParseBusyNames` 的内部实现）。
func busyNamesFromCIM(text string) map[string]string {
	items, err := parseCIMItems(text)
	if err != nil {
		return map[string]string{"*": "占用检查失败"}
	}
	out := map[string]string{}
	for _, item := range items {
		blob := asString(item["ExecutablePath"]) + " " + asString(item["CommandLine"])
		for _, part := range strings.Split(strings.ReplaceAll(blob, "\"", " "), "\\") {
			name := strings.TrimSpace(part)
			if strings.HasPrefix(name, "_MEI") || strings.HasPrefix(name, "deployfix-") {
				out[name] = fmt.Sprintf("%v pid=%v", item["Name"], item["ProcessId"])
			}
		}
	}
	return out
}

// Footprint 所有"落盘位置"的清单（现算大小 + 谁写的 + 能不能改）。
func (d Deps) Footprint() map[string]any {
	environ := d.environ()
	home := d.appDir()
	rows := []any{}

	children := []any{}
	if entries, err := os.ReadDir(home); err == nil {
		type pair struct {
			name  string
			size  int64
			isDir bool
		}
		items := []pair{}
		for _, entry := range entries {
			path := filepath.Join(home, entry.Name())
			if entry.IsDir() {
				items = append(items, pair{entry.Name(), DirSize(path), true})
				continue
			}
			info, err := entry.Info()
			if err != nil {
				continue
			}
			items = append(items, pair{entry.Name(), info.Size(), false})
		}
		// 目录按大小倒序（`sorted(..., key=lambda p: -size if is_dir else 0)`：非目录恒为 0）
		sort.SliceStable(items, func(i, j int) bool {
			left, right := int64(0), int64(0)
			if items[i].isDir {
				left = items[i].size
			}
			if items[j].isDir {
				right = items[j].size
			}
			return left > right
		})
		for _, item := range items {
			children = append(children, map[string]any{"name": item.name, "size": item.size,
				"human": Human(item.size), "dir": item.isDir})
		}
	}
	if len(children) > 12 {
		children = children[:12]
	}
	homeSize := DirSize(home)
	rows = append(rows, map[string]any{
		"key": "data", "title": "引擎数据目录（可改）", "path": home,
		"size": homeSize, "children": children,
		"writable": true, "kind": "ours",
		"note": "会话日志、克隆的项目、知识库都在这里，长期增长就是它",
	})
	if info, err := os.Stat(InstallRoot(environ)); err == nil && info.IsDir() {
		install := InstallRoot(environ)
		rows = append(rows, map[string]any{
			"key": "install", "title": "客户端安装目录", "path": install,
			"size": DirSize(install), "children": []any{}, "writable": false, "kind": "ours",
			"note": "客户端本体，跟着安装位置走。",
		})
	}
	tempDir := d.tempDir()
	junk := JunkDirs(tempDir)
	junkSize := int64(0)
	junkChildren := []any{}
	for _, path := range junk {
		size := DirSize(path)
		junkSize += size
		junkChildren = append(junkChildren, map[string]any{"name": filepath.Base(path),
			"size": size, "human": Human(size), "dir": true})
	}
	if len(junkChildren) > 12 {
		junkChildren = junkChildren[:12]
	}
	rows = append(rows, map[string]any{
		"key": "temp", "title": "临时残留（可清）", "path": tempDir,
		"size": junkSize, "children": junkChildren,
		"writable": false, "kind": "junk",
		"note": fmt.Sprintf("%d 个妙手相关残留：安装器被强杀时留下的解包目录、更新 staging。",
			len(junk)),
	})

	data := rows[0].(map[string]any)
	data["note"] = asString(data["note"]) + "；当前约 " + Human(homeSize)

	source := "default"
	if strings.TrimSpace(environ["DEPLOYFIX_HOME"]) != "" {
		source = "env"
	} else if pathExists(d.homePointer()) {
		source = "pointer"
	}
	return map[string]any{
		"home": home, "home_source": source,
		"pointer": d.homePointer(), "default_home": d.defaultHome(),
		"rows": rows, "junk_count": len(junk), "junk_size": junkSize,
	}
}

func (d Deps) CleanupTemp(dryRun bool) map[string]any {
	busy := d.busyNames()
	freed := int64(0)
	removed := []any{}
	skipped := []any{}
	for _, path := range JunkDirs(d.tempDir()) {
		size := DirSize(path)
		name := filepath.Base(path)
		blocked := false
		for busyName := range busy {
			if name == busyName || strings.Contains(name, busyName) {
				blocked = true
				break
			}
		}
		if blocked {
			why := busy[name]
			if why == "" {
				why = "?"
			}
			skipped = append(skipped, map[string]any{"name": name, "size": size,
				"why": fmt.Sprintf("有进程在用（%s）", why)})
			continue
		}
		if dryRun {
			removed = append(removed, map[string]any{"name": name, "size": size})
			freed += size
			continue
		}
		if err := os.RemoveAll(path); err != nil {
			skipped = append(skipped, map[string]any{"name": name, "size": size,
				"why": fmt.Sprintf("%s: %v", errorKind(err), err)})
			continue
		}
		freed += size
		removed = append(removed, map[string]any{"name": name, "size": size})
	}
	message := fmt.Sprintf("%s清理 %d 个残留，释放 %s", prefixIf(dryRun, "（预演）"),
		len(removed), Human(freed))
	if len(skipped) > 0 {
		message += fmt.Sprintf("；%d 个没删（有进程在用/权限不足）", len(skipped))
	}
	return map[string]any{"ok": true, "freed": freed, "freed_human": Human(freed),
		"removed": removed, "skipped": skipped, "dry_run": dryRun, "message": message}
}

func (d Deps) Migrate(target string, move, dryRun bool) map[string]any {
	src := d.appDir()
	if strings.TrimSpace(target) == "" {
		return map[string]any{"ok": false, "message": "没给目标目录"}
	}
	dst := expandUser(target)
	if resolved, err := filepath.Abs(src); err == nil {
		src = resolved
	}
	if resolved, err := filepath.Abs(dst); err == nil {
		dst = resolved
	}
	if src == dst {
		return map[string]any{"ok": false, "message": "目标就是当前数据目录：" + src}
	}
	if info, err := os.Stat(dst); err == nil && !info.IsDir() {
		return map[string]any{"ok": false, "message": "目标是个文件，不是目录：" + dst}
	} else if err == nil {
		if entries, err := os.ReadDir(dst); err == nil && len(entries) > 0 {
			return map[string]any{"ok": false, "message": "目标目录非空（怕覆盖你的东西）：" + dst +
				" —— 换一个空目录或新目录"}
		}
	}
	items := []string{}
	for _, name := range MigrateItems {
		if pathExists(filepath.Join(src, name)) {
			items = append(items, name)
		}
	}
	plan := map[string]any{"source": src, "target": dst, "items": items, "move": move,
		"dry_run": dryRun}
	if dryRun {
		out := map[string]any{"ok": true, "message": fmt.Sprintf("预演：会把 %d 项从 %s 搬到 %s",
			len(items), src, dst)}
		for key, value := range plan {
			out[key] = value
		}
		return out
	}

	copied := []string{}
	if err := os.MkdirAll(dst, 0o777); err != nil {
		out := map[string]any{"ok": false, "message": fmt.Sprintf("迁移失败（没有改动原数据）：%s",
			errorKind(err)+": "+err.Error())}
		for key, value := range plan {
			out[key] = value
		}
		return out
	}
	failed := ""
	for _, name := range items {
		origin := filepath.Join(src, name)
		dest := filepath.Join(dst, name)
		var err error
		if info, statErr := os.Stat(origin); statErr == nil && info.IsDir() {
			err = copyTree(origin, dest)
		} else {
			err = copyFile(origin, dest)
		}
		if err != nil {
			failed = errorKind(err) + ": " + err.Error()
			break
		}
		copied = append(copied, name)
	}
	if failed == "" {
		missing := []string{}
		for _, name := range items {
			if !pathExists(filepath.Join(dst, name)) {
				missing = append(missing, name)
			}
		}
		if len(missing) > 0 {
			failed = fmt.Sprintf("RuntimeError: 复制后校验失败，缺：%v", missing)
		}
	}
	if failed != "" {
		_ = os.RemoveAll(dst) // 失败一步不动：目标清掉、原数据没碰
		out := map[string]any{"ok": false,
			"message": "迁移失败（没有改动原数据）：" + failed}
		for key, value := range plan {
			out[key] = value
		}
		return out
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		side := filepath.Join(src, "sessions.db"+suffix)
		if pathExists(side) {
			_ = copyFile(side, filepath.Join(dst, "sessions.db"+suffix))
		}
	}

	if err := d.setHomePointer(dst); err != nil {
		_ = os.RemoveAll(dst)
		out := map[string]any{"ok": false, "message": "迁移失败（没有改动原数据）：" +
			errorKind(err) + ": " + err.Error()}
		for key, value := range plan {
			out[key] = value
		}
		return out
	}
	removedOld := false
	if move {
		for _, name := range MigrateItems {
			origin := filepath.Join(src, name)
			if info, err := os.Stat(origin); err == nil {
				if info.IsDir() {
					_ = os.RemoveAll(origin)
				} else {
					_ = os.Remove(origin)
				}
			}
		}
		removedOld = true
	}
	suffix := "，旧数据保留（move=false）"
	if removedOld {
		suffix = "，旧数据已删除"
	}
	out := map[string]any{"ok": true, "copied": copied, "old_removed": removedOld,
		"message": fmt.Sprintf("已把 %d 项迁到 %s%s；**需要重启引擎/客户端**才会用新位置"+
			"（当前进程仍指向旧目录）。", len(copied), dst, suffix)}
	for key, value := range plan {
		out[key] = value
	}
	return out
}

// ── 小工具 ───────────────────────────────────────────────────────────────────

func prefixIf(condition bool, text string) string {
	if condition {
		return text
	}
	return ""
}

func pathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func expandUser(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err == nil && home != "" {
			return filepath.Join(home, strings.TrimPrefix(strings.TrimPrefix(path, "~"), "/"))
		}
	}
	return path
}

func copyFile(origin, dest string) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o777); err != nil {
		return err
	}
	source, err := os.Open(origin)
	if err != nil {
		return err
	}
	defer source.Close()
	target, err := os.Create(dest)
	if err != nil {
		return err
	}
	defer target.Close()
	if _, err := io.Copy(target, source); err != nil {
		return err
	}
	return target.Sync()
}

func copyTree(origin, dest string) error {
	_ = os.MkdirAll(dest, 0o777)
	entries, err := os.ReadDir(origin)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		src := filepath.Join(origin, entry.Name())
		dst := filepath.Join(dest, entry.Name())
		if entry.IsDir() {
			if err := copyTree(src, dst); err != nil {
				return err
			}
			continue
		}
		if err := copyFile(src, dst); err != nil {
			return err
		}
	}
	return nil
}
