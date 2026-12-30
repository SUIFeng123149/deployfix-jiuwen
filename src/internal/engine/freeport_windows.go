package engine

func suggestBindablePort(ranges []PortRange) (int, bool) {
	return FreePortOutsideExclusions(func() ([]PortRange, error) { return ranges, nil })
}
