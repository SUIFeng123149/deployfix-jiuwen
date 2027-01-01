package web

import (
	"strings"
	"testing"

	"deployfix/src/internal/pyjson"
)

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
	backend := kinds["backend"]
	if backend == nil {
		t.Fatalf("必须探出 backend（README 的「后端服务代码仓库」+ vite target），实际：%s",
			dumpRequiredList(items))
	}
	if backend["port"] != "9090" {
		t.Errorf("backend 端口必须来自这棵树的 vite target（9090），实际 %q",
			backend["port"])
	}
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
	if port := kinds["postgres"]["port"]; port != "5432" {
		t.Errorf("postgres 端口必须走 `deps.DepKindOf` 的 5432，实际 %q", port)
	}
	if port := kinds["redis"]["port"]; port != "6379" {
		t.Errorf("redis 端口必须走 `deps.DepKindOf` 的 6379，实际 %q", port)
	}
}
