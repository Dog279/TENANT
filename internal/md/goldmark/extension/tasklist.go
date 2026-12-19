package extension

import (
	"io"

	gast "tenant/internal/md/goldmark/ast"
	"tenant/internal/md/goldmark/parser"
	"tenant/internal/md/goldmark/renderer"
	"tenant/internal/md/goldmark/renderer/html"
	"tenant/internal/md/goldmark/text"
	"tenant/internal/md/goldmark/util"
)

type TaskStatus string

const (
	TaskStatusActive TaskStatus = "active"

	TaskStatusCompleted TaskStatus = "completed"
)

const taskStatusAttributeName = "task-status"

func IsTask(node gast.Node) bool {
	listItem, ok := node.(*gast.ListItem)
	if !ok {
		return false
	}
	_, ok = listItem.Attribute(taskStatusAttributeName)
	return ok
}

func TaskStatusOf(node gast.Node) (TaskStatus, bool) {
	listItem, ok := node.(*gast.ListItem)
	if !ok {
		return "", false
	}
	attr, ok := listItem.Attribute(taskStatusAttributeName)
	if !ok {
		return "", false
	}
	v := attr.Str(nil)
	return TaskStatus(v), true
}

func scanTaskCheckbox(line []byte) (value byte, end int, ok bool) {
	if len(line) < 3 || line[0] != '[' {
		return 0, 0, false
	}
	value = line[1]
	if !util.IsSpace(value) && value != 'x' && value != 'X' {
		return 0, 0, false
	}
	if line[2] != ']' {
		return 0, 0, false
	}
	end = 3
	for end < len(line) && util.IsSpace(line[end]) {
		end++
	}
	return value, end, true
}

type taskListItemParser struct {
}

var defaultTaskListItemParser = &taskListItemParser{}

func newTaskListItemParser() parser.InlineParser {
	return defaultTaskListItemParser
}

func (s *taskListItemParser) Trigger() []byte {
	return []byte{'['}
}

func (s *taskListItemParser) Parse(parent gast.Node, block text.Reader, _ parser.Context) gast.Node {
	if parent.Parent() == nil || parent.Parent().FirstChild() != parent {
		return nil
	}

	if parent.HasChildren() {
		return nil
	}

	listItem, ok := parent.Parent().(*gast.ListItem)
	if !ok {
		return nil
	}
	if _, alreadySet := listItem.Attribute(taskStatusAttributeName); alreadySet {
		return nil
	}
	line, _ := block.PeekLine()
	value, end, ok := scanTaskCheckbox(line)
	if !ok {
		return nil
	}
	block.Advance(end)
	checked := value == 'x' || value == 'X'
	if checked {
		listItem.SetAttribute(taskStatusAttributeName,
			text.NewMultiLineValueFromString(string(TaskStatusCompleted), text.IdentityDecoder))
	} else {
		listItem.SetAttribute(taskStatusAttributeName,
			text.NewMultiLineValueFromString(string(TaskStatusActive), text.IdentityDecoder))
	}
	return parser.Nil
}

func (s *taskListItemParser) CloseBlock(_ gast.Node, _ parser.Context) {
}

type taskListItemHTMLRendererConfig struct {
	XHTML              bool
	IsInTightBlockFunc html.IsInTightBlockFunc
}

type TaskListItemHTMLRendererOption interface {
	applyTaskListItemHTMLRendererOption(*taskListItemHTMLRendererConfig)
}

type taskListItemHTMLRendererExtension struct {
	config taskListItemHTMLRendererConfig
}

func NewTaskListItemHTMLRenderer(opts ...TaskListItemHTMLRendererOption) html.Extension {
	config := taskListItemHTMLRendererConfig{}
	for _, opt := range opts {
		opt.applyTaskListItemHTMLRendererOption(&config)
	}
	return &taskListItemHTMLRendererExtension{
		config: config,
	}
}

func (r *taskListItemHTMLRendererExtension) RendererOptions(c *html.Config) []html.Option {
	if c.XHTML {
		r.config.XHTML = true
	}
	if c.Paragraph.IsInTightBlockFunc != nil {
		r.config.IsInTightBlockFunc = c.Paragraph.IsInTightBlockFunc
	}
	return []html.Option{
		html.WithNodeRenderers(map[gast.NodeKind]html.NodeRenderer{
			gast.KindParagraph: html.NodeRendererFunc(r.renderParagraph),
		}),
	}
}

func (r *taskListItemHTMLRendererExtension) renderInputTag(w util.BufWriter, status TaskStatus) {
	if status == TaskStatusCompleted {
		_, _ = w.WriteString(`<input checked="" disabled="" type="checkbox"`)
	} else {
		_, _ = w.WriteString(`<input disabled="" type="checkbox"`)
	}
	if r.config.XHTML {
		_, _ = w.WriteString(" /> ")
	} else {
		_, _ = w.WriteString("> ")
	}
}

func (r *taskListItemHTMLRendererExtension) renderParagraph(
	writer io.Writer, source []byte, node gast.Node, entering bool, rc renderer.Context) (gast.WalkStatus, error) {
	w := writer.(util.BufWriter)
	n := node.(*gast.Paragraph)

	status, isTask := func() (TaskStatus, bool) {
		parent := n.Parent()
		if parent == nil || parent.FirstChild() != n {
			return "", false
		}
		return TaskStatusOf(parent)
	}()

	inTight := r.config.IsInTightBlockFunc(n)

	if !isTask {
		if inTight {
			if !entering && n.NextSibling() != nil && n.FirstChild() != nil {
				_ = w.WriteByte('\n')
			}
			return gast.WalkContinue, nil
		}
		if entering {
			if n.Attributes() != nil {
				_, _ = w.WriteString("<p")
				html.RenderAttributes(w, source, n, html.ParagraphAttributeFilter, rc)
				_ = w.WriteByte('>')
			} else {
				_, _ = w.WriteString("<p>")
			}
		} else {
			_, _ = w.WriteString("</p>\n")
		}
		return gast.WalkContinue, nil
	}

	if inTight {
		if entering {
			r.renderInputTag(w, status)
		} else if n.NextSibling() != nil && n.FirstChild() != nil {
			_ = w.WriteByte('\n')
		}
		return gast.WalkContinue, nil
	}
	if entering {
		if n.Attributes() != nil {
			_, _ = w.WriteString("<p")
			html.RenderAttributes(w, source, n, html.ParagraphAttributeFilter, rc)
			_ = w.WriteByte('>')
		} else {
			_, _ = w.WriteString("<p>")
		}
		r.renderInputTag(w, status)
	} else {
		_, _ = w.WriteString("</p>\n")
	}
	return gast.WalkContinue, nil
}

type taskListItemParserExtension struct {
}

func NewTaskListItemParser() parser.Extension {
	return &taskListItemParserExtension{}
}

func (e *taskListItemParserExtension) ParserOptions(_ *parser.Config) []parser.Option {
	return []parser.Option{
		parser.WithInlineParsers(
			util.Prioritized(newTaskListItemParser(), 0),
		),
	}
}

var TaskListItemParser = NewTaskListItemParser()

var TaskListItemHTMLRenderer = NewTaskListItemHTMLRenderer()
