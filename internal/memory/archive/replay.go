package archive

import (
	"bytes"
	"encoding/binary"
	"strconv"
	"unicode/utf8"
)

const (
	replayNewest    = 2048
	resultHeadBytes = 4 << 10
	escapeMax       = 6
)

type Replay struct {
	Bytes  int
	Prompt int
	Since  int
	Newest []Replayed
}

type Replayed struct {
	Role  string
	Bytes int
}

func (ix *SessionIndex) SetResultCap(bytes int) {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	if ix.resultCap == bytes {
		return
	}
	ix.resultCap = bytes
	for _, f := range ix.files {
		f.scan = nil
	}
}

func (r *Replay) put(role string, n int) {
	n += len(role)
	r.Bytes += n
	r.Since += n
	if len(r.Newest) >= 2*replayNewest {
		r.Newest = append(r.Newest[:0], r.Newest[len(r.Newest)-replayNewest+1:]...)
	}
	r.Newest = append(r.Newest, Replayed{role, n})
}

func (r *Replay) join(later Replay) {
	r.Bytes += later.Bytes
	r.Since += later.Since
	if later.Prompt > 0 {
		r.Prompt, r.Since = later.Prompt, later.Since
	}
	all := append(r.Newest, later.Newest...)
	r.Newest = all[max(0, len(all)-replayNewest):]
}

func (r *Replay) addMessage(l sessionLine) {
	n := len(l.Content)
	for _, c := range l.ToolCalls {
		n += len(c.Name) + len(c.Arguments)
	}
	if n == 0 {
		return
	}
	switch l.Role {
	case "user":
		r.put("user", n)
	case "assistant":
		if l.PromptTokens > 0 && l.PromptTokens <= MaxPromptTokens {
			r.Prompt, r.Since = l.PromptTokens, 0
		}
		r.put("assistant", n)
	}
}

func resultBytesKept(limit int) int {
	if limit <= 0 || limit > sessionLineMax/escapeMax {
		return sessionLineMax
	}
	return min(limit*escapeMax+resultHeadBytes, sessionLineMax)
}

func (r *Replay) addResult(line []byte, limit int) {
	_, rest, ok := bytes.Cut(line, []byte(`"tool_result":{"call_id":"`))
	if !ok {
		return
	}
	id, rest, ok := bytes.Cut(rest, []byte{'"'})
	if !ok || len(id) == 0 || bytes.Contains(id, []byte(".script-")) {
		return
	}
	n := 0
	if text, has := bytes.CutPrefix(rest, []byte(`,"content":"`)); has {
		n = stringBytes(text, limit)
	}
	r.put("tool", n)
}

func stringBytes(text []byte, limit int) int {
	n := 0
	for i := 0; i < len(text) && text[i] != '"' && (limit <= 0 || n < limit); i++ {
		if text[i] != '\\' {
			n++
			for i+9 <= len(text) && plainWord(binary.LittleEndian.Uint64(text[i+1:])) {
				i, n = i+8, n+8
			}
			continue
		}
		i++
		if i+escapeMax-1 > len(text) || text[i] != 'u' {
			n++
			continue
		}
		n += escapedRune(string(text[i+1 : i+escapeMax-1]))
		i += escapeMax - 2
	}
	if limit > 0 {
		return min(n, limit)
	}
	return n
}

func plainWord(w uint64) bool {
	const ones, highs = 0x0101010101010101, 0x8080808080808080
	quote, slash := w^(ones*'"'), w^(ones*'\\')
	return ((quote-ones)&^quote|(slash-ones)&^slash)&highs == 0
}

func escapedRune(hex string) int {
	v, err := strconv.ParseUint(hex, 16, 16)
	if err != nil || utf8.RuneLen(rune(v)) < 0 {
		return utf8.UTFMax - 1
	}
	return utf8.RuneLen(rune(v))
}
