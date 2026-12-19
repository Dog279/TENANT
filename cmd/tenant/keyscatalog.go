package main

import "sync"

type keyWriteKind int

const (
	keyProvider keyWriteKind = iota
	keyDirect
)

type keySpec struct {
	CredID   string
	Name     string
	Category string
	EnvVars  []string
	Required bool
	Kind     keyWriteKind
}

var providerKeys = []keySpec{
	{CredID: "openai", Name: "OpenAI", Category: "LLM provider", EnvVars: []string{"OPENAI_API_KEY"}, Kind: keyProvider},
	{CredID: "anthropic", Name: "Anthropic (Claude)", Category: "LLM provider", EnvVars: []string{"ANTHROPIC_API_KEY"}, Kind: keyProvider},
	{CredID: "grok", Name: "Grok (xAI)", Category: "LLM provider", EnvVars: []string{"XAI_API_KEY"}, Kind: keyProvider},
	{CredID: "zai", Name: "Z.ai (GLM)", Category: "LLM provider", EnvVars: []string{"ZAI_API_KEY"}, Kind: keyProvider},
	{CredID: "zai-coding-cn", Name: "Z.ai (GLM — China)", Category: "LLM provider", EnvVars: []string{"ZAI_API_KEY"}, Kind: keyProvider},
	{CredID: "zai-metered", Name: "Z.ai (GLM — metered)", Category: "LLM provider", EnvVars: []string{"ZAI_API_KEY"}, Kind: keyProvider},
	{CredID: "sakana", Name: "Sakana AI (Fugu)", Category: "LLM provider", EnvVars: []string{"SAKANA_API_KEY"}, Kind: keyProvider},
	{CredID: "openrouter", Name: "OpenRouter", Category: "LLM provider", EnvVars: []string{"OPENROUTER_API_KEY"}, Kind: keyProvider},
	{CredID: "gemini", Name: "Google Gemini", Category: "LLM provider", EnvVars: []string{"GEMINI_API_KEY"}, Kind: keyProvider},
}

func lookupKeySpec(credID string) (keySpec, bool) {
	for _, s := range keyCatalog() {
		if s.CredID == credID {
			return s, true
		}
	}
	return keySpec{}, false
}

var (
	keysOnce    sync.Once
	keysCatalog []keySpec
)

func keyCatalog() []keySpec {
	keysOnce.Do(func() {
		keysCatalog = append([]keySpec{}, providerKeys...)
		for _, d := range plugins().All() {
			keysCatalog = append(keysCatalog, d.Keys...)
		}
	})
	return keysCatalog
}
