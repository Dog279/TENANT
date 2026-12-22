package model

import (
	"context"
	"testing"
)

func TestTheKeptNoteIsTheShownOneUnlessGiven(t *testing.T) {
	ctx := context.Background()
	if AskNote(ctx) != "" || KeptNote(ctx) != "" {
		t.Error("a request with no note has one")
	}
	ctx = WithAskNotes(ctx, "Types 1 bytes: y", "Types 1 bytes")
	if AskNote(ctx) != "Types 1 bytes: y" || KeptNote(ctx) != "Types 1 bytes [more was shown]" {
		t.Errorf("shown %q, kept %q", AskNote(ctx), KeptNote(ctx))
	}
	ctx = WithAskNote(ctx, "In the folder /srv")
	if AskNote(ctx) != "In the folder /srv" || KeptNote(ctx) != "In the folder /srv" {
		t.Errorf("a later note leaves shown %q, kept %q", AskNote(ctx), KeptNote(ctx))
	}
}
