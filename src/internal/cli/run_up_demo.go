package cli

func demoLocation(deps Deps, location string) (string, bool) {
	if location == "" || deps.DemoProject == nil {
		return "", false
	}
	resolved, err := deps.DemoProject(location)
	if err != nil || resolved == "" {
		return "", false
	}
	return resolved, true
}
