package sandbox

import "testing"

func TestInlineProgramOfSpotsTheOnTheSpotCode(t *testing.T) {
	items := []struct {
		name string
		argv []string
		want string
	}{
		{"node -e", []string{"node", "-e", "while(true){}"}, "node -e"},
		{"node --eval=", []string{"node", "--eval=require(\"x\")"}, "node --eval"},
		{"node -p", []string{"node", "-p", "1+1"}, "node -p"},
		{"python -c", []string{"python", "-c", "print(1)"}, "python -c"},
		{"python3.11 -c", []string{"python3.11", "-c", "print(1)"}, "python3.11 -c"},
		{"pwsh -Command", []string{"pwsh", "-Command", "Get-Process"}, "pwsh -command"},
		{"powershell -EncodedCommand", []string{"powershell", "-EncodedCommand", "RwBlAHQ="}, "powershell -encodedcommand"},
		{"pwsh -File -", []string{"pwsh", "-File", "-"}, "pwsh -file -"},
		{"带路径的解释器", []string{"/usr/bin/python3", "-c", "x=1"}, "python3 -c"},
	}
	for _, item := range items {
		form, code := inlineProgramOf(item.argv)
		if form != item.want {
			t.Fatalf("%s：形态应当是 %q，实际 %q", item.name, item.want, form)
		}
		if code == "" {
			t.Fatalf("%s：应当把那段代码一起取出来", item.name)
		}
	}
}

func TestInlineProgramOfIgnoresOrdinaryInvocations(t *testing.T) {
	items := []struct {
		name string
		argv []string
	}{
		{"版本查询", []string{"node", "--version"}},
		{"跑已有脚本", []string{"node", "app.js"}},
		{"python 版本", []string{"python", "-V"}},
		{"python 跑模块不是现写代码", []string{"python3", "-m", "pip", "install", "x"}},
		{"pwsh 从 stdin 之外的参数", []string{"pwsh", "-NoProfile", "-File", "build.ps1"}},
		{"不是解释器", []string{"npm", "-e", "x"}},
		{"没有开关", []string{"node"}},
		{"-- 之后不是开关", []string{"node", "--", "-e", "x"}},
	}
	for _, item := range items {
		if form, _ := inlineProgramOf(item.argv); form != "" {
			t.Fatalf("%s：不该判成内联程序，实际 %q", item.name, form)
		}
	}
}

func TestInlineProgramOfReadsThePayload(t *testing.T) {
	form, code := inlineProgramOf([]string{"python", "-c", "print(1);print(2)"})
	if form != "python -c" || code != "print(1);print(2)" {
		t.Fatalf("形态/代码取错了：%q / %q", form, code)
	}
	if !hasStatementSeparator(code) {
		t.Fatalf("两条语句应当被判成分隔符")
	}
	if hasStatementSeparator("Get-Process | Select-Object") {
		t.Fatalf("管道不算语句分隔符 —— 它是常见的只读用法")
	}
	if !hasStatementSeparator("a=1; b=2") {
		t.Fatalf("分号应当算语句分隔符")
	}
}
