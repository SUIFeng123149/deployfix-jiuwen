package agent

import (
	"strings"

	"deployfix/src/internal/pyjson"
)

var serviceGapWords = []string{
	"另需", "还需", "仍需", "需另行", "需要另行", "需自行", "需要手动", "手动安装",
	"未配置", "没配置", "未启动", "没启动", "未部署", "没部署", "未安装", "没安装",
	"未建", "待建", "待补", "待配置", "待安装", "稍后", "尚未", "未纳入", "不在本次范围",
	"未包含", "未覆盖", "未连接", "连不上", "无法连接", "要自己配",
}

var planExclusionWords = []string{
	"未纳入", "不部署", "暂不", "本轮不做", "本次不做", "跳过", "有意不",
}

type kindWords struct {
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

func preciseNeedles(kind string) []string {
	if words, ok := serviceKindWords[strings.ToLower(kind)]; ok {
		return words.precise
	}
	return []string{kind}
}

func humanNeedles(kind string) []string {
	if words, ok := serviceKindWords[strings.ToLower(kind)]; ok {
		return words.human
	}
	return []string{kind}
}

func (a *Agent) unaddressedServices(summary string, probeOutput string) []string {
	if a.ctx == nil || len(a.ctx.RequiredServices) == 0 {
		return nil
	}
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
	if len(out) == 0 {
		return nil
	}
	return out
}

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

const serviceGapConfessionRunes = 240

func serviceGapReason(gaps []string) string {
	return "交付面未到齐：本次工程需要的外部服务里有 " + itoa(len(gaps)) +
		" 项在收工时仍无证据支持（" + enumeratedNames(gaps) +
		"）——已自动转人工；建议 resume 时说明它们由谁提供，或直接把它们补上。"
}

func (a *Agent) markServiceGapRefused() bool {
	already := a.serviceGapRefused
	a.serviceGapRefused = true
	return already
}
