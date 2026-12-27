package docrender

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, name, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func writeZip(t *testing.T, name string, parts map[string]string) string {
	t.Helper()
	var b strings.Builder
	w := zip.NewWriter(&b)
	for part, body := range parts {
		p, err := w.Create(part)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return writeFile(t, name, b.String())
}

func sheetXML(rows string) string {
	return `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>` + rows + `</sheetData></worksheet>`
}

func workbook(first, second string) map[string]string {
	return map[string]string{
		"xl/workbook.xml": `<workbook xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets>` +
			`<sheet name="Summary &amp; notes" sheetId="7" r:id="rId9"/><sheet name="Detail" sheetId="1" r:id="rId1"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels": `<Relationships><Relationship Id="rId1" Target="/xl/worksheets/sheet1.xml"/>` +
			`<Relationship Id="rId9" Target="worksheets/sheet2.xml"/></Relationships>`,
		"xl/sharedStrings.xml":     `<sst><si><t>Region</t></si><si><r><t>Net </t></r><r><rPr><b/></rPr><t>cost</t></r><rPh><t>no</t></rPh></si></sst>`,
		"xl/worksheets/sheet2.xml": sheetXML(first),
		"xl/worksheets/sheet1.xml": sheetXML(second),
	}
}

func mustRender(t *testing.T, path string, maxChars int, lim limits) string {
	t.Helper()
	text, more, note, err := render(path, maxChars, lim)
	if err != nil || more != 0 || note != "" {
		t.Fatalf("%d more, note %q, err %v", more, note, err)
	}
	return text
}

var wide = limits{file: 1 << 20, entry: 1 << 20, total: 1 << 20, rows: 1000}

func TestRender_Workbook(t *testing.T) {
	path := writeZip(t, "book.XLSX", workbook(
		`<row r="1"><c r="A1" t="s"><v>0</v></c><c r="D1" t="s"><v>1</v></c><c r="E1"/></row><row r="2"/>`+
			`<row r="3"><c r="B3" t="inlineStr"><is><t>two`+"\n"+`lines</t></is></c><c><v>0.10</v></c><c t="b"><v>1</v></c><c t="b"><v>0</v></c><c t="e"><v>#DIV/0!</v></c></row>`,
		`<row><c r="A1"><f>SUM(B1:B2)</f><v>42</v></c><c r="B1"><f>A1*2</f></c><c r="C1"><f>A1*3</f><v></v></c><c r="D1" t="str"><f>T(1)</f><v></v></c><c r="AA1"><v>1</v></c></row>`))
	want := "## Sheet: Summary & notes\nRegion\t\t\tNet cost\n\ttwo lines\t0.10\tTRUE\tFALSE\t#DIV/0!\n" +
		"## Sheet: Detail\n42\t=A1*2\t=A1*3" + strings.Repeat("\t", 24) + "1\n"
	text, more, note, err := Render(path, 10_000)
	if text != want || more != 0 || note != "" || err != nil {
		t.Fatalf("got %q, %q, %v\nwant %q", text, note, err, want)
	}
}

func TestRender_Document(t *testing.T) {
	path := writeZip(t, "memo.docx", map[string]string{"word/document.xml": `<w:document xmlns:w="w"><w:body>` +
		`<w:p><w:pPr><w:tabs><w:tab/></w:tabs></w:pPr><w:r><w:t>Total: </w:t></w:r><w:r><w:t>4,310</w:t><w:tab/><w:t>EUR</w:t><w:br/><w:t>net</w:t></w:r></w:p>` +
		`<w:tbl><w:tr><w:tc><w:p><w:r><w:t>Item</w:t></w:r></w:p><w:p><w:r><w:t>name</w:t></w:r></w:p></w:tc><w:tc><w:p/></w:tc><w:tc><w:p><w:r><w:t>Cost</w:t></w:r></w:p></w:tc></w:tr>` +
		`<w:tr><w:tc><w:tbl><w:tr><w:tc><w:p><w:r><w:t>in</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>ner</w:t></w:r></w:p></w:tc></w:tr></w:tbl></w:tc><w:tc><w:p><w:r><w:t>9</w:t></w:r></w:p></w:tc></w:tr></w:tbl>` +
		`<w:p><w:del><w:r><w:delText>old</w:delText></w:r></w:del><w:r><w:t>After.</w:t></w:r></w:p></w:body></w:document>`})
	want := "Total: 4,310\tEUR\nnet\nItem name |  | Cost\nin ner | 9\nAfter.\n"
	if got := mustRender(t, path, 10_000, wide); got != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}

func TestRender_PlainTextAndTheCut(t *testing.T) {
	if got := mustRender(t, writeFile(t, "a.csv", "a,b\xff\n"), 100, wide); got != "a,b\uFFFD\n" {
		t.Errorf("csv = %q", got)
	}
	if got, more, note, err := render(writeFile(t, "a.md", "ééééé"), 3, wide); got != "ééé" || more != 2 || note != "" || err != nil {
		t.Errorf("cut = %q, %d more, %q, %v", got, more, note, err)
	}
	if got := mustRender(t, writeFile(t, "a.md", "ééé"), 3, wide); got != "ééé" {
		t.Errorf("exact fit = %q", got)
	}
	book := writeZip(t, "a.xlsx", workbook(`<row><c><v>12345</v></c></row>`, ""))
	if got, more, _, _ := render(book, 30, wide); got != "## Sheet: Summary & notes\n1234" || more != 19 {
		t.Errorf("cut across writes = %q, %d more", got, more)
	}
}

func TestRender_WhatItCannotReadIsANote(t *testing.T) {
	badIndex := workbook(`<row><c t="s"><v>9</v></c></row>`, "")
	badXML := workbook(`<row><c>`, "")
	for name, tc := range map[string]struct{ path, want string }{
		"unknown kind":   {writeFile(t, "deck.PDF", "%PDF"), "not rendered: .pdf"},
		"no extension":   {writeFile(t, "Makefile", "all:"), "no file extension"},
		"a folder":       {t.TempDir(), "not a regular file"},
		"broken zip":     {writeFile(t, "a.xlsx", "PK not a zip"), "not a valid zip"},
		"broken xml":     {writeZip(t, "b.xlsx", badXML), "XML syntax error"},
		"broken index":   {writeZip(t, "c.xlsx", badIndex), "shared string"},
		"not a workbook": {writeZip(t, "d.xlsx", map[string]string{"x": "y"}), "no part"},
		"not a document": {writeZip(t, "e.docx", map[string]string{"x": "y"}), "no part"},
		"too big":        {writeFile(t, "f.txt", strings.Repeat("x", 1<<20+1)), "larger than"},
	} {
		text, _, note, err := render(tc.path, 100, wide)
		if text != "" || err != nil || !strings.HasPrefix(note, "not rendered: ") || !strings.Contains(note, tc.want) {
			t.Errorf("%s: %q, %q, %v", name, text, note, err)
		}
	}
	if _, _, _, err := Render(filepath.Join(t.TempDir(), "gone.txt"), 100); err == nil {
		t.Error("a missing file is an error")
	}
}

func TestRender_StopsAtItsLimits(t *testing.T) {
	partly := func(path string, lim limits) string {
		t.Helper()
		text, more, note, err := render(path, 1<<30, lim)
		if err != nil || more != 0 || note != "part of the file was too large to read" {
			t.Errorf("%d more, note %q, %v", more, note, err)
		}
		return text
	}
	row := `<row><c><v>1</v></c></row>`
	path := writeZip(t, "a.xlsx", workbook(strings.Repeat(row, 5), row))
	rows := wide
	rows.rows = 3
	if got := partly(path, rows); strings.Count(got, "1\n") != 4 || !strings.Contains(got, "Detail") {
		t.Errorf("rows: %q", got)
	}
	path = writeZip(t, "b.xlsx", workbook(strings.Repeat(row, 5000), row))
	entry := wide
	entry.entry = 20_000
	if got := partly(path, entry); !strings.Contains(got, "## Sheet: Detail\n1\n") {
		t.Errorf("entry: %d bytes", len(got))
	}
	total := wide
	total.total = 20_000
	if got := partly(path, total); strings.Contains(got, "Detail\n1\n") {
		t.Errorf("total: %d bytes", len(got))
	}
	parts := workbook(strings.Repeat(`<row><c t="s"><v>0</v></c></row>`, 1000), "")
	parts["xl/sharedStrings.xml"] = "<sst><si><t>" + strings.Repeat("x", 10_000) + "</t></si></sst>"
	if got := partly(writeZip(t, "c.xlsx", parts), wide); len(got) > 1<<20+1000 {
		t.Errorf("a repeated string grew to %d bytes", len(got))
	}
}
