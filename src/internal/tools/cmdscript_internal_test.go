package tools

import "testing"

func TestIsCmdScriptAndAsciiOnly(t *testing.T) {
	for _, path := range []string{"a.cmd", "a.CMD", "dir/b.bat", "x/y/z.BaT"} {
		if !isCmdScript(path) {
			t.Errorf("%q 是批处理却没认出来", path)
		}
	}
	for _, path := range []string{"a.sh", "a.ps1", "cmd.txt", "bat"} {
		if isCmdScript(path) {
			t.Errorf("%q 不是批处理却认成批处理了", path)
		}
	}
	if !isASCIIOnly("echo hi\r\nrem only ascii\r\n") {
		t.Errorf("纯 ASCII 判错了")
	}
	if isASCIIOnly("rem 中文注释\r\n") {
		t.Errorf("带中文却当成纯 ASCII —— 提示就永远不会出现")
	}
}
