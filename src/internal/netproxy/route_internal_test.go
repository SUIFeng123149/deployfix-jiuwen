package netproxy

import (
	"strings"
	"testing"
	"time"
)

func TestParseDefaultRoute(t *testing.T) {
	header := "Iface\tDestination\tGateway \tFlags\tRefCnt\tUse\tMetric\tMask\t\tMTU\tWindow\tIRTT\n"
	cases := []struct {
		name string
		text string
		want string
		ok   bool
	}{
		{"真样本（WSL nat，实测 172.24.16.1）",
			header + "eth0\t00000000\t011018AC\t0003\t0\t0\t0\t00000000\t0\t0\t0\n" +
				"eth0\t0000A8C0\t00000000\t0001\t0\t0\t0\t00FFFFFF\t0\t0\t0\n",
			"172.24.16.1", true},
		{"回环网关（0100007F → 127.0.0.1）",
			header + "lo\t00000000\t0100007F\t0003\t0\t0\t0\t00000000\t0\t0\t0\n", "127.0.0.1", true},
		{"没有默认路由（只有子网路由）",
			header + "eth0\t0000A8C0\t00000000\t0001\t0\t0\t0\t00FFFFFF\t0\t0\t0\n", "", false},
		{"网关是 0.0.0.0（不算一个可用宿主）",
			header + "eth0\t00000000\t00000000\t0003\t0\t0\t0\t00000000\t0\t0\t0\n", "", false},
		{"网关长度不对（7 位十六进制）",
			header + "eth0\t00000000\t011018A\t0003\t0\t0\t0\t00000000\t0\t0\t0\n", "", false},
		{"网关不是十六进制（保守跳过，不猜地址）",
			header + "eth0\t00000000\tZZZZZZZZ\t0003\t0\t0\t0\t00000000\t0\t0\t0\n", "", false},
		{"表头自己不会被当成路由行", header, "", false},
		{"空文本", "", "", false},
		{"字段不足的行被跳过（后面那行才是默认路由）",
			"eth0\t00000000\n" + header + "eth1\t00000000\t0110A8AC\t0003\t0\t0\t0\t00000000\t0\t0\t0\n",
			"172.168.16.1", true},
		{"多条默认路由（多网卡）取第一条",
			header + "eth0\t00000000\t011018AC\t0003\t0\t0\t0\t00000000\t0\t0\t0\n" +
				"eth1\t00000000\t0101A8C0\t0003\t0\t0\t0\t00000000\t0\t0\t0\n",
			"172.24.16.1", true},
		{"destination 大小写不敏感（大写十六进制照认）",
			header + "eth0\t00000000\t0A0A0A0A\t0003\t0\t0\t0\t00000000\t0\t0\t0\n", "10.10.10.10", true},
	}
	for _, item := range cases {
		got, ok := parseDefaultRoute(item.text)
		if ok != item.ok || got != item.want {
			t.Errorf("%s：parseDefaultRoute → (%q, %v)，期望 (%q, %v)",
				item.name, got, ok, item.want, item.ok)
		}
	}
}

func TestHostCandidateSourcesDedupesGateway(t *testing.T) {
	cases := []struct {
		name     string
		resolv   string
		hasFile  bool
		gateway  string
		want     []string
		wantNote string
	}{
		{"网关等于回环",
			"nameserver 10.0.0.1\n", true, "127.0.0.1",
			[]string{"127.0.0.1", "10.0.0.1"}, "本机回环"},
		{"网关等于 nameserver（只留网关那一份）",
			"nameserver 172.20.0.1\n", true, "172.20.0.1",
			[]string{"127.0.0.1", "172.20.0.1"}, "默认路由的网关"},
		{"resolv.conf 读不到也仍有网关",
			"", false, "172.24.16.1",
			[]string{"127.0.0.1", "172.24.16.1"}, "默认路由的网关"},
	}
	for _, item := range cases {
		deps := Deps{
			IsLinux:      func() bool { return true },
			ResolvConf:   func() (string, bool) { return item.resolv, item.hasFile },
			DefaultRoute: func() (string, bool) { return item.gateway, true },
		}
		got := deps.HostCandidates()
		if len(got) != len(item.want) {
			t.Errorf("%s：HostCandidates → %v，期望 %v", item.name, got, item.want)
			continue
		}
		for index := range got {
			if got[index] != item.want[index] {
				t.Errorf("%s：HostCandidates → %v，期望 %v", item.name, got, item.want)
				break
			}
		}
		notes := HostCandidateNotes(deps.HostCandidateSources())
		if !strings.Contains(strings.Join(notes, "；"), item.wantNote) {
			t.Errorf("%s：来源里没有点名 %q：%v", item.name, item.wantNote, notes)
		}
	}
}

func TestDefaultRoutePrimitiveReadsFileOnly(t *testing.T) {
	deps := System()
	if deps.DefaultRoute == nil {
		t.Fatal("System() 没接上 DefaultRoute（生产装配少一条注入点）")
	}
	start := time.Now()
	gateway, ok := deps.DefaultRoute()
	elapsed := time.Since(start)
	if elapsed > 200*time.Millisecond {
		t.Errorf("读默认路由花了 %s —— 只读一个 procfs 文件不该这么慢（是不是改成起子进程了？）", elapsed)
	}
	t.Logf("本机（%s）默认路由网关 = %q（ok=%v，耗时 %s）", "真机读", gateway, ok, elapsed)
}
