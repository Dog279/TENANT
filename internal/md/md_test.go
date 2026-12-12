package md_test

import (
	"strings"
	"testing"

	"tenant/internal/md"
	"tenant/internal/md/goldmark/parser"
)

// HTML in the Markdown is text on the page: escaped, never a tag. Script
// schemes in links are dropped.
func TestHTML_RawHTMLIsText(t *testing.T) {
	out := string(md.HTML("hi <script>alert(1)</script> <b>x</b>\n\n<div>block</div>\n\n[l](javascript:alert(1)) ![i](javascript:x)"))
	for _, bad := range []string{"<script", "<b>", "<div>", "javascript:"} {
		if strings.Contains(out, bad) {
			t.Errorf("%q reached the HTML:\n%s", bad, out)
		}
	}
	for _, want := range []string{"&lt;script&gt;", "&lt;b&gt;x&lt;/b&gt;", "&lt;div&gt;block&lt;/div&gt;", `<a href="">l</a>`} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

// An image is a link, never an <img>: the page must not fetch an address the
// text names. The alt text is the link's text; without one it says "image".
func TestHTML_ImagesAreLinks(t *testing.T) {
	out := string(md.HTML("![a chart](https://example.com/c.png \"t\") and ![](https://example.com/d.png)\n\n[![inner](https://example.com/i.png)](https://example.com/page)\n\n![ref][r]\n\n[r]: https://example.com/r.png\n"))
	if strings.Contains(out, "<img") || strings.Contains(out, "src=") {
		t.Fatalf("an image reached the HTML:\n%s", out)
	}
	for _, want := range []string{
		`<a href="https://example.com/c.png" title="t">a chart</a>`,
		`<a href="https://example.com/d.png">image</a>`,
		`<a href="https://example.com/page">inner</a>`, // an image inside a link: the link stays, with the alt text
		`<a href="https://example.com/r.png">ref</a>`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

// The structure a model writes most comes through: headings, lists, code,
// tables and task boxes.
func TestHTML_RendersStructure(t *testing.T) {
	out := string(md.HTML("## H\n\n- a\n- [x] b\n\n```go\nx := 1\n```\n\n| c | d |\n|---|---|\n| 1 | 2 |\n"))
	for _, want := range []string{"<h2>H</h2>", "<ul>", "<li>a</li>", `type="checkbox"`, `<pre><code class="language-go">x := 1`, "<table>", "<th>c</th>", "<td>2</td>"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

// Concurrent renders share one parser and renderer safely.
func TestHTML_Concurrent(t *testing.T) {
	done := make(chan struct{})
	for i := 0; i < 8; i++ {
		go func() {
			defer func() { done <- struct{}{} }()
			for j := 0; j < 50; j++ {
				if !strings.Contains(string(md.HTML("# t\n\n- x")), "<h1>t</h1>") {
					t.Error("bad render under concurrency")
					return
				}
			}
		}()
	}
	for i := 0; i < 8; i++ {
		<-done
	}
}

// A fence's language goes through the escaping writer: a quote in it cannot
// break out of the class attribute.
func TestHTML_FenceLanguageIsEscaped(t *testing.T) {
	out := string(md.HTML("```x\"><script>alert(1)</script>\nhi\n```\n"))
	if strings.Contains(out, "<script") || !strings.Contains(out, `class="language-x&quot;&gt;`) {
		t.Fatalf("fence language reached the attribute unescaped:\n%s", out)
	}
}

// Without raw-HTML parsers, the tags of a former HTML block are text and its
// body is ordinary Markdown: a heading inside a comment renders as a heading.
// Pinned so a future port of an upstream change cannot bring the block back.
func TestHTML_FormerHTMLBlockBodyIsMarkdown(t *testing.T) {
	out := string(md.HTML("<!--\n# Inside\n-->\n"))
	if !strings.Contains(out, "&lt;!--") || !strings.Contains(out, "<h1>Inside</h1>") || strings.Contains(out, "<!--") {
		t.Fatalf("former HTML block rendered unexpectedly:\n%s", out)
	}
}

// A text decides neither how deep the renderers go nor how long they take.
// Each of these nested one level for each repeat, or took time that grew with
// the square of the repeats: sixteen million '>' ended the process, and
// twenty thousand "*a " took two seconds. Now they are a quarter of a million
// each, and the text is still shown.
func TestHTML_NestingIsLimited(t *testing.T) {
	const n = 250_000
	for name, src := range map[string]string{
		"quotes":       strings.Repeat(">", n) + " the end",
		"lists":        strings.Repeat("- ", n) + "the end",
		"emphasis":     strings.Repeat("*a ", n) + "x" + strings.Repeat("*", n) + " the end",
		"underscores":  strings.Repeat("_a ", n) + "x" + strings.Repeat("_", n) + " the end",
		"only openers": strings.Repeat("*a ", n) + strings.Repeat("*", n) + " the end",
		"mixed marks":  strings.Repeat("*a **b ", n/2) + "x" + strings.Repeat("** *", n/2) + " the end",
		"images":       strings.Repeat("![", n) + "the end" + strings.Repeat("](u)", n),
		"links":        strings.Repeat("[", n) + "the end" + strings.Repeat("](u)", n),
		"quote lines":  strings.Repeat(strings.Repeat("> ", 300)+"the end\n", 200),
	} {
		out := string(md.HTML(src))
		if !strings.Contains(out, "the end") {
			t.Errorf("%s: the text is not shown", name)
		}
		if got := strings.Count(out, "<blockquote>"); got > parser.MaxBlockNesting {
			t.Errorf("%s: %d quotes nest, more than %d", name, got, parser.MaxBlockNesting)
		}
	}
}

// Up to the limit a quote in a quote is a quote; past it the marker is text.
// What people write nests a few levels and is not touched.
func TestHTML_NestingUpToTheLimit(t *testing.T) {
	limit := parser.MaxBlockNesting
	for _, c := range []struct{ depth, quotes int }{{3, 3}, {limit, limit}, {limit + 5, limit}} {
		out := string(md.HTML(strings.Repeat("> ", c.depth) + "inside"))
		if got := strings.Count(out, "<blockquote>"); got != c.quotes {
			t.Errorf("%d '>': %d quotes, want %d", c.depth, got, c.quotes)
		}
		if past := c.depth > limit; strings.Contains(out, "&gt;") != past {
			t.Errorf("%d '>': a marker shown as text = %v, want %v", c.depth, !past, past)
		}
	}
	out := string(md.HTML("- a\n  - b\n    - c\n      > *d **e** f*\n"))
	for _, want := range []string{"<ul>\n<li>a\n<ul>\n<li>b\n<ul>\n<li>c", "<blockquote>\n<p><em>d <strong>e</strong> f</em></p>"} {
		if !strings.Contains(out, want) {
			t.Errorf("ordinary nesting lost %q:\n%s", want, out)
		}
	}
}

// A tree deeper than the limit of the whole tree comes back as the text as
// written, in one block: emphasis inside emphasis is how to make one.
func TestParse_ADeepTreeIsShownAsWritten(t *testing.T) {
	deep := strings.Repeat("*a ", 400) + "x" + strings.Repeat("*", 400)
	out := string(md.HTML(deep))
	if strings.Contains(out, "<em>") || !strings.HasPrefix(out, "<pre><code>*a *a ") {
		t.Errorf("a tree 400 deep was drawn as Markdown:\n%.200s", out)
	}
	if out := string(md.HTML(strings.Repeat("*a ", 20) + "x" + strings.Repeat("*", 20))); strings.Count(out, "<em>") != 20 {
		t.Errorf("emphasis 20 deep was not drawn as emphasis:\n%.300s", out)
	}
}
