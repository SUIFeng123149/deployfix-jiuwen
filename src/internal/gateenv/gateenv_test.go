package gateenv

import "testing"

// TestOnAcceptsTheWholeFamily 钉住「哪些写法算开」—— 全树只有这一个口径。
func TestOnAcceptsTheWholeFamily(t *testing.T) {
	open := []string{"1", "true", "TRUE", "True", "yes", "YES", "on", "ON", " on ", "\ttrue\n"}
	for _, raw := range open {
		getenv := func(string) string { return raw }
		if !On(getenv, "X") {
			t.Errorf("%q 应当算开", raw)
		}
	}
	closed := []string{"", "0", "false", "no", "off", "2", "enabled", "y", "true1"}
	for _, raw := range closed {
		getenv := func(string) string { return raw }
		if On(getenv, "X") {
			t.Errorf("%q 应当算关着", raw)
		}
	}
}

// TestOnWithNilGetenvIsClosed 钉住 nil 的语义：**读不到就当关着**，绝不 panic。
//
// 收敛前这一档有 4 种行为（false / os.Getenv / defaultGetenv / panic），
// 其中 6 份会 panic —— 那是「靠装配纪律活着」。
func TestOnWithNilGetenvIsClosed(t *testing.T) {
	if On(nil, "DEPLOYFIX_ANY_ALLOW_ANY") {
		t.Fatal("getenv == nil 时必须当关着")
	}
}

// TestResolveFallsBackToOSGetenv 钉住构造函数那一层：nil → os.Getenv（而不是 nil）。
func TestResolveFallsBackToOSGetenv(t *testing.T) {
	t.Setenv("DEPLOYFIX_GATEENV_PROBE", "on")
	if !On(Resolve(nil), "DEPLOYFIX_GATEENV_PROBE") {
		t.Fatal("Resolve(nil) 必须回 os.Getenv，读到 on 就算开")
	}
	custom := func(string) string { return "1" }
	if !On(Resolve(custom), "whatever") {
		t.Fatal("Resolve 不许覆盖调用方给的 getenv")
	}
}
