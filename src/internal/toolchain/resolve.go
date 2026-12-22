package toolchain

import (
	"strings"

	"deployfix/src/internal/pyjson"
)

// 目录 / 配置开关 —— `tools_dir` / `shim_dir` / `install_dir` / `auto_install_enabled`。

// DefaultToolsDir 是用户级安装目录的默认值（`[toolchain].dir` 的缺省；进金标 constants）。
const DefaultToolsDir = "~/.deployfix/tools"

// WrapperFiles 是"项目自带 wrapper"的文件名（T0 的判据；只对这几个工具存在）。
//
// 顺序/内容进金标 constants。**Windows 的 `.cmd`/`.bat` 形式**（`mvnw.cmd`/`gradlew.bat`）
// 属于 shim 那一半（下一批），这里只冻 POSIX 的名字。
var WrapperFiles = map[string]string{"maven": "mvnw", "gradle": "gradlew"}

// Need 是 `NEED_MAP` 的一项：`local` 子类的运行时检查项与工具链检查项。
type Need struct {
	Requires []string
	Tools    []string
}

// NeedMap 复刻 `NEED_MAP`（`local` 子类 → (运行时, 工具链)）—— 进金标 constants。
var NeedMap = map[string]Need{
	"maven":  {Requires: []string{"java"}, Tools: []string{"maven"}},
	"gradle": {Requires: []string{"java"}, Tools: []string{"gradle"}},
	"node":   {Requires: []string{"node"}, Tools: []string{"npm"}},
	"python": {Requires: []string{"python"}, Tools: []string{}},
	"go":     {Requires: []string{"go"}, Tools: []string{}},
	"rust":   {Requires: []string{}, Tools: []string{"cargo"}},
	"dotnet": {Requires: []string{}, Tools: []string{"dotnet"}},
	"php":    {Requires: []string{"php"}, Tools: []string{}},
	"make":   {Requires: []string{}, Tools: []string{"make"}},
	// A7 / E3（M2）：ruby 与 Gemfile 识别同批补上。ruby 的 `requires` 是 `ruby` 自己 ——
	// 它既是运行时又是工具链，与 php / python 同形（`requires` 那条路只做 `which` 探测，
	// 版本对齐走 `*_plan` 那一族；ruby 没有专属 plan，所以这里保持最简单的形状）。
	"ruby": {Requires: []string{"ruby"}, Tools: []string{"ruby"}},
}

// HasDownloadableArchive 回答"这条工具链到底有没有能下的东西"（v0.56.145）。
//
// 判据放在**表**里而不是"试一次下载"：`urls` 或任一 `[<key>.versions]` 有地址就算有。
//
// v0.56.186（E3）复核了剩下没有归档的四条，每一条都是**真的有理由**，不是漏填：
//
//	cargo —— rustup 的 `dist/<channel>/<target>/rustup-init` 是单文件、可校验，**但**
//	          rustup-init 只装 rustup 本体；`cargo` / `rustc` 还得由 rustup 在运行时
//	          从 static.rust-lang.org 再下一整套（channel manifest + 各组件 tar.xz）。
//	          本表的 T2 是「一份归档 → 一个可执行文件 → 原子改名」，装完一次就结束，
//	          表达不了「装完之后还要再联网拉组件」这件事 ⇒ 维持 T3 容器兜底（D97 判据：
//	          不写「将自动安装」而实际没有可用归档）。
//	dotnet / php —— **已有**归档（v0.56.168 起按版本登记），本注释不再点名它们。
//	ruby —— 官方只发源码 tar.xz（现场编译），没有单文件整包 ⇒ T3。
//	make —— 归发行版包管理器，不代装 ⇒ T3（镜像里带 make + gcc）。
func HasDownloadableArchive(spec *Spec) bool {
	if spec == nil {
		return false
	}
	return len(spec.URLs) > 0 || len(spec.VersionURLs) > 0
}

// ToolsDir 复刻 `tools_dir(config)`：`[toolchain].dir`（缺省 `~/.deployfix/tools`）→ 展开 `~`。
//
// **为什么 expanduser 是注入的**：HOME 属于跑测试那台机器（金标里冻一个 `<HOME>` 就假红了）。
func ToolsDir(deps Deps, config map[string]any) string {
	section := sectionOf(config, "toolchain")
	raw := DefaultToolsDir
	if value, ok := section["dir"]; ok && truthyOf(value) { // `str(cfg.get("dir") or "…")`
		raw = pyStr(value)
	}
	return PosixJoin(deps.ExpandUser(raw))
}

// ShimDir 复刻 `shim_dir(config)`：`<tools_dir>/bin`。
func ShimDir(deps Deps, config map[string]any) string {
	return PosixJoin(ToolsDir(deps, config), "bin")
}

// InstallDir 复刻 `install_dir(spec, config)`：`<tools_dir>/<key>-<version>`。
func InstallDir(deps Deps, spec *Spec, config map[string]any) string {
	return PosixJoin(ToolsDir(deps, config), spec.Key+"-"+spec.Version)
}

// AutoInstallEnabled 复刻 `auto_install_enabled(config)`：`bool(cfg.get("auto_install", True))`。
//
// 缺键 → true；显式 `false` / `0` / `""` → false（`bool()` 的真值判定）。
func AutoInstallEnabled(config map[string]any) bool {
	section := sectionOf(config, "toolchain")
	value, ok := section["auto_install"]
	if !ok {
		return true
	}
	return truthyOf(value)
}

// Plan 是 `Plan`（`@dataclass`）的翻译 —— **字段名与顺序照抄**（`Dump()` 的键序进金标）。
//
// 三条指针字段的语义与 Python 的 `None` 一一对应（`bin_dir` / `host_version` / `user_version`）：
// Go 的字符串零值 `""` 会被 `capabilities._toolchain_row` 渲染成空串，而参考实现的
// `getattr(plan, "kind")` 那条路要的是**字段存在**（它不区分 None 与空串，因为 kind 一定有值）。
//
// `capabilities` 的工具链行只读 `Kind` / `Detail` / `Installable` 三个字段
// （`pyGetAttr` 按名字反射取），所以这三个的**名字与类型**不能改。
type Plan struct {
	Key            string
	Title          string
	Kind           string // wrapper | host | user | install | container | none
	Detail         string
	BinDir         *string
	HostVersion    *string
	UserVersion    *string
	ContainerImage string
	Installable    bool
	Wrapper        string
	Notes          []string
}

// OK 复刻 `Plan.ok`：只有 T0/T1/T2/T3 四条路算"可用"。
//
// **`install` 不算 ok**：它是"待自动安装"（还没装），把它算成可用会让缺项表漏报。
func (p *Plan) OK() bool {
	switch p.Kind {
	case "wrapper", "host", "user", "container":
		return true
	}
	return false
}

// PlanLabels 是 `Plan.label` 的中文标签表（用户可见，进金标 constants）。
var PlanLabels = map[string]string{
	"wrapper":   "项目自带 wrapper",
	"host":      "本机",
	"user":      "用户级安装",
	"install":   "待自动安装",
	"container": "容器兜底",
	"none":      "不可用",
}

// Label 复刻 `Plan.label`：认不出 kind 就回它自己。
func (p *Plan) Label() string {
	if label, ok := PlanLabels[p.Kind]; ok {
		return label
	}
	return p.Kind
}

// Dump 折成保序对象（键序 = dataclass 声明序；金标对账用）。
func (p *Plan) Dump() *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("key", p.Key),
		pyjson.F("title", p.Title),
		pyjson.F("kind", p.Kind),
		pyjson.F("detail", p.Detail),
		pyjson.F("bin_dir", optionalString(p.BinDir)),
		pyjson.F("host_version", optionalString(p.HostVersion)),
		pyjson.F("user_version", optionalString(p.UserVersion)),
		pyjson.F("container_image", p.ContainerImage),
		pyjson.F("installable", p.Installable),
		pyjson.F("wrapper", p.Wrapper),
		pyjson.F("notes", pyjson.AsList(p.Notes)),
	)
}

// ResolveOptions 对应 `resolve` 的三个关键字入参（`host` / `docker_available` / `runtime_ok`）。
//
// 指针字段是为了区分"没给"与"给了零值"（Go 零值 ≠ Python 默认值，§10.4 第 12/22 条）：
//
//   - `Host` nil → **现探**（`host_tool`）；`&HostProbe{}` = 明确"两个都没有"（`(None, None)`）；
//   - `DockerAvailable` nil → 查 `which("docker")`；
//   - `RuntimeOK` nil → 每个 requires 都现查 `which`。
type ResolveOptions struct {
	Host            *HostProbe
	DockerAvailable *bool
	RuntimeOK       map[string]bool
}

// Resolve 复刻 `resolve(key, root, config, *, host=None, docker_available=None, runtime_ok=None)`。
//
// 返回 `(nil, nil)` = 这个 key 不在工具链表里（参考实现的 `None`）；
// `(nil, error)` = 表读不出来（`_resolve_row` 会折成"按不可用处理"的文案给用户）。
//
// 四级策略与参考实现**逐条对齐**（含"先判 wrapper、再探本机、再用户级"的顺序）。
func Resolve(deps Deps, key string, root *string, config map[string]any, opts ResolveOptions) (*Plan, error) {
	deps.Require()
	spec, err := deps.Specs.Get(key)
	if err != nil {
		return nil, err
	}
	if spec == nil {
		return nil, nil
	}
	plan := &Plan{
		Key:            spec.Key,
		Title:          spec.Title,
		Kind:           "none",
		Detail:         "",
		ContainerImage: spec.ContainerImage,
	}

	// T0：项目自带 wrapper（只对 maven/gradle 存在；`root` 为空就不看）。
	wrapper := WrapperFiles[spec.Key]
	if root != nil && wrapper != "" && deps.FS.IsFile(PosixJoin(*root, wrapper)) {
		plan.Kind = "wrapper"
		plan.Wrapper = wrapper
		plan.Detail = "项目自带 ./" + wrapper + "（版本由项目决定，优先使用）"
		return plan, nil
	}

	// T1：本机 PATH（版本 ≥ min_version 才算满足）。
	host := HostProbe{}
	if opts.Host != nil {
		host = *opts.Host
	} else {
		host = HostTool(deps, spec)
	}
	plan.HostVersion = host.Version
	if host.Exe != nil && *host.Exe != "" && VersionOK(host.Version, spec.MinVersion) {
		plan.Kind = "host"
		plan.Detail = "本机 " + spec.Executable + " " + orDefault(host.Version, "（版本未知）")
		return plan, nil
	}

	// T2：用户级安装（已经解包好的）。
	if userBase := InstalledTool(deps, spec, config); userBase != nil {
		binDir := PosixJoin(*userBase, spec.Bin)
		exePath := PosixJoin(binDir, spec.Executable)
		plan.Kind = "user"
		plan.BinDir = &binDir
		plan.UserVersion = ProbeVersion(deps, spec, &exePath)
		plan.Detail = "用户级 " + spec.Key + " " + spec.Version + "（" + *userBase + "）"
		return plan, nil
	}

	// 本机有、但版本不够 → 记一条提示（用户看得到"Why 没走 T1"）。
	if host.Exe != nil && *host.Exe != "" && host.Version != nil && *host.Version != "" {
		plan.Notes = append(plan.Notes,
			"本机 "+spec.Executable+" "+*host.Version+" < 要求 "+spec.MinVersion)
	}

	// 运行时（java/node…）：**`which` 一定会被调用一次** —— 参考实现把它写在
	// `runtimes.get(r, shutil.which(r) is not None)` 的**默认值位置**上，Python 会先求值。
	// 这一条也进契约（金标 calls 里有它，哪怕 runtime_ok 已经给了答案）。
	runtimes := opts.RuntimeOK
	missing := []string{}
	for _, name := range spec.Requires {
		present := deps.Which(name) != ""
		if given, ok := runtimes[name]; ok {
			present = given
		}
		if !present {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		plan.Notes = append(plan.Notes,
			"缺少运行时 "+strings.Join(missing, ", ")+"（容器兜底自带）")
	}

	// T2'：允许自动安装、运行时齐、而且**真的有可下载的归档** → 交给调用方去装。
	//
	// v0.56.145：第三个条件是新加的。cargo / dotnet / php 这类"只做容器兜底"的条目
	// （`urls` 与 `[<key>.versions]` 都是空的）旧逻辑照样把 `Kind` 置成 `install`
	// ——「将自动安装 …」说出口之后，用户点下去才在 `Install` 里撞见「没有可下载的 URL」。
	// 先把话说在前面：没有归档就别许愿，往下走容器兜底。
	// v0.56.168：第四道门是"本平台是否真有那份包"。toml 里 node / python 只登记了 Windows 包，
	// 旧条件照样许愿"将自动安装"，用户点下去才在下载/解包时撞墙 —— 空许愿比不许愿更坏。
	platformOK := false
	if !HasDownloadableArchive(spec) {
		plan.Notes = append(plan.Notes,
			"这条工具链没有登记可下载的归档 —— 自动安装不可用，只走容器兜底或手动安装")
	} else if AutoInstallEnabled(config) && len(missing) == 0 {
		// 只在「真有可能装」时才去算本平台有没有那份包：URLsFor 会读平台，
		// 无条件算会给每一份金标的 calls 多记两条 platform（v0.56.168 实测 4 例，
		// 结果一模一样、只有调用序列变）—— 判据是「许不许愿」，不是「永远去问一次」。
		platformOK = PlatformArchiveAvailable(deps, spec)
		if !platformOK {
			plan.Notes = append(plan.Notes,
				"这条工具链登记了归档，但没有适用于本平台（"+deps.Platform.System()+"/"+deps.Platform.Machine()+
					"）的那一份 —— 自动安装不可用，只走容器兜底或手动安装")
		}
	}
	if platformOK {
		plan.Kind = "install"
		plan.Installable = true
		plan.Detail = "将自动安装 " + spec.Key + " " + spec.Version + " 到 " +
			InstallDir(deps, spec, config) + "（免 root，约 9MB）"
		return plan, nil
	}

	// T3：容器兜底。
	dockerAvailable := false
	if opts.DockerAvailable != nil {
		dockerAvailable = *opts.DockerAvailable
	} else {
		dockerAvailable = deps.Which("docker") != ""
	}
	if dockerAvailable && spec.ContainerImage != "" {
		plan.Kind = "container"
		plan.Detail = "用容器构建：" + spec.ContainerImage + "（挂载项目目录，产物回写）"
		return plan, nil
	}

	// T4：都不行 —— 明确告知（`detail` 是用户看到的那句话）。
	plan.Detail = "本机无 " + spec.Executable + "，且自动安装/容器兜底均不可用"
	return plan, nil
}

// ResolveForProject 复刻 `resolve_for_project(root, config, local_hint, ...)`：
// 项目需要哪些工具链 + 各自的解析结论（`local` 形态才需要）。
//
// `host` 是"按 key 给的探测结果"（`{key: (exe, version)}`）；非 dict 的 host 一律当没给
// （参考实现里 `isinstance(host, dict)` 那一判）。
func ResolveForProject(deps Deps, root *string, config map[string]any, localHint string,
	opts ResolveOptions, host map[string]HostProbe) ([]*Plan, error) {
	deps.Require()
	need, ok := NeedMap[localHint]
	if !ok {
		need = Need{}
	}
	out := []*Plan{}
	for _, key := range need.Tools {
		step := opts
		step.Host = nil
		if probe, ok := host[key]; ok {
			step.Host = &probe
		}
		plan, err := Resolve(deps, key, root, config, step)
		if err != nil {
			return out, err
		}
		if plan != nil {
			out = append(out, plan)
		}
	}
	return out, nil
}

// orDefault 复刻 `x or fallback`（`None` / 空串都落 fallback）。
func orDefault(value *string, fallback string) string {
	if value == nil || *value == "" {
		return fallback
	}
	return *value
}

func optionalString(value *string) any {
	if value == nil {
		return nil
	}
	return *value
}
