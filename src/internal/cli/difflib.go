package cli

import "sort"

// ── difflib 的最小复刻（只为 click 的 `Did you mean 'x'?`）─────────────────────
//
// click 8.4 的 `NoSuchCommand` 用 `difflib.get_close_matches(name, possibilities)`
// （n=3、cutoff=0.6）算候选，再把候选**按名字排序**塞进 `Did you mean 'x'?`
// （`click/exceptions.py::_format_possibilities`）。金标里有两条钉住它：
//
//	`deployfix sessions --help` → `No such command 'sessions'. Did you mean 'version'?`
//	`deployfix kb stats`       → `No such command 'stats'.`（**一个候选都没有**）
//
// 所以这里要的是**同解**的 `SequenceMatcher.ratio`（Ratcliff-Obershelp：`2*M/T`，
// M = 所有匹配块长度之和）。`autojunk` 只在被比序列 ≥ 200 元素时才生效，
// 命令名远小于它，因此可以整段略去（**这是有理由的省略，不是"差不多就行"**）。

// closeMatchRatio 是 `SequenceMatcher(a, b).ratio()`（a = 候选，b = 用户输入）。
func closeMatchRatio(a, b string) float64 {
	if len(a)+len(b) == 0 {
		return 1
	}
	matched := matchingBlockSize([]rune(a), []rune(b))
	return 2.0 * float64(matched) / float64(len(a)+len(b))
}

// matchingBlockSize 累加 `get_matching_blocks()` 的块长度（等价于 M）。
func matchingBlockSize(a, b []rune) int {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	index := map[rune][]int{}
	for position, char := range b {
		index[char] = append(index[char], position)
	}
	type span struct{ alo, ahi, blo, bhi int }
	queue := []span{{0, len(a), 0, len(b)}}
	total := 0
	for len(queue) > 0 {
		current := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		bestI, bestJ, bestSize := longestMatch(a, b, index, current.alo, current.ahi, current.blo, current.bhi)
		if bestSize == 0 {
			continue
		}
		total += bestSize
		if current.alo < bestI && current.blo < bestJ {
			queue = append(queue, span{current.alo, bestI, current.blo, bestJ})
		}
		if bestI+bestSize < current.ahi && bestJ+bestSize < current.bhi {
			queue = append(queue, span{bestI + bestSize, current.ahi, bestJ + bestSize, current.bhi})
		}
	}
	return total
}

// longestMatch 是 `SequenceMatcher.find_longest_match`（无 junk 版本，见文件头）。
func longestMatch(a, b []rune, index map[rune][]int, alo, ahi, blo, bhi int) (int, int, int) {
	bestI, bestJ, bestSize := alo, blo, 0
	previous := map[int]int{}
	for i := alo; i < ahi; i++ {
		current := map[int]int{}
		for _, j := range index[a[i]] {
			if j < blo {
				continue
			}
			if j >= bhi {
				break
			}
			size := previous[j-1] + 1
			current[j] = size
			if size > bestSize {
				bestI, bestJ, bestSize = i-size+1, j-size+1, size
			}
		}
		previous = current
	}
	// 向两侧扩展（无 junk → 只保留"相邻相等字符"那两段）。
	for bestI > alo && bestJ > blo && a[bestI-1] == b[bestJ-1] {
		bestI, bestJ, bestSize = bestI-1, bestJ-1, bestSize+1
	}
	for bestI+bestSize < ahi && bestJ+bestSize < bhi && a[bestI+bestSize] == b[bestJ+bestSize] {
		bestSize++
	}
	return bestI, bestJ, bestSize
}

// getCloseMatches 复刻 `difflib.get_close_matches(word, possibilities, n=3, cutoff=0.6)`。
//
// `heapq.nlargest` 等价于 `sorted(key=score, reverse=True)[:n]`，而 Python 的排序是**稳定**的
// → 同分时按输入顺序。这里的实现照抄这一点（`sort.SliceStable`）。
func getCloseMatches(word string, possibilities []string) []string {
	const cutoff = 0.6
	const limit = 3
	type scored struct {
		score float64
		value string
	}
	matched := []scored{}
	for _, candidate := range possibilities {
		if score := closeMatchRatio(candidate, word); score >= cutoff {
			matched = append(matched, scored{score, candidate})
		}
	}
	sort.SliceStable(matched, func(left, right int) bool {
		return matched[left].score > matched[right].score
	})
	if len(matched) > limit {
		matched = matched[:limit]
	}
	out := make([]string, 0, len(matched))
	for _, item := range matched {
		out = append(out, item.value)
	}
	return out
}

func sortStrings(items []string) { sort.Strings(items) }
