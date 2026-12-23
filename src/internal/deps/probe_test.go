package deps_test

// 「这个工程还需要哪些外部服务」只读探测（`ProbeServices` / `ScanGoMod`）的判据
// —— **真文件、真目录、真 io**，不打桩（v0.56.103，P0-②）。
//
// # 被钉的那两次真实事故
//
// 会话 `se10b382021` 与 `s9a53d4386f` 是同一形状：用户给一个仓库地址、要"前后端全量部署"，
// 前端起来了、`http_probe` 回 200，就（或试图）宣判成功 —— 后端与 MySQL / Redis 一个都没配。
// 拦住探测的是两道 `deploy_method == "local"` 的门（caller `web/run.go` + callee
// `DetectDependencies`），于是 `unknown` / `compose` 两种形态下**没有任何一条路**会去问
// "这个工程依赖什么服务"。
//
// `DetectDependencies` 的那道门**不动**（它管的是"要不要自动编排"，且被 deps 域金标逐字冻着）；
// 本文件钉的是新增的只读那一路：**探测不受形态限制，编排才有闸门**。
//
// 三条反证必须能"第一遍就红"：
//  1. 把 `package.json` 删掉 ⇒ 依赖清单必须变空；
//  2. 形态传 `compose` / `unknown` ⇒ 结果**必须与 `local` 一致**（门拆了）；
//  3. 零证据的静态站 ⇒ **必须回空**（认不出不猜）。

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"deployfix/src/internal/deps"
)

// probeTree 造一棵工程树并返回 root。
func probeTree(t *testing.T) string {
	t.Helper()
	return t.TempDir()
}

// probeWrite 写真文件（自动建父目录）。
func probeWrite(t *testing.T, root string, rel string, body string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("写文件失败：%v", err)
	}
}

// probeOps 走**生产装配**（`deps.System`）但闸门全关 —— 本文件的判据全是**读盘**，
// 一个子进程 / 一个端口 / 一个字节的写都不该发生（`ResetSentinels` + 下面的哨兵断言钉住）。
func probeOps() deps.Deps {
	return deps.System(deps.SystemOptions{GateEnv: func(string) string { return "" }})
}

// probeKinds 折成 `kind:port` 列表（断言用；也顺手钉"没有空 kind"）。
func probeKinds(items []deps.DetectedService) []string {
	out := []string{}
	for _, item := range items {
		out = append(out, item.Kind+":"+strconv.Itoa(item.Port))
	}
	return out
}

// detectedKinds 同形，但吃的是自动编排那一路（`Dependency` 的端口要过 `EffectivePort`）。
func detectedKinds(items []deps.Dependency) []string {
	out := []string{}
	for _, item := range items {
		port, _ := item.EffectivePort()
		out = append(out, item.Kind+":"+strconv.Itoa(port))
	}
	return out
}

// TestProbeServicesIgnoresDeployMethod 是**门拆了**的判别性判据（成对出现）。
//
// 同一棵树上、同一种工程：
//
//	旧口径（`DetectDependencies`，形态 `compose`）⇒ **空**
//	新口径（`ProbeServices`，不看形态）        ⇒ mysql + redis
//
// 两行必须**都**成立。少了第二行 = 缺陷还在（`compose` / `unknown` 形态下中间件依旧无人问津）；
// 少了第一行 = 越界（把"自动起容器"也放开了，见 `TestDetectDependenciesStillGatesOrchestration`）。
func TestProbeServicesIgnoresDeployMethod(t *testing.T) {
	root := probeTree(t)
	probeWrite(t, root, "docker-compose.yml", "services:\n  web:\n    image: nginx:1.27\n")
	probeWrite(t, root, "package.json",
		`{"name":"svc","dependencies":{"mysql2":"^3.0.0","ioredis":"^5.0.0","express":"^4.0.0"}}`)

	system := probeOps()
	// 第一行：形态是 compose ⇒ 自动编排那一路按设计**什么都不做**。
	orchestrated, err := deps.DetectDependencies(system, root, "node", "compose")
	if err != nil {
		t.Fatalf("DetectDependencies 报错：%v", err)
	}
	if len(orchestrated) != 0 {
		t.Fatalf("旧口径下 compose 形态应当不自动编排，实际 %v", detectedKinds(orchestrated))
	}
	// 第二行：只读探测**不看形态**（签名里根本没有那一格）⇒ 必须看得见。
	items := deps.ProbeServices(system, root)
	if len(items) != 2 {
		t.Fatalf("package.json 里 mysql2 + ioredis ⇒ 应当 2 条，实际 %d：%v", len(items), probeKinds(items))
	}
	if got := strings.Join(probeKinds(items), ","); got != "mysql:3306,redis:6379" {
		t.Errorf("清单与端口不对：%s", got)
	}
	if items[0].Source != "package.json" || items[1].Source != "package.json" {
		t.Errorf("source 应当指向 package.json，实际 %q / %q", items[0].Source, items[1].Source)
	}
}

// TestProbeServicesStillDiscoverableViaDetectForLocal 是**对照**：
// `local` 形态下 `DetectDependencies`（自动编排那一路）必须与只读探测给出同一批 kind。
//
// 两路口径不一致 = CLI（走 `DetectDependencies`）与 Web 会话（走 `ProbeServices`）会打架，
// 而 P0-② 的判据之一正是"CLI 与 web 对同一项目给出同一份清单"。
func TestProbeServicesStillDiscoverableViaDetectForLocal(t *testing.T) {
	root := probeTree(t)
	probeWrite(t, root, "package.json",
		`{"name":"svc","dependencies":{"mysql2":"^3.0.0","ioredis":"^5.0.0"}}`)

	system := probeOps()
	probe := deps.ProbeServices(system, root)
	detected, err := deps.DetectDependencies(system, root, "node", "local")
	if err != nil {
		t.Fatalf("DetectDependencies 报错：%v", err)
	}
	probeList := strings.Join(probeKinds(probe), ",")
	detectList := strings.Join(detectedKinds(detected), ",")
	if probeList != detectList {
		t.Errorf("只读探测与自动编排给出的清单不一致：\n  probe  %s\n  detect %s",
			probeList, detectList)
	}
}

// TestDetectDependenciesStillGatesOrchestration 是**反证的反面**：
// `DetectDependencies` 那条 `!= "local"` 的门**仍然在**（它是"要不要自动起容器"的判据，
// deps 域金标 `detect_non_local_empty` 逐字冻着它）。
//
// 本用例存在的意义：防止后人"顺手"把只读探测的实现塞进 `DetectDependencies` 里，
// 从而把"自动编排 compose 工程"这件事也一起放开。
func TestDetectDependenciesStillGatesOrchestration(t *testing.T) {
	root := probeTree(t)
	probeWrite(t, root, "package.json", `{"name":"svc","dependencies":{"mysql2":"^3.0.0"}}`)

	system := probeOps()
	for _, method := range []string{"compose", "unknown", "dockerfile"} {
		items, err := deps.DetectDependencies(system, root, "node", method)
		if err != nil {
			t.Fatalf("DetectDependencies(%s) 报错：%v", method, err)
		}
		if len(items) != 0 {
			t.Errorf("形态 %s 下 DetectDependencies 必须**不自动编排**（金标 detect_non_local_empty 冻着），实际 %d 条",
				method, len(items))
		}
	}
}

// TestProbeServicesFindsGoBackend 是**第三道门**的判据：`DetectDependencies` 的
// `switch stack` 里从来没有 `case "go"` ⇒ Go 后端（go.mod + 驱动）一个依赖都探不出来。
func TestProbeServicesFindsGoBackend(t *testing.T) {
	root := probeTree(t)
	probeWrite(t, root, "backend/go.mod",
		"module example/backend\n\ngo 1.22\n\nrequire (\n"+
			"\tgithub.com/go-sql-driver/mysql v1.8.1\n"+
			"\tgithub.com/redis/go-redis/v9 v9.5.1\n"+
			"\tgo.mongodb.org/mongo-driver v1.15.0\n"+
			")\n")

	system := probeOps()
	items := deps.ProbeServices(system, root)
	if got := strings.Join(probeKinds(items), ","); got != "mysql:3306,redis:6379,mongo:27017" {
		t.Errorf("Go 后端应当探出 mysql/redis/mongo（顺序 = 声明序），实际 %s", got)
	}
	for _, item := range items {
		if item.Source != "go.mod" {
			t.Errorf("source 应当是 go.mod，实际 %q", item.Source)
		}
	}
	// 反证①：删掉 go.mod ⇒ 一条都不剩。
	if err := os.Remove(filepath.Join(root, "backend", "go.mod")); err != nil {
		t.Fatalf("删 go.mod 失败：%v", err)
	}
	if again := deps.ProbeServices(system, root); len(again) != 0 {
		t.Errorf("go.mod 删掉之后必须回空，实际 %v", probeKinds(again))
	}
}

// TestProbeServicesFindsBackendSubdirSpringConfig 复刻**真实事故的形状**（P0-①④ 的主场景）：
// 前端单仓接入（形态 `unknown`、stack `node`），后端在 `backend/` 下、还没有源码。
//
// ⇒ 只读探测**必须**能看见前端清单里没有的东西（`application.yml` 里的 jdbc URL）。
func TestProbeServicesFindsBackendSubdirSpringConfig(t *testing.T) {
	root := probeTree(t)
	probeWrite(t, root, "package.json", `{"name":"ruoyi","version":"3.9.2","dependencies":{"vue":"^3.4.0"}}`)
	probeWrite(t, root, "backend/src/main/resources/application.yml",
		"spring:\n  datasource:\n    url: jdbc:mysql://localhost:3306/ry-vue?useUnicode=true\n"+
			"  data:\n    redis:\n      host: localhost\n      port: 6379\n")

	system := probeOps()
	items := deps.ProbeServices(system, root)
	if len(items) < 1 {
		t.Fatalf("后端 application.yml 里的 jdbc URL 必须被探到，实际 0 条")
	}
	head := items[0]
	if head.Kind != "mysql" || head.Port != 3306 || head.Database != "ry-vue" {
		t.Errorf("应当精确探到 mysql:3306 库 ry-vue，实际 %#v", head)
	}
	if head.Source != "application.yml" {
		t.Errorf("source 应当是 application.yml，实际 %q", head.Source)
	}
}

// TestProbeServicesKeepsZeroEvidenceEmpty 反证③：零证据 ⇒ **空切片**（不是 nil，也不是猜）。
//
// 纯静态站（只有 index.html / 一堆图片）与"前端单仓但没有任何中间件线索"都必须一条都不出。
func TestProbeServicesKeepsZeroEvidenceEmpty(t *testing.T) {
	root := probeTree(t)
	probeWrite(t, root, "index.html", "<!doctype html><title>static</title>\n")
	probeWrite(t, root, "package.json", `{"name":"site","dependencies":{"vue":"^3.4.0","axios":"^1.0.0"}}`)

	items := deps.ProbeServices(probeOps(), root)
	if items == nil {
		t.Fatal("必须是**空切片**（不是 nil）—— 长度与存在性都是契约")
	}
	if len(items) != 0 {
		t.Errorf("没有任何中间件证据 ⇒ 不许猜，实际 %v", probeKinds(items))
	}
}

// TestProbeServicesIsReadOnly 钉住"只读"这件事本身：探测一个**不存在**的目录、以及一个
// 门都没有的工程，**零子进程 / 零端口连接 / 零写盘**。
//
// 这是"探测不受形态限制、而编排才有闸门"能成立的前提：探测若会动外部世界，它就**必须**
// 也挂闸门，那样 `unknown` 形态下依旧什么都探不到（回到老缺陷）。
func TestProbeServicesIsReadOnly(t *testing.T) {
	deps.ResetSentinels()
	root := probeTree(t)
	probeWrite(t, root, "package.json", `{"name":"svc","dependencies":{"mysql2":"^3.0.0"}}`)
	probeWrite(t, root, "backend/go.mod", "module x\n\nrequire github.com/redis/go-redis/v9 v9.0.0\n")

	system := probeOps()
	items := deps.ProbeServices(system, root)
	if len(items) != 2 {
		t.Fatalf("应当探到 mysql + redis，实际 %v", probeKinds(items))
	}
	// 目录不存在也不许起进程 / 写盘。
	if missing := deps.ProbeServices(system, filepath.Join(root, "not-created-yet")); len(missing) != 0 {
		t.Errorf("目录不存在时应当回空，实际 %v", probeKinds(missing))
	}
	if got := deps.ExternalCalls(); got != 0 {
		t.Errorf("只读探测起了 %d 次子进程（必须是 0）", got)
	}
	if got := deps.NetworkCalls(); got != 0 {
		t.Errorf("只读探测发了 %d 次网络/端口调用（必须是 0）", got)
	}
	if got := deps.WriteCalls(); got != 0 {
		t.Errorf("只读探测写了 %d 次盘（必须是 0）", got)
	}
}
