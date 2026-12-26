package core

import (
	"slices"

	"github.com/apv022/raygent/internal/tools"
)

// shellPrompt says how to work with the shell, processes and files on offer. What the tools'
// own descriptions say is not repeated.
func shellPrompt(ts []tools.Tool) string {
	if !slices.ContainsFunc(ts, func(t tools.Tool) bool { return t.Def().Name == "shell" }) {
		return ""
	}
	return shellRules
}

const shellRules = `Shell and files:
- Inspect first (search, read, ls, git status), then act, then look at the exit status and the output, and let them decide the next command. One command is rarely the whole job.
- The shell does whatever a terminal can: scripts, builds, tests, git, packages, data. Use edit or patch for changes to existing files, write for new ones.
- Servers, watchers and long jobs go to the background. Their end wakes this chat with the result, so do other work or end your turn: no sleep loops, no polling, no second copy. When you need them ready now, process wait with until.
- A program that asks questions gets the flag that answers them (-y, --no-input). Without one, run it with pty and talk to it through process.
- Long output is cut in the middle but kept whole. Read the missing part with process log (from, lines or grep) instead of running the command again.
`
