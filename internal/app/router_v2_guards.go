package app

import (
	"time"
)

// routeV2Guarded runs the V2 guards that depend on runtime state: per-scope
// desired config, hard input caps, quota admission, envelope score and a per-
// call deadline. V1 callers never reach it.
func routeV2RolloutKey(state string, e stateEnvelope) string {
	if e.SessionID != "" {
		return e.SessionID
	}
	return state
}

func routeV2Guarded(state string, e stateEnvelope, set CandidateSet, policy RouterPolicy, ask func(string, soQuestion) soDecision) (routeResult, bool) {
	if len(set.Items) == 0 {
		return routeResult{}, false
	}
	if !SelectRollout(policy.Rollout, routeV2RolloutKey(state, e)) {
		return routeResult{}, false
	}
	shadow := policy.Rollout.Mode == "shadow"
	scope, ok := NormalizeRouterScope(e.Scope)
	if !ok {
		if shadow {
			return routerV2ShadowGuard("scope", set, policy)
		}
		return routerV2GuardResult("scope", set, policy, nil), true
	}
	cfg, cfgErr := routerScopeConfigFor(scope)
	if cfgErr != nil {
		if shadow {
			return routerV2ShadowGuard(routerReasonScopeConfig, set, policy)
		}
		routerLocalMeter.Observe(scope, 0, true, false)
		return routerV2GuardResult(routerReasonScopeConfig, set, policy, nil), true
	}
	desired := cfg.Desired
	if desired.MaxInputBytes > 0 {
		policy.MaxInputBytes = desired.MaxInputBytes
	}
	if desired.MaxInputTokens > 0 {
		policy.MaxInputTokens = desired.MaxInputTokens
	}
	if desired.TimeoutMS > 0 {
		policy.TimeoutMS = desired.TimeoutMS
	}
	if desired.MinEnvelopeScore > 0 {
		policy.MinEnvelopeScore = desired.MinEnvelopeScore
	}
	quota := desired.Quota
	if policy.MaxInputBytes > 0 && len(state) > policy.MaxInputBytes {
		if shadow {
			return routerV2ShadowGuard(routerReasonInputCap, set, policy)
		}
		routerLocalMeter.Observe(scope, 0, true, false)
		return routerV2GuardResult(routerReasonInputCap, set, policy, nil), true
	}
	tokens := RouterEnvelopeTokens(state)
	if policy.MaxInputTokens > 0 && tokens > policy.MaxInputTokens {
		if shadow {
			return routerV2ShadowGuard(routerReasonInputCap, set, policy)
		}
		routerLocalMeter.Observe(scope, tokens, true, false)
		return routerV2GuardResult(routerReasonInputCap, set, policy, nil), true
	}
	if shadow {
		return routeV2(state, e, set, policy, ask)
	}
	lease, reason := routerAdmission.Admit(scope, "", tokens, quota, time.Now())
	if reason != "" {
		routerLocalMeter.Observe(scope, tokens, true, false)
		return routerV2GuardResult(routerReasonQuota+"_"+reason, set, policy, nil), true
	}
	defer lease.Release()
	if policy.MinEnvelopeScore > 0 {
		score := EnvelopeScore(state, scope, routerLocalMeter, quota)
		if score < policy.MinEnvelopeScore {
			routerLocalMeter.Observe(scope, tokens, true, false)
			return routerV2GuardResult(routerReasonEnvelope, set, policy, nil), true
		}
	}
	if policy.TimeoutMS > 0 {
		ask = routerTimeoutAsk(ask, time.Duration(policy.TimeoutMS)*time.Millisecond)
	}
	r, handled := routeV2(state, e, set, policy, ask)
	if !handled {
		return r, false
	}
	if soMode() == soModeEnforcing && r.Router != nil && !r.Router.IsSelected() {
		switch {
		case r.Router.Reason == "so-noul":
			recordDecisionReason("so-noul")
			r.Decision = decPass
			r.Reason = "so-noul"
			r.Steer = withSteer("blocked", SteerText("so-noul", ""))
		case r.Router.Status == RouterNeedsConfirmation:
			r.Decision = decDeny
			r.Reason = "router-v2-" + routerReasonConfirmation
		default:
			r.Decision = decDeny
			r.Reason = "router-v2-" + string(r.Router.Status)
		}
	}
	selected := r.Router != nil && r.Router.IsSelected()
	routerLocalMeter.Observe(scope, tokens, !selected, selected)
	return r, true
}

// routerScopeConfigFor reads the per-scope config. A malformed or unsafe file
// is an error, never a silent fallback to the permissive default: the caller
// denies the request instead.
func routerScopeConfigFor(scope string) (RouterScopeConfig, error) {
	path, err := RouterScopeConfigPath()
	if err != nil {
		return RouterScopeConfig{}, err
	}
	f, err := LoadRouterScopeConfig(path)
	if err != nil {
		return RouterScopeConfig{}, err
	}
	return f.ForScope(scope), nil
}

// routerV2ShadowGuard records a shadow guard refusal and leaves the request on
// V1, so a shadow rollout never blocks or skips the live decision.
func routerV2ShadowGuard(reason string, set CandidateSet, policy RouterPolicy) (routeResult, bool) {
	recordShadowDecision(RouterDecision{
		Status:       RouterNoDecision,
		Reason:       reason,
		SnapshotHash: set.SnapshotHash,
		PolicyHash:   policy.Hash(),
		Candidates:   set.IDs(),
	})
	return routeResult{}, false
}

func routerV2GuardResult(reason string, set CandidateSet, policy RouterPolicy, extra []string) routeResult {
	dec := RouterDecision{
		Status:       RouterNoDecision,
		Reason:       reason,
		SnapshotHash: set.SnapshotHash,
		PolicyHash:   policy.Hash(),
		Candidates:   set.IDs(),
	}
	r := passResult("router-v2-"+reason, true)
	if soMode() == soModeEnforcing {
		// A failed V2 guard (quota, input cap, scope config, envelope) is a
		// hard limit: enforcing mode refuses instead of relaying the frame.
		r.Decision = decDeny
	}
	r.Router = &dec
	return r
}

// routerTimeoutAsk bounds one scoring call. The spawned ask may outlive the
// reply (same as advisory SO work), but its answer is discarded.
func routerTimeoutAsk(ask func(string, soQuestion) soDecision, d time.Duration) func(string, soQuestion) soDecision {
	return func(state string, q soQuestion) soDecision {
		ch := make(chan soDecision, 1)
		go func() { ch <- ask(state, q) }()
		select {
		case d := <-ch:
			return d
		case <-time.After(d):
			return soDecision{TimedOut: true}
		}
	}
}
