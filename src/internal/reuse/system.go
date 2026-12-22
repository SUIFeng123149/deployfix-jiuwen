package reuse

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"deployfix/src/internal/gateenv"
	"deployfix/src/internal/proc"
)

// 生产装配 —— 把 `Deps` 的三个注入点接上**真实现**（照 `internal/compose` / `internal/intake`
// 的模式：装配集中在一处 + `Require()` 逐项点名 + 守卫单测）。
//
// # 安全闸门（用户明令，违反 = 这一轮白干）
//
// 探测 git 事实要**真起子进程**（`git -C <root> rev-parse …`）→ 生产的 `Runner` 挂
// `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS`（默认关着）。闸门在**生产原语**上（docs §10.4 第 108 条），
// 关着时回 `ErrSubprocessGateClosed`，调用方（`runGit`）**照参考实现**折成 `(-1, "")`
// —— 于是本机表现得像"没装 git"：`git_facts` 给 `present=False`、`problem="不是 git 仓库
// （或 git 不可用）"`（参考实现在 git 不可用的机器上给的就是这一条），复用结论为空。
// 落痕哨兵 `ExternalCalls()` 断言关着时恒为 0。
//
// **一处例外**：`internal/intake.PrepareProject` 的 `dest_dir` 分支在"判定不了"时会变成
// 用户可见的拒绝 —— 那一处进门第一步就查闸门、回 `ErrReuseGateClosed`（见包注释）。

// SystemOptions 生产装配里"由调用方决定"的部分。
type SystemOptions struct {
	// FS 只读文件系统面（nil → 真文件系统）。
	FS FS
	// Runner git 子进程（nil → 走 `internal/proc`，**挂闸门**）。
	Runner RunFunc
	// GateEnv 读闸门环境（nil → `os.Getenv`）。单测/验收传"全空"以**只跑闸门关着的那条路**。
	GateEnv func(string) string
}

// System 是**生产用**的 `Deps`。
func System(opts SystemOptions) Deps {
	filesystem := opts.FS
	if filesystem == nil {
		filesystem = SystemFS{}
	}
	runner := opts.Runner
	if runner == nil {
		runner = systemRunner(envOrOS(opts.GateEnv))
	}
	gateEnv := opts.GateEnv
	if gateEnv == nil {
		gateEnv = os.Getenv
	}
	return Deps{FS: filesystem, Runner: runner, GateEnv: gateEnv}.Require()
}

// envOrOS 生产用的 GateEnv（`nil` → `os.Getenv`）。
func envOrOS(getenv func(string) string) func(string) string {
	if getenv == nil {
		return os.Getenv
	}
	return getenv
}

// systemRunner 是 `Runner` 的生产实现（`git -C <root> …`）。
//
// 复刻参考实现的 `_run`：`subprocess.run(argv, cwd=…, capture_output=True, text=True,
// errors="replace", timeout=…, check=False)` → `(returncode, stdout或"")`；
// 非零退出**不算错**（`check=False`），调用方自己看 rc。
func systemRunner(getenv func(string) string) RunFunc {
	return func(argv []string, cwd string, timeout time.Duration) (int, string, error) {
		if !gateenv.On(getenv, EnvAllowSubprocess) {
			return -1, "", ErrSubprocessGateClosed
		}
		externalCalls.Add(1) // 落痕哨兵：**真起子进程**才算一次外部原语
		result, err := proc.RunText(argv, proc.Options{Dir: cwd, Timeout: timeout})
		if err != nil {
			return -1, "", err
		}
		return result.ReturnCode, result.Stdout, nil
	}
}

// SystemFS 是"读这台机器"的真实现（**只读**：没有写方法）。
type SystemFS struct{}

// ExpandUser = `Path(p).expanduser()`（真 HOME）。
func (SystemFS) ExpandUser(path string) string { return expandUser(path) }

// IsDir = `Path(p).is_dir()`。
func (SystemFS) IsDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// IsFile = `Path(p).is_file()`。
func (SystemFS) IsFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// ListDir = `Path(p).iterdir()`（返回完整路径；顺序 = 文件系统顺序）。
func (SystemFS) ListDir(path string) ([]string, error) {
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		out = append(out, filepath.Join(path, entry.Name()))
	}
	return out, nil
}

// Glob = `Path(p).glob(pattern)`（只一层；`*` **匹配隐藏文件** —— pathlib 语义）。
func (SystemFS) Glob(base string, pattern string) []string {
	entries, err := os.ReadDir(base)
	if err != nil {
		return nil
	}
	out := []string{}
	for _, entry := range entries {
		if matched, err := filepath.Match(pattern, entry.Name()); err == nil && matched {
			out = append(out, filepath.Join(base, entry.Name()))
		}
	}
	return out
}

// ScanDir = `os.scandir(p)`：`is_dir(follow_symlinks=False)` / `is_file(follow_symlinks=False)`。
//
// 目录项类型未知（DT_UNKNOWN 的文件系统）时 Go 的 `DirEntry.Type()` 给 0 —— 那时
// `IsDir`/`IsFile` 都为假，与参考实现的 `entry.is_dir(...)` 会去 stat 一次**略有不同**
// （登记在 docs：只影响 DT_UNKNOWN 的文件系统，ext4/NTFS 都不是）。
func (SystemFS) ScanDir(path string) ([]DirEntry, error) {
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, err
	}
	out := make([]DirEntry, 0, len(entries))
	for _, entry := range entries {
		kind := entry.Type()
		isDir := kind.IsDir()
		isFile := kind.IsRegular()
		if kind == 0 { // DT_UNKNOWN：退一步问一次 stat（不跟随符号链接）
			if info, err := os.Lstat(filepath.Join(path, entry.Name())); err == nil {
				isDir, isFile = info.IsDir(), info.Mode().IsRegular()
			}
		}
		out = append(out, DirEntry{Name: entry.Name(),
			Path: filepath.Join(path, entry.Name()), IsDir: isDir, IsFile: isFile})
	}
	return out, nil
}

// ReadText = `Path(p).read_text(encoding="utf-8", errors="replace")`。
//
// `errors="replace"` 对应 `strings.ToValidUTF8(s, "\uFFFD")`（非法字节替成 U+FFFD，
// 与 `internal/intake` 的 `errors="ignore"` **不同** —— 各按参考实现照抄）。
func (SystemFS) ReadText(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return strings.ToValidUTF8(string(data), "\uFFFD"), nil
}

// Stat = `Path(p).stat()`。
func (SystemFS) Stat(path string) (Stat, error) {
	info, err := os.Stat(path)
	if err != nil {
		return Stat{}, err
	}
	return Stat{MTime: float64(info.ModTime().UnixNano()) / 1e9, Size: info.Size()}, nil
}

// expandUser 复刻 `Path(p).expanduser()`：只处理 `~` / `~/…` 两种开头（与 pathlib 一致：
// `~user` 在 POSIX 上要查 passwd 才认，参考实现走的是 pathlib → 这里用 shellenv 的同一口径）。
func expandUser(path string) string {
	if path == "~" {
		return homeDir()
	}
	if strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		return filepath.Join(homeDir(), path[2:])
	}
	return path
}

// homeDir 取本机 HOME（Windows 上 USERPROFILE）。
func homeDir() string {
	if home := os.Getenv("HOME"); home != "" {
		return home
	}
	return os.Getenv("USERPROFILE")
}
