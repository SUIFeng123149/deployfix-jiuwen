package intake

import (
	"deployfix/src/internal/compose"
)

// 本文件是 M2 · A5 / A6 在 `intake` 侧的**薄转发**：只回答"这个项目有哪些 compose 文件 /
// 文件里声明了哪些 profile"，解析本身在 `internal/compose`（**单一实现**，见那里的
// `Discover` 文件头）。
//
// # 为什么单独一个只读结构，不改 models.ProjectProfile
//
// A5 的卡说"把有哪些 profile 写进 profile 的**新字段**（不映射进 models.HealthTarget）"。
// 但 `models.ProjectProfile` 的字段清单/顺序被 `models` 金标域（`fields` + `validate` 的
// dump 键序）逐条冻着 —— 在那里加一格会打红一个与本卡无关的契约。所以这里给一份
// **独立的只读结构**（`ComposePlan`），谁需要谁调；默认路径（`BuildProfile`）一个字都不改，
// 于是 detect / models 两个金标域的 `calls` 与 dump 全部逐字节不变。
//
// # 只读、不猜
//
//   - "有哪些 profile"与"哪个服务属于哪个 profile"只来自 compose 文件本身（服务级
//     `services.<svc>.profiles` 是 compose spec 的正式位置；顶层 `profiles:` spec 不认，
//     但写了他也如实收进 `Declared`，**不用它猜归属**）；
//   - 文件读不到 / YAML 坏 ⇒ 表是空的（**不编**）；
//   - 不自动选 profile：这是"有哪些"，选择在 `compose.Invocation.Profiles`。

// ComposePlan 是一个 compose 工程的只读画像（A5 / A6）。
//
// 它只是 `compose.Project` 的**本层别名**：字段一律转发，免得两个包各声明一份同形结构、
// 互相赋值时再造一层转换（"同一件事只有一份定义"）。
type ComposePlan = compose.Project

// ComposeProfileGroup 是一个 profile 与它声明归属的服务。
type ComposeProfileGroup = compose.ProfileGroup

// ComposeOverrideNames 是 compose 自己**自动加载**的覆盖文件名（四份，跨平台同规）。
var ComposeOverrideNames = compose.OverrideNames

// composeProjectFS 把 `DetectFS` 的"只读两面"接到 `compose.ProjectFS` 上。
//
// 只转两个方法：`compose` 那一层的发现面就只有 `IsFile` / `ReadText`，多一个写方法
// 就等于给那一层开了一条不该有的路。
type composeProjectFS struct{ detectFS DetectFS }

// IsFile = `Path(p).is_file()`。
func (f composeProjectFS) IsFile(path string) bool { return f.detectFS.IsFile(path) }

// ReadText = `Path(p).read_text(encoding="utf-8", errors="ignore")`。
func (f composeProjectFS) ReadText(path string) (string, error) { return f.detectFS.ReadText(path) }

// composePlanFS 返回本层用的发现面（`DetectFS` 为 nil 时返回 nil —— 发现直接给零值）。
func (d Deps) composePlanFS() compose.ProjectFS {
	if d.DetectFS == nil {
		return nil
	}
	return composeProjectFS{detectFS: d.DetectFS}
}

// ReadComposePlan 从项目根找主 compose 文件并读它的只读画像（找不到 ⇒ 零值）。
func (d Deps) ReadComposePlan(root string) ComposePlan {
	primary := d.FindCompose(root)
	if primary == nil {
		return ComposePlan{}
	}
	return d.ReadComposeFilePlan(*primary)
}

// ReadComposeFilePlan 读**指定** compose 文件的只读画像（主文件由调用方给）。
func (d Deps) ReadComposeFilePlan(primary string) ComposePlan {
	return compose.Discover(d.composePlanFS(), compose.YAMLLoader(d.YAML), primary)
}

// ComposeFiles 返回"这个项目事实上由哪几份 compose 文件组成"（主文件在第一位；
// 找不到主文件 ⇒ 空列表）。
//
// 这是 A6 的发现面：**只有 1 项 = 单文件工程**（这时 `COMPOSE_FILE` 一个字节都不该设）。
func (d Deps) ComposeFiles(root string) []string {
	primary := d.FindCompose(root)
	if primary == nil {
		return []string{}
	}
	return d.ComposeFilesOf(*primary)
}

// ComposeFilesOf 返回"指定主文件所在的工程由哪几份文件组成"（主文件 + 同目录下确实存在的
// compose 覆盖文件）。
func (d Deps) ComposeFilesOf(primary string) []string {
	return compose.FilesOf(d.composePlanFS(), primary)
}
