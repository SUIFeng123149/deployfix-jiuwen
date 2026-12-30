package cli

import (
	"deployfix/src/internal/checker"
)

// ── `up` 的收尾体检（v0.56.158，`CURRENT.md` 下一轮候选 ②「部署后守望」A 档）──
//
// 守望这件事**不做常驻守护进程**：采集、面板、告警通道、重启策略与退避、多目标、
// 历史留存加起来就是一个运维平台（Prometheus + Grafana + uptime-kuma + systemd
// `Restart=` + docker restart policy 的并集），而且和本产品的定位相左 —— 我们卖的是
// 「一次部署的托底」，不是 7×24 的看护。这一档只做一件小事：
//
//	部署真的跑完之后，把「这份项目该通什么」写成清单（`deployfix-check.yml`），
//	再当场按清单验一遍，并告诉用户以后随时能自己再验。
//
// 清单的生成与执行**不在这里重写**：`checker.RunCommand` 就是 `deployfix check` 那条路
// （`--init` 写清单 / 不带参数跑只读探针），文案也由那一层拼好，本层只负责转印 ——
// 同一件事只写一遍（D34）；两处各写一份文案必然分叉。
//
// 判据口径（与 D15 / D78 / D93 同一条纪律）：
//
//   - 会话本身没成功（退出码非 0）⇒ 根本不进来。「部署失败」轮不到体检去补话。
//   - 清单没写成 / 体检没跑起来 ⇒ 打印「⚠ 没能…」，**不改退出码**。查不动不是查过了，
//     但也拿不到「不通过」的正面证据 —— 灰不是红。
//   - 体检跑了且不通过 ⇒ 退出码改成 `ExitBusiness`。`up` 的承诺是「成功部署并运行」，
//     服务刚起来就死了还回 0，等于把「没验过」说成「验过了」。
//
// postDeployCheck 在部署会话成功之后留一份体检清单并当场跑一次，返回**这条命令该用的**
// 退出码：体检不通过 ⇒ `ExitBusiness`，其余情况一律 `ExitOK`（调用方已经成功过了）。
// `userPort` 是 `up --port` 给的那个端口（0 = 没给）。它只对 `--init` 那一趟有意义：
// 项目自己推不出端口时（纯静态站 / 端口写在启动脚本之外的服务），清单里就只剩
// 「无自动探针」占位，于是紧接着的那一趟 check 必然判失败 —— 服务其实好好的。
// 这与确定性档 `directexec.System` 里那一处是**同一个理由**（缺陷 1，2026-12-18）。
func postDeployCheck(deps Deps, root string, userPort int) int {
	if deps.CheckRun == nil {
		return ExitOK
	}

	// 标题**延迟**打印：一句要说的话都没有时，不要凭空多一段「收尾体检」（假件与只计数
	// 的验收集就是这种情况 —— 那时多打印一行，等于让它们看见一件没发生的事）。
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
		// 不再追加自己的判断：不通过的原因上面每一行都已经说了（哪个探针、期望什么、
		// 实际看到什么）。重拼一遍就是第二份文案。
		return ExitBusiness
	}
	say("以后随时自查：deployfix check " + root)
	return ExitOK
}
