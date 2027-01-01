package cli

import (
	"deployfix/src/internal/checker"
)

func postDeployCheck(deps Deps, root string, userPort int) int {
	if deps.CheckRun == nil {
		return ExitOK
	}

	said := false
	say := func(text string) {
		if !said {
			writeConsole(deps, "\n收尾体检（部署完按清单再验一遍）：\n")
			said = true
		}
		writeConsole(deps, text+"\n")
	}

	init, err := deps.CheckRun(checker.CommandOptions{Location: root, Init: true, Port: userPort})
	if err != nil {
		say("⚠ 没能留下体检清单：" + err.Error())
		say("（部署跑完了，只是这次没留下可复用的自查清单 —— 要补可以手动跑 deployfix check " + root + " --init）")
		return ExitOK
	}
	for _, message := range init.Messages {
		say(message)
	}

	result, err := deps.CheckRun(checker.CommandOptions{Location: root})
	if err != nil {
		say("⚠ 收尾体检没跑起来：" + err.Error())
		say("（部署动作已经完成，但这次没能自己验一遍 —— 可以稍后手动跑 deployfix check " + root + "）")
		return ExitOK
	}
	for _, message := range result.Messages {
		say(message)
	}
	if result.ExitCode != ExitOK {
		return ExitBusiness
	}
	say("以后随时自查：deployfix check " + root)
	return ExitOK
}
