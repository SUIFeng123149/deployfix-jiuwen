package agent

import (
	"testing"

	"deployfix/src/internal/pyjson"
)

// v0.56.196（用户 m02385 第 1 条）：**只读 exec_command 不再一律算空转**。
//
// 病灶（真机 s9f05720ef3，一次完全成功的 compose 部署）：连续 11 轮被判"探索未推进"，
// 其中 9 轮是 `docker ps` / `docker logs` / `curl`。纯编排工程没有源码可读，
// `exec_command` 就是唯一取证手段 —— 旧判据等于在惩罚正确做法。
//
// 新判据不是"一律算推进"（那样"原地打转"再也抓不住），而是**按命令内容去重**：
// 同一 argv 前 `exploreReadRepeat` 次算推进，之后不算。下面三条各自钉一面：
//   - 同一条命令第 3 次起不再算推进（护栏仍然抓得住打转）；
//   - 换一条命令立刻又算推进（"换着花样查"确实是进展）；
//   - 取不到命令内容时**不算**推进（宁可按旧口径判空转，也不许凭空免疫护栏）。
//
// 为什么这一组不写进金标：金标冻的是"给定脚本产生什么形状"（§7：新行为没有"当年"），
// 而这条规则是**纯函数级**的性质，直接断言比冻一份 183 次调用更能说明问题。

// readOnlyArgs 造一份 `exec_command` 的参数（只取 `argv`，与 tools 层的取参口径一致）。
func readOnlyArgs(argv ...string) *pyjson.Object {
	items := make([]any, 0, len(argv))
	for _, item := range argv {
		items = append(items, item)
	}
	return pyjson.NewObjectFrom(pyjson.F("argv", items))
}

func TestSameReadOnlyCommandStopsCountingAsProgressAfterTwoRuns(t *testing.T) {
	var a Agent
	args := readOnlyArgs("git", "status")
	want := []bool{true, true, false, false}
	for i, expect := range want {
		if got := a.noteReadOnlyCommand(args); got != expect {
			t.Fatalf("第 %d 次同一条只读命令：算出 %v，期望 %v（前 %d 次算取证，之后算打转）",
				i+1, got, expect, exploreReadRepeat)
		}
	}
}

func TestDifferentReadOnlyCommandsEachCountAsProgress(t *testing.T) {
	var a Agent
	commands := [][]string{
		{"git", "status"},
		{"docker", "ps"},
		{"docker", "logs", "app"},
		{"git", "status"}, // 隔了几条再回头查同一件事：仍在"换着花样查"的额度内
	}
	for _, argv := range commands {
		if !a.noteReadOnlyCommand(readOnlyArgs(argv...)) {
			t.Fatalf("首次执行的 %v 必须算推进（换一条命令就是换了一个取证方向）", argv)
		}
	}
}

func TestReadOnlyCommandWithoutPayloadNeverCountsAsProgress(t *testing.T) {
	var a Agent
	if a.noteReadOnlyCommand(pyjson.NewObjectFrom()) {
		t.Fatal("取不到命令内容时不许算推进 —— 那会让护栏对任何空参数调用凭空失效")
	}
	if a.noteReadOnlyCommand(nil) {
		t.Fatal("nil 参数同样不许算推进")
	}
}
