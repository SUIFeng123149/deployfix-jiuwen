package agent

// 「待交付的外部服务」台账 —— **交付面的第二等交付单元**（v0.56.103，P0-①）。
//
// # 为什么要有这一档（两次真实事故）
//
// 会话 `se10b382021` 与 `s9a53d4386f` 是同一个形状：用户给一个仓库地址、要求"前后端全量部署"，
// 引擎把前端起了起来、`http_probe` 回 200，就（或试图）宣判成功 —— 而**后端与 MySQL / Redis
// 一个都没配**。现场（`D:\LabSystem` ← `RuoYi-Vue3`）里三条证据一直在盘上，却一条都没进过任何
// 交付单元的台账：
//
//	README.md:15      配套后端代码仓库地址[RuoYi-Vue](https://gitee.com/y_project/RuoYi-Vue) …
//	vite.config.js    const baseUrl = 'http://localhost:8080' // 后端接口
//	README.md:16/18   缓存监控：对系统的缓存信息查询… / 连接池监视：…数据库连接池状态…
//
// 根因不是"探测不到"，而是**产品里没有「外部服务」这个概念**：交付范围唯一证据源是
// `intake.SiblingRepos`（三条证据全指向"另一个仓库"），中间件与"被切走的后端"两头无归属。
// 本文件就是那本台账的**合成器**：把三路证据折成一组可回溯的条目。
//
// # 三路证据（**全部只读、全部可回溯到盘上某个文件**）
//
//  1. **依赖探测**（`DetectedService`）—— `internal/deps` 的 `DetectDependencies` 出参。
//     最强的一路：它直接读后端的 `application*.yml` / `pom.xml` / `requirements.txt` /
//     `package.json`，说得出库名、端口、用户。
//  2. **后端指针**（`BackendHint`）—— 前端配置里写死的后端地址（`vite.config.*` 的
//     `proxy[*].target`、「后端接口」注释、`.env*` 的 `*_BASE_API`）。后端**不在手里**时，
//     这是"还有一个交付单元没拿到"的**唯一**可观测事实。
//  3. **能力页证据**（`CapabilityHint`）—— 前端自己带着"缓存监控""连接池监视"这类页面，
//     页面背后的接口是**后端**提供的 ⇒ 后端一定需要缓存 / SQL 数据库。这一路最弱，
//     所以每条都**带 `note` 说清它凭什么、以及什么时候会被更精确的证据覆盖**。
//
// # 两条纪律
//
//   - **认不出就不猜**（与 `intake.SiblingRepos` 同一口径）：没有任何一路证据 ⇒ `RequiredServices`
//     回**空切片**，一个条目都不许硬编。零证据的静态站（纯 HTML/CDN 项目）必须一条都不出。
//   - **每条都要能回溯**：`Source` 是 `文件` 或 `文件:行号`，`Evidence` 是那一行原文（截断）。
//     一条说不出"我是从哪儿看出来的"的条目，就是假警报。

import (
	"strings"

	"deployfix/src/internal/pyjson"
)

// requiredEvidenceRunes 单条证据原文的截断长度（条目要进系统提示，不能把一整行 README 塞进去）。
const requiredEvidenceRunes = 120

// DetectedService 是「依赖探测」那一路的只读投影。
//
// **故意不是 `deps.Dependency`**：`agent` 包不 import `internal/deps`（依赖方向：web → agent；
// 由 web 侧负责把 `deps.Dependency` 折成这里的形状），这样本包的测试可以纯内存构造，
// 不需要一支真的 docker。
type DetectedService struct {
	// Kind 依赖类型（`mysql` / `redis` / …，取值域 = `internal/services` 的 `DepKeys`）。
	Kind string
	// Port 服务端口（0 = 未知，照实写 0，**不补默认值** —— 补默认值就是猜）。
	Port int
	// Database 库名（仅精确项会给；没有就空）。
	Database string
	// Source 证据来自哪个文件（`package.json` / `application.yml` / `pom.xml` …）。
	Source string
}

// BackendHint 是「前端配置里写死的后端地址」这一路证据。
//
// 真实形状（`D:\LabSystem\vite.config.js`）：
//
//	const baseUrl = 'http://localhost:8080' // 后端接口
//	proxy: { '/dev-api': { target: baseUrl, … } }
type BackendHint struct {
	// Host 后端主机（`localhost` / `127.0.0.1` / …）。
	Host string
	// Port 后端端口（0 = 没读到端口 ⇒ 不成条目）。
	Port int
	// Source 哪个文件写的（`vite.config.js` / `.env.development` …）。
	Source string
	// Evidence 那一行原文（截断）。
	Evidence string
}

// CapabilityHint 是「前端的能力页」这一路证据（后端提供的能力 ⇒ 后端需要什么中间件）。
type CapabilityHint struct {
	// Kind 中间件类型（`redis` / `mysql` / …）。
	Kind string
	// Port 该类型的默认端口（0 = 未知；由调用方从 `internal/services` 取值，本包不猜）。
	Port int
	// Source 证据来自哪个文件（`README.md:16` / `src/api/monitor/cache.js` …）。
	Source string
	// Evidence 那一行原文（截断）。
	Evidence string
	// Note 这一条凭什么、以及什么时候会被更精确的证据覆盖（**不许空**）。
	Note string
}

// RequiredServices 把三路证据合成一本台账。
//
// 语义（每一条都是判据，见 `required_services_test.go`）：
//
//   - **保序**：依赖探测项在前（那是精确项），后端指针次之，能力页最后；
//   - **按 `kind` 去重**（同上限：一个 kind 一条）—— 依赖探测探到了 mysql 就不再出能力页那条，
//     因为后者更弱、且已经被更精确的证据覆盖了；
//   - **空 ⇒ 空切片**（不是 nil）：`contextObject` 里那一格是空数组 ⇒ 老会话与金标逐字节不变；
//   - 每条的形状：`{kind, port?, database?, source, evidence, note?}`（**键序即契约**）。
func RequiredServices(detected []DetectedService, backend *BackendHint, capabilities []CapabilityHint) []any {
	out := make([]any, 0, len(detected)+len(capabilities)+1)
	seen := map[string]bool{}
	add := func(item *pyjson.Object, kind string) {
		if kind == "" || seen[kind] {
			return
		}
		seen[kind] = true
		out = append(out, item)
	}
	for _, item := range detected {
		kind := strings.TrimSpace(item.Kind)
		if kind == "" {
			continue
		}
		fields := []pyjson.Field{pyjson.F("kind", kind)}
		if item.Port > 0 {
			fields = append(fields, pyjson.F("port", item.Port))
		}
		if database := strings.TrimSpace(item.Database); database != "" {
			fields = append(fields, pyjson.F("database", database))
		}
		fields = append(fields,
			pyjson.F("source", strings.TrimSpace(item.Source)),
			pyjson.F("evidence", clipRequiredEvidence("读项目清单/配置探测到 "+kind+"（"+item.Source+"）")),
			pyjson.F("note", "这是**最精确**的一路证据：项目自己的清单或配置里直接写了它。"))
		add(pyjson.NewObjectFrom(fields...), kind)
	}
	if backend != nil && backend.Port > 0 {
		host := strings.TrimSpace(backend.Host)
		if host == "" {
			host = "localhost"
		}
		evidence := strings.TrimSpace(backend.Evidence)
		if evidence == "" {
			evidence = "本项目假定后端在 " + host + ":" + itoa(backend.Port)
		}
		add(pyjson.NewObjectFrom(
			pyjson.F("kind", "backend"),
			pyjson.F("port", backend.Port),
			pyjson.F("source", strings.TrimSpace(backend.Source)),
			pyjson.F("evidence", clipRequiredEvidence(evidence)),
			pyjson.F("note", "**后端的源码不在本仓库里**：它要部署就得先拿到源码"+
				"（地址见「交付范围」段），拿到之后它需要哪些中间件由它自己的配置说了算。"),
		), "backend")
	}
	for _, item := range capabilities {
		kind := strings.TrimSpace(item.Kind)
		if kind == "" {
			continue
		}
		fields := []pyjson.Field{pyjson.F("kind", kind)}
		if item.Port > 0 {
			fields = append(fields, pyjson.F("port", item.Port))
		}
		fields = append(fields,
			pyjson.F("source", strings.TrimSpace(item.Source)),
			pyjson.F("evidence", clipRequiredEvidence(item.Evidence)),
			pyjson.F("note", item.Note))
		add(pyjson.NewObjectFrom(fields...), kind)
	}
	return out
}

// clipRequiredEvidence 按**码点**截断（不能按字节切 —— 中文证据行会被切碎）。
func clipRequiredEvidence(text string) string {
	text = strings.TrimSpace(text)
	runes := []rune(text)
	if len(runes) <= requiredEvidenceRunes {
		return text
	}
	return string(runes[:requiredEvidenceRunes]) + "…"
}
