package tools

import (
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/toolchain"
)

// EnvPlan 只读环境规划。
func EnvPlan(deps Deps, args *pyjson.Object, ctx *ToolContext) ToolResult {
	method := liveDeployMethod(ctx)
	env := ctx.Env
	lines := []string{
		"部署方式: " + method,
		"docker: " + orNotInstalled(env.DockerVersion),
		"compose: " + orNotInstalled(env.ComposeVersion),
		"kubectl: " + orNotInstalled(env.KubectlVersion),
		"helm: " + orNotInstalled(env.HelmVersion),
	}
	if env.DiskFreeGB != nil {
		lines = append(lines, "磁盘可用: "+pyjson.FormatFloat(*env.DiskFreeGB)+" GB | 内存可用: "+
			orDash(env.FreeMemMB)+" MB | 环境: "+
			orElse(env.EnvKind, "bare"))
		freeMem := 0
		if env.FreeMemMB != nil {
			freeMem = *env.FreeMemMB
		}
		diskFree := 0.0
		if env.DiskFreeGB != nil {
			diskFree = *env.DiskFreeGB
		}
		if (method == "k8s" || method == "helm") && (freeMem < 2048 || diskFree < 5) {
			lines = append(lines, "⚠ 资源紧张（内存/磁盘）：kind 集群与 k8s 依赖栈可能失败，"+
				"请先释放资源再部署")
		}
	}
	// 运行时与工具链缺口（按 local 子类精确到项目需要的工具，而不是全表）
	for _, rt := range []string{"java", "node", "python", "go"} {
		if !runtimePresent(env.Runtimes, rt) {
			lines = append(lines, "运行时 "+rt+": 未安装（环境对齐缺口，请先安装）")
		}
	}
	execPaths := env.RuntimeExec
	for _, pair := range [][2]string{{"node", "node"}, {"python", "python"}} {
		path := runtimeExecValue(execPaths, pair[0])
		if path == "" || !(strings.HasSuffix(path, ".exe") || strings.Contains(path, "/mnt/")) {
			continue
		}
		if pair[0] == "node" {
			lines = append(lines, "node: Windows 版（经 WSL interop）——npm 脚本由 cmd.exe 执行，"+
				"Linux 风格脚本（rm/&&）会失败；服务项目优先源码直跑"+
				"（node --experimental-strip-types <入口>），build 非必需则跳过")
		} else {
			lines = append(lines, pair[1]+": Windows 版（经 WSL interop）——"+
				"Python 工具链语义以 Windows 为准")
		}
	}
	localHint := ctx.Project.LocalHint
	if method == "local" && localHint != "" {
		if need, known := toolchain.NeedMap[localHint]; known {
			projectRoot := ctx.Project.Root
			for _, tool := range need.Tools {
				plan, err := deps.ResolveTool(tool, &projectRoot, ctx.Config)
				if err != nil {
					return ToolResult{OK: false, Output: "环境规划失败：" + err.Error()}
				}
				if plan == nil {
					if !toolPresent(env.Tools, tool) {
						lines = append(lines, "工具链 "+tool+": 未安装（"+localHint+" 项目需要）")
					}
					continue
				}
				lines = append(lines, "工具链 "+plan.Title+": "+plan.Label()+" — "+plan.Detail)
				for _, note := range plan.Notes {
					lines = append(lines, "  - "+note)
				}
				if plan.Kind == "install" {
					lines = append(lines, "  → 部署前自检会自动安装（或手动：deployfix tools install "+
						plan.Key+"）")
				} else if plan.Kind == "container" {
					lines = append(lines, "  → 部署前自检会写 shim，`mvn` 将自动走容器构建"+
						"（挂载项目目录）")
				}
			}
		}
	}
	environ := map[string]string{}
	if deps.Env != nil {
		environ = deps.Env()
	}
	proxy := orElse(environ["http_proxy"], environ["https_proxy"])
	if proxy != "" {
		lines = append(lines, "shell 代理: "+proxy+"（Agent 执行命令已自动注入 no_proxy=localhost；"+
			"若手动 curl 本机服务请加 --noproxy '*'，或先确认代理已启动）")
	}
	inUse := map[int]bool{}
	for _, port := range env.PortsInUse {
		inUse[port] = true
	}
	conflicts := []int{}
	seenConflict := map[int]bool{}
	for _, target := range ctx.Project.HealthTargets {
		if target.Port == nil || *target.Port == 0 {
			continue
		}
		if inUse[*target.Port] && !seenConflict[*target.Port] {
			seenConflict[*target.Port] = true
			conflicts = append(conflicts, *target.Port)
		}
	}
	sortInts(conflicts)
	if len(conflicts) > 0 {
		lines = append(lines, "⚠ 端口占用冲突: "+pyListRepr(conflicts)+
			"（可能为上次部署残留或其他服务）——启动前请换端口或清理"+
			"（Windows 侧: tasklist|findstr node → taskkill；Linux 侧: fuser -k <port>/tcp）")
	}
	if liveLine := liveConflictLine(deps, ctx, inUse); liveLine != "" {
		lines = append(lines, liveLine)
	}
	if method == "k8s" || method == "helm" {
		plan, err := deps.ClusterPlan(ctx.Config)
		if err != nil {
			return ToolResult{OK: false, Output: "集群规划未执行：" + err.Error()}
		}
		lines = append(lines, "kind: "+orElse(plan.Kind, "未安装")+"（版本 "+
			orElse(plan.KindVersion, "—")+"）")
		lines = append(lines, "已有集群: "+orElse(strings.Join(plan.Clusters, ", "), "无"))
		lines = append(lines, "节点镜像: "+plan.NodeImage)
		lines = append(lines, "镜像加速（kind 集群创建时自动注入 registry mirror）: "+
			strings.Join(plan.Mirrors, ", "))
		if len(plan.Commands) > 0 {
			lines = append(lines, "建议命令序列（先提交计划批准，再用 exec_command 逐步执行）:")
			for _, command := range plan.Commands {
				lines = append(lines, "- "+command)
			}
		} else {
			lines = append(lines, "工具链齐全且有集群（建议先 kubectl cluster-info 自检连通性）"+
				"：直接 apply → wait_service_ready → verify_probe。")
		}
	} else if method == "unknown" {
		lines = append(lines, "⚠ 未识别部署方式：请检查项目是否含 compose/Dockerfile/脚本/构建标记，"+
			"或改用 diagnose 先行诊断")
	} else {
		lines = append(lines, "当前形态无需集群原语：构建 → 启动 → wait_service_ready → verify_probe。")
	}
	return ToolResult{OK: true, Output: strings.Join(lines, "\n")}
}

func liveConflictLine(deps Deps, ctx *ToolContext, snapshotInUse map[int]bool) string {
	if ctx == nil || deps.Verify == nil {
		return ""
	}
	live := []int{}
	for _, port := range targetPorts(ctx) {
		if snapshotInUse[port] {
			continue
		}
		ok, err := deps.Verify.PortOpen(port)
		if err != nil {
			return "端口实时预检未执行：" + err.Error()
		}
		if ok {
			live = append(live, port)
		}
	}
	if len(live) == 0 {
		return ""
	}
	sortInts(live)
	return "⚠ 端口现在被占用（实时探测）: " + pyListRepr(live) +
		"——接入时未被占用，是本次会话期间才起的（上次部署残留？先用 ps/netstat 看清是谁再处理）"
}

func pyStrPtr(value *string) string {
	if value == nil {
		return "None"
	}
	return *value
}

func orNotInstalled(value *string) string {
	if value == nil || *value == "" {
		return "未安装"
	}
	return *value
}

func orDash(value *int) string {
	if value == nil || *value == 0 {
		return "—"
	}
	return strconv.Itoa(*value)
}

func runtimePresent(table map[string]*string, key string) bool {
	if table == nil {
		return false
	}
	value, present := table[key]
	return present && value != nil && *value != ""
}

func toolPresent(table map[string]*string, key string) bool {
	return runtimePresent(table, key)
}

func runtimeExecValue(table map[string]string, key string) string {
	if table == nil {
		return ""
	}
	return table[key]
}

func pyListRepr(items []int) string {
	parts := make([]string, 0, len(items))
	for _, item := range items {
		parts = append(parts, strconv.Itoa(item))
	}
	return "[" + strings.Join(parts, ", ") + "]"
}
