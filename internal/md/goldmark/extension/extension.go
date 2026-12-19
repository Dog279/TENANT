package extension

import "tenant/internal/md/goldmark/renderer/html"

type withXHTML struct {
	value bool
}

func (o *withXHTML) applyTableHTMLRendererOption(c *tableHTMLRendererConfig) {
	c.XHTML = o.value
}

func (o *withXHTML) applyTaskListItemHTMLRendererOption(c *taskListItemHTMLRendererConfig) {
	c.XHTML = o.value
}

func WithXHTML() interface {
	TableHTMLRendererOption
	TaskListItemHTMLRendererOption
} {
	return &withXHTML{value: true}
}

type withIsInTightBlockFunc struct {
	IsInTightBlockFunc html.IsInTightBlockFunc
}

func (o *withIsInTightBlockFunc) applyTaskListItemHTMLRendererOption(c *taskListItemHTMLRendererConfig) {
	c.IsInTightBlockFunc = o.IsInTightBlockFunc
}

func WithIsInTightBlockFunc(f html.IsInTightBlockFunc) interface {
	TaskListItemHTMLRendererOption
} {
	return &withIsInTightBlockFunc{IsInTightBlockFunc: f}
}
