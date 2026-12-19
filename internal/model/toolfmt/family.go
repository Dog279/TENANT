package toolfmt

import "strings"

const Auto = "auto"

func ForModel(id string) string {
	s := strings.ToLower(id)
	for _, f := range modelFamilies {
		for _, w := range f.words {
			if strings.Contains(s, w) {
				return f.format
			}
		}
	}
	return ""
}

var modelFamilies = []struct {
	format string
	words  []string
}{
	{"qwen", []string{"qwen", "qwq", "hermes"}},
	{"gemma", []string{"gemma"}},
	{"mistral", []string{"mistral", "mixtral", "devstral", "magistral", "codestral", "ministral", "pixtral"}},
	{"llama", []string{"llama"}},
	{"glm", []string{"glm", "chatglm"}},
}
