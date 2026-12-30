// Package checker 是**回归保护**（参考实现 `src/deployfix/checker.py`，**237 行**）：
// 把"修复之后怎么确认它没坏"固化成一份可重复执行的检查清单。
//
//	deployfix check <项目> --init [--ci]   按项目画像生成检查清单（+ GitHub Actions 模板）
//	deployfix check <项目>                 执行检查（幂等、只读探测，本地/CI 复用）
//
// # 这一层的三件事
//
//	① 清单生成（`init_check`）—— 按 `deploy_method` 决定探针的**类型与顺序**：
//	   compose → `compose_ps`、systemd → `service`、k8s → `k8s_pods`、helm → `helm_releases`、
//	   有端口的健康目标 → `http`（带 path）或 `port`；**一个都没有时**塞一条
//	   `{"type":"port","port":None,"note":"无自动探针，请人工补充"}` 占位。
//	② CI 模板（`write_ci_workflow`）—— **Go 时代口径**的逐字节正文（用户按部署方式改写启动步骤）：
//	   `actions/checkout` → 取得/构建 `deployfix` 二进制 → `./deployfix check .`。
//	③ 执行检查（`run_check`）—— 逐条探针给出一行**结论**（`✓` / `✗` / `[!]`），
//	   聚合结论 `ok_all` 是**逻辑与**（任何一条判失败 ⇒ 整体失败）。
//
// # 三条"不能算通过"的口径（参考实现 v0.8.15 的修订，逐字照抄）
//
//   - **占位探针判失败**："没查"不能算"通过" —— 整份清单全是无端口占位探针时**直接判失败**
//     并给出 `✗ 检查清单未配置任何有效探针（…）`；
//   - **工具缺失 / 超时 = 环境限制，但也不许算通过**（v0.56.176 订正）：docker 未安装 /
//     `docker compose ps` 超时 / systemctl 不可用 / kubectl 不可用 → `[!]` 说明**缺什么**，
//     并计入 `envSkips` ⇒ 末尾 `✗ 检查未执行完：N 项因这台机器缺工具没查成…` + **判不通过**。
//     ⚠ 这条**改过**：v0.56.175 及以前是"跳过且不翻转结论"（`ok=true`），后果是没装 docker
//     的机器上坏的 compose 项目照样 `✓ 检查通过` + 退出码 0 —— 把"不知道"报成了"健康"。
//     纪律本身没错（不该因为缺工具就判**失败**），错在把"没查"记成了"通过"；
//   - **helm 走 `verify_helm`**（含 Pod 就绪深检）—— 不在这里重造一份浅验证。
//
// # ⚠ 闸门（默认全关，挂在**生产原语**上；`docs/dev/go-architecture.md` §10.4 第 55 / 108 条）
//
// 这一层自己有两个真碰机器的原语：
//
//	出网   DEPLOYFIX_CHECKER_ALLOW_NETWORK   `_http_ok`（探本机 `http://127.0.0.1:<port><path>`）
//	写盘   DEPLOYFIX_CHECKER_ALLOW_WRITE     `deployfix-check.yml` / `.github/workflows/…`
//
// **子进程**（`docker compose ps` / `systemctl is-active` / `kubectl get pods`）与
// **TCP 探测**（`_port_reachable`）**复用** `internal/verify` 的原语，闸门就是那一层的
// `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS` / `DEPLOYFIX_VERIFY_ALLOW_NETWORK`
// —— **不在这里另造一道同名闸门**（造重复闸门 = 两道闸门联动）。
//
// 关着时**绝不返回**参考实现里"试过了、但连不上/写不进"那个形状（那会被用户当成真实结论）：
// 关着的那条探针改成 `[!] … 未执行（闸门未开：<ENV>=1）` 并**跳过判失败**
// （与"工具没装"同一档：环境限制），落痕哨兵 `ExternalCalls()` / `NetworkCalls()` /
// `WriteCalls()` 关着时恒 0。
//
// # 注入面
//
// `Deps` 的 16 个注入点把"起子进程 / 出网 / 读盘 / 写盘 / 解析"全部换成可替换件；
// **复用**已迁的层而不是重造判据：
//
//	internal/verify     `Run` / `PortReachable` / `SystemdRunning` / `ComposeHealthy` /
//	                    `ParsePodStates` / `MatchPods` / `VerifyHelm` / `WithFile`
//	internal/compose     `ResolveCompose`（compose 命令探测，带 TTL 缓存）
//	internal/intake      `FindCompose`（哪个 compose 文件）/ `PrepareProject`（命令体）
//	internal/pyyaml      `SafeLoad`（`yaml.safe_load` 的 Python 语义）
//	internal/deps        `DumpYAML`（PyYAML `safe_dump(allow_unicode=True, sort_keys=False)` 的逐段移植
//	                     —— **本层不重造第二份 YAML emitter**，`--init` 的产物字节形状就是契约）
//	internal/hostpath    宿主路径词法（`Path(root) / name` 的纯拼接语义）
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

// CIFile 是 GitHub Actions 模板的相对落点（`CI_FILE = Path(".github")/"workflows"/"deployfix-check.yml"`）。
//
// 用 `hostpath.Concat` 拼（平台原生分隔符）——与参考实现的 `pathlib` 一致：Windows 上是
// `\`、POSIX 上是 `/`。**用户可见的路径串因此与参考实现逐字相同**。
var CIFile = hostpath.Concat(hostpath.Concat(".github", "workflows"), "deployfix-check.yml")

// CITemplate 是 GitHub Actions 回归模板的**逐字节正文**（`CI_TEMPLATE`）——**Go 时代口径**。
//
// 与参考实现（Python 时代）的差异是**有意的契约变更**：原模板先装 Python 包再跑 `deployfix`，
// Go 版没有 Python 依赖，流程改成 `actions/checkout` → 取得/构建 `deployfix` 二进制 →
// `./deployfix check .`。**取得二进制有两条路**（写在模板注释里，二选一）：
// 从 release 下载引擎分发包 / 从源码 `go build` 产品入口。
//
// 「按你的部署方式改写启动步骤」那段必须保留 —— 它是这条模板**唯一**的用处（模板给的是
// 回归骨架，启动命令得用户按自己的部署形态填）。
//
// 生成物会进用户的仓库、被 GitHub Actions 直接执行，所以这串字节必须是**合法 workflow**，
// 且 `run` 行必须是**能真跑的命令**（`go build ./cmd/deployfix-client` 编的是产品入口：
// 裸 CLI 不补闸门缺省，CI 里 `check` 会逐条报「闸门未开」）。改一个字节前先看
// `template_test.go` 的那几条判据。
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

// 三种标记（用户可见；进 `Constants()` —— 改一个字符就是改用户看到的结论形状）。
const (
	MarkOK   = "✓"
	MarkBad  = "✗"
	MarkHint = "[!]"
)

// 三个探针的超时（秒）—— 参考实现写在调用点上的字面量，逐个进 `Constants()`。
const (
	TimeoutComposePS = 60
	TimeoutSystemctl = 30
	TimeoutKubectl   = 60
	// TimeoutHTTP 是 `_http_ok(..., timeout=6.0)` 的默认值（`run_check` **不传**它）。
	TimeoutHTTP = 6.0
)

// ComposePSFormat 是 `docker compose ps` 的 `--format` 参数（逐字，含 Go template 的花括号）。
const ComposePSFormat = "{{.Service}} {{.Status}}"

// Constants 把这一层"会被用户看见 / 被调用方依赖"的口径折成保序对象（进金标 `constants`）。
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
	// EnvAllowNetwork 闸门：真发起 HTTP 探测（本层新增的同类闸门 —— `_http_ok` 探本机端口）。
	EnvAllowNetwork = "DEPLOYFIX_CHECKER_ALLOW_NETWORK"
	// EnvAllowWrite 闸门：**写用户的工程目录**（`deployfix-check.yml` / `.github/workflows/…`）。
	EnvAllowWrite = "DEPLOYFIX_CHECKER_ALLOW_WRITE"
)

// GateClosedNetwork 如实回答"出网闸门是不是关着"。
func GateClosedNetwork(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowNetwork)
}

// GateClosedWrite 如实回答"写盘闸门是不是关着"。
func GateClosedWrite(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowWrite)
}

// GateNote 是"这一步没做，因为闸门关着"的如实措辞（**点名环境变量**）。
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

// HTTPOkFunc 是"探一次本机 HTTP 状态码"的原语（`_http_ok`；**生产实现挂出网闸门**）。
//
// 返回 `-1` = 连不上/解析不了（参考实现的容错口径）；`expect` 是清单里声明的期望码
// （`nil` = 没写，与"写了 200"是两件事 —— 判据不同）。闸门关着时返回 error。
type HTTPOkFunc func(port int, path string, expect *int) (int, error)

// FS 是这一层的文件系统注入面（读面不挂闸门；**写面挂 `EnvAllowWrite`**）。
type FS interface {
	Exists(path string) bool
	ReadText(path string) (string, error)
	WriteText(path string, text string) error
	Mkdir(path string, parents bool, existOK bool) error
}

// Deps 是这一层的注入面（**16 个注入点**，对应参考实现里那些"读机器 / 写机器 /
// 起子进程 / 出网"的模块级名字与函数参数）。
type Deps struct {
	// Run 子进程原语（`subprocess.run`；**生产 = `internal/verify` 那一份**，闸门在那一层）。
	Run verify.RunFunc
	// HTTPOk `_http_ok`（本层自己的出网原语；**生产实现挂 `EnvAllowNetwork`**）。
	HTTPOk HTTPOkFunc
	// FS 读/写这台机器（**写面挂 `EnvAllowWrite`**）。
	FS FS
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
	// PortReachable `verify.engine._port_reachable(port)`（**真 TCP**，闸门在 verify 那一层）。
	PortReachable func(port int) (bool, error)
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
	// GateEnv 读闸门环境（生产 = `os.Getenv`；单测/验收传"全空"以**只跑闸门关着的那条路**）。
	GateEnv func(string) string
}

// Require 断言每一个注入点都接上了 —— 缺哪个就点哪个的名。
//
// **必须逐项写 `== nil`**，不能装进 `any` 再判空（`docs/dev/go-architecture.md` §10.4 第 69 / 222 条：
// 值类型装箱进 `any` 之后永远不等于 nil）。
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

// ── ① 清单生成（`init_check`）───────────────────────────────────────────────

// InitCheck 复刻 `init_check(profile)`：按画像生成检查清单，返回**落盘路径**。
//
// 探针的**类型与顺序**是契约（`--init` 的产物会被用户提交进仓库、被 CI 直接执行）。
// 闸门关着（写盘）时返回 `ErrWriteGateClosed` —— **绝不**返回一个"看起来生成了"的路径。
func InitCheck(d Deps, profile *models.ProjectProfile) (string, error) {
	return InitCheckWithPort(d, profile, 0)
}

// InitCheckWithPort 是 `InitCheck` + 「用户声明的端口」（`up --port` / 纯静态站）。
//
// `userPort` 非 0 且画像里**没有**同端口目标时，补一条 `port` 探针。两条判据：
//
//   - **只在缺失时补**：compose 的 `ports:` 已经给出同一个端口时不再写第二条 ——
//     同一次观测写两行，只会让清单看起来像两个服务（与 `intake.addDerivedPort`
//     的「一个端口就是一次观测」同一条纪律）；
//   - **补在画像探针之后**：清单顺序是契约（`deployfix-check.yml` 会被提交进仓库、
//     被 CI 直接执行），既有条目的相对次序一个字都不许动。
//
// 为什么这一层需要它：`up --port` 在确定性档下是**唯一**能证明"服务该监听在哪"的东西
// （`directexec.Plan` 据此放行），而验证走的是 `check --init` + 执行 —— 清单里没有这条
// 探针，验证就必然落到"未配置任何有效探针"，部署成功却报失败（缺陷 1 的另一半）。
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

// WriteCIWorkflow 复刻 `write_ci_workflow(root)`：生成 GitHub Actions 回归模板（示例，按部署方式改写）。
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

// ── ② 执行检查（`run_check`）───────────────────────────────────────────────

// RunCheck 复刻 `run_check(root)`：执行检查清单（幂等、只读探测，供本地与 CI 复用）。
//
// 返回 `(ok_all, lines)`；`error` 非 nil 只表示"原语自己抛了且参考实现没有接住"
// （参考实现在那条路上会冒泡崩溃 —— Go 侧折成返回值，由命令体响亮报错并回退出码 1）。
func RunCheck(d Deps, root string) (bool, []string, error) {
	return runCheck(d, root, "")
}

// isContainerForm 报告"这个形态的端口监听是不是可能由端口代理伪造"。
//
// 只有容器形态（compose / dockerfile）有这个问题：Docker Desktop（以及任何含
// userland-proxy 的配置）只要端口被 publish 就在宿主侧 listen，容器里有没有进程无关。
// local / script / systemd 是**直接跑在宿主上**的进程 —— 那里的"端口监听"就是进程在监听，
// 加一句「未验证应用应答」反而是假话。
func isContainerForm(deployMethod string) bool {
	return deployMethod == "compose" || deployMethod == "dockerfile"
}

// runCheck 是 `RunCheck` 的本体，`deployMethod` 只影响**结论的措辞**（不影响判据）。
//
// 为什么形态要从外面传进来：`RunCheck` 的契约是"按清单逐条探一遍"，清单里没有形态；
// 而"端口被发布 ≠ 应用在应答"是**这个形态的证据强度**问题，属于调用方（命令体）
// 知道的事。金标域冻的是 `RunCheck` 的逐字结论，把它留在原处 = 金标不动。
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
			// 参考实现在这里会对非映射调 `.get` ⇒ AttributeError 冒泡。Go 侧如实回错。
			return false, nil, errors.New("检查清单不是一个映射（顶层应当是 steps / probes）")
		}
		data = object
	}

	lines := []string{}
	okAll := true
	// gateSkips 数"因闸门未开而整条没做"的探针数。参考实现里没有闸门这个概念，
	// 所以这一档是**Go 侧新增的**：只要有一项没查，聚合结论就**不许**报"通过"
	// （"没查"不能算"通过" —— 与占位探针同一条纪律），末尾补一行如实的总结。
	gateSkips := 0
	// httpProbes / portProbes 数"真的判出结论"的两类探针（闸门跳过 / 环境限制跳过都不算）。
	//
	// v0.56.192（缺陷 3，2026-12-18）：只有端口证据时，`✓ 检查通过` 会**说过头**。
	// Docker Desktop 的端口代理只要端口被 publish 就在宿主侧 listen —— 容器里
	// 只有 `sleep 3600`（一个服务都没有）也照样 `[✓] 端口 18097 监听中`，而 `curl` 回 000。
	// 所以聚合结论必须把"验证到哪一步"说出来（与 `delivery-audit.md` R5「200 是什么
	// 东西回的」同一条纪律，只是这一档连 200 都拿不到）。
	httpProbes := 0
	portProbes := 0
	// envSkips 数"因为这台机器缺工具（docker 没装 / compose ps 超时）而没查成"的探针数。
	//
	// v0.56.176 新增：以前这一档返回 `ok=true`（"工具缺失 = 环境限制，不是失败"），
	// 结果是一台没装 docker 的机器上，坏的 compose 项目照样 `✓ 检查通过` + 退出码 0 ——
	// 「不知道」被报成了「健康」。现在与闸门档同一条纪律：**没查 ≠ 通过**。
	// 文案仍说「环境限制」（学生看得懂该装什么），但聚合结论必须是不通过。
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
		// 全部是"无端口占位"探针 → 实际没有任何可判定目标 → **不得空转通过**。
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
			if expect != nil && *expect != 0 { // 参考实现写的是 `int(expect or 200)` —— 0 也是假值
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
			// 复用 `verify_helm`（含 Pod 就绪深检 —— v0.8.9 修复未同步到 checker 的浅验证）。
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

// checkComposePS 是 `compose_ps` 那一支：返回 (追加的行, 是否判通过, 是不是"闸门未开被跳过",
// 是不是"环境限制没查成", 原语错误)。行是空串表示"没追加"。
//
// **为什么要单列 `envSkip`**（v0.56.176）：`docker 未安装` / `docker compose ps` 超时这两条
// 以前返回 `ok=true` —— 那是「工具缺失 = 环境限制，不是失败」这条纪律的**误用**：
// 纪律说的是「不该因为学生没装 docker 就判他不及格」，可 `check` 是**验证工具**，
// 「没查」被报成「通过」就等于把「不知道」说成「健康」。教学场景里这条最致命：
// 一台没装 docker 的机器上，坏的 compose 项目照样打 `✓ 检查通过` + 退出码 0。
// 现在这两条与「闸门未开」同档：**计入 `envSkips`，末尾强制判不通过**，但文案仍然是
// 「环境限制」而不是「失败」—— 学生看得懂该装什么，判分也不会被白送。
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

// fieldOf 取对象字段（缺失 → nil）。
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

// pyList 复刻 `data.get(key) or []`（假值 → 空表）。
func pyList(object *pyjson.Object, key string) []any {
	value := fieldOf(object, key)
	if !pyTruthy(value) {
		return nil
	}
	switch items := value.(type) {
	case []any:
		return items
	case string:
		// Python 迭代字符串是**逐字符**（`"; ".join("ab")` == `"a; b"`）—— 照抄。
		out := make([]any, 0, len(items))
		for _, char := range items {
			out = append(out, string(char))
		}
		return out
	}
	return nil
}

// pyOrStr 复刻 `value or fallback`（字符串口径）。
func pyOrStr(value any, fallback string) string {
	if !pyTruthy(value) {
		return fallback
	}
	if text, ok := value.(string); ok {
		return text
	}
	return fallback
}

// pyTruthy 复刻 `if v` 的真值判定（空表/空串/0/None/false 都是假）。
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
	// `json.Number` 那一档必须**逐档写**（§10.4 第 158 条：漏一档 = 静默失效）。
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

// pyStr 是 Python `str()` 的标量子集（与其余层同一条口径）。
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

// pyInt 复刻 `int(value)` 的常用档（整数 / 数字字面量 / 可解析字符串）。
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
