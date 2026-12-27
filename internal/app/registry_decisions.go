package app

import (
	_ "embed"
	"encoding/json"
	"sync"
)

// decision_items.json is the 58-item decision registry (data only: each item
// carries the question, its label set, which labels may proceed, and whether
// it is irreversible or forbidden to ask about at all).
//
//go:embed decision_items.json
var decisionItemsJSON []byte

type decisionItem struct {
	ID           string            `json:"id"`
	Group        string            `json:"group"`
	Gate         bool              `json:"gate"`
	Irreversible bool              `json:"irreversible"`
	Provisional  bool              `json:"provisional"`
	Requirement  string            `json:"requirement"`
	StateFields  []string          `json:"state_fields"`
	Threshold    float64           `json:"threshold"` // 0 = use the global gate
	Q            decisionQ         `json:"q"`
	Proceed      []string          `json:"proceed"`
	Action       map[string]string `json:"action"`
}

type decisionQ struct {
	Instructions string            `json:"instructions"`
	Labels       map[string]string `json:"labels"`
}

var (
	decisionOnce  sync.Once
	decisionIndex map[string]decisionItem
)

func loadDecisionItems() map[string]decisionItem {
	decisionOnce.Do(func() {
		decisionIndex = parseDecisionItems(decisionItemsJSON)
	})
	return decisionIndex
}

// parseDecisionItems fails loud on a malformed embedded registry: silently
// degrading to an empty map would turn every item gate into a pass-through.
func parseDecisionItems(raw []byte) map[string]decisionItem {
	var f struct {
		Items []decisionItem `json:"items"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		panic("decision_items.json is malformed: " + err.Error())
	}
	index := make(map[string]decisionItem, len(f.Items))
	for _, it := range f.Items {
		if it.ID == "" {
			panic("decision_items.json has an item with an empty id")
		}
		if _, dup := index[it.ID]; dup {
			panic("decision_items.json has duplicate item id: " + it.ID)
		}
		index[it.ID] = it
	}
	return index
}

func decisionItemFor(id string) (decisionItem, bool) {
	if id == "" {
		return decisionItem{}, false
	}
	it, ok := loadDecisionItems()[id]
	return it, ok
}

// admits is the registry's proceed list, not the model's opinion. A label
// outside the list never reaches the typed decision layer.
func (it decisionItem) admits(choice string) bool {
	for _, p := range it.Proceed {
		if p == choice {
			return true
		}
	}
	return false
}

// threshold clamps the item's own cut to the global gate: a measured per-item
// value may lower the bar, never raise it above the global rule.
func (it decisionItem) threshold(global float64) float64 {
	if it.Threshold > 0 && it.Threshold < global {
		return it.Threshold
	}
	return global
}

// question is the item's own question: instructions plus its exact label set,
// so an answer must be one of the item's labels (the SO hub enforces that).
func (it decisionItem) question() soQuestion {
	// YC7: only trust-boundary fields gate a question; every decision item
	// declares state_fields, so gating on all of them would suppress every
	// ordinary (non-JSON) SO call.
	var requires []string
	for _, f := range it.StateFields {
		if f == "untrusted_text" || f == "tool_output" {
			requires = append(requires, f)
		}
	}
	return soQuestion{Type: "choice", Instructions: it.Q.Instructions, Criteria: it.Q.Labels, Requires: requires}
}
