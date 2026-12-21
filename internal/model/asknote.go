package model

import "context"

type askNoteKey struct{}

func WithAskNote(ctx context.Context, note string) context.Context {
	return context.WithValue(ctx, askNoteKey{}, note)
}

func AskNote(ctx context.Context) string {
	note, _ := ctx.Value(askNoteKey{}).(string)
	return note
}
