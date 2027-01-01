package selfcheck

import (
	"os"
	"path/filepath"
	"strings"

	"deployfix/src/internal/hostpath"
)

type OfflineImageTar struct {
	// Path 磁盘上的 tar 路径。
	Path string
}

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
	if tag != "" {
		add(base + "-" + tag + ".tar")
	}
	add(base + ".tar")
	if tag != "" {
		add(base + "_" + tag + ".tar")
		add(base + "." + tag + ".tar")
	}
	if index := strings.Index(name, "/"); index >= 0 {
		flattened := strings.ReplaceAll(strings.TrimSuffix(name, ":"+tag), "/", "_")
		if tag != "" {
			add(flattened + "-" + tag + ".tar")
		}
		add(flattened + ".tar")
	}
	return names
}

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

func offlineImagesEnabled(directory string) bool {
	return strings.TrimSpace(directory) != ""
}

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

func hydratePullSeams(d Deps, cfg map[string]any) Deps {
	if d.RegistryCreds == nil {
		d.RegistryCreds = RegistryCredsFromConfig(cfg, d.Environ)
	}
	if d.OfflineImageDir == "" {
		d.OfflineImageDir = offlineImagesDirOf(cfg)
	}
	return d
}
