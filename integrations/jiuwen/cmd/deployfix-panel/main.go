package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"deployfix/src/integrations/jiuwen/internal/panel"
)

func main() {
	options, err := panel.ParseServeArgs(os.Args[1:])
	if err != nil {
		fmt.Fprint(os.Stderr, panel.Usage())
		fmt.Fprintf(os.Stderr, "参数错误: %v\n", err)
		os.Exit(2)
	}
	if options.Listen == "127.0.0.1:4173" {
		if value := panel.EnvListen(); value != "" {
			options.Listen = value
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := panel.Serve(ctx, options, os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "panel=FAIL %v\n", err)
		os.Exit(1)
	}
}
