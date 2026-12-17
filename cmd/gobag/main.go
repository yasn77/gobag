package main

import (
	"fmt"
	"os"

	"github.com/yasn77/gobag/internal/cli"
)

func main() {
	cmd := cli.NewRootCmd(os.Stdout, os.Stderr)
	if err := cmd.Execute(); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "✗ %v\n", err)
		os.Exit(1)
	}
}
