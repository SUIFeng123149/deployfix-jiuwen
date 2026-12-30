package cli_test

// v0.56.158（CURRENT.md 下一轮候选 ② 部署后守望 · A 档）：up 的收尾体检。
//
// 钉的是行为契约，不是排版：
//   - 部署成功 ⇒ 先写清单（Init=true），再按清单验一遍，并告诉用户以后怎么自查；
//   - 体检没过 ⇒ 退出码翻成非 0（up 承诺的是「成功部署并运行」，服务刚起来就死不能报 0）；
//   - 查不动（清单写不下去 / 跑不起来）⇒ 如实说，但**不**翻退出码（查不动 ≠ 查出来是坏的）；
//   - 部署本身失败 ⇒ 一个字都不体检（不能用体检掩盖部署失败）；
//   - 排障（diagnose）⇒ 不留清单（那是部署的收尾，不是排障的副作用）。
//
// 未覆盖：真去 intake 项目再跑探针 —— 那是 internal/checker 自己的金标域（46 例）。

import (
	"errors"
	"strings"
	"testing"

	"deployfix/src/internal/checker"
	"deployfix/src/internal/cli"
)

func TestUpLeavesAHealthCheckAfterASuccessfulDeploy(t *testing.T) {
	deps, rec := upDeps(t)
	var calls []checker.CommandOptions
	deps.CheckRun = func(opts checker.CommandOptions) (checker.CommandResult, error) {
		rec.note("CheckRun")
		calls = append(calls, opts)
		if opts.Init {
			return checker.CommandResult{
				Mode:     "init",
				Messages: []string{"✓ 已生成 /tmp/proj/deployfix-check.yml"},
			}, nil
		}
		return checker.CommandResult{
			Mode:     "run",
			Messages: []string{"compose: 1 个服务在跑", "\n✓ 检查通过"},
		}, nil
	}

	code, out, _ := runCommandForTest(t, deps, "up", "/tmp/proj")
	if code != cli.ExitOK {
		t.Fatalf("退出码 %d（体检通过就该 0）：%q", code, out)
	}
	if len(calls) != 2 {
		t.Fatalf("体检该问两次（先写清单、再按清单验一遍），实际 %d 次", len(calls))
	}
	if !calls[0].Init {
		t.Error("第一次必须 --init：没有清单就验，等于验了个空")
	}
	if calls[1].Init {
		t.Error("第二次不该再生成一遍清单（会覆盖用户改过的探针）")
	}
	for i, call := range calls {
		if call.Location != "/tmp/proj" {
			t.Errorf("第 %d 次体检的位置是 %q —— 该按落地后的项目根查，不是原始参数", i+1, call.Location)
		}
	}
	for _, want := range []string{
		"收尾体检",
		"✓ 已生成 /tmp/proj/deployfix-check.yml",
		"✓ 检查通过",
		"以后随时自查：deployfix check /tmp/proj",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("输出里缺少 %q：%q", want, out)
		}
	}
}

func TestUpFailsLoudlyWhenThePostDeployCheckFails(t *testing.T) {
	deps, rec := upDeps(t)
	deps.CheckRun = func(opts checker.CommandOptions) (checker.CommandResult, error) {
		rec.note("CheckRun")
		if opts.Init {
			return checker.CommandResult{Mode: "init", Messages: []string{"✓ 已生成 x"}}, nil
		}
		return checker.CommandResult{
			Mode:     "run",
			Messages: []string{"port 18099: 期望 OPEN，实际 CLOSED", "\n✗ 检查未通过"},
			ExitCode: 1,
		}, nil
	}

	code, out, _ := runCommandForTest(t, deps, "up", "/tmp/proj")
	if code != cli.ExitBusiness {
		t.Fatalf("体检没过就该非 0（实际 %d）：%q", code, out)
	}
	if !strings.Contains(out, "✗ 检查未通过") {
		t.Errorf("没过那几行要原样打出来：%q", out)
	}
	if strings.Contains(out, "以后随时自查") {
		t.Error("体检都没过，别再教用户「以后随时自查」—— 它现在是坏的")
	}
}

func TestUpKeepsGoingWhenTheCheckCannotRun(t *testing.T) {
	deps, rec := upDeps(t)
	deps.CheckRun = func(checker.CommandOptions) (checker.CommandResult, error) {
		rec.note("CheckRun")
		return checker.CommandResult{}, errors.New("写盘闸门关着（DEPLOYFIX_CHECKER_ALLOW_WRITE=1）")
	}

	code, out, _ := runCommandForTest(t, deps, "up", "/tmp/proj")
	if code != cli.ExitOK {
		t.Fatalf("查不动 ≠ 查出来是坏的：退出码不该被改（实际 %d）：%q", code, out)
	}
	if !strings.Contains(out, "⚠ 没能留下体检清单") {
		t.Errorf("没留下清单要如实说：%q", out)
	}
	if strings.Contains(out, "✓ 检查通过") {
		t.Error("一个字都没查，不许出现「检查通过」")
	}
}

func TestUpSkipsTheHealthCheckWhenTheSessionFailed(t *testing.T) {
	deps, rec := upDeps(t)
	deps.AgentSessionRun = func(cli.AgentSessionRunOptions) int {
		rec.note("AgentSessionRun")
		return cli.ExitBusiness
	}

	code, _, _ := runCommandForTest(t, deps, "up", "/tmp/proj")
	if code != cli.ExitBusiness {
		t.Fatalf("退出码 %d（该沿用会话的失败）", code)
	}
	if rec.has("CheckRun") {
		t.Error("部署本身都没成功，谈什么「部署完再验一遍」")
	}
}

func TestDiagnoseDoesNotLeaveAHealthCheck(t *testing.T) {
	deps, rec := diagnoseDeps(t, "compose")
	deps.CheckRun = func(checker.CommandOptions) (checker.CommandResult, error) {
		rec.note("CheckRun")
		return checker.CommandResult{}, nil
	}

	code, out, _ := runCommandForTest(t, deps, "diagnose", "/tmp/proj")
	if code != cli.ExitOK {
		t.Fatalf("退出码 %d：%q", code, out)
	}
	if rec.has("CheckRun") {
		t.Error("排障不是部署：不该顺手往人家项目里留体检清单")
	}
}

// TestUpForwardsTheDeclaredPortIntoTheHealthCheck 钉「`up --port` 那个端口要进收尾体检」。
//
// 缺陷 1（2026-12-18）：两档（agent / direct）都走 `check --init` + 执行，而 `check` 会
// **重新** `PrepareProject` —— 从磁盘推出来的画像里没有用户声明的那个端口。不递进去，
// 清单就只剩「无自动探针」占位 ⇒ 服务真的起来了却判失败。
func TestUpForwardsTheDeclaredPortIntoTheHealthCheck(t *testing.T) {
	deps, rec := upDeps(t)
	seen := []checker.CommandOptions{}
	deps.CheckRun = func(opts checker.CommandOptions) (checker.CommandResult, error) {
		rec.note("CheckRun")
		seen = append(seen, opts)
		return checker.CommandResult{Mode: "init", Messages: []string{"✓ 已生成 x"}}, nil
	}

	code, out, _ := runCommandForTest(t, deps, "up", "/tmp/proj", "--port", "18095")
	if code != cli.ExitOK {
		t.Fatalf("退出码 %d：%q", code, out)
	}
	if len(seen) != 2 {
		t.Fatalf("体检该问两次（先写清单、再按清单验一遍），实际 %d 次", len(seen))
	}
	if seen[0].Port != 18095 {
		t.Errorf("--init 那一趟没带上用户端口（清单里会只剩占位探针）：%+v", seen[0])
	}
	if seen[1].Port != 0 {
		t.Errorf("跑检查那一趟不该再带 Port（清单已经写好，带上是第二份口径）：%+v", seen[1])
	}
}
