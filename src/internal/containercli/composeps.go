package containercli

// ComposePs 是「查 compose 服务状态」这一句话的**结论**（纯函数产物，不执行）。
//
// 为什么不是简单返回 []string：nerdctl 那一档**查不了** docker 的模板口径 ——
// 调用方必须拿到「降级了」这个事实与一句人话，才能如实告诉用户，而不是把
// `nerdctl ps -a` 的表格文本当成 `{{.Service}} {{.Status}}` 去解析出假结论。
type ComposePs struct {
	// Argv 是完整 argv（已含 compose 命令前缀；降级时是容器 CLI 的 ps -a）。
	Argv []string
	// Format 是 --format 的模板（**降级时为空**：这条查询没有模板可给）。
	Format string
	// Degraded 为真 = 该后端不支持这条模板查询，Argv 已换成降级写法。
	Degraded bool
	// Note 是一句**给调用方带给用户**的说明（未降级为空串）。
	Note string
}

// ComposePsFormat 决定「怎么查 compose 服务状态」（默认模板 DefaultComposePsFormat）。
//
// base 是 compose 命令前缀（ResolveCompose 的结论，通常还带 -f <文件>）；
// 为空时回落 Backend.ComposeArgv / compose.DefaultCompose，调用方不必自己兜。
//
// 后端 = docker / podman ⇒ <base> ps --format <模板>（与改造前的字面量逐字节相同）。
// 后端 = nerdctl ⇒ **降级成 nerdctl ps -a** + 一句说明（卡里点名的那条坑：
// docker compose ps 的 --format 字段 / 模板 nerdctl 不支持）。
func (b Backend) ComposePsFormat(base []string) ComposePs {
	return b.ComposePsFormatOf(base, DefaultComposePsFormat)
}

// ComposePsFormatOf 同 ComposePsFormat，但模板由调用方给（verify 用
// {{.Service}} {{.Status}}，deployed 用 {{.Service}} {{.State}} —— 同一句话的两种模板）。
func (b Backend) ComposePsFormatOf(base []string, format string) ComposePs {
	if b.CLI() == Nerdctl {
		return ComposePs{
			Argv:     []string{Nerdctl, "ps", "-a"},
			Degraded: true,
			Note: "nerdctl 的 compose ps 不支持 --format 模板（本层要的「" + format +
				"」它不认），已降级为 nerdctl ps -a：输出是表格文本、没有逐服务状态列 —— " +
				"调用方必须按 STATUS 列自行判定，并把这次降级如实说明，不许当成「查过了、状态正常」。",
		}
	}
	command := append([]string{}, base...)
	if len(command) == 0 {
		command = b.composeArgv()
	}
	command = append(command, "ps", "--format", format)
	return ComposePs{Argv: command, Format: format}
}
