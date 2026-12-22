package intake

import (
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"deployfix/src/internal/gateenv"
	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/models"
	"deployfix/src/internal/netproxy"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
	"deployfix/src/internal/reuse"
)

// 本文件是 `intake/discover.py`（406 行）的**本机目录那半**：
// `prepare_project`（本地分支 + git URL 分支的组装）+ `_build_profile` + `facts_of` +
// `access_points` + `_head_commit` + `_clone` + `_repo_name` + `looks_like_project`。
//
// 它是 `/api/v1/detect` 的实现（`web/app.py` 的 `v1_detect`）——
// 「项目路径/URL → ProjectProfile → 项目事实快照」这条链的最后一环。
//
// # 与 `intake/reuse.py` 的分工
//
// `prepare_project(dest_dir=…)` 在"给的目录已存在且非空"时会去问 `reuse.same_origin` /
// `reuse.remote_of`（真跑 `git -C <dest> rev-parse --is-inside-work-tree` /
// `config --get remote.origin.url`）。那一层从 P2 第十八块起是**真实现**
// （`internal/reuse`，经 `Deps.Reuse` 注入）—— 同源就复用、别的仓库才拦。
// **闸门关着时判定不了**：那一处进门第一步回 `reuse.ErrReuseGateClosed`（点名闸门），
// 绝不把"不知道"折成"不是同一个仓库"（那会直接骗用户）。
//
// # 两道安全闸门（用户明令，见 docs §10.4 第 55 条）
//
// 这一层**真的会碰外部世界**（与形态识别面不同）：
//
//	DEPLOYFIX_INTAKE_ALLOW_CLONE=1       真 `git clone`（**出网**）
//	DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS=1  真起 `git rev-parse HEAD`（子进程）
//
// **默认都关着**。关着时：
//
//   - 克隆：`PrepareProject` 在 git URL 分支的**进门第一步**回 `ErrCloneGateClosed`
//     （点名闸门）—— 不碰 `CloneRepo` 原语，也**不返回**参考实现里
//     "git clone 失败（…）：\n（已尝试：直连）"那个**看起来像试过**的形状；
//   - 子进程：`HeadCommit` 拿到 `ErrSubprocessGateClosed` 后**折进参考实现那条既有分支**
//     （`git` 说不上来 → `None`）。这一条是**有意差异**，与 `toolchain.ProbeVersion`
//     同族（那一处也把 `ErrProbeGateClosed` 折成 nil）：`head_commit` 是**附加信息**，
//     参考实现在"机器上没有 git / 不是仓库"时同样给 None；而闸门关着是**默认态**，
//     若让它把整个画像打成错误，`/api/v1/detect` 在默认配置下对**每一个**本机目录都不可用。
//     差额登记在 docs §12.16 + `allowed_differences.json` 的说明里，
//     闸门状态另有 `GateClosedSubprocess()` 如实回答（验收/诊断用）。
//
// **落痕哨兵**：生产原语（`systemRunner` / `systemClone`）真的去起进程 / 真去 clone 时才
// `externalCalls.Add(1)` —— 闸门关着时它恒为 0（单测与真机验收都钉这一条）。

// ── 闸门 ────────────────────────────────────────────────────────────────────

// EnvAllowClone 闸门：真 `git clone`（**出网**；`netproxy.clone` 会真跑 `git clone --depth 1`）。
const EnvAllowClone = "DEPLOYFIX_INTAKE_ALLOW_CLONE"

// EnvAllowSubprocess 闸门：真起子进程（`git -C <root> rev-parse HEAD`）。
const EnvAllowSubprocess = "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS"

// ErrCloneGateClosed 闸门关着时 `PrepareProject` 的 git URL 分支交回的 error。
//
// 它**不是**"克隆失败"（参考实现里那个 `RuntimeError` 是"试过、没成"）：这里**一次都没试**。
var ErrCloneGateClosed = errors.New(
	"git clone 未进行（闸门未开：" + EnvAllowClone + "=1 —— 克隆会出网，" +
		"见 docs/go-architecture.md §10.4 第 55 条）")

// ErrSubprocessGateClosed 生产 runner 在闸门关着时交回的 error（`HeadCommit` 会折成 nil）。
var ErrSubprocessGateClosed = errors.New(
	"子进程未启动（闸门未开：" + EnvAllowSubprocess + "=1 —— `git rev-parse` 要起子进程，" +
		"见 docs/go-architecture.md §10.4 第 55 条）")

// GateClosedClone / GateClosedSubprocess 如实回答闸门是不是关着（验收程序 / 诊断用它说明结论来源）。
func GateClosedClone(getenv func(string) string) bool {
	return !gateenv.On(envOrOS(getenv), EnvAllowClone)
}

// GateClosedSubprocess 见上。
func GateClosedSubprocess(getenv func(string) string) bool {
	return !gateenv.On(envOrOS(getenv), EnvAllowSubprocess)
}

// ── 用户可见文案（逐字进契约）───────────────────────────────────────────────

// 接入期产生的告警：项目**真的就位之后**就不成立了，刷新时清掉
// （`refresh_facts` 的 `_STALE_WHEN_READY`；那一半本轮没迁，登记在 docs §12.16）。
const (
	// WarnEmptyDir 目录为空。
	WarnEmptyDir = "项目目录为空（还没有项目文件）"
	// WarnNoManifest 非空但认不出形态。
	WarnNoManifest = "未识别到 docker-compose.yml / Dockerfile / 启动脚本，V1 暂不支持自动排障"
	// WarnEmptyUnknown 空目录 + 认不出形态（两句话配合着说）。
	WarnEmptyUnknown = "目录还是空的（还没有项目文件）：接入时无法识别部署形态，代码就位后会自动重新识别"
	// WarnNoStack 只有 local 形态才提示缺技术栈（compose/dockerfile/helm/k8s 的运行方式由镜像与清单决定）。
	WarnNoStack = "未识别到技术栈标记文件，本地构建命令需人工确认"
)

// StaleWhenReady 项目就位后应当撤掉的告警（`_STALE_WHEN_READY`，`refresh_facts` 用）。
var StaleWhenReady = []string{WarnEmptyDir, WarnNoManifest, WarnEmptyUnknown}

// ServerlessMarkers serverless 显式边界提示的标记文件（**声明序**也是契约：命中第一个就 break）。
var ServerlessMarkers = []string{"serverless.yml", "serverless.yaml", "vercel.json", "netlify.toml"}

// serverlessNote 是"检测到 serverless 配置"时给用户的那句话（M5 · A1，v0.56.186）。
//
// **只改提示、不做形态**：平台账号 / IAM / 部署产物都不在我们的模型里，假装支持只会让
// 模型即兴发明命令。所以这里把结论说死（妙手不做 serverless 部署），并给出**三条真能走**
// 的出路 —— 与 `tools.verifytools.go` 的 noTargetNextSteps 同一条纪律：
// 「无路可走」会把模型推向造假，给出路才算说完。
//
// 文案是用户可见契约（detect 金标 `pp_local_serverless` 冻着它，文案变更按有意变更登记）。
func serverlessNote(marker string) string {
	return "检测到 serverless 配置（" + marker + "）：妙手不做 serverless 部署。三条出路：" +
		"① 用平台 CLI 自己发（vercel deploy / netlify deploy / serverless deploy）；" +
		"② 产物是纯静态/前端时，按 local 形态在本机起静态服务器（python -m http.server 或 npx serve）；" +
		"③ 项目另有 docker-compose.yml / Dockerfile 时，交给妙手按容器形态部署"
}

// LocalHintStatic 纯静态站的 local 子类名（M5 · A4，v0.56.186）。
//
// **它不是新的 DeployMethods 枚举值**：部署形态仍是 `local`（静态站没有容器/脚本形态），
// 这一格只说明"local 是靠静态服务器起起来的"，界面照旧显示「本地直跑（本机运行时）」。
const LocalHintStatic = "static"

// StaticIndexFile 纯静态站的入口文件名（M5 · A4）。
const StaticIndexFile = "index.html"

// looksLikeStaticSite 判「只有 index.html / 静态资源、没有任何构建标记」。
//
// **判据只用已经读到的 entries**（`buildProfileAt` 刚做的那一次 `ListDir`）：
// detect 金标逐条冻结「读了哪些机器」，在这里多问一次盘就会把一票
// `detect_deploy_method` / `prepare_project` 用例的 `calls` 台账打红（同 v0.56.106 的教训）。
//
// 三点合起来才算静态站：
//  1. 形态是 `unknown`（root 与白名单子目录里**没有任何**构建标记：compose / Dockerfile /
//     启动脚本 / systemd / helm / k8s / pom / package.json …）；
//  2. 根目录**非空**；
//  3. 根目录里有一个 `index.html`（静态站的入口页）。
//
// 子目录里的 `public/index.html` / `dist/index.html` **不算**：看它们要再读一次盘，
// 而那种形状本来就该由"构建标记"那套（`LocalMarkers`）认出来。
func looksLikeStaticSite(method string, emptyDir bool, entries []string) bool {
	if method != "unknown" || emptyDir {
		return false
	}
	for _, entry := range entries {
		if baseName(entry) == StaticIndexFile {
			return true
		}
	}
	return false
}

// ── 错误类型（对应参考实现那几个内建异常；正文逐字，类名不进契约）─────────────

// EmptyLocationError 对应 `raise ValueError("项目路径/URL 为空")`。
type EmptyLocationError struct{}

func (e *EmptyLocationError) Error() string { return "项目路径/URL 为空" }

// NotADirectoryError 对应 `raise FileNotFoundError(f"{location} 不是有效目录")`。
type NotADirectoryError struct{ Location string }

func (e *NotADirectoryError) Error() string { return e.Location + " 不是有效目录" }

// DestNotEmptyError 对应 `raise FileExistsError(...)`（`dest_dir` 已存在且非空）。
//
// `Other` 是"该目录当前是另一个仓库"那个后缀的来源（`reuse.remote_of` / `Deps.Reuse`）。
type DestNotEmptyError struct {
	Dest  string
	Other string
}

func (e *DestNotEmptyError) Error() string {
	text := e.Dest + " 已存在且非空：git 项目要克隆到空目录/新目录，请换个目录"
	if e.Other != "" {
		text += "（该目录当前是另一个仓库：" + e.Other + "）"
	}
	return text
}

// ── 注入面（P2 第十七块新增的三个）─────────────────────────────────────────

// Runner 是 `subprocess.run` 的注入点：**跑一条只读命令**（这里是 `git rev-parse HEAD`）。
//
// 签名就是参考实现那次调用的**调用约定**：`["git","-C",root,"rev-parse","HEAD"]` +
// `timeout=30`（`capture_output=True / text=True / errors="replace" / check=False` 由实现自己保证）。
// 生产实现 `systemRunner` **自己挂 `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS` 闸门**（默认关着）。
type Runner func(argv []string, timeout time.Duration) (netproxy.RunResult, error)

// CloneRepo 是 `netproxy.clone(url, dest, say=…)` 的注入点（**出网**）。
//
// 生产实现 `systemClone` 把 `internal/netproxy` 接上（那一层自己有"直连失败自动找代理重试"），
// 并**自己挂 `DEPLOYFIX_INTAKE_ALLOW_CLONE` 闸门**（`PrepareProject` 那道是"进门第一步"，
// 这一道是"原语自己也不许被绕过"）。
type CloneRepo func(url, dest string, say func(string)) netproxy.CloneResult

// AppDir 是 `config.APP_DIR` 的注入点（git URL 没给 `dest_dir` 时的克隆缓存根）。
//
// **必须是调用时求值**（docs §10.4 第 18 条）：参考实现那个模块级常量是导入期算的，
// Python 侧为此踩过"测试 key 写进开发机真实配置"的事故 —— Go 一律 `config.AppDirOf(nil)`。
type AppDir func() string

// ── 入口 ────────────────────────────────────────────────────────────────────

// LooksLikeProject 复刻 `looks_like_project`：只有"存在的路径"或"git URL"才算已有项目。
//
// 先归一化再判定（自然语言里"URL + 说明文字"整段传进来时仍应识别为已有项目）。
// **登记在案**：参考实现把 `Path(...).exists()` 包在 `except OSError` 里返回 False，
// 而 Go 的注入点 `Exists` 不返回 error（`os.Stat` 的任何错误都折成 false）—— 同一条既有分支。
func (d Deps) LooksLikeProject(location string) bool {
	text := location
	if normalized := NormalizeLocation(location); normalized != nil {
		text = *normalized
	}
	for _, prefix := range GITURLPrefixesProto {
		if strings.HasPrefix(text, prefix) {
			return true
		}
	}
	return d.DetectFS.Exists(d.ExpandUser(hostPathStr(text)))
}

// GITURLPrefixesProto 是 `looks_like_project` 里那个**更短**的前缀表
// （`("http://","https://","git@","ssh://")`）—— 与 `looks_like_git_url` 的五个前缀
// （多一个 `file://`）**故意不是同一张表**：参考实现就是各写各的。
var GITURLPrefixesProto = []string{"http://", "https://", "git@", "ssh://"}

// RepoName 复刻 `_repo_name(url)`：仓库名 → 目录名（只保留 ASCII 安全字符，
// 避免中文/空格进 `~/.deployfix/projects`）。
func RepoName(url string) string {
	trimmed := strings.TrimRight(url, "/")
	segment := trimmed
	if index := strings.LastIndex(trimmed, "/"); index >= 0 {
		segment = trimmed[index+1:]
	}
	name := repoNameRe.ReplaceAllString(pathlibStem(segment), "-")
	name = strings.Trim(name, "-.")
	if name == "" {
		return "repo"
	}
	return name
}

// repoNameRe 复刻 `re.sub(r"[^A-Za-z0-9_.-]+", "-", name)`。
var repoNameRe = regexp.MustCompile(`[^A-Za-z0-9_.-]+`)

// HeadCommit 复刻 `_head_commit(root)`：`git -C <root> rev-parse HEAD`。
//
//	rc != 0            → nil（参考实现 `if result.returncode != 0: return None`）
//	rc == 0 且 stdout 空 → nil（`result.stdout.strip() or None`）
//	runner 起不来 / 超时 → **原样上抛**（参考实现那里 `subprocess.run` 的异常会冒泡到路由 → 400）
//	闸门关着（ErrSubprocessGateClosed）→ nil（**有意差异**，见文件头与 docs §12.16）
func (d Deps) HeadCommit(root string) (*string, error) {
	result, err := d.Runner([]string{"git", "-C", root, "rev-parse", "HEAD"}, HeadCommitTimeout)
	if err != nil {
		if errors.Is(err, ErrSubprocessGateClosed) {
			return nil, nil
		}
		return nil, err
	}
	if result.Code != 0 {
		return nil, nil
	}
	// `result.stdout.strip() or None`：Python 的 `.strip()` 与 `strings.TrimSpace` 只差
	// `\x1c-\x1f` 四个控制字符（`str.isspace()` 认、`unicode.IsSpace` 不认）—— 真机上的
	// `git rev-parse` 输出不会有它们，登记在案。
	text := strings.TrimSpace(result.Stdout)
	if text == "" {
		return nil, nil
	}
	return &text, nil
}

// HeadCommitTimeout 是参考实现里写死的 `timeout=30`。
const HeadCommitTimeout = 30 * time.Second

// PrepareProject 复刻 `prepare_project(location, dest_dir=None)`：本地目录或 git URL → ProjectProfile。
//
// `destDir`（v0.41.0）：git URL 的**克隆目标目录**（用户在部署前确认的"部署到哪个路径下"）。
// 给了就克隆到那里，不给仍用项目缓存目录。**本地目录形态忽略该参数**
// （本地项目就地部署，不会被搬到别处）。
func (d Deps) PrepareProject(location string, destDir *string) (*models.ProjectProfile, error) {
	warnings := []string{}
	var gitURL *string
	text := ""
	if normalized := NormalizeLocation(location); normalized != nil {
		text = *normalized
	}
	if text == "" {
		return nil, &EmptyLocationError{}
	}

	root := ""
	if LooksLikeGitURL(text) {
		// ── git URL 分支：**进门第一步**就是闸门（克隆会出网）────────────────
		if !gateenv.On(d.GateEnv, EnvAllowClone) {
			return nil, ErrCloneGateClosed
		}
		dest := ""
		if destDir != nil {
			dest = d.ExpandUser(hostPathStr(*destDir))
			if d.DetectFS.Exists(dest) && len(d.DetectFS.ListDir(dest)) > 0 {
				// v0.56.49（跨会话复用 / 增量部署）：**同一个仓库的已有克隆**不是错误 ——
				// 用户就是想在这个目录上"再来一次"（真机：同一项目 3 次部署、每次重新 clone
				// + mvn package + npm install 2320 包）。同源 → 就地复用；别的仓库/杂物才拦。
				//
				// **判定不了就响亮说**（`ErrReuseGateClosed`）：这条判据要真跑
				// `git -C <dest> rev-parse --is-inside-work-tree` —— 闸门关着时把"不知道"
				// 折成"不是同一个仓库"会直接骗用户（他会看到"该目录已存在且非空"），
				// 所以这里进门第一步就查闸门（docs §10.4 第 72/75 条）。
				if !gateenv.On(d.GateEnv, EnvAllowSubprocess) {
					return nil, reuse.ErrReuseGateClosed
				}
				if d.Reuse.SameOrigin(dest, &text) {
					warnings = append(warnings, fmt.Sprintf(
						"%s 里已有**同一个仓库**的克隆 → 直接复用"+
							"（不重新 clone；需要更新时用 git pull）", dest))
				} else {
					return nil, &DestNotEmptyError{Dest: dest, Other: d.Reuse.RemoteOf(dest)}
				}
			}
		} else {
			digest := sha1.Sum([]byte(text))
			dest = hostJoin(hostJoin(d.AppDir(), "projects"),
				RepoName(text)+"-"+hex.EncodeToString(digest[:])[:10])
		}
		if !d.DetectFS.Exists(dest) {
			if err := d.FS.MkdirAll(filepath.Dir(dest)); err != nil {
				return nil, err
			}
			if err := d.CloneInto(text, dest, &warnings); err != nil {
				// 清理失败留下的半成品（`shutil.rmtree(dest, ignore_errors=True)`）
				_ = d.FS.RemoveAll(dest)
				return nil, err
			}
		}
		root = d.DetectFS.Resolve(dest)
		gitURL = &text
	} else {
		root = d.DetectFS.Resolve(d.ExpandUser(hostPathStr(text)))
		if !d.DetectFS.IsDir(root) {
			return nil, &NotADirectoryError{Location: text}
		}
		// 「目录为空」的提示由 `BuildProfile` 统一给（v0.56.52：单一来源）
	}
	return d.BuildProfile(root, gitURL, warnings)
}

// CloneInto 复刻 `_clone(url, dest, notes=…, say=None)`：克隆 + 走代理时留一条**用户可见**的告警。
//
// 参考实现在这里 `from deployfix import netproxy` 之后调 `netproxy.clone(url, dest, say=say)`，
// 失败的形状是 `RuntimeError(f"git clone 失败（{url}）: {detail}\n（已尝试：{tried}）")`。
//
// **进门第一步是闸门**：关着时回 `ErrCloneGateClosed`（不碰 `CloneRepo`、不返回那个
// "试过了都失败"的形状）。导出是因为金标重放要能单独调它（参考侧也是单独调 `_clone`）。
func (d Deps) CloneInto(url, dest string, notes *[]string) error {
	if !gateenv.On(d.GateEnv, EnvAllowClone) {
		return ErrCloneGateClosed
	}
	result := d.CloneRepo(url, dest, nil)
	if !result.OK {
		tried := []string{}
		for _, attempt := range result.Attempts {
			if attempt.Proxy != "" {
				tried = append(tried, attempt.Proxy)
			} else {
				tried = append(tried, "直连")
			}
		}
		joined := strings.Join(tried, "、")
		if joined == "" {
			joined = "直连"
		}
		detail := pytext.TruncateRunes(strings.TrimSpace(result.Err), 500)
		return fmt.Errorf("git clone 失败（%s）: %s\n（已尝试：%s）", url, detail, joined)
	}
	if result.Proxy != "" && notes != nil {
		*notes = append(*notes, fmt.Sprintf(
			"直连不可达，本次克隆自动走了代理 %s（应用只对这次命令生效，没有改你的 git 全局配置）",
			result.Proxy))
	}
	return nil
}

// ── 画像推导（`_build_profile`）─────────────────────────────────────────────

// BuildProfile 复刻 `_build_profile(root, git_url, warnings)`：按**已经就位的目录**推导画像
// （形态 / 技术栈 / 健康目标 / 本地步骤）。
//
// 返回 error 的通道从 P2 第十八块起**只剩"装载点真的坏了"**这一档（YAML 与 k8s 解析都是
// 真实现，各自的解析失败按参考实现的既有分支吞掉）；`/api/v1/detect` 那边仍然把 error
// 折成 `识别失败：…`（用户可见），绝不静默给半份画像。
func (d Deps) BuildProfile(root string, gitURL *string, warnings []string) (*models.ProjectProfile, error) {
	profile, entries, err := d.buildProfileAt(root, gitURL, warnings)
	if err != nil {
		return nil, err
	}
	// v0.56.106（真机事故 `s492ac7e53a` 的第 2 条）：**项目根不随 clone 下移**。
	//
	// 现场的目录是用户在接入时给的 `D:\LabSystem`（当时是空的），agent 随后把仓库 clone 到
	// `D:\LabSystem\RuoYi-Vue3\`。本函数的探测面**全是"根 + 固定白名单子目录"**
	// （`ComposeDirs` / `ScriptDirs` / `LocalSubdirs` …，见 detect.go），没有一个表认得
	// "任意一个仓库名目录" ⇒ 形态恒 `unknown`、技术栈恒空、健康目标恒空 ⇒ 整场会话每次
	// `verify_probe` 都落到 `VerifyScript` 的"无端口观测目标"（见 tools/verifytools.go 的
	// `noTargetNextSteps` 与 verify/script.go 的 v0.56.99 判据）。
	//
	// 判据刻意收得很紧（三条同时成立才下移）：**只在这一层认不出形态时**才看、**根下恰好
	// 一个条目**、那个条目是**不是保留名的目录**。再加一条"下移后真的认出了什么才采纳"——
	// 否则"根下只有一个 build/ 目录"这类形状会被无端改根。
	//
	// 为什么放在这一层而不是 `DetectDeployMethod` / `DetectStacks` 里：那两个函数是
	// detect 金标逐个冻结「读了哪些机器」的函数（`calls` 台账逐条对账），在它们内部加一次
	// 读盘会打红 18 条 `detect_deploy_method` 金标 —— 而这里复用了 `buildProfileAt` **本来
	// 就要做的那一次 `ListDir(root)`**（`entries`），谓词不命中时**一个字节的多余询问都没有**。
	if profile.DeployMethod != "unknown" || len(profile.Stacks) > 0 {
		return profile, nil
	}
	nested := d.nestedProjectRoot(root, entries)
	if nested == "" {
		return profile, nil
	}
	note := "项目根下只有一个子目录「" + baseName(nested) + "」：已按它作为项目根重新识别" +
		"（接入时给的那个目录本身没有项目文件）"
	inner, _, err := d.buildProfileAt(nested, gitURL, append(append([]string{}, warnings...), note))
	if err != nil {
		// 探测失败不抛：接入时那份结论照样可用，下一次刷新还会再试。
		return profile, nil
	}
	if inner.DeployMethod == "unknown" && len(inner.Stacks) == 0 {
		// 下移之后还是认不出 —— 说明那个子目录也不是项目，保持原结论（连告警都不加）。
		return profile, nil
	}
	return inner, nil
}

// DetectDeployMethodDeep 是 `DetectDeployMethod` 的**深一层**版本（v0.56.106，②）：
// 根上认不出形态、且根下恰好一个非保留名子目录时，按那个子目录再认一次。
//
// 它**不进金标分派**（`detect_deploy_method` 那 18 条逐条冻结「读了哪些机器」，
// 在里面加读盘会把台账全打红）；只有"现读形态"的接缝
// （`tools.ToolContext.RecheckDeployMethod`，由 `web/run.go` 接上）用它。
//
// 为什么需要它：只改 `BuildProfile` 的话，形态只在**接入时**与**终局刷新时**被重探，
// 而 agent 是在会话中途 clone 的 —— 那期间每一次 `verify_probe` 现读出来的都还是
// `unknown`，于是仍落到 `VerifyScript` 的空转分支（真机 `s492ac7e53a` 就是这么卡住的）。
func (d Deps) DetectDeployMethodDeep(root string) (string, *string, *string) {
	method, composeFile, dockerfile := d.DetectDeployMethod(root, "")
	if method != "unknown" {
		return method, composeFile, dockerfile
	}
	nested := d.nestedProjectRoot(root, d.DetectFS.ListDir(root))
	if nested == "" {
		return method, composeFile, dockerfile
	}
	return d.DetectDeployMethod(nested, "")
}

// nestedProjectRoot 找出「项目根应当下移」的那一层（v0.56.106，②）。
//
// `entries` 是**已经读过的** `ListDir(root)`（子项全路径）—— 传进来而不是自己再读一次，
// 是为了让 `BuildProfile` 的读盘台账在"不命中"时与老实现逐条一致（detect 金标把每一次
// 询问都冻进了 `calls`）。返回 `""` = 不下移。
//
// 判据（同时成立）：
//  1. 根下**恰好一个**子项；
//  2. 它是目录（`IsDir`；真机 Windows 上是宿主语义，见 detect.go 文件头）；
//  3. 它的名字**不在**形态探测自己会翻的那些表里（`DockerfileDirs`/`ComposeDirs`/`ScriptDirs`/
//     `SystemdDirs`/`K8sManifestDirs`/`StackSubdirs`/兄弟仓库跳过表），也不是隐藏目录。
//
// 第 3 条是"不要抢探测器自己已经认得的路"：`/proj/k8s` 这种保留名子目录，根探测本来就
// 会主动进去看，下移只会把 `k8s` 当成项目根、把 `k8s/k8s` 当清单目录 —— 更糟。
func (d Deps) nestedProjectRoot(root string, entries []string) string {
	if len(entries) != 1 {
		return ""
	}
	entry := strings.TrimRight(entries[0], "/\\")
	if entry == "" {
		return ""
	}
	name := baseName(entry)
	if name == "" || strings.HasPrefix(name, ".") || nestedReservedDir(name) {
		return ""
	}
	sub := entry
	if !strings.ContainsAny(sub, "/\\") {
		// 有的 DetectFS 实现只回裸名（接口允许"子项全路径"，但不强制）——
		// 裸名时按根拼一下，免得后面的 IsDir 问错对象。
		sub = hostJoin(root, entry)
	}
	if !d.DetectFS.IsDir(sub) {
		return ""
	}
	return sub
}

// nestedReservedDir 判"这个名字是形态探测自己会翻的保留名"（与 detect.go 的表同源，
// **不另造第二份名单**：新增一个探测目录时这里自动跟上）。
func nestedReservedDir(name string) bool {
	for _, table := range [][]string{
		DockerfileDirs, ComposeDirs, ScriptDirs, SystemdDirs, K8sManifestDirs,
		StackSubdirs, LocalSubdirs,
	} {
		for _, item := range table {
			if strings.EqualFold(item, name) {
				return true
			}
		}
	}
	// 兄弟仓库探测自己的跳过表是个 map（`SiblingRepoSkipDirs`），单独问一句。
	for skip := range SiblingRepoSkipDirs {
		if strings.EqualFold(skip, name) {
			return true
		}
	}
	return false
}

// buildProfileAt 是 `BuildProfile` 的老实现（逐字未改，只改了名字与返回值）：
// 额外回吐它本来就做过的那一次 `ListDir(root)` 的结果，供 `nestedProjectRoot` 复用。
func (d Deps) buildProfileAt(root string, gitURL *string,
	warnings []string) (*models.ProjectProfile, []string, error) {
	if warnings == nil {
		warnings = []string{}
	}
	stacks := d.DetectStacks(root)
	method, composeFile, dockerfile := d.DetectDeployMethod(root, "")
	// `with contextlib.suppress(OSError): empty_dir = not any(root.iterdir())`
	//
	// **登记在案**：读不了的目录在参考实现里 `empty_dir` 保持 False（异常被 suppress），
	// 而 Go 的 `ListDir` 把"读不了"与"空"折成同一个结果（返回 nil）→ 会多一句"目录为空"。
	// 真机上那要求"目录存在但读不了"，且同一个目录后面的形态识别本来也都会失败。
	// v0.56.106：这一句原来是 `len(d.DetectFS.ListDir(root))` —— 改成先读一次存进
	// `entries` 并回吐给调用方，**读盘次数与顺序都没变**（同一个位置、同一问），只是把
	// "读到的这一份"复用给了 `nestedProjectRoot`（否则那里要再问一次，detect 金标的
	// `calls` 台账就会多一条 `iterdir`）。
	entries := d.DetectFS.ListDir(root)
	emptyDir := len(entries) == 0
	staticHint := false
	if emptyDir {
		warnings = append(warnings, WarnEmptyDir)
	}
	// M5 · A4（v0.56.186）：只有 index.html / 静态资源、没有任何构建标记 ⇒ 按 local 记，
	// 子类 `static`（**不新增 DeployMethods 枚举值**：静态站仍记作 local）。
	//
	// 判据只用上面那一次 `ListDir` 已经读到的 entries（零额外读盘，detect 金标的 calls 台账不动）。
	// 认出来之后上面那支"形态不支持"的告警就不再成立（静态站是**认得出**的 local 形态）。
	if looksLikeStaticSite(method, emptyDir, entries) {
		method = "local"
		staticHint = true
	}
	if method == "unknown" {
		// v0.56.52：目录还空着时"未识别到 docker-compose.yml…"会误导 —— 空目录说清楚
		// "接入时没有项目文件、就位后会自动重新识别"；非空才是真的形态不支持。
		if emptyDir {
			warnings = append(warnings, WarnEmptyUnknown)
		} else {
			warnings = append(warnings, WarnNoManifest)
		}
		for _, marker := range ServerlessMarkers {
			if d.DetectFS.IsFile(hostJoin(root, marker)) {
				warnings = append(warnings, serverlessNote(marker))
				break
			}
		}
	}
	// M5 · A4：纯静态站**没有构建步骤**（不只是"没认出技术栈"）⇒「本地构建命令需人工确认」
	// 那句话在这里是假的，不提。静态站该做什么由 `DeriveLocalSteps("static", …)` 说清。
	if len(stacks) == 0 && method == "local" && !staticHint {
		warnings = append(warnings, WarnNoStack)
	}

	healthTargets, err := d.DeriveHealthTargets(composeFile, PrimaryStack(stacks))
	if err != nil {
		return nil, nil, err
	}
	localHint := ""
	localSteps := []string{}
	scriptDerived := false
	if method == "script" {
		steps, port := d.DeriveScriptSteps(root, "")
		localSteps = append(localSteps, steps...)
		healthTargets = addDerivedPort(healthTargets, port, "script")
		// v0.56.173（CURRENT.md 下一轮候选 ②）：默认名脚本在上面已经找到并读过盘，记一笔 ——
		// 下面那段宽搜（`FindRunScript`）对 script 形态只会找回同一个文件（它先试 `FindScript`），
		// 再推一次端口就是把同一份文件**第二次**读进内存，省掉它。
		scriptDerived = len(steps) > 0
	}
	if method == "local" {
		// 多组件 monorepo：主组件 + 次级组件（backend/frontend 等）分段步骤与健康目标
		kinds := d.DetectLocalKinds(root)
		// 参考实现：`next((k for label, k in kinds if not label), detect_local_kind(root))`
		// —— **默认值是先求值的**（`next` 的 default 参数在调用前算好），所以
		// `detect_local_kind(root)` 这一次**总是**会发生（照抄，不许"顺手省掉一次读机器"，
		// docs §10.4 第 83 条同族）。
		localHint = d.DetectLocalKind(root)
		for _, item := range kinds {
			if item.Label == "" {
				localHint = item.Kind
				break
			}
		}
		// M5 · A4：纯静态站没有构建标记（`DetectLocalKind` 回 unknown）⇒ 子类记 `static`，
		// 步骤由 `DeriveLocalSteps("static", root)` 给（`python -m http.server` / `npx serve`）。
		// 只有"一个组件都没认出来"时才算：多组件 monorepo 的主组件不能因为带了个 index.html 就被改掉。
		if staticHint && len(kinds) == 0 {
			localHint = LocalHintStatic
			steps, port := d.DeriveLocalSteps(LocalHintStatic, root)
			localSteps = append(localSteps, steps...)
			healthTargets = addDerivedPort(healthTargets, port, "local")
		}
		for _, item := range kinds {
			labeled := item.Label != ""
			target := root
			if labeled {
				target = hostJoin(root, item.Label)
			}
			steps, port := d.DeriveLocalSteps(item.Kind, target)
			if labeled {
				localSteps = append(localSteps,
					"", fmt.Sprintf("# 次级组件（%s，%s）:", item.Label, item.Kind))
			}
			localSteps = append(localSteps, steps...)
			service := item.Label
			if service == "" {
				service = "local"
			}
			healthTargets = addDerivedPort(healthTargets, port, service)
		}
		// 库项目提示：node 但没有任何服务类启动入口（纯库/工具包，如 express 本体）
		if localHint == "node" {
			if isPackageLibrary(d, hostJoin(root, "package.json")) {
				warnings = append(warnings, "疑似纯库项目（package.json 无服务启动脚本，也无 bin）："+
					"请指向具体的服务子模块目录后再部署")
			}
		}
	}
	if method == "systemd" {
		// systemd 部署：每个 *.service 单元名 → 一个健康目标（systemctl is-active）
		units := d.FindSystemdUnits(root)
		for _, unit := range units {
			healthTargets = append(healthTargets, models.HealthTarget{
				ServiceUnit: stringPtr(unit), ComposeService: stringPtr("systemd")})
		}
		if len(units) == 0 {
			warnings = append(warnings, "检测到 systemd 部署目录但未发现 *.service 单元")
		}
	}
	if method == "helm" || method == "k8s" {
		// V2.1 云原生：从工作负载清单提取 Deployment/StatefulSet 名与命名空间
		nsOverride, err := d.ReadNSOverride(root)
		if err != nil {
			return nil, nil, err
		}
		defaultNS := "default"
		if nsOverride != nil && *nsOverride != "" {
			defaultNS = *nsOverride
		}
		workloads, err := d.ParseWorkloads(d.FindK8sManifests(root), defaultNS)
		if err != nil {
			return nil, nil, err
		}
		for _, workload := range workloads {
			name, namespace := workload.Name, workload.Namespace
			healthTargets = append(healthTargets, models.HealthTarget{
				K8sApp: &name, K8sNamespace: &namespace,
				ComposeService: stringPtr("k8s:" + workload.Name)})
		}
		if len(workloads) == 0 {
			warnings = append(warnings, "检测到 helm/k8s 部署但未解析出工作负载（Deployment/StatefulSet）")
		}
		if method == "helm" {
			// v0.56.143（CURRENT.md 产品能力审查 P3）：接入期就把 chart 静态渲染一遍。
			// 渲染失败的报错里带着模板文件与行号，比等 helm install 在集群侧报错好定位得多；
			// 闸门关着 / 没装 helm 时静默跳过（"没做"不是"做失败"，同 D15）。
			if ok, lines := RenderHelmChart(d, root); !ok {
				warnings = append(warnings, lines...)
			}
		}
		if method == "k8s" {
			warnings = append(warnings, "云原生（k8s）排障 V2.1：只读探测优先（kubectl get/describe/logs），"+
				"写操作（apply）需计划审批；无集群环境自动降级为提示")
		}
	}
	if method == "script" || method == "systemd" || method == "local" {
		// 从启动脚本推断端口（Windows .ps1/.bat 与 Linux 脚本通用）
		if script := d.FindRunScript(root, ""); script != nil {
			// v0.56.159（CURRENT.md 下一轮候选 ①）：`script` 形态的端口目标上面已经追加过一次
			// （`DeriveScriptSteps` → `DeriveScriptPort`，对应参考实现 `discover.py:191-198`），
			// 这里再追加，画像表就打印成「script:18099, script:18099」，
			// `deployfix-check.yml` 里也是两条一模一样的 `port` 探针。
			// 只补「同端口 + 同标签」还没有的那一条。
			//
			// v0.56.171：标签按**实际方法名**标，不再一律写 `script` —— 一个 systemd 项目的端口
			// 被标成 `script:8080`，读画像的人会以为这是个启动脚本；`local` / `systemd` 的目标
			// 本来各按组件名 / 单元名标，这一条也不该例外。
			// v0.56.172：这条「从启动脚本再推一次端口」与上面各形态那一次推导合到一处
			// （`addDerivedPort`），同一个端口只留一条 —— 端口推导从此只有一处出口。
			// v0.56.173：script 形态且上面已经用默认名找到过脚本 ⇒ 这里 `FindRunScript` 找回的
			// 必然是同一个文件，端口一模一样（`addDerivedPort` 也会按端口去重掉）。省掉这次
			// `DeriveScriptPort`，就是省掉把同一个脚本再读一遍 —— 宽搜与 Windows 脚本告警照旧。
			if !(method == "script" && scriptDerived) {
				healthTargets = addDerivedPort(healthTargets, d.DeriveScriptPort(*script), method)
			}
			if suffix := strings.ToLower(pathSuffix(*script)); suffix == ".ps1" || suffix == ".bat" {
				warnings = append(warnings, fmt.Sprintf(
					"检测到 Windows 原生脚本 %s（经 WSL interop 执行）", filepath.Base(*script)))
			}
		}
	}
	// IIS 托管识别（web.config）：诚实提示，V1 不做自动排障（独立于部署方式判定）
	iisDirs := []string{root}
	for _, name := range LocalSubdirs {
		sub := hostJoin(root, name)
		if d.DetectFS.IsFile(hostJoin(sub, "web.config")) {
			iisDirs = append(iisDirs, sub)
		}
	}
	for _, dir := range iisDirs {
		if d.DetectFS.IsFile(hostJoin(dir, "web.config")) {
			// v0.56.148（CURRENT.md 产品能力审查 P6）：认出托管模型 + 给能照做的检查单。
			// 开关关着时仍是老那一句 —— 金标 detect 域冻着它，也冻着"调了哪些读"。
			if d.IISNotes {
				profile := readIISProfile(d, dir)
				warnings = append(warnings, iisNotes(profile)...)
				warnings = append(warnings, iisStateNotes(d, profile, dir)...)
			} else {
				warnings = append(warnings, "检测到 IIS 托管标记（web.config）：IIS 应用池型部署 V1 仅提示、"+
					"不做自动排障；可先按 local 构建方式排查")
			}
			break
		}
	}

	head, err := d.HeadCommit(root)
	if err != nil {
		return nil, nil, err
	}
	profile := models.NewProjectProfile(root)
	profile.GitURL = gitURL
	profile.HeadCommit = head
	profile.Stack = PrimaryStack(stacks)
	profile.Stacks = stacks
	profile.DeployMethod = method
	profile.ComposeFile = composeFile
	profile.Dockerfile = dockerfile
	profile.LocalHint = localHint
	profile.LocalSteps = localSteps
	profile.HealthTargets = healthTargets
	profile.Warnings = warnings
	return &profile, entries, nil
}

// isPackageLibrary 复刻 `_build_profile` 里那段"疑似纯库项目"的判据
// （`package.json` 无 dev/start/serve/run 启动脚本，也无 `bin`）。
//
// 读不到 / 不是 JSON 对象 → 不算（参考实现的 `except (OSError, ValueError): data = {}`）。
func isPackageLibrary(d Deps, pkg string) bool {
	if !d.DetectFS.IsFile(pkg) {
		return false
	}
	text, err := d.DetectFS.ReadText(pkg)
	if err != nil {
		return false
	}
	parsed, err := pyjson.DecodeObject([]byte(text))
	if err != nil {
		return false
	}
	scripts, _ := parsed.Get("scripts")
	table := map[string]any{}
	if item, ok := scripts.(*pyjson.Object); ok {
		for _, field := range item.Fields() {
			table[field.Key] = field.Value
		}
	}
	for _, key := range []string{"dev", "start", "serve", "run"} {
		if _, hit := table[key]; hit {
			return false
		}
	}
	bin, _ := parsed.Get("bin")
	return !truthyOf(bin)
}

// ── 刷新面（`refresh_facts`，P2 第十九块）─────────────────────────────────────

// RefreshFacts 复刻 `refresh_facts(profile)`（v0.56.42）：项目**真的就位之后**重新探测一次。
//
// 只覆盖"探测得来"的字段，且**只在拿到更好的结论时**覆盖（保守）：
//
//   - 目录不在了 → 原样返回（拿不到事实就不猜）；
//   - 重探结果三样都是 `unknown`（技术栈 / 部署方式 / 健康目标）→ 原样返回；
//   - `unknown` **不会**覆盖已有的有效值；
//   - `_STALE_WHEN_READY`（`StaleWhenReady`）那三条**接入期**告警在项目就位后撤掉 ——
//     用户问的「这两句是残留还是设计」的答案就是"接入时是实话、就位后必须撤"：
//     撤掉的结果卡片/会话记录不该再挂着过期的话。
//
// 两处**顺序**也是契约（金标按发生顺序记"读了哪些机器"）：
// ① `deploy_method != unknown` 先决定 stale 集合，② 再看目录空不空（`iterdir`）追加。
// **登记在案**：`iterdir` 抛 OSError 时参考实现把 stale 保持原样（`except OSError: pass`），
// 而 Go 的 `ListDir` 把"读不了"与"空"折成同一个结果（返回 nil）——与 `BuildProfile`
// 里那条同族登记一致。
func (d Deps) RefreshFacts(profile *models.ProjectProfile) (*models.ProjectProfile, error) {
	root := hostPathStr(profile.Root)
	if !d.DetectFS.IsDir(root) {
		return profile, nil
	}
	fresh, err := d.BuildProfile(root, profile.GitURL, []string{})
	if err != nil {
		return nil, err
	}
	if fresh.Stack == "unknown" && fresh.DeployMethod == "unknown" && len(fresh.HealthTargets) == 0 {
		return profile, nil
	}
	stale := map[string]bool{}
	if fresh.DeployMethod != "unknown" {
		stale[WarnNoManifest] = true
		stale[WarnEmptyUnknown] = true
	}
	if len(d.DetectFS.ListDir(root)) > 0 {
		stale[WarnEmptyDir] = true
		stale[WarnEmptyUnknown] = true
	}
	warnings := []string{}
	for _, item := range profile.Warnings {
		if !stale[item] {
			warnings = append(warnings, item)
		}
	}
	for _, item := range fresh.Warnings {
		if !slices.Contains(warnings, item) {
			warnings = append(warnings, item)
		}
	}
	updated := *profile
	updated.Warnings = warnings
	// v0.56.106（②）：根下移之后 `fresh.Root` 可能是**子目录**（`D:\LabSystem\RuoYi-Vue3`）。
	// 这一格不跟着走，刷新出来的形态/技术栈/健康目标就会指向"根在上一层的那个空目录"，
	// 下一轮 `verify_probe` 照样读不到端口目标 —— 下移只在一处生效等于没做。
	if fresh.Root != "" && fresh.Root != profile.Root {
		updated.Root = fresh.Root
	}
	if fresh.Stack != "unknown" {
		updated.Stack = fresh.Stack
		updated.Stacks = fresh.Stacks
	}
	if fresh.DeployMethod != "unknown" {
		updated.DeployMethod = fresh.DeployMethod
		updated.ComposeFile = orPath(fresh.ComposeFile, profile.ComposeFile)
		updated.Dockerfile = orPath(fresh.Dockerfile, profile.Dockerfile)
	}
	if len(fresh.HealthTargets) > 0 {
		updated.HealthTargets = fresh.HealthTargets
	}
	if len(fresh.LocalSteps) > 0 {
		updated.LocalSteps = fresh.LocalSteps
	}
	if fresh.LocalHint != "" {
		updated.LocalHint = fresh.LocalHint
	}
	if fresh.HeadCommit != nil {
		updated.HeadCommit = fresh.HeadCommit
	}
	return &updated, nil
}

// orPath 复刻 `fresh.compose_file or profile.compose_file`（Python 的 `or` 对空串也回落）。
func orPath(fresh *string, old *string) *string {
	if fresh == nil || *fresh == "" {
		return old
	}
	return fresh
}

// ── 项目事实快照（`facts_of` / `access_points`）─────────────────────────────
// httpsPorts `_HTTPS_PORTS`：这些端口给 `https://` 的地址。
var httpsPorts = []int{443, 8443}

// accessPoints 复刻 `access_points(profile)`：能在**本机浏览器里真正打开**的地址。
//
// 判据（拿不准就不给，绝不给点不开的链接）：
//   - 本地直跑 / script / deps：服务就在宿主上 → `http://localhost:<port>`；
//   - compose / dockerfile：只有**宿主端口映射**（`ports:`）才能从宿主访问，`expose:` 是镜像内部端口 → 不给；
//   - k8s / systemd：端口不是宿主 HTTP 端口 → 不给。
func accessPoints(profile *models.ProjectProfile) []any {
	method := strings.ToLower(profile.DeployMethod)
	out := []any{}
	seen := map[int]bool{}
	for _, target := range profile.HealthTargets {
		if target.Port == nil {
			continue
		}
		port := *target.Port
		if port <= 0 || seen[port] {
			continue
		}
		origin := target.Origin
		hostSide := method == "local" || method == "script" || method == "deps" ||
			((method == "compose" || method == "dockerfile") && origin == "ports")
		if !hostSide {
			continue
		}
		seen[port] = true
		scheme := "http"
		for _, candidate := range httpsPorts {
			if port == candidate {
				scheme = "https"
				break
			}
		}
		label := ""
		if target.ComposeService != nil {
			label = *target.ComposeService
		}
		kind := method
		if kind == "" {
			kind = "unknown"
		}
		out = append(out, pyjson.NewObjectFrom(
			pyjson.F("label", label),
			pyjson.F("port", port),
			pyjson.F("url", fmt.Sprintf("%s://localhost:%d", scheme, port)),
			pyjson.F("kind", kind),
		))
	}
	return out
}

// AccessPoints 是 `access_points` 的导出入口（`internal/httpapi` 与验收程序也会用）。
func AccessPoints(profile *models.ProjectProfile) []any { return accessPoints(profile) }

// FactsOf 复刻 `facts_of(profile)`：项目事实快照（结果卡片 / 「我的项目」登记 / 会话记录共用一份口径）。
//
// **键序是契约**（参考实现那个 dict 字面量）→ 返回保序对象（docs §10.4 第 77 条）。
func FactsOf(profile *models.ProjectProfile) *pyjson.Object {
	return pyjson.NewObjectFrom(factsFields(profile)...)
}

// factsFields `facts_of` 的键值序列（`DetectedFacts` 要在前面插一个 `ok`）。
func factsFields(profile *models.ProjectProfile) []pyjson.Field {
	labels := []string{}
	for _, target := range profile.HealthTargets {
		label := ""
		if target.ComposeService != nil {
			label = *target.ComposeService
		}
		if target.Port != nil && *target.Port != 0 {
			// 参考实现是 `f"{t.compose_service}:{t.port}"` —— **缺 compose_service 时是 "None"**
			// （不是空串：f-string 打的是属性原值）。这一条有金标用例钉住。
			name := "None"
			if target.ComposeService != nil {
				name = *target.ComposeService
			}
			labels = append(labels, name+":"+strconv.Itoa(*target.Port))
			continue
		}
		labels = append(labels, label)
	}
	kept := []any{}
	for _, label := range labels {
		if label != "" {
			kept = append(kept, label)
		}
	}
	port := 0
	for _, target := range profile.HealthTargets {
		if target.Port != nil && *target.Port != 0 {
			port = *target.Port
			break
		}
	}
	composeFile := ""
	if profile.ComposeFile != nil {
		composeFile = *profile.ComposeFile
	}
	gitURL := ""
	if profile.GitURL != nil {
		gitURL = *profile.GitURL
	}
	headCommit := ""
	if profile.HeadCommit != nil {
		headCommit = *profile.HeadCommit
	}
	return []pyjson.Field{
		pyjson.F("root", profile.Root),
		pyjson.F("stack", orUnknown(profile.Stack)),
		pyjson.F("stacks", pyjson.AsList(profile.Stacks)),
		pyjson.F("deploy_method", orUnknown(profile.DeployMethod)),
		pyjson.F("local_hint", profile.LocalHint),
		pyjson.F("compose_file", composeFile),
		pyjson.F("health_targets", kept),
		pyjson.F("endpoints", accessPoints(profile)),
		pyjson.F("warnings", pyjson.AsList(profile.Warnings)),
		pyjson.F("port", port),
		pyjson.F("git_url", gitURL),
		pyjson.F("head_commit", headCommit),
	}
}

// DetectedFacts 是 `POST /api/v1/detect` 的响应体：`{"ok": True, **facts_of(profile)}`
// （**ok 在最前**，键序是契约）。
func DetectedFacts(profile *models.ProjectProfile) *pyjson.Object {
	fields := append([]pyjson.Field{pyjson.F("ok", true)}, factsFields(profile)...)
	return pyjson.NewObjectFrom(fields...)
}

// ── `/api/v1/detect` 的路由体（`web/app.py` 的 `v1_detect`）──────────────────

// DetectBadLocationError 对应路由里那句"只认本机已存在的目录"的 400。
type DetectBadLocationError struct{ Location string }

func (e *DetectBadLocationError) Error() string {
	return "只能识别本机已存在的目录：" + e.Location
}

// DetectFailedError 对应路由里 `except Exception as exc` 那条 400（`识别失败：{exc}`）。
type DetectFailedError struct{ Cause error }

func (e *DetectFailedError) Error() string { return "识别失败：" + e.Cause.Error() }

// Unwrap 让调用方（诊断/验收）还能 `errors.Is` 到底层那条 error（例如复用闸门那一条）。
func (e *DetectFailedError) Unwrap() error { return e.Cause }

// DetectProject 是 `POST /api/v1/detect` 的**路由体**：现算一个本机已存在目录的项目事实。
//
// 参考实现（`web/app.py`）：
//
//	target = Path(str(body.location or "")).expanduser()
//	if not body.location or not target.is_dir():
//	    return JSONResponse({"message": f"只能识别本机已存在的目录：{body.location}"}, 400)
//	try:    profile = prepare_project(str(target))
//	except Exception as exc: return JSONResponse({"message": f"识别失败：{exc}"}, 400)
//	return {"ok": True, **facts_of(profile)}
//
// 两条 400 的**文案**是路由自己拼的（各有专用错误类型），HTTP 层原样回
// `{"message": …}`（**不是** FastAPI 的 `{"detail": …}`）。返回值是**保序对象**
// （`ok` 在最前，§10.4 第 77 条）。
func (d Deps) DetectProject(location string) (*pyjson.Object, error) {
	target := d.ExpandUser(hostPathStr(location))
	if location == "" || !d.DetectFS.IsDir(target) {
		return nil, &DetectBadLocationError{Location: location}
	}
	profile, err := d.PrepareProject(target, nil)
	if err != nil {
		return nil, &DetectFailedError{Cause: err}
	}
	return DetectedFacts(profile), nil
}

// ── 小工具 ──────────────────────────────────────────────────────────────────

// orUnknown 复刻 `x or "unknown"`。
func orUnknown(text string) string {
	if text == "" {
		return "unknown"
	}
	return text
}

// stringPtr 取字符串地址（`models.HealthTarget` 的字段是 `*string`）。
func stringPtr(text string) *string { return &text }

// addDerivedPort 把「从启动脚本推出来的端口」加进健康目标，同一个端口只加一次。
//
// v0.56.172（CURRENT.md 下一轮候选 ④）：端口推导原本有两个出处 —— 按形态那一次
// （`DeriveScriptSteps` / `DeriveLocalSteps`）和兜底那一次（`FindRunScript` +
// `DeriveScriptPort`）。两处各自 append，全靠调用处记得先查重；现在合成这一个出口，
// 查重和 append 绑在一起，谁都不会忘。
//
// 判重只看端口：端口是「从哪个门进这个服务」的唯一标识，同端口两条只会让画像表和
// `deployfix-check.yml` 看起来像两个服务。标签（`script` / `local` / 组件名 / 单元名）
// 仍按实际形态写，`port` 为空就不加（那是「推不出来」，不是「没有端口」）。
func addDerivedPort(targets []models.HealthTarget, port *int, label string) []models.HealthTarget {
	if port == nil || hasTargetPort(targets, *port) {
		return targets
	}
	return append(targets, models.HealthTarget{Port: port, ComposeService: stringPtr(label)})
}

// hasTargetPort 报告 `healthTargets` 里是否已经有「这个端口」。
//
// v0.56.159 只认 `script` 标签，用来去重 `script` 形态自己那一次重复；v0.56.171 把标签改成
// 按实际方法名标之后改成「端口 + 标签」这一对；v0.56.172 又收回成「只看端口」——
// 一个端口就是一次观测，两条同端口不同标签的记录只会让画像表看起来像两个服务，
// 而它们其实是同一个监听点。语义不同的判断留在 `addDerivedPort` 的注释里。
func hasTargetPort(targets []models.HealthTarget, port int) bool {
	for _, target := range targets {
		if target.Port != nil && *target.Port == port {
			return true
		}
	}
	return false
}

// hostPathStr 复刻 `str(Path(text))` 的**宿主词法**归一（pathlib 的构造期归一）。
//
// 为什么需要：参考实现把 `Path(location)` 再交给 `.expanduser()` / `.resolve()`，
// 而注入点记录的是 `str(self)` —— 所以 `""` 必须变成 `"."`、`"a//b/"` 必须变成 `"a/b"`。
//
// 与 `pytext.PosixPathNormalize` 的差别：那一个是**整层 POSIX**（反斜杠不是分隔符），
// 这一层是**宿主语义**（Windows 上按 `\` 切、带盘符）—— 与 `hostJoin` / `pathStem` 同一口径
// （docs §10.4 第 90 / 104 条）。`..` **原样保留**（`filepath.Clean` 会吃掉它，不许换）。
//
// **P2 第二十块收口**：实现已搬到 `internal/hostpath`（全仓库唯一一份），这里只转发
// （docs §10.4 第 122 条登记的欠账就此销账）。
func hostPathStr(text string) string { return hostpath.Str(text) }

// pathlibStem 复刻 `Path(segment).stem`（**已经切掉分隔符的单段名字**）。
//
// 与 `pathStem`（走 `filepath.Base`）的差别：`pathlib` 对 `.` / `""` 给空串，
// 而 `filepath.Base(".")` 给 `"."` —— 这一条 `_repo_name` 会用
// （`Path("").stem == ""` → 名字回落到 `repo`）。
func pathlibStem(segment string) string {
	if segment == "" || segment == "." {
		return ""
	}
	index := strings.LastIndex(segment, ".")
	if index <= 0 || index >= len(segment)-1 {
		return segment
	}
	return segment[:index]
}
