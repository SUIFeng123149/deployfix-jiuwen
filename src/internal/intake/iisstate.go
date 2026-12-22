package intake

import (
	"encoding/xml"
	"strings"
)

// IIS 状态读取（v0.56.149，P6 第二层）。
//
// 第一层（v0.56.148）只把「该敲哪条命令」交给用户；这一层再往前一步：能读就直接读出
// **应用池与站点现在是什么状态**，别再让人照着单子敲一遍才知道。读的地方是
// `%SystemRoot%\System32\inetsrv\config\applicationHost.config` —— 它是纯 XML，
// 不需要 WebAdministration 模块；但默认 ACL 只给管理员，所以**读不到是常态**：
// 这时照实说「读不到、多半要管理员」，绝不编造状态（同 D81「先写观察、再写原因」）。

type iisSite struct {
	Name         string
	State        string
	AppPool      string
	PhysicalPath string
	Bindings     []string
}

type iisPool struct {
	Name     string
	State    string
	Runtime  string
	Enable32 bool
}

type iisHost struct {
	Sites []iisSite
	Pools []iisPool
}

// iisConfigPath 只在拿到 SystemRoot 时才给路径：WSL/Linux 上没有这个变量，
// 于是「非 Windows 环境」自然就是"不说这句话"，而不是报错。
func iisConfigPath(getenv func(string) string) string {
	if getenv == nil {
		return ""
	}
	root := strings.TrimSpace(getenv("SystemRoot"))
	if root == "" {
		return ""
	}
	return strings.TrimRight(root, "\\") + "\\System32\\inetsrv\\config\\applicationHost.config"
}

// parseApplicationHost 只抓四样东西：站点（名字/状态/绑定/物理路径/应用池）与
// 应用池（名字/状态/CLR 版本/32 位开关）。其余配置一个字都不解释 —— 认不出就不说。
func parseApplicationHost(text string) iisHost {
	var host iisHost
	var curSite *iisSite
	var stack []string
	dec := xml.NewDecoder(strings.NewReader(text))
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			name := t.Name.Local
			stack = append(stack, name)
			switch name {
			case "site":
				host.Sites = append(host.Sites, iisSite{Name: iisAttr(t, "name"), State: iisAttr(t, "state")})
				curSite = &host.Sites[len(host.Sites)-1]
			case "application":
				if curSite != nil && curSite.AppPool == "" {
					curSite.AppPool = iisAttr(t, "applicationPool")
				}
			case "virtualDirectory":
				if curSite != nil && curSite.PhysicalPath == "" {
					curSite.PhysicalPath = iisAttr(t, "physicalPath")
				}
			case "binding":
				if curSite != nil {
					info := iisAttr(t, "bindingInformation")
					if info != "" {
						curSite.Bindings = append(curSite.Bindings, iisAttr(t, "protocol")+" "+info)
					}
				}
			case "add":
				if len(stack) >= 2 && stack[len(stack)-2] == "applicationPools" {
					host.Pools = append(host.Pools, iisPool{
						Name:     iisAttr(t, "name"),
						State:    iisAttr(t, "state"),
						Runtime:  iisAttr(t, "managedRuntimeVersion"),
						Enable32: strings.EqualFold(iisAttr(t, "enable32BitAppOnWin64"), "true"),
					})
				}
			}
		case xml.EndElement:
			if t.Name.Local == "site" {
				curSite = nil
			}
			if n := len(stack); n > 0 {
				stack = stack[:n-1]
			}
		}
	}
	return host
}

// iisStateNotes 把读到的状态翻成一两句话。返回 nil 表示「这台机器上没什么可说的」
// （非 Windows、或配置里根本没有这个目录的站点）。
func iisStateNotes(d Deps, p IISProfile, dir string) []string {
	path := iisConfigPath(d.GateEnv)
	if path == "" {
		return nil
	}
	text, err := d.DetectFS.ReadText(path)
	return iisStateNotesFrom(p, dir, text, err)
}

// iisStateNotesFrom 是纯的那一半：给定配置文本（或读失败）就出结论，方便单测。
func iisStateNotesFrom(p IISProfile, dir, text string, err error) []string {
	if err != nil {
		return []string{"  现在读不到 IIS 配置（" + iisErrText(err) + "）—— 默认只有管理员读得动；" +
			"按上面 ③/④ 那两条命令自己看一眼就知道。"}
	}
	host := parseApplicationHost(text)
	site, ok := pickIISSite(host, p, dir)
	if !ok {
		return []string{"  现在：IIS 配置里没有这个目录对应的站点（物理路径都不匹配）——" +
			"站点可能在别的目录、或以子应用挂在一个站点下，用 ③ 那条命令确认。"}
	}
	var out []string
	if pool, ok := findIISPool(host, site.AppPool); ok {
		line := "  现在：应用池 " + pool.Name + " = " + iisOr(pool.State, "状态未写")
		if pool.Runtime != "" {
			line += "（CLR " + pool.Runtime
			if pool.Enable32 {
				line += "，32 位已开"
			}
			line += "）"
		}
		out = append(out, line)
		if strings.EqualFold(pool.State, "Stopped") {
			out = append(out, "  ⇒ 应用池现在是停的，这就是 503 的原因：Start-IISAppPool -Name \""+pool.Name+"\"")
		}
	}
	siteLine := "  现在：站点 " + site.Name + " = " + iisOr(site.State, "状态未写")
	if len(site.Bindings) > 0 {
		siteLine += "，绑定 " + strings.Join(site.Bindings, "、")
	}
	out = append(out, siteLine)
	if strings.EqualFold(site.State, "Stopped") {
		out = append(out, "  ⇒ 站点现在是停的：Start-IISSite -Name \""+site.Name+"\"")
	}
	return out
}

// pickIISSite 先按应用池认（web.config 里声明过 applicationPool 时最准），
// 再按物理路径认（`D:\app` 与 `d:/app/` 视为同一个）。
func pickIISSite(host iisHost, p IISProfile, dir string) (iisSite, bool) {
	if p.AppPool != "" {
		for _, site := range host.Sites {
			if strings.EqualFold(site.AppPool, p.AppPool) {
				return site, true
			}
		}
	}
	want := iisNormalizePath(dir)
	for _, site := range host.Sites {
		if want != "" && iisNormalizePath(site.PhysicalPath) == want {
			return site, true
		}
	}
	return iisSite{}, false
}

func findIISPool(host iisHost, name string) (iisPool, bool) {
	if name == "" {
		return iisPool{}, false
	}
	for _, pool := range host.Pools {
		if strings.EqualFold(pool.Name, name) {
			return pool, true
		}
	}
	return iisPool{}, false
}

func iisNormalizePath(path string) string {
	path = strings.TrimSpace(strings.ReplaceAll(path, "/", "\\"))
	path = strings.TrimRight(path, "\\")
	return strings.ToLower(path)
}

func iisErrText(err error) string {
	msg := strings.TrimSpace(err.Error())
	if len([]rune(msg)) > 60 {
		return string([]rune(msg)[:60]) + "…"
	}
	return msg
}
