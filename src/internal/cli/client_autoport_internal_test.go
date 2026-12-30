package cli

import (
	"errors"
	"testing"

	"deployfix/src/internal/engine"
)

func TestClientStartWithPortsSkipsReservedAndBusyPorts(t *testing.T) {
	probed := []int{}
	selected := 0
	info, err := clientStartWithPorts(map[string]any{},
		func(_ map[string]any, _ string, candidate int, _ float64) (*engine.Info, error) {
			selected = candidate
			return &engine.Info{Host: "127.0.0.1", Port: candidate}, nil
		},
		func() ([]engine.PortRange, error) {
			return []engine.PortRange{{Start: 8900, End: 8999}}, nil
		},
		func(func() ([]engine.PortRange, error)) (int, bool) {
			probed = append(probed, 49123)
			return 49123, true
		},
	)
	if err != nil || info == nil || selected != 49123 {
		t.Fatalf("应选择 49123，实际 info=%v err=%v，探测过 %v", info, err, probed)
	}
	if len(probed) != 1 || probed[0] != 49123 {
		t.Fatalf("应使用系统分配且复核过的端口，实际 %v", probed)
	}
}

func TestClientEngineRetryStartUsesEngineHook(t *testing.T) {
	called := false
	deps := Deps{EngineStart: func(_ map[string]any, host string, port int,
		_ float64) (*engine.Info, error) {
		called = true
		if host != "127.0.0.1" || port != 49124 {
			t.Fatalf("host/port 不符：%s %d", host, port)
		}
		return &engine.Info{Host: host, Port: port}, nil
	}}
	if _, err := clientEngineRetryStart(systemFacts{}, &deps)(
		map[string]any{}, "127.0.0.1", 49124, engine.DefaultWaitS); err != nil || !called {
		t.Fatalf("没有走生产 EngineStart 钩子：called=%v err=%v", called, err)
	}
}

func TestClientStartOutsideExclusionsUsesArbitraryFreePort(t *testing.T) {
	selected := 0
	_, err := clientStartWithPorts(map[string]any{},
		func(_ map[string]any, _ string, port int, _ float64) (*engine.Info, error) {
			selected = port
			return &engine.Info{Host: "127.0.0.1", Port: port}, nil
		},
		func() ([]engine.PortRange, error) {
			return []engine.PortRange{{Start: 19188, End: 19200}}, nil
		},
		func(func() ([]engine.PortRange, error)) (int, bool) {
			return 49876, true
		},
	)
	if err != nil || selected != 49876 {
		t.Fatalf("应接受排除段外的任意空闲端口：port=%d err=%v", selected, err)
	}
}

func TestClientStartWithPortsDoesNotGuessWhenExclusionsAreUnknown(t *testing.T) {
	_, err := clientStartWithPorts(map[string]any{}, nil,
		func() ([]engine.PortRange, error) { return nil, errors.New("netsh failed") }, nil)
	if err == nil {
		t.Fatal("读不到排除段时不应猜测端口")
	}
}

func TestClientEngineAutoPortAllowedOnlyForAutomaticConfig(t *testing.T) {
	tests := []struct {
		name   string
		config map[string]any
		want   bool
	}{
		{"missing table", map[string]any{}, true},
		{"missing port", map[string]any{"engine": map[string]any{"host": "127.0.0.1"}}, true},
		{"explicit port", map[string]any{"engine": map[string]any{"port": 19188}}, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := clientEngineAutoPortAllowed(test.config); got != test.want {
				t.Fatalf("want %v, got %v", test.want, got)
			}
		})
	}
}
