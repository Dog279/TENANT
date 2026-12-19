package route

import (
	"errors"
	"fmt"

	"tenant/internal/model"
)

var (
	ErrInvalidClassifierLabel = errors.New("route: policy: invalid classifier label")
	ErrInvalidPolicyInput     = errors.New("route: policy: invalid input")
)

const (
	LongPromptTokens = 3500

	DefaultNeverCloud          = true
	DefaultMinComplexityForBig = 4
	DefaultStickySession       = true
)

type Tier string

const (
	TierSmall Tier = "small"
	TierBig   Tier = "big"
)

type Override string

const (
	OverrideNone  Override = ""
	OverrideBig   Override = "big"
	OverrideLocal Override = "local"
)

type PolicyReason string

const (
	ReasonForceProfile      PolicyReason = "force_profile"
	ReasonOperatorBig       PolicyReason = "operator_big"
	ReasonOperatorLocal     PolicyReason = "operator_local"
	ReasonNoLocalTarget     PolicyReason = "no_local_target"
	ReasonNeverCloud        PolicyReason = "never_cloud"
	ReasonStickySession     PolicyReason = "sticky_session"
	ReasonLongPrompt        PolicyReason = "long_prompt"
	ReasonMinComplexity     PolicyReason = "min_complexity_for_big"
	ReasonClassifierLabel   PolicyReason = "classifier_label"
	ReasonContextBudget     PolicyReason = "downswitch_context_budget"
	ReasonClassifierFailure PolicyReason = "classifier_failure"
	ReasonBreakerOpen       PolicyReason = "breaker_open"
)

type Target struct {
	Tier              Tier
	Role              model.Role
	ProfileID         string
	Local             bool
	OperationalBudget int
}

type PolicyInput struct {
	Signal    Signal
	EstTokens int

	Small Target
	Big   Target
	Force *Target

	Override             Override
	NeverCloud           bool
	MinComplexityForBig  int
	StickySession        bool
	StickyTier           Tier
	PriorTier            Tier
	RunningContextTokens int
	RunningContextKnown  bool

	Candidates []Candidate
}

type PolicyResult struct {
	Label          string
	Tier           Tier
	Target         Target
	Clamped        bool
	Reason         string
	PrivacyPierced bool
}

type Policy struct{}

func (Policy) Apply(in PolicyInput) (PolicyResult, error) {
	small := withTier(in.Small, TierSmall)
	big := withTier(in.Big, TierBig)

	switch in.Override {
	case OverrideBig:
		if in.NeverCloud && !big.Local {
			return makePolicyResult(small, in.Signal.Label, ReasonNeverCloud, true, false), nil
		}
		return makePolicyResult(big, in.Signal.Label, ReasonOperatorBig, true, false), nil
	case OverrideLocal:
		if big.Local {
			return makePolicyResult(big, in.Signal.Label, ReasonOperatorLocal, true, false), nil
		}
		if small.Local {
			return makePolicyResult(small, in.Signal.Label, ReasonOperatorLocal, true, false), nil
		}
		return makePolicyResult(small, in.Signal.Label, ReasonNoLocalTarget, true, false), nil
	case OverrideNone:
	default:
		return PolicyResult{}, fmt.Errorf("%w: operator override %q", ErrInvalidPolicyInput, in.Override)
	}

	if in.Force != nil {
		force := *in.Force
		if force.ProfileID == "" || force.Role == "" {
			return PolicyResult{}, fmt.Errorf("%w: force target requires profile and role", ErrInvalidPolicyInput)
		}
		if force.Tier == "" {
			force.Tier = TierBig
		}
		return makePolicyResult(force, in.Signal.Label, ReasonForceProfile, true,
			in.NeverCloud && !force.Local), nil
	}

	if in.StickySession && (in.StickyTier == TierSmall || in.StickyTier == TierBig) {
		target := small
		if in.StickyTier == TierBig {
			target = big
		}
		return finalizeSelection(in, small, big, target, ReasonStickySession, true)
	}

	if in.EstTokens > LongPromptTokens {
		return finalizeSelection(in, small, big, big, ReasonLongPrompt, true)
	}

	minComplexity := in.MinComplexityForBig
	if minComplexity <= 0 {
		minComplexity = DefaultMinComplexityForBig
	}

	var target Target
	var reason PolicyReason
	switch in.Signal.Label {
	case string(TierSmall):
		target, reason = small, ReasonClassifierLabel
	case string(TierBig):
		if in.Signal.Complexity < minComplexity {
			target, reason = small, ReasonMinComplexity
		} else {
			target, reason = big, ReasonClassifierLabel
		}
	default:
		return PolicyResult{}, fmt.Errorf("%w %q", ErrInvalidClassifierLabel, in.Signal.Label)
	}

	return finalizeSelection(in, small, big, target, reason, false)
}

func finalizeSelection(in PolicyInput, small, big, target Target, reason PolicyReason, explicit bool) (PolicyResult, error) {
	if target.Tier == TierSmall && in.PriorTier == TierBig &&
		(!in.RunningContextKnown || small.OperationalBudget <= 0 || in.RunningContextTokens > small.OperationalBudget) {
		if in.NeverCloud && !big.Local {
			return makePolicyResult(small, in.Signal.Label, ReasonNeverCloud, true, false), nil
		}
		return makePolicyResult(big, in.Signal.Label, ReasonContextBudget, true, false), nil
	}
	if target.Tier == TierBig && in.NeverCloud && !target.Local {
		return makePolicyResult(small, in.Signal.Label, ReasonNeverCloud, true, false), nil
	}
	return makePolicyResult(target, in.Signal.Label, reason, explicit, false), nil
}

func withTier(target Target, tier Tier) Target {
	target.Tier = tier
	return target
}

func makePolicyResult(target Target, classifierLabel string, reason PolicyReason, explicit, pierced bool) PolicyResult {
	clamped := explicit || classifierLabel == "" || classifierLabel != string(target.Tier) || reason != ReasonClassifierLabel
	return PolicyResult{
		Label: string(target.Tier), Tier: target.Tier, Target: target,
		Clamped: clamped, Reason: string(reason), PrivacyPierced: pierced,
	}
}
