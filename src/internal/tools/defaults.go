package tools

import "deployfix/src/internal/pyjson"

func buildRegistry(includeKB bool) *ToolRegistry {
	registry := NewToolRegistry()
	registry.MustRegister(ToolSpec{
		Name: "read_file", Description: "读取项目内文件内容（相对项目根路径）。offset 从第 N 行起读，" +
			"max_lines 限制行数——大文件可分段读取（minified/生成文件/长日志）。",
		Parameters: toolParams(
			pyjson.NewObjectFrom(
				pyjson.F("path", prop("string", "相对项目根的路径")),
				pyjson.F("offset", propDefault("integer", "起始行号（1 起），默认 1", 1)),
				pyjson.F("max_lines", propDefault("integer", "最多显示行数，默认 200", 200)),
			),
			[]any{"path"},
		),
		Handler: ReadFile,
	})
	registry.MustRegister(ToolSpec{
		Name: "list_dir", Description: "列出一层目录内容（不递归）：确认文件/目录到底在不在、结构是什么样。" +
			"目录名以 / 结尾；目录为空也会如实显示（挂载点是不是空的，一眼就能看出来）。" +
			"要递归找内容请用 search，要读文件请用 read_file。",
		Parameters: toolParams(
			pyjson.NewObjectFrom(
				pyjson.F("path", prop("string", "相对项目根的目录路径，默认项目根；也接受本会话目录下的路径")),
				pyjson.F("max_entries", propDefault("integer", "最多显示多少项，默认 200", 200)),
			),
			nil,
		),
		Handler: ListDir,
	})
	registry.MustRegister(ToolSpec{
		Name: "search", Description: "在项目文件里搜索文本（如错误关键字、配置片段）",
		Parameters: toolParams(
			pyjson.NewObjectFrom(
				pyjson.F("pattern", prop("string", "要搜索的文本片段（**纯子串匹配，不是正则**，区分大小写）")),
				pyjson.F("include", propDefault("string", "glob，默认 *", "*")),
				pyjson.F("max_results", propDefault("integer", "最多返回多少条命中，默认 50", 50)),
			),
			[]any{"pattern"},
		),
		Handler: Search,
	})
	registry.MustRegister(ToolSpec{
		Name: "env_info",
		Description: "获取环境指纹（OS/docker/运行时/端口）。默认返回接入时已采集的那份快照；" +
			"refresh=true 时再对当前观测端口做一次**即时探测**——部署失败后想确认" +
			"端口现在还在不在监听就用它，别凭印象假设。",
		Parameters: toolParams(
			pyjson.NewObjectFrom(
				pyjson.F("refresh", propDefault("boolean",
					"重新探测当前观测端口，而不是只念接入时的快照（默认 false）", false)),
			),
			nil,
		),
		Handler: EnvironmentInfo,
	})
	registry.MustRegister(ToolSpec{
		Name: "logs_fetch",
		Description: "获取部署/服务日志：source=docker 拉取 docker compose logs；" +
			"source=container 用 `docker logs <container>`（非 compose 的 docker run 形态、" +
			"或只想看某一个容器时用）；source=file 读项目内日志文件；" +
			"source=systemd 用 journalctl -u <unit>（systemd 服务部署）。",
		Parameters: toolParams(
			pyjson.NewObjectFrom(
				pyjson.F("source", pyjson.NewObjectFrom(
					pyjson.F("type", "string"),
					pyjson.F("description", "日志来源：docker=compose 聚合日志 | container=单个容器 | "+
						"file=项目内日志文件 | systemd=journalctl"),
					pyjson.F("enum", []any{"docker", "container", "file", "systemd"}))),
				pyjson.F("service", prop("string", "compose 服务名（source=docker 时），可空")),
				pyjson.F("container", prop("string", "容器名或 ID（source=container 时必填）；不知道就先跑 docker ps")),
				pyjson.F("unit", prop("string", "systemd 单元名（source=systemd 时）")),
				pyjson.F("path", prop("string", "source=file 时的相对路径")),
				pyjson.F("tail", propDefault("integer", "取最近多少行（默认 100）", 100)),
				pyjson.F("grep", prop("string", "关键字过滤")),
			),
			[]any{"source"},
		),
		Handler: LogsFetch,
	})
	registry.MustRegister(ToolSpec{
		Name: "exec_command",
		Description: "执行命令（推荐 argv 数组，不走 shell；command 字符串仅限无 shell 元字符（|&;<>）的简单命令）。" +
			"argv 与 command 至少给一个（同时给时以 argv 为准）。" +
			"风险分级后可能需要用户审批；超时后返回部分输出。" +
			"例：[\"docker\",\"compose\",\"build\"]",
		Parameters: toolParams(
			pyjson.NewObjectFrom(
				pyjson.F("argv", pyjson.NewObjectFrom(
					pyjson.F("type", "array"),
					pyjson.F("description", "命令行数组（推荐，逐个元素原样传给进程，不经 shell）"),
					pyjson.F("items", pyjson.NewObjectFrom(
						pyjson.F("type", "string"),
						pyjson.F("description", "单个参数（含路径/空格时整体作为一个元素，不要加引号）"))))),
				pyjson.F("command", prop("string",
					"简单命令字符串（不含 |&;<>() 等 shell 元字符；复杂命令请用 argv）")),
				pyjson.F("justification", prop("string", "执行目的（一句话），必填")),
				pyjson.F("cwd", prop("string", "工作目录（默认项目根）")),
				pyjson.F("timeout_s", prop("integer",
					"超时秒数（1-7200，默认取配置 command_timeout_s）")),
				pyjson.F("background", prop("boolean",
					"true=后台启动常驻服务（如 java -jar/dev server），立即返回 pid")),
				pyjson.F("port", prop("integer",
					"background=true 时顺带登记该进程监听的端口（可选；用于进程归属与残留清理）")),
			),
			[]any{"justification"},
		),
		Handler: ExecCommand,
	})
	registry.MustRegister(ToolSpec{
		Name: "fs_patch", Description: "修改/创建/删除项目内文件：old 是现有内容片段（须全局唯一，多次出现会被拒绝），" +
			"new 是替换内容；创建新文件时 old 为空字符串；删除文件传 delete=true（此时 old/new 可省略）。" +
			"除删除外，old 与 new 都必须给（new 可为空字符串表示删除该片段）。",
		Parameters: toolParams(
			pyjson.NewObjectFrom(
				pyjson.F("path", prop("string", "相对项目根的路径（越界会被拒绝）")),
				pyjson.F("old", prop("string", "要被替换的现有内容片段，须在文件中唯一出现；"+
					"创建新文件时传空字符串")),
				pyjson.F("new", prop("string", "替换后的内容；传空字符串表示删除 old 片段")),
				pyjson.F("delete", prop("boolean",
					"true=删除文件（需审批+快照；此时 old/new 忽略，可省略）")),
			),
			[]any{"path"},
		),
		Handler: FsPatch,
	})
	registry.MustRegister(ToolSpec{
		Name: "verify_probe",
		Description: "运行健康检查验证当前部署状态（compose: up+ps+端口/HTTP；dockerfile: build+run）。" +
			"compose/dockerfile 需要启动/构建服务，属 T1 写操作——首次经用户确认后本次会话自动通过；" +
			"拒绝则降级为只读状态检查。local/systemd/k8s/helm 为纯只读，无需审批。" +
			"默认只验证接入时采集到的观测目标；服务其实跑在别的端口、或需要探某个 HTTP 路径时，" +
			"用 port / url / service 显式指定（它们会追加为观测目标，**不覆盖**已有目标）。",
		Parameters: toolParams(
			pyjson.NewObjectFrom(
				pyjson.F("port", prop("integer", "要验证的宿主端口（1-65535）")),
				pyjson.F("url", prop("string", "要验证的 HTTP 地址（形如 http://127.0.0.1:8085/message）；"+
					"端口与路径都会被采纳")),
				pyjson.F("path", prop("string", "HTTP 探测路径（如 /health）；配合 port 使用")),
				pyjson.F("service", prop("string", "compose 服务名（只用于把日志/状态对到具体服务）")),
			),
			nil,
		),
		Handler: VerifyProbe,
	})
	// ── 云原生通用原语（对任意 k8s 项目生效，非项目特化） ────────────────────
	registry.MustRegister(ToolSpec{
		Name: "env_plan",
		Description: "只读环境规划：工具链/运行时/集群现状 + 建议命令序列" +
			"（k8s 含集群引导配置）。执行用 exec_command（走审批）。",
		Parameters: toolParams(nil, nil),
		Handler:    EnvPlan,
	})
	registry.MustRegister(ToolSpec{
		Name: "wait_service_ready",
		Description: "阻塞等待服务就绪（一条命令替代逐轮轮询；超时返回状态摘要）。" +
			"k8s 部署传 app/namespace；其他部署形态（compose/local/script/dockerfile）传 port。" +
			"**app 与 port 二者必居其一**：k8s 缺 app、或非 k8s 缺 port 都会直接报错。",
		Parameters: toolParams(
			pyjson.NewObjectFrom(
				pyjson.F("app", prop("string", "k8s 工作负载名（k8s/helm 形态必填）")),
				pyjson.F("namespace", propDefault("string", "k8s 命名空间，默认 default", "default")),
				pyjson.F("port", prop("integer", "服务型部署的监听端口（非 k8s 形态必填）")),
				pyjson.F("timeout_s", propDefault("integer", "最长等待秒数（5-900，默认 180）", 180)),
			),
			nil,
		),
		Handler: WaitServiceReady,
	})
	registry.MustRegister(ToolSpec{
		Name: "service_events",
		Description: "事件语义化诊断（只读）：k8s/helm 形态查询命名空间事件并归类为" +
			"可行动建议（镜像拉取失败/OOM/崩溃循环/调度/挂载等）。",
		Parameters: toolParams(
			pyjson.NewObjectFrom(
				pyjson.F("namespace", propDefault("string", "命名空间，默认 default", "default")),
			),
			nil,
		),
		Handler: ServiceEvents,
	})
	if includeKB {
		registry.MustRegister(ToolSpec{
			Name: "kb_search",
			Description: "知识库检索（自建案例 + 预置开源仓库 issue 语料）与项目自身 GitHub Issues 实时检索；" +
				"报错文本/构建信息可直接作为 query。",
			Parameters: toolParams(
				pyjson.NewObjectFrom(
					pyjson.F("query", prop("string", "检索词：报错原文/异常首行/构建失败信息，可直接整段粘贴")),
				),
				[]any{"query"},
			),
			Handler: KBSearch,
		})
	}
	registry.MustRegister(ToolSpec{
		Name: "known_issue_lookup",
		Description: "已知故障模式查询（本地正则库）：把报错原文（异常首行/stderr/响应体）粘进来，" +
			"返回【判定属于哪一类问题（项目自身/配置/环境/工具）】+ 取证要求 + 最小修复步骤 + 验证方法。" +
			"排障阶段拿到异常首行后应先调用它；未命中会给出取证清单（不代表没问题）。",
		Parameters: toolParams(
			pyjson.NewObjectFrom(
				pyjson.F("text", prop("string", "报错原文（最好含异常首行；可整段日志）")),
				pyjson.F("context", prop("string", "补充上下文（部署形态/项目类型，可选）")),
				pyjson.F("limit", propDefault("integer", "最多返回几个模式，默认 3", 3)),
			),
			[]any{"text"},
		),
		Handler: KnownIssueLookup,
	})
	registry.MustRegister(ToolSpec{
		Name: "http_probe",
		Description: "HTTP 探针（只读）：返回状态码 + 响应头 + 响应体头部，用于判定" +
			"「服务在跑但请求报错（5xx）」。expect_status 给期望状态码（默认 2xx/3xx 视为通过）；" +
			"默认不跟随重定向、忽略宿主代理设置。" +
			"需要登录/提交表单才能验证的接口：用 method + headers（如带 Cookie/Authorization）" +
			"+ body（如 JSON 或 form 串）发 POST。",
		Parameters: toolParams(
			pyjson.NewObjectFrom(
				pyjson.F("url", prop("string", "目标地址，如 http://127.0.0.1:8085/message")),
				pyjson.F("method", pyjson.NewObjectFrom(
					pyjson.F("type", "string"),
					pyjson.F("description", "HTTP 方法，默认 GET；可用 GET/POST/PUT/PATCH/DELETE/HEAD。GET 与 HEAD 不能带 body"),
					pyjson.F("enum", []any{"GET", "POST", "PUT", "PATCH", "DELETE", "HEAD"}))),
				pyjson.F("headers", pyjson.NewObjectFrom(
					pyjson.F("type", "object"),
					pyjson.F("description", "自定义请求头（对象形式），如 {\"Content-Type\":\"application/json\",\"Authorization\":\"Bearer xxx\"}。User-Agent 默认已带"))),
				pyjson.F("body", prop("string", "请求体原文（仅 POST/PUT/PATCH 有效）。JSON 请自己序列化成字符串")),
				pyjson.F("expect_status", prop("integer", "期望状态码（默认 2xx/3xx 通过）")),
				pyjson.F("timeout_s", propDefault("number", "超时秒数，默认 10", 10)),
				pyjson.F("body_chars", propDefault("integer", "响应体回传字符数，默认 400", 400)),
				pyjson.F("follow_redirects", propDefault("boolean", "是否跟随重定向，默认 false", false)),
			),
			[]any{"url"},
		),
		Handler: HTTPProbe,
	})
	return registry
}

func prop(kind string, description string) *pyjson.Object {
	fields := []pyjson.Field{pyjson.F("type", kind)}
	if description != "" {
		fields = append(fields, pyjson.F("description", description))
	}
	return pyjson.NewObjectFrom(fields...)
}

func propDefault(kind string, description string, def any) *pyjson.Object {
	// `default` 排在 `type` 之后、`description` 之前（键序 = 契约，见文件头）。
	fields := []pyjson.Field{pyjson.F("type", kind), pyjson.F("default", def)}
	if description != "" {
		fields = append(fields, pyjson.F("description", description))
	}
	return pyjson.NewObjectFrom(fields...)
}

func toolParams(properties *pyjson.Object, required []any) *pyjson.Object {
	if properties == nil || properties.Len() == 0 {
		return pyjson.NewObjectFrom(pyjson.F("type", "object"))
	}
	fields := []pyjson.Field{
		pyjson.F("type", "object"),
		pyjson.F("properties", properties),
	}
	if len(required) > 0 {
		fields = append(fields, pyjson.F("required", required))
	}
	fields = append(fields, pyjson.F("additionalProperties", false))
	return pyjson.NewObjectFrom(fields...)
}

// DefaultRegistry 构建默认工具集（`build_default_registry(include_kb=True)`）。
func DefaultRegistry() *ToolRegistry { return buildRegistry(true) }

// DefaultRegistryWithoutKB 是 `include_kb=False` 那一档（评测等场景禁用 kb_search）。
func DefaultRegistryWithoutKB() *ToolRegistry { return buildRegistry(false) }
