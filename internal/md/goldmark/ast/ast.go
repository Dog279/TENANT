package ast

import (
	"fmt"
	"io"
	"iter"
	"maps"
	"strings"

	"tenant/internal/md/goldmark/text"
	"tenant/internal/md/goldmark/util"
)

type NodeKind int

func (k NodeKind) String() string {
	return kindNames[k]
}

var CurrentKindValue NodeKind

var kindNames = []string{""}

func NewNodeKind(name string) NodeKind {
	CurrentKindValue++
	kindNames = append(kindNames, name)
	return CurrentKindValue
}

type Attribute struct {
	Name  string
	Value text.MultiLineValue
}

type Node interface {
	Kind() NodeKind

	Pos() int

	SetPos(v int)

	NextSibling() Node

	PreviousSibling() Node

	Parent() Node

	SetParent(Node)

	SetPreviousSibling(Node)

	SetNextSibling(Node)

	HasChildren() bool

	ChildCount() int

	Children() iter.Seq[Node]

	FirstChild() Node

	LastChild() Node

	AppendChild(child Node)

	RemoveChild(child Node)

	RemoveChildren()

	ReplaceChild(target, insertee Node)

	InsertBefore(target, insertee Node)

	InsertAfter(target, insertee Node)

	OwnerDocument() *Document

	Dump(source []byte) *NodeDump

	SetAttribute(name string, value text.MultiLineValue)

	Attribute(name string) (text.MultiLineValue, bool)

	Attributes() []Attribute

	RemoveAttributes()
}

type BlockNode interface {
	Node
	blockNode()

	HasBlankPreviousLines() bool

	SetBlankPreviousLines(v bool)

	Source() []text.Segment

	SetSource([]text.Segment)

	AppendSource(text.Segment)
}

type InlineNode interface {
	Node
	inlineNode()

	FirstRune(source []byte) (rune, bool)

	LastRune(source []byte) (rune, bool)
}

type node struct {
	parent     Node
	prev       Node
	next       Node
	attributes *[]Attribute
}

func (n *node) NextSibling() Node { return n.next }

func (n *node) PreviousSibling() Node { return n.prev }

func (n *node) SetNextSibling(v Node) { n.next = v }

func (n *node) SetPreviousSibling(v Node) { n.prev = v }

func (n *node) Parent() Node { return n.parent }

func (n *node) SetParent(v Node) { n.parent = v }

func (n *node) HasChildren() bool { return false }

func (n *node) ChildCount() int { return 0 }

func (n *node) Children() iter.Seq[Node] {
	return func(_ func(Node) bool) {}
}

func (n *node) FirstChild() Node { return nil }

func (n *node) LastChild() Node { return nil }

func (n *node) AppendChild(_ Node) {}

func (n *node) RemoveChild(_ Node) {}

func (n *node) RemoveChildren() {}

func (n *node) ReplaceChild(_ Node, _ Node) {}

func (n *node) InsertBefore(_ Node, _ Node) {}

func (n *node) InsertAfter(_ Node, _ Node) {}

func (n *node) OwnerDocument() *Document {
	d := n.parent
	for {
		p := d.Parent()
		if p == nil {
			if v, ok := d.(*Document); ok {
				return v
			}
			break
		}
		d = p
	}
	return nil
}

func (n *node) SetAttribute(name string, value text.MultiLineValue) {
	if n.attributes == nil {
		attrs := make([]Attribute, 0, 10)
		n.attributes = &attrs
	} else {
		for i, a := range *n.attributes {
			if a.Name == name {
				(*n.attributes)[i].Value = value
				return
			}
		}
	}
	*n.attributes = append(*n.attributes, Attribute{
		Name:  name,
		Value: value,
	})
}

func (n *node) Attribute(name string) (text.MultiLineValue, bool) {
	if n.attributes == nil {
		return text.MultiLineValue{}, false
	}
	for _, a := range *n.attributes {
		if a.Name == name {
			return a.Value, true
		}
	}
	return text.MultiLineValue{}, false
}

func (n *node) Attributes() []Attribute {
	if n.attributes == nil {
		return nil
	}
	return *n.attributes
}

func (n *node) RemoveAttributes() {
	n.attributes = nil
}

type BaseNode struct {
	node
	self       Node
	firstChild Node
	lastChild  Node
	pos        int
}

func ensureIsolated(v Node) {
	if p := v.Parent(); p != nil {
		p.RemoveChild(v)
	}
}

func (n *BaseNode) Init(self Node) {
	n.self = self
	n.pos = -1
}

func (n *BaseNode) Pos() int {
	return n.pos
}

func (n *BaseNode) SetPos(v int) {
	n.pos = v
}

func (n *BaseNode) HasChildren() bool {
	return n.firstChild != nil
}

func (n *BaseNode) RemoveChild(v Node) {
	if v.Parent() != n.self {
		return
	}
	prev := v.PreviousSibling()
	next := v.NextSibling()
	if prev != nil {
		prev.SetNextSibling(next)
	} else {
		n.firstChild = next
	}
	if next != nil {
		next.SetPreviousSibling(prev)
	} else {
		n.lastChild = prev
	}
	v.SetParent(nil)
	v.SetPreviousSibling(nil)
	v.SetNextSibling(nil)
}

func (n *BaseNode) RemoveChildren() {
	for c := n.firstChild; c != nil; {
		c.SetParent(nil)
		c.SetPreviousSibling(nil)
		next := c.NextSibling()
		c.SetNextSibling(nil)
		c = next
	}
	n.firstChild = nil
	n.lastChild = nil
}

func (n *BaseNode) FirstChild() Node {
	return n.firstChild
}

func (n *BaseNode) LastChild() Node {
	return n.lastChild
}

func (n *BaseNode) ChildCount() int {
	count := 0
	for c := n.firstChild; c != nil; c = c.NextSibling() {
		count++
	}
	return count
}

func (n *BaseNode) Children() iter.Seq[Node] {
	return func(yield func(Node) bool) {
		for c := n.firstChild; c != nil; {
			nc := c.NextSibling()
			if !yield(c) {
				return
			}
			c = nc
		}
	}
}

func (n *BaseNode) AppendChild(v Node) {
	ensureIsolated(v)
	if n.firstChild == nil {
		n.firstChild = v
	} else {
		last := n.lastChild
		last.SetNextSibling(v)
		v.SetPreviousSibling(last)
	}
	v.SetParent(n.self)
	n.lastChild = v
}

func (n *BaseNode) ReplaceChild(target, insertee Node) {
	n.InsertBefore(target, insertee)
	n.RemoveChild(target)
}

func (n *BaseNode) InsertAfter(target, insertee Node) {
	n.InsertBefore(target.NextSibling(), insertee)
}

func (n *BaseNode) InsertBefore(target, insertee Node) {
	if target == nil {
		n.AppendChild(insertee)
		return
	}
	ensureIsolated(insertee)
	if target.Parent() == n.self {
		c := target
		prev := c.PreviousSibling()
		if prev != nil {
			prev.SetNextSibling(insertee)
			insertee.SetPreviousSibling(prev)
		} else {
			n.firstChild = insertee
		}
		insertee.SetNextSibling(c)
		c.SetPreviousSibling(insertee)
		insertee.SetParent(n.self)
	}
}

func (n *BaseNode) ReplaceChildInPlace(target, insertee Node) {
	prev := target.PreviousSibling()
	next := target.NextSibling()
	if prev != nil {
		prev.SetNextSibling(insertee)
	} else {
		n.firstChild = insertee
	}
	if next != nil {
		next.SetPreviousSibling(insertee)
	} else {
		n.lastChild = insertee
	}
}

func (n *BaseNode) OwnerDocument() *Document {
	d := n.Parent()
	for {
		p := d.Parent()
		if p == nil {
			if v, ok := d.(*Document); ok {
				return v
			}
			break
		}
		d = p
	}
	return nil
}

type NodeDump struct {
	Node Node

	Properties map[string]any
}

func NewNodeDump(node Node, properties map[string]any) *NodeDump {
	return &NodeDump{
		Node:       node,
		Properties: properties,
	}
}

func (d *NodeDump) Children(source []byte) iter.Seq[*NodeDump] {
	return func(yield func(*NodeDump) bool) {
		for c := d.Node.FirstChild(); c != nil; c = c.NextSibling() {
			if !yield(c.Dump(source)) {
				return
			}
		}
	}
}

type ppCfg struct {
	level         int
	includeSource bool
}

type PrettyPrintOption func(*ppCfg)

func WithLevel(level int) PrettyPrintOption {
	return func(cfg *ppCfg) {
		cfg.level = level
	}
}

func WithSource(include bool) PrettyPrintOption {
	return func(cfg *ppCfg) {
		cfg.includeSource = include
	}
}

func (d *NodeDump) PrettyPrint(w io.Writer, source []byte, opts ...PrettyPrintOption) error {
	cfg := ppCfg{
		level: 0,
	}
	for _, opt := range opts {
		opt(&cfg)
	}

	ww, ok := w.(util.ErrorBufWriter)
	if !ok {
		ww = util.NewErrorBufWriter(w)
	}

	l := cfg.level
	n := d.Node
	name := n.Kind().String()
	indent := strings.Repeat("    ", l)
	_, _ = fmt.Fprintf(ww, "%s%s {\n", indent, name)
	indent2 := strings.Repeat("    ", l+1)
	p := map[string]any{}
	maps.Copy(p, d.Properties)
	if n.Pos() > -1 {
		p["Pos"] = n.Pos()
	}
	if b, ok := n.(BlockNode); ok {
		if cfg.includeSource {
			if len(b.Source()) != 0 {
				p["Source"] = text.NewLines(b.Source()).Str(source)
			}
		}
		p["HasBlankPreviousLines"] = b.HasBlankPreviousLines()
	}
	for k, v := range p {
		_, _ = fmt.Fprintf(ww, "%s%s: ", indent2, k)
		dumpValue(ww, v, source, l+1)
	}
	attrs := n.Attributes()
	if len(attrs) > 0 {
		var ats []any
		for _, attr := range attrs {
			ats = append(ats, map[string]any{"Name": attr.Name, "Value": attr.Value.Value(source)})
		}
		_, _ = fmt.Fprintf(ww, "%sAttributes: ", indent2)
		dumpValue(ww, ats, source, l+1)
	}
	if n.HasChildren() {
		_, _ = fmt.Fprintf(ww, "%sChildren: [\n", indent2)
		for cd := range d.Children(source) {
			_ = cd.PrettyPrint(ww, source, append(opts, WithLevel(l+2))...)
		}
		_, _ = fmt.Fprintf(ww, "%s]\n", indent2)
	}
	_, _ = fmt.Fprintf(ww, "%s}\n", indent)
	_ = ww.Flush()
	return ww.Error()
}

func dumpValue(ww util.BufWriter, v any, source []byte, level int) {
	indent := strings.Repeat("    ", level)
	indent2 := strings.Repeat("    ", level+1)
	switch v := v.(type) {
	case map[string]any:
		_, _ = ww.WriteString("{\n")
		for k, v := range v {
			_, _ = fmt.Fprintf(ww, "%s%s: ", indent2, k)
			dumpValue(ww, v, source, level+1)
		}
		_, _ = fmt.Fprintf(ww, "%s}\n", indent)
	case []any:
		_, _ = ww.WriteString("[\n")
		for _, v := range v {
			_, _ = ww.WriteString(indent2)
			dumpValue(ww, v, source, level+1)
		}
		_, _ = fmt.Fprintf(ww, "%s]\n", indent)
	default:
		if sv, ok := v.(interface{ Value([]byte) string }); ok {
			_, _ = fmt.Fprintf(ww, "%v\n", sv.Value(source))
		} else {
			if sv, ok := v.(interface{ Str([]byte) string }); ok {
				_, _ = fmt.Fprintf(ww, "%v\n", sv.Str(source))
				return
			}
			if sv, ok := v.(interface{ String() string }); ok {
				_, _ = fmt.Fprintf(ww, "%v\n", sv.String())
				return
			}
			_, _ = fmt.Fprintf(ww, "%v\n", v)
		}
	}
}

type WalkStatus int

const (
	WalkStop WalkStatus = iota + 1

	WalkSkipChildren

	WalkContinue
)

type Walker func(n Node, entering bool) (WalkStatus, error)

func Walk(n Node, walker Walker) error {
	_, err := walkHelper(n, walker)
	return err
}

func walkHelper(n Node, walker Walker) (WalkStatus, error) {
	status, err := walker(n, true)
	if err != nil || status == WalkStop {
		return status, err
	}
	if status != WalkSkipChildren {
		for c := n.FirstChild(); c != nil; c = c.NextSibling() {
			if st, err := walkHelper(c, walker); err != nil || st == WalkStop {
				return WalkStop, err
			}
		}
	}
	status, err = walker(n, false)
	if err != nil || status == WalkStop {
		return WalkStop, err
	}
	return WalkContinue, nil
}

func N(node Node, children ...any) Node {
	for _, c := range children {
		switch v := c.(type) {
		case Node:
			node.AppendChild(v)
		case string:
			if strings.IndexByte(v, '\n') < 0 {
				text := NewText(text.NewSingleLineValueFromString(v, nil))
				node.AppendChild(text)
			} else {
				b := util.StringToReadOnlyBytes(v)
				n := 0
				for i := range len(b) {
					if b[i] == '\n' {
						if n <= i {
							text := NewText(text.NewSingleLineValueFromIndex(text.NewIndex(n, i+1), nil))
							node.AppendChild(text)
							n = i + 1
						}
					}
				}
				if n < len(b) {
					text := NewText(text.NewSingleLineValueFromIndex(text.NewIndex(n, len(b)), nil))
					node.AppendChild(text)
				}
			}
		default:
			panic(fmt.Sprintf("unexpected child type: %T", c))
		}
	}
	return node
}
