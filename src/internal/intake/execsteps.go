package intake

import (
	"errors"
	"path/filepath"
	"strconv"
	"strings"

	"deployfix/src/internal/compose"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/shellenv"
)

// 本文件是 M6 · N5「无 LLM 的确定性部署档」（docs/dev/deploy-coverage-plan.md §4.7）
// 的**可执行步骤面**：把画像翻成"真的能敲下去的 argv 序列"。
//
// # 为什么必须有这一层（防分叉的唯一办法）
//
// 卡里点名的停手条件：`directexec` 里出现**自己拼的** `docker compose` / 启动命令就停手，
// 改为「在 `intake` / `compose` 里加一个函数」。本文件就是那个函数。
//
// 它与人读的 `DeriveLocalSteps` **同源不同面**：
//
//	DeriveLocalSteps  给人看（`npm ci (或 npm install)`、`python app.py / main.py 等入口`）
//	DeriveExecSteps   给执行器跑（`["npm","ci"]`、`["python","app.py"]`，**不带括注**）
//
// 两者共用同一批判据函数（`nodePM` / `pyPM` / `findPythonEntry` / `Makefile` 目标选择 /
// `MavenPort` 同族的 `mvnw` 判定 / `shellenv.ScriptArgv`）—— 于是"选哪个包管理器、
// 哪个入口、哪个脚本"**只有一份判断**，人读与执行不会各说一套。
//
// # 只给能确定的命令（不猜）
//
// 推导不出**唯一** argv 的地方一律**如实回错**（`ErrExecStepsUnsupported`），绝不回落成
// 一条"看起来像"的命令：
//
//   - maven / gradle 的启动命令要 `target/*.jar` / `build/libs/*.jar` 这种**构建后才知道**的
//     通配路径（DeriveLocalSteps 给的是 `java -jar target/*.jar` 这句人话）⇒ 本档不猜；
//   - 纯静态站的端口照"不猜"：没给 `--port` 就不给命令；
//   - 认不出的 local 子类 / 认不出的脚本解释器 ⇒ 回错并点名原因。
//
// 回错由 directexec 原样转述给用户（失败只报事实 + 指向 `diagnose`）。

// ErrExecStepsUnsupported 是"这一档推导不出可执行命令"的哨兵（错误正文写清缺什么）。
var ErrExecStepsUnsupported = errors.New("推导不出可执行步骤")

// ExecStep 是一条**可执行**步骤（directexec 的唯一命令来源）。
//
// 三个字段就是卡上要求的"命令 / cwd / 说明"，另加两格执行语义：
//   - `Background` = 常驻服务（起完不阻塞，靠后续验证判定成败）；
//   - `TimeoutSeconds` = 前台步骤的超时（0 = 由调用方默认）。
type ExecStep struct {
	// Argv 命令（首项是可执行文件/解释器）。
	Argv []string
	// Dir 工作目录。
	Dir string
	// Note 这一步在做什么（用户可见的一句话）。
	Note string
	// Background 常驻服务（`compose up -d` 是"短命命令"，为 false；`npm run dev` 为 true）。
	Background bool
	// TimeoutSeconds 前台步骤超时（秒；0 = 默认）。
	TimeoutSeconds int
	// ExtraEnv 只对**这一步子进程**生效的环境变量（compose 多文件工程的 `COMPOSE_FILE`；
	// 空 = 一个键都不加）。由 `compose.Invocation.Env` 这唯一实现给出，本层不另拼。
	ExtraEnv map[string]string
}

// DeriveExecSteps 把画像翻成**有序可执行步骤**（只支持 compose / local / script 三形态）。
//
// `port` 是部署时由用户指定的端口（`--port`；0 = 没指定）。只有纯静态站需要它，
// 其余形态按"不猜"原则原样忽略。
func (d Deps) DeriveExecSteps(profile *models.ProjectProfile, port int) ([]ExecStep, error) {
	if profile == nil {
		return nil, ErrExecStepsUnsupported
	}
	switch profile.DeployMethod {
	case "compose":
		return d.execComposeSteps(profile)
	case "script":
		return d.execScriptSteps(profile)
	case "local":
		return d.execLocalSteps(profile, port)
	}
	return nil, errors.New(ErrExecStepsUnsupported.Error() + "：本档只覆盖 compose / local / script 三形态（这个项目是 `" +
		profile.DeployMethod + "`）——请用 Agent 档，或先跑 deployfix diagnose 定位")
}

// execComposeSteps compose 形态只有一步：`<compose 命令> [-f 主文件] up -d`。
//
// argv 与 env 都来自 `compose.Invocation`（**唯一纯函数**：与 verify / deployed 的启停面
// 同一份）——这里绝不自己 append `-f` / `--profile` / `COMPOSE_FILE`。
func (d Deps) execComposeSteps(profile *models.ProjectProfile) ([]ExecStep, error) {
	if profile.ComposeFile == nil || *profile.ComposeFile == "" {
		return nil, errors.New(ErrExecStepsUnsupported.Error() + "：compose 形态没有认到主 compose 文件")
	}
	base, err := d.ComposeCmd()
	if err != nil {
		return nil, errors.New(ErrExecStepsUnsupported.Error() + "：本机 compose 命令探测失败（" + err.Error() + "）")
	}
	invocation := compose.Invocation{File: *profile.ComposeFile}
	argv := append(invocation.Argv(base), "up", "-d")
	return []ExecStep{{
		Argv: argv, Dir: profile.Root,
		Note:     "起容器（" + strings.Join(argv, " ") + "）",
		ExtraEnv: invocation.Env(map[string]string{}),
	}}, nil
}

// execScriptSteps script 形态：用 `shellenv.ScriptArgv` 选解释器（与人读的那条同一实现）。
func (d Deps) execScriptSteps(profile *models.ProjectProfile) ([]ExecStep, error) {
	script := d.FindScript(profile.Root, "")
	if script == nil {
		script = d.FindRunScript(profile.Root, "")
	}
	if script == nil {
		return nil, errors.New(ErrExecStepsUnsupported.Error() + "：script 形态没有找到启动脚本")
	}
	plan := shellenv.ScriptArgv(*script, "", d.Which)
	if !plan.OK() {
		reason := plan.Reason
		if strings.TrimSpace(reason) == "" {
			reason = "未知原因"
		}
		return nil, errors.New(ErrExecStepsUnsupported.Error() + "：" + reason)
	}
	return []ExecStep{{
		Argv: plan.Argv, Dir: profile.Root, Background: true,
		Note: "按平台的解释器跑启动脚本（" + strings.Join(plan.Argv, " ") + "）",
	}}, nil
}

// execLocalSteps local 形态：**构建步骤前台、启动步骤常驻**。
//
// 子类判定用画像的 `LocalHint`（`discover` 已经认过一遍；这里不重认），工具选择复用
// `DeriveLocalSteps` 用的同一批函数。
func (d Deps) execLocalSteps(profile *models.ProjectProfile, port int) ([]ExecStep, error) {
	root := profile.Root
	kind := profile.LocalHint
	switch kind {
	case "node":
		return d.execNodeSteps(root)
	case "python":
		return d.execPythonSteps(root)
	case "go":
		return d.execGoSteps(root)
	case "make":
		return d.execMakeSteps(root)
	case LocalHintStatic:
		return d.execStaticSteps(root, port)
	}
	reason := "本档暂不为 `" + kind + "` 推导可执行命令"
	if kind == "maven" || kind == "gradle" {
		reason = "本档不为 " + kind + " 推导启动命令：`java -jar target/*.jar` 要**构建之后**才知道 jar 名" +
			"（人读的 DeriveLocalSteps 给的是这句占位），按「不猜」原则如实拒绝"
	}
	return nil, errors.New(ErrExecStepsUnsupported.Error() + "：" + reason + "——请用 Agent 档，或先跑 deployfix diagnose")
}

// execNodeSteps node：装依赖（按锁文件选 pm）→（有 build 脚本才构建）→ 起开发/启动脚本。
func (d Deps) execNodeSteps(root string) ([]ExecStep, error) {
	pm := d.nodePM(root)
	install := []string{pm, "install"}
	switch pm {
	case "npm":
		// `npm ci` 要 package-lock.json；没有锁文件就用 install（两条都是 npm 的正式命令）。
		if d.DetectFS.IsFile(joinPath(root, "package-lock.json")) {
			install = []string{"npm", "ci"}
		}
	case "pnpm":
		install = []string{"pnpm", "install"}
	case "yarn":
		install = []string{"yarn", "install"}
	}
	steps := []ExecStep{{
		Argv: install, Dir: root, TimeoutSeconds: 1800,
		Note: "装依赖（" + strings.Join(install, " ") + "）",
	}}
	scripts := d.packageScripts(root)
	if _, ok := scripts["build"]; ok {
		steps = append(steps, ExecStep{
			Argv: []string{pm, "run", "build"}, Dir: root, TimeoutSeconds: 1800,
			Note: "构建（" + pm + " run build）",
		})
	}
	run := []string{}
	switch {
	case hasKey(scripts, "dev"):
		run = []string{pm, "run", "dev"}
	case hasKey(scripts, "start"):
		run = []string{pm, "start"}
	case hasKey(scripts, "serve"):
		run = []string{pm, "run", "serve"}
	}
	if len(run) == 0 {
		return nil, errors.New(ErrExecStepsUnsupported.Error() + "：package.json 里没有 dev / start / serve 启动脚本" +
			"（纯库项目？）——请用 Agent 档，或先跑 deployfix diagnose")
	}
	steps = append(steps, ExecStep{Argv: run, Dir: root, Background: true,
		Note: "起服务（" + strings.Join(run, " ") + "，常驻）"})
	return steps, nil
}

// execPythonSteps python：装依赖（按锁文件选 pm）→ 跑入口脚本。
func (d Deps) execPythonSteps(root string) ([]ExecStep, error) {
	steps := []ExecStep{}
	switch d.pyPM(root) {
	case "poetry":
		steps = append(steps, ExecStep{Argv: []string{"poetry", "install"}, Dir: root,
			TimeoutSeconds: 1800, Note: "装依赖（poetry install）"})
	case "uv":
		steps = append(steps, ExecStep{Argv: []string{"uv", "sync"}, Dir: root,
			TimeoutSeconds: 1800, Note: "装依赖（uv sync）"})
	default:
		if d.DetectFS.IsFile(joinPath(root, "requirements.txt")) {
			steps = append(steps, ExecStep{
				Argv: []string{"python", "-m", "pip", "install", "-r", "requirements.txt"},
				Dir:  root, TimeoutSeconds: 1800, Note: "装依赖（pip install -r requirements.txt）"})
		} else if d.DetectFS.IsFile(joinPath(root, "pyproject.toml")) {
			steps = append(steps, ExecStep{Argv: []string{"python", "-m", "pip", "install", "."}, Dir: root,
				TimeoutSeconds: 1800, Note: "装依赖（pip install .）"})
		}
	}
	entry := d.findPythonEntry(root)
	if entry == "" {
		return nil, errors.New(ErrExecStepsUnsupported.Error() + "：没认到 Python 入口（app.py / main.py / server.py / run.py / wsgi.py / asgi.py / manage.py）" +
			"——请用 Agent 档，或先跑 deployfix diagnose")
	}
	steps = append(steps, ExecStep{Argv: []string{"python", entry}, Dir: root, Background: true,
		Note: "起服务（python " + entry + "，常驻）"})
	return steps, nil
}

// execGoSteps go：`go build ./...` → `go run .`（`DeriveLocalSteps` 给出的两条同义命令里，
// 这一条是**不需要猜二进制名**的那条）。
func (d Deps) execGoSteps(root string) ([]ExecStep, error) {
	return []ExecStep{
		{Argv: []string{"go", "build", "./..."}, Dir: root, TimeoutSeconds: 1800, Note: "构建（go build ./...）"},
		{Argv: []string{"go", "run", "."}, Dir: root, Background: true, Note: "起服务（go run .，常驻）"},
	}, nil
}

// execMakeSteps make：按 `DeriveLocalSteps` 同一个目标选择函数挑 run 目标。
func (d Deps) execMakeSteps(root string) ([]ExecStep, error) {
	target := d.makeRunTarget(root)
	argv := []string{"make", target}
	return []ExecStep{{Argv: argv, Dir: root, Background: true,
		Note: "起服务（" + strings.Join(argv, " ") + "，常驻）"}}, nil
}

// execStaticSteps 纯静态站：起一个静态文件服务器。
//
// **端口照"不猜"**：`DeriveLocalSteps` 给的是 `python -m http.server <port>` 这个占位符，
// 真端口只来自用户 `--port`。没给就如实回错 —— 猜一个号会把"服务起来了"判成"没起来"。
func (d Deps) execStaticSteps(root string, port int) ([]ExecStep, error) {
	if port <= 0 {
		return nil, errors.New(ErrExecStepsUnsupported.Error() + "：纯静态站需要一个端口（部署时用 `--port` 指定，" +
			"本档不替你猜端口）")
	}
	argv := []string{"python", "-m", "http.server", strconv.Itoa(port)}
	return []ExecStep{{Argv: argv, Dir: root, Background: true,
		Note: "起静态文件服务器（" + strings.Join(argv, " ") + "）"}}, nil
}

// packageScripts 读 package.json 的 scripts 键集合（读不到 / 坏 JSON ⇒ 空表，**不编**）。
//
// 与 `isPackageLibrary` 读同一个文件、同一个解码器：那是"这个 node 项目是不是纯库"的判据，
// 这里是"有哪些脚本可跑"的判据 —— 两种问法，一份解析。
func (d Deps) packageScripts(root string) map[string]bool {
	out := map[string]bool{}
	text, err := d.DetectFS.ReadText(joinPath(root, "package.json"))
	if err != nil {
		return out
	}
	parsed, err := pyjson.DecodeObject([]byte(text))
	if err != nil {
		return out
	}
	value, ok := parsed.Get("scripts")
	if !ok {
		return out
	}
	table, ok := value.(*pyjson.Object)
	if !ok {
		return out
	}
	for _, field := range table.Fields() {
		out[field.Key] = true
	}
	return out
}

// hasKey 是 `_, ok := m[key]` 的一行封装（可读性用）。
func hasKey(table map[string]bool, key string) bool { return table[key] }

// ExecStepPrograms 是"本档会跑的可执行文件"清单 —— **源码守卫的对照表**（不是执行面）。
//
// 它只有一处用途：`directexec` 的守卫测试用它钉住"执行层不许出现这些命令字面量"
// （出现即"第二份拼装"，卡上点名的停手信号）。本函数自身不产出任何命令。
var ExecStepPrograms = []string{
	"npm", "pnpm", "yarn", "python", "poetry", "uv", "go", "make",
}

// execStepsBaseName 是 argv 首项的程序名（Windows 上 `npm.cmd` → `npm`）。
//
// 只给守卫与文案用：真正的 argv 原样来自上面各分支，**不经过这个函数改写**。
func execStepsBaseName(argv []string) string {
	if len(argv) == 0 {
		return ""
	}
	base := strings.ToLower(filepath.Base(argv[0]))
	for _, suffix := range []string{".exe", ".cmd", ".bat", ".com"} {
		if strings.HasSuffix(base, suffix) {
			return base[:len(base)-len(suffix)]
		}
	}
	return base
}
