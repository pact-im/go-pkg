package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"

	"go.pact.im/x/goupdate/internal/cli"
)

func main() {
	os.Exit(run())
}

func run() int {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()

	if err := cli.Run(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil {
		if exitErr, ok := errors.AsType[cli.ExitError](err); ok {
			if exitErr.Err != nil {
				_, _ = fmt.Fprintf(os.Stderr, "error: %v\n", exitErr.Err)
			}
			return exitErr.Code
		}
		_, _ = fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	return 0
}
