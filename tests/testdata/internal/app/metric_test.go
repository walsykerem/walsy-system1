package app

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"
)

// captureMetricOut points metricOut at w for the duration of the test. Advisory
// goroutines started by an HTTP handler write metrics after the reply is
// flushed, so the swap waits for them both before (a previous test's writer must
// not land in w) and after (nothing writes w once the test ends). Without the
// drains, swapping a plain package variable races the writer.
func captureMetricOut(t *testing.T, w io.Writer) {
	t.Helper()
	advisoryWG.Wait()
	old := metricOut
	metricOut = w
	t.Cleanup(func() {
		advisoryWG.Wait()
		metricOut = old
	})
}

func TestEmitMetricAllowlist(t *testing.T) {
	var buf bytes.Buffer
	captureMetricOut(t, &buf)

	emitMetric(metric{Seq: 1, PID: 2, Decision: "passthrough", ConfBucket: "0.9"})
	var got map[string]any
	if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
		t.Fatalf("bad json: %v (%s)", err, buf.String())
	}
	if got["conf_bucket"] != "0.9" || got["decision"] != "passthrough" {
		t.Fatalf("unexpected record: %v", got)
	}
	if _, ok := got["conf"]; ok {
		t.Fatal("raw conf must not be logged")
	}
}

// Upstream stderr shares the metric channel, so every line of a multi-line
// chunk must carry the prefix; otherwise a forged record looks like a metric.
func TestPrefixWriterTagsEveryLine(t *testing.T) {
	var buf bytes.Buffer
	p := &prefixWriter{w: &buf, prefix: []byte("upstream: ")}
	if _, err := p.Write([]byte("warn\n{\"seq\":1,\"pid\":1}\n")); err != nil {
		t.Fatal(err)
	}
	want := "upstream: warn\nupstream: {\"seq\":1,\"pid\":1}\n"
	if buf.String() != want {
		t.Fatalf("output = %q, want %q", buf.String(), want)
	}
}

func TestRouterV2MetricFieldsAllowlist(t *testing.T) {
	d := RouterDecision{
		Status:     RouterSelected,
		Selected:   "tool.a",
		Reason:     "highest_score",
		Stage:      "final",
		PolicyHash: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
	}
	m := routerV2MetricFields(&d)
	if m.RouterV2Status != "selected" || m.RouterV2Selected != "tool.a" ||
		m.RouterV2Reason != "highest_score" || m.RouterV2Stage != "final" ||
		m.RouterV2PolicyHashPrefix != "0123456789ab" {
		t.Fatalf("metric fields = %+v", m)
	}
	bad := RouterDecision{Status: CandidateStatus("made up"), Reason: "bad reason\nwith newline", Stage: strings.Repeat("x", 500)}
	if got := routerV2MetricFields(&bad); got.RouterV2Status != "" || got.RouterV2Reason != "" || got.RouterV2Stage != "" {
		t.Fatalf("disallowed values must be dropped: %+v", got)
	}
}
