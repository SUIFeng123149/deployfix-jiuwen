package intake_test

import (
	"strings"
	"testing"

	"deployfix/src/internal/intake"
)

func TestExtractGoalGoldenSpawnShellsAreEmpty(t *testing.T) {
	cases := []struct {
		name     string
		text     string
		location string
	}{
		{"confirm_ok_dir", "把 /home/u/proj 部署起来", "/home/u/proj"},
		{"confirm_register_fails", "把 /home/u/proj 部署起来", "/home/u/proj"},
		{"confirm_dir_differs", "把 /home/u/proj 部署起来", "/home/u/proj"},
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
