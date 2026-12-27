package app

import "strings"

// SteerText is the one concrete next action for a relay reason-code, so a
// below-threshold verdict does not send the agent back to rediscover the
// problem. It never invites the same call again, and a refusal stays a refusal.
func SteerText(reason, label string) string {
	switch reason {
	case "registry-nonproceed":
		if label != "" {
			return "label \"" + label + "\" is outside the item's proceed list: take the item's action for it or hand it to a human."
		}
	case "so-low-conf":
		if label != "" {
			return "label \"" + label + "\" scored below 0.8: name the missing evidence and decide locally."
		}
	}
	if s := steerTable[reason]; s != "" {
		return s
	}
	// Any other non-proceed label: so-<choice>. The refusal stands.
	if r, ok := strings.CutPrefix(reason, "so-"); ok && r != "" {
		return "the model's " + r + " label is not an admit: take the reversible branch or hand to a human; the same state will get the same answer."
	}
	return ""
}

var steerTable = map[string]string{
	"layer0-opt-in":          "add the decision capability to the request: opt_in true or capability.<name>.enabled.",
	"layer0-scope":           "add the missing scope evidence: authority, opt_in, calibrated and phase \"before-model\".",
	"layer0-gate":            "fill the gate fields (need_label, no_scratch, safe, reversible) and set phase \"before-model\".",
	"layer0-static":          "answer this static request directly; no model decision is needed.",
	"layer0-shape":           "restate the state as one label-shaped decision: classify, score, route or a yes/no question.",
	"registry-local":         "decide locally from the registry item's proceed list; no model call is needed.",
	"registry-nonproceed":    "take the registry item's action for that label or hand it to a human.",
	"cache-hit":              "proceed with the cached admitted label; nothing is left to ask.",
	"so-degraded":            "name the label set and the concrete options, or decide locally; the model returned no usable label.",
	"so-low-conf":            "the evidence is too thin for a confident label: name the missing fact and decide locally.",
	"low_margin":             "the label probabilities are too close to call: name the missing evidence and decide locally.",
	"so-noul":                "the decision model answered with no label at all: answer the question yourself or decide locally.",
	"so-flight-panic":        "the decision path panicked, so nothing was decided: decide locally and note the relay was unusable.",
	"so-guard":               "the relay's own guard (parallel decision cap) refused this call before any model contact: decide locally, or re-send once the in-flight decision settles.",
	"so-guard-open":          "the decision breaker is open after repeated model failures: decide locally and note the model is unavailable; it reopens on its own.",
	"so-guard-endpoint":      "enforcing mode pins the decision endpoint to the approved base, and this endpoint is unpinned: use the approved endpoint or run advisory mode.",
	"so-budget":              "router tool budget spent: send initialize for a new session, raise the session budget, or finish with what is in context.",
	"so-no":                  "not admitted: the typed layer passes this through unchanged, so keep going on your own judgment.",
	"so-other":               "no side picked: the typed layer passes this through unchanged, so keep going on your own judgment.",
	"so-admit":               "proceed with the admitted label.",
	"timeout":                "the decision model did not answer in time: decide locally from the evidence already held and note it was unavailable.",
	"no-applicable-question": "this item has no applicable question for the supplied state: provide the item's required state fields, or decide locally.",
	"transient":              "the decision model was transiently unavailable: proceed on your own judgment and note it was unreachable.",
	"permanent":              "the decision model rejected the request: fix the label set and state, or decide locally.",
	"unknown":                "the decision model gave no usable answer: decide locally from the evidence already held.",
	"ok":                     "proceed with the admitted label.",
	"ledger-complete":        "proceed: every declared todo item is covered by a done claim.",
	"ledger-open":            "finish the uncovered todo items or drop them explicitly, then re-check the ledger.",
	"no-state":               "send a JSON state object with the decision text under \"state\".",
	"frame-too-large":        "split the request into frames under 8 MiB before sending it again.",
	"no-key":                 "configure the relay's model key, or decide locally.",
	"input_truncated":        "the tool payload or state exceeded the decision cap: split or shorten it before sending it again.",
	"unread-write":           "read the target path first, or state why it is new, then write.",
	"unread-path":            "give a readable target path, or state why it is new, then write; the guard could not read this path.",
	"repeat":                 "change the arguments or say why the call must repeat; the identical call will not be sent again.",
	"guard":                  "read the target first or justify the write; the guard refused it.",
}
