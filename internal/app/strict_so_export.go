package app

import (
	"encoding/json"
	"fmt"
)

// SOAnswerCheck is the subset of a System One answer a release decision uses.
// ValidateSOChoiceAnswer runs it through the same validator as the relay so
// release gates cannot accept a verdict the runtime would reject.
type SOAnswerCheck struct {
	Type          string
	Choice        string
	Confidence    float64
	Noul          bool
	Probabilities map[string]float64
}

// ValidateSOChoiceAnswer normalizes one choice answer against criteria labels.
func ValidateSOChoiceAnswer(a SOAnswerCheck, criteria []string) (SOAnswerCheck, string, bool) {
	q := soQuestion{Type: "choice", Criteria: make(map[string]string, len(criteria))}
	for _, c := range criteria {
		q.Criteria[c] = c
	}
	v, reason, ok := validSOAnswer(soAnswer{Type: a.Type, Choice: a.Choice, Confidence: a.Confidence,
		Noul: a.Noul, Probabilities: a.Probabilities}, q)
	if ok && lowMarginProb(v.Probabilities) {
		reason, ok = "invalid_probabilities", false
	}
	return SOAnswerCheck{Type: v.Type, Choice: v.Choice, Confidence: v.Confidence,
		Noul: v.Noul, Probabilities: v.Probabilities}, reason, ok
}

// StrictSOObject decodes one size-capped SO JSON object with duplicate,
// case-variant, unknown-key and trailing-data rejection. Used by the release
// and final gates; allowlist nil accepts every exact-case top-level key.
func StrictSOObject(raw []byte, allowlist map[string]bool) (map[string]json.RawMessage, error) {
	fields, err := strictObject(raw, 1<<20, nil)
	if err != nil {
		return nil, err
	}
	if allowlist != nil {
		for k := range fields {
			if !allowlist[k] {
				return nil, fmt.Errorf("unknown key %q", k)
			}
		}
	}
	return fields, nil
}
