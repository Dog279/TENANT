package parser

import (
	"fmt"
	"iter"
	"os"
	"strings"
	"sync"

	"tenant/internal/md/goldmark/ast"
	"tenant/internal/md/goldmark/text"
	"tenant/internal/md/goldmark/util"
)

type LinkDefinition interface {
	String() string

	Label() []byte

	Destination() []byte

	Title() []byte
}

type linkDefinition struct {
	node        *ast.LinkReferenceDefinition
	label       []byte
	destination []byte
	title       []byte
}

func NewLinkDefinition(label, destination, title []byte) LinkDefinition {
	return &linkDefinition{nil, label, destination, title}
}

func newLinkDefinitionFromNode(v *ast.LinkReferenceDefinition, src []byte) LinkDefinition {
	return &linkDefinition{
		node:        v,
		label:       v.Label.Bytes(src),
		destination: v.Destination.Bytes(src),
		title:       v.Title.Bytes(src),
	}
}

func (r *linkDefinition) Label() []byte {
	return r.label
}

func (r *linkDefinition) Destination() []byte {
	return r.destination
}

func (r *linkDefinition) Title() []byte {
	return r.title
}

func (r *linkDefinition) String() string {
	return fmt.Sprintf("LinkDefinition{Label:%s, Destination:%s, Title:%s}", r.label, r.destination, r.title)
}

type IDGenerator interface {
	Generate(value []byte, kind ast.NodeKind) []byte
}

type IDs struct {
	values    map[string]bool
	generator IDGenerator
}

type idsConfig struct {
	IDGenerator IDGenerator
}

type IDsOption interface {
	SetIDsOption(*idsConfig)
}

func NewIDs(opts ...IDsOption) *IDs {
	c := &idsConfig{IDGenerator: &defaultIDGenerator{}}
	for _, opt := range opts {
		opt.SetIDsOption(c)
	}
	return newIDs(c.IDGenerator)
}

func newIDs(generator IDGenerator) *IDs {
	return &IDs{generator: generator}
}

func (s *IDs) Generate(value []byte, kind ast.NodeKind) []byte {
	result := s.generator.Generate(value, kind)
	key := util.BytesToReadOnlyString(result)
	if _, ok := s.values[key]; !ok {
		if s.values == nil {
			s.values = map[string]bool{}
		}
		s.values[key] = true
		return result
	}
	for i := 1; ; i++ {
		newResult := fmt.Sprintf("%s-%d", result, i)
		if _, ok := s.values[newResult]; !ok {
			s.values[newResult] = true
			return []byte(newResult)
		}
	}
}

func (s *IDs) Put(value []byte) {
	if s.values == nil {
		s.values = map[string]bool{}
	}
	s.values[util.BytesToReadOnlyString(value)] = true
}

type defaultIDGenerator struct{}

func (g *defaultIDGenerator) Generate(value []byte, kind ast.NodeKind) []byte {
	value = util.TrimLeftSpace(value)
	value = util.TrimRightSpace(value)
	result := make([]byte, 0, len(value))
	for i := 0; i < len(value); {
		v := value[i]
		l := util.UTF8Len(v)
		i += int(l)
		if l != 1 {
			continue
		}
		if util.IsAlphaNumeric(v) {
			if 'A' <= v && v <= 'Z' {
				v += 'a' - 'A'
			}
			result = append(result, v)
		} else if util.IsSpace(v) || v == '-' || v == '_' {
			result = append(result, '-')
		}
	}
	if len(result) == 0 {
		if kind == ast.KindHeading {
			return []byte("heading")
		}
		return []byte("id")
	}
	return result
}

type ContextKey int

var ContextKeyMax ContextKey

func NewContextKey() ContextKey {
	ContextKeyMax++
	return ContextKeyMax
}

type Context interface {
	String() string

	Get(ContextKey) any

	ComputeIfAbsent(ContextKey, func() any) any

	Set(ContextKey, any)

	AddLinkDefinition(LinkDefinition)

	LinkDefinition(label string) (LinkDefinition, bool)

	LinkDefinitions() []LinkDefinition

	IDs() *IDs

	BlockOffset() int

	SetBlockOffset(int)

	BlockIndent() int

	SetBlockIndent(int)

	FirstDelimiter() *Delimiter

	LastDelimiter() *Delimiter

	PushDelimiter(delimiter *Delimiter)

	RemoveDelimiter(d *Delimiter)

	PendingDelimiters() int

	ClearDelimiters(bottom ast.Node)

	OpenedBlocks() []Block

	SetOpenedBlocks([]Block)

	LastOpenedBlock() Block

	IsInLinkLabel() bool
}

type ContextOption interface {
	SetContextOption(*contextConfig)
}

type contextConfig struct {
	IDGenerator IDGenerator
}

type parseContext struct {
	store          []any
	ids            *IDs
	hasIDGenerator bool
	linkDefs       map[string]LinkDefinition
	blockOffset    int
	blockIndent    int
	delimiters     *Delimiter
	lastDelimiter  *Delimiter
	pending        int
	openedBlocks   []Block

	inlineParsers *[256][]InlineParser
}

func NewContext(opts ...ContextOption) Context {
	cc := &contextConfig{IDGenerator: nil}
	for _, opt := range opts {
		opt.SetContextOption(cc)
	}
	return newContext(cc.IDGenerator, cc.IDGenerator != nil)
}

func newContext(idGenerator IDGenerator, hasIDGenerator bool) Context {
	if idGenerator == nil {
		idGenerator = &defaultIDGenerator{}
	}
	return &parseContext{
		store:          make([]any, ContextKeyMax+1),
		ids:            newIDs(idGenerator),
		hasIDGenerator: hasIDGenerator,
		blockOffset:    -1,
		blockIndent:    -1,
		openedBlocks:   []Block{},
	}
}

func (p *parseContext) Get(key ContextKey) any {
	return p.store[key]
}

func (p *parseContext) ComputeIfAbsent(key ContextKey, f func() any) any {
	v := p.store[key]
	if v == nil {
		v = f()
		p.store[key] = v
	}
	return v
}

func (p *parseContext) Set(key ContextKey, value any) {
	p.store[key] = value
}

func (p *parseContext) IDs() *IDs {
	return p.ids
}

func (p *parseContext) BlockOffset() int {
	return p.blockOffset
}

func (p *parseContext) SetBlockOffset(v int) {
	p.blockOffset = v
}

func (p *parseContext) BlockIndent() int {
	return p.blockIndent
}

func (p *parseContext) SetBlockIndent(v int) {
	p.blockIndent = v
}

func (p *parseContext) LastDelimiter() *Delimiter {
	return p.lastDelimiter
}

func (p *parseContext) FirstDelimiter() *Delimiter {
	return p.delimiters
}

const (
	MaxBlockNesting = 100

	MaxPendingDelimiters = 1000

	MaxOpenBrackets = 1000
)

func (p *parseContext) PendingDelimiters() int { return p.pending }

func (p *parseContext) PushDelimiter(d *Delimiter) {
	p.pending++
	if p.delimiters == nil {
		p.delimiters = d
		p.lastDelimiter = d
	} else {
		l := p.lastDelimiter
		p.lastDelimiter = d
		l.NextDelimiter = d
		d.PreviousDelimiter = l
	}
}

func (p *parseContext) RemoveDelimiter(d *Delimiter) {
	if d.PreviousDelimiter == nil {
		p.delimiters = d.NextDelimiter
	} else {
		d.PreviousDelimiter.NextDelimiter = d.NextDelimiter
		if d.NextDelimiter != nil {
			d.NextDelimiter.PreviousDelimiter = d.PreviousDelimiter
		}
	}
	if d.NextDelimiter == nil {
		p.lastDelimiter = d.PreviousDelimiter
	}
	if p.delimiters != nil {
		p.delimiters.PreviousDelimiter = nil
	}
	if p.lastDelimiter != nil {
		p.lastDelimiter.NextDelimiter = nil
	}
	d.NextDelimiter = nil
	d.PreviousDelimiter = nil
	if p.pending--; p.pending < 0 || p.delimiters == nil {
		p.pending = 0
	}
	if d.Length != 0 {
		d.toText()
	} else {
		d.Parent().RemoveChild(d)
	}
}

func (p *parseContext) ClearDelimiters(bottom ast.Node) {
	if p.lastDelimiter == nil {
		return
	}
	bottomDelim, _ := bottom.(*Delimiter)
	for c := p.lastDelimiter; c != nil && c != bottomDelim; {
		prev := c.PreviousDelimiter
		p.RemoveDelimiter(c)
		c = prev
	}
}

func (p *parseContext) AddLinkDefinition(ref LinkDefinition) {
	key := util.ToLinkReference(ref.Label())
	if _, ok := p.linkDefs[key]; !ok {
		if p.linkDefs == nil {
			p.linkDefs = map[string]LinkDefinition{}
		}
		p.linkDefs[key] = ref
	}
}

func (p *parseContext) LinkDefinition(label string) (LinkDefinition, bool) {
	v, ok := p.linkDefs[label]
	return v, ok
}

func (p *parseContext) LinkDefinitions() []LinkDefinition {
	ret := make([]LinkDefinition, 0, len(p.linkDefs))
	for _, v := range p.linkDefs {
		ret = append(ret, v)
	}
	return ret
}

func (p *parseContext) String() string {
	refs := []string{}
	for _, r := range p.linkDefs {
		refs = append(refs, r.String())
	}

	return fmt.Sprintf("Context{Store:%#v, LinkDefinitions:%s}", p.store, strings.Join(refs, ","))
}

func (p *parseContext) OpenedBlocks() []Block {
	return p.openedBlocks
}

func (p *parseContext) SetOpenedBlocks(v []Block) {
	p.openedBlocks = v
}

func (p *parseContext) LastOpenedBlock() Block {
	if l := len(p.openedBlocks); l != 0 {
		return p.openedBlocks[l-1]
	}
	return Block{}
}

func (p *parseContext) IsInLinkLabel() bool {
	v := p.store[linkLabelStateKey]
	if v == nil {
		return false
	}
	s, ok := v.(*linkLabelStateStack)
	if !ok {
		return false
	}
	return len(s.states) > 0
}

type State int

const (
	None State = 0

	Continue State = 1 << iota

	Close

	HasChildren

	NoChildren

	RequireParagraph
)

type Config struct {
	IDGenerator IDGenerator

	EscapedSpace bool

	Attribute bool

	ParseDelimiterFunc ParseDelimiterFunc

	withoutDefaultParsers bool

	autoHeadingID bool

	blockParsers          util.PrioritizedValues[BlockParser]
	inlineParsers         util.PrioritizedValues[InlineParser]
	paragraphTransformers util.PrioritizedValues[ParagraphTransformer]
	astTransformers       util.PrioritizedValues[ASTTransformer]
	extensions            []Extension
}

type Option interface {
	setParserOption(*Config)
}

type withAttribute struct{}

func (o *withAttribute) setParserOption(c *Config) {
	c.Attribute = true
}

func (o *withAttribute) setHeadingOption(p *HeadingConfig) {
	p.attribute = true
}

func WithAttribute() interface {
	Option
	HeadingOption
} {
	return &withAttribute{}
}

type withDefaultParsers struct {
	v bool
}

func (o *withDefaultParsers) setParserOption(c *Config) {
	c.withoutDefaultParsers = !o.v
}

func WithDefaultParsers(v bool) Option {
	return &withDefaultParsers{v}
}

type withExtensions struct {
	value []Extension
}

func (o *withExtensions) setParserOption(c *Config) {
	c.extensions = append(c.extensions, o.value...)
}

func WithExtensions(ext ...Extension) Option {
	return &withExtensions{ext}
}

type withParseDelimiterFunc struct {
	f ParseDelimiterFunc
}

func (o *withParseDelimiterFunc) setParserOption(c *Config) {
	c.ParseDelimiterFunc = o.f
}

func (o *withParseDelimiterFunc) setEmphasisOption(p *EmphasisConfig) {
	p.f = o.f
}

func WithParseDelimiterFunc(f ParseDelimiterFunc) interface {
	Option
	EmphasisOption
} {
	return &withParseDelimiterFunc{f}
}

type consumeText int

func (n consumeText) Kind() ast.NodeKind                       { return ast.KindText }
func (n consumeText) Pos() int                                 { return -1 }
func (n consumeText) SetPos(int)                               {}
func (n consumeText) NextSibling() ast.Node                    { return nil }
func (n consumeText) PreviousSibling() ast.Node                { return nil }
func (n consumeText) Parent() ast.Node                         { return nil }
func (n consumeText) SetParent(ast.Node)                       {}
func (n consumeText) SetPreviousSibling(ast.Node)              {}
func (n consumeText) SetNextSibling(ast.Node)                  {}
func (n consumeText) HasChildren() bool                        { return false }
func (n consumeText) ChildCount() int                          { return 0 }
func (n consumeText) Children() iter.Seq[ast.Node]             { return nil }
func (n consumeText) FirstChild() ast.Node                     { return nil }
func (n consumeText) LastChild() ast.Node                      { return nil }
func (n consumeText) AppendChild(ast.Node)                     {}
func (n consumeText) RemoveChild(ast.Node)                     {}
func (n consumeText) RemoveChildren()                          {}
func (n consumeText) ReplaceChild(_, _ ast.Node)               {}
func (n consumeText) InsertBefore(_, _ ast.Node)               {}
func (n consumeText) InsertAfter(_, _ ast.Node)                {}
func (n consumeText) OwnerDocument() *ast.Document             { return nil }
func (n consumeText) Dump(_ []byte) *ast.NodeDump              { return nil }
func (n consumeText) SetAttribute(string, text.MultiLineValue) {}
func (n consumeText) Attribute(string) (text.MultiLineValue, bool) {
	return text.MultiLineValue{}, false
}
func (n consumeText) Attributes() []ast.Attribute { return nil }
func (n consumeText) RemoveAttributes()           {}

func (n consumeText) TextLength() int {
	return int(n)
}

var Nil ast.Node = consumeText(0)

type Parser interface {
	Parse(source []byte, opts ...ParseOption) ast.Node

	ParseStringSource(source string, opts ...ParseOption) ast.Node
}

type BlockParser interface {
	Trigger() []byte

	Open(parent ast.Node, reader text.Reader, pc Context) (ast.Node, State)

	Continue(node ast.Node, reader text.Reader, pc Context) State

	Close(node ast.Node, reader text.Reader, pc Context)

	CanInterruptParagraph() bool

	CanAcceptIndentedLine() bool
}

type InlineParser interface {
	Trigger() []byte

	Parse(parent ast.Node, block text.Reader, pc Context) ast.Node
}

type CloseBlocker interface {
	CloseBlock(parent ast.Node, block text.Reader, pc Context)
}

type ParagraphTransformer interface {
	Transform(node *ast.Paragraph, reader text.Reader, pc Context)
}

type ASTTransformer interface {
	Transform(node *ast.Document, reader text.Reader, pc Context)
}

type Block struct {
	Node   ast.Node
	Parser BlockParser
}

type parser struct {
	blockParsers          [256][]BlockParser
	freeBlockParsers      []BlockParser
	inlineParsers         [256][]InlineParser
	closeBlockers         []CloseBlocker
	paragraphTransformers []ParagraphTransformer
	astTransformers       []ASTTransformer
	escapedSpace          bool
	idGenerator           IDGenerator
	decoder               text.Decoder
	config                *Config
	initSync              sync.Once
	triggerable           [256]bool
}

type withBlockParsers struct {
	value []util.PrioritizedValue[BlockParser]
}

func (o *withBlockParsers) setParserOption(c *Config) {
	c.blockParsers = append(c.blockParsers, o.value...)
}

func WithBlockParsers(bs ...util.PrioritizedValue[BlockParser]) Option {
	return &withBlockParsers{bs}
}

type withInlineParsers struct {
	value []util.PrioritizedValue[InlineParser]
}

func (o *withInlineParsers) setParserOption(c *Config) {
	c.inlineParsers = append(c.inlineParsers, o.value...)
}

func WithInlineParsers(is ...util.PrioritizedValue[InlineParser]) Option {
	return &withInlineParsers{is}
}

type withParagraphTransformers struct {
	value []util.PrioritizedValue[ParagraphTransformer]
}

func (o *withParagraphTransformers) setParserOption(c *Config) {
	c.paragraphTransformers = append(c.paragraphTransformers, o.value...)
}

func WithParagraphTransformers(ps ...util.PrioritizedValue[ParagraphTransformer]) Option {
	return &withParagraphTransformers{ps}
}

type withASTTransformers struct {
	value []util.PrioritizedValue[ASTTransformer]
}

func (o *withASTTransformers) setParserOption(c *Config) {
	c.astTransformers = append(c.astTransformers, o.value...)
}

func WithASTTransformers(ps ...util.PrioritizedValue[ASTTransformer]) Option {
	return &withASTTransformers{ps}
}

type withEscapedSpace struct {
}

func (o *withEscapedSpace) setParserOption(c *Config) {
	c.EscapedSpace = true
}

func WithEscapedSpace() Option {
	return &withEscapedSpace{}
}

type withIDGenerator struct {
	gen IDGenerator
}

func (o *withIDGenerator) setParserOption(c *Config) {
	c.IDGenerator = o.gen
}

func (o *withIDGenerator) SetContextOption(c *contextConfig) {
	c.IDGenerator = o.gen
}

func (o *withIDGenerator) SetIDsOption(c *idsConfig) {
	c.IDGenerator = o.gen
}

func WithIDGenerator(gen IDGenerator) interface {
	Option
	ContextOption
	IDsOption
} {
	return &withIDGenerator{gen}
}

func New(options ...Option) Parser {
	config := &Config{}
	for _, opt := range options {
		opt.setParserOption(config)
	}
	if !config.withoutDefaultParsers {
		for _, opt := range CommonMark.ParserOptions(config) {
			opt.setParserOption(config)
		}
	}

	for _, ext := range config.extensions {
		options := ext.ParserOptions(config)
		for _, opt := range options {
			opt.setParserOption(config)
		}
	}

	p := &parser{
		config: config,
	}

	return p
}

func (p *parser) AddOptions(opts ...Option) {
	for _, opt := range opts {
		opt.setParserOption(p.config)
	}
}

func (p *parser) addBlockParser(v util.PrioritizedValue[BlockParser]) {
	bp := v.Value
	tcs := bp.Trigger()
	if tcs == nil {
		p.freeBlockParsers = append(p.freeBlockParsers, bp)
	} else {
		for _, tc := range tcs {
			if p.blockParsers[tc] == nil {
				p.blockParsers[tc] = []BlockParser{}
			}
			p.blockParsers[tc] = append(p.blockParsers[tc], bp)
		}
	}
}

func (p *parser) addInlineParser(v util.PrioritizedValue[InlineParser]) {
	ip := v.Value
	tcs := ip.Trigger()
	if cb, ok := ip.(CloseBlocker); ok {
		p.closeBlockers = append(p.closeBlockers, cb)
	}
	for _, tc := range tcs {
		if p.inlineParsers[tc] == nil {
			p.inlineParsers[tc] = []InlineParser{}
		}
		p.inlineParsers[tc] = append(p.inlineParsers[tc], ip)
	}
}

func (p *parser) addParagraphTransformer(v util.PrioritizedValue[ParagraphTransformer]) {
	pt := v.Value
	p.paragraphTransformers = append(p.paragraphTransformers, pt)
}

func (p *parser) addASTTransformer(v util.PrioritizedValue[ASTTransformer]) {
	at := v.Value
	p.astTransformers = append(p.astTransformers, at)
}

type parseConfig struct {
	context Context

	doPP   bool
	ppOpts []ast.PrettyPrintOption
}

type ParseOption func(*parseConfig)

func WithContext(ctx Context) ParseOption {
	return func(c *parseConfig) {
		c.context = ctx
	}
}

func WithPrettyPrint(opts ...ast.PrettyPrintOption) ParseOption {
	return func(c *parseConfig) {
		c.doPP = true
		c.ppOpts = opts
	}
}

func (p *parser) Parse(source []byte, opts ...ParseOption) ast.Node {
	p.initSync.Do(func() {
		p.config.blockParsers.Sort()
		for _, v := range p.config.blockParsers {
			p.addBlockParser(v)
		}
		for i := range p.blockParsers {
			if p.blockParsers[i] != nil {
				p.blockParsers[i] = append(p.blockParsers[i], p.freeBlockParsers...)
			}
		}

		p.config.inlineParsers.Sort()
		for _, v := range p.config.inlineParsers {
			p.addInlineParser(v)
		}
		hasSpaceParser := p.inlineParsers[' '] != nil
		for c := range p.triggerable {
			flags := charFlags[c]
			if flags&charFlagPunct != 0 && p.inlineParsers[c] != nil {
				p.triggerable[c] = true
			} else if flags&charFlagSpace != 0 && hasSpaceParser {
				p.triggerable[c] = true
			}
		}
		p.config.paragraphTransformers.Sort()
		for _, v := range p.config.paragraphTransformers {
			p.addParagraphTransformer(v)
		}
		p.config.astTransformers.Sort()
		for _, v := range p.config.astTransformers {
			p.addASTTransformer(v)
		}
		p.escapedSpace = p.config.EscapedSpace
		p.idGenerator = p.config.IDGenerator
		if p.idGenerator == nil {
			p.idGenerator = &defaultIDGenerator{}
		}
		if p.config.EscapedSpace {
			p.decoder = text.NewDecoder(text.WithEscapedSpace())
		} else {
			p.decoder = text.NewDecoder()
		}
		p.config = nil
	})
	reader := text.NewReader(source, p.decoder)
	var pc Context
	var cfg parseConfig
	if len(opts) > 0 {
		for _, opt := range opts {
			opt(&cfg)
		}
		if cfg.context != nil {
			if c, ok := cfg.context.(*parseContext); ok {
				if !c.hasIDGenerator {
					c.ids = newIDs(p.idGenerator)
				}
				pc = cfg.context
			}
		}
	}
	if pc == nil {
		pc = newContext(p.idGenerator, true)
	}
	if pctx, ok := pc.(*parseContext); ok {
		pctx.inlineParsers = &p.inlineParsers
	}
	root := ast.NewDocument()
	p.parseBlocks(root, reader, pc)

	blockReader := text.NewBlockReader(reader.Source(), nil, p.decoder)
	p.walkBlock(root, func(node ast.Node) {
		p.parseBlock(blockReader, node, pc)
	})
	for _, at := range p.astTransformers {
		at.Transform(root, reader, pc)
	}
	if cfg.doPP {
		dump := root.Dump(reader.Source())
		_ = dump.PrettyPrint(os.Stdout, reader.Source(), cfg.ppOpts...)
	}

	return root
}

func (p *parser) ParseStringSource(source string, opts ...ParseOption) ast.Node {
	return p.Parse(util.StringToReadOnlyBytes(source), opts...)
}

func (p *parser) transformParagraph(node *ast.Paragraph, reader text.Reader, pc Context) bool {
	for _, pt := range p.paragraphTransformers {
		pt.Transform(node, reader, pc)
		if node.Parent() == nil {
			return true
		}
	}
	return false
}

func (p *parser) closeBlocks(from, to int, reader text.Reader, pc Context) {
	blocks := pc.OpenedBlocks()
	for i := from; i >= to; i-- {
		node := blocks[i].Node
		blocks[i].Parser.Close(blocks[i].Node, reader, pc)
		paragraph, ok := node.(*ast.Paragraph)
		if ok && node.Parent() != nil {
			p.transformParagraph(paragraph, reader, pc)
			continue
		}
	}
	if from == len(blocks)-1 {
		blocks = blocks[0:to]
	} else {
		blocks = append(blocks[0:to], blocks[from+1:]...)
	}
	pc.SetOpenedBlocks(blocks)
}

type blockOpenResult int

const (
	paragraphContinuation blockOpenResult = iota + 1
	newBlocksOpened
	noBlocksOpened
)

func (p *parser) openBlocks(parent ast.Node, blankLine bool, reader text.Reader, pc Context) blockOpenResult {
	result := blockOpenResult(noBlocksOpened)
	continuable := false
	lastBlock := pc.LastOpenedBlock()
	if lastBlock.Node != nil {
		continuable = ast.IsParagraph(lastBlock.Node)
	}
retry:
	var bps []BlockParser
	line, seg := reader.PeekLine()
	w, pos := util.IndentWidth(line, reader.LineOffset())
	if len(line) == 0 {
		pc.SetBlockOffset(-1)
		pc.SetBlockIndent(-1)
	} else {
		pc.SetBlockOffset(pos)
		pc.SetBlockIndent(w)
	}

	if line == nil || line[0] == '\n' {
		goto continuable
	}
	bps = p.freeBlockParsers
	if pos < len(line) {
		bps = p.blockParsers[line[pos]]
		if bps == nil {
			bps = p.freeBlockParsers
		}
	}
	if bps == nil {
		goto continuable
	}

	for _, bp := range bps {
		if (continuable && result == noBlocksOpened && !bp.CanInterruptParagraph()) || tooDeep(bp, parent) {
			continue
		}

		if w > 3 && !bp.CanAcceptIndentedLine() {
			continue
		}
		lastBlock = pc.LastOpenedBlock()
		last := lastBlock.Node
		_, blockPos := reader.Position()
		node, state := bp.Open(parent, reader, pc)
		if node != nil {
			node.SetPos(blockPos.Start + max(pc.BlockOffset()-seg.Padding, 0))

			if state&RequireParagraph != 0 {
				if last == parent.LastChild() {
					lastBlock.Parser.Close(last, reader, pc)
					blocks := pc.OpenedBlocks()
					pc.SetOpenedBlocks(blocks[0 : len(blocks)-1])
					if p.transformParagraph(last.(*ast.Paragraph), reader, pc) {
						continuable = false
						goto retry
					}
				}
			}
			node.(ast.BlockNode).SetBlankPreviousLines(blankLine)
			if last != nil && last.Parent() == nil {
				lastPos := len(pc.OpenedBlocks()) - 1
				p.closeBlocks(lastPos, lastPos, reader, pc)
			}
			parent.AppendChild(node)
			result = newBlocksOpened
			be := Block{node, bp}
			pc.SetOpenedBlocks(append(pc.OpenedBlocks(), be))
			if state&HasChildren != 0 {
				parent = node
				goto retry
			}
			break
		}
	}

continuable:
	if result == noBlocksOpened && continuable {
		state := lastBlock.Parser.Continue(lastBlock.Node, reader, pc)
		if state&Continue != 0 {
			result = paragraphContinuation
		}
	}
	return result
}

func isBlankLine(level int, prevLineBlank []bool) bool {
	if len(prevLineBlank) == 0 {
		return false
	}
	if level >= len(prevLineBlank) {
		level = len(prevLineBlank) - 1
	}
	return prevLineBlank[level]
}

func tooDeep(bp BlockParser, parent ast.Node) bool {
	switch bp.(type) {
	case *blockquoteParser, *listParser:
		return blockNesting(parent) >= MaxBlockNesting
	}
	return false
}

func blockNesting(n ast.Node) int {
	depth := 0
	for ; n != nil && n.Kind() != ast.KindDocument; n = n.Parent() {
		depth++
	}
	return depth
}

func (p *parser) parseBlocks(parent ast.Node, reader text.Reader, pc Context) {
	pc.SetOpenedBlocks(nil)
	var prevLineBlank, curLineBlank []bool
	for {
		_, _, ok := reader.SkipBlankLines()
		if !ok {
			return
		}
		if p.openBlocks(parent, true, reader, pc) != newBlocksOpened {
			return
		}
		reader.AdvanceLine()
		prevLineBlank = prevLineBlank[:0]
		for {
			openedBlocks := pc.OpenedBlocks()
			l := len(openedBlocks)
			if l == 0 {
				break
			}
			lastIndex := l - 1
			curLineBlank = curLineBlank[:0]
			for i := range l {
				be := openedBlocks[i]
				line, _ := reader.PeekLine()
				if line == nil {
					p.closeBlocks(lastIndex, 0, reader, pc)
					reader.AdvanceLine()
					return
				}
				curLineBlank = append(curLineBlank, util.IsBlank(line))
				if !ast.IsParagraph(be.Node) {
					state := be.Parser.Continue(be.Node, reader, pc)
					if state&Continue != 0 {
						if state&HasChildren != 0 && i == lastIndex {
							isBlank := isBlankLine(i+1, prevLineBlank)
							p.openBlocks(be.Node, isBlank, reader, pc)
							break
						}
						continue
					}
				}
				isBlank := isBlankLine(i, prevLineBlank)
				thisParent := parent
				if i != 0 {
					thisParent = openedBlocks[i-1].Node
				}
				lastNode := openedBlocks[lastIndex].Node
				result := p.openBlocks(thisParent, isBlank, reader, pc)
				if result != paragraphContinuation {
					if openedBlocks[lastIndex].Node != lastNode {
						lastIndex--
					}
					p.closeBlocks(lastIndex, i, reader, pc)
				}
				break
			}

			reader.AdvanceLine()
			prevLineBlank, curLineBlank = curLineBlank, prevLineBlank
		}
	}
}

func (p *parser) walkBlock(block ast.Node, cb func(node ast.Node)) {
	for c := block.FirstChild(); c != nil; c = c.NextSibling() {
		p.walkBlock(c, cb)
	}
	cb(block)
}

const (
	lineBreakHard uint8 = 1 << iota
	lineBreakSoft
	lineBreakVisible
)

const (
	charFlagPunct uint8 = 1 << iota
	charFlagSpace
)

var charFlags = func() [256]uint8 {
	var t [256]uint8
	for i := range t {
		c := byte(i)
		if util.IsPunct(c) {
			t[i] |= charFlagPunct
		}
		if util.IsSpace(c) && c != '\r' && c != '\n' {
			t[i] |= charFlagSpace
		}
	}
	return t
}()

func (p *parser) parseBlock(block text.BlockReader, parent ast.Node, pc Context) {
	parentSource := parent.(ast.BlockNode).Source()
	if len(parentSource) == 0 {
		return
	}
	escaped := false
	source := block.Source()
	decoder := block.Decoder()
	block.Reset(parentSource)
	for {
	retry:
		line, _ := block.PeekLine()
		if len(line) == 0 {
			break
		}
		lineLength := len(line)
		var lineBreakFlags uint8
		if line[lineLength-1] == '\n' {
			end := lineLength - 1
			if end > 0 && line[end-1] == '\r' {
				end--
			}
			switch {
			case end > 0 && line[end-1] == '\\' && (end < 2 || line[end-2] != '\\'):
				lineLength = end - 1
				lineBreakFlags = lineBreakHard | lineBreakVisible
			case end > 1 && line[end-1] == ' ' && line[end-2] == ' ':
				lineLength = end - 2
				lineBreakFlags = lineBreakHard
			default:
				lineBreakFlags = lineBreakSoft
			}
		}

		l, startPosition := block.Position()
		n := 0
		for i := range lineLength {
			c := line[i]
			if c == '\n' {
				break
			}
			if i == 0 || p.triggerable[c] {
				flags := charFlags[c]
				isSpace := flags&charFlagSpace != 0
				isPunct := flags&charFlagPunct != 0
				if (isPunct && !escaped) || isSpace && (!escaped || !p.escapedSpace) || i == 0 {
					parserChar := c
					if isSpace || (i == 0 && !isPunct) {
						parserChar = ' '
					}
					ips := p.inlineParsers[parserChar]
					if ips != nil {
						block.Advance(n)
						n = 0
						savedLine, savedPosition := block.Position()
						if i != 0 {
							mergeOrAppendTextSegment(parent, startPosition.Between(savedPosition), decoder)
							startPosition = savedPosition
						}
						var inlineNode ast.Node
						for _, ip := range ips {
							inlineNode = ip.Parse(parent, block, pc)
							if inlineNode != nil {
								if inlineNode.Pos() < 0 {
									inlineNode.(interface{ SetPos(int) }).SetPos(startPosition.Start)
								}
								break
							}
							block.SetPosition(savedLine, savedPosition)
						}
						if inlineNode != nil {
							if tl, ok := inlineNode.(consumeText); ok {
								l := tl.TextLength()
								if l != 0 {
									_, seg := block.PeekLine()
									block.Advance(tl.TextLength())
									mergeOrAppendTextSegment(parent, seg.WithStop(seg.Start+tl.TextLength()), decoder)
								}
							} else {
								parent.AppendChild(inlineNode)
							}
							goto retry
						}
					}
				}
			}
			if escaped {
				escaped = false
				n++
				continue
			}

			if c == '\\' {
				escaped = true
				n++
				continue
			}

			escaped = false
			n++
		}
		if n != 0 {
			block.Advance(n)
		}
		currentL, currentPosition := block.Position()
		if l != currentL {
			continue
		}
		diff := startPosition.Between(currentPosition)
		var t *ast.Text
		if lineBreakFlags&(lineBreakHard|lineBreakVisible) == lineBreakHard|lineBreakVisible {
			t = ast.NewText(text.NewSingleLineValueFromSegment(diff, decoder))
		} else {
			t = ast.NewText(text.NewSingleLineValueFromSegment(diff.TrimRightSpace(source), decoder))
		}
		t.SetSoftLineBreak(lineBreakFlags&lineBreakSoft != 0)
		t.SetHardLineBreak(lineBreakFlags&lineBreakHard != 0)
		parent.AppendChild(t)
		block.AdvanceLine()
	}

	ProcessDelimiters(nil, pc)
	for _, ip := range p.closeBlockers {
		ip.CloseBlock(parent, block, pc)
	}

}

type Extension interface {
	ParserOptions(*Config) []Option
}

type commonMark struct {
	opts []Option
}

func NewCommonMark(opts ...Option) Extension {
	return &commonMark{opts}
}

func (e *commonMark) ParserOptions(cfg *Config) []Option {
	if len(e.opts) != 0 {
		thisConfig := *cfg
		for _, opt := range e.opts {
			opt.setParserOption(&thisConfig)
		}
		cfg = &thisConfig
	}

	var hopts []HeadingOption
	if cfg.Attribute {
		hopts = append(hopts, WithAttribute())
	}
	if cfg.autoHeadingID {
		hopts = append(hopts, WithAutoHeadingID())
	}
	var eopts []EmphasisOption
	if cfg.ParseDelimiterFunc != nil {
		eopts = append(eopts, WithParseDelimiterFunc(cfg.ParseDelimiterFunc))
	}
	return []Option{
		WithBlockParsers(
			util.Prioritized(NewSetextHeadingParser(hopts...), 100),
			util.Prioritized(NewThematicBreakParser(), 200),
			util.Prioritized(NewListParser(), 300),
			util.Prioritized(NewListItemParser(), 400),
			util.Prioritized(NewCodeBlockParser(), 500),
			util.Prioritized(NewATXHeadingParser(hopts...), 600),
			util.Prioritized(NewFencedCodeBlockParser(), 700),
			util.Prioritized(NewBlockquoteParser(), 800),
			util.Prioritized(NewParagraphParser(), 1000),
		),
		WithInlineParsers(
			util.Prioritized(NewCodeSpanParser(), 100),
			util.Prioritized(NewLinkParser(), 200),
			util.Prioritized(NewAutoLinkParser(), 300),
			util.Prioritized(NewEmphasisParser(eopts...), 500),
		),
		WithParagraphTransformers(
			util.Prioritized(LinkReferenceParagraphTransformer, 100),
		),
	}
}

func mergeOrAppendTextSegment(parent ast.Node, s text.Segment, decoder text.Decoder) {
	last := parent.LastChild()
	t, ok := last.(*ast.Text)
	if ok && !t.Value.IsOwned() && t.Value.Index().Stop == s.Start && !t.SoftLineBreak() {
		t.Value = t.Value.WithStop(s.Stop)
	} else {
		parent.AppendChild(ast.NewText(text.NewSingleLineValueFromSegment(s, decoder)))
	}
}

var CommonMark = &commonMark{}
