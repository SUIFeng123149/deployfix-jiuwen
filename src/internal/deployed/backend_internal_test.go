package deployed

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/registry"
)

// backendCall 是一次假 runner 收到的调用（argv 逐字 + cwd + 超时秒数）。
type backendCall struct {
	argv    []string
	cwd     string
	timeout int
}

func backendEnv(t *testing.T, responses []backendResponse) (Env, *[]backendCall) {
	t.Helper()
	calls := &[]backendCall{}
	env := Env{Deps: Deps{Home: t.TempDir()}, AppDir: t.TempDir()}
	env.Run = func(argv []string, cwd string, timeout time.Duration) (int, string) {
		*calls = append(*calls, backendCall{argv: append([]string{}, argv...),
			cwd: cwd, timeout: int(timeout / time.Second)})
		for _, response := range responses {
			if strings.HasPrefix(strings.Join(argv, " "), response.prefix) {
				return response.code, response.output
			}
		}
		return -1, ""
	}
	return env, calls
}

// backendResponse 一条假 runner 的应答（按 argv 拼起来的前缀匹配）。
type backendResponse struct {
	prefix string
	code   int
	output string
}

func backendItem(t *testing.T, form, root string) *registry.Item {
	t.Helper()
	item := registry.NewItem(registry.Deployed)
	item.Set("id", "dbackend001")
	item.Set("name", "demo")
	item.Set("form", form)
	item.Set("root", root)
	return item
}

// writeBackendFile 在临时工程目录里落一个文件（静态发现要真读盘）。
func writeBackendFile(t *testing.T, root, relative, content string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(relative))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("写文件失败：%v", err)
	}
}

func TestBackendKindRecognizesThreeForms(t *testing.T) {
	cases := []struct{ form, want string }{
		{"k8s", BackendK8s},
		{"helm", BackendHelm},
		{"systemd", BackendSystemd},
		// 三档之外一律 ""：compose / local / dockerfile 仍走原有面。
		{"compose", ""},
		{"local", ""},
		{"dockerfile", ""},
		{"script", ""},
		{"", ""},
		{"unknown", ""},
	}
	for _, item := range cases {
		t.Run(item.form, func(t *testing.T) {
			if got := BackendKind(item.form); got != item.want {
				t.Fatalf("BackendKind(%q)=%q（要 %q）", item.form, got, item.want)
			}
		})
	}
}

// k8sProject 造一个带最小清单的 k8s 工程目录（`k8s/deploy.yaml`）。
func k8sProject(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeBackendFile(t, root, "k8s/deploy.yaml",
		"apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: web\n  namespace: demo\n"+
			"spec:\n  replicas: 1\n")
	return root
}

// TestK8sStatusRunsKubectlGetPods 状态 = `kubectl get pods -n demo --no-headers` + Ready 列。
func TestK8sStatusRunsKubectlGetPods(t *testing.T) {
	root := k8sProject(t)
	env, calls := backendEnv(t, []backendResponse{
		{prefix: "kubectl get pods -n demo --no-headers", code: 0,
			output: "web-7d9f-abc  1/1  Running  0  5m\n"},
	})
	status := env.Status(backendItem(t, BackendK8s, root), nil, nil)
	if got := strOf(status["state"]); got != "running" {
		t.Fatalf("状态应当是 running，实际 %q（%v）", got, status)
	}
	if len(*calls) != 1 {
		t.Fatalf("状态查询应当只跑 1 条命令，实际 %d 条：%v", len(*calls), *calls)
	}
	if got := strings.Join((*calls)[0].argv, " "); got != "kubectl get pods -n demo --no-headers" {
		t.Fatalf("状态查询的 argv 不对：%q", got)
	}
	// 只读：不许出现任何会改动集群的子命令。
	for _, verb := range []string{" delete", " apply", " patch", " scale"} {
		if strings.Contains(strings.Join((*calls)[0].argv, " "), verb) {
			t.Fatalf("状态查询里出现了改动命令 %q：%v", verb, (*calls)[0].argv)
		}
	}
}

func TestK8sLogsRunsKubectlLogs(t *testing.T) {
	root := k8sProject(t)
	env, calls := backendEnv(t, []backendResponse{
		{prefix: "kubectl get pods -n demo -o name", code: 0, output: "pod/web-7d9f-abc\n"},
		{prefix: "kubectl logs -n demo web-7d9f-abc --tail 40", code: 0, output: "hello from pod\n"},
	})
	logs := env.Logs(backendItem(t, BackendK8s, root), 40)
	if logs["ok"] != true {
		t.Fatalf("日志应当成功，实际 %v", logs)
	}
	if message := strOf(logs["message"]); !strings.Contains(message, "hello from pod") {
		t.Fatalf("日志正文没带上 kubectl logs 的输出：%q", message)
	}
	if len(*calls) != 2 {
		t.Fatalf("日志应当跑 2 条命令（列 Pod + 拉日志），实际 %d 条：%v", len(*calls), *calls)
	}
	if got := strings.Join((*calls)[1].argv, " "); got !=
		"kubectl logs -n demo web-7d9f-abc --tail 40" {
		t.Fatalf("拉日志的 argv 不对：%q", got)
	}
}

func TestK8sStopNeverRunsDestructiveCommand(t *testing.T) {
	root := k8sProject(t)
	env, calls := backendEnv(t, nil)
	stop := env.Stop(backendItem(t, BackendK8s, root))
	if len(*calls) != 0 {
		t.Fatalf("k8s 的「停止」默认不代跑：一次 runner 都不许调，实际 %d 次：%v",
			len(*calls), *calls)
	}
	if stop["ok"] != false {
		t.Fatalf("只给命令的停止不能报成功（ok=false），实际 %v", stop)
	}
	if stop["default_run"] != false {
		t.Fatalf("必须声明 default_run=false（默认不代跑），实际 %v", stop["default_run"])
	}
	if stop["destructive"] != true {
		t.Fatalf("kubectl delete 是破坏性操作，必须声明 destructive=true，实际 %v",
			stop["destructive"])
	}
	if stop["requires_confirmation"] != true {
		t.Fatalf("破坏性操作必须要求显式确认，实际 %v", stop["requires_confirmation"])
	}
	commands := strOf(stop["commands"])
	if !strings.Contains(commands, "kubectl delete") {
		t.Fatalf("必须给出 kubectl delete 命令，实际 %v", stop["commands"])
	}
	// 启动同理（只给 apply，不代跑）。
	start := env.Start(backendItem(t, BackendK8s, root))
	if len(*calls) != 0 {
		t.Fatalf("k8s 的「启动」默认也不代跑，实际 runner 被调了 %d 次", len(*calls))
	}
	if !strings.Contains(strOf(start["commands"]), "kubectl apply") {
		t.Fatalf("启动必须给出 kubectl apply 命令，实际 %v", start["commands"])
	}
}

// helmProject 造一个带 chart 的 helm 工程目录（`Chart.yaml`）。
func helmProject(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeBackendFile(t, root, "Chart.yaml", "apiVersion: v2\nname: demo\nversion: 0.1.0\n")
	return root
}

// TestHelmStatusRunsHelmListAndPodQuery 状态 = `helm list -A --output json` + `kubectl get pods`。
func TestHelmStatusRunsHelmListAndPodQuery(t *testing.T) {
	root := helmProject(t)
	env, calls := backendEnv(t, []backendResponse{
		{prefix: "helm list -A --output json", code: 0,
			output: `[{"name":"demo","namespace":"demo-ns","status":"deployed"}]`},
		{prefix: "kubectl get pods -n demo-ns --no-headers", code: 0,
			output: "demo-1  1/1  Running  0  3m\n"},
	})
	status := env.Status(backendItem(t, BackendHelm, root), nil, nil)
	if got := strOf(status["state"]); got != "running" {
		t.Fatalf("状态应当是 running，实际 %q（%v）", got, status)
	}
	if len(*calls) != 2 {
		t.Fatalf("helm 状态应当跑 2 条命令（list + pods），实际 %d 条：%v", len(*calls), *calls)
	}
	if got := strings.Join((*calls)[0].argv, " "); got != "helm list -A --output json" {
		t.Fatalf("helm list 的 argv 不对：%q", got)
	}
	if got := strings.Join((*calls)[1].argv, " "); got != "kubectl get pods -n demo-ns --no-headers" {
		t.Fatalf("Pod 查询的 argv 不对：%q", got)
	}
}

func TestHelmLogsRunsKubectlLogsInReleaseNamespace(t *testing.T) {
	root := helmProject(t)
	env, calls := backendEnv(t, []backendResponse{
		{prefix: "helm list -A --output json", code: 0,
			output: `[{"name":"demo","namespace":"demo-ns","status":"deployed"}]`},
		{prefix: "kubectl get pods -n demo-ns -o name", code: 0, output: "pod/demo-1\n"},
		{prefix: "kubectl logs -n demo-ns demo-1 --tail 30", code: 0, output: "helm pod log\n"},
	})
	logs := env.Logs(backendItem(t, BackendHelm, root), 30)
	if logs["ok"] != true {
		t.Fatalf("helm 日志应当成功，实际 %v", logs)
	}
	if message := strOf(logs["message"]); !strings.Contains(message, "helm pod log") {
		t.Fatalf("日志正文没带上 kubectl logs 的输出：%q", message)
	}
	if len(*calls) != 3 {
		t.Fatalf("helm 日志应当跑 3 条命令，实际 %d 条：%v", len(*calls), *calls)
	}
	if got := strings.Join((*calls)[2].argv, " "); got != "kubectl logs -n demo-ns demo-1 --tail 30" {
		t.Fatalf("拉日志的 argv 不对：%q", got)
	}
}

// TestHelmStopGivesCommandAndNeverRunsIt 与 k8s 同一条硬边界：helm uninstall 默认不代跑。
func TestHelmStopGivesCommandAndNeverRunsIt(t *testing.T) {
	root := helmProject(t)
	env, calls := backendEnv(t, nil)
	stop := env.Stop(backendItem(t, BackendHelm, root))
	if len(*calls) != 0 {
		t.Fatalf("helm 的「停止」默认不代跑，实际 runner 被调了 %d 次：%v", len(*calls), *calls)
	}
	if stop["default_run"] != false || stop["destructive"] != true {
		t.Fatalf("helm uninstall 必须 default_run=false / destructive=true，实际 %v", stop)
	}
	if commands := strOf(stop["commands"]); !strings.Contains(commands, "helm uninstall") {
		t.Fatalf("必须给出 helm uninstall 命令，实际 %v", stop["commands"])
	}
}

// systemdProject 造一个带单元文件的工程目录（`systemd/demo.service`）。
func systemdProject(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeBackendFile(t, root, "systemd/demo.service",
		"[Unit]\nDescription=demo\n[Service]\nExecStart=/usr/bin/demo\n")
	return root
}

// TestSystemdStatusRunsIsActive 状态 = `systemctl --user is-active demo`（用户级，免提权）。
func TestSystemdStatusRunsIsActive(t *testing.T) {
	root := systemdProject(t)
	env, calls := backendEnv(t, []backendResponse{
		{prefix: "systemctl --user is-active demo", code: 0, output: "active\n"},
	})
	status := env.Status(backendItem(t, BackendSystemd, root), nil, nil)
	if got := strOf(status["state"]); got != "running" {
		t.Fatalf("状态应当是 running，实际 %q（%v）", got, status)
	}
	if len(*calls) != 1 {
		t.Fatalf("状态查询应当只跑 1 条命令，实际 %d 条：%v", len(*calls), *calls)
	}
	if got := strings.Join((*calls)[0].argv, " "); got != "systemctl --user is-active demo" {
		t.Fatalf("状态查询的 argv 不对：%q", got)
	}
	if !strings.Contains(strings.Join((*calls)[0].argv, " "), "--user") {
		t.Fatalf("必须是用户级 systemctl（--user），实际 %v", (*calls)[0].argv)
	}
}

// TestSystemdLogsRunsJournalctlUser 日志 = `journalctl --user -u <单元> -n <tail> --no-pager`。
func TestSystemdLogsRunsJournalctlUser(t *testing.T) {
	root := systemdProject(t)
	env, calls := backendEnv(t, []backendResponse{
		{prefix: "journalctl --user -u demo -n 25 --no-pager", code: 0,
			output: "demo.service: started\n"},
	})
	logs := env.Logs(backendItem(t, BackendSystemd, root), 25)
	if logs["ok"] != true {
		t.Fatalf("systemd 日志应当成功，实际 %v", logs)
	}
	if message := strOf(logs["message"]); !strings.Contains(message, "demo.service: started") {
		t.Fatalf("日志正文没带上 journalctl 的输出：%q", message)
	}
	if len(*calls) != 1 {
		t.Fatalf("日志应当只跑 1 条命令，实际 %d 条：%v", len(*calls), *calls)
	}
	if got := strings.Join((*calls)[0].argv, " "); got !=
		"journalctl --user -u demo -n 25 --no-pager" {
		t.Fatalf("日志命令的 argv 不对：%q", got)
	}
}

func TestSystemdStopRunsUserStop(t *testing.T) {
	root := systemdProject(t)
	env, calls := backendEnv(t, []backendResponse{
		{prefix: "systemctl --user stop demo", code: 0, output: ""},
	})
	stop := env.Stop(backendItem(t, BackendSystemd, root))
	if stop["ok"] != true {
		t.Fatalf("systemd 用户级 stop 应当成功，实际 %v", stop)
	}
	if len(*calls) != 1 {
		t.Fatalf("systemd 停止应当跑 1 条命令，实际 %d 条：%v", len(*calls), *calls)
	}
	if got := strings.Join((*calls)[0].argv, " "); got != "systemctl --user stop demo" {
		t.Fatalf("停止命令的 argv 不对：%q", got)
	}
	// 免提权：绝不允许出现 sudo / system 级 systemctl。
	for _, forbidden := range []string{"sudo", "--system"} {
		if strings.Contains(strings.Join((*calls)[0].argv, " "), forbidden) {
			t.Fatalf("用户级单元不该出现 %q：%v", forbidden, (*calls)[0].argv)
		}
	}
}

// TestSystemdStartRunsUserStart 启动对称：`systemctl --user start demo` 真跑。
func TestSystemdStartRunsUserStart(t *testing.T) {
	root := systemdProject(t)
	env, calls := backendEnv(t, []backendResponse{
		{prefix: "systemctl --user start demo", code: 0, output: ""},
	})
	start := env.Start(backendItem(t, BackendSystemd, root))
	if start["ok"] != true {
		t.Fatalf("systemd 用户级 start 应当成功，实际 %v", start)
	}
	if got := strings.Join((*calls)[0].argv, " "); got != "systemctl --user start demo" {
		t.Fatalf("启动命令的 argv 不对：%q", got)
	}
}

func TestSystemdStopFailureIsNotReportedAsStopped(t *testing.T) {
	root := systemdProject(t)
	env, _ := backendEnv(t, []backendResponse{
		{prefix: "systemctl --user stop demo", code: 5, output: "Failed to stop demo.service: Access denied\n"},
	})
	stop := env.Stop(backendItem(t, BackendSystemd, root))
	if stop["ok"] != false {
		t.Fatalf("stop 失败必须 ok=false，实际 %v", stop)
	}
	if message := strOf(stop["message"]); strings.Contains(message, "已停止") {
		t.Fatalf("命令失败时不许说「已停止」：%q", message)
	}
}

// TestK8sDownAndPurgeNeverClaimStopped "停干净 / 清理" 那条路也必须诚实：
// k8s/helm 的 Down 只是「给命令」，所以 Purge 不许回「已停止服务」，也不许删目录。
func TestK8sDownAndPurgeNeverClaimStopped(t *testing.T) {
	root := k8sProject(t)
	env, calls := backendEnv(t, nil)
	item := backendItem(t, BackendK8s, root)
	down := env.Down(item)
	if len(*calls) != 0 {
		t.Fatalf("k8s 的「停干净」默认不代跑，实际 runner 被调了 %d 次：%v", len(*calls), *calls)
	}
	if down["default_run"] != false {
		t.Fatalf("Down 必须把「没代跑」说明白（default_run=false），实际 %v", down)
	}
	purge := env.Purge(item, true)
	if message := strOf(purge["message"]); strings.Contains(message, "已停止服务") {
		t.Fatalf("什么都没跑时不许说「已停止服务」：%q", message)
	}
	if purge["deleted"] != false {
		t.Fatalf("只给命令时不许报删掉了文件，实际 %v", purge["deleted"])
	}
	if _, err := os.Stat(root); err != nil {
		t.Fatalf("只给命令时不许删工程目录：%v", err)
	}
}

func TestBackendMissingToolSaysUnknown(t *testing.T) {
	cases := []struct {
		form       string
		project    func(t *testing.T) string
		tool       string
		stateLabel string
	}{
		{BackendK8s, k8sProject, "kubectl", "kubectl"},
		{BackendHelm, helmProject, "helm", "helm"},
		{BackendSystemd, systemdProject, "systemctl", "systemctl"},
	}
	for _, item := range cases {
		item := item
		t.Run(item.form, func(t *testing.T) {
			env, _ := backendEnv(t, nil)
			status := env.Status(backendItem(t, item.form, item.project(t)), nil, nil)
			if got := strOf(status["state"]); got != "unknown" {
				t.Fatalf("工具不在 PATH 时状态必须是 unknown（确认不了），实际 %q（%v）", got, status)
			}
			detail := strOf(status["detail"])
			if !strings.Contains(detail, "确认不了") {
				t.Fatalf("文案必须说「确认不了」，实际 %q", detail)
			}
			if !strings.Contains(detail, item.tool) {
				t.Fatalf("文案必须点名缺哪个工具（%s），实际 %q", item.tool, detail)
			}
			for _, forbidden := range []string{"已停止", "没在跑", "没有在跑"} {
				if strings.Contains(detail, forbidden) {
					t.Fatalf("工具缺失时不许说 %q：%q", forbidden, detail)
				}
			}
		})
	}
}

// TestBackendConnectFailureSaysUnknown 集群不可达也要「确认不了」，不是「没在跑」。
func TestBackendConnectFailureSaysUnknown(t *testing.T) {
	env, _ := backendEnv(t, []backendResponse{
		{prefix: "kubectl get pods", code: 1,
			output: "The connection to the server localhost:8080 was refused\n"},
	})
	status := env.Status(backendItem(t, BackendK8s, k8sProject(t)), nil, nil)
	if got := strOf(status["state"]); got != "unknown" {
		t.Fatalf("集群不可达时状态必须是 unknown，实际 %q（%v）", got, status)
	}
	if detail := strOf(status["detail"]); !strings.Contains(detail, "确认不了") {
		t.Fatalf("文案必须说「确认不了」，实际 %q", detail)
	}
}

// ── ⑥ 静态发现不到目标时也是「确认不了」（不是「没在跑」）────────────────────

func TestBackendWithoutStaticTargetsSaysUnknown(t *testing.T) {
	for _, form := range []string{BackendK8s, BackendSystemd} {
		form := form
		t.Run(form, func(t *testing.T) {
			env, calls := backendEnv(t, nil)
			status := env.Status(backendItem(t, form, t.TempDir()), nil, nil)
			if got := strOf(status["state"]); got != "unknown" {
				t.Fatalf("没有静态目标时状态必须是 unknown，实际 %q（%v）", got, status)
			}
			if detail := strOf(status["detail"]); !strings.Contains(detail, "确认不了") {
				t.Fatalf("文案必须说「确认不了」，实际 %q", detail)
			}
			if len(*calls) != 0 {
				t.Fatalf("没有目标时不该盲跑命令，实际 %d 次：%v", len(*calls), *calls)
			}
		})
	}
}

// ── ⑦ 与既有面的边界：别的形态一个字节都不动 ────────────────────────────────

// TestBackendDoesNotSwallowOtherForms 钉住分流只吃这三档：
// form=compose 仍走 compose ps（一次 runner），form=local 仍走本地面（零 runner）。
func TestBackendDoesNotSwallowOtherForms(t *testing.T) {
	env, calls := backendEnv(t, []backendResponse{
		{prefix: "docker compose", code: 0, output: "web running\n"},
	})
	env.ComposeArgv = func(entry string) []string { return []string{"docker", "compose"} }
	compose := backendItem(t, "compose", t.TempDir())
	if got := strOf(env.Status(compose, nil, nil)["state"]); got != "running" {
		t.Fatalf("compose 形态仍应按 compose ps 判 running，实际 %q", got)
	}
	if len(*calls) != 1 || strings.Join((*calls)[0].argv, " ") !=
		"docker compose ps --format {{.Service}} {{.State}}" {
		t.Fatalf("compose 形态的命令变了：%v", *calls)
	}
	// local：不许进只读后端（否则会去调 kubectl）。
	env2, calls2 := backendEnv(t, nil)
	if payload, handled := env2.backendStatus(backendItem(t, "local", t.TempDir())); handled {
		t.Fatalf("local 不该被只读后端接管：%v", payload)
	}
	if len(*calls2) != 0 {
		t.Fatalf("local 不该跑任何后端命令：%v", *calls2)
	}
	// dockerfile 仍归 M0 的「不支持」面（本卡不碰它，D3 在另一张卡）。
	if _, handled := env2.backendStatus(backendItem(t, "dockerfile", t.TempDir())); handled {
		t.Fatal("dockerfile 不该被本卡接管（D3 在另一张卡）")
	}
}
