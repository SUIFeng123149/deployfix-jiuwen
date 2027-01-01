package deployed

import (
	"os"
	"strings"
	"testing"

	"deployfix/src/internal/registry"
)

func TestMiddlewareRealMachineProbe(t *testing.T) {
	if os.Getenv("DEPLOYFIX_MW_PROBE") != "1" {
		t.Skip("真机探针：设 DEPLOYFIX_MW_PROBE=1（并给 DEPLOYFIX_HOME）才跑")
	}
	home := strings.TrimSpace(os.Getenv("DEPLOYFIX_HOME"))
	if home == "" {
		t.Fatal("必须给 DEPLOYFIX_HOME（例如 /mnt/c/Users/22768/.deployfix）")
	}
	root := strings.TrimSpace(os.Getenv("DEPLOYFIX_MW_PROBE_ROOT"))
	if root == "" {
		root = "/mnt/d/yudao"
	}
	rows, err := registry.Deployed.Load(home)
	if err != nil {
		t.Fatalf("读 deployed.json 失败：%v", err)
	}
	var item *registry.Item
	for _, row := range rows {
		if row.Str("form") != "compose" && MiddlewareBaseName(row.Str("root")) == "yudao" {
			item = row
			break
		}
	}
	if item == nil {
		t.Fatalf("没找到现场那条 yudao 登记（home=%s）", home)
	}
	item.Set("root", root) // 换成同一个目录的 WSL 视角（见文件头）

	env := SystemEnv(home)
	env.AppDir = home

	project := env.MiddlewareProjectForTest(item)
	t.Logf("项目名 = %q（期望 yudao-system）", project)
	if project != "yudao-system" {
		t.Errorf("项目名必须是现场 compose 文件声明的 `yudao-system`，实际 %q", project)
	}

	stopPlan := env.planMiddleware(item, "stop")
	t.Logf("停止计划 %d 步：%v", len(stopPlan.steps), stopPlan.steps)
	if len(stopPlan.steps) == 0 {
		t.Fatal("旧记录（没有 sidecar）也必须造得出停止步骤")
	}
	message := env.stopMiddleware(item)
	t.Logf("停止结果：\n%s", message)
	if strings.Contains(message, "✗") {
		t.Errorf("停止失败了：%s", message)
	}
	assertDockerStatus(t, env, "yudao-mysql", false)

	first, failures, note := env.startMiddleware(item)
	t.Logf("启动：成功 %d、失败 %d、说明 %q", len(first), len(failures), note)
	if len(failures) != 0 {
		t.Errorf("启动不该有失败：%v", failures)
	}
	second, failures2, _ := env.startMiddleware(item)
	if len(failures2) != 0 || len(second) != len(first) {
		t.Errorf("第二次启动也要成功且同形（幂等）：%v / %v", second, failures2)
	}
	assertDockerStatus(t, env, "yudao-mysql", true)
	if !PortOpen(13306) {
		t.Error("启动之后 13306 必须有人应（否则后端照样连不上 MySQL）")
	}

	t.Logf("复原（停回原状）：\n%s", env.stopMiddleware(item))
	assertDockerStatus(t, env, "yudao-mysql", false)
}

// assertDockerStatus 用真 `docker ps -a` 核一个容器在不在跑（探针专用）。
func assertDockerStatus(t *testing.T, env Env, name string, wantRunning bool) {
	t.Helper()
	code, out := defaultRunner([]string{"docker", "ps", "-a", "--format",
		"{{.Names}}\t{{.Status}}"}, "", 60*1e9)
	if code != 0 {
		t.Fatalf("`docker ps -a` 失败：%s", out)
	}
	status := ""
	for _, line := range strings.Split(out, "\n") {
		cells := strings.Split(strings.TrimSpace(line), "\t")
		if len(cells) == 2 && cells[0] == name {
			status = cells[1]
		}
	}
	if status == "" {
		t.Fatalf("没有容器 %s（真机现场应当有）", name)
	}
	running := strings.HasPrefix(status, "Up")
	if running != wantRunning {
		t.Errorf("%s 的状态是 %q，期望 running=%v", name, status, wantRunning)
	}
}
