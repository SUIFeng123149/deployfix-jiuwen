package llm

import (
	"embed"
	"sort"
	"strings"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

// 提示词是**产品行为**（`llm/prompts.py` 里那些字符串逐字一致）—— 它们以**数据文件**的形式
// 进 Go 包（`prompts/*.txt`，`regen.py` 逐字节拷 + sha256 冻进金标 `constants`），
// 与 `internal/intake/templates/` 同一个先例。为什么不写成 Go 常量：这两段里**有反引号**
// （`command -v <名称>` / `which`），Go 的原始字符串字面量放不下；用解释字符串转义 150 行
// 中文正文，改一个字符都看不出来。
//
//go:embed prompts/system_v1.txt prompts/system_up.txt
var promptFS embed.FS

// promptFiles 是嵌入的提示词文件名（金标 `constants.resources_sha256` 按它逐个对账）。
var promptFiles = []string{"system_v1.txt", "system_up.txt"}

// SystemPromptV1 是排障模式的系统提示词（`SYSTEM_PROMPT_V1`）。
func SystemPromptV1() string { return readPrompt("system_v1.txt") }

// SystemPromptUp 是部署托底（bring-up）模式的系统提示词（`SYSTEM_PROMPT_UP`）。
func SystemPromptUp() string { return readPrompt("system_up.txt") }

// PromptFiles 返回嵌入的提示词文件名（**顺序**就是 regen 侧的拷贝顺序）。
func PromptFiles() []string { return append([]string(nil), promptFiles...) }

// ReadPrompt 读一份嵌入提示词的原文（名字不带目录；不存在 → 空串）。
func ReadPrompt(name string) string { return readPrompt(name) }

func readPrompt(name string) string {
	data, err := promptFS.ReadFile("prompts/" + name)
	if err != nil {
		panic("llm: 嵌入的提示词读不出来（go:embed 坏了）：" + name)
	}
	return string(data)
}

// SiblingScopeMarker 是"计划首项 = 本次交付范围"的**固定前缀**（v0.56.76）。
//
// # 为什么是一个字面量常量、而不是两处各写一遍
//
// 它是一条**两侧同源**的契约：Go 侧把它写进提示词（要求模型 `submit_plan` 的**首项**以此开头），
// 界面侧（`internal/webstatic/static/index.html`）用它把那一项渲染成高亮的范围框。
// 两边各抄一遍就会漂 —— 守卫 `TestScopeMarkerIsTheSameOnBothSides`（`prompts_siblings_test.go`）
// 读界面源把它钉成同一份口径，形状照 `TestComponentRolePairIsTheSingleTableBothSidesUse`。
//
// 为什么用中文全角括号：它在计划步骤里一眼可辨、且**不会**和 Markdown / 编号列表撞车。
const SiblingScopeMarker = "【本次交付范围】"

// BuildContextMessage 复刻 `build_context_message`：把项目画像 / 环境指纹 / 最新证据
// 组装成首条用户消息（纯文本，稳定可测）。
//
// # 入参是保序对象（`*pyjson.Object`）
//
// 参考实现遍历的是**字典插入序**，而 `运行时:` / `占用端口:` 这些行是**用户可见的**
// → 普通 map 退化成按键排序（`internal/capabilities` 那批踩过同一条，§10.4 第 49 条）。
// 嵌套的 `env` / `runtimes` 也认 `*pyjson.Object`（`mapOf` 兜底给按键排序）。
func BuildContextMessage(context any) (*pyjson.Object, error) {
	has := func(key string) bool { _, ok := objectGet(context, key); return ok }
	get := func(key string) any { value, _ := objectGet(context, key); return value }
	if !has("project_root") {
		return nil, &Error{Message: "'project_root'"}
	}
	if !has("deploy_method") {
		return nil, &Error{Message: "'deploy_method'"}
	}
	lines := []string{"# 部署现场", ""}
	lines = append(lines, "项目路径: "+pyStr(get("project_root")))
	lines = append(lines, "部署方式: "+pyStr(get("deploy_method")))
	if truthy(get("compose_file")) {
		lines = append(lines, "compose 文件: "+pyStr(get("compose_file")))
	}
	if truthy(get("git_url")) {
		lines = append(lines, "git 地址: "+pyStr(get("git_url")))
	}
	if truthy(get("head_commit")) {
		lines = append(lines, "当前提交: "+pytext.TruncateRunes(pyStr(get("head_commit")), 8))
	}
	if truthy(get("stacks")) {
		lines = append(lines, "技术栈: "+strings.Join(strList(get("stacks")), ", "))
	}
	if truthy(get("health_targets")) {
		lines = append(lines, "健康目标: "+pyReprValue(get("health_targets")))
	}
	// 用户确认的部署目录/端口（v0.41.0）：硬性要求，紧跟项目信息（先于环境指纹）。
	if truthy(get("user_requirements")) {
		lines = append(lines, "", pyStr(get("user_requirements")))
	}
	// 用户设置的部署方式偏好（v0.44.0）：容器 / 本地（auto 时为空，不干扰）。
	if truthy(get("deploy_mode")) {
		lines = append(lines, "", pyStr(get("deploy_mode")))
	}
	// 前后端分离（v0.56.60，用户第 2 条）：本会话**除主项目外**还接入了别的仓库。
	//
	// **只在真的接了组件时才出现**（老会话那一格是空数组 ⇒ 首条消息逐字节不变，`llm` 金标
	// 的那些 `prompt` 用例一个都不动）。为什么要写成"装配要求"而不是只报个清单：
	// 用户的原话是"启动的时候前后端一起启动，且前后端的端口能连通，也就是能正常运行起来"
	// —— 光知道有两个仓库不够，得把"前端指向后端实际端口 + 两个端口都验证"讲死。
	if truthy(get("components")) {
		lines = append(lines, "", "# 前后端分离项目（本会话有多个仓库，都要跑起来）",
			"除主项目外，用户在本会话又接入了下面的组件；它们**各自独立**，都要部署并启动：")
		for _, item := range listOrEmpty(get("components")) {
			role := pyStr(objectValue(item, "role"))
			label, roleText := componentRolePair(role)
			lines = append(lines, "- 角色: "+label+"（"+roleText+"）")
			if truthy(objectValue(item, "location")) {
				lines = append(lines, "  地址: "+pyStr(objectValue(item, "location")))
			}
			if truthy(objectValue(item, "root")) {
				lines = append(lines, "  根目录: "+pyStr(objectValue(item, "root")))
			}
			if truthy(objectValue(item, "port")) {
				lines = append(lines, "  端口: "+pyStr(objectValue(item, "port")))
			}
			if truthy(objectValue(item, "deploy_dir")) {
				lines = append(lines, "  部署目录: "+pyStr(objectValue(item, "deploy_dir")))
			}
		}
		lines = append(lines, "装配要求（用户最在意的是「能正常运行起来」）：",
			"1. 每个组件各自落位：地址是仓库就 clone 到上面写的根目录（目录要先建），"+
				"地址是本地目录就直接用它；然后各自构建、各自启动；",
			"2. **前端 → 后端的连通**：把前端的 API 基址 / 开发代理指到后端**实际**监听的端口"+
				"（vite 的 `server.proxy`、`VUE_APP_BASE_API`、`.env*`、axios baseURL、`vue.config.js` 的 "+
				"`devServer.proxy` 等），别留着模板里的默认值；改配置走审批写；"+
				"后端若校验跨域（CORS），把前端的源加进白名单；",
			"3. 起完**两个端口都要验证**：前端的页面能访问，且**经前端代理**访问后端的一个接口也能通"+
				"（只起了前端、或前端调不通后端，都算没做完）；",
			"4. 终局回报里**按组件**列：角色 / 根目录 / 端口 / 访问地址 / 状态，并在总结里写明"+
				"「前端 <地址> → 后端 <地址> 已连通」这一条到底验没验过。")
	}
	// 交付范围（v0.56.76）：探测到**仓库之外的交付单元**时才出现。
	//
	// 要解决的问题（用户原话）：「我给 deployfix 一个地址，其中包含前端和后端，但是是分离的
	// 仓库，正常来讲应该询问用户需要部署哪些吧，而不是自己闷头干只弄出来一个后端，然后直接把
	// 前端丢了」。真实事故里计划第 6 步写的是「前端管理后台（**按剩余时间决定**）……如构建受阻，
	// 先保证后端 API 可用」—— 用户批准的是**一份范围未定**的计划，最后前端被静默丢掉。
	//
	// 所以这一段不是"再多报一条事实"，而是**三条硬纪律**：范围必须写进计划首项、必须由用户
	// 拍板、不许交给剩余预算。**空数组 ⇒ 不出现**（老会话与金标逐字节不变，与上面 `components`
	// 同一套口径）。
	if truthy(get("sibling_repos")) {
		lines = append(lines, "", "# 交付范围（这个项目还有**本仓库之外**的交付单元）",
			"扫描到下面这些不在当前仓库里的交付单元（每条都带证据）。它们**各自独立**，"+
				"用户很可能希望一起部署：")
		for _, item := range listOrEmpty(get("sibling_repos")) {
			entry := "- "
			if label := pyStr(objectValue(item, "label")); label != "" {
				entry += label
			} else {
				entry += "（未命名）"
			}
			if kind := pyStr(objectValue(item, "kind")); kind != "" {
				entry += "（" + kind + "）"
			}
			if source := pyStr(objectValue(item, "source")); source != "" {
				entry += " 仓库地址: " + source
			}
			if missing := pyStr(objectValue(item, "missing_path")); missing != "" {
				entry += " 编排声明了但**不存在**的构建上下文: " + missing
			}
			if evidence := pyStr(objectValue(item, "evidence")); evidence != "" {
				entry += " 证据: " + evidence
			}
			lines = append(lines, entry)
		}
		lines = append(lines,
			"交付纪律（**必须遵守**，用户最在意的就是「东西被悄悄丢了」）：",
			"1. **计划的第一项必须**以 `"+SiblingScopeMarker+"` **开头**，把本次到底部署哪些逐个列清："+
				"`✅ 本次部署` 或 `⏸ 未纳入（原因）`，每一项后面跟上面给的**证据**（`文件:行`）；",
			"2. **禁止**把范围交给「剩余时间 / 预算」决定 —— 不许出现「按剩余时间决定」"+
				"「如构建受阻就先保证 X」「视情况而定」这类措辞。**范围只能由用户拍板**。",
			"3. **未纳入的「原因」必须如实**（v0.56.77）：界面会在计划审批卡上给用户一组**勾选框**，"+
				"用户勾完的集合会作为一条消息发给你（开头是「用户在批准计划时确认了本次部署范围」）。"+
				"**收到过**那条消息 ⇒ 没勾的写 `⏸ 未纳入（用户未勾选）`；**没收到过**（例如这一刻源码"+
				"还没就位、界面没能把候选列出来）⇒ 写 `⏸ 未纳入（未经用户确认）`。"+
				"**严禁**在根本没人问过用户的情况下写「用户未选择 / 用户未勾选」——那是假话；",
			"4. 这些单元**不在当前仓库里**：要部署就得 clone（地址在上面）或在计划里说明为什么不部署；"+
				"**不要**因为「构建上下文不存在」就当作该单元不存在；",
			"5. 终局报告里必须**如实**列出未纳入的单元与原因。")
	}
	// 待交付的外部服务（v0.56.103，P0-①）：探测到项目**还要外部服务**时才出现。
	//
	// 要解决的问题（用户原话，「只给我配了前端、后端与数据库一个都没配」）：「我告诉它让他前后端
	// 全都部署完成，结果 mysql 和 redis 都没给我配置」。真实事故里 agent 的 `mark_done` 总结
	// **自己就写着**「另需 MySQL:3306 建 ry-vue 库导入 SQL + Redis 后方可用……我未擅自拉取」，
	// 而系统提示里 `mysql` / `redis` / `数据库` / `中间件` 四个词**零命中** —— 没有任何一条纪律
	// 要求它把这些当成交付项。于是「页面能打开」被当成了「部署完成」。
	//
	// **空数组 ⇒ 不出现**（与 `components` / `sibling_repos` 同一套口径：老会话与金标逐字节不变）。
	if truthy(get("required_services")) {
		lines = append(lines, "", "# 待交付的外部服务（它们**也是**本次交付的一部分）",
			"下面这些不是「顺带」的东西 —— 项目跑起来**依赖**它们，每一条都带证据。"+
				"**只起了前端 / 只起了服务、中间件一个都没配，不算部署完成**。")
		for _, item := range listOrEmpty(get("required_services")) {
			entry := "- " + pyStr(objectValue(item, "kind"))
			if port := pyStr(objectValue(item, "port")); port != "" && port != "0" {
				entry += "（端口 " + port + "）"
			}
			if database := pyStr(objectValue(item, "database")); database != "" {
				entry += " 库名: " + database
			}
			if source := pyStr(objectValue(item, "source")); source != "" {
				entry += " 证据: " + source
			}
			if evidence := pyStr(objectValue(item, "evidence")); evidence != "" {
				entry += "（" + evidence + "）"
			}
			if note := pyStr(objectValue(item, "note")); note != "" {
				entry += " 说明: " + note
			}
			lines = append(lines, entry)
		}
		lines = append(lines,
			"纪律（**下面五条是判据，不是建议**）：",
			"1. **逐条交代**：计划里必须为上面每一条写明怎么处理 —— 自己起（镜像 + 端口 + 库名"+
				"与项目配置一致）、或**说明为什么不需要它**（并给出证据）。**不许默认跳过**；",
			"2. **中间件不是「起个容器」就完**：库要建、schema / SQL 要导入（仓库里有 `sql/` 之类的"+
				"初始化脚本就按它执行），应用日志里**不能有连不上 / 认证失败的报错**；",
			"3. **`mark_done` 之前必须逐条交代它们的下场**（已就绪 + 证据：容器名 / 端口 / 探到的响应，"+
				"或 ⏸ 未纳入 + 原因）。总结里出现「另需 MySQL」「需另行部署后端」这类话时，"+
				"**这一条就没做完**，不许判成功；",
			"4. **「页面能打开」不是「应用可用」**：前端外壳 / 静态页回 200 时，后端接口可能全挂。"+
				"要判可用，至少要有**一个返回真实数据的接口**通（经前端代理访问也算），"+
				"并核对响应内容而不是只看状态码；",
			"5. 需要**另一个仓库**的源码（例如后端）时：先把它的地址交给用户确认（范围见上面的"+
				"「交付范围」段），拿到源码后再按它自己的配置补中间件 —— **不要**因为「它不在当前"+
				"仓库里」就当作它不存在。")
	}
	if truthy(get("compose_cmd")) {
		lines = append(lines, "", "# 本机 compose 命令（执行 compose 一律用它）",
			"- "+pyStr(get("compose_cmd")))
	}
	env := get("env")
	if !truthy(env) {
		env = pyjson.NewObject()
	}
	lines = append(lines, "", "# 环境指纹", "- OS: "+pyStr(objectValue(env, "platform")))
	lines = append(lines, "- docker: "+orDefault(objectValue(env, "docker_version"), "未安装"))
	lines = append(lines, "- compose: "+orDefault(objectValue(env, "compose_version"), "未安装"))
	runtimes := objectValue(env, "runtimes")
	if !truthy(runtimes) {
		runtimes = pyjson.NewObject()
	}
	pairs := []string{}
	for _, key := range objectKeys(runtimes) {
		value := objectValue(runtimes, key)
		if !truthy(value) {
			continue
		}
		pairs = append(pairs, key+"="+pyStr(value))
	}
	if len(pairs) > 0 {
		lines = append(lines, "- 运行时: "+strings.Join(pairs, ", "))
	}
	if truthy(objectValue(env, "ports_in_use")) {
		lines = append(lines, "- 占用端口: "+strings.Join(
			strList(objectValue(env, "ports_in_use")), ", "))
	}
	localHint := orEmpty(get("local_hint"))
	if localHint != "" {
		lines = append(lines, "", "# 本地构建启动部署（"+localHint+"）",
			"建议步骤（按需执行，先复现构建/启动失败）:")
		for _, step := range listOrEmpty(get("local_steps")) {
			lines = append(lines, "- "+pyStr(step))
		}
		if truthy(get("local_port")) {
			lines = append(lines, "- 推断服务端口: "+pyStr(get("local_port")))
		}
	}
	depsReady := listOrEmpty(get("deps_ready"))
	if len(depsReady) > 0 {
		lines = append(lines, "", "# 依赖栈（已由 DeployFix 编排就绪）",
			"这些服务的端口/库/凭据与项目配置一致，直接使用即可：")
		for _, item := range depsReady {
			lines = append(lines, "- "+pyStr(item))
		}
	}
	if truthy(get("resume_from")) {
		lines = append(lines, "", "# 续诊上下文（上次会话结论）", "- "+pyStr(get("resume_from")),
			"- 请在已有结论基础上继续：确认上次问题是否复现/已修复，再决定下一步。")
	}
	warnings := listOrEmpty(get("warnings"))
	if len(warnings) > 0 {
		lines = append(lines, "", "# 项目提示（接入时检测）")
		for _, item := range warnings {
			lines = append(lines, "- "+pyStr(item))
		}
	}
	evidence := listOrEmpty(get("evidence"))
	if len(evidence) > 0 {
		lines = append(lines, "", "# 最近观察到的错误证据")
		for _, item := range evidence {
			lines = append(lines, "- "+pyStr(item))
		}
	}
	lines = append(lines, "", "请开始诊断：优先复现/采集错误证据，再定位根因。")
	return pyjson.NewObjectFrom(
		pyjson.F("role", "user"),
		pyjson.F("content", strings.Join(lines, "\n")),
	), nil
}

// componentRolePair 把组件角色折成「中文标签 + 英文口径」（v0.56.60）。
//
// 三个分支，**不猜**：认得的角色给标准说法；空的给"组件 / component"；其余**原样回显**
// （用户可能直接写"网关""管理后台"这类词，翻译它反而会改语义）。
func componentRolePair(role string) (string, string) {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "backend", "back", "server", "api":
		return "后端", "backend"
	case "frontend", "front", "web", "ui":
		return "前端", "frontend"
	}
	text := strings.TrimSpace(role)
	if text == "" {
		return "组件", "component"
	}
	return text, text
}

// ComponentRolePair 是上面那条的导出入口（`internal/web` 拼"追加组件"那条用户消息时用
// **同一张表** —— 两处各写一份迟早漂出"上下文里叫前端、消息里叫 web"这种不一致）。
func ComponentRolePair(role string) (string, string) { return componentRolePair(role) }

// ── 保序取值小工具（`*pyjson.Object` 给声明序；普通 map 退化成按键排序）────────────// objectKeys 取对象的键（保序对象给声明序，普通 map 给按键排序后的键）。
func objectKeys(value any) []string {
	switch item := value.(type) {
	case *pyjson.Object:
		out := make([]string, 0, item.Len())
		for _, field := range item.Fields() {
			out = append(out, field.Key)
		}
		return out
	case map[string]any:
		out := make([]string, 0, len(item))
		for key := range item {
			out = append(out, key)
		}
		sort.Strings(out)
		return out
	}
	return nil
}

// objectGet 取一个键（区分"没写"与"写了 null"）。
func objectGet(value any, key string) (any, bool) {
	switch item := value.(type) {
	case *pyjson.Object:
		return item.Get(key)
	case map[string]any:
		field, ok := item[key]
		return field, ok
	}
	return nil, false
}

// objectValue 取一个键的值（缺失 → nil）。
func objectValue(value any, key string) any {
	field, _ := objectGet(value, key)
	return field
}

// orEmpty 复刻 `x or ""`（**只对字符串给值**，其余走空串）。
func orEmpty(value any) string {
	if !truthy(value) {
		return ""
	}
	return pyStr(value)
}

// orDefault 复刻 `x or "未安装"`。
func orDefault(value any, fallback string) string {
	if !truthy(value) {
		return fallback
	}
	return pyStr(value)
}

// strList 复刻 `', '.join(map(str, items))`（元素逐个 `str()`）。
func strList(value any) []string {
	items, ok := listOf(value)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, pyStr(item))
	}
	return out
}

// pyReprValue 复刻 Python 的 `repr()`（`f"健康目标: {context['health_targets']}"` 用它）。
//
// 只有容器与标量两族；真配置里 `health_targets` 是字符串列表（真机上也会是）。
func pyReprValue(value any) string {
	switch item := value.(type) {
	case nil:
		return "None"
	case string:
		return pytext.Repr(item)
	case bool:
		if item {
			return "True"
		}
		return "False"
	case []any:
		parts := make([]string, 0, len(item))
		for _, entry := range item {
			parts = append(parts, pyReprValue(entry))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case []string:
		parts := make([]string, 0, len(item))
		for _, entry := range item {
			parts = append(parts, pytext.Repr(entry))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case *pyjson.Object:
		parts := make([]string, 0, item.Len())
		for _, field := range item.Fields() {
			parts = append(parts, pytext.Repr(field.Key)+": "+pyReprValue(field.Value))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	case map[string]any:
		keys := make([]string, 0, len(item))
		for key := range item {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, key := range keys {
			parts = append(parts, pytext.Repr(key)+": "+pyReprValue(item[key]))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	}
	return pyStr(value)
}
