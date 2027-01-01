package ui

import (
	"io"
	"os"
	"time"
)

type SystemOptions struct {
	Stdout io.Writer
}

func System(opts SystemOptions) Deps {
	stdout := opts.Stdout
	if stdout == nil {
		stdout = os.Stdout
	}
	deps := Deps{
		TargetEncoding: systemTargetEncoding,
		CanEncode:      systemCanEncode,
		ReadFile:       os.ReadFile,
		Sleep: func(seconds float64) {
			time.Sleep(time.Duration(seconds * float64(time.Second)))
		},
		Stdout: func() io.Writer { return stdout },
	}
	deps.Require()
	return deps
}
