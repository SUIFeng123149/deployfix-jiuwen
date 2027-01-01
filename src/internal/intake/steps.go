package intake

import (
	"path/filepath"
	"strconv"
	"strings"

	"deployfix/src/internal/pytext"
	"deployfix/src/internal/shellenv"
)

func (d Deps) DeriveScriptSteps(root string, platformName string) ([]string, *int) {
	script := d.FindScript(root, platformName)
	if script == nil {
		return []string{}, nil
	}
	port := d.DeriveScriptPort(*script)
	plan := shellenv.ScriptArgv(*script, platformName, d.Which)
	if len(plan.Argv) == 0 {
		return []string{"# 无法执行 " + filepath.Base(*script) + "：" + plan.Reason}, port
	}
	rel, ok := relativeTo(*script, root)
	if !ok {
		rel = filepath.Base(*script)
	}
	tool := filepath.Base(plan.Tool)
	for _, suffix := range []string{".exe", ".cmd", ".bat"} {
		if strings.HasSuffix(strings.ToLower(tool), suffix) {
			tool = tool[:len(tool)-len(suffix)]
			break
		}
	}
	steps := []string{}
	switch plan.Kind {
	case "posix":
		steps = []string{tool + " " + rel, "# 等价：chmod +x " + rel + " && ./" + rel}
	case "powershell":
		steps = []string{tool + ` -NoProfile -ExecutionPolicy Bypass -Command "& '` + rel + `'"`}
		if hint := shellenv.ScriptEncodingHint(*script, plan); hint != "" {
			steps = append(steps, "# 注意："+hint)
		}
	case "cmd":
		steps = []string{tool + " /c " + rel}
	default:
		steps = []string{tool + " " + rel}
	}
	return steps, port
}

func relativeTo(path string, root string) (string, bool) {
	cleanPath := filepath.Clean(path)
	cleanRoot := filepath.Clean(root)
	prefix := cleanRoot
	if !strings.HasSuffix(prefix, string(filepath.Separator)) {
		prefix += string(filepath.Separator)
	}
	if strings.HasPrefix(cleanPath, prefix) {
		return cleanPath[len(prefix):], true
	}
	if cleanPath == cleanRoot {
		return ".", true
	}
	return "", false
}

// DeriveLocalSteps local 模式的建议步骤与推测端口（供上下文与验证引擎使用）。
func (d Deps) DeriveLocalSteps(kind string, root string) ([]string, *int) {
	switch kind {
	case "maven":
		port := d.MavenPort(root)
		mvn := "mvn"
		if d.DetectFS.IsFile(joinPath(root, "mvnw")) {
			mvn = "./mvnw"
		}
		return []string{
			mvn + " -q -DskipTests package", // 构建 jar
			"java -jar target/*.jar",        // 启动（若 target 无 jar 先构建）
		}, port
	case "gradle":
		port := d.MavenPort(root) // Spring 配置同源复用
		gradle := "gradle"
		if d.DetectFS.IsFile(joinPath(root, "gradlew")) {
			gradle = "./gradlew"
		}
		return []string{
			gradle + " build",
			gradle + " bootRun 或 java -jar build/libs/*.jar",
		}, port
	case "node":
		port := d.NodeDevPort(root)
		pm := d.nodePM(root)
		return []string{
			map[string]string{"npm": "npm ci (或 npm install)",
				"pnpm": "pnpm install", "yarn": "yarn install"}[pm],
			pm + " run build （若有）",
			pm + " run dev / serve dist",
		}, port
	case "python":
		pm := d.pyPM(root)
		entry := d.findPythonEntry(root)
		steps := []string{
			map[string]string{"pip": "pip install -r requirements.txt (若存在)",
				"poetry": "poetry install", "uv": "uv sync"}[pm],
		}
		if entry != "" {
			steps = append(steps, "python "+entry)
		} else {
			steps = append(steps, "python app.py / main.py 等入口")
		}
		return steps, d.PythonPort(root)
	case "go":
		return []string{"go build ./...", "./bin/应用 或 go run ."}, nil
	case "rust":
		return []string{"cargo build --release (或 cargo build)", "cargo run --release (后台)"}, nil
	case "dotnet":
		return []string{"dotnet restore", "dotnet run (后台；端口见 appsettings.json)"}, nil
	case "php":
		fallback := 8000
		return []string{"composer install (若存在 composer.json)",
			"php artisan serve --host 0.0.0.0 --port 8000"}, &fallback
	case "ruby":
		port := d.RubyPort(root)
		steps := []string{"bundle install"}
		if d.isRailsProject(root) {
			steps = append(steps, "bundle exec rails server -b 0.0.0.0"+rubyPortArg(port))
		} else {
			steps = append(steps, "bundle exec rackup"+rubyPortArg(port))
		}
		return steps, port
	case "make":
		return []string{"make " + d.makeRunTarget(root) + " (后台)"}, nil
	case LocalHintStatic:
		return []string{
			"python -m http.server <port>",
			"# 或（本机有 Node 时）：npx serve -l <port>",
			"# <port> 用部署时 --port 指定的那个；没指定就先别猜端口",
		}, nil
	}
	return []string{}, nil
}

func (d Deps) isRailsProject(root string) bool {
	return d.DetectFS.IsFile(joinPath(joinPath(root, "config"), "application.rb"))
}

func rubyPortArg(port *int) string {
	if port == nil {
		return ""
	}
	return " -p " + strconv.Itoa(*port)
}

// nodePM 按锁文件选择包管理器（pnpm/yarn/npm）。
func (d Deps) nodePM(root string) string {
	if d.DetectFS.IsFile(joinPath(root, "pnpm-lock.yaml")) {
		return "pnpm"
	}
	if d.DetectFS.IsFile(joinPath(root, "yarn.lock")) {
		return "yarn"
	}
	return "npm"
}

// pyPM 按锁文件选择 Python 包管理器（poetry/uv/pip）。
func (d Deps) pyPM(root string) string {
	if d.DetectFS.IsFile(joinPath(root, "poetry.lock")) {
		return "poetry"
	}
	if d.DetectFS.IsFile(joinPath(root, "uv.lock")) {
		return "uv"
	}
	return "pip"
}

// findPythonEntry 常见 Python 服务入口（app/main/server/run/wsgi/asgi/manage.py）。
func (d Deps) findPythonEntry(root string) string {
	for _, name := range PythonEntries {
		if d.DetectFS.IsFile(joinPath(root, name)) {
			return name
		}
	}
	return ""
}

func (d Deps) makeRunTarget(root string) string {
	text, err := d.DetectFS.ReadText(joinPath(root, "Makefile"))
	if err != nil {
		return "run"
	}
	targets := map[string]bool{}
	for _, line := range pytext.SplitLines(text) {
		strip := strings.TrimSpace(line)
		if strip == "" || strings.HasPrefix(strip, ".") || strings.HasPrefix(strip, "#") {
			continue
		}
		if !strings.Contains(strip, ":") {
			continue
		}
		head, _, _ := strings.Cut(strip, ":")
		name := strings.TrimSpace(head)
		if name == "" || strings.HasPrefix(name, "$") || strings.Contains(name, "=") {
			continue // 变量定义/递归变量行
		}
		targets[name] = true
	}
	for _, preferred := range []string{"run", "start", "dev", "deploy", "serve"} {
		if targets[preferred] {
			return preferred
		}
	}
	return "run"
}
