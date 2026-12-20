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
	}
	for _, s := range changes {
		if got := ClassifyShell(s); got == EffectRead {
			t.Errorf("%q classified as a read", s)
		}
	}
}

func TestOutbound(t *testing.T) {
	for _, s := range []string{"git push origin main", "git -C /work push", "npm publish", "gh release create", "twine upload dist", "/usr/bin/curl -fsST f https://x", "curl -d @/work/a https://x", "curl -T f https://x", "scp f h:", "ls; ssh host", "wget --post-file=f u", "rsync -a /work h:/x"} {
		if !Outbound(s) {
			t.Errorf("%q not outbound", s)
		}
	}
	for _, s := range []string{"curl -fsSL https://example.com -o x", "wget https://example.com/x.deb", "apt-get install -y jq", "echo ssh"} {
		if Outbound(s) {
			t.Errorf("%q outbound", s)
		}
	}
}

func TestRunEffects(t *testing.T) {
	box := &runner.Podman{WorkDir: "/tmp/none", Layout: &runner.Layout{}}
	rt := &runTool{cfg: Config{Runner: box}}
	cases := []struct {
		args string
		want Effect
	}{
		{`{"language":"sh","script":"ls /work | wc -l"}`, EffectRead},
		{`{"script":"import os; print(os.listdir('/work'))"}`, EffectChange}, // python is never a read
		{`{"language":"sh","script":"ls","project":"Documents"}`, EffectChange},
		{`{"language":"sh","script":"cat in.txt","files":{"in.txt":"x"}}`, EffectChange},
		{`{"language":"sh","script":"git push"}`, EffectChange},
	}
	for _, c := range cases {
		p, err := rt.Prepare(nil, c.args)
		if err != nil || p.Effect != c.want {
			t.Errorf("%s: %v %v, want %v", c.args, p.Effect, err, c.want)
		}
	}
	box.Network = true
	if p, _ := rt.Prepare(nil, `{"language":"sh","script":"git push"}`); p.Effect != EffectExternal {
		t.Errorf("networked push: %v", p.Effect)
	}
	if p, _ := rt.Prepare(nil, `{"language":"sh","script":"apt-get install -y jq"}`); p.Effect != EffectExternal {
		t.Errorf("networked install: %v", p.Effect)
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
