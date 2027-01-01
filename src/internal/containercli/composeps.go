package containercli

type ComposePs struct {
	// Argv 是完整 argv（已含 compose 命令前缀；降级时是容器 CLI 的 ps -a）。
	Argv   []string
	Format string
	// Degraded 为真 = 该后端不支持这条模板查询，Argv 已换成降级写法。
	Degraded bool
	Note     string
}

func (b Backend) ComposePsFormat(base []string) ComposePs {
	return b.ComposePsFormatOf(base, DefaultComposePsFormat)
}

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
