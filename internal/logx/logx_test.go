package logx

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/apv022/raygent/internal/redact"
)

func TestRedactsMessageAttrsAndErrors(t *testing.T) {
	var buf bytes.Buffer
	log := New(&buf, slog.LevelDebug, true, redact.New("supersecretvalue"))
	log.Info("calling with supersecretvalue",
		"key", "supersecretvalue",
		"err", errors.New("rejected supersecretvalue"))
	if out := buf.String(); strings.Contains(out, "supersecretvalue") {
		t.Fatalf("secret leaked into log: %s", out)
	}
}
