package checker

import (
	"errors"
	"strconv"
	"strings"

	"deployfix/src/internal/gateenv"
	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
	"deployfix/src/internal/verify"
)

// CheckFile 是检查清单文件名（`CHECK_FILE`）。
const CheckFile = "deployfix-check.yml"

var CIFile = hostpath.Concat(hostpath.Concat(".github", "workflows"), "deployfix-check.yml")

const CITemplate = `name: 妙手 · 部署回归检查

on:
  push:
  workflow_dispatch:

jobs:
  check:
    runs-on: ubuntu-latest
    steps:
      # ① 取得你的项目（模板生成在项目根目录，check 对它就做只读探测）。
      - uses: actions/checkout@v4
      # ② 启动服务（按你的部署方式改写这一行，下面列出常见变体）。
      #    check 只做只读探测、不负责起服务 —— 起服务这一步必须由你填。
      # compose  : docker compose up -d --build
      # script   : ./scripts/start.sh
      # systemd  : sudo systemctl start <unit>   （CI 需事先安装 unit）
      # local    : npm ci && npm run dev & / nohup <构建产物> &
      - name: 启动服务（按部署方式改写）
        run: |
          docker compose up -d --build
      # ③ 取得 deployfix 二进制：**两条路，二选一**（默认走 A；选 B 就把 A 的三步删掉）。
      #    A. 从源码构建（下面三步）：拉 deployfix 仓库 → 装 Go → 编**产品入口**
      #       cmd/deployfix-client 到工作区根的 ./deployfix。
      #       ⚠ 别换成裸 CLI cmd/deployfix —— 它不补闸门缺省，CI 里 check 会逐条报「闸门未开」。
      - name: 取 deployfix 源码（从源码构建）
        uses: actions/checkout@v4
        with:
          repository: your-org/deployfix
          path: .deployfix-src
          # ref: v<版本>   ← 想钉版本时打开这一行
      - name: 装 Go 工具链
        uses: actions/setup-go@v5
        with:
          go-version-file: .deployfix-src/src/go.mod
          cache-dependency-path: .deployfix-src/src/go.sum
      - name: 构建 deployfix
        run: |
          cd .deployfix-src/src
          go build -trimpath -o "$GITHUB_WORKSPACE/deployfix" ./cmd/deployfix-client
      #    B. 从 release 下载（下面四步）：引擎分发包 deployfix-engine-<版本>.zip 里同时带
      #       linux-x86_64 那份 DeployFix（见仓库 docs/release/packaging.md），解包改名即可，
      #       免 Go 工具链。换 B 时把上面 A 的三步（取源码 / 装 Go / 构建）删掉。
      # - name: 下载 deployfix（从 release 下载）
      #   run: |
      #     curl -fsSL -o engine.zip https://github.com/your-org/deployfix/releases/download/v<版本>/deployfix-engine-<版本>.zip
      #     unzip -q engine.zip -d .deployfix-bin
      #     chmod +x .deployfix-bin/DeployFix
      #     mv .deployfix-bin/DeployFix deployfix
      # ④ 执行健康回归：退出码非 0 = CI 红（探针类型与顺序由 --init 生成的清单决定）。
      - name: 执行健康回归
        run: ./deployfix check .
`

const (
	MarkOK   = "✓"
	MarkBad  = "✗"
	MarkHint = "[!]"
)

const (
	TimeoutComposePS = 60
	TimeoutSystemctl = 30
	TimeoutKubectl   = 60
	TimeoutHTTP      = 6.0
)

// ComposePSFormat 是 `docker compose ps` 的 `--format` 参数（逐字，含 Go template 的花括号）。
const ComposePSFormat = "{{.Service}} {{.Status}}"

func Constants() *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("check_file", CheckFile),
		pyjson.F("ci_file", CIFile),
		pyjson.F("ci_template", CITemplate),
		pyjson.F("compose_ps_format", ComposePSFormat),
		pyjson.F("http_timeout_s", TimeoutHTTP),
		pyjson.F("markers", pyjson.NewObjectFrom(
			pyjson.F("ok", MarkOK), pyjson.F("bad", MarkBad), pyjson.F("hint", MarkHint))),
		pyjson.F("run_timeouts", pyjson.NewObjectFrom(
			pyjson.F("compose_ps", TimeoutComposePS),
			pyjson.F("kubectl", TimeoutKubectl),
			pyjson.F("systemctl", TimeoutSystemctl))),
		pyjson.F("gates", pyjson.NewObjectFrom(
			pyjson.F("network", EnvAllowNetwork), pyjson.F("write", EnvAllowWrite))),
	)
}

// ── 闸门（默认全关；名字与既有每一道都不同）──────────────────────────────────

const (
	EnvAllowNetwork = "DEPLOYFIX_CHECKER_ALLOW_NETWORK"
	EnvAllowWrite   = "DEPLOYFIX_CHECKER_ALLOW_WRITE"
)

// GateClosedNetwork 如实回答"出网闸门是不是关着"。
func GateClosedNetwork(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowNetwork)
}

// GateClosedWrite 如实回答"写盘闸门是不是关着"。
func GateClosedWrite(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowWrite)
}

func GateNote(env string) string {
	return "未执行（闸门未开：" + env + "=1）"
}

// GateClosedError 生产原语在闸门关着时交回的 error。
type GateClosedError struct {
	Env  string
	What string
}

func (e GateClosedError) Error() string {
	return e.What + "未执行（闸门未开：" + e.Env + "=1）"
}

// ErrNetworkGateClosed / ErrWriteGateClosed 是两个单例。
var (
	ErrNetworkGateClosed = GateClosedError{Env: EnvAllowNetwork, What: "HTTP 探测"}
	ErrWriteGateClosed   = GateClosedError{Env: EnvAllowWrite, What: "写盘"}
)

// GateClosedOf 从 error 里认出闸门关着（用于把"未执行"与"真失败"分开）。
func GateClosedOf(err error) (GateClosedError, bool) {
	var target GateClosedError
	if errors.As(err, &target) {
		return target, true
	}
	return GateClosedError{}, false
}

// isGateClosed 是"原语自己因为闸门关着而拒绝"的判定（复用 verify 的那两个单例）。
func isGateClosed(err error) bool {
	if _, ok := GateClosedOf(err); ok {
		return true
	}
	if errors.Is(err, verify.ErrSubprocessGateClosed) || errors.Is(err, verify.ErrNetworkGateClosed) {
		return true
	}
	var sub verify.GateClosedError
	return errors.As(err, &sub)
}

// ── 注入面 ──────────────────────────────────────────────────────────────────

type HTTPOkFunc func(port int, path string, expect *int) (int, error)

type FS interface {
	Exists(path string) bool
	ReadText(path string) (string, error)
	WriteText(path string, text string) error
	Mkdir(path string, parents bool, existOK bool) error
}

type Deps struct {
	Run    verify.RunFunc
	HTTPOk HTTPOkFunc
	FS     FS
	// SafeLoad `yaml.safe_load`（复用 `internal/pyyaml`）。
	SafeLoad func(text string) (any, error)
	// SafeDump `yaml.safe_dump(data, allow_unicode=True, sort_keys=False)`（复用 `internal/deps`）。
	SafeDump func(value any) string
	// FindCompose `intake.deploy_detect.find_compose(root)`（复用 `internal/intake`）。
	FindCompose func(root string) *string
	// ResolveCompose `services.compose.resolve_compose()`（复用 `internal/compose`）。
	ResolveCompose func() []string
	// WithFile `services.compose.with_file(base, compose_file)`（复用 `internal/verify`）。
	WithFile func(base []string, composeFile *string) []string
	// ComposeHealthy `verify.engine._compose_healthy(status_text)`（复用 `internal/verify` 的纯解析）。
	ComposeHealthy func(status string) (bool, []string)
	PortReachable  func(port int) (bool, error)
	// SystemdRunning `verify.engine._systemd_running()`（真起 `ps`，闸门在 verify 那一层）。
	SystemdRunning func() (bool, error)
	// ParsePodStates `verify.engine._parse_pod_states(text)`（纯解析）。
	ParsePodStates func(text string) []verify.PodState
	// MatchPods `verify.engine._match_pods(pods, app)`（纯筛选）。
	MatchPods func(pods []verify.PodState, app string) []verify.PodState
	// VerifyHelm `verify.engine.verify_helm(targets)`（复用，含 Pod 就绪深检）。
	VerifyHelm func(targets []models.HealthTarget) (bool, []string, error)
	// PrepareProject `intake.discover.prepare_project(location)`（命令体用；复用 `internal/intake`）。
	PrepareProject func(location string, destDir *string) (*models.ProjectProfile, error)
	GateEnv        func(string) string
}

func (d Deps) Require() Deps {
	missing := []string{}
	add := func(absent bool, name string) {
		if absent {
			missing = append(missing, name)
		}
	}
	add(d.Run == nil, "Run")
	add(d.HTTPOk == nil, "HTTPOk")
	add(d.FS == nil, "FS")
	add(d.SafeLoad == nil, "SafeLoad")
	add(d.SafeDump == nil, "SafeDump")
	add(d.FindCompose == nil, "FindCompose")
	add(d.ResolveCompose == nil, "ResolveCompose")
	add(d.WithFile == nil, "WithFile")
	add(d.ComposeHealthy == nil, "ComposeHealthy")
	add(d.PortReachable == nil, "PortReachable")
	add(d.SystemdRunning == nil, "SystemdRunning")
	add(d.ParsePodStates == nil, "ParsePodStates")
	add(d.MatchPods == nil, "MatchPods")
	add(d.VerifyHelm == nil, "VerifyHelm")
	add(d.PrepareProject == nil, "PrepareProject")
	add(d.GateEnv == nil, "GateEnv")
	if len(missing) > 0 {
		panic("checker: Deps 装配不全，缺：" + strings.Join(missing, "、") +
			"（缺 FS 的写面 = `check --init` 静默不落盘、缺 HTTPOk 会把探针判成" +
			"「不可达」而用户以为真探过、缺 Run / PortReachable / SystemdRunning 会让" +
			"整份清单静默变成「全绿」—— 全是假结论）")
	}
	return d
}

// InjectionPointCount 是 `Deps` 的注入点个数（装配守卫用它钉"别悄悄少一个"）。
func InjectionPointCount() int { return 16 }

func InitCheck(d Deps, profile *models.ProjectProfile) (string, error) {
	return InitCheckWithPort(d, profile, 0)
}

func InitCheckWithPort(d Deps, profile *models.ProjectProfile, userPort int) (string, error) {
	d.Require()
	probes := []any{}
	if profile.DeployMethod == "compose" {
		probes = append(probes, pyjson.NewObjectFrom(
			pyjson.F("type", "compose_ps")))
	}
	if isOneOf(profile.DeployMethod, "compose", "local", "script", "systemd") {
		for _, target := range profile.HealthTargets {
			if target.Port == nil || *target.Port == 0 {
				continue
			}
			if target.HTTPPath != nil && *target.HTTPPath != "" {
				probes = append(probes, pyjson.NewObjectFrom(
					pyjson.F("type", "http"), pyjson.F("port", *target.Port),
					pyjson.F("path", *target.HTTPPath), pyjson.F("expect", 200)))
			} else {
				probes = append(probes, pyjson.NewObjectFrom(
					pyjson.F("type", "port"), pyjson.F("port", *target.Port)))
			}
		}
	}
	if profile.DeployMethod == "systemd" {
		for _, target := range profile.HealthTargets {
			if target.ServiceUnit != nil && *target.ServiceUnit != "" {
				probes = append(probes, pyjson.NewObjectFrom(
					pyjson.F("type", "service"), pyjson.F("name", *target.ServiceUnit)))
			}
		}
	}
	if profile.DeployMethod == "k8s" {
		for _, target := range profile.HealthTargets {
			if target.K8sApp != nil && *target.K8sApp != "" {
				namespace := "default"
				if target.K8sNamespace != nil && *target.K8sNamespace != "" {
					namespace = *target.K8sNamespace
				}
				probes = append(probes, pyjson.NewObjectFrom(
					pyjson.F("type", "k8s_pods"), pyjson.F("app", *target.K8sApp),
					pyjson.F("namespace", namespace)))
			}
		}
	}
	if profile.DeployMethod == "helm" {
		probes = append(probes, pyjson.NewObjectFrom(pyjson.F("type", "helm_releases")))
	}
	if userPort != 0 && !probeHasPort(probes, userPort) {
		probes = append(probes, pyjson.NewObjectFrom(
			pyjson.F("type", "port"), pyjson.F("port", userPort)))
	}
	if len(probes) == 0 {
		probes = append(probes, pyjson.NewObjectFrom(
			pyjson.F("type", "port"), pyjson.F("port", nil),
			pyjson.F("note", "无自动探针，请人工补充")))
	}

	steps := []any{}
	for _, step := range profile.LocalSteps {
		steps = append(steps, step)
	}
	data := pyjson.NewObjectFrom(
		pyjson.F("project", profile.Root),
		pyjson.F("deploy_method", profile.DeployMethod),
		pyjson.F("steps", steps),
		pyjson.F("probes", probes),
	)
	out := hostpath.Concat(profile.Root, CheckFile)
	if err := d.FS.WriteText(out, d.SafeDump(data)); err != nil {
		return "", err
	}
	return out, nil
}

// probeHasPort 报告探针表里是否已经有「这个端口」的那一条（同端口只写一次）。
func probeHasPort(probes []any, port int) bool {
	for _, raw := range probes {
		probe, ok := raw.(*pyjson.Object)
		if !ok {
			continue
		}
		if pyStr(fieldOf(probe, "type")) != "port" {
			continue
		}
		if value, ok := pyInt(fieldOf(probe, "port")); ok && value == port {
			return true
		}
	}
	return false
}

func WriteCIWorkflow(d Deps, root string) (string, error) {
	d.Require()
	out := hostpath.Concat(root, CIFile)
	if err := d.FS.Mkdir(parentOf(out), true, true); err != nil {
		return "", err
	}
	if err := d.FS.WriteText(out, CITemplate); err != nil {
		return "", err
	}
	return out, nil
}

// parentOf 取路径的父目录（`Path.parent` 的纯词法语义）。
func parentOf(path string) string {
	if index := strings.LastIndexAny(path, `/\`); index >= 0 {
		if index == 0 {
			return path[:1]
		}
		return path[:index]
	}
	return ""
}

func isOneOf(value string, candidates ...string) bool {
	for _, candidate := range candidates {
		if value == candidate {
			return true
		}
	}
	return false
}

func RunCheck(d Deps, root string) (bool, []string, error) {
	return runCheck(d, root, "")
}

func isContainerForm(deployMethod string) bool {
	return deployMethod == "compose" || deployMethod == "dockerfile"
}

func runCheck(d Deps, root string, deployMethod string) (bool, []string, error) {
	d.Require()
	path := hostpath.Concat(root, CheckFile)
	if !d.FS.Exists(path) {
		return false, []string{"缺少 " + CheckFile + "（运行 deployfix check init <项目> 生成）"}, nil
	}
	text, err := d.FS.ReadText(path)
	if err != nil {
		return false, []string{"检查清单解析失败: " + err.Error()}, nil
	}
	parsed, err := d.SafeLoad(text)
	if err != nil {
		return false, []string{"检查清单解析失败: " + err.Error()}, nil
	}
	data := pyjson.NewObject()
	if parsed != nil {
		object, ok := parsed.(*pyjson.Object)
		if !ok {
			return false, nil, errors.New("检查清单不是一个映射（顶层应当是 steps / probes）")
		}
		data = object
	}

	lines := []string{}
	okAll := true
	gateSkips := 0
	httpProbes := 0
	portProbes := 0
	envSkips := 0
	if steps := pyList(data, "steps"); len(steps) > 0 {
		joined := make([]string, 0, len(steps))
		for _, step := range steps {
			joined = append(joined, pyStr(step))
		}
		lines = append(lines, "检查步骤（需在启动环节/人工执行，检查只读探测）: "+strings.Join(joined, "; "))
	}
	probes := pyList(data, "probes")
	effective := []*pyjson.Object{}
	for _, raw := range probes {
		probe, _ := raw.(*pyjson.Object)
		if probe == nil {
			continue
		}
		if pyStr(fieldOf(probe, "type")) == "port" && !pyTruthy(fieldOf(probe, "port")) {
			effective = append(effective, probe)
		}
	}
	if len(probes) > 0 && len(effective) == len(probes) {
		line := MarkBad + " 检查清单未配置任何有效探针（请修正健康目标或人工补充后重新 --init）"
		if note := pyOrStr(fieldOf(effective[0], "note"), ""); note != "" {
			line += "；说明: " + note
		}
		return false, []string{line}, nil
	}

	for _, raw := range probes {
		probe, _ := raw.(*pyjson.Object)
		if probe == nil {
			probe = pyjson.NewObject()
		}
		switch ptype := pyStr(fieldOf(probe, "type")); ptype {
		case "compose_ps":
			line, ok, gated, envSkip, err := checkComposePS(d, root)
			if err != nil {
				return false, nil, err
			}
			if gated {
				gateSkips++
			}
			if envSkip {
				envSkips++
			}
			if line != "" {
				lines = append(lines, line)
			}
			okAll = okAll && ok
		case "port":
			port := fieldOf(probe, "port")
			if !pyTruthy(port) {
				line := marker(false) + " 未配置端口探针（占位检查不通过）"
				if note := pyOrStr(fieldOf(probe, "note"), ""); note != "" {
					line += "：" + note
				}
				lines = append(lines, line)
				okAll = false
				continue
			}
			value, _ := pyInt(port)
			reachable, err := d.PortReachable(value)
			if err != nil {
				if !isGateClosed(err) {
					return false, nil, err
				}
				gateSkips++
				lines = append(lines, MarkHint+" 端口 "+pyStr(port)+" 探测"+GateNote(verify.EnvAllowNetwork))
				continue
			}
			lines = append(lines, marker(reachable)+" 端口 "+pyStr(port)+" 监听中")
			portProbes++
			okAll = okAll && reachable
		case "service":
			name := pyOrStr(fieldOf(probe, "name"), "")
			running, err := d.SystemdRunning()
			if err != nil {
				if !isGateClosed(err) {
					return false, nil, err
				}
				gateSkips++
				lines = append(lines, MarkHint+" 宿主 systemd 判定"+GateNote(verify.EnvAllowSubprocess))
				continue
			}
			if !running {
				envSkips++
				lines = append(lines, MarkHint+" 宿主未运行 systemd（容器/WSL）——服务 "+name+
					" 状态不可测，环境限制，这次没查成")
				continue
			}
			act, err := d.Run([]string{"systemctl", "is-active", name}, "", TimeoutSystemctl)
			if err != nil {
				if isGateClosed(err) {
					gateSkips++
					lines = append(lines, MarkHint+" 服务 "+name+" 查询"+GateNote(verify.EnvAllowSubprocess))
					continue
				}
				lines = append(lines, MarkHint+" 服务 "+name+": 查询失败（systemctl 不可用/超时）——环境限制，这次没查成")
				envSkips++
				continue
			}
			stdout := strings.TrimSpace(act.Stdout)
			ok := act.Code == 0 && (stdout == "active" || stdout == "activating")
			lines = append(lines, marker(ok)+" systemd 服务 "+name+": "+stdout)
			okAll = okAll && ok
		case "http":
			port := fieldOf(probe, "port")
			pathText := pyOrStr(fieldOf(probe, "path"), "/")
			expect := asIntPtr(fieldOf(probe, "expect"))
			value, _ := pyInt(port)
			status, err := d.HTTPOk(value, pathText, expect)
			if err != nil {
				if !isGateClosed(err) {
					return false, nil, err
				}
				gateSkips++
				lines = append(lines, MarkHint+" HTTP "+pathText+" @"+pyStr(port)+" 探测"+GateNote(EnvAllowNetwork))
				continue
			}
			expected := 200
			if expect != nil && *expect != 0 {
				expected = *expect
			}
			ok := (expect == nil && status >= 200 && status < 400) || status == expected
			shown := "不可达"
			if status >= 0 {
				shown = strconv.Itoa(status)
			}
			line := marker(ok) + " HTTP " + pathText + " @" + pyStr(port) + " → " + shown
			if !ok {
				line += "（期望 " + strconv.Itoa(expected) + "）"
			}
			lines = append(lines, line)
			httpProbes++
			okAll = okAll && ok
		case "k8s_pods":
			app := pyOrStr(fieldOf(probe, "app"), "")
			namespace := pyOrStr(fieldOf(probe, "namespace"), "default")
			if app == "" {
				lines = append(lines, MarkHint+" k8s_pods 探针缺少 app")
				continue
			}
			result, err := d.Run([]string{"kubectl", "get", "pods", "-n", namespace, "-o", "json"}, "",
				TimeoutKubectl)
			if err != nil {
				if isGateClosed(err) {
					gateSkips++
					lines = append(lines, MarkHint+" kubectl 查询"+GateNote(verify.EnvAllowSubprocess))
					continue
				}
				lines = append(lines, MarkHint+" kubectl 查询失败（不可用/超时）——环境限制，这次没查成")
				envSkips++
				continue
			}
			if result.Code != 0 {
				lines = append(lines, MarkHint+" kubectl 查询失败（集群不可达/未配置?）: "+
					pytext.TruncateRunes(result.Stderr, 150)+"——环境限制，这次没查成")
				envSkips++
				continue
			}
			pods := d.MatchPods(d.ParsePodStates(result.Stdout), app)
			if len(pods) == 0 {
				lines = append(lines, marker(false)+" "+app+"@"+namespace+": 无匹配 Pod（标签/名称前缀未命中）")
				okAll = false
				continue
			}
			for _, pod := range pods {
				ok := pod.Ready
				state := "Ready"
				if !ok {
					state = pod.WaitingReason
					if state == "" {
						state = pod.Phase
					}
					if state == "" {
						state = "未就绪"
					}
				}
				lines = append(lines, marker(ok)+" Pod "+pod.Pod+"@"+namespace+": "+state+
					"（重启 "+strconv.Itoa(pod.Restarts)+"）")
				okAll = okAll && ok
			}
		case "helm_releases":
			ok, vlines, err := d.VerifyHelm([]models.HealthTarget{})
			if err != nil {
				if !isGateClosed(err) {
					return false, nil, err
				}
				gateSkips++
				lines = append(lines, MarkHint+" helm 检查"+GateNote(verify.EnvAllowSubprocess))
				continue
			}
			lines = append(lines, vlines...)
			okAll = okAll && ok
		default:
			lines = append(lines, MarkHint+" 未知探针类型: "+pyStr(fieldOf(probe, "type")))
		}
	}
	if gateSkips > 0 {
		lines = append(lines, MarkBad+" 检查未执行完："+strconv.Itoa(gateSkips)+
			" 项因闸门未开被跳过，不能当作检查通过（见上面每一行点名的环境变量）")
		return false, lines, nil
	}
	if envSkips > 0 {
		lines = append(lines, MarkBad+" 检查未执行完："+strconv.Itoa(envSkips)+
			" 项因这台机器缺工具没查成，不能当作检查通过（见上面每一行说的缺什么）")
		return false, lines, nil
	}
	if okAll && portProbes > 0 && httpProbes == 0 && isContainerForm(deployMethod) {
		lines = append(lines, MarkHint+" 以上只验证到端口被发布/监听，未验证应用应答"+
			"（Docker Desktop 的端口代理在容器里没有服务时也会让宿主端口处于监听）")
	}
	return okAll, lines, nil
}

func checkComposePS(d Deps, root string) (string, bool, bool, bool, error) {
	composeFile := d.FindCompose(root)
	baseCmd := d.WithFile(d.ResolveCompose(), composeFile)
	argv := append(append([]string{}, baseCmd...), "ps", "--format", ComposePSFormat)
	ps, err := d.Run(argv, root, TimeoutComposePS)
	if err != nil {
		if isGateClosed(err) {
			return MarkHint + " compose 检查" + GateNote(verify.EnvAllowSubprocess), true, true, false, nil
		}
		if errors.Is(err, verify.ErrRunTimeout) {
			return MarkHint + " docker compose ps 超时（60s）——环境限制，这次没查成", true, false, true, nil
		}
		var notFound verify.ExecutableNotFoundError
		if errors.As(err, &notFound) {
			return MarkHint + " docker 未安装/不可用——环境限制，这次没查成", true, false, true, nil
		}
		return "", false, false, false, err
	}
	status := strings.TrimSpace(ps.Stdout)
	healthy, bad := d.ComposeHealthy(status)
	ok := ps.Code == 0 && healthy
	count := 0
	for _, line := range pytext.SplitLines(status) {
		if line != "" {
			count++
		}
	}
	line := marker(ok) + " compose 服务运行: " + strconv.Itoa(count) + " 服务"
	if !ok {
		line += " / 异常: " + strings.Join(bad, "; ")
	}
	return line, ok, false, false, nil
}

func marker(ok bool) string {
	if ok {
		return "[" + MarkOK + "]"
	}
	return "[" + MarkBad + "]"
}

// ── Python 值语义小工具（这一层只用到这几个）────────────────────────────────

func fieldOf(object *pyjson.Object, key string) any {
	if object == nil {
		return nil
	}
	for _, field := range object.Fields() {
		if field.Key == key {
			return field.Value
		}
	}
	return nil
}

func pyList(object *pyjson.Object, key string) []any {
	value := fieldOf(object, key)
	if !pyTruthy(value) {
		return nil
	}
	switch items := value.(type) {
	case []any:
		return items
	case string:
		out := make([]any, 0, len(items))
		for _, char := range items {
			out = append(out, string(char))
		}
		return out
	}
	return nil
}

func pyOrStr(value any, fallback string) string {
	if !pyTruthy(value) {
		return fallback
	}
	if text, ok := value.(string); ok {
		return text
	}
	return fallback
}

func pyTruthy(value any) bool {
	switch item := value.(type) {
	case nil:
		return false
	case bool:
		return item
	case string:
		return item != ""
	case float64:
		return item != 0
	case int:
		return item != 0
	case int64:
		return item != 0
	case []any:
		return len(item) > 0
	case map[string]any:
		return len(item) > 0
	case *pyjson.Object:
		return item != nil && item.Len() > 0
	}
	if number, ok := value.(interface{ String() string }); ok {
		text := number.String()
		if text == "" {
			return false
		}
		parsed, err := strconv.ParseFloat(text, 64)
		return err != nil || parsed != 0
	}
	return true
}

func pyStr(value any) string {
	switch item := value.(type) {
	case nil:
		return "None"
	case string:
		return item
	case bool:
		if item {
			return "True"
		}
		return "False"
	case float64:
		return pyjson.FormatRepr(item)
	case int:
		return strconv.Itoa(item)
	case int64:
		return strconv.FormatInt(item, 10)
	}
	if number, ok := value.(interface{ String() string }); ok {
		return number.String()
	}
	return ""
}

func pyInt(value any) (int, bool) {
	switch item := value.(type) {
	case int:
		return item, true
	case int64:
		return int(item), true
	case float64:
		return int(item), true
	case string:
		parsed, err := strconv.Atoi(strings.TrimSpace(item))
		return parsed, err == nil
	}
	if number, ok := value.(interface{ String() string }); ok {
		parsed, err := strconv.Atoi(number.String())
		return parsed, err == nil
	}
	return 0, false
}

// asIntPtr 把清单里声明的 `expect` 折成 `*int`（`nil` = 没写）。
func asIntPtr(value any) *int {
	if value == nil {
		return nil
	}
	if parsed, ok := pyInt(value); ok {
		return &parsed
	}
	return nil
}
