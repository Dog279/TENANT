package ast

import (
	"fmt"
	"strings"

	"tenant/internal/md/goldmark/text"
	"tenant/internal/md/goldmark/util"
)

type BaseInline struct {
	BaseNode
}

func (b *BaseInline) inlineNode() {}

type fourByteWriter struct {
	buf     [4]byte
	written int
}

func (w *fourByteWriter) Write(p []byte) (n int, err error) {
	written := 0
	for _, b := range p {
		if w.written >= 4 {
			return written, fmt.Errorf("buffer overflow")
		}
		w.buf[w.written] = b
		w.written++
		written++
	}
	return written, nil
}

func (b *BaseInline) FirstRune(source []byte) (rune, bool) {
	for cur := b.self; cur != nil; cur = cur.FirstChild() {
		if t, ok := cur.(*Text); ok {
			var fbw fourByteWriter
			_, _ = t.Value.WriteTo(&fbw, source)
			if fbw.written == 0 {
				return 0, false
			}
			return util.ToRune(fbw.buf[:], 0), true
		}
	}

	return 0, false
}

func (b *BaseInline) LastRune(source []byte) (rune, bool) {
	for cur := b.self; cur != nil; cur = cur.LastChild() {
		if t, ok := cur.(*Text); ok {
			v := t.Value.Value(source)
			if len(v) == 0 {
				return 0, false
			}
			return util.ToRune(util.StringToReadOnlyBytes(v), len(v)-1), true
		}
	}

	return 0, false
}

var _ InlineNode = (*Text)(nil)

type Text struct {
	node

	Value text.SingleLineValue

	flags uint8
}

const (
	textSoftLineBreak = 1 << iota
	textHardLineBreak
)

func textFlagsString(flags uint8) string {
	buf := []string{}
	if flags&textSoftLineBreak != 0 {
		buf = append(buf, "SoftLineBreak")
	}
	if flags&textHardLineBreak != 0 {
		buf = append(buf, "HardLineBreak")
	}
	return strings.Join(buf, ", ")
}

func (n *Text) inlineNode() {}

func (n *Text) Pos() int {
	if n.Value.IsOwned() {
		return -1
	}
	return n.Value.Index().Start
}

func (n *Text) SetPos(_ int) {}

func (n *Text) FirstRune(source []byte) (rune, bool) {
	var fbw fourByteWriter
	_, _ = n.Value.WriteTo(&fbw, source)
	if fbw.written == 0 {
		return 0, false
	}
	return util.ToRune(fbw.buf[:], 0), true
}

func (n *Text) LastRune(source []byte) (rune, bool) {
	v := n.Value.Value(source)
	if len(v) == 0 {
		return 0, false
	}
	return util.ToRune(util.StringToReadOnlyBytes(v), len(v)-1), true
}

func (n *Text) SoftLineBreak() bool {
	return n.flags&textSoftLineBreak != 0
}

func (n *Text) SetSoftLineBreak(v bool) {
	if v {
		n.flags |= textSoftLineBreak
	} else {
		n.flags = n.flags &^ textSoftLineBreak
	}
}

func (n *Text) HardLineBreak() bool {
	return n.flags&textHardLineBreak != 0
}

func (n *Text) SetHardLineBreak(v bool) {
	if v {
		n.flags |= textHardLineBreak
	} else {
		n.flags = n.flags &^ textHardLineBreak
	}
}

func (n *Text) Dump(_ []byte) *NodeDump {
	m := map[string]any{
		"Value": n.Value,
	}
	fs := textFlagsString(n.flags)
	if len(fs) != 0 {
		m["Flags"] = fs
	}
	return NewNodeDump(n, m)
}

var KindText = NewNodeKind("Text")

func (n *Text) Kind() NodeKind {
	return KindText
}

func NewText(value text.SingleLineValue) *Text {
	n := &Text{
		Value: value,
	}
	return n
}

var _ InlineNode = (*CodeSpan)(nil)

type CodeSpan struct {
	node

	Value text.Value
}

func (n *CodeSpan) inlineNode() {}

func (n *CodeSpan) IsBlank(source []byte) bool {
	return util.IsBlank(n.Value.Bytes(source))
}

func (n *CodeSpan) Pos() int {
	if n.Value.IsOwned() {
		return -1
	}
	return n.Value.Index().Start
}

func (n *CodeSpan) SetPos(_ int) {}

func (n *CodeSpan) Dump(_ []byte) *NodeDump {
	return NewNodeDump(n, map[string]any{
		"Value": n.Value,
	})
}

func (n *CodeSpan) FirstRune(source []byte) (rune, bool) {
	var fbw fourByteWriter
	_, _ = n.Value.WriteTo(&fbw, source)
	if fbw.written == 0 {
		return 0, false
	}
	return util.ToRune(fbw.buf[:], 0), true
}

func (n *CodeSpan) LastRune(source []byte) (rune, bool) {
	v := n.Value.Value(source)
	if len(v) == 0 {
		return 0, false
	}
	return util.ToRune(util.StringToReadOnlyBytes(v), len(v)-1), true
}

var KindCodeSpan = NewNodeKind("CodeSpan")

func (n *CodeSpan) Kind() NodeKind {
	return KindCodeSpan
}

func NewCodeSpan(value text.Value) *CodeSpan {
	n := &CodeSpan{Value: value}
	return n
}

var _ InlineNode = (*Emphasis)(nil)

type Emphasis struct {
	BaseInline
}

func (n *Emphasis) Dump(_ []byte) *NodeDump {
	return NewNodeDump(n, nil)
}

var KindEmphasis = NewNodeKind("Emphasis")

func (n *Emphasis) Kind() NodeKind {
	return KindEmphasis
}

func NewEmphasis() *Emphasis {
	n := &Emphasis{}
	n.Init(n)
	return n
}

var _ InlineNode = (*Strong)(nil)

type Strong struct {
	BaseInline
}

func (n *Strong) Dump(_ []byte) *NodeDump {
	return NewNodeDump(n, nil)
}

var KindStrong = NewNodeKind("Strong")

func (n *Strong) Kind() NodeKind {
	return KindStrong
}

func NewStrong() *Strong {
	n := &Strong{}
	n.Init(n)
	return n
}

type LinkOption interface {
	setLinkOption(*Link)
}

type ImageOption interface {
	setImageOption(*Image)
}

type linkTitle struct {
	value text.MultiLineValue
}

func (o *linkTitle) setLinkOption(n *Link) {
	n.Title = o.value
}

func (o *linkTitle) setImageOption(n *Image) {
	n.Title = o.value
}

func WithLinkTitle(title text.MultiLineValue) interface {
	LinkOption
	ImageOption
	LinkReferenceDefinitionOption
} {
	return &linkTitle{value: title}
}

type linkReference struct {
	kind  ReferenceLinkKind
	value text.MultiLineValue
}

func (o *linkReference) setLinkOption(n *Link) {
	n.Reference = &ReferenceLink{ReferenceLinkKind: o.kind, Value: o.value}
}

func (o *linkReference) setImageOption(n *Image) {
	n.Reference = &ReferenceLink{ReferenceLinkKind: o.kind, Value: o.value}
}

func WithLinkReference(kind ReferenceLinkKind, value text.MultiLineValue) interface {
	LinkOption
	ImageOption
} {
	return &linkReference{kind: kind, value: value}
}

type autoLinkText struct {
	value text.SingleLineValue
}

func (o *autoLinkText) setAutoLinkOption(n *AutoLink) {
	n.Text = o.value
}

func WithAutoLinkText(text text.SingleLineValue) AutoLinkOption {
	return &autoLinkText{value: text}
}

type ReferenceLinkKind int

const (
	ReferenceLinkKindFull ReferenceLinkKind = iota + 1
	ReferenceLinkKindCollapsed
	ReferenceLinkKindShortcut
)

func (t ReferenceLinkKind) String() string {
	switch t {
	case ReferenceLinkKindFull:
		return "Full"
	case ReferenceLinkKindCollapsed:
		return "Collapsed"
	case ReferenceLinkKindShortcut:
		return "Shortcut"
	default:
		return fmt.Sprintf("Unknown(%d)", t)
	}
}

type ReferenceLink struct {
	ReferenceLinkKind ReferenceLinkKind

	Value text.MultiLineValue
}

func NewReferenceLink(kind ReferenceLinkKind, value text.MultiLineValue) *ReferenceLink {
	return &ReferenceLink{
		ReferenceLinkKind: kind,
		Value:             value,
	}
}

var _ InlineNode = (*Link)(nil)

type Link struct {
	BaseInline

	Destination text.SingleLineValue

	Title text.MultiLineValue

	Reference *ReferenceLink
}

func (n *Link) Dump(_ []byte) *NodeDump {
	m := map[string]any{
		"Destination": n.Destination,
	}
	if !n.Title.IsEmpty() {
		m["Title"] = n.Title
	}
	if n.Reference != nil {
		r := map[string]any{}
		r["Kind"] = n.Reference.ReferenceLinkKind
		r["Value"] = n.Reference.Value
		m["Reference"] = r
	}
	return NewNodeDump(n, m)
}

var KindLink = NewNodeKind("Link")

func (n *Link) Kind() NodeKind {
	return KindLink
}

func NewLink(destination text.SingleLineValue, opts ...LinkOption) *Link {
	n := &Link{}
	n.Init(n)
	n.Destination = destination
	for _, opt := range opts {
		opt.setLinkOption(n)
	}
	return n
}

var _ InlineNode = (*Image)(nil)

type Image struct {
	BaseInline

	Destination text.SingleLineValue

	Title text.MultiLineValue

	Reference *ReferenceLink
}

func (n *Image) Dump(_ []byte) *NodeDump {
	m := map[string]any{
		"Destination": n.Destination,
	}
	if !n.Title.IsEmpty() {
		m["Title"] = n.Title
	}
	if n.Reference != nil {
		r := map[string]any{}
		r["Kind"] = n.Reference.ReferenceLinkKind
		r["Value"] = n.Reference.Value
		m["Reference"] = r
	}
	return NewNodeDump(n, m)
}

var KindImage = NewNodeKind("Image")

func (n *Image) Kind() NodeKind {
	return KindImage
}

func NewImage(destination text.SingleLineValue, opts ...ImageOption) *Image {
	n := &Image{}
	n.Init(n)
	n.Destination = destination
	for _, opt := range opts {
		opt.setImageOption(n)
	}
	return n
}

var _ InlineNode = (*AutoLink)(nil)

type AutoLink struct {
	BaseInline

	Destination text.SingleLineValue

	Label text.SingleLineValue

	Text text.SingleLineValue
}

type AutoLinkOption interface {
	setAutoLinkOption(*AutoLink)
}

func (n *AutoLink) Dump(_ []byte) *NodeDump {
	return NewNodeDump(n, map[string]any{
		"Destination": n.Destination,
		"Label":       n.Label,
		"Text":        n.Text,
	})
}

var KindAutoLink = NewNodeKind("AutoLink")

func (n *AutoLink) Kind() NodeKind {
	return KindAutoLink
}

func NewAutoLink(destination, label text.SingleLineValue, opts ...AutoLinkOption) *AutoLink {
	n := &AutoLink{}
	n.Init(n)
	n.Destination = destination
	n.Label = label
	for _, opt := range opts {
		opt.setAutoLinkOption(n)
	}
	return n
}
