package imessage

import (
	"sort"
	"strings"
)

func NormalizeHandle(h string) string { return normalizeHandle(h) }

type AllowList struct {
	set   map[string]struct{}
	order []string
}

func NewAllowList(handles []string) *AllowList {
	set := make(map[string]struct{}, len(handles))
	for _, h := range handles {
		if n := normalizeHandle(h); n != "" {
			set[n] = struct{}{}
		}
	}
	return fromSet(set)
}

func fromSet(set map[string]struct{}) *AllowList {
	order := make([]string, 0, len(set))
	for h := range set {
		order = append(order, h)
	}
	sort.Strings(order)
	return &AllowList{set: set, order: order}
}

func (a *AllowList) Allows(handle string) bool {
	if a == nil || len(a.set) == 0 {
		return false
	}
	n := normalizeHandle(handle)
	if n == "" {
		return false
	}
	_, ok := a.set[n]
	return ok
}

func (a *AllowList) Handles() []string {
	if a == nil || len(a.order) == 0 {
		return nil
	}
	out := make([]string, len(a.order))
	copy(out, a.order)
	return out
}

func (a *AllowList) Len() int {
	if a == nil {
		return 0
	}
	return len(a.set)
}

func (a *AllowList) With(handle string) (list *AllowList, normalized string, added bool) {
	n := normalizeHandle(handle)
	if n == "" {
		return a, "", false
	}
	if a != nil {
		if _, ok := a.set[n]; ok {
			return a, n, false
		}
	}
	set := a.clone()
	set[n] = struct{}{}
	return fromSet(set), n, true
}

func (a *AllowList) Without(handle string) (list *AllowList, normalized string, removed bool) {
	n := normalizeHandle(handle)
	if n == "" || a == nil {
		return a, n, false
	}
	if _, ok := a.set[n]; !ok {
		return a, n, false
	}
	set := a.clone()
	delete(set, n)
	return fromSet(set), n, true
}

func (a *AllowList) clone() map[string]struct{} {
	set := map[string]struct{}{}
	if a != nil {
		for h := range a.set {
			set[h] = struct{}{}
		}
	}
	return set
}

func Undrivable(m InboundMessage) string {
	if strings.Contains(m.ChatGUID, ";+;") {
		return "group"
	}
	if m.Service != "iMessage" {
		return "not_imessage"
	}
	return ""
}
