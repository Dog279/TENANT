package improve

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	jobMinChars = 40
	jobMaxChars = 20000
)

var operatorSources = []string{"tui", "dashboard", "headless"}

type JobPick struct {
	Max       int
	Available func(tool string) bool
	Known     map[string]bool
	OnSkip    func(c Case, why string)
}

func RequestHash(request string) string {
	sum := sha256.Sum256([]byte(request))
	return hex.EncodeToString(sum[:3])
}

func PickJobs(cases []Case, opt JobPick) []Case {
	sorted := slices.Clone(cases)
	slices.SortStableFunc(sorted, jobOrder)
	seen := map[string]bool{}
	var trouble, ordinary []Case
	for _, c := range sorted {
		hash := RequestHash(c.Prompt)
		if opt.Known[hash] {
			continue
		}
		why := opt.unfit(c)
		if why == "" && seen[hash] {
			why = "another turn asks the same"
		}
		if why != "" {
			opt.skip(why, c)
			continue
		}
		seen[hash] = true
		if c.Trouble {
			trouble = append(trouble, c)
		} else {
			ordinary = append(ordinary, c)
		}
	}
	limit := max(opt.Max, 0)
	fromTrouble := min(len(trouble), (2*limit+2)/3)
	fromOrdinary := min(len(ordinary), limit-fromTrouble)
	why := "at most two thirds of the limit may be turns in trouble"
	if fromTrouble+fromOrdinary == limit {
		why = fmt.Sprintf("over the limit of %d", limit)
	}
	opt.skip(why, trouble[fromTrouble:]...)
	opt.skip(why, ordinary[fromOrdinary:]...)
	return append(trouble[:fromTrouble:fromTrouble], ordinary[:fromOrdinary]...)
}

func jobOrder(a, b Case) int {
	switch {
	case a.Trouble && !b.Trouble:
		return -1
	case b.Trouble && !a.Trouble:
		return 1
	case a.Trouble && a.Weight != b.Weight:
		return cmp.Compare(b.Weight, a.Weight)
	}
	return b.At.Compare(a.At)
}

func (p JobPick) skip(why string, cases ...Case) {
	if p.OnSkip == nil {
		return
	}
	for _, c := range cases {
		p.OnSkip(c, why)
	}
}

func (p JobPick) unfit(c Case) string {
	n := utf8.RuneCountInString(strings.TrimSpace(c.Prompt))
	switch {
	case c.Source == "":
		return "no run record says where it came from"
	case !slices.Contains(operatorSources, c.Source):
		return "it came from " + c.Source + ", not from you"
	case strings.TrimSpace(c.Answer) == "":
		return "it has no final answer"
	case n < jobMinChars:
		return fmt.Sprintf("the request is shorter than %d characters", jobMinChars)
	case n > jobMaxChars:
		return fmt.Sprintf("the request is longer than %d characters", jobMaxChars)
	}
	for _, tool := range c.Tools {
		if p.Available == nil || !p.Available(tool) {
			return "it used " + tool + ", which a check run does not have"
		}
	}
	return ""
}
