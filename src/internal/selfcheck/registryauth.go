package selfcheck

import "strings"

var authMarkers = []string{
	"UNAUTHORIZED",
	"unauthorized",
	"authentication required",
	"no basic auth credentials",
	"401 ",
	"denied: requested access",
}

// RegistryAuthFailure 判断一次拉取失败是不是「镜像源要登录」。
func RegistryAuthFailure(output string) bool {
	for _, marker := range authMarkers {
		if strings.Contains(output, marker) {
			return true
		}
	}
	return false
}

func RegistryOf(ref string) string {
	cut := ref
	if index := strings.Index(cut, "@"); index >= 0 {
		cut = cut[:index]
	}
	segments := strings.Split(cut, "/")
	if len(segments) > 1 && (strings.ContainsAny(segments[0], ".:") || segments[0] == "localhost") {
		return segments[0]
	}
	return "docker.io"
}

func AuthHint(failed [][2]string) string {
	for _, entry := range failed {
		if RegistryAuthFailure(entry[1]) {
			return RegistryOf(entry[0])
		}
	}
	return ""
}

// AuthNextSteps 是「要登录」这一档的两条下一步（照用户能做的话写）。
func AuthNextSteps(registry string) string {
	return "两步任选：① `docker login " + registry + "`（用你自己的账号），然后重跑；" +
		"② 把 config.toml 的 [mirror].container_registries 换成一个不需要登录的源（或清空数组直接走 Docker Hub）。"
}

func AuthNextStepsFor(registry string, tried bool) string {
	if !tried {
		return AuthNextSteps(registry)
	}
	return "已用 config.toml 里 [registry.credentials] 配置的凭据试过（令牌只在一次性的 " +
		"DOCKER_CONFIG 里，不进命令行）——这次仍然要求登录，通常是：① 账号/令牌不对或过期" +
		"（token_ref 指向的值要重新生成）；② 该账号没有这个镜像的拉取权限；③ 令牌缺 " +
		"read:packages / pull 权限。两条下一步任选：① 修好 token_ref 指向的令牌后重跑；" +
		"② 手动兜底：`docker login " + registry + "`（用你自己的账号），然后重跑。"
}
