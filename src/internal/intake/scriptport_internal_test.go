package intake

import (
	"os"
	"path/filepath"
	"testing"

	"deployfix/src/internal/models"
)

func TestScriptHealthTargetIsAddedOnlyOnce(t *testing.T) {
	root := t.TempDir()
	script := filepath.Join(root, "start.sh")
	body := "#!/bin/sh\nexec python3 app.py --port 18099\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatalf("写不出测试脚本：%v", err)
	}
	deps := System(SystemOptions{GateEnv: func(string) string { return "" }})
	profile, err := deps.PrepareProject(root, nil)
	if err != nil {
		t.Fatalf("接入失败：%v", err)
	}
	if profile.DeployMethod != "script" {
		t.Fatalf("这个目录该判成 script，实际是 %q", profile.DeployMethod)
	}
	ports := []int{}
	for _, target := range profile.HealthTargets {
		if target.ComposeService != nil && *target.ComposeService == "script" && target.Port != nil {
			ports = append(ports, *target.Port)
		}
	}
	if len(ports) != 1 || ports[0] != 18099 {
		t.Fatalf("script 健康目标应当恰好一条 18099，实际 %v（两处追加会变成两条一模一样的）", ports)
	}
}

func TestFallbackPortTargetCarriesTheRealMethod(t *testing.T) {
	root := t.TempDir()
	units := filepath.Join(root, "systemd")
	if err := os.MkdirAll(units, 0o755); err != nil {
		t.Fatalf("建不出目录：%v", err)
	}
	unit := "[Unit]\nDescription=demo\n[Service]\nExecStart=/usr/bin/env true\n"
	if err := os.WriteFile(filepath.Join(units, "app.service"), []byte(unit), 0o644); err != nil {
		t.Fatalf("写不出单元文件：%v", err)
	}
	body := "#!/bin/sh\nexec python3 app.py --port 9100\n"
	if err := os.WriteFile(filepath.Join(units, "run.sh"), []byte(body), 0o755); err != nil {
		t.Fatalf("写不出启动脚本：%v", err)
	}
	deps := System(SystemOptions{GateEnv: func(string) string { return "" }})
	profile, err := deps.PrepareProject(root, nil)
	if err != nil {
		t.Fatalf("接入失败：%v", err)
	}
	if profile.DeployMethod != "systemd" {
		t.Fatalf("这个目录该判成 systemd，实际是 %q", profile.DeployMethod)
	}
	labels := []string{}
	for _, target := range profile.HealthTargets {
		if target.Port == nil || *target.Port != 9100 {
			continue
		}
		label := "None"
		if target.ComposeService != nil {
			label = *target.ComposeService
		}
		labels = append(labels, label)
	}
	if len(labels) != 1 || labels[0] != "systemd" {
		t.Fatalf("回退出来的 9100 应当恰好一条、标签 systemd，实际 %v", labels)
	}
}

func TestHasTargetPortMatchesThePortOnly(t *testing.T) {
	port := func(number int) *int { return &number }
	service := func(name string) *string { return &name }
	targets := []models.HealthTarget{
		{Port: port(8080), ComposeService: service("web")},
		{Port: port(9090), ComposeService: service("systemd")},
		{Port: nil, ComposeService: service("script")},
	}
	for _, testCase := range []struct {
		name string
		port int
		want bool
	}{
		{"已有 8080（标签是 web）", 8080, true},
		{"已有 9090（那是 systemd 单元）", 9090, true},
		{"端口为空的记录不算数", 0, false},
		{"根本没有这个端口", 18099, false},
	} {
		if got := hasTargetPort(targets, testCase.port); got != testCase.want {
			t.Errorf("%s：hasTargetPort = %v，想要 %v", testCase.name, got, testCase.want)
		}
	}
}

// addDerivedPort 是端口推导的唯一出口：同一个端口只留一条，标签按实际形态写。
func TestAddDerivedPortKeepsOneEntryPerPort(t *testing.T) {
	port := func(number int) *int { return &number }
	service := func(name string) *string { return &name }
	targets := []models.HealthTarget{{Port: port(8080), ComposeService: service("web")}}
	// 端口为空的推导等于「推不出来」，不加。
	if got := addDerivedPort(targets, nil, "script"); len(got) != 1 {
		t.Fatalf("端口推不出来就不该加，实际 %d 条", len(got))
	}
	// 同端口再来一次（哪怕标签不同）也不加：那是同一个监听点。
	if got := addDerivedPort(targets, port(8080), "local"); len(got) != 1 {
		t.Fatalf("同一个端口不该记两条（标签不同也一样），实际 %d 条", len(got))
	}
	// 新端口才加，标签照实际形态写。
	got := addDerivedPort(targets, port(9100), "systemd")
	if len(got) != 2 {
		t.Fatalf("新端口应当加一条，实际 %d 条", len(got))
	}
	if got[1].ComposeService == nil || *got[1].ComposeService != "systemd" {
		t.Fatalf("标签应当按实际形态写 systemd，实际 %v", got[1].ComposeService)
	}
}
