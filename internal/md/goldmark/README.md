# goldmark, Tenant's copy

This directory is a copy of [yuin/goldmark](https://github.com/yuin/goldmark) v2 at commit
`cbf81e9` (2026-10-01), MIT licensed (see `LICENSE`). It is kept in the tree rather than in
`go.mod` so Tenant stays a single in-house module; it imports nothing outside the standard
library. To port an upstream fix, diff upstream against that commit and apply the hunk here. The comments were removed from
this copy, as from the rest of the repository, while upstream has many, so a hunk often
does not apply as it is: port the fix by hand, or apply the hunk with its comment lines
dropped.

Import paths are rewritten from `github.com/yuin/goldmark/v2` to `tenant/internal/md/goldmark`,
and the files are run through `gofmt` (upstream's generated tables were not).

## What is here

`ast`, `text`, `util`, `parser`, `renderer`, `renderer/html`, `testutil`, and from `extension`
the GFM table (`table.go`, `ast/table.go`) and task-list (`tasklist.go`) extensions, with their
tests and test data. The CommonMark spec cases (`testdata/spec.json`) and goldmark's extra cases
(`testdata/extra.txt`) run in `commonmark_test.go` and `extra_test.go`.

## What was added, and why

Three limits, in `parser/parser.go` (`MaxBlockNesting`, `MaxPendingDelimiters`,
`MaxOpenBrackets`) with their checks in `openBlocks`, `parser/delimiter.go` and
`parser/link.go`, and a count of the hops the fast path for plain emphasis makes
(`maxFastPathHops`, `parser/delimiter.go`). Upstream has none of them. The text parsed here is
a model's, and without them it decides how deep the parser and the renderers call themselves
(a line of `>` nests one quote for each, a row of `![` one image for each) and how long a
paragraph of emphasis marks takes (the square of their number). Past a limit the marker stays
text. `internal/md` adds a limit on the depth of the whole tree it hands on. The spec cases
run unchanged: none comes near a limit.

## What was removed, and why

- The raw-HTML parsers (`parser/html_block.go`, `parser/raw_html.go`), the `HTMLBlock` and
  `RawHTML` AST nodes and their HTML renderers. Tenant shows a model's answer; HTML inside it is
  text, by construction, on every surface. With the parsers gone there is nothing for an
  "unsafe" mode to pass through, so `html.WithUnsafe()` is gone too, and link destinations
  always go through `IsDangerousURL`. Note the second half of that change: the lines an HTML
  block used to swallow (the body of a `<!-- comment -->`, a `<pre>` or `<script>` block) are
  ordinary Markdown now, so a heading inside a comment renders as a heading. The tags
  themselves are text.
- The footnote, definition-list, typographer, linkify and strikethrough extensions and the
  GFM bundle: not needed.
- `doc_test.go` (compiles the upstream README's examples), `cjk_test.go` (needs linkify), the
  fuzz corpus, benchmarks and tooling, and the `//go:generate` lines that pointed at that tooling
  (the generated tables are committed as they are).

Because HTML is text here, the two spec sections that specify it ("HTML blocks", "Raw HTML")
are not run, and the fifteen examples in other sections whose Markdown carries a tag or comment
(`rawHTMLCases` in `commonmark_test.go`) are skipped; everything else in the spec runs and
passes. `TestRawText` and `TestHasBlankPreviousLines` lost their HTML cases for the same reason.

`html.WithXHTML()` stays: it is a few branches, and the spec's expected output uses it.
