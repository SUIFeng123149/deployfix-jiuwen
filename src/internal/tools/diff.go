package tools

import (
	"strconv"
	"strings"

	"deployfix/src/internal/pytext"
)

const diffContext = 3

type diffMatch struct {
	a    int
	b    int
	size int
}

type sequenceMatcher struct {
	a        []string
	b        []string
	b2j      map[string][]int
	bjunk    map[string]bool
	bpopular map[string]bool
}

func newSequenceMatcher(a []string, b []string) *sequenceMatcher {
	matcher := &sequenceMatcher{
		a: a, b: b,
		b2j:      map[string][]int{},
		bjunk:    map[string]bool{},
		bpopular: map[string]bool{},
	}
	for index, element := range b {
		matcher.b2j[element] = append(matcher.b2j[element], index)
	}
	// autojunk：`len(b) >= 200` 时把"太常见"的元素从 b2j 剔除（CPython 的 __chain_b）。
	if len(b) >= 200 {
		threshold := len(b)/100 + 1
		for element, indices := range matcher.b2j {
			if len(indices) > threshold {
				matcher.bpopular[element] = true
			}
		}
		for element := range matcher.bpopular {
			delete(matcher.b2j, element)
		}
	}
	return matcher
}

func (m *sequenceMatcher) isBJunk(element string) bool { return m.bjunk[element] }

func (m *sequenceMatcher) findLongestMatch(alo, ahi, blo, bhi int) diffMatch {
	besti, bestj, bestsize := alo, blo, 0
	j2len := map[int]int{}
	for i := alo; i < ahi; i++ {
		newj2len := map[int]int{}
		for _, j := range m.b2j[m.a[i]] {
			if j < blo {
				continue
			}
			if j >= bhi {
				break
			}
			length := j2len[j-1] + 1
			newj2len[j] = length
			if length > bestsize {
				besti, bestj, bestsize = i-length+1, j-length+1, length
			}
		}
		j2len = newj2len
	}
	for besti > alo && bestj > blo && !m.isBJunk(m.b[bestj-1]) &&
		m.a[besti-1] == m.b[bestj-1] {
		besti, bestj, bestsize = besti-1, bestj-1, bestsize+1
	}
	for besti+bestsize < ahi && bestj+bestsize < bhi &&
		!m.isBJunk(m.b[bestj+bestsize]) && m.a[besti+bestsize] == m.b[bestj+bestsize] {
		bestsize++
	}
	for besti > alo && bestj > blo && m.isBJunk(m.b[bestj-1]) &&
		m.a[besti-1] == m.b[bestj-1] {
		besti, bestj, bestsize = besti-1, bestj-1, bestsize+1
	}
	for besti+bestsize < ahi && bestj+bestsize < bhi &&
		m.isBJunk(m.b[bestj+bestsize]) && m.a[besti+bestsize] == m.b[bestj+bestsize] {
		bestsize++
	}
	return diffMatch{a: besti, b: bestj, size: bestsize}
}

func (m *sequenceMatcher) getMatchingBlocks() []diffMatch {
	la, lb := len(m.a), len(m.b)
	type span struct{ alo, ahi, blo, bhi int }
	spans := []span{{0, la, 0, lb}}
	blocks := []diffMatch{}
	for len(spans) > 0 {
		current := spans[len(spans)-1]
		spans = spans[:len(spans)-1]
		found := m.findLongestMatch(current.alo, current.ahi, current.blo, current.bhi)
		if found.size > 0 {
			blocks = append(blocks, found)
			if current.alo < found.a && current.blo < found.b {
				spans = append(spans, span{current.alo, found.a, current.blo, found.b})
			}
			if found.a+found.size < current.ahi && found.b+found.size < current.bhi {
				spans = append(spans, span{found.a + found.size, current.ahi,
					found.b + found.size, current.bhi})
			}
		}
	}
	sortMatches(blocks)
	merged := []diffMatch{}
	i1, j1, k1 := 0, 0, 0
	for _, block := range blocks {
		if i1+k1 == block.a && j1+k1 == block.b {
			k1 += block.size
			continue
		}
		if k1 > 0 {
			merged = append(merged, diffMatch{a: i1, b: j1, size: k1})
		}
		i1, j1, k1 = block.a, block.b, block.size
	}
	if k1 > 0 {
		merged = append(merged, diffMatch{a: i1, b: j1, size: k1})
	}
	merged = append(merged, diffMatch{a: la, b: lb, size: 0})
	return merged
}

// sortMatches 是 Python 的 `list.sort()`（按元组字典序，稳定）。
func sortMatches(blocks []diffMatch) {
	for i := 1; i < len(blocks); i++ {
		for j := i; j > 0; j-- {
			left, right := blocks[j-1], blocks[j]
			if left.a < right.a || (left.a == right.a && (left.b < right.b ||
				(left.b == right.b && left.size <= right.size))) {
				break
			}
			blocks[j-1], blocks[j] = blocks[j], blocks[j-1]
		}
	}
}

type opcode struct {
	tag            string
	i1, i2, j1, j2 int
}

func (m *sequenceMatcher) getOpcodes() []opcode {
	answer := []opcode{}
	i, j := 0, 0
	for _, block := range m.getMatchingBlocks() {
		tag := ""
		switch {
		case i < block.a && j < block.b:
			tag = "replace"
		case i < block.a:
			tag = "delete"
		case j < block.b:
			tag = "insert"
		}
		if tag != "" {
			answer = append(answer, opcode{tag, i, block.a, j, block.b})
		}
		i, j = block.a+block.size, block.b+block.size
		if block.size > 0 {
			answer = append(answer, opcode{"equal", block.a, i, block.b, j})
		}
	}
	return answer
}

func (m *sequenceMatcher) getGroupedOpcodes(n int) [][]opcode {
	codes := m.getOpcodes()
	if len(codes) == 0 {
		codes = []opcode{{"equal", 0, 1, 0, 1}}
	}
	if codes[0].tag == "equal" {
		first := codes[0]
		codes[0] = opcode{"equal", max(first.i1, first.i2-n), first.i2,
			max(first.j1, first.j2-n), first.j2}
	}
	if codes[len(codes)-1].tag == "equal" {
		last := codes[len(codes)-1]
		codes[len(codes)-1] = opcode{"equal", last.i1, min(last.i2, last.i1+n),
			last.j1, min(last.j2, last.j1+n)}
	}
	nn := n + n
	groups := [][]opcode{}
	group := []opcode{}
	for _, code := range codes {
		tag, i1, i2, j1, j2 := code.tag, code.i1, code.i2, code.j1, code.j2
		if tag == "equal" && i2-i1 > nn {
			group = append(group, opcode{tag, i1, min(i2, i1+n), j1, min(j2, j1+n)})
			groups = append(groups, group)
			group = []opcode{}
			i1, j1 = max(i1, i2-n), max(j1, j2-n)
		}
		group = append(group, opcode{tag, i1, i2, j1, j2})
	}
	if len(group) > 0 && !(len(group) == 1 && group[0].tag == "equal") {
		groups = append(groups, group)
	}
	return groups
}

func UnifiedDiff(a []string, b []string, fromfile string, tofile string) string {
	matcher := newSequenceMatcher(a, b)
	var builder strings.Builder
	started := false
	for _, group := range matcher.getGroupedOpcodes(diffContext) {
		if !started {
			started = true
			builder.WriteString("--- " + fromfile + "\n")
			builder.WriteString("+++ " + tofile + "\n")
		}
		first, last := group[0], group[len(group)-1]
		builder.WriteString("@@ -" + formatRangeUnified(first.i1, last.i2) +
			" +" + formatRangeUnified(first.j1, last.j2) + " @@\n")
		for _, code := range group {
			if code.tag == "equal" {
				for _, line := range a[code.i1:code.i2] {
					builder.WriteString(" " + line)
				}
				continue
			}
			if code.tag == "replace" || code.tag == "delete" {
				for _, line := range a[code.i1:code.i2] {
					builder.WriteString("-" + line)
				}
			}
			if code.tag == "replace" || code.tag == "insert" {
				for _, line := range b[code.j1:code.j2] {
					builder.WriteString("+" + line)
				}
			}
		}
	}
	return builder.String()
}

func formatRangeUnified(start int, stop int) string {
	beginning := start + 1
	length := stop - start
	if length == 1 {
		return strconv.Itoa(beginning)
	}
	if length == 0 {
		beginning--
	}
	return strconv.Itoa(beginning) + "," + strconv.Itoa(length)
}

// splitLinesKeepEnds 是本包用的行切分（`str.splitlines(keepends=True)`）。
func splitLinesKeepEnds(text string) []string { return pytext.SplitLinesKeepEnds(text) }
