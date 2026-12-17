// Command recondigest prints the digest and kind lines verify.sh needs from an
// lrecon --json report, so the verification script runs no Python.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"walsy-system1/internal/app"
	"walsy-system1/scripts/verifykit"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run returns the process exit status. A report without a digest is an error,
// never an empty "lrecon digest:" line.
func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 2 && args[0] == "--manifest" {
		digest, err := verifykit.ManifestDigest(args[1])
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		fmt.Fprintln(stdout, digest)
		return 0
	}
	if len(args) != 1 {
		fmt.Fprintln(stderr, "usage: recondigest <report.json> | --manifest <manifest.json>")
		return 2
	}
	b, err := os.ReadFile(args[0])
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	fields, err := app.StrictSOObject(b, nil)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	targetRaw, ok := fields["target"]
	if !ok {
		fmt.Fprintln(stderr, "recondigest: report has no target.file_sha256")
		return 1
	}
	target, err := app.StrictSOObject(targetRaw, nil)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	// target.file_sha256 is the hash lrecon computed over the whole file; a
	// top-level digest is only reported metadata and can be anything, so a
	// report without the file hash has nothing to compare a manifest against.
	digestRaw, ok := target["file_sha256"]
	if !ok {
		fmt.Fprintln(stderr, "recondigest: report has no target.file_sha256")
		return 1
	}
	var digest string
	if err := json.Unmarshal(digestRaw, &digest); err != nil || digest == "" {
		fmt.Fprintln(stderr, "recondigest: report has no target.file_sha256")
		return 1
	}
	if strings.ContainsAny(digest, "\r\n") {
		fmt.Fprintln(stderr, "recondigest: target.file_sha256 contains a line break")
		return 1
	}
	// An empty kind would print a metadata line that states nothing.
	var rawKind string
	if kindRaw, ok := fields["kind"]; ok {
		if err := json.Unmarshal(kindRaw, &rawKind); err != nil {
			fmt.Fprintln(stderr, "recondigest: report has no kind")
			return 1
		}
	}
	kind := strings.TrimSpace(rawKind)
	if kind == "" {
		fmt.Fprintln(stderr, "recondigest: report has no kind")
		return 1
	}
	if strings.ContainsAny(kind, "\r\n") {
		fmt.Fprintln(stderr, "recondigest: kind contains a line break")
		return 1
	}
	fmt.Fprintln(stdout, "lrecon digest:", digest)
	fmt.Fprintln(stdout, "lrecon kind:", kind)
	return 0
}
