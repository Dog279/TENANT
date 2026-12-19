package md

import (
	"bytes"
	"html/template"
	"strings"
	"sync"

	"tenant/internal/md/goldmark/ast"
	"tenant/internal/md/goldmark/extension"
	"tenant/internal/md/goldmark/parser"
	"tenant/internal/md/goldmark/renderer/html"
	"tenant/internal/md/goldmark/text"
)

var (
	setup    sync.Once
	mdParser parser.Parser
	htmlOut  html.Renderer
)

func init() {
	setup.Do(func() {
		mdParser = parser.New(parser.WithExtensions(extension.TableParser, extension.TaskListItemParser))
		htmlOut = html.New(html.WithExtensions(extension.TableHTMLRenderer, extension.TaskListItemHTMLRenderer))
	})
}

func HTML(src string) template.HTML {
	source := []byte(src)
	var buf bytes.Buffer
	doc := Parse(source)
	imagesToLinks(doc, source)
	if err := htmlOut.Render(&buf, source, doc); err != nil {
		return template.HTML(template.HTMLEscapeString(src))
	}
	return template.HTML(buf.String())
}

func imagesToLinks(doc ast.Node, source []byte) {
	var images []*ast.Image
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if img, ok := n.(*ast.Image); ok && entering {
			images = append(images, img)
		}
		return ast.WalkContinue, nil
	})
	for _, img := range images {
		parent := img.Parent()
		if parent == nil {
			continue
		}
		if insideLink(parent) {
			for c := img.FirstChild(); c != nil; c = img.FirstChild() {
				parent.InsertBefore(img, c)
			}
			parent.RemoveChild(img)
			continue
		}
		link := ast.NewLink(img.Destination)
		link.Title = img.Title
		for c := img.FirstChild(); c != nil; c = img.FirstChild() {
			link.AppendChild(c)
		}
		if !showsText(link, source) {
			link.AppendChild(ast.NewText(text.NewSingleLineValue("image", nil)))
		}
		parent.ReplaceChild(img, link)
	}
}

func insideLink(n ast.Node) bool {
	for ; n != nil; n = n.Parent() {
		if _, ok := n.(*ast.Link); ok {
			return true
		}
	}
	return false
}

func showsText(n ast.Node, source []byte) bool {
	shows := false
	_ = ast.Walk(n, func(c ast.Node, entering bool) (ast.WalkStatus, error) {
		switch v := c.(type) {
		case *ast.Text:
			shows = shows || strings.TrimSpace(v.Value.Value(source)) != ""
		case *ast.CodeSpan:
			shows = true
		}
		if shows {
			return ast.WalkStop, nil
		}
		return ast.WalkContinue, nil
	})
	return shows
}

const maxDepth = 200

func Parse(source []byte) ast.Node {
	doc := mdParser.Parse(source)
	if deeperThan(doc, maxDepth) {
		return asWritten(source)
	}
	return doc
}

func deeperThan(root ast.Node, max int) bool {
	depth := 0
	for n := root; ; {
		if child := n.FirstChild(); child != nil {
			if depth++; depth > max {
				return true
			}
			n = child
			continue
		}
		for n != root && n.NextSibling() == nil {
			n = n.Parent()
			depth--
		}
		if n == root {
			return false
		}
		n = n.NextSibling()
	}
}

func asWritten(source []byte) ast.Node {
	var lines []text.Segment
	for start := 0; start < len(source); {
		stop := len(source)
		if nl := bytes.IndexByte(source[start:], '\n'); nl >= 0 {
			stop = start + nl + 1
		}
		lines = append(lines, text.NewSegment(start, stop))
		start = stop
	}
	doc := ast.NewDocument()
	doc.AppendChild(ast.NewCodeBlock(ast.CodeBlockKindIndented, text.NewLinesFromSegments(lines)))
	return doc
}
