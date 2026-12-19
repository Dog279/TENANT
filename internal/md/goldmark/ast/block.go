package ast

import (
	"bytes"
	"maps"

	"tenant/internal/md/goldmark/text"
	"tenant/internal/md/goldmark/util"
)

const flagBlankPreviousLines = 1 << 0
const flagSingle = 1 << 1

type BaseBlock struct {
	BaseNode
	source []text.Segment
	single [1]text.Segment

	flags uint8
}

func (b *BaseBlock) blockNode() {}

func (b *BaseBlock) HasBlankPreviousLines() bool {
	return b.flags&flagBlankPreviousLines != 0
}

func (b *BaseBlock) SetBlankPreviousLines(v bool) {
	if v {
		b.flags |= flagBlankPreviousLines
	} else {
		b.flags &^= flagBlankPreviousLines
	}
}

func (b *BaseBlock) Source() []text.Segment {
	if b.flags&flagSingle != 0 {
		return b.single[:]
	}
	return b.source
}

func (b *BaseBlock) SetSource(v []text.Segment) {
	b.source = v
	b.flags &^= flagSingle
}

func (b *BaseBlock) AppendSource(seg text.Segment) {
	if b.source == nil {
		if b.flags&flagSingle == 0 {
			b.single[0] = seg
			b.flags |= flagSingle
			return
		}
		b.source = make([]text.Segment, 0, 8)
		b.source = append(b.source, b.single[0])
		b.flags &^= flagSingle
	}
	b.source = append(b.source, seg)
}

type terminalBlockNode struct {
	node
	flags uint8
	pos   int
}

func (b *terminalBlockNode) blockNode() {}

func (b *terminalBlockNode) Pos() int {
	return b.pos
}

func (b *terminalBlockNode) SetPos(v int) {
	b.pos = v
}

func (b *terminalBlockNode) HasBlankPreviousLines() bool {
	return b.flags&flagBlankPreviousLines != 0
}

func (b *terminalBlockNode) SetBlankPreviousLines(v bool) {
	if v {
		b.flags |= flagBlankPreviousLines
	} else {
		b.flags &^= flagBlankPreviousLines
	}
}

func (b *terminalBlockNode) Source() []text.Segment {
	return nil
}

func (b *terminalBlockNode) SetSource(_ []text.Segment) {
}

func (b *terminalBlockNode) AppendSource(_ text.Segment) {
}

var _ BlockNode = (*Document)(nil)

type Document struct {
	BaseBlock

	metadata map[string]any
}

var KindDocument = NewNodeKind("Document")

func (n *Document) Dump(_ []byte) *NodeDump {
	return NewNodeDump(n, nil)
}

func (n *Document) Pos() int {
	return 0
}

func (n *Document) Kind() NodeKind {
	return KindDocument
}

func (n *Document) OwnerDocument() *Document {
	return n
}

func (n *Document) Metadata() map[string]any {
	if n.metadata == nil {
		n.metadata = map[string]any{}
	}
	return n.metadata
}

func (n *Document) SetMetadata(meta map[string]any) {
	if n.metadata == nil {
		n.metadata = map[string]any{}
	}
	maps.Copy(n.metadata, meta)
}

func (n *Document) AddMeta(key string, value any) {
	if n.metadata == nil {
		n.metadata = map[string]any{}
	}
	n.metadata[key] = value
}

func NewDocument() *Document {
	n := &Document{
		metadata: nil,
	}
	n.Init(n)
	n.SetBlankPreviousLines(true)
	return n
}

var _ BlockNode = (*Paragraph)(nil)

type Paragraph struct {
	BaseBlock
}

func (n *Paragraph) Dump(_ []byte) *NodeDump {
	return NewNodeDump(n, nil)
}

func (n *Paragraph) Pos() int {
	if len(n.source) == 0 {
		return -1
	}
	return n.source[0].Start
}

var KindParagraph = NewNodeKind("Paragraph")

func (n *Paragraph) Kind() NodeKind {
	return KindParagraph
}

func NewParagraph() *Paragraph {
	n := &Paragraph{}
	n.Init(n)
	return n
}

func IsParagraph(node Node) bool {
	return node != nil && node.Kind() == KindParagraph
}

type HeadingKind int

const (
	HeadingKindATX HeadingKind = iota + 1
	HeadingKindSetext
)

func (k HeadingKind) String() string {
	switch k {
	case HeadingKindATX:
		return "ATX"
	case HeadingKindSetext:
		return "Setext"
	default:
		return "Unknown"
	}
}

var _ BlockNode = (*Heading)(nil)

type Heading struct {
	BaseBlock
	Level       int
	HeadingKind HeadingKind
}

func (n *Heading) Dump(_ []byte) *NodeDump {
	return NewNodeDump(n, map[string]any{
		"Level":       n.Level,
		"HeadingKind": n.HeadingKind.String(),
	})
}

var KindHeading = NewNodeKind("Heading")

func (n *Heading) Kind() NodeKind {
	return KindHeading
}

func NewHeading(level int, kind HeadingKind) *Heading {
	n := &Heading{
		Level:       level,
		HeadingKind: kind,
	}
	n.Init(n)
	return n
}

var _ BlockNode = (*ThematicBreak)(nil)

type ThematicBreak struct {
	terminalBlockNode
}

func (n *ThematicBreak) Dump(_ []byte) *NodeDump {
	return NewNodeDump(n, nil)
}

var KindThematicBreak = NewNodeKind("ThematicBreak")

func (n *ThematicBreak) Kind() NodeKind {
	return KindThematicBreak
}

func NewThematicBreak() *ThematicBreak {
	n := &ThematicBreak{}
	n.pos = -1
	return n
}

type CodeBlockKind int

const (
	CodeBlockKindIndented CodeBlockKind = iota + 1
	CodeBlockKindFenced
)

func (k CodeBlockKind) String() string {
	switch k {
	case CodeBlockKindIndented:
		return "Indented"
	case CodeBlockKindFenced:
		return "Fenced"
	default:
		return "Unknown"
	}
}

var _ BlockNode = (*CodeBlock)(nil)

type CodeBlock struct {
	terminalBlockNode

	CodeBlockKind CodeBlockKind

	Info text.SingleLineValue

	Value text.Lines
}

func (n *CodeBlock) Language(source []byte) (string, bool) {
	v := n.Info.Value(source)
	if v == "" {
		return "", false
	}
	b := util.StringToReadOnlyBytes(v)
	language, _, _ := bytes.Cut(b, []byte{' '})
	return util.BytesToReadOnlyString(language), true
}

func (n *CodeBlock) Dump(_ []byte) *NodeDump {
	m := map[string]any{
		"CodeBlockKind": n.CodeBlockKind.String(),
		"Value":         n.Value,
	}
	if !n.Info.IsEmpty() {
		m["Info"] = n.Info
	}
	return NewNodeDump(n, m)
}

var KindCodeBlock = NewNodeKind("CodeBlock")

func (n *CodeBlock) Kind() NodeKind {
	return KindCodeBlock
}

func NewCodeBlock(kind CodeBlockKind, value text.Lines, opts ...CodeBlockOption) *CodeBlock {
	n := &CodeBlock{CodeBlockKind: kind, Value: value}
	n.pos = -1
	for _, opt := range opts {
		opt.setCodeBlockOption(n)
	}
	return n
}

type CodeBlockOption interface {
	setCodeBlockOption(*CodeBlock)
}

type codeBlockInfo struct {
	value text.SingleLineValue
}

func (o *codeBlockInfo) setCodeBlockOption(n *CodeBlock) {
	n.Info = o.value
}

func WithCodeBlockInfo(info text.SingleLineValue) CodeBlockOption {
	return &codeBlockInfo{value: info}
}

type Blockquote struct {
	BaseBlock
}

func (n *Blockquote) Dump(_ []byte) *NodeDump {
	return NewNodeDump(n, nil)
}

var KindBlockquote = NewNodeKind("Blockquote")

func (n *Blockquote) Kind() NodeKind {
	return KindBlockquote
}

func NewBlockquote() *Blockquote {
	n := &Blockquote{}
	n.Init(n)
	return n
}

var _ BlockNode = (*List)(nil)

type List struct {
	BaseBlock

	Marker byte

	IsTight bool

	Start int
}

func (l *List) IsOrdered() bool {
	return l.Marker == '.' || l.Marker == ')'
}

func (l *List) CanContinue(marker byte, isOrdered bool) bool {
	return marker == l.Marker && isOrdered == l.IsOrdered()
}

func (l *List) Dump(_ []byte) *NodeDump {
	m := map[string]any{
		"Ordered": l.IsOrdered(),
		"Marker":  string([]byte{l.Marker}),
		"Tight":   l.IsTight,
	}
	if l.IsOrdered() {
		m["Start"] = l.Start
	}
	return NewNodeDump(l, m)
}

var KindList = NewNodeKind("List")

func (l *List) Kind() NodeKind {
	return KindList
}

func NewList(marker byte) *List {
	n := &List{
		Marker:  marker,
		IsTight: true,
	}
	n.Init(n)
	return n
}

var _ BlockNode = (*ListItem)(nil)

type ListItem struct {
	BaseBlock

	offset int
}

func (n *ListItem) Offset() int { return n.offset }

func (n *ListItem) SetOffset(v int) { n.offset = v }

func (n *ListItem) Dump(_ []byte) *NodeDump {
	return NewNodeDump(n, nil)
}

var KindListItem = NewNodeKind("ListItem")

func (n *ListItem) Kind() NodeKind {
	return KindListItem
}

func NewListItem() *ListItem {
	n := &ListItem{}
	n.Init(n)
	return n
}

var _ BlockNode = (*LinkReferenceDefinition)(nil)

type LinkReferenceDefinition struct {
	terminalBlockNode

	Label text.MultiLineValue

	Destination text.SingleLineValue

	Title text.MultiLineValue
}

type LinkReferenceDefinitionOption interface {
	setLinkReferenceDefinitionOption(*LinkReferenceDefinition)
}

func (o *linkTitle) setLinkReferenceDefinitionOption(n *LinkReferenceDefinition) {
	n.Title = o.value
}

func (l *LinkReferenceDefinition) Dump(_ []byte) *NodeDump {
	return NewNodeDump(l, map[string]any{
		"Label":       l.Label,
		"Destination": l.Destination,
		"Title":       l.Title,
	})
}

var KindLinkReferenceDefinition = NewNodeKind("LinkReferenceDefinition")

func (l *LinkReferenceDefinition) Kind() NodeKind {
	return KindLinkReferenceDefinition
}

func NewLinkReferenceDefinition(
	label text.MultiLineValue, destination text.SingleLineValue,
	opts ...LinkReferenceDefinitionOption) *LinkReferenceDefinition {
	n := &LinkReferenceDefinition{
		Label:       label,
		Destination: destination,
	}
	for _, opt := range opts {
		opt.setLinkReferenceDefinitionOption(n)
	}
	n.pos = -1
	return n
}
