package app

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
)

// osExecutable is swappable so the fallback path can be tested.
var osExecutable = os.Executable

// opencodeMCPSnippet returns the JSON for mcp.servers.<name> that wires this
// binary with the requested transport. stdio needs an upstream command to
// proxy, unix needs a socket path, and an unknown transport cannot start, so
// each falls back to the self-contained tools server instead of printing a
// command that dies at startup.
// Named -listen/-upstream values are emitted before positional upstream args;
// an empty -listen is kept as an explicit "0" so the dashboard can pick a free
// port. Only process wiring is emitted: no keys, tokens or other secrets.
func opencodeMCPSnippet(name, transport, listen, upstreamAddr, dashboardListen string, upstream []string) string {
	if name == "" {
		name = "walsy-system1"
	}
	if transport == "" {
		transport = "stdio"
	}
	switch transport {
	case "stdio":
		if len(upstream) == 0 {
			transport = "tools"
		}
	case "unix":
		if listen == "" {
			transport = "tools"
		}
	case "http", "dashboard", "tools":
	default:
		transport = "tools"
	}
	binary, err := osExecutable()
	if err != nil {
		binary = os.Args[0]
	}
	if !filepath.IsAbs(binary) {
		if resolved, lookErr := exec.LookPath(binary); lookErr == nil {
			binary = resolved
		} else if abs, absErr := filepath.Abs(binary); absErr == nil {
			binary = abs
		}
	}
	command := make([]string, 0, len(upstream)+7)
	command = append(command, binary, "-transport", transport)
	if listen != "" {
		command = append(command, "-listen", listen)
	}
	if upstreamAddr != "" {
		command = append(command, "-upstream", upstreamAddr)
	}
	if transport == "tools" || dashboardListen != "" {
		if dashboardListen == "" {
			dashboardListen = "0"
		}
		command = append(command, "-dashboard-listen", dashboardListen)
	}
	command = append(command, upstream...)
	b, err := json.Marshal(map[string]any{
		"mcp": map[string]any{
			"servers": map[string]any{
				name: map[string]any{
					"type":    "local",
					"command": command,
				},
			},
		},
	})
	if err != nil {
		return "{}"
	}
	return string(b)
}
