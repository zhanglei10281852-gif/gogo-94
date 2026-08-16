// Command reclaimer is the Reclaimer entry point.
package main

import (
	"os"

	"Reclaimer/internal/cli"
)

func main() {
	os.Exit(cli.Run(os.Args[1:], os.Stdout, os.Stderr))
}
