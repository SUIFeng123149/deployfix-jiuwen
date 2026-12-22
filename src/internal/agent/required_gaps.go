package agent

import (
	"strings"

	"deployfix/src/internal/pyjson"
)

// ── 终局交付面闸门（v0.56.103 / P2-⑥）──────────────────────────────────────────
//
// # 要解决的问题（用户原话）
//
// 「我告诉它让他前后端全都部署完成，结果 mysql 和 redis 都没给我配置」。
//
// 真机事故 `s9a53d4386f`（2026-10-16，项目 `D:\LabSystem` ← `RuoYi-Vue3` 前端单仓）：
// agent 只起了前端、让 `<img>`/`http_probe` 看到一个 200，就调用 `mark_done` 自称
// "已成功部署并运行"；而它自己那份总结里写着
// 「另需 MySQL:3306 建 ry-vue 库导入 SQL + Redis 后方可用」。
//
// 终局放行条件历史上只看一件事：`verify_probe.OK`。而 `verify_probe` 对 `unknown` 形态
// 走 script 分支、`health_targets` 为空时可以"没有可观测目标"地回 ok ⇒ 一句自认缺口
// 完全拦不住它。**模型自己都招了，产品还是按「服务能打开」宣布成功。**
//
// # 两类交付单元的分工
//
//   - **第一类**（本仓库之外的兄弟仓库）：由 `delivery.go::undeliveredUnits` 对账，
//     口径是"**有没有进过用户眼前**"。
//   - **第二类**（中间件 MySQL/Redis、**不在本仓库里**的后端）：不属于任何仓库，
//     由 `web.CollectRequiredServices` 合成后经 `ctx.RequiredServices` 传进来，本文件对账。
//
// # 判据：只认"运行时证据"或"模型明确声称"，**不认"计划里提过"**
//
// 与 `undeliveredUnits` **有意不同**：那边"已获批计划里提过"就算交代过；这一层要判的是
// "**到位没有**"，所以计划里写过"阶段2 启动 MySQL"**不能**免罪。
//
//	已到位 = ① `verify_probe` 的输出里出现（compose 形态的 `docker compose ps` 会列服务名，
//	            local 形态会列出真起的端口）
//	         ② `ctx.DepsReady` 里出现（`EnsureDeps` 真的等到端口通了）
//	         ③ `ctx.Components` 里出现（后端仓库真的接进来了）
//	         ④ 或模型在**终局总结**里对它说了话，且那句话里**没有**自陈缺口的措辞
//	         ⑤ 或已获批的计划里明确写了"本轮不做它"（用户批准的范围，与 `delivery.go` 同口径）
//
// 命题 ④ 的必要性：compose 形态下 `ctx.DepsReady` **恒为空**（local 编排门，P0-② 有意保留），
// 一个自带 `mysql` 服务的 compose 工程若只看 ①②③ 会被误报成缺口。
// 而 ④ **不是免罪符** —— 事故里那句自认"另需 MySQL…后方可用"正是靠**子句级**的缺口措辞被抓住：
// 同一个 kind 落在带缺口措辞的那一句里 ⇒ 那是自陈，不是声称做完。
//
// **零金标影响**：`ctx.RequiredServices` 在**所有**既有金标用例里都是空的
// ⇒ 本函数恒返回 nil ⇒ 终局路径一个字都不变（与 `undeliveredUnits` 同一条纪律）。

// serviceGapWords 是"**模型自己承认这件事没做完**"的措辞（**按子句判**，不做全文匹配）。
//
// 为什么不能用裸词：`agent` 金标里"未安装"出现 305 次、"未完成" 20 次 —— 但那些用例的
// `RequiredServices` 都是空的，本函数根本不会跑。留这句是为了让下一位读者知道：
// **这张表只在 `RequiredServices` 非空时才有机会生效**，不要拿它去做全文关键词扫描。
var serviceGapWords = []string{
	"另需", "还需", "仍需", "需另行", "需要另行", "需自行", "需要手动", "手动安装",
	"未配置", "没配置", "未启动", "没启动", "未部署", "没部署", "未安装", "没安装",
	"未建", "待建", "待补", "待配置", "待安装", "稍后", "尚未", "未纳入", "不在本次范围",
	"未包含", "未覆盖", "未连接", "连不上", "无法连接", "要自己配",
}

// planExclusionWords 是"**用户批准的范围里明确说了本轮不做它**"的措辞。
//
// 这一条是 `delivery.go` 同一口径的延伸：出现在已获批计划原文里 = 用户看见过并批了。
// 但这里**必须与 kind 同句**才算数（只写"阶段1 启动中间件"不构成对 Redis 的排除）。
var planExclusionWords = []string{
	"未纳入", "不部署", "暂不", "本轮不做", "本次不做", "跳过", "有意不",
}

// kindWords 是一个交付单元的 `kind` 在两处**不同语境**下各自的匹配词。
//
// 为什么要分成两张表（而不是一张）：`运行时证据`（probe 输出 / DepsReady / Components）
// 是**机器文本**（服务名、`kind:port`），只该按技术标识匹配；而模型的**终局总结**是中文
// 人话（「后端已在 8080 起好」「数据库已建库导表」），只按 `backend` / `mysql` 字面匹配会
// 把"明明做了"误判成没交代。反过来，把泛称（「数据库」「缓存」）用在运行时证据上又会
// 让一句无关的组件标签把真缺口抹掉 —— 所以**两张表分开放**，不混用。
type kindWords struct {
	// precise = 技术标识（供运行时证据与计划原文匹配）。
	precise []string
	// human = precise + 中文泛称（供模型的终局总结匹配）。
	human []string
}

// serviceKindWords 里没有的 kind 走 `kind` 字面（`deps.ProbeServices` 那一路的 kind
// 本身就是技术名词：`elasticsearch` / `nacos` / `minio` …）。
var serviceKindWords = map[string]kindWords{
	"mysql":    {precise: []string{"mysql", "MySQL", "mariadb", "MariaDB"}, human: []string{"mysql", "MySQL", "数据库", "建库", "导表"}},
	"postgres": {precise: []string{"postgres", "PostgreSQL", "pgsql", "PGSQL"}, human: []string{"postgres", "PostgreSQL", "数据库", "建库", "导表"}},
	"oracle":   {precise: []string{"oracle", "Oracle", "ORACLE"}, human: []string{"oracle", "Oracle", "数据库"}},
	"mongo":    {precise: []string{"mongo", "MongoDB", "mongodb"}, human: []string{"mongo", "MongoDB", "数据库"}},
	"redis":    {precise: []string{"redis", "Redis", "REDIS"}, human: []string{"redis", "Redis", "缓存服务", "缓存"}},
	"memcached": {precise: []string{"memcached", "Memcached"},
		human: []string{"memcached", "Memcached", "缓存"}},
	"rabbitmq": {precise: []string{"rabbitmq", "RabbitMQ"},
		human: []string{"rabbitmq", "RabbitMQ", "消息队列"}},
	"kafka": {precise: []string{"kafka", "Kafka"}, human: []string{"kafka", "Kafka", "消息队列"}},
	"backend": {precise: []string{"backend", "后端", "服务端"},
		human: []string{"backend", "后端", "服务端", "接口服务", "后端服务"}},
	"frontend": {precise: []string{"frontend", "前端"}, human: []string{"frontend", "前端", "前端页面"}},
}

// preciseNeedles 给运行时证据与计划原文用的匹配词（表里没有 ⇒ kind 字面）。
func preciseNeedles(kind string) []string {
	if words, ok := serviceKindWords[strings.ToLower(kind)]; ok {
		return words.precise
	}
	return []string{kind}
}

// humanNeedles 给模型终局总结用的匹配词（表里没有 ⇒ kind 字面）。
func humanNeedles(kind string) []string {
	if words, ok := serviceKindWords[strings.ToLower(kind)]; ok {
		return words.human
	}
	return []string{kind}
}

// unaddressedServices 返回"本次工程需要、但走到终局时**没有任何证据**说明它被处理过"的服务。
//
// `summary` 是模型这次 `mark_done` 给的终局总结原文（**原始**那份，不带流程提示）；
// `probeOutput` 是刚跑完的 `verify_probe` 输出。
//
// 保序去重；**没有任何 required service ⇒ 返回 nil**（既有金标逐字节不变的前提）。
func (a *Agent) unaddressedServices(summary string, probeOutput string) []string {
	if a.ctx == nil || len(a.ctx.RequiredServices) == 0 {
		return nil
	}
	// ① ② ③ 合成一份"运行时观测"文本 —— 这三路的共同点是**都不是模型说的**。
	runtimeText := strings.Join([]string{
		probeOutput,
		strings.Join(a.ctx.DepsReady, "\n"),
		objectsTextOf(a.ctx.Components),
	}, "\n")
	planText := strings.Join(a.approvedPlan, "\n")

	out := []string{}
	seen := map[string]bool{}
	for _, raw := range a.ctx.RequiredServices {
		item, ok := raw.(*pyjson.Object)
		if !ok {
			continue
		}
		kind := strings.TrimSpace(pyStr(objectValue(item, "kind")))
		if kind == "" || seen[kind] {
			continue
		}
		seen[kind] = true
		if mentionedIn(runtimeText, preciseNeedles(kind)...) {
			continue
		}
		if serviceClaimedHandled(summary, kind) {
			continue
		}
		if serviceExcludedByPlan(planText, kind) {
			continue
		}
		out = append(out, kind)
	}
	// 空 ⇒ **nil**（不是空切片）：调用方用 `len(...) > 0` 判，但 nil 让"台账为空"与
	// "台账里每一条都有着落"在 `==` 比较下也一致，判据写起来不用绕开空切片。
	if len(out) == 0 {
		return nil
	}
	return out
}

// serviceClaimedHandled 判模型**声称**这个 kind 已经处理好了（命题 ④）。
//
// 按**子句**判：同一个 kind 出现在带 `serviceGapWords` 的那句里 ⇒ 那是自陈缺口，不算声称做完。
// 只要有一句提到它、且那一句没有缺口措辞 ⇒ 放行（产品不是测谎仪，做不到也不该去猜模型说谎）。
func serviceClaimedHandled(summary string, kind string) bool {
	needles := humanNeedles(kind)
	for _, clause := range splitClauses(summary) {
		if !mentionedIn(clause, needles...) {
			continue
		}
		if mentionedIn(clause, serviceGapWords...) {
			continue
		}
		return true
	}
	return false
}

// serviceExcludedByPlan 判"已获批的计划里**明确**写了本轮不做这个服务"（命题 ⑤）。
//
// 必须与 kind 同句才算数 —— 只写"阶段1 启动中间件"不构成对 Redis 的排除。
func serviceExcludedByPlan(planText string, kind string) bool {
	if planText == "" {
		return false
	}
	needles := preciseNeedles(kind)
	for _, clause := range splitClauses(planText) {
		if !mentionedIn(clause, needles...) {
			continue
		}
		if mentionedIn(clause, planExclusionWords...) {
			return true
		}
	}
	return false
}

// splitClauses 把一段中文文本切成句（句号/叹号/问号/分号/逗号/换行）。
//
// **切逗号**：`「MySQL 已启动，redis 另需手动配」` 必须被切成两句 —— 否则 mysql 会被
// redis 那句的缺口措辞连坐（假警报）。切了之后 mysql 那句干净、redis 那句带"另需"。
//
// **不切英文句点**：`application.yml`、`MySQL:3306`、`docker-compose.yml` 里都有点，
// 切了会把 kind 与缺口措辞分到两个子句里去 ⇒ 漏判（宁可多切逗号也不能切点）。
func splitClauses(text string) []string {
	if text == "" {
		return nil
	}
	return strings.FieldsFunc(text, func(r rune) bool {
		switch r {
		case '。', '！', '？', '；', ';', '，', ',', '\n', '\r', '!', '?':
			return true
		}
		return false
	})
}

// serviceGapMessage 是**拒绝这次 `mark_done`** 时推给模型的话（第二次带缺口才转人工）。
//
// 为什么先拒一次而不是直接转人工：用户的意图是「**给我配上**」，不是「如实告诉我没配上」。
// 事故里的 agent 还有几十轮预算，它需要的是"这里过不去"这个信号 + 明确的下一步。
// 直接 `escalate` 只是把"没配 MySQL"翻译成"转人工"，用户仍要再开一轮。
func serviceGapMessage(gaps []string) string {
	return "（系统）**先别收工**：本次工程的交付面里还有 " + itoa(len(gaps)) +
		" 项没有任何证据说明它被处理过（" + enumeratedNames(gaps) + "）。" +
		"用户要的是「全都要」，不是「看起来跑起来了」。请二选一：\n" +
		"① **真的把它做掉** —— 起服务、建库、导数据、把应用连上去，" +
		"再用 verify_probe / http_probe 拿到**运行时证据**（compose 形态看 `docker compose ps`，" +
		"local 形态看端口真的通）；\n" +
		"② 如果它**确实不需要**（已由别的服务提供、或用户本轮明确不做），" +
		"在 mark_done 的 summary 里**逐条写明**：它现在由谁提供、你用什么证据确认的。\n" +
		"⚠ 只写「另需 X」「X 还没配」这类话 = 承认没做完 —— " +
		"闸门会在下一次 mark_done 时把整次会话判为未完成并转人工。"
}

// serviceGapConfessionRunes 是转人工时**保留模型自己那段收工说明**的码点上限。
//
// 为什么要带上它：事故 s9a53d4386f 里最有价值的一手证据正是模型自己的那句
// 「另需 MySQL:3306 建 ry-vue 库导入 SQL + Redis 后方可用」—— 用户看到它，
// 才知道上一次到底卡在哪、下一次 resume 该补什么。
//
// 为什么只留 240：`report.Summary` 会被 web 侧切成 `last_message`（400 码点，
// `internal/web/backfill.go::lastMessageRuneLimit`）。缺口理由**必须顶格**
// （`serviceGapReason` 约 110 码点）+ 小标题 12 码点 + 240 = 362 < 400，
// 于是"是什么缺口"这一刀砍不掉，"模型怎么说的"也能留个开头。
const serviceGapConfessionRunes = 240

// serviceGapReason 是**第二次仍带缺口**时转人工的理由原文（会进 `report.Summary`）。
//
// 篇幅受 `enumeratedNames` 的 60 字预算约束 —— `deployed.json` 的 `last_message` 只有
// 400 个字（`internal/web/backfill.go::lastMessageRuneLimit`），转人工理由必须留在这一刀之内。
func serviceGapReason(gaps []string) string {
	return "交付面未到齐：本次工程需要的外部服务里有 " + itoa(len(gaps)) +
		" 项在收工时仍无证据支持（" + enumeratedNames(gaps) +
		"）——已自动转人工；建议 resume 时说明它们由谁提供，或直接把它们补上。"
}

// markServiceGapRefused 记下"已经因为交付面缺口拒过一次"（与 `fixAttemptWarned` 同族的
// 两级护栏：第一次拒、第二次转人工）。
func (a *Agent) markServiceGapRefused() bool {
	already := a.serviceGapRefused
	a.serviceGapRefused = true
	return already
}
