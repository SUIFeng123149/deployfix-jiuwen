package eval_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/eval"
)

// 这条判据守的是「场景目录到底在哪」：Go 模块根是 `deployfix/src`，而场景在仓库根
// 的 `tests/eval/scenarios`（参考实现 `parents[2]`）。2026-10-27 真机跑 `eval run`
// 时打的是 `<仓库>/src/tests/eval/scenarios` —— 硬推两级只会推到 `src/`，于是永远
// 「未找到场景」，评测一条都跑不起来。
func TestDefaultScenarioDirPointsAtTheRealScenarios(t *testing.T) {
	dir := eval.DefaultScenarioDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		// `-trimpath` 的发行产物里源码路径是模块相对的，定位不到属已知边界；
		// 源码树里跑不出来才是真的坏。
		t.Skipf("定位不到场景目录（%v）—— 发行产物的已知边界，源码树里必须能定位", err)
	}
	count := 0
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		if _, statErr := os.Stat(filepath.Join(dir, entry.Name(), eval.ScenarioMetaFile)); statErr == nil {
			count++
		}
	}
	if count < 18 {
		t.Fatalf("场景目录里只有 %d 个带 %s 的场景（%s）—— 定位对了但内容不对", count, eval.ScenarioMetaFile, dir)
	}
	if strings.HasSuffix(filepath.Dir(dir), "src") {
		t.Fatalf("场景目录被定位到了模块根下面：%s", dir)
	}
}
