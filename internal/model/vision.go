package model

import (
	"strings"
	"sync"
)

type Vision int

const (
	VisionUnknown Vision = iota
	VisionYes
	VisionNo
)

func (v Vision) String() string {
	switch v {
	case VisionYes:
		return "yes"
	case VisionNo:
		return "no"
	}
	return "unknown"
}

type VisionKey struct{ Endpoint, ChatPath, Model string }

func VisionKeyOf(p Profile) VisionKey {
	return VisionKey{Endpoint: strings.TrimRight(p.Endpoint, "/"), ChatPath: p.ChatPath, Model: p.Model}
}

var (
	visionMu  sync.RWMutex
	visionMap = map[VisionKey]Vision{}
)

func SetVision(k VisionKey, v Vision) {
	visionMu.Lock()
	defer visionMu.Unlock()
	if v == VisionUnknown {
		delete(visionMap, k)
		return
	}
	visionMap[k] = v
}

func VisionOf(k VisionKey) Vision {
	visionMu.RLock()
	defer visionMu.RUnlock()
	return visionMap[k]
}

func VisionAuto(p Profile) bool {
	switch strings.ToLower(strings.TrimSpace(p.Vision)) {
	case "on", "true", "yes", "off", "false", "no":
		return false
	}
	return true
}

func CanSee(p Profile) bool {
	switch strings.ToLower(strings.TrimSpace(p.Vision)) {
	case "on", "true", "yes":
		return true
	case "off", "false", "no":
		return false
	}
	switch p.Backend {
	case "anthropic":
		return true
	case "vllm":
		return VisionOf(VisionKeyOf(p)) == VisionYes
	}
	return false
}

func Undecided(p Profile) bool {
	return p.Backend == "vllm" && VisionAuto(p) && VisionOf(VisionKeyOf(p)) == VisionUnknown
}

func StripImages(msgs []Message, reason string) []Message {
	var out []Message
	for i, m := range msgs {
		if len(m.Images) == 0 {
			continue
		}
		if out == nil {
			out = append([]Message(nil), msgs...)
		}
		out[i].Content = WithNotes(m.Content, m.Images, reason)
		out[i].Images = nil
	}
	if out == nil {
		return msgs
	}
	return out
}

func HasImages(msgs []Message) bool {
	for _, m := range msgs {
		if len(m.Images) > 0 {
			return true
		}
	}
	return false
}
