package config

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"tenant/internal/logs/catalog"
)

func saveAudited(path string, data []byte) error {
	old, _ := os.ReadFile(path)
	if err := AtomicWrite(path, data); err != nil {
		return err
	}
	if diff := configDiff(old, data); len(diff) > 0 {
		_ = catalog.ConfigChanged.Audit(context.Background(), "file", filepath.Base(path), "changes", len(diff), "diff", strings.Join(diff, "\n"))
	}
	return nil
}

func configDiff(old, cur []byte) []string {
	var a, b any
	_ = json.Unmarshal(old, &a)
	_ = json.Unmarshal(cur, &b)
	var out []string
	diffValue(&out, "", "", "", a, b)
	return out
}

func diffValue(out *[]string, path, parent, key string, a, b any) {
	if reflect.DeepEqual(a, b) {
		return
	}
	am, aObj := a.(map[string]any)
	bm, bObj := b.(map[string]any)
	if (aObj || a == nil) && (bObj || b == nil) {
		keys := slices.Collect(maps.Keys(am))
		for k := range bm {
			if _, ok := am[k]; !ok {
				keys = append(keys, k)
			}
		}
		slices.Sort(keys)
		for _, k := range keys {
			p := k
			if path != "" {
				p = path + "." + k
			}
			diffValue(out, p, key, k, am[k], bm[k])
		}
		return
	}
	as, aArr := a.([]any)
	bs, bArr := b.([]any)
	if (aArr || a == nil) && (bArr || b == nil) {
		for i := range max(len(as), len(bs)) {
			var x, y any
			if i < len(as) {
				x = as[i]
			}
			if i < len(bs) {
				y = bs[i]
			}
			diffValue(out, path+"["+strconv.Itoa(i)+"]", parent, key, x, y)
		}
		return
	}
	secret := parent == "env_set" || secretSetting(key)
	*out = append(*out, path+": "+showSetting(path, a, secret)+" → "+showSetting(path, b, secret))
}

func secretSetting(key string) bool {
	k := strings.ToLower(key)
	if k == "auth" {
		return true
	}
	for _, w := range []string{"password", "passwd", "secret", "token", "apikey", "api_key", "api-key"} {
		if strings.HasSuffix(k, w) {
			return true
		}
	}
	return false
}

func showSetting(path string, v any, secret bool) string {
	switch {
	case v == nil:
		return "(none)"
	case secret:
		return "«secret:" + path + "»"
	}
	b, _ := json.Marshal(v)
	return string(b)
}
