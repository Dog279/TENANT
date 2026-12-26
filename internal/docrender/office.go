package docrender

import (
	"archive/zip"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strconv"
	"strings"
)

const maxColumns = 16384

type archive struct {
	files map[string]*zip.File
	entry int64
	left  int64
}

func openArchive(f *os.File, size int64, lim limits) (*archive, error) {
	r, err := zip.NewReader(f, size)
	if err != nil {
		return nil, err
	}
	a := &archive{files: map[string]*zip.File{}, entry: lim.entry, left: lim.total}
	for _, e := range r.File {
		if a.files[e.Name] == nil {
			a.files[e.Name] = e
		}
	}
	return a, nil
}

type entryReader struct {
	r    io.Reader
	left int64
	a    *archive
}

func (e *entryReader) Read(p []byte) (int, error) {
	room := min(e.left, e.a.left)
	if room <= 0 {
		return 0, errTooLarge
	}
	n, err := e.r.Read(p[:min(int64(len(p)), room)])
	e.left -= int64(n)
	e.a.left -= int64(n)
	return n, err
}

func (a *archive) each(name string, visit func(*xml.Decoder, xml.StartElement) error) error {
	f := a.files[name]
	if f == nil {
		return fmt.Errorf("no part %q in the file", name)
	}
	r, err := f.Open()
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	defer r.Close()
	dec := xml.NewDecoder(&entryReader{r: r, left: a.entry, a: a})
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return nil
		}
		if start, ok := tok.(xml.StartElement); ok && err == nil {
			err = visit(dec, start)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
}

func attr(e xml.StartElement, name string) string {
	for _, a := range e.Attr {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

type richText struct {
	T    []string `xml:"t"`
	Runs []struct {
		T []string `xml:"t"`
	} `xml:"r"`
}

func (t richText) String() string {
	parts := t.T
	for _, r := range t.Runs {
		parts = append(parts, r.T...)
	}
	return strings.Join(parts, "")
}

type sheetRef struct{ name, part string }

func workbookSheets(a *archive) ([]sheetRef, error) {
	parts := map[string]string{}
	err := a.each("xl/_rels/workbook.xml.rels", func(_ *xml.Decoder, e xml.StartElement) error {
		if e.Name.Local == "Relationship" {
			target := attr(e, "Target")
			if !strings.HasPrefix(target, "/") {
				target = "xl/" + target
			}
			parts[attr(e, "Id")] = strings.TrimPrefix(path.Clean(target), "/")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	var sheets []sheetRef
	err = a.each("xl/workbook.xml", func(_ *xml.Decoder, e xml.StartElement) error {
		if e.Name.Local == "sheet" {
			sheets = append(sheets, sheetRef{attr(e, "name"), parts[attr(e, "id")]})
		}
		return nil
	})
	return sheets, err
}

func sharedStrings(a *archive) ([]string, error) {
	const part = "xl/sharedStrings.xml"
	if a.files[part] == nil {
		return nil, nil
	}
	var out []string
	err := a.each(part, func(dec *xml.Decoder, e xml.StartElement) error {
		if e.Name.Local != "si" {
			return nil
		}
		var t richText
		if err := dec.DecodeElement(&t, &e); err != nil {
			return err
		}
		out = append(out, t.String())
		return nil
	})
	return out, err
}

func writeWorkbook(f *os.File, size int64, out *output, lim limits) error {
	a, err := openArchive(f, size, lim)
	if err != nil {
		return err
	}
	sheets, err := workbookSheets(a)
	if err != nil {
		return err
	}
	if len(sheets) == 0 {
		return errors.New("the workbook lists no sheets")
	}
	shared, err := sharedStrings(a)
	if err != nil {
		return err
	}
	for _, s := range sheets {
		if err := out.add("## Sheet: " + oneLine.Replace(s.name) + "\n"); err != nil {
			return out.tooLarge(err)
		}
		if err := out.tooLarge(writeSheet(a, s.part, shared, out, lim.rows)); err != nil {
			return err
		}
	}
	return nil
}

func writeSheet(a *archive, part string, shared []string, out *output, maxRows int) error {
	var row []string
	next, rows := 0, 0
	flush := func() error {
		err := writeRow(row, out)
		clear(row)
		row, next = row[:0], 0
		return err
	}
	err := a.each(part, func(dec *xml.Decoder, e xml.StartElement) error {
		switch e.Name.Local {
		case "row":
			if rows++; rows > maxRows {
				return errTooLarge
			}
			return flush()
		case "c":
			var c cell
			if err := dec.DecodeElement(&c, &e); err != nil {
				return err
			}
			text, err := c.text(shared)
			if err != nil {
				return err
			}
			col := columnOf(c.Ref, next)
			if col >= maxColumns {
				return fmt.Errorf("a cell beyond column %d", maxColumns)
			}
			for len(row) <= col {
				row = append(row, "")
			}
			row[col], next = text, col+1
		}
		return nil
	})
	return errors.Join(err, flush())
}

func writeRow(row []string, out *output) error {
	last := len(row) - 1
	for last >= 0 && row[last] == "" {
		last--
	}
	for i := 0; i <= last; i++ {
		end := "\t"
		if i == last {
			end = "\n"
		}
		if err := errors.Join(out.add(row[i]), out.add(end)); err != nil {
			return err
		}
	}
	return nil
}

func columnOf(ref string, next int) int {
	col := 0
	for _, r := range ref {
		if r < 'A' || r > 'Z' || col > maxColumns {
			break
		}
		col = col*26 + int(r-'A') + 1
	}
	if col == 0 {
		return next
	}
	return col - 1
}

type cell struct {
	Ref     string   `xml:"r,attr"`
	Type    string   `xml:"t,attr"`
	Formula *string  `xml:"f"`
	Value   *string  `xml:"v"`
	Inline  richText `xml:"is"`
}

var oneLine = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ", "\t", " ")

func (c cell) text(shared []string) (string, error) {
	value := ""
	if c.Value != nil {
		value = *c.Value
	}
	if c.Formula != nil && (c.Value == nil || value == "" && c.Type != "str") {
		return "=" + oneLine.Replace(*c.Formula), nil
	}
	switch c.Type {
	case "inlineStr":
		value = c.Inline.String()
	case "s":
		if value == "" {
			return "", nil
		}
		i, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil || i < 0 || i >= len(shared) {
			return "", fmt.Errorf("cell %s names shared string %q of %d", c.Ref, value, len(shared))
		}
		value = shared[i]
	case "b":
		switch strings.TrimSpace(value) {
		case "1", "true":
			value = "TRUE"
		case "0", "false":
			value = "FALSE"
		}
	}
	return oneLine.Replace(value), nil
}

func writeDocument(f *os.File, size int64, out *output, lim limits) error {
	a, err := openArchive(f, size, lim)
	if err != nil {
		return err
	}
	const part = "word/document.xml"
	if a.files[part] == nil {
		return fmt.Errorf("no part %q in the file", part)
	}
	r, err := a.files[part].Open()
	if err != nil {
		return err
	}
	defer r.Close()
	dec := xml.NewDecoder(&entryReader{r: r, left: a.entry, a: a})
	d := document{out: out}
	for err == nil {
		var tok xml.Token
		if tok, err = dec.Token(); err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if skipped[t.Name.Local] {
				err = dec.Skip()
				continue
			}
			err = d.start(t.Name.Local)
		case xml.EndElement:
			err = d.end(t.Name.Local)
		case xml.CharData:
			if d.inText {
				d.line.Write(t)
			}
		}
	}
	if err != io.EOF {
		return out.tooLarge(errors.Join(err, d.flush()))
	}
	return nil
}

var skipped = map[string]bool{"pPr": true, "rPr": true, "Fallback": true, "moveFrom": true}

type document struct {
	out    *output
	line   strings.Builder
	cells  []string
	tables int
	inText bool
}

func (d *document) flush() error {
	text := strings.Join(append(d.cells, d.line.String()), " | ")
	d.cells = nil
	d.line.Reset()
	return d.out.add(text + "\n")
}

func (d *document) start(name string) error {
	switch name {
	case "t":
		d.inText = true
	case "tab":
		d.line.WriteByte('\t')
	case "br", "cr":
		d.line.WriteByte('\n')
	case "noBreakHyphen":
		d.line.WriteByte('-')
	case "p", "tbl":
		if name == "tbl" {
			d.tables++
		}
		if d.line.Len() == 0 {
			return nil
		}
		if d.tables > 0 {
			d.line.WriteByte('\n')
			return nil
		}
		return d.flush()
	}
	return nil
}

func (d *document) end(name string) error {
	switch {
	case name == "t":
		d.inText = false
	case name == "tbl":
		d.tables--
	case name == "p" && d.tables == 0:
		return d.flush()
	case name == "tc" && d.tables == 1:
		d.cells = append(d.cells, strings.Join(strings.Fields(d.line.String()), " "))
		d.line.Reset()
	case name == "tr" && d.tables == 1:
		text := strings.Join(d.cells, " | ")
		d.cells = nil
		return d.out.add(text + "\n")
	}
	return nil
}
