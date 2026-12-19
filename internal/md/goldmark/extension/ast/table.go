package ast

import (
	gast "tenant/internal/md/goldmark/ast"
)

type Alignment int

const (
	AlignLeft Alignment = iota + 1

	AlignRight

	AlignCenter

	AlignNone
)

func (a Alignment) String() string {
	switch a {
	case AlignLeft:
		return "left"
	case AlignRight:
		return "right"
	case AlignCenter:
		return "center"
	case AlignNone:
		return "none"
	}
	return ""
}

type Table struct {
	gast.BaseBlock
}

func (n *Table) Dump(_ []byte) *gast.NodeDump {
	return gast.NewNodeDump(n, nil)
}

var KindTable = gast.NewNodeKind("Table")

func (n *Table) Kind() gast.NodeKind {
	return KindTable
}

func NewTable() *Table {
	n := &Table{}
	n.Init(n)
	return n
}

type TableRow struct {
	gast.BaseBlock
}

func (n *TableRow) Dump(_ []byte) *gast.NodeDump {
	return gast.NewNodeDump(n, nil)
}

var KindTableRow = gast.NewNodeKind("TableRow")

func (n *TableRow) Kind() gast.NodeKind {
	return KindTableRow
}

func NewTableRow() *TableRow {
	n := &TableRow{}
	n.Init(n)
	return n
}

type TableHeader struct {
	gast.BaseBlock
}

var KindTableHeader = gast.NewNodeKind("TableHeader")

func (n *TableHeader) Kind() gast.NodeKind {
	return KindTableHeader
}

func (n *TableHeader) Dump(_ []byte) *gast.NodeDump {
	return gast.NewNodeDump(n, nil)
}

func NewTableHeader() *TableHeader {
	n := &TableHeader{}
	n.Init(n)
	return n
}

type TableCell struct {
	gast.BaseBlock
	Alignment Alignment
}

func (n *TableCell) Dump(_ []byte) *gast.NodeDump {
	return gast.NewNodeDump(n, map[string]any{
		"Alignment": n.Alignment.String(),
	})
}

var KindTableCell = gast.NewNodeKind("TableCell")

func (n *TableCell) Kind() gast.NodeKind {
	return KindTableCell
}

func NewTableCell(alignment Alignment) *TableCell {
	n := &TableCell{Alignment: alignment}
	n.Init(n)
	return n
}

type TableBody struct {
	gast.BaseBlock
}

func (n *TableBody) Dump(_ []byte) *gast.NodeDump {
	return gast.NewNodeDump(n, nil)
}

var KindTableBody = gast.NewNodeKind("TableBody")

func (n *TableBody) Kind() gast.NodeKind {
	return KindTableBody
}

func NewTableBody() *TableBody {
	n := &TableBody{}
	n.Init(n)
	return n
}
