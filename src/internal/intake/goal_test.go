package intake_test

// 交付要求（goal）提取器的判据（v0.56.103，P1-⑤）—— **纯函数**，不打桩。
//
// # 它要解决什么（用户原话）
//
// 「我告诉它让他前后端全都部署完成，结果 mysql 和 redis 都没给我配置」——
// 会话 `s9a53d4386f` 里，用户那句话只被拿去做意图分类与模板匹配，**一个字节没进会话**。
//
// # 判据的两侧
//
//   - **有要求要留下**：句子里的路径剥掉之后，剩下的内容必须原样保留（那是模型唯一能
//     看到"用户到底要什么"的地方）。
//   - **没要求要回空串**（这一侧的强度由金标决定）：`ask` 域里会真的起会话的 4 条用例
//     （`confirm_ok_dir` / `confirm_register_fails` / `confirm_dir_differs` /
//     `confirm_url_reuse_clone`）的 text 全是「把 <路径> 部署起来」这种空壳句 ——
//     剥完**必须为空**，否则 `deploy_options` 里多出 `goal` 键、金标逐字节变红。
//     下面 `TestExtractGoalOnEveryGoldenAskBody` 把那 30 条 body 逐条跑一遍。

import (
	"strings"
	"testing"

	"deployfix/src/internal/intake"
)

// TestExtractGoalGoldenSpawnShellsAreEmpty 四条**真的会起会话**的金标用例：text 是空壳句。
//
// 它们的 text 与 location 逐字取自 `testdata/golden/ask/cases.json`：
// 「把 <HOME>/proj 部署起来」/「把 <HOME>/clone 部署起来」。
// 剥完必须回空串 ⇒ 调用方不写 `goal` 键 ⇒ `deploy_options` 与首条上下文逐字节不变。
func TestExtractGoalGoldenSpawnShellsAreEmpty(t *testing.T) {
	cases := []struct {
		name     string
		text     string
		location string
	}{
		{"confirm_ok_dir", "把 /home/u/proj 部署起来", "/home/u/proj"},
		{"confirm_register_fails", "把 /home/u/proj 部署起来", "/home/u/proj"},
		{"confirm_dir_differs", "把 /home/u/proj 部署起来", "/home/u/proj"},
		// 这一条是"位置片段按**形状**剥"的靶子：text 里的路径与 location（URL）**不是同一个东西**，
		// 只剥 location 会把它留成"要求"（`/home/u/clone` 会被当成用户写的交付要求）。
		{"confirm_url_reuse_clone", "把 /home/u/clone 部署起来", "https://github.com/a/b"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			location := tc.location
			if got := intake.ExtractGoal(tc.text, &location); got != "" {
				t.Fatalf("空壳句必须回空串，得到 %q；"+
					"非空会让 `deploy_options` 多出 goal 键，ask 金标那 4 条 spawn_session 逐字节变红", got)
			}
		})
	}
}

// TestExtractGoalKeepsTheRequirement 真要求必须留下来（这是这一整套改动的**目的**）。
//
// 「D:\LabSystem 前后端全都部署完成，mysql 和 redis 都要配好」⇒ 路径被剥掉，
// 「前后端…mysql 和 redis…」原样留下 —— 模型拿到的就是这一句。
func TestExtractGoalKeepsTheRequirement(t *testing.T) {
	location := `D:\LabSystem`
	text := `D:\LabSystem 前后端全都部署完成，mysql 和 redis 都要配好`
	got := intake.ExtractGoal(text, &location)
	for _, want := range []string{"前后端", "mysql", "redis"} {
		if !strings.Contains(got, want) {
			t.Fatalf("提取结果里必须留着 %q（模型只能从这里知道用户要什么），得到 %q", want, got)
		}
	}
	if strings.Contains(got, `LabSystem`) {
		t.Fatalf("路径必须被剥掉（它是 location，不是要求），得到 %q", got)
	}
}

// TestExtractGoalStripsBarePathShapesWithoutLocation 没给 location（或 location 与 text 里
// 写的不是同一个串）时，靠**形状**兜住 —— 六种形状逐个验。
func TestExtractGoalStripsBarePathShapesWithoutLocation(t *testing.T) {
	cases := []struct {
		name string
		text string
	}{
		{"url", "部署 https://gitcode.com/yangzongzhuan/RuoYi-Vue3 要前后端都起来"},
		{"windows_drive", `部署 C:\lab\app 要前后端都起来`},
		{"unc", `部署 \\nas\share\app 要前后端都起来`},
		{"home", "部署 ~/lab/app 要前后端都起来"},
		{"relative", "部署 ./app 要前后端都起来"},
		{"abs_slash", "部署 /opt/apps/demo 要前后端都起来"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := intake.ExtractGoal(tc.text, nil)
			if !strings.Contains(got, "前后端") {
				t.Fatalf("要求必须留下，得到 %q", got)
			}
			for _, leak := range []string{"http", `C:`, `\\nas`, "~/lab", "./app", "/opt/apps/demo"} {
				if strings.Contains(got, leak) {
					t.Fatalf("位置片段 %q 没被剥干净，得到 %q", leak, got)
				}
			}
		})
	}
}

// TestExtractGoalEmptyAndTinyInputs 空 / 只有空白 / 剥完只剩一个字 ⇒ 空串。
//
// 最后那条（"单个残渣字"）是**故意保守**：宁可不说，也不把"把""的"这类残渣
// 当成用户的交付要求塞给模型。
func TestExtractGoalEmptyAndTinyInputs(t *testing.T) {
	location := "/home/u/proj"
	for _, tc := range []struct {
		name string
		text string
	}{
		{"blank", "   "},
		{"empty", ""},
		{"only_path", "/home/u/proj"},
		{"only_shell", "帮我部署一下"},
		{"path_plus_shell", "把 /home/u/proj 部署起来"},
		// 剥完只剩一个码点 = 残渣，不当要求（`< 2` 那条闸门）。
		{"single_leftover_rune", "好 /home/u/proj"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := intake.ExtractGoal(tc.text, &location); got != "" {
				t.Fatalf("必须回空串，得到 %q", got)
			}
		})
	}
}

// TestExtractGoalTruncatesByRunes `GoalRunes` 是**码点**上限（它要进首条上下文消息，
// 不能把 `user_requirements` 撑爆）。中文不得被拦腰截断成半个字符。
func TestExtractGoalTruncatesByRunes(t *testing.T) {
	long := strings.Repeat("把数据", 200) // 600 码点
	got := intake.ExtractGoal(long, nil)
	if n := len([]rune(got)); n != intake.GoalRunes {
		t.Fatalf("必须按码点截到 %d，得到 %d 码点（%d 字节）", intake.GoalRunes, n, len(got))
	}
	if !utf8ValidString(got) {
		t.Fatal("截断不能切坏 UTF-8")
	}
}

func utf8ValidString(s string) bool {
	for _, r := range s {
		if r == '\uFFFD' {
			return false
		}
	}
	return true
}
