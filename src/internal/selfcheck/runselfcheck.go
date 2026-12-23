package selfcheck

import (
	"slices"
	"sort"
	"strconv"
	"strings"

	"deployfix/src/internal/containerenv"
	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/toolchain"
)

// 本文件是这一层的**主函数** `RunSelfCheck`（参考实现的 `run_selfcheck`）。
//
// 九段检查的顺序**就是契约**（用户看到的表格顺序）：
//
//	1) 执行环境（平台 / 容器形态 / `deploy_mode=local|auto|container` 的降级）
//	2) docker CLI 与守护进程（不可达 → **自动拉起 Docker Desktop**，带等待窗口）+ compose 兼容层
//	3) 端口占用（**自动改 compose 宿主端口 + 备份 + 同步 meta**）
//	4) 资源（内存 / 磁盘 —— 只给手动步骤：改 .wslconfig 要重启 WSL、清镜像是破坏性操作）
//	5) 镜像缺失（**自动拉取**，各候选源独立超时 + NO_PROXY 重试）
//	5.5) 工具链环境对齐（用户级安装 / 容器 shim）
//	6) 代理
//	7) 文件卫生（CRLF → LF）
//	8) 工程位置（`/mnt/` 挂载 = IO 慢）
//	9) LLM 就绪
//
// ⚠ 四个"会改机器"的动作各自挂闸门（**关着时进门第一步就如实说明，不尝试**）：
//
//	起 Docker Desktop / 拉镜像 / docker info / compose 探测 → DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS
//	本地 Ollama 探测                                        → DEPLOYFIX_SELFCHECK_ALLOW_NETWORK
//	改 compose 端口 / 同步 meta / CRLF 改写 / 容器 shim      → DEPLOYFIX_SELFCHECK_ALLOW_WRITE
//	用户级安装工具链 / JDK                                  → DEPLOYFIX_TOOLCHAIN_ALLOW_INSTALL（复用已迁层）

// Options 是 `run_selfcheck` 的全部入参。
//
// **Go 没有关键字默认值**：调用方请从 `DefaultOptions()` 起步再覆盖需要的字段 ——
// 本函数**不**把 `0` / `false` 解释成"用默认值"（那会制造第二个默认值来源，
// 与 docs §10.4 第 22 条同族）。
type Options struct {
	// ProjectRoot `project_root`（空串 = 参考实现的 `None`）。
	ProjectRoot string
	// Env 调用方传进来的环境事实（**复用 `internal/envfingerprint` 的结论**）。
	Env EnvFacts
	// Config 应用配置（`llm` / `toolchain` 两段被读）。
	Config map[string]any
	// ComposePath `compose_path`（空串 = `None`）。
	ComposePath string
	// Images 项目声明的镜像（`meta.images or compose_facts(...)[1]`）。
	Images []string
	// Ports 项目声明的宿主端口。
	Ports []int
	// MemMB / DiskGB 项目需要的内存与磁盘。
	MemMB  int
	DiskGB float64
	// ComposeRequired 项目形态是不是 compose（决定 compose 不可用是 BLOCK 还是 WARN）。
	ComposeRequired bool
	// AutoFix / AutoPull / AutoRemapPorts / AutoStartDocker / AutoInstallTools 五个自动修复开关。
	AutoFix          bool
	AutoPull         bool
	AutoRemapPorts   bool
	AutoStartDocker  bool
	AutoInstallTools bool
	// PullTimeoutS / DaemonWaitS 两个时间窗（`pull_timeout_s=600` / `daemon_wait_s=120`）。
	PullTimeoutS int
	DaemonWaitS  int
	// Mirrors `[mirror].container_registries`（加速源，按配置顺序）。
	Mirrors []string
	// Platform `sys.platform`（空串 = 读注入的 `Platform`）。
	Platform string
	// DeployMethod 项目形态（compose/dockerfile/script/local/systemd/k8s/helm）。
	DeployMethod string
	// DeployMode 用户在设置里选的部署方式（`local` / `container` / `auto`）。
	DeployMode string
	// LocalViable 项目里有没有**可本机直跑**的东西（探测到技术栈标记 / 形态本身是 local/脚本）。
	LocalViable bool
	// SkipLLM **跳过「LLM 就绪」那一段**（M6 · N5 确定性执行档）。
	//
	// 为什么需要它：确定性档（`[deploy].executor = "direct"`）的**整条卖点**是"没有 API key 的
	// 机器也能部署"。而自检的第 9 段在没 key、没本地 Ollama 时是 **BLOCK + manual**，
	// `block_on_error` 默认 true ⇒ 用户在**进入部署之前**就被拦下 —— 而那条路上一个 token
	// 都不会花，拦它是在拦一件不需要的事（"缺 LLM"对确定性档不是缺口，是**已知前提**）。
	//
	// **零值 = 今天的行为**（不设它 ⇒ 第 9 段照跑、照判）。只在 executor=direct 时由
	// `internal/cli` 置 true —— 默认路径一个字节都不变（金标 `selfcheck` 域不碰）。
	SkipLLM bool
	// Progress 进度回调（长操作的状态推给前端；可为 nil）。
	Progress func(string)
}

// DefaultOptions 是参考实现的默认值（`auto_fix/auto_pull/auto_remap_ports/auto_start_docker/
// auto_install_tools=True`、`pull_timeout_s=600`、`daemon_wait_s=120`、`deploy_mode="auto"`）。
func DefaultOptions() Options {
	return Options{
		AutoFix:          true,
		AutoPull:         true,
		AutoRemapPorts:   true,
		AutoStartDocker:  true,
		AutoInstallTools: true,
		PullTimeoutS:     600,
		DaemonWaitS:      120,
		DeployMode:       "auto",
	}
}

// RunSelfCheck 跑一遍部署前自检：能自动修的当场修，修不了标 `manual` 交给调用方中止并列出步骤。
func RunSelfCheck(d Deps, opts Options) *Report {
	d.Require()
	// M1 · E1 / E2：把配置里的私有仓库凭据与离线镜像目录接到两条可空缝上（没配 = 老路）。
	d = hydratePullSeams(d, opts.Config)
	say := opts.Progress
	if say == nil {
		say = func(string) {}
	}
	plat := opts.Platform
	if plat == "" {
		plat = d.Platform()
	}
	root := ""
	if opts.ProjectRoot != "" {
		root = hostpath.Str(opts.ProjectRoot)
	}
	report := &Report{}
	localOnly := opts.DeployMode == "local" // 本地模式：与 Docker 相关的检查全部跳过

	// 1) 执行环境
	needsContainers := NeedsLinuxContainers(d, opts.DeployMethod, opts.ComposeRequired,
		opts.ComposePath, opts.Images)
	if localOnly {
		needsContainers = false
	}
	cenv := &ContainerEnv{}
	if needsContainers || !localOnly {
		// 用**注入的 runner**（与其余检查同一个探测通道：测试可替身、结果确定），
		// 而且**不读也不写缓存**（`use_cache=False`）。
		cenv = d.ProbeContainers(simpleRunFunc(d))
	}
	if cenv == nil {
		cenv = &ContainerEnv{}
	}
	dockerOSType, dockerServer := "", ""
	if cenv.DaemonOK {
		dockerOSType = cenv.OSType
		dockerServer = cenv.ServerVersion
	}
	if strings.HasPrefix(plat, "win") && needsContainers && dockerOSType == "" {
		code, out := Run(d, []string{"docker", "info", "--format",
			"{{.OSType}}|{{.ServerVersion}}"}, 20, nil, false)
		if code == 0 {
			if index := strings.Index(out, "|"); index >= 0 {
				dockerOSType = pyStrip(out[:index])
				dockerServer = pyStrip(out[index+1:])
			}
		}
	}

	// ──「自动」的语义（v0.56.42）──
	// 能本机直跑就如实降级（并把原因写清楚），否则仍然拦下但说清两条出路。
	downgradeReason := ""
	if opts.DeployMode == "auto" && needsContainers && !cenv.Ready() && opts.LocalViable {
		downgradeReason = cenv.Headline
		if downgradeReason == "" {
			downgradeReason = "容器环境未就绪"
		}
		report.Add(Check{Key: "deploy_mode_auto", Title: "部署方式（自动）", Status: WARN,
			Detail: "容器环境未就绪（" + downgradeReason + "）→ **本次按「本地直跑」继续**" +
				"（项目里有可本机构建/启动的源码）；想用容器就先启动 Docker Desktop，" +
				"或把「设置 → 部署方式」改成「容器化部署」",
			Fix: stepsOrFallback(cenv.Steps, "启动 Docker Desktop 后重试")})
		needsContainers = false
		localOnly = true
	} else if opts.DeployMode == "auto" && needsContainers && !cenv.Ready() {
		report.Add(Check{Key: "deploy_mode_auto", Title: "部署方式（自动）", Status: WARN,
			Detail: "容器环境未就绪（" + cenv.Headline + "），而**这个项目没有可本机直跑的" +
				"形态**（只有容器产物）：要么启动 Docker Desktop，要么换成能本机直跑的项目目录",
			Fix: stepsOrFallback(cenv.Steps, "启动 Docker Desktop 后重试")})
	}

	switch {
	case localOnly:
		report.Add(Check{Key: "platform", Title: "执行环境", Status: OK,
			Detail: windowsPrefix(plat) +
				"——部署方式设为**本地部署**：按本机运行时直跑，不需要容器（Docker 相关检查已跳过）"})
	case strings.HasPrefix(plat, "win"):
		switch {
		case !needsContainers:
			method := opts.DeployMethod
			if method == "" {
				method = "local/脚本"
			}
			report.Add(Check{Key: "platform", Title: "执行环境", Status: OK,
				Detail: "Windows 原生（" + plat + "）——本项目按 " + method + " 形态部署，" +
					"不需要 Linux 容器"})
		case dockerOSType == "linux":
			suffix := ""
			if dockerServer != "" {
				suffix = "，Docker " + dockerServer
			}
			report.Add(Check{Key: "platform", Title: "执行环境", Status: OK,
				Detail: "Windows 原生（" + plat + "）——本机 Docker 跑的是 **Linux 容器**" +
					"（OSType=linux" + suffix + "）：compose 可直接执行，无需进 WSL"})
		case dockerOSType == "windows":
			report.Add(Check{Key: "platform", Title: "执行环境", Status: BLOCK,
				Detail: "Windows 原生（" + plat + "）——本机 Docker 处于 **Windows 容器模式**" +
					"（OSType=windows），而项目镜像是 Linux 镜像，跑不了",
				Fix: stepsOrFallback(cenv.Steps,
					"Docker Desktop 托盘右键 → 「Switch to Linux containers…」后重试"),
				Manual: true})
		case cenv.State == containerenv.DesktopMissing || cenv.State == containerenv.WSLMissing ||
			cenv.State == containerenv.CLIMissing:
			// 真因是"没有可用的 Docker"：把探测到的分层步骤原样给出。
			report.Add(Check{Key: "platform", Title: "执行环境", Status: BLOCK,
				Detail: "Windows 原生（" + plat + "）——" + cenv.Headline,
				Fix:    joinStrings(cenv.Steps, "；"), Manual: true})
		default:
			report.Add(Check{Key: "platform", Title: "执行环境", Status: WARN,
				Detail: "Windows 原生（" + plat + "）——项目需要 Linux 容器，但本机 Docker 容器类型未探到" +
					"（" + orFallback(cenv.Detail, "守护进程不可达") + "）",
				Fix: stepsOrFallback(cenv.Steps, "启动 Docker Desktop 后重试")})
		}
	default:
		kind := opts.Env.EnvKind
		if kind == "" {
			kind = "bare"
		}
		report.Add(Check{Key: "platform", Title: "执行环境", Status: OK, Detail: plat + "（" + kind + "）"})
	}

	// 2) docker CLI / 守护进程（不可达 → 尝试启动 Docker Desktop）
	method := strings.ToLower(pyStrip(opts.DeployMethod))
	skipDocker := localOnly || (opts.DeployMode == "auto" &&
		(method == "local" || method == "script" || method == "systemd"))
	dockerOK := false
	subprocessGated := GateClosedSubprocess(d.GateEnv)
	switch {
	case localOnly:
		report.Add(Check{Key: "docker_cli", Title: "Docker 相关检查", Status: OK,
			Detail: "已按「本地部署」跳过（不查 docker / compose / 镜像）", Fixed: true})
	case skipDocker:
		shown := opts.DeployMethod
		if shown == "" {
			shown = "local/脚本"
		}
		report.Add(Check{Key: "docker_cli", Title: "Docker 相关检查", Status: OK,
			Detail: "部署方式「自动」+ 项目形态（" + shown + "）不需要容器" +
				" → 不查 docker / compose / 镜像"})
	case d.Which("docker") == "":
		report.Add(Check{Key: "docker_cli", Title: "Docker CLI", Status: BLOCK,
			Detail: "未找到 docker 命令（" + cenv.Headline + "）",
			Fix: stepsOrFallback(cenv.Steps,
				"安装 Docker Desktop，并在 Settings → Resources → WSL Integration 勾选当前发行版"),
			Manual: true})
	default:
		report.Add(Check{Key: "docker_cli", Title: "Docker CLI", Status: OK, Detail: "docker 命令可用"})
		code, out := 0, ""
		switch {
		case cenv.DaemonOK:
			out = orFallback(cenv.ServerVersion, "?")
		case cenv.DockerCLI:
			code, out = 1, orFallback(cenv.Detail, "Docker 守护进程不可达")
		default:
			code, out = Run(d, []string{"docker", "info", "--format", "{{.ServerVersion}}"},
				20, nil, false)
		}
		if code != 0 && opts.AutoFix && opts.AutoStartDocker && !subprocessGated {
			say("Docker 守护进程不可达，尝试启动 Docker Desktop 并等待就绪…")
			started, why := StartDocker(d, opts.DaemonWaitS, say)
			if started {
				dockerOK = true
				report.Add(Check{Key: "docker_daemon", Title: "Docker 守护进程", Status: OK,
					Detail: "原不可达，已自动启动 Docker Desktop 并等待就绪（" + why + "）",
					Fixed:  true})
			} else {
				code, out = 1, out+"；自动启动失败："+why
			}
		} else if code == 0 {
			dockerOK = true
			report.Add(Check{Key: "docker_daemon", Title: "Docker 守护进程", Status: OK,
				Detail: "可达（" + out + "）"})
		}
		if !dockerOK {
			detail := "不可达：" + out
			if code != 0 && opts.AutoFix && opts.AutoStartDocker && subprocessGated {
				// **闸门关着进门第一步就如实说明**：不是"试过了但修不好"，
				// 而是"这一步没做"（docs §10.4 第 55/72 条）。
				detail += GateNote(EnvAllowSubprocess)
			}
			report.Add(Check{Key: "docker_daemon", Title: "Docker 守护进程", Status: BLOCK,
				Detail: detail,
				Fix: "手动启动 Docker Desktop（开始菜单），确认 Settings → Resources → " +
					"WSL Integration 已勾选当前发行版，再重试",
				Manual: true})
		}
		// compose 兼容层：用统一解析器（插件 `docker compose` 不可用时退 standalone）。
		var probe ComposeProbe
		probeErr := error(nil)
		if subprocessGated {
			probe = ComposeProbe{}
		} else {
			probe, probeErr = d.ProbeCompose(simpleRunFunc(d))
		}
		if probeErr == nil && probe.Detected {
			report.Add(Check{Key: "compose", Title: "Compose 兼容层", Status: OK,
				Detail: joinStrings(probe.Cmd, " ") + "｜" +
					orFallback(probe.Version, "可用") + "｜" + probe.Label})
		} else {
			detail := "compose 不可用（试过 docker compose / docker-compose）：" + d.ComposeReason()
			if subprocessGated {
				detail = "compose **未探测**（闸门未开：" + EnvAllowSubprocess + "=1）：" +
					"不能据此判「compose 不可用」"
			}
			status := WARN
			if opts.ComposeRequired {
				status = BLOCK
			}
			report.Add(Check{Key: "compose", Title: "Compose 兼容层", Status: status,
				Detail: detail,
				Fix: "升级 Docker Desktop（自带 compose v2 插件），" +
					"或安装 standalone docker-compose",
				Manual: opts.ComposeRequired})
		}
	}

	// 3) 端口占用 → 自动改 compose 宿主端口（备份原文件）
	used := map[int]bool{}
	for _, port := range opts.Env.PortsInUse {
		used[port] = true
	}
	conflict := []int{}
	for _, port := range opts.Ports {
		if used[port] && !slices.Contains(conflict, port) {
			conflict = append(conflict, port)
		}
	}
	sort.Ints(conflict)
	if len(opts.Ports) > 0 && len(conflict) > 0 {
		// 参考实现的条件是 `auto_fix and auto_remap_ports and compose_path and
		// Path(compose_path).is_file()` —— 短路顺序也照抄（`is_file` 只在需要时问）。
		remapAllowed := opts.AutoFix && opts.AutoRemapPorts && opts.ComposePath != "" &&
			d.FS.IsFile(opts.ComposePath)
		writeGated := GateClosedWrite(d.GateEnv)
		if remapAllowed && !writeGated {
			mapping := []PortPair{}
			taken := map[int]bool{}
			for port := range used {
				taken[port] = true
			}
			for _, port := range opts.Ports {
				taken[port] = true
			}
			for _, old := range conflict {
				next := NextFreePort(old, taken)
				if RemapComposePort(d, opts.ComposePath, old, next) {
					mapping = append(mapping, PortPair{Old: old, New: next})
					taken[next] = true
				}
			}
			if len(mapping) > 0 {
				if root != "" {
					SyncMetaPorts(d, root, mapping)
				}
				parts := make([]string, 0, len(mapping))
				for _, pair := range mapping {
					parts = append(parts, strconv.Itoa(pair.Old)+"→"+strconv.Itoa(pair.New))
				}
				report.Add(Check{Key: "ports", Title: "端口占用", Status: OK,
					Detail: "端口被占用，已自动改映射：" + joinStrings(parts, "、") +
						"（原 compose 备份为 " + hostpath.Name(opts.ComposePath) + ".bak）",
					Fixed: true})
			} else {
				report.Add(Check{Key: "ports", Title: "端口占用", Status: BLOCK,
					Detail: "端口被占用且自动改写失败：" + pyStr(pyjson.AsList(conflict)),
					Fix:    "手动改 compose 的 ports 映射，或先 docker compose down 旧容器",
					Manual: true})
			}
		} else {
			detail := "端口已被占用：" + pyStr(pyjson.AsList(conflict))
			if remapAllowed && writeGated {
				detail += GateNote(EnvAllowWrite)
			}
			report.Add(Check{Key: "ports", Title: "端口占用", Status: WARN, Detail: detail,
				Fix: "确认是本项目旧容器（docker compose down）或改 compose 端口映射"})
		}
	} else if len(opts.Ports) > 0 {
		report.Add(Check{Key: "ports", Title: "端口占用", Status: OK,
			Detail: "空闲：" + pyStr(pyjson.AsList(opts.Ports))})
	}

	// 4) 资源（改 .wslconfig 需重启 WSL、清镜像是破坏性操作 → 只给手动步骤）
	if opts.MemMB != 0 && opts.Env.FreeMemMB != nil {
		free := *opts.Env.FreeMemMB
		if free < opts.MemMB {
			report.Add(Check{Key: "memory", Title: "内存", Status: BLOCK,
				Detail: "可用 " + strconv.Itoa(free) + "MB < 需要约 " + strconv.Itoa(opts.MemMB) + "MB",
				Fix: "手动步骤：① 在 C:\\Users\\<你>\\.wslconfig 写 [wsl2] memory=8GB；" +
					"② wsl --shutdown 后重启 Docker Desktop（会重启 WSL，故不自动执行）",
				Manual: true})
		} else {
			report.Add(Check{Key: "memory", Title: "内存", Status: OK,
				Detail: "可用 " + strconv.Itoa(free) + "MB（需要约 " +
					strconv.Itoa(opts.MemMB) + "MB）"})
		}
	}
	if opts.DiskGB != 0 && opts.Env.DiskFreeGB != nil {
		free := *opts.Env.DiskFreeGB
		if free < opts.DiskGB {
			report.Add(Check{Key: "disk", Title: "磁盘", Status: BLOCK,
				Detail: "剩余 " + formatNumber(free) + "GB < 需要约 " +
					formatNumber(opts.DiskGB) + "GB",
				Fix: "手动步骤：docker system df 看清占用后 docker image prune -a / " +
					"docker builder prune（删镜像是破坏性操作，故不自动执行）",
				Manual: true})
		} else {
			report.Add(Check{Key: "disk", Title: "磁盘", Status: OK,
				Detail: "剩余 " + formatNumber(free) + "GB（需要约 " +
					formatNumber(opts.DiskGB) + "GB）"})
		}
	}

	// 5) 镜像缺失 → 自动拉取（失败且检测到代理时 NO_PROXY 重试）
	if dockerOK && len(opts.Images) > 0 && !skipDocker {
		missing := []string{}
		for _, image := range opts.Images {
			code, _ := Run(d, []string{"docker", "image", "inspect", image}, 20, nil, false)
			if code != 0 {
				missing = append(missing, image)
			}
		}
		pullAttempted := opts.AutoFix && opts.AutoPull && !subprocessGated
		switch {
		case len(missing) == 0:
			report.Add(Check{Key: "images", Title: "镜像就绪", Status: OK,
				Detail: "已就绪：" + pyStr(pyjson.AsList(opts.Images))})
		case pullAttempted:
			okImages := []string{}
			reasons := []string{}
			failed := [][2]string{}
			for _, image := range missing {
				pulled, why := PullImage(d, image, opts.PullTimeoutS, opts.Env.ProxyEnv,
					opts.Mirrors, say)
				if pulled {
					okImages = append(okImages, image)
					reasons = append(reasons, why)
				} else {
					failed = append(failed, [2]string{image, why})
				}
			}
			switch {
			case len(okImages) > 0 && len(failed) == 0:
				report.Add(Check{Key: "images", Title: "镜像就绪", Status: OK,
					Detail: "已自动拉取：" + pyStr(pyjson.AsList(okImages)) + "（" +
						joinStrings(reasons, "；") + "）", Fixed: true})
			case len(okImages) > 0 && len(failed) > 0:
				names := make([]string, 0, len(failed))
				pulls := make([]string, 0, len(failed))
				for _, entry := range failed {
					names = append(names, entry[0])
					pulls = append(pulls, "docker pull "+entry[0])
				}
				detail := "已拉取 " + pyStr(pyjson.AsList(okImages)) + "；失败：" +
					pyStr(pyjson.AsList(names))
				fix := "手动执行：" + joinStrings(pulls, "；") +
					"（失败原因：" + failed[0][1] + "）"
				// 2026-10-24 实测：加速源要登录时这一档只会说「超时/失败」，得单独点破。
				if registry := AuthHint(failed); registry != "" {
					detail += "（其中一条是**镜像源要求登录**）"
					// M1 · E1：配了凭据的话术要明说"已经试过配置里的凭据"，否则用户会以为
					// 产品根本没读 [registry.credentials]。
					fix = AuthNextStepsFor(registry, pullCredentialsConfigured(d, failed)) + "；" + fix
				}
				report.Add(Check{Key: "images", Title: "镜像就绪", Status: BLOCK,
					Detail: detail, Fix: fix, Manual: true})
			default:
				pulls := make([]string, 0, len(failed))
				for _, entry := range failed {
					pulls = append(pulls, "docker pull "+entry[0])
				}
				detail := "自动拉取失败：" + failed[0][1]
				fix := joinStrings(pulls, "；")
				if registry := AuthHint(failed); registry != "" {
					detail = "自动拉取失败：镜像源要求登录（不是网络超时）—— " + registry + " 回了 401"
					if pullCredentialsConfigured(d, failed) {
						detail += "；已用 config.toml 里 [registry.credentials] 的凭据试过"
					}
					fix = AuthNextStepsFor(registry, pullCredentialsConfigured(d, failed))
				}
				report.Add(Check{Key: "images", Title: "镜像就绪", Status: BLOCK,
					Detail: detail, Fix: fix, Manual: true})
			}
		default:
			detail := "未拉取：" + pyStr(pyjson.AsList(missing))
			if opts.AutoFix && opts.AutoPull && subprocessGated {
				detail += GateNote(EnvAllowSubprocess)
			}
			pulls := make([]string, 0, len(missing))
			for _, image := range missing {
				pulls = append(pulls, "docker pull "+image)
			}
			report.Add(Check{Key: "images", Title: "镜像就绪", Status: WARN, Detail: detail,
				Fix: joinStrings(pulls, "；")})
		}
	}

	// 5.5) 工具链环境对齐（v0.12.0）：mvnw → 本机 → 用户级安装 → 容器兜底
	autoInstall := opts.AutoFix && opts.AutoInstallTools
	gates := ToolGates{
		Install: autoInstall && !toolchain.GateClosedInstall(d.GateEnv),
		Shim:    opts.AutoFix && !GateClosedWrite(d.GateEnv),
	}
	if autoInstall && !gates.Install {
		gates.InstallNote = GateNote(toolchain.EnvAllowInstall)
	}
	if opts.AutoFix && !gates.Shim {
		gates.ShimNote = GateNote(EnvAllowWrite)
	}
	report.Extend(CheckToolchain(d, root, opts.Config, autoInstall, gates, say))

	// 6) 代理
	if opts.Env.ProxyEnv != "" {
		report.Add(Check{Key: "proxy", Title: "代理环境", Status: WARN,
			Detail: "shell 代理：" + opts.Env.ProxyEnv,
			Fix:    "拉镜像失败时试 NO_PROXY=* 或临时 unset http_proxy"})
	} else {
		report.Add(Check{Key: "proxy", Title: "代理环境", Status: OK, Detail: "无 shell 代理"})
	}

	// 7) 文件卫生
	fileAutoFix := opts.AutoFix
	fileNote := ""
	if fileAutoFix && GateClosedWrite(d.GateEnv) {
		fileAutoFix = false
		fileNote = GateNote(EnvAllowWrite)
	}
	fileChecks := CheckFiles(d, root, fileAutoFix)
	if fileNote != "" && len(fileChecks) == 1 && fileChecks[0].Status == WARN {
		fileChecks[0].Detail += fileNote
	}
	report.Extend(fileChecks)

	// 8) 工程位置
	if root != "" && strings.HasPrefix(root, "/mnt/") {
		report.Add(Check{Key: "path_io", Title: "工程位置", Status: WARN,
			Detail: root + " 位于 Windows 盘挂载（IO 慢）",
			Fix:    "移到 ~/deployfix-workspace/（deployfix 默认目录）"})
	} else if root != "" {
		report.Add(Check{Key: "path_io", Title: "工程位置", Status: OK, Detail: root})
	}

	// 9) LLM（真实 key / 自动探测本地 Ollama；密钥无法代填）
	//
	// M6 · N5：确定性执行档**跳过这一段**（那是"不需要模型"的档 —— 拦它等于拦一件不必要的
	// 事，见 `Options.SkipLLM`）。**空值 ⇒ 老行为**（这一段照跑、照判，金标不变）。
	if !opts.SkipLLM {
		report.Add(CheckLLM(d, opts.Config, ""))
	}
	return report
}

// ── 小工具 ──────────────────────────────────────────────────────────────────

// stepsOrFallback 是 `"；".join(steps) or fallback`。
func stepsOrFallback(steps []string, fallback string) string {
	joined := joinStrings(steps, "；")
	if joined == "" {
		return fallback
	}
	return joined
}

// orFallback 是 `x or fallback`（空串也算假）。
func orFallback(value string, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

// windowsPrefix 复刻 `'Windows 原生（' + plat + '）' if plat.startswith('win') else plat`。
func windowsPrefix(plat string) string {
	if strings.HasPrefix(plat, "win") {
		return "Windows 原生（" + plat + "）"
	}
	return plat
}

// formatNumber 复刻 f-string 里的数字文本（`{12.5}` / `{20.0}`）。
func formatNumber(value float64) string {
	return pyjson.FormatFloat(value)
}
