package agent

// toolsearch.go (TEN-687): the tool_search meta-tool. It ranks the enabled
// tools against the model's words with BM25 over each tool's name,
// description and argument names, lists the best few and loads them as
// load_tool would. Plain Go over an in-memory list: the catalog is a few
// hundred tools at most, so the index is rebuilt on each call.

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"unicode"

	"tenant/internal/model"
)

const (
	// toolSearchMax is the most tools one tool_search returns and loads.
	toolSearchMax = 5
	// bm25K1 and bm25B are the usual BM25 constants: term-frequency
	// saturation and length normalisation.
	bm25K1 = 1.2
	bm25B  = 0.75
	// nameTokenWeight counts a word of the tool's name this many times, so
	// a name match outranks a match in the description alone.
	nameTokenWeight = 3.0
)

// searchTokens splits s into lower-cased words: on every character that is
// not a letter or digit (so snake_case splits), and before an upper-case
// letter that follows a lower-case one (so camelCase MCP names split).
// ponytail: no stemming, "email" does not match "emails"; add one if
// searches miss on plurals.
func searchTokens(s string) []string {
	var out []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			out = append(out, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	var prev rune
	for _, r := range s {
		switch {
		case !unicode.IsLetter(r) && !unicode.IsDigit(r):
			flush()
		case unicode.IsUpper(r) && unicode.IsLower(prev):
			flush()
			cur = append(cur, r)
		default:
			cur = append(cur, r)
		}
		prev = r
	}
	flush()
	return out
}

// argTokens returns the words of the argument names in a parameters schema's
// top-level "properties". A schema that does not parse gives none.
func argTokens(schema json.RawMessage) []string {
	var s struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if json.Unmarshal(schema, &s) != nil {
		return nil
	}
	var out []string
	for name := range s.Properties {
		out = append(out, searchTokens(name)...)
	}
	return out
}

// toolTermFreqs is one tool's weighted term frequencies and their total.
func toolTermFreqs(s model.ToolSpec) (map[string]float64, float64) {
	tf := map[string]float64{}
	for _, t := range searchTokens(s.Name) {
		tf[t] += nameTokenWeight
	}
	for _, t := range searchTokens(s.Description) {
		tf[t]++
	}
	for _, t := range argTokens(s.Parameters) {
		tf[t]++
	}
	total := 0.0
	for _, n := range tf {
		total += n
	}
	return tf, total
}

// rankTools returns at most k of specs that share a word with query, best
// BM25 score first, ties by name so the order is the same on every call.
func rankTools(specs []model.ToolSpec, query string, k int) []model.ToolSpec {
	terms := map[string]bool{}
	for _, t := range searchTokens(query) {
		terms[t] = true
	}
	if len(terms) == 0 || len(specs) == 0 {
		return nil
	}
	tfs := make([]map[string]float64, len(specs))
	lens := make([]float64, len(specs))
	df := map[string]int{}
	sum := 0.0
	for i, s := range specs {
		tfs[i], lens[i] = toolTermFreqs(s)
		for t := range tfs[i] {
			df[t]++
		}
		sum += lens[i]
	}
	n, avg := float64(len(specs)), sum/float64(len(specs))
	type hit struct {
		spec  model.ToolSpec
		score float64
	}
	var hits []hit
	for i, s := range specs {
		score := 0.0
		for t := range terms {
			f := tfs[i][t]
			if f == 0 {
				continue
			}
			d := float64(df[t])
			idf := math.Log(1 + (n-d+0.5)/(d+0.5))
			score += idf * f * (bm25K1 + 1) / (f + bm25K1*(1-bm25B+bm25B*lens[i]/avg))
		}
		if score > 0 {
			hits = append(hits, hit{s, score})
		}
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		return hits[i].spec.Name < hits[j].spec.Name
	})
	out := make([]model.ToolSpec, 0, min(k, len(hits)))
	for i := 0; i < len(hits) && i < k; i++ {
		out = append(out, hits[i].spec)
	}
	return out
}

// toolSearchResult services a tool_search call: it ranks the enabled tools the
// profile may use, loads the hits the model does not have yet (the same
// per-turn loaded set and sticky set as load_tool) and lists every hit. On a
// self-hosted vLLM server each loaded hit carries its schema, as the tool
// array does not change until the next turn.
func (a *Agent) toolSearchResult(call model.ToolCall, loaded map[string]bool, offered []model.ToolSpec, profile model.Profile) ToolCallResult {
	var args struct {
		Query string `json:"query"`
	}
	_ = json.Unmarshal(call.Arguments, &args)
	q := strings.TrimSpace(args.Query)
	res := ToolCallResult{Call: call}
	if q == "" {
		res.Result, res.IsError = "tool_search needs a non-empty \"query\": a few words about what the tool does.", true
		return res
	}
	docs, _ := filterGatedTools(a.cfg.Tools.All(), profile)
	hits := rankTools(docs, q, toolSearchMax)
	if len(hits) == 0 {
		res.Result = fmt.Sprintf("No tool matched %q. The Tool catalog in your instructions lists every tool by name; try other words, or load one by its exact name with %s.", q, loadToolName)
		return res
	}
	have := make(map[string]bool, len(offered))
	for _, t := range offered {
		have[t.Name] = true
	}
	vllm := profile.SelfHostedVLLM()
	var b strings.Builder
	fmt.Fprintf(&b, "Tools matching %q, best first:\n", q)
	var fresh []string
	for _, h := range hits {
		fmt.Fprintf(&b, "- %s: %s", h.Name, catalogDesc(h.Description))
		// On vLLM a loaded tool is still missing from the array this turn,
		// so it is listed again with its schema, never as available.
		if have[h.Name] || loaded[h.Name] && !vllm {
			b.WriteString(" (already available)\n")
			continue
		}
		b.WriteString("\n")
		loaded[h.Name] = true
		a.stickTool(h.Name)
		fresh = append(fresh, h.Name)
		if vllm {
			fmt.Fprintf(&b, "  arguments: %s\n", model.MinifySchema(h.Parameters))
		}
	}
	switch {
	case len(fresh) == 0:
		b.WriteString("All of these are already in your tools: call them by name.")
	case vllm:
		fmt.Fprintf(&b, "Loaded: %s. They join your tool list at the next turn, but you can call them now, by name, with arguments that match the schema under each one.", strings.Join(fresh, ", "))
	default:
		fmt.Fprintf(&b, "Loaded: %s. %s", strings.Join(fresh, ", "), callsAtOnce)
	}
	res.Result = b.String()
	return res
}
