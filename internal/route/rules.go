package route

import (
	"fmt"
	"strings"

	"tenant/internal/model"
)

type RulePredicate struct {
	Domain        string
	ComplexityGTE int
	Math          *bool
	Code          *bool
}

type Rule struct {
	When RulePredicate
	Role model.Role
}

type Rules []Rule

func (rs Rules) Match(sig Signal) (Rule, bool) {
	for _, r := range rs {
		if r.When.matches(sig) {
			return r, true
		}
	}
	return Rule{}, false
}

func (p RulePredicate) matches(sig Signal) bool {
	if p.Domain != "" && !strings.EqualFold(p.Domain, sig.Domain) {
		return false
	}
	if p.ComplexityGTE > 0 && sig.Complexity < p.ComplexityGTE {
		return false
	}
	if p.Math != nil && *p.Math != sig.Math {
		return false
	}
	if p.Code != nil && *p.Code != sig.Code {
		return false
	}
	return true
}

func (p RulePredicate) empty() bool {
	return p.Domain == "" && p.ComplexityGTE == 0 && p.Math == nil && p.Code == nil
}

func (rs Rules) Validate() error {
	for i, r := range rs {
		if strings.TrimSpace(string(r.Role)) == "" {
			return fmt.Errorf("route: rules[%d]: role is required", i)
		}
		if r.When.empty() {
			return fmt.Errorf("route: rules[%d]: at least one predicate (domain, complexity_gte, math, code) is required", i)
		}
		if r.When.ComplexityGTE < 0 || r.When.ComplexityGTE > 5 {
			return fmt.Errorf("route: rules[%d]: complexity_gte %d must be between 1 and 5", i, r.When.ComplexityGTE)
		}
	}
	return nil
}
