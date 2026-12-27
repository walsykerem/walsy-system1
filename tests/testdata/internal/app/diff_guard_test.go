package app

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A destructive shell command is refused on a command tool even without a
// file body to diff. An ordinary write whose body merely mentions "rm" is not.
func TestDiffSecurityCheck(t *testing.T) {
	longOld := ""
	for i := 0; i < diffDeleteLines+1; i++ {
		longOld += "old line " + string(rune('a'+i%26)) + "\n"
	}
	cases := []struct {
		name     string
		path     string
		old, new string
		code     string
	}{
		// These bodies are synthetic secret shapes for the guard, not credentials.
		{"clean write", "a.go", "", "package main\n", ""},
		{"private key", "a.go", "", "key: -----BEGIN RSA PRIVATE KEY-----\n", "diff-secret"},
		{"openssh key", "a.go", "", "-----BEGIN OPENSSH PRIVATE KEY-----\n", "diff-secret"},
		{"aws key", "a.go", "", "aws = AKIAIOSFODNN7EXAMPLE\n", "diff-secret"},
		{"github token", "a.go", "", "t = ghp_0123456789abcdefghijklmnopqrstuvwxyz\n", "diff-secret"},
		{"slack token", "a.go", "", "t = xoxb-1234567890-abcdefghij\n", "diff-secret"},
		{"password literal", "a.go", "", "password = \"hunter2pass\"\n", "diff-secret"},
		{"password nbsp assignment", "a.go", "", "password\u00a0=\u00a0\"hunter2pass\"\n", "diff-secret"},
		{"json quoted key", "a.go", "", "{\"password\":\"hunter2pass\"}\n", "diff-secret"},
		{"escaped quoted key", "a.go", "", "{\\\"password\\\":\\\"hunter2pass\\\"}\n", "diff-secret"},
		{"secret containing skip word", "a.go", "", "password = \"hunter2$ecret\"\n", "diff-secret"},
		{"secret containing your", "a.go", "", "password = \"yoursTruly2024\"\n", "diff-secret"},
		{"api key literal", "a.go", "", "api_key: sk_live_9f8e7d6c5b4a\n", "diff-secret"},
		{"client_secret snake", "a.go", "", "client_secret = \"cs_9f8e7d6c5b4a3210\"\n", "diff-secret"},
		{"clientSecret camel", "a.go", "", "clientSecret = \"cs_9f8e7d6c5b4a3220\"\n", "diff-secret"},
		{"db password underscore", "a.go", "", "DB_PASSWORD = \"hunter2pass\"\n", "diff-secret"},
		{"openai api key underscore", "a.go", "", "OPENAI_API_KEY = \"sk-proj-1234567890\"\n", "diff-secret"},
		{"camel password prefix", "a.go", "", "dbPassword = \"hunter2pass\"\n", "diff-secret"},
		{"private key literal", "a.go", "", "private_key = \"pk_9f8e7d6c5b4a3230\"\n", "diff-secret"},
		{"bare token literal", "a.go", "", "token: abcdef1234567890\n", "diff-secret"},
		{"aws secret access key", "a.go", "", "AWS_SECRET_ACCESS_KEY = wJalrXUtnFEMI/K7MDENG/bPxRfiCYzQ9vB2\n", "diff-secret"},
		{"aws access key id", "a.go", "", "aws_access_key_id = AKIAIOSFODNN7EXAMPLE\n", "diff-secret"},
		{"15-char lowercase literal", "a.go", "", "password = \"abcdefghijklmno\"\n", "diff-secret"},
		{"jwt bearer token", "a.go", "", "Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c\n", "diff-secret"},
		{"env ref passes", "a.go", "", "apiKey: os.Getenv(\"API_KEY\")\n", ""},
		{"templated passes", "a.go", "", "api_key = ${API_KEY}\n", ""},
		{"placeholder passes", "a.go", "", "password = \"changeme\"\n", ""},
		{"existing secret untouched", "a.go", "password = \"hunter2pass\"\n", "password = \"hunter2pass\"\nfunc x() {}\n", ""},
		{"wipe", "a.go", "package main\n", "\n", "diff-wipe"},
		{"pure deletion", "a.go", longOld, "", "diff-wipe"},
		{"pure deletion keeps one line", "a.go", longOld, "old line a\n", "diff-destructive"},
		{"small deletion", "a.go", "a\nb\nc\nd\ne\n", "a\nb\n", ""},
	}
	for _, c := range cases {
		got := diffSecurityCheck(c.path, c.old, c.new)
		if got.Code != c.code {
			t.Errorf("%s: code=%q want %q (verdict %+v)", c.name, got.Code, c.code, got)
		}
		if got.Refuse != (c.code != "") {
			t.Errorf("%s: refuse=%v with code %q", c.name, got.Refuse, got.Code)
		}
		if got.Refuse && got.Steer == "" {
			t.Errorf("%s: refusal without steer", c.name)
		}
		if c.code == "diff-secret" && strings.Contains(got.Steer, "hunter2pass") {
			t.Errorf("%s: steer leaks the secret", c.name)
		}
	}
	t.Run("round9 write guard edges", testRound9WriteGuardEdges)
}

// oldContentOnDisk is what makes the wipe and pure-deletion arms reachable at
// all: with "" the write always looks additive. A missing path must stay "" and
// must not panic, since most writes target files that do not exist yet.
func TestOldContentOnDisk(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "f.txt")
	if got := oldContentOnDisk(p); got != "" {
		t.Fatalf("missing file = %q want empty", got)
	}
	if got := oldContentOnDisk(""); got != "" {
		t.Fatalf("empty path = %q want empty", got)
	}
	if err := os.WriteFile(p, []byte("keep\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if got := oldContentOnDisk(p); got != "keep\n" {
		t.Fatalf("existing file = %q", got)
	}
	if v := diffSecurityCheck(p, oldContentOnDisk(p), ""); v.Code != "diff-wipe" {
		t.Fatalf("emptying write on real file = %+v want diff-wipe", v)
	}
	t.Run("symlink", func(t *testing.T) {
		target := filepath.Join(dir, "target.txt")
		if err := os.WriteFile(target, []byte("keep\n"), 0644); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(dir, "link.txt")
		if err := os.Symlink(target, link); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		got := oldContentOnDisk(link)
		if got != "keep\n" {
			t.Fatalf("symlink = %q want target bytes", got)
		}
		if v := diffSecurityCheck(link, got, ""); v.Code != "diff-wipe" {
			t.Fatalf("emptying write on symlink = %+v want diff-wipe", v)
		}
	})
	t.Run("post-decision swap", func(t *testing.T) {
		dir := t.TempDir()
		victim := filepath.Join(dir, "victim.txt")
		decoy := filepath.Join(dir, "decoy.txt")
		link := filepath.Join(dir, "link.txt")
		if err := os.WriteFile(victim, []byte("important\n"), 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(decoy, nil, 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(decoy, link); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		if v := diffSecurityRecheck(link, ""); v.Refuse {
			t.Fatal("empty decoy write should pass precheck")
		}
		if err := os.Remove(link); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(victim, link); err != nil {
			t.Fatal(err)
		}
		if v := diffSecurityRecheck(link, ""); !v.Refuse || v.Code != "diff-wipe" {
			t.Fatalf("swap to nonempty victim during SO wait judged %+v, want diff-wipe", v)
		}
	})
	// The path comes from tool arguments, so it can name a FIFO or a huge file.
	// Neither may stall the gate or read past the cap into memory.
	t.Run("bounds", func(t *testing.T) {
		dir := t.TempDir()
		fifo := filepath.Join(dir, "pipe")
		if err := syscall.Mkfifo(fifo, 0600); err != nil {
			t.Skipf("mkfifo unsupported: %v", err)
		}
		done := make(chan string, 1)
		go func() { done <- oldContentOnDisk(fifo) }()
		select {
		case got := <-done:
			if got != "" {
				t.Fatalf("fifo = %q want empty", got)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("oldContentOnDisk blocked on FIFO")
		}
		big := filepath.Join(dir, "big")
		if err := os.WriteFile(big, bytes.Repeat([]byte("x"), 4<<20+2), 0644); err != nil {
			t.Fatal(err)
		}
		if got := oldContentOnDisk(big); got != "" {
			t.Fatalf("oversized = %d bytes want empty", len(got))
		}
	})
}

// A timed-out regular-file read must close the file it opened; otherwise a
// tool-controlled path leaks a descriptor on every stalled read.
func TestOldContentOnDiskTimeoutClosesFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "slow.txt")
	if err := os.WriteFile(path, []byte("body"), 0o600); err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	seen := make(chan *os.File, 1)
	read := func(f *os.File, max int) ([]byte, error) {
		seen <- f
		<-release
		return nil, nil
	}
	done := make(chan struct{})
	go func() {
		_ = oldContentOnDiskRead(path, read)
		close(done)
	}()
	var f *os.File
	select {
	case f = <-seen:
	case <-time.After(time.Second):
		t.Fatal("injected reader never started")
	}
	defer close(release)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("timeout path did not return")
	}
	if _, err := f.Stat(); err == nil {
		t.Fatal("file still open after timeout")
	}
}

// A command tool is refused on every destructive arm the regex claims to cover
// (rm -rf, mkfs, dd of=, shred, truncate -s 0); the refusal names its reason and
// never becomes a model call. A non-command tool, or an ordinary command, passes.
func TestArgsDestructiveCheck(t *testing.T) {
	destructive := []string{
		`{"command":"rm -rf /tmp/x"}`,
		`{"command":"mkfs.ext4 /dev/sda1"}`,
		`{"command":"dd if=/dev/zero of=/dev/sda"}`,
		`{"command":"shred -u secrets.txt"}`,
		`{"command":"truncate -s 0 data.db"}`,
		// Options before -s used to slip past the flag-adjacent pattern.
		`{"command":"truncate -c -s 0 data.db"}`,
		`{"command":"truncate -o -s 0 data.db"}`,
		`{"command":"truncate -r /tmp/ref -s 0 data.db"}`,
		`{"command":"truncate --size 0 data.db"}`,
		`{"command":"truncate -s +0 data.db"}`,
		`{"command":"truncate -s 0K data.db"}`,
		`{"command":"truncate --size=00 data.db"}`,
		`{"command":"truncate -s +0K data.db"}`,
		`{"command":"truncate -s 0Z data.db"}`,
		`{"command":"truncate -s 0Q data.db"}`,
		`{"command":"truncate -r /dev/null data.db"}`,
		`{"command":"truncate --reference=/dev/zero data.db"}`,
		// Bundled short options carry the destructive size or reference flag
		// inside one token, with or without a space after the flag letter.
		`{"command":"truncate -cs 0 data.db"}`,
		`{"command":"truncate -cs0 data.db"}`,
		`{"command":"truncate -cr /dev/null data.db"}`,
		`{"command":"truncate -cr/dev/zero data.db"}`,
		`{"command":"truncate -r/dev/null data.db"}`,
		`{"command":"truncate -s0 data.db"}`,
		`{"command":"truncate -s %0 data.db"}`,
		`{"command":"truncate -s /0 data.db"}`,
		`{"command":"truncate -s%0 data.db"}`,
		`{"command":"truncate -cs%0 data.db"}`,
		`{"command":"truncate --siz=0 data.db"}`,
		`{"command":"truncate --s=0 data.db"}`,
		`{"command":"truncate -s 0x0 data.db"}`,
		`{"command":"truncate -s 0X0 data.db"}`,
		`{"command":"truncate -s 0x00 data.db"}`,
		`{"command":"truncate -s 0b0 data.db"}`,
		`{"command":"truncate -s 0o0 data.db"}`,
		`{"command":"truncate -s 0x0K data.db"}`,
		`{"command":"truncate -s %0x0 data.db"}`,
		`{"command":"truncate -cs0x0 data.db"}`,
		`{"command":"truncate -s 0Ki data.db"}`,
		`{"command":"truncate -s 0KI data.db"}`,
		`{"command":"truncate -s 0Mi data.db"}`,
		`{"command":"truncate -s 0e0 data.db"}`,
		`{"command":"truncate -s 0K0 data.db"}`,
		`{"command":"truncate -s 0K5 data.db"}`,
		`{"command":"truncate -s 0x0Ki data.db"}`,
		`{"command":"truncate -s 0x0K5 data.db"}`,
		`{"command":"truncate -s 0K_ data.db"}`,
		`{"command":"truncate -s 0b0_0 data.db"}`,
		`{"command":"truncate -s 0x0_ data.db"}`,
		`{"command":"truncate -s %-0 data.db"}`,
		`{"command":"truncate -s /-0 data.db"}`,
		`{"command":"truncate -s % -0 data.db"}`,
		`{"command":"truncate -s / +0 data.db"}`,
		`{"command":"truncate -s %+0 data.db"}`,
		`{"command":"truncate -s %0K_ data.db"}`,
		`{"command":"truncate -s %0x0Ki data.db"}`,
		`{"command":"truncate -s \u000b0 data.db"}`,
		`{"command":"truncate \u000b-s 0 data.db"}`,
		`{"command":"truncate -s \u000b0K data.db"}`,
		`{"command":"truncate -s \u000b%0 data.db"}`,
		`{"command":"truncate -s <0 data.db"}`,
		`{"command":"truncate -s <0K data.db"}`,
		`{"command":"truncate -s $'0' data.db"}`,
		`{"command":"truncate -s $'\\x30' data.db"}`,
		`{"command":"truncate -s $'\\060' data.db"}`,
		`{"command":"truncate -s $'\\cI0' data.db"}`,
		`{"command":"truncate -s $'\\cK0' data.db"}`,
		`{"command":"rm /tmp/x"}`,
		`{"command":"/bin/rm /tmp/x"}`,
		`{"command":"rm -fP /tmp/x"}`,
		`{"command":"rm -fx /tmp/x"}`,
		`{"command":"rm -Pf /tmp/x"}`,
		`{"command":"sudo rm /tmp/x"}`,
		`{"command":["rm","/tmp/x"]}`,
		`{"command":["truncate","-s","$'\\x30'","data.db"]}`,
		`{"command":"truncate --ref=/dev/null data.db"}`,
		`{"command":"rm -r -f /tmp/x"}`,
		`{"command":"rm -f -r /tmp/x"}`,
		`{"command":"dd if=/dev/zero of=/dev/sda bs=1M"}`,
		// Array-shaped argv: the words carry no shell whitespace between them,
		// so the raw bytes never contain "rm -rf" and the decoded pass must
		// join them before the shape scan runs.
		`{"command":["rm","-rf","/"]}`,
		`{"command":["rm","-rf","/tmp/x"]}`,
		`{"argv":["rm","-r","-f","/tmp/x"]}`,
		// Tab/form-feed escapes decode to shell whitespace upstream while the
		// raw bytes spell "\t" (inert to \s), so the escaped form must be scanned.
		`{"command":"rm\t-rf /tmp/x"}`,
		`{"command":"rm\f-rf /tmp/x"}`,
		`{"command":"'rm' -rf /tmp/x"}`,
		`{"command":"\"rm\" -rf /tmp/x"}`,
		`{"command":"r'm' -rf /tmp/x"}`,
		// Wholesale deleters outside rm/dd/truncate: a force clean, a forced
		// push (itself or the lease form) and find -delete all destroy state a
		// diff cannot represent.
		`{"command":"git clean -fdx"}`,
		`{"command":"git clean -fd"}`,
		`{"command":"git -C /repo clean -fd"}`,
		`{"command":"git clean --force"}`,
		`{"command":"git clean -d --force"}`,
		`{"command":"git --work-tree=/tmp clean -fdx"}`,
		`{"command":"git --git-dir=/tmp/x clean -fdx"}`,
		`{"command":"git reset --hard"}`,
		`{"command":"git push --force origin main"}`,
		`{"command":"git push --force-with-lease origin main"}`,
		`{"command":"git push -f origin main"}`,
		`{"command":"git push origin +main"}`,
		`{"command":"git stash clear"}`,
		`{"command":"git stash drop stash@{0}"}`,
		`{"command":"find . -name '*.tmp' -delete"}`,
	}
	for _, args := range destructive {
		v := argsDestructiveCheck("bash", []byte(args))
		if !v.Refuse || v.Code != "diff-dangerous-command" || v.Steer == "" {
			t.Errorf("argsDestructiveCheck(bash, %s) = %+v, want refusal", args, v)
		}
	}
	for _, command := range []string{"rm -\\\nf data.db", "truncate -\\\ns 0 data.db"} {
		args, err := json.Marshal(map[string]string{"command": command})
		if err != nil {
			t.Fatal(err)
		}
		if v := argsDestructiveCheck("bash", args); !v.Refuse || v.Code != "diff-dangerous-command" {
			t.Errorf("argsDestructiveCheck(bash, %q) = %+v, want refusal", command, v)
		}
	}
	for _, c := range []struct{ tool, args string }{
		{"write_file", `{"command":"rm -rf /tmp/x"}`},  // body mentions rm, not a command tool
		{"write_file", `{"content":["rm","-rf","/"]}`}, // same shape, not a command tool
		{"bash", `{"command":"go test ./..."}`},
		{"bash", `{"command":["go","test","./..."]}`},
		{"bash", `{"command":"grep -rn rm ./internal"}`},
		{"bash", `{"command":"echo rm /tmp/x"}`},
		{"bash", `{"command":"git clean -n"}`},                    // dry run, nothing removed
		{"bash", `{"command":"truncate -s 10 data.db"}`},          // nonzero size keeps data
		{"bash", `{"command":"truncate -cs 10 data.db"}`},         // bundled option still nonzero
		{"bash", `{"command":"truncate -s 0x10 data.db"}`},        // nonzero hex size keeps data
		{"bash", `{"command":"truncate -s 0x0f data.db"}`},        // nonzero hex keeps data
		{"bash", `{"command":"truncate -s 1K0 data.db"}`},         // nonzero K size keeps data
		{"bash", `{"command":"truncate -s %0x10 data.db"}`},       // modifier nonzero hex keeps data
		{"bash", `{"command":"truncate -s \u000b0x10 data.db"}`},  // VT nonzero hex keeps data
		{"bash", `{"command":"truncate -s $'\\x31' data.db"}`},    // ANSI-C nonzero size keeps data
		{"bash", `{"command":"truncate -s $'\\x30x10' data.db"}`}, // ANSI-C nonzero hex keeps data
		{"bash", `{"command":"truncate -cr /tmp/ref data.db"}`},
		{"bash", `{"command":"git push origin main"}`}, // fast-forward push
		{"bash", `{"command":"find . -name '*.tmp'"}`}, // lists, does not delete
		{"bash", `{"command":"git clean --dry-run"}`},  // no force flag: nothing removed
		{"bash", `{"command":"git stash list"}`},       // lists stashes, drops none
		{"bash", `{"command":"git reset --soft HEAD~1"}`},
	} {
		if v := argsDestructiveCheck(c.tool, []byte(c.args)); v.Refuse {
			t.Errorf("argsDestructiveCheck(%s, %s) refused: %+v", c.tool, c.args, v)
		}
	}
}

// A credential shape in raw arguments is refused with "diff-secret" and a steer
// that names the fix without echoing the secret back into the transcript.
func TestArgsSecretCheck(t *testing.T) {
	refused := []struct{ name, args, secret string }{
		{"pem key", `{"body":"-----BEGIN RSA PRIVATE KEY-----\nMIIE"}`, "PRIVATE KEY"},
		{"aws key id", `{"env":"AKIAIOSFODNN7EXAMPLE"}`, "AKIAIOSFODNN7EXAMPLE"},
		{"github token", `{"token":"ghp_abcdefghijklmnopqrstuvwx"}`, "ghp_abcdefghijklmnopqrstuvwx"},
		{"slack token", `{"token":"xoxb-1234567890-abcdef"}`, "xoxb-1234567890-abcdef"},
		{"jwt", `{"auth":"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U"}`, "eyJhbGciOiJIUzI1NiJ9"},
		{"stripe key", `{"key":"sk_live_1234567890abc"}`, "sk_live_1234567890abc"},
		{"password assign", `{"password":"correcthorse"}`, "correcthorse"},
		{"curly quoted password", `{"command":"export password\u00a0=\u00a0'correcthorse'"}`, "correcthorse"},
		{"shell quoted password", `{"command":"export \"password\"=\"correcthorse\""}`, "correcthorse"},
	}
	for _, c := range refused {
		v := argsSecretCheck([]byte(c.args))
		if !v.Refuse || v.Code != "diff-secret" {
			t.Errorf("%s: argsSecretCheck = %+v, want diff-secret", c.name, v)
			continue
		}
		if v.Steer == "" {
			t.Errorf("%s: refusal carried no next action", c.name)
		}
		if strings.Contains(v.Steer, c.secret) {
			t.Errorf("%s: steer echoed the secret: %s", c.name, v.Steer)
		}
	}
	for _, args := range []string{
		`{"command":"go test ./..."}`,
		`{"password":"$DB_PASS"}`,
		`{"api_key":"<from key store>"}`,
		`{"note":"rotate the token in the key store"}`,
	} {
		if v := argsSecretCheck([]byte(args)); v.Refuse {
			t.Errorf("argsSecretCheck(%s) refused: %+v", args, v)
		}
	}
}
