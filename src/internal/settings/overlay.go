package settings

import (
	"strconv"
	"strings"
)

// Go 侧 overlay（**参考实现没有、只在 Go 这一侧新增的设置项**）。
//
// # 为什么要有这一层（而不是改 `catalog.json`）
//
// `internal/settings/catalog.json` 是 `testdata/golden/settings/regen.py` **从参考实现
// （Python 侧 `src/deployfix/settings.py`）导出**的，它的 sha256 冻在
// `testdata/golden/settings/expected.json` 的 `constants.catalog_sha256` 里；而 `src/**`
// 按 `handoff/DECISIONS.md` **D52** 一个字节都不许动 ⇒ **那份 JSON 里加不进 Go 侧的新项**。
//
// 于是新增项放在这里（**代码里**，不碰被冻结的数据文件），由 `loadCatalog()` 追加到目录尾部：
//
//	Go 的目录 = 参考实现的目录 + `goExtras()`
//
// 三处**必须同步**的账（少一处就会"设置页有、CLI 没有"这种分叉）：
//
//	① 金标：`settings` 与 `http` 两个域各登记一条允许差异（`allowed_differences.json`，
//	   逐条写理由）—— 判据是"**剥离 Go-only 组之后**仍逐字节对平"，不是整条跳过；
//	② CLI：`deployfix config list` 会多一个组（`cli` 域的 `config_list` 用例本来就在
//	   `cliNotYet` 桶里，`maxDifferentLines` 相应放大并写明理由）；
//	③ 文档：`docs/dev/go-architecture.md` 的 §13.54 与 `docs/dev/roadmap.md` 的 v0.56.66 行。
//
// # 现在有哪几项
//
//	`client.close_action`（v0.56.65 的第 3 条：关窗是收进托盘还是彻底退出）—— 见下。
//	`history.detail_days`（v0.56.184 用户第 3 条：会话结束后**完整对话**还留多久才变成
//	「摘要 + 回放」的压缩状态）—— 见下。

// extraGroups 是 Go-only 的组（顺序 = 出现在设置页/`config list` 末尾的顺序）。
//
// ⚠ 默认值写在 `Item.goDefault` 上：它**不进** `config.DEFAULTS`（那会改
// `DefaultConfigTOML` 的字节、打红 `config` 金标），而是"读不到用户配置时"由本层顶上去
// （见 `itemPayload`）。用户真改过之后，`user` 表里就有这一格了（来源显示为"已改"）。
func extraGroups() []Group {
	return []Group{historyGroup(), {
		Key:   "client",
		Title: "客户端窗口",
		Hint:  "关窗怎么处理",
		Items: []Item{{
			Path: "client.close_action",
			// v0.56.191（去 AI 味）：标签里原来带一整句括号解释（「（最小化到托盘 / 彻底退出）」），
			// 而下面那行 hint 与两个选项本来就把这两档说清了。
			Label: "关窗时",
			Kind:  "choice",
			// v0.56.191（去 AI 味）：原来这段 100 余字，把托盘菜单里有哪几项、关停序列的四个
			// 步骤都念了一遍 —— 那些在托盘菜单和关窗动画里都看得见。
			Hint:     "tray 收进托盘、引擎继续跑｜exit 走完关停序列再退出",
			Scope:    "engine",
			Choices:  []string{"tray", "exit"},
			groupKey: "client",
			// 与 `internal/clientshell.NormalizeCloseAction` 的默认值**同一个词**：
			// 这里只负责"界面上显示什么"，真正的裁决在关窗那一刻（那边会现场重读配置）。
			goDefault: "tray",
		}},
	}, jiuwenGroup()}
}

// overlayScopes 是 Go-only 组用到的**生效范围文案**。
//
// 为什么不直接写进 `catalog.Scopes`：`catalog.json` 是冻结数据（见上），scopes 也在它的 sha256 里。
// 取值与 catalog 里那两个（`session` / `engine`）同一套词，只是这里多并列一格。
// v0.56.191（去 AI 味）：这一句原来是「会话结束后按这个周期变成压缩回放（立即对已结束的会话
// 生效）」—— 前半句与本项的 hint 说的是同一件事（同屏两行灰字），压成"什么时候生效"。
var overlayScopes = map[string]string{
	"history": "到期变压缩回放，立即生效",
	"restart": "保存后重启妙手生效",
}

// HistoryScope 是「历史会话详情保留期」这一格的生效范围词（`Item.Scope`）。
const HistoryScope = "history"

// HistoryDetailDaysPath 是「完整对话保留多少天」的设置路径（界面 / `config set` / 引擎读它）。
const HistoryDetailDaysPath = "history.detail_days"

// DefaultHistoryDetailDays 是没配置过时的默认值（**7 天** —— 用户 2026-12-05 拍板）。
//
// 语义（`HistoryDetailDaysFor` 兑现同一句话）：会话**结束**（终态）之后 `detail_days` 天之内，
// 打开它仍然是完整对话；超过就只给「摘要 + ▶ 回放轨迹」的压缩状态。
const DefaultHistoryDetailDays = 7

// historyGroup 是「历史会话」那一组（v0.56.184，用户第 3 条）。
//
// 用户原话：「会话不要完成后马上变成那种回放状态，设置一个可供自行选择的周期比如说3天，7天之类的
// 再变为那种压缩后的回放状态」。
//
// 为什么是 `choice` 而不是任意整数：这是**用户拍板的周期**（3 / 7 / 14 / 30 天），选项式
// 比让人手填一个数字更快，也挡住"填 0 天"这类把功能关掉的写法。
func historyGroup() Group {
	return Group{
		Key:   "history",
		Title: "历史会话",
		Hint:  "完整对话留多久",
		Items: []Item{{
			Path:  HistoryDetailDaysPath,
			Label: "完整对话保留期",
			Kind:  "choice",
			// v0.56.191（去 AI 味）：原来的说明 80 余字、还带两处 markdown 星号（拼进 innerHTML
			// 会原样显示星号），而且与下面的生效范围那句说的是同一件事。压成一句：过期之后剩下
			// 什么，用户点开一个旧会话就看见了；"什么时候生效"交给生效范围那一行说。
			Hint:      "3 天最省地方，30 天留得最久",
			Scope:     HistoryScope,
			Choices:   []string{"3", "7", "14", "30"},
			groupKey:  "history",
			goDefault: "7",
		}},
	}
}

// DetailDaysFor 读「完整对话保留期」的当前值（`history.detail_days`），没配置过回默认值。
//
// 与设置目录**同一个默认值**（`historyGroup().Items[0].goDefault`）—— 这里直接读目录，
// 不另抄一份数字：抄一份就迟早漂。
func DetailDaysFor(config map[string]any) int {
	if section, ok := config["history"].(map[string]any); ok {
		if value, found := section["detail_days"]; found {
			if days, err := strconv.Atoi(strings.TrimSpace(pyStr(value))); err == nil && days > 0 {
				return days
			}
		}
	}
	return DefaultHistoryDetailDays
}

// GoOnlyGroupKeys 回 Go-only 组的 key（**金标测试用它把这几组剥离后再逐字节比对**；
// 文档与真机探针也用它点名"哪些是 Go 侧多出来的"）。
//
// 为什么导出一个函数而不是一个常量表：只有一处真值（`extraGroups()`），
// 免得"清单"与"实现"两边各写一份、日后漂移。
func GoOnlyGroupKeys() []string {
	groups := extraGroups()
	out := make([]string, 0, len(groups))
	for _, group := range groups {
		out = append(out, group.Key)
	}
	return out
}

// IsGoOnlyGroup 判断一个组 key 是不是 Go-only（测试剥离用；大小写敏感，key 是我们自己定的）。
func IsGoOnlyGroup(key string) bool {
	for _, candidate := range GoOnlyGroupKeys() {
		if candidate == key {
			return true
		}
	}
	return false
}

// JiuwenScope 是 openJiuwen 运行时配置的生效范围词。
const JiuwenScope = "restart"

// jiuwenGroup 是 openJiuwen 的沙箱与记忆配置。
//
// 这些值由 Go 桥在每次启动 Python 子进程时读取，并映射为上游使用的
// DEPLOYFIX_JIUWEN_* 环境变量。保存后提示重启，是为了让界面状态、
// 正在运行的桥接进程和新启动的工作流使用同一份运行时快照。
func jiuwenGroup() Group {
	return Group{
		Key:   "jiuwen",
		Title: "openJiuwen",
		Hint:  "沙箱执行与长期记忆；服务本身需要单独部署",
		Items: []Item{
			{
				Path: "jiuwen.sandbox.enabled", Label: "启用沙箱执行",
				Kind: "bool", Hint: "启用后，二级及以上的命令可下沉到沙箱服务执行",
				Scope: JiuwenScope, groupKey: "jiuwen", goDefault: true,
			},
			{
				Path: "jiuwen.sandbox.base_url", Label: "沙箱服务地址",
				Kind: "str", Hint: "AIO 默认地址为 http://127.0.0.1:8080",
				Scope: JiuwenScope, groupKey: "jiuwen", goDefault: "http://127.0.0.1:8080",
			},
			{
				Path: "jiuwen.sandbox.type", Label: "沙箱类型",
				Kind: "choice", Hint: "需与已部署的沙箱服务类型一致",
				Scope: JiuwenScope, Choices: []string{"aio", "jiuwenbox", "yuanrong"},
				groupKey: "jiuwen", goDefault: "aio",
			},
			{
				Path: "jiuwen.sandbox.timeout_s", Label: "沙箱命令超时（秒）",
				Kind: "int", Hint: "", Scope: JiuwenScope,
				Minimum: floatPtr(10), Maximum: floatPtr(3600),
				groupKey: "jiuwen", goDefault: 60,
			},
			{
				Path: "jiuwen.memory.enabled", Label: "启用长期记忆",
				Kind: "bool", Hint: "无可用 embedding 服务时，自动保留本地 SQLite 降级",
				Scope: JiuwenScope, groupKey: "jiuwen", goDefault: true,
			},
			{
				Path: "jiuwen.memory.embed_base", Label: "Embedding 服务地址",
				Kind: "str", Hint: "填写完整端点，例如 https://api.example.com/v1/embeddings",
				Scope: JiuwenScope, groupKey: "jiuwen", goDefault: "",
			},
			{
				Path: "jiuwen.memory.embed_model", Label: "Embedding 模型",
				Kind: "str", Hint: "例如 text-embedding-3-small 或 mistral-embed",
				Scope: JiuwenScope, groupKey: "jiuwen", goDefault: "",
			},
			{
				Path: "jiuwen.memory.embed_api_key", Label: "Embedding API Key",
				Kind: "secret", Hint: "留空时沿用主模型的 API Key",
				Scope: JiuwenScope, groupKey: "jiuwen", goDefault: "",
			},
			{
				Path: "jiuwen.memory.recall_timeout_s", Label: "记忆召回超时（秒）",
				Kind: "float", Hint: "超时后降级到本地记忆，不阻塞诊断",
				Scope: JiuwenScope, Minimum: floatPtr(0.1), Maximum: floatPtr(30),
				groupKey: "jiuwen", goDefault: 1.5,
			},
		},
	}
}

func floatPtr(value float64) *float64 { return &value }
