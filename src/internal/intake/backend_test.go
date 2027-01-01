package intake_test

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"deployfix/src/internal/intake"
)

const labSystemREADME = `<h1 align="center">RuoYi v3.9.2</h1>
<h4 align="center">基于SpringBoot+Vue3前后端分离的Java快速开发框架</h4>
<p align="center">
	<a href="https://gitee.com/y_project/RuoYi-Vue/stargazers"><img src="https://gitee.com/y_project/RuoYi-Vue/badge/star.svg"></a>
</p>

## 平台简介

* 本仓库为前端技术栈 [Vue3](https://v3.cn.vuejs.org) + [Element Plus](https://element-plus.org/zh-CN) 版本。
* 配套后端代码仓库地址[RuoYi-Vue](https://gitee.com/y_project/RuoYi-Vue) 或 [RuoYi-Vue-fast](https://gitcode.com/yangzongzhuan/RuoYi-Vue-fast) 版本。

| **仓库地址**  | [RuoYi-Vue2](https://gitcode.com/yangzongzhuan/RuoYi-Vue2) | [RuoYi-Vue3](https://gitcode.com/yangzongzhuan/RuoYi-Vue3) | [RuoYi-Vue3-TypeScript](https://gitcode.com/yangzongzhuan/RuoYi-Vue3/tree/typescript) |
`

func siblingWriteGitConfig(t *testing.T, root string, remote string) {
	t.Helper()
	siblingWrite(t, filepath.Join(root, ".git", "config"),
		"[core]\n\trepositoryformatversion = 0\n[remote \"origin\"]\n\turl = "+remote+"\n\tfetch = +refs/heads/*\n")
}

func TestSiblingReposFindsBackendPointerInRootReadme(t *testing.T) {
	root := siblingTree(t)
	siblingWrite(t, filepath.Join(root, "README.md"), labSystemREADME)
	siblingWriteGitConfig(t, root, "https://gitcode.com/yangzongzhuan/RuoYi-Vue3.git")

	items := intake.System(intake.SystemOptions{}).SiblingRepos(root)
	if len(items) != 2 {
		t.Fatalf("root README 的第 15 行带两条后端地址 ⇒ 应当 2 条，实际 %d：%s",
			len(items), siblingDump(items))
	}
	// 保序：同一行里 `RuoYi-Vue` 在前、`RuoYi-Vue-fast` 次之。
	if label := siblingGet(items[0], "label"); label != "RuoYi-Vue" {
		t.Errorf("第一条 label 应当是 RuoYi-Vue（README 行内顺序），实际 %q", label)
	}
	if label := siblingGet(items[1], "label"); label != "RuoYi-Vue-fast" {
		t.Errorf("第二条 label 应当是 RuoYi-Vue-fast，实际 %q", label)
	}
	for index, item := range items {
		if kind := siblingGet(item, "kind"); kind != "backend" {
			t.Errorf("第 %d 条 kind 应当是 backend（关系词给的，比标签推断更硬），实际 %q",
				index+1, kind)
		}
		source := siblingGet(item, "source")
		if source == "" {
			t.Errorf("第 %d 条缺 source（用户要能自己去 clone）", index+1)
		}
		if !strings.HasPrefix(source, "https://") {
			t.Errorf("第 %d 条 source 应当是可用地址，实际 %q", index+1, source)
		}
		evidence := siblingGet(item, "evidence")
		line := siblingEvidenceLine(t, root, evidence)
		if !strings.Contains(line, "配套后端") {
			t.Errorf("第 %d 条 evidence=%q 指向的那一行里没有「配套后端」：%q", index+1, evidence, line)
		}
		if !strings.Contains(line, source) {
			t.Errorf("第 %d 条 evidence=%q 指向的那一行里没有它自己的 source %q：%q",
				index+1, evidence, source, line)
		}
	}
}

func siblingEvidenceLine(t *testing.T, root string, evidence string) string {
	t.Helper()
	index := strings.LastIndex(evidence, ":")
	if index < 0 {
		t.Fatalf("evidence 不是 `文件:行` 形状：%q", evidence)
	}
	rel := evidence[:index]
	number, err := strconv.Atoi(evidence[index+1:])
	if err != nil || number < 1 {
		t.Fatalf("evidence 行号不是正整数：%q", evidence)
	}
	text, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatalf("evidence 指向的文件读不了（%s）：%v", evidence, err)
	}
	lines := strings.Split(string(text), "\n")
	if number > len(lines) {
		t.Fatalf("evidence 行号越界（%s；文件只有 %d 行）", evidence, len(lines))
	}
	return lines[number-1]
}

func TestSiblingReposRootDocsNeedsRelationWord(t *testing.T) {
	root := siblingTree(t)
	siblingWrite(t, filepath.Join(root, "README.md"),
		"# RuoYi-Vue3\n\n仓库地址：https://gitee.com/y_project/RuoYi-Vue\n"+
			"git clone https://github.com/yangzongzhuan/RuoYi-Vue3.git\n")
	siblingWriteGitConfig(t, root, "https://gitcode.com/yangzongzhuan/RuoYi-Vue3.git")

	items := intake.System(intake.SystemOptions{}).SiblingRepos(root)
	if len(items) != 0 {
		t.Errorf("没有「配套后端」这类关系词 ⇒ **必须回空**（认不出不猜），实际 %d：%s",
			len(items), siblingDump(items))
	}
}

func TestSiblingReposRootDocsSkipsOwnMirrors(t *testing.T) {
	root := siblingTree(t)
	siblingWrite(t, filepath.Join(root, "README.md"),
		"# RuoYi\n\n* 配套后端代码仓库地址[RuoYi-Vue3](https://gitcode.com/yangzongzhuan/RuoYi-Vue3) 版本。\n")
	siblingWriteGitConfig(t, root, "https://gitcode.com/yangzongzhuan/RuoYi-Vue3.git")

	items := intake.System(intake.SystemOptions{}).SiblingRepos(root)
	if len(items) != 0 {
		t.Errorf("地址末段与本仓库同名（自镜像）⇒ 必须回空，实际 %d：%s",
			len(items), siblingDump(items))
	}
}

func TestSiblingReposRootDocsDoesNotBreakStaticSite(t *testing.T) {
	root := siblingTree(t)
	siblingWrite(t, filepath.Join(root, "README.md"),
		"# 我的静态站\n\n文档：https://doc.example.com/\n配图：https://cdn.example.com/logo.png\n"+
			"友链：https://gitee.com/someone/awesome-list\n")

	items := intake.System(intake.SystemOptions{}).SiblingRepos(root)
	if len(items) != 0 {
		t.Errorf("纯静态站不许猜出候选，实际 %d：%s", len(items), siblingDump(items))
	}
}

func TestCapabilityEvidenceFindsMiddlewarePages(t *testing.T) {
	root := siblingTree(t)
	siblingWrite(t, filepath.Join(root, "README.md"), labSystemREADME+
		"16. 缓存监控：对系统的缓存信息查询，命令统计等。\n"+
		"18. 连接池监视：监视当前系统数据库连接池状态，可进行分析SQL找出系统性能瓶颈。\n")
	siblingWrite(t, filepath.Join(root, "src", "api", "monitor", "cache.js"),
		"import request from '@/utils/request'\n\n// 查询缓存详细\nexport function getCache() {\n"+
			"  return request({ url: '/monitor/cache', method: 'get' })\n}\n")

	hints := intake.System(intake.SystemOptions{}).CapabilityEvidence(root)
	kinds := []string{}
	for _, hint := range hints {
		kinds = append(kinds, hint.Kind)
		if hint.Note == "" {
			t.Errorf("%s 那条的 note 是空的（这一路最弱，必须自述置信度）", hint.Kind)
		}
		if hint.Source == "" || hint.Evidence == "" {
			t.Errorf("%s 那条缺 source/evidence：%#v", hint.Kind, hint)
		}
	}
	if strings.Join(kinds, ",") != "redis,mysql" {
		t.Errorf("顺序应当是 redis（README 第 16 行先命中）再 mysql，实际 %v", kinds)
	}
}

func TestCapabilityEvidenceEmptyOnPlainStaticSite(t *testing.T) {
	root := siblingTree(t)
	siblingWrite(t, filepath.Join(root, "README.md"),
		"# 我的博客\n\n基于 Vite 构建。\n")
	siblingWrite(t, filepath.Join(root, "src", "api", "posts.js"),
		"export function list() { return fetch('/api/posts') }\n")

	hints := intake.System(intake.SystemOptions{}).CapabilityEvidence(root)
	if hints == nil {
		t.Fatal("必须是**空切片**（不是 nil）")
	}
	if len(hints) != 0 {
		t.Errorf("没有任何中间件界面 ⇒ 不许猜，实际 %#v", hints)
	}
}

func TestProxyTargetsReadsViteProxyVariable(t *testing.T) {
	root := siblingTree(t)
	siblingWrite(t, filepath.Join(root, "vite.config.js"),
		"import { defineConfig } from 'vite'\n"+
			"const baseUrl = 'http://localhost:8080' // 后端接口\n"+
			"export default defineConfig({\n"+
			"  server: {\n"+
			"    proxy: {\n"+
			"      '/dev-api': {\n"+
			"        target: baseUrl,\n"+
			"        changeOrigin: true,\n"+
			"      },\n"+
			"      '^/v3/api-docs/(.*)': {\n"+
			"        target: baseUrl,\n"+
			"      }\n"+
			"    }\n"+
			"  }\n"+
			"})\n")

	targets := intake.System(intake.SystemOptions{}).ProxyTargets(root)
	if len(targets) != 1 {
		t.Fatalf("两个 target 指向同一个 host:port ⇒ 去重成 1 条，实际 %d：%#v", len(targets), targets)
	}
	if targets[0].Host != "localhost" || targets[0].Port != 8080 {
		t.Errorf("应当读出 localhost:8080，实际 %s:%d", targets[0].Host, targets[0].Port)
	}
	if targets[0].Source != "vite.config.js:7" {
		t.Errorf("source 应当指向那一行 target，实际 %q", targets[0].Source)
	}
	if targets[0].Prefix != "/dev-api" {
		t.Errorf("应当带上前缀（往上找到最近的 '/dev-api': {），实际 %q", targets[0].Prefix)
	}
}

func TestProxyTargetsEnvBaseAPI(t *testing.T) {
	root := siblingTree(t)
	siblingWrite(t, filepath.Join(root, ".env.development"),
		"VITE_APP_TITLE = 若依管理系统\nVITE_APP_ENV = 'development'\nVITE_APP_BASE_API = '/dev-api'\n")
	siblingWrite(t, filepath.Join(root, ".env.production"),
		"VITE_APP_BASE_API = 'http://127.0.0.1:8081/'\n")

	targets := intake.System(intake.SystemOptions{}).ProxyTargets(root)
	if len(targets) != 2 {
		t.Fatalf("两条 .env 应当各出一条（前缀那条 + 地址那条），实际 %d：%#v", len(targets), targets)
	}
	// 顺序 = `NodeEnvFiles` 的声明序（`.env.development` 在 `.env.production` 前）。
	if targets[0].Port != 0 || targets[0].Prefix != "/dev-api" {
		t.Errorf("路径形态那一条必须 Port==0 且带 Prefix，实际 %#v", targets[0])
	}
	if targets[1].Host != "127.0.0.1" || targets[1].Port != 8081 {
		t.Errorf("地址形态那一条应当读出 127.0.0.1:8081，实际 %#v", targets[1])
	}
}

func TestProxyTargetsEmptyOnMissingRoot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "not-created-yet")
	targets := intake.System(intake.SystemOptions{}).ProxyTargets(root)
	if targets == nil {
		t.Fatal("必须是**空列表**（不是 nil）—— 长度与存在性都是契约")
	}
	if len(targets) != 0 {
		t.Errorf("目录不存在时应当回空，实际 %d", len(targets))
	}
}
