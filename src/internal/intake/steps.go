package intake

import (
	"path/filepath"
	"strconv"
	"strings"

	"deployfix/src/internal/pytext"
	"deployfix/src/internal/shellenv"
)

// 本文件是 `intake/deploy_detect.py` 的**建议步骤面**：script 形态与 local 形态各给一串
// "给人在项目里照着跑"的指引（用户可见文案逐字进契约）。
//
// 参考实现的两条设计取舍（照抄）：
//
//   - script 形态**按平台**给出真能跑的那条命令（v0.28.0）：跑不了时给的是
//     "为什么跑不了 + 下一步"，而不是一条注定失败的命令；
//   - 步骤里用**项目内相对路径**（`sh deploy.sh`）—— 把 `/usr/bin/sh /abs/path/deploy.sh`
//     那种绝对形式砸给用户既难读也没法照抄。

// DeriveScriptSteps script 形态的建议步骤：**按平台给出真能跑的那条命令**。
//
// 返回 `(步骤, 脚本推断的端口)`。
func (d Deps) DeriveScriptSteps(root string, platformName string) ([]string, *int) {
	script := d.FindScript(root, platformName)
	if script == nil {
		return []string{}, nil
	}
	port := d.DeriveScriptPort(*script)
	plan := shellenv.ScriptArgv(*script, platformName, d.Which)
	if len(plan.Argv) == 0 {
		// `script.name` / `Path(plan.tool).name` 都是**宿主语义**的基名（见 detect.go 的说明）。
		return []string{"# 无法执行 " + filepath.Base(*script) + "：" + plan.Reason}, port
	}
	rel, ok := relativeTo(*script, root)
	if !ok {
		rel = filepath.Base(*script)
	}
	tool := filepath.Base(plan.Tool)
	for _, suffix := range []string{".exe", ".cmd", ".bat"} { // 步骤是给人看的：`powershell.EXE` → `powershell`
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

// relativeTo 复刻 `script.relative_to(root)`（词法前缀判定；不是前缀时给 `ok=false`，
// 调用方照参考实现回落到 `Path(script.name)`）。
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
		// v0.12.0：项目自带 mvnw 时优先用它（版本最准、零安装；见 toolchain.py 四级对齐）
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
		// A7（docs/dev/deploy-coverage-plan.md §4.3）：Ruby 项目此前**一条步骤都没有**
		// （DeriveLocalSteps 没有分支）⇒ 构建启动只能靠模型或人工。
		//
		// 两条硬约束都来自那张卡：
		//   ① 端口**取不到就不猜** —— RubyPort 只认 config/puma.rb 与 .env 的 PORT；
		//      两处都没有时**不加 -p**，并且返回 nil 端口 ⇒ 验证走「无端口 ⇒ 进程验证」那一档
		//      （与 NodeDevPort 返回 nil 是同一个语义；无脑回落 Rails 默认 3000 属于"猜"，
		//      服务明明起来了也可能被拿去探一个没人监听的号）；
		//   ② rails 与 rack 分开：config/application.rb 是 Rails 的定义性文件，config.ru
		//      是 rackup 的定义性文件。两个都在时按 Rails 走（Rails 项目本来也带 config.ru）。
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
		// 纯静态站（M5 · A4）：没有构建步骤，起一个静态文件服务器就是"部署"。
		//
		// **端口照「不猜」**：`<port>` 是占位符，真端口只来自部署时用户给的 `--port`
		// （那条要求写进会话上下文块，模型据此替换）；没给就不写死任何数字，
		// 也**不**在这里返回推断端口（返回非 nil 就是替用户猜了一个，§10.4 第 83 条同族）。
		return []string{
			"python -m http.server <port>",
			"# 或（本机有 Node 时）：npx serve -l <port>",
			"# <port> 用部署时 --port 指定的那个；没指定就先别猜端口",
		}, nil
	}
	return []string{}, nil
}

// isRailsProject 判断 Ruby 项目是 Rails 还是纯 rack：config/application.rb 是 Rails 的
// 定义性文件（rails new 一定生成它），config.ru 是 rackup 的定义性文件。
//
// **两个都在时按 Rails 走**：Rails 项目本来也生成 config.ru（bin/rails server 那条才是
// 官方启动方式，rackup 只在非常规场景用）。
func (d Deps) isRailsProject(root string) bool {
	return d.DetectFS.IsFile(joinPath(joinPath(root, "config"), "application.rb"))
}

// rubyPortArg Ruby 两档共用的端口参数：有端口 → " -p <port>"；没有 → **空串**（不猜）。
//
// rails server 与 rackup 的短选项都是 -p（Rails 把它转给 Puma / WEBrick，rackup 用它开
// 自己的 socket），所以两档共用同一份拼接；分开命名只会让人以为它们不一样。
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

// makeRunTarget 从 Makefile 选运行目标（优先 run > start > dev > deploy > serve；读不到 → run）。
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
