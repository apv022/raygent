package tools

import (
	"testing"

	"github.com/apv022/raygent/internal/runner"
)

func TestClassifyShell(t *testing.T) {
	reads := []string{
		"ls -A /work",
		"find /work -mindepth 1 -maxdepth 1 -type d ! -name '.*' | wc -l",
		"ls -d /work/*/ 2>/dev/null | wc -l",
		"cat /work/Documents/a.txt\nhead -n 5 \"/work/My Notes/b.md\"",
		"du -sh /work/* 2>&1 | sort -h",
		"grep -rn 'TODO' /work/Projects && echo done || echo none",
		"git status; git log --oneline -5; git diff",
		"sort -u a | uniq -c; test -f a && printf '%s' b; git log --only x",
	}
	for _, s := range reads {
		if got := ClassifyShell(s); got != EffectRead {
			t.Errorf("%q: %v, want read", s, got)
		}
	}
	changes := []string{
		"", "touch /work/x", "ls > /work/list.txt", "ls >> out", "echo $(rm -rf /work)", "echo `id`",
		"ls; rm -rf /work/Documents", "find /work -name x -delete", "find /work -exec rm {} +",
		"sort -o /work/out in", "sort -nro out in", "uniq in out", "cat a | tee b", "sed -i s/a/b/ f",
		"python3 -c 'print(1)'", "/bin/ls", "FOO=1 ls", "ls &", "(ls)", "{ ls; }", "cat <<EOF\nx\nEOF",
		"ls <(echo)", "echo \"$(id)\"", "awk '{print > \"f\"}' a", "xargs rm < list", "git push", "git -c core.pager=x log",
		"git branch new", "git checkout .", "tail -f log", "date -s now", "apt-get install x", "pip install x",
		"bash -c ls", "env ls", "command rm x", "cat a 1>b", "ls 2>/work/err", "ls &>/dev/null",
		"ls\\", "echo 'unterminated", "tree -o out",
		// What bash runs or writes although the words look harmless.
		`echo $'\'' ; touch x #'`, `test -v 'a[$(touch x)]'`, `[ -v 'a[$(touch x)]' ]`, `printf -v 'a[$(touch x)]' y`,
		"sort --ou=out in", "sort --compress-program=./x in", "sort --comp ./x in", "cat in | uniq - out", "tree -ao out",
		"file --comp -m m", "date --se=now", "git diff --outpu=x", "tail -fn1 log",
	}
	for _, s := range changes {
		if got := ClassifyShell(s); got == EffectRead {
			t.Errorf("%q classified as a read", s)
		}
	}
}

func TestRunEffects(t *testing.T) {
	box := &runner.Podman{WorkDir: "/tmp/none", Layout: &runner.Layout{}}
	rt := NewSet(Config{Runner: box}).Lookup("run", true)
	cases := []struct {
		args string
		want Effect
	}{
		{`{"language":"sh","script":"ls /work | wc -l"}`, EffectRead},
		{`{"script":"import os; print(os.listdir('/work'))"}`, EffectChange}, // python is never a read
		{`{"language":"sh","script":"ls","project":"Documents"}`, EffectChange},
		{`{"language":"sh","script":"cat in.txt","files":{"in.txt":"x"}}`, EffectChange},
		{`{"language":"sh","script":"git push"}`, EffectExternal},
	}
	for _, c := range cases {
		p, err := rt.Prepare(nil, c.args)
		if err != nil || p.Effect != c.want {
			t.Errorf("%s: %v %v, want %v", c.args, p.Effect, err, c.want)
		}
	}
	for verb, want := range map[string]Effect{"list": EffectRead, "agenda": EffectRead, "add": EffectChange, "delete": EffectChange, "invite": EffectExternal, "share": EffectExternal, "respond": EffectExternal, "unknown": EffectChange} {
		if got := plannerEffect(verb); got != want {
			t.Errorf("%s: %v", verb, got)
		}
	}
	// A tool that says nothing is a change.
	if (Prepared{}).Effect != EffectChange {
		t.Fatal("zero effect must be a change")
	}
}
