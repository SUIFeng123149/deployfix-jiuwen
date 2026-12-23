package intake

import (
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"deployfix/src/internal/gateenv"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

// llmPrompt 是 LLM 兜底的提示词（**逐字照抄**参考实现的 `_LLM_PROMPT`，用户看得见的一句要求）。
//
// `{text}` 是唯一的占位（参考实现用 `str.format(text=…)`；Go 侧用一次字面替换 ——
// 提示词里没有别的花括号，而且 `format` 会把任何花括号都当占位符，替换更安全）。
const llmPrompt = `你是部署工程师。请为下面的需求生成一份最小可用的 docker-compose.yml。

要求：
1. 只输出一个 ` + "```yaml" + ` 代码块（外加一句不超过 30 字的说明）；
2. 必须包含 ` + "`services:`" + `，每个服务写明 ` + "`image:`" + `；需要对外访问的服务要写 ` + "`ports:`" + `;
3. 不要写 ` + "`version:`" + ` 字段（已废弃）；镜像用具体 tag，不要用 latest；
4. 不要写注释以外的多余内容。

需求：{text}
`

// PromptTextLimit 是参考实现给提示词的输入截断长度（`text[:600]`，进契约）。
const PromptTextLimit = 600

// LLMOptions 一次 LLM 兜底生成的入参。
type LLMOptions struct {
	// Config 引擎配置（`[scaffold].workspace`）。
	Config map[string]any
	// OutDir 目标目录（`HasOutDir=false` 时用「默认工作区 / slug」）。
	OutDir string
	// HasOutDir 区分"没给"与"给了空串"。
	HasOutDir bool
	// Force 目录非空时覆盖。
	Force bool
}

// yamlFenceRe 复刻 `re.search(r"```ya?ml\s*(.*?)```", raw, re.DOTALL | re.IGNORECASE)`。
//
// RE2 支持非贪婪 `.*?`，`(?is)` 就是 DOTALL + IGNORECASE。
var yamlFenceRe = regexp.MustCompile("(?is)```ya?ml\\s*(.*?)```")

// slugRe 复刻 `re.sub(r"[^a-z0-9]+", "-", …)`。
var slugRe = regexp.MustCompile("[^a-z0-9]+")

// GenerateWithLLM 复刻 `generate_with_llm`：LLM 兜底生成 compose；
// 解析/校验失败返回 **nil**（调用方回退到"手动给路径"）。
//
// # 两道"响亮登记"的未迁移（绝不把"没实现"伪装成参考实现里那条"生成失败"分支）
//
// 生产装配的 `Gateway` / `YAML` 都返回点名模块的 error；它们**只可能在闸门开着时**被调到。
//
// # 一条安全闸门（用户明令，违反 = 这一轮白干）
//
// `DEPLOYFIX_INTAKE_ALLOW_LLM=1` 才真调用大模型。**默认关着**，关着时进门第一步就返回
// `ErrLLMGateClosed`（点名闸门 + §10.4 第 55 条）：不碰 gateway、不解析 YAML、不写盘，
// 也不返回 `nil`（那在调用方眼里等于"试过了、失败了"）。
func (d Deps) GenerateWithLLM(text string, opts LLMOptions) (*ScaffoldResult, error) {
	if !gateenv.On(d.GateEnv, EnvAllowLLM) {
		return nil, ErrLLMGateClosed
	}
	prompt := strings.Replace(llmPrompt, "{text}", pytext.TruncateRunes(text, PromptTextLimit), 1)
	content, err := d.Gateway.Chat([]ChatMessage{{Role: "user", Content: prompt}}, 0)
	if err != nil {
		return nil, nil // 参考实现：`except Exception: return None`（兜底失败不阻断入口）
	}
	yamlText, ok := ExtractYAML(content)
	if !ok {
		return nil, nil
	}
	data, err := d.YAML(yamlText)
	if err != nil {
		return nil, nil
	}
	root, ok := dictOf(data)
	if !ok {
		return nil, nil
	}
	if _, ok := dictOf(root["services"]); !ok {
		return nil, nil
	}

	images, port := FactsFromCompose(data)
	slug := llmSlug(text)
	target := ""
	if opts.HasOutDir {
		target = filepath.Clean(d.ExpandUser(opts.OutDir))
	} else {
		target = filepath.Join(d.DefaultWorkspace(opts.Config), slug)
	}
	if d.FS.Exists(target) {
		// 短路顺序照抄参考实现（`… and any(root.iterdir()) and not force`）：force 为真时
		// `iterdir()` 照样被调用。
		children, err := d.FS.ListDir(target)
		if err == nil && len(children) > 0 && !opts.Force {
			return nil, &directoryNotEmptyError{root: target}
		}
	}
	compose := yamlText
	if !strings.HasSuffix(compose, "\n") {
		compose += "\n"
	}
	rendered := NewRendered([]pyjson.Field{
		pyjson.F("docker-compose.yml", compose),
		pyjson.F("README.md", "# "+slug+"\n\n由 DeployFix（LLM 兜底）生成，请先核对 compose 再部署。\n"),
	}, images, port, healthURLFor(port), 0, 0.0,
		[]string{"LLM 生成的工程需人工核对（镜像 tag / 端口 / 卷）"})

	if err := d.FS.MkdirAll(target); err != nil {
		return nil, err
	}
	written := []string{}
	for _, field := range rendered.Files.Fields() {
		path := filepath.Join(target, field.Key)
		if err := d.FS.MkdirAll(filepath.Dir(path)); err != nil {
			return nil, err
		}
		if err := d.FS.WriteText(path, pyOrStr(field.Value, "")); err != nil {
			return nil, err
		}
		written = append(written, field.Key)
	}
	metaText, err := pyjson.Indent(rendered.Meta(slug), "  ")
	if err != nil {
		return nil, err
	}
	if err := d.FS.WriteText(filepath.Join(target, META_NAME), metaText+"\n"); err != nil {
		return nil, err
	}
	written = append(written, META_NAME)
	return &ScaffoldResult{Root: target, Project: rendered, Files: written}, nil
}

// ExtractYAML 复刻 `_extract_yaml`：先找 ```yaml 围栏，再退化到"整段里有 services:"。
func ExtractYAML(raw string) (string, bool) {
	if match := yamlFenceRe.FindStringSubmatch(raw); match != nil {
		return strings.TrimSpace(match[1]), true
	}
	if strings.Contains(raw, "services:") {
		return strings.TrimSpace(raw), true
	}
	return "", false
}

// FactsFromCompose 复刻 `_facts_from_compose`：从 compose 里抠出镜像表与宿主端口。
//
// 遍历顺序 = `services` 的声明顺序（**保序对象**给声明序；普通 map 只能给排序后的键，
// 而"第一个数字端口"这件事就看顺序 —— 金标用例已经点名）。
func FactsFromCompose(data any) ([]string, *int) {
	root, _ := dictOf(data)
	services, _ := dictOf(root["services"])
	images := []string{}
	var port *int
	for _, name := range dictKeys(root["services"]) {
		service, ok := dictOf(services[name])
		if !ok {
			continue
		}
		if image := pyOrStr(service["image"], ""); image != "" {
			images = append(images, image)
		}
		for _, entry := range listOf(service["ports"]) {
			var host any
			if published, isDict := dictOf(entry); isDict {
				if value, has := published["published"]; has {
					host = value
				}
			} else {
				parts := strings.Split(pyStr(entry), ":")
				if len(parts) >= 2 {
					host = parts[len(parts)-2]
				}
			}
			if host == nil || port != nil {
				continue
			}
			text := pyStr(host)
			if !asciiDigits(text) {
				continue
			}
			number, err := strconv.Atoi(text)
			if err != nil {
				continue
			}
			port = &number
		}
	}
	return images, port
}

// healthURLFor 复刻 `f"http://localhost:{port}/" if port else ""`。
func healthURLFor(port *int) string {
	if port == nil {
		return ""
	}
	return "http://localhost:" + strconv.Itoa(*port) + "/"
}

// llmSlug 复刻 `re.sub(r"[^a-z0-9]+", "-", (text or "app").lower()).strip("-")[:24] or "app"`。
func llmSlug(text string) string {
	base := text
	if base == "" {
		base = "app"
	}
	slug := strings.Trim(slugRe.ReplaceAllString(strings.ToLower(base), "-"), "-")
	slug = pytext.TruncateRunes(slug, 24)
	if slug == "" {
		return "app"
	}
	return slug
}
