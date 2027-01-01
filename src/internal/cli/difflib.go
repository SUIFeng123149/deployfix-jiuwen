package cli

import "sort"

// closeMatchRatio 是 `SequenceMatcher(a, b).ratio()`（a = 候选，b = 用户输入）。
func closeMatchRatio(a, b string) float64 {
	if len(a)+len(b) == 0 {
		return 1
	}
	matched := matchingBlockSize([]rune(a), []rune(b))
	return 2.0 * float64(matched) / float64(len(a)+len(b))
}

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
	for bestI > alo && bestJ > blo && a[bestI-1] == b[bestJ-1] {
		bestI, bestJ, bestSize = bestI-1, bestJ-1, bestSize+1
	}
	for bestI+bestSize < ahi && bestJ+bestSize < bhi && a[bestI+bestSize] == b[bestJ+bestSize] {
		bestSize++
	}
	return bestI, bestJ, bestSize
}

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
