package renderer

import (
	"maps"
	"reflect"
	"sync"

	"tenant/internal/md/goldmark/ast"
	"tenant/internal/md/goldmark/util"
)

type ContextKey int

var contextKeyMax ContextKey

func NewContextKey() ContextKey {
	contextKeyMax++
	return contextKeyMax
}

type Context interface {
	Get(ContextKey) any

	ComputeIfAbsent(ContextKey, func() any) any

	Set(ContextKey, any)

	Render(w any, source []byte, n ast.Node) error

	Clone() Context
}

type ContextOption func(*renderContext)

func WithRenderFunc(f func(any, []byte, ast.Node, Context) error) ContextOption {
	return func(c *renderContext) {
		c.renderFunc = f
	}
}

type renderContext struct {
	store      []any
	renderFunc func(any, []byte, ast.Node, Context) error
}

func NewContext(opts ...ContextOption) Context {
	c := &renderContext{
		renderFunc: nil,
	}
	if contextKeyMax > 0 {
		c.store = make([]any, contextKeyMax+1)
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

func (c *renderContext) Get(key ContextKey) any {
	if int(key) >= len(c.store) {
		return nil
	}
	return c.store[key]
}

func (c *renderContext) ComputeIfAbsent(key ContextKey, f func() any) any {
	if int(key) >= len(c.store) {
		return nil
	}
	v := c.store[key]
	if v == nil {
		v = f()
		c.store[key] = v
	}
	return v
}

func (c *renderContext) Set(key ContextKey, value any) {
	if int(key) >= len(c.store) {
		panic("context key is out of range")
	}
	c.store[key] = value
}

func (c *renderContext) Render(w any, source []byte, n ast.Node) error {
	return c.renderFunc(w, source, n, c)
}

func (c *renderContext) SetRenderFunc(f func(any, []byte, ast.Node, Context) error) {
	c.renderFunc = f
}

func (c *renderContext) Clone() Context {
	newC := &renderContext{
		store:      make([]any, len(c.store)),
		renderFunc: c.renderFunc,
	}
	copy(newC.store, c.store)
	return newC
}

type Renderer[W any] interface {
	Render(w W, source []byte, n ast.Node, opts ...RenderOption) error
	RenderStringSource(w W, source string, n ast.Node, opts ...RenderOption) error
}

type NodeRenderer[W any] interface {
	Render(w W, source []byte, n ast.Node, entering bool, rc Context) (ast.WalkStatus, error)
}

func NodeRendererFunc[W any](f func(w W, source []byte,
	n ast.Node, entering bool, rc Context) (ast.WalkStatus, error)) NodeRenderer[W] {
	return &nodeRendererFunc[W]{f: f}
}

type nodeRendererFunc[W any] struct {
	f func(w W, source []byte, n ast.Node, entering bool, rc Context) (ast.WalkStatus, error)
}

func (f *nodeRendererFunc[W]) Render(w W, source []byte,
	n ast.Node, entering bool, rc Context) (ast.WalkStatus, error) {
	return f.f(w, source, n, entering, rc)
}

type NodeRendererDecorator[W any] = func(next NodeRenderer[W]) NodeRenderer[W]

type Config[W any, C any] struct {
	nodeRenderers          map[ast.NodeKind]NodeRenderer[W]
	nodeRendererDecorators map[ast.NodeKind]NodeRendererDecorator[W]
	extensions             []Extension[C]
}

type Option[C any] interface {
	SetFormatOption(*C)
}

type optionFunc[C any] struct {
	f func(*C)
}

func (o *optionFunc[C]) SetFormatOption(c *C) {
	o.f(c)
}

func NewOptionFunc[C any](f func(*C)) Option[C] {
	return &optionFunc[C]{f: f}
}

func WithNodeRenderers[W any, C any](nodeRenderers map[ast.NodeKind]NodeRenderer[W]) Option[C] {
	return NewOptionFunc(func(c *C) {
		cfg := getConfig[W, C](c)
		if cfg != nil {
			if cfg.nodeRenderers == nil {
				cfg.nodeRenderers = make(map[ast.NodeKind]NodeRenderer[W])
			}
			maps.Copy(cfg.nodeRenderers, nodeRenderers)
		}
	})
}

func WithNodeRenderer[W any, C any](kind ast.NodeKind, nodeRenderer NodeRenderer[W]) Option[C] {
	return NewOptionFunc(func(c *C) {
		cfg := getConfig[W, C](c)
		if cfg != nil {
			if cfg.nodeRenderers == nil {
				cfg.nodeRenderers = make(map[ast.NodeKind]NodeRenderer[W])
			}
			cfg.nodeRenderers[kind] = nodeRenderer
		}
	})
}

func WithNodeRendererDecorators[W any, C any](
	nodeRendererDecorators map[ast.NodeKind]NodeRendererDecorator[W]) Option[C] {
	return NewOptionFunc(func(c *C) {
		cfg := getConfig[W, C](c)
		if cfg != nil {
			if cfg.nodeRendererDecorators == nil {
				cfg.nodeRendererDecorators = make(map[ast.NodeKind]NodeRendererDecorator[W])
			}
			for kind, decorator := range nodeRendererDecorators {
				existing, ok := cfg.nodeRendererDecorators[kind]
				if ok {
					newDecorator := func(next NodeRenderer[W]) NodeRenderer[W] {
						return decorator(existing(next))
					}
					cfg.nodeRendererDecorators[kind] = newDecorator
				} else {
					cfg.nodeRendererDecorators[kind] = decorator
				}
			}
		}
	})
}

func WithNodeRendererDecorator[W any, C any](kind ast.NodeKind, decorator NodeRendererDecorator[W]) Option[C] {
	return NewOptionFunc(func(c *C) {
		cfg := getConfig[W, C](c)
		if cfg != nil {
			if cfg.nodeRendererDecorators == nil {
				cfg.nodeRendererDecorators = make(map[ast.NodeKind]NodeRendererDecorator[W])
			}
			existing, ok := cfg.nodeRendererDecorators[kind]
			if ok {
				newDecorator := func(next NodeRenderer[W]) NodeRenderer[W] {
					return decorator(existing(next))
				}
				cfg.nodeRendererDecorators[kind] = newDecorator
			} else {
				cfg.nodeRendererDecorators[kind] = decorator
			}
		}
	})
}

func WithExtensions[W any, C any](ext ...Extension[C]) Option[C] {
	return NewOptionFunc(func(c *C) {
		cfg := getConfig[W, C](c)
		if cfg != nil {
			cfg.extensions = append(cfg.extensions, ext...)
		}
	})
}

type HelperBuilder[W any, C any] struct {
	options        []Option[C]
	onBeforeRender func(w W, source []byte, n ast.Node, rc Context) error
}

func (b *HelperBuilder[W, C]) Options(opts ...Option[C]) *HelperBuilder[W, C] {
	b.options = append(b.options, opts...)
	return b
}

func (b *HelperBuilder[W, C]) OnBeforeRender(
	f func(w W, source []byte, n ast.Node, rc Context) error) *HelperBuilder[W, C] {
	b.onBeforeRender = f
	return b
}

func (b *HelperBuilder[W, C]) Build() *Helper[W, C] {
	h := newHelper[W](b.options...)
	h.onBeforeRender = b.onBeforeRender
	return h
}

type Helper[W any, C any] struct {
	config         C
	options        []Option[C]
	nodeRenderers  []NodeRenderer[W]
	initSync       sync.Once
	onBeforeRender func(w W, source []byte, n ast.Node, rc Context) error
}

func newHelper[W any, C any](opts ...Option[C]) *Helper[W, C] {
	var c C
	if df, ok := any(c).(interface {
		Default() C
	}); ok {
		c = df.Default()
	}

	h := &Helper[W, C]{
		options: opts,
		config:  c,
	}
	return h
}

func (r *Helper[W, C]) Config() *C {
	return &r.config
}

func (r *Helper[W, C]) renderFn(a any, source []byte, n ast.Node, rc Context) error {
	w := a.(W)
	return ast.Walk(n, func(n ast.Node, entering bool) (s ast.WalkStatus, err error) {
		s = ast.WalkStatus(ast.WalkContinue)
		f := r.nodeRenderers[n.Kind()]
		if f != nil {
			s, err = f.Render(w, source, n, entering, rc)
		}
		return
	})
}

type renderConfig struct {
	context Context
}

type RenderOption interface {
	SetRenderOption(*renderConfig)
}

type withContext struct {
	context Context
}

func (o *withContext) SetRenderOption(c *renderConfig) {
	c.context = o.context
}

func WithContext(context Context) RenderOption {
	return &withContext{context: context}
}

func (r *Helper[W, C]) Render(w W, source []byte, n ast.Node, opts ...RenderOption) error {
	r.initSync.Do(func() {
		for _, opt := range r.options {
			opt.SetFormatOption(&r.config)
		}
		cfg := getConfig[W, C](&r.config)
		for _, ext := range cfg.extensions {
			for _, opt := range ext.RendererOptions(&r.config) {
				opt.SetFormatOption(&r.config)
			}
		}
		r.nodeRenderers = make([]NodeRenderer[W], ast.CurrentKindValue+1)
		for kind, nr := range cfg.nodeRenderers {
			decorator, ok := cfg.nodeRendererDecorators[kind]
			if ok {
				r.nodeRenderers[kind] = decorator(nr)
			} else {
				r.nodeRenderers[kind] = nr
			}
		}
	})

	var rc Context
	if len(opts) != 0 {
		var rcfg renderConfig
		for _, opt := range opts {
			opt.SetRenderOption(&rcfg)
		}
		if rcfg.context != nil {
			if c, ok := rcfg.context.(*renderContext); ok {
				if c.renderFunc == nil {
					c.renderFunc = r.renderFn
				}
			} else {
				if c, ok := rcfg.context.(interface {
					SetRenderFunc(func(any, []byte, ast.Node, Context) error)
				}); ok {
					c.SetRenderFunc(r.renderFn)
				}
			}
			rc = rcfg.context
		}
	}
	if rc == nil {
		rc = NewContext(WithRenderFunc(r.renderFn))
	}
	if r.onBeforeRender != nil {
		if err := r.onBeforeRender(w, source, n, rc); err != nil {
			return err
		}
	}
	err := r.renderFn(w, source, n, rc)
	if err != nil {
		return err
	}
	a := any(w)
	if fw, ok := a.(interface{ Flush() error }); ok {
		if err := fw.Flush(); err != nil {
			return err
		}
	}
	if errr, ok := a.(interface{ Error() error }); ok {
		if err := errr.Error(); err != nil {
			return err
		}
	}
	return nil
}

func (r *Helper[W, C]) RenderStringSource(w W, source string, n ast.Node, opts ...RenderOption) error {
	return r.Render(w, util.StringToReadOnlyBytes(source), n, opts...)
}

type Extension[C any] interface {
	RendererOptions(*C) []Option[C]
}

func getConfig[W any, C any](c any) *Config[W, C] {
	v := reflect.ValueOf(c)
	if v.Kind() == reflect.Pointer && !v.IsNil() {
		field := v.Elem().FieldByName("Config")
		if field.IsValid() && field.CanAddr() {
			return field.Addr().Interface().(*Config[W, C])
		}
	}
	panic("Config field not found in the given type")
}
