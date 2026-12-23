package selfcheck

import "strings"

// 2026-10-24 六仓库实测：默认加速源 `docker.m.daocloud.io` 开始要求登录 ——
// 注册表直接回
//
//	{"errors":[{"code":"UNAUTHORIZED","message":"authentication required"}]}
//	（realm="https://m.daocloud.io/auth/token"）
//
// 而 `docker pull` 在客户端这一侧只体现成「拉不下来 / 卡到超时」⇒ 产品当时把它说成
// 「拉取超时（300s）」，用户照着「超时」去换网络、重启 Docker，永远修不好。
//
// 判据只认**注册表自己说的话**（401 / UNAUTHORIZED / authentication required 等），
// 不去猜「慢」是不是「要登录」。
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

// RegistryOf 取引用里的注册表主机（`docker.m.daocloud.io/prom/prometheus` → 前者；
// `prom/prometheus` → `docker.io`）。只用来告诉用户该 `docker login` 到哪儿。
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

// AuthHint 在失败清单里找第一条「要登录」的证据，返回该去登录的注册表。
// 找不到就回空串 —— 调用方据此保持原文案，不硬拗成登录问题。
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

// AuthNextStepsFor 是 `AuthNextSteps` 的「已经试过配置里的凭据」那一档。
//
// 为什么要单独一档：用户配了 `[registry.credentials]` 之后，再看到「① docker login…」
// 会以为产品根本没读配置。所以这一档要**先点明**"已经用你配置的凭据试过了"，再给手动兜底
// （`docker login` 仍在 —— 它是用户随时可用的第二条路，不是被删掉的旧路）。
//
// `tried` 为 false 时**逐字节等于** `AuthNextSteps`（既有调用方一个字节都不动）。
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
