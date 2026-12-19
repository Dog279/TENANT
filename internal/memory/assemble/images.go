package assemble

import (
	"tenant/internal/memory/working"
	"tenant/internal/model"
)

const (
	imageWindowExchanges = 3
	maxImagesPerRequest  = 8
	agedImageTokens      = 40
)

func windowStart(n int, role func(int) string) int {
	seen := 0
	for i := n - 1; i >= 0; i-- {
		if role(i) == "user" {
			if seen++; seen == imageWindowExchanges {
				return i
			}
		}
	}
	return 0
}

func workingImageTokens(msgs []working.Message, p model.Profile) []int {
	start := windowStart(len(msgs), func(i int) string { return msgs[i].Role })
	sees := model.CanSee(p) || model.Undecided(p)
	out := make([]int, len(msgs))
	kept := 0
	for i := len(msgs) - 1; i >= 0; i-- {
		imgs := msgs[i].Images
		shown := 0
		if sees && i >= start {
			shown = min(len(imgs), max(0, maxImagesPerRequest-kept))
		}
		kept += shown
		out[i] = model.ImagesTokens(imgs[len(imgs)-shown:]) + agedImageTokens*(len(imgs)-shown)
	}
	return out
}

func applyImageRules(msgs []model.Message, p model.Profile) []model.Message {
	if !model.HasImages(msgs) {
		return msgs
	}
	out := append([]model.Message(nil), msgs...)
	start := windowStart(len(out), func(i int) string { return out[i].Role })
	kept := 0
	for i := len(out) - 1; i >= 0; i-- {
		m := out[i]
		if len(m.Images) == 0 {
			continue
		}
		if i < start {
			out[i].Content = model.WithNotes(m.Content, m.Images, model.ReasonAgedOut)
			out[i].Images = nil
			continue
		}
		room := max(0, maxImagesPerRequest-kept)
		if room >= len(m.Images) {
			kept += len(m.Images)
			continue
		}
		over := m.Images[:len(m.Images)-room]
		out[i].Content = model.WithNotes(m.Content, over, model.ReasonOverCap)
		out[i].Images = append([]model.Image(nil), m.Images[len(m.Images)-room:]...)
		kept += room
	}
	if !model.CanSee(p) && !model.Undecided(p) {
		return model.StripImages(out, model.ReasonNoVision)
	}
	return out
}
