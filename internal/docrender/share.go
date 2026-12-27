package docrender

import (
	"cmp"
	"slices"
	"unicode/utf8"
)

func Cut(s string, n int) (string, int) {
	total := utf8.RuneCountInString(s)
	if total <= n {
		return s, 0
	}
	seen := 0
	for i := range s {
		if seen == n {
			return s[:i], total - n
		}
		seen++
	}
	return s, 0
}

func Shares(texts []string, each, total int) []int {
	out, order := make([]int, len(texts)), make([]int, len(texts))
	for i, text := range texts {
		out[i], order[i] = min(utf8.RuneCountInString(text), each), i
	}
	slices.SortStableFunc(order, func(a, b int) int { return cmp.Compare(out[a], out[b]) })
	for n, i := range order {
		out[i] = min(out[i], total/(len(order)-n))
		total -= out[i]
	}
	return out
}
