package model

import (
	"encoding/json"
	"sync"
)

const maxSchemaDescLen = 280

var schemaDropKeys = map[string]bool{
	"examples":   true,
	"example":    true,
	"$schema":    true,
	"$comment":   true,
	"$id":        true,
	"title":      true,
	"readOnly":   true,
	"writeOnly":  true,
	"deprecated": true,
}

var subschemaMapKeys = map[string]bool{
	"properties":        true,
	"patternProperties": true,
	"$defs":             true,
	"definitions":       true,
	"dependentSchemas":  true,
}

var subschemaKeys = map[string]bool{
	"items": true, "additionalProperties": true, "propertyNames": true,
	"contains": true, "not": true, "if": true, "then": true, "else": true,
	"allOf": true, "anyOf": true, "oneOf": true, "prefixItems": true,
}

var minifyCache sync.Map

func MinifyToolSchemas(tools []ToolSpec) []ToolSpec {
	if len(tools) == 0 {
		return tools
	}
	out := make([]ToolSpec, len(tools))
	for i, t := range tools {
		t.Parameters = MinifySchema(t.Parameters)
		out[i] = t
	}
	return out
}

func MinifySchema(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return raw
	}
	key := string(raw)
	if v, ok := minifyCache.Load(key); ok {
		return v.(json.RawMessage)
	}
	var tree any
	if err := json.Unmarshal(raw, &tree); err != nil {
		minifyCache.Store(key, raw)
		return raw
	}
	out, err := json.Marshal(minifyNode(tree))
	if err != nil {
		minifyCache.Store(key, raw)
		return raw
	}
	res := json.RawMessage(out)
	minifyCache.Store(key, res)
	return res
}

func minifyNode(v any) any {
	switch n := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(n))
		for k, val := range n {
			switch {
			case schemaDropKeys[k]:
			case k == "description":
				if s, ok := val.(string); ok {
					out[k] = capDesc(s)
				} else {
					out[k] = val
				}
			case subschemaMapKeys[k]:
				if m, ok := val.(map[string]any); ok {
					sub := make(map[string]any, len(m))
					for name, schema := range m {
						sub[name] = minifyNode(schema)
					}
					out[k] = sub
				} else {
					out[k] = val
				}
			case subschemaKeys[k]:
				out[k] = minifyNode(val)
			default:
				out[k] = val
			}
		}
		return out
	case []any:
		out := make([]any, len(n))
		for i, e := range n {
			out[i] = minifyNode(e)
		}
		return out
	default:
		return v
	}
}

func capDesc(s string) string {
	r := []rune(s)
	if len(r) <= maxSchemaDescLen {
		return s
	}
	return string(r[:maxSchemaDescLen]) + "…"
}
