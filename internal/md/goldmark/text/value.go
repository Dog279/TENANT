package text

import (
	"bytes"
	"io"
	"slices"

	"tenant/internal/md/goldmark/util"
)

type Index struct {
	Start int
	Stop  int
}

func NewIndex(start, stop int) Index {
	return Index{Start: start, Stop: stop}
}

func NewIndexFromSegment(seg Segment) Index {
	return Index{Start: seg.Start, Stop: seg.Stop}
}

func (i Index) IsEmpty() bool {
	return i.Start >= i.Stop
}

type Value interface {
	Value(source []byte) string

	Bytes(source []byte) []byte

	Str(source []byte) string

	IsOwned() bool

	IsEmpty() bool

	Index() Index

	Indices() []Index

	WriteTo(w io.Writer, source []byte) (int, error)
}

var _ Value = (*SingleLineValue)(nil)

type SingleLineValue struct {
	decoder Decoder
	s       string
	index   Index
}

type SingleLineValueInput interface {
	string | []byte | Index
}

func NewSingleLineValue[T SingleLineValueInput](v T, decoder Decoder) SingleLineValue {
	switch val := any(v).(type) {
	case string:
		return NewSingleLineValueFromString(val, decoder)
	case []byte:
		return NewSingleLineValueFromString(util.BytesToReadOnlyString(val), decoder)
	case Index:
		return NewSingleLineValueFromIndex(val, decoder)
	default:
		panic("unsupported type")
	}
}

func NewSingleLineValueFromIndex(i Index, decoder Decoder) SingleLineValue {
	return SingleLineValue{decoder: decoder, index: i}
}

func NewSingleLineValueFromSegment(seg Segment, decoder Decoder) SingleLineValue {
	return NewSingleLineValueFromIndex(NewIndexFromSegment(seg), decoder)
}

func NewSingleLineValueFromString(s string, decoder Decoder) SingleLineValue {
	return SingleLineValue{decoder: decoder, s: s}
}

func (v SingleLineValue) decoderOrDefault() Decoder {
	if v.decoder == nil {
		return IdentityDecoder
	}
	return v.decoder
}

func (v SingleLineValue) Value(source []byte) string {
	b := v.decoderOrDefault().Decode(v.Bytes(source))
	return util.BytesToReadOnlyString(b)
}

func (v SingleLineValue) WriteTo(w io.Writer, source []byte) (int, error) {
	return v.decoderOrDefault().DecodeTo(w, v.Bytes(source))
}

func (v SingleLineValue) Bytes(source []byte) []byte {
	if v.IsOwned() {
		return util.StringToReadOnlyBytes(v.s)
	}
	return source[v.index.Start:v.index.Stop]
}

func (v SingleLineValue) Str(source []byte) string {
	if v.IsOwned() {
		return v.s
	}
	return util.BytesToReadOnlyString(source[v.index.Start:v.index.Stop])
}

func (v SingleLineValue) IsOwned() bool {
	return v.index.Start == 0 && v.index.Stop == 0
}

func (v SingleLineValue) IsEmpty() bool {
	if v.IsOwned() {
		return v.s == ""
	}
	return v.index.Start >= v.index.Stop
}

func (v SingleLineValue) Index() Index {
	return v.index
}

func (v SingleLineValue) Indices() []Index {
	return []Index{v.index}
}

func (v SingleLineValue) WithStop(stop int) SingleLineValue {
	if v.IsOwned() {
		panic("cannot set stop on owned value")
	}
	return SingleLineValue{decoder: v.decoder, index: Index{Start: v.index.Start, Stop: stop}}
}

var _ Value = (*MultiLineValue)(nil)

type MultiLineValue struct {
	decoder Decoder
	s       string
	index   [1]Index
	indices []Index
}

type MultiLineValueInput interface {
	string | []byte | Index | []Index
}

func NewMultiLineValue[T MultiLineValueInput](v T, decoder Decoder) MultiLineValue {
	switch val := any(v).(type) {
	case string:
		return NewMultiLineValueFromString(val, decoder)
	case []byte:
		return NewMultiLineValueFromString(util.BytesToReadOnlyString(val), decoder)
	case Index:
		return NewMultiLineValueFromIndex(val, decoder)
	case []Index:
		return NewMultiLineValueFromIndices(val, decoder)
	default:
		panic("unsupported type")
	}
}

func NewMultiLineValueFromIndex(i Index, decoder Decoder) MultiLineValue {
	return MultiLineValue{decoder: decoder, index: [1]Index{i}}
}

func NewMultiLineValueFromIndices(indices []Index, decoder Decoder) MultiLineValue {
	if len(indices) == 1 {
		return MultiLineValue{decoder: decoder, index: [1]Index{indices[0]}}
	}
	return MultiLineValue{decoder: decoder, indices: indices}
}

func NewMultiLineValueFromString(s string, decoder Decoder) MultiLineValue {
	return MultiLineValue{decoder: decoder, s: s}
}

func (v MultiLineValue) decoderOrDefault() Decoder {
	if v.decoder == nil {
		return IdentityDecoder
	}
	return v.decoder
}

func (v MultiLineValue) Value(source []byte) string {
	d := v.decoderOrDefault()
	if v.IsOwned() {
		b := util.StringToReadOnlyBytes(v.s)
		return util.BytesToReadOnlyString(d.Decode(b))
	}
	if v.index[0].Start != 0 || v.index[0].Stop != 0 {
		b := source[v.index[0].Start:v.index[0].Stop]
		return util.BytesToReadOnlyString(d.Decode(b))
	}

	if len(v.indices) == 0 {
		return ""
	}

	if len(v.indices) == 1 {
		b := source[v.indices[0].Start:v.indices[0].Stop]
		return util.BytesToReadOnlyString(d.Decode(b))
	}

	if contiguous, start, stop := contiguousIndices(v.indices); contiguous {
		return util.BytesToReadOnlyString(d.Decode(source[start:stop]))
	}

	b := slices.Clone(d.Decode(source[v.indices[0].Start:v.indices[0].Stop]))
	for _, idx := range v.indices[1:] {
		chunk := source[idx.Start:idx.Stop]
		b = append(b, d.Decode(chunk)...)
	}
	return util.BytesToReadOnlyString(b)
}

func contiguousIndices(indices []Index) (contiguous bool, start, stop int) {
	start, stop = indices[0].Start, indices[0].Stop
	for _, idx := range indices[1:] {
		if idx.Start != stop {
			return false, 0, 0
		}
		stop = idx.Stop
	}
	return true, start, stop
}

func (v MultiLineValue) WriteTo(w io.Writer, source []byte) (int, error) {
	if v.IsOwned() {
		return v.decoderOrDefault().DecodeTo(w, util.StringToReadOnlyBytes(v.s))
	}
	if v.index[0].Start != 0 || v.index[0].Stop != 0 {
		return v.decoderOrDefault().DecodeTo(w, source[v.index[0].Start:v.index[0].Stop])
	}
	if len(v.indices) == 0 {
		return 0, nil
	}
	if len(v.indices) == 1 {
		return v.decoderOrDefault().DecodeTo(w, source[v.indices[0].Start:v.indices[0].Stop])
	}
	n := int(0)
	d := v.decoderOrDefault()
	for _, idx := range v.indices {
		written, err := d.DecodeTo(w, source[idx.Start:idx.Stop])
		n += written
		if err != nil {
			return n, err
		}
	}
	return n, nil
}

func (v MultiLineValue) Bytes(source []byte) []byte {
	if v.IsOwned() {
		return util.StringToReadOnlyBytes(v.s)
	}
	if v.index[0].Start != 0 || v.index[0].Stop != 0 {
		return source[v.index[0].Start:v.index[0].Stop]
	}
	if len(v.indices) == 0 {
		return nil
	}
	if len(v.indices) == 1 {
		return source[v.indices[0].Start:v.indices[0].Stop]
	}
	buf := slices.Clone(source[v.indices[0].Start:v.indices[0].Stop])
	for _, idx := range v.indices[1:] {
		chunk := source[idx.Start:idx.Stop]
		buf = append(buf, chunk...)
	}
	return buf
}

func (v MultiLineValue) Str(source []byte) string {
	if v.IsOwned() {
		return v.s
	}
	return util.BytesToReadOnlyString(v.Bytes(source))
}

func (v MultiLineValue) IsOwned() bool {
	return v.indices == nil && v.index[0].Start == 0 && v.index[0].Stop == 0
}

func (v MultiLineValue) IsEmpty() bool {
	if v.IsOwned() {
		return v.s == ""
	}
	if v.index[0].Start != 0 || v.index[0].Stop != 0 {
		return v.index[0].Start >= v.index[0].Stop
	}
	for _, idx := range v.indices {
		if idx.Start < idx.Stop {
			return false
		}
	}
	return true
}

func (v MultiLineValue) Index() Index {
	if v.index[0].Start != 0 || v.index[0].Stop != 0 {
		return v.index[0]
	}
	if len(v.indices) > 0 {
		return v.indices[0]
	}
	return Index{}
}

func (v MultiLineValue) Indices() []Index {
	if v.index[0].Start != 0 || v.index[0].Stop != 0 {
		return v.index[:]
	}
	return v.indices
}

type ValueBuilder struct {
	decoder Decoder
	s       string
	index   Index
	indices []Index
}

func (b *ValueBuilder) AddIndex(i Index) *ValueBuilder {
	if b.index.Start == 0 && b.index.Stop == 0 && b.indices == nil {
		b.index = i
		return b
	}

	if b.indices == nil {
		b.indices = make([]Index, 0, 8)
		b.indices = append(b.indices, b.index)
		b.index = Index{}
	}
	b.indices = append(b.indices, i)
	return b
}

func (b *ValueBuilder) Decoder(d Decoder) *ValueBuilder {
	b.decoder = d
	return b
}

func (b *ValueBuilder) decoderOrDefault() Decoder {
	if b.decoder == nil {
		return IdentityDecoder
	}
	return b.decoder
}

func (b *ValueBuilder) AddSegment(seg Segment) *ValueBuilder {
	return b.AddIndex(NewIndexFromSegment(seg))
}

func (b *ValueBuilder) OwnedString(s string) *ValueBuilder {
	b.s = s
	return b
}

func (b *ValueBuilder) OwnedBytes(bts []byte) *ValueBuilder {
	b.s = util.BytesToReadOnlyString(bts)
	return b
}

func (b *ValueBuilder) isSingle() bool {
	return b.indices == nil && b.s == ""
}

func (b *ValueBuilder) BuildMultiLine() MultiLineValue {
	d := b.decoderOrDefault()
	if b.s != "" {
		return NewMultiLineValueFromString(b.s, d)
	}
	if b.isSingle() {
		return NewMultiLineValueFromIndex(b.index, d)
	}
	return NewMultiLineValueFromIndices(b.indices, d)
}

func (b *ValueBuilder) BuildSingleLine() SingleLineValue {
	d := b.decoderOrDefault()
	if b.s != "" {
		return NewSingleLineValueFromString(b.s, d)
	}
	return NewSingleLineValueFromIndex(b.index, d)
}

func (b *ValueBuilder) Build() Value {
	if b.s != "" {
		bs := util.StringToReadOnlyBytes(b.s)
		if bytes.IndexByte(bs, '\n') == -1 {
			return b.BuildSingleLine()
		}
		return b.BuildMultiLine()
	}
	if b.isSingle() {
		return b.BuildSingleLine()
	}
	return b.BuildMultiLine()
}

type Lines struct {
	s    string
	segs []Segment
}

type LinesInput interface {
	string | []byte | []Segment | Lines
}

func NewLines[T LinesInput](v T) Lines {
	switch val := any(v).(type) {
	case string:
		return NewLinesFromString(val)
	case []byte:
		return NewLinesFromString(util.BytesToReadOnlyString(val))
	case []Segment:
		return NewLinesFromSegments(val)
	case Lines:
		return val
	default:
		panic("unsupported type")
	}
}

func NewLinesFromSegments(segs []Segment) Lines {
	return Lines{segs: segs}
}

func NewLinesFromString(s string) Lines {
	return Lines{s: s}
}

func (l Lines) Segments() []Segment {
	return l.segs
}

func (l *Lines) AppendSegment(seg Segment) {
	if l.segs == nil {
		l.segs = make([]Segment, 0, 4)
	}
	l.segs = append(l.segs, seg)
}

func (l *Lines) Truncate(n int) {
	l.segs = l.segs[:n]
}

func (l Lines) Bytes(source []byte) []byte {
	if l.IsOwned() {
		return util.StringToReadOnlyBytes(l.s)
	}
	segs := l.segs
	if len(segs) == 0 {
		return nil
	}
	if len(segs) == 1 {
		return segs[0].Bytes(source)
	}
	first := segs[0]
	if first.Padding == 0 && !first.ForceNewline {
		contiguous := true
		prev := first
		for _, seg := range segs[1:] {
			if seg.Padding != 0 || seg.ForceNewline || seg.Start != prev.Stop {
				contiguous = false
				break
			}
			prev = seg
		}
		if contiguous {
			return source[first.Start:prev.Stop]
		}
	}
	sizeAdvice := 0
	for _, seg := range segs {
		sizeAdvice += seg.Len()
	}
	result := make([]byte, 0, sizeAdvice)

	for _, seg := range segs {
		result = append(result, seg.Bytes(source)...)
	}
	return result
}

func (l Lines) Str(source []byte) string {
	if l.IsOwned() {
		return l.s
	}
	return util.BytesToReadOnlyString(l.Bytes(source))
}

func (l Lines) WriteTo(w io.Writer, source []byte) (int, error) {
	if l.IsOwned() {
		return w.Write(util.StringToReadOnlyBytes(l.s))
	}
	if len(l.segs) == 0 {
		return 0, nil
	}
	if len(l.segs) == 1 {
		return w.Write(l.segs[0].Bytes(source))
	}
	n := 0
	for _, seg := range l.segs {
		b := seg.Bytes(source)
		written, err := w.Write(b)
		n += written
		if err != nil {
			return n, err
		}
		if seg.ForceNewline && (len(b) == 0 || b[len(b)-1] != '\n') {
			written, err := w.Write([]byte{'\n'})
			n += written
			if err != nil {
				return n, err
			}
		}
	}
	return n, nil
}

func (l Lines) IsOwned() bool {
	return l.segs == nil
}

var space = []byte(" ")

type Segment struct {
	Start int

	Stop int

	Padding int

	ForceNewline bool
}

func NewSegment(start, stop int) Segment {
	return Segment{
		Start:   start,
		Stop:    stop,
		Padding: 0,
	}
}

func NewSegmentPadding(start, stop, padding int) Segment {
	return Segment{
		Start:   start,
		Stop:    stop,
		Padding: padding,
	}
}

func (t Segment) Bytes(source []byte) []byte {
	var result []byte
	if t.Padding == 0 {
		result = source[t.Start:t.Stop]
		if t.ForceNewline && len(result) > 0 && result[len(result)-1] != '\n' {
			slice := make([]byte, len(result)+1)
			copy(slice, result)
			slice[len(result)] = '\n'
			result = slice
		}
	} else {
		result = make([]byte, t.Padding, t.Padding+t.Stop-t.Start+1)
		for i := range result {
			result[i] = ' '
		}
		result = append(result, source[t.Start:t.Stop]...)
		if t.ForceNewline && len(result) > 0 && result[len(result)-1] != '\n' {
			result = append(result, '\n')
		}
	}
	return result
}

func (t Segment) Str(source []byte) string {
	return util.BytesToReadOnlyString(t.Bytes(source))
}

func (t Segment) Len() int {
	return t.Stop - t.Start + t.Padding
}

func (t Segment) Between(other Segment) Segment {
	if t.Stop != other.Stop {
		panic("invalid state")
	}
	return NewSegmentPadding(
		t.Start,
		other.Start,
		t.Padding-other.Padding,
	)
}

func (t Segment) IsEmpty() bool {
	return t.Start >= t.Stop && t.Padding == 0
}

func (t Segment) IsBlank(source []byte) bool {
	for i := t.Start; i < t.Stop; i++ {
		if !util.IsSpace(source[i]) {
			return false
		}
	}
	return true
}

func (t Segment) TrimRightSpace(source []byte) Segment {
	v := source[t.Start:t.Stop]
	l := util.TrimRightSpaceLength(v)
	if l == len(v) {
		return NewSegment(t.Start, t.Start)
	}
	return NewSegmentPadding(t.Start, t.Stop-l, t.Padding)
}

func (t Segment) TrimLeftSpace(source []byte) Segment {
	v := source[t.Start:t.Stop]
	l := util.TrimLeftSpaceLength(v)
	return NewSegment(t.Start+l, t.Stop)
}

func (t Segment) TrimLeftSpaceWidth(width int, source []byte) Segment {
	padding := t.Padding
	for ; width > 0; width-- {
		if padding == 0 {
			break
		}
		padding--
	}
	if width == 0 {
		return NewSegmentPadding(t.Start, t.Stop, padding)
	}
	text := source[t.Start:t.Stop]
	start := t.Start
loop:
	for _, c := range text {
		if start >= t.Stop-1 || width <= 0 {
			break
		}
		switch c {
		case ' ':
			width--
		case '\t':
			width -= 4
		default:
			break loop
		}
		start++
	}
	if width < 0 {
		padding = width * -1
	}
	return NewSegmentPadding(start, t.Stop, padding)
}

func (t Segment) WithStart(v int) Segment {
	return NewSegmentPadding(v, t.Stop, 0)
}

func (t Segment) WithStop(v int) Segment {
	return NewSegmentPadding(t.Start, v, t.Padding)
}
