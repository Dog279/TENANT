package ftsutil

import "strings"

var stopWords = map[string]bool{
	"a": true, "an": true, "the": true, "is": true, "are": true,
	"was": true, "were": true, "be": true, "been": true, "being": true,
	"do": true, "does": true, "did": true, "doing": true, "done": true,
	"what": true, "which": true, "who": true, "whom": true, "whose": true,
	"when": true, "where": true, "why": true, "how": true,
	"i": true, "you": true, "he": true, "she": true, "it": true,
	"we": true, "they": true, "me": true, "him": true, "her": true,
	"us": true, "them": true, "my": true, "your": true, "his": true,
	"its": true, "our": true, "their": true,
	"this": true, "that": true, "these": true, "those": true,
	"to": true, "of": true, "in": true, "on": true, "at": true,
	"by": true, "for": true, "with": true, "about": true, "as": true,
	"into": true, "from": true, "and": true, "or": true, "but": true,
	"not": true, "no": true, "yes": true, "so": true, "if": true,
	"then": true, "than": true, "can": true, "could": true, "would": true,
	"should": true, "will": true, "shall": true, "may": true, "might": true,
	"must": true, "have": true, "has": true, "had": true,
	"user": true, "users": true,
}

func Sanitize(query string) string {
	var toks []string
	for _, f := range strings.FieldsFunc(strings.ToLower(query), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9')
	}) {
		if len(f) <= 1 || stopWords[f] {
			continue
		}
		toks = append(toks, f)
	}
	return strings.Join(toks, " OR ")
}
