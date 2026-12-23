// Command m1containers 是 M1（容器后端抽象 + 私有镜像凭据 + 离线镜像包）的**真机验收**。
//
// 对应 docs/dev/deploy-coverage-plan.md §4.2 三张卡的「判据」栏：
//
//	P4′ 容器后端归一 + argv 构造（纯逻辑，任何机器都能跑）+ 真 podman 上的一条（缺则 SKIP）
//	E1  私有仓库凭据：一次性 DOCKER_CONFIG（目录存在性先验；真令牌不落盘这一条由单验钉）
//	E2  离线镜像包：目录解析与坏包识别（真 docker save → rmi → 拉起需要真 docker，缺则 SKIP）
//
// 为什么必须真机：判据是「子进程真的跑了吗、盘上真的剩下什么」，进程内假件只能证明
// 「我们以为」，证明不了「系统里发生了什么」。缺前置的项**自报 SKIP**，不假过。
//
// 用法：`m1containers.exe`（全通过 → ACCEPT_RESULT=PASS，退出码 0）
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"deployfix/src/internal/containercli"
	"deployfix/src/internal/proc"
	"deployfix/src/internal/selfcheck"
	"deployfix/src/internal/shellenv"
)

var (
	failures int
	skips    int
)

func check(name string, ok bool, detail string) {
	if ok {
		fmt.Printf("PASS  %s — %s\n", name, detail)
		return
	}
	failures++
	fmt.Printf("FAIL  %s — %s\n", name, detail)
}

func skip(name string, why string) {
	skips++
	fmt.Printf("SKIP  %s — %s\n", name, why)
}

// have 用 shellenv.LookPath 判「这条命令在不在」（不走 os/exec：源码守卫
// TestNoBareExecOutsideProcPackage 钉着「除 internal/proc 外不许直接用 os/exec」）。
func have(cmd string) bool { return shellenv.LookPath(cmd) != "" }

func main() { os.Exit(run()) }

func run() int {
	fmt.Println("== ① 容器后端归一（纯逻辑，任何机器都能跑） ==")
	for _, tc := range []struct{ name, want string }{
		{"docker", "docker"},
		{"podman", "podman"},
		{"nerdctl", "nerdctl"},
		{"docker-compose", "docker"},
		{"", "docker"},
		{"something-else", "docker"},
	} {
		got := containercli.BackendFromName(tc.name).Name
		check("①.1 BackendFromName("+tc.name+")", got == tc.want, "got="+got+" want="+tc.want)
	}

	fmt.Println("\n== ② docker 后端 argv 逐字节等于改造前的字面量 ==")
	legacy := map[string][]string{
		"inspect": {"docker", "inspect", "-f", "{{.Name}} {{.RestartCount}}", "abc123"},
		"build":   {"docker", "build", "-t", "deployfix-probe:latest", "."},
		"rm":      {"docker", "rm", "-f", "deployfix-probe-run"},
		"pull":    {"docker", "pull", "nginx:1.25"},
		"tag":     {"docker", "tag", "a:1", "b:2"},
		"imgins":  {"docker", "image", "inspect", "deployfix-probe:latest"},
	}
	b := containercli.BackendFromName("docker")
	got := map[string][]string{
		"inspect": b.InspectFormatMany("{{.Name}} {{.RestartCount}}", []string{"abc123"}),
		"build":   b.Build("deployfix-probe:latest", "", "."),
		"rm":      b.Rm("deployfix-probe-run"),
		"pull":    b.PullImage("nginx:1.25"),
		"tag":     b.Tag("a:1", "b:2"),
		"imgins":  b.ImageInspect("deployfix-probe:latest"),
	}
	for key, want := range legacy {
		check("②.1 "+key+" 逐字节", strings.Join(got[key], "\x01") == strings.Join(want, "\x01"),
			"got="+strings.Join(got[key], " ")+" want="+strings.Join(want, " "))
	}

	fmt.Println("\n== ③ podman / nerdctl 的 argv 换成各自 CLI ==")
	pod := containercli.BackendFromName("podman")
	podBuild := strings.Join(pod.Build("img:1", "Dockerfile", "."), " ")
	check("③.1 podman build", podBuild == "podman build -t img:1 -f Dockerfile .", podBuild)
	ner := containercli.BackendFromName("nerdctl")
	ps := ner.ComposePsFormat(nil)
	check("③.2 nerdctl compose ps 降级",
		ps.Degraded && strings.Join(ps.Argv, " ") == "nerdctl ps -a" && ps.Note != "",
		"argv="+strings.Join(ps.Argv, " ")+" note="+ps.Note)
	if have("podman") {
		res, err := proc.RunText([]string{"podman", "--version"}, proc.Options{Timeout: 20 * time.Second})
		ok := err == nil && res != nil && res.ReturnCode == 0
		detail := ""
		if res != nil {
			detail = strings.TrimSpace(res.Stdout + res.Stderr)
		} else if err != nil {
			detail = err.Error()
		}
		check("③.3 真 podman 存在", ok, detail)
	} else {
		skip("③.3 真 podman 上 dockerfile 验证", "本机没有 podman（缺前置）")
	}

	fmt.Println("\n== ④ E1 私有仓库凭据 ==")
	creds := selfcheck.RegistryCredsFromConfig(nil, func() map[string]string { return map[string]string{} })
	check("④.1 空配置 ⇒ 没有凭据（不建临时 DOCKER_CONFIG）", creds == nil, "空配置不该造出凭据")

	fmt.Println("\n== ⑤ E2 离线镜像包 ==")
	dir, err := os.MkdirTemp("", "df-m1-offline-")
	if err != nil {
		check("⑤.1 建临时目录", false, err.Error())
	} else {
		defer os.RemoveAll(dir)
		found, problem, _ := selfcheck.OfflineImageTarFor(dir, "nginx:1.25")
		check("⑤.1 空目录 ⇒ 没有命中、也不算坏包", found.Path == "" && problem == "",
			"path="+found.Path+" problem="+problem)
		// 非空文件 = 命中（路径返回、problem 空）。**坏包要到 docker load 那一刻才暴露**
		// （lookup 这一层不猜 tar 内容）；这里只钉"命中了"。
		tarPath := filepath.Join(dir, "nginx-1.25.tar")
		if err := os.WriteFile(tarPath, []byte("not a real tar"), 0o644); err != nil {
			check("⑤.2 造离线包", false, err.Error())
		} else {
			found, problem, _ := selfcheck.OfflineImageTarFor(dir, "nginx:1.25")
			check("⑤.2 非空 tar 命中（坏包留给 docker load 判）",
				found.Path == tarPath && problem == "", "path="+found.Path+" problem="+problem)
		}
		// 空文件 = 明确判坏（docker save 没写完那种）—— 这一档 lookup 就能认出，不许当"没找到"去联网。
		emptyPath := filepath.Join(dir, "redis-7.tar")
		if err := os.WriteFile(emptyPath, nil, 0o644); err != nil {
			check("⑤.3 造空包", false, err.Error())
		} else {
			_, problem, _ := selfcheck.OfflineImageTarFor(dir, "redis:7")
			check("⑤.3 空文件要如实报错（不静默联网）", problem != "", problem)
		}
	}

	// ⑥ 真 docker 上的 E2 往返：save → rmi → 用离线目录「拉」回来。缺 docker 时 SKIP。
	if !have("docker") {
		skip("⑥ E2 真 docker 往返（save→rmi→离线 load）", "本机没有 docker（缺前置）")
	} else if code, _ := runDocker("info", "--format", "{{.ServerVersion}}"); code != 0 {
		skip("⑥ E2 真 docker 往返（save→rmi→离线 load）", "docker 守护进程没起（缺前置）")
	} else {
		checkE2RoundTrip()
	}

	fmt.Printf("\n跳过 %d 项（缺前置）；失败 %d 项\n", skips, failures)
	if failures > 0 {
		fmt.Println("ACCEPT_RESULT=FAIL")
		return 1
	}
	fmt.Println("ACCEPT_RESULT=PASS")
	return 0
}

// runDocker 跑一条 docker 命令（走 internal/proc：源码守卫不许 os/exec）。
func runDocker(args ...string) (int, string) {
	res, err := proc.RunText(append([]string{"docker"}, args...), proc.Options{Timeout: 180 * time.Second})
	if err != nil {
		if res == nil {
			return -1, err.Error()
		}
		return res.ReturnCode, res.Stdout + res.Stderr
	}
	if res == nil {
		return -1, ""
	}
	return res.ReturnCode, res.Stdout + res.Stderr
}

// checkE2RoundTrip 是真机往返：把一个**本地已有的**小镜像 save 成 tar → rmi → 用离线目录
// 让 PullImage 从 tar 装回来（全程不联网），最后核对镜像真的回来了。
//
// 为什么挑本地已有镜像：离线包的生产方式就是「在有网机器上 save」——本机已有 alpine:3.20
// 就等价于那个前提；没有就先 pull 一个（这一步会联网，属验收的前置准备，不测产品行为）。
func checkE2RoundTrip() {
	image := "alpine:3.20"
	if code, _ := runDocker("image", "inspect", image); code != 0 {
		if code, out := runDocker("pull", image); code != 0 {
			skip("⑥.1 准备本地镜像", "拉不到 "+image+"（缺网络前置）："+strings.TrimSpace(out))
			return
		}
	}
	dir, err := os.MkdirTemp("", "df-m1-e2-")
	if err != nil {
		check("⑥.1 建离线目录", false, err.Error())
		return
	}
	defer os.RemoveAll(dir)
	tarPath := filepath.Join(dir, "alpine-3.20.tar")
	if code, out := runDocker("save", "-o", tarPath, image); code != 0 {
		check("⑥.1 docker save", false, strings.TrimSpace(out))
		return
	}
	check("⑥.1 docker save 出离线包", true, tarPath)
	if code, out := runDocker("rmi", "-f", image); code != 0 {
		check("⑥.2 docker rmi（模拟离线机器）", false, strings.TrimSpace(out))
		return
	}
	check("⑥.2 docker rmi 掉本地镜像", true, "已删 "+image)
	// 用**生产装配**（System）跑真 PullImage：它能覆盖 containercli 接缝 + proc 闸门。
	env := func(string) string { return "1" } // 闸门全开：这是验收，不是受限运行
	deps := selfcheck.System(selfcheck.SystemOptions{GateEnv: env})
	deps.OfflineImageDir = dir
	ok, why := selfcheck.PullImage(deps, image, 120, "", nil, func(string) {})
	check("⑥.3 离线目录命中并 load（不联网）", ok, why)
	if code, _ := runDocker("image", "inspect", image); code != 0 {
		check("⑥.4 镜像真的回来了", false, "rmi 之后没找回来")
	} else {
		check("⑥.4 镜像真的回来了", true, image)
	}
}
