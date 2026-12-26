package core

import "context"

// Controls the web UI offers on a session beyond Core. Each is optional: a core that lacks one
// answers "not available" and the UI leaves the control out.

// ProcessRequest is one operation on a session's background processes.
//
//	list                        the live and recently ended processes; an empty Session lists every session's
//	read      ID, After, Max    log bytes from After (negative: the last Max bytes)
//	input     ID, Input         bytes for the process's terminal or stdin, sent as they are
//	resize    ID, Cols, Rows    a PTY's window size
//	interrupt ID                the interrupt signal (Ctrl+C)
//	stop      ID                terminate, then kill
type ProcessRequest struct {
	Session SessionID `json:"session"`
	Op      string    `json:"op"`
	ID      string    `json:"id,omitempty"`
	After   int64     `json:"after,omitempty"`
	Max     int       `json:"max,omitempty"`
	Input   string    `json:"input,omitempty"`
	Cols    int       `json:"cols,omitempty"`
	Rows    int       `json:"rows,omitempty"`
}

// SessionProcess is a process together with the chat it belongs to.
type SessionProcess struct {
	ProcessInfo
	Session SessionID `json:"session"`
}

// ProcessView answers a ProcessRequest. Text is redacted like everything clients see.
type ProcessView struct {
	Processes []SessionProcess `json:"processes"`
	LogChunk
}

// LogChunk is a piece of a saved log. From and Next are byte offsets; asking again with
// After = Next continues where this piece ended. Size is the whole log so far.
type LogChunk struct {
	Text string `json:"text,omitempty"`
	From int64  `json:"from,omitempty"`
	Next int64  `json:"next,omitempty"`
	Size int64  `json:"size,omitempty"`
}

// ProcessController lists and steers background processes.
type ProcessController interface {
	Processes(ctx context.Context, q ProcessRequest) (ProcessView, error)
}

// ToolLogger reads the full saved output of a finished or running tool call, by range.
type ToolLogger interface {
	ToolLog(ctx context.Context, id SessionID, callID string, after int64, max int) (LogChunk, error)
}

// OfferAnswerer takes or declines an offer (EvOffer). Accepting does what the offer says, once;
// answering twice changes nothing. The new state arrives as another EvOffer with the same id.
type OfferAnswerer interface {
	AnswerOffer(ctx context.Context, id SessionID, offerID string, accept bool) (OfferInfo, error)
}
