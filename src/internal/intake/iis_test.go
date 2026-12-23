package intake

import (
	"os"
	"strings"
	"testing"
)

// web.config 的三个真实形态：ASP.NET Core（有 aspNetCore 段，带 processPath / hostingModel）、
// .NET Framework（system.web + compilation targetFramework）、以及只写了 system.webServer 的"认不出模型"。
const iisCoreConfig = `<?xml version="1.0" encoding="utf-8"?>
<configuration>
  <system.webServer>
    <handlers>
      <add name="aspNetCore" path="*" verb="*" modules="AspNetCoreModuleV2" resourceType="Unspecified" />
    </handlers>
    <aspNetCore processPath=".\MyApp.exe" args="" hostingModel="inprocess" stdoutLogEnabled="false" />
  </system.webServer>
</configuration>`

const iisFrameworkConfig = `<?xml version="1.0"?>
<configuration>
  <appSettings><add key="Environment" value="Production" /></appSettings>
  <system.web>
    <compilation targetFramework="4.8" />
    <httpRuntime targetFramework="4.8" />
  </system.web>
  <system.webServer>
    <defaultDocument><files><add value="index.aspx" /></files></defaultDocument>
    <applicationDefaults applicationPool="RuoYiPool" />
  </system.webServer>
</configuration>`

const iisPlainConfig = `<?xml version="1.0"?>
<configuration><system.webServer><rewrite /></system.webServer></configuration>`

func TestParseIISConfigSpotsAspNetCoreHosting(t *testing.T) {
	p := parseIISConfig("/app/web.config", iisCoreConfig)
	if p.Hosting != IISHostingAspNetCore {
		t.Fatalf("托管模型 = %q（期望 %q）", p.Hosting, IISHostingAspNetCore)
	}
	if p.ProcessPath != `.\MyApp.exe` {
		t.Errorf("processPath = %q", p.ProcessPath)
	}
	if p.HostingModel != "inprocess" {
		t.Errorf("hostingModel = %q", p.HostingModel)
	}
}

func TestParseIISConfigSpotsFrameworkAndAppPool(t *testing.T) {
	p := parseIISConfig("/app/web.config", iisFrameworkConfig)
	if p.Hosting != IISHostingFramework {
		t.Fatalf("托管模型 = %q（期望 %q）", p.Hosting, IISHostingFramework)
	}
	if p.TargetFramework != "4.8" {
		t.Errorf("targetFramework = %q", p.TargetFramework)
	}
	if p.AppPool != "RuoYiPool" {
		t.Errorf("applicationPool = %q", p.AppPool)
	}
}

func TestParseIISConfigSaysUnknownWhenModelIsNotWritten(t *testing.T) {
	p := parseIISConfig("/app/web.config", iisPlainConfig)
	if p.Hosting != IISHostingUnknown {
		t.Fatalf("托管模型 = %q（期望 unknown）", p.Hosting)
	}
	if p.AppPool != "" || p.TargetFramework != "" {
		t.Errorf("不该编造细节：%+v", p)
	}
}

// 截断/损坏的 web.config 在真机上很常见（保存到一半、被编辑器加了 BOM 截断）。
// 这里只要求：不 panic、不编造，仍能靠子串认出是 Core 还是 Framework。
func TestParseIISConfigSurvivesBrokenXML(t *testing.T) {
	p := parseIISConfig("/app/web.config", `<configuration><system.webServer><aspNetCore processPath=".\A.exe"`)
	if p.Hosting != IISHostingAspNetCore {
		t.Fatalf("托管模型 = %q（期望靠子串认出 aspnet-core）", p.Hosting)
	}
	if p.ProcessPath != "" {
		t.Errorf("XML 坏了就不该猜 processPath：%q", p.ProcessPath)
	}
}

func TestIISNotesCarryTheChecklistNotJustAPrompt(t *testing.T) {
	notes := iisNotes(parseIISConfig("/app/web.config", iisFrameworkConfig))
	joined := strings.Join(notes, "\n")
	for _, want := range []string{"Framework", "4.8", "Get-IISSite", "Start-IISAppPool", "RuoYiPool", "管理员", "不自动改"} {
		if !strings.Contains(joined, want) {
			t.Errorf("检查单里缺 %q：\n%s", want, joined)
		}
	}
}

func TestIISNotesNameTheCoreTraps(t *testing.T) {
	joined := strings.Join(iisNotes(parseIISConfig("/app/web.config", iisCoreConfig)), "\n")
	for _, want := range []string{"ASP.NET Core", "processPath", "500.19", "dotnet"} {
		if !strings.Contains(joined, want) {
			t.Errorf("Core 站该点出 %q：\n%s", want, joined)
		}
	}
	if strings.Contains(joined, ".NET Framework 站") {
		t.Error("Core 站不该出现 Framework 的话")
	}
}

// 生产装配必须把开关打开：金标假件不设它，这条链在金标里走不到，没守卫就等于"代码写了、没人走"。
func TestProductionTurnsIISNotesOn(t *testing.T) {
	if !System(SystemOptions{GateEnv: func(string) string { return "" }}).IISNotes {
		t.Fatal("intake.System() 必须置 IISNotes=true")
	}
}

// 开关关着时 discover 必须仍然只说老那一句（金标 detect 域冻着它）。
func TestDiscoverKeepsTheOldSentenceWhenIISNotesIsOff(t *testing.T) {
	source, err := os.ReadFile("discover.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(source), "if d.IISNotes {") {
		t.Fatal("discover.go 里没有按 IISNotes 分岔 —— 关掉开关也换了文案，金标会红")
	}
	if !strings.Contains(string(source), "V1 仅提示") {
		t.Fatal("开关关着时的老文案被删了")
	}
}
