package cli

import (
	"errors"
	"os"
	"strings"
	"testing"
)

func TestDemoLocationAsksTheInjectedHook(t *testing.T) {
	var asked []string
	deps := Deps{DemoProject: func(location string) (string, error) {
		asked = append(asked, location)
		return "/data/demo/mini-api", nil
	}}
	got, ok := demoLocation(deps, "demo")
	if !ok || got != "/data/demo/mini-api" {
		t.Fatalf("该把路径换成落好的样例目录，实际 %q / %v", got, ok)
	}
	if len(asked) != 1 || asked[0] != "demo" {
		t.Fatalf("钩子该收到原始位置参数，实际 %v", asked)
	}
}

func TestDemoLocationLeavesOrdinaryPathsAlone(t *testing.T) {
	var asked []string
	deps := Deps{DemoProject: func(location string) (string, error) {
		asked = append(asked, location)
		return "", nil // 「不是样例关键词」= 原样当路径
	}}
	got, ok := demoLocation(deps, "/srv/app")
	if ok || got != "" {
		t.Fatalf("普通路径必须原样透传，实际 %q / %v", got, ok)
	}
	if len(asked) != 1 {
		t.Fatalf("钩子该被问一次，实际 %v", asked)
	}
}

func TestDemoLocationStaysQuietWhenItCannotHelp(t *testing.T) {
	cases := []struct {
		name     string
		location string
		hook     func(string) (string, error)
	}{
		{"空参数不问钩子", "", func(string) (string, error) { t.Fatal("空参数不该问钩子"); return "", nil }},
		{"没接钩子（假件/验收）", "demo", nil},
		{"落地失败就把错误留给接入层", "demo", func(string) (string, error) { return "", errors.New("磁盘满了") }},
		{"钩子回空串", "demo", func(string) (string, error) { return "", nil }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := demoLocation(Deps{DemoProject: c.hook}, c.location)
			if ok || got != "" {
				t.Fatalf("该原样当路径处理，实际 %q / %v", got, ok)
			}
		})
	}
}

// `up demo` 的解析必须发生在 **`runDiagnose` 之前**：先落地样例，再走正常接入。
// 落在 `runDiagnose` 里的话，`diagnose demo` 也会顺手往数据目录写文件 —— 那是另一条命令的语义。
func TestCommandUpResolvesTheSampleBeforeIntake(t *testing.T) {
	body, err := os.ReadFile("run_diagnose.go")
	if err != nil {
		t.Fatalf("读 run_diagnose.go 失败：%v", err)
	}
	// 只看 commandUp 那一段：文件里 diagnose 也调 runDiagnose，全局找下标会认错行。
	start := strings.Index(string(body), "func commandUp(")
	if start < 0 {
		t.Fatalf("找不到 func commandUp —— 守卫失效")
	}
	section := string(body)[start:]
	if end := strings.Index(section, "\nfunc "); end >= 0 {
		section = section[:end]
	}
	call := strings.Index(section, "demoLocation(deps, location)")
	if call < 0 {
		t.Fatalf("commandUp 没调用 demoLocation —— 代码写了没人走")
	}
	intake := strings.Index(section, "runDiagnose(deps, runDiagnoseRequest{")
	if intake < 0 {
		t.Fatalf("commandUp 里找不到 runDiagnose 调用点，守卫失效")
	}
	if call > intake {
		t.Fatalf("样例解析必须发生在接入之前")
	}
}
