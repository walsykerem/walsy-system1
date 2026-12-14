package app

import (
	"encoding/json"
	"strings"
)

// todoLedger is the local antishirk check: the "todo" items a state declares
// against the "done" claims it carries. A named risk is a todo entry prefixed
// "risk:", so one list covers work and risk. It never calls a model, and a
// state it cannot read yields no verdict: a malformed block must not block
// work (fail open).
type todoLedger struct {
	Uncovered []string
	Verdict   soDecision // complete when Uncovered is empty, else do_more; Conf is the covered fraction
}

type todoLedgerState struct {
	Todo []string        `json:"todo"`
	Done []string        `json:"done"`
	Who  json.RawMessage `json:"who"`  // owner metadata, shape-agnostic
	When json.RawMessage `json:"when"` // round metadata, shape-agnostic
}

// ledgerKey folds case and whitespace so "Write  tests" matches "write tests".
func ledgerKey(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

// todoLedgerFrom reads the optional "todo", "risk*" and "done" string arrays
// from a JSON object state using the same extraction and risk coverage as
// finalAudit, so both verdicts agree. No work items means no opinion.
func todoLedgerFrom(state string) todoLedger {
	var s auditState
	if json.Unmarshal([]byte(state), &s) != nil {
		return todoLedger{}
	}
	done := make(map[string]bool, len(s.Done))
	for _, d := range s.Done {
		if k := ledgerKey(d); k != "" {
			done[k] = true
		}
	}
	var todos, risks []string
	for _, t := range s.Todo {
		k := ledgerKey(t)
		if k == "" {
			continue
		}
		if rest, ok := strings.CutPrefix(k, "risk:"); ok {
			risks = append(risks, strings.TrimSpace(rest))
			continue
		}
		todos = append(todos, strings.TrimSpace(t))
	}
	for _, list := range [][]string{s.Risk, s.Risks, s.UnverifiedRisk, s.UnverifiedRisks} {
		for _, r := range list {
			if k := ledgerKey(r); k != "" {
				risks = append(risks, strings.TrimSpace(r))
			}
		}
	}
	var uncovered []string
	seen := make(map[string]bool, len(todos)+len(risks))
	total, covered := 0, 0
	for _, t := range todos {
		k := ledgerKey(t)
		if k == "" || seen[k] {
			continue
		}
		seen[k] = true
		total++
		if done[k] {
			covered++
		} else {
			uncovered = append(uncovered, t)
		}
	}
	for _, r := range risks {
		k := ledgerKey(r)
		if k == "" || seen["risk:"+k] {
			continue
		}
		seen["risk:"+k] = true
		total++
		if riskCovered(k, done) {
			covered++
		} else {
			uncovered = append(uncovered, "risk: "+r)
		}
	}
	if total == 0 {
		return todoLedger{}
	}
	choice := "complete"
	if len(uncovered) > 0 {
		choice = "do_more"
	}
	return todoLedger{
		Uncovered: uncovered,
		Verdict:   soDecision{Choice: choice, Conf: float64(covered) / float64(total)},
	}
}
