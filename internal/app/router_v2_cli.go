package app

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
)

const routerCLIMaxInputBytes = 8 << 20

type routerCLIInput struct {
	Candidates       []Candidate        `json:"candidates"`
	Policy           *RouterPolicy      `json:"policy"`
	ActorPermissions []string           `json:"actor_permissions"`
	Signals          *ContentSignals    `json:"signals,omitempty"`
	Scores           map[string]float64 `json:"scores"`
	State            string             `json:"state,omitempty"`
	// CallSO is read only by the dashboard route-test endpoint.
	CallSO bool `json:"call_so,omitempty"`
}

// RunRouterCLI is the offline router entry point. It only emits a typed
// decision; receipts and raw traces are written by callers that opt in.
// mergeRouterInputSignals keeps production signal parity for offline callers:
// explicit flags may add signals, but cannot erase the deterministic codes
// derived from the supplied state text.
func mergeRouterInputSignals(state string, explicit *ContentSignals) *ContentSignals {
	if state == "" && explicit == nil {
		return nil
	}
	out := &ContentSignals{}
	if state != "" {
		out = deriveContentSignals(state)
	}
	if explicit != nil {
		out.PII = out.PII || explicit.PII
		out.Safety = out.Safety || explicit.Safety
		out.Jailbreak = out.Jailbreak || explicit.Jailbreak
		out.Feedback = out.Feedback || explicit.Feedback
		if explicit.Complexity != "" {
			out.Complexity = explicit.Complexity
		}
	}
	return out
}

func RunRouterCLI(args []string, in io.Reader, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("walsy-router", flag.ContinueOnError)
	fs.SetOutput(errOut)
	manifestPath := fs.String("manifest", "", "candidate manifest JSON")
	policyPath := fs.String("policy", "", "router policy JSON")
	inputPath := fs.String("input", "", "decision input JSON, '-' for stdin")
	check := fs.Bool("check", false, "validate manifest and policy")
	replay := fs.Bool("replay", false, "re-run staged selection from recorded scores")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}
	if fs.NArg() > 0 {
		fmt.Fprintln(errOut, "walsy-router: unexpected arguments")
		return 1
	}
	if *check {
		return routerCLICheck(*manifestPath, *policyPath, out, errOut)
	}
	input, err := readRouterCLIInput(*inputPath, in)
	if err != nil {
		fmt.Fprintf(errOut, "walsy-router: %v\n", err)
		return 1
	}
	policy, err := routerCLIPolicy(*policyPath, input.Policy)
	if err != nil {
		fmt.Fprintf(errOut, "walsy-router: %v\n", err)
		return 1
	}
	set := NewCandidateSet("cli", input.Candidates)
	if *manifestPath != "" {
		if err := validateRouterManifest(*manifestPath); err != nil {
			fmt.Fprintf(errOut, "walsy-router: %v\n", err)
			return 1
		}
		if set, err = DiscoverCandidateManifest(*manifestPath, NewCandidateSet("cli", nil)); err != nil {
			fmt.Fprintf(errOut, "walsy-router: %v\n", err)
			return 1
		}
	}
	signals := mergeRouterInputSignals(input.State, input.Signals)
	allowed, _ := FilterCandidatesWithSignals(set, policy, input.ActorPermissions, signals.Codes())
	allowed, _ = FilterHealthy(allowed)
	if *replay {
		filtered := NewCandidateSet("cli-replay", allowed)
		filtered.SnapshotHash = set.SnapshotHash
		filtered.ManifestHash = set.ManifestHash
		decision, err := ReplayRouterDecision(filtered, policy, input.Scores)
		if err != nil {
			fmt.Fprintf(errOut, "walsy-router: %v\n", err)
			return 1
		}
		if !decision.IsSelected() {
			if confirm := ConfirmationCandidatesWithSignals(set, policy, input.ActorPermissions, signals.Codes()); len(confirm) > 0 {
				decision.Status = RouterNeedsConfirmation
				decision.Reason = "confirmation_required"
				decision.Selected = confirm[0].ID
				decision.Candidates = candidateIDs(confirm)
			}
		}
		return writeRouterCLIDecision(decision, out, errOut)
	}
	scored := make([]Candidate, 0, len(allowed))
	for _, c := range allowed {
		if _, ok := input.Scores[c.ID]; ok {
			scored = append(scored, c)
		}
	}
	decision := RouterDecision{
		Status:       RouterNoDecision,
		Reason:       "no candidate at or above min_confidence",
		Candidates:   candidateIDs(scored),
		SnapshotHash: set.SnapshotHash,
		ManifestHash: set.ManifestHash,
		PolicyHash:   policy.Hash(),
		Stage:        "cli",
	}
	if best, score, ok := bestCandidate(allowed, input.Scores, policy); ok && score >= policy.MinConfidence {
		decision.Status = RouterSelected
		decision.Selected = best.ID
		decision.Confidence = score
		decision.Reason = "highest score at or above min_confidence"
	} else if confirm := ConfirmationCandidatesWithSignals(set, policy, input.ActorPermissions, signals.Codes()); len(confirm) > 0 {
		decision.Status = RouterNeedsConfirmation
		decision.Reason = "confirmation_required"
		decision.Selected = confirm[0].ID
		decision.Candidates = candidateIDs(confirm)
	}
	return writeRouterCLIDecision(decision, out, errOut)
}

// writeRouterCLIDecision is the shared exit path: 0 for a selection, 2 when the
// router abstained or needs confirmation.
func writeRouterCLIDecision(decision RouterDecision, out, errOut io.Writer) int {
	enc := json.NewEncoder(out)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(decision); err != nil {
		fmt.Fprintf(errOut, "walsy-router: encode decision: %v\n", err)
		return 1
	}
	if decision.IsSelected() {
		return 0
	}
	return 2
}

func routerCLIPolicy(path string, embedded *RouterPolicy) (RouterPolicy, error) {
	if path != "" {
		if _, err := os.Stat(path); err != nil {
			return RouterPolicy{}, fmt.Errorf("policy: %w", err)
		}
		return LoadRouterPolicy(path)
	}
	if embedded == nil {
		return DefaultRouterPolicy(), nil
	}
	if err := ValidateRouterPolicy(*embedded); err != nil {
		return RouterPolicy{}, err
	}
	return *embedded, nil
}

func readRouterCLIInput(path string, in io.Reader) (routerCLIInput, error) {
	var (
		b   []byte
		err error
	)
	switch path {
	case "", "-":
		b, err = io.ReadAll(io.LimitReader(in, routerCLIMaxInputBytes+1))
	default:
		f, openErr := os.Open(path)
		if openErr != nil {
			return routerCLIInput{}, openErr
		}
		defer f.Close()
		b, err = io.ReadAll(io.LimitReader(f, routerCLIMaxInputBytes+1))
	}
	if err != nil {
		return routerCLIInput{}, err
	}
	if len(b) > routerCLIMaxInputBytes {
		return routerCLIInput{}, errors.New("input exceeded size cap")
	}
	if len(trimSpaceBytes(b)) == 0 {
		return routerCLIInput{}, errors.New("empty input")
	}
	var input routerCLIInput
	if err := json.Unmarshal(b, &input); err != nil {
		return routerCLIInput{}, fmt.Errorf("input: %w", err)
	}
	return input, nil
}

func routerCLICheck(manifestPath, policyPath string, out, errOut io.Writer) int {
	if manifestPath == "" || policyPath == "" {
		fmt.Fprintln(errOut, "walsy-router: --check needs --manifest and --policy")
		return 1
	}
	if err := validateRouterManifest(manifestPath); err != nil {
		fmt.Fprintf(errOut, "walsy-router: %v\n", err)
		return 1
	}
	if _, err := os.Stat(policyPath); err != nil {
		fmt.Fprintf(errOut, "walsy-router: policy: %v\n", err)
		return 1
	}
	if _, err := LoadRouterPolicy(policyPath); err != nil {
		fmt.Fprintf(errOut, "walsy-router: %v\n", err)
		return 1
	}
	fmt.Fprintln(out, "ok")
	return 0
}

func validateRouterManifest(path string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("manifest: %w", err)
	}
	if len(b) > routerCLIMaxInputBytes {
		return errors.New("manifest exceeded size cap")
	}
	var man struct {
		Items []Candidate `json:"items"`
	}
	if err := json.Unmarshal(b, &man); err != nil {
		return fmt.Errorf("manifest: %w", err)
	}
	if len(man.Items) == 0 {
		return errors.New("manifest has no candidates")
	}
	seen := make(map[string]bool, len(man.Items))
	for _, c := range man.Items {
		if c.ID == "" {
			return errors.New("manifest candidate empty id")
		}
		if seen[c.ID] {
			return fmt.Errorf("manifest duplicate candidate id %q", c.ID)
		}
		seen[c.ID] = true
		if c.Digest != "" {
			if !routerV2HexDigest(c.Digest) {
				return fmt.Errorf("manifest digest rejected for %q", c.ID)
			}
			if c.Digest != routerCandidateDigest(c) {
				return fmt.Errorf("manifest digest mismatch for %q", c.ID)
			}
		}
		if c.SignedBy != "" && !safeMetaValue(c.SignedBy) {
			return fmt.Errorf("manifest signer rejected for %q", c.ID)
		}
	}
	return nil
}
