package parser

import (
	"bytes"

	"tenant/internal/md/goldmark/ast"
	"tenant/internal/md/goldmark/text"
	"tenant/internal/md/goldmark/util"
)

type DelimiterProcessor interface {
	IsDelimiter(byte) bool

	CanOpenCloser(opener, closer *Delimiter) bool

	OnMatch(consumes int) ast.Node
}

type Delimiter struct {
	ast.Text

	CanOpen bool

	CanClose bool

	Length int

	OriginalLength int

	Char byte

	PreviousDelimiter *Delimiter

	NextDelimiter *Delimiter

	Processor DelimiterProcessor
}

func (d *Delimiter) Inline() {}

func (d *Delimiter) Dump(_ []byte) *ast.NodeDump {
	return ast.NewNodeDump(d, map[string]any{
		"CanOpen":        d.CanOpen,
		"CanClose":       d.CanClose,
		"OriginalLength": d.OriginalLength,
		"Char":           string(d.Char),
	})
}

var kindDelimiter = ast.NewNodeKind("Delimiter")

func (d *Delimiter) Kind() ast.NodeKind {
	return kindDelimiter
}

func (d *Delimiter) ConsumeCharacters(n int) {
	d.Length -= n
	d.Value = d.Value.WithStop(d.Value.Index().Start + d.Length)
}

func (d *Delimiter) CalcConsumption(closer *Delimiter) int {
	if (d.CanClose || closer.CanOpen) && (d.OriginalLength+closer.OriginalLength)%3 == 0 && closer.OriginalLength%3 != 0 {
		return 0
	}
	if d.Length >= 2 && closer.Length >= 2 {
		return 2
	}
	return 1
}

func (d *Delimiter) toText() {
	p := d.Parent()
	if r, ok := p.(interface {
		ReplaceChildInPlace(target, insertee ast.Node)
	}); ok {
		r.ReplaceChildInPlace(d, &d.Text)
		return
	}
	next := d.NextSibling()
	p.RemoveChild(d)
	if next != nil {
		p.InsertBefore(next, &d.Text)
	} else {
		p.AppendChild(&d.Text)
	}
}

func NewDelimiter(canOpen, canClose bool, length int, char byte, processor DelimiterProcessor) *Delimiter {
	return &Delimiter{
		CanOpen:        canOpen,
		CanClose:       canClose,
		Length:         length,
		OriginalLength: length,
		Char:           char,
		Processor:      processor,
	}
}

func IsLeftFlankingDelimiterRun(before, after rune) bool {
	afterIsWhitespace := util.IsSpaceRune(after)
	afterIsPunctuation := util.IsPunctRune(after)
	beforeIsWhitespace := util.IsSpaceRune(before)
	beforeIsPunctuation := util.IsPunctRune(before)
	return !afterIsWhitespace && (!afterIsPunctuation || beforeIsWhitespace || beforeIsPunctuation)
}

func IsRightFlankingDelimiterRun(before, after rune) bool {
	afterIsWhitespace := util.IsSpaceRune(after)
	afterIsPunctuation := util.IsPunctRune(after)
	beforeIsWhitespace := util.IsSpaceRune(before)
	beforeIsPunctuation := util.IsPunctRune(before)
	return !beforeIsWhitespace && (!beforeIsPunctuation || afterIsWhitespace || afterIsPunctuation)
}

type ParseDelimiterFunc = func(block text.Reader, minimum int, processor DelimiterProcessor, pc Context) ast.Node

func ParseDelimiter(block text.Reader, minimum int, processor DelimiterProcessor, pc Context) ast.Node {
	before := block.PrecedingCharacter()
	line, segment := block.PeekLine()
	if len(line) == 0 {
		return nil
	}
	c := line[0]
	if !processor.IsDelimiter(c) {
		return nil
	}
	j := 0
	for j < len(line) && line[j] == c {
		j++
	}
	if j < minimum {
		return nil
	}
	after := rune(' ')
	if j < len(line) {
		after = util.ToRune(line, j)
	}

	canOpen, canClose := parseDelimiterOpenClose(before, after, c)
	if !canOpen && !canClose {
		return consumeText(j)
	}

	if canOpen && j >= minimum && (!canClose || !hasSameCharOpener(pc, c)) {
		if fast := parseSimpleDelimitedText(block, line, segment, c, j, canOpen, canClose,
			processor, pc); fast != nil {
			return fast
		}
	}

	if pc.PendingDelimiters() >= MaxPendingDelimiters {
		return consumeText(j)
	}
	node := NewDelimiter(canOpen, canClose, j, c, processor)
	node.Value = text.NewSingleLineValueFromSegment(segment.WithStop(segment.Start+j), block.Decoder())
	block.Advance(j)
	pc.PushDelimiter(node)
	return node
}

const maxFastPathHops = 32

func parseSimpleDelimitedText(block text.Reader, line []byte, segment text.Segment,
	c byte, openerLen int, canOpen, canClose bool,
	processor DelimiterProcessor, pc Context) ast.Node {
	if !canOpen {
		return nil
	}
	pctx, ok := pc.(*parseContext)
	if !ok || pctx.inlineParsers == nil {
		return nil
	}
	parsers := pctx.inlineParsers

	scanStart := openerLen
	var absIdx, closerLen int
	for hops := 0; ; hops++ {
		idx := bytes.IndexByte(line[scanStart:], c)
		if idx < 0 || hops >= maxFastPathHops {
			return nil
		}
		absIdx = scanStart + idx

		k := absIdx
		for k < len(line) && line[k] == c {
			k++
		}
		closerLen = k - absIdx

		if closerLen > openerLen {
			return nil
		}

		if prev := line[absIdx-1]; prev == ' ' || prev == '\t' || prev == '\\' {
			scanStart = k
			continue
		}

		beforeRune := util.ToRune(line, absIdx-1)
		afterRune := rune(' ')
		if k < len(line) && line[k] != '\n' {
			afterRune = util.ToRune(line, k)
		}
		closerCanOpen, closerCanClose := parseDelimiterOpenClose(beforeRune, afterRune, c)
		if !closerCanClose {
			scanStart = k
			continue
		}
		if (canClose || closerCanOpen) && (openerLen+closerLen)%3 == 0 && closerLen%3 != 0 {
			return nil
		}
		break
	}

	k := absIdx + closerLen

	for i := openerLen; i < absIdx; i++ {
		ch := line[i]
		if ch == '\\' && i+1 < absIdx {
			i++
			continue
		}
		if ch == '\n' {
			return nil
		}
		if parsers[ch] != nil {
			return nil
		}
	}

	if leftover := openerLen - closerLen; leftover > 0 {
		return nil
	}

	contentSeg := text.NewSegment(segment.Start+openerLen, segment.Start+absIdx)
	var inner ast.Node = ast.NewText(text.NewSingleLineValueFromSegment(contentSeg, block.Decoder()))
	remaining := closerLen
	for remaining > 0 {
		consume := 1
		if remaining >= 2 {
			consume = 2
		}
		container := processor.OnMatch(consume)
		if container == nil {
			return nil
		}
		container.AppendChild(inner)
		container.SetPos(segment.Start + (openerLen - closerLen))
		inner = container
		remaining -= consume
	}
	block.Advance(k)
	return inner
}

func parseDelimiterOpenClose(before, after rune, c byte) (canOpen, canClose bool) {
	beforeIsSpace, beforeIsPunct := runeClass(before)
	afterIsSpace, afterIsPunct := runeClass(after)
	isLeft := !afterIsSpace && (!afterIsPunct || beforeIsSpace || beforeIsPunct)
	isRight := !beforeIsSpace && (!beforeIsPunct || afterIsSpace || afterIsPunct)
	if c == '_' {
		canOpen = isLeft && (!isRight || beforeIsPunct)
		canClose = isRight && (!isLeft || afterIsPunct)
	} else {
		canOpen = isLeft
		canClose = isRight
	}
	return
}

func ParseDelimiterSimple(block text.Reader, minimum int, processor DelimiterProcessor, pc Context) ast.Node {
	before := block.PrecedingCharacter()
	line, segment := block.PeekLine()
	if len(line) == 0 {
		return nil
	}
	c := line[0]
	if !processor.IsDelimiter(c) {
		return nil
	}
	j := 0
	for j < len(line) && line[j] == c {
		j++
	}
	if j < minimum {
		return nil
	}
	after := rune(' ')
	if j < len(line) {
		after = util.ToRune(line, j)
	}

	last := pc.LastDelimiter()
	beforeIsDelimiter := false
	if last != nil && last.Value.Index().Stop == segment.Start {
		beforeIsDelimiter = true
		last.CanClose = true
	}
	isLeft := !util.IsSpaceRune(after)
	isRight := !util.IsSpaceRune(before) || beforeIsDelimiter
	var canOpen, canClose bool
	if c == '_' {
		canOpen = isLeft && (!isRight || beforeIsDelimiter)
		canClose = isRight && !isLeft
	} else {
		canOpen = isLeft
		canClose = isRight
	}

	if pc.PendingDelimiters() >= MaxPendingDelimiters {
		return consumeText(j)
	}
	node := NewDelimiter(canOpen, canClose, j, c, processor)
	node.Value = text.NewSingleLineValueFromSegment(segment.WithStop(segment.Start+j), block.Decoder())
	block.Advance(j)
	pc.PushDelimiter(node)
	return node
}

func hasSameCharOpener(pc Context, c byte) bool {
	for d := pc.FirstDelimiter(); d != nil; d = d.NextDelimiter {
		if d.Char == c && d.CanOpen {
			return true
		}
	}
	return false
}

func runeClass(r rune) (isSpace, isPunct bool) {
	if r < 0x80 {
		flags := charFlags[byte(r)]
		return flags&charFlagSpace != 0 || r == '\n' || r == '\r', flags&charFlagPunct != 0
	}
	return util.IsSpaceRune(r), util.IsPunctRune(r)
}

const delimiterClassCount = 256 * 2 * 3

type delimiterOpenersBottoms struct {
	values   [8]delimiterOpenerBottom
	length   int
	overflow *[delimiterClassCount]int
}

type delimiterOpenerBottom struct {
	index      int
	lowerBound int
}

func (d *delimiterOpenersBottoms) get(index int) (int, bool) {
	for _, v := range d.values[:d.length] {
		if v.index == index {
			return v.lowerBound, true
		}
	}
	if d.overflow == nil || d.overflow[index] == 0 {
		return 0, false
	}
	return d.overflow[index] - 1, true
}

func (d *delimiterOpenersBottoms) set(index, lowerBound int) {
	for i := range d.values[:d.length] {
		if d.values[i].index == index {
			d.values[i].lowerBound = lowerBound
			return
		}
	}
	if d.length < len(d.values) {
		d.values[d.length] = delimiterOpenerBottom{index, lowerBound}
		d.length++
		return
	}
	if d.overflow == nil {
		d.overflow = new([delimiterClassCount]int)
		for _, v := range d.values {
			d.overflow[v.index] = v.lowerBound + 1
		}
	}
	d.overflow[index] = lowerBound + 1
}

func delimiterClassIndex(char byte, canOpen bool, lengthMod3 int) int {
	idx := int(char) * 6
	if canOpen {
		idx += 3
	}
	return idx + lengthMod3
}

func ProcessDelimiters(bottom ast.Node, pc Context) {
	lastDelimiter := pc.LastDelimiter()
	if lastDelimiter == nil {
		return
	}

	var closer *Delimiter
	if b, ok := bottom.(*Delimiter); ok && b != nil {
		closer = b.NextDelimiter
	} else {
		closer = pc.FirstDelimiter()
	}
	if closer == nil {
		pc.ClearDelimiters(bottom)
		return
	}

	var openersBottom delimiterOpenersBottoms

	for closer != nil {
		if !closer.CanClose {
			closer = closer.NextDelimiter
			continue
		}
		idx := delimiterClassIndex(closer.Char, closer.CanOpen, closer.Length%3)
		lowerBound, hasLowerBound := openersBottom.get(idx)

		consume := 0
		found := false
		maybeOpener := false
		var opener *Delimiter
		for opener = closer.PreviousDelimiter; opener != nil && opener != bottom &&
			(!hasLowerBound || opener.Value.Index().Start >= lowerBound); opener = opener.PreviousDelimiter {
			if opener.CanOpen && opener.Processor.CanOpenCloser(opener, closer) {
				maybeOpener = true
				consume = opener.CalcConsumption(closer)
				if consume > 0 {
					found = true
					break
				}
			}
		}
		if !found {
			next := closer.NextDelimiter
			if !maybeOpener && !closer.CanOpen {
				pc.RemoveDelimiter(closer)
			}
			openersBottom.set(idx, closer.Value.Index().Start)
			closer = next
			continue
		}
		opener.ConsumeCharacters(consume)
		closer.ConsumeCharacters(consume)

		node := opener.Processor.OnMatch(consume)
		node.SetPos(opener.Value.Index().Start)

		parent := opener.Parent()
		child := opener.NextSibling()

		for child != nil && child != closer {
			next := child.NextSibling()
			node.AppendChild(child)
			child = next
		}
		parent.InsertAfter(opener, node)

		for c := opener.NextDelimiter; c != nil && c != closer; {
			next := c.NextDelimiter
			pc.RemoveDelimiter(c)
			c = next
		}

		if opener.Length == 0 {
			pc.RemoveDelimiter(opener)
		}

		if closer.Length == 0 {
			next := closer.NextDelimiter
			pc.RemoveDelimiter(closer)
			closer = next
		}
	}
	pc.ClearDelimiters(bottom)
}
