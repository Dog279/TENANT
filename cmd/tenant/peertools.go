package main

import (
	"context"
	"fmt"
	"os"
	"strings"

	"tenant/internal/memory/episodic"
	"tenant/internal/memory/ftsutil"
	"tenant/internal/memory/semantic"
	"tenant/internal/model"
	"tenant/internal/peering"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func buildPeerToolDeps(ctx context.Context, c *commonFlags, wikiDir string) (peerToolDeps, func(), error) {
	st, closeStores, err := openStores(c)
	if err != nil {
		return peerToolDeps{}, nil, err
	}
	name, _ := os.Hostname()
	if name == "" {
		name = "this tenant"
	}
	deps := peerToolDeps{selfName: name, semantic: st.semantic, episodic: st.episodic}

	if router, rerr := buildRouter(c, newLogger()); rerr == nil {
		if emb, _, eerr := router.EmbedderForRole(ctx, model.RoleEmbedder); eerr == nil {
			deps.embedder = emb
		}
		if wikiDir != "" {
			if ix, werr := buildWikiIndex(ctx, c, router, wikiDir, fileToolReadCheck(resolveOSRoots(&pluginFlags{}, c.cfgDir, c.dataDir, c.logsRoot(), c.lc))); werr == nil {
				deps.wiki = &wikiLive{dir: wikiDir, ix: ix}
				stores := closeStores
				closeStores = func() { ix.Close(); stores() }
			}
		}
	}
	return deps, closeStores, nil
}

type peerToolDeps struct {
	selfName string
	semantic *semantic.Store
	episodic *episodic.Store
	embedder model.Embedder
	wiki     *wikiLive
	onAuth   func(peerName string)
	onGrant  func(peerName string, grant []string)
}

type peerSearchArgs struct {
	Query string `json:"query"`
	K     int    `json:"k,omitempty"`
}

var peerSharedVisibility = []string{semantic.VisibilityShared, semantic.VisibilityPublic}

const maxPeerResultBytes = 32 * 1024

func peerKnowledgeRegistrar(deps peerToolDeps) peering.ToolRegistrar {
	return func(s *mcp.Server, pc peering.PeerContext) {
		registerPeerWikiSearch(s, pc, deps)
		registerPeerWikiRead(s, pc, deps)
		registerPeerMemorySearch(s, pc, deps)
	}
}

type peerReadArgs struct {
	File string `json:"file"`
}

func registerPeerWikiRead(s *mcp.Server, pc peering.PeerContext, deps peerToolDeps) {
	mcp.AddTool(s,
		&mcp.Tool{
			Name:        "peer_wiki_read",
			Description: "Read the FULL text of one note from the peer's shared wiki by path (as returned by peer_wiki_search). Read-only; confined to the shared wiki root.",
			Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
		},
		func(ctx context.Context, _ *mcp.CallToolRequest, a peerReadArgs) (*mcp.CallToolResult, any, error) {
			if !pc.CurrentShare().Wiki {
				return peerDenied("wiki"), nil, nil
			}
			_, wix := deps.wiki.get()
			if wix == nil {
				return peerText("(this peer has no wiki configured)"), nil, nil
			}
			f := strings.TrimSpace(a.File)
			if f == "" {
				return peerText("(file is required)"), nil, nil
			}
			content, err := wix.ReadSharedNote(f)
			if err != nil {
				return peerText("(note not available in the shared wiki)"), nil, nil
			}
			return peerText(content), nil, nil
		},
	)
}

func registerPeerWikiSearch(s *mcp.Server, pc peering.PeerContext, deps peerToolDeps) {
	mcp.AddTool(s,
		&mcp.Tool{
			Name:        "peer_wiki_search",
			Description: "Search the peer's shared wiki/knowledge base. Returns snippets with file provenance. Read-only.",
			Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
		},
		func(ctx context.Context, _ *mcp.CallToolRequest, a peerSearchArgs) (*mcp.CallToolResult, any, error) {
			if !pc.CurrentShare().Wiki {
				return peerDenied("wiki"), nil, nil
			}
			_, wix := deps.wiki.get()
			if wix == nil {
				return peerText("(this peer has no wiki configured)"), nil, nil
			}
			q := strings.TrimSpace(a.Query)
			if q == "" {
				return peerText("query is required"), nil, nil
			}
			hits, err := wix.Search(ctx, q, clampK(a.K))
			if err != nil {
				peering.SearchFailed.Log(ctx, "peer", pc.Name, "tool", "peer_wiki_search", "store", "the wiki", "err", err)
				return peerText("wiki search failed: " + err.Error()), nil, nil
			}
			var b strings.Builder
			fmt.Fprintf(&b, "## Wiki results from %s (%d)\n", deps.selfName, len(hits))
			for i, h := range hits {
				fmt.Fprintf(&b, "%d. [%s] (score %.3f)\n   %s\n", i+1, h.File, h.Score, capSnippet(h.Snippet))
			}
			return peerText(strings.TrimRight(b.String(), "\n")), nil, nil
		},
	)
}

func registerPeerMemorySearch(s *mcp.Server, pc peering.PeerContext, deps peerToolDeps) {
	mcp.AddTool(s,
		&mcp.Tool{
			Name:        "peer_memory_search",
			Description: "Search the peer's SHARED/PUBLIC memory (facts + episodes). Returns snippets with provenance. Never returns private memory. Read-only.",
			Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
		},
		func(ctx context.Context, _ *mcp.CallToolRequest, a peerSearchArgs) (*mcp.CallToolResult, any, error) {
			if !pc.CurrentShare().Memory {
				return peerDenied("memory"), nil, nil
			}
			q := strings.TrimSpace(a.Query)
			if q == "" {
				return peerText("query is required"), nil, nil
			}
			k := clampK(a.K)
			var embedding []float32
			if deps.embedder != nil {
				if vecs, err := deps.embedder.Embed(ctx, []string{q}); err == nil && len(vecs) == 1 {
					embedding = vecs[0]
				}
			}
			kw := ftsutil.Sanitize(q)

			var b strings.Builder
			fmt.Fprintf(&b, "## Shared memory from %s\n", deps.selfName)

			if deps.semantic != nil {
				hits, err := deps.semantic.Search(ctx, semantic.Query{
					Embedding:  embedding,
					Keywords:   kw,
					K:          k,
					Visibility: peerSharedVisibility,
				})
				if err != nil {
					peering.SearchFailed.Log(ctx, "peer", pc.Name, "tool", "peer_memory_search", "store", "facts", "err", err)
				} else {
					fmt.Fprintf(&b, "### Facts (%d)\n", len(hits))
					for _, h := range hits {
						fmt.Fprintf(&b, "- %s (%s, confidence %.2f)\n", capSnippet(h.Fact.Fact), h.Fact.Visibility, h.Fact.Confidence)
					}
				}
			}
			if deps.episodic != nil {
				hits, err := deps.episodic.Search(ctx, episodic.Query{
					Embedding:  embedding,
					Keywords:   kw,
					K:          k,
					Visibility: peerSharedVisibility,
				})
				if err != nil {
					peering.SearchFailed.Log(ctx, "peer", pc.Name, "tool", "peer_memory_search", "store", "episodes", "err", err)
				} else {
					fmt.Fprintf(&b, "### Episodes (%d)\n", len(hits))
					for _, h := range hits {
						e := h.Episode
						fmt.Fprintf(&b, "[%s, %s] %s -> %s\n", e.Timestamp.Format("2006-01-02"), e.Visibility,
							capSnippet(e.Prompt), capSnippet(e.Response))
					}
				}
			}
			out := strings.TrimRight(b.String(), "\n")
			return peerText(out), nil, nil
		},
	)
}

func clampK(k int) int {
	if k <= 0 {
		return 8
	}
	if k > 25 {
		return 25
	}
	return k
}

func capSnippet(s string) string {
	s = strings.TrimSpace(s)
	if len(s) <= peering.MaxSnippetBytes {
		return s
	}
	return s[:peering.MaxSnippetBytes] + "…"
}

func peerText(s string) *mcp.CallToolResult {
	if s == "" {
		s = "(no results)"
	}
	if len(s) > maxPeerResultBytes {
		s = s[:maxPeerResultBytes] + "\n… (truncated — refine your query for fewer/tighter results)"
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}}
}

func peerDenied(cap string) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		IsError: true,
		Content: []mcp.Content{&mcp.TextContent{Text: fmt.Sprintf("denied: this peer has not shared its %s (set `tenant peer share … %s=on` on the serving side)", cap, cap)}},
	}
}
