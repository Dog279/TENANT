package imessage

import "strings"

const maxBubbleSize = 1000

func chunkParagraphs(text string, maxSize int) []string {
	if maxSize <= 0 {
		maxSize = maxBubbleSize
	}
	if runeLen(text) <= maxSize {
		return []string{text}
	}

	paras := strings.Split(text, "\n\n")

	var chunks []string
	var cur strings.Builder
	curLen := 0

	flush := func() {
		if cur.Len() > 0 {
			chunks = append(chunks, cur.String())
			cur.Reset()
			curLen = 0
		}
	}

	for _, p := range paras {
		pLen := runeLen(p)

		if pLen > maxSize {
			flush()
			chunks = append(chunks, splitWords(p, maxSize)...)
			continue
		}

		joinLen := 0
		if curLen > 0 {
			joinLen = 2
		}
		if curLen > 0 && curLen+joinLen+pLen > maxSize {
			flush()
			joinLen = 0
		}
		if curLen > 0 {
			cur.WriteString("\n\n")
			curLen += 2
		}
		cur.WriteString(p)
		curLen += pLen
	}
	flush()

	if len(chunks) == 0 {
		return []string{text}
	}
	return chunks
}

func splitWords(p string, maxSize int) []string {
	words := strings.Fields(p)
	if len(words) == 0 {
		return []string{p}
	}
	var out []string
	var cur strings.Builder
	curLen := 0

	flush := func() {
		if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
			curLen = 0
		}
	}

	for _, w := range words {
		wLen := runeLen(w)
		if wLen > maxSize {
			flush()
			out = append(out, splitRunes(w, maxSize)...)
			continue
		}
		joinLen := 0
		if curLen > 0 {
			joinLen = 1
		}
		if curLen > 0 && curLen+joinLen+wLen > maxSize {
			flush()
			joinLen = 0
		}
		if curLen > 0 {
			cur.WriteString(" ")
			curLen++
		}
		cur.WriteString(w)
		curLen += wLen
	}
	flush()
	return out
}

func splitRunes(s string, maxSize int) []string {
	rs := []rune(s)
	if len(rs) <= maxSize {
		return []string{s}
	}
	var out []string
	for i := 0; i < len(rs); i += maxSize {
		end := i + maxSize
		if end > len(rs) {
			end = len(rs)
		}
		out = append(out, string(rs[i:end]))
	}
	return out
}

func runeLen(s string) int {
	n := 0
	for range s {
		n++
	}
	return n
}
