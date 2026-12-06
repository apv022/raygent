// Package logx builds the process logger. Every message and string attribute is
// redacted before it is written.
package logx

import (
	"fmt"
	"io"
	"log/slog"

	"github.com/apv022/raygent/internal/redact"
)

// New returns a logger writing to w. JSON output when json is true, text otherwise.
func New(w io.Writer, level slog.Level, json bool, r *redact.Redactor) *slog.Logger {
	opts := &slog.HandlerOptions{
		Level: level,
		ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			switch a.Value.Kind() {
			case slog.KindString:
				a.Value = slog.StringValue(r.String(a.Value.String()))
			case slog.KindAny:
				switch v := a.Value.Any().(type) {
				case error:
					a.Value = slog.StringValue(r.String(v.Error()))
				case fmt.Stringer:
					a.Value = slog.StringValue(r.String(v.String()))
				}
			}
			return a
		},
	}
	if json {
		return slog.New(slog.NewJSONHandler(w, opts))
	}
	return slog.New(slog.NewTextHandler(w, opts))
}
