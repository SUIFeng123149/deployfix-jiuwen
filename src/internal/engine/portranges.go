package engine

import (
	"net"
	"regexp"
	"strconv"
	"strings"
)

// PortRange 是一段被系统保留掉的 TCP 端口（闭区间）。
type PortRange struct {
	Start int
	End   int
}

// Covers 判断某个端口是否落在这段里。
func (r PortRange) Covers(port int) bool { return port >= r.Start && port <= r.End }

// String 说人话（`8939-9038`）。
func (r PortRange) String() string {
	return strconv.Itoa(r.Start) + "-" + strconv.Itoa(r.End)
}

var rangeLine = regexp.MustCompile(`^\s*(\d{1,5})\s+(\d{1,5})\s*$`)

func ParseExcludedRanges(out string) []PortRange {
	ranges := []PortRange{}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		m := rangeLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		start, err1 := strconv.Atoi(m[1])
		end, err2 := strconv.Atoi(m[2])
		if err1 != nil || err2 != nil || start <= 0 || end < start || end > 65535 {
			continue
		}
		ranges = append(ranges, PortRange{Start: start, End: end})
	}
	return ranges
}

func SuggestPortOutside(ranges []PortRange, tries int) (int, bool) {
	const first = 19188
	if tries <= 0 {
		tries = 200
	}
	for port := first; tries == 0 || port < first+tries; port++ {
		if port > 65535 {
			break
		}
		reserved := false
		for _, r := range ranges {
			if r.Covers(port) {
				reserved = true
				break
			}
		}
		if !reserved {
			return port, true
		}
	}
	return 0, false
}

// FreePortOutsideExclusions is the platform-independent fallback used when
// the live Windows reservation table cannot be read.
func FreePortOutsideExclusions(portRanges func() ([]PortRange, error)) (int, bool) {
	ranges, err := portRanges()
	if err != nil {
		return 0, false
	}
	port, ok := SuggestPortOutside(ranges, 0)
	if !ok {
		return 0, false
	}
	listener, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		return 0, false
	}
	_ = listener.Close()
	return port, true
}

// DescribeRanges 把区间表压缩成人读的一段（相邻/重叠的段合并，最多列 limit 段）。
func DescribeRanges(ranges []PortRange, limit int) string {
	if len(ranges) == 0 {
		return ""
	}
	sorted := make([]PortRange, 0, len(ranges))
	sorted = append(sorted, ranges...)
	for i := 1; i < len(sorted); i++ {
		for j := i; j > 0 && sorted[j].Start < sorted[j-1].Start; j-- {
			sorted[j], sorted[j-1] = sorted[j-1], sorted[j]
		}
	}
	merged := []PortRange{sorted[0]}
	for _, r := range sorted[1:] {
		last := &merged[len(merged)-1]
		if r.Start <= last.End+1 {
			if r.End > last.End {
				last.End = r.End
			}
			continue
		}
		merged = append(merged, r)
	}
	if limit <= 0 || limit > len(merged) {
		limit = len(merged)
	}
	parts := make([]string, 0, limit+1)
	for i := 0; i < limit; i++ {
		parts = append(parts, merged[i].String())
	}
	text := strings.Join(parts, "、")
	if len(merged) > limit {
		text += " 等 " + strconv.Itoa(len(merged)) + " 段"
	}
	return text
}
