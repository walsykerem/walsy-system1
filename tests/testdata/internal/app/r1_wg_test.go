package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func r1Paths(t *testing.T) (string, string, func(string) json.RawMessage, func(string) json.RawMessage) {
	t.Helper()
	dir := t.TempDir()
	read := filepath.Join(dir, "read.txt")
	unread := filepath.Join(dir, "unread.txt")
	if err := os.WriteFile(read, []byte("seed"), 0o600); err != nil {
		t.Fatal(err)
	}
	readArgs := func(path string) json.RawMessage {
		b, err := json.Marshal(map[string]string{"path": path})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	runArgs := func(cmd string) json.RawMessage {
		b, err := json.Marshal(map[string]string{"command": cmd})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	return read, unread, readArgs, runArgs
}

func TestR1WriteGuardCurlShortClusterWriters(t *testing.T) {
	read, unread, readArgs, runArgs := r1Paths(t)
	for _, cmd := range []string{
		"curl -sSD " + unread + " https://example.test/x",
		"curl -sD " + unread + " https://example.test/x",
		"curl -sc " + unread + " https://example.test/x",
		"curl -fsSc " + unread + " https://example.test/x",
		"curl -D" + unread + " https://example.test/x",
		"curl -c" + unread + " https://example.test/x",
		"curl -sH X:y -D " + unread + " https://example.test/x",
	} {
		g := &writeGuard{}
		g.check("read_file", readArgs(read))
		if reason, blocked := g.check("run_command", runArgs(cmd)); !blocked {
			t.Errorf("%q: unread header/cookie write allowed: %q", cmd, reason)
		}
	}
	licensed := &writeGuard{}
	licensed.check("read_file", readArgs(read))
	licensed.check("read_file", readArgs(unread))
	if reason, blocked := licensed.check("run_command", runArgs("curl -sSD "+unread+" https://example.test/x")); blocked {
		t.Errorf("licensed curl dump-header blocked: %q", reason)
	}
	targets, ok := shellWriteTargets("curl -sD - https://example.test/x")
	if !ok || len(targets) != 0 {
		t.Fatalf("curl -D - targets=%v ok=%v, want stream", targets, ok)
	}
}

func TestR1WriteGuardCopyShortClusterValueAndBackup(t *testing.T) {
	read, unread, readArgs, runArgs := r1Paths(t)
	for _, cmd := range []string{
		"cp -S.t " + read + " " + unread,
		"install -g.t " + read + " " + unread,
		"mv -S.t " + read + " " + unread,
	} {
		g := &writeGuard{}
		g.check("read_file", readArgs(read))
		if reason, blocked := g.check("run_command", runArgs(cmd)); !blocked {
			t.Errorf("%q: suffix value t misread as target dir, dest allowed: %q", cmd, reason)
		}
	}
	for _, cmd := range []string{
		"cp -S.t /tmp/src /tmp/dst",
		"install -g.t /tmp/src /tmp/dst",
		"cp -S.b /tmp/src /tmp/dst",
		"install -Sb /tmp/src /tmp/dst",
	} {
		targets, ok := shellWriteTargets(cmd)
		if !ok || len(targets) != 1 || targets[0] != "/tmp/dst" {
			t.Errorf("%q: targets=%v ok=%v, want [/tmp/dst]", cmd, targets, ok)
		}
	}
	if targets, ok := shellWriteTargets("mv -S.b /tmp/src /tmp/dst"); !ok || len(targets) < 1 || targets[0] != "/tmp/dst" {
		t.Errorf("mv -S.b targets=%v ok=%v, want dst first", targets, ok)
	}
	for _, cmd := range []string{
		"cp -ab /tmp/src /tmp/dst",
		"cp -fb /tmp/src /tmp/dst",
		"mv -vb /tmp/src /tmp/dst",
		"install -vb /tmp/src /tmp/dst",
	} {
		if targets, ok := shellWriteTargets(cmd); ok {
			t.Errorf("%q: clustered backup targets=%v, want fail closed", cmd, targets)
		}
	}
}

func TestR1WriteGuardEndOfOptionsTargets(t *testing.T) {
	read, unread, readArgs, runArgs := r1Paths(t)
	cases := []struct {
		cmd  string
		want string
	}{
		{"chmod 644 -- -file", "-file"},
		{"chown user -- -file", "-file"},
		{"tee -- -file", "-file"},
		{"touch -- -file", "-file"},
		{"rm -- -file", "-file"},
		{"ln -- -file", "-file"},
		{"mkdir -- -dir", "-dir"},
		{"cp -- /tmp/src -dst", "-dst"},
		{"cp -- -t", "-t"},
		{"sed -i s/a/b/ -- -wx", "-wx"},
		{"rsync -a -- /tmp/src -dst", "-dst"},
	}
	for _, tc := range cases {
		targets, ok := shellWriteTargets(tc.cmd)
		if !ok || len(targets) != 1 || targets[0] != tc.want {
			t.Errorf("%q: targets=%v ok=%v, want [%s]", tc.cmd, targets, ok, tc.want)
		}
	}
	if targets, ok := shellWriteTargets("patch -- -o"); !ok || len(targets) != 4 || targets[0] != "-o" || targets[1] != "-o.orig" || targets[2] != "-o.rej" || targets[3] != "-o.rej.orig" {
		t.Errorf("patch -- -o: targets=%v ok=%v", targets, ok)
	}
	g := &writeGuard{}
	g.check("read_file", readArgs(read))
	if reason, blocked := g.check("run_command", runArgs("sed -i s/a/b/ -- -wx")); !blocked {
		t.Errorf("sed in-place on unread -- operand allowed: %q", reason)
	}
	if reason, blocked := g.check("run_command", runArgs("cp -- "+read+" "+unread)); !blocked {
		t.Errorf("cp to unread -- operand allowed: %q", reason)
	}
}

func TestR1WriteGuardSortShortOutputClusters(t *testing.T) {
	read, unread, readArgs, runArgs := r1Paths(t)
	for _, cmd := range []string{
		"sort -uo " + unread + " " + read,
		"sort -fuo " + unread + " " + read,
		"sort -k1,1 -uo " + unread + " " + read,
		"sort -uo" + unread + " " + read,
	} {
		g := &writeGuard{}
		g.check("read_file", readArgs(read))
		if reason, blocked := g.check("run_command", runArgs(cmd)); !blocked {
			t.Errorf("%q: clustered sort output allowed: %q", cmd, reason)
		}
	}
	licensed := &writeGuard{}
	licensed.check("read_file", readArgs(read))
	licensed.check("read_file", readArgs(unread))
	if reason, blocked := licensed.check("run_command", runArgs("sort -uo "+unread+" "+read)); blocked {
		t.Errorf("licensed sort output blocked: %q", reason)
	}
	targets, ok := shellWriteTargets("sort -uo /tmp/out /tmp/in")
	if !ok || len(targets) != 1 || targets[0] != "/tmp/out" {
		t.Fatalf("sort -uo targets=%v ok=%v, want [/tmp/out]", targets, ok)
	}
	targets, ok = shellWriteTargets("sort -t o /tmp/in")
	if !ok || len(targets) != 0 {
		t.Fatalf("sort -t o targets=%v ok=%v, want none", targets, ok)
	}
}

func TestR1WriteGuardTarCommandOptions(t *testing.T) {
	for _, cmd := range []string{
		"tar -cf /tmp/out -I 'sh -c x' /tmp/src",
		"tar -cI 'gzip' -f /tmp/out /tmp/src",
		"tar -cf /tmp/out --use-compress-program='sh -c x' /tmp/src",
		"tar -cf /tmp/out --use-compress-program 'sh -c x' /tmp/src",
		"tar -cf /tmp/out --to-command='sh -c x' /tmp/src",
		"tar -tf /tmp/archive --to-command 'sh -c x'",
		"tar -cf /tmp/out --checkpoint-action=exec='sh -c x' /tmp/src",
		"tar -cf /tmp/out --checkpoint-action exec='sh -c x' /tmp/src",
	} {
		if targets, ok := shellWriteTargets(cmd); ok {
			t.Errorf("%q: targets=%v, want fail closed", cmd, targets)
		}
	}
	targets, ok := shellWriteTargets("tar -cf /tmp/out /tmp/src")
	if !ok || len(targets) != 1 || targets[0] != "/tmp/out" {
		t.Fatalf("plain tar targets=%v ok=%v, want [/tmp/out]", targets, ok)
	}
}

func TestR1WriteGuardWgetShortClusters(t *testing.T) {
	read, unread, readArgs, runArgs := r1Paths(t)
	dir := filepath.Dir(unread)
	for _, cmd := range []string{
		"wget -qO " + unread + " https://example.test/x",
		"wget -qO" + unread + " https://example.test/x",
		"wget -qP " + dir + " -O unread.txt https://example.test/x",
		"wget -qP" + dir + " -Ounread.txt https://example.test/x",
		"wget -qO- -o " + unread + " https://example.test/x",
	} {
		g := &writeGuard{}
		g.check("read_file", readArgs(read))
		if reason, blocked := g.check("run_command", runArgs(cmd)); !blocked {
			t.Errorf("%q: unread wget destination allowed: %q", cmd, reason)
		}
	}
	targets, ok := shellWriteTargets("wget -qO- https://example.test/x")
	if !ok || len(targets) != 0 {
		t.Fatalf("wget -qO- targets=%v ok=%v, want stdout allowed", targets, ok)
	}
	licensed := &writeGuard{}
	licensed.check("read_file", readArgs(unread))
	if reason, blocked := licensed.check("run_command", runArgs("wget -qO "+unread+" https://example.test/x")); blocked {
		t.Errorf("licensed wget output blocked: %q", reason)
	}
}
