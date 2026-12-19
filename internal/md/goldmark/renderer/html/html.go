package html

import (
	"bytes"
	"io"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"tenant/internal/md/goldmark/ast"
	"tenant/internal/md/goldmark/renderer"
	"tenant/internal/md/goldmark/util"
)

type Renderer = renderer.Renderer[io.Writer]

type NodeRenderer = renderer.NodeRenderer[io.Writer]

type NodeRendererDecorator = renderer.NodeRendererDecorator[io.Writer]

func NodeRendererFunc(f func(w io.Writer, source []byte,
	n ast.Node, entering bool, rc renderer.Context) (ast.WalkStatus, error)) NodeRenderer {
	return renderer.NodeRendererFunc(f)
}

type Extension = renderer.Extension[Config]

type Option = renderer.Option[Config]

func WithNodeRenderers(nodeRenderers map[ast.NodeKind]NodeRenderer) Option {
	return renderer.WithNodeRenderers[io.Writer, Config](nodeRenderers)
}

func WithNodeRenderer(kind ast.NodeKind, nodeRenderer NodeRenderer) Option {
	return renderer.WithNodeRenderer[io.Writer, Config](kind, nodeRenderer)
}

func WithNodeRendererDecorators(decorators map[ast.NodeKind]NodeRendererDecorator) Option {
	return renderer.WithNodeRendererDecorators[io.Writer, Config](decorators)
}

func WithNodeRendererDecorator(kind ast.NodeKind, decorator NodeRendererDecorator) Option {
	return renderer.WithNodeRendererDecorator[io.Writer, Config](kind, decorator)
}

func WithExtensions(extensions ...Extension) Option {
	return renderer.WithExtensions[io.Writer](extensions...)
}

type IsInTightBlockFunc func(n ast.Node) bool

func IsInTightBlock(n ast.Node) bool {
	parent := n.Parent()
	if parent == nil {
		return false
	}
	gp := parent.Parent()
	if gp == nil {
		return false
	}
	if list, ok := gp.(*ast.List); ok {
		return list.IsTight
	}
	return false
}

type ParagraphConfig struct {
	IsInTightBlockFunc IsInTightBlockFunc
}

type Config struct {
	renderer.Config[io.Writer, Config]
	HardWraps         bool
	LineBreakStrategy LineBreakStrategy
	XHTML             bool
	Paragraph         ParagraphConfig
}

func (c Config) Default() Config {
	return Config{
		HardWraps:         false,
		LineBreakStrategy: nil,
		XHTML:             false,
		Paragraph: ParagraphConfig{
			IsInTightBlockFunc: IsInTightBlock,
		},
	}
}

func WithHardWraps() Option {
	return renderer.NewOptionFunc(func(c *Config) {
		c.HardWraps = true
	})
}

type LineBreakStrategy interface {
	SoftLineBreak(thisLastRune rune, siblingFirstRune rune) bool
}

func WithLineBreakStrategy(strategy LineBreakStrategy) Option {
	return renderer.NewOptionFunc(func(c *Config) {
		c.LineBreakStrategy = strategy
	})
}

type simpleEastAsianLineBreakStrategy struct{}

var SimpleEastAsianLineBreakStrategy LineBreakStrategy = &simpleEastAsianLineBreakStrategy{}

func (s *simpleEastAsianLineBreakStrategy) SoftLineBreak(thisLastRune rune, siblingFirstRune rune) bool {
	return !util.IsEastAsianWideRune(thisLastRune) || !util.IsEastAsianWideRune(siblingFirstRune)
}

type cssText3LineBreakStrategy struct{}

var CSSText3LineBreakStrategy LineBreakStrategy = &cssText3LineBreakStrategy{}

func (s *cssText3LineBreakStrategy) SoftLineBreak(thisLastRune rune, siblingFirstRune rune) bool {
	if thisLastRune == '\u200B' || siblingFirstRune == '\u200B' {
		return false
	}

	thisLastRuneEastAsianWidth := util.EastAsianWidth(thisLastRune)
	siblingFirstRuneEastAsianWidth := util.EastAsianWidth(siblingFirstRune)
	if (thisLastRuneEastAsianWidth == "F" ||
		thisLastRuneEastAsianWidth == "W" ||
		thisLastRuneEastAsianWidth == "H") &&
		(siblingFirstRuneEastAsianWidth == "F" ||
			siblingFirstRuneEastAsianWidth == "W" ||
			siblingFirstRuneEastAsianWidth == "H") {
		return unicode.Is(unicode.Hangul, thisLastRune) || unicode.Is(unicode.Hangul, siblingFirstRune)
	}

	if util.IsSpaceDiscardingUnicodeRune(thisLastRune) ||
		unicode.IsPunct(thisLastRune) ||
		thisLastRune == '\u3000' ||
		util.IsSpaceDiscardingUnicodeRune(siblingFirstRune) ||
		unicode.IsPunct(siblingFirstRune) ||
		siblingFirstRune == '\u3000' {
		return false
	}

	return true
}

func WithXHTML() Option {
	return renderer.NewOptionFunc(func(c *Config) {
		c.XHTML = true
	})
}

func WithIsInTightBlockFunc(fn IsInTightBlockFunc) Option {
	return renderer.NewOptionFunc(func(c *Config) {
		c.Paragraph.IsInTightBlockFunc = fn
	})
}

var htmlWriterKey = renderer.NewContextKey()
var textWriterKey = renderer.NewContextKey()
var linkURLWriterKey = renderer.NewContextKey()

type htmlRenderer struct {
	*renderer.Helper[io.Writer, Config]
}

func New(opts ...Option) Renderer {
	cm := NewCommonMark()
	opts = append([]Option{WithExtensions(cm)}, opts...)
	var hb renderer.HelperBuilder[io.Writer, Config]
	helper := hb.Options(opts...).OnBeforeRender(
		func(w io.Writer, _ []byte, _ ast.Node, rc renderer.Context) error {
			var hw io.Writer = &htmlWriter{w.(util.BufWriter)}
			var tw io.Writer = &textWriter{w.(util.BufWriter)}
			var lw io.Writer = &linkURLWriter{w.(util.BufWriter)}
			rc.Set(htmlWriterKey, hw)
			rc.Set(textWriterKey, tw)
			rc.Set(linkURLWriterKey, lw)
			return nil
		}).Build()
	r := &htmlRenderer{
		Helper: helper,
	}
	return r
}

func (r *htmlRenderer) Render(w io.Writer, source []byte, n ast.Node, opts ...renderer.RenderOption) error {
	if ew, ok := w.(util.ErrorBufWriter); ok {
		return r.Helper.Render(ew, source, n, opts...)
	}

	return r.Helper.Render(util.NewErrorBufWriterSize(w, len(source)*3), source, n, opts...)
}

func (r *htmlRenderer) RenderStringSource(w io.Writer, source string, n ast.Node, opts ...renderer.RenderOption) error {
	return r.Render(w, util.StringToReadOnlyBytes(source), n, opts...)
}

func ContextHTMLWriter(rc renderer.Context) util.BufWriter {
	v := rc.Get(htmlWriterKey)
	if v == nil {
		panic("HTMLWriter not found in context")
	}
	return v.(util.BufWriter)
}

func ContextTextWriter(rc renderer.Context) util.BufWriter {
	v := rc.Get(textWriterKey)
	if v == nil {
		panic("TextWriter not found in context")
	}
	return v.(util.BufWriter)
}

func ContextLinkURLWriter(rc renderer.Context) util.BufWriter {
	v := rc.Get(linkURLWriterKey)
	if v == nil {
		panic("LinkURLWriter not found in context")
	}
	return v.(util.BufWriter)
}

type commonMark struct {
	opts   []Option
	config *Config
}

func NewCommonMark(opts ...Option) Extension {
	return &commonMark{opts: opts}
}

func (e *commonMark) RendererOptions(cfg *Config) []Option {
	if len(e.opts) != 0 {
		thisConfig := *cfg
		for _, opt := range e.opts {
			opt.SetFormatOption(&thisConfig)
		}
		cfg = &thisConfig
	}
	e.config = cfg
	noop := NodeRendererFunc(func(
		_ io.Writer, _ []byte, _ ast.Node, _ bool, _ renderer.Context) (ast.WalkStatus, error) {
		return ast.WalkSkipChildren, nil
	})

	return []Option{
		WithNodeRenderers(map[ast.NodeKind]NodeRenderer{
			ast.KindDocument:                NodeRendererFunc(e.renderDocument),
			ast.KindHeading:                 NodeRendererFunc(e.renderHeading),
			ast.KindBlockquote:              NodeRendererFunc(e.renderBlockquote),
			ast.KindCodeBlock:               NodeRendererFunc(e.renderCodeBlock),
			ast.KindList:                    NodeRendererFunc(e.renderList),
			ast.KindListItem:                NodeRendererFunc(e.renderListItem),
			ast.KindParagraph:               NodeRendererFunc(e.renderParagraph),
			ast.KindThematicBreak:           NodeRendererFunc(e.renderThematicBreak),
			ast.KindLinkReferenceDefinition: noop,
			ast.KindAutoLink:                NodeRendererFunc(e.renderAutoLink),
			ast.KindCodeSpan:                NodeRendererFunc(e.renderCodeSpan),
			ast.KindEmphasis:                NodeRendererFunc(e.renderEmphasis),
			ast.KindStrong:                  NodeRendererFunc(e.renderStrong),
			ast.KindImage:                   NodeRendererFunc(e.renderImage),
			ast.KindLink:                    NodeRendererFunc(e.renderLink),
			ast.KindText:                    NodeRendererFunc(e.renderText),
		},
		),
	}
}

var GlobalAttributeFilter = util.NewBytesFilterString(`accesskey,autocapitalize,autofocus,class,contenteditable,dir,draggable,enterkeyhint,hidden,id,inert,inputmode,is,itemid,itemprop,itemref,itemscope,itemtype,lang,part,role,slot,spellcheck,style,tabindex,title,translate`)

func (e *commonMark) renderDocument(
	_ io.Writer, _ []byte, _ ast.Node, _ bool, _ renderer.Context) (ast.WalkStatus, error) {
	return ast.WalkContinue, nil
}

var HeadingAttributeFilter = GlobalAttributeFilter

func (e *commonMark) renderHeading(
	writer io.Writer, source []byte, node ast.Node, entering bool, rc renderer.Context) (ast.WalkStatus, error) {
	w := writer.(util.BufWriter)
	n := node.(*ast.Heading)
	if entering {
		_, _ = w.WriteString("<h")
		_ = w.WriteByte("0123456"[n.Level])
		if n.Attributes() != nil {
			RenderAttributes(w, source, node, HeadingAttributeFilter, rc)
		}
		_ = w.WriteByte('>')
	} else {
		_, _ = w.WriteString("</h")
		_ = w.WriteByte("0123456"[n.Level])
		_, _ = w.WriteString(">\n")
	}
	return ast.WalkContinue, nil
}

var BlockquoteAttributeFilter = GlobalAttributeFilter.ExtendString(`cite`)

func (e *commonMark) renderBlockquote(
	writer io.Writer, source []byte, n ast.Node, entering bool, rc renderer.Context) (ast.WalkStatus, error) {
	w := writer.(util.BufWriter)
	if entering {
		if n.Attributes() != nil {
			_, _ = w.WriteString("<blockquote")
			RenderAttributes(w, source, n, BlockquoteAttributeFilter, rc)
			_ = w.WriteByte('>')
		} else {
			_, _ = w.WriteString("<blockquote>\n")
		}
	} else {
		_, _ = w.WriteString("</blockquote>\n")
	}
	return ast.WalkContinue, nil
}

func (e *commonMark) renderCodeBlock(
	writer io.Writer, source []byte, node ast.Node, entering bool, rc renderer.Context) (ast.WalkStatus, error) {
	w := writer.(util.BufWriter)
	n := node.(*ast.CodeBlock)
	if entering {
		tw := ContextTextWriter(rc)
		_, _ = w.WriteString("<pre><code")
		language, ok := n.Language(source)
		if ok {
			_, _ = w.WriteString(" class=\"language-")
			_, _ = tw.WriteString(language)
			_ = w.WriteByte('"')
		}
		_ = w.WriteByte('>')
		_, _ = n.Value.WriteTo(tw, source)
	} else {
		_, _ = w.WriteString("</code></pre>\n")
	}
	return ast.WalkContinue, nil
}

var ListAttributeFilter = GlobalAttributeFilter.ExtendString(`start,reversed,type`)

func (e *commonMark) renderList(
	writer io.Writer, source []byte, node ast.Node, entering bool, rc renderer.Context) (ast.WalkStatus, error) {
	w := writer.(util.BufWriter)
	n := node.(*ast.List)
	tag := "ul"
	if n.IsOrdered() {
		tag = "ol"
	}
	if entering {
		_ = w.WriteByte('<')
		_, _ = w.WriteString(tag)
		if n.IsOrdered() && n.Start != 1 {
			_, _ = w.WriteString(" start=\"")
			var buf [20]byte
			_, _ = w.Write(strconv.AppendInt(buf[:0], int64(n.Start), 10))
			_ = w.WriteByte('"')
		}
		if n.Attributes() != nil {
			RenderAttributes(w, source, n, ListAttributeFilter, rc)
		}
		_, _ = w.WriteString(">\n")
	} else {
		_, _ = w.WriteString("</")
		_, _ = w.WriteString(tag)
		_, _ = w.WriteString(">\n")
	}
	return ast.WalkContinue, nil
}

var ListItemAttributeFilter = GlobalAttributeFilter.ExtendString(`value`)

func (e *commonMark) renderListItem(
	writer io.Writer, source []byte, n ast.Node, entering bool, rc renderer.Context) (ast.WalkStatus, error) {
	w := writer.(util.BufWriter)
	if entering {
		if n.Attributes() != nil {
			_, _ = w.WriteString("<li")
			RenderAttributes(w, source, n, ListItemAttributeFilter, rc)
			_ = w.WriteByte('>')
		} else {
			_, _ = w.WriteString("<li>")
		}
		fc := n.FirstChild()
		if fc != nil {
			if paragraph, ok := fc.(*ast.Paragraph); !ok || !e.config.Paragraph.IsInTightBlockFunc(paragraph) {
				_ = w.WriteByte('\n')
			}
		}
	} else {
		_, _ = w.WriteString("</li>\n")
	}
	return ast.WalkContinue, nil
}

var ParagraphAttributeFilter = GlobalAttributeFilter

func (e *commonMark) renderParagraph(
	writer io.Writer, source []byte, n ast.Node, entering bool, rc renderer.Context) (ast.WalkStatus, error) {
	w := writer.(util.BufWriter)
	if e.config.Paragraph.IsInTightBlockFunc(n) {
		if !entering && n.NextSibling() != nil && n.FirstChild() != nil {
			_ = w.WriteByte('\n')
		}
		return ast.WalkContinue, nil
	}
	if entering {
		if n.Attributes() != nil {
			_, _ = w.WriteString("<p")
			RenderAttributes(w, source, n, ParagraphAttributeFilter, rc)
			_ = w.WriteByte('>')
		} else {
			_, _ = w.WriteString("<p>")
		}
	} else {
		_, _ = w.WriteString("</p>\n")
	}
	return ast.WalkContinue, nil
}

var ThematicAttributeFilter = GlobalAttributeFilter.ExtendString(`align,color,noshade,size,width`)

func (e *commonMark) renderThematicBreak(
	writer io.Writer, source []byte, n ast.Node, entering bool, rc renderer.Context) (ast.WalkStatus, error) {
	w := writer.(util.BufWriter)
	if !entering {
		return ast.WalkContinue, nil
	}
	_, _ = w.WriteString("<hr")
	if n.Attributes() != nil {
		RenderAttributes(w, source, n, ThematicAttributeFilter, rc)
	}
	if e.config.XHTML {
		_, _ = w.WriteString(" />\n")
	} else {
		_, _ = w.WriteString(">\n")
	}
	return ast.WalkContinue, nil
}

var LinkAttributeFilter = GlobalAttributeFilter.ExtendString(`download,href,lang,media,ping,referrerpolicy,rel,shape,target`)

func (e *commonMark) renderAutoLink(
	writer io.Writer, source []byte, node ast.Node, entering bool, rc renderer.Context) (ast.WalkStatus, error) {
	w := writer.(util.BufWriter)
	n := node.(*ast.AutoLink)
	if !entering {
		return ast.WalkContinue, nil
	}
	_, _ = w.WriteString(`<a href="`)
	dest := n.Destination.Value(source)
	if !IsDangerousURL(dest) {
		_, _ = ContextLinkURLWriter(rc).WriteString(dest)
	}
	if n.Attributes() != nil {
		_ = w.WriteByte('"')
		RenderAttributes(w, source, n, LinkAttributeFilter, rc)
		_ = w.WriteByte('>')
	} else {
		_, _ = w.WriteString(`">`)
	}
	_, _ = n.Label.WriteTo(ContextTextWriter(rc), source)
	_, _ = w.WriteString(`</a>`)
	return ast.WalkContinue, nil
}

var CodeAttributeFilter = GlobalAttributeFilter

func (e *commonMark) renderCodeSpan(
	writer io.Writer, source []byte, n ast.Node, entering bool, rc renderer.Context) (ast.WalkStatus, error) {
	w := writer.(util.BufWriter)
	tw := ContextTextWriter(rc)
	if entering {
		if n.Attributes() != nil {
			_, _ = w.WriteString("<code")
			RenderAttributes(w, source, n, CodeAttributeFilter, rc)
			_ = w.WriteByte('>')
		} else {
			_, _ = w.WriteString("<code>")
		}
		_, _ = n.(*ast.CodeSpan).Value.WriteTo(tw, source)
		return ast.WalkSkipChildren, nil
	}
	_, _ = w.WriteString("</code>")
	return ast.WalkContinue, nil
}

var EmphasisAttributeFilter = GlobalAttributeFilter

func (e *commonMark) renderEmphasis(
	writer io.Writer, source []byte, node ast.Node, entering bool, rc renderer.Context) (ast.WalkStatus, error) {
	w := writer.(util.BufWriter)
	if entering {
		_ = w.WriteByte('<')
		_, _ = w.WriteString("em")
		if node.Attributes() != nil {
			RenderAttributes(w, source, node, EmphasisAttributeFilter, rc)
		}
		_ = w.WriteByte('>')
	} else {
		_, _ = w.WriteString("</em>")
	}
	return ast.WalkContinue, nil
}

var StrongAttributeFilter = GlobalAttributeFilter

func (e *commonMark) renderStrong(
	writer io.Writer, source []byte, node ast.Node, entering bool, rc renderer.Context) (ast.WalkStatus, error) {
	w := writer.(util.BufWriter)
	if entering {
		_ = w.WriteByte('<')
		_, _ = w.WriteString("strong")
		if node.Attributes() != nil {
			RenderAttributes(w, source, node, StrongAttributeFilter, rc)
		}
		_ = w.WriteByte('>')
	} else {
		_, _ = w.WriteString("</strong>")
	}
	return ast.WalkContinue, nil
}

func (e *commonMark) renderLink(
	writer io.Writer, source []byte, node ast.Node, entering bool, rc renderer.Context) (ast.WalkStatus, error) {
	w := writer.(util.BufWriter)
	n := node.(*ast.Link)
	if entering {
		_, _ = w.WriteString("<a href=\"")
		dest := n.Destination.Value(source)
		if !IsDangerousURL(dest) {
			_, _ = ContextLinkURLWriter(rc).WriteString(dest)
		}
		_ = w.WriteByte('"')
		if !n.Title.IsEmpty() {
			_, _ = w.WriteString(` title="`)
			_, _ = n.Title.WriteTo(ContextTextWriter(rc), source)
			_ = w.WriteByte('"')
		}
		if n.Attributes() != nil {
			RenderAttributes(w, source, n, LinkAttributeFilter, rc)
		}
		_ = w.WriteByte('>')
	} else {
		_, _ = w.WriteString("</a>")
	}
	return ast.WalkContinue, nil
}

var ImageAttributeFilter = GlobalAttributeFilter.ExtendString(`align,border,crossorigin,decoding,height,importance,intrinsicsize,ismap,loading,referrerpolicy,sizes,srcset,usemap,width`)

func (e *commonMark) renderImage(
	writer io.Writer, source []byte, node ast.Node, entering bool, rc renderer.Context) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}
	w := writer.(util.BufWriter)
	n := node.(*ast.Image)
	_, _ = w.WriteString("<img src=\"")
	dest := n.Destination.Value(source)
	if !IsDangerousURL(dest) {
		_, _ = ContextLinkURLWriter(rc).WriteString(dest)
	}
	_, _ = w.WriteString(`" alt="`)
	e.renderTexts(w, source, n, rc)
	_ = w.WriteByte('"')
	if !n.Title.IsEmpty() {
		_, _ = w.WriteString(` title="`)
		_, _ = n.Title.WriteTo(ContextTextWriter(rc), source)
		_ = w.WriteByte('"')
	}
	if n.Attributes() != nil {
		RenderAttributes(w, source, n, ImageAttributeFilter, rc)
	}
	if e.config.XHTML {
		_, _ = w.WriteString(" />")
	} else {
		_, _ = w.WriteString(">")
	}
	return ast.WalkSkipChildren, nil
}

func (e *commonMark) renderText(
	writer io.Writer, source []byte, node ast.Node, entering bool, rc renderer.Context) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}
	w := writer.(util.BufWriter)
	tw := ContextTextWriter(rc)
	n := node.(*ast.Text)
	if n.HardLineBreak() || (n.SoftLineBreak() && e.config.HardWraps) {
		_, _ = n.Value.WriteTo(tw, source)
		if e.config.XHTML {
			_, _ = w.WriteString("<br />\n")
		} else {
			_, _ = w.WriteString("<br>\n")
		}
	} else if n.SoftLineBreak() {
		if e.config.LineBreakStrategy != nil {
			sv := n.Value.Value(source)
			_, _ = tw.WriteString(sv)

			var last rune
			b := util.StringToReadOnlyBytes(sv)
			i := len(b) - 1
			for i >= 0 && util.IsSpace(b[i]) {
				i--
			}
			if i >= 0 {
				last = util.ToRune(b, i)
			}
			if last == 0 {
				last, _ = lastRune(n, source)
			}

			first, _ := firstRune(n.NextSibling(), source)
			if e.config.LineBreakStrategy.SoftLineBreak(last, first) {
				_ = w.WriteByte('\n')
			}
		} else {
			_, _ = n.Value.WriteTo(tw, source)
			_ = w.WriteByte('\n')
		}
	} else {
		_, _ = n.Value.WriteTo(tw, source)
	}
	return ast.WalkContinue, nil
}

func lastRune(n ast.Node, source []byte) (rune, bool) {
	for cur := n; cur != nil; cur = cur.PreviousSibling() {
		inline, ok := cur.(ast.InlineNode)
		if !ok {
			break
		}
		r, ok := inline.LastRune(source)
		if ok {
			return r, true
		}
	}
	return 0, false
}

func firstRune(n ast.Node, source []byte) (rune, bool) {
	for cur := n; cur != nil; cur = cur.NextSibling() {
		inline, ok := cur.(ast.InlineNode)
		if !ok {
			break
		}
		r, ok := inline.FirstRune(source)
		if ok {
			return r, true
		}
	}
	return 0, false
}

func (e *commonMark) renderTexts(w util.BufWriter, source []byte, n ast.Node, rc renderer.Context) {
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		if t, ok := c.(*ast.Text); ok {
			_, _ = e.renderText(w, source, t, true, rc)
		} else {
			e.renderTexts(w, source, c, rc)
		}
	}
}

func RenderAttributes(writer io.Writer, source []byte, node ast.Node, filter util.BytesFilter, _ renderer.Context) {
	w, ok := writer.(util.BufWriter)
	if !ok {
		w = util.NewErrorBufWriter(writer)
	}
	tw := &textWriter{w}
	for _, attr := range node.Attributes() {
		if filter != nil && !filter.ContainsString(attr.Name) {
			if !strings.HasPrefix(attr.Name, "data-") {
				continue
			}
		}
		_, _ = w.WriteString(" ")
		_, _ = w.WriteString(attr.Name)
		_, _ = w.WriteString(`="`)
		_, _ = attr.Value.WriteTo(tw, source)
		_ = w.WriteByte('"')
	}
}

var _ io.Writer = (*htmlWriter)(nil)

var replacementCharacter = []byte("\ufffd")

type htmlWriter struct {
	w util.BufWriter
}

func (w *htmlWriter) Write(p []byte) (int, error) {
	written := 0
	for len(p) > 0 {
		i := bytes.IndexByte(p, '\u0000')
		if i < 0 {
			wr, err := w.w.Write(p)
			written += wr
			return written, err
		}
		if i > 0 {
			wr, err := w.w.Write(p[:i])
			written += wr
			if err != nil {
				return written, err
			}
		}
		wr, err := w.w.Write(replacementCharacter)
		written += wr
		if err != nil {
			return written, err
		}
		p = p[i+1:]
	}
	return written, nil
}

func (w *htmlWriter) WriteByte(c byte) error {
	b := [1]byte{c}
	_, err := w.Write(b[:])
	return err
}

func (w *htmlWriter) WriteRune(r rune) (int, error) {
	rbuf := [4]byte{}
	n := utf8.EncodeRune(rbuf[:], r)
	return w.Write(rbuf[:n])
}

func (w *htmlWriter) WriteString(s string) (int, error) {
	return w.Write(util.StringToReadOnlyBytes(s))
}

func (w *htmlWriter) Flush() error {
	return w.w.Flush()
}

var _ io.Writer = (*textWriter)(nil)

type textWriter struct {
	w util.BufWriter
}

var htmlEscapedBytes = [5]byte{0x00, '"', '&', '<', '>'}

const textWriterJumpThreshold = 32

func (w *textWriter) Write(p []byte) (int, error) {
	l := len(p)
	if l < textWriterJumpThreshold {
		return w.writeShort(p)
	}
	var positions [len(htmlEscapedBytes)]int
	found := false
	for k, c := range htmlEscapedBytes {
		positions[k] = bytes.IndexByte(p, c)
		found = found || positions[k] != -1
	}
	if !found {
		return w.w.Write(p)
	}
	written := 0
	n := 0
	for {
		i := -1
		for _, pos := range positions {
			if pos != -1 && (i == -1 || pos < i) {
				i = pos
			}
		}
		if i == -1 {
			break
		}
		if i > n {
			wr, err := w.w.Write(p[n:i])
			written += wr
			if err != nil {
				return written, err
			}
		}
		wr, err := w.w.Write(util.EscapeHTMLByte(p[i]))
		written += wr
		if err != nil {
			return written, err
		}
		n = i + 1
		for k, pos := range positions {
			if pos != -1 && pos < n {
				positions[k] = -1
				if idx := bytes.IndexByte(p[n:], htmlEscapedBytes[k]); idx != -1 {
					positions[k] = n + idx
				}
			}
		}
	}
	if n < l {
		wr, err := w.w.Write(p[n:])
		written += wr
		if err != nil {
			return written, err
		}
	}
	return written, nil
}

func (w *textWriter) writeShort(p []byte) (int, error) {
	written := 0
	n := 0
	l := len(p)
	for i := range l {
		v := util.EscapeHTMLByte(p[i])
		if v != nil {
			wr, err := w.w.Write(p[i-n : i])
			written += wr
			if err != nil {
				return written, err
			}
			n = 0
			wr, err = w.w.Write(v)
			written += wr
			if err != nil {
				return written, err
			}
			continue
		}
		n++
	}
	if n != 0 {
		wr, err := w.w.Write(p[l-n:])
		written += wr
		if err != nil {
			return written, err
		}
	}
	return written, nil
}

func (w *textWriter) WriteByte(c byte) error {
	b := [1]byte{c}
	_, err := w.Write(b[:])
	return err
}

func (w *textWriter) WriteRune(r rune) (int, error) {
	rbuf := [4]byte{}
	n := utf8.EncodeRune(rbuf[:], r)
	return w.Write(rbuf[:n])
}

func (w *textWriter) WriteString(s string) (int, error) {
	return w.Write(util.StringToReadOnlyBytes(s))
}

func (w *textWriter) Flush() error {
	return w.w.Flush()
}

var _ util.BufWriter = (*linkURLWriter)(nil)

type linkURLWriter struct {
	w util.BufWriter
}

func (w *linkURLWriter) Write(p []byte) (int, error) {
	b := util.URLEscape(p)
	return w.w.Write(b)
}

func (w *linkURLWriter) WriteByte(c byte) error {
	b := [1]byte{c}
	_, err := w.Write(b[:])
	return err
}

func (w *linkURLWriter) WriteRune(r rune) (int, error) {
	rbuf := [4]byte{}
	n := utf8.EncodeRune(rbuf[:], r)
	return w.Write(rbuf[:n])
}

func (w *linkURLWriter) WriteString(s string) (int, error) {
	return w.Write(util.StringToReadOnlyBytes(s))
}

func (w *linkURLWriter) Flush() error {
	return w.w.Flush()
}

var bDataImage = []byte("data:image/")
var bPng = []byte("png;")
var bGif = []byte("gif;")
var bJpeg = []byte("jpeg;")
var bWebp = []byte("webp;")
var bJs = []byte("javascript:")
var bVb = []byte("vbscript:")
var bFile = []byte("file:")
var bData = []byte("data:")

func hasPrefix(s, prefix []byte) bool {
	return len(s) >= len(prefix) && bytes.EqualFold(s[0:len(prefix)], prefix)
}

func IsDangerousURL(url string) bool {
	s := util.StringToReadOnlyBytes(url)
	if hasPrefix(s, bDataImage) && len(s) >= 11 {
		v := s[11:]
		if hasPrefix(v, bPng) || hasPrefix(v, bGif) ||
			hasPrefix(v, bJpeg) || hasPrefix(v, bWebp) {
			return false
		}
		return true
	}
	return hasPrefix(s, bJs) || hasPrefix(s, bVb) ||
		hasPrefix(s, bFile) || hasPrefix(s, bData)
}
