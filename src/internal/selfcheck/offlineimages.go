package selfcheck

import (
	"os"
	"path/filepath"
	"strings"

	"deployfix/src/internal/hostpath"
)

// 本文件是**离线镜像包**（M1 · E2）的判据层。
//
// 要治的病（审查第 25 条）：全仓没有 `docker save` / `docker load` 这条路 —— 内网/离线机器
// 上一个私有镜像都拿不过来，只能靠用户自己在有网机器上 save、再手工 load（产品连"目录在哪"
// 都没写）。
//
// 三档结论，**都不许静默回落**：
//
//	命中    → `docker load -i <tar>` + `docker tag <原引用>`（与「加速源拉完打回原标签」同一形状）
//	未命中  → 才走现有「候选源 → 直连」链（老路径逐字节不变）
//	坏 tar  → **如实报错**（不静默联网）。判据是 `docker load` 自己说了失败 ——
//	          磁盘上的包坏了就是坏了，替用户"偷偷联网"会把离线环境的失败伪装成网络问题。
//
// 可空缝：`Deps.OfflineImageDir` 为空 ⇒ 整段不做（老路径逐字节不变）。

// OfflineImageTar 是离线目录里**解析到的一个包**。
type OfflineImageTar struct {
	// Path 磁盘上的 tar 路径。
	Path string
}

// offlineTarNames 返回一张镜像**可能对应的** tar 文件名（按优先级）。
//
// 两种命名都认：
//
//	<镜像短名>[-<tag>].tar          产品自己的约定（nginx-1.25.tar）
//	docker save 的默认名            docker save nginx:1.25 > nginx.tar 的常见写法：
//	                               nginx.tar / nginx-1.25.tar / library_nginx.tar
//	                               （Docker 自己不会起名，这是用户 shell 里最常见的三种）
//
// 摘要引用（nginx@sha256:…）没有可读的 tag，只按短名找。
func offlineTarNames(image string) []string {
	name := image
	if index := strings.Index(name, "@"); index >= 0 {
		name = name[:index]
	}
	lastSegment := name
	if index := strings.LastIndex(name, "/"); index >= 0 {
		lastSegment = name[index+1:]
	}
	base := lastSegment
	tag := ""
	if index := strings.LastIndex(lastSegment, ":"); index >= 0 {
		base = lastSegment[:index]
		tag = lastSegment[index+1:]
	}
	if base == "" {
		return nil
	}
	names := []string{}
	add := func(candidate string) {
		if candidate == "" {
			return
		}
		for _, existing := range names {
			if existing == candidate {
				return
			}
		}
		names = append(names, candidate)
	}
	// ① 产品约定：先带 tag（更精确），再裸短名。
	if tag != "" {
		add(base + "-" + tag + ".tar")
	}
	add(base + ".tar")
	// ② docker save 常见的另外两种写法（tag 用下划线/点连起来）。
	if tag != "" {
		add(base + "_" + tag + ".tar")
		add(base + "." + tag + ".tar")
	}
	// ③ 带命名空间的扁平写法（myorg/tool:1.0 → myorg_tool-1.0.tar）。
	if index := strings.Index(name, "/"); index >= 0 {
		flattened := strings.ReplaceAll(strings.TrimSuffix(name, ":"+tag), "/", "_")
		if tag != "" {
			add(flattened + "-" + tag + ".tar")
		}
		add(flattened + ".tar")
	}
	return names
}

// OfflineImageTarFor 在 directory 里找这张镜像对应的离线包。
//
// 第二个返回值 problem 非空 = **找到了包但包不可用**（读不了 / 是个目录 / 空文件）——
// 调用方必须如实报错，不许当作"没找到"去联网。目录本身不存在/不是目录 ⇒ (零值, "", nil)
// （= 没启用，不由这一层报错：配置了一个不存在的目录是"还没准备好"，用户下一步是拷包）。
func OfflineImageTarFor(directory string, image string) (OfflineImageTar, string, error) {
	trimmed := strings.TrimSpace(directory)
	if trimmed == "" {
		return OfflineImageTar{}, "", nil
	}
	info, err := os.Stat(trimmed)
	if err != nil || !info.IsDir() {
		return OfflineImageTar{}, "", nil
	}
	for _, name := range offlineTarNames(image) {
		path := filepath.Join(trimmed, name)
		fileInfo, err := os.Stat(path)
		if err != nil {
			continue
		}
		if fileInfo.IsDir() {
			return OfflineImageTar{}, "离线镜像目录里的 " + name +
				" 是个目录，不是 tar 包（离线镜像包必须是 docker save 出来的文件）", nil
		}
		if fileInfo.Size() == 0 {
			return OfflineImageTar{}, "离线镜像包 " + path + " 是空文件（0 字节）——" +
				"多半是 docker save 没写完/被中断；请重新 save 一次", nil
		}
		return OfflineImageTar{Path: path}, "", nil
	}
	return OfflineImageTar{}, "", nil
}

// pullFromOfflineImage 用离线包完成一次"拉取"：docker load -i <tar>，然后
// docker tag <tar 里的引用> <原引用>（load 装出来的名字可能不带 tag / 带的是短名）。
//
// 返回 (ok, why)：ok=false 时 why 是**用户能照着修的话**（坏包 / load 失败），
// 调用方必须把它当最终失败理由的一部分，**不许**再静默回落到联网。
func pullFromOfflineImage(d Deps, image string, tarPath string, timeoutSeconds int,
	progress func(string)) (bool, string) {
	if progress != nil {
		progress("从离线镜像包安装 " + image + "（" + tarPath + "，不联网）")
	}
	container := selfcheckContainer(d)
	code, out := Run(d, container.Command("load", "-i", tarPath), timeoutSeconds, nil, false)
	if code != 0 {
		return false, "离线镜像包 " + tarPath + " 装不上：docker load 失败（" + out + "）——" +
			"这个包可能坏了或不是 docker save 出来的；请在有网的机器上重新 save 一次" +
			"（本产品不代生成离线包）"
	}
	// load 成功之后的标签：tar 里带 RepoTags 时名字通常已经对了；不带/不同名时补一次 tag。
	// 判定不猜：docker image inspect <原引用> 通过就直接用，不通过才 tag。
	if code, _ := Run(d, container.ImageInspect(image), 20, nil, false); code == 0 {
		return true, "已从离线镜像包安装（" + hostpath.Name(tarPath) + "，未联网）"
	}
	loaded := offlineLoadedReference(out)
	if loaded == "" || loaded == image {
		return false, "离线镜像包 " + tarPath + " 里的镜像名不是 " + image +
			"（docker load 的输出里没认出可用的引用）——请确认包是用 docker save " + image +
			" 生成的"
	}
	if code, tagOut := Run(d, container.Tag(loaded, image), 30, nil, false); code != 0 {
		return false, "离线镜像包里的 " + loaded + " 打不回 " + image +
			"：docker tag 失败（" + tagOut + "）"
	}
	return true, "已从离线镜像包安装（" + hostpath.Name(tarPath) + "，已打回 " + image + "，未联网）"
}

// offlineLoadedReference 从 docker load 的输出里认"装成了哪个引用"。
//
// docker 的原话形如：
//
//	Loaded image: nginx:1.25
//	Loaded image ID: sha256:…          ← 只有 ID 时**不认**（没有可 tag 的引用）
//
// 只取第一条 "Loaded image: "；认不出来就回空串（调用方据此如实报错，不猜）。
func offlineLoadedReference(output string) string {
	for _, line := range strings.Split(output, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "Loaded image: ") {
			continue
		}
		return strings.TrimSpace(trimmed[len("Loaded image: "):])
	}
	return ""
}

// offlineTarProblemError 把"找到了包但不可用"折成 PullImage 的失败理由。
func offlineTarProblemError(image string, problem string) string {
	return "离线镜像包不可用（镜像 " + image + "）：" + problem + "；" +
		"离线环境请修好包后重跑（不会自动联网回落）"
}

// offlineDirectoryMissingNote 是"配了离线目录但目录不存在"的提示句。
//
// 这一档**不阻断**：配置了一个还没拷包的目录是"还没准备好"，联网那条路仍然试 ——
// 但要**说出来**，否则用户会以为离线包生效了。
func offlineDirectoryMissingNote(directory string) string {
	trimmed := strings.TrimSpace(directory)
	if trimmed == "" {
		return ""
	}
	if info, err := os.Stat(trimmed); err != nil || !info.IsDir() {
		return "（[mirror].offline_images_dir 指向的 " + trimmed +
			" 不存在或不是目录 —— 离线镜像包这一档没启用）"
	}
	return ""
}

// offlineImagesEnabled 报告离线这一档是不是开着（空目录 = 关）。
//
// 这是**可空缝的空值判定**：空串 ⇒ PullImage 整段不做（老路径逐字节不变）。
func offlineImagesEnabled(directory string) bool {
	return strings.TrimSpace(directory) != ""
}

// offlineImagesDirOf 从应用配置里读 [mirror].offline_images_dir（缺键 / 空串 ⇒ 空 = 不启用）。
//
// 展开波浪号缩写（用户把离线包放在家目录下是最常见的写法），其余原样 —— 相对路径按进程 cwd 解析
// （与 [toolchain].offline_dir 同一口径：那一档也是"用户给什么就按什么找"）。
func offlineImagesDirOf(cfg map[string]any) string {
	section, _ := cfg["mirror"].(map[string]any)
	if section == nil {
		return ""
	}
	text := strings.TrimSpace(registryText(section["offline_images_dir"]))
	if text == "" {
		return ""
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return hostpath.ExpandUser(text, home)
	}
	return text
}

// hydratePullSeams 把**配置里那两段**接到 Deps 的可空缝上（M1 · E1 / E2）。
//
// 为什么在 RunSelfCheck 里接、而不是在 System() 里接：这两档的判据都长在**配置**上
// （[registry.credentials] / [mirror].offline_images_dir），而配置是 Options 的一部分 ——
// System() 根本看不到它。所以生产装配保持两格零值（= 老路径），由这里按本次调用补上：
//
//	RegistryCreds   只在配置里真有凭据时非 nil（默认配置是空表 ⇒ 一个字节都不动）
//	OfflineImageDir 只在配置里真有目录时非空（默认空串 ⇒ 一个 docker load 都不多起）
//
// **调用方已经填了就不覆盖**（单测 / 验收可以显式注入）。
func hydratePullSeams(d Deps, cfg map[string]any) Deps {
	if d.RegistryCreds == nil {
		d.RegistryCreds = RegistryCredsFromConfig(cfg, d.Environ)
	}
	if d.OfflineImageDir == "" {
		d.OfflineImageDir = offlineImagesDirOf(cfg)
	}
	return d
}
