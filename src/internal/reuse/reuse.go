// Package reuse 是 `intake/reuse.py`（721 行，v0.56.49）的 Go 实现：
// **跨会话复用 / 增量部署 + 环境经验沉淀**。
//
// 用户现场（v0.56.47 的会话分析）：同一个项目被重复部署 2~3 次，每次都把已经做过的事
// 再做一遍 —— `git clone`（目录还在、git 还干净）、`mvn package`（`target/*.jar` 比源码新）、
// `npm install`（`node_modules` 里 2320 个包）。结果是 40~50 条命令、7~11 次失败、
// 78~87 轮迭代。另外每条会话都要**重新发现**同一批环境事实（JDK21 的 `JAVA_HOME`、
// Node22 需要的 `NODE_OPTIONS=--openssl-legacy-provider`），又各花 5~10 轮。
//
// 本包只做两件事，**都不改任何东西**（纯探测 + 纯建议）：
//
//   - `Inspect(root, …)`：把"上次的成果还在不在"查清楚 —— git 状态、构建产物与源码的新旧、
//     依赖目录是否已装、登记表里上次会话留下的启动命令/端口/**环境补丁**；
//   - `Render(report)`：渲染成会话上下文块（由 `deploy_options.requirements_block()` 合并进
//     首条消息），让 Agent **先看复用事实再动手**。
//
// 纪律（与工作区铁律一致）：探测一律**只读**，失败一律**降级为空** —— 探测不出事实时
// 不许猜（宁可让 Agent 按老办法全量走一遍）。所以本包**没有**任何写盘/写登记表的路径。
//
// # 安全闸门（用户明令，违反 = 这一轮白干）
//
// 探测 git 事实要**真起子进程**（`git -C <root> rev-parse …`）。子进程这一档挂显式闸门、默认关着
// （`DECISIONS` **D51**：2026-09-19 那次事故当时本机 WSL 是 mirrored 网络模式，2026-09-22 用户已切 NAT；
// 闸门是**政策**，不随环境模式放开）：
//
//	DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS=1   真起 git 子进程
//
// 闸门挂在**生产原语**上（`System` 装配出来的 `Runner`），不是挂在业务分支上
// （docs §10.4 第 108 条）。关着时 `Runner` 回 `ErrSubprocessGateClosed`，而调用方
// （`runGit`）**照参考实现**把"命令起不来"折成 `(-1, "")` —— 与参考实现在"git 不可用"的
// 机器上同结果（`problem = "不是 git 仓库（或 git 不可用）"`）；也就是说闸门关着时
// **本机表现得像没装 git**（探测降级为空、复用结论为空），而不是给出"没有可复用的成果"之外的
// 任何假结论。闸门状态另有 `GateClosedProbe()` 如实回答。
//
// **一处例外**（`internal/intake.PrepareProject` 的 `dest_dir` 分支）：那里"判定不了"
// 会直接变成一个**用户看得见的拒绝**（"已存在且非空"）—— 所以那一处**进门第一步**就查闸门、
// 回点名闸门的错误（`ErrReuseGateClosed`），不把"判定不了"伪装成"不是同一个仓库"。
package reuse

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"deployfix/src/internal/gateenv"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

// ── 扫描预算（探测必须便宜：部署前确认卡上就要跑一次，不能让用户等）──────────────
const (
	// WalkFileCap 源码走查最多看这么多文件（够了：只看"最新时间戳"）。
	WalkFileCap = 6000
	// BaseDirCap 只看根 + 最多 12 个一级子目录（monorepo 够用）。
	BaseDirCap = 12
	// ScriptFileCap 环境补丁扫描：最多 40 个脚本。
	ScriptFileCap = 40
	// ScriptBytesCap 单个脚本最多读 64KB。
	ScriptBytesCap = 64 * 1024
	// CommandCap 会话命令最多看 400 条。
	CommandCap = 400
)

// EnvAllowSubprocess 是**真起 git 子进程**的闸门。
//
// 与 `internal/intake` 的 `EnvAllowSubprocess` 是**同一个环境变量**（同一道闸门）；
// 两处各自有一份常量是为了让"哪一层会起进程"在两侧都 grep 得到
// （`internal/intake` 的装配守卫盯着这两个字符串不许漂）。
const EnvAllowSubprocess = "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS"

// ErrSubprocessGateClosed 闸门关着时生产 `Runner` 交回的 error（见包注释）。
var ErrSubprocessGateClosed = errors.New(
	"git 探测未进行（闸门未开：" + EnvAllowSubprocess + "=1 —— 真起子进程见 " +
		"docs/dev/go-architecture.md §10.4 第 55 条）")

// ErrReuseGateClosed 是"判定不了是不是同一个仓库"时的**响亮回答**（`PrepareProject` 用）。
//
// 为什么单独一条：参考实现在那里只有两个结局（同源 → 复用；否则 → `FileExistsError`）。
// 闸门关着时我们**两样都不知道**，把"不知道"折成"不是同一个仓库"会直接骗用户
// （他会看到"该目录已存在且非空"），所以这里点名闸门如实说"判定不了"
// （docs §10.4 第 72/75 条）。
var ErrReuseGateClosed = errors.New(
	"无法判定该目录里的克隆是不是同一个仓库（闸门未开：" + EnvAllowSubprocess + "=1；" +
		"关着时不猜 —— 猜错要么复用了别人的仓库、要么把同源克隆拦下来）")

// ── 常量表（与参考实现逐字）──────────────────────────────────────────────────

// PruneDirs 走查源码时**跳过**的目录（都是产物/依赖/缓存，进了就白花时间）。
var PruneDirs = map[string]bool{
	".git": true, "node_modules": true, ".venv": true, "venv": true, "__pycache__": true,
	".gradle": true, ".mvn": true, ".idea": true, ".vscode": true, ".next": true, ".nuxt": true,
	"target": true, "build": true, "dist": true, "out": true, "bin": true, "obj": true,
	".pytest_cache": true, ".mypy_cache": true, ".ruff_cache": true, "coverage": true,
	".tox": true, ".eggs": true, "site-packages": true, ".cache": true, ".terraform": true,
	".deployfix": true,
}

// SrcExt 算"源码"的扩展名（与 `_SRC_EXT` 逐字）。
var SrcExt = map[string]bool{
	".java": true, ".kt": true, ".kts": true, ".scala": true, ".groovy": true, ".xml": true,
	".yml": true, ".yaml": true, ".properties": true, ".ts": true, ".tsx": true, ".js": true,
	".jsx": true, ".mjs": true, ".cjs": true, ".vue": true, ".svelte": true, ".html": true,
	".css": true, ".scss": true, ".less": true, ".py": true, ".go": true, ".rs": true,
	".c": true, ".cc": true, ".cpp": true, ".h": true, ".hpp": true, ".cs": true, ".php": true,
	".rb": true, ".sql": true, ".gradle": true, ".proto": true, ".tf": true,
}

// BuildFiles 算"构建清单"的文件名（**小写**比较）。
//
// **照抄一处参考实现的死条目**：`_BUILD_FILES` 里写的是 `"Cargo.toml"`（大写 C），
// 而查表前 `name = entry.name.lower()` —— 于是这一条**永远不会命中**（Rust 项目的
// `Cargo.toml` 不被当"构建清单"）。Go 侧逐字照抄这个常量（常量表是契约，见 §10.4 第 103 条），
// 不"顺手修好"：修了会让 `_walk_newest_source` 的判据与参考实现分道扬镳。
var BuildFiles = map[string]bool{
	"pom.xml": true, "build.gradle": true, "build.gradle.kts": true, "settings.gradle": true,
	"settings.gradle.kts": true, "package.json": true, "requirements.txt": true,
	"pyproject.toml": true, "go.mod": true, "Cargo.toml": true, "dockerfile": true,
	"makefile": true, "cmakelists.txt": true,
}

// 构建产物：按工程类型找（非递归，只找常见位置）。
var (
	jarSkip       = []string{"-sources.jar", "-javadoc.jar", "-tests.jar", "-test-sources.jar"}
	jarSkipPrefix = []string{"original-"}
)

// EnvKeys 只认"工具链/运行时"这类**跨会话有效**的环境变量键。
//
// 不收代理（HTTP_PROXY 之类按网络环境变，妙手自己有代理通道）、不收业务密钥
// （`secrets_store` 管，且铁律：密钥永不落盘到登记表）。
var EnvKeys = map[string]bool{
	"JAVA_HOME": true, "JDK_HOME": true, "JRE_HOME": true, "JAVA_TOOL_OPTIONS": true,
	"_JAVA_OPTIONS": true, "MAVEN_HOME": true, "MAVEN_OPTS": true, "GRADLE_HOME": true,
	"GRADLE_USER_HOME": true, "GRADLE_OPTS": true, "CLASSPATH": true, "ANT_HOME": true,
	"CATALINA_HOME": true, "NODE_HOME": true, "NODE_PATH": true, "NODE_ENV": true,
	"NODE_OPTIONS": true, "NVM_DIR": true, "NPM_CONFIG_REGISTRY": true,
	"NPM_CONFIG_PREFIX": true, "NPM_CONFIG_CACHE": true, "NPM_CONFIG_JOBS": true,
	"PYTHONPATH": true, "VIRTUAL_ENV": true, "PIP_INDEX_URL": true, "PYTHONIOENCODING": true,
	"PIP_TARGET": true, "GOROOT": true, "GOPATH": true, "GOPROXY": true, "GOFLAGS": true,
	"CGO_ENABLED": true, "CARGO_HOME": true, "RUSTUP_HOME": true, "DOTNET_ROOT": true,
	"ASPNETCORE_URLS": true, "DOTNET_CLI_TELEMETRY_OPTOUT": true, "HADOOP_HOME": true,
	"SPARK_HOME": true, "FLINK_HOME": true, "SCALA_HOME": true, "ANDROID_HOME": true,
	"LANG": true, "LC_ALL": true, "TZ": true, "KAFKA_HOME": true, "ZOOKEEPER_HOME": true,
}

// EnvPrefixes 前缀白名单。
var EnvPrefixes = []string{"NPM_CONFIG_", "YARN_", "PNPM_"}

// envKeyTools `*_HOME` / `*_OPTS` 必须带工具名（避免把 USERPROFILE 之类收进来）。
var envKeyTools = []string{"JAVA", "JDK", "JRE", "NODE", "MAVEN", "GRADLE", "GO", "PY", "RUST",
	"DOTNET", "SCALA", "ANDROID", "HADOOP", "SPARK", "FLINK", "KAFKA", "PHP", "RUBY"}

// ScriptGlobs / ScriptDirs 环境补丁扫描的脚本范围。
var (
	ScriptGlobs = []string{"*.cmd", "*.bat", "*.ps1", "*.sh"}
	ScriptDirs  = []string{".deploy", ".deployfix", "scripts", "script", "bin", "deploy", "tools",
		"ops", "dev", "backend", "server", "frontend", "web", "client", "app"}
)

// scriptSplit 复刻 `re.split(r"\s*(?:&&|\|\||;|\|)\s*", line)`。
var scriptSplit = regexp.MustCompile(`\s*(?:&&|\|\||;|\|)\s*`)

// envPatterns 环境变量赋值形态（**顺序即优先级**：第一个命中的模式赢）。
//
// 参考实现用的是 `search`（不是 `match`）：真实命令常常是
// `cmd /c set JAVA_HOME=… && mvn package` 这样**前面还有解释器/参数**的一整串
// —— v0.56.49 实测就踩了这个坑（一条都抽不到）。
//
// 第 3 条带 **lookbehind** `(?<![\w"\\])`，而 Go 的 RE2 不支持 lookbehind
// → 那一档在 `extractEnv` 里手写（与 `internal/intake` 的手写 lookbehind 同一手法）。
var envPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)set\s+"([A-Za-z_][A-Za-z0-9_]*)=([^"]*)"`),
	regexp.MustCompile(`(?i)\bsetx\s+([A-Za-z_][A-Za-z0-9_]*)\s+"?([^"\s]+)"?`),
	regexp.MustCompile(`\$env:([A-Za-z_][A-Za-z0-9_]*)\s*=\s*['"]([^'"]*)['"]`),
	regexp.MustCompile(`(?:^|[\s;&|])([A-Za-z_][A-Za-z0-9_]*)=(\S+)\s+\S`),
}

// bareSetPattern 是 `envPatterns[2]` 的"手写 lookbehind"版本：
// `(?<![\w"\\])set\s+([A-Za-z_][A-Za-z0-9_]*)=(.*)$`（`re.I`；`$` 在单行块里就是串尾）。
var (
	bareSetAnchor = regexp.MustCompile(`(?i)^set\s+([A-Za-z_][A-Za-z0-9_]*)=(.*)$`)
	bareSetWord   = regexp.MustCompile(`(?i)set`)
	// export 那一条同族：`\bexport\s+KEY=VALUE`（**无 re.I**）+ 手写词边界。
	exportAnchor = regexp.MustCompile(`^export\s+([A-Za-z_][A-Za-z0-9_]*)=(.*)$`)
	exportWord   = regexp.MustCompile(`export`)
)

// ── 注入面 ──────────────────────────────────────────────────────────────────

// Stat 是 `Path.stat()` 里本包用到的两个字段。
type Stat struct {
	// MTime `st_mtime`（秒；读不到 → 0.0）。
	MTime float64
	// Size `st_size`（字节）。
	Size int64
}

// DirEntry 是 `os.scandir()` 的一项（`is_dir(follow_symlinks=False)` / `is_file(...)`）。
type DirEntry struct {
	// Name 目录项名。
	Name string
	// Path 完整路径（参考实现用 `entry.path`）。
	Path string
	// IsDir 是不是目录（不跟随符号链接）。
	IsDir bool
	// IsFile 是不是普通文件（不跟随符号链接）。
	IsFile bool
}

// FS 是"读这台机器"的文件系统面（**只读**：本包没有任何写路径）。
type FS interface {
	// ExpandUser `Path(p).expanduser()`（`~` 属于跑测试/跑验收那台机器）。
	ExpandUser(path string) string
	// IsDir `Path(p).is_dir()`。
	IsDir(path string) bool
	// IsFile `Path(p).is_file()`。
	IsFile(path string) bool
	// ListDir `Path(p).iterdir()`（返回完整路径；枚举顺序 = 文件系统顺序）。
	ListDir(path string) ([]string, error)
	// Glob `Path(p).glob(pattern)`（只一层；`*` **匹配隐藏文件** —— pathlib 语义）。
	Glob(base string, pattern string) []string
	// ScanDir `os.scandir(p)`（返回目录项；读不了 → error）。
	ScanDir(path string) ([]DirEntry, error)
	// ReadText `Path(p).read_text(encoding="utf-8", errors="replace")`。
	ReadText(path string) (string, error)
	// Stat `Path(p).stat()`（读不到 → error，调用方折成 0.0）。
	Stat(path string) (Stat, error)
}

// RunFunc 是 `subprocess.run(argv, cwd=…, timeout=…)` 的注入点。
//
// 返回 `(rc, stdout.strip(), err)`：`err` 只表示"原语自己起不来"（OSError / 超时），
// 调用方按参考实现折成 `(-1, "")`。
type RunFunc func(argv []string, cwd string, timeout time.Duration) (int, string, error)

// Row 是登记表（`deployed.Deployed`）里**本包用得到**的那些字段（老登记字段缺失也能读）。
type Row struct {
	Name       string
	SessionID  string
	Port       int
	Ports      []int
	StartCmd   []string
	StartCmds  [][]string
	EnvPatches []any
}

// Deps 是这一层的注入面。
type Deps struct {
	// FS 只读文件系统面。
	FS FS
	// Runner git 子进程（**真起进程**；生产的这一份挂闸门）。
	Runner RunFunc
	// GateEnv 读闸门环境（生产 = `os.Getenv`；单测/验收传"全空"以只跑关着的那条路）。
	GateEnv func(string) string
}

// Require 断言每一个注入点都接上了 —— 缺哪个就点哪个的名（docs §10.4 第 69/80 条）。
func (d Deps) Require() Deps {
	missing := []string{}
	if d.FS == nil {
		missing = append(missing, "FS")
	}
	if d.Runner == nil {
		missing = append(missing, "Runner")
	}
	if d.GateEnv == nil {
		missing = append(missing, "GateEnv")
	}
	if len(missing) > 0 {
		panic("reuse: Deps 装配不全，缺：" + strings.Join(missing, "、") +
			"（缺 FS 一切探测都看不见、缺 Runner git 事实永远为假、缺 GateEnv 闸门判定失效）")
	}
	return d
}

// GateClosedProbe 如实回答"git 探测闸门是不是关着"（验收/诊断说明结论来源用）。
func GateClosedProbe(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowSubprocess)
}

// ── 落痕哨兵 ────────────────────────────────────────────────────────────────
//
// 生产 `Runner` 真的起了一次 git 子进程的次数（闸门关着时恒为 0）。
var externalCalls atomic.Int64

// ExternalCalls 返回生产 git 原语起进程的累计次数（落痕哨兵）。
func ExternalCalls() int64 { return externalCalls.Load() }

// ResetExternalCalls 把落痕哨兵清零（单测/验收用；生产代码不调它）。
func ResetExternalCalls() { externalCalls.Store(0) }

// ── git 事实 ────────────────────────────────────────────────────────────────

// runGit 复刻 `_run(argv, cwd=None, timeout=8.0)`：
// 失败/超时 → `(-1, "")`，绝不抛。
func (d Deps) runGit(argv []string, cwd string, timeout time.Duration) (int, string) {
	code, stdout, err := d.Runner(argv, cwd, timeout)
	if err != nil {
		return -1, ""
	}
	return code, strings.TrimSpace(stdout)
}

// GitTimeout 是参考实现 `_run` 的默认超时（8 秒）。
const GitTimeout = 8 * time.Second

// NormalizeRepoURL 复刻 `normalize_repo_url`：去 `.git`/末尾斜杠、忽略大小写。
func NormalizeRepoURL(url *string) string {
	text := strings.ToLower(strings.TrimSpace(derefOr(url, "")))
	if text == "" {
		return ""
	}
	if strings.HasSuffix(text, "/") {
		text = strings.TrimRight(text, "/")
	}
	if strings.HasSuffix(text, ".git") {
		text = text[:len(text)-4]
	}
	return strings.TrimRight(text, "/")
}

// RepoURLPrefixes 是"算仓库/网址"的前缀表（判"要不要比 origin"用）。
var RepoURLPrefixes = []string{"http://", "https://", "git@", "ssh://", "git://", "file://"}

// IsRepoURL 复刻 `is_repo_url`：这个来源是不是**仓库/网址**（而不是本机目录）。
func IsRepoURL(text *string) bool {
	lowered := strings.ToLower(strings.TrimLeft(derefOr(text, ""), " \t\n\r\v\f"))
	for _, prefix := range RepoURLPrefixes {
		if strings.HasPrefix(lowered, prefix) {
			return true
		}
	}
	return false
}

// GitFacts 复刻 `git_facts(root)`：只读的 git 事实（不是仓库 → `present=False`，其余字段空）。
//
// **未跟踪文件不算"脏"**（v0.56.49 真机验收抓到）：`D:\test` 里有个 DeployFix 自己生成的
// `.deploy/` 目录（还有日志、`target/`、`node_modules`）—— 全都被 `git status --porcelain`
// 报成 `?? .deploy/`。如果把它当"用户改了代码"，每一次重复部署都会判定"工作区不干净"，
// 于是**永远不肯跳过 `git clone`**（复用白做）。判据改成只看**已跟踪文件的改动**。
func (d Deps) GitFacts(root string) *pyjson.Object {
	base := d.FS.ExpandUser(root)
	out := newFactsBuilder()
	out.set("present", false)
	out.set("remote", "")
	out.set("branch", "")
	out.set("head", "")
	out.set("dirty", []any{})
	out.set("untracked", []any{})
	out.set("clean", true)
	out.set("problem", "")
	if !d.FS.IsDir(base) {
		return out.replace("problem", "目录不存在").object()
	}
	// 判据用 `--is-inside-work-tree`（而不是 `rev-parse HEAD`）：**刚 init、还没提交**的仓库
	// 也是仓库（`HEAD` 解析不出来）—— 否则同源克隆的复用判断会漏掉这种中间态。
	code, inside := d.runGit([]string{"git", "-C", base, "rev-parse", "--is-inside-work-tree"}, "", GitTimeout)
	if code != 0 || !strings.Contains(strings.ToLower(inside), "true") {
		return out.replace("problem", "不是 git 仓库（或 git 不可用）").object()
	}
	out.set("present", true)
	code, head := d.runGit([]string{"git", "-C", base, "rev-parse", "--short", "HEAD"}, "", GitTimeout)
	if code == 0 && head != "" {
		out.set("head", firstLine(head))
	}
	_, branch := d.runGit([]string{"git", "-C", base, "rev-parse", "--abbrev-ref", "HEAD"}, "", GitTimeout)
	if branch != "" {
		out.set("branch", firstLine(branch))
	}
	_, remote := d.runGit([]string{"git", "-C", base, "config", "--get", "remote.origin.url"}, "", GitTimeout)
	if remote != "" {
		out.set("remote", firstLine(remote))
	}
	code, status := d.runGit([]string{"git", "-C", base, "status", "--porcelain"}, "", GitTimeout)
	if code == 0 {
		lines := []string{}
		for _, line := range pytext.SplitLines(status) {
			if strings.TrimSpace(line) != "" {
				lines = append(lines, line)
			}
		}
		dirty := []any{}
		untracked := []any{}
		for _, line := range lines {
			if strings.HasPrefix(line, "??") {
				if len(untracked) < 20 {
					text := ""
					if len(line) > 3 {
						text = strings.TrimSpace(line[3:])
					} else if len(line) > 2 {
						text = strings.TrimSpace(line[2:])
					}
					untracked = append(untracked, text)
				}
				continue
			}
			if len(dirty) < 20 {
				dirty = append(dirty, line)
			}
		}
		out.set("dirty", dirty)
		out.set("untracked", untracked)
		out.set("clean", len(dirty) == 0)
	}
	return out.object()
}

// RemoteOf 复刻 `remote_of(root)`：目录里那个 git 仓库的 origin 地址（不是仓库 → ""）。
func (d Deps) RemoteOf(root string) string {
	facts := d.GitFacts(root)
	if value, ok := facts.Get("remote"); ok {
		if text, ok := value.(string); ok {
			return text
		}
	}
	return ""
}

// SameOrigin 复刻 `same_origin(root, url)`：`root` 里已有的克隆是不是**同一个仓库**。
func (d Deps) SameOrigin(root string, url *string) bool {
	have := NormalizeRepoURL(strPtr(d.RemoteOf(root)))
	want := NormalizeRepoURL(url)
	return have != "" && want != "" && have == want
}

// ── 构建 / 依赖事实 ─────────────────────────────────────────────────────────

// mtime 复刻 `_mtime(path)`：`float(path.stat().st_mtime)`，OSError → 0.0。
func (d Deps) mtime(path string) float64 {
	info, err := d.FS.Stat(path)
	if err != nil {
		return 0
	}
	return info.MTime
}

// walkNewestSource 复刻 `_walk_newest_source(root)`：源码里**最新**的修改时间。
//
// 返回 (mtime, 文件数, 相对路径)。遍历是**显式栈的 DFS**（LIFO）——参考实现就是这么写的，
// 而"哪个文件最新"在有并列时取决于遍历顺序，所以这里的顺序也是契约（金标按声明序喂目录项）。
func (d Deps) walkNewestSource(root string) (float64, int, string) {
	newest, count, newestPath := 0.0, 0, ""
	stack := []string{root}
	for len(stack) > 0 {
		current := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		entries, err := d.FS.ScanDir(current)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir {
				if PruneDirs[entry.Name] || strings.HasPrefix(entry.Name, ".") {
					continue
				}
				stack = append(stack, entry.Path)
				continue
			}
			if !entry.IsFile {
				continue
			}
			count++
			name := strings.ToLower(entry.Name)
			if !SrcExt[pySuffix(name)] && !BuildFiles[name] {
				continue
			}
			stamp := d.mtime(entry.Path)
			if stamp > newest {
				newest = stamp
				if rel, ok := relativeTo(entry.Path, root); ok {
					newestPath = rel
				}
			}
			if count >= WalkFileCap {
				stack = nil
				break
			}
		}
	}
	return newest, count, newestPath
}

// firstLevelBases 复刻 `_first_level_bases(root)`：根目录 + 一级子目录（**按名字排序**）。
func (d Deps) firstLevelBases(root string) []string {
	bases := []string{root}
	entries, err := d.FS.ScanDir(root)
	if err != nil {
		return bases
	}
	names := make([]string, 0, len(entries))
	byName := map[string]DirEntry{}
	for _, entry := range entries {
		names = append(names, entry.Name)
		byName[entry.Name] = entry
	}
	sort.Strings(names)
	for _, name := range names {
		if len(bases) >= BaseDirCap {
			break
		}
		entry := byName[name]
		if entry.IsDir && !PruneDirs[entry.Name] && !strings.HasPrefix(entry.Name, ".") {
			bases = append(bases, entry.Path)
		}
	}
	return bases
}

// JarFact 是一个 jar 产物（mtime + 相对路径）。
type JarFact struct {
	// MTime 产物修改时间（秒）。
	MTime float64
	// Path 相对 root 的路径（**分隔符已折成 `/`** —— 参考实现就是这么写的）。
	Path string
}

// jars 复刻 `_jars(root)`：常见位置的 jar 产物（排除 sources/javadoc/tests 包），按 mtime 降序。
//
// 排序是 Python 的 `list.sort(key=…, reverse=True)` —— **稳定排序**，所以并列时保持插入顺序。
func (d Deps) jars(root string) []JarFact {
	found := []JarFact{}
	for _, base := range d.firstLevelBases(root) {
		for _, pattern := range []string{"target/*.jar", "build/libs/*.jar"} {
			matches := d.FS.Glob(base, pattern)
			sort.Strings(matches)
			for _, jar := range matches {
				name := strings.ToLower(path.Base(jar))
				skip := false
				for _, suffix := range jarSkip {
					if strings.HasSuffix(name, suffix) {
						skip = true
						break
					}
				}
				if !skip {
					for _, prefix := range jarSkipPrefix {
						if strings.HasPrefix(name, prefix) {
							skip = true
							break
						}
					}
				}
				if skip {
					continue
				}
				rel, ok := relativeTo(jar, root)
				if !ok {
					continue
				}
				found = append(found, JarFact{MTime: d.mtime(jar),
					Path: strings.ReplaceAll(rel, "\\", "/")})
			}
		}
	}
	sort.SliceStable(found, func(i, j int) bool { return found[i].MTime > found[j].MTime })
	return found
}

// webDist 复刻 `_web_dist(root)`：前端**构建产物**（`dist/` 或 `build/` 里的入口文件）里最新的一处。
//
// 只认真正的产物目录：`public/index.html`、`static/index.html` 是**源码**（vue-cli/CRA
// 的手写模板），v0.56.49 实测把它们当产物会让"前端已构建"变成假事实。
func (d Deps) webDist(root string) (float64, string) {
	newest, where := 0.0, ""
	for _, base := range d.firstLevelBases(root) {
		for _, rel := range []string{"dist/index.html", "dist/index.js", "dist/manifest.json",
			"build/index.html", "build/asset-manifest.json"} {
			file := hostJoin(base, rel)
			if !d.FS.IsFile(file) {
				continue
			}
			stamp := d.mtime(file)
			if stamp > newest {
				newest = stamp
				if relative, ok := relativeTo(file, root); ok {
					where = relative
				}
			}
		}
	}
	return newest, where
}

// BuildFacts 复刻 `build_facts(root)`：产物在哪、比源码新还是旧（`fresh=None` = 判不了，不猜）。
func (d Deps) BuildFacts(root string) *pyjson.Object {
	base := d.FS.ExpandUser(root)
	srcMtime, _, srcPath := d.walkNewestSource(base)
	kind, artifact := "", ""
	artifactTime, where := 0.0, ""
	var fresh any
	jars := d.jars(base)
	if len(jars) > 0 {
		stamp := jars[0].MTime
		rel := jars[0].Path
		kind = "maven"
		if strings.Contains("/"+rel, "/build/libs/") {
			kind = "gradle"
		}
		artifact, artifactTime, where = rel, stamp, rel
		if srcMtime != 0 {
			fresh = stamp+2.0 >= srcMtime
		}
		out := newFactsBuilder()
		out.set("kind", kind)
		out.set("artifact", artifact)
		out.set("artifact_time", artifactTime)
		out.set("source_time", srcMtime)
		out.set("source_path", srcPath)
		out.set("fresh", fresh)
		out.set("where", where)
		return out.object()
	}
	distTime, distRel := d.webDist(base)
	if distRel != "" {
		kind, artifact, artifactTime, where = "npm-build", distRel, distTime, distRel
		if srcMtime != 0 {
			fresh = distTime+2.0 >= srcMtime
		}
	}
	out := newFactsBuilder()
	out.set("kind", kind)
	out.set("artifact", artifact)
	out.set("artifact_time", artifactTime)
	out.set("source_time", srcMtime)
	out.set("source_path", srcPath)
	out.set("fresh", fresh)
	out.set("where", where)
	return out.object()
}

// DepFacts 复刻 `dep_facts(root)`：`node_modules` / `.venv` 在不在、锁文件是否比它新。
func (d Deps) DepFacts(root string) *pyjson.Object {
	base := d.FS.ExpandUser(root)
	installed, where, kind, lock := false, "", "", ""
	packages := 0
	var fresh any
	emit := func() *pyjson.Object {
		return pyjson.NewObjectFrom(
			pyjson.F("installed", installed),
			pyjson.F("where", where),
			pyjson.F("kind", kind),
			pyjson.F("lock", lock),
			pyjson.F("packages", packages),
			pyjson.F("fresh", fresh),
		)
	}
	for _, candidate := range d.firstLevelBases(base) {
		modules := hostJoin(candidate, "node_modules")
		if !d.FS.IsDir(modules) {
			continue
		}
		count := 0
		if entries, err := d.FS.ScanDir(modules); err == nil {
			for range entries {
				count++
				if count >= 50000 {
					break
				}
			}
		}
		rel, _ := relativeTo(modules, base)
		installed, where, kind, packages = true, rel, "node", count
		for _, name := range []string{"package-lock.json", "pnpm-lock.yaml", "yarn.lock",
			"npm-shrinkwrap.json"} {
			file := hostJoin(candidate, name)
			if !d.FS.IsFile(file) {
				continue
			}
			lock, _ = relativeTo(file, base)
			fresh = d.mtime(file) <= d.mtime(modules)+2.0
			break
		}
		return emit()
	}
	for _, candidate := range d.firstLevelBases(base) {
		for _, name := range []string{".venv", "venv", "env"} {
			venv := hostJoin(candidate, name)
			if !d.FS.IsDir(venv) {
				continue
			}
			installed, where, kind = true, relOr(venv, base), "python"
			req := hostJoin(candidate, "requirements.txt")
			if d.FS.IsFile(req) {
				lock, _ = relativeTo(req, base)
				fresh = d.mtime(req) <= d.mtime(venv)+2.0
			}
			return emit()
		}
	}
	return emit()
}

// ── 环境补丁（环境经验沉淀）───────────────────────────────────────────────────

// IsEnvKey 是不是"值得跨会话记住"的环境变量键（工具链/运行时，不是业务密钥）。
func IsEnvKey(key string) bool {
	text := strings.TrimSpace(key)
	if text == "" {
		return false
	}
	upper := strings.ToUpper(text)
	if EnvKeys[upper] {
		return true
	}
	for _, prefix := range EnvPrefixes {
		if strings.HasPrefix(upper, prefix) {
			return true
		}
	}
	tail := strings.HasSuffix(upper, "_HOME") || strings.HasSuffix(upper, "_OPTS")
	if !tail {
		return false
	}
	for _, tool := range envKeyTools {
		if strings.Contains(upper, tool) {
			return true
		}
	}
	return false
}

// extractEnv 复刻 `_extract_env(text)`：从一段脚本/命令行里抽环境变量赋值（只认白名单键）。
//
// **短路顺序也是契约**：每个 chunk 只试到**第一个命中的模式**为止 —— 命中之后
// 哪怕键不在白名单里也不会再试后面的模式（参考实现是 `break`），否则
// `set HTTP_PROXY=…` 会被第 ⑥ 条模式再捞一遍。
func extractEnv(text string) [][2]string {
	pairs := [][2]string{}
	for _, rawLine := range pytext.SplitLines(text) {
		for _, chunk := range scriptSplit.Split(rawLine, -1) {
			line := strings.TrimSpace(chunk)
			if line == "" || hasAnyPrefix(line, "#", "::", "rem ", "REM ") {
				continue
			}
			key, value, ok := matchEnvLine(line)
			if !ok {
				continue
			}
			key = strings.TrimSpace(key)
			value = strings.Trim(strings.TrimSpace(value), "'\"")
			if IsEnvKey(key) && value != "" && value != "%CD%" && value != "$PWD" && value != "." {
				pairs = append(pairs, [2]string{key, value})
			}
		}
	}
	return pairs
}

// matchEnvLine 按参考实现的**模式顺序**在 `line` 上做一次 `search`：第一个命中的赢。
//
// 六条模式的顺序（与 `_ENV_PATTERNS` 逐条对应）：
// `set "K=V"` / `setx K V` / 裸 `set K=V` / `export K=V` / `$env:K = "V"` / `K=V cmd`。
func matchEnvLine(line string) (string, string, bool) {
	// ① `set "KEY=VALUE"`（cmd 的引号写法，re.I）
	if match := envPatterns[0].FindStringSubmatch(line); match != nil {
		return match[1], match[2], true
	}
	// ② `setx KEY VALUE`（re.I）
	if match := envPatterns[1].FindStringSubmatch(line); match != nil {
		return match[1], match[2], true
	}
	// ③ 裸 `set KEY=VALUE`：**手写 lookbehind**（RE2 没有 `(?<!…)`）——
	//    在每一个 `set` 出现处检查前一个字符（`[\w"\\]` 之后不算）。
	if key, value, ok := matchBareSet(line); ok {
		return key, value, true
	}
	// ④ `export KEY=VALUE`（**没有 re.I**：参考实现就是区分大小写的）
	if key, value, ok := matchExport(line); ok {
		return key, value, true
	}
	// ⑤ `$env:KEY = "VALUE"`（re.I）
	if match := envPatterns[2].FindStringSubmatch(line); match != nil {
		return match[1], match[2], true
	}
	// ⑥ `KEY=VALUE cmd`（前缀式）
	if match := envPatterns[3].FindStringSubmatch(line); match != nil {
		return match[1], match[2], true
	}
	return "", "", false
}

// matchBareSet 复刻 `(?<![\w"\\])set\s+([A-Za-z_][A-Za-z0-9_]*)=(.*)$`（`re.I`）。
//
// 手写 lookbehind 的语义与 Python 的 `search` 一致：**最左的**那个位置先试，
// 前一个字符落在 `[\w"\\]` 里就跳到下一个 `set`。
func matchBareSet(line string) (string, string, bool) {
	for _, loc := range bareSetWord.FindAllStringIndex(line, -1) {
		if loc[0] > 0 {
			prev, _ := utf8.DecodeLastRuneInString(line[:loc[0]])
			if prev == '"' || prev == '\\' || isPyWordRune(prev) {
				continue
			}
		}
		if match := bareSetAnchor.FindStringSubmatch(line[loc[0]:]); match != nil {
			return match[1], strings.TrimSuffix(match[2], "\r"), true
		}
	}
	return "", "", false
}

// matchExport 复刻 `\bexport\s+([A-Za-z_][A-Za-z0-9_]*)=(.*)$`（**无 re.I**）。
//
// `\b` 同样是"Python 的 Unicode 词边界"，所以这里也手写（Go 的 `\b` 只认 ASCII，
// 在 `中文export …` 这种行上会**多**匹配一次 —— 与参考实现不同）。
func matchExport(line string) (string, string, bool) {
	for _, loc := range exportWord.FindAllStringIndex(line, -1) {
		if loc[0] > 0 {
			prev, _ := utf8.DecodeLastRuneInString(line[:loc[0]])
			if isPyWordRune(prev) {
				continue
			}
		}
		if match := exportAnchor.FindStringSubmatch(line[loc[0]:]); match != nil {
			return match[1], strings.TrimSuffix(match[2], "\r"), true
		}
	}
	return "", "", false
}

// isPyWordRune 是 Python `\w` 的近似（ASCII 字母数字下划线 + 非 ASCII 字母数字）。
//
// **登记在案**：Python 的 `\w` 是 Unicode 语义，Go 的 `\w` 只认 ASCII —— 这里显式
// 按 unicode 判定，比 `\w` 更贴参考实现；与 intake/toolchain 那两批"只认 ASCII"的差异
// 方向相反，所以单独写清楚。
func isPyWordRune(char rune) bool {
	if char == '_' || (char >= '0' && char <= '9') || (char >= 'a' && char <= 'z') ||
		(char >= 'A' && char <= 'Z') {
		return true
	}
	return char > 127 && (isLetterOrDigit(char))
}

// isLetterOrDigit 判断非 ASCII 字符是不是字母/数字（Python `\w` 的 Unicode 口径）。
func isLetterOrDigit(char rune) bool {
	switch {
	case char >= 0x00C0 && char <= 0x024F: // 拉丁扩展
		return true
	case char >= 0x0370 && char <= 0x03FF: // 希腊
		return true
	case char >= 0x0400 && char <= 0x04FF: // 西里尔
		return true
	case char >= 0x4E00 && char <= 0x9FFF: // 中日韩
		return true
	case char >= 0x3040 && char <= 0x30FF: // 日文假名
		return true
	case char >= 0xAC00 && char <= 0xD7AF: // 谚文
		return true
	}
	return false
}

// scriptFiles 复刻 `_script_files(root)`：要扫的脚本（根目录 + 常见子目录；有上限）。
func (d Deps) scriptFiles(root string) []string {
	out := []string{}
	bases := []string{root}
	for _, name := range ScriptDirs {
		candidate := hostJoin(root, name)
		if d.FS.IsDir(candidate) {
			bases = append(bases, candidate)
		}
	}
	for _, base := range bases {
		for _, pattern := range ScriptGlobs {
			matches := d.FS.Glob(base, pattern)
			sort.Strings(matches)
			out = append(out, matches...)
		}
	}
	seen := map[string]bool{}
	unique := []string{}
	for _, item := range out {
		if !seen[item] && d.FS.IsFile(item) {
			seen[item] = true
			unique = append(unique, item)
		}
		if len(unique) >= ScriptFileCap {
			break
		}
	}
	return unique
}

// EnvPatchesFromScripts 复刻 `env_patches_from_scripts(root)`：从项目自带的启动脚本里抽环境补丁
// （同 key 先出现者优先）。
func (d Deps) EnvPatchesFromScripts(root string) []*pyjson.Object {
	base := d.FS.ExpandUser(root)
	out := []*pyjson.Object{}
	if !d.FS.IsDir(base) {
		return out
	}
	seen := map[string]bool{}
	for _, file := range d.scriptFiles(base) {
		info, err := d.FS.Stat(file)
		if err != nil || info.Size > ScriptBytesCap {
			continue
		}
		text, err := d.FS.ReadText(file)
		if err != nil {
			continue
		}
		rel, _ := relativeTo(file, base)
		for _, pair := range extractEnv(text) {
			key, value := pair[0], pair[1]
			if seen[key] {
				continue
			}
			seen[key] = true
			source := rel
			if source == "" {
				source = file
			}
			out = append(out, pyjson.NewObjectFrom(
				pyjson.F("key", key), pyjson.F("value", value), pyjson.F("source", source)))
		}
	}
	return out
}

// EnvPatchesFromCommands 复刻 `env_patches_from_commands(commands, label="会话命令")`：
// 从**会话真的执行过的命令**里抽环境补丁（Agent 现场 `set JAVA_HOME=…` 也算数）。
func EnvPatchesFromCommands(commands []any, label string) []*pyjson.Object {
	if label == "" {
		label = "会话命令"
	}
	out := []*pyjson.Object{}
	seen := map[string]bool{}
	limit := len(commands)
	if limit > CommandCap {
		limit = CommandCap
	}
	for index, item := range commands[:limit] {
		var argv any = item
		if object, ok := item.(*pyjson.Object); ok {
			// `item.get("argv") if isinstance(item, dict) else item`：**键不存在就是 None**
			argv = nil
			if value, has := object.Get("argv"); has {
				argv = value
			}
		} else if table, ok := item.(map[string]any); ok {
			argv = table["argv"]
		}
		if text, ok := argv.(string); ok {
			argv = decodeJSONLoose(text)
		}
		text := ""
		switch value := argv.(type) {
		case []any:
			parts := []string{}
			for _, entry := range value {
				part := pyStr(entry)
				if strings.TrimSpace(part) != "" {
					parts = append(parts, part)
				}
			}
			text = strings.Join(parts, " ")
		case []string:
			parts := []string{}
			for _, entry := range value {
				if strings.TrimSpace(entry) != "" {
					parts = append(parts, entry)
				}
			}
			text = strings.Join(parts, " ")
		default:
			text = pyStrOrEmpty(argv)
		}
		if text == "" {
			continue
		}
		for _, pair := range extractEnv(text) {
			if seen[pair[0]] {
				continue
			}
			seen[pair[0]] = true
			out = append(out, pyjson.NewObjectFrom(
				pyjson.F("key", pair[0]), pyjson.F("value", pair[1]),
				pyjson.F("source", fmt.Sprintf("%s #%d", label, index+1))))
		}
	}
	return out
}

// NormPatches 复刻 `_norm_patches(patches)`：登记表里的环境补丁 → 干净的三元组。
func NormPatches(patches []any) []*pyjson.Object {
	out := []*pyjson.Object{}
	seen := map[string]bool{}
	for _, item := range patches {
		table, ok := asDict(item)
		if !ok {
			continue
		}
		key := strings.TrimSpace(pyStrOrEmpty(table["key"]))
		value := strings.TrimSpace(pyStrOrEmpty(table["value"]))
		if key == "" || value == "" || seen[key] || !IsEnvKey(key) {
			continue
		}
		seen[key] = true
		out = append(out, pyjson.NewObjectFrom(
			pyjson.F("key", key), pyjson.F("value", value),
			pyjson.F("source", pyStrOrEmpty(table["source"]))))
	}
	return out
}

// MergeEnvPatches 复刻 `merge_env_patches(*groups)`：合并多组环境补丁，**先出现者优先**。
func MergeEnvPatches(groups ...[]any) []*pyjson.Object {
	merged := []*pyjson.Object{}
	seen := map[string]bool{}
	for _, group := range groups {
		for _, patch := range NormPatches(group) {
			key, _ := patch.Get("key")
			text, _ := key.(string)
			if seen[text] {
				continue
			}
			seen[text] = true
			merged = append(merged, patch)
		}
	}
	return merged
}

// ── 汇总 ────────────────────────────────────────────────────────────────────

// Iso 复刻 `_iso(stamp)`：`time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(stamp))`。
func Iso(stamp float64) string {
	if stamp == 0 {
		return ""
	}
	return time.Unix(int64(stamp), 0).UTC().Format("2006-01-02T15:04:05Z")
}

// RowFacts 复刻 `_row_facts(row)`：登记表那一行里"复用得到"的事实（老登记字段缺失也要能读）。
func RowFacts(row *Row) *pyjson.Object {
	if row == nil {
		return pyjson.NewObjectFrom(
			pyjson.F("registered", false), pyjson.F("name", ""), pyjson.F("session_id", ""),
			pyjson.F("ports", []any{}), pyjson.F("start_cmds", 0), pyjson.F("env_patches", []any{}))
	}
	ports := []int{}
	values := []any{}
	for _, port := range row.Ports {
		values = append(values, port)
	}
	values = append(values, row.Port)
	for _, value := range values {
		port, ok := pyIntOrNil(value)
		if !ok {
			continue
		}
		if port > 0 && port < 65536 && !slices.Contains(ports, port) {
			ports = append(ports, port)
		}
	}
	cmds := [][]string{}
	for _, cmd := range row.StartCmds {
		if len(cmd) > 0 {
			cmds = append(cmds, cmd)
		}
	}
	if len(cmds) == 0 && len(row.StartCmd) > 0 {
		cmds = append(cmds, row.StartCmd)
	}
	patches := NormPatches(row.EnvPatches)
	sessionID := row.SessionID
	// 只有**真的留下了可复用的东西**才算"上次登记过"：会话号 / 启动命令 / 环境补丁。
	// 反例（v0.56.49 真机踩到）：确认卡点过「开始部署」但会话没跑起来/没回填的行，
	// 只有"端口 + 已确认部署" —— 拿它当"上次部署过"会给出"复用 0 条启动命令"这种废话。
	nonEmpty := 0
	for _, cmd := range cmds {
		if len(cmd) > 0 {
			nonEmpty++
		}
	}
	registered := sessionID != "" || nonEmpty > 0 || len(patches) > 0
	portList := []any{}
	for _, port := range ports {
		portList = append(portList, port)
	}
	patchList := []any{}
	for _, patch := range patches {
		patchList = append(patchList, patch)
	}
	return pyjson.NewObjectFrom(
		pyjson.F("registered", registered),
		pyjson.F("name", row.Name),
		pyjson.F("session_id", sessionID),
		pyjson.F("ports", portList),
		pyjson.F("start_cmds", nonEmpty),
		pyjson.F("env_patches", patchList),
	)
}

// InspectOptions 是 `inspect` 的可选入参。
type InspectOptions struct {
	// Row `deployed.load()` 里那条登记（可选）。
	Row *Row
	// Source 本次来源（git URL 或本地路径）。
	Source string
	// Git 注入的 git 事实（测试/调用方预算内复用同一次查询）；nil → 自己探。
	Git *pyjson.Object
}

// Inspect 复刻 `inspect(root, *, row=None, source="", git=None)`：
// 把"上次的成果还在不在"查清楚（**只读**；目录不在 → `exists=False` 的骨架）。
func (d Deps) Inspect(root *string, opts InspectOptions) *pyjson.Object {
	report := newReportBuilder()
	report.set("root", derefOr(root, ""))
	report.set("exists", false)
	report.set("empty", false)
	report.set("source", opts.Source)
	report.set("git", pyjson.NewObjectFrom(
		pyjson.F("present", false), pyjson.F("remote", ""), pyjson.F("branch", ""),
		pyjson.F("head", ""), pyjson.F("dirty", []any{}), pyjson.F("clean", true),
		pyjson.F("problem", "目录不存在")))
	report.set("build", pyjson.NewObjectFrom(
		pyjson.F("kind", ""), pyjson.F("artifact", ""), pyjson.F("fresh", nil)))
	report.set("deps", pyjson.NewObjectFrom(
		pyjson.F("installed", false), pyjson.F("where", ""), pyjson.F("kind", ""),
		pyjson.F("packages", 0), pyjson.F("fresh", nil)))
	report.set("web", pyjson.NewObjectFrom(
		pyjson.F("artifact", ""), pyjson.F("fresh", nil)))
	report.set("known", RowFacts(opts.Row))
	report.set("env_patches", []any{})
	report.set("skip", []any{})
	report.set("advice", []any{})
	report.set("reuse", false)
	report.set("summary", "")
	if root == nil || *root == "" {
		return report.object()
	}
	base := d.FS.ExpandUser(*root)
	if !d.FS.IsDir(base) {
		return report.object()
	}
	report.set("exists", true)
	if children, err := d.FS.ListDir(base); err == nil {
		report.set("empty", len(children) == 0)
	}
	git := opts.Git
	if git == nil {
		git = d.GitFacts(base)
	}
	report.set("git", git)
	build := d.BuildFacts(base)
	report.set("build", build)
	report.set("deps", d.DepFacts(base))
	distTime, distRel := d.webDist(base)
	if distRel != "" {
		var fresh any
		if sourceTime, ok := numberField(build, "source_time"); ok && sourceTime != 0 {
			fresh = distTime+2.0 >= sourceTime
		}
		report.set("web", pyjson.NewObjectFrom(
			pyjson.F("artifact", distRel), pyjson.F("fresh", fresh)))
	}
	known, _ := report.get("known")
	knownPatches := []any{}
	if object, ok := known.(*pyjson.Object); ok {
		if value, has := object.Get("env_patches"); has {
			knownPatches, _ = value.([]any)
		}
	}
	scripts := []any{}
	for _, patch := range d.EnvPatchesFromScripts(base) {
		scripts = append(scripts, patch)
	}
	patches := []any{}
	for _, patch := range MergeEnvPatches(knownPatches, scripts) {
		patches = append(patches, patch)
	}
	report.set("env_patches", patches)
	d.advise(report, opts.Source)
	return report.object()
}

// advise 复刻 `_advise(report, source="")`：把事实翻译成"能省掉什么 + 要小心什么"。
func (d Deps) advise(report *reportBuilder, source string) {
	git, _ := report.get("git")
	build, _ := report.get("build")
	deps, _ := report.get("deps")
	web, _ := report.get("web")
	known, _ := report.get("known")
	gitObject, _ := git.(*pyjson.Object)
	buildObject, _ := build.(*pyjson.Object)
	depsObject, _ := deps.(*pyjson.Object)
	webObject, _ := web.(*pyjson.Object)
	knownObject, _ := known.(*pyjson.Object)
	skip := []any{}
	advice := []any{}

	if empty, _ := report.get("empty"); empty == true {
		advice = append(advice, "目录是空的：这次要**从零**部署，没有可复用的成果。")
	}
	if present, _ := field(gitObject, "present"); present == true {
		remote := stringField(gitObject, "remote")
		head := stringField(gitObject, "head")
		// **只有"本次来源本身是仓库地址"时才有"同源"这回事**（v0.56.50 真机验收抓到）：
		// 用户直接部署一个**本机目录**（`location = D:\test`）时，那个目录**就是**项目，
		// 根本不会发生 clone —— 拿它去跟 `origin` 比字符串必然不等，于是"不要再 clone"
		// 这条永远进不了 skip（真机上表现为"界面说增量部署，却还是列不上 clone"）。
		same := true
		if IsRepoURL(strPtr(source)) {
			same = remote == "" || d.SameOrigin(derefOr(report.string("root"), ""), strPtr(source))
		}
		if same {
			skip = append(skip, "git clone")
			label := remote
			if label == "" {
				label = "本地仓库"
			}
			if head == "" {
				head = "?"
			}
			advice = append(advice, fmt.Sprintf("目录里已经有仓库（%s @ %s）：**不要再 clone**；"+
				"要更新就 `git fetch`/`git pull` 或直接复用现有代码。", label, head))
		} else {
			advice = append(advice, fmt.Sprintf("⚠ 目录里的仓库来源是 %s，与本次要部署的 %s "+
				"**不是同一个** —— 不许当成同一次部署继续用（先问用户怎么处理）。", remote, source))
		}
		if clean, ok := field(gitObject, "clean"); ok && clean != true {
			dirty, _ := field(gitObject, "dirty")
			count := 0
			if items, ok := dirty.([]any); ok {
				count = len(items)
			}
			advice = append(advice, fmt.Sprintf("工作区**有未提交改动**（%d 处）："+
				"先看清是谁改的（`git status`/`git diff`），不要 `git checkout` 覆盖掉用户的东西。",
				count))
		}
	}
	buildKind := stringField(buildObject, "kind")
	fresh, _ := field(buildObject, "fresh")
	if buildKind != "" && fresh == true {
		label := "npm run build"
		if buildKind == "maven" {
			label = "mvn package"
		} else if buildKind == "gradle" {
			label = "gradle build"
		}
		skip = append(skip, "重新构建（"+label+"）")
		advice = append(advice, fmt.Sprintf("构建产物 **%s** 比源码新（%s）：**不要再构建**，"+
			"直接用这个产物起服务。", stringField(buildObject, "artifact"),
			Iso(numberFieldOr(buildObject, "artifact_time"))))
	} else if buildKind != "" && fresh == false {
		sourcePath := stringField(buildObject, "source_path")
		if sourcePath == "" {
			sourcePath = "?"
		}
		advice = append(advice, fmt.Sprintf("⚠ 构建产物 %s **比源码旧**（源码最新 %s）："+
			"这次**必须重新构建**。", stringField(buildObject, "artifact"), sourcePath))
	} else {
		advice = append(advice, "没找到已经构建好的产物（jar/dist）：构建这一步不能省。")
	}
	webArtifact := stringField(webObject, "artifact")
	webFresh, _ := field(webObject, "fresh")
	if webArtifact != "" && webFresh == true {
		if !containsString(skip, "前端重新构建（npm run build）") {
			skip = append(skip, "前端重新构建（npm run build）")
		}
		advice = append(advice, fmt.Sprintf("前端产物 %s 比源码新：前端构建也可以跳过。", webArtifact))
	}
	if installed, _ := field(depsObject, "installed"); installed == true {
		where := stringField(depsObject, "where")
		if where == "" {
			where = "依赖目录"
		}
		count := int(numberFieldOr(depsObject, "packages"))
		label := "pip install"
		if stringField(depsObject, "kind") == "node" {
			label = "npm install"
		}
		depsFresh, _ := field(depsObject, "fresh")
		if depsFresh == false {
			advice = append(advice, fmt.Sprintf("⚠ %s 存在，但锁文件 %s 比它新："+
				"依赖可能已变更 → 这次要重新 `%s`。", where, stringField(depsObject, "lock"), label))
		} else {
			skip = append(skip, "装依赖（"+label+"）")
			suffix := ""
			if count != 0 {
				suffix = fmt.Sprintf("（%d 个包）", count)
			}
			advice = append(advice, fmt.Sprintf("%s 已存在%s：**不要再 `%s`**"+
				"（真需要时用增量安装，别删目录重来）。", where, suffix, label))
		}
	}
	if registered, _ := field(knownObject, "registered"); registered == true {
		sessionID := stringField(knownObject, "session_id")
		if sessionID == "" {
			sessionID = "?"
		}
		ports := intListField(knownObject, "ports")
		portText := "未记录"
		if len(ports) > 0 {
			parts := []string{}
			for _, port := range ports {
				parts = append(parts, strconv.Itoa(port))
			}
			portText = strings.Join(parts, "/")
		}
		advice = append(advice, fmt.Sprintf("上次「我的项目」里已经登记过它（会话 %s，端口 %s，"+
			"启动命令 %d 条）：复用这份启动方式，**不用重新摸索怎么起**。", sessionID, portText,
			int(numberFieldOr(knownObject, "start_cmds"))))
	}
	patchKeys := []string{}
	if patches, ok := report.get("env_patches"); ok {
		if items, ok := patches.([]any); ok {
			for _, item := range items {
				if object, ok := item.(*pyjson.Object); ok {
					patchKeys = append(patchKeys, stringField(object, "key"))
				}
			}
		}
	}
	if len(patchKeys) > 0 {
		advice = append(advice, "上次用过的**环境补丁**已记下（键值在下面的清单里，直接照用）："+
			strings.Join(patchKeys, "、"))
	}

	report.set("skip", skip)
	report.set("advice", advice)
	exists, _ := report.get("exists")
	empty, _ := report.get("empty")
	report.set("reuse", exists == true && empty != true && len(skip) > 0)
	reuse, _ := report.get("reuse")
	if reuse != true {
		summary := "没有可复用的成果（按完整流程走一遍）"
		switch {
		case exists != true:
			summary = "目录不存在"
		case empty == true:
			summary = "目录是空的（从零部署）"
		}
		report.set("summary", summary)
	} else {
		parts := []string{}
		for _, item := range skip {
			parts = append(parts, pyStr(item))
		}
		report.set("summary", "增量部署：可跳过 "+strings.Join(parts, "、"))
	}
}

// SummaryLine 复刻 `summary_line(report)`：一行摘要（CLI 打印 / 确认卡提示）。
func SummaryLine(report *pyjson.Object) string {
	if report == nil {
		return ""
	}
	return stringField(report, "summary")
}

// WorthReporting 复刻 `worth_reporting(report)`：这份报告**值不值得**注入会话/展示给用户。
//
// 判据：目录里有能省掉的步骤（`skip` 非空）、或记下了环境补丁、或登记表里有上次的
// 启动方式 —— 三者都没有时（典型：第一次部署一个干净目录）就一个字都不说。
func WorthReporting(report *pyjson.Object) bool {
	if report == nil {
		return false
	}
	if exists, _ := field(report, "exists"); exists != true {
		return false
	}
	if reuse, _ := field(report, "reuse"); reuse == true {
		return true
	}
	if patches, _ := field(report, "env_patches"); truthy(patches) {
		return true
	}
	known, _ := field(report, "known")
	if object, ok := known.(*pyjson.Object); ok {
		if registered, _ := field(object, "registered"); registered == true {
			return true
		}
	}
	return false
}

// Render 复刻 `render(report)`：渲染成会话上下文块（没什么可复用的事实 → ""）。
//
// 这是**用户可见文案**（会进首条消息），所以逐字照抄。
func Render(report *pyjson.Object) string {
	if !WorthReporting(report) {
		return ""
	}
	lines := []string{"# 这个项目上次部署过（复用事实 —— 先看这里，别重复劳动）"}
	gitObject, _ := field(report, "git")
	git, _ := gitObject.(*pyjson.Object)
	state := "git 干净"
	if clean, ok := field(git, "clean"); ok && clean != true {
		state = "git 有未提交改动"
	}
	if present, _ := field(git, "present"); present != true {
		state = "不是 git 仓库"
	} else if untracked, _ := field(git, "untracked"); truthy(untracked) {
		// 未跟踪的产物/生成物（`.deploy/`、日志、target/…）不算改动，如实说一句免得 Agent 误判
		items, _ := untracked.([]any)
		state += fmt.Sprintf("（另有 %d 个未跟踪文件，不算改动）", len(items))
	}
	head := stringField(git, "head")
	headText := ""
	if head != "" {
		headText = " @ " + head
	}
	lines = append(lines, fmt.Sprintf("- 工程目录：%s（已存在；%s%s）",
		stringField(report, "root"), state, headText))
	knownObject, _ := field(report, "known")
	known, _ := knownObject.(*pyjson.Object)
	if registered, _ := field(known, "registered"); registered == true {
		sessionID := stringField(known, "session_id")
		if sessionID == "" {
			sessionID = "?"
		}
		portText := "未记录"
		if ports := intListField(known, "ports"); len(ports) > 0 {
			parts := []string{}
			for _, port := range ports {
				parts = append(parts, strconv.Itoa(port))
			}
			portText = strings.Join(parts, "/")
		}
		lines = append(lines, fmt.Sprintf("- 上次登记：会话 %s；端口 %s；启动命令 %d 条",
			sessionID, portText, int(numberFieldOr(known, "start_cmds"))))
	}
	if patches, _ := field(report, "env_patches"); truthy(patches) {
		lines = append(lines, "- 上次用过的环境补丁（**直接照用**，不要再花轮次试错）：")
		items, _ := patches.([]any)
		for _, item := range items {
			object, _ := item.(*pyjson.Object)
			source := stringField(object, "source")
			if source == "" {
				source = "未知"
			}
			lines = append(lines, fmt.Sprintf("  · %s=%s（来自 %s）",
				stringField(object, "key"), stringField(object, "value"), source))
		}
	}
	summary := stringField(report, "summary")
	if summary == "" {
		summary = "（无可复用事实）"
	}
	lines = append(lines, "- 结论："+summary)
	if advice, ok := field(report, "advice"); ok {
		if items, ok := advice.([]any); ok {
			for _, item := range items {
				lines = append(lines, "- "+pyStr(item))
			}
		}
	}
	lines = append(lines,
		"- 纪律：跳过的前提是**事实仍然成立** —— 动手前先确认目录/产物真的在；"+
			"一旦发现产物缺失或过期（源码更新、node_modules 被删、jar 不在），**该重建就重建**，"+
			"并在结论里说明为什么没复用。",
		"- 环境补丁要作用于**真正执行构建/启动的那条命令**（同一条命令里设置，或写进项目启动脚本），"+
			"不要假设系统全局已经配好（用户机器上可能装了多个 JDK/Node）。")
	return strings.Join(lines, "\n")
}

// InspectForLocation 复刻 `inspect_for_location(location, *, deploy_dir=None, row=None)`：
// 优先看**部署目录**（用户指定的落地位置），否则看项目目录。
func (d Deps) InspectForLocation(location *string, deployDir *string, row *Row) *pyjson.Object {
	for _, candidate := range []*string{deployDir, location} {
		text := strings.TrimSpace(derefOr(candidate, ""))
		if text == "" {
			continue
		}
		skipped := false
		for _, prefix := range []string{"http://", "https://", "git@", "ssh://", "git://", "file://"} {
			if strings.HasPrefix(text, prefix) {
				skipped = true
				break
			}
		}
		if skipped {
			continue
		}
		base := d.FS.ExpandUser(text)
		if d.FS.IsDir(base) {
			return d.Inspect(&base, InspectOptions{Row: row, Source: derefOr(location, "")})
		}
	}
	return pyjson.NewObject()
}

// ── 小工具 ──────────────────────────────────────────────────────────────────

// factsBuilder / reportBuilder 都是"保序对象"的薄包装（键序进契约）。
type factsBuilder struct{ values *pyjson.Object }

func newFactsBuilder() *factsBuilder { return &factsBuilder{values: pyjson.NewObject()} }

func (b *factsBuilder) set(key string, value any) *factsBuilder {
	b.values.Set(key, value)
	return b
}

func (b *factsBuilder) replace(key string, value any) *factsBuilder { return b.set(key, value) }

func (b *factsBuilder) object() *pyjson.Object { return b.values }

type reportBuilder struct{ values *pyjson.Object }

func newReportBuilder() *reportBuilder { return &reportBuilder{values: pyjson.NewObject()} }

func (b *reportBuilder) set(key string, value any) *reportBuilder {
	b.values.Set(key, value)
	return b
}

func (b *reportBuilder) get(key string) (any, bool) { return b.values.Get(key) }

func (b *reportBuilder) string(key string) *string {
	value, ok := b.values.Get(key)
	if !ok {
		return nil
	}
	text, ok := value.(string)
	if !ok {
		return nil
	}
	return &text
}

func (b *reportBuilder) object() *pyjson.Object { return b.values }

// field 取保序对象的字段（缺对象/缺键 → nil, false）。
func field(object *pyjson.Object, key string) (any, bool) {
	if object == nil {
		return nil, false
	}
	return object.Get(key)
}

// stringField 取字符串字段（缺失/不是字符串 → ""）。
func stringField(object *pyjson.Object, key string) string {
	value, ok := field(object, key)
	if !ok {
		return ""
	}
	text, _ := value.(string)
	return text
}

// numberField 取数字字段（`json.Number` / float64 / int 都认）。
func numberField(object *pyjson.Object, key string) (float64, bool) {
	value, ok := field(object, key)
	if !ok {
		return 0, false
	}
	number, ok := pyFloatOrNil(value)
	return number, ok
}

// numberFieldOr 取数字字段（缺失 → 0）。
func numberFieldOr(object *pyjson.Object, key string) float64 {
	value, _ := numberField(object, key)
	return value
}

// intListField 取整数数组字段。
func intListField(object *pyjson.Object, key string) []int {
	value, ok := field(object, key)
	if !ok {
		return nil
	}
	items, ok := value.([]any)
	if !ok {
		return nil
	}
	out := []int{}
	for _, item := range items {
		if number, ok := pyIntOrNil(item); ok {
			out = append(out, number)
		}
	}
	return out
}

// truthy 复刻 Python 的真值判定（只用到本包会遇到的几档）。
func truthy(value any) bool {
	switch item := value.(type) {
	case nil:
		return false
	case bool:
		return item
	case string:
		return item != ""
	case []any:
		return len(item) > 0
	case []string:
		return len(item) > 0
	case *pyjson.Object:
		return item != nil && item.Len() > 0
	}
	return true
}

// pyIntOrNil 复刻 `int(value or 0)` 在"非法值 → TypeError/ValueError"那两档上的行为。
func pyIntOrNil(value any) (int, bool) {
	switch item := value.(type) {
	case nil:
		return 0, true
	case bool:
		if item {
			return 1, true
		}
		return 0, true
	case int:
		return item, true
	case int64:
		return int(item), true
	case float64:
		return int(item), true
	case string:
		number, err := strconv.Atoi(strings.TrimSpace(item))
		if err != nil {
			return 0, false
		}
		return number, true
	}
	return 0, false
}

// pyFloatOrNil 取数字（`json.Number` / float64 / int / 数字字符串）。
func pyFloatOrNil(value any) (float64, bool) {
	switch item := value.(type) {
	case int:
		return float64(item), true
	case int64:
		return float64(item), true
	case float64:
		return item, true
	case json.Number:
		number, err := item.Float64()
		if err != nil {
			return 0, false
		}
		return number, true
	case string:
		number, err := strconv.ParseFloat(strings.TrimSpace(item), 64)
		if err != nil {
			return 0, false
		}
		return number, true
	}
	return 0, false
}

// pyStr 复刻 Python 的 `str(value)`（只用到本包会遇到的几档；dict/list 走 repr 口径）。
func pyStr(value any) string {
	switch item := value.(type) {
	case nil:
		return "None"
	case string:
		return item
	case bool:
		if item {
			return "True"
		}
		return "False"
	case int:
		return strconv.Itoa(item)
	case int64:
		return strconv.FormatInt(item, 10)
	case float64:
		return pyjson.FormatFloat(item)
	case json.Number:
		return item.String()
	case []any:
		parts := []string{}
		for _, entry := range item {
			parts = append(parts, pyRepr(entry))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case []string:
		parts := []string{}
		for _, entry := range item {
			parts = append(parts, pytext.Repr(entry))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case *pyjson.Object:
		if item == nil {
			return "None"
		}
		parts := []string{}
		for _, entry := range item.Fields() {
			parts = append(parts, pytext.Repr(entry.Key)+": "+pyRepr(entry.Value))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	case map[string]any:
		keys := make([]string, 0, len(item))
		for key := range item {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		parts := []string{}
		for _, key := range keys {
			parts = append(parts, pytext.Repr(key)+": "+pyRepr(item[key]))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	}
	return fmt.Sprintf("%v", value)
}

// pyRepr 复刻 Python 的 `repr(value)`（只用到字符串与数字那两档）。
func pyRepr(value any) string {
	if text, ok := value.(string); ok {
		return pytext.Repr(text)
	}
	return pyStr(value)
}

// pyStrOrEmpty 复刻 `str(value or "")`（None/空串 → ""）。
func pyStrOrEmpty(value any) string {
	if !truthy(value) {
		return ""
	}
	return pyStr(value)
}

// asDict 取一个"像 dict"的值（保序对象 / map）。
func asDict(value any) (map[string]any, bool) {
	switch item := value.(type) {
	case map[string]any:
		return item, true
	case *pyjson.Object:
		if item == nil {
			return nil, false
		}
		out := map[string]any{}
		for _, entry := range item.Fields() {
			out[entry.Key] = entry.Value
		}
		return out, true
	}
	return nil, false
}

// decodeJSONLoose 复刻 `json.loads(argv)` 的失败被 `suppress(ValueError)` 吞掉那一半。
func decodeJSONLoose(text string) any {
	value, err := pyjson.Decode([]byte(text))
	if err != nil {
		return text
	}
	return value
}

// pySuffix 复刻 `Path(name).suffix`（CPython 的 `_suffix`）。
func pySuffix(name string) string {
	index := strings.LastIndex(name, ".")
	if index > 0 && index < len(name)-1 {
		return name[index:]
	}
	return ""
}

// relativeTo 复刻 `Path(path).relative_to(base)`（**词法**前缀判定；不成立 → ok=false，
// 对应参考实现那个 `except ValueError`）。
func relativeTo(target string, base string) (string, bool) {
	rel, err := filepath.Rel(base, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return rel, true
}

// relOr 是 `str(x.relative_to(base))` 的"失败就回落空串"版本。
func relOr(target string, base string) string {
	if rel, ok := relativeTo(target, base); ok {
		return rel
	}
	return ""
}

// hostJoin 是宿主语义的路径拼接（`Path(base) / name`）。
func hostJoin(base string, name string) string { return filepath.Join(base, name) }

// firstLine 复刻 `text.splitlines()[0].strip()`。
func firstLine(text string) string {
	lines := pytext.SplitLines(text)
	if len(lines) == 0 {
		return ""
	}
	return strings.TrimSpace(lines[0])
}

// hasAnyPrefix 复刻 `line.startswith(("#", "::", "rem ", "REM "))`。
func hasAnyPrefix(line string, prefixes ...string) bool {
	for _, prefix := range prefixes {
		if strings.HasPrefix(line, prefix) {
			return true
		}
	}
	return false
}

// sortStrings 是 `sort.Strings` 的薄包装（exports.go 里给常量表排序用）。
func sortStrings(items []string) { sort.Strings(items) }

func containsString(items []any, want string) bool {
	for _, item := range items {
		if text, ok := item.(string); ok && text == want {
			return true
		}
	}
	return false
}

// derefOr 解引用字符串指针（nil/空 → fallback）。
func derefOr(value *string, fallback string) string {
	if value == nil {
		return fallback
	}
	if *value == "" {
		return fallback
	}
	return *value
}

// strPtr 把一个普通字符串变成指针（`NormalizeRepoURL(strPtr(x))` 那种调用用）。
func strPtr(text string) *string { return &text }
