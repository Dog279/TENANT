package parser

import (
	"tenant/internal/md/goldmark/ast"
	"tenant/internal/md/goldmark/text"
	"tenant/internal/md/goldmark/util"
)

type HeadingConfig struct {
	autoHeadingID bool
	attribute     bool
}

type HeadingOption interface {
	setHeadingOption(*HeadingConfig)
}

type withAutoHeadingID struct{}

func (o *withAutoHeadingID) setParserOption(c *Config) {
	c.autoHeadingID = true
}

func (o *withAutoHeadingID) setHeadingOption(p *HeadingConfig) {
	p.autoHeadingID = true
}

func WithAutoHeadingID() interface {
	Option
	HeadingOption
} {
	return &withAutoHeadingID{}
}

type atxHeadingParser struct {
	HeadingConfig
}

func NewATXHeadingParser(opts ...HeadingOption) BlockParser {
	p := &atxHeadingParser{}
	for _, o := range opts {
		o.setHeadingOption(&p.HeadingConfig)
	}
	return p
}

func (b *atxHeadingParser) Trigger() []byte {
	return []byte{'#'}
}

func (b *atxHeadingParser) Open(_ ast.Node, reader text.Reader, pc Context) (ast.Node, State) {
	line, segment := reader.PeekLine()
	pos := pc.BlockOffset()
	if pos < 0 {
		return nil, NoChildren
	}
	i := pos
	for i < len(line) && line[i] == '#' {
		i++
	}
	level := i - pos
	if i == pos || level > 6 {
		return nil, NoChildren
	}
	if i == len(line) {
		return ast.NewHeading(level, ast.HeadingKindATX), NoChildren
	}
	l := util.TrimLeftSpaceLength(line[i:])
	if l == 0 {
		return nil, NoChildren
	}

	start := min(i+l, len(line)-1)
	node := ast.NewHeading(level, ast.HeadingKindATX)
	hl := text.NewSegment(
		segment.Start+start-segment.Padding,
		segment.Start+len(line)-segment.Padding)
	hl = hl.TrimRightSpace(reader.Source())
	if hl.Len() == 0 {
		reader.AdvanceToEOL()
		return node, NoChildren
	}

	if b.attribute {
		node.AppendSource(hl)
		parseLastLineAttributes(node, reader, pc)
		hl = node.Source()[0]
		node.SetSource(nil)
	}

	line = hl.Bytes(reader.Source())
	stop := len(line)
	if stop == 0 {
		stop = 0
	} else {
		i = stop - 1
		for line[i] == '#' && i > 0 {
			i--
		}
		if i == 0 && line[0] == '#' {
			reader.AdvanceToEOL()
			return node, NoChildren
		}
		if i != stop-1 && util.IsSpace(line[i]) {
			stop = i
			stop -= util.TrimRightSpaceLength(line[0:stop])
		}
	}
	hl.Stop = hl.Start + stop
	node.AppendSource(hl)
	reader.AdvanceToEOL()

	return node, NoChildren
}

func (b *atxHeadingParser) Continue(_ ast.Node, _ text.Reader, _ Context) State {
	return Close
}

func (b *atxHeadingParser) Close(node ast.Node, reader text.Reader, pc Context) {
	if b.autoHeadingID {
		id, ok := node.Attribute("id")
		if !ok {
			generateAutoHeadingID(node.(*ast.Heading), reader, pc)
		} else {
			pc.IDs().Put(id.Bytes(reader.Source()))
		}
	}
}

func (b *atxHeadingParser) CanInterruptParagraph() bool {
	return true
}

func (b *atxHeadingParser) CanAcceptIndentedLine() bool {
	return false
}

func generateAutoHeadingID(node *ast.Heading, reader text.Reader, pc Context) {
	var line []byte
	lastIndex := len(node.Source()) - 1
	if lastIndex > -1 {
		lastLine := node.Source()[lastIndex]
		line = lastLine.Bytes(reader.Source())
	}
	headingID := pc.IDs().Generate(line, ast.KindHeading)
	node.SetAttribute("id", text.NewMultiLineValueFromString(string(headingID), text.IdentityDecoder))
}

func parseLastLineAttributes(node ast.BlockNode, reader text.Reader, _ Context) {
	lastIndex := len(node.Source()) - 1
	if lastIndex < 0 {
		return
	}
	lastLine := node.Source()[lastIndex]
	lr := text.NewReader(reader.Source(), reader.Decoder())
	lr.SetPosition(0, lastLine)

	var start text.Segment
	var sl int
	for {
		c := lr.Peek()
		if c == text.EOF || c == '\n' {
			break
		}
		if c == '\\' {
			lr.Advance(1)
			if util.IsPunct(lr.Peek()) {
				lr.Advance(1)
			}
			continue
		}
		if c == '{' {
			sl, start = lr.Position()
			attrs, ok := ParseAttributes(lr)
			if ok {
				if nl, _ := lr.PeekLine(); nl == nil || util.IsBlank(nl) {
					for _, attr := range attrs {
						node.SetAttribute(attr.Name, attr.Value)
					}
					lastLine.Stop = start.Start
					lastLine = lastLine.TrimRightSpace(reader.Source())
					node.Source()[lastIndex] = lastLine
					return
				}
			}
			lr.SetPosition(sl, start)
		}
		lr.Advance(1)
	}
}
