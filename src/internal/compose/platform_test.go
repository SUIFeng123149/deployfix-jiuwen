package compose_test

import "runtime"

func composeFileSeparatorOnWindows() bool { return runtime.GOOS == "windows" }
