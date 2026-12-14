package solapp

import (
	"context"

	"github.com/apv022/raygent/internal/chatlib"
	"github.com/apv022/sol/sdk/go/sol"
)

// Library is the shared chat library as one device sees it: read from the Drive folder, or from
// the copy of it made through Files (a phone) and shown as it was last read when offline.
type Library interface {
	Chats(ctx context.Context) (LibraryList, error)
	Chat(ctx context.Context, id string) (LibraryChat, error)
}

// LibraryList is the chat list. Stale means the Drive could not be read just now and this is
// the last copy; Error says why.
type LibraryList struct {
	Chats []chatlib.Meta `json:"chats"`
	Stale bool           `json:"stale,omitempty"`
	Error string         `json:"error,omitempty"`
}

// LibraryChat is one chat's merged messages, one per stable ID.
type LibraryChat struct {
	Chat     chatlib.Meta      `json:"chat"`
	Messages []chatlib.Message `json:"messages"`
	Stale    bool              `json:"stale,omitempty"`
	Error    string            `json:"error,omitempty"`
}

func (a *App) actLibrary(ctx context.Context, _ sol.Call) (any, error) {
	if a.cfg.Library == nil {
		return nil, sol.Errorf("not_implemented", "the shared chat library needs Raygent connected to Sol")
	}
	l, err := a.cfg.Library.Chats(ctx)
	if err != nil {
		return nil, sol.Errorf("unavailable", err.Error())
	}
	if l.Chats == nil {
		l.Chats = []chatlib.Meta{}
	}
	return l, nil
}

func (a *App) actLibraryChat(ctx context.Context, c sol.Call) (any, error) {
	var in struct {
		Chat string `json:"chat"`
	}
	if err := c.Decode(&in); err != nil || in.Chat == "" {
		return nil, sol.Errorf("bad_request", "chat is required")
	}
	if a.cfg.Library == nil {
		return nil, sol.Errorf("not_implemented", "the shared chat library needs Raygent connected to Sol")
	}
	ch, err := a.cfg.Library.Chat(ctx, in.Chat)
	if err != nil {
		return nil, sol.Errorf("not_found", err.Error())
	}
	if ch.Messages == nil {
		ch.Messages = []chatlib.Message{}
	}
	return ch, nil
}
