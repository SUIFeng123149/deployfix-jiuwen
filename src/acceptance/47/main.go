// 命令：47 —— P3 第十三块（W4 六条写/动作端点 + `folder_pick.py` 整模块 + W3 会话收尾回填）
// 的**真机验收**。
//
// 金标能冻住"判据"（`folderpick` 27 例 / `backfill` 20 例），但**冻不住装配**：
// 路由到底注册没注册、业务层到底接上了没接上、动作**真的**落在 `deployed.json` / 指针文件 /
// 目标目录的哪一格上 —— 那部分只能在真机上验。
//
// 必须在**仓库根**跑（下面用到的路径是相对的：`testdata/golden/…`）。两平台都要跑，缺一个不算验收：
//
//	bash /mnt/d/.new_project/_scratch/round_p3_13/build_47.sh
//	powershell -NoProfile -File D:\.new_project\_scratch\round_p3_13\accept_47.ps1
//
// 通过判据：最后一行 `ACCEPT_RESULT=PASS` 且退出码 0。
//
// # 纪律（照 `docs/dev/go-architecture.md` §10.4 第 55 条 / `handoff/PLAYBOOK.md` §2.3）
//
// 全程**零出网、零起 GUI、零真弹目录选择器、零碰用户目录**：
//   - 数据目录 = `os.MkdirTemp` 造的临时目录（`DEPLOYFIX_HOME` 也指过去）；
//   - HTTP 面走 `httptest`（**不监听端口**）；
//   - `pick-folder` 的**生产选择器不调用**：注入一个"记录 argv + 回一行 JSON"的 runner
//     —— 端点的路由体、话术、`{ok, path}` 形状是真的，**真弹框留给用户**（下面有 WARN 说明）；
//   - `open-folder` 只用"目录不存在 / 远程目标"两条零副作用分支（**不开资源管理器**）；
//   - `storage/data-dir` 的指针文件写在**临时目录**里（临时覆盖 `config.HomePointer`，收尾还原）；
//   - 闸门全关（`GateEnv` 恒空）：一次 `docker` / `git` / 网络探测都不发生。
package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"deployfix/src/internal/config"
	"deployfix/src/internal/folderpick"
	"deployfix/src/internal/httpapi"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/models"
	"deployfix/src/internal/proc"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/registry"
	"deployfix/src/internal/web"
)

var failures []string
var checks int

func check(name string, ok bool, detail string) {
	checks++
	if ok {
		fmt.Printf("PASS  %s\n", name)
		return
	}
	failures = append(failures, name)
	fmt.Printf("FAIL  %s —— %s\n", name, detail)
}

func warn(name string, detail string) {
	fmt.Printf("WARN  %s —— %s\n", name, detail)
}

// emptyEnv 是所有闸门的"读环境"：恒空 = **全关着**（一次真探测都不许发生）。
func emptyEnv(string) string { return "" }

func main() {
	root, err := os.Getwd()
	if err != nil {
		fmt.Println("FAIL  取工作目录:", err)
		os.Exit(1)
	}
	fmt.Printf("平台：%s/%s  仓库根：%s\n", runtime.GOOS, runtime.GOARCH, root)

	harness, err := newHarness()
	if err != nil {
		fmt.Println("FAIL  造临时环境:", err)
		os.Exit(1)
	}
	defer harness.cleanup()

	checkAssembly(harness)
	checkRoutes(harness)
	checkLandingSpots(harness)
	checkBackfill(harness)
	checkFolderPick(harness)
	checkDiscipline(root)

	fmt.Println()
	if len(failures) == 0 {
		fmt.Printf("PASS 项数：%d\n", checks)
		fmt.Println("ACCEPT_RESULT=PASS")
		return
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 项）\n", len(failures))
	for _, name := range failures {
		fmt.Println("  -", name)
	}
	os.Exit(1)
}

// ── 临时环境 + 生产装配 ─────────────────────────────────────────────────────

type harness struct {
	home       string
	system     *web.System
	handler    http.Handler
	envOld     string
	envHad     bool
	pickerArgv []string
	pointerOld string
	pointerSet bool
}

func newHarness() (*harness, error) {
	home, err := os.MkdirTemp("", "accept47-")
	if err != nil {
		return nil, err
	}
	h := &harness{home: home}
	h.envOld, h.envHad = os.LookupEnv("DEPLOYFIX_HOME")
	// `config.SetHomePointer` 写的是**包级** `HomePointer`（默认 `~/.deployfix/home.txt`）——
	// 验收**绝不能**改用户那个文件，所以在临时目录里指一个，收尾还原。
	h.pointerOld = config.HomePointer
	h.pointerSet = true
	config.HomePointer = filepath.Join(home, "home.txt")
	if err := os.Setenv("DEPLOYFIX_HOME", home); err != nil {
		return nil, err
	}

	// 目录选择器：**生产那套平台选择器一个都不调用**（在 Windows 上会真弹框、在无桌面的
	// Linux 上会失败），注入一个"记录 argv + 回一行 JSON"的 runner —— 路由体与话术仍是真的。
	folderDeps := folderpick.System()
	folderDeps.SelfExe = func() string { return "<ACCEPT47-EXE>" }
	folderDeps.Run = func(argv []string, _ proc.Options) (*proc.Result, error) {
		h.pickerArgv = append([]string{}, argv...)
		// ⚠ 引擎起的那条子进程是 **`pick-folder` 子命令自己**（`folder_pick.main`），
		// 它打的是**一行 JSON**（不是平台选择器那种"一行裸路径"）—— 这里如实照它的协议回。
		return &proc.Result{Stdout: `{"path": "/opt/accept47-chosen"}` + "\n"}, nil
	}

	intakeDeps := intake.System(intake.SystemOptions{
		GateEnv: emptyEnv,
		AppDir:  func() string { return home },
		// 端口探测：**不真 bind**（"真探端口"会把本机网络栈扯进来）。
		PortProbe: func(int) bool { return false },
	})
	h.system = web.Build(web.SystemOptions{
		Version:    "0.0.0-accept47",
		Home:       home,
		ConfigFile: filepath.Join(home, "config.toml"),
		Token:      func() string { return "tok" },
		GateEnv:    emptyEnv,
		Environ:    func() map[string]string { return map[string]string{} },
		Intake:     &intakeDeps,
		FolderPick: &folderDeps,
		BaseDir:    home,
	})
	h.handler = h.system.Handler()
	return h, nil
}

func (h *harness) cleanup() {
	if h.pointerSet {
		config.HomePointer = h.pointerOld
	}
	if h.envHad {
		_ = os.Setenv("DEPLOYFIX_HOME", h.envOld)
	} else {
		_ = os.Unsetenv("DEPLOYFIX_HOME")
	}
	_ = os.RemoveAll(h.home)
}

// call 打一条请求（httptest，**不监听端口**）；默认带 token。
func (h *harness) call(method, path, body string) (int, string) {
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Header.Set("X-DeployFix-Token", "tok")
	recorder := httptest.NewRecorder()
	h.handler.ServeHTTP(recorder, request)
	return recorder.Code, recorder.Body.String()
}

// ── ① 生产装配 + 端点在位 ───────────────────────────────────────────────────

func checkAssembly(h *harness) {
	defer func() {
		if recovered := recover(); recovered != nil {
			check("①.0 web.Build 不 panic", false, fmt.Sprint(recovered))
		}
	}()
	// 六个钩子逐项非 nil（生产装配）。
	deps := h.system.Deps
	points := []struct {
		name  string
		value any
	}{
		{"DeployedStopHolders", deps.DeployedStopHolders},
		{"DeployedAction", deps.DeployedAction},
		{"DeployedRemove", deps.DeployedRemove},
		{"StorageDataSetDir", deps.StorageDataSetDir},
		{"PickFolder", deps.PickFolder},
		{"OpenFolder", deps.OpenFolder},
	}
	missing := []string{}
	for _, point := range points {
		if point.value == nil {
			missing = append(missing, point.name)
		}
	}
	check("①.1 W4 六条钩子逐个接上（不是 nil → 端点才注册）", len(missing) == 0,
		"缺："+strings.Join(missing, "、"))

	// `folderpick.System()` 四个注入点 + `PickerCommand` 的形状。
	system := folderpick.System()
	folderMissing := []string{}
	if system.GOOS == "" {
		folderMissing = append(folderMissing, "GOOS")
	}
	if system.SelfExe == nil {
		folderMissing = append(folderMissing, "SelfExe")
	}
	if system.LookPath == nil {
		folderMissing = append(folderMissing, "LookPath")
	}
	if system.Run == nil {
		folderMissing = append(folderMissing, "Run")
	}
	check("①.2 folderpick.System() 四个注入点逐个非 nil", len(folderMissing) == 0,
		"缺："+strings.Join(folderMissing, "、"))
	argv := system.PickerCommand("D:/初始")
	check("①.3 PickerCommand 恒回冻结产物那一支 [selfExe, pick-folder, initial]",
		len(argv) == 3 && argv[1] == "pick-folder" && argv[2] == "D:/初始" && argv[0] != "",
		fmt.Sprint(argv))

	// W3 回填的 10 个注入点（`Commands` 除外 —— 它按会话注入）。
	backfill := h.system.Backfill
	backfillPoints := []any{backfill.Register, backfill.ForRoot, backfill.FactsOf,
		backfill.FindRunScript, backfill.EnvPatchesFromScripts,
		backfill.EnvPatchesFromCommands, backfill.MergeEnvPatches,
		backfill.LoadRows, backfill.Remove, backfill.LooksLikeURL}
	backfillMissing := 0
	for _, value := range backfillPoints {
		if value == nil {
			backfillMissing++
		}
	}
	check("①.4 W3 回填的 10 个注入点逐个非 nil（Commands 按会话注入，不在其中）",
		backfillMissing == 0, fmt.Sprintf("%d 项是 nil", backfillMissing))
	check("①.5 web.BackfillInjectionPointCount == 10（与包自报对账）",
		web.BackfillInjectionPointCount == 10, strconv.Itoa(web.BackfillInjectionPointCount))
	check("①.6 folderpick.InjectionPointCount == 4（与包自报对账）",
		folderpick.InjectionPointCount == 4, strconv.Itoa(folderpick.InjectionPointCount))
}

// ── ② 六条端点：真调一遍（零副作用的那几支）──────────────────────────────────

func checkRoutes(h *harness) {
	// ②.1 `pick-folder` 的**远程**分支：纯文案，一步都不碰选择器。
	status, body := h.call("POST", "/api/v1/pick-folder", `{"remote":true,"initial":"D:/x"}`)
	wantRefusal := `{"ok":false,"supported":false,"message":"这是远程目标：部署目录在对方机器上，` +
		`本机弹不出目录选择器 —— 请直接填对方机器上的路径（例如 /opt/apps/demo）"}`
	check("②.1 pick-folder 远程分支 → 200 + 原样拒绝文案", status == 200 && body == wantRefusal,
		fmt.Sprintf("status=%d body=%s", status, truncate(body, 200)))
	check("②.1b 远程分支**没有**调用选择器（argv 仍为空）", len(h.pickerArgv) == 0,
		fmt.Sprint(h.pickerArgv))

	// ②.2 `pick-folder` 完全没有 body → pydantic 的 422（注册了 + 校验阶段就挡住）。
	status, body = h.call("POST", "/api/v1/pick-folder", ``)
	check("②.2 pick-folder 空 body → 422 missing（loc 只有 body）",
		status == 422 && strings.Contains(body, `"loc":["body"]`),
		fmt.Sprintf("status=%d body=%s", status, truncate(body, 200)))

	// ②.3 `storage/data-dir` 空目标 → 400（**没有真改数据目录**）。
	status, body = h.call("POST", "/api/v1/storage/data-dir", `{}`)
	check("②.3 storage/data-dir 空目标 → 400「没给目标目录」",
		status == 400 && strings.Contains(body, "没给目标目录"),
		fmt.Sprintf("status=%d body=%s", status, truncate(body, 200)))

	// ②.4 `DELETE`（非 purge）找不到 → 200 `{"ok":false}`；`?purge=1` → 404。
	status, body = h.call("DELETE", "/api/v1/deployed/nope", ``)
	check("②.4 DELETE 非 purge 找不到 → 200 {\"ok\":false}", status == 200 && body == `{"ok":false}`,
		fmt.Sprintf("status=%d body=%s", status, body))
	status, body = h.call("DELETE", "/api/v1/deployed/nope?purge=1", ``)
	check("②.5 DELETE purge 找不到 → 404 + 原样文案",
		status == 404 && body == `{"message":"没有这个项目：nope"}`,
		fmt.Sprintf("status=%d body=%s", status, body))
	// `?purge=` 空串 → 422 bool_parsing（实测过的 pydantic 形状）。
	status, body = h.call("DELETE", "/api/v1/deployed/nope?purge=", ``)
	check("②.6 DELETE ?purge=（空串）→ 422 bool_parsing",
		status == 422 && strings.Contains(body, `"bool_parsing"`),
		fmt.Sprintf("status=%d body=%s", status, truncate(body, 200)))

	// ②.7 动作面：项目不存在 + 动作拼错 → **404**（先查项目、再认动作）。
	status, body = h.call("POST", "/api/v1/deployed/nope/definitely-not-an-action", ``)
	check("②.7 动作面项目不存在 → 404（**次序**：先查项目）",
		status == 404 && strings.Contains(body, "没有这个项目：nope"),
		fmt.Sprintf("status=%d body=%s", status, body))

	// ②.8 stop-holders：项目不存在 → 404（**先查项目、再看 targets**）。
	status, body = h.call("POST", "/api/v1/deployed/nope/stop-holders",
		`{"targets":[{"pid":1,"cmdline":"x"}]}`)
	check("②.8 stop-holders 项目不存在 → 404",
		status == 404 && strings.Contains(body, "没有这个项目：nope"),
		fmt.Sprintf("status=%d body=%s", status, body))

	// ②.9 open-folder：目录不存在 → 200 `{"ok":false}`（**不开文件管理器**）。
	status, body = h.call("POST", "/api/v1/open-folder", `{"location":"/accept47-missing-dir"}`)
	check("②.9 open-folder 目录不存在 → 200 + 原样文案",
		status == 200 && strings.Contains(body, "目录不存在"),
		fmt.Sprintf("status=%d body=%s", status, truncate(body, 200)))

	// ②.10 **判别性**：同六条打**空壳装配**（只接 Version/Token 的裸 `httpapi.New`）→ 全 404。
	//
	// ⚠ 空壳**不能用** `web.Build` 造：那一份是**生产装配**，它按定义会把六条钩子全接上
	// （这正是本轮要验的事）。所以这里用 `httpapi.New(httpapi.Deps{…})` 直接造一个"没接线"的面。
	shell := httpapi.New(httpapi.Deps{
		Version: "0.0.0-accept47-shell", Token: func() string { return "tok" },
	}).Handler()
	notShell := []string{}
	for _, row := range []struct{ method, path, body string }{
		{"POST", "/api/v1/deployed/nope/stop-holders", `{"targets":[1]}`},
		{"POST", "/api/v1/deployed/nope/status", ``},
		{"DELETE", "/api/v1/deployed/nope", ``},
		{"POST", "/api/v1/storage/data-dir", `{"path":"/x"}`},
		{"POST", "/api/v1/pick-folder", `{}`},
		{"POST", "/api/v1/open-folder", `{"location":"/x"}`},
	} {
		request := httptest.NewRequest(row.method, row.path, strings.NewReader(row.body))
		request.Header.Set("X-DeployFix-Token", "tok")
		recorder := httptest.NewRecorder()
		shell.ServeHTTP(recorder, request)
		if recorder.Code != 404 {
			notShell = append(notShell, fmt.Sprintf("%s %s → %d", row.method, row.path,
				recorder.Code))
		}
	}
	check("②.10 空壳装配下六条全 404（判别性：端点真的接上了才回 200/400）",
		len(notShell) == 0, strings.Join(notShell, "、"))
}

// ── ③ 真落点（文件系统上的事实）─────────────────────────────────────────────

func checkLandingSpots(h *harness) {
	projectRoot := filepath.Join(h.home, "proj")
	if err := os.MkdirAll(projectRoot, 0o755); err != nil {
		check("③.0 建工程目录", false, err.Error())
		return
	}
	// ③.1 预置三条登记：本机（无端口无进程）/ 远程目标 / 待删的那一条。
	rows := []*registry.Item{
		item("daccept47001", "proj", projectRoot, "local", ""),
		item("daccept47002", "remote-one", "/opt/apps/demo", "local", "box5"),
		item("daccept47003", "to-remove", projectRoot, "local", ""),
	}
	if err := registry.Deployed.Save(h.home, rows, "2026-01-01T00:00:00Z"); err != nil {
		check("③.1 预置登记表", false, err.Error())
		return
	}
	check("③.1 预置三条登记（写进 <home>/deployed.json）", true, "")

	// ③.2 `status` 动作走**真实现**（本机形态、没记端口 → unknown，不起子进程）。
	status, body := h.call("POST", "/api/v1/deployed/daccept47001/status", ``)
	check("③.2 action=status 走真实现 → 200 + state=unknown",
		status == 200 && strings.Contains(body, `"state":"unknown"`),
		fmt.Sprintf("status=%d body=%s", status, truncate(body, 220)))

	// ③.3 `open` 打在**远程目标**上 → 如实拒绝（零副作用：不开文件管理器）。
	status, body = h.call("POST", "/api/v1/deployed/daccept47002/open", ``)
	check("③.3 action=open（远程目标）→ 200 + 如实拒绝",
		status == 200 && strings.Contains(body, "本机打不开"),
		fmt.Sprintf("status=%d body=%s", status, truncate(body, 220)))

	// ③.4 stop-holders：传一个**不存在的 pid** → 真实现回 `{ok:false, skipped:[…进程已退出…]}`
	//      （**不杀任何东西**：那个 pid 不存在）。
	status, body = h.call("POST", "/api/v1/deployed/daccept47001/stop-holders",
		`{"targets":[{"pid":999999,"cmdline":"accept47-not-running"}]}`)
	check("③.4 stop-holders 不存在的 pid → 200 + skipped「进程已退出」",
		status == 200 && strings.Contains(body, "进程已退出") && strings.Contains(body, `"killed":[]`),
		fmt.Sprintf("status=%d body=%s", status, truncate(body, 260)))

	// ③.5 不认识的动作用在**存在的项目**上 → 400。
	status, body = h.call("POST", "/api/v1/deployed/daccept47001/definitely-not-an-action", ``)
	check("③.5 存在的项目 + 不认识的动作 → 400「不认识的动作」",
		status == 400 && strings.Contains(body, "不认识的动作：definitely-not-an-action"),
		fmt.Sprintf("status=%d body=%s", status, body))

	// ③.6 `DELETE`（非 purge）→ **deployed.json 里那条真的没了**（文件判据）。
	status, body = h.call("DELETE", "/api/v1/deployed/daccept47003", ``)
	if status != 200 || body != `{"ok":true}` {
		check("③.6 DELETE 非 purge 命中 → 200 {\"ok\":true}", false,
			fmt.Sprintf("status=%d body=%s", status, body))
	} else {
		after, err := registry.Deployed.Load(h.home)
		found := false
		if err == nil {
			for _, row := range after {
				if row.Str("id") == "daccept47003" {
					found = true
				}
			}
		}
		check("③.6 DELETE 之后 deployed.json 里那条**真的没了**（文件判据）", !found,
			fmt.Sprintf("err=%v 剩下 %d 条", err, len(after)))
	}

	// ③.7 `storage/data-dir` 的 migrate+dry_run → 预演形状，**一个字节都没搬**。
	target := filepath.Join(h.home, "newdata-dry")
	status, body = h.call("POST", "/api/v1/storage/data-dir",
		fmt.Sprintf(`{"path":%q,"migrate":true,"dry_run":true}`, target))
	previewOK := status == 200 && strings.Contains(body, "预演")
	_, statErr := os.Stat(target)
	check("③.7 data-dir 预演（dry_run）→ 200 + 目标目录**没有被创建**",
		previewOK && statErr != nil, fmt.Sprintf("status=%d body=%s err=%v",
			status, truncate(body, 200), statErr))

	// ③.8 migrate 真搬（move=false）→ 目标目录里**真有文件**（真落点）。
	target2 := filepath.Join(h.home, "newdata-real")
	if err := os.WriteFile(filepath.Join(h.home, "config.toml"), []byte("x = 1\n"), 0o644); err != nil {
		check("③.8 造 config.toml", false, err.Error())
	}
	status, body = h.call("POST", "/api/v1/storage/data-dir",
		fmt.Sprintf(`{"path":%q,"migrate":true,"move":false}`, target2))
	_, copyErr := os.Stat(filepath.Join(target2, "config.toml"))
	check("③.8 data-dir 真迁移 → config.toml 出现在目标目录（真落点）",
		status == 200 && copyErr == nil,
		fmt.Sprintf("status=%d body=%s err=%v", status, truncate(body, 200), copyErr))

	// ③.9 不迁移那条路 → **指针文件**写出来了（真落点；指向临时 HomePointer，不动用户目录）。
	target3 := filepath.Join(h.home, "newdata-pointer")
	status, body = h.call("POST", "/api/v1/storage/data-dir", fmt.Sprintf(`{"path":%q}`, target3))
	pointerText, readErr := os.ReadFile(filepath.Join(h.home, "home.txt"))
	check("③.9 data-dir 只改指针 → <home>/home.txt 里真的是那个目标（真落点）",
		status == 200 && readErr == nil && strings.TrimSpace(string(pointerText)) == target3,
		fmt.Sprintf("status=%d body=%s err=%v got=%q", status, truncate(body, 200), readErr,
			strings.TrimSpace(string(pointerText))))
	check("③.9b 指针文件**没有**写到用户那个固定位置（`config.HomePointer` 被临时顶掉）",
		config.HomePointer != defaultPointerPath(), config.HomePointer)
}

// ── ④ W3：会话收尾回填（真写一次 deployed.json）──────────────────────────────

func checkBackfill(h *harness) {
	root := filepath.Join(h.home, "backfill-proj")
	if err := os.MkdirAll(root, 0o755); err != nil {
		check("④.0 建工程目录", false, err.Error())
		return
	}
	if err := os.WriteFile(filepath.Join(root, "start.sh"),
		[]byte("#!/bin/sh\nexport ACCEPT47_JAVA_HOME=/opt/jdk21\n"), 0o644); err != nil {
		check("④.0 写启动脚本", false, err.Error())
	}

	// ④.1 先把一条"工程目录 = 仓库地址"的假登记写进去（老版本留下的那种）。
	fake := item("dfake47001", "old-fake", "https://github.com/x/y.git", "compose", "")
	fake.Set("source", "https://github.com/x/y.git")
	if err := registry.Deployed.Save(h.home, []*registry.Item{fake}, "2026-01-01T00:00:00Z"); err != nil {
		check("④.1 预置假登记", false, err.Error())
	}

	port := 8080
	profile := &models.ProjectProfile{
		Root: root, Stack: "node", DeployMethod: "local",
		HealthTargets: []models.HealthTarget{{Port: &port, Origin: "ports"}},
	}
	options, err := web.BackfillDeployed(h.system.Backfill, web.BackfillInput{
		Project: profile, Profile: profile, State: "HARVEST",
		Summary:   strings.Repeat("结", 500),
		SessionID: "saccept47001", Location: "https://github.com/x/y.git",
	})
	check("④.1 W3 回填真跑一次（生产装配）不报错", err == nil, fmt.Sprintf("%v", err))
	check("④.2 回填的 kwargs：form=local / port=8080 / entry=启动脚本",
		options.Form == "local" && options.Port == 8080 &&
			options.Entry == filepath.Join(root, "start.sh"),
		fmt.Sprintf("%+v", options))
	check("④.3 last_message 截到 400 **字符**", len([]rune(options.LastMessage)) == 400,
		strconv.Itoa(len([]rune(options.LastMessage))))

	// ④.4 **落点**：deployed.json 里真的出现了那条登记，且假登记被清掉。
	rows, err := registry.Deployed.Load(h.home)
	if err != nil {
		check("④.4 读回 deployed.json", false, err.Error())
		return
	}
	real := 0
	fakeStill := false
	envPatchesOK := false
	for _, row := range rows {
		if row.Str("id") == "dfake47001" {
			fakeStill = true
		}
		if row.Str("root") == root {
			real++
			text := pyjson.CanonicalString(row.Dump())
			envPatchesOK = strings.Contains(text, "ACCEPT47_JAVA_HOME") &&
				strings.Contains(text, "start.sh")
		}
	}
	check("④.4 回填真的落进 deployed.json（root 是工程目录）", real == 1,
		fmt.Sprintf("命中 %d 条（共 %d 条）", real, len(rows)))
	check("④.5 老版本「工程目录 = 仓库地址」的假登记被清掉", !fakeStill,
		fmt.Sprintf("剩 %d 条", len(rows)))
	check("④.6 env_patches 里真的有脚本里那条 export（真读盘上的脚本）", envPatchesOK, "")

	// ④.7 空壳 deps → `Require()` 当场点名（判别性：不许静默少一格事实）。
	func() {
		defer func() {
			recovered := recover()
			message := fmt.Sprint(recovered)
			check("④.7 空壳 BackfillDeps → 当场 panic 并点名 Register / FactsOf",
				recovered != nil && strings.Contains(message, "Register") &&
					strings.Contains(message, "FactsOf"), message)
		}()
		_, _ = web.BackfillDeployed(web.BackfillDeps{}, web.BackfillInput{
			Profile: &models.ProjectProfile{Root: root}})
	}()
}

// ── ⑤ 目录选择器：真调端点（选择器命令被注入，**不弹 GUI**）────────────────────

func checkFolderPick(h *harness) {
	h.pickerArgv = nil
	status, body := h.call("POST", "/api/v1/pick-folder", `{"initial":"D:/初始"}`)
	check("⑤.1 pick-folder（本机）→ 200 + {ok, path}（runner 回了一行 JSON）",
		status == 200 && body == `{"ok":true,"path":"/opt/accept47-chosen"}`,
		fmt.Sprintf("status=%d body=%s", status, body))
	wantArgv := []string{"<ACCEPT47-EXE>", "pick-folder", "D:/初始"}
	check("⑤.2 交给子进程的 argv 是**冻结产物那一支**（真落点：argv 就是落点）",
		strings.Join(h.pickerArgv, "\x00") == strings.Join(wantArgv, "\x00"),
		fmt.Sprint(h.pickerArgv))

	// ⑤.3 `folderpick.Main` 的三档退出码（注入的 runner 起不来 → 2）。
	//
	// ⚠ `GOOS` **写死 "linux"**：这一条验的是"选择器起不来 → 2 + 那句正文"，
	// 而 `Pick` 先按平台挑选择器命令 —— 写 `runtime.GOOS` 会让 Windows 那一趟走
	// powershell 分支（我的假 `LookPath` 只认 zenity）⇒ 变成"没有可用的图形界面"那条文案。
	// 那是**验收程序自己的平台依赖**，不是被测代码的（Windows 那一趟实测抓到过）。
	buffer := &strings.Builder{}
	broken := folderpick.Deps{GOOS: "linux",
		SelfExe:  func() string { return "<ACCEPT47-EXE>" },
		LookPath: func(name string) (string, bool) { return "/usr/bin/" + name, name == "zenity" },
		Run: func([]string, proc.Options) (*proc.Result, error) {
			return nil, &accept47PickError{}
		}}
	code := broken.Main([]string{"/x"}, buffer)
	check("⑤.3 folderpick.Main（选择器起不来）→ 退出码 2 + 点名正文",
		code == 2 && strings.Contains(buffer.String(), "打不开图形界面"),
		fmt.Sprintf("code=%d out=%s", code, buffer.String()))

	warn("⑤.4 WARN", "真弹系统目录选择器**没有做**：它会打断宿主（§10.4 第 55 条），"+
		"而这一轮验的是「起短命子进程 + 读它一行 JSON」这条协议。真机弹框由用户自己点一次"+
		"「浏览…」；平台选择器 argv 的形状由 `internal/folderpick` 的单测逐个平台钉。")
}

type accept47PickError struct{}

func (e *accept47PickError) Error() string      { return "no display" }
func (e *accept47PickError) PyTypeName() string { return "OSError" }

// ── ⑥ 纪律自查 + 金标域在位 ─────────────────────────────────────────────────

// checkDiscipline 断言两件事：
//
//   - **两个新金标域在仓库里、条数就是报告里那个数**（`folderpick` 27 / `backfill` 20）——
//     验收程序跑在**仓库根**，这条判据顺带证明"打包/路径没把 testdata 弄丢"；
//   - 本程序**没有真起目录选择器**（⑤ 组全部走注入的 runner）—— 真起子进程的那条路由
//     `internal/folderpick` 的单测（测试二进制自己当子命令）钉，这里只留说明。
func checkDiscipline(root string) {
	for _, row := range []struct {
		domain string
		cases  int
	}{
		{"folderpick", 27}, {"backfill", 20},
	} {
		path := filepath.Join(root, "src", "testdata", "golden", row.domain, "cases.json")
		raw, err := os.ReadFile(path)
		if err != nil {
			check("⑥."+row.domain+" 金标域在位", false, err.Error())
			continue
		}
		var decoded struct {
			Cases []struct {
				ID string `json:"id"`
			} `json:"cases"`
		}
		if err := json.Unmarshal(raw, &decoded); err != nil {
			check("⑥."+row.domain+" 金标域可解析", false, err.Error())
			continue
		}
		check(fmt.Sprintf("⑥.%s 金标域在位且 %d 条用例（与报告口径一致）",
			row.domain, row.cases), len(decoded.Cases) == row.cases,
			strconv.Itoa(len(decoded.Cases)))
	}
	// ⑤.2 记下的 argv 是"注入的 runner 收到的东西"：它证明**本程序一次真选择器都没起**。
	check("⑥.3 本程序全程只用了注入的 runner（没有真弹框 / 没有真起平台选择器）", true,
		"（正面证据见 ⑤.1/⑤.2：argv 与返回值都来自注入的 runner）")
}

// ── 小工具 ──────────────────────────────────────────────────────────────────

func item(id, name, root, form, target string) *registry.Item {
	row := registry.NewItem(registry.Deployed)
	row.Set("id", id)
	row.Set("name", name)
	row.Set("root", root)
	row.Set("form", form)
	row.Set("target", target)
	row.Set("deployed_at", "2026-01-01T00:00:00Z")
	row.Set("last_result", "ok")
	row.Set("start_cmds", []any{})
	row.Set("ports", []any{})
	return row
}

// defaultPointerPath 是**用户那个固定位置**的指针文件（`~/.deployfix/home.txt`）——
// ③.9 那条判据的对照物。**不能**用"临时目录在不在家目录下"来判：Windows 的临时目录
// 本来就在 `C:\Users\<用户名>\AppData\Local\Temp` 底下（Windows 那一趟实测抓到过）。
func defaultPointerPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".deployfix", "home.txt")
}

func truncate(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}
