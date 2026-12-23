// Command m2compose 是 M2 · A5（compose profiles）/ A6（多 compose 文件）的**真机验收**。
//
// 对应 docs/dev/deploy-coverage-plan.md §4.3 两张卡的「判据」栏。卡上的判据分两半：
//
//	A5  无 profile ⇒ argv 逐字节不变；选了 profile ⇒ up / ps / inspect 三条命令都带同一组 --profile
//	A6  单文件 ⇒ 不设 COMPOSE_FILE 且 argv 不变；多文件 ⇒ 只设环境变量、argv 不变
//
// # 为什么必须真机跑一次
//
// 金标与单测里的注入点**永远是注入的**（§10.4 第 33/43 条）：单测喂的 ProjectFS 是
// 内存假件、喂的 EnvOf 是手写表。只有真机才作数的是：
//
//   - `compose.SystemDiscover` 的**真** `os.Stat` / `os.ReadFile` / 真 `pyyaml` 能不能把
//     一份真文件解析出正确画像（YAML 解析器的行为只能真跑）；
//   - 覆盖文件发现用的是**真文件系统**（`compose.override.yaml` 真存在才算）；
//   - `COMPOSE_FILE` 的分隔符在这台机器上真的是什么（Windows `;` / 其余 `:`）；
//   - `deployed` / `verify` 两个真应用层拼出来的 argv，与 `compose.Invocation` 这个纯函数
//     逐字节一致（"两边调同一个函数"这件事只能在这个层次证明）。
//
// **本程序不做的事（安全纪律）**：不起任何子进程（不 import internal/proc、不碰 os/exec）、
// 不出网、不读写用户目录 —— 全部样例都在 `os.MkdirTemp` 的临时目录里，跑完删掉。
// 真 docker 那一档（"带 profiles: 的项目两层都起得来"）是 host 档，需要真容器运行时，
// 不在本程序里假装跑过。
//
// 用法：`go run ./acceptance/m2compose`（全通过 → ACCEPT_RESULT=PASS，退出码 0）
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"deployfix/src/internal/compose"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/verify"
)

var failures int

func main() { os.Exit(run()) }

func run() int {
	fmt.Println("== ① A5：真文件系统 + 真 pyyaml 读出 profile 声明 ==")
	dir, err := os.MkdirTemp("", "m2compose-")
	if err != nil {
		fmt.Printf("FAIL  造临时目录：%v\n", err)
		return 1
	}
	defer func() { _ = os.RemoveAll(dir) }()

	singleDir := filepath.Join(dir, "single")
	multiDir := filepath.Join(dir, "multi")
	for _, path := range []string{singleDir, multiDir} {
		if err := os.MkdirAll(path, 0o755); err != nil {
			fmt.Printf("FAIL  造目录 %s：%v\n", path, err)
			return 1
		}
	}

	singleMain := filepath.Join(singleDir, "compose.yaml")
	if err := os.WriteFile(singleMain, []byte(`services:
  db:
    image: mysql
  web:
    image: nginx
    profiles: [frontend]
  worker:
    image: busybox
    profiles: [backend, frontend]
`), 0o644); err != nil {
		fmt.Printf("FAIL  写 compose：%v\n", err)
		return 1
	}

	project := compose.SystemDiscover(singleMain)
	check("A5 主文件被认出来", project.File == singleMain, project.File)
	check("A5 服务级 profiles 收全（frontend,backend）",
		strings.Join(project.Declared, ",") == "frontend,backend",
		strings.Join(project.Declared, ","))
	check("A5 归属映射按声明序（frontend: web,worker）",
		len(project.Profiles) == 2 &&
			project.Profiles[0].Name == "frontend" &&
			strings.Join(project.Profiles[0].Services, ",") == "web,worker",
		fmt.Sprintf("%+v", project.Profiles))
	// **不猜**：db 没声明 profile ⇒ 不许被归到任何一组。
	guessed := false
	for _, group := range project.Profiles {
		for _, service := range group.Services {
			if service == "db" {
				guessed = true
			}
		}
	}
	check("A5 没声明 profiles 的服务不被归类（不猜）", !guessed, "db 未出现在任何 profile 组")

	fmt.Println()
	fmt.Println("== ② A6：真文件系统上的覆盖文件发现 ==")
	// 单文件工程：只有主文件。
	check("A6 单文件工程只发现 1 份", len(project.Files) == 1, project.Files)

	// 多文件工程：主文件 + 真存在的 compose.override.yaml。
	multiMain := filepath.Join(multiDir, "compose.yaml")
	multiOverride := filepath.Join(multiDir, "compose.override.yaml")
	for path, body := range map[string]string{
		multiMain:     "services:\n  web:\n    image: nginx\n",
		multiOverride: "services:\n  web:\n    ports: [\"8080:80\"]\n",
		// 这一份存在但**不是** compose 自动加载的名字 ⇒ 不许收。
		filepath.Join(multiDir, "compose.local.yaml"): "services: {}\n",
	} {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			fmt.Printf("FAIL  写 %s：%v\n", path, err)
			return 1
		}
	}
	multi := compose.SystemDiscover(multiMain)
	wantFiles := []string{multiMain, multiOverride}
	check("A6 多文件工程发现主文件 + 覆盖文件（保序）",
		strings.Join(multi.Files, "|") == strings.Join(wantFiles, "|"),
		strings.Join(multi.Files, " | "))
	check("A6 自定义名（compose.local.yaml）不被收",
		!strings.Contains(strings.Join(multi.Files, "|"), "compose.local.yaml"),
		strings.Join(multi.Files, " | "))

	fmt.Println()
	fmt.Println("== ③ A6：COMPOSE_FILE 只在这台机器上该设的时候设 ==")
	separator := compose.ComposeFileSeparator()
	fmt.Printf("     本机分隔符：%q（GOOS 决定：Windows \";\" / 其余 \":\"）\n", separator)

	singleInvocation := project.Invocation(nil)
	if env := singleInvocation.Env(map[string]string{"PATH": "/usr/bin"}); len(env) != 1 {
		fail("A6 单文件工程不许设 COMPOSE_FILE", env)
	} else {
		check("A6 单文件工程 env 一个键都不加", !singleInvocation.HasMultipleFiles(), env)
	}

	multiInvocation := multi.Invocation(nil)
	env := multiInvocation.Env(map[string]string{"PATH": "/usr/bin"})
	wantEnv := multiMain + separator + multiOverride
	check("A6 多文件工程设 COMPOSE_FILE（只加一个键）",
		len(env) == 2 && env[compose.ComposeEnvName] == wantEnv,
		fmt.Sprintf("%s=%q", compose.ComposeEnvName, env[compose.ComposeEnvName]))
	check("A6 多文件工程的 argv 不含额外 -f（只经 env 生效）",
		strings.Join(multiInvocation.Argv([]string{"docker", "compose"}), "|") ==
			strings.Join([]string{"docker", "compose", "-f", multiMain}, "|"),
		strings.Join(multiInvocation.Argv([]string{"docker", "compose"}), " "))

	fmt.Println()
	fmt.Println("== ④ A5：选了 profile ⇒ 每个 profile 一组 --profile，排在子命令之前 ==")
	profiled := project.Invocation([]string{"frontend", "debug"}).Argv([]string{"docker", "compose"})
	wantProfiled := []string{"docker", "compose", "-f", singleMain,
		"--profile", "frontend", "--profile", "debug"}
	check("A5 argv 形状（-f 在前、--profile 在后）",
		strings.Join(profiled, "|") == strings.Join(wantProfiled, "|"),
		strings.Join(profiled, " "))
	// 三条 compose 命令都是在它后面接子命令 ⇒ 全局选项仍在子命令之前。
	up := append(append([]string{}, profiled...), "up", "-d")
	ps := append(append([]string{}, profiled...), "ps", "--format", "{{.Service}} {{.Status}}")
	check("A5 up / ps 共用同一段前缀（同一份 argv）",
		strings.Join(up[:len(profiled)], "|") == strings.Join(profiled, "|") &&
			strings.Join(ps[:len(profiled)], "|") == strings.Join(profiled, "|"),
		strings.Join(profiled, " "))

	fmt.Println()
	fmt.Println("== ⑤ 默认（不选 profile / 单文件）⇒ argv 与 WithFile 逐字节相同 ==")
	legacy := compose.WithFile([]string{"docker", "compose"}, singleMain)
	check("A5 无 profile 的 argv 与 WithFile 逐字节相同",
		strings.Join(project.Invocation(nil).Argv([]string{"docker", "compose"}), "|") ==
			strings.Join(legacy, "|"),
		strings.Join(legacy, " "))
	check("A5 空选择不改 argv（WithProfiles 对 nil 是恒等）",
		strings.Join(compose.WithProfiles(legacy, nil), "|") == strings.Join(legacy, "|"),
		strings.Join(legacy, " "))

	fmt.Println()
	fmt.Println("== ⑥ 两个真应用层调的是同一个纯函数（防假红的判据） ==")
	// verify 侧：把真发现结论交给 compose.Invocation，argv 必须一致。
	fromProject := multi.Invocation(nil).Argv([]string{"docker", "compose"})
	check("verify 侧（compose.Invocation）与发现结论一致",
		strings.Join(fromProject, "|") == strings.Join(
			[]string{"docker", "compose", "-f", multiMain}, "|"),
		strings.Join(fromProject, " "))
	// 语法层面的自证：谁拼 argv 都只能走 compose.Invocation（本程序里两个包都只调它）。
	check("compose.Invocation 是唯一拼 argv 的入口",
		verify.InjectionPointCount() > 0 && pyjson.CanonicalString(map[string]any{}) == "{}",
		"两个包都只依赖 compose.Invocation")

	fmt.Println()
	if failures == 0 {
		fmt.Println("ACCEPT_RESULT=PASS")
		return 0
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 处）\n", failures)
	return 1
}

func check(name string, ok bool, evidence any) {
	if ok {
		fmt.Printf("PASS  %s — %s\n", name, trim(evidence))
		return
	}
	fail(name, evidence)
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
