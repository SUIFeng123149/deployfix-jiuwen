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

// ErrExecStepsUnsupported 是"这一档推导不出可执行命令"的哨兵（错误正文写清缺什么）。
var ErrExecStepsUnsupported = errors.New("推导不出可执行步骤")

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
	ExtraEnv       map[string]string
}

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

func (d Deps) execStaticSteps(root string, port int) ([]ExecStep, error) {
	if port <= 0 {
		return nil, errors.New(ErrExecStepsUnsupported.Error() + "：纯静态站需要一个端口（部署时用 `--port` 指定，" +
			"本档不替你猜端口）")
	}
	argv := []string{"python", "-m", "http.server", strconv.Itoa(port)}
	return []ExecStep{{Argv: argv, Dir: root, Background: true,
		Note: "起静态文件服务器（" + strings.Join(argv, " ") + "）"}}, nil
}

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

var ExecStepPrograms = []string{
	"npm", "pnpm", "yarn", "python", "poetry", "uv", "go", "make",
}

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
