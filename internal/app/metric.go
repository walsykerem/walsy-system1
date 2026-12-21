package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
)

// metricOut is the single stderr allowlist channel. Swappable in tests only.
var metricOut io.Writer = os.Stderr

// metric is the one-line stderr record. Raw conf/tokens/cost are NOT fields -
// only confBucket (0.8/0.9/1.0) crosses the boundary.
type metric struct {
	Seq                      int    `json:"seq"`
	PID                      int    `json:"pid"`
	Route                    string `json:"route,omitempty"`
	Decision                 string `json:"decision,omitempty"`
	UpstreamExit             string `json:"upstream_exit,omitempty"` // "error" only; never a secret
	ListenAddr               string `json:"listen_addr,omitempty"`
	Reason                   string `json:"reason_code,omitempty"`
	Covered                  bool   `json:"covered,omitempty"`
	Abstained                bool   `json:"abstained,omitempty"`
	Passthrough              bool   `json:"passthrough,omitempty"`
	ConfBucket               string `json:"conf_bucket,omitempty"`
	Source                   string `json:"source,omitempty"` // "preflight" on advisory shadow records only
	Hash                     string `json:"hash,omitempty"`   // coarse digest of the allowlisted record
	Label                    string `json:"label,omitempty"`  // coarse decision/reason label
	PolicyVersion            string `json:"policy_version,omitempty"`
	LatencyMS                int64  `json:"latency_ms,omitempty"`
	LatencyBucket            string `json:"latency_bucket,omitempty"`
	Outcome                  string `json:"outcome,omitempty"`
	RouterV2Status           string `json:"router_v2_status,omitempty"`
	RouterV2Selected         string `json:"router_v2_selected,omitempty"`
	RouterV2Reason           string `json:"router_v2_reason,omitempty"`
	RouterV2Stage            string `json:"router_v2_stage,omitempty"`
	RouterV2PolicyHashPrefix string `json:"router_v2_policy_hash_prefix,omitempty"`
	RouterV2PolicyVersion    string `json:"router_v2_policy_version,omitempty"`
	RouterV2TraceID          string `json:"router_v2_trace_id,omitempty"`
	RouterV2SpanID           string `json:"router_v2_span_id,omitempty"`
}

// routerV2MetricFields projects a decision onto the short V2 allowlist. Values
// that fail the field check are dropped rather than truncated.
func routerV2MetricFields(d *RouterDecision) metric {
	if d == nil {
		return metric{}
	}
	m := metric{
		RouterV2Reason: routerV2Field(d.Reason),
		RouterV2Stage:  routerV2Field(d.Stage),
	}
	switch d.Status {
	case RouterSelected, RouterNoDecision, RouterNeedsConfirmation:
		m.RouterV2Status = string(d.Status)
	}
	m.RouterV2Selected = routerV2Field(d.Selected)
	if len(d.PolicyHash) >= 12 {
		m.RouterV2PolicyHashPrefix = d.PolicyHash[:12]
	}
	if d.PolicyVersion > 0 {
		m.RouterV2PolicyVersion = fmt.Sprintf("%d", d.PolicyVersion)
	}
	m.RouterV2TraceID = routerV2Field(d.TraceID)
	m.RouterV2SpanID = routerV2Field(d.SpanID)
	return m
}

func routerV2Field(s string) string {
	if v, ok := routerSafeField(s); ok {
		return v
	}
	return ""
}

// confBucket coarsens a confidence to the allowlisted bucket. <0.8 is invalid
// (no verdict) and yields the empty bucket - never "0.8".
func confBucket(c float64) string {
	switch {
	case c >= 1:
		return "1.0"
	case c >= 0.9:
		return "0.9"
	case c >= 0.8:
		return "0.8"
	default:
		return ""
	}
}

// emitMetric writes exactly one JSON line; marshal failure emits nothing.
// hash/label are derived from allowlisted fields only, so every record carries
// them without changing the production call sites.
func emitMetric(m metric) {
	if m.PolicyVersion == "" {
		m.PolicyVersion = policyVersion()
	}
	if m.Hash == "" {
		if core, err := json.Marshal(m); err == nil {
			sum := sha256.Sum256(core)
			m.Hash = hex.EncodeToString(sum[:])[:12]
		}
	}
	if m.Label == "" {
		m.Label = m.Decision
		if m.Label == "" {
			m.Label = m.Reason
		}
	}
	b, err := json.Marshal(m)
	if err != nil {
		return
	}
	fmt.Fprintln(metricOut, string(b))
}
