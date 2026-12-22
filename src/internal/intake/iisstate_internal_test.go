package intake

import (
	"errors"
	"strings"
	"testing"
)

// 一份贴近真机的 applicationHost.config 片段：两个站点 + 两个应用池，一个在跑、一个停着。
const applicationHostFixture = `<?xml version="1.0" encoding="utf-8"?>
<configuration>
  <system.applicationHost>
    <applicationPools>
      <add name="RuoYiPool" state="Started" managedRuntimeVersion="v4.0" enable32BitAppOnWin64="false" />
      <add name="DeadPool" state="Stopped" managedRuntimeVersion="v4.0" />
    </applicationPools>
    <sites>
      <site name="RuoYi" id="1" state="Started">
        <application path="/" applicationPool="RuoYiPool">
          <virtualDirectory path="/" physicalPath="D:\app" />
        </application>
        <bindings>
          <binding protocol="http" bindingInformation="*:8080:" />
        </bindings>
      </site>
      <site name="Other" id="2" state="Stopped">
        <application path="/" applicationPool="DeadPool">
          <virtualDirectory path="/" physicalPath="C:\other" />
        </application>
        <bindings>
          <binding protocol="http" bindingInformation="*:9090:" />
        </bindings>
      </site>
    </sites>
  </system.applicationHost>
</configuration>`

func TestParseApplicationHostReadsSitesAndPools(t *testing.T) {
	host := parseApplicationHost(applicationHostFixture)
	if len(host.Sites) != 2 || len(host.Pools) != 2 {
		t.Fatalf("站点 %d / 应用池 %d（期望各 2）", len(host.Sites), len(host.Pools))
	}
	site := host.Sites[0]
	if site.Name != "RuoYi" || site.State != "Started" || site.AppPool != "RuoYiPool" {
		t.Errorf("站点读错：%+v", site)
	}
	if site.PhysicalPath != "D:\\app" {
		t.Errorf("物理路径 = %q", site.PhysicalPath)
	}
	if len(site.Bindings) != 1 || !strings.Contains(site.Bindings[0], "8080") {
		t.Errorf("绑定 = %v", site.Bindings)
	}
	pool := host.Pools[0]
	if pool.Name != "RuoYiPool" || pool.State != "Started" || pool.Runtime != "v4.0" || pool.Enable32 {
		t.Errorf("应用池读错：%+v", pool)
	}
}

func TestIISStateNotesReportTheLiveState(t *testing.T) {
	notes := iisStateNotesFrom(IISProfile{AppPool: "RuoYiPool"}, `D:\app`, applicationHostFixture, nil)
	joined := strings.Join(notes, "\n")
	for _, want := range []string{"应用池 RuoYiPool = Started", "站点 RuoYi = Started", "8080"} {
		if !strings.Contains(joined, want) {
			t.Errorf("缺 %q：\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "Start-IISAppPool") {
		t.Error("池在跑却让人去启动它")
	}
}

func TestIISStateNotesSayThePoolIsStopped(t *testing.T) {
	joined := strings.Join(iisStateNotesFrom(IISProfile{AppPool: "DeadPool"}, "", applicationHostFixture, nil), "\n")
	if !strings.Contains(joined, "Start-IISAppPool") || !strings.Contains(joined, "DeadPool") {
		t.Errorf("停着的池该给出启动命令：\n%s", joined)
	}
	if !strings.Contains(joined, "503") {
		t.Errorf("该把 503 与它挂上钩：\n%s", joined)
	}
}

func TestIISStateNotesMatchTheSiteByPhysicalPath(t *testing.T) {
	joined := strings.Join(iisStateNotesFrom(IISProfile{}, `c:/other/`, applicationHostFixture, nil), "\n")
	if !strings.Contains(joined, "站点 Other = Stopped") {
		t.Errorf("按物理路径没认出来：\n%s", joined)
	}
	if !strings.Contains(joined, "Start-IISSite") {
		t.Errorf("停着的站点该给出启动命令：\n%s", joined)
	}
}

func TestIISStateNotesSayWhenNoSiteMatches(t *testing.T) {
	joined := strings.Join(iisStateNotesFrom(IISProfile{}, `E:\nope`, applicationHostFixture, nil), "\n")
	if !strings.Contains(joined, "没有这个目录对应的站点") {
		t.Errorf("认不出就该照实说：\n%s", joined)
	}
}

func TestIISStateNotesNeverInventStateWhenItCannotRead(t *testing.T) {
	joined := strings.Join(iisStateNotesFrom(IISProfile{AppPool: "RuoYiPool"}, `D:\app`, "", errors.New("open: permission denied")), "\n")
	if !strings.Contains(joined, "读不到 IIS 配置") {
		t.Errorf("读失败该说出来：\n%s", joined)
	}
	if strings.Contains(joined, "Started") || strings.Contains(joined, "Stopped") {
		t.Errorf("读不到就绝不能说状态：\n%s", joined)
	}
}

func TestIISStateNotesStaySilentOutsideWindows(t *testing.T) {
	if got := iisStateNotes(Deps{GateEnv: func(string) string { return "" }}, IISProfile{}, "/srv/app"); got != nil {
		t.Fatalf("没有 SystemRoot 就什么都不说（拿到 %v）", got)
	}
}
