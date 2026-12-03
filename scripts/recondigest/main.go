// Command recondigest prints the digest and kind lines verify.sh needs from an
// lrecon --json report, so the verification script runs no Python.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
)

type recon struct {
	Digest string `json:"digest"`
	UUID   string `json:"uuid"`
	Kind   string `json:"kind"`
	Target struct {
		FileSHA256 string `json:"file_sha256"`
	} `json:"target"`
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run returns the process exit status. A report without a digest is an error,
// never an empty "lrecon digest:" line.
func run(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 {
		fmt.Fprintln(stderr, "usage: recondigest <report.json>")
		return 2
	}
	b, err := os.ReadFile(args[0])
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	var r recon
	if err := json.Unmarshal(b, &r); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	// target.file_sha256 is the hash lrecon computed over the whole file; a
	// top-level digest is only reported metadata and can be anything, so a
	// report without the file hash has nothing to compare a manifest against.
	digest := r.Target.FileSHA256
	if digest == "" {
		fmt.Fprintln(stderr, "recondigest: report has no target.file_sha256")
		return 1
	}
	// An empty kind would print a metadata line that states nothing.
	kind := strings.TrimSpace(r.Kind)
	if kind == "" {
		fmt.Fprintln(stderr, "recondigest: report has no kind")
		return 1
	}
	fmt.Fprintln(stdout, "lrecon digest:", digest)
	fmt.Fprintln(stdout, "lrecon kind:", kind)
	return 0
}
