package imessage

import "context"

type transport interface {
	ListChats(ctx context.Context, limit int) ([]Chat, error)
	ChatMessages(ctx context.Context, chatGUID string, limit int) ([]Message, error)
	SearchMessages(ctx context.Context, text string, limit int) ([]Message, error)
	SendText(ctx context.Context, chatGUID, text string) (string, error)
	NewChat(ctx context.Context, address, text string) (string, error)
}

var _ transport = (*Service)(nil)

var _ Backend = (*Service)(nil)
