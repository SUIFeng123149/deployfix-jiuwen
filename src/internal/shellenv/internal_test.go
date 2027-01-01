package shellenv

import (
	"errors"
	"testing"
)

func TestShlexSplitPosixSemantics(t *testing.T) {
	cases := []struct {
		text string
		want []string
	}{
		{"", []string{}},
		{"   ", []string{}},
		{"a b", []string{"a", "b"}},
		{"a  \t b\nc", []string{"a", "b", "c"}},
		{"a 'b c' \"d e\" f", []string{"a", "b c", "d e", "f"}},
		{"a\"b\"c", []string{"abc"}}, // 引号只是"切词标记"，不进 token
		{"a''b", []string{"ab"}},     // 空引号夹在词里不产生空 token
		{"a '' b", []string{"a", "", "b"}},
		{"''", []string{""}},
		{"a\\ b", []string{"a b"}},
		{"\"a\\\"b\"", []string{`a"b`}},
		{"\"a\\nb\"", []string{`a\nb`}},
		{"a # b", []string{"a", "#", "b"}}, // comments=False
		{"中文 参数", []string{"中文", "参数"}},
	}
	for _, c := range cases {
		got, err := shlexSplit(c.text, true)
		if err != nil {
			t.Errorf("shlexSplit(%q) 报错：%v", c.text, err)
			continue
		}
		if len(got) != len(c.want) {
			t.Errorf("shlexSplit(%q)=%q，want %q", c.text, got, c.want)
			continue
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("shlexSplit(%q)=%q，want %q", c.text, got, c.want)
				break
			}
		}
	}
}

func TestShlexSplitPosixErrors(t *testing.T) {
	if _, err := shlexSplit(`a "b`, true); !errors.Is(err, ErrNoClosingQuotation) {
		t.Errorf("未闭合引号应报 ErrNoClosingQuotation，得到 %v", err)
	}
	if _, err := shlexSplit(`a b\`, true); !errors.Is(err, ErrNoEscapedCharacter) {
		t.Errorf("结尾反斜杠应报 ErrNoEscapedCharacter，得到 %v", err)
	}
}

func TestShlexSplitNonPosixKeepsBackslashes(t *testing.T) {
	got, err := shlexSplit(`dir C:\PROGRA~1\Java\jdk-21\bin`, false)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(got) != 2 || got[0] != "dir" || got[1] != `C:\PROGRA~1\Java\jdk-21\bin` {
		t.Fatalf("非 POSIX 切词把反斜杠吃掉了：%q", got)
	}
	// 结尾反斜杠在非 POSIX 下不报错（与 POSIX 不同）
	if _, err := shlexSplit(`a b\`, false); err != nil {
		t.Errorf("非 POSIX 下结尾反斜杠不该报错：%v", err)
	}
}

func TestPySuffixMatchesPathlib(t *testing.T) {
	cases := map[string]string{
		"deploy.ps1": ".ps1", "a.b.c": ".c", ".ps1": "", ".bashrc": "", "a.": "",
		"run": "", "/tmp/x/deploy.sh": ".sh", `C:\x\deploy.ps1`: ".ps1",
	}
	for path, want := range cases {
		if got := pySuffix(path); got != want {
			t.Errorf("pySuffix(%q)=%q，want %q", path, got, want)
		}
	}
}

func TestLooksLikePSErrorBoundaries(t *testing.T) {
	if !LooksLikePSError("+ CategoryInfo          : ObjectNotFound: (C:\\nope:String) []") {
		t.Error("CategoryInfo 那一行必须被判成 PowerSHell 报错")
	}
	if LooksLikePSError("错误CategoryInfo 不是词边界（中文是词字符）") {
		t.Error("Python 的 \\b 是 Unicode 语义：中文紧邻时不该命中")
	}
	if !LooksLikePSError("mvn : 'mvn' is not recognized as the name of a cmdlet") {
		t.Error("cmdlet 未识别必须命中")
	}
	if LooksLikePSError("BUILD SUCCESS") {
		t.Error("正常输出不该命中")
	}
}
