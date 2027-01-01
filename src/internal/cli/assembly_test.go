package cli_test

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"deployfix/src/internal/cli"
)

func systemForTest(t *testing.T) cli.Deps {
	t.Helper()
	home := t.TempDir()
	return cli.System(cli.SystemOptions{
		Version:    "9.9.9-test",
		ProgName:   "cli_test",
		Home:       home,
		ConfigFile: filepath.Join(home, "config.toml"),
		Environ:    func(string) string { return "" },
		Stdout:     os.Stdout,
		Stderr:     os.Stderr,
	})
}

func TestSystemHasEveryInjectionPoint(t *testing.T) {
	system := systemForTest(t)
	points := cli.InjectionPoints()
	if len(points) != cli.InjectionPointCount() {
		t.Fatalf("注入点个数变了：清单 %d 条、包自报 %d 个", len(points), cli.InjectionPointCount())
	}
	for _, point := range points {
		if point.Missing(system) {
			t.Errorf("生产装配漏了注入点：%s", point.Name)
		}
	}
}

func TestInjectionPointTableCoversEveryFuncField(t *testing.T) {
	typ := reflect.TypeOf(cli.Deps{})
	funcFields := []string{}
	for index := 0; index < typ.NumField(); index++ {
		field := typ.Field(index)
		if field.Type.Kind() == reflect.Func {
			funcFields = append(funcFields, field.Name)
		}
	}
	if len(funcFields) == 0 {
		t.Fatal("`Deps` 一个函数字段都没数到（reflect 用错了？这条守卫会假绿）")
	}
	points := cli.InjectionPoints()
	if len(points) != len(funcFields) {
		t.Fatalf("`Deps` 有 %d 个钩子、注入点清单只有 %d 条（加了钩子必须登记清单）",
			len(funcFields), len(points))
	}
	if len(points) != cli.InjectionPointCount() {
		t.Fatalf("清单 %d 条、包自报 %d 个", len(points), cli.InjectionPointCount())
	}
	known := map[string]bool{}
	for _, point := range points {
		if point.Name == "" || point.Missing == nil || point.Drop == nil {
			t.Errorf("清单里有空条目（名字 / Missing / Drop 缺一不可）：%q", point.Name)
			continue
		}
		known[point.Name] = true
	}
	for _, name := range funcFields {
		if !known[name] {
			t.Errorf("`Deps` 的钩子 %s 不在注入点清单里（= 没人 `Require()` 它，装配漏了也不会有人喊）", name)
		}
	}
}

func TestRequireNamesEveryMissingPoint(t *testing.T) {
	base := systemForTest(t)
	points := cli.InjectionPoints()
	if len(points) != cli.InjectionPointCount() {
		t.Fatalf("逐项 drop 的条数（%d）与 InjectionPointCount（%d）不一致",
			len(points), cli.InjectionPointCount())
	}
	for _, point := range points {
		func() {
			broken := base
			point.Drop(&broken)
			defer func() {
				recovered := recover()
				if recovered == nil {
					t.Errorf("drop %s 之后 Require() 没有 panic（= 假判据的入口）", point.Name)
					return
				}
				message := ""
				if err, ok := recovered.(error); ok {
					message = err.Error()
				} else {
					message, _ = recovered.(string)
				}
				if !strings.Contains(message, point.Name) {
					t.Errorf("drop %s 的 panic 没有点名它：%s", point.Name, message)
				}
			}()
			broken.Require()
		}()
	}
}

func TestSystemPanicsOnMissingMachineFacts(t *testing.T) {
	base := cli.SystemOptions{
		Version: "9.9.9-test", ProgName: "cli_test", Home: "/tmp/x",
		ConfigFile: "/tmp/x/config.toml", Environ: func(string) string { return "" },
		Stdout: os.Stdout, Stderr: os.Stderr,
	}
	cases := []struct {
		name   string
		mutate func(o *cli.SystemOptions)
	}{
		{"Version", func(o *cli.SystemOptions) { o.Version = "" }},
		{"ProgName", func(o *cli.SystemOptions) { o.ProgName = "" }},
		{"Home", func(o *cli.SystemOptions) { o.Home = "" }},
		{"ConfigFile", func(o *cli.SystemOptions) { o.ConfigFile = "" }},
		{"Environ", func(o *cli.SystemOptions) { o.Environ = nil }},
		{"Stdout", func(o *cli.SystemOptions) { o.Stdout = nil }},
		{"Stderr", func(o *cli.SystemOptions) { o.Stderr = nil }},
	}
	for _, item := range cases {
		func() {
			opts := base
			item.mutate(&opts)
			defer func() {
				if recover() == nil {
					t.Errorf("System 缺 %s 时没有 panic（静默兜底 = 假装配）", item.name)
				}
			}()
			cli.System(opts)
		}()
	}
}

func TestLayerOwnsNoPrimitive(t *testing.T) {
	forbidden := []string{
		`"os/exec"`, `"net"`, `"net/http"`, `"syscall"`, `"os"`,
		`"io/ioutil"`, `"crypto/tls"`, `"golang.org/x/net`,
	}
	dir := filepath.Dir(sourceFile(t))
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读包目录失败：%v", err)
	}
	checked := 0
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		if name == "rich.go" || name == "cellwidth_table.go" {
			// 渲染引擎允许用标准库的文本/数学包，但同样不许碰原语。
		}
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("读 %s 失败：%v", name, err)
		}
		checked++
		text := string(data)
		for _, needle := range forbidden {
			if strings.Contains(text, needle) {
				t.Errorf("%s 里出现了被禁的 import %s —— 这一层不许持有机器原语"+
					"（走 `Deps` 的注入点；真要新增原语就必须同时登记一道闸门）", name, needle)
			}
		}
	}
	if checked < 5 {
		t.Fatalf("只扫到 %d 个生产文件（路径推算错了？这条守卫会假绿）", checked)
	}
}

// sourceFile 返回本测试文件的路径（用它推算包目录）。
func sourceFile(t *testing.T) string {
	t.Helper()
	// `go test` 的工作目录就是包目录。
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("取工作目录失败：%v", err)
	}
	return filepath.Join(wd, "assembly_test.go")
}
