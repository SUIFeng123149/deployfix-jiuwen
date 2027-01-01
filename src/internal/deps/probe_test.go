package deps_test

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

func TestProbeServicesIgnoresDeployMethod(t *testing.T) {
	root := probeTree(t)
	probeWrite(t, root, "docker-compose.yml", "services:\n  web:\n    image: nginx:1.27\n")
	probeWrite(t, root, "package.json",
		`{"name":"svc","dependencies":{"mysql2":"^3.0.0","ioredis":"^5.0.0","express":"^4.0.0"}}`)

	system := probeOps()
	orchestrated, err := deps.DetectDependencies(system, root, "node", "compose")
	if err != nil {
		t.Fatalf("DetectDependencies 报错：%v", err)
	}
	if len(orchestrated) != 0 {
		t.Fatalf("旧口径下 compose 形态应当不自动编排，实际 %v", detectedKinds(orchestrated))
	}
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
	if err := os.Remove(filepath.Join(root, "backend", "go.mod")); err != nil {
		t.Fatalf("删 go.mod 失败：%v", err)
	}
	if again := deps.ProbeServices(system, root); len(again) != 0 {
		t.Errorf("go.mod 删掉之后必须回空，实际 %v", probeKinds(again))
	}
}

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
