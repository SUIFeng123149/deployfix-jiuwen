package winservice

import (
	"strings"

	"deployfix/src/internal/pyjson"
)

type FileSystem interface {
	// IsFile `Path(p).is_file()`。
	IsFile(path string) bool
	MkdirAll(path string) error
	WriteText(path string, text string, newline string) error
	// Unlink `Path(p).unlink()`（卸载时删启动文件夹项 / autostart / 用户单元）。
	Unlink(path string) error
}

type ScState struct {
	// Exists `bool(state.get("exists"))`。
	Exists bool
	// State `state.get("state", "")`。
	State string
	// RawState `state.get("raw_state", "")`。
	RawState string
}

type Deps struct {
	Platform func() string
	// Which `shutil.which(name)`（找 `nssm`；`describe` 的四个工具）。
	Which   func(name string) string
	Environ func(name string) string
	Getcwd  func() string
	HomeDir func() string
	FS      FileSystem
	Run     func(argv []string, timeoutSeconds int) (int, string)
	// ServiceState `winhost.service_state(name)`（`status` 的 SCM 那一格）。
	ServiceState   func(name string) ScState
	TokenElevation func() (bool, bool)
	GateEnv        func(string) string
}

func (d Deps) Require() Deps {
	missing := []string{}
	add := func(absent bool, name string) {
		if absent {
			missing = append(missing, name)
		}
	}
	add(d.Platform == nil, "Platform")
	add(d.Which == nil, "Which")
	add(d.Environ == nil, "Environ")
	add(d.Getcwd == nil, "Getcwd")
	add(d.HomeDir == nil, "HomeDir")
	add(d.FS == nil, "FS")
	add(d.Run == nil, "Run")
	add(d.ServiceState == nil, "ServiceState")
	add(d.TokenElevation == nil, "TokenElevation")
	add(d.GateEnv == nil, "GateEnv")
	if len(missing) > 0 {
		panic("winservice: Deps 装配不全，缺：" + strings.Join(missing, "、") +
			"（缺 Platform 会认不出 Windows、把机制选成 XDG autostart；" +
			"缺 Which 找不到 nssm 却报成「本机没有」、describe 的四个工具全空；" +
			"缺 Environ 算错启动文件夹 / autostart / 用户单元的落点；" +
			"缺 Getcwd 的 nssm 计划会把 AppDirectory 写成空串；" +
			"缺 HomeDir 在 APPDATA/HOME 缺失时算出错误位置；" +
			"缺 FS 认不出启动项在不在、也写不出任何自启文件；" +
			"缺 Run 计划里那两条 systemctl 永远跑不了、status 查不出计划任务；" +
			"缺 ServiceState 会把「服务在不在」永远报成不在；" +
			"缺 TokenElevation 会把「不认识的提权状态」与「确实没提权」混成一句话；" +
			"缺 GateEnv 闸门判定失效 —— 全是假结论）")
	}
	return d
}

// InjectionPointCount 是 `Deps` 的注入点个数（装配守卫用它钉"别悄悄少一个"）。
func InjectionPointCount() int { return 10 }

func joinPath(base string, names ...string) string {
	out := base
	for _, name := range names {
		out = concatPath(out, name)
	}
	return posix(out)
}

// parentOf 取父目录（`Path(p).parent`）。
func parentOf(path string) string { return posix(hostpathParent(path)) }

// ── 只读的小工具（不碰机器）────────────────────────────────────────────────

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

// argvList 把 `[][]string` 折成 JSON 数组的数组（空表也是 `[]`，不是 `null`）。
func argvList(steps [][]string) []any {
	out := make([]any, 0, len(steps))
	for _, step := range steps {
		item := make([]any, 0, len(step))
		for _, part := range step {
			item = append(item, part)
		}
		out = append(out, item)
	}
	return out
}

func filesObject(files *pyjson.Object) *pyjson.Object {
	if files == nil {
		return pyjson.NewObject()
	}
	out := pyjson.NewObject()
	for _, field := range files.Fields() {
		out.Set(field.Key, field.Value)
	}
	return out
}

func filesKeys(files *pyjson.Object) []string {
	out := []string{}
	if files == nil {
		return out
	}
	for _, field := range files.Fields() {
		out = append(out, field.Key)
	}
	return out
}
