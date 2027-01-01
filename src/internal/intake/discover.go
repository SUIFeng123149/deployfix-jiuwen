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

const EnvAllowClone = "DEPLOYFIX_INTAKE_ALLOW_CLONE"

// EnvAllowSubprocess 闸门：真起子进程（`git -C <root> rev-parse HEAD`）。
const EnvAllowSubprocess = "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS"

var ErrCloneGateClosed = errors.New(
	"git clone 未进行（闸门未开：" + EnvAllowClone + "=1 —— 克隆会出网，" +
		"见 docs/go-architecture.md §10.4 第 55 条）")

// ErrSubprocessGateClosed 生产 runner 在闸门关着时交回的 error（`HeadCommit` 会折成 nil）。
var ErrSubprocessGateClosed = errors.New(
	"子进程未启动（闸门未开：" + EnvAllowSubprocess + "=1 —— `git rev-parse` 要起子进程，" +
		"见 docs/go-architecture.md §10.4 第 55 条）")

func GateClosedClone(getenv func(string) string) bool {
	return !gateenv.On(envOrOS(getenv), EnvAllowClone)
}

// GateClosedSubprocess 见上。
func GateClosedSubprocess(getenv func(string) string) bool {
	return !gateenv.On(envOrOS(getenv), EnvAllowSubprocess)
}

// ── 用户可见文案（逐字进契约）───────────────────────────────────────────────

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

var ServerlessMarkers = []string{"serverless.yml", "serverless.yaml", "vercel.json", "netlify.toml"}

func serverlessNote(marker string) string {
	return "检测到 serverless 配置（" + marker + "）：妙手不做 serverless 部署。三条出路：" +
		"① 用平台 CLI 自己发（vercel deploy / netlify deploy / serverless deploy）；" +
		"② 产物是纯静态/前端时，按 local 形态在本机起静态服务器（python -m http.server 或 npx serve）；" +
		"③ 项目另有 docker-compose.yml / Dockerfile 时，交给妙手按容器形态部署"
}

const LocalHintStatic = "static"

// StaticIndexFile 纯静态站的入口文件名（M5 · A4）。
const StaticIndexFile = "index.html"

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

type Runner func(argv []string, timeout time.Duration) (netproxy.RunResult, error)

type CloneRepo func(url, dest string, say func(string)) netproxy.CloneResult

type AppDir func() string

// ── 入口 ────────────────────────────────────────────────────────────────────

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

var GITURLPrefixesProto = []string{"http://", "https://", "git@", "ssh://"}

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

var repoNameRe = regexp.MustCompile(`[^A-Za-z0-9_.-]+`)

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
	text := strings.TrimSpace(result.Stdout)
	if text == "" {
		return nil, nil
	}
	return &text, nil
}

const HeadCommitTimeout = 30 * time.Second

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
		if !gateenv.On(d.GateEnv, EnvAllowClone) {
			return nil, ErrCloneGateClosed
		}
		dest := ""
		if destDir != nil {
			dest = d.ExpandUser(hostPathStr(*destDir))
			if d.DetectFS.Exists(dest) && len(d.DetectFS.ListDir(dest)) > 0 {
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
	}
	return d.BuildProfile(root, gitURL, warnings)
}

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

func (d Deps) BuildProfile(root string, gitURL *string, warnings []string) (*models.ProjectProfile, error) {
	profile, entries, err := d.buildProfileAt(root, gitURL, warnings)
	if err != nil {
		return nil, err
	}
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
		return profile, nil
	}
	return inner, nil
}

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
		sub = hostJoin(root, entry)
	}
	if !d.DetectFS.IsDir(sub) {
		return ""
	}
	return sub
}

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
	entries := d.DetectFS.ListDir(root)
	emptyDir := len(entries) == 0
	staticHint := false
	if emptyDir {
		warnings = append(warnings, WarnEmptyDir)
	}
	if looksLikeStaticSite(method, emptyDir, entries) {
		method = "local"
		staticHint = true
	}
	if method == "unknown" {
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
		scriptDerived = len(steps) > 0
	}
	if method == "local" {
		// 多组件 monorepo：主组件 + 次级组件（backend/frontend 等）分段步骤与健康目标
		kinds := d.DetectLocalKinds(root)
		localHint = d.DetectLocalKind(root)
		for _, item := range kinds {
			if item.Label == "" {
				localHint = item.Kind
				break
			}
		}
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

func orPath(fresh *string, old *string) *string {
	if fresh == nil || *fresh == "" {
		return old
	}
	return fresh
}

// ── 项目事实快照（`facts_of` / `access_points`）─────────────────────────────
// httpsPorts `_HTTPS_PORTS`：这些端口给 `https://` 的地址。
var httpsPorts = []int{443, 8443}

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

func AccessPoints(profile *models.ProjectProfile) []any { return accessPoints(profile) }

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

func (e *DetectFailedError) Unwrap() error { return e.Cause }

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

func orUnknown(text string) string {
	if text == "" {
		return "unknown"
	}
	return text
}

// stringPtr 取字符串地址（`models.HealthTarget` 的字段是 `*string`）。
func stringPtr(text string) *string { return &text }

func addDerivedPort(targets []models.HealthTarget, port *int, label string) []models.HealthTarget {
	if port == nil || hasTargetPort(targets, *port) {
		return targets
	}
	return append(targets, models.HealthTarget{Port: port, ComposeService: stringPtr(label)})
}

func hasTargetPort(targets []models.HealthTarget, port int) bool {
	for _, target := range targets {
		if target.Port != nil && *target.Port == port {
			return true
		}
	}
	return false
}

func hostPathStr(text string) string { return hostpath.Str(text) }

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
