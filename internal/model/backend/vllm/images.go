package vllm

import (
	"encoding/json"
	"strings"

	"tenant/internal/model"
)

type contentPart struct {
	Type     string    `json:"type"`
	Text     string    `json:"text,omitempty"`
	ImageURL *imageURL `json:"image_url,omitempty"`
}

type imageURL struct {
	URL string `json:"url"`
}

func (w wireMsg) MarshalJSON() ([]byte, error) {
	type plain wireMsg
	if len(w.Parts) == 0 {
		if w.Content != "" || (w.Role == "assistant" && len(w.ToolCalls) > 0) {
			return json.Marshal(plain(w))
		}
		return json.Marshal(struct {
			plain
			Content string `json:"content"`
		}{plain(w), ""})
	}
	return json.Marshal(struct {
		plain
		Content []contentPart `json:"content"`
	}{plain(w), w.Parts})
}

func (b *Backend) wireMessages(msgs []model.Message) []wireMsg {
	if model.HasImages(msgs) && !model.CanSee(b.profile) {
		if model.VisionAuto(b.profile) {
			b.probeInBackground()
		}
		msgs = model.StripImages(msgs, model.ReasonNoVision)
	}
	return toWireMessages(msgs)
}

func imageParts(imgs []model.Image) (parts []contentPart, notes []model.Image) {
	for _, img := range imgs {
		uri, err := model.ImageDataURI(img)
		if err != nil {
			notes = append(notes, img)
			continue
		}
		parts = append(parts, contentPart{Type: "image_url", ImageURL: &imageURL{URL: uri}})
	}
	return parts, notes
}

func userParts(text string, imgs []model.Image) []contentPart {
	parts, gone := imageParts(imgs)
	text = model.WithNotes(text, gone, model.ReasonFileGone)
	var out []contentPart
	if text != "" {
		out = append(out, contentPart{Type: "text", Text: text})
	}
	return append(out, parts...)
}

func toolImageMessage(tools []string, imgs []model.Image) wireMsg {
	label := "[images returned by " + strings.Join(dedupe(tools), ", ") + "]"
	return wireMsg{Role: "user", Parts: userParts(label, imgs)}
}

func dedupe(names []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, n := range names {
		if n == "" {
			n = "a tool"
		}
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	return out
}
