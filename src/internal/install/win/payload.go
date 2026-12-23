package win

import (
	"strings"

	"deployfix/src/internal/pyjson"
)

// `win_setup.payload_zip` / `_looks_like_payload` / `bundled_engine_zip`
// 与 `win_installer._version_from_zip` / `file_sha256`。
//
// 这一份冻的是 **"打进安装器肚子里的东西怎么被认出来"**：
// onefile 产物解包出来的目录里**本来就有 PyInstaller 自己的 `base_library.zip`**
// （标准库归档），按 `*.zip` 排序第一个就是它 —— 拿它去装会得到
// 「`base_library.zip` 里没找到 DeployFix：这是 client_packaging 的产物吗？」
// （报错完全指不到病因，v0.37.0 真机验收撞出来的）。
//
// 所以判据是**两条**（金标各冻一组）：
//
//	① 先按**我们的命名**找（`deployfix-client-*.zip` > `payload/*.zip` > `payload/*/*.zip` > `*.zip`）；
//	② 再按"里面真有 `DeployFix.exe`"确认（`_looks_like_payload`）。
//
// **登记在案（Go 版不需要的一步）**：`sys._MEIPASS` 是 PyInstaller onefile 的**解包目录**，
// Go 版没有这个概念（原生 exe 用 `go:embed` / 同目录资源）。这里保留 `EmbeddedBase`
// 这一条缝，因为上面两条判据与"东西摊在哪"无关（换成"产物旁边"照样成立）。

// PayloadNamePatterns 是 `payload_zip` 依次试的四个 glob（**顺序即优先级**）。
func PayloadNamePatterns() []string {
	return []string{"deployfix-client-*.zip", "payload/*.zip", "payload/*/*.zip", "*.zip"}
}

// EmbeddedEnginePattern 是引擎分发包的标准名 glob（`win_setup.bundled_engine_zip`）。
const EmbeddedEnginePattern = "deployfix-engine-*.zip"

// EmbeddedEngineLegacyNames 是老布局兜底名（**v0.56.44 真机验收抓到的**：
// 只认老名字时，安装器肚子里明明有引擎包，装完却报「引擎分发包：不在安装根」）。
func EmbeddedEngineLegacyNames() []string {
	return []string{"engine.zip", "deployfix-engine.zip"}
}

// LooksLikePayload 复刻 `_looks_like_payload`：zip 里有没有 `DeployFix.exe`。
//
// 参考实现吞掉 `(OSError, zipfile.BadZipFile)` ⇒ 一律 `False`。
// Go 侧同样：**任何**读包错误都回 `false`（"不是我们的产物"比"读不开"更接近调用方的用法）。
func LooksLikePayload(deps Deps, path string) bool {
	names, err := deps.ZIP.Names(path)
	if err != nil {
		return false
	}
	for _, name := range names {
		if strings.HasSuffix(name, "DeployFix.exe") {
			return true
		}
	}
	return false
}

// PayloadZip 复刻 `payload_zip`：在内嵌基目录里认出**我们自己的**产物 zip。
//
// 返回 `(路径, true)`；认不出回 `("", false)`（对应参考实现的 `None` ——
// 调用方据此回 `2` 并打印「这个 Setup.exe 里没有内嵌安装包（构建方式不对）」）。
func PayloadZip(deps Deps) (string, bool) {
	base := deps.EmbeddedBase()
	candidates := []string{}
	for _, pattern := range PayloadNamePatterns() {
		candidates = append(candidates, globSorted(deps, base, pattern)...)
	}
	for _, candidate := range candidates {
		if LooksLikePayload(deps, candidate) {
			return candidate, true
		}
	}
	return "", false
}

// BundledEngineZip 复刻 `bundled_engine_zip`：安装器肚子里那份引擎分发包，
// **按版本号倒序取最大的那个**。
//
// 排序键是 `(_version_key(path), path.name)`（**元组 + 文件名**），
// 而 `_version_key` 是 `tuple(int(n) for n in re.findall(r"\d+", stem)) or (0,)` ——
// 三个容易写错的点：用 **stem**（不是完整路径）、`or (0,)`、`max` 取**第一个**最大元。
func BundledEngineZip(deps Deps) (string, bool) {
	base := deps.EmbeddedBase()
	found := globSorted(deps, base, EmbeddedEnginePattern)
	for _, name := range EmbeddedEngineLegacyNames() {
		candidate := joinPath(base, name)
		if deps.FS.IsFile(candidate) {
			found = append(found, candidate)
		}
	}
	if len(found) == 0 {
		return "", false
	}
	return maxByVersionKey(found), true
}

// VersionFromZip 复刻 `win_installer._version_from_zip`：产物 zip 里的版本。
//
// 三步（**次序是契约**）：
//
//  1. 包里的清单（`client-bundle.json` 的 `version`）—— 读得到就用它；
//  2. 读不到就**把产物解出来问它自己**（`DeployFix.exe version`，正则取**最后**一个版本号）；
//  3. 还读不到就按**文件名**里的版本号（正则取**第一个**）。
//
// 第 1 步的"打不开这个 zip"**不吞**（参考实现那一句 `with zipfile.ZipFile(...)` 在
// `suppress` 之外）—— 所以这里也把它当 error 交回；第 2、3 步的失败一律吞掉。
//
// **第 2 步用的是 `install.ExtractZip`**（父层已有的唯一一份解包实现）——
// 本层不重写解压（重写一份就是"权限位还原"那条坑再来一遍，D29）。
func VersionFromZip(deps Deps, archive string) (string, error) {
	names, err := deps.ZIP.Names(archive)
	if err != nil {
		return "", err
	}
	for _, name := range names {
		if !strings.HasSuffix(name, "client-bundle.json") {
			continue
		}
		data, readErr := deps.ZIP.Read(archive, name)
		if readErr != nil {
			continue
		}
		parsed, parseErr := pyjson.DecodeObject(data)
		if parseErr != nil {
			continue
		}
		if value := pyStr(parsed, "version"); value != "" {
			return value, nil
		}
	}
	found := ""
	work, mkErr := deps.Mkdtemp("deployfix-setup-ver-")
	if mkErr == nil {
		if extractErr := deps.ExtractZip(archive, work); extractErr == nil {
			if exe := rglobFirst(deps, work, "DeployFix.exe"); exe != "" {
				result, runErr := deps.Run([]string{exe, "version"},
					RunOptions{TimeoutSeconds: 120})
				if runErr == nil && result != nil {
					found = VersionMatchesLast(result.Stdout + result.Stderr)
				}
			}
		}
		_ = deps.FS.RemoveAll(work)
	}
	if found != "" {
		return found, nil
	}
	return VersionMatchesFirst(baseNameOf(archive)), nil
}

// FileSHA256 复刻 `win_installer.file_sha256`：`path.open("rb")` + 分块 `read(1 << 20)`。
//
// **薄转发到 `FileSystem.SHA256Stream`**：`client_installer._sha256` 与
// `win_installer.file_sha256` 的分块大小**逐字节相同**（`1 << 20`），
// 判据只有一份 —— 本层不再写第二个哈希循环。
func FileSHA256(deps Deps, path string) (string, error) { return deps.FS.SHA256Stream(path) }
