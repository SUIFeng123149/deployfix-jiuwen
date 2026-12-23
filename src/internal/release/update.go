package release

import (
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"strings"

	"deployfix/src/internal/pyjson"
)

// versionPattern 复刻参考实现那个正则：`re.findall(r"\d+\.\d+(?:\.\d+)*", output)`。
//
// 注意它**要求至少两段**（`"0.57"` 能匹配、`"57"` 不能）—— 这一条在"从 `version`
// 输出里取版本号"时是真判据（取错就会拿一个乱七八糟的数字去比对）。
var versionPattern = regexp.MustCompile(`\d+\.\d+(?:\.\d+)*`)

// 这一份是**更新检查与下载**：`check_update` / `download_package` / `installation_form`
// / `_stage_and_probe` / `apply_update` 的那几条路。
//
// 两处**闸门**（默认关着）在这里的"进门第一步"就生效：
//
//	查清单 / 下载    DEPLOYFIX_RELEASE_ALLOW_NETWORK
//	下载落盘         DEPLOYFIX_RELEASE_ALLOW_WRITE
//
// 关着时如实回"这一步没做（闸门未开：…=1）"，**不返回**参考实现里
// "查不到就当没更新（None）"那个形状。

// CheckUpdateOptions 是 `check_update` 的入参（**默认值就是参考实现的默认值**）。
type CheckUpdateOptions struct {
	Current     string
	PlatformKey string
	TTLSeconds  float64
	HasTTL      bool
	Force       bool
	Timeout     float64
	Format      string
}

// DefaultCheckOptions 是"调用方什么都没给"时的默认值（`ttl_s=DEFAULT_TTL_S` / `timeout=3.0`）。
func DefaultCheckOptions() CheckUpdateOptions {
	return CheckUpdateOptions{TTLSeconds: DefaultTTLS, HasTTL: true, Timeout: 3.0}
}

// CheckUpdate 查一次更新。
//
// 返回 `(info, error)`：
//
//   - `(nil, nil)` = **没有更新或没查到**（参考实现的 `None`）；
//   - `(nil, GateClosedError)` = 闸门关着，这一步**没做**（**不是**"查过了没更新"）；
//   - `(info, nil)` = 真的有新版本。
//
// 语义逐条照抄参考实现：
//
//  1. `current` 为空 → 取包版本（**由调用方传进来**：Go 侧没有 `deployfix.__version__`
//     这个模块级事实源，`internal/version` 不在本层职责里 —— 登记在有意差异里）；
//  2. `platform_key` 为空 → `deps.PlatformKey()`（= `client_packaging.platform_key()`）；
//  3. `is_enabled(config)` 为假 → 直接 `nil`（**没配置地址 = 关闭**，这不是闸门）；
//  4. `force=False` 且 `ttl_s > 0` 且距上次成功外呼不到 `ttl_s` → 回缓存的结论（节流）；
//  5. 只在**真查出**"有新版本"时写状态 —— 但节流记录**任何一次成功的外呼**。
func CheckUpdate(deps Deps, config *pyjson.Object, opts CheckUpdateOptions) (*UpdateInfo, error) {
	if !opts.HasTTL {
		opts.TTLSeconds = DefaultTTLS
	}
	if opts.Timeout == 0 {
		opts.Timeout = 3.0
	}
	current := opts.Current
	if current == "" {
		current = PackageVersion()
	}
	platformKey := opts.PlatformKey
	if platformKey == "" {
		platformKey = deps.PlatformKey()
	}
	if !IsEnabled(config) {
		return nil, nil
	}
	if GateClosedNetwork(deps.GateEnv) {
		return nil, ErrNetworkGateClosed
	}

	state := LastCheck(deps, config)
	now := deps.Time()
	if !opts.Force && opts.TTLSeconds > 0 &&
		(now-pyFloat(state, "checked_at")) < opts.TTLSeconds {
		cached := objOf(mustGet(state, "update"))
		if cached == nil {
			return nil, nil
		}
		return updateInfoFromDict(cached), nil
	}

	url := ManifestURL(config)
	raw, err := deps.HTTPGet(url, opts.Timeout)
	if err != nil {
		return nil, nil // noqa：更新检查不许影响主流程（参考实现的 `except Exception: return None`）
	}
	obj, decodeErr := pyjson.DecodeObject([]byte(raw))
	if decodeErr != nil {
		return nil, nil
	}
	manifest := ManifestFromDict(obj)
	info := UpdateFromManifest(manifest, current, platformKey, opts.Format)

	payload := pyjson.NewObjectFrom(
		// **复刻 `json.dumps(1758370000.0)` 的字面量**：Go 的 float64 默认走
		// `%g` 会打成 `1.75837e+09`，而参考实现给的是 `1758370000.0`
		// （状态文件是**人也会看**的，这个字节形状进契约）。
		pyjson.F("checked_at", json.Number(pyFloatLiteral(now))),
		pyjson.F("manifest_url", url),
		pyjson.F("latest", manifest.Version),
		pyjson.F("formats", pyjson.AsList(manifest.AvailableFormats(platformKey))),
	)
	if info != nil {
		payload.Set("update", info.ToDict())
	} else {
		payload.Set("update", nil)
	}
	_ = writeState(deps, config, payload)
	return info, nil
}

// updateInfoFromDict 复刻 `UpdateInfo(**cached)`（读节流缓存里那一份）。
func updateInfoFromDict(obj *pyjson.Object) *UpdateInfo {
	if obj == nil {
		return nil
	}
	return &UpdateInfo{
		Current:   pyStr(obj, "current"),
		Available: pyStr(obj, "available"),
		Channel:   pyOrStr(pyStr(obj, "channel"), DefaultChannel),
		Platform:  pyStr(obj, "platform"),
		URL:       pyStr(obj, "url"),
		SHA256:    pyStr(obj, "sha256"),
		SizeBytes: pyInt(obj, "size_bytes"),
		Notes:     pyStr(obj, "notes"),
		Required:  pyBool(obj, "required"),
		Format:    pyStr(obj, "format"),
	}
}

// writeState 复刻 `_write_state(config, payload)`：
//
//   - `state_path(config).parent.mkdir(parents=True, exist_ok=True)`
//   - `write_text(json.dumps(payload, ensure_ascii=False, indent=2))`
//   - **写不进去也不该影响使用**（`except OSError: return`）。
//
// 区分两种失败：**闸门关着**（如实报出来，调用方自己决定）与**普通 IO 失败**
// （按参考实现吞掉）。
func writeState(deps Deps, config *pyjson.Object, payload *pyjson.Object) error {
	path := StatePath(config)
	if err := deps.FS.MkdirAll(parentOf(path)); err != nil {
		if IsGateClosed(err) {
			return err
		}
		return nil
	}
	text, err := pyjsonIndent2(payload)
	if err != nil {
		return nil
	}
	if err := deps.FS.WriteText(path, text); err != nil {
		if IsGateClosed(err) {
			return err
		}
		return nil
	}
	return nil
}

// pyFloat 取一个浮点字段（认 `json.Number` 与浮点；缺失 → 0）。
func pyFloat(obj *pyjson.Object, key string) float64 {
	if obj == nil {
		return 0
	}
	value, present := obj.Get(key)
	if !present {
		return 0
	}
	switch typed := value.(type) {
	case json.Number:
		if parsed, err := typed.Float64(); err == nil {
			return parsed
		}
		return 0
	case string:
		return parseFloatOr0(typed)
	default:
		return float64(toInt(value))
	}
}

// pyBool 取一个布尔字段（缺失 → false）。
func pyBool(obj *pyjson.Object, key string) bool {
	if obj == nil {
		return false
	}
	value, present := obj.Get(key)
	if !present {
		return false
	}
	flag, ok := value.(bool)
	return ok && flag
}

// DownloadPackage 复刻 `download_package(info, out_dir, timeout=300, fetcher=None)`。
//
// 返回 `(路径, 说明)`；**校验不过就删掉临时文件**，且路径为 `nil`。
//
// 闸门：
//
//   - 网络闸门关着 → 如实回"下载未执行（闸门未开：…=1）"，**不返回**"下载失败：…"那个形状；
//   - 写闸门关着（`mkdir` / 落盘 / 删临时文件）→ 原语回 `ErrWriteGateClosed`，
//     业务层把它折成"这一步没做"的说明。
func DownloadPackage(deps Deps, info *UpdateInfo, outDir string, timeoutSeconds float64,
	fetcher func(url, target string, timeoutSeconds float64) error) (string, string) {
	if info == nil || info.URL == "" {
		return "", "更新信息里没有下载地址"
	}
	if timeoutSeconds == 0 {
		timeoutSeconds = 300.0
	}
	if GateClosedNetwork(deps.GateEnv) {
		return "", "下载未执行（闸门未开：" + EnvAllowNetwork + "=1）"
	}
	if GateClosedWrite(deps.GateEnv) {
		return "", "下载未执行（闸门未开：" + EnvAllowWrite + "=1）"
	}
	if err := deps.FS.MkdirAll(outDir); err != nil {
		if IsGateClosed(err) {
			return "", "下载未执行（闸门未开：" + gateEnvOf(err) + "=1）"
		}
		return "", "下载失败：" + deps.ErrorType(err) + ": " + err.Error()
	}
	name := packageNameFromURL(info.URL)
	if name == "" {
		name = "deployfix-client-" + info.Available + ".zip"
	}
	target := joinPath(outDir, name)
	download := fetcher
	if download == nil {
		download = deps.HTTPDownload
	}
	if err := download(info.URL, target, timeoutSeconds); err != nil {
		return "", "下载失败：" + deps.ErrorType(err) + ": " + err.Error()
	}
	ok, detail := VerifyPackage(deps, target, info.SHA256)
	if !ok {
		_ = deps.FS.Remove(target)
		return "", detail
	}
	return target, detail
}

// gateEnvOf 从闸门错误里取出环境变量名。
func gateEnvOf(err error) string {
	var typed GateClosedError
	if errors.As(err, &typed) {
		return typed.Env
	}
	return EnvAllowWrite
}

// packageNameFromURL 复刻 `info.url.rstrip("/").split("/")[-1]`（**空串表示"没有名字"**）。
func packageNameFromURL(url string) string {
	trimmed := strings.TrimRight(url, "/")
	if trimmed == "" {
		return ""
	}
	if index := strings.LastIndex(trimmed, "/"); index >= 0 {
		return trimmed[index+1:]
	}
	return trimmed
}

// InstallationForm 复刻 `installation_form(root=None)`：本机这份客户端是**怎么装上的**
// → 决定更新时该拿哪种形态的包。
//
// 判据（**按可靠性排序**，全部是"事实"而不是猜测）：
//
//  1. `$APPIMAGE` 存在 → `appimage`；
//  2. 显式给了 `root` → 看那里的 `install.json`；没给就先看**自己是从哪装出来的**，
//     再看平台默认安装位置；
//  3. `/opt/deployfix/DeployFix` 存在或 `dpkg -s deployfix` 说装好了 → `deb`；
//  4. 都不是 → 空串（源码运行 / 认不出来 → 用清单默认形态）。
//
// 三处复用点的**判据来源只有一份**（参考实现也是从那两个模块取的）：
// `ci.read_manifest`（`client_installer.install.json` 的形状）/ `ci.default_root()` /
// `_dpkg_has_package`（走本层的子进程原语 + 子进程闸门）。
func InstallationForm(deps Deps, root string) string {
	// 这一次读的是 `$APPIMAGE`：**type2 runtime 一定会设它**，所以它是第一条、
	// 也是最可靠的一条判据（单文件形态更新 = 换文件）。
	if deps.Environ("APPIMAGE") != "" {
		return FormatAppImage
	}
	candidates := []string{}
	if root != "" {
		candidates = append(candidates, configExpandUser(root))
	} else {
		// `--root` 没给：先看**自己是从哪装出来的**（用户可能装在自定义目录），
		// 再看平台默认安装位置。
		if running := RunningInstallRoot(deps); running != "" {
			candidates = append(candidates, running)
		}
		if fallback := deps.DefaultInstallRoot(); fallback != "" {
			candidates = append(candidates, fallback)
		}
	}
	for _, candidate := range candidates {
		// 参考实现这里调的是 `ci.read_manifest(candidate) is not None`。
		if deps.FS.HasInstallManifest(candidate) {
			return FormatZip
		}
	}
	payloadExe := joinPath(DebPayloadDir, ArtifactDirName)
	if deps.FS.IsFile(payloadExe) {
		return FormatDeb
	}
	if DpkgHasPackage(deps, DebPackageName) {
		return FormatDeb
	}
	return ""
}

// DpkgHasPackage 复刻 `_dpkg_has_package(name)`：dpkg 数据库里有没有这个包
// （**只读 `dpkg -s`**，失败当没有）。
//
// 它就是**参考实现自己的那个模块级函数** —— 走 `deps.DpkgHasPackage` 这条缝。
// 生产实现（`system.go`）里它走子进程原语（挂 `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS`）；
// 闸门关着时 `Run` 回错 → 如实当"没有"（与参考实现"找不到 dpkg / 超时 → False"同形）。
func DpkgHasPackage(deps Deps, name string) bool {
	return deps.DpkgHasPackage(name)
}

// dpkgHasPackagePrimitive 是**生产实现那一半**：`shutil.which` + `subprocess.run`。
func dpkgHasPackagePrimitive(deps interface {
	Which(string) string
	Run([]string, RunOptions) (*RunResult, error)
}, name string) bool {
	dpkg := deps.Which("dpkg")
	if dpkg == "" {
		return false
	}
	result, err := deps.Run([]string{dpkg, "-s", name}, RunOptions{TimeoutSeconds: 10})
	if err != nil || result == nil {
		return false
	}
	return result.Code == 0 && strings.Contains(result.Stdout, "Status: install ok installed")
}

// RunningInstallRoot 复刻 `running_install_root()`：**正在跑的这个程序是从哪个安装目录来的**
// （往上找 `install.json`）。
//
// 为什么要它：`--root` 没给时别处一律按"平台默认安装位置"算 —— 可用户完全可以把客户端
// 装到别处。那时"我是哪种形态""该更新哪个目录"这两个问题，**只有"我自己在哪"能回答**。
func RunningInstallRoot(deps Deps) string {
	seen := []string{}
	roots := deps.LookupInstallRoot([]string{deps.Executable(), deps.Argv0()}, deps.Environ)
	for _, absolute := range roots {
		seen = append(seen, parentsOf(absolute, 4)...)
	}
	for _, candidate := range seen {
		// **这里参考实现读的是 `(candidate / "install.json").is_file()`** —— 一次
		// *存在性* 判定，**不是** `installation_form` 里的 `ci.read_manifest`。
		// 两处判据不同：`installation_form` 要"清单能解析"，这一步只要"文件在"。
		// （拿 `read_manifest` 顶上会让 `calls` 多出一串 `is_file` + 一串
		// `read_install_manifest` —— 金标 `running_root_*` / `form_*` 11 例实测抓到。）
		if deps.FS.IsFile(joinPath(candidate, InstallManifestName)) {
			return candidate
		}
	}
	return ""
}

// parentsOf 复刻 `list(path.parents)[:limit]`（**从最近到最远**，且不含自身）。
//
// `pathlib` 的 `parents` 最短形态：`/a` 的父是 `/`（**不是空串**）、相对路径的父是 `.`——
// Go 的 `filepath.Dir("/")` 给 `/`（自环）、`filepath.Dir("a")` 给 `.`，两条都要照出来。
func parentsOf(path string, limit int) []string {
	out := []string{}
	if strings.HasPrefix(path, "/") {
		// 绝对 posix 路径：逐段砍（`/a/b/c` → `/a/b`、`/a`、`/`、`/`…）。
		// **重复的 `/` 是契约**：`pathlib` 的 `parents` 会一直产出 `/`，
		// 参考实现的 `seen` 不查重（金标里那几条重复就是它）。
		current := path
		for index := 0; index < limit; index++ {
			trimmed := strings.TrimSuffix(current, "/")
			cut := strings.LastIndex(trimmed, "/")
			if cut < 0 {
				break
			}
			if cut == 0 {
				// `/x` 的父是 `/`，而 **`pathlib.Path.parents` 不产出 `/`** ——
				// 到这一层就结束（`/fake/bin/DeployFix`.parents == [/fake/bin, /fake]）。
				break
			}
			current = trimmed[:cut]
			out = append(out, current)
		}
		return out
	}
	// 相对路径：`pathlib` 给的是 `.`、`.`、…（同一条）。
	current := parentOf(path)
	for index := 0; index < limit; index++ {
		if current == "" {
			current = "."
		}
		out = append(out, current)
	}
	return out
}

// stageProbeTimeoutSeconds 是 `_stage_and_probe(package, runner, timeout=180)` 的默认值。
const stageProbeTimeoutSeconds = 180

// notExistError 复刻 CPython 把"路径不存在"抛出来时那条异常的两个可观察面：
// 类名（`FileNotFoundError`，由 `deps.ErrorType` 归类）与 `str(exc)`。
//
// `str()` 的形状是 CPython 的 `OSError.__str__`：`[Errno 2] No such file or directory: '<path>'`
// —— 项目里已有三处同形复刻（`internal/verify` / `internal/tools` 的
// `ExecutableNotFoundError`、`internal/deployed` 的 `StartFailure`），照它们的口径写。
type notExistError struct{ Path string }

func (e notExistError) Error() string {
	return "[Errno 2] No such file or directory: '" + e.Path + "'"
}

// Unwrap 让它同时是 `os.IsNotExist` 意义上的"不存在"（生产 `ErrorType` 归类靠它）。
func (e notExistError) Unwrap() error { return os.ErrNotExist }

// StageAndProbe 复刻 `_stage_and_probe(package, runner=None, timeout=180)`：
// 把更新包摊到临时目录并**先跑一遍它**，返回 `(staging, version, 说明)`。
//
// 先验后换：只有"新产物自己跑得起来、版本就是清单里说的那个"才去动现有安装 ——
// 否则一个坏包就能把用户的客户端换废（这是更新功能最容易出的事故）。
//
// **一处有意差异（诚实登记）**：参考实现用 `tempfile.mkdtemp(prefix="deployfix-update-")`
// 造 staging 目录 —— 那会**真在临时目录里写盘**，而且目录名带随机后缀（金标冻不住）。
// Go 侧把 staging 根提成 `StageRoot` 参数（调用方给），生产实现传
// `os.TempDir()` 下的固定前缀目录；金标传虚拟路径。这样"一次真写盘都没有"成立，
// 而"摊开 → 找 exe → 跑 version → 取最后一段版本号"这条**判据链一字未改**。
func StageAndProbe(deps Deps, packagePath string, runner func([]string) string,
	timeoutSeconds int) (string, string, string) {
	if timeoutSeconds == 0 {
		timeoutSeconds = stageProbeTimeoutSeconds
	}
	staging := stagingDirFor(deps, packagePath)
	// **先判形态**（与参考实现的 `if src.is_dir(): … else: ci.extract_zip(...)` 同形）：
	// 目录源走 `copytree`，压缩包走安装器那份解压；判错了会在最后一步才炸。
	sourceIsDir := deps.FS.IsDir(packagePath)
	// **不记账**：参考实现这一步是 `tempfile.mkdtemp(prefix=…)` —— 它不在契约里
	// （金标冻的是"摊开 / 找 exe / 跑 version"这条判据链，不是临时目录怎么建）。
	if err := deps.FS.MkdirTemp(staging); err != nil {
		if IsGateClosed(err) {
			return "", "", "更新包打不开：write gate closed"
		}
		return "", "", "更新包打不开：" + deps.ErrorType(err) + ": " + err.Error()
	}
	if err := unpackInto(deps, packagePath, sourceIsDir, staging); err != nil {
		_ = deps.FS.RemoveTemp(staging)
		return "", "", "更新包打不开：" + deps.ErrorType(err) + ": " + err.Error()
	}
	exe := FindArtifactExe(deps, staging)
	if exe == "" {
		_ = deps.FS.RemoveTemp(staging)
		return "", "", "更新包里没有可执行文件（不像客户端产物）"
	}
	argv := []string{exe, "version"}
	output := ""
	if runner != nil {
		output = runner(argv)
	} else {
		result, err := deps.Run(argv, RunOptions{TimeoutSeconds: timeoutSeconds})
		if err != nil {
			_ = deps.FS.RemoveTemp(staging)
			return "", "", "新产物跑不起来：" + deps.ErrorType(err) + ": " + err.Error()
		}
		output = result.Stdout + result.Stderr
	}
	matches := versionPattern.FindAllString(output, -1)
	version := ""
	if len(matches) > 0 {
		version = matches[len(matches)-1]
	}
	return staging, version, ""
}

// FindArtifactExe 复刻 `_find_artifact_exe(root, name="DeployFix")`：
// 在摊开的目录里找可执行文件（兼容 `dist/<name>/` 外层布局）。
func FindArtifactExe(deps Deps, root string) string {
	for _, candidate := range []string{
		joinPath(root, ArtifactDirName, ArtifactDirName+".exe"),
		joinPath(root, ArtifactDirName, ArtifactDirName),
		joinPath(root, ArtifactDirName+".exe"),
		joinPath(root, ArtifactDirName),
	} {
		if deps.FS.IsFile(candidate) {
			return candidate
		}
	}
	// 兜底：递归找 `DeployFix.exe`，再找 `DeployFix`（**两侧都按字典序**）。
	//
	// **两次查找都要发生**：参考实现是 `sorted(root.rglob(f"{name}.exe")) + sorted(root.rglob(name))`
	// —— 先分别排序再拼接（不是"第一个没命中才找第二个"）。这一条进契约（`calls` 里两条
	// 递归查找的形状与顺序）。
	exeHits := deps.FS.Glob(root, "**/"+ArtifactDirName+".exe")
	sortStrings(exeHits)
	nameHits := deps.FS.Glob(root, "**/"+ArtifactDirName)
	sortStrings(nameHits)
	for _, item := range append(exeHits, nameHits...) {
		if deps.FS.IsFile(item) {
			return item
		}
	}
	return ""
}

// unpackInto 复刻 `ci.extract_zip(src, staging)` / `shutil.copytree(src, dest, dirs_exist_ok=True)`。
//
// 两条路都用**命名原语**（`FS.Move` 同族的理由）：目录源走 `copyTree`，压缩包走
// `FS.ExtractZip` —— 后者是"参考实现里那一次 `ci.extract_zip`"，生产实现转发给安装器
// 那一份（`extractall` 不还原 Unix 权限位，摊出来的可执行文件没有 +x，Linux 上直接
// PermissionError；v0.34.0 踩过）。**不在这里自造第二份解压**（D29）。
func unpackInto(deps Deps, packagePath string, sourceIsDir bool, staging string) error {
	if sourceIsDir {
		destination := staging
		if LooksLikeArtifactDir(deps, packagePath) {
			destination = joinPath(staging, ArtifactDirName)
		}
		return copyTree(deps, packagePath, destination)
	}
	// 压缩包那条路：**参考实现在这里只调一次 `ci.extract_zip`**（一次调用、一次记账）
	// ⇒ Go 侧同样只走一条原语，不再自己先 `ReadZIP` 探一遍（那会把同一条调用摊成两次）。
	if err := deps.FS.ExtractZip(packagePath, staging); err != nil {
		// **把"文件不在"翻成 CPython 那条异常的两个可观察面**（类名 + `str(exc)`）：
		// 参考实现的异常是在 `extract_zip` 内部抛出来的，文案是
		// `[Errno 2] No such file or directory: '<src>'`。Go 侧读不到就回同一个形状 ——
		// 否则用户看到的病因会变成 Go 的 `file does not exist`（§10.4 第 148 条）。
		if errors.Is(err, os.ErrNotExist) {
			return notExistError{Path: packagePath}
		}
		return err
	}
	return nil
}

// LooksLikeArtifactDir 复刻 `_looks_like_artifact_dir(path, name="DeployFix")`。
func LooksLikeArtifactDir(deps Deps, path string) bool {
	for _, candidate := range []string{
		joinPath(path, ArtifactDirName+".exe"),
		joinPath(path, ArtifactDirName),
	} {
		if deps.FS.IsFile(candidate) {
			return true
		}
	}
	if deps.FS.IsDir(joinPath(path, "_internal")) {
		return true
	}
	return deps.FS.IsFile(joinPath(path, ClientBundleManifest))
}

// copyTree 复刻 `shutil.copytree(src, dst, dirs_exist_ok=True, symlinks=True)`
// 的**最小子集**：把源目录里的普通文件逐个复制过去（符号链接当普通文件读 —— 登记在差异里）。
func copyTree(deps Deps, source, target string) error {
	if err := deps.FS.MkdirAll(target); err != nil {
		return err
	}
	for _, pattern := range []string{"*", "*/*", "*/*/*", "*/*/*/*"} {
		for _, item := range deps.FS.Glob(source, pattern) {
			if deps.FS.IsDir(item) {
				if err := deps.FS.MkdirAll(joinPath(target, relOf(item, source))); err != nil {
					return err
				}
				continue
			}
			if !deps.FS.IsFile(item) {
				continue
			}
			destination := joinPath(target, relOf(item, source))
			if err := deps.FS.MkdirAll(parentOf(destination)); err != nil {
				return err
			}
			if err := deps.FS.CopyFile(item, destination); err != nil {
				return err
			}
		}
	}
	return nil
}

// relOf 取相对路径（`Path(p).relative_to(root)` 的宽松版：算不出就回本名）。
func relOf(path, root string) string {
	if relative := relativeTo(path, root); relative != "" {
		return relative
	}
	return baseNameOf(path)
}

// stagingDirFor 造 staging 落点（**由调用方给的虚拟路径 / 生产给临时目录**）。
func stagingDirFor(deps Deps, packagePath string) string {
	if packagePath == "" {
		return "deployfix-update-stage"
	}
	return joinPath(parentOf(packagePath), "deployfix-update-stage")
}

// NotMigratedError 是"这一步的依赖模块还没迁"的**响亮**错误。
//
// 为什么要有它：`_stage_and_probe` 的 zip 那条路要 `client_installer.extract_zip`
// （**不还原权限位**那条坑就在里面）。硬造一个"自己解压"的替代品就是造一条参考实现里
// 不存在的判据（D29），所以这里如实报"未迁移"，**绝不静默返回一个成功值**。
type NotMigratedError struct{ What string }

func (e *NotMigratedError) Error() string {
	return "这一步还没迁移到 Go：" + e.What + "（依赖 `internal/clientinstaller`，见 NotMigratedModules）"
}

// IsNotMigrated 认出"未迁移"这一类错误。
func IsNotMigrated(err error) bool {
	var typed *NotMigratedError
	return errors.As(err, &typed)
}
