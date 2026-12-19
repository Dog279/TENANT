package main

import (
	"fmt"
	"slices"
	"strings"
	"sync"

	"tenant/internal/approval"
)

func newCategoryNotice(cats []string, where string) string {
	if len(cats) == 0 {
		return ""
	}
	names := make([]string, len(cats))
	for i, c := range cats {
		names[i] = approval.CategoryPlain[c].Title + " (" + c + ")"
	}
	head := fmt.Sprintf("%d new safety checks ask", len(cats))
	if len(cats) == 1 {
		head = "1 new safety check asks"
	}
	return head + " you first until you choose: " + strings.Join(names, ", ") + ". " + where
}

func unannounced(cats, seen []string) []string {
	return slices.DeleteFunc(slices.Clone(cats), func(c string) bool { return slices.Contains(seen, c) })
}

func announceNewCategories(broker *approvalBroker, stg *settings, mu *sync.Mutex, save func(), tell func(string)) {
	cats := broker.NewCategories()
	mu.Lock()
	cats = unannounced(cats, stg.AnnouncedCategories)
	stg.AnnouncedCategories = append(stg.AnnouncedCategories, cats...)
	mu.Unlock()
	if len(cats) == 0 {
		return
	}
	tell(fmt.Sprintf("permissions: %d new safety check(s)", len(cats)))
	tell("ask you first until you choose:")
	for _, c := range cats {
		tell("  " + approval.CategoryPlain[c].Title + " (" + c + ")")
	}
	tell("Review with /permissions.")
	save()
}
