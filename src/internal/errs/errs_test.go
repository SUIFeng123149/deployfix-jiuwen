package errs_test

import (
	"strings"
	"testing"

	"deployfix/src/internal/errs"
)

// 金标覆盖"参考实现观测到的行为"；这里把两条**Python 语义**单独钉住（最容易在 Go 里写错的地方）。

func TestWordBoundaryIsUnicodeAware(t *testing.T) {
	// Python 的 `\b` 认为中文也是词字符 → 中国字旁边的 hex **不是**词边界，不该被占位。
	if got := errs.Normalize("错误abc12345678 结束"); got != "错误abc12345678 结束" {
		t.Fatalf("中文相邻的 hex 被误吃掉了：%q", got)
	}
	// 而空格旁边是真词边界 → 该吃
	if got := errs.Normalize("commit deadbeefcafe 结束"); got != "commit HEX 结束" {
		t.Fatalf("空格相邻的 hex 应当被占位：%q", got)
	}
	// 串首/串尾也算边界
	if got := errs.Normalize("deadbeefcafe"); got != "HEX" {
		t.Fatalf("整串就是一个 hex 时应当占位：%q", got)
	}
}

func TestPathMaskEatsChinesePathEntirely(t *testing.T) {
	// Python 的 `\w` 是 Unicode 语义：中文路径要整段吃掉（Go 的 ASCII \w 只会吃一半）
	if got := errs.Normalize("无法打开 /home/用户/项目/主文件.py"); got != "无法打开 PATH" {
		t.Fatalf("中文路径没被整段占位：%q", got)
	}
	if got := errs.Normalize("missing .\\target\\app.jar"); got != "missing WINPATH" {
		t.Fatalf("相对 Windows 路径没被占位：%q", got)
	}
	if got := errs.Normalize("denied \\\\server\\share\\file.txt"); got != "denied WINPATH" {
		t.Fatalf("UNC 路径没被占位：%q", got)
	}
}

func TestNormalizeStripsAnsiAndCollapsesWhitespace(t *testing.T) {
	got := errs.Normalize("\x1b[31mERROR\x1b[0m:  a\t\tb   c\n\n\n\n\nd")
	want := "ERROR: a b c\n\nd"
	if got != want {
		t.Fatalf("归一化结果 %q，期望 %q", got, want)
	}
	if errs.Normalize("") != "" {
		t.Fatal("空输入应当回空串")
	}
}

func TestFindErrorLinesTruncatesByRunes(t *testing.T) {
	lines := errs.FindErrorLines("error "+strings.Repeat("长", 400), 5)
	if len(lines) != 1 {
		t.Fatalf("应当命中 1 行，拿到 %d", len(lines))
	}
	if got := len([]rune(lines[0])); got != 300 {
		t.Fatalf("长行应当按**字符**截到 300，拿到 %d 字（%d 字节）", got, len(lines[0]))
	}
	if lines := errs.FindErrorLines("all good", 5); len(lines) != 0 {
		t.Fatalf("没有错误行时应当回空：%v", lines)
	}
}

func TestSignaturesAreStableAndHashedInTenHex(t *testing.T) {
	first := errs.ExtractSignature("npm ERR! code ERESOLVE\nnpm ERR! could not resolve dependency tree")
	second := errs.ExtractSignature("npm ERR! code ERESOLVE\nnpm ERR! could not resolve dependency tree")
	if first.SigHash != second.SigHash {
		t.Fatal("同一输入两次签名不一致（哈希必须确定）")
	}
	if len(first.SigHash) != 10 {
		t.Fatalf("sig_hash 应当是 10 位 hex，拿到 %q", first.SigHash)
	}
	if first.Kind != "structured" {
		t.Fatalf("这条应当走结构化签名，拿到 %q", first.Kind)
	}
	// 结构化签名**五个键都要在**（Python 的 setdefault(None)）
	for _, key := range []string{"module", "code", "exception", "msg_head", "exit_code"} {
		if _, ok := first.Structured[key]; !ok {
			t.Errorf("structured 少了键 %q：%v", key, first.Structured)
		}
	}
}

func TestSignatureExitZeroIsFalsy(t *testing.T) {
	// Python 的 `if v` 把 exit_code=0 当假值 → 不进 sig_head；五个字段全 None/0 时
	// sig_head 是空串，哈希等于 sha1("")[:10]。
	sig := errs.ExtractSignature("build finished [exit=0]")
	if sig.Kind != "structured" {
		t.Fatalf("应当仍算结构化（EXIT_RE 命中了），拿到 %q", sig.Kind)
	}
	if sig.SigHash != "da39a3ee5e" {
		t.Fatalf("exit=0 应当被当假值丢掉（sha1(\"\")[:10]），拿到 %q", sig.SigHash)
	}
}

func TestTextFingerprintIgnoresShortTokensAndOrder(t *testing.T) {
	a := errs.ExtractSignature("weird failure without any code or module")
	b := errs.ExtractSignature("module or code any without failure weird")
	if a.Kind != "text" || b.Kind != "text" {
		t.Fatalf("两条都应当走文本指纹：%s / %s", a.Kind, b.Kind)
	}
	if a.SigHash != b.SigHash {
		t.Fatalf("token 集合相同（顺序不同）应当同哈希：%s vs %s", a.SigHash, b.SigHash)
	}
	// 长度 ≤2 的 token 被丢掉（ab/中文 都是 2 字符）
	if a.SigHash == "" {
		t.Fatal("哈希不该为空")
	}
}

func TestRawTextTruncatedByRunes(t *testing.T) {
	sig := errs.ExtractSignature("Error: " + strings.Repeat("长", 600))
	if got := len([]rune(sig.RawText)); got != 500 {
		t.Fatalf("raw_text 应当按字符截到 500，拿到 %d", got)
	}
}

func TestMsgHeadShorterThanFourIsDropped(t *testing.T) {
	sig := errs.ExtractSignature("Error: ab")
	if sig.Kind != "text" {
		t.Fatalf("msg_head ≤3 时应当退到文本指纹，拿到 %q（structured=%v）", sig.Kind, sig.Structured)
	}
}
