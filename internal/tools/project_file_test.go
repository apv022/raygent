package tools

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"image"
	"image/png"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/apv022/raygent/internal/runner"
	"github.com/apv022/raygent/internal/sandbox"
)

func TestProjectFileScope(t *testing.T) {
	s := &Session{}
	tool := &shellTool{cfg: Config{Sandbox: &runner.Projects{}}}
	if !strings.Contains(string(tool.Def().Parameters), "inspect") {
		t.Fatal("missing project schema")
	}
	for _, name := range []string{"../rules", "/work/x", "a/./b", "a/.git/config", "x/../b", "a//b", ".env", "x\\b"} {
		if _, err := tool.file(s, fileRequest{Path: name, Action: "read"}); err == nil {
			t.Fatal(name)
		}
	}
	for _, bad := range []string{
		`{"file":{"path":"x","action":"inspect","region":[1,2]}}`,
		`{"file":{"path":"x","action":"preview","old":"x","revision":"` + strings.Repeat("a", 64) + `"}}`,
	} {
		if _, err := tool.Prepare(s, bad); err == nil {
			t.Fatal("accepted incomplete request", bad)
		}
	}
	if _, err := tool.Prepare(s, `{"file":{"path":"x","action":"preview","old":"x","new":"","revision":"`+strings.Repeat("a", 64)+`"}}`); err != nil {
		t.Fatal(err)
	}
	args := `{"file":{"path":"test","action":"read"}}`
	if _, err := (&shellTool{}).Prepare(s, args); err == nil {
		t.Fatal("off-project access")
	}
	if _, err := tool.Prepare(s, args); err != nil {
		t.Fatal(err)
	}
	if _, err := tool.Prepare(s, `{"file":{"path":"test","action":"apply"}}`); err == nil {
		t.Fatal("blind apply")
	}
}

// Test-only isolated process. Production always uses the task's existing Projects binding.
type isolatedFileBox struct{ dir string }

func (b isolatedFileBox) Status() sandbox.Status { return sandbox.Status{Available: true} }
func (b isolatedFileBox) Run(ctx context.Context, r sandbox.Request) (sandbox.Result, error) {
	if r.Dir != "/work" || r.Session != "fixture" {
		return sandbox.Result{}, fmt.Errorf("wrong scope")
	}
	cmd := exec.CommandContext(ctx, "unshare", "-Urn", "bwrap", "--unshare-pid", "--ro-bind", "/usr", "/usr", "--symlink", "/usr/bin", "/bin", "--symlink", "/usr/lib", "/lib", "--symlink", "/usr/lib64", "/lib64", "--proc", "/proc", "--dev", "/dev", "--tmpfs", "/tmp", "--clearenv", "--bind", b.dir, "/work", "--chdir", "/work", "/bin/sh", "-c", r.Command)
	out, err := cmd.CombinedOutput()
	if _, ok := err.(*exec.ExitError); ok {
		return sandbox.Result{Output: out, ExitCode: 1}, nil
	}
	return sandbox.Result{Output: out}, err
}

func TestProjectFileRoundtrip(t *testing.T) {
	if os.Getenv("RAYGENT_TEST_ISOLATED_FILES") != "1" {
		t.Skip("opt-in Linux unshare + bubblewrap + poppler")
	}
	dir := t.TempDir()
	s := &Session{ID: "fixture"}
	tool := &shellTool{cfg: Config{Sandbox: isolatedFileBox{dir}}}
	run := func(req fileRequest, fail bool) string {
		t.Helper()
		p, err := tool.file(s, req)
		if err != nil {
			t.Fatal(err)
		}
		if p.Rule.Tool != "shell" || ((req.Action == "apply" || req.Action == "undo") && !strings.Contains(p.ConfirmOnce, "-blue")) {
			t.Fatal("missing shell rule or diff")
		}
		r := p.Run(t.Context())
		if r.IsError != fail {
			t.Fatal(req.Action, r)
		}
		return r.Output
	}
	write := func(name, data string) {
		if err := os.WriteFile(dir+"/"+name, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const original = "red\nblue\ngreen\n"
	write("a", original)
	req := fileRequest{Path: "a", Action: "read", Start: 2, Count: 1}
	if out := run(req, false); !strings.Contains(out, "blue") || strings.Contains(out, "green") {
		t.Fatal(out)
	}
	req.Action = "preview"
	req.Revision = fmt.Sprintf("%x", sha256.Sum256([]byte(original)))
	req.Old = "e"
	run(req, true)
	req.Old = "blue"
	req.New = "orange"
	if out := run(req, false); !strings.Contains(out, "+orange") {
		t.Fatal(out)
	}
	req.Action = "apply"
	req.Old, req.New = "", ""
	write("a", "concurrent")
	run(req, true)
	write("a", original)
	run(req, false)
	req.Action = "undo"
	req.Revision = s.undoPatch.Revision
	run(req, false)
	if data, _ := os.ReadFile(dir + "/a"); string(data) != original {
		t.Fatal(string(data))
	}
	if err := os.Symlink("/usr/bin/sh", dir+"/link"); err != nil {
		t.Fatal(err)
	}
	run(fileRequest{Path: "link", Action: "read"}, true)
	var pngData bytes.Buffer
	if err := png.Encode(&pngData, image.NewRGBA(image.Rect(0, 0, 5, 7))); err != nil {
		t.Fatal(err)
	}
	write("x.png", pngData.String())
	out := run(fileRequest{Path: "x.png", Action: "inspect"}, false)
	if !strings.Contains(out, "header only") && !strings.Contains(out, "4x4 averaged") {
		t.Fatal(out)
	}
	if strings.Contains(out, "4x4 averaged") {
		region := fileRequest{Path: "x.png", Action: "inspect", Region: [4]int{1, 2, 3, 4}}
		if !strings.Contains(run(region, false), "[1, 2, 3, 4]") {
			t.Fatal("region")
		}
		region.Revision = strings.Repeat("f", 64)
		run(region, true)
	}
	if err := os.Link(dir+"/a", dir+"/alias"); err != nil {
		t.Fatal(err)
	}
	run(fileRequest{Path: "alias", Action: "read"}, true)
	write("binary", "a\x00b")
	run(fileRequest{Path: "binary", Action: "read"}, true)
	write("x.pdf", fixturePDF())
	if out := run(fileRequest{Path: "x.pdf", Action: "inspect", Start: 2}, false); !strings.Contains(out, "second") || strings.Contains(out, "first") {
		t.Fatal(out)
	}
}

func fixturePDF() string {
	pdf := "%PDF-1.4\n"
	objects := []string{"<< /Type /Catalog /Pages 2 0 R >>", "<< /Type /Pages /Kids [3 0 R 4 0 R] /Count 2 /MediaBox [0 0 300 300] /Resources << /Font << /F 5 0 R >> >> >>", "<< /Type /Page /Parent 2 0 R /Contents 6 0 R >>", "<< /Type /Page /Parent 2 0 R /Contents 7 0 R >>", "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>"}
	for _, word := range []string{"first", "second"} {
		stream := "BT /F 14 Tf 20 100 Td (" + word + ") Tj ET\n"
		objects = append(objects, fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", len(stream), stream))
	}
	xref := "xref\n0 8\n0000000000 65535 f \n"
	for i, obj := range objects {
		xref += fmt.Sprintf("%010d 00000 n \n", len(pdf))
		pdf += fmt.Sprintf("%d 0 obj\n%s\nendobj\n", i+1, obj)
	}
	return pdf + xref + fmt.Sprintf("trailer << /Size 8 /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(pdf))
}

func TestProjectShellResponsesPlaceholder(t *testing.T) {
	const file = `{"action":"read","count":0,"new":"","old":"","path":"","region":[0,0,0,0],"revision":"","start":0}`
	const request = `{"command":"pwd; git status --short; ls -la; find me -maxdepth 3 -type f | sort; cat AGENTS.md README.md","file":` + file + `,"timeout":10}`
	s := &Session{}
	tool := &shellTool{cfg: Config{Sandbox: &runner.Projects{}}}
	for _, args := range []string{request, `{"command":"pwd","file":null}`, `{"command":"pwd"}`} {
		p, err := tool.Prepare(s, args)
		if err != nil || p.Rule.Tool != "shell" || p.Effect != EffectChange {
			t.Fatalf("command: %v %v", p, err)
		}
	}
	p, err := tool.Prepare(s, strings.Replace(request, "pwd;", "git push origin main;", 1))
	if err != nil || p.Effect != EffectExternal {
		t.Fatal("lost external action confirmation")
	}
	if _, err := tool.Prepare(s, `{"command":"pwd","file":{"action":"read","path":"README.md"},"file":null}`); err == nil {
		t.Fatal("a duplicate field concealed a real file operation")
	}
	if _, err := (&shellTool{}).Prepare(s, request); err == nil {
		t.Fatal("accepted file outside a project")
	}
	for _, change := range [][2]string{
		{`"path":""`, `"path":"README.md"`}, {`"path":""`, `"path":"../outside"`}, {`"read"`, `"apply"`},
		{`"count":0`, `"count":1`}, {`"new":""`, `"new":"text"`}, {`"old":""`, `"old":"x"`},
		{`"revision":""`, `"revision":"x"`}, {"[0,0,0,0]", "[0,0,1,1]"},
		{`"start":0`, `"start":1`}, {`"path":""`, `"path":"real","path":""`},
		{`"path":""`, `"path":"","extra":1`}, {file, `{"action":"read","path":"README.md"}`},
	} {
		if _, err := tool.Prepare(s, strings.Replace(request, change[0], change[1], 1)); err == nil || !strings.Contains(err.Error(), "omit file") {
			t.Fatal(change, err)
		}
	}
}
