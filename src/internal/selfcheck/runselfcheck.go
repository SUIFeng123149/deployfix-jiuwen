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

type Options struct {
	ProjectRoot string
	Env         EnvFacts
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
	DeployMode  string
	LocalViable bool
	SkipLLM     bool
	// Progress 进度回调（长操作的状态推给前端；可为 nil）。
	Progress func(string)
}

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

func windowsPrefix(plat string) string {
	if strings.HasPrefix(plat, "win") {
		return "Windows 原生（" + plat + "）"
	}
	return plat
}

func formatNumber(value float64) string {
	return pyjson.FormatFloat(value)
}
