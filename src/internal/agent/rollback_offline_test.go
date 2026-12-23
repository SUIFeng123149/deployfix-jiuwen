package agent_test

// M3 · D2 判据：「回滚补卸 k8s / helm / systemd」。
//
// 两件事各一组：
//
//	① **Plan 文案**（纯函数 `PlanRollbackOffline` + 过程行 `PerformRollbackWith`）：
//	   k8s ⇒ `kubectl delete -f <文件>`；helm ⇒ `helm uninstall <release> -n <ns>`；
//	   systemd 用户级 ⇒ `systemctl --user stop <unit>`；系统级 ⇒ **只给命令**（D4）。
//	② **「未确认 ⇒ 不执行」**：`RollbackOptions{}`（零值 = 默认档）时，
//	   k8s / helm / systemd 的假 runner **一次都不许调**，且过程行与 v0.56.185 逐字节相同。
//
// 反证（挖空后必红）：
//   - 把 `PlanRollbackOffline` 挖空成恒返回 nil ⇒ ①② 两组全红（没有命令、也没有文案）；
//   - 把 `appendOfflineRollback` 里 `if !opts.Confirm { return append(lines, guidance) }`
//     这行删掉 ⇒ ② 组红（未确认也跑了 runner）；
//   - 把系统级那支的 `NeedsElevation: true` 删掉 ⇒ ② 组红（代跑了提权命令）。
//
// 这一层不起真子进程：`RunSubprocess` 是假件，每次调用记进 `calls`。

import (
	"strings"
	"testing"

	"deployfix/src/internal/agent"
)

// offlineDeps 造一份回滚注入面：文件恢复 0 条（过程行干净一点），子进程全部记账。
func offlineDeps() (agent.RollbackDeps, *[]string) {
	calls := []string{}
	return agent.RollbackDeps{
		Snapshot:       agentSnapshot{lines: []string{"src/a.py"}},
		FindCompose:    func(string) *string { return nil },
		ResolveCompose: func() []string { return []string{"docker", "compose"} },
		WithFile: func(base []string, _ *string) []string {
			return append([]string{}, base...)
		},
		RunSubprocess: func(argv []string, cwd string, timeoutSeconds int) (int, string) {
			calls = append(calls, strings.Join(argv, " "))
			return 0, ""
		},
		ReadText: func(string) (string, error) { return "", errNotFound{} },
		GateEnv:  func(string) string { return "1" },
	}, &calls
}

type errNotFound struct{}

func (errNotFound) Error() string { return "No such file or directory" }

// k8s / helm / systemd 三种形态各自的完整事实（命令形状由卡点名）。
func offlineFacts() agent.RollbackFacts {
	return agent.RollbackFacts{
		K8sManifests:       []string{"/proj/k8s/deploy.yaml", "/proj/k8s/svc.yaml"},
		HelmRelease:        "web",
		HelmNamespace:      "prod",
		SystemdUserUnits:   []string{"web.service"},
		SystemdSystemUnits: []string{"agent.service"},
	}
}

// ①-a Plan 文案：三种形态各给对命令（纯函数，零执行）。
func TestPlanRollbackOfflineShapesEveryForm(t *testing.T) {
	facts := offlineFacts()
	cases := []struct {
		method string
		want   [][]string
	}{
		{"k8s", [][]string{
			{"kubectl", "delete", "-f", "/proj/k8s/deploy.yaml"},
			{"kubectl", "delete", "-f", "/proj/k8s/svc.yaml"},
		}},
		{"helm", [][]string{
			{"helm", "uninstall", "web", "-n", "prod"},
		}},
		{"systemd", [][]string{
			{"systemctl", "--user", "stop", "web.service"},
			{"systemctl", "stop", "agent.service"},
		}},
	}
	for _, item := range cases {
		t.Run(item.method, func(t *testing.T) {
			steps := agent.PlanRollbackOffline(item.method, facts)
			if len(steps) != len(item.want) {
				t.Fatalf("%s 应当有 %d 条命令，实际 %d：%+v", item.method, len(item.want), len(steps), steps)
			}
			for index, want := range item.want {
				got := strings.Join(steps[index].Argv, " ")
				if got != strings.Join(want, " ") {
					t.Errorf("%s 第 %d 条命令应当是 %q，实际 %q", item.method, index,
						strings.Join(want, " "), got)
				}
				if steps[index].What == "" {
					t.Errorf("%s 第 %d 条必须有一句人话（界面直接显示它）", item.method, index)
				}
			}
		})
	}
}

// ①-b 系统级单元**只给命令**（NeedsElevation=true），用户级不是。
func TestPlanRollbackOfflineNeverRunsElevatedUnits(t *testing.T) {
	steps := agent.PlanRollbackOffline("systemd", offlineFacts())
	if len(steps) != 2 {
		t.Fatalf("应当有 2 条（1 用户级 + 1 系统级），实际 %d：%+v", len(steps), steps)
	}
	if steps[0].NeedsElevation {
		t.Errorf("用户级单元免提权，不该标记 NeedsElevation：%+v", steps[0])
	}
	if !steps[1].NeedsElevation {
		t.Errorf("系统级单元必须标记 NeedsElevation（D4：永不代跑提权）：%+v", steps[1])
	}
}

// ①-c 空事实 ⇒ 空计划（**不编命令**）。
func TestPlanRollbackOfflineNeverGuessesWithoutFacts(t *testing.T) {
	for _, method := range []string{"k8s", "helm", "systemd"} {
		if steps := agent.PlanRollbackOffline(method, agent.RollbackFacts{}); len(steps) != 0 {
			t.Errorf("%s 没有事实时不许编命令，实际 %+v", method, steps)
		}
	}
	// 别的形态一条都不该有（compose / dockerfile / local 各有自己的分支）。
	for _, method := range []string{"compose", "dockerfile", "local", "script", "unknown"} {
		if steps := agent.PlanRollbackOffline(method, offlineFacts()); len(steps) != 0 {
			t.Errorf("%s 不该走「资源下线」这一档，实际 %+v", method, steps)
		}
	}
}

// ② 「未确认 ⇒ 不执行」：零值选项下三种形态**一次 runner 都不调**，且过程行与旧版本一致。
func TestRollbackWithoutConfirmNeverRunsTheOfflineCommands(t *testing.T) {
	guidance := map[string]string{
		"systemd": "（systemd 服务单元未自动下线——请按项目部署方式 systemctl stop <unit>）",
		"k8s":     "（k8s/helm 已下发资源未自动删除——如需清理请手动 kubectl delete / helm uninstall）",
		"helm":    "（k8s/helm 已下发资源未自动删除——如需清理请手动 kubectl delete / helm uninstall）",
	}
	for method, want := range guidance {
		t.Run(method, func(t *testing.T) {
			deps, calls := offlineDeps()
			lines, err := agent.PerformRollbackWith(deps, "/proj/sessions/s1", "/proj", method,
				agent.RollbackOptions{Facts: offlineFacts()})
			if err != nil {
				t.Fatalf("回滚不该出错：%v", err)
			}
			if len(*calls) != 0 {
				t.Fatalf("**未确认**时一次 runner 都不许调（这正是默认只给指引的判据），实际调了 %d 次：%v",
					len(*calls), *calls)
			}
			joined := strings.Join(lines, "\n")
			if !strings.Contains(joined, want) {
				t.Errorf("必须仍然是那句旧指引（逐字节同 v0.56.185）：\n%s", joined)
			}
			if strings.Contains(joined, "kubectl delete -f") || strings.Contains(joined, "helm uninstall ") {
				t.Errorf("未确认时不许把要执行的命令摆出来当成已做：\n%s", joined)
			}
		})
	}
}

// ② 老入口 PerformRollback 与零值 PerformRollbackWith **逐字节相同**（金标安全的基础）。
func TestPerformRollbackIsTheUnconfirmedVariant(t *testing.T) {
	for _, method := range []string{"compose", "dockerfile", "local", "systemd", "k8s", "helm", "script"} {
		t.Run(method, func(t *testing.T) {
			oldDeps, _ := offlineDeps()
			newDeps, _ := offlineDeps()
			oldLines, err := agent.PerformRollback(oldDeps, "/proj/sessions/s1", "/proj", method)
			if err != nil {
				t.Fatalf("老入口出错：%v", err)
			}
			newLines, err := agent.PerformRollbackWith(newDeps, "/proj/sessions/s1", "/proj", method,
				agent.RollbackOptions{})
			if err != nil {
				t.Fatalf("带选项入口出错：%v", err)
			}
			if strings.Join(oldLines, "\n") != strings.Join(newLines, "\n") {
				t.Errorf("%s：零值选项必须与老入口逐字节相同\n老：%v\n新：%v", method, oldLines, newLines)
			}
		})
	}
}

// ② 确认档**真的执行**（否则"未确认不执行"就可能是"永远不执行"的假绿）。
func TestRollbackWithConfirmRunsTheOfflineCommands(t *testing.T) {
	deps, calls := offlineDeps()
	lines, err := agent.PerformRollbackWith(deps, "/proj/sessions/s1", "/proj", "helm",
		agent.RollbackOptions{Confirm: true, Facts: offlineFacts()})
	if err != nil {
		t.Fatalf("回滚不该出错：%v", err)
	}
	if len(*calls) != 1 || (*calls)[0] != "helm uninstall web -n prod" {
		t.Fatalf("确认后应当真的跑一次 helm uninstall，实际 %d 次：%v", len(*calls), *calls)
	}
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "helm uninstall web -n prod") {
		t.Errorf("过程行要把跑过的命令写出来（用户要能核对）：\n%s", joined)
	}
}

// ② 确认档 + 系统级单元 ⇒ **只印命令，不代跑**（D4）；子进程调用次数只算用户级那一条。
func TestRollbackWithConfirmPrintsButNeverRunsElevatedUnits(t *testing.T) {
	deps, calls := offlineDeps()
	lines, err := agent.PerformRollbackWith(deps, "/proj/sessions/s1", "/proj", "systemd",
		agent.RollbackOptions{Confirm: true, Facts: offlineFacts()})
	if err != nil {
		t.Fatalf("回滚不该出错：%v", err)
	}
	if len(*calls) != 1 || (*calls)[0] != "systemctl --user stop web.service" {
		t.Fatalf("只有用户级那条能代跑，实际 %d 次：%v", len(*calls), *calls)
	}
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "systemctl stop agent.service") {
		t.Errorf("系统级那条命令必须摆出来给用户自己跑：\n%s", joined)
	}
	if !strings.Contains(joined, "需管理员") || !strings.Contains(joined, "未执行") {
		t.Errorf("系统级那条必须标「需管理员 / 未执行」（D4 的措辞）：\n%s", joined)
	}
}

// ② 确认档 + 空事实 ⇒ 明说「确认不了」，不许静默当"没有资源要收"。
func TestRollbackWithConfirmWithoutFactsSaysItCannotTell(t *testing.T) {
	deps, calls := offlineDeps()
	lines, err := agent.PerformRollbackWith(deps, "/proj/sessions/s1", "/proj", "k8s",
		agent.RollbackOptions{Confirm: true})
	if err != nil {
		t.Fatalf("回滚不该出错：%v", err)
	}
	if len(*calls) != 0 {
		t.Fatalf("没有事实就没有命令可跑，实际 %d 次：%v", len(*calls), *calls)
	}
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "确认不了") {
		t.Errorf("确认档没有事实时必须如实说「确认不了」（三态纪律）：\n%s", joined)
	}
}
