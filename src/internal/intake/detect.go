package intake

import (
	"path/filepath"
	"sort"
	"strings"

	"deployfix/src/internal/models"
	"deployfix/src/internal/pytext"
	"deployfix/src/internal/shellenv"
)

type DetectFS interface {
	// Exists       = `Path(p).exists()`（`detect_stacks` / `detect_local_kind` 用的就是它）
	Exists(path string) bool
	// IsFile       = `Path(p).is_file()`
	IsFile(path string) bool
	// IsDir        = `Path(p).is_dir()`
	IsDir(path string) bool
	ListDir(path string) []string
	Glob(base string, pattern string) []string
	// RGlob        = `Path(p).rglob(pattern)`（递归）
	RGlob(base string, pattern string) []string
	// ReadText     = `Path(p).read_text(encoding="utf-8", errors="ignore")`（失败返回 error）
	ReadText(path string) (string, error)
	// OpenText     = `Path(p).open("r", encoding="utf-8")`（只读打开；健康目标那条路用它）
	OpenText(path string) (string, error)
	Resolve(path string) string
}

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
	{"ruby", []string{"Gemfile"}},
	{"make", []string{"Makefile"}},
}

type localMarker struct {
	Name    string
	Markers []string
}

// LocalSubdirs 常见"后端/服务在子目录"布局（真实项目里 pom.xml 常在 backend/ 下）。
var LocalSubdirs = []string{"backend", "server", "api", "frontend", "web", "client", "app"}

var PythonEntries = []string{"app.py", "main.py", "server.py", "run.py",
	"wsgi.py", "asgi.py", "manage.py"}

// ── 小工具 ──────────────────────────────────────────────────────────────────

func joinPath(base string, name string) string { return hostJoin(base, name) }

func hostJoin(base string, name string) string { return filepath.Join(base, name) }

func sortedStrings(items []string) []string {
	out := append([]string{}, items...)
	sort.Strings(out)
	return out
}

func pathSuffix(path string) string {
	name := filepath.Base(path)
	index := strings.LastIndex(name, ".")
	if index <= 0 || index >= len(name)-1 {
		return ""
	}
	return name[index:]
}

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
