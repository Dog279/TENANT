package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"tenant/internal/memory/soul"
)

const soulInstructionsMax = 256 << 10

func withSoulInstructions(sl *soul.Soul, path string) (*soul.Soul, error) {
	if path == "" {
		return sl, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("--soul-instructions: %w", err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, soulInstructionsMax+1))
	switch {
	case err != nil:
		return nil, fmt.Errorf("--soul-instructions: %w", err)
	case len(data) > soulInstructionsMax:
		return nil, fmt.Errorf("--soul-instructions: %s is larger than %d bytes", path, soulInstructionsMax)
	case !utf8.Valid(data):
		return nil, errors.New("--soul-instructions: the file is not UTF-8 text")
	}
	var items []string
	for line := range strings.Lines(string(data)) {
		if line = strings.TrimSpace(line); line != "" {
			items = append(items, line)
		}
	}
	return soulWith(sl, items), nil
}

func soulWith(sl *soul.Soul, instructions []string) *soul.Soul {
	next := sl.Clone()
	next.Instructions.Items = instructions
	return next
}

func instructionLines(sl *soul.Soul) string {
	var b strings.Builder
	for _, it := range sl.Instructions.Items {
		if it = oneLineStr(it); it != "" {
			b.WriteString(it + "\n")
		}
	}
	return b.String()
}
