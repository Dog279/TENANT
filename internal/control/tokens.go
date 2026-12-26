package control

import (
	"math"
	"strconv"
	"strings"
)

func Tokens(n int) string {
	if n < 1000 {
		return strconv.Itoa(n)
	}
	v, unit := float64(n)/1000, "K"
	for _, next := range []string{"M", "B", "T"} {
		if v < 999.5 {
			break
		}
		v, unit = v/1000, next
	}
	places := 0
	switch {
	case v < 10 && unit != "K":
		places = 2
	case v < 10, v < 100 && unit != "K":
		places = 1
	}
	if places == 0 {
		return strconv.FormatFloat(math.Round(v), 'f', 0, 64) + unit
	}
	return strings.TrimSuffix(strings.TrimRight(strconv.FormatFloat(v, 'f', places, 64), "0"), ".") + unit
}
