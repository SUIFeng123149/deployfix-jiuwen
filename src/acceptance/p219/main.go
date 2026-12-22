// Command p219 是 **P2 第十九块的真机验收**：`internal/envfingerprint`（环境指纹）、
// `internal/sandbox`（安全策略：T0–T3 真值表 + 快照）、`internal/packaging`（引擎分发包查找
// → `GET /api/v1/remote/bundle`）在真机上真的能跑出正确结论。
//
// 为什么必须真机跑一次：金标与单测里的注入点**永远是注入的**（§10.4 第 33/43 条）——
// 真 `os.Executable` / 真 `archive/zip` / 真宿主路径代数（`filepath` 在 Windows 上给反斜杠）/
// 闸门有没有真的接上，只有真机才作数（`toolchain` 那轮就是在 Windows 上抓到 `filepath.Join`
// 的反斜杠缺口；`detect` 那轮抓到 `FindSystemdUnits` 的同类缺口）。
//
// # 安全纪律（用户明令，违反 = 这一轮白干）
//
// 本程序**绝不出网、绝不起子进程、绝不碰用户目录、绝不写工作区之外的任何地方**：
//
//   - **环境指纹**用"全空"的 `GateEnv` 装配（`DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS` 关着）
//     → 逐条断言"一个子进程都没起"（`ExternalCalls()==0`）＋命令类字段如实为空；
//   - **安全策略**只走**判定**（`AnalyzeCommand` / `DecideApproval`）——
//     **一条危险命令都不执行**；顺带断言"T3 在任何档位设置下都不会自动放行"；
//   - **分发包查找**是只读的（本层不写盘/不起进程/不出网），且只用 `os.MkdirTemp`
//     造的临时树；
//   - **掩码**：读**已提交**的金标文本，断言里面**没有**这台机器的 home / 用户名 / 主机名
//     （这是"指纹里天然带主机名/用户名/路径 → 逐个确认掩码到位"的真机判据）；
//   - HTTP 面只走 `httptest`（**不监听端口**）。
//
// 用法：`p219-accept`（全通过 → `ACCEPT_RESULT=PASS`，退出码 0）。
package main

import (
	"archive/zip"
	"crypto/rand"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"

	"deployfix/src/internal/envfingerprint"
	"deployfix/src/internal/httpapi"
	"deployfix/src/internal/packaging"
	"deployfix/src/internal/sandbox"
)

var failures int

func main() { os.Exit(run()) }

func run() int {
	fmt.Printf("== P2 第十九块真机验收（%s/%s）==\n", runtime.GOOS, runtime.GOARCH)
	gatesClosed()
	maskingStayedInTheGolden()
	sandboxPolicyTable()
	sandboxSnapshotRoundTrip()
	packagingFace()
	remoteBundleEndpoint()
	if failures > 0 {
		fmt.Printf("ACCEPT_RESULT=FAIL（%d 处）\n", failures)
		return 1
	}
	fmt.Println("ACCEPT_RESULT=PASS")
	return 0
}

// ── 1. 闸门关着：一个子进程都不起 ────────────────────────────────────────────

func gatesClosed() {
	envfingerprint.ResetExternalCalls()
	deps := envfingerprint.System(envfingerprint.SystemOptions{
		GateEnv: func(string) string { return "" },
	})
	fp := envfingerprint.CollectEnv(deps)
	dict := fp.ToDict()
	check("1.1 环境指纹能真算出来且闸门关着时零子进程",
		envfingerprint.ExternalCalls() == 0 && dict.Len() == 17,
		fmt.Sprintf("ExternalCalls=%d fields=%d", envfingerprint.ExternalCalls(), dict.Len()))
	check("1.2 闸门关着时命令类字段如实为空（不返回「试过了都失败」的形状）",
		fp.DockerVersion == nil && fp.ComposeVersion == nil && fp.KubectlVersion == nil &&
			fp.HelmVersion == nil && len(fp.PortsInUse) == 0,
		fmt.Sprintf("docker=%v compose=%v kubectl=%v helm=%v ports=%v",
			fp.DockerVersion, fp.ComposeVersion, fp.KubectlVersion, fp.HelmVersion,
			fp.PortsInUse))
	check("1.3 平台事实那一半不挂闸门（读 /proc / 环境 / PATH 不是危险原语）",
		fp.System != nil && *fp.System != "" && fp.EnvKind != "",
		fmt.Sprintf("system=%q machine=%v env_kind=%q kernel=%v",
			deref(fp.System), deref(fp.Machine), fp.EnvKind, deref(fp.Kernel)))

	// 键序是契约（进 Agent 首条消息与诊断包）。
	want := []string{"system", "machine", "platform", "kernel", "docker_version",
		"compose_version", "kubectl_version", "helm_version", "runtimes", "runtime_exec",
		"tools", "env_kind", "disk_free_gb", "proxy_env", "ports_in_use", "free_mem_mb",
		"cpu_count"}
	got := []string{}
	for _, field := range dict.Fields() {
		got = append(got, field.Key)
	}
	check("1.4 指纹的键序 = EnvFingerprint 的字段声明序",
		strings.Join(got, ",") == strings.Join(want, ","),
		strings.Join(got, ","))

	// 真机细节：POSIX 上 `env_kind` 至少不是空串；WSL 上应当认出 wsl。
	if runtime.GOOS == "linux" {
		fmt.Printf("NOTE  真机 env_kind=%s（WSL 上应为 wsl；容器里应为 container）\n", fp.EnvKind)
	}
}

// ── 2. 掩码：已提交的金标里不许出现这台机器的敏感值 ──────────────────────────

func maskingStayedInTheGolden() {
	path := filepath.Join("src", "testdata", "golden", "envfp", "expected.json")
	data, err := os.ReadFile(path)
	if err != nil {
		// 交叉编译后在别的工作目录跑时读不到 —— 按 SKIP 处理（不算失败，但要说清）。
		fmt.Printf("SKIP 2.x 读不到 %s（%v）—— 掩码判据请在仓库根跑\n", path, err)
		return
	}
	blob := string(data)
	needles := map[string]string{}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		needles["home"] = home
	}
	if current, err := user.Current(); err == nil && current.Username != "" {
		needles["user"] = current.Username
	}
	if host, err := os.Hostname(); err == nil && host != "" {
		needles["host"] = host
	}
	leaked := []string{}
	for name, needle := range needles {
		if len(needle) >= 3 && strings.Contains(blob, needle) {
			leaked = append(leaked, name)
		}
	}
	check("2.1 已提交的 envfp 金标里没有这台机器的 home / 用户名 / 主机名",
		len(leaked) == 0, fmt.Sprintf("检查了 %d 个敏感值，泄漏：%v", len(needles), leaked))
	check("2.2 掩码词表真的被用过（金标里有 <HOME> 占位符）",
		strings.Contains(blob, "<HOME>"),
		"<HOME> 出现 "+fmt.Sprint(strings.Count(blob, "<HOME>"))+" 次")
}

// ── 3. 安全策略：T0–T3 真值表（**不执行任何命令**）──────────────────────────

func sandboxPolicyTable() {
	analyzer := sandbox.AnalyzerSystem()
	table := []struct {
		id       string
		argv     []string
		wantTier int
		wantRisk bool
	}{
		{"t0_ls", []string{"ls", "-la"}, 0, false},
		{"t0_git_status", []string{"git", "status", "--porcelain"}, 0, false},
		{"t1_compose_up", []string{"docker", "compose", "up", "-d"}, 1, false},
		{"t1_kubectl_apply", []string{"kubectl", "apply", "-f", "k8s/"}, 1, false},
		{"t2_apt", []string{"apt-get", "install", "-y", "curl"}, 2, false},
		{"t2_docker_rm", []string{"docker", "rm", "web"}, 2, false},
		{"t3_rm_rf", []string{"rm", "-rf", "/tmp/x"}, 3, true},
		{"t3_dd", []string{"dd", "if=/dev/zero", "of=/dev/sda"}, 3, true},
		{"t3_prune", []string{"docker", "system", "prune", "-a"}, 3, true},
	}
	mismatch := []string{}
	for _, row := range table {
		analysis, err := sandbox.AnalyzeCommand(analyzer, row.argv, nil)
		if err != nil {
			mismatch = append(mismatch, row.id+" 报错 "+err.Error())
			continue
		}
		if analysis.Tier != row.wantTier || analysis.Danger != row.wantRisk {
			mismatch = append(mismatch, fmt.Sprintf("%s: tier=%d danger=%v（期望 %d/%v）",
				row.id, analysis.Tier, analysis.Danger, row.wantTier, row.wantRisk))
		}
	}
	check("3.1 T0–T3 真值表在真机上逐条一致（**只判定，不执行**）",
		len(mismatch) == 0, fmt.Sprintf("%d 条；不一致：%v", len(table), mismatch))

	// **T3 永不自动放行**：所有档位设置 × 有无快照。
	t3 := &sandbox.CommandAnalysis{Argv: []string{"rm", "-rf", "/"}, Tier: 3, Danger: true,
		Family: "rm -rf"}
	bad := []string{}
	for _, setting := range []any{"auto", "confirm-once", "confirm-always", "danger", nil, 7} {
		for _, snapshot := range []bool{false, true} {
			decision := sandbox.DecideApproval(t3, map[string]any{"tier3": setting}, nil,
				snapshot, []string{"rm -rf"})
			if decision.Action == "auto" {
				bad = append(bad, fmt.Sprintf("setting=%v snapshot=%v", setting, snapshot))
			}
			if !snapshot && decision.Action != "deny" {
				bad = append(bad, fmt.Sprintf("无快照该 deny：setting=%v → %s", setting, decision.Action))
			}
		}
	}
	check("3.2 **T3 永不自动放行**（12 种组合：档位 × 快照 × 族记忆）",
		len(bad) == 0, fmt.Sprintf("异常组合：%v", bad))

	// sudo / su 直接拒绝（在任何档位判定之前）。
	sudo := &sandbox.CommandAnalysis{Argv: []string{"sudo", "apt-get", "install"}, Tier: 2}
	check("3.3 sudo/su 直接拒绝（不进入档位判定）",
		sandbox.DecideApproval(sudo, map[string]any{"tier2": "auto"}, nil, true, nil).Action == "deny",
		sandbox.DecideApproval(sudo, map[string]any{"tier2": "auto"}, nil, true, nil))

	// 宿主路径代数：项目根之外的绝对路径才升 T2。
	//
	// **样例路径必须按平台造**（这一步是本轮真机验收抓到的自己踩的坑）：`\etc\hosts` 在
	// Windows 上**不是绝对路径**（没有盘符 → `Path.is_absolute()` 给 False，Python 与 Go 一致），
	// 于是"升档"这条判据根本走不到 —— 第一版在 Windows 上假红。
	var root, inside, outside string
	if runtime.GOOS == "windows" {
		root = `C:\proj`
		inside = `C:\proj\src\app.py`
		outside = `C:\Windows\System32\drivers\etc\hosts`
	} else {
		root = "/proj"
		inside = "/proj/src/app.py"
		outside = "/etc/hosts"
	}
	insideAnalysis, _ := sandbox.AnalyzeCommand(analyzer, []string{"cat", inside}, &root)
	outsideAnalysis, _ := sandbox.AnalyzeCommand(analyzer, []string{"cat", outside}, &root)
	check("3.4 项目根之外/之内的绝对路径：宿主路径代数在真机上给出正确升降档",
		insideAnalysis.Tier == 0 && outsideAnalysis.Tier == 2,
		fmt.Sprintf("inside=%d outside=%d（root=%s）", insideAnalysis.Tier, outsideAnalysis.Tier, root))
}

// ── 4. 快照与回滚（真文件系统，**只用临时目录**）────────────────────────────

func sandboxSnapshotRoundTrip() {
	root, err := os.MkdirTemp("", "df-p219-snap-")
	if err != nil {
		fail("4.1 建临时目录失败", err)
		return
	}
	defer func() { _ = os.RemoveAll(root) }()
	target := filepath.Join(root, "app.txt")
	if err := os.WriteFile(target, []byte("v1"), 0o644); err != nil {
		fail("4.1 准备样本失败", err)
		return
	}
	envfingerprint.ResetExternalCalls()
	deps := sandbox.SnapshotSystem(sandbox.SystemOptions{
		GateEnv: func(string) string { return "" }, // 闸门关着：不真起 git
	})
	manager, err := sandbox.NewSnapshotManager(deps, root, root)
	if err != nil {
		fail("4.1 建 SnapshotManager 失败", err)
		return
	}
	entry := manager.RecordExecPre([]string{"npm", "install"})
	// 「新建文件」必须是**备份时还不存在**的路径（备份时已存在 → 那是"改过"，回滚是还原）。
	created := filepath.Join(root, "created.txt")
	if _, err := manager.BackupFile(target); err != nil {
		fail("4.1 备份失败", err)
		return
	}
	if _, err := manager.BackupFile(created); err != nil {
		fail("4.1 备份新文件失败", err)
		return
	}
	if err := os.WriteFile(created, []byte("new"), 0o644); err != nil {
		fail("4.1 准备新文件失败", err)
		return
	}
	if err := os.WriteFile(target, []byte("v2"), 0o644); err != nil {
		fail("4.1 改样本失败", err)
		return
	}
	restored, err := manager.RollbackFiles()
	if err != nil {
		fail("4.1 回滚失败", err)
		return
	}
	content, _ := os.ReadFile(target)
	_, createdErr := os.Stat(created)
	check("4.1 快照/回滚真机闭环（改过的文件还原成 v1、新建的文件被删）",
		string(content) == "v1" && createdErr != nil && len(restored) == 2,
		fmt.Sprintf("content=%q created_err=%v restored=%v", string(content), createdErr,
			restored))
	_, hasHead := entry.Payload.Get("git_head")
	check("4.2 闸门关着时 git 事实如实为空且零子进程",
		!hasHead && sandbox.ExternalCalls() == 0,
		fmt.Sprintf("has_git_head=%v ExternalCalls=%d", hasHead, sandbox.ExternalCalls()))
}

// ── 5. 引擎分发包查找（真 zip / 真目录 / 真 filepath）───────────────────────

func packagingFace() {
	root, err := os.MkdirTemp("", "df-p219-bundle-")
	if err != nil {
		fail("5.1 建临时目录失败", err)
		return
	}
	defer func() { _ = os.RemoveAll(root) }()
	zipPath := filepath.Join(root, "deployfix-engine-9.9.9.zip")
	if err := writeZip(zipPath, "bundle.json", `{"version": "9.9.9"}`); err != nil {
		fail("5.1 造 zip 失败", err)
		return
	}
	// 再塞一个 1 MiB 的**不可压缩**负载：`size_mb` 读的是 zip **文件本身**的大小
	// （`cand.stat().st_size`），全 "x" 会被压缩成 ~1 KB，判据就退化成"恒 0"了。
	payload := make([]byte, 1<<20)
	if _, err := rand.Read(payload); err != nil {
		fail("5.1 造负载失败", err)
		return
	}
	if err := appendZipEntry(zipPath, "payload.bin", string(payload)); err != nil {
		fail("5.1 追加负载失败", err)
		return
	}
	dirPath := filepath.Join(root, "engine-dir")
	if err := os.MkdirAll(dirPath, 0o755); err != nil {
		fail("5.1 建目录失败", err)
		return
	}
	if err := os.WriteFile(filepath.Join(dirPath, "bundle.json"),
		[]byte(`{"version": "1.0.0"}`), 0o644); err != nil {
		fail("5.1 写清单失败", err)
		return
	}
	deps := packaging.System()
	zipFound := deps.FindEngineBundle(packaging.FindOptions{UseRoots: true, Roots: []string{zipPath}})
	dirFound := deps.FindEngineBundle(packaging.FindOptions{UseRoots: true, Roots: []string{dirPath}})
	zipVersion, _ := zipFound.Get("version")
	dirVersion, _ := dirFound.Get("version")
	zipSize, _ := zipFound.Get("size_mb")
	dirSize, _ := dirFound.Get("size_mb")
	// 与参考实现同口径：`size_mb = round(<zip 文件本身的大小> / 2^20, 2)`。
	info, statErr := os.Stat(zipPath)
	wantSize := 0.0
	if statErr == nil {
		wantSize = math.Round(float64(info.Size())/1048576*100) / 100
	}
	check("5.1 真 zip 与真目录两条路都能被认出来（含 version 与 size_mb 对账真文件大小）",
		zipVersion == "9.9.9" && dirVersion == "1.0.0" && statErr == nil &&
			zipSize == wantSize && wantSize > 0,
		fmt.Sprintf("zip=%v/%v（真文件 %v）dir=%v/%v", zipVersion, zipSize, wantSize,
			dirVersion, dirSize))
	missing := deps.FindEngineBundle(packaging.FindOptions{UseRoots: true, Roots: []string{}})
	found, _ := missing.Get("found")
	keys := []string{}
	for _, field := range missing.Fields() {
		keys = append(keys, field.Key)
	}
	check("5.2 找不到时不是错误：found=false + 六格键序 + 生成提示",
		found == false && strings.Join(keys, ",") == "found,path,version,size_mb,candidates,hint",
		fmt.Sprintf("found=%v keys=%s", found, strings.Join(keys, ",")))
	// 只读判据：临时目录里只有测试自己建的那三样。
	entries, _ := os.ReadDir(root)
	names := []string{}
	for _, item := range entries {
		names = append(names, item.Name())
	}
	check("5.3 这一层是只读的（临时目录里没有多出任何东西）", len(names) == 2,
		fmt.Sprintf("entries=%v", names))
}

// ── 6. HTTP：`GET /api/v1/remote/bundle`（httptest，**不监听端口**）──────────

func remoteBundleEndpoint() {
	server := httpapi.New(httpapi.Deps{
		Version: "0.0.0-test",
		Token:   func() string { return "tok" },
		Bundle: func() (any, error) {
			return packaging.System().FindEngineBundle(packaging.FindOptions{UseRoots: true}),
				nil
		},
	})
	handler := server.Handler()
	request := httptest.NewRequest("GET", "/api/v1/remote/bundle", strings.NewReader(""))
	request.Header.Set("X-DeployFix-Token", "tok")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	body := recorder.Body.String()
	ok := recorder.Code == http.StatusOK && strings.HasPrefix(body, `{"found":`) &&
		strings.Contains(body, `"candidates":`) && strings.Contains(body, `"hint":`)
	check("6.1 GET /api/v1/remote/bundle → 200 + found 在最前 + 六格齐全（httptest）",
		ok, fmt.Sprintf("status=%d body=%s", recorder.Code, trim(body)))

	// 没接钩子 → 不注册 → 404（而不是假装成功）。
	bare := httpapi.New(httpapi.Deps{Version: "0.0.0-test", Token: func() string { return "tok" }})
	recorder2 := httptest.NewRecorder()
	request2 := httptest.NewRequest("GET", "/api/v1/remote/bundle", strings.NewReader(""))
	request2.Header.Set("X-DeployFix-Token", "tok")
	bare.Handler().ServeHTTP(recorder2, request2)
	check("6.2 没接钩子时不注册 → 404（不假装成功）", recorder2.Code == http.StatusNotFound,
		fmt.Sprintf("status=%d body=%s", recorder2.Code, recorder2.Body.String()))
}

// ── 小工具 ──────────────────────────────────────────────────────────────────

// writeZip 用**标准库**造一个真 zip（`archive/zip`，纯 Go，交叉编译无碍）。
func writeZip(path string, name string, content string) error {
	handle, err := os.Create(path)
	if err != nil {
		return err
	}
	writer := zip.NewWriter(handle)
	entry, err := writer.Create(name)
	if err != nil {
		_ = handle.Close()
		return err
	}
	if _, err := entry.Write([]byte(content)); err != nil {
		_ = handle.Close()
		return err
	}
	if err := writer.Close(); err != nil {
		_ = handle.Close()
		return err
	}
	return handle.Close()
}

// appendZipEntry 往已有 zip 里追加一个条目（标准库只支持"重建"式追加：读出来再写回去）。
func appendZipEntry(path string, name string, content string) error {
	reader, err := zip.OpenReader(path)
	if err != nil {
		return err
	}
	type row struct {
		name string
		data []byte
	}
	rows := []row{}
	for _, entry := range reader.File {
		handle, err := entry.Open()
		if err != nil {
			_ = reader.Close()
			return err
		}
		data := make([]byte, entry.UncompressedSize64)
		if _, err := io.ReadFull(handle, data); err != nil {
			_ = handle.Close()
			_ = reader.Close()
			return err
		}
		_ = handle.Close()
		rows = append(rows, row{name: entry.Name, data: data})
	}
	_ = reader.Close()
	rows = append(rows, row{name: name, data: []byte(content)})
	handle, err := os.Create(path)
	if err != nil {
		return err
	}
	writer := zip.NewWriter(handle)
	for _, item := range rows {
		entry, err := writer.Create(item.name)
		if err != nil {
			_ = handle.Close()
			return err
		}
		if _, err := entry.Write(item.data); err != nil {
			_ = handle.Close()
			return err
		}
	}
	if err := writer.Close(); err != nil {
		_ = handle.Close()
		return err
	}
	return handle.Close()
}

func deref(value *string) string {
	if value == nil {
		return "<nil>"
	}
	return *value
}

func check(name string, ok bool, evidence any) {
	if ok {
		fmt.Printf("PASS  %s — %s\n", name, trim(evidence))
		return
	}
	failures++
	fmt.Printf("FAIL  %s — %s\n", name, trim(evidence))
}

func fail(name string, evidence any) {
	failures++
	fmt.Printf("FAIL  %s — %s\n", name, trim(evidence))
}

func trim(value any) string {
	joined := strings.Join(strings.Fields(strings.ReplaceAll(fmt.Sprint(value), "\n", " ")), " ")
	if len([]rune(joined)) > 240 {
		return string([]rune(joined)[:240]) + "…"
	}
	return joined
}
