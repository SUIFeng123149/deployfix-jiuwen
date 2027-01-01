package win

func AttachParentConsole(deps Deps) bool {
	if deps.OSName() != "nt" || deps.StdoutPresent() {
		return false
	}
	return deps.AttachConsole()
}
