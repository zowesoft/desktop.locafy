// Command locafy-cli is the locafy command: a thin client of the engine's local
// API (ADR-0022). It is built as its own binary so the desktop application's
// locafy.exe is never replaced by it.
package main

import (
	"os"

	"locafy.dev/desktop/internal/cli"
)

func main() {
	os.Exit(cli.Run(os.Args[1:], os.Stdout, os.Stderr))
}
