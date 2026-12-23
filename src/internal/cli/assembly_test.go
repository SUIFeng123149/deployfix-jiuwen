package cli_test

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"deployfix/src/internal/cli"
)

// 装配守卫（每条注入点两遍：全接上 + 少一个必须点名 panic）。
//
// 一个注入点没接上就是**假判据**（缺一个原语 = 那一步悄悄不做，而调用方以为做了），
// 所以这里既钉"全接上"，也钉"少一个必须点名 panic"。
//
// ⚠ **值类型装箱进 `any` 之后不等于 nil** —— 判空走的是清单里每一格的 `Missing`
// （在 `Deps` 的**具体函数字段**上直接判 `== nil`），不许走 `any` 中转（转过的 nil
// 判不出来，守卫会退化成永远绿的摆设；docs §10.4 第 69 条，能力表那批踩过）。
//
// ⚠ 这里**不再自己列清单**：逐项条目来自 `cli.InjectionPoints()`（包里的唯一一份，
// 真机验收 `acceptance/32` ① 消费同一份）。原来单测两张表 + 验收两张表 + `Require()`
// 一共三份 ⇒ 其中验收那两份停在 9 项而包已 15 项，红了很久没人看见（验收不在
// `verify_remote.sh` 里）。清单"自己的锚"是 `TestInjectionPointTableCoversEveryFuncField`
// （按 `Deps` 的函数字段现算）。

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

// TestSystemHasEveryInjectionPoint 生产装配逐项非 nil，且清单与包自报的个数一致。
//
// 逐项清单**不再由本测试自己列** —— 它消费 `cli.InjectionPoints()`（包里的**唯一一份**
// 清单；真机验收 `acceptance/32` ① 消费同一份）。这样"又造出第三份清单"这件事不可能发生。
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

// TestInjectionPointTableCoversEveryFuncField 是**清单自己的锚**（`reflect` 按结构现算）。
//
// 为什么需要它：清单改成"一份来源"之后，单测与真机验收都从 `InjectionPoints()` 拿条目，
// 于是"谁把某个钩子从清单里删掉"就没人看得见了（`len(清单) == 自报数` 两边一起改就一起绿）。
// 所以这里**不看清单**，而是数 `Deps` 的**函数字段**（`Deps` 就是注入面的规格），三条对齐：
// 函数字段数 == 清单条数 == `InjectionPointCount()`；且清单里的名字必须**逐字**等于字段名
// （`Require()` 的 panic 文案、验收报表、真机日志都靠这个字）。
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

// TestRequireNamesEveryMissingPoint 逐项 drop → 必须 panic 且**点名那一个**（走唯一清单的 Drop）。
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

// TestSystemPanicsOnMissingMachineFacts 机器事实（版本 / prog 名 / 数据目录 / 环境 / 输出流）
// 缺一个都必须**当场 panic** —— 不许静默兜底成"某个默认值"。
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

// TestLayerOwnsNoPrimitive 是**源码守卫**：这一层一个机器原语都不许持有。
//
// 判据来自本轮的"闸门挂在生产原语上"纪律的反面 —— 这一层**没有原语**，所以也
// **不新增闸门**：所有"读机器 / 写机器 / 起子进程 / 出网"都经 `Deps` 的钩子进来，
// 生产装配（`system.go`）只调用已经迁完、闸门已经在原语上的包。
//
// 一旦有人在 `internal/cli` 里直接 `os/exec` / `net` / `syscall`（或直接写盘），
// 这条守卫当场变红 —— 那时要么走注入点，要么**明确**在 docs 里登记新闸门。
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
