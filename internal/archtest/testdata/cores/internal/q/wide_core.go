// +gobra

package q

import (
	"os"
	"strings"
)

type Token struct{ n int }

type loose int

func first[T any](xs []T) T { return xs[0] }

func home() string { return strings.TrimSpace(os.Getenv("HOME")) }
