package deployed

import (
	"bufio"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"deployfix/src/internal/intake"
	"deployfix/src/internal/pyjson"
)

// MiddlewareContainer 一个"可能属于本部署"的容器（只留判归属与拼命令要用的格）。
type MiddlewareContainer struct {
	// Name 容器名（`docker stop/start` 用它）。
	Name string
	// Project `com.docker.compose.project`；空 = 不属于任何 compose 项目（`docker run` 起的）。
	Project string
	// WorkingDir / ConfigFiles / Service 都是 compose 标签（用于整组 stop/up）。
	WorkingDir  string
	ConfigFiles []string
	Service     string
	// Image 镜像名（`mysql:8` 这种，参与"像不像基础设施"的判据）。
	Image string
	// Running 现在在不在跑（`Up …`）。
	Running bool
	Mounts  []string
	Volumes []string
}

const middlewarePSFormat = `{{.Names}}` + "\t" + `{{.Label "com.docker.compose.project"}}` + "\t" +
	`{{.Label "com.docker.compose.project.working_dir"}}` + "\t" +
	`{{.Label "com.docker.compose.project.config_files"}}` + "\t" +
	`{{.Label "com.docker.compose.service"}}` + "\t" + `{{.Image}}` + "\t" + `{{.Status}}`

const middlewareInspectFormat = `{{.Name}}|{{range .Mounts}}{{if eq .Type "bind"}}{{.Source}}` + "\x1f" + `{{end}}{{end}}|{{range .Mounts}}{{if .Name}}{{.Name}}` + "\x1f" + `{{end}}{{end}}`

func ParseMiddlewarePS(text string) []MiddlewareContainer {
	out := []MiddlewareContainer{}
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		cells := strings.Split(line, "\t")
		if len(cells) < 7 {
			continue
		}
		name := strings.TrimSpace(cells[0])
		if name == "" {
			continue
		}
		out = append(out, MiddlewareContainer{
			Name:        name,
			Project:     strings.TrimSpace(cells[1]),
			WorkingDir:  strings.TrimSpace(cells[2]),
			ConfigFiles: splitConfigFiles(cells[3]),
			Service:     strings.TrimSpace(cells[4]),
			Image:       strings.TrimSpace(cells[5]),
			Running:     strings.HasPrefix(strings.TrimSpace(cells[6]), "Up"),
		})
	}
	return out
}

func splitConfigFiles(text string) []string {
	out := []string{}
	for _, part := range strings.Split(text, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// ParseMiddlewareInspect 解析 `docker inspect -f <middlewareInspectFormat> <names…>` 的输出。
//
// 返回 `{容器名: (bind 源, 卷名)}`；名字带前导 `/` 时削掉（`docker inspect` 的 `.Name` 形状）。
func ParseMiddlewareInspect(text string) map[string]struct {
	Mounts  []string
	Volumes []string
} {
	out := map[string]struct {
		Mounts  []string
		Volumes []string
	}{}
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		cells := strings.Split(line, "|")
		if len(cells) < 3 {
			continue
		}
		name := strings.TrimPrefix(strings.TrimSpace(cells[0]), "/")
		if name == "" {
			continue
		}
		out[name] = struct {
			Mounts  []string
			Volumes []string
		}{Mounts: splitUnitSeparated(cells[1]), Volumes: splitUnitSeparated(cells[2])}
	}
	return out
}

// splitUnitSeparated 拆 `\x1f` 分隔的列表（模板里用 `\x1f` 当分隔符，路径里的逗号不会撞车）。
func splitUnitSeparated(text string) []string {
	out := []string{}
	for _, part := range strings.Split(text, "\x1f") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// ── 路径判据（Windows 与 WSL 两种写法都要认）──────────────────────────────────

func MiddlewarePathUnder(path, root string) bool {
	left, right := middlewareNormPath(path), middlewareNormPath(root)
	if left == "" || right == "" {
		return false
	}
	return left == right || strings.HasPrefix(left, right+"/")
}

func middlewareNormPath(path string) string {
	text := strings.TrimSpace(path)
	if text == "" {
		return ""
	}
	text = strings.ReplaceAll(text, "\\", "/")
	for _, prefix := range []string{"/run/desktop/mnt/host/", "/mnt/"} {
		if strings.HasPrefix(text, prefix) {
			rest := text[len(prefix):]
			if len(rest) >= 2 && rest[1] == '/' && isASCIILetter(rest[0]) {
				text = rest[:1] + ":" + rest[1:]
			}
			break
		}
	}
	text = strings.TrimRight(text, "/")
	if len(text) >= 2 && text[1] == ':' && isASCIILetter(text[0]) {
		text = strings.ToLower(text)
	}
	return text
}

func isASCIILetter(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// ── 归属判据 ─────────────────────────────────────────────────────────────────

func MiddlewareNamePrefix(name string) string {
	text := slug(name)
	if text == "" {
		return ""
	}
	return text + "-"
}

func middlewareLooksInfra(row MiddlewareContainer) bool {
	return intake.IsInfraService(row.Name) || intake.IsInfraService(row.Service) ||
		intake.IsInfraService(row.Image)
}

func middlewareNameIsInfraService(name, prefix string) bool {
	lowered := strings.ToLower(strings.TrimSpace(name))
	if prefix == "" || !strings.HasPrefix(lowered, strings.ToLower(prefix)) {
		return false
	}
	suffix := strings.TrimPrefix(lowered, strings.ToLower(prefix))
	suffix = strings.TrimSuffix(suffix, "-")
	suffix = regexpNumberSuffix.ReplaceAllString(suffix, "")
	if suffix == "" {
		return false
	}
	for _, hint := range intake.InfraServiceHints() {
		if strings.EqualFold(hint, suffix) {
			return true
		}
	}
	return false
}

var regexpNumberSuffix = regexp.MustCompile(`[-_][0-9]+$`)

func SelectMiddlewareContainers(rows []MiddlewareContainer, root, name, project string) []MiddlewareContainer {
	prefix := MiddlewareNamePrefix(name)
	declared := middlewareDeclaredContainerNames(root)
	out := []MiddlewareContainer{}
	for _, row := range rows {
		if row.Project != "" {
			if (project != "" && row.Project == project) ||
				MiddlewarePathUnder(row.WorkingDir, root) || middlewareAnyUnder(row.ConfigFiles, root) {
				out = append(out, row)
			}
			continue
		}
		if !middlewareLooksInfra(row) {
			continue
		}
		byDeclared := declared[strings.ToLower(row.Name)]
		byName := middlewareNameIsInfraService(row.Name, prefix)
		byMount := middlewareAnyUnder(row.Mounts, root)
		if byDeclared || byName || byMount {
			out = append(out, row)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// middlewareDeclaredContainerNames 项目内各 compose 文件声明的 `container_name:`（小写集合）。
func middlewareDeclaredContainerNames(root string) map[string]bool {
	out := map[string]bool{}
	for _, path := range middlewareComposeFiles(root) {
		header, ok := ReadComposeHeader(path)
		if !ok {
			continue
		}
		for _, name := range header.ContainerNames {
			out[strings.ToLower(strings.TrimSpace(name))] = true
		}
	}
	return out
}

func middlewareAnyUnder(paths []string, root string) bool {
	for _, path := range paths {
		if MiddlewarePathUnder(path, root) {
			return true
		}
	}
	return false
}

func ScanMiddlewareContainers(run Runner, root, name, project string) ([]MiddlewareContainer, error) {
	if run == nil {
		return nil, nil
	}
	code, out := run([]string{"docker", "ps", "-a", "--format", middlewarePSFormat}, "",
		60*time.Second)
	if code != 0 {
		return nil, fmt.Errorf("`docker ps -a` 退出码 %d：%s", code, oneLine(out, 200))
	}
	rows := ParseMiddlewarePS(out)
	need := []string{}
	for _, row := range rows {
		if row.Project == "" {
			need = append(need, row.Name)
		}
	}
	if len(need) > 0 {
		argv := append([]string{"docker", "inspect", "-f", middlewareInspectFormat}, need...)
		if code, out := run(argv, "", 120*time.Second); code == 0 {
			found := ParseMiddlewareInspect(out)
			for index := range rows {
				if detail, ok := found[rows[index].Name]; ok {
					rows[index].Mounts = detail.Mounts
					rows[index].Volumes = detail.Volumes
				}
			}
		}
	}
	return SelectMiddlewareContainers(rows, root, name, project), nil
}

const middlewareProjectPrefix = "deployfix-"

func MiddlewareProjectName(name, root string, specs []middlewareDeps, found []MiddlewareContainer) string {
	for _, row := range found {
		if row.Project != "" {
			return row.Project
		}
	}
	for _, spec := range specs {
		if project := composeProjectOption(spec.argv); project != "" {
			return project
		}
	}
	for _, spec := range specs {
		if project := composeNameFromArgv(spec.argv, middlewareRunCwd(spec, root)); project != "" {
			return project
		}
	}
	if project := projectComposeName(root, middlewareWantedServices(specs, found), middlewareContainerNames(found)); project != "" {
		return project
	}
	stem := MiddlewareBaseName(root)
	if stem == "" {
		stem = strings.TrimSpace(name)
	}
	if stem == "" {
		return ""
	}
	return middlewareProjectPrefix + slug(stem)
}

func MiddlewareBaseName(path string) string {
	text := middlewareNormPath(path)
	if text == "" {
		return ""
	}
	if index := strings.LastIndex(text, "/"); index >= 0 {
		return text[index+1:]
	}
	return text
}

func middlewareWantedServices(specs []middlewareDeps, found []MiddlewareContainer) []string {
	out := []string{}
	for _, spec := range specs {
		out = append(out, spec.services...)
	}
	for _, row := range found {
		if row.Service != "" {
			out = append(out, row.Service)
		}
	}
	return sortedUnique(out)
}

func middlewareContainerNames(found []MiddlewareContainer) []string {
	out := make([]string, 0, len(found))
	for _, row := range found {
		out = append(out, row.Name)
	}
	return out
}

func composeProjectOption(argv []string) string {
	options, ok := middlewareGlobalOptions(argv)
	if !ok {
		return ""
	}
	for index := 0; index < len(options); index++ {
		token := options[index]
		switch {
		case token == "-p" || token == "--project-name":
			if index+1 < len(options) {
				return options[index+1]
			}
		case strings.HasPrefix(token, "--project-name="):
			return strings.TrimPrefix(token, "--project-name=")
		case strings.HasPrefix(token, "-p="):
			return strings.TrimPrefix(token, "-p=")
		}
	}
	return ""
}

func WithComposeProject(argv []string, project string) []string {
	if strings.TrimSpace(project) == "" || len(argv) == 0 {
		return argv
	}
	if composeProjectOption(argv) != "" {
		return argv
	}
	head := 1
	if len(argv) >= 2 && strings.EqualFold(argv[1], "compose") {
		head = 2
	}
	out := make([]string, 0, len(argv)+2)
	out = append(out, argv[:head]...)
	out = append(out, "-p", project)
	out = append(out, argv[head:]...)
	return out
}

// composeFilesFromArgv 取一条 compose 命令里 `-f` / `--file` 点到的 compose 文件（原样，不解析）。
func composeFilesFromArgv(argv []string) []string {
	out := []string{}
	for index := 0; index < len(argv); index++ {
		token := argv[index]
		switch {
		case token == "-f" || token == "--file":
			if index+1 < len(argv) {
				out = append(out, argv[index+1])
				index++
			}
		case strings.HasPrefix(token, "--file="):
			out = append(out, strings.TrimPrefix(token, "--file="))
		}
	}
	return out
}

func composeNameFromArgv(argv []string, cwd string) string {
	for _, file := range composeFilesFromArgv(argv) {
		path := file
		if !filepath.IsAbs(path) && cwd != "" {
			path = filepath.Join(cwd, file)
		}
		if header, ok := ReadComposeHeader(path); ok && header.Name != "" {
			return header.Name
		}
	}
	return ""
}

// ComposeHeader 是一份 compose 文件里"我们关心的那几格"。
type ComposeHeader struct {
	Name string
	// Services 是 `services:` 下的一级键。
	Services       []string
	ContainerNames []string
}

func ReadComposeHeader(path string) (ComposeHeader, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ComposeHeader{}, false
	}
	header := ComposeHeader{}
	inServices := false
	section := ""
	for _, line := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
		trimmed := strings.TrimRight(line, " \t")
		if trimmed == "" || strings.HasPrefix(strings.TrimSpace(trimmed), "#") {
			continue
		}
		indent := len(trimmed) - len(strings.TrimLeft(trimmed, " "))
		body := strings.TrimSpace(trimmed)
		switch {
		case indent == 0:
			inServices = strings.HasPrefix(body, "services:")
			section = ""
			if name, ok := yamlScalar(body, "name"); ok {
				header.Name = name
			}
		case indent == 2 && inServices:
			if key, _, ok := yamlKeyValue(body); ok {
				header.Services = append(header.Services, key)
				section = key
			}
		case indent >= 4 && inServices && section != "":
			if name, ok := yamlScalar(body, "container_name"); ok {
				header.ContainerNames = append(header.ContainerNames, name)
			}
		}
	}
	if header.Name == "" && len(header.Services) == 0 && len(header.ContainerNames) == 0 {
		return ComposeHeader{}, false
	}
	return header, true
}

func yamlScalar(body, key string) (string, bool) {
	got, value, ok := yamlKeyValue(body)
	if !ok || got != key {
		return "", false
	}
	value = strings.TrimSpace(value)
	value = strings.Trim(value, `"'`)
	if value == "" || strings.HasPrefix(value, "|") || strings.HasPrefix(value, ">") ||
		strings.HasPrefix(value, "[") || strings.HasPrefix(value, "{") {
		return "", false
	}
	return value, true
}

func yamlKeyValue(body string) (string, string, bool) {
	index := strings.Index(body, ":")
	if index <= 0 {
		return "", "", false
	}
	key := strings.TrimSpace(body[:index])
	if key == "" || strings.ContainsAny(key, " \t") {
		return "", "", false
	}
	return key, body[index+1:], true
}

func projectComposeName(root string, wantedServices, wantedContainers []string) string {
	if strings.TrimSpace(root) == "" {
		return ""
	}
	candidates := []composeCandidate{}
	for _, path := range middlewareComposeFiles(root) {
		if header, ok := ReadComposeHeader(path); ok && header.Name != "" {
			candidates = append(candidates, composeCandidate{path: path, header: header})
		}
	}
	if len(candidates) == 0 {
		return ""
	}
	if name := pickUniqueName(candidates, wantedContainers, func(c composeCandidate) []string {
		return c.header.ContainerNames
	}); name != "" {
		return name
	}
	if name := pickUniqueName(candidates, wantedServices, func(c composeCandidate) []string {
		return c.header.Services
	}); name != "" {
		return name
	}
	if len(candidates) == 1 {
		return candidates[0].header.Name
	}
	return ""
}

func pickUniqueName(candidates []composeCandidate, wanted []string,
	declared func(composeCandidate) []string) string {
	if len(wanted) == 0 {
		return ""
	}
	hit := ""
	for _, candidate := range candidates {
		have := map[string]bool{}
		for _, item := range declared(candidate) {
			have[strings.ToLower(item)] = true
		}
		covered := true
		for _, item := range wanted {
			if !have[strings.ToLower(item)] {
				covered = false
				break
			}
		}
		if !covered {
			continue
		}
		if hit != "" && hit != candidate.header.Name {
			return ""
		}
		hit = candidate.header.Name
	}
	return hit
}

// composeCandidate 是"根下的一份 compose 文件 + 它声明的几格"。
type composeCandidate struct {
	path   string
	header ComposeHeader
}

func middlewareComposeFiles(root string) []string {
	skip := map[string]bool{"node_modules": true, ".git": true, "target": true, "dist": true,
		"build": true, ".venv": true, "venv": true, "__pycache__": true}
	out := []string{}
	base := filepath.Clean(root)
	_ = filepath.WalkDir(base, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if entry.IsDir() {
			if path == base {
				return nil
			}
			if skip[entry.Name()] || strings.HasPrefix(entry.Name(), ".") {
				return fs.SkipDir
			}
			if middlewarePathDepth(base, path) >= 3 {
				return fs.SkipDir
			}
			return nil
		}
		switch strings.ToLower(entry.Name()) {
		case "docker-compose.yml", "docker-compose.yaml", "compose.yml", "compose.yaml":
			out = append(out, path)
		}
		return nil
	})
	sort.Strings(out)
	return out
}

// middlewarePathDepth `path` 比 `base` 深几层。
func middlewarePathDepth(base, path string) int {
	relative, err := filepath.Rel(base, path)
	if err != nil || relative == "." {
		return 0
	}
	return len(strings.Split(filepath.ToSlash(relative), "/"))
}

func sortedUnique(items []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, item := range items {
		text := strings.TrimSpace(item)
		if text == "" || seen[text] {
			continue
		}
		seen[text] = true
		out = append(out, text)
	}
	sort.Strings(out)
	return out
}

func oneLine(text string, limit int) string {
	flat := strings.Join(strings.Fields(text), " ")
	return headChars(flat, limit)
}

// CommandCwdKey 是一条 argv 在 cwd 表里的键（用 `\x00` 拼，避免空格歧义）。
func CommandCwdKey(argv []string) string {
	return strings.Join(argv, "\x00")
}

func ReadSessionCommandCwds(home, sessionID string) map[string]string {
	id := strings.TrimSpace(sessionID)
	if id == "" || strings.TrimSpace(home) == "" {
		return nil
	}
	path := filepath.Join(home, "sessions", id, "transcript.jsonl")
	handle, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer func() { _ = handle.Close() }()
	seen := map[string]string{}
	conflict := map[string]bool{}
	scanner := bufio.NewScanner(handle)
	scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		parsed, err := pyjson.Decode([]byte(line))
		if err != nil {
			continue
		}
		collectCommandCwds(parsed, seen, conflict)
	}
	for key := range conflict {
		delete(seen, key)
	}
	if len(seen) == 0 {
		return nil
	}
	return seen
}

// collectCommandCwds 在一条会话记录里找 `{argv: [...], cwd: "…"}` 这种形状（两种都认）。
func collectCommandCwds(node any, seen map[string]string, conflict map[string]bool) {
	switch value := node.(type) {
	case []any:
		for _, item := range value {
			collectCommandCwds(item, seen, conflict)
		}
	case *pyjson.Object:
		argv := objectArgv(value)
		cwd := objectStringField(value, "cwd")
		if len(argv) > 0 && cwd != "" {
			key := CommandCwdKey(argv)
			if previous, ok := seen[key]; ok && previous != cwd {
				conflict[key] = true
			} else {
				seen[key] = cwd
			}
		}
		for _, field := range value.Fields() {
			collectCommandCwds(field.Value, seen, conflict)
		}
	}
}

func objectArgv(object *pyjson.Object) []string {
	raw, _ := object.Get("argv")
	items, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		text, isText := item.(string)
		if !isText {
			return nil
		}
		out = append(out, text)
	}
	return out
}

func objectStringField(object *pyjson.Object, key string) string {
	if raw, ok := object.Get(key); ok {
		if text, isText := raw.(string); isText {
			return text
		}
	}
	return ""
}

func CommandCwdFor(argv []string, fallback string, cwds map[string]string) string {
	if len(argv) == 0 || len(cwds) == 0 {
		return fallback
	}
	cwd, ok := cwds[CommandCwdKey(argv)]
	if !ok {
		return fallback
	}
	cwd = strings.TrimSpace(cwd)
	if cwd == "" || cwd == fallback {
		return fallback
	}
	if !isDir(cwd) {
		return fallback
	}
	return cwd
}
