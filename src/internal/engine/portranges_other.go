//go:build !windows

package engine

// excludedTCPRanges 非 Windows 上没有「TCP 排除段」这个概念（保留端口由特权位决定，
// 与区间无关）⇒ 如实回空表，调用方据此退回不列段的措辞。
func excludedTCPRanges() ([]PortRange, error) { return nil, nil }
