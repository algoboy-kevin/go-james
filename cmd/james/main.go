// Command james is the file-backed ledger CLI. The command tree lives in
// internal/cmd so tests and the JSON contract harness can enumerate it; this
// package is only the process entry point.
package main

import (
	"os"

	"github.com/algoboy-kevin/go-james/internal/cmd"
)

func main() {
	os.Exit(cmd.Execute(os.Args[1:], os.Stdout, os.Stderr))
}
