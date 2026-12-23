package model

import "context"

type askNoteKey struct{}

const MaxAskDetail = 16 << 10

const MoreWasShown = " [more was shown]"

type askNote struct{ shown, kept string }

func WithAskNote(ctx context.Context, note string) context.Context {
	return WithAskNotes(ctx, note, note)
}

func WithAskNotes(ctx context.Context, shown, kept string) context.Context {
	return context.WithValue(ctx, askNoteKey{}, askNote{shown, kept})
}

func AskNote(ctx context.Context) string {
	note, _ := ctx.Value(askNoteKey{}).(askNote)
	return note.shown
}

func KeptNote(ctx context.Context) string {
	note, _ := ctx.Value(askNoteKey{}).(askNote)
	if note.kept != note.shown {
		return note.kept + MoreWasShown
	}
	return note.kept
}
