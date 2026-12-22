package web

// v0.56.104（用户第 3 条）：**「交付面」这套判据必须对任何项目都成立，不是只对 RuoYi 有效**。
//
// 用户原话（2026-10-17）：「之前的修复并没有只针对ruoyi这一个项目吧，我要的是通用的」。
//
// 这条判据就是那个问题的正面回答：**换一整套名字**（前端 `acme-crm-ui`、后端
// `acme-core-api`、端口 9090、中间件 PostgreSQL + Redis），一棵与 RuoYi 零共同字串的树，
// 必须探出同样**结构**的台账（后端仓库 + 两个中间件 + 每条带可回溯证据）。
//
// 为什么必须换名字：这一路的判据全是"证据驱动"的（关系词 + 地址同现、`vite` 的
// `target` 表达式、README 里的中间件字样、`src/api/**` 的路径），一旦哪天有人图省事
// 写成"名字里有 ruoyi 就……"，本判据立刻红。
//
// ⚠ 与 `TestCollectRequiredServicesNamesMiddlewareAndBackend` 的分工：那条钉的是
// **事故现场那一棵树**（RuoYi，端口 8080、mysql + redis），这条钉的是**同一套逻辑在
// 另一棵树上的等价形状**（端口 9090、postgres + redis）。两条一起，才既防"对现场无效"
// 又防"只对现场生效"。

import (
	"strings"
	"testing"

	"deployfix/src/internal/pyjson"
)

// acmeLikeTree 是一棵与 RuoYi **零共同命名**的前后端分离项目（真文件、真 io）。
//
// 每一行证据都对应一个判据分支：
//
//	README.md「后端服务代码仓库：[acme-core-api](…)」
//	    ⇒ 关系词（"后端服务"）+ 同一行有地址 ⇒ 后端仓库第二路证据；
//	       末段 `acme-core-api` 不等于本仓库 `acme-crm-ui` ⇒ 不是"自己指向自己"
//	README.md「会话缓存：Redis 7」/「主数据库：PostgreSQL 16」
//	    ⇒ 界面证据那一路（`capabilityDocNeedles`）
//	vite.config.ts「const apiOrigin = 'http://127.0.0.1:9090'」+「target: apiOrigin」
//	    ⇒ 变量赋值 + target 表达式 ⇒ 后端在 127.0.0.1:9090
//	src/api/session/cache.ts
//	    ⇒ 路径证据那一路（与 README 的 redis 去重后仍是同一条）
func acmeLikeTree(t *testing.T) string {
	return requiredServicesTestRoot(t, map[string]string{
		".git/config": "[remote \"origin\"]\n\turl = https://github.com/acme/acme-crm-ui.git\n",
		"package.json": "{\n  \"name\": \"acme-crm-ui\",\n  \"version\": \"2.1.0\",\n" +
			"  \"dependencies\": {\"vue\": \"3.4.0\", \"vite\": \"5.0.0\"}\n}\n",
		"README.md": "# Acme CRM（前端）\n\n## 仓库结构\n\n" +
			"* 后端服务代码仓库：[acme-core-api](https://github.com/acme/acme-core-api)（Go + Gin）\n\n" +
			"## 依赖的基础设施\n\n" +
			"* 会话缓存：Redis 7（单机），键前缀 acme:\n" +
			"* 主数据库：PostgreSQL 16，连接池上限 20\n",
		"vite.config.ts": "import { defineConfig } from 'vite'\n" +
			"const apiOrigin = 'http://127.0.0.1:9090' // 网关\n" +
			"export default defineConfig({\n  server: {\n    proxy: {\n" +
			"      '/api': { target: apiOrigin, changeOrigin: true },\n    },\n  },\n})\n",
		"src/api/session/cache.ts": "export function purgeCache() { return fetch('/api/cache/purge') }\n",
	})
}

// TestRequiredServicesAreProjectAgnostic 换一整套名字，形状必须不变。
func TestRequiredServicesAreProjectAgnostic(t *testing.T) {
	intakeOps, depsOps := requiredServicesOps()
	root := acmeLikeTree(t)
	items := CollectRequiredServices(root, intakeOps, depsOps)
	if len(items) == 0 {
		t.Fatal("这棵树证据齐全，必须探出台账 —— 探出 0 条说明判据是**按项目名**认的，不通用")
	}
	kinds := map[string]map[string]string{}
	for _, item := range items {
		entry, ok := item.(*pyjson.Object)
		if !ok {
			t.Fatalf("台账条目形状不对：%#v", item)
		}
		record := map[string]string{}
		for _, key := range []string{"kind", "port", "source", "evidence", "note"} {
			if value, present := entry.Get(key); present {
				record[key] = pyStrOr(value)
			}
		}
		kinds[record["kind"]] = record
	}
	// ① 后端仓库：端口来自 vite 的 target（9090，**不是** RuoYi 的 8080）
	backend := kinds["backend"]
	if backend == nil {
		t.Fatalf("必须探出 backend（README 的「后端服务代码仓库」+ vite target），实际：%s",
			dumpRequiredList(items))
	}
	if backend["port"] != "9090" {
		t.Errorf("backend 端口必须来自这棵树的 vite target（9090），实际 %q",
			backend["port"])
	}
	// ② 两个中间件：PostgreSQL（这棵树**没有** mysql 字样）与 Redis
	for _, kind := range []string{"postgres", "redis"} {
		record := kinds[kind]
		if record == nil {
			t.Errorf("必须点名 %q（README 的界面证据那一路），实际：%s", kind, dumpRequiredList(items))
			continue
		}
		if record["source"] == "" || record["evidence"] == "" {
			t.Errorf("%q 那条必须带可回溯证据（source + evidence）：%v", kind, record)
			continue
		}
		// `source` 是"文件:行号"，`evidence` 是那一行的原文 —— 两个都要指回这棵树的 README。
		if !strings.Contains(record["source"], "README.md") {
			t.Errorf("%q 的证据来源必须指到 README.md:行号，实际 source=%q", kind, record["source"])
		}
		if !strings.Contains(record["evidence"], "PostgreSQL") &&
			!strings.Contains(record["evidence"], "Redis") {
			t.Errorf("%q 的证据原文必须是命中的那一行，实际 %q", kind, record["evidence"])
		}
	}
	if _, present := kinds["mysql"]; present {
		t.Errorf("这棵树里没有 mysql 的证据，不该凭空冒出一条：%v", kinds["mysql"])
	}
	// ③ 中间件端口来自 `internal/services` 单一事实来源（不是从项目里猜的）
	if port := kinds["postgres"]["port"]; port != "5432" {
		t.Errorf("postgres 端口必须走 `deps.DepKindOf` 的 5432，实际 %q", port)
	}
	if port := kinds["redis"]["port"]; port != "6379" {
		t.Errorf("redis 端口必须走 `deps.DepKindOf` 的 6379，实际 %q", port)
	}
}
