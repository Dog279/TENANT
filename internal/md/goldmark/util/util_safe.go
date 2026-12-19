//go:build appengine || js

package util

func BytesToReadOnlyString(b []byte) string {
	return string(b)
}

func StringToReadOnlyBytes(s string) []byte {
	return []byte(s)
}
