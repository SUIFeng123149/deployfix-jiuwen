// Command 68 —— 第十九条轨道：用户报的**五个 Windows 客户端缺陷**里，机器判得动的那三处。
//
// 用户 2026-09-23 原话（五条，见 `docs/dev/go-architecture.md` §13.47 §0）：①向导「安装完成后自动
// 打开妙手」勾了不生效 ②图标不显示 ③进部署会话就「意图判定已降级为关键词规则（模型调用失败
// （`<EXC>`））」 ④设置页存了 api key 新会话仍报「没有可用的 LLM provider」 ⑤双击没有加载页。
//
// **哪几条能进验收程序、为什么**（第 55 条那条纪律：验收不许做"会打断宿主"的动作）：
//
//	① 图标        ✅ 只看产物的 PE 资源段（不启动任何东西）
//	② 闸门缺省    ✅ 只跑一次 `--help` / `version`（不起引擎、不出网、不开窗）
//	③ 配置读面    ✅ 起一个**只绑 127.0.0.1** 的引擎，且**除了引擎自己要用的两道闸门，
//	                其余全显式关着**（`docker` / 出网 / 探针一次都不跑），只打两次
//	                `POST /api/selfcheck` 读 LLM 那一行
//	④ 向导勾选框  ⚠ 需要"真装一遍 + 真拉起应用"（会写用户桌面/开始菜单 + 开 GUI）⇒
//	                判据落在单测/金标（`TestRealActionsOpenAfterOnlyWhenAsked` /
//	                `TestPageSubmitsOpenAfter`）+ 本轮的真机手工验收，**不进本程序**
//	⑤ 加载页      ⚠ 需要真开一个窗口（Edge 应用模式）⇒ 同上，真机手工验收 + 单测五条
//
// 纪律：只碰 `os.MkdirTemp` 造的一次性目录；`DEPLOYFIX_HOME` / `HOME` / `USERPROFILE` 全被顶到
// 临时目录（D52 ⑤）；子进程收尾一律 kill。通过判据：最后一行 `ACCEPT_RESULT=PASS` 且退出码 0。
package main

import (
	"archive/zip"
	"bytes"
	"debug/pe"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"deployfix/src/internal/proc"
)

const goBuildDir = "dist/gobuild"

var failures int

func main() { os.Exit(run()) }

func check(name string, ok bool, detail string) {
	if ok {
		fmt.Println("PASS  " + name)
		return
	}
	failures++
	fmt.Println("FAIL  " + name + " —— " + detail)
}

func warn(name string, detail string) { fmt.Println("WARN  " + name + " —— " + detail) }

func run() int {
	root, err := os.Getwd()
	if err != nil {
		fmt.Println("FAIL  取工作目录：", err)
		return 1
	}
	version := repoVersion(root)
	if version == "" {
		fmt.Println("FAIL  读不到 pyproject.toml 里的版本号（本程序要在仓库根跑）")
		return 1
	}
	fmt.Println("== 第十九条轨道 68 · 图标资源段 / 产品入口闸门缺省 / 自检读当前配置 ==")
	fmt.Printf("  平台：%s/%s\n", runtime.GOOS, runtime.GOARCH)
	fmt.Printf("  仓库根：%s（版本 %s）\n\n", root, version)

	clientZip := filepath.Join(root, goBuildDir, "deployfix-client-windows-x86_64-"+version+".zip")
	setupExe := filepath.Join(root, goBuildDir, "DeployFix-Setup.exe")
	engineZip := filepath.Join(root, goBuildDir, "deployfix-engine-"+version+".zip")

	work, mkErr := os.MkdirTemp("", "df68-")
	if mkErr != nil {
		fmt.Println("FAIL  造临时目录：", mkErr)
		return 1
	}
	defer func() { _ = os.RemoveAll(work) }()
	fmt.Printf("  临时根（本程序**只**往这里写）：%s\n\n", work)

	fmt.Println("① 图标：产物里有 PE 资源段（RT_ICON + RT_GROUP_ICON）")
	checkIconInZip(clientZip, work, "①.1 客户端 zip 里的 exe")
	checkIconInFile(setupExe, "①.2 安装器 DeployFix-Setup.exe")

	fmt.Println("\n② 产品入口给缺省开着的闸门补上（含**大模型**那道）")
	checkGateDefaults(engineZip, work)

	fmt.Println("\n③ 自检读的是「当前配置」（真引擎 + 两次不同的 config.toml）")
	checkSelfcheckReadsLiveConfig(engineZip, work)

	fmt.Println("\n④ 引擎发 `/favicon.ico`（Edge 应用窗口的任务栏/标题栏图标取自它）")
	checkFaviconRoute(engineZip, work, root)

	fmt.Println()
	if failures == 0 {
		fmt.Println("ACCEPT_RESULT=PASS")
		return 0
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 条不通过）\n", failures)
	return 1
}

// checkFaviconRoute 起一次引擎（闸门只开引擎那两道）打一发 `GET /favicon.ico`。
//
// 为什么这条属于"真机判据"而不是单测：**Edge 应用窗口**（D45 的第 ① 档窗口）的任务栏与
// 标题栏图标取自**页面 favicon**（真机 `WM_GETICON` 实测）；单测只证明"路由在"，
// 这里证明"引擎真发、字节就是那份图标"（用户 2026-09-23 报的"黑色框文件图标"）。
func checkFaviconRoute(engineZip string, work string, root string) {
	binary, err := extractEngineBinary(engineZip, work)
	if err != nil {
		check("④.1 摊出引擎包里的本平台二进制", false, err.Error())
		return
	}
	dataDir := filepath.Join(work, "home-favicon")
	if mkErr := os.MkdirAll(dataDir, 0o755); mkErr != nil {
		check("④.1 造临时数据目录", false, mkErr.Error())
		return
	}
	port, portErr := freePort()
	if portErr != nil {
		check("④.1 找空闲端口", false, portErr.Error())
		return
	}
	env := minimalEnv(work)
	env = append(env,
		"DEPLOYFIX_HOME="+dataDir,
		"DEPLOYFIX_ENGINE_ALLOW_NETWORK=1",
		"DEPLOYFIX_ENGINE_ALLOW_WRITE=1",
		"DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS=",
		"DEPLOYFIX_SELFCHECK_ALLOW_NETWORK=",
		"DEPLOYFIX_SELFCHECK_ALLOW_WRITE=",
		"DEPLOYFIX_CAPS_ALLOW_CONTAINER=",
		"DEPLOYFIX_CAPS_ALLOW_LOCAL_HTTP=",
		"DEPLOYFIX_LLM_ALLOW_NETWORK=",
	)
	logPath := filepath.Join(work, "engine-favicon.log")
	logFile, logErr := os.Create(logPath)
	if logErr != nil {
		check("④.1 开日志文件", false, logErr.Error())
		return
	}
	defer func() { _ = logFile.Close() }()
	child, startErr := proc.Start([]string{binary, "engine", "serve", "127.0.0.1", strconv.Itoa(port)},
		proc.Options{Dir: work, Env: env}, logFile)
	if startErr != nil {
		check("④.1 起引擎（engine serve）", false, startErr.Error())
		return
	}
	defer func() {
		if process, findErr := os.FindProcess(child.PID()); findErr == nil {
			_ = process.Kill()
		}
	}()
	if !waitHTTP(fmt.Sprintf("http://127.0.0.1:%d/api/v1/health", port), 40*time.Second) {
		check("④.1 引擎 /api/v1/health == 200", false, "没起来（日志："+tail(logPath, 300)+"）")
		return
	}
	client := &http.Client{Timeout: 20 * time.Second}
	response, getErr := client.Get(fmt.Sprintf("http://127.0.0.1:%d/favicon.ico", port))
	if getErr != nil {
		check("④.2 GET /favicon.ico", false, getErr.Error())
		return
	}
	defer func() { _ = response.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	check("④.2 GET /favicon.ico == 200", response.StatusCode == 200,
		fmt.Sprintf("HTTP %d", response.StatusCode))
	check("④.3 Content-Type 是 image/x-icon",
		response.Header.Get("Content-Type") == "image/x-icon", response.Header.Get("Content-Type"))
	check("④.4 发的就是 `assets/deployfix.ico` 那份字节",
		bytes.Equal(body, iconBytes(root)), fmt.Sprintf("%d 字节", len(body)))
	check("④.5 体不是空的、也不是默认图标（>1KB 且 .ico 魔数）",
		len(body) > 1024 && len(body) > 6 && body[0] == 0 && body[1] == 0 && body[2] == 1 && body[3] == 0,
		fmt.Sprintf("%d 字节，头 4 字节 = % x", len(body), body[:min(4, len(body))]))
}

// iconBytes 读仓库里的那份图标（`assets/deployfix.ico`）——**唯一事实来源**。
func iconBytes(root string) []byte {
	data, err := os.ReadFile(filepath.Join(root, "src", "assets", "deployfix.ico"))
	if err != nil {
		return nil
	}
	return data
}

// ── ① 图标：PE 资源段 ────────────────────────────────────────────────────────

func checkIconInZip(zipPath string, work string, label string) {
	if !fileExists(zipPath) {
		check(label, false, zipPath+" 不存在（先跑 build_client_release.sh）")
		return
	}
	raw, err := readEntry(zipPath, "DeployFix/DeployFix.exe")
	if err != nil {
		check(label, false, err.Error())
		return
	}
	target := filepath.Join(work, "client-DeployFix.exe")
	if writeErr := os.WriteFile(target, raw, 0o644); writeErr != nil {
		check(label, false, writeErr.Error())
		return
	}
	checkIconInFile(target, label)
}

func checkIconInFile(path string, label string) {
	if !fileExists(path) {
		check(label, false, path+" 不存在")
		return
	}
	file, err := pe.Open(path)
	if err != nil {
		check(label, false, "打不开 PE："+err.Error())
		return
	}
	defer func() { _ = file.Close() }()
	var directory [4]uint32
	switch header := file.OptionalHeader.(type) {
	case *pe.OptionalHeader64:
		entry := header.DataDirectory[2] // IMAGE_DIRECTORY_ENTRY_RESOURCE
		directory = [4]uint32{entry.VirtualAddress, entry.Size, 0, 0}
	case *pe.OptionalHeader32:
		entry := header.DataDirectory[2]
		directory = [4]uint32{entry.VirtualAddress, entry.Size, 0, 0}
	default:
		check(label, false, "认不出 OptionalHeader")
		return
	}
	check(label+"：数据目录第 3 项非 0（真有资源段）",
		directory[0] != 0 && directory[1] != 0,
		fmt.Sprintf("rva=%#x size=%#x（=0 就是「图标不显示」的原形状）", directory[0], directory[1]))
	if directory[0] == 0 {
		return
	}
	found := false
	for _, section := range file.Sections {
		if section.Name == ".rsrc" {
			found = true
		}
	}
	check(label+"：有 .rsrc 段", found, "没有 .rsrc 段（链接器把资源丢了）")
	if !found {
		return
	}
	kinds, icons, groupCount, detail := inspectResourceTree(file, directory[0])
	if detail != "" {
		check(label+"：资源树可遍历", false, detail)
		return
	}
	_, hasIcon := kinds[3]
	_, hasGroup := kinds[14]
	check(label+"：资源树里有 RT_ICON(3) 与 RT_GROUP_ICON(14)", hasIcon && hasGroup,
		fmt.Sprintf("类型表=%v", kindNames(kinds)))
	check(label+"：RT_ICON 条数 == 组图标记的 idCount", groupCount > 0 && groupCount == len(icons),
		fmt.Sprintf("组图标 idCount=%d，RT_ICON=%d 条", groupCount, len(icons)))
}

func kindNames(kinds map[uint32]bool) []string {
	out := []string{}
	for kind := range kinds {
		out = append(out, strconv.Itoa(int(kind)))
	}
	return out
}

// inspectResourceTree 走一遍资源目录树，回：类型表 / RT_ICON 的 id 表 / 组图标记的 idCount。
//
// **只用 `debug/pe` 的段读面**（不引第三方）：资源目录的偏移是"相对资源目录根"的，
// 而 DATA_ENTRY 里那个是绝对 RVA —— 两种都要按 .rsrc 段的 VA 折算成文件偏移。
func inspectResourceTree(file *pe.File, rsrcRVA uint32) (map[uint32]bool, []uint32, int, string) {
	var section *pe.Section
	for _, item := range file.Sections {
		if item.VirtualAddress <= rsrcRVA && rsrcRVA < item.VirtualAddress+item.VirtualSize {
			section = item
		}
	}
	if section == nil {
		return nil, nil, 0, "资源目录 RVA 落在任何段之外"
	}
	data, err := section.Data()
	if err != nil {
		return nil, nil, 0, err.Error()
	}
	base := int(rsrcRVA - section.VirtualAddress)
	if base < 0 || base >= len(data) {
		return nil, nil, 0, "资源目录偏移越界"
	}
	at := func(offset int) (uint32, bool) {
		if offset < 0 || offset+4 > len(data) {
			return 0, false
		}
		return uint32(data[offset]) | uint32(data[offset+1])<<8 |
			uint32(data[offset+2])<<16 | uint32(data[offset+3])<<24, true
	}
	directory := func(offset int) ([]uint32, int, string) {
		if offset+16 > len(data) {
			return nil, 0, "目录头越界"
		}
		named := int(uint32(data[offset+12]) | uint32(data[offset+13])<<8)
		ids := int(uint32(data[offset+14]) | uint32(data[offset+15])<<8)
		children := []uint32{}
		for index := 0; index < named+ids; index++ {
			nameAt := offset + 16 + 8*index
			childAt := nameAt + 4
			if childAt+4 > len(data) {
				return nil, 0, "目录项越界"
			}
			child, _ := at(childAt)
			children = append(children, child)
		}
		return children, named + ids, ""
	}
	root := base
	children, _, detail := directory(root)
	if detail != "" {
		return nil, nil, 0, detail
	}
	kinds := map[uint32]bool{}
	iconIDs := []uint32{}
	groupCount := 0
	for index, child := range children {
		nameAt := root + 16 + 8*index
		kind, _ := at(nameAt)
		kinds[kind] = true
		if child&0x80000000 == 0 {
			continue
		}
		sub := base + int(child&0x7FFFFFFF)
		names, _, nameDetail := directory(sub)
		if nameDetail != "" {
			continue
		}
		for nameIndex, nameChild := range names {
			idAt := sub + 16 + 8*nameIndex
			resourceID, _ := at(idAt)
			if nameChild&0x80000000 == 0 {
				continue
			}
			langDir := base + int(nameChild&0x7FFFFFFF)
			langs, _, _ := directory(langDir)
			for _, langChild := range langs {
				entry := base + int(langChild&0x7FFFFFFF)
				rva, ok := at(entry)
				if !ok {
					continue
				}
				if kind == 3 {
					iconIDs = append(iconIDs, resourceID)
				}
				if kind == 14 && int(rva) >= int(section.VirtualAddress) {
					// 组图标数据（GRPICONDIR）：第 5、6 字节是 idCount。
					offset := int(rva - section.VirtualAddress)
					if offset+6 <= len(data) {
						groupCount = int(uint32(data[offset+4]) | uint32(data[offset+5])<<8)
					}
				}
			}
		}
	}
	return kinds, iconIDs, groupCount, ""
}

// ── ② 产品入口的闸门缺省 ────────────────────────────────────────────────────

// checkGateDefaults 跑**产品入口那一条真人路**（`--help`）与**机器读那一条**（`version`）：
//
//	`--help`  ⇒ stderr 里必须列出补上的闸门（含 `DEPLOYFIX_LLM_ALLOW_NETWORK`）
//	`version` ⇒ stderr 里**不许**出现那句通知（装后自检会把 stdout+stderr 拼起来解析 JSON，
//	            多一行人话就是"解析失败 ⇒ 安装回滚"，第十六条轨道真机实测过）
func checkGateDefaults(engineZip string, work string) {
	binary, err := extractEngineBinary(engineZip, work)
	if err != nil {
		check("②.1 摊出引擎包里的本平台二进制", false, err.Error())
		return
	}
	env := minimalEnv(work)
	env = append(env, "DEPLOYFIX_HOME="+filepath.Join(work, "home-gates"))
	_ = os.MkdirAll(filepath.Join(work, "home-gates"), 0o755)

	help, helpErr := proc.RunText([]string{binary, "client", "--help"},
		proc.Options{Dir: work, Env: env, Timeout: 60 * time.Second})
	helpOut := ""
	if help != nil {
		helpOut = help.Stdout + help.Stderr
	}
	if helpErr != nil && help == nil {
		check("②.1 `client --help` 跑得起来", false, helpErr.Error())
		return
	}
	for _, gate := range []string{
		"DEPLOYFIX_LLM_ALLOW_NETWORK",    // 用户第 3 条的根因
		"DEPLOYFIX_AGENT_ALLOW_WRITE",    // 建会话目录
		"DEPLOYFIX_INTAKE_ALLOW_CLONE",   // 从 URL 克隆
		"DEPLOYFIX_ENGINE_ALLOW_NETWORK", // 起引擎 / 探端口
		"DEPLOYFIX_INSTALL_ALLOW_WRITE",  // 装 / 更新
	} {
		check("② 补缺省名单里有 "+gate, strings.Contains(helpOut, gate),
			"`client --help` 的 stderr 里没有 "+gate)
	}

	versionRun, versionErr := proc.RunText([]string{binary, "version"},
		proc.Options{Dir: work, Env: env, Timeout: 60 * time.Second})
	versionOut := ""
	if versionRun != nil {
		versionOut = versionRun.Stdout + versionRun.Stderr
	}
	if versionErr != nil && versionRun == nil {
		check("②.2 `version` 跑得起来", false, versionErr.Error())
		return
	}
	check("② 机器读通道（`version`）里**没有**那句补闸门通知",
		!strings.Contains(versionOut, "本次给缺省开着的闸门补上"),
		"多了一行人话：机器调用方解析会失败（第十六条轨道真机实测过）")
	check("② `version` 仍如实回版本号", strings.Contains(versionOut, "DeployFix"),
		strings.TrimSpace(versionOut))
}

// ── ③ 自检读的是"当前配置" ──────────────────────────────────────────────────

// checkSelfcheckReadsLiveConfig 用**同一个跑着的引擎**打两次 `/api/selfcheck`：
//
//	第一次：config.toml 里有一个 ≥20 位的密钥           ⇒ LLM 那一行 `ok` + 「密钥可用」
//	第二次：把同一个 provider 的密钥换成占位符（`""`）  ⇒ 同一行 `block`，且文案是
//	        「api_key 是占位符」那一档（**不是**「没有可用的 LLM provider」—— 后者意味着
//	        providers 整张被读空，正是用户 2026-09-23 报的那句）
//
// 两次**只差文件内容** ⇒ 判据正是"每次请求现读"（快照式实现下两次都会是同一档）。
// ⚠ 除了引擎自己要用的两道闸门（network / write），其余闸门**全显式关着**
// （`DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS=""` 等）：自检里的 docker 探针 / 出网一次都不跑。
func checkSelfcheckReadsLiveConfig(engineZip string, work string) {
	binary, err := extractEngineBinary(engineZip, work)
	if err != nil {
		check("③.1 摊出引擎包里的本平台二进制", false, err.Error())
		return
	}
	dataDir := filepath.Join(work, "home-selfcheck")
	if mkErr := os.MkdirAll(dataDir, 0o755); mkErr != nil {
		check("③.1 造临时数据目录", false, mkErr.Error())
		return
	}
	port, portErr := freePort()
	if portErr != nil {
		check("③.1 找一个空闲端口", false, portErr.Error())
		return
	}
	env := minimalEnv(work)
	env = append(env,
		"DEPLOYFIX_HOME="+dataDir,
		"DEPLOYFIX_ENGINE_ALLOW_NETWORK=1",
		"DEPLOYFIX_ENGINE_ALLOW_WRITE=1",
		// 显式关着（"设成空串"= 用户设过 ⇒ 产品入口一个字都不补）：
		"DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS=",
		"DEPLOYFIX_SELFCHECK_ALLOW_NETWORK=",
		"DEPLOYFIX_SELFCHECK_ALLOW_WRITE=",
		"DEPLOYFIX_CAPS_ALLOW_CONTAINER=",
		"DEPLOYFIX_CAPS_ALLOW_LOCAL_HTTP=",
		"DEPLOYFIX_LLM_ALLOW_NETWORK=",
	)
	logPath := filepath.Join(work, "engine-serve.log")
	logFile, logErr := os.Create(logPath)
	if logErr != nil {
		check("③.1 开日志文件", false, logErr.Error())
		return
	}
	defer func() { _ = logFile.Close() }()
	child, startErr := proc.Start([]string{binary, "engine", "serve", "127.0.0.1", strconv.Itoa(port)},
		proc.Options{Dir: work, Env: env}, logFile)
	if startErr != nil {
		check("③.1 起引擎（engine serve）", false, startErr.Error())
		return
	}
	defer func() {
		if process, findErr := os.FindProcess(child.PID()); findErr == nil {
			_ = process.Kill()
		}
	}()
	health := fmt.Sprintf("http://127.0.0.1:%d/api/v1/health", port)
	if !waitHTTP(health, 40*time.Second) {
		check("③.1 引擎 /api/v1/health == 200", false, "没起来（日志："+tail(logPath, 400)+"）")
		return
	}
	check("③.1 引擎 /api/v1/health == 200（只绑回环、闸门只开引擎那两道）", true, "")
	tokenRaw, tokenErr := os.ReadFile(filepath.Join(dataDir, "engine", "token"))
	if tokenErr != nil {
		check("③.1 读得到 engine/token", false, tokenErr.Error())
		return
	}
	token := strings.TrimSpace(string(tokenRaw))

	key := strings.Repeat("k", 35)
	if err := writeConfig(dataDir, key); err != nil {
		check("③.1 写 config.toml", false, err.Error())
		return
	}
	status, body := postSelfcheck(port, token)
	if status != 200 {
		check("③.2 `POST /api/selfcheck` 回 200", false,
			fmt.Sprintf("HTTP %d：%s", status, body))
		return
	}
	row, rowErr := llmRow(body)
	if rowErr != nil {
		check("③.2 载荷里有 LLM 那一行", false, rowErr.Error())
		return
	}
	check("③.2 存了密钥 ⇒ LLM 行 `ok` + 「密钥可用」（自检**读到了当前配置**）",
		row["status"] == "ok" && strings.Contains(fmt.Sprint(row["detail"]), "密钥可用"),
		fmt.Sprintf("status=%v detail=%v", row["status"], row["detail"]))

	writeConfig(dataDir, "")
	status, body = postSelfcheck(port, token)
	if status != 200 {
		check("③.3 第二次 `POST /api/selfcheck` 回 200", false, fmt.Sprintf("HTTP %d：%s", status, body))
		return
	}
	row, rowErr = llmRow(body)
	if rowErr != nil {
		check("③.3 载荷里有 LLM 那一行", false, rowErr.Error())
		return
	}
	check("③.3 换成占位符 ⇒ 同一行变成 `block`（第二次真的重新读了文件）",
		row["status"] == "block", fmt.Sprintf("status=%v", row["status"]))
	detail := fmt.Sprint(row["detail"])
	check("③.3 那一档是「api_key 是占位符」（provider 读到了，只是没配 key）",
		strings.Contains(detail, "api_key 是占位符"), detail)
	// 反向判据：**旧缺陷那一句**（"没有可用的 LLM provider" = providers 整张读空）不许再出现
	// —— 用户 2026-09-23 报的就是它（成因有两个：自检拿的是空配置快照 + 只认 `[]any` 那种形状）。
	check("③.3 不再出现「没有可用的 LLM provider」（providers 被读成空表的那种形状）",
		!strings.Contains(detail, "没有可用的 LLM provider"), detail)
}

// writeConfig 写一份最小 config.toml（`llm.providers` 一条；`key` 空 = 占位符那一档）。
func writeConfig(dataDir string, key string) error {
	text := "# 第十九条轨道验收用的临时配置\n" +
		"[[llm.providers]]\n" +
		"name = \"api\"\n" +
		"base_url = \"http://127.0.0.1:9/v1\"\n" +
		"model = \"probe-model\"\n" +
		"api_key = \"" + key + "\"\n" +
		"priority = 1\n"
	return os.WriteFile(filepath.Join(dataDir, "config.toml"), []byte(text), 0o644)
}

func postSelfcheck(port int, token string) (int, string) {
	request, err := http.NewRequest("POST",
		fmt.Sprintf("http://127.0.0.1:%d/api/selfcheck", port),
		strings.NewReader(`{"fix": false}`))
	if err != nil {
		return 0, err.Error()
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-DeployFix-Token", token)
	client := &http.Client{Timeout: 60 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		return 0, err.Error()
	}
	defer func() { _ = response.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	return response.StatusCode, string(body)
}

// llmRow 从自检载荷里取 `checks` 里 `key == "llm"` 的那一行。
func llmRow(body string) (map[string]any, error) {
	var payload struct {
		Checks []map[string]any `json:"checks"`
	}
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		return nil, fmt.Errorf("载荷不是 JSON：%v（%s）", err, tailText(body, 200))
	}
	for _, row := range payload.Checks {
		if row["key"] == "llm" {
			return row, nil
		}
	}
	return nil, fmt.Errorf("checks 里没有 llm 那一行")
}

// ── 小工具 ─────────────────────────────────────────────────────────────────

// minimalEnv 给子进程一份**最小环境**（PATH + 临时 HOME）——判据才可复现：
// 机器上原有的 `DEPLOYFIX_*` 不会混进"补了哪几道"里。
func minimalEnv(work string) []string {
	path := os.Getenv("PATH")
	return []string{
		"PATH=" + path,
		"HOME=" + work,
		"USERPROFILE=" + work,
		"SystemRoot=" + os.Getenv("SystemRoot"),
		"TEMP=" + work,
		"TMP=" + work,
	}
}

func extractEngineBinary(zipPath string, work string) (string, error) {
	if !fileExists(zipPath) {
		return "", fmt.Errorf("%s 不存在（先跑 build_engine_release.sh --verify）", zipPath)
	}
	name := "DeployFix"
	if runtime.GOOS == "windows" {
		name = "DeployFix.exe"
	}
	raw, err := readEntry(zipPath, name)
	if err != nil {
		return "", err
	}
	target := filepath.Join(work, "engine-"+name)
	if writeErr := os.WriteFile(target, raw, 0o755); writeErr != nil {
		return "", writeErr
	}
	return target, nil
}

func freePort() (int, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer func() { _ = listener.Close() }()
	address, ok := listener.Addr().(*net.TCPAddr)
	if !ok {
		return 0, fmt.Errorf("监听地址不是 TCPAddr")
	}
	return address.Port, nil
}

func waitHTTP(url string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	client := &http.Client{Timeout: 2 * time.Second}
	for time.Now().Before(deadline) {
		response, err := client.Get(url)
		if err == nil {
			_ = response.Body.Close()
			if response.StatusCode == 200 {
				return true
			}
		}
		time.Sleep(400 * time.Millisecond)
	}
	return false
}

func repoVersion(root string) string {
	data, err := os.ReadFile(filepath.Join(root, "pyproject.toml"))
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		if line != strings.TrimLeft(line, " \t") || !strings.HasPrefix(line, "version") {
			continue
		}
		rest := strings.TrimSpace(strings.TrimPrefix(line, "version"))
		if !strings.HasPrefix(rest, "=") {
			continue
		}
		return strings.Trim(strings.TrimSpace(strings.TrimPrefix(rest, "=")), `"'`)
	}
	return ""
}

func readEntry(zipPath string, name string) ([]byte, error) {
	archive, err := zip.OpenReader(zipPath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = archive.Close() }()
	for _, entry := range archive.File {
		if entry.Name != name {
			continue
		}
		handle, openErr := entry.Open()
		if openErr != nil {
			return nil, openErr
		}
		defer func() { _ = handle.Close() }()
		return io.ReadAll(handle)
	}
	return nil, fmt.Errorf("包里没有 %s", name)
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func tail(path string, limit int) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return tailText(string(raw), limit)
}

func tailText(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	return "…" + text[len(text)-limit:]
}
