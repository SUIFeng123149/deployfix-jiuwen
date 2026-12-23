package intake

import (
	"path/filepath"
	"sort"
	"strings"

	"deployfix/src/internal/models"
	"deployfix/src/internal/pytext"
	"deployfix/src/internal/shellenv"
)

// 本文件是 `intake/deploy_detect.py` 的**形态识别面**（不含端口推断与建议步骤，
// 那两块在 ports.go / steps.go）：部署方式识别 + 健康目标定位。
//
// 优先级（参考实现的 docstring）：compose > dockerfile > script > systemd > helm > k8s > local。
//
// # 注入面
//
// 所有"读这台机器"的动作都走 `Deps.DetectFS`（参考实现里的 `Path` 那几个问法）与
// `Deps.Which`（`shellenv` 挑解释器用）；平台判定走**显式入参** `platformName`
// （`""` = 宿主平台），因为参考实现的 `find_script(root)` / `detect_deploy_method(root)`
// 是**读 `sys.platform`** 的 —— 本域把这一步显式化（金标用例声明 `host_platform`）。
//
// # 路径代数
//
// 这一层用**宿主语义**（`filepath.Join`，Windows 上是反斜杠）—— 与参考实现的 `Path(...) / name`
// **同一个口径**，也与本包 `scaffold` 那一层一致；而 `internal/toolchain` / `pytext.PosixPathJoin`
// 那一层是"整层 POSIX 词法"（docs §10.4 第 90 条说的是"整层统一"，不是"跨层统一"）。

// DetectFS 是形态识别侧的"只读文件系统"注入面（对应参考实现里 `Path` 的那几个问法）。
//
// 与 `FS`（脚手架那一层，读**写**两面）**故意分开**：这里只有"问 + 读"，多一个写方法就等于
// 给这一层开了一条不该有的路。
type DetectFS interface {
	// Exists       = `Path(p).exists()`（`detect_stacks` / `detect_local_kind` 用的就是它）
	Exists(path string) bool
	// IsFile       = `Path(p).is_file()`
	IsFile(path string) bool
	// IsDir        = `Path(p).is_dir()`
	IsDir(path string) bool
	// ListDir      = `Path(p).iterdir()`（返回**子项全路径**；枚举顺序 = 真机顺序）
	ListDir(path string) []string
	// Glob         = `Path(p).glob(pattern)`（**只一层**；pathlib 的 `*` 匹配隐藏文件）
	Glob(base string, pattern string) []string
	// RGlob        = `Path(p).rglob(pattern)`（递归）
	RGlob(base string, pattern string) []string
	// ReadText     = `Path(p).read_text(encoding="utf-8", errors="ignore")`（失败返回 error）
	ReadText(path string) (string, error)
	// OpenText     = `Path(p).open("r", encoding="utf-8")`（只读打开；健康目标那条路用它）
	OpenText(path string) (string, error)
	// Resolve      = `Path(p).resolve()`（**读机器**：会 stat 各层父目录解析符号链接；
	//                `discover.prepare_project` 用它定 root）。路径不存在时只做词法归一。
	Resolve(path string) string
}

// ── 常量表（与 cases.json 的 `constants` 逐条对账）──────────────────────────

// ComposeNames compose 文件名候选（**名字序也是契约**）。
var ComposeNames = []string{"docker-compose.yml", "docker-compose.yaml", "compose.yml", "compose.yaml"}

// DockerfileDirs / ComposeDirs compose/dockerfile 常见子目录布局（deploy/、docker/、backend/ 等；仅一层）。
var (
	DockerfileDirs = []string{"deploy", "docker", "infra", "compose", "backend", "server", "api"}
	ComposeDirs    = []string{"deploy", "docker", "infra", "compose", "backend", "server", "api"}
)

// DockerfileName / ContainerfileName Dockerfile 的两个"标准名"。
const (
	DockerfileName    = "Dockerfile"
	ContainerfileName = "Containerfile"
)

// DockerfileVariantList 变体名兜底（顺序也是契约）。
var DockerfileVariantList = []string{"Dockerfile.dev", "Dockerfile.prod", "Dockerfile.build"}

// ScriptDirs 脚本子目录（仅一层；根目录优先）。
var ScriptDirs = []string{"deploy", "scripts"}

// SystemdDirs systemd 服务单元部署文件（*.service；根目录或常见部署目录）。
var SystemdDirs = []string{"deploy", "systemd", "system", "units", "packaging", "contrib",
	"service", "scripts"}

// K8sManifestDirs 云原生（V2.1）：Helm Chart / Kubernetes 清单的定位目录。
var K8sManifestDirs = []string{"k8s", "manifests", "deploy/k8s", "deploy/manifests", "deploy/helm",
	"helm", "chart", "charts", "config/helm"}

// K8sKindMarkers 工作负载 kind 标记（**子串**匹配，不是"整行相等"）。
var K8sKindMarkers = []string{"kind: Deployment", "kind: StatefulSet", "kind: DaemonSet",
	"kind: ReplicaSet", "kind: Pod"}

// LocalMarkers local 模式的构建标记（识别按优先级：maven > gradle > … > make）。
var LocalMarkers = []localMarker{
	{"maven", []string{"pom.xml"}},
	{"gradle", []string{"build.gradle", "build.gradle.kts"}},
	{"node", []string{"package.json"}},
	{"python", []string{"requirements.txt", "setup.py", "Pipfile", "pyproject.toml",
		"app.py", "main.py", "server.py", "run.py", "wsgi.py", "asgi.py", "manage.py"}},
	{"go", []string{"go.mod"}},
	{"rust", []string{"Cargo.toml"}},
	{"dotnet", []string{"*.csproj"}}, // glob 型：特判
	{"php", []string{"artisan", "composer.json"}},
	// A7（M2）：Ruby 的识别条件就是 `Gemfile`（rails 与 rack 的区分在 steps.go：
	// `config/application.rb` 判 Rails，否则 `config.ru` 走 rackup）。**必须排在 make 之前**
	// —— 一个 Rails 项目常常也带 Makefile 作任务入口，落到 make 就等于又回到"只能靠模型"。
	{"ruby", []string{"Gemfile"}},
	{"make", []string{"Makefile"}},
}

type localMarker struct {
	Name    string
	Markers []string
}

// LocalSubdirs 常见"后端/服务在子目录"布局（真实项目里 pom.xml 常在 backend/ 下）。
var LocalSubdirs = []string{"backend", "server", "api", "frontend", "web", "client", "app"}

// PythonEntries python 入口候选（**读取顺序**也是契约）。
var PythonEntries = []string{"app.py", "main.py", "server.py", "run.py",
	"wsgi.py", "asgi.py", "manage.py"}

// ── 小工具 ──────────────────────────────────────────────────────────────────

// joinPath 复刻 `Path(base) / name`（宿主语义，见文件头）。
func joinPath(base string, name string) string { return hostJoin(base, name) }

// hostJoin 宿主语义的路径拼接（`filepath.Join`：Windows 上是反斜杠）。
//
// 单独一个函数是为了让"这一层用宿主语义"这件事**可 grep**（与 `pytext.PosixPathJoin`
// 那一层形成对照，docs §10.4 第 90 条）。
func hostJoin(base string, name string) string { return filepath.Join(base, name) }

// sortedStrings 复刻参考实现里那些 `sorted(...)`（枚举顺序不是契约，**排序后的顺序才是**）。
func sortedStrings(items []string) []string {
	out := append([]string{}, items...)
	sort.Strings(out)
	return out
}

// pathSuffix 复刻 `pathlib.Path.suffix`（**宿主语义**：这一层整层用 `Path`/`filepath`，
// 所以 Windows 上要按反斜杠取基名 —— 别用 POSIX 词法的 `pytext.PathName`！
// 真机验收在 Windows 上就是在这里抓到 `FindSystemdUnits` 回了整串路径，见 docs §12.15）。
func pathSuffix(path string) string {
	name := filepath.Base(path)
	index := strings.LastIndex(name, ".")
	if index <= 0 || index >= len(name)-1 {
		return ""
	}
	return name[index:]
}

// pathStem 复刻 `pathlib.Path.stem`（去掉**最后一个**后缀）。
func pathStem(path string) string {
	name := filepath.Base(path)
	suffix := pathSuffix(name)
	if suffix == "" {
		return name
	}
	return name[:len(name)-len(suffix)]
}

// ── 查找 ────────────────────────────────────────────────────────────────────

// FindHelmChart Helm chart：`Chart.yaml`（根目录/部署目录/其一子目录，需同目录存在
// `values.yaml` 或 `templates/`）。
func (d Deps) FindHelmChart(root string) *string {
	bases := []string{root}
	if d.DetectFS.IsDir(root) {
		for _, item := range sortedStrings(d.DetectFS.ListDir(root)) {
			if d.DetectFS.IsDir(item) {
				bases = append(bases, item)
			}
		}
	}
	for _, name := range K8sManifestDirs {
		base := joinPath(root, name)
		if d.DetectFS.IsDir(base) {
			bases = append(bases, base)
			for _, item := range sortedStrings(d.DetectFS.ListDir(base)) {
				if d.DetectFS.IsDir(item) {
					bases = append(bases, item)
				}
			}
		}
	}
	for _, base := range bases {
		chart := joinPath(base, "Chart.yaml")
		if d.DetectFS.IsFile(chart) &&
			(d.DetectFS.IsFile(joinPath(base, "values.yaml")) || d.DetectFS.IsDir(joinPath(base, "templates"))) {
			return &chart
		}
	}
	return nil
}

// FindK8sManifests K8s 清单：`k8s/manifests/...` 目录下的 yaml 且内容含工作负载 kind。
func (d Deps) FindK8sManifests(root string) []string {
	hits := []string{}
	bases := []string{root}
	for _, name := range K8sManifestDirs {
		base := joinPath(root, name)
		if d.DetectFS.IsDir(base) {
			bases = append(bases, base)
		}
	}
	for _, base := range bases {
		if !d.DetectFS.IsDir(base) {
			continue
		}
		candidates := append(sortedStrings(d.DetectFS.Glob(base, "*.yaml")),
			sortedStrings(d.DetectFS.Glob(base, "*.yml"))...)
		for _, file := range candidates {
			if strings.HasPrefix(filepath.Base(file), ".") {
				continue
			}
			text, err := d.DetectFS.ReadText(file)
			if err != nil {
				continue
			}
			head := pytext.TruncateRunes(text, 4000)
			for _, marker := range K8sKindMarkers {
				if strings.Contains(head, marker) {
					hits = append(hits, file)
					break
				}
			}
		}
	}
	return hits
}

// FindCompose compose 文件：根目录优先，其次常见部署/服务子目录（仅一层）。
func (d Deps) FindCompose(root string) *string {
	bases := []string{root}
	for _, name := range ComposeDirs {
		base := joinPath(root, name)
		if d.DetectFS.IsDir(base) {
			bases = append(bases, base)
		}
	}
	for _, base := range bases {
		for _, name := range ComposeNames {
			candidate := joinPath(base, name)
			if d.DetectFS.IsFile(candidate) {
				return &candidate
			}
		}
	}
	return nil
}

// FindDockerfile Dockerfile：根目录（`Dockerfile` / `Containerfile` / `Dockerfile.*` 变体）优先，
// 其次常见子目录（backend/docker/deploy 等，仅一层）。
func (d Deps) FindDockerfile(root string) *string {
	bases := []string{root}
	for _, name := range DockerfileDirs {
		base := joinPath(root, name)
		if d.DetectFS.IsDir(base) {
			bases = append(bases, base)
		}
	}
	names := append([]string{DockerfileName, ContainerfileName}, DockerfileVariantList...)
	for _, base := range bases {
		for _, name := range names {
			candidate := joinPath(base, name)
			if d.DetectFS.IsFile(candidate) {
				return &candidate
			}
		}
	}
	return nil
}

// FindScript 启动/部署脚本：根目录优先，其次 `scripts`/`deploy` 子目录（仅一层）。
//
// **平台自己的脚本排在前面**（v0.28.0）：项目里同时有 `deploy.sh` 与 `deploy.ps1` 时，
// Windows 上该选 `.ps1`、POSIX 上该选 `.sh` （候选表由 `shellenv.DefaultScriptNames` 给）。
func (d Deps) FindScript(root string, platformName string) *string {
	bases := []string{root}
	for _, name := range ScriptDirs {
		base := joinPath(root, name)
		if d.DetectFS.IsDir(base) {
			bases = append(bases, base)
		}
	}
	names := shellenv.DefaultScriptNames(platformName)
	for _, base := range bases {
		for _, name := range names {
			candidate := joinPath(base, name)
			if d.DetectFS.IsFile(candidate) {
				return &candidate
			}
		}
	}
	return nil
}

// FindSystemdUnits 扫描 systemd 服务单元名（`*.service`；根目录与常见部署目录，含一层嵌套）。
func (d Deps) FindSystemdUnits(root string) []string {
	units := []string{}
	for _, file := range sortedStrings(d.DetectFS.Glob(root, "*.service")) {
		units = append(units, pathStem(file))
	}
	for _, name := range SystemdDirs {
		base := joinPath(root, name)
		if !d.DetectFS.IsDir(base) {
			continue
		}
		for _, file := range sortedStrings(d.DetectFS.RGlob(base, "*.service")) {
			units = append(units, pathStem(file))
		}
	}
	return units
}

// FindRunScript 健康目标用的运行脚本查找：根目录优先，其次常见部署目录（`*.sh`/`*.ps1`/`*.bat`）。
//
// 与 `FindScript` 的区别：`FindScript` 只用于部署方式判定（根目录、命名严格），
// 这里是端口推断兜底，允许到 deploy/systemd 等目录里找启动脚本。
func (d Deps) FindRunScript(root string, platformName string) *string {
	bases := []string{root}
	for _, name := range SystemdDirs {
		base := joinPath(root, name)
		if d.DetectFS.IsDir(base) {
			bases = append(bases, base)
		}
	}
	for _, base := range bases {
		if named := d.FindScript(base, platformName); named != nil {
			return named
		}
		for _, pattern := range []string{"*.sh", "*.ps1", "*.bat"} {
			hits := sortedStrings(d.DetectFS.Glob(base, pattern))
			if len(hits) > 0 {
				return &hits[0]
			}
		}
	}
	return nil
}

// ── 形态判定 ────────────────────────────────────────────────────────────────

// LocalComponent 多组件 monorepo 里的一个组件（`label` 为空 = 主组件）。
type LocalComponent struct {
	Label string
	Kind  string
}

// localSearchRoots `_local_search_roots`：root + 存在的一层常见子目录。
func (d Deps) localSearchRoots(root string) []string {
	bases := []string{root}
	for _, name := range LocalSubdirs {
		sub := joinPath(root, name)
		if d.DetectFS.IsDir(sub) {
			bases = append(bases, sub)
		}
	}
	return bases
}

// DetectLocalKind 根目录或常见子目录存在构建标记且无容器/脚本 → local 子类；否则 `"unknown"`。
func (d Deps) DetectLocalKind(root string) string {
	for _, marker := range LocalMarkers {
		for _, base := range d.localSearchRoots(root) {
			switch marker.Name {
			case "dotnet":
				if len(d.DetectFS.Glob(base, "*.csproj")) > 0 {
					return marker.Name
				}
			case "php":
				if d.DetectFS.IsFile(joinPath(base, "artisan")) &&
					d.DetectFS.IsFile(joinPath(base, "composer.json")) {
					return marker.Name
				}
			default:
				for _, name := range marker.Markers {
					if d.DetectFS.Exists(joinPath(base, name)) {
						return marker.Name
					}
				}
			}
		}
	}
	return "unknown"
}

// DetectLocalKinds 多组件 monorepo：主组件（root）+ 次级组件（backend/frontend 等子目录）。
//
// 返回 [(label, kind)]；label 为空 = 主组件。同 kind 的子目录不重复列出。
func (d Deps) DetectLocalKinds(root string) []LocalComponent {
	out := []LocalComponent{}
	primary := d.DetectLocalKind(root)
	if primary != "unknown" {
		out = append(out, LocalComponent{Kind: primary})
	}
	for _, name := range LocalSubdirs {
		sub := joinPath(root, name)
		if !d.DetectFS.IsDir(sub) {
			continue
		}
		kind := d.DetectLocalKind(sub)
		if kind != "unknown" && kind != primary {
			out = append(out, LocalComponent{Label: name, Kind: kind})
		}
	}
	return out
}

// DetectDeployMethod 返回 (deploy_method, compose_file, dockerfile)。
//
// 优先级：compose > dockerfile > script > systemd > helm > k8s > local > unknown。
// `platformName` 为空 = 宿主平台（参考实现的 `find_script(root)` 读 `sys.platform`）。
func (d Deps) DetectDeployMethod(root string, platformName string) (string, *string, *string) {
	if composeFile := d.FindCompose(root); composeFile != nil {
		return "compose", composeFile, d.FindDockerfile(root)
	}
	if dockerfile := d.FindDockerfile(root); dockerfile != nil {
		return "dockerfile", nil, dockerfile
	}
	if d.FindScript(root, platformName) != nil {
		return "script", nil, nil
	}
	if len(d.FindSystemdUnits(root)) > 0 {
		return "systemd", nil, nil
	}
	if d.FindHelmChart(root) != nil {
		return "helm", nil, nil
	}
	if len(d.FindK8sManifests(root)) > 0 {
		return "k8s", nil, nil
	}
	if d.DetectLocalKind(root) != "unknown" {
		return "local", nil, nil
	}
	return "unknown", nil, nil
}

// ── 技术栈（`stack_detect.py`）──────────────────────────────────────────────

// StackMarkers 技术栈标记文件表（**声明序也是契约**：`detect_stacks` 的返回顺序就是它）。
var StackMarkers = []stackMarker{
	{"node", []string{"package.json", "pnpm-lock.yaml", "yarn.lock", "bun.lockb"}},
	{"python", []string{"pyproject.toml", "requirements.txt", "setup.py", "Pipfile", "poetry.lock"}},
	{"go", []string{"go.mod"}},
	{"java", []string{"pom.xml", "build.gradle", "build.gradle.kts"}},
	{"ruby", []string{"Gemfile"}},
	{"php", []string{"composer.json"}},
	{"rust", []string{"Cargo.toml"}},
	{"dotnet", []string{"*.csproj"}}, // 特例：glob 匹配
}

type stackMarker struct {
	Name    string
	Markers []string
}

// StackSubdirs 常见子目录布局（backend/pom.xml、server/package.json 等）。
var StackSubdirs = []string{"backend", "server", "api", "frontend", "web", "client", "app"}

// stackSearchRoots `_search_roots`：root + 存在的一层常见子目录。
//
// **每次调用都重新问一遍 `is_dir`** —— 参考实现把它写在 `for base in _search_roots(root)`
// 里（每个 marker 一次），金标的 `calls` 按这个粒度冻结（照抄，不许"顺手提到循环外"）。
func (d Deps) stackSearchRoots(root string) []string {
	bases := []string{root}
	for _, name := range StackSubdirs {
		sub := joinPath(root, name)
		if d.DetectFS.IsDir(sub) {
			bases = append(bases, sub)
		}
	}
	return bases
}

// DetectStacks 返回检测到的全部技术栈（根 + 常见子目录，可能为空列表）。
//
// 判据是 `.exists()`（**不是** `is_file`）；`dotnet` 走 `rglob("*.csproj")`。
func (d Deps) DetectStacks(root string) []string {
	found := []string{}
	for _, marker := range StackMarkers {
		if marker.Name == "dotnet" {
			if len(d.DetectFS.RGlob(root, "*.csproj")) > 0 {
				found = append(found, marker.Name)
			}
			continue
		}
		for _, base := range d.stackSearchRoots(root) {
			hit := false
			for _, name := range marker.Markers {
				if d.DetectFS.Exists(joinPath(base, name)) {
					hit = true
					break
				}
			}
			if hit {
				found = append(found, marker.Name)
				break
			}
		}
	}
	return found
}

// PrimaryStack 按优先级取主技术栈（优先级见 `models.StackPriority`）。
func PrimaryStack(stacks []string) string {
	for _, name := range models.StackPriority {
		for _, stack := range stacks {
			if stack == name {
				return name
			}
		}
	}
	return "unknown"
}
