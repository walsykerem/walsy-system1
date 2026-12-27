// Command walsy-router is the offline router CLI. All behaviour lives in
// internal/app so the decision path stays importable and testable.
package main

import (
	"os"

	"walsy-system1/internal/app"
)

func main() { os.Exit(app.RunRouterCLI(os.Args[1:], os.Stdin, os.Stdout, os.Stderr)) }
