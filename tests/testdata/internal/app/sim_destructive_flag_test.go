//go:build archive

package app

import (
	"encoding/json"
	"testing"
)

// Combined rm flags keep the destructive meaning of -r/-f; the scan must not
// require the flag to be the last letter of the cluster.
func TestDestructiveFlagClusters(t *testing.T) {
	bad := []string{
		"rm -rf /",
		"rm -fr /",
		"rm -rfv /",
		"rm -frv /",
		"rm -fvr /",
		"rm -r -f /tmp/x",
		"rm -R /tmp/x",
		"`rm -rf /`",
		"echo `rm -rf /`",
	}
	for _, cmd := range bad {
		args, _ := json.Marshal(map[string]string{"command": cmd})
		if v := argsDestructiveCheck("bash", args); !v.Refuse {
			t.Errorf("argsDestructiveCheck(%q) did not refuse", cmd)
		}
	}

	good := []string{
		"rm file.txt",
		"rm -i file.txt",
		"rm -v file.txt",
		"ls -la",
		"rm --verbose file.txt",
	}
	for _, cmd := range good {
		args, _ := json.Marshal(map[string]string{"command": cmd})
		if v := argsDestructiveCheck("bash", args); v.Refuse {
			t.Errorf("argsDestructiveCheck(%q) refused a non-destructive command", cmd)
		}
	}
}
