package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestR1CoreAuditTailKeepsLineAtExactWindowBoundary(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, routerDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	const lineLen = 64
	const tailBytes = 1 << 20
	lines := tailBytes/lineLen + 5
	var b strings.Builder
	for i := 0; i < lines; i++ {
		line := fmt.Sprintf(`{"ts":"%d","event":"call","pad":"`, i)
		pad := lineLen - 1 - len(line) - 2
		if pad < 0 {
			t.Fatalf("fixture line too long: %d", len(line))
		}
		line += strings.Repeat("x", pad) + `"}`
		if len(line) != lineLen-1 {
			t.Fatalf("line length = %d, want %d", len(line), lineLen-1)
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	raw := b.String()
	if len(raw) <= tailBytes || (len(raw)-tailBytes)%lineLen != 0 {
		t.Fatalf("fixture %d bytes does not put the window on a line boundary", len(raw))
	}
	path := filepath.Join(dir, routerAuditName)
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}

	rows, err := auditLogRowsTail(20000)
	if err != nil {
		t.Fatal(err)
	}
	if want := tailBytes / lineLen; len(rows) != want {
		t.Fatalf("rows = %d, want %d complete lines in the tail window", len(rows), want)
	}
	if rows[0].TS != fmt.Sprint(lines-1) {
		t.Fatalf("newest ts = %q, want %d", rows[0].TS, lines-1)
	}
	if got, want := rows[len(rows)-1].TS, fmt.Sprint((len(raw)-tailBytes)/lineLen); got != want {
		t.Fatalf("oldest kept ts = %q, want %q (first whole line at boundary)", got, want)
	}
}
