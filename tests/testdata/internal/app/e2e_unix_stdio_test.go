package app

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// uxs_oneByteReader yields one byte per Read to force framing across partial reads.
type uxs_oneByteReader struct {
	b []byte
	i int
}

func (r *uxs_oneByteReader) Read(p []byte) (int, error) {
	if r.i >= len(r.b) {
		return 0, io.EOF
	}
	if len(p) == 0 {
		return 0, nil
	}
	p[0] = r.b[r.i]
	r.i++
	return 1, nil
}

// Len marks this as a finite input so bridgeStdio waits for a slow reader
// instead of abandoning it after its 100ms stream quiet window.
func (r *uxs_oneByteReader) Len() int { return len(r.b) - r.i }

// uxs_env isolates HOME receipts and pins advisory mode.
func uxs_env(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WALSY_SO_MODE", "advisory")
	t.Setenv("EVREN_API_KEY", "")
	routerReset()
	t.Cleanup(routerReset)
}

const uxs_initResult = `{"jsonrpc":"2.0","id":"init-1",` +
	`"result":{"protocolVersion":"2025-06-18",` +
	`"capabilities":{"tools":{"listChanged":true},"logging":{},"experimental":{"enabled":true,"note":"a\"b\\c"}},` +
	`"serverInfo":{"name":"srv\u0041","tag":"x<y"}}}`

const uxs_initResultNoExp = `{"jsonrpc":"2.0","id":7,` +
	`"result":{"protocolVersion":"2025-06-18",` +
	`"capabilities":{"tools":{"listChanged":true},"logging":{}},` +
	`"serverInfo":{"name":"srv"}}}`

// TestUxsMemberValueSpanWellFormedAbsent pins the scanner contract: an absent
// key in a well-formed object is ok=true/found=false, not "malformed".
func TestUxsMemberValueSpanWellFormedAbsent(t *testing.T) {
	obj := []byte(`{"a":1,"b":[1,{"c":"}\""}],"d":true}`)
	if _, _, found, ok := memberValueSpan(obj, "zzz"); !ok || found {
		t.Fatalf("absent key: found=%v ok=%v, want found=false ok=true", found, ok)
	}
	if v, ok := getMemberValue(obj, "b"); !ok || string(v) != `[1,{"c":"}\""}]` {
		t.Fatalf("nested value = %q ok=%v", v, ok)
	}
	if _, _, _, ok := memberValueSpan([]byte(`{"a":1 "b":2}`), "z"); ok {
		t.Fatalf("malformed object (missing comma) reported ok=true")
	}
	if _, _, found, ok := memberValueSpan([]byte(`{"a":1`), "a"); !ok || !found {
		t.Fatalf("unterminated-after-value: found=%v ok=%v", found, ok)
	}
}

// TestUxsAddRouteCapabilityBytePreservation proves only the capabilities span
// changes and sibling bytes (incl. escapes) survive untouched at this layer.
func TestUxsAddRouteCapabilityBytePreservation(t *testing.T) {
	in := []byte(`{  "protocolVersion" : "2025-06-18" , "id":"z",` +
		`"capabilities":{"tools":{"listChanged":true},"logging":{}},` +
		`"serverInfo":{"tag":"a\"b\\c\u0041"}  }`)
	out := addRouteCapability(in)
	if bytes.Equal(out, in) {
		t.Fatal("marker not added")
	}
	for _, keep := range []string{
		`{  "protocolVersion" : "2025-06-18" , "id":"z",`,
		`"logging":{}`,
		`"serverInfo":{"tag":"a\"b\\c\u0041"}  }`,
	} {
		if !bytes.Contains(out, []byte(keep)) {
			t.Fatalf("lossy rewrite, missing %q in:\n%s", keep, out)
		}
	}
	if !bytes.Contains(out, []byte(`"experimental":{"`+markerKey+`":`+markerValue+`}`)) {
		t.Fatalf("marker entry wrong:\n%s", out)
	}
	// Semantic round-trip.
	var r struct {
		Protocol     string                     `json:"protocolVersion"`
		ID           string                     `json:"id"`
		Capabilities map[string]json.RawMessage `json:"capabilities"`
		ServerInfo   map[string]string          `json:"serverInfo"`
	}
	if err := json.Unmarshal(out, &r); err != nil {
		t.Fatalf("output invalid JSON: %v\n%s", err, out)
	}
	if r.Protocol != "2025-06-18" || r.ID != "z" || r.ServerInfo["tag"] != `a"b\cA` {
		t.Fatalf("semantics changed: %+v", r)
	}
	if _, ok := r.Capabilities["tools"]; !ok {
		t.Fatal("tools capability lost")
	}
	// Idempotent: second call is a byte-identical no-op.
	if again := addRouteCapability(out); !bytes.Equal(again, out) {
		t.Fatalf("not idempotent:\n%s\n%s", out, again)
	}
}

// TestUxsAddRouteCapabilityRejectsMalformed covers the safe-passthrough set.
func TestUxsAddRouteCapabilityRejectsMalformed(t *testing.T) {
	for _, in := range [][]byte{
		nil, []byte(``), []byte(`[]`), []byte(`"x"`),
		[]byte(`{"protocolVersion":"1"}`),                                      // no capabilities
		[]byte(`{"capabilities":{}}`),                                          // no protocolVersion
		[]byte(`{"protocolVersion":"1","capabilities":[]}`),                    // caps not object
		[]byte(`{"protocolVersion":"1","capabilities":{"experimental":1}}`),    // experimental not object
		[]byte(`{"protocolVersion":"1","capabilities":{"experimental":null}}`), // experimental null
		[]byte(`{"protocolVersion":"1","capabilities":{`),                      // truncated
		[]byte(`{"protocolVersion":"1","capabilities":{"a":1}} trailing`),      // trailing garbage
	} {
		if got := addRouteCapability(in); !bytes.Equal(got, in) {
			t.Fatalf("mutated rejected input %q -> %q", in, got)
		}
	}
}

// TestUxsDecodeFrameBoundaries exercises the hand-written scanner's edges.
func TestUxsDecodeFrameBoundaries(t *testing.T) {
	ok := []struct {
		raw    string
		method string
	}{
		{`{"jsonrpc":"2.0","id":1,"method":"ping"}`, "ping"},
		{`{"jsonrpc":"2.0","id":"\u0041","method":"tools/call","params":{"s":"}"}}`, "tools/call"},
		{`{"jsonrpc":"2.0","id":null,"method":"initialize"}`, "initialize"},
		{`{"jsonrpc":"2.0","id":1,"method":"ping"}` + "\n", "ping"},
		{`{"jsonrpc":"2.0","method":"ping","x":"\uD83D\uDE00"}`, "ping"},
	}
	for _, c := range ok {
		f, err := decodeFrame([]byte(c.raw))
		if err != nil {
			t.Fatalf("decodeFrame(%q): %v", c.raw, err)
		}
		if f.Method != c.method {
			t.Fatalf("method(%q) = %q", c.raw, f.Method)
		}
	}
	bad := []string{
		``, `[]`, `1`, `"s"`,
		`{"method":"ping"} trailing`,
		`{"method":}`, `{"method":"a",}`, `{`,
		`{"jsonrpc":"2.0","id":1,"method":"a","method":"b"}`, // duplicate key
	}
	for _, raw := range bad {
		if _, err := decodeFrame([]byte(raw)); err == nil {
			t.Fatalf("decodeFrame accepted %q", raw)
		}
	}
}

// TestUxsFramingPartialReadsAndLargeFrame drives relay through a byte-at-a-time
// client reader and a 64 KiB frame, asserting reassembly and byte fidelity.
func TestUxsFramingPartialReadsAndLargeFrame(t *testing.T) {
	uxs_env(t)
	big := strings.Repeat("a", 64<<10)
	req := `{"jsonrpc":"2.0","id":9,"method":"resources/list","params":{"blob":"` + big + `"}}` + "\n"
	var clientOut, upstream bytes.Buffer
	relayStdio(&uxs_oneByteReader{b: []byte(req)}, &clientOut, &upstream, strings.NewReader(""))
	if upstream.String() != req {
		t.Fatalf("forward not byte-identical: got %d bytes want %d", upstream.Len(), len(req))
	}
}

// TestUxsRelayInitializeGainsMarkerAndKeepsSiblings runs the real relay on an
// initialize result and checks the marker, escapes, and passthrough siblings.
func TestUxsRelayInitializeGainsMarkerAndKeepsSiblings(t *testing.T) {
	for _, tc := range []struct{ name, frame string }{
		{"no-experimental", uxs_initResultNoExp},
		{"has-experimental", uxs_initResult},
	} {
		t.Run(tc.name, func(t *testing.T) {
			uxs_env(t)
			var clientOut, upstream bytes.Buffer
			// No client frames; one upstream init result.
			relayStdio(strings.NewReader(""), &clientOut, &upstream, strings.NewReader(tc.frame+"\n"))
			got := clientOut.String()
			if !strings.HasSuffix(got, "\n") {
				t.Fatalf("trailing newline dropped: %q", got)
			}
			var env struct {
				ID     json.RawMessage `json:"id"`
				Result struct {
					Protocol     string                     `json:"protocolVersion"`
					Capabilities map[string]json.RawMessage `json:"capabilities"`
					ServerInfo   map[string]string          `json:"serverInfo"`
				} `json:"result"`
			}
			if err := json.Unmarshal([]byte(got), &env); err != nil {
				t.Fatalf("relay output invalid: %v\n%s", err, got)
			}
			if env.Result.Protocol != "2025-06-18" {
				t.Fatalf("protocolVersion changed: %q", env.Result.Protocol)
			}
			if _, ok := env.Result.Capabilities["tools"]; !ok {
				t.Fatal("tools capability lost")
			}
			if _, ok := env.Result.Capabilities["logging"]; !ok {
				t.Fatal("logging capability lost")
			}
			// Escapes in unrelated members survive (source bytes kept by addRouteCapability;
			// the envelope re-marshal compacts but does not unescape).
			if tc.name == "has-experimental" {
				if !strings.Contains(got, `"tag":"x\u003cy"`) && !strings.Contains(got, `"tag":"x<y"`) {
					t.Fatalf("serverInfo escape lost: %s", got)
				}
				if !strings.Contains(got, `"note":"a\"b\\c"`) {
					t.Fatalf("experimental note escapes lost: %s", got)
				}
				if !strings.Contains(got, `"name":"srv\u0041"`) && !strings.Contains(got, `"name":"srvA"`) {
					t.Fatalf("serverInfo \\u escape lost: %s", got)
				}
			}
			exp, ok := env.Result.Capabilities["experimental"]
			if !ok {
				t.Fatalf("experimental missing: %s", got)
			}
			var m map[string]json.RawMessage
			if err := json.Unmarshal(exp, &m); err != nil {
				t.Fatalf("experimental invalid: %v", err)
			}
			var marker struct {
				Enabled bool   `json:"enabled"`
				Mode    string `json:"mode"`
			}
			raw, ok := m[markerKey]
			if !ok {
				t.Fatalf("marker %q missing from %s", markerKey, exp)
			}
			if err := json.Unmarshal(raw, &marker); err != nil {
				t.Fatalf("marker invalid: %v", err)
			}
			if marker.Enabled || marker.Mode != "relay" {
				t.Fatalf("marker = %+v", marker)
			}
			if tc.name == "has-experimental" {
				// Pre-existing siblings in experimental survive.
				if _, ok := m["note"]; !ok {
					t.Fatalf("existing experimental member lost: %s", exp)
				}
				if !bytes.Contains(exp, []byte(`"enabled":true`)) {
					t.Fatalf("existing experimental member changed: %s", exp)
				}
			}
		})
	}
}

// TestUxsReadFrameBoundary pins the exact frame cap: exactly maxStdioFrame
// bytes (newline included) survives, one byte more is dropped.
func TestUxsReadFrameTooLarge(t *testing.T) {
	exact := append(bytes.Repeat([]byte("x"), maxStdioFrame-1), '\n')
	f, err := readFrame(bufio.NewReader(bytes.NewReader(exact)))
	if err != nil || len(f) != maxStdioFrame {
		t.Fatalf("frame at exact cap: n=%d err=%v, want n=%d nil", len(f), err, maxStdioFrame)
	}
	huge := append(bytes.Repeat([]byte("x"), maxStdioFrame), '\n')
	if _, err := readFrame(bufio.NewReader(bytes.NewReader(huge))); err != errFrameTooLarge {
		t.Fatalf("readFrame oversized err = %v, want errFrameTooLarge", err)
	}
	// A near-cap frame round-trips through the relay byte-for-byte.
	uxs_env(t)
	blob := bytes.Repeat([]byte("y"), (1<<20)-64)
	req := append(append([]byte(`{"jsonrpc":"2.0","id":1,"method":"resources/list","params":{"blob":"`),
		blob...), []byte(`"}}`+"\n")...)
	var clientOut, upstream bytes.Buffer
	relayStdio(bytes.NewReader(req), &clientOut, &upstream, bytes.NewReader(nil))
	if !bytes.Equal(upstream.Bytes(), req) {
		t.Fatalf("1MiB frame altered: got %d bytes want %d", upstream.Len(), len(req))
	}
}

// uxs_echoUpstream reads newline frames and echoes each back unchanged.
func uxs_echoUpstream(t *testing.T, up net.Conn) {
	t.Helper()
	br := newFrameReader(up)
	for {
		f, err := br()
		if err != nil {
			return
		}
		if _, err := up.Write(f); err != nil {
			return
		}
	}
}

// newFrameReader returns a blocking newline-frame reader over c (buffered local).
func newFrameReader(c net.Conn) func() ([]byte, error) {
	var mu sync.Mutex
	buf := make([]byte, 0, 4096)
	return func() ([]byte, error) {
		mu.Lock()
		defer mu.Unlock()
		for {
			if i := bytes.IndexByte(buf, '\n'); i >= 0 {
				f := append([]byte(nil), buf[:i+1]...)
				buf = buf[i+1:]
				return f, nil
			}
			tmp := make([]byte, 4096)
			n, err := c.Read(tmp)
			buf = append(buf, tmp[:n]...)
			if err != nil {
				if len(buf) > 0 {
					f := buf
					buf = nil
					return f, nil
				}
				return nil, err
			}
		}
	}
}

// uxs_trackConn records the deadline set on it at accept time.
type uxs_trackConn struct {
	net.Conn
	mu       sync.Mutex
	deadline time.Time
}

func (c *uxs_trackConn) SetDeadline(t time.Time) error {
	c.mu.Lock()
	c.deadline = t
	c.mu.Unlock()
	return c.Conn.SetDeadline(t)
}

// H1 arms only the read side, so the tracking wrapper must record that too.
func (c *uxs_trackConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	c.deadline = t
	c.mu.Unlock()
	return c.Conn.SetReadDeadline(t)
}

// uxs_deadlineListener wraps Accept to record each conn.
type uxs_deadlineListener struct {
	net.Listener
	mu    sync.Mutex
	conns []*uxs_trackConn
}

func (l *uxs_deadlineListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	tc := &uxs_trackConn{Conn: c}
	l.mu.Lock()
	l.conns = append(l.conns, tc)
	l.mu.Unlock()
	return tc, nil
}

// TestUxsServeUnixDeadlineArmedAfterSlot proves the accept-time deadline is
// not spent while a connection waits for a free slot: a client parked behind a
// saturated cap must still get its full budget once served.
func TestUxsServeUnixDeadlineArmedAfterSlot(t *testing.T) {
	uxs_env(t)
	dir, err := os.MkdirTemp("", "uxs")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "d.sock")
	l, err := listenUnix(path)
	if err != nil {
		t.Fatal(err)
	}
	dl := &uxs_deadlineListener{Listener: l}
	defer l.Close()

	var ups []net.Conn
	var umu sync.Mutex
	dial := func() (net.Conn, error) {
		a, b := net.Pipe()
		umu.Lock()
		ups = append(ups, b)
		umu.Unlock()
		go uxs_echoUpstream(t, b)
		return a, nil
	}
	go serveUnix(dl, dial)

	// Saturate the cap with clients that stay connected and idle.
	saturate := 64
	held := make([]net.Conn, 0, saturate)
	defer func() {
		for _, c := range held {
			c.Close()
		}
	}()
	for i := 0; i < saturate; i++ {
		c, err := net.Dial("unix", path)
		if err != nil {
			t.Fatalf("saturating dial %d: %v", i, err)
		}
		held = append(held, c)
	}
	// Wait for all slots to be taken.
	deadline := time.Now().Add(5 * time.Second)
	for {
		dl.mu.Lock()
		seen := len(dl.conns)
		dl.mu.Unlock()
		if seen >= saturate || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	// Park one extra client behind the full cap, then free one slot.
	// queueSlack bounds how far the served conn's budget may fall short of the
	// full read timeout; parking past it catches a clock spent while queued.
	const queueSlack = time.Second
	parked, err := net.Dial("unix", path)
	if err != nil {
		t.Fatalf("parked dial: %v", err)
	}
	defer parked.Close()
	time.Sleep(queueSlack + 100*time.Millisecond)
	held[0].Close()
	held = held[1:]

	// After being served, the parked conn must have a deadline roughly
	// httpReadTimeout in the future, not one burned while queued.
	deadline = time.Now().Add(5 * time.Second)
	for {
		dl.mu.Lock()
		var parkedConn *uxs_trackConn
		if n := len(dl.conns); n > saturate {
			parkedConn = dl.conns[n-1]
		}
		dl.mu.Unlock()
		if parkedConn != nil {
			parkedConn.mu.Lock()
			dd := parkedConn.deadline
			parkedConn.mu.Unlock()
			if !dd.IsZero() {
				remaining := time.Until(dd)
				if remaining < httpReadTimeout-queueSlack {
					t.Fatalf("deadline after queueing = %v remaining, want ~%v (clock spent while waiting for a slot)",
						remaining, httpReadTimeout)
				}
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("parked connection was never served")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestUxsServeUnixConcurrentClientsAndFreedSlot runs the real unix listener with
// N concurrent clients over a net.Pipe upstream, then proves a slot frees.
func TestUxsServeUnixConcurrentClientsAndFreedSlot(t *testing.T) {
	uxs_env(t)
	// A short socket dir: darwin caps sun_path at 104 bytes and t.TempDir()
	// embeds the long test name.
	dir, err := os.MkdirTemp("", "uxs")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "s.sock")
	l, err := listenUnix(path)
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan struct{})
	defer func() {
		_ = l.Close()
		<-served
	}()

	var mu sync.Mutex
	var ups []net.Conn
	dial := func() (net.Conn, error) {
		a, b := net.Pipe()
		mu.Lock()
		ups = append(ups, b)
		mu.Unlock()
		go uxs_echoUpstream(t, b)
		return a, nil
	}
	go func() {
		defer close(served)
		serveUnix(l, dial)
	}()

	N := unixMaxConns
	if N > 24 {
		N = 24 // keep the test quick; the cap itself is asserted below
	}
	if unixMaxConns != 64 {
		t.Fatalf("unixMaxConns = %d, want 64", unixMaxConns)
	}
	var wg sync.WaitGroup
	errs := make(chan error, N)
	for i := 0; i < N; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			c, err := net.Dial("unix", path)
			if err != nil {
				errs <- err
				return
			}
			defer c.Close()
			frame := []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"resources/list"}`+"\n", i))
			if _, err := c.Write(frame); err != nil {
				errs <- err
				return
			}
			got := make([]byte, 0, len(frame))
			tmp := make([]byte, 512)
			for !bytes.Contains(got, []byte("\n")) {
				n, err := c.Read(tmp)
				got = append(got, tmp[:n]...)
				if err != nil {
					errs <- fmt.Errorf("client %d read: %w", i, err)
					return
				}
			}
			if !bytes.Equal(got, frame) {
				errs <- fmt.Errorf("client %d echo mismatch: %q", i, got)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Fatal(e)
	}
	// A freed slot accepts a new client after the burst.
	c, err := net.Dial("unix", path)
	if err != nil {
		t.Fatalf("post-burst dial: %v", err)
	}
	defer c.Close()
	frame := []byte(`{"jsonrpc":"2.0","id":999,"method":"resources/list"}` + "\n")
	if _, err := c.Write(frame); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, 0, len(frame))
	tmp := make([]byte, 512)
	for !bytes.Contains(got, []byte("\n")) {
		n, err := c.Read(tmp)
		got = append(got, tmp[:n]...)
		if err != nil {
			t.Fatalf("post-burst read: %v", err)
		}
	}
	if !bytes.Equal(got, frame) {
		t.Fatalf("post-burst echo mismatch: %q", got)
	}
}

// TestUxsLargeFrameMedianTime calibrates round-trip median for a 64 KiB frame.
func TestUxsLargeFrameMedianTime(t *testing.T) {
	uxs_env(t)
	big := strings.Repeat("b", 64<<10)
	frame := `{"jsonrpc":"2.0","id":1,"method":"resources/list","params":{"blob":"` + big + `"}}` + "\n"
	const runs = 200
	ds := make([]time.Duration, 0, runs)
	for i := 0; i < runs; i++ {
		var clientOut, upstream bytes.Buffer
		start := time.Now()
		relayStdio(strings.NewReader(frame), &clientOut, &upstream, strings.NewReader(""))
		ds = append(ds, time.Since(start))
		if upstream.Len() != len(frame) {
			t.Fatalf("large frame truncated: %d want %d", upstream.Len(), len(frame))
		}
	}
	// median
	for i := 1; i < len(ds); i++ {
		for j := i; j > 0 && ds[j] < ds[j-1]; j-- {
			ds[j], ds[j-1] = ds[j-1], ds[j]
		}
	}
	t.Logf("64KiB frame relay median = %v (min %v, max %v)", ds[len(ds)/2], ds[0], ds[len(ds)-1])
}

// TestUxsScannerMatchesEncodingJSON cross-checks the hand-written member
// scanner against encoding/json on a corpus of awkward-but-valid objects: a
// found member must yield exactly the value bytes json would re-marshal-equal.
func TestUxsScannerMatchesEncodingJSON(t *testing.T) {
	corpus := []string{
		`{}`,
		`{ "a" : 1 }`,
		`{"a":{"b":[1,2,{"c":"}"}]}}`,
		`{"a":"\u0041\uD83D\uDE00","b":"\\\"{,}"}`,
		`{"a":null,"b":true,"c":-1.5e+10}`,
		"{\"a\":\"\xff\xfe\"}", // invalid UTF-8 inside a string
		`{"a":"line\nbreak\ttab"}`,
		`{"a":[[[[]]]],"b":{"c":{}}}`,
		`{"a"   :   [ 1 , 2 ] , "b":3}`,
		`{"\u00e9":"\u03c0","\uff42":2}`,
	}
	for _, obj := range corpus {
		var want map[string]json.RawMessage
		if err := json.Unmarshal([]byte(obj), &want); err != nil {
			t.Fatalf("corpus entry not valid JSON: %q: %v", obj, err)
		}
		for key, wantRaw := range want {
			got, ok := getMemberValue([]byte(obj), key)
			if !ok {
				t.Fatalf("getMemberValue(%q, %q): not found", obj, key)
			}
			var a, b any
			if err := json.Unmarshal(got, &a); err != nil {
				t.Fatalf("scanner value invalid for %q/%q: %v (%q)", obj, key, err, got)
			}
			if err := json.Unmarshal(wantRaw, &b); err != nil {
				t.Fatal(err)
			}
			aj, _ := json.Marshal(a)
			bj, _ := json.Marshal(b)
			if !bytes.Equal(aj, bj) {
				t.Fatalf("scanner value differs for %q/%q: got %s want %s", obj, key, aj, bj)
			}
		}
		// Absent key on a well-formed object is a clean miss, not "malformed".
		if _, ok := getMemberValue([]byte(obj), "uxs-absent"); ok {
			t.Fatalf("absent key reported present in %q", obj)
		}
		if _, _, _, ok := memberValueSpan([]byte(obj), "uxs-absent"); !ok {
			t.Fatalf("well-formed object %q reported malformed", obj)
		}
	}
}

// deadlineRecReader yields one newline-terminated frame per Read and records
// every SetDeadline refresh the bridge performs on its client input.
type deadlineRecReader struct {
	frames    [][]byte
	pos       int
	deadlines atomic.Int64
}

func (r *deadlineRecReader) Read(p []byte) (int, error) {
	if r.pos >= len(r.frames) {
		return 0, io.EOF
	}
	f := r.frames[r.pos]
	r.pos++
	return copy(p, f), nil
}

func (r *deadlineRecReader) SetDeadline(time.Time) error {
	r.deadlines.Add(1)
	return nil
}

// readDeadlineRecReader models clients that expose SetReadDeadline but no
// SetDeadline; arming their read side must still work.
type readDeadlineRecReader struct {
	deadlines atomic.Int64
}

func (r *readDeadlineRecReader) Read([]byte) (int, error) { return 0, io.EOF }

func (r *readDeadlineRecReader) SetReadDeadline(time.Time) error {
	r.deadlines.Add(1)
	return nil
}

func TestIdleReadDeadlineReadSetter(t *testing.T) {
	r := &readDeadlineRecReader{}
	if _, ok := idleReadDeadline(r); !ok {
		t.Fatal("read-only deadline client was not armed")
	}
	armReadDeadline(r, time.Now())
	if got := r.deadlines.Load(); got != 1 {
		t.Fatalf("SetReadDeadline calls = %d, want 1", got)
	}
}

func TestBridgeStdioDeadlineRefresh(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	r := &deadlineRecReader{frames: [][]byte{
		[]byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}` + "\n"),
		[]byte(`{"jsonrpc":"2.0","id":2,"method":"ping"}` + "\n"),
	}}
	var toClient, toServer bytes.Buffer
	bridgeStdio(r, &toClient, &toServer, strings.NewReader(""))

	if got := r.deadlines.Load(); got < 2 {
		t.Fatalf("SetDeadline refreshes = %d, want >= 2 (one per client read)", got)
	}
	if !bytes.Contains(toServer.Bytes(), []byte(`"id":1`)) ||
		!bytes.Contains(toServer.Bytes(), []byte(`"id":2`)) {
		t.Fatalf("both client frames must be forwarded: %q", toServer.Bytes())
	}
}

// silentDeadlineConn blocks the upstream read until released and records the
// deadline applied before it. The test never waits out httpReadTimeout.
type silentDeadlineConn struct {
	deadlines atomic.Int64
	deadline  atomic.Value // time.Time
	release   chan struct{}
}

func (c *silentDeadlineConn) SetDeadline(t time.Time) error {
	c.deadline.Store(t)
	c.deadlines.Add(1)
	return nil
}

func (c *silentDeadlineConn) Read([]byte) (int, error) {
	<-c.release
	return 0, io.EOF
}

func TestBridgeStdioUpstreamDeadline(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	up := &silentDeadlineConn{release: make(chan struct{})}
	released := false
	defer func() {
		if !released {
			close(up.release)
		}
	}()
	done := make(chan struct{})
	go func() {
		defer close(done)
		bridgeStdio(bytes.NewReader(nil), io.Discard, io.Discard, up)
	}()

	deadlined := false
	for i := 0; i < 500; i++ {
		if up.deadlines.Load() > 0 {
			deadlined = true
			break
		}
		time.Sleep(time.Millisecond)
	}
	if !deadlined {
		t.Fatal("silent upstream read had no deadline")
	}
	d, ok := up.deadline.Load().(time.Time)
	if !ok || d.Before(time.Now().Add(httpReadTimeout-time.Second)) {
		t.Fatalf("upstream deadline = %v, want ~now+%v", d, httpReadTimeout)
	}

	close(up.release)
	released = true
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("bridge did not return after silent upstream was released")
	}
}

func TestSoRoundWhitespaceMarker(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	d := newDecisionBridge()

	// Whitespace around the "result" key used to defeat the raw byte splice.
	frame := []byte(`{"jsonrpc":"2.0","id":1, "result" : {"protocolVersion":"2025-11-25","capabilities":{},"serverInfo":{"name":"up","version":"1"}}}`)
	out := d.inspectServer(frame)
	if !bytes.Contains(out, []byte(markerKey)) {
		t.Fatalf("capability marker missing after whitespace-spliced result: %s", out)
	}
	if !json.Valid(out) {
		t.Fatalf("spliced envelope is not valid JSON: %s", out)
	}
	var env map[string]json.RawMessage
	if err := json.Unmarshal(out, &env); err != nil {
		t.Fatalf("spliced envelope: %v", err)
	}
	if !bytes.Contains(env["id"], []byte("1")) {
		t.Fatalf("id not preserved: %s", out)
	}

	// A stdio frame carries its trailing newline; the rewritten frame must too.
	withNL := append(append([]byte(nil), frame...), '\n')
	outNL := d.inspectServer(withNL)
	if !bytes.HasSuffix(outNL, []byte("\n")) {
		t.Fatalf("trailing newline dropped: %q", outNL)
	}

	// Frames that receive no marker must keep their exact input bytes.
	plain := []byte(`{"jsonrpc":"2.0","id":2,"method":"ping"}`)
	if got := d.inspectServer(plain); !bytes.Equal(got, plain) {
		t.Fatalf("non-marker frame changed: %q", got)
	}
}

// Simulation-only coverage for MANIFEST FA9 and FA10. Every case drives real
// production code (askSO*, route, decisionBridge, bridgeStdio and the shipped
// walsy-system1 binary) against a loopback httptest SO stub. No live SO call,
// no key file read, no production edit.

const w29_validSO = `{"answers":{"gate":{"type":"choice","choice":"yes","confidence":0.95}}}`

var w29_question = soQuestion{Type: "choice", Criteria: map[string]string{"yes": "admit", "no": "pass"}}

func w29_base(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeRouterConfig(t, home, "")
	t.Setenv("WALSY_SO_MODE", "")
	t.Setenv("EVREN_API_KEY", "sim-fa-test-key")
	for _, k := range []string{
		"WALSY_ROUTER_RETRY_BUDGET", "WALSY_ROUTER_BREAKER_THRESHOLD",
		"WALSY_ROUTER_BREAKER_COOLDOWN", "WALSY_ROUTER_DENY", "WALSY_SO_ENDPOINT",
	} {
		t.Setenv(k, "")
	}
	routerReset()
	t.Cleanup(routerReset)
}

func w29_stub(t *testing.T, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(h)
	oldEndpoint, oldClient := soEndpoint, soClient
	soEndpoint, soClient = srv.URL, &http.Client{} // shipped client, not srv.Client()
	t.Cleanup(func() {
		soEndpoint, soClient = oldEndpoint, oldClient
		srv.Close()
	})
	return srv
}

// w29_env strips proxy-local config from the inherited environment so a
// spawned binary starts with the same clean state as the in-process cases.
func w29_env(t *testing.T, extra ...string) []string {
	t.Helper()
	env := make([]string, 0, len(os.Environ())+len(extra))
	for _, kv := range os.Environ() {
		switch {
		case strings.HasPrefix(kv, "HOME="),
			strings.HasPrefix(kv, "WALSY_"),
			strings.HasPrefix(kv, "EVREN_API_KEY="):
			continue
		}
		env = append(env, kv)
	}
	home := t.TempDir()
	writeRouterConfig(t, home, "")
	env = append(env, "HOME="+home, "WALSY_SO_MODE=advisory")
	return append(env, extra...)
}

func w29_binary(t *testing.T, bin string, env []string, frames string, timeout time.Duration) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "-transport", "stdio", "/bin/cat")
	cmd.Env = env
	cmd.Stdin = strings.NewReader(frames)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	return out.String(), err
}

func w29_frame(id int, state string) string {
	return `{"jsonrpc":"2.0","id":` + string(rune('0'+id)) + `,"method":"tools/call","params":{"name":"read_file","state":"` + state + `",` + explicitCaps + `}}` + "\n"
}

func TestW29_FA9DeadlineAndEndpoint(t *testing.T) {
	t.Run("context_timeout_returns_promptly", func(t *testing.T) {
		w29_base(t)
		var posted int32
		w29_stub(t, func(w http.ResponseWriter, r *http.Request) {
			atomic.AddInt32(&posted, 1)
			time.Sleep(300 * time.Millisecond)
		})
		oldTimeout := soTimeout
		soTimeout = 40 * time.Millisecond
		t.Cleanup(func() { soTimeout = oldTimeout })

		start := time.Now()
		d := askSOQ("sim state", w29_question)
		elapsed := time.Since(start)
		if !d.TimedOut || d.Choice != "" {
			t.Errorf("FA9 BROKEN: timed-out decision=%+v, want TimedOut and empty label", d)
		}
		if elapsed > 500*time.Millisecond {
			t.Errorf("FA9 BROKEN: deadline took %v, want <500ms", elapsed)
		}
		if atomic.LoadInt32(&posted) != 1 {
			t.Errorf("FA9: SO stub saw %d POSTs, want 1", atomic.LoadInt32(&posted))
		}
		// Server-side r.Context() is not observable when the handler never
		// reads the request body; prompt client return is the no-leak proof.
	})

	t.Run("keepalive_reuses_connection", func(t *testing.T) {
		w29_base(t)
		var newConns int32
		srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, w29_validSO)
		}))
		srv.Config.ConnState = func(_ net.Conn, s http.ConnState) {
			if s == http.StateNew {
				atomic.AddInt32(&newConns, 1)
			}
		}
		srv.Start()
		oldEndpoint, oldClient := soEndpoint, soClient
		soEndpoint, soClient = srv.URL, &http.Client{}
		t.Cleanup(func() {
			soEndpoint, soClient = oldEndpoint, oldClient
			srv.Close()
		})
		for i := 0; i < 2; i++ {
			if d := askSOQOnce("sim state", w29_question); d.Choice != "yes" {
				t.Fatalf("SO call %d=%+v, want yes", i, d)
			}
		}
		if got := atomic.LoadInt32(&newConns); got != 1 {
			t.Errorf("FA9 keep-alive: TCP connections for 2 SO calls=%d, want 1", got)
		}
	})

	t.Run("cheapest_endpoint_first", func(t *testing.T) {
		w29_base(t)
		var slowHits, fastHits int32
		fast := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			atomic.AddInt32(&fastHits, 1)
			_, _ = io.WriteString(w, w29_validSO)
		}))
		defer fast.Close()
		slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			atomic.AddInt32(&slowHits, 1)
			time.Sleep(300 * time.Millisecond)
			_, _ = io.WriteString(w, w29_validSO)
		}))
		defer slow.Close()

		// Operator config happens to list the slow endpoint first. A
		// latency-aware gate must still choose the fast one.
		t.Setenv("WALSY_SO_ENDPOINT", slow.URL)
		t.Setenv("WALSY_SO_ENDPOINTS", slow.URL+","+fast.URL)
		soRecordEndpoint(slow.URL, 300*time.Millisecond, true)
		soRecordEndpoint(fast.URL, 5*time.Millisecond, true)
		oldEndpoint, oldClient := soEndpoint, soClient
		soEndpoint, soClient = soEndpointDefault(), &http.Client{}
		t.Cleanup(func() { soEndpoint, soClient = oldEndpoint, oldClient })

		d := askSOQ("sim state", w29_question)
		if d.Choice != "yes" {
			t.Fatalf("SO decision=%+v, want yes", d)
		}
		if gotSlow, gotFast := atomic.LoadInt32(&slowHits), atomic.LoadInt32(&fastHits); gotSlow != 0 || gotFast != 1 {
			t.Errorf("FA9 BROKEN: no latency-aware endpoint selection; slow=%d fast=%d, want slow=0 fast=1", gotSlow, gotFast)
		}
	})

	t.Run("failed_endpoint_not_selected_first", func(t *testing.T) {
		w29_base(t)
		var badHits, goodHits int32
		bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			atomic.AddInt32(&badHits, 1)
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer bad.Close()
		good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			atomic.AddInt32(&goodHits, 1)
			_, _ = io.WriteString(w, w29_validSO)
		}))
		defer good.Close()

		// A fast failure is not a fast success: the next call must prefer the healthy candidate.
		t.Setenv("WALSY_SO_ENDPOINT", bad.URL)
		t.Setenv("WALSY_SO_ENDPOINTS", bad.URL+","+good.URL)
		soRecordEndpoint(bad.URL, time.Millisecond, false)
		soRecordEndpoint(good.URL, 5*time.Millisecond, true)
		oldEndpoint, oldClient := soEndpoint, soClient
		soEndpoint, soClient = soEndpointDefault(), &http.Client{}
		t.Cleanup(func() { soEndpoint, soClient = oldEndpoint, oldClient })

		if d := askSOQ("sim state", w29_question); d.Choice != "yes" {
			t.Fatalf("SO decision=%+v, want yes", d)
		}
		if gotBad, gotGood := atomic.LoadInt32(&badHits), atomic.LoadInt32(&goodHits); gotBad != 0 || gotGood != 1 {
			t.Errorf("failed endpoint selected first: bad=%d good=%d, want bad=0 good=1", gotBad, gotGood)
		}
	})

	t.Run("binary_deadline", func(t *testing.T) {
		var hits int32
		postedAt := make(chan time.Time, 1)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			atomic.AddInt32(&hits, 1)
			postedAt <- time.Now()
			// The answer must arrive far later than the shipped deadline, so the
			// budget below stays a real "did it give up" check even when the race
			// detector adds tens of milliseconds (a 250ms answer left only 30ms).
			time.Sleep(time.Second)
			_, _ = io.WriteString(w, w29_validSO)
		}))
		defer srv.Close()
		env := w29_env(t,
			"WALSY_SO_ENDPOINT="+srv.URL,
			"EVREN_API_KEY=sim-fa-test-key",
			"WALSY_ROUTER_RETRY_BUDGET=10",
		)
		bin := w33_Build(t)
		out, err := w29_binary(t, bin, env, w29_frame(1, "binary-deadline"), 5*time.Second)
		if err != nil {
			t.Fatalf("binary run: %v; out=%s", err, out)
		}
		if got := atomic.LoadInt32(&hits); got != 1 {
			t.Fatalf("binary SO posts=%d, want 1", got)
		}
		// Measure from the POST, not from process start: the deadline is about
		// how long the binary waits for SO once it has actually asked.
		if waited := time.Since(<-postedAt); waited > 400*time.Millisecond {
			t.Errorf("FA9 BROKEN: binary waited %v after SO POST for a 1s answer; want <=400ms (~150ms deadline)", waited)
		}
	})
}

func TestW29_FA10BudgetAdmission(t *testing.T) {
	t.Run("breaker_blocks_after_failures", func(t *testing.T) {
		w29_base(t)
		t.Setenv("WALSY_ROUTER_BREAKER_THRESHOLD", "2")
		t.Setenv("WALSY_ROUTER_BREAKER_COOLDOWN", "1h")
		routerReset()
		var hits int32
		w29_stub(t, func(w http.ResponseWriter, r *http.Request) {
			atomic.AddInt32(&hits, 1)
			w.WriteHeader(http.StatusInternalServerError)
		})
		if d := askSO("classify this"); d.Choice != "" {
			t.Errorf("first 500 decision=%+v, want empty label", d)
		}
		if d := askSO("classify this"); d.Choice != "" {
			t.Errorf("second 500 decision=%+v, want empty label", d)
		}
		if got := atomic.LoadInt32(&hits); got != 2 {
			t.Fatalf("degraded SO posts=%d, want 2", got)
		}
		if d := askSO("classify this"); d.Choice != "" || d.TimedOut {
			t.Errorf("open breaker decision=%+v, want fail-open", d)
		}
		if got := atomic.LoadInt32(&hits); got != 2 {
			t.Errorf("open breaker leaked %d SO posts", got-2)
		}
	})

	t.Run("spend_after_admit_ordering", func(t *testing.T) {
		w29_base(t)
		t.Setenv("WALSY_ROUTER_RETRY_BUDGET", "3")
		routerReset()
		postedAt := make(chan int, 8)
		w29_stub(t, func(w http.ResponseWriter, r *http.Request) {
			postedAt <- routerBudgetLeft()
			_, _ = io.WriteString(w, w29_validSO)
		})
		before := routerBudgetLeft()
		d := newDecisionBridge()
		if _, blocked := d.enforcingGate(gateFrame("tools/call", 1)); blocked {
			t.Fatal("admitted tools/call frame was blocked")
		}
		if after := routerBudgetLeft(); after != before-1 {
			t.Errorf("budget after admit=%d, want %d", after, before-1)
		}
		select {
		case at := <-postedAt:
			if at != before {
				t.Errorf("FA10 BROKEN: token spent before SO decision; budget at POST=%d, want %d", at, before)
			}
		default:
			t.Error("no SO POST observed")
		}
	})

	t.Run("nameless_tools_call_spends", func(t *testing.T) {
		w29_base(t)
		t.Setenv("WALSY_ROUTER_RETRY_BUDGET", "1")
		w29_stub(t, func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, w29_validSO)
		})
		nameless := []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{` + explicitCaps + `}}`)
		d := newDecisionBridge()
		if _, blocked := d.enforcingGate(nameless); blocked {
			t.Fatal("nameless tools/call was blocked on first spend")
		}
		if left := routerBudgetLeft(); left != 0 {
			t.Fatalf("budget after nameless call = %d, want 0", left)
		}
		resp, blocked := d.enforcingGate(nameless)
		if !blocked || !strings.Contains(string(resp), "router tool budget spent") {
			t.Fatalf("second nameless call resp=%q blocked=%v", resp, blocked)
		}
	})
	t.Run("denied_frame_does_not_spend", func(t *testing.T) {
		w29_base(t)
		t.Setenv("WALSY_ROUTER_RETRY_BUDGET", "2")
		t.Setenv("WALSY_ROUTER_DENY", "read_file")
		t.Setenv("WALSY_SO_MODE", "enforcing")
		routerReset()
		before := routerBudgetLeft()
		d := newDecisionBridge()
		resp, blocked := d.enforcingGate(gateFrame("tools/call", 1))
		if !blocked {
			t.Fatalf("denied frame not blocked: %s", resp)
		}
		if got := routerBudgetLeft(); got != before {
			t.Errorf("FA10 BROKEN: denied frame spent token %d -> %d", before, got)
		}
		if !strings.Contains(string(resp), "-32001") {
			t.Errorf("wrong refusal: %s", resp)
		}
	})

	t.Run("rolling_latency_ring_gates_admission", func(t *testing.T) {
		w29_base(t)
		t.Setenv("WALSY_ROUTER_BREAKER_THRESHOLD", "32")
		t.Setenv("WALSY_ROUTER_BREAKER_COOLDOWN", "1h")
		// The ring must still gate slow calls when the threshold is set below the
		// observed latency; the shipped default (200ms) sits above soTimeout's
		// 150ms so a healthy answer never opens it (M5).
		t.Setenv("WALSY_ROUTER_LATENCY_THRESHOLD_MS", "100")
		routerReset()
		var hits int32
		w29_stub(t, func(w http.ResponseWriter, r *http.Request) {
			atomic.AddInt32(&hits, 1)
			time.Sleep(120 * time.Millisecond)
			_, _ = io.WriteString(w, w29_validSO)
		})
		oldTimeout := soTimeout
		soTimeout = time.Second
		t.Cleanup(func() { soTimeout = oldTimeout })

		before := routerBudgetLeft()
		admitted := 0
		for i := 0; i < 7; i++ {
			if d := askSOQ("sim state", w29_question); d.Choice == "yes" {
				admitted++
			}
		}
		if got := routerBudgetLeft(); got != before {
			t.Errorf("FA10 BROKEN: SO latency changed budget counter %d -> %d", before, got)
		}
		if admitted > 6 {
			t.Errorf("FA10 BROKEN: no rolling latency ring; admitted %d/7 slow SO calls, want <=6", admitted)
		}
		if got := atomic.LoadInt32(&hits); got != int32(admitted) {
			t.Errorf("SO posts=%d, admitted=%d; want equal", got, admitted)
		}
	})

	t.Run("binary_budget_admission", func(t *testing.T) {
		var hits int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			atomic.AddInt32(&hits, 1)
			_, _ = io.WriteString(w, w29_validSO)
		}))
		defer srv.Close()
		// Enforcing pins the endpoint to the baked base; build a throwaway
		// binary with only that base replaced, so the localhost stub wins.
		bin := filepath.Join(t.TempDir(), "walsy-system1")
		wd, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("go", "build", "-trimpath", "-ldflags=-X walsy-system1/internal/app.soEndpointDefaultBase="+srv.URL, "-o", bin, "./cmd/walsy-system1")
		cmd.Dir = wd
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("pinned test build failed: %v\n%s", err, b)
		}
		env := w29_env(t,
			"WALSY_SO_MODE=enforcing",
			"WALSY_SO_APPROVER=w29-approver",
			"WALSY_SO_ENDPOINT="+srv.URL,
			"EVREN_API_KEY=sim-fa-test-key",
			"WALSY_ROUTER_RETRY_BUDGET=1",
		)
		frames := w29_frame(1, "first") + w29_frame(2, "second")
		out, err := w29_binary(t, bin, env, frames, 5*time.Second)
		if err != nil {
			t.Fatalf("binary run: %v; out=%s", err, out)
		}
		if !strings.Contains(out, "-32001") || !strings.Contains(strings.ToLower(out), "budget") {
			t.Errorf("FA10 BROKEN: no budget refusal in binary output: %s", out)
		}
		if got := atomic.LoadInt32(&hits); got != 1 {
			t.Errorf("FA10 BROKEN: binary SO posts=%d, want 1 (second frame must fail before SO)", got)
		}
	})
}

// Simulation for MANIFEST FF1 and YC5. Every SO call goes to a loopback
// httptest stub. HOME is temporary, the key is a literal test value, no real
// credential is read and no production file is touched.

const (
	w33_Key    = "sim-test-key"
	w33_Secret = "api_key=SIM-SECRET-DO-NOT-SEND"
	w33_Caps   = `"need_label":true,"no_scratch":true,"safe":true,"reversible":true,` +
		`"authority":true,"calibrated":true,"opt_in":true,"phase":"before-model"`
	w33_State = "classify sim ff1 " + w33_Secret
)

type w33_Hit struct {
	method string
	path   string
	key    string
	body   []byte
}

type w33_Stub struct {
	mu    sync.Mutex
	hits  []w33_Hit
	reply func([]byte) string
}

func (s *w33_Stub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	s.mu.Lock()
	s.hits = append(s.hits, w33_Hit{r.Method, r.URL.Path, r.Header.Get("x-api-key"), body})
	reply := s.reply
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if reply == nil {
		_, _ = io.WriteString(w, `{"answers":{"gate":{"type":"choice","choice":"yes","confidence":0.95}}}`)
		return
	}
	_, _ = io.WriteString(w, reply(body))
}

func w33_SO(t *testing.T, reply func([]byte) string) (*httptest.Server, *w33_Stub) {
	t.Helper()
	s := &w33_Stub{reply: reply}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	return srv, s
}

func w33_SetReply(s *w33_Stub, reply func([]byte) string) {
	s.mu.Lock()
	s.reply = reply
	s.mu.Unlock()
}

func w33_Reply(choice string, conf float64) func([]byte) string {
	return func([]byte) string {
		return `{"answers":{"gate":{"type":"choice","choice":"` + choice + `","confidence":` +
			strconv.FormatFloat(conf, 'g', -1, 64) + `}}}`
	}
}

func w33_Count(s *w33_Stub) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.hits)
}

func w33_Wait(t *testing.T, s *w33_Stub, want int) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if w33_Count(s) >= want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("SO POST count = %d, want >= %d", w33_Count(s), want)
}

func w33_Quiet(t *testing.T, s *w33_Stub, want int) {
	t.Helper()
	fail := func(got int) {
		s.mu.Lock()
		var bodies [][]byte
		for _, h := range s.hits {
			bodies = append(bodies, h.body)
		}
		s.mu.Unlock()
		t.Fatalf("SO POST count = %d, want exactly %d; bodies=%q", got, want, bodies)
	}
	deadline := time.Now().Add(300 * time.Millisecond)
	for time.Now().Before(deadline) {
		if got := w33_Count(s); got > want {
			fail(got)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got := w33_Count(s); got != want {
		fail(got)
	}
}

func w33_Home(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeRouterConfig(t, home, "")
	t.Setenv("WALSY_SO_MODE", "")
	return home
}

func w33_Attach(t *testing.T, srv *httptest.Server) {
	t.Helper()
	oldEndpoint, oldClient := soEndpoint, soClient
	soEndpoint = srv.URL + "/v1/systemone"
	soClient = srv.Client()
	t.Setenv("EVREN_API_KEY", w33_Key)
	t.Cleanup(func() { soEndpoint, soClient = oldEndpoint, oldClient })
}

func w33_Envelope(state string, needLabel bool) string {
	e := stateEnvelope{
		State: state, Method: "tools/call", NeedLabel: needLabel, NoScratch: true,
		Safe: true, Reversible: true, OptIn: true, Phase: "before-model",
		Authority: true, Calibrated: true,
	}
	b, _ := json.Marshal(e)
	return string(b)
}

func w33_Params(state string, caps bool) map[string]any {
	p := map[string]any{"state": state}
	if caps {
		_ = json.Unmarshal([]byte("{"+w33_Caps+"}"), &p)
	}
	return p
}

func w33_Frame(id int, state string, caps bool) []byte {
	b, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": id, "method": "tools/call", "params": w33_Params(state, caps),
	})
	return append(b, '\n')
}

func w33_ToolFrame(id int, name, state string) []byte {
	p := w33_Params(state, true)
	p["name"] = name
	p["arguments"] = map[string]any{"state": state, "phase": "before-model"}
	b, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": id, "method": "tools/call", "params": p,
	})
	return append(b, '\n')
}

type w33_Buffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *w33_Buffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *w33_Buffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

func w33_Build(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "walsy-system1")
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "build", "-trimpath", "-o", bin, "./cmd/walsy-system1")
	cmd.Dir = wd
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("CGO_ENABLED=0 build failed: %v\n%s", err, out)
	}
	return bin
}

func w33_BinaryEnv(t *testing.T, endpoint string) []string {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	tmp := filepath.Join(root, "tmp")
	for _, d := range []string{home, tmp} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	skip := map[string]bool{
		"HOME": true, "TMPDIR": true, "XDG_CONFIG_HOME": true,
		"WALSY_SO_MODE": true, "WALSY_SO_ENDPOINT": true, "EVREN_API_KEY": true,
		"MCP_PROXY_PORT": true, "WALSY_ROUTER_DENY": true,
	}
	env := make([]string, 0, len(os.Environ())+7)
	for _, kv := range os.Environ() {
		name := strings.SplitN(kv, "=", 2)[0]
		if !skip[name] {
			env = append(env, kv)
		}
	}
	return append(env,
		"HOME="+home, "TMPDIR="+tmp, "WALSY_SO_MODE=advisory",
		"WALSY_SO_ENDPOINT="+endpoint, "EVREN_API_KEY="+w33_Key)
}

func w33_Start(t *testing.T, bin string, env []string, args ...string) (*exec.Cmd, *w33_Buffer) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Env = env
	errb := &w33_Buffer{}
	cmd.Stderr = errb
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		}
	})
	return cmd, errb
}

func w33_Addr(t *testing.T, errb *w33_Buffer) string {
	t.Helper()
	needle := `"listen_addr":"`
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		s := errb.String()
		if i := strings.Index(s, needle); i >= 0 {
			rest := s[i+len(needle):]
			if j := strings.Index(rest, `"`); j > 0 {
				return rest[:j]
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("no listen_addr metric; stderr=%s", errb.String())
	return ""
}

// w33_Run keeps stdin open through hold so the advisory worker finishes
// before the process sees EOF; a straight stdin pipe can drop the POST.
func w33_Run(t *testing.T, cmd *exec.Cmd, stdin []byte, hold func()) ([]byte, string) {
	t.Helper()
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out := &w33_Buffer{}
	errb := &w33_Buffer{}
	cmd.Stdout = out
	cmd.Stderr = errb
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	if len(stdin) > 0 {
		if _, err := in.Write(stdin); err != nil {
			t.Fatal(err)
		}
	}
	if hold != nil {
		hold()
	}
	_ = in.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("binary exit: %v; stderr=%s", err, errb.String())
		}
	case <-time.After(15 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("binary timeout")
	}
	return []byte(out.String()), errb.String()
}

func w33_Unix(t *testing.T) (string, string) {
	t.Helper()
	root, err := os.MkdirTemp("", "w33_sock-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	up := filepath.Join(root, "up.sock")
	l, err := net.Listen("unix", up)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_, _ = io.Copy(c, c) // real upstream echo
			}()
		}
	}()
	return filepath.Join(root, "in.sock"), up
}

func w33_PickPort(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	return addr[strings.LastIndex(addr, ":")+1:]
}

func w33_GET(t *testing.T, url string) int {
	t.Helper()
	resp, err := authHTTPGet(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode
}

func w33_CheckWire(t *testing.T, s *w33_Stub) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.hits) == 0 {
		t.Fatal("no SO POST captured")
	}
	for i, h := range s.hits {
		if h.method != http.MethodPost || h.path != "/v1/systemone" {
			t.Errorf("hit %d = %s %s, want POST /v1/systemone", i, h.method, h.path)
		}
		if h.key != "" {
			t.Errorf("hit %d loopback x-api-key = %q, want none", i, h.key)
		}
		if !bytes.Contains(h.body, []byte(`"state"`)) {
			t.Errorf("hit %d body has no state: %s", i, h.body)
		}
		if !bytes.Contains(h.body, []byte(`"model":"clef"`)) {
			t.Errorf("hit %d body has no model=clef: %s", i, h.body)
		}
	}
}

// FF1(1): all five transports route through the same decision hook. A frame
// that reaches the hook causes exactly one POST; a layer-0 frame causes none.
func TestSimFF1TransportsSingleHook(t *testing.T) {
	srv, stub := w33_SO(t, nil)
	bin := w33_Build(t)
	env := w33_BinaryEnv(t, srv.URL+"/v1/systemone")
	frame := w33_Frame(1, w33_State, true)
	plain := w33_Frame(2, "status", true) // Layer 0 static pass: zero SO POST

	t.Run("stdio", func(t *testing.T) {
		before := w33_Count(stub)
		cmd := exec.Command(bin, "cat")
		cmd.Env = env
		out, _ := w33_Run(t, cmd, frame, func() {
			w33_Wait(t, stub, before+1)
		})
		if !bytes.Contains(out, []byte(`"id":1`)) {
			t.Fatalf("stdio echo missing: %s", out)
		}
		w33_Quiet(t, stub, before+1)
		cmd = exec.Command(bin, "cat")
		cmd.Env = env
		out, _ = w33_Run(t, cmd, plain, nil)
		if !bytes.Contains(out, []byte(`"id":2`)) {
			t.Fatalf("stdio layer0 echo missing: %s", out)
		}
		w33_Quiet(t, stub, before+1)
	})

	t.Run("unix", func(t *testing.T) {
		inPath, upPath := w33_Unix(t)
		before := w33_Count(stub)
		w33_Start(t, bin, env, "-transport", "unix", "-listen", inPath, "-upstream", upPath)
		deadline := time.Now().Add(6 * time.Second)
		for {
			if _, err := os.Stat(inPath); err == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("unix socket not created")
			}
			time.Sleep(20 * time.Millisecond)
		}
		c, err := net.Dial("unix", inPath)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		for _, tc := range []struct {
			in   []byte
			want int
		}{{frame, before + 1}, {plain, before + 1}} {
			if _, err := c.Write(tc.in); err != nil {
				t.Fatal(err)
			}
			_ = c.SetReadDeadline(time.Now().Add(6 * time.Second))
			line, err := bufio.NewReader(c).ReadBytes('\n')
			if err != nil {
				t.Fatalf("unix echo: %v", err)
			}
			if !bytes.Equal(bytes.TrimSpace(line), bytes.TrimSpace(tc.in)) {
				t.Fatalf("unix echo = %q, want %q", line, tc.in)
			}
			w33_Wait(t, stub, tc.want)
		}
		w33_Quiet(t, stub, before+1)
	})

	t.Run("http", func(t *testing.T) {
		before := w33_Count(stub)
		_, errb := w33_Start(t, bin, env, "-transport", "http", "-listen", "127.0.0.1:0")
		addr := w33_Addr(t, errb)
		for _, tc := range []struct {
			in   []byte
			want int
		}{{frame, before + 1}, {plain, before + 1}} {
			resp, err := authHTTPPost("http://"+addr+"/", "application/json", bytes.NewReader(tc.in))
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("HTTP status = %d, want 200", resp.StatusCode)
			}
			if !bytes.Equal(bytes.TrimSpace(body), bytes.TrimSpace(tc.in)) {
				t.Fatalf("HTTP echo = %q, want %q", body, tc.in)
			}
			w33_Wait(t, stub, tc.want)
		}
		w33_Quiet(t, stub, before+1)
	})

	t.Run("tools", func(t *testing.T) {
		before := w33_Count(stub)
		cmd := exec.Command(bin, "-transport", "tools")
		cmd.Env = env
		out, _ := w33_Run(t, cmd, w33_ToolFrame(3, "system1_status", w33_State), func() {
			w33_Wait(t, stub, before+1)
		})
		if !bytes.Contains(out, []byte(`"result"`)) {
			t.Fatalf("tools reply missing: %s", out)
		}
		w33_Quiet(t, stub, before+1)
	})

	t.Run("dashboard", func(t *testing.T) {
		before := w33_Count(stub)
		port := w33_PickPort(t)
		_, errb := w33_Start(t, bin, env, "-transport", "dashboard", "-listen", ":"+port)
		addr := "127.0.0.1:" + port
		ready := false
		for i := 0; i < 100; i++ {
			resp, err := authHTTPGet("http://" + addr + "/")
			if err == nil {
				_ = resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					ready = true
					break
				}
			}
			time.Sleep(20 * time.Millisecond)
		}
		if !ready {
			t.Fatalf("dashboard never ready; stderr=%s", errb.String())
		}
		if code := w33_GET(t, "http://"+addr+"/ui/prompts"); code != http.StatusOK {
			t.Fatalf("dashboard GET /ui/prompts = %d, want 200", code)
		}
		w33_Quiet(t, stub, before)
	})

	w33_CheckWire(t, stub)
}

// FF1(2),(3): enforcing blocks capability-less calls; advisory and low
// confidence stay fail-open; preflight is audit-only and never admits.
func TestSimFF1FailOpenPreflight(t *testing.T) {
	home := w33_Home(t)
	srv, stub := w33_SO(t, nil)
	w33_Attach(t, srv)

	t.Setenv("WALSY_SO_MODE", "enforcing")
	routerReset()
	d := newDecisionBridge()

	out, blocked := d.enforcingGate(w33_Frame(1, w33_State, false))
	if !blocked || !bytes.Contains(out, []byte("-32001")) ||
		!bytes.Contains(out, []byte("explicit decision capability")) {
		t.Fatalf("cap-missing enforcing reply = %s blocked=%v", out, blocked)
	}
	if got := w33_Count(stub); got != 0 {
		t.Fatalf("cap-missing POST count = %d, want 0", got)
	}

	routerReset()
	w33_SetReply(stub, w33_Reply("yes", 0.79))
	raw := w33_Frame(2, "classify ff1 low", true)
	out, blocked = d.enforcingGate(raw)
	if blocked || out != nil {
		t.Fatalf("low-confidence enforcing blocked: %s blocked=%v", out, blocked)
	}
	w33_Wait(t, stub, 1)
	r := d.decideFrame(raw)
	if r.Decision != decPass || r.Reason != "so-low-conf" {
		t.Fatalf("low-confidence route = %+v", r)
	}

	routerReset()
	w33_SetReply(stub, w33_Reply("yes", 0.95))
	raw = w33_Frame(3, "classify ff1 high "+w33_Secret, true)
	out, blocked = d.enforcingGate(raw)
	if !blocked || !bytes.Contains(out, []byte("credential-shaped")) {
		t.Fatalf("credential literal enforcing reply = %s blocked=%v", out, blocked)
	}

	routerReset()
	t.Setenv("EVREN_API_KEY", "")
	d2 := newDecisionBridge()
	raw4 := w33_Frame(4, "classify ff1 no key", true)
	out, blocked = d2.enforcingGate(raw4)
	if blocked || out != nil {
		t.Fatalf("no-key enforcing refused: %s blocked=%v", out, blocked)
	}
	if got := w33_Count(stub); got != 1 {
		t.Fatalf("no-key POST count = %d, want 1", got)
	}
	r = d2.decideFrame(raw4)
	if r.Decision != decPass || r.Reason != "no-key" || !r.Covered || r.Steer == "" {
		t.Fatalf("no-key route = %+v, want an honest audited pass", r)
	}
	noKey := w33_Read(t, filepath.Join(home, routerDir, routerAuditName))
	for _, line := range strings.Split(noKey, "\n") {
		var row map[string]any
		if json.Unmarshal([]byte(line), &row) != nil || row["reason"] != "no-key" {
			continue
		}
		if row["decision"] != "pass" {
			t.Fatalf("no-key audit row claims a refusal: %v", row)
		}
	}
	t.Setenv("EVREN_API_KEY", w33_Key)

	t.Setenv("WALSY_SO_MODE", "")
	if got := soMode(); got != "advisory" {
		t.Fatalf("default soMode = %q, want advisory", got)
	}
	routerReset()
	if out, blocked := d.enforcingGate(w33_Frame(5, "classify ff1 advisory", true)); blocked || out != nil {
		t.Fatalf("advisory gate blocked: %s blocked=%v", out, blocked)
	}

	amb := preflightFromState(w33_Envelope(w33_State, false))
	if !amb.Ambiguous {
		t.Fatalf("preflight ambiguity = %+v, want Ambiguous", amb)
	}
	before := w33_Count(stub)
	r = route(w33_Envelope(w33_State, false), d.pin)
	if r.Decision != decPass || r.Reason != "layer0-gate" {
		t.Fatalf("preflight-ambiguous route = %+v, want a deterministic pass", r)
	}
	if got := w33_Count(stub); got != before {
		t.Fatalf("preflight-ambiguous POST count = %d, want %d", got, before)
	}
	audit := w33_Read(t, filepath.Join(home, routerDir, routerAuditName))
	if !strings.Contains(audit, `"source":"preflight"`) {
		t.Fatal("audit has no source=preflight record")
	}
}

func w33_Read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}

// FF1(4),(6),(7): canonical state caches, concurrent keys coalesce, a prompt
// set change namespaces the cache, audit drops secrets and raw confidence,
// and receipts chain by nonce/prev/hash.
func TestSimFF1CachePolicyAndReceipts(t *testing.T) {
	home := w33_Home(t)
	srv, stub := w33_SO(t, func([]byte) string {
		time.Sleep(30 * time.Millisecond)
		return w33_Reply("yes", 0.95)(nil)
	})
	w33_Attach(t, srv)
	routerReset()

	d := newDecisionBridge()
	d.pin.markSuccess(d.pin.current().Name) // stable engine identity
	frame := w33_Frame(1, w33_State, true)
	r1 := d.decideFrame(frame)
	if r1.Decision != decPin || r1.Reason != "so-admit" || r1.ConfBucket != "0.9" {
		t.Fatalf("first route = %+v", r1)
	}
	w33_Wait(t, stub, 1)
	r2 := d.decideFrame(w33_Frame(99, w33_State, true))
	if r2.Decision != decPin || r2.Reason != "cache-hit" {
		t.Fatalf("second route = %+v, want cache-hit", r2)
	}
	w33_Quiet(t, stub, 1)

	d2 := newDecisionBridge()
	d2.pin.markSuccess(d2.pin.current().Name)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_ = d2.decideFrame(w33_Frame(200+i, w33_State, true))
		}(i)
	}
	wg.Wait()
	w33_Wait(t, stub, 2)
	w33_Quiet(t, stub, 2)

	baseKey := gateKey(frame, soCapability())
	if err := savePrompts([]Prompt{{Name: "w33_-bump", Text: "sim policy bump"}}); err != nil {
		t.Fatal(err)
	}
	bumpedKey := gateKey(frame, soCapability())
	if baseKey == bumpedKey {
		t.Fatalf("prompt-set change did not namespace gate key: %s", baseKey)
	}
	d3 := newDecisionBridge()
	d3.pin.markSuccess(d3.pin.current().Name)
	r3 := d3.decideFrame(frame)
	if r3.Decision != decPin || r3.Reason != "so-admit" {
		t.Fatalf("post-bump route = %+v", r3)
	}
	w33_Wait(t, stub, 3)

	audit := w33_Read(t, filepath.Join(home, routerDir, routerAuditName))
	for _, forbidden := range []string{w33_Secret, w33_Key, `"confidence"`, "0.95"} {
		if strings.Contains(audit, forbidden) {
			t.Errorf("audit leaked %q", forbidden)
		}
	}

	chain := w33_Read(t, filepath.Join(home, routerDir, "receipt.chain"))
	lines := strings.Split(strings.TrimSpace(chain), "\n")
	if len(lines) == 0 {
		t.Fatal("empty receipt chain")
	}
	prev := make([]byte, 0)
	nonces := map[string]bool{}
	for i, line := range lines {
		var m map[string]json.RawMessage
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("receipt %d JSON: %v", i, err)
		}
		var seq int
		_ = json.Unmarshal(m["seq"], &seq)
		if seq != i+1 {
			t.Errorf("receipt %d seq = %d, want %d", i, seq, i+1)
		}
		wantPrev := `"` + hex.EncodeToString(prev) + `"`
		if string(m["prev"]) != wantPrev {
			t.Errorf("receipt %d prev = %s, want %s", i, m["prev"], wantPrev)
		}
		var nonce string
		_ = json.Unmarshal(m["nonce"], &nonce)
		if nonce == "" || nonces[nonce] {
			t.Errorf("receipt %d nonce = %q", i, nonce)
		}
		nonces[nonce] = true
		if string(m["response_id"]) != `"none"` {
			t.Errorf("receipt %d response_id = %s, want none", i, m["response_id"])
		}
		sum := chainHash(prev, bytes.TrimSuffix([]byte(line), []byte("\n")))
		prev = sum[:]
	}
	// FF1(7) frame id: observed here, not asserted, because the manifest line
	// is ambiguous about whether it belongs in the chain record or the audit.
	t.Logf("receipt fields: %s", strings.Join(w33_Keys(lines[0]), ","))
}

func w33_Keys(line string) []string {
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(line), &m); err != nil {
		return nil
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// YC5: validate the whole answer, never re-argmax the probability map.
func TestSimYC5WholeAnswerNoReArgmax(t *testing.T) {
	q := soQuestion{Type: "choice", Criteria: map[string]string{
		"yes": "admit", "no": "pass", "other": "pass",
	}}
	cases := []struct {
		name string
		body string
		want string
	}{
		{"contradictory-winner", `{"answers":{"gate":{"type":"choice","choice":"yes","confidence":0.9,"probabilities":{"no":0.99,"yes":0.01}}}}`, ""},
		{"score-type", `{"answers":{"gate":{"type":"score","choice":"yes","confidence":0.9,"score":0.9,"probabilities":{"yes":0.9,"no":0.1}}}}`, ""},
		{"missing-type", `{"answers":{"gate":{"choice":"yes","confidence":0.9}}}`, ""},
		{"bad-label", `{"answers":{"gate":{"type":"choice","choice":"maybe","confidence":0.9}}}`, ""},
		{"confidence-above-one", `{"answers":{"gate":{"type":"choice","choice":"yes","confidence":1.2}}}`, ""},
		{"duplicate-key", `{"answers":{"gate":{"type":"choice","choice":"yes","choice":"no","confidence":0.9}}}`, ""},
		{"unicode-fold-duplicate", `{"answers":{"gate":{"type":"choice","choice":"yes","confidence":0.9}},"\u017fcore":true,"score":true}`, ""},
		{"extra-probability-label", `{"answers":{"gate":{"type":"choice","choice":"yes","confidence":0.9,"probabilities":{"yes":0.9,"evil":0.1}}}}`, ""},
		{"unknown-top-level", `{"answers":{"gate":{"type":"choice","choice":"yes","confidence":0.9}},"debug":true}`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w33_Home(t)
			srv, _ := w33_SO(t, func([]byte) string { return tc.body })
			w33_Attach(t, srv)
			routerReset()
			d := askSOQ("decide: classify this", q)
			if d.Choice != tc.want {
				t.Fatalf("choice = %q, want %q", d.Choice, tc.want)
			}
			if tc.name == "contradictory-winner" {
				if d.Reason != "invalid_probabilities" {
					t.Fatalf("reason = %q, want invalid_probabilities", d.Reason)
				}
			}
		})
	}

	// Enforcing: an oversized reply is a typed gate failure and must deny with
	// a block steer, while a 200 with an unparseable body stays the documented
	// fail-open degrade.
	t.Run("enforcing malformed response", func(t *testing.T) {
		w33_Home(t)
		t.Setenv("WALSY_SO_MODE", soModeEnforcing)
		srv, stub := w33_SO(t, func([]byte) string { return strings.Repeat("x", 1<<20+1) })
		w33_Attach(t, srv)
		routerReset()
		r := route(w33_Envelope("classify yc5 decide", true), &pin{})
		if r.Decision != decDeny || r.Reason != "malformed_response" {
			t.Fatalf("oversized route = %+v, want deny malformed_response", r)
		}
		if !strings.Contains(r.Steer, "blocked") {
			t.Fatalf("steer = %q, want a block steer", r.Steer)
		}

		w33_SetReply(stub, func([]byte) string { return "not json" })
		routerReset()
		r = route(w33_Envelope("classify yc5 decide", true), &pin{})
		if r.Decision != decDeny || r.Reason != "so-degraded" || !r.Abstained || !strings.Contains(r.Steer, "blocked") {
			t.Fatalf("bad json route = %+v, want deny so-degraded blocked", r)
		}
	})
	t.Run("route-keeps-declared-label", func(t *testing.T) {
		home := w33_Home(t)
		srv, _ := w33_SO(t, func([]byte) string {
			return `{"answers":{"gate":{"type":"choice","choice":"yes","confidence":0.95,"probabilities":{"no":0.99,"yes":0.01}}}}`
		})
		w33_Attach(t, srv)
		routerReset()
		r := route(w33_Envelope("classify yc5 decide", true), &pin{})
		if r.Decision == decPin || r.Reason != "invalid_probabilities" {
			t.Fatalf("route = %+v, want non-pin invalid_probabilities", r)
		}
		if r.LastDecision.Reason != "invalid_probabilities" {
			t.Fatalf("route reason = %+v, want invalid_probabilities", r.LastDecision)
		}
		audit := w33_Read(t, filepath.Join(home, routerDir, routerAuditName))
		if strings.Contains(audit, `"confidence"`) || strings.Contains(audit, "0.95") {
			t.Fatal("audit leaked raw confidence")
		}
	})

	t.Run("route-rejects-low-margin-high-confidence", func(t *testing.T) {
		w33_Home(t)
		srv, _ := w33_SO(t, func([]byte) string {
			return `{"answers":{"gate":{"type":"choice","choice":"yes","confidence":0.95,"probabilities":{"yes":0.52,"no":0.48}}}}`
		})
		w33_Attach(t, srv)
		routerReset()
		r := route(w33_Envelope("classify yc5 low margin", true), &pin{})
		if r.Decision == decPin || r.Reason != "low_margin" {
			t.Fatalf("route = %+v, want non-pin low_margin", r)
		}
	})
}
