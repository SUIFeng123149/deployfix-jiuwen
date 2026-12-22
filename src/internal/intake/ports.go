package intake

import (
	"encoding/json"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

// 本文件是 `intake/deploy_detect.py` 的**端口推断面**：启动脚本端口、Maven/Python 配置端口、
// Node 四级证据链，外加 compose 端口写法解析（`_parse_port`）。
//
// 两条纪律：
//
//   - 正则按参考实现**逐字**翻译（`\b` / `\d` 在 Python 里是 Unicode 语义、Go 只有 ASCII ——
//     登记在案，真项目里不会踩到；见 docs §12.15 的"有意差异"）；
//   - 读文件失败一律**静默**（参考实现吞 `OSError`），但"问过哪些文件"照样进金标的 `calls`。

// scriptPortPatterns `_SCRIPT_PORT_PATTERNS`：两条正则的**先后**也是契约。
var scriptPortPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?:--port|\bPORT|\bport)\s*['"]?[=:, ]\s*['"]?(\d{2,5})\b`),
	regexp.MustCompile(`(?:localhost|127\.0\.0\.1|0\.0\.0\.0):['"]?(\d{2,5})\b`),
}

// DeriveScriptPort 从启动脚本文本推断服务端口（script / systemd 方式的健康目标）。
func (d Deps) DeriveScriptPort(script string) *int {
	text, err := d.DetectFS.ReadText(script)
	if err != nil {
		return nil
	}
	for _, pattern := range scriptPortPatterns {
		if match := pattern.FindStringSubmatch(text); match != nil {
			if number, err := strconv.Atoi(match[1]); err == nil {
				return &number
			}
		}
	}
	return nil
}

// ── Maven / Gradle（后端配置）────────────────────────────────────────────────

// inlineAddressRE 源码嵌入式服务器端口（`new InetSocketAddress(5089)`）。
var inlineAddressRE = regexp.MustCompile(`InetSocketAddress\s*\(\s*(\d{2,5})`)

// MavenPort 从后端配置读 `server.port`（properties/YAML 嵌套）；无配置时扫描 Java 源码的
// 嵌入式服务器端口；默认 8080。
//
// **照抄的一处怪癖**：properties 那一支要求行里有 `:`（`if s.startswith("server.port") and
// ":" in s`），所以真实 `.properties` 文件里的 `server.port=7001`（等号）**认不出来**，
// 会掉到默认 8080 —— 金标 `maven_port_properties_equals_ignored` 钉住了它。
func (d Deps) MavenPort(root string) *int {
	resources := []string{}
	resources = append(resources, d.DetectFS.RGlob(root, "application*.yml")...)
	resources = append(resources, d.DetectFS.RGlob(root, "application*.yaml")...)
	resources = append(resources, d.DetectFS.RGlob(root, "application*.properties")...)
	for _, file := range resources {
		inServer := false
		text, err := d.DetectFS.ReadText(file)
		if err != nil {
			continue
		}
		for _, line := range pytext.SplitLines(text) {
			strip := strings.TrimSpace(line)
			if strings.HasPrefix(strip, "server.port") && strings.Contains(strip, ":") {
				if number, ok := asciiInt(propertyValue(strip)); ok {
					return &number
				}
			}
			if strip == "server:" || strings.HasPrefix(strip, "server:") {
				inServer = true
				continue
			}
			if inServer && strings.HasPrefix(strip, "port:") && len(strings.Split(strip, ":")) == 2 {
				if number, ok := asciiInt(propertyValue(strip)); ok {
					return &number
				}
			}
			if inServer && !strings.HasPrefix(strip, "#") && strip != "" &&
				!strings.HasPrefix(strip, "port") {
				inServer = false // 离开 server 段
			}
		}
	}
	for _, file := range d.DetectFS.RGlob(root, "*.java") {
		text, err := d.DetectFS.ReadText(file)
		if err != nil {
			break // 参考实现把整个循环包在同一个 try 里（读失败**中止**，不是 continue）
		}
		if match := inlineAddressRE.FindStringSubmatch(text); match != nil {
			if number, err := strconv.Atoi(match[1]); err == nil {
				return &number
			}
		}
	}
	fallback := 8080 // Spring Boot 默认
	return &fallback
}

// propertyValue 复刻 `s.split(":", 1)[1].strip().split("#")[0].strip()`。
func propertyValue(line string) string {
	_, rest, _ := strings.Cut(line, ":")
	value := strings.TrimSpace(rest)
	value, _, _ = strings.Cut(value, "#")
	return strings.TrimSpace(value)
}

// asciiInt 复刻 `value.isdigit()` + `int(value)`（只认 ASCII 数字，见 `asciiDigits` 的登记）。
func asciiInt(value string) (int, bool) {
	if !asciiDigits(value) {
		return 0, false
	}
	number, err := strconv.Atoi(value)
	if err != nil {
		return 0, false
	}
	return number, true
}

// pythonPortRE `port\s*[=:]\s*(\d{2,5})`（IGNORECASE）。
var pythonPortRE = regexp.MustCompile(`(?i)port\s*[=:]\s*(\d{2,5})`)

// PythonPort 从常见入口文件提取端口（`port = 5088` / `PORT=...` 风格）。
func (d Deps) PythonPort(root string) *int {
	for _, name := range []string{"app.py", "main.py", "server.py", "run.py"} {
		entry := joinPath(root, name)
		if !d.DetectFS.IsFile(entry) {
			continue
		}
		text, err := d.DetectFS.ReadText(entry)
		if err != nil {
			continue
		}
		if match := pythonPortRE.FindStringSubmatch(text); match != nil {
			if number, err := strconv.Atoi(match[1]); err == nil {
				return &number
			}
		}
	}
	return nil
}

// ── Ruby（A7 / M2）──────────────────────────────────────────────────────────
//
// 为什么单独一条而**不**复用 Node 那四级链：Ruby 的端口约定只有两个来源，都是有据可查的
// "项目自己写的"，再往下就只剩框架默认值（Rails 3000 / rackup 9292）—— 那是**猜**。
// 这条卡（docs/dev/deploy-coverage-plan.md §4.3 A7）明写「取不到就不猜」：沿用今天
// 「无端口 ⇒ 进程验证」那一档，宁可让验证去看后台进程，也不去探一个没人监听的号
// （NodeDevPort 的注释里记着同一个教训：无脑回落 5173 曾让「服务明明起来了」被判成未通过）。

// pumaPortRE 认 puma.rb 里的**字面量**写法：`port 3000` / `port "3000"`。
var pumaPortRE = regexp.MustCompile("(?m)^\\s*port\\s+['\"]?(\\d{2,5})\\b")

// pumaEnvFetchPortRE 认 `port ENV.fetch("PORT") { 3000 }` 里的**默认值** 3000：
// 那是项目作者写下的约定端口（env 没设时 puma 就用它），不是我们猜的框架默认值。
var pumaEnvFetchPortRE = regexp.MustCompile(`ENV\.fetch\(\s*['"]PORT['"]\s*\)\s*\{\s*(\d{2,5})\s*\}`)

// RubyPort 从项目约定推 Ruby 服务的端口：`config/puma.rb` → `.env` 的 `PORT`；都没有 → nil。
//
// **nil 不是失败**：它表示「这个项目没有可读的端口约定」，调用方据此不加 `-p` 并且
// 让验证走「无端口 ⇒ 进程验证」那一档（与 NodeDevPort 返回 nil 的语义一致）。
func (d Deps) RubyPort(root string) *int {
	puma := joinPath(joinPath(root, "config"), "puma.rb")
	if d.DetectFS.IsFile(puma) {
		text := d.readTextOr(puma)
		if port := firstPort(text, pumaPortRE, pumaEnvFetchPortRE); port != nil {
			return port
		}
	}
	// `.env` 家族与 Node 共用同一张表（NodeEnvFiles 就是"常见 .env 文件名"，与语言无关）。
	for _, name := range NodeEnvFiles {
		envFile := joinPath(root, name)
		if d.DetectFS.IsFile(envFile) {
			if port := firstPort(d.readTextOr(envFile), envPortRE); port != nil {
				return port
			}
		}
	}
	return nil
}

// ── Node（四级证据链）────────────────────────────────────────────────────────

// NodeEnvFiles `.env` 候选（**顺序也是契约**）。
var NodeEnvFiles = []string{".env", ".env.local", ".env.development", ".env.production",
	".env.example", ".env.sample", ".env.template"}

// NodeEntryFiles 入口文件候选（**顺序也是契约**）。
var NodeEntryFiles = []string{"server.js", "app.js", "index.js", "main.js", "bin/www",
	"src/server.js", "src/app.js", "src/index.js", "src/main.js"}

// FrontendDefault 前端框架/配置文件 → 默认开发端口。
type FrontendDefault struct {
	Key  string
	Port int
}

// NodeFrontendDefaults 前端开发服务器默认端口（仅在确认是前端框架时才用它兜底）。
var NodeFrontendDefaults = []FrontendDefault{
	{"vite", 5173}, {"next", 3000}, {"nuxt", 3000}, {"react-scripts", 3000},
	{"@angular/core", 4200}, {"@vue/cli-service", 8080}, {"webpack-dev-server", 8080},
}

// NodeFrontendConfigs 前端配置文件 → 默认端口。
var NodeFrontendConfigs = []FrontendDefault{
	{"next.config.js", 3000}, {"next.config.mjs", 3000}, {"next.config.ts", 3000},
	{"nuxt.config.js", 3000}, {"nuxt.config.ts", 3000},
	{"angular.json", 4200}, {"vue.config.js", 8080}, {"webpack.config.js", 8080},
}

var (
	envPortRE          = regexp.MustCompile(`(?m)^[ \t]*PORT[ \t]*=[ \t]*['"]?(\d{2,5})\b`)
	nodeListenRE       = regexp.MustCompile(`\.listen\(\s*(?:process\.env\.(?:PORT|port)\s*\|\|\s*)?['"]?(\d{2,5})\b`)
	nodeEnvFallbackRE  = regexp.MustCompile(`process\.env\.(?:PORT|port)\s*\|\|\s*['"]?(\d{2,5})\b`)
	frontendPortRE     = regexp.MustCompile(`port\s*:\s*(\d{2,5})`)
	scriptPortNumberRE = regexp.MustCompile(`^(\d{2,5})`)
	viteConfigNames    = []string{"vite.config.js", "vite.config.ts", "vite.config.mjs", "vite.config.cjs"}
	scriptPortKeywords = []string{"--port ", "PORT=", "port="}
)

// firstPort `_first_port`：按给定顺序试正则，第一个命中的捕获组 → int。
func firstPort(text string, patterns ...*regexp.Regexp) *int {
	for _, pattern := range patterns {
		if match := pattern.FindStringSubmatch(text); match != nil {
			if number, err := strconv.Atoi(match[1]); err == nil {
				return &number
			}
		}
	}
	return nil
}

// readTextOr `_read_text`：读失败 → 空串（参考实现吞 OSError）。
func (d Deps) readTextOr(path string) string {
	text, err := d.DetectFS.ReadText(path)
	if err != nil {
		return ""
	}
	return text
}

// NodeDevPort Node 端口推断，证据由强到弱：scripts → `.env` → 入口 `listen()` → 前端框架默认。
//
// 历史行为（v0.11.6 前）：scripts 里认不到就**无脑返回 5173**（Vite 默认值）—— 纯 Node 服务
// （`"start": "node server.js"` 实际监听 3000）会被拿去探 5173，服务明明起来了也判"未验证通过"。
// 现在只有**确属前端开发服务器**才回落默认端口，否则返回 nil（无端口目标 → 验证改以后台进程
// 为准，不再误判）。
func (d Deps) NodeDevPort(root string) *int {
	pkg := d.loadPackageJSON(root)
	// ① package.json scripts 里显式写的端口（最强证据：用户自己写的启动命令）
	for _, field := range objectFields(getField(pkg, "scripts")) {
		text := pyStr(field.Value)
		for _, keyword := range scriptPortKeywords {
			if !strings.Contains(text, keyword) {
				continue
			}
			_, tail, _ := strings.Cut(text, keyword)
			tail = strings.TrimLeft(tail, "$ {}\"'")
			if match := scriptPortNumberRE.FindStringSubmatch(tail); match != nil {
				if number, err := strconv.Atoi(match[1]); err == nil {
					return &number
				}
			}
		}
	}
	// ② .env（含 .env.example）：PORT=3000
	for _, name := range NodeEnvFiles {
		envFile := joinPath(root, name)
		if d.DetectFS.IsFile(envFile) {
			if port := firstPort(d.readTextOr(envFile), envPortRE); port != nil {
				return port
			}
		}
	}
	// ③ 入口文件：app.listen(3000) / app.listen(process.env.PORT || 3000)
	for _, name := range NodeEntryFiles {
		entry := joinPath(root, name)
		if d.DetectFS.IsFile(entry) {
			if port := firstPort(d.readTextOr(entry), nodeListenRE, nodeEnvFallbackRE); port != nil {
				return port
			}
		}
	}
	// ④ 前端开发服务器默认端口（vite 5173 / next·CRA 3000 / angular 4200 …）
	return d.nodeFrontendDefault(root, pkg)
}

// loadPackageJSON 读 `package.json`（读不到 / 不是 JSON / 不是 dict → 空对象）。
func (d Deps) loadPackageJSON(root string) *pyjson.Object {
	empty := pyjson.NewObject()
	pkgFile := joinPath(root, "package.json")
	if !d.DetectFS.IsFile(pkgFile) {
		return empty
	}
	text := d.readTextOr(pkgFile)
	decoded, err := pyjson.Decode([]byte(text))
	if err != nil {
		return empty
	}
	if object, ok := decoded.(*pyjson.Object); ok && object != nil {
		return object
	}
	if mapping, ok := dictOf(decoded); ok {
		out := pyjson.NewObject()
		for _, key := range sortedKeys(mapping) {
			out.Set(key, mapping[key])
		}
		return out
	}
	return empty
}

// nodeFrontendDefault 前端框架默认端口（vite 5173 / next·CRA 3000 / angular 4200 / vue-cli·webpack 8080）。
func (d Deps) nodeFrontendDefault(root string, pkg *pyjson.Object) *int {
	for _, name := range viteConfigNames {
		cfg := joinPath(root, name)
		if d.DetectFS.IsFile(cfg) {
			if port := firstPort(d.readTextOr(cfg), frontendPortRE); port != nil {
				return port
			}
			fallback := 5173
			return &fallback
		}
	}
	deps := map[string]bool{}
	for _, section := range []string{"dependencies", "devDependencies"} {
		for _, field := range objectFields(getField(pkg, section)) {
			deps[field.Key] = true
		}
	}
	parts := []string{}
	for _, field := range objectFields(getField(pkg, "scripts")) {
		parts = append(parts, pyStr(field.Value))
	}
	scriptsText := strings.Join(parts, " ")
	for _, entry := range NodeFrontendDefaults {
		if deps[entry.Key] || strings.Contains(scriptsText, entry.Key) {
			port := entry.Port
			return &port
		}
	}
	for _, entry := range NodeFrontendConfigs {
		if d.DetectFS.IsFile(joinPath(root, entry.Key)) {
			port := entry.Port
			return &port
		}
	}
	return nil
}

// getField `dict.get(key)`（保序对象与普通 map 都认；拿不到 → nil）。
func getField(value any, key string) any {
	if object, ok := value.(*pyjson.Object); ok && object != nil {
		item, _ := object.Get(key)
		return item
	}
	if mapping, ok := dictOf(value); ok {
		return mapping[key]
	}
	return nil
}

// objectFields 保序对象的字段（非 dict → 空；普通 map 走**排序**键 —— 它本就无序）。
func objectFields(value any) []pyjson.Field {
	if object, ok := value.(*pyjson.Object); ok && object != nil {
		return object.Fields()
	}
	if mapping, ok := dictOf(value); ok {
		out := make([]pyjson.Field, 0, len(mapping))
		for _, key := range sortedKeys(mapping) {
			out = append(out, pyjson.F(key, mapping[key]))
		}
		return out
	}
	return nil
}

// sortedKeys 普通 map 的排序键（保序对象那条路不走这里）。
func sortedKeys(mapping map[string]any) []string {
	keys := make([]string, 0, len(mapping))
	for key := range mapping {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// ── compose 端口写法 ────────────────────────────────────────────────────────

// ParseComposePort 解析 compose 端口写法 → 宿主端口：
// `"8080:80"` → 8080（宿主:容器）；`"127.0.0.1:3000:3000"` → 3000；`"5432"` → 5432；无效 → nil。
func ParseComposePort(spec any) *int {
	if number, ok := intLiteral(spec); ok {
		return &number
	}
	text := strings.TrimSpace(pyStr(spec))
	text = strings.Trim(text, "\"'")
	if text == "" || !asciiDigits(lastRune(text)) {
		// 排除 "80:80/udp" 这类带协议后缀的写法
		return nil
	}
	parts := strings.Split(text, ":")
	head := parts[0]
	if len(parts) >= 2 {
		head = parts[len(parts)-2] // 宿主端口在倒数第二段
	}
	number, err := strconv.Atoi(head)
	if err != nil {
		return nil
	}
	return &number
}

// lastRune 最后一个字符（`text[-1]`；空串由调用方挡掉）。
func lastRune(text string) string {
	runes := []rune(text)
	if len(runes) == 0 {
		return ""
	}
	return string(runes[len(runes)-1])
}

// intLiteral 复刻 `isinstance(spec, int)`：JSON 整数字面量算（`8080.0` **不算** —— 参考实现
// 会把它当字符串 `"8080.0"` 处理，最后 `int()` 抛 ValueError → nil）。
func intLiteral(spec any) (int, bool) {
	switch item := spec.(type) {
	case int:
		return item, true
	case int64:
		return int(item), true
	case json.Number:
		text := item.String()
		if strings.ContainsAny(text, ".eE") {
			return 0, false
		}
		if number, err := strconv.Atoi(text); err == nil {
			return number, true
		}
	}
	return 0, false
}
