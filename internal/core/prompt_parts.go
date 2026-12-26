package core

import (
	"context"

	"github.com/apv022/raygent/internal/tools"
)

// Sections of the system prompt owned by separate parts of the engine. Each returns "" when it
// has nothing to say, and is short: it sits in every request.

// butlerPrompt is Raygent's character and how it offers help unasked.
func butlerPrompt(ts []tools.Tool) string { return "" }

// environmentPrompt describes this runner, the owner's devices, folders and Sol apps.
func (a *Agent) environmentPrompt(ctx context.Context, m Mode, ts []tools.Tool) string { return "" }

// shellPrompt says how to work with the shell and processes on offer.
func shellPrompt(ts []tools.Tool) string { return "" }
