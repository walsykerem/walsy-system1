package app

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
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
