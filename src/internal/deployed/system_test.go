package deployed

import (
	"testing"
)

func TestSystemWiresEveryInjectionPoint(t *testing.T) {
	deps := System(t.TempDir())
	if deps.ProcDeps.Alive == nil || deps.ProcDeps.Command == nil ||
		deps.ProcDeps.Created == nil || deps.ProcDeps.Kill == nil {
		t.Fatal("deployed.System 没接上 procs.System()：零值 ProcDeps 会把每个登记进程判成『已退出』")
	}
	if deps.Win.Which == nil || deps.Win.RunText == nil {
		t.Fatal("deployed.System 没接上 winhost.System()")
	}
	if deps.Listeners == nil {
		t.Fatal("deployed.System 没给 Listeners（监听表探测）")
	}
	if deps.Cmdline == nil {
		t.Fatal("deployed.System 没给 Cmdline（占用者归属要用）")
	}
	if deps.PortOpen == nil {
		t.Fatal("deployed.System 没给 PortOpen（端口有没有人应）")
	}
}

func TestSystemEnvHasDataDirAndHooks(t *testing.T) {
	home := t.TempDir()
	env := SystemEnv(home)
	if env.AppDir != home {
		t.Fatalf("SystemEnv.AppDir = %q，期望 %q（部署日志写在它下面）", env.AppDir, home)
	}
	if env.probeSeconds() != SpawnProbeSeconds {
		t.Fatalf("SystemEnv 的存活探测窗口应为默认值 %v，实得 %v",
			SpawnProbeSeconds, env.probeSeconds())
	}
	if env.stamp() <= 0 || env.monotonic() <= 0 {
		t.Fatal("SystemEnv 的时钟钩子没接上")
	}
	if env.suffix() == "" {
		t.Fatal("SystemEnv 的随机后缀没接上")
	}
	if env.runner() == nil || env.opener() == nil || env.probe() == nil {
		t.Fatal("SystemEnv 的命令执行/文件管理器/compose 探测没接上")
	}
	custom := float64(0)
	env.ProbeSeconds = &custom
	if env.probeSeconds() != 0 {
		t.Fatalf("注入的 ProbeSeconds 没生效：%v", env.probeSeconds())
	}
}
