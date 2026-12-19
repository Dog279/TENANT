package imessage

import (
	"bytes"
	"encoding/binary"
	"unicode/utf16"
	"unicode/utf8"
)

const unsupportedMessage = "[unsupported message]"

func decodeAttributedBody(blob []byte) string {
	if s, ok := parseAttributedBody(blob); ok {
		return s
	}
	return unsupportedMessage
}

var stringClassMarkers = [][]byte{
	[]byte("NSString"),
	[]byte("NSMutableString"),
}

func parseAttributedBody(blob []byte) (string, bool) {
	if len(blob) == 0 {
		return "", false
	}
	start := classNameEnd(blob)
	if start < 0 {
		return "", false
	}
	p := -1
	for i := start; i+2 < len(blob); i++ {
		if blob[i] == 0x84 && blob[i+1] == 0x01 {
			p = i + 2
			break
		}
	}
	if p < 0 || p >= len(blob) {
		return "", false
	}
	typeChar := blob[p]
	p++
	if typeChar != '+' && typeChar != '*' {
		return "", false
	}
	n, next, ok := readVarLen(blob, p)
	if !ok || n < 0 || next+n > len(blob) {
		return "", false
	}
	raw := blob[next : next+n]
	if utf8.Valid(raw) {
		return string(raw), true
	}
	if s, ok := decodeUTF16LE(raw); ok {
		return s, true
	}
	return "", false
}

func classNameEnd(blob []byte) int {
	best := -1
	for _, marker := range stringClassMarkers {
		if i := bytes.Index(blob, marker); i >= 0 {
			end := i + len(marker)
			if best < 0 || end < best {
				best = end
			}
		}
	}
	return best
}

func readVarLen(b []byte, p int) (val int, next int, ok bool) {
	if p < 0 || p >= len(b) {
		return 0, p, false
	}
	switch c := b[p]; c {
	case 0x81:
		if p+3 > len(b) {
			return 0, p, false
		}
		return int(binary.LittleEndian.Uint16(b[p+1 : p+3])), p + 3, true
	case 0x82:
		if p+5 > len(b) {
			return 0, p, false
		}
		return int(binary.LittleEndian.Uint32(b[p+1 : p+5])), p + 5, true
	default:
		if c >= 0x80 {
			return 0, p, false
		}
		return int(c), p + 1, true
	}
}

func decodeUTF16LE(b []byte) (string, bool) {
	if len(b) == 0 || len(b)%2 != 0 {
		return "", false
	}
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = binary.LittleEndian.Uint16(b[i*2:])
	}
	return string(utf16.Decode(u)), true
}
