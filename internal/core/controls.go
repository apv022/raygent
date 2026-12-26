package core

import (
	"context"
	"errors"
	"unicode/utf8"
)

// Controls the owner's own interfaces offer on a session beyond Core. Each is optional: a core
// that lacks one answers ErrNoControl and the page leaves the control out.

// ErrNoControl is what a core, or an older paired runner, answers for a control it lacks.
var ErrNoControl = errors.New("this runner can't do that yet (update Raygent there)")

// ProcessTyper sends what the owner types to a command that waits for input. A single Ctrl+C
// byte interrupts it.
type ProcessTyper interface {
	TypeProcess(ctx context.Context, id SessionID, process, input string) error
}

// ToolLogger reads the whole output of a finished tool call, by byte range.
type ToolLogger interface {
	// ToolLog returns at most max bytes from after; a negative after counts from the end.
	ToolLog(ctx context.Context, id SessionID, call string, after int64, max int) (LogChunk, error)
}

// LogChunk is a piece of a saved output. Asking again with After = Next continues where it
// ended; Size is the whole.
type LogChunk struct {
	Text string `json:"text,omitempty"`
	From int64  `json:"from,omitempty"`
	Next int64  `json:"next,omitempty"`
	Size int64  `json:"size,omitempty"`
}

// CutLog takes the piece of text a ToolLog call asks for, on whole characters.
func CutLog(text string, after int64, maxBytes int) LogChunk {
	size := len(text)
	from := int(after)
	if after < 0 {
		from = max(0, size+from)
	}
	from = min(from, size)
	for from < size && !utf8.RuneStart(text[from]) {
		from++
	}
	end := min(size, from+maxBytes)
	for end < size && end > from && !utf8.RuneStart(text[end]) {
		end--
	}
	return LogChunk{Text: text[from:end], From: int64(from), Next: int64(end), Size: int64(size)}
}

var _ ProcessTyper = (*Agent)(nil)
var _ ToolLogger = (*Agent)(nil)

// TypeProcess implements ProcessTyper.
func (a *Agent) TypeProcess(ctx context.Context, id SessionID, process, input string) error {
	p, err := a.process(id, process)
	if err != nil {
		return err
	}
	if p.Info().Done() {
		return errors.New("that command has already ended")
	}
	if input == "\x03" {
		return p.Interrupt(ctx)
	}
	return p.Write(ctx, []byte(input))
}

// ToolLog implements ToolLogger.
func (a *Agent) ToolLog(_ context.Context, id SessionID, call string, after int64, maxBytes int) (LogChunk, error) {
	s, err := a.owned(id)
	if err != nil {
		return LogChunk{}, err
	}
	text, ok := a.fullResult(s, call)
	if !ok {
		return LogChunk{}, errors.New("that step has no saved output")
	}
	return CutLog(a.red.String(text), after, maxBytes), nil
}
