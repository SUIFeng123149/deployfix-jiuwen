package remote

import (
	"archive/zip"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"deployfix/src/internal/artifacts"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

// goBundleRuntime 是 Go 形态引擎包在 `bundle.json` 里 `runtime` 那一格的取值。
//
// **与 `internal/install.GoBundleRuntime` 逐字节相同**，但这里再写一次常量：`remote` 不该
// import `install`（"网络层反向依赖安装器"是错的依赖方向 —— 参考实现里 `remote.py` 与
// `installer.py` 也是分开的两份）。两处都进判据：`install` 那侧有单测钉 Go 形态的安装，
// 这侧有单测钉"没 Python 也能推"。
const goBundleRuntime = "go"

// Plan "把引擎弄到远端"的计划（先算后做，可 `dry_run` 展示）。
type Plan struct {
	Target Target
	Probe  ProbeResult
	Action string // reuse | push | blocked
	Reason string
	Steps  []string
	Bundle string // 本地分发包路径（`BundleVersion`/`Bootstrap` 用）；空 = 没算
}

// ToDict 外部视图（键名与参考实现的 `to_dict()` 一致；**不含 `bundle` 路径**）。
func (p Plan) ToDict() map[string]any {
	steps := make([]any, 0, len(p.Steps))
	for _, step := range p.Steps {
		steps = append(steps, step)
	}
	return map[string]any{
		"target": p.Target.ToDict(), "probe": p.Probe.ToDict(),
		"action": p.Action, "reason": p.Reason, "steps": steps,
	}
}

// PlanBootstrap 决定"复用还是推送"（纯函数）。
func PlanBootstrap(target Target, bundle string, probe ProbeResult, force bool) Plan {
	bundlePath := expandUser(bundle)
	wantVersion := BundleVersion(bundlePath)
	steps := []string{}
	pushReason := "远端无安装或需要升级"
	if !probe.Reachable {
		reason := probe.Error
		if reason == "" {
			reason = "目标不可达"
		}
		return Plan{Target: target, Probe: probe, Action: "blocked", Reason: reason, Steps: steps}
	}
	if probe.Installed && !force {
		// **读得出「这是个分发包」但读不出版本 ≠ 与远端版本一致**（D13，v0.56.177）。
		//
		// 老代码写的是 same := wantVersion == "" || probe.InstalledVersion == wantVersion：
		// 只要版本读不出（zip 里没有 bundle.json / 版本字段不是字符串）就把「不知道」当成
		// 「一致」⇒ 判 reuse。用户换上新的引擎包跑 `remote deploy`，远端仍是旧引擎，
		// **升级永远不生效**，命令却回一句「与本地包一致」。
		//
		// 判据刻意**收窄到「可读的容器包」**（zip 或目录）：只有它才可能是真分发包。
		// 既不是 zip 也不是目录的输入（缺文件 / 被截断 / 根本给错路径）保持参考实现的老口径
		// —— 那是 `PlanBootstrap` 被当纯函数调用的形态（金标 `reuse_path` /
		// `installed_unknown_local_version_reuse` 冻着它），而且真到推送那一步
		// `Bootstrap` 会先在 `os.Stat` / 读取上响亮失败，不会静默装错东西。
		switch {
		case wantVersion == "" && bundleIsContainer(bundlePath):
			pushReason = "本地包版本读不出（分发包里没有可读的版本）→ 无法确认远端 v" +
				probe.InstalledVersion + " 是否最新，按推送处理"
			steps = append(steps,
				"本地包版本读不出 → 不判复用（远端 v"+probe.InstalledVersion+" 是否最新无法确认）")
		case wantVersion == "":
			return Plan{Target: target, Probe: probe, Action: "reuse", Steps: steps,
				Reason: "远端已安装 v" + probe.InstalledVersion + "（与本地包一致）"}
		case probe.InstalledVersion == wantVersion:
			return Plan{Target: target, Probe: probe, Action: "reuse", Steps: steps,
				Reason: "远端已安装 v" + probe.InstalledVersion + "（与本地包一致）"}
		default:
			steps = append(steps,
				"远端版本 v"+probe.InstalledVersion+" ≠ 本地 v"+wantVersion+" → 升级")
		}
	}
	// **Go 单文件引擎包**（第十七条轨道）：包里就是引擎本体 ⇒
	// ① 不再要求远端有 Python（参考实现这里会 `blocked`：远端没 Python 就推不动）；
	// ② 不再有"远端解压"这一步（不用 `python -m zipfile`，也不用假设有 `unzip`）——
	//    直接把这个平台的二进制推成 `<root>/DeployFix`（**名字是契约**：那份二进制起来之后
	//    cmdline 里要含 `deployfix`，否则 `engine stop` 的 pid 复用防护拒绝终止）。
	if form := readBundleForm(bundlePath, artifacts.PlatformKey(probe.OSName, probe.Arch)); form.Go {
		if form.Entry == "" {
			return Plan{Target: target, Probe: probe, Action: "blocked", Steps: steps,
				Reason: "这个 Go 引擎包里没有 " + artifacts.PlatformKey(probe.OSName, probe.Arch) +
					" 的二进制（它带的是 " + strings.Join(form.Platforms, "、") +
					"）：请在目标平台上跑构建脚本产一份，或换 Python 形态的引擎包"}
		}
		steps = append(steps,
			"推送引擎（Go 单文件）："+form.Entry+" → "+target.Label()+":"+target.Root+"/DeployFix",
			"推送清单：bundle.json → "+target.Root+"/bundle.json",
			"远端自检："+target.Root+"/DeployFix version（**不需要 Python**）")
		return Plan{Target: target, Probe: probe, Action: "push", Steps: steps,
			Reason: pushReason, Bundle: bundlePath}
	}
	if probe.Python == "" {
		return Plan{Target: target, Probe: probe, Action: "blocked", Steps: steps,
			Reason: "远端没有可用的 Python（≥3.10）：请先装 Python，或改用容器形态的目标机"}
	}
	steps = append(steps,
		"推送分发包："+filepath.Base(bundlePath)+" → "+target.Label()+":"+target.Root,
		"远端解压（用 "+probe.Python+" 的 zipfile，不假设有 unzip）",
		"远端自检："+target.Root+"/engine version")
	return Plan{Target: target, Probe: probe, Action: "push", Steps: steps,
		Reason: pushReason, Bundle: bundlePath}
}

// bundleForm 是"这个引擎包是什么形态"的**最小事实**（Go 单文件 / 目标平台的条目名 / 包里带了哪些平台）。
type bundleForm struct {
	Go        bool
	Entry     string
	Platforms []string
}

// readBundleForm 读 `bundle.json` 判形态（**只读**，与 `readBundleMeta` 共用同一份读取实现）。
//
// 平台键用 `internal/artifacts` 那一套词表（与产物命名同一份）；`platformKey` 给的是**目标**平台。
func readBundleForm(bundle string, platformKey string) bundleForm {
	raw, ok := readBundleMeta(bundle)
	if !ok {
		return bundleForm{}
	}
	parsed, err := pyjson.DecodeObject([]byte(raw))
	if err != nil {
		return bundleForm{}
	}
	runtimeValue, _ := parsed.Get("runtime")
	runtimeText, _ := runtimeValue.(string)
	if strings.TrimSpace(runtimeText) != goBundleRuntime {
		return bundleForm{}
	}
	platforms := map[string]string{}
	if value, present := parsed.Get("platforms"); present {
		if table, isObject := value.(*pyjson.Object); isObject && table != nil {
			for _, field := range table.Fields() {
				if name, isText := field.Value.(string); isText && name != "" {
					platforms[field.Key] = name
				}
			}
		}
	}
	form := bundleForm{Go: true, Entry: platforms[platformKey]}
	for key := range platforms {
		form.Platforms = append(form.Platforms, key)
	}
	sort.Strings(form.Platforms)
	return form
}

// BundleVersion 从 zip / 目录里的 `bundle.json` 读版本（读不到就空）。
//
// 边界：`version` 是非字符串/数字的**真值**（对象/数组）时参考实现会走 `str(...)` 的 repr
// 形态，这里返回空串（金标无此用例，登记在 §11.8 —— 真分发包里 version 永远是字符串）。
func BundleVersion(bundle string) string {
	meta, ok := readBundleMeta(bundle)
	if !ok {
		return ""
	}
	parsed, err := pyjson.DecodeObject([]byte(meta))
	if err != nil {
		return ""
	}
	value, _ := parsed.Get("version")
	switch item := value.(type) {
	case nil:
		return ""
	case string:
		return item
	case bool:
		if !item {
			return ""
		}
		return "True"
	case json.Number:
		return item.String()
	default:
		return ""
	}
}

// bundleIsContainer 这个本地输入**是不是一个可读的分发包容器**（zip 或目录）。
//
// 只用来区分两种「版本读不出」：
//
//	· 容器存在、里面就是没有可读版本 ⇒ 真分发包缺版本（D13 要按推送处理）；
//	· 根本不是容器（路径给错 / 文件被截断 / 普通字节）⇒ 保持参考实现的老口径，
//	  由后面真正推送时响亮失败（`Bootstrap` 的 `os.Stat` 与 ssh 那一步）。
func bundleIsContainer(bundle string) bool {
	info, err := os.Stat(bundle)
	if err != nil {
		return false
	}
	if info.IsDir() {
		return true
	}
	archive, err := zip.OpenReader(bundle)
	if err != nil {
		return false
	}
	_ = archive.Close()
	return true
}

// readBundleMeta 读 `bundle.json` 的字节（目录里直接读，zip 里从 entry 读）。
func readBundleMeta(bundle string) (string, bool) {
	info, err := os.Stat(bundle)
	if err != nil {
		return "", false
	}
	if info.IsDir() {
		raw, err := os.ReadFile(filepath.Join(bundle, "bundle.json"))
		if err != nil {
			return "", false
		}
		return string(raw), true
	}
	archive, err := zip.OpenReader(bundle)
	if err != nil {
		return "", false
	}
	defer archive.Close()
	for _, entry := range archive.File {
		if entry.Name != "bundle.json" {
			continue
		}
		handle, err := entry.Open()
		if err != nil {
			return "", false
		}
		defer handle.Close()
		buffer := make([]byte, 0, entry.UncompressedSize64)
		chunk := make([]byte, 64*1024)
		for {
			read, err := handle.Read(chunk)
			buffer = append(buffer, chunk[:read]...)
			if err != nil {
				break
			}
		}
		return string(buffer), true
	}
	return "", false
}

// Bootstrap 把引擎分发包弄到远端并自检；返回**实际执行**的计划。
//
// `env.Push` 注入"把文件送到远端 stdin"（默认走 ssh cat）。`blocked` 与任何一步失败都返回
// `*Error`（消息里带"下一步怎么办"）。
func Bootstrap(target Target, bundle string, force bool, env Env) (Plan, error) {
	say := env.say()
	probeResult, err := Probe(target, env)
	if err != nil {
		return Plan{}, err
	}
	plan := PlanBootstrap(target, bundle, probeResult, force)
	if plan.Action == "blocked" {
		return Plan{}, errorf("%s", plan.Reason)
	}
	if plan.Action == "reuse" {
		say("✓ 复用远端安装：" + plan.Reason)
		return plan, nil
	}

	info, err := os.Stat(plan.Bundle)
	if err != nil {
		return Plan{}, errorf("读不到本地分发包（%s）：%v", plan.Bundle, err)
	}
	say("→ " + target.Label() + "：推分发包（" + formatMB(info.Size()) + " MB）")

	if err := ensureDir(env, target); err != nil {
		return Plan{}, err
	}
	// **形态决定怎么送**（第十七条轨道）：Go 单文件包送**两个文件**（不做远端解压）；
	// Python 包照旧送整包、用远端的 `python -m zipfile` 解（参考实现那一份，一字未改）。
	form := readBundleForm(plan.Bundle, artifacts.PlatformKey(probeResult.OSName, probeResult.Arch))
	if form.Go {
		if err := pushGoBundleFiles(env, target, plan.Bundle, form.Entry); err != nil {
			return Plan{}, err
		}
	} else {
		remoteZip := target.Root + "/deployfix-bundle.zip"
		if err := env.push()(target, plan.Bundle, remoteZip, env); err != nil {
			return Plan{}, err
		}

		say("→ 远端解压（python -m zipfile，无需 unzip）")
		extract := target.Python + " -m zipfile -e " + pytext.Quote(remoteZip) + " " +
			remoteWord(target.Root) + " && rm -f " + remoteWord(remoteZip)
		code, out, err := callSSH(env, target, extract, env.bootstrapTimeout())
		if err != nil {
			return Plan{}, err
		}
		if code != 0 {
			return Plan{}, errorf("远端解压失败（退出码 %d）：%s", code,
				pytext.TruncateRunes(strings.TrimSpace(out), 300))
		}
	}

	say("→ 远端自检")
	engine := remoteWord(target.Root + "/engine")
	if form.Go {
		// Go 形态：推过去的那一份**就叫 `DeployFix`**（见 `pushGoBundleFiles`）——
		// 名字不是审美：`engine stop` 的 pid 复用防护要求 cmdline 里含 `deployfix`，
		// 叫 `engine` 的话**远端那份引擎会停不掉**（一手实测在 `acceptance/67` ④）。
		engine = remoteWord(target.Root + "/DeployFix")
	}
	selfCheck := "chmod +x " + engine + " 2>/dev/null; " +
		engine + " version"
	code, out, err := callSSH(env, target, selfCheck, env.bootstrapTimeout())
	if err != nil {
		return Plan{}, err
	}
	if code != 0 || !strings.Contains(out, "DeployFix") {
		return Plan{}, errorf("远端自检失败（退出码 %d）：%s", code,
			pytext.TruncateRunes(strings.TrimSpace(out), 300))
	}
	lines := pytext.SplitLines(strings.TrimSpace(out))
	say("✓ 远端就绪：" + lines[len(lines)-1])
	plan.Steps = append(plan.Steps, "完成")
	return plan, nil
}

// bootstrapTimeoutSeconds 推送/解压/自检的默认超时（参考实现 `bootstrap(..., timeout=600)`）。
const bootstrapTimeoutSeconds = 600

// pushGoBundleFiles 把 **Go 单文件引擎包**送到远端：**两个文件**（目标平台的二进制 + 清单），
// **不传整个 zip、也不在远端解压** —— 远端只要有 `sh` 就能收下并跑（连 Python 都不需要）。
//
// 两条次序不是随意的：
//   - 二进制先送（它是 **15–25 MB** 那一个，失败要**早**失败，不该白传一份清单）；
//   - 清单后送，落 `<root>/bundle.json` —— 远端探测脚本按**它的存在**认"这台机器装过没有"，
//     也让 `BundleVersion` 的版本比较在下次推送时照常生效。
//
// **有意差异（登记）**：落点固定叫 `DeployFix`（不带 `.exe`）——因为这条通道本来就是 POSIX 口径
// （`sh` + `chmod +x` + 路径用 `/`；参考实现的 Python 那条也假定 `python -m zipfile` 与 `unzip` 语义）。
// 探测到 Windows 时选出来的条目会是 `DeployFix.exe`，落到远端仍叫 `DeployFix`、随后的自检会
// **响亮失败**（而不是假装成功）—— 与"这条通道不支持 ssh 到 Windows"这件事一致。
func pushGoBundleFiles(env Env, target Target, bundle string, entry string) error {
	say := env.say()
	meta, ok := readBundleMeta(bundle)
	if !ok {
		return errorf("读不到本地分发包清单（%s）：不是有效的引擎包", bundle)
	}
	data, err := readBundleEntry(bundle, entry)
	if err != nil {
		return errorf("读不到包里的 %s：%v", entry, err)
	}
	temp, err := os.CreateTemp("", "deployfix-engine-*")
	if err != nil {
		return errorf("建临时文件失败：%v", err)
	}
	engineTemp := temp.Name()
	defer func() { _ = os.Remove(engineTemp) }()
	if _, err := temp.Write(data); err != nil {
		_ = temp.Close()
		return errorf("写临时文件失败：%v", err)
	}
	if err := temp.Close(); err != nil {
		return errorf("写临时文件失败：%v", err)
	}
	say("→ " + target.Label() + "：推 " + entry + "（" + formatMB(int64(len(data))) +
		" MB，Go 单文件引擎）")
	// 落到 `<root>/DeployFix`：**名字是契约的一部分** —— 那份二进制起来之后 cmdline 里必须含
	// `deployfix`，否则 `engine stop` 的 pid 复用防护会拒绝终止（装上就停不掉）。
	if err := env.push()(target, engineTemp, target.Root+"/DeployFix", env); err != nil {
		return err
	}
	metaTemp, err := os.CreateTemp("", "deployfix-bundle-*")
	if err != nil {
		return errorf("建临时文件失败：%v", err)
	}
	metaPath := metaTemp.Name()
	defer func() { _ = os.Remove(metaPath) }()
	if _, err := metaTemp.WriteString(meta); err != nil {
		_ = metaTemp.Close()
		return errorf("写临时文件失败：%v", err)
	}
	if err := metaTemp.Close(); err != nil {
		return errorf("写临时文件失败：%v", err)
	}
	if err := env.push()(target, metaPath, target.Root+"/bundle.json", env); err != nil {
		return err
	}
	if code, out, err := callSSH(env, target,
		"chmod +x "+remoteWord(target.Root+"/DeployFix"), env.timeoutFor(60)); err != nil {
		return err
	} else if code != 0 {
		return errorf("远端 chmod 失败（退出码 %d）：%s", code,
			pytext.TruncateRunes(strings.TrimSpace(out), 200))
	}
	return nil
}

// readBundleEntry 读 zip 里某个条目的字节（**只读**；找不到就给一条点名的错）。
func readBundleEntry(bundle string, name string) ([]byte, error) {
	archive, err := zip.OpenReader(bundle)
	if err != nil {
		return nil, err
	}
	defer func() { _ = archive.Close() }()
	for _, entry := range archive.File {
		if entry.Name != name {
			continue
		}
		handle, openErr := entry.Open()
		if openErr != nil {
			return nil, openErr
		}
		defer func() { _ = handle.Close() }()
		return io.ReadAll(handle)
	}
	return nil, errorf("包里没有 %s", name)
}

// ensureDir 在远端建好目标目录（`mkdir -p`；建不出来就明说）。
func ensureDir(env Env, target Target) error {
	code, out, err := callSSH(env, target, "mkdir -p "+remoteWord(target.Root), env.timeoutFor(60))
	if err != nil {
		return err
	}
	if code != 0 {
		return errorf("创建远端目录失败（%s）：%s", target.Root,
			pytext.TruncateRunes(strings.TrimSpace(out), 200))
	}
	return nil
}

// formatMB 复刻 Python 的 `f"{size / 1048576:.1f}"`。
func formatMB(size int64) string {
	return strconv.FormatFloat(float64(size)/1048576, 'f', 1, 64)
}

// expandUser 等价 `pathlib.Path(...).expanduser()` 的 `~` 形态（`~user` 不支持，登记在 §11.8）。
func expandUser(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err == nil && home != "" {
			return filepath.Join(home, strings.TrimPrefix(strings.TrimPrefix(path, "~"), "/"))
		}
	}
	return path
}
