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
			break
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

func propertyValue(line string) string {
	_, rest, _ := strings.Cut(line, ":")
	value := strings.TrimSpace(rest)
	value, _, _ = strings.Cut(value, "#")
	return strings.TrimSpace(value)
}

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

var pumaPortRE = regexp.MustCompile("(?m)^\\s*port\\s+['\"]?(\\d{2,5})\\b")

var pumaEnvFetchPortRE = regexp.MustCompile(`ENV\.fetch\(\s*['"]PORT['"]\s*\)\s*\{\s*(\d{2,5})\s*\}`)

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

var NodeEnvFiles = []string{".env", ".env.local", ".env.development", ".env.production",
	".env.example", ".env.sample", ".env.template"}

var NodeEntryFiles = []string{"server.js", "app.js", "index.js", "main.js", "bin/www",
	"src/server.js", "src/app.js", "src/index.js", "src/main.js"}

type FrontendDefault struct {
	Key  string
	Port int
}

// NodeFrontendDefaults 前端开发服务器默认端口（仅在确认是前端框架时才用它兜底）。
var NodeFrontendDefaults = []FrontendDefault{
	{"vite", 5173}, {"next", 3000}, {"nuxt", 3000}, {"react-scripts", 3000},
	{"@angular/core", 4200}, {"@vue/cli-service", 8080}, {"webpack-dev-server", 8080},
}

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

func (d Deps) readTextOr(path string) string {
	text, err := d.DetectFS.ReadText(path)
	if err != nil {
		return ""
	}
	return text
}

func (d Deps) NodeDevPort(root string) *int {
	pkg := d.loadPackageJSON(root)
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
	for _, name := range NodeEnvFiles {
		envFile := joinPath(root, name)
		if d.DetectFS.IsFile(envFile) {
			if port := firstPort(d.readTextOr(envFile), envPortRE); port != nil {
				return port
			}
		}
	}
	for _, name := range NodeEntryFiles {
		entry := joinPath(root, name)
		if d.DetectFS.IsFile(entry) {
			if port := firstPort(d.readTextOr(entry), nodeListenRE, nodeEnvFallbackRE); port != nil {
				return port
			}
		}
	}
	return d.nodeFrontendDefault(root, pkg)
}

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
		head = parts[len(parts)-2]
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
