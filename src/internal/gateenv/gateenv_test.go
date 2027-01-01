package gateenv

import "testing"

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

func TestOnWithNilGetenvIsClosed(t *testing.T) {
	if On(nil, "DEPLOYFIX_ANY_ALLOW_ANY") {
		t.Fatal("getenv == nil 时必须当关着")
	}
}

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
