package web

import (
	"os"
	"strings"

	"deployfix/src/internal/containerenv"
	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/registry"
	"deployfix/src/internal/reuse"
)

var AskProjectMarkers = []string{
	"docker-compose.yml", "docker-compose.yaml", "compose.yml", "compose.yaml",
	"Dockerfile", "package.json", "pom.xml", "build.gradle", "build.gradle.kts",
	"go.mod", "Cargo.toml", "requirements.txt", "pyproject.toml", "setup.py",
	"Makefile", "Chart.yaml", "kustomization.yaml", "deploy.sh", "deploy.ps1",
	"deploy.cmd", "start.sh", "serverless.yml", "vercel.json", "README.md",
}

type AskPath interface {
	Text() string
	Name() string
	Join(part string) AskPath
	ExpandUser(home string) AskPath
	Exists() bool
	IsDir() bool
	ItDir() ([]AskPath, error)
}

type osAskPath struct{ value string }

func NewAskPath(value string) AskPath { return osAskPath{value: value} }

func (p osAskPath) Text() string { return p.value }
func (p osAskPath) Name() string { return hostpath.Name(p.value) }
func (p osAskPath) Join(part string) AskPath {
	return osAskPath{hostpath.Concat(p.value, part)}
}
func (p osAskPath) ExpandUser(home string) AskPath {
	return osAskPath{hostpath.ExpandUser(p.value, home)}
}
func (p osAskPath) Exists() bool {
	_, err := os.Stat(p.value)
	return err == nil
}
func (p osAskPath) IsDir() bool {
	info, err := os.Stat(p.value)
	return err == nil && info.IsDir()
}
func (p osAskPath) ItDir() ([]AskPath, error) {
	entries, err := os.ReadDir(p.value)
	if err != nil {
		return nil, err
	}
	out := make([]AskPath, 0, len(entries))
	for _, entry := range entries {
		out = append(out, osAskPath{hostpath.Concat(p.value, entry.Name())})
	}
	return out, nil
}

func askIsURLSource(text string) bool { return intake.LocationKind(text) == "git" }

func askLocationState(deps AskDeps, location string) (bool, string) {
	text := strings.TrimSpace(location)
	if askIsURLSource(text) {
		return true, ""
	}
	path := deps.Path(text).ExpandUser(deps.Home)
	if !path.Exists() {
		return false, "路径不存在：" + text + "（请确认路径拼写，或把它改成要部署的项目目录）"
	}
	if !path.IsDir() {
		return false, text + " 是一个文件，不是项目目录"
	}
	return true, ""
}

func askLocationWarnings(deps AskDeps, location string) []string {
	text := strings.TrimSpace(location)
	if askIsURLSource(text) {
		return []string{}
	}
	path := deps.Path(text).ExpandUser(deps.Home)
	if !path.IsDir() {
		return []string{}
	}
	entries, err := path.ItDir()
	if err != nil {
		return []string{"目录无法读取（" + askExcDetail(err) + "）"}
	}
	if len(entries) == 0 {
		return []string{"目录 " + text + " 是空的：里面没有可部署的项目文件"}
	}
	names := map[string]bool{}
	for _, entry := range entries {
		names[entry.Name()] = true
	}
	marker := false
	for _, name := range AskProjectMarkers {
		if names[name] {
			marker = true
			break
		}
	}
	if !marker && !path.Join(".git").Exists() {
		return []string{"目录 " + text + " 里没有检测到项目特征文件" +
			"（compose / Dockerfile / package.json / pom.xml / Makefile / .git 等）：" +
			"如果这不是项目根目录，请改成项目目录"}
	}
	return []string{}
}

func askDirNonEmpty(deps AskDeps, dir string) bool {
	text := strings.TrimSpace(dir)
	if text == "" || askIsURLSource(text) {
		return false
	}
	path := deps.Path(text).ExpandUser(deps.Home)
	if !path.IsDir() {
		return false
	}
	entries, err := path.ItDir()
	if err != nil {
		return true
	}
	return len(entries) > 0
}

func askContainerEnvWarning(deps AskDeps) *pyjson.Object {
	env := deps.ContainerEnvProbe()
	if env == nil || env.Ready() || env.State == containerenv.Unknown {
		return nil
	}
	return pyjson.NewObjectFrom(
		pyjson.F("state", env.State),
		pyjson.F("headline", env.Headline),
		pyjson.F("steps", pyjson.AsList(env.Steps)),
		pyjson.F("actions", pyjson.AsList(env.Actions)),
		pyjson.F("wsl_available", env.WSLAvailable),
		pyjson.F("desktop_installed", env.DesktopInstalled),
	)
}

func askReuseReport(deps AskDeps, path string, location string) *pyjson.Object {
	text := strings.TrimSpace(path)
	if text == "" {
		return nil
	}
	base := deps.Path(text).ExpandUser(deps.Home)
	if !base.IsDir() {
		return nil
	}
	var row *registry.Item
	for _, candidate := range deps.LoadDeployed() {
		root := candidate.Str("root")
		if root == "" {
			continue
		}
		if deps.Path(root).ExpandUser(deps.Home).Text() == base.Text() {
			row = candidate
			break
		}
	}
	report := deps.ReuseInspect(base.Text(),
		reuse.InspectOptions{Row: AskReuseRow(row), Source: location})
	if !reuse.WorthReporting(report) {
		return nil
	}
	return report
}

func AskReuseRow(item *registry.Item) *reuse.Row {
	if item == nil {
		return nil
	}
	row := &reuse.Row{
		Name:      item.Str("name"),
		SessionID: item.Str("session_id"),
		Port:      item.Int("port"),
	}
	if value, present := item.Get("ports"); present {
		row.Ports = askIntsOf(value)
	}
	if value, present := item.Get("start_cmd"); present {
		row.StartCmd = askStringListOf(value)
	}
	if value, present := item.Get("start_cmds"); present {
		row.StartCmds = askStringListsOf(value)
	}
	if value, present := item.Get("env_patches"); present {
		row.EnvPatches = askAnyList(value)
	}
	return row
}

func askIntsOf(value any) []int {
	out := []int{}
	for _, item := range askAnyList(value) {
		if number, ok := askIntOK(item); ok {
			out = append(out, number)
		}
	}
	return out
}

func askIntOK(value any) (int, bool) {
	if !pyTruthy(value) {
		return 0, false
	}
	switch value.(type) {
	case int, int64, float64, string:
		return pyIntOrZero(value), true
	}
	return 0, false
}

func askStringListOf(value any) []string {
	out := []string{}
	for _, item := range askAnyList(value) {
		out = append(out, pyStrOr(item))
	}
	return out
}

func askStringListsOf(value any) [][]string {
	out := [][]string{}
	for _, item := range askAnyList(value) {
		out = append(out, askStringListOf(item))
	}
	return out
}

func askReuseHint(report *pyjson.Object) string {
	if report == nil {
		return ""
	}
	if value, _ := report.Get("reuse"); !pyTruthy(value) {
		return ""
	}
	return reuse.SummaryLine(report)
}

func askDetectForm(deps AskDeps, location string) string {
	text := strings.TrimSpace(location)
	if text == "" || askIsURLSource(text) {
		return ""
	}
	path := deps.Path(text).ExpandUser(deps.Home)
	if !path.IsDir() {
		return ""
	}
	method, _ := deps.DetectDeployMethod(path.Text())
	return method
}

func askSamePath(left string, right string) bool {
	return askNormcase(askAbspath(left)) == askNormcase(askAbspath(right))
}

func askNormcase(path string) string {
	text := hostpath.Str(path)
	if hostpath.IsWindows() {
		return strings.ToLower(text)
	}
	return text
}

func askAbspath(path string) string {
	if hostpath.IsAbs(path) {
		return hostpath.Str(path)
	}
	dir, err := os.Getwd()
	if err != nil {
		dir = ""
	}
	return hostpath.Str(hostpath.Join(dir, path))
}

func AskPortOwner(report map[string]any) *pyjson.Object {
	if len(report) == 0 {
		return nil
	}
	owners := []any{}
	if rows, ok := report["owners"].([]map[string]any); ok {
		for _, row := range rows {
			owners = append(owners, pyjson.NewObjectFrom(
				pyjson.F("pid", row["pid"]),
				pyjson.F("cmdline", row["cmdline"]),
				pyjson.F("local", row["local"]),
				pyjson.F("registered", row["registered"]),
				pyjson.F("project", row["project"]),
				pyjson.F("root", row["root"])))
		}
	}
	return pyjson.NewObjectFrom(
		pyjson.F("port", report["port"]),
		pyjson.F("owners", owners),
		pyjson.F("registered", report["registered"]),
		pyjson.F("project", report["project"]),
		pyjson.F("root", report["root"]),
		pyjson.F("pid", report["pid"]),
		pyjson.F("message", report["message"]))
}

func askExcDetail(err error) string {
	if err == nil {
		return "<EXC>"
	}
	return err.Error()
}
