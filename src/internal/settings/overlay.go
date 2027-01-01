package settings

import (
	"strconv"
	"strings"
)

func extraGroups() []Group {
	return []Group{historyGroup(), {
		Key:   "client",
		Title: "客户端窗口",
		Hint:  "关窗怎么处理",
		Items: []Item{{
			Path:      "client.close_action",
			Label:     "关窗时",
			Kind:      "choice",
			Hint:      "tray 收进托盘、引擎继续跑｜exit 走完关停序列再退出",
			Scope:     "engine",
			Choices:   []string{"tray", "exit"},
			groupKey:  "client",
			goDefault: "tray",
		}},
	}, jiuwenGroup()}
}

var overlayScopes = map[string]string{
	"history": "到期变压缩回放，立即生效",
	"restart": "保存后重启妙手生效",
}

const HistoryScope = "history"

// HistoryDetailDaysPath 是「完整对话保留多少天」的设置路径（界面 / `config set` / 引擎读它）。
const HistoryDetailDaysPath = "history.detail_days"

const DefaultHistoryDetailDays = 7

func historyGroup() Group {
	return Group{
		Key:   "history",
		Title: "历史会话",
		Hint:  "完整对话留多久",
		Items: []Item{{
			Path:      HistoryDetailDaysPath,
			Label:     "完整对话保留期",
			Kind:      "choice",
			Hint:      "3 天最省地方，30 天留得最久",
			Scope:     HistoryScope,
			Choices:   []string{"3", "7", "14", "30"},
			groupKey:  "history",
			goDefault: "7",
		}},
	}
}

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
				Kind: "float", Hint: "超时后降级到本地记忆，不阻塞诊断（冷启动实测约 10s，默认给 15s）",
				Scope: JiuwenScope, Minimum: floatPtr(0.1), Maximum: floatPtr(30),
				groupKey: "jiuwen", goDefault: 15.0,
			},
		},
	}
}

func floatPtr(value float64) *float64 { return &value }
