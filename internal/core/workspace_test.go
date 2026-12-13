package core

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/redact"
	"github.com/apv022/raygent/internal/tools"
	"github.com/apv022/raygent/internal/workspace"
)

func gitRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "."}, {"commit", "-q", "-m", "first"}} {
		if args[0] == "add" {
			os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\n"), 0o644)
		}
		cmd := exec.Command("git", append([]string{"-c", "user.name=T", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	return dir
}

func TestCoderWorkspaceSeparatesTaskChanges(t *testing.T) {
	repo := gitRepo(t)
	// The owner's own unfinished change, before the task.
	os.WriteFile(filepath.Join(repo, "a.txt"), []byte("one\nmine\n"), 0o644)
	sc := &script{steps: []func(llm.Request) llm.Response{
		call(tc("w", "write", map[string]string{"path": "new.txt", "content": "token " + secret + "\n"})),
		say("Wrote new.txt."),
	}}
	a, err := New(Options{Node: "desk", AgentDir: t.TempDir(), Decider: decider(allowAll),
		Redactor: redact.New(secret), Tools: tools.Config{WorkDir: repo},
		Models: func(string) (Model, error) { return Model{Client: sc, Name: "m"}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	info, err := a.Start(ctx, NewSession{Prompt: "add new.txt", Mode: ModeCoder})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Wait(ctx, info.ID); err != nil {
		t.Fatal(err)
	}
	st, err := a.Workspace(ctx, info.ID)
	if err != nil {
		t.Fatal(err)
	}
	origin := map[string]string{}
	for _, f := range st.Files {
		origin[f.Path] = f.Origin
	}
	if st.Branch != "main" || origin["a.txt"] != workspace.OriginBefore || origin["new.txt"] != workspace.OriginTask ||
		st.Since == nil || st.Since.HeadMoved {
		t.Fatalf("status: %+v since %+v", st, st.Since)
	}
	d, err := a.WorkspaceDiff(ctx, info.ID, "new.txt")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(d.Text, secret) || d.Added != 1 {
		t.Fatalf("diff not redacted or wrong: %+v", d)
	}
	if _, err := a.WorkspaceDiff(ctx, info.ID, "../escape"); !errors.Is(err, workspace.ErrNotChanged) {
		t.Fatalf("escape: %v", err)
	}

	chat, err := a.Start(ctx, NewSession{Prompt: "hi", Mode: ModeChat})
	if err != nil {
		t.Fatal(err)
	}
	a.Wait(ctx, chat.ID)
	if _, err := a.Workspace(ctx, chat.ID); !errors.Is(err, ErrNoWorkspace) {
		t.Fatalf("chat workspace: %v", err)
	}
	if _, err := os.Stat(a.baselinePath(chat.ID)); err == nil {
		t.Fatal("a chat session recorded a baseline")
	}
	// The baseline goes with the session.
	if err := a.Delete(ctx, info.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(a.baselinePath(info.ID)); err == nil {
		t.Fatal("baseline left after delete")
	}
}
