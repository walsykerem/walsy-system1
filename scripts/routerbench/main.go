// Command routerbench scores offline routing cases read as newline-delimited
// JSON on stdin. Each case carries the expected first tool calls and the calls
// the router produced; nothing here performs I/O beyond stdin/stdout.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
)

const topK = 5

type testCase struct {
	ID   string   `json:"id"`
	Want []string `json:"want"`
	Got  []string `json:"got"`
}

type report struct {
	Cases    int     `json:"cases"`
	Accuracy float64 `json:"accuracy"`
}

// Score returns first-5 tool-call accuracy. A call matches only when name and
// order agree; an empty want or got scores zero. Missing calls count as wrong.
func Score(got, want []string) float64 {
	if len(got) == 0 || len(want) == 0 {
		return 0
	}
	n := len(want)
	if n > topK {
		n = topK
	}
	hits := 0
	for i := 0; i < n; i++ {
		if i < len(got) && got[i] == want[i] {
			hits++
		}
	}
	return float64(hits) / float64(n)
}

func run(r io.Reader, w io.Writer) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	var total float64
	cases := 0
	for line := 1; sc.Scan(); line++ {
		raw := bytes.TrimSpace(sc.Bytes())
		if len(raw) == 0 {
			continue
		}
		if raw[0] != '{' {
			return fmt.Errorf("line %d: case must be a JSON object", line)
		}
		var c testCase
		if err := json.Unmarshal(raw, &c); err != nil {
			return fmt.Errorf("line %d: %w", line, err)
		}
		total += Score(c.Got, c.Want)
		cases++
	}
	if err := sc.Err(); err != nil {
		return err
	}
	if cases > 0 {
		total /= float64(cases)
	}
	return json.NewEncoder(w).Encode(report{Cases: cases, Accuracy: total})
}

func main() {
	if err := run(os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "routerbench:", err)
		os.Exit(1)
	}
}
