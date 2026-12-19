package chatlib

import (
	"context"
	"strings"
	"time"

	"github.com/apv022/raygent/internal/core"
)

// ChatID is a session's library name. Session IDs are already safe path names.
func ChatID(id core.SessionID) string { return string(id) }

// Export writes a session's transcript to the library: its meta and one message per prompt,
// finished reply, error and artifact. Streamed text is joined into the reply at "done" (or at
// the next prompt for a turn cut off). Tool calls, results, reasoning, confirmations and usage
// are not part of the shared history. It is idempotent: run it again on the same events and
// nothing changes.
func (l *Lib) Export(info core.SessionInfo, events []core.Event) error {
	chat := ChatID(info.ID)
	if err := l.SetMeta(Meta{Chat: chat, Title: info.Title, Mode: string(info.Mode), Created: info.Created,
		Updated: info.Updated, Archived: info.Archived}); err != nil {
		return err
	}
	owner := info.Owner
	var buf strings.Builder
	var bufSeq int64
	var bufTime time.Time
	flush := func() error {
		if buf.Len() == 0 {
			return nil
		}
		_, err := l.Append(Message{ID: ID(owner, string(info.ID), bufSeq), Chat: chat, Kind: KindAssistant,
			Text: buf.String(), Time: bufTime, Device: owner, Seq: bufSeq})
		buf.Reset()
		return err
	}
	add := func(e core.Event, kind, text string) error {
		_, err := l.Append(Message{ID: ID(owner, string(info.ID), e.Seq), Chat: chat, Kind: kind, Text: text,
			Time: e.Time, Device: owner, Seq: e.Seq})
		return err
	}
	for _, e := range events {
		switch e.Type {
		case core.EvUser:
			if err := flush(); err != nil {
				return err
			}
			if err := add(e, KindUser, e.Text); err != nil {
				return err
			}
		case core.EvText:
			if buf.Len() == 0 {
				bufSeq, bufTime = e.Seq, e.Time
			}
			buf.WriteString(e.Text)
		case core.EvDone:
			// Seq of the reply is the seq of its first text, so a later export of a longer
			// stream of the same turn can't make a second message.
			if buf.Len() == 0 && e.Text != "" {
				bufSeq, bufTime = e.Seq, e.Time
				buf.WriteString(e.Text)
			}
			if err := flush(); err != nil {
				return err
			}
		case core.EvError:
			if err := flush(); err != nil {
				return err
			}
			if err := add(e, KindError, e.Text); err != nil {
				return err
			}
		case core.EvArtifact:
			if e.Artifact == nil {
				continue
			}
			ref := *e.Artifact
			if _, err := l.Append(Message{ID: ID(owner, string(info.ID), e.Seq), Chat: chat, Kind: KindArtifact, Time: e.Time,
				Device: owner, Seq: e.Seq, Artifact: &ArtifactRef{ID: ref.ID, Rev: ref.Rev, Title: ref.Title, Kind: ref.Kind, Source: ref.Source}}); err != nil {
				return err
			}
		}
	}
	return nil // a reply still streaming is written when it is done, never half
}

// Backlog reads a session's events up to now (not following new ones).
func Backlog(ctx context.Context, c core.Core, id core.SessionID) ([]core.Event, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ch, err := c.Events(ctx, id, 0)
	if err != nil {
		return nil, err
	}
	var out []core.Event
	idle := time.NewTimer(300 * time.Millisecond)
	defer idle.Stop()
	for {
		select {
		case e, ok := <-ch:
			if !ok {
				return out, nil
			}
			out = append(out, e)
			if !idle.Stop() {
				select {
				case <-idle.C:
				default:
				}
			}
			idle.Reset(150 * time.Millisecond)
		case <-idle.C:
			return out, nil
		case <-ctx.Done():
			return out, ctx.Err()
		}
	}
}

// Migrate copies every session of c into the library without touching the originals. Run again
// it adds only what is new. Returns how many sessions it exported.
func (l *Lib) Migrate(ctx context.Context, c core.Core) (int, error) {
	list, err := c.Sessions(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, info := range list {
		evs, err := Backlog(ctx, c, info.ID)
		if err != nil && len(evs) == 0 {
			continue
		}
		if err := l.Export(info, evs); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}
