package docrender

import (
	"slices"
	"strings"
	"testing"
)

func TestShares_WhatASmallFileLeavesGoesToTheOthers(t *testing.T) {
	text := func(sizes ...int) (out []string) {
		for _, n := range sizes {
			out = append(out, strings.Repeat("é", n))
		}
		return out
	}
	for _, tc := range []struct {
		sizes       []int
		each, total int
		want        []int
	}{
		{nil, 10, 10, []int{}},
		{[]int{5, 0, 3}, 10, 10, []int{5, 0, 3}},
		{[]int{100, 100, 4}, 50, 60, []int{28, 28, 4}},
		{[]int{100, 4, 100}, 20, 60, []int{20, 4, 20}},
		{[]int{7, 7, 7}, 10, 10, []int{3, 3, 4}},
	} {
		if got := Shares(text(tc.sizes...), tc.each, tc.total); !slices.Equal(got, tc.want) {
			t.Errorf("%v, each %d of %d: %v, want %v", tc.sizes, tc.each, tc.total, got, tc.want)
		}
	}
}
