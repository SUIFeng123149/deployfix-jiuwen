package deployed

// v0.56.83：**中间件的「发现」层** —— 「停止/启动带上中间件」不再依赖会话收尾那次采集。
//
// # 为什么必须补这一层（一手现场）
//
// v0.56.82 的做法是"读会话收尾落下的 sidecar"（`<root>/.deployfix/middleware.json`）。
// 真机上那份文件**根本不存在**，而原因不是"机制没生效"，是**采集器的判据太窄**：
// 它只认 `docker compose … up -d <基础设施服务>`（`internal/web/middleware.go` 的
// `parseMiddlewareStart`）。而现场那条记录（`yudao`，建于 v0.56.81 之前的形态）里，
// 中间件其实是**两条 `docker run`**：
//
//	docker run -d --name yudao-redis -p 6379:6379 redis:6-alpine
//	docker run -d --name yudao-mysql -p 13306:3306 -e MYSQL_ROOT_PASSWORD=… \
//	  -v D:/yudao/sql/mysql/ruoyi-vue-pro.sql:/docker-entrypoint-initdb.d/01-ruoyi-vue-pro.sql:ro \
//	  mysql:8 --character-set-server=utf8mb4 …
//
// （`~/.deployfix/sessions/s01f46761e7/transcript.jsonl` 第 7/9 与 8/10 条；
//  `sessions.db` 的 `commands` 表第 544/545 行。）
// ⇒ `splitComposeCommand` 当场返回 false ⇒ **一条都不收** ⇒ 停止/启动都不带中间件。
//
// 更要紧的是**它为什么不能用"再采集一次"来修**：用户现在这条记录是既成事实，
// 它永远不会有 sidecar。所以主路径必须是**运行时现问 Docker**：
//
//	「这个部署根目录下有哪些容器？」→ 停就停它们、起就起它们。
//
// sidecar 只当**补充信息**（用哪几个 `-f`、哪个 compose 项目名、服务名清单）。
//
// # 归属判据（宁可不做，也不误伤）
//
// 只见了下面任一条的容器才算"属于这个部署"：
//
//	① `com.docker.compose.project` 就是本部署的 compose 项目名（显式比对）；
//	② `.project.working_dir` / `.project.config_files` 落在本部署根目录下；
//	③ 容器名以 `<登记名>-` 开头**且**名字或镜像像基础设施（`mysql`/`redis`…）；
//	④ 有 bind mount 的宿主源路径落在本部署根目录下（现场那条 mysql 就是：
//	   `D:/yudao/sql/mysql/ruoyi-vue-pro.sql`）。
//
// ③ 的"像基础设施"这道附加判据是防误伤：`<登记名>-` 这种前缀太普通，
// 光靠它去 `docker stop` 别人的容器是不可接受的。④ 不需要它 —— 挂载源在项目目录里
// 就是"这个项目的容器"的硬证据。
//
// ⚠ 三条硬边界照旧：不动 `registry.DeployedFields`（22 格）、不动
// `internal/web/backfill.go` 的端口/URL 算法、不动 `start_cmds`（中间件永远是**另一步**）。

import (
	"bufio"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"deployfix/src/internal/intake"
	"deployfix/src/internal/pyjson"
)

// MiddlewareContainer 一个"可能属于本部署"的容器（只留判归属与拼命令要用的格）。
type MiddlewareContainer struct {
	// Name 容器名（`docker stop/start` 用它）。
	Name string
	// Project `com.docker.compose.project`；空 = 不属于任何 compose 项目（`docker run` 起的）。
	Project string
	// WorkingDir / ConfigFiles / Service 都是 compose 标签（用于整组 stop/up）。
	WorkingDir  string
	ConfigFiles []string
	Service     string
	// Image 镜像名（`mysql:8` 这种，参与"像不像基础设施"的判据）。
	Image string
	// Running 现在在不在跑（`Up …`）。
	Running bool
	// Mounts 是 bind mount 的**宿主源路径**（归属判据 ④ 用它）。
	Mounts []string
	// Volumes 是卷名（匿名卷是那串 hash）—— 迁移说明要如实点出"数据在哪个卷里"。
	Volumes []string
}

// middlewarePSFormat 是问"现在有哪些容器"的那一条（字段顺序即解析顺序）。
//
// ⚠ **不要在这里放 `{{.Mounts}}`**：`docker ps --format` 会像表格视图那样**截断**它
// （实测真机输出 `/run/desktop/m…`），拿去比对路径必然失败。卷与挂载走 `docker inspect`
// （`docker inspect -f` 不截断）。
const middlewarePSFormat = `{{.Names}}` + "\t" + `{{.Label "com.docker.compose.project"}}` + "\t" +
	`{{.Label "com.docker.compose.project.working_dir"}}` + "\t" +
	`{{.Label "com.docker.compose.project.config_files"}}` + "\t" +
	`{{.Label "com.docker.compose.service"}}` + "\t" + `{{.Image}}` + "\t" + `{{.Status}}`

// middlewareInspectFormat 取一个容器的卷与 bind 挂载（一行一个容器，`|` 分段）。
//
// `.Name` 带前导 `/`（`/yudao-mysql`）——解析时要削掉，否则名字比对永远不等。
const middlewareInspectFormat = `{{.Name}}|{{range .Mounts}}{{if eq .Type "bind"}}{{.Source}}` + "\x1f" + `{{end}}{{end}}|{{range .Mounts}}{{if .Name}}{{.Name}}` + "\x1f" + `{{end}}{{end}}`

// ── 解析（纯函数：金标/单测直接喂字符串）───────────────────────────────────────

// ParseMiddlewarePS 解析 `docker ps -a --format <middlewarePSFormat>` 的输出。
//
// 字段不足 7 格的行**整行丢掉**（脏行不该把一整条发现带偏）；空行跳过。
func ParseMiddlewarePS(text string) []MiddlewareContainer {
	out := []MiddlewareContainer{}
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		cells := strings.Split(line, "\t")
		if len(cells) < 7 {
			continue
		}
		name := strings.TrimSpace(cells[0])
		if name == "" {
			continue
		}
		out = append(out, MiddlewareContainer{
			Name:        name,
			Project:     strings.TrimSpace(cells[1]),
			WorkingDir:  strings.TrimSpace(cells[2]),
			ConfigFiles: splitConfigFiles(cells[3]),
			Service:     strings.TrimSpace(cells[4]),
			Image:       strings.TrimSpace(cells[5]),
			Running:     strings.HasPrefix(strings.TrimSpace(cells[6]), "Up"),
		})
	}
	return out
}

// splitConfigFiles 把 `com.docker.compose.project.config_files` 拆成路径列表。
//
// 真机上是**一个**路径；多 `-f` 的项目是逗号分隔（Windows 盘符里的 `:` 不是分隔符，
// 所以只按逗号切）。
func splitConfigFiles(text string) []string {
	out := []string{}
	for _, part := range strings.Split(text, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// ParseMiddlewareInspect 解析 `docker inspect -f <middlewareInspectFormat> <names…>` 的输出。
//
// 返回 `{容器名: (bind 源, 卷名)}`；名字带前导 `/` 时削掉（`docker inspect` 的 `.Name` 形状）。
func ParseMiddlewareInspect(text string) map[string]struct {
	Mounts  []string
	Volumes []string
} {
	out := map[string]struct {
		Mounts  []string
		Volumes []string
	}{}
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		cells := strings.Split(line, "|")
		if len(cells) < 3 {
			continue
		}
		name := strings.TrimPrefix(strings.TrimSpace(cells[0]), "/")
		if name == "" {
			continue
		}
		out[name] = struct {
			Mounts  []string
			Volumes []string
		}{Mounts: splitUnitSeparated(cells[1]), Volumes: splitUnitSeparated(cells[2])}
	}
	return out
}

// splitUnitSeparated 拆 `\x1f` 分隔的列表（模板里用 `\x1f` 当分隔符，路径里的逗号不会撞车）。
func splitUnitSeparated(text string) []string {
	out := []string{}
	for _, part := range strings.Split(text, "\x1f") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// ── 路径判据（Windows 与 WSL 两种写法都要认）──────────────────────────────────

// MiddlewarePathUnder 判断 `path` 是不是 `root` 自己或它下面的东西。
//
// 为什么要自己归一而不复用 `Deps.Norm`：这里的输入来自 **Docker 守护进程**（宿主视角，
// `D:\yudao\…` / `D:/yudao/…`），而判据可能在 WSL 里跑（`/mnt/d/yudao/…`）——
// 两边都要能对上，否则"发现"在真机上就不是"发现"了。
func MiddlewarePathUnder(path, root string) bool {
	left, right := middlewareNormPath(path), middlewareNormPath(root)
	if left == "" || right == "" {
		return false
	}
	return left == right || strings.HasPrefix(left, right+"/")
}

// middlewareNormPath 把一条路径归一到"可以逐字比对"的形状。
//
//   - 分隔符统一成 `/`、去掉尾部 `/`；
//   - Docker Desktop 在 WSL 里给出的宿主路径（`/run/desktop/mnt/host/d/…` 与 `/mnt/d/…`）
//     折回 `d:/…` —— 于是同一条路径在两种视角下是同一个字符串；
//   - **Windows 路径整条小写**（Windows 上大小写不敏感）；POSIX 路径**保留大小写**
//     （Linux 上 `yudao` 与 `Yudao` 是两个目录，不许混）。
func middlewareNormPath(path string) string {
	text := strings.TrimSpace(path)
	if text == "" {
		return ""
	}
	text = strings.ReplaceAll(text, "\\", "/")
	for _, prefix := range []string{"/run/desktop/mnt/host/", "/mnt/"} {
		if strings.HasPrefix(text, prefix) {
			rest := text[len(prefix):]
			if len(rest) >= 2 && rest[1] == '/' && isASCIILetter(rest[0]) {
				text = rest[:1] + ":" + rest[1:]
			}
			break
		}
	}
	text = strings.TrimRight(text, "/")
	if len(text) >= 2 && text[1] == ':' && isASCIILetter(text[0]) {
		text = strings.ToLower(text)
	}
	return text
}

func isASCIILetter(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// ── 归属判据 ─────────────────────────────────────────────────────────────────

// MiddlewareNamePrefix 本部署容器的名字前缀（`yudao` → `yudao-`）。
//
// 现场那两条 `docker run` 就是照项目自带的 compose 文件里的 `container_name:` 起的
// （`D:\yudao\script\docker\docker-compose.yml` 写着 `container_name: yudao-mysql`）。
func MiddlewareNamePrefix(name string) string {
	text := slug(name)
	if text == "" {
		return ""
	}
	return text + "-"
}

// middlewareLooksInfra 名字或镜像像不像基础设施（`mysql`/`redis`/`postgres`…）。
//
// 与 `internal/intake` 那张表**同源**（`intake.IsInfraService`）—— 这一层不另抄一张表。
func middlewareLooksInfra(row MiddlewareContainer) bool {
	return intake.IsInfraService(row.Name) || intake.IsInfraService(row.Service) ||
		intake.IsInfraService(row.Image)
}

// middlewareNameIsInfraService 判断容器名"前缀后面的那一截"**正好是**一个基础设施服务名。
//
// 为什么不直接用 `intake.IsInfraService`（子串匹配）：真机上同时存在 `D:\yudao` 与
// `D:\yudao-test` 两个部署，后者的容器可能叫 `yudao-test-mysql` —— 子串判据会把它算成
// `yudao` 这个部署的中间件，于是**去停别人的容器**（真机上那两条正是 `yudao-mysql` /
// `yudao-redis`，截出来就是 `mysql` / `redis`）。这里是**相等**判据（容忍 `-1` / `_1` 这种
// 序号后缀），`test-mysql` 截出来是 `test-mysql` ⇒ 不等 ⇒ 不选。
func middlewareNameIsInfraService(name, prefix string) bool {
	lowered := strings.ToLower(strings.TrimSpace(name))
	if prefix == "" || !strings.HasPrefix(lowered, strings.ToLower(prefix)) {
		return false
	}
	suffix := strings.TrimPrefix(lowered, strings.ToLower(prefix))
	suffix = strings.TrimSuffix(suffix, "-")
	suffix = regexpNumberSuffix.ReplaceAllString(suffix, "")
	if suffix == "" {
		return false
	}
	for _, hint := range intake.InfraServiceHints() {
		if strings.EqualFold(hint, suffix) {
			return true
		}
	}
	return false
}

// regexpNumberSuffix 削掉容器名尾部的序号（`mysql-1` / `redis_1` → `mysql` / `redis`）。
var regexpNumberSuffix = regexp.MustCompile(`[-_][0-9]+$`)

// SelectMiddlewareContainers 从"这台机器上所有容器"里挑出**属于本部署**的那些。
//
// 判据见文件头；`project` 是本部署的 compose 项目名（空 = 还没有，只按目录/名字/挂载认）。
// `composeContainerNames` 是项目内 compose 文件声明的 `container_name:`（硬证据来源）。
func SelectMiddlewareContainers(rows []MiddlewareContainer, root, name, project string) []MiddlewareContainer {
	prefix := MiddlewareNamePrefix(name)
	declared := middlewareDeclaredContainerNames(root)
	out := []MiddlewareContainer{}
	for _, row := range rows {
		if row.Project != "" {
			// ① compose 归属：项目名对得上，或工作目录/compose 文件落在本部署根下。
			if (project != "" && row.Project == project) ||
				MiddlewarePathUnder(row.WorkingDir, root) || middlewareAnyUnder(row.ConfigFiles, root) {
				out = append(out, row)
			}
			continue
		}
		// ② 松散容器（`docker run` 起的，一个标签都没有）：**必须**像基础设施，
		//    再加下面任一条硬证据：
		//      a) 项目内某份 compose 文件把它声明成 `container_name:`
		//         （现场那份 `script/docker/docker-compose.yml` 就写着 yudao-mysql / yudao-redis）；
		//      b) 名字前缀后面那一截**正好**是个基础设施服务名（`yudao-mysql` → `mysql`）；
		//      c) 有 bind mount 的源路径落在本部署根目录下。
		if !middlewareLooksInfra(row) {
			continue
		}
		byDeclared := declared[strings.ToLower(row.Name)]
		byName := middlewareNameIsInfraService(row.Name, prefix)
		byMount := middlewareAnyUnder(row.Mounts, root)
		if byDeclared || byName || byMount {
			out = append(out, row)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// middlewareDeclaredContainerNames 项目内各 compose 文件声明的 `container_name:`（小写集合）。
func middlewareDeclaredContainerNames(root string) map[string]bool {
	out := map[string]bool{}
	for _, path := range middlewareComposeFiles(root) {
		header, ok := ReadComposeHeader(path)
		if !ok {
			continue
		}
		for _, name := range header.ContainerNames {
			out[strings.ToLower(strings.TrimSpace(name))] = true
		}
	}
	return out
}

func middlewareAnyUnder(paths []string, root string) bool {
	for _, path := range paths {
		if MiddlewarePathUnder(path, root) {
			return true
		}
	}
	return false
}

// ScanMiddlewareContainers 真的问 Docker：这台机器上有哪些容器、哪几个属于本部署。
//
// 两条命令：`docker ps -a`（全量，一次）+ `docker inspect`（只对"还没认出来的"那些，
// 拿卷与 bind 挂载）。`docker` 起不来 / 退出码非 0 ⇒ **返回 error**（调用方必须如实说，
// 不许当成"没有中间件"静默放过）。
func ScanMiddlewareContainers(run Runner, root, name, project string) ([]MiddlewareContainer, error) {
	if run == nil {
		return nil, nil
	}
	code, out := run([]string{"docker", "ps", "-a", "--format", middlewarePSFormat}, "",
		60*time.Second)
	if code != 0 {
		return nil, fmt.Errorf("`docker ps -a` 退出码 %d：%s", code, oneLine(out, 200))
	}
	rows := ParseMiddlewarePS(out)
	// 对**所有**没有 compose 项目的容器去 inspect：归属判据里"bind mount 源落在项目根下"
	// 那条要它（现场那条 mysql 挂的正是 `D:/yudao/sql/mysql/ruoyi-vue-pro.sql`），
	// 而 `docker ps --format` 会把 `.Mounts` **截断**（实测 `/run/desktop/m…`）。
	need := []string{}
	for _, row := range rows {
		if row.Project == "" {
			need = append(need, row.Name)
		}
	}
	if len(need) > 0 {
		argv := append([]string{"docker", "inspect", "-f", middlewareInspectFormat}, need...)
		if code, out := run(argv, "", 120*time.Second); code == 0 {
			found := ParseMiddlewareInspect(out)
			for index := range rows {
				if detail, ok := found[rows[index].Name]; ok {
					rows[index].Mounts = detail.Mounts
					rows[index].Volumes = detail.Volumes
				}
			}
		}
		// inspect 失败**不算整体失败**：名字前缀那条判据已经够了，少一条挂载判据只是
		// "可能少发现一个容器"，不该把已经认出来的那些一起丢掉。
	}
	return SelectMiddlewareContainers(rows, root, name, project), nil
}

// ── compose 项目名：显式、稳定、可复现 ───────────────────────────────────────

// middlewareProjectPrefix 兜底项目名的前缀（`deployfix-<登记名>`）。
//
// 为什么不用"项目目录名"（compose 的隐式口径）：那个值会随**当前目录**变，
// 用户挪一下目录、或我们从别处调 compose，容器就被拆到另一个组里
// —— 这正是"同一个项目的容器归不到一个组"的成因。显式带前缀还避开了
// 与用户自己的 compose 项目重名（真机上 `E:\Dify\dify-main\docker` 的项目名就叫 `docker`，
// 现场芋道的隐式名也会是 `docker`：两个不相干的项目挤在同一个组里，`compose stop` 会互伤）。
const middlewareProjectPrefix = "deployfix-"

// MiddlewareProjectName 取"这个部署的 compose 项目名"（**显式且稳定**，Stop/Start 用同一个）。
//
// 优先级（前一条能定就绝不用后一条）：
//
//	① **沿用既有分组**：本部署的容器上已经写着 `com.docker.compose.project` ⇒ 用它。
//	   （绝不静默另起一套：换了名字，Docker Desktop 里就多出一个组、旧组还在。）
//	② sidecar 里显式的 `-p` / `--project-name`。
//	③ sidecar 那条命令引用的 compose 文件里声明的 `name:`（现场就是 `yudao-system`）。
//	④ 项目根下那份 compose 文件声明的 `name:` —— 旧记录（没有 sidecar）靠它沿用历史组名。
//	   ⚠ 只有**唯一命中**才用：命中多个、或一个都没命中 ⇒ 走 ⑤（不猜）。
//	⑤ 兜底 `deployfix-<登记名>`（稳定、显式，与当前目录无关）。
func MiddlewareProjectName(name, root string, specs []middlewareDeps, found []MiddlewareContainer) string {
	for _, row := range found {
		if row.Project != "" {
			return row.Project
		}
	}
	for _, spec := range specs {
		if project := composeProjectOption(spec.argv); project != "" {
			return project
		}
	}
	for _, spec := range specs {
		if project := composeNameFromArgv(spec.argv, middlewareRunCwd(spec, root)); project != "" {
			return project
		}
	}
	if project := projectComposeName(root, middlewareWantedServices(specs, found), middlewareContainerNames(found)); project != "" {
		return project
	}
	// ⑤ 兜底 `deployfix-<项目目录名>`：**目录名来自登记行里的 `root`**（一个落盘事实），
	//    不是"进程的当前目录" —— 后者才是"换个地方调 compose 就换一个组"的成因。
	//    两侧（`internal/deployed` 的启停 与 `internal/web` 生成记录）都按 `root` 推，
	//    所以记录里写的名字与实际分组用的名字**一定一致**。
	stem := MiddlewareBaseName(root)
	if stem == "" {
		stem = strings.TrimSpace(name)
	}
	if stem == "" {
		// 两样都没有 ⇒ **不编一个名字出来**（空项目名 = 不加 `-p`，compose 走它自己的默认口径）。
		return ""
	}
	return middlewareProjectPrefix + slug(stem)
}

// MiddlewareBaseName 取路径的最后一段（`\` 与 `/` 都认 —— 判据机在 Linux 上也要算对
// Windows 路径的目录名）。
func MiddlewareBaseName(path string) string {
	text := middlewareNormPath(path)
	if text == "" {
		return ""
	}
	if index := strings.LastIndex(text, "/"); index >= 0 {
		return text[index+1:]
	}
	return text
}

// middlewareWantedServices 本部署的中间件**服务名**（sidecar 与容器标签两处的事实）。
func middlewareWantedServices(specs []middlewareDeps, found []MiddlewareContainer) []string {
	out := []string{}
	for _, spec := range specs {
		out = append(out, spec.services...)
	}
	for _, row := range found {
		if row.Service != "" {
			out = append(out, row.Service)
		}
	}
	return sortedUnique(out)
}

func middlewareContainerNames(found []MiddlewareContainer) []string {
	out := make([]string, 0, len(found))
	for _, row := range found {
		out = append(out, row.Name)
	}
	return out
}

// composeProjectOption 取一条 compose 命令里**显式**写的项目名（`-p X` / `--project-name X` /
// `--project-name=X`）；没有 ⇒ 空串。
func composeProjectOption(argv []string) string {
	options, ok := middlewareGlobalOptions(argv)
	if !ok {
		return ""
	}
	for index := 0; index < len(options); index++ {
		token := options[index]
		switch {
		case token == "-p" || token == "--project-name":
			if index+1 < len(options) {
				return options[index+1]
			}
		case strings.HasPrefix(token, "--project-name="):
			return strings.TrimPrefix(token, "--project-name=")
		case strings.HasPrefix(token, "-p="):
			return strings.TrimPrefix(token, "-p=")
		}
	}
	return ""
}

// WithComposeProject 把显式项目名插进一条 compose 命令（已经写了 ⇒ **一个字都不动**）。
//
// 插在命令本体正后面（`docker compose -p X -f a.yml up -d mysql`）：`-p` 是全局选项，
// 位置在子命令之前都合法，而放在最前面就与"这条 argv 里原有的 `-f` 顺序"无关了。
func WithComposeProject(argv []string, project string) []string {
	if strings.TrimSpace(project) == "" || len(argv) == 0 {
		return argv
	}
	if composeProjectOption(argv) != "" {
		return argv
	}
	head := 1
	if len(argv) >= 2 && strings.EqualFold(argv[1], "compose") {
		head = 2
	}
	out := make([]string, 0, len(argv)+2)
	out = append(out, argv[:head]...)
	out = append(out, "-p", project)
	out = append(out, argv[head:]...)
	return out
}

// composeFilesFromArgv 取一条 compose 命令里 `-f` / `--file` 点到的 compose 文件（原样，不解析）。
func composeFilesFromArgv(argv []string) []string {
	out := []string{}
	for index := 0; index < len(argv); index++ {
		token := argv[index]
		switch {
		case token == "-f" || token == "--file":
			if index+1 < len(argv) {
				out = append(out, argv[index+1])
				index++
			}
		case strings.HasPrefix(token, "--file="):
			out = append(out, strings.TrimPrefix(token, "--file="))
		}
	}
	return out
}

// composeNameFromArgv 读"这条命令引用的 compose 文件"里声明的 `name:`（读不到 ⇒ 空串）。
func composeNameFromArgv(argv []string, cwd string) string {
	for _, file := range composeFilesFromArgv(argv) {
		path := file
		if !filepath.IsAbs(path) && cwd != "" {
			path = filepath.Join(cwd, file)
		}
		if header, ok := ReadComposeHeader(path); ok && header.Name != "" {
			return header.Name
		}
	}
	return ""
}

// ComposeHeader 是一份 compose 文件里"我们关心的那几格"。
type ComposeHeader struct {
	// Name 顶层 `name:`（compose 项目名的**声明**来源）。
	Name string
	// Services 是 `services:` 下的一级键。
	Services []string
	// ContainerNames 是各服务声明的 `container_name:`（现场那两条 `docker run`
	// 就是照它起的名字 ⇒ 它是"这份 compose 文件就是这套容器的出处"的硬证据）。
	ContainerNames []string
}

// ReadComposeHeader 极简读取一份 compose 文件的 `name:` / 服务名 / `container_name:`。
//
// 为什么不上一个完整 YAML 解析器：这一层只需要三样**顶格或缩进一格**的东西，
// 而 compose 文件的写法极其规整（`name:` 顶格、服务名缩进两格、`container_name:` 缩进四格）。
// 读不出来 ⇒ `ok=false`，调用方走兜底 —— **一个提示来源读失败不该让整件事失败**。
func ReadComposeHeader(path string) (ComposeHeader, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ComposeHeader{}, false
	}
	header := ComposeHeader{}
	inServices := false
	section := "" // services 下每个服务的**上一级**名字（用于把 container_name 归位）
	for _, line := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
		trimmed := strings.TrimRight(line, " \t")
		if trimmed == "" || strings.HasPrefix(strings.TrimSpace(trimmed), "#") {
			continue
		}
		indent := len(trimmed) - len(strings.TrimLeft(trimmed, " "))
		body := strings.TrimSpace(trimmed)
		switch {
		case indent == 0:
			inServices = strings.HasPrefix(body, "services:")
			section = ""
			if name, ok := yamlScalar(body, "name"); ok {
				header.Name = name
			}
		case indent == 2 && inServices:
			if key, _, ok := yamlKeyValue(body); ok {
				header.Services = append(header.Services, key)
				section = key
			}
		case indent >= 4 && inServices && section != "":
			if name, ok := yamlScalar(body, "container_name"); ok {
				header.ContainerNames = append(header.ContainerNames, name)
			}
		}
	}
	if header.Name == "" && len(header.Services) == 0 && len(header.ContainerNames) == 0 {
		return ComposeHeader{}, false
	}
	return header, true
}

// yamlScalar 取 `key: value` 里的值（值必须是非空标量；`key:` 后面什么都没有 ⇒ 不算）。
func yamlScalar(body, key string) (string, bool) {
	got, value, ok := yamlKeyValue(body)
	if !ok || got != key {
		return "", false
	}
	value = strings.TrimSpace(value)
	value = strings.Trim(value, `"'`)
	if value == "" || strings.HasPrefix(value, "|") || strings.HasPrefix(value, ">") ||
		strings.HasPrefix(value, "[") || strings.HasPrefix(value, "{") {
		return "", false
	}
	return value, true
}

// yamlKeyValue 拆 `key: value`（不是键值行 ⇒ ok=false）。
func yamlKeyValue(body string) (string, string, bool) {
	index := strings.Index(body, ":")
	if index <= 0 {
		return "", "", false
	}
	key := strings.TrimSpace(body[:index])
	if key == "" || strings.ContainsAny(key, " \t") {
		return "", "", false
	}
	return key, body[index+1:], true
}

// projectComposeName 在项目根下找那份"就是本部署的 compose 文件"，返回它声明的 `name:`。
//
// 三种命中方式（从严到宽，**都要求唯一**）：
//
//	① `container_name:` 覆盖了本部署的容器名 —— 硬证据（现场那两条 `docker run`
//	   的名字直接来自 compose 文件）；
//	② `services:` 覆盖了本部署的中间件服务名；
//	③ 根下**只有一份**带 `name:` 的 compose 文件。
//
// 命中 0 个或多个 ⇒ 空串（**不猜**）：猜错项目名就等于"静默另起一套分组"。
func projectComposeName(root string, wantedServices, wantedContainers []string) string {
	if strings.TrimSpace(root) == "" {
		return ""
	}
	candidates := []composeCandidate{}
	for _, path := range middlewareComposeFiles(root) {
		if header, ok := ReadComposeHeader(path); ok && header.Name != "" {
			candidates = append(candidates, composeCandidate{path: path, header: header})
		}
	}
	if len(candidates) == 0 {
		return ""
	}
	// ① container_name 覆盖（硬证据）
	if name := pickUniqueName(candidates, wantedContainers, func(c composeCandidate) []string {
		return c.header.ContainerNames
	}); name != "" {
		return name
	}
	// ② services 覆盖
	if name := pickUniqueName(candidates, wantedServices, func(c composeCandidate) []string {
		return c.header.Services
	}); name != "" {
		return name
	}
	// ③ 根下只有一份带 name: 的 compose 文件
	if len(candidates) == 1 {
		return candidates[0].header.Name
	}
	return ""
}

// pickUniqueName 在候选里挑"声明集合覆盖 wanted"的那**唯一**一个项目名。
//
// 0 个命中 / 命中多个**不同**的名字 ⇒ 空串（不猜）。命中多个但名字相同 ⇒ 就是它
// （同一份 compose 文件被 `-f` 点两次这种情形不该判成歧义）。
func pickUniqueName(candidates []composeCandidate, wanted []string,
	declared func(composeCandidate) []string) string {
	if len(wanted) == 0 {
		return ""
	}
	hit := ""
	for _, candidate := range candidates {
		have := map[string]bool{}
		for _, item := range declared(candidate) {
			have[strings.ToLower(item)] = true
		}
		covered := true
		for _, item := range wanted {
			if !have[strings.ToLower(item)] {
				covered = false
				break
			}
		}
		if !covered {
			continue
		}
		if hit != "" && hit != candidate.header.Name {
			return ""
		}
		hit = candidate.header.Name
	}
	return hit
}

// composeCandidate 是"根下的一份 compose 文件 + 它声明的几格"。
type composeCandidate struct {
	path   string
	header ComposeHeader
}

// middlewareComposeFiles 项目根下（深度 ≤ 3）看起来像 compose 文件的那些路径。
//
// 跳过重目录（`node_modules` / `.git` / `target` / `dist` / `build`）—— 根下扫一遍是为了
// "沿用历史组名"，不该为此遍历整个 `node_modules`。
func middlewareComposeFiles(root string) []string {
	skip := map[string]bool{"node_modules": true, ".git": true, "target": true, "dist": true,
		"build": true, ".venv": true, "venv": true, "__pycache__": true}
	out := []string{}
	base := filepath.Clean(root)
	_ = filepath.WalkDir(base, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if entry.IsDir() {
			if path == base {
				return nil
			}
			if skip[entry.Name()] || strings.HasPrefix(entry.Name(), ".") {
				return fs.SkipDir
			}
			if middlewarePathDepth(base, path) >= 3 {
				return fs.SkipDir
			}
			return nil
		}
		switch strings.ToLower(entry.Name()) {
		case "docker-compose.yml", "docker-compose.yaml", "compose.yml", "compose.yaml":
			out = append(out, path)
		}
		return nil
	})
	sort.Strings(out)
	return out
}

// middlewarePathDepth `path` 比 `base` 深几层。
func middlewarePathDepth(base, path string) int {
	relative, err := filepath.Rel(base, path)
	if err != nil || relative == "." {
		return 0
	}
	return len(strings.Split(filepath.ToSlash(relative), "/"))
}

func sortedUnique(items []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, item := range items {
		text := strings.TrimSpace(item)
		if text == "" || seen[text] {
			continue
		}
		seen[text] = true
		out = append(out, text)
	}
	sort.Strings(out)
	return out
}

func oneLine(text string, limit int) string {
	flat := strings.Join(strings.Fields(text), " ")
	return headChars(flat, limit)
}

// ── 会话命令的 cwd（B 的第二半：重放不能跑在错的目录里）──────────────────────

// CommandCwdKey 是一条 argv 在 cwd 表里的键（用 `\x00` 拼，避免空格歧义）。
func CommandCwdKey(argv []string) string {
	return strings.Join(argv, "\x00")
}

// ReadSessionCommandCwds 从会话记录里读"每条命令真跑过的 cwd"（`{argv键: cwd}`）。
//
// # 为什么事实来源是它
//
// 现场的失败原文（`~/.deployfix/deploy-logs/yudao-1790947725-1aaa4b.log`）：
//
//	[ERR_PNPM_NO_IMPORTER_MANIFEST_FOUND] No package.json (or package.yaml, or package.json5)
//	was found in "D:\yudao".
//
// 而那条命令真跑过的目录是 `D:\yudao\yudao-ui\yudao-ui-admin-vue3`
// （`sessions/s01f46761e7/transcript.jsonl` 里 `"cwd": "D:\\yudao\\yudao-ui\\yudao-ui-admin-vue3"` 出现 10 次）。
// `sessions.db` 的 `commands` 表**没有 cwd 列**（schema 实测：`id, session_id, argv, tier,
// approval, exit_code, ts`）⇒ 会话记录是唯一能拿到这件事的地方。
//
// ⚠ 只收"**同一个 argv 从来没跑过第二个目录**"的那些：同一个 argv 出现在两个目录里时
// 谁是重放要用的那个**没有答案**，宁可不猜（调用方于是保持 `start_cwd` 原样）。
func ReadSessionCommandCwds(home, sessionID string) map[string]string {
	id := strings.TrimSpace(sessionID)
	if id == "" || strings.TrimSpace(home) == "" {
		return nil
	}
	path := filepath.Join(home, "sessions", id, "transcript.jsonl")
	handle, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer func() { _ = handle.Close() }()
	seen := map[string]string{}
	conflict := map[string]bool{}
	scanner := bufio.NewScanner(handle)
	scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		parsed, err := pyjson.Decode([]byte(line))
		if err != nil {
			continue
		}
		collectCommandCwds(parsed, seen, conflict)
	}
	for key := range conflict {
		delete(seen, key)
	}
	if len(seen) == 0 {
		return nil
	}
	return seen
}

// collectCommandCwds 在一条会话记录里找 `{argv: [...], cwd: "…"}` 这种形状（两种都认）。
func collectCommandCwds(node any, seen map[string]string, conflict map[string]bool) {
	switch value := node.(type) {
	case []any:
		for _, item := range value {
			collectCommandCwds(item, seen, conflict)
		}
	case *pyjson.Object:
		argv := objectArgv(value)
		cwd := objectStringField(value, "cwd")
		if len(argv) > 0 && cwd != "" {
			key := CommandCwdKey(argv)
			if previous, ok := seen[key]; ok && previous != cwd {
				// 同一个命令跑过两个目录 —— 谁是启动面的那个没有答案，整条丢掉。
				conflict[key] = true
			} else {
				seen[key] = cwd
			}
		}
		for _, field := range value.Fields() {
			collectCommandCwds(field.Value, seen, conflict)
		}
	}
}

// objectArgv 取记录里那条命令的 argv（`argv` 优先；`command` 是命令串形态 ⇒ 不收）。
func objectArgv(object *pyjson.Object) []string {
	raw, _ := object.Get("argv")
	items, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		text, isText := item.(string)
		if !isText {
			return nil
		}
		out = append(out, text)
	}
	return out
}

func objectStringField(object *pyjson.Object, key string) string {
	if raw, ok := object.Get(key); ok {
		if text, isText := raw.(string); isText {
			return text
		}
	}
	return ""
}

// CommandCwdFor 取"这条启动命令该在哪个目录下跑"。
//
// 规则（保守）：会话记录里有这条 argv 的 cwd、且那个目录**真的在**、且它与 `fallback`
// 不同 ⇒ 用它；否则原样返回 `fallback`（老行为）。
func CommandCwdFor(argv []string, fallback string, cwds map[string]string) string {
	if len(argv) == 0 || len(cwds) == 0 {
		return fallback
	}
	cwd, ok := cwds[CommandCwdKey(argv)]
	if !ok {
		return fallback
	}
	cwd = strings.TrimSpace(cwd)
	if cwd == "" || cwd == fallback {
		return fallback
	}
	if !isDir(cwd) {
		return fallback
	}
	return cwd
}
