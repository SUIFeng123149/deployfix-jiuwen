package intake

import (
	"encoding/xml"
	"strings"
)

// IIS 托管画像（v0.56.148，`CURRENT.md` 产品能力审查 P6 的第一层）。
//
// 为什么要有这一层：IIS 站点的进程不在部署目录里 —— 它由 W3SVC/应用池拉起。所以产品能查的
// 只有"应用侧"（构建、配置、文件在不在），**站点/应用池/绑定**这一层从来不在我们手上。
// 过去这里只打一句"V1 仅提示、不做自动排障"，用户拿到那句话没有任何下一步。现在至少做到两件：
// ① 认得出是哪一种托管（ASP.NET Core / .NET Framework），② 按认得的结果给出**能照做的检查单**。
//
// 仍然**不自动改** IIS 配置：那要管理员权限，而且站点归属不归部署目录管（`DECISIONS` ADR-7）。
const (
	IISHostingAspNetCore = "aspnet-core"
	IISHostingFramework  = "aspnet-framework"
	IISHostingUnknown    = "unknown"
)

// IISProfile 是 web.config 读出来的结构化画像。空字段一律表示"config 里没写、不是猜测"。
type IISProfile struct {
	Path            string
	Hosting         string
	ProcessPath     string
	HostingModel    string
	TargetFramework string
	AppPool         string
}

// parseIISConfig 只做词法级解析：web.config 允许任意嵌套，我们只认几个标记，
// 认不出就退化成子串判断 —— **不猜**（同 D81「先写观察、再写原因」）。
func parseIISConfig(path, text string) IISProfile {
	p := IISProfile{Path: path, Hosting: IISHostingUnknown}
	sawAspNetCore := false
	sawFramework := false
	dec := xml.NewDecoder(strings.NewReader(text))
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		start, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch start.Name.Local {
		case "aspNetCore":
			sawAspNetCore = true
			p.ProcessPath = iisAttr(start, "processPath")
			p.HostingModel = iisAttr(start, "hostingModel")
		case "compilation":
			if p.TargetFramework == "" {
				p.TargetFramework = iisAttr(start, "targetFramework")
			}
			sawFramework = true
		case "applicationDefaults":
			if p.AppPool == "" {
				p.AppPool = iisAttr(start, "applicationPool")
			}
		}
	}
	// XML 结构不合法时上面可能一个标记也没读到：退化成子串判断，仍然不编造细节。
	if !sawAspNetCore && strings.Contains(text, "<aspNetCore") {
		sawAspNetCore = true
	}
	if !sawFramework && strings.Contains(text, "<compilation") {
		sawFramework = true
	}
	// 只有 <aspNetCore> 与 <compilation targetFramework> 能定案；只写了 <system.webServer>
	// （重写规则、默认文档这类）说明不了托管模型 —— 宁可说"认不出"，也不猜。
	switch {
	case sawAspNetCore:
		p.Hosting = IISHostingAspNetCore
	case sawFramework:
		p.Hosting = IISHostingFramework
	}
	return p
}

func iisAttr(el xml.StartElement, name string) string {
	for _, a := range el.Attr {
		if strings.EqualFold(a.Name.Local, name) {
			return strings.TrimSpace(a.Value)
		}
	}
	return ""
}

// readIISProfile 读一次 web.config 并解析。读不出来只返回 Hosting=unknown 的空画像 ——
// 调用方据此仍会说"检测到 IIS 标记"，只是说不出是哪一种。
func readIISProfile(d Deps, root string) IISProfile {
	path := hostJoin(root, "web.config")
	text, err := d.DetectFS.ReadText(path)
	if err != nil {
		return IISProfile{Path: path, Hosting: IISHostingUnknown}
	}
	return parseIISConfig(path, text)
}

// iisNotes 把画像翻成**能照做**的检查单。每一条都必须"看完就知道下一条命令敲什么"，
// 否则用户拿到的还是那句"仅提示"。命令按 PowerShell 写，appcmd 的等价写法附在括号里。
func iisNotes(p IISProfile) []string {
	model := "托管模型没认出来（web.config 里没有 aspNetCore / compilation 标记）"
	switch p.Hosting {
	case IISHostingAspNetCore:
		model = "ASP.NET Core 托管（processPath=" + iisOr(p.ProcessPath, "未写") +
			"，hostingModel=" + iisOr(p.HostingModel, "未写") + "）"
	case IISHostingFramework:
		model = ".NET Framework 站（targetFramework=" + iisOr(p.TargetFramework, "未写") + "）"
	}
	lines := []string{
		"检测到 IIS 托管标记（web.config）：" + model + "。站点的进程由 IIS 的应用池拉起、不在这个目录里 ——" +
			"产品能查的是应用侧，站点与应用池这一层要按下面这张单子过一遍（**要管理员**：PowerShell 用「以管理员身份运行」）：",
	}
	switch p.Hosting {
	case IISHostingAspNetCore:
		lines = append(lines, "  ① 先确认 processPath 指的那个文件真的在目录里（发布会漏带 apphost，IIS 会报 500.19 / 500.31），"+
			"再确认 dotnet 在 PATH 上：dotnet --info")
	case IISHostingFramework:
		lines = append(lines, "  ① 应用池的 .NET CLR 版本要是 v4.0；32 位站要勾「启用 32 位应用程序」——"+
			"勾错就是 500.30 / 503，事件日志里只写一句含糊的「模块错误」")
	default:
		lines = append(lines, "  ① web.config 里没写托管模型：先看应用池的 .NET CLR 版本对不对（.NET Framework 站要 v4.0）")
	}
	if p.AppPool != "" {
		lines = append(lines, "  ② 这个目录声明的应用池是 "+p.AppPool+"：Get-IISAppPool | Where-Object { $_.Name -eq \""+p.AppPool+"\" } | Select-Object Name,State")
	}
	lines = append(lines,
		"  ③ 看状态：Get-IISSite | Select-Object Name,State,Bindings ；Get-IISAppPool | Select-Object Name,State",
		"  ④ 池停了就先起它：Start-IISAppPool -Name \"<池名>\"（等价 appcmd start apppool /apppool.name:<池名>）—— 503 多半就是它",
		"  ⑤ 探一次（端口取 ③ 里 BindingInformation 的那个）：curl.exe -sS -o NUL -w \"%{http_code}\" http://127.0.0.1:<端口>/",
		"  产品**不自动改** IIS 配置：改它要管理员权限，而且站点归属不归这个部署目录管（`DECISIONS` ADR-7）——"+
			"应用自己的错（构建、配置项、静态资源）仍按 local 构建方式排查，这一层产品照旧管。",
	)
	return lines
}

func iisOr(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}
