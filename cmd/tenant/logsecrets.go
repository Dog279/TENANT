package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"tenant/internal/fleet"
	"tenant/internal/logs"
	"tenant/internal/secrets"
)

func scrubLogSecrets(hub *logs.Hub, c *commonFlags) {
	fixed := fixedLogSecrets(c)
	var mu sync.Mutex
	var last map[string]string
	refresh := func() {
		mu.Lock()
		defer mu.Unlock()
		last = logSecretValues(c.cfgDir, c.dataDir, fixed, last)
		hub.SetSecrets(last)
	}
	refresh()
	logSecretsRefresh.Store(&refresh)
	secrets.OnWrite(func(string) { refresh() })
}

var logSecretsRefresh atomic.Pointer[func()]

func refreshLogSecrets() {
	if f := logSecretsRefresh.Load(); f != nil {
		(*f)()
	}
}

func fixedLogSecrets(c *commonFlags) map[string]string {
	out := map[string]string{"generation-api-key": c.genAPIKey, "embedding-api-key": c.embedAPIKey}
	for _, spec := range keyCatalog() {
		for _, ev := range spec.EnvVars {
			out["$"+ev] = os.Getenv(ev)
		}
	}
	if c.lc != nil {
		out["dashboard.auth"] = c.lc.Dashboard.Auth
		for _, p := range c.lc.Providers {
			if p != nil && p.Auth.KeyEnv != "" {
				out["$"+p.Auth.KeyEnv] = os.Getenv(p.Auth.KeyEnv)
			}
		}
		for _, s := range c.lc.MCPServers {
			for k, v := range s.EnvSet {
				out["mcp_servers."+s.Name+".env_set."+k] = v
			}
		}
	}
	return out
}

func logSecretValues(cfgDir, dataDir string, fixed, last map[string]string) map[string]string {
	out := map[string]string{}
	maps.Copy(out, fixed)
	files, listErr := managedSecrets(cfgDir, dataDir)
	if listErr != nil {
		maps.Copy(out, last)
	}
	for _, f := range files {
		if f.path == fleet.KeyPath(cfgDir) {
			continue
		}
		b, err := secrets.Peek(f.path)
		switch {
		case err == nil:
			addSecretText(out, f.label, string(b))
		case !errors.Is(err, fs.ErrNotExist):
			for k, v := range last {
				if k == f.label || strings.HasPrefix(k, f.label+":") {
					out[k] = v
				}
			}
		}
	}
	return out
}

var (
	secretJSONKey    = regexp.MustCompile(`(?i)secret|token|passw|api_?key|private_?key|credential`)
	notSecretJSONKey = regexp.MustCompile(`(?i)(_type|_url|_uri|expir\w*|_at|_since|_error|_needed)$`)
)

func addSecretText(out map[string]string, name, text string) {
	text = strings.TrimSpace(text)
	var doc any
	if (strings.HasPrefix(text, "{") || strings.HasPrefix(text, "[")) && json.Unmarshal([]byte(text), &doc) == nil {
		addSecretJSON(out, name, "", doc, false)
		return
	}
	out[name] = text
}

func addSecretJSON(out map[string]string, name, path string, v any, secret bool) {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			p := k
			if path != "" {
				p = path + "." + k
			}
			addSecretJSON(out, name, p, e, (secret || secretJSONKey.MatchString(k)) && !notSecretJSONKey.MatchString(k))
		}
	case []any:
		for i, e := range x {
			addSecretJSON(out, name, path+"["+strconv.Itoa(i)+"]", e, secret)
		}
	case string:
		var doc any
		if t := strings.TrimSpace(x); strings.HasPrefix(t, "{") && json.Unmarshal([]byte(t), &doc) == nil {
			addSecretJSON(out, name, path, doc, false)
		} else if secret {
			out[name+":"+path] = x
		}
	}
}
