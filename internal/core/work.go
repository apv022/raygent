package core

import (
	"encoding/json"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/apv022/raygent/internal/tools"
)

// What happened in the work on the current objective, taken from tool calls and their results
// and never from what the model says about them. The finish gate, the outcome of a task and
// the notes kept through a compaction all read it. It is rebuilt from the log after a restart.
type workLog struct {
	seq   int // counts observed results
	files []string
	cmds  []cmdFact

	reads   int // successful calls that only looked
	actions int // calls that changed something or tried to, checks and external actions included

	lastCode     int // seq of the last change to source code
	lastCheck    int // seq of the last build, test or lint run
	lastCheckCmd string
	lastCheckOK  bool
	unsureCalls  []string // calls cut off by a restart: their effect is unknown
}

type cmdFact struct {
	Cmd    string
	Status string // "exit 0", "exit 2", "timed out", "failed"
	Check  bool
}

const (
	maxFacts     = 30
	maxFactFiles = 60
)

var (
	checkCmd = regexp.MustCompile(`(?:^|[\s;&|(/])(?:go (?:test|build|vet)|(?:make|just)(?: -[A-Za-z]\S*)*(?: [\w./-]*(?:check|test|build|lint)\S*|\s*(?:$|[;&|]))|(?:npm|pnpm|yarn|bun)(?: run)? (?:test|build|lint|check|typecheck)|npx (?:tsc|vitest|jest|eslint)|tsc|vitest|jest|pytest|tox|ruff check|mypy|python3? -m (?:pytest|unittest|py_compile)|node --(?:test|check)|cargo (?:test|build|check|clippy)|mvn|gradle|\./gradlew|ctest|cmake --build|phpunit|rspec|bats|shellcheck|(?:ba)?sh -n|zig (?:build|test)|dotnet (?:test|build)|mix test|swift (?:test|build))(?:$|[\s;&|)])`)
	// Pipes hide a failing exit status, so the text is read as well.
	checkFailed = regexp.MustCompile(`(?m)^(?:FAIL\b|--- FAIL|panic:|error(?:\[\w+\])?:|E\s{3})|\[build failed\]|build failed|[1-9]\d* (?:tests? )?(?:failed|failing|errors?)\b|make(?:\[\d+\])?: \*\*\*`)
	codeFile    = regexp.MustCompile(`(?i)\.(?:go|rs|py|js|mjs|cjs|ts|tsx|jsx|java|kt|kts|c|h|cc|cpp|hpp|cs|rb|php|swift|scala|lua|sh|bash|zig|ex|exs|dart|vue|svelte|sql|gradle|mod)\b`)
	redirectTo  = regexp.MustCompile(`(?:^|[^0-9&<>])>{1,2}\s*([^\s&|;<>()'"$]+)`)
	editInPlace = regexp.MustCompile(`(?:^|[\s;&|(])(?:sed -i|perl -[a-z]*i|patch\b|git apply|gofmt -w|tee\b|mv\b|cp\b|rm\b|python3? )`)
	exitStatus  = regexp.MustCompile(`\[exit(?: code)? (-?\d+)\]\s*$`)
)

// shellScript is the command text of a shell-like call, "" for anything else.
func shellScript(c ToolCallInfo) string {
	var a struct{ Command, Cmd, Script string }
	if json.Unmarshal([]byte(c.Arguments), &a) != nil {
		return ""
	}
	return firstText(a.Command, a.Cmd, a.Script)
}

func firstText(ss ...string) string {
	for _, s := range ss {
		if strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

// writtenFile is the file a file tool changed, "" when the call changes none.
func writtenFile(c ToolCallInfo) string {
	var a struct {
		Path     string
		FilePath string `json:"file_path"`
		File     *struct{ Action, Path string }
	}
	if json.Unmarshal([]byte(c.Arguments), &a) != nil {
		return ""
	}
	if a.File != nil {
		switch a.File.Action {
		case "", "read", "preview", "image", "pdf":
			return ""
		}
		return a.File.Path
	}
	switch c.Tool {
	case "write", "edit", "multi_edit", "create":
		return firstText(a.Path, a.FilePath)
	}
	return ""
}

var patchTarget = regexp.MustCompile(`(?m)^(?:\*\*\* (?:Add|Update|Delete) File: |\+\+\+ (?:b/)?)(\S+)`)

// engineTools only inspect or steer the engine itself. They are neither progress on the
// owner's request nor a sign that the model looked at anything.
var engineTools = map[string]bool{"plan": true, "result_read": true, "current_time": true}

// readTools look without changing anything.
var readTools = map[string]bool{"read": true, "list": true, "search": true, "grep": true, "find": true, "glob": true, "web_search": true,
	"web_read": true, "fetch": true, "sol_actions": true, "sol_find": true, "skill_search": true, "skill_read": true}

// pollTools are called again and again on purpose.
func pollCall(c ToolCallInfo) bool {
	switch c.Tool {
	case "process", "batch", "plan", "result_read", "follow_up", "schedule", "coder_task", "current_time", "wait_for_next_check":
		return true
	}
	return strings.Contains(shellScript(c), "sleep ")
}

// observe records one finished call. ran is false for a call that was denied or refused.
func (w *workLog) observe(c ToolCallInfo, r ToolResult, ran bool) {
	if engineTools[c.Tool] {
		return
	}
	w.seq++
	if r.Interrupted {
		w.unsureCalls = append(w.unsureCalls, oneLine(c.Tool+" "+firstText(shellScript(c), c.Arguments), 200))
	}
	script := shellScript(c)
	switch {
	case script != "":
		check := checkCmd.MatchString(script)
		status := "exit 0"
		if m := exitStatus.FindStringSubmatch(r.Output); m != nil {
			status = "exit " + m[1]
		} else if r.IsError {
			status = "failed"
		}
		if !ran {
			status = "not run"
		}
		w.cmds = append(w.cmds, cmdFact{Cmd: oneLine(script, 240), Status: status, Check: check})
		if len(w.cmds) > maxFacts {
			w.cmds = w.cmds[1:]
		}
		reads := tools.ClassifyShell(script) == tools.EffectRead
		if reads {
			if ran && !r.IsError {
				w.reads++
			}
			return
		}
		w.actions++
		if !ran {
			return
		}
		for _, m := range redirectTo.FindAllStringSubmatch(script, 12) {
			if m[1] != "/dev/null" {
				w.addFile(m[1])
			}
		}
		if codeFile.MatchString(script) && (editInPlace.MatchString(script) || redirectTo.MatchString(script)) {
			w.lastCode = w.seq
		}
		if check {
			w.seq++ // a command that edits and then checks ends on the check
			w.lastCheck, w.lastCheckCmd = w.seq, oneLine(script, 160)
			w.lastCheckOK = !r.IsError && !checkFailed.MatchString(r.Output)
		}
	case readTools[c.Tool]:
		if ran && !r.IsError {
			w.reads++
		}
	default:
		w.actions++
		if !ran || r.IsError {
			return
		}
		var changed []string
		if f := writtenFile(c); f != "" {
			changed = append(changed, f)
		}
		if strings.Contains(c.Tool, "patch") {
			for _, m := range patchTarget.FindAllStringSubmatch(strings.ReplaceAll(c.Arguments, `\n`, "\n"), 20) {
				changed = append(changed, strings.Trim(m[1], `"\`))
			}
		}
		for _, f := range changed {
			w.addFile(f)
			if codeFile.MatchString(f) {
				w.lastCode = w.seq
			}
		}
	}
}

func (w *workLog) addFile(f string) {
	f = path.Clean(f)
	if i := slices.Index(w.files, f); i >= 0 {
		w.files = append(w.files[:i], w.files[i+1:]...)
	}
	w.files = append(w.files, f)
	if len(w.files) > maxFactFiles {
		w.files = w.files[1:]
	}
}
