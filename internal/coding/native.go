package coding

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// ErrUnknown means the process may still own its workspace.
var ErrUnknown = errors.New("runner termination unconfirmed")

// Native uses only host-enabled, locally provisioned images. A project gets its
// own private native home, never a bind mount of a host login or the Sol brain.
func Native(root string, network func() bool) Run {
	return func(ctx context.Context, j Job, prompt string, emit func(string, string, string)) error {
		fail := errors.New("native runner unavailable")
		image := os.Getenv("RAYGENT_" + strings.ToUpper(j.Runner) + "_IMAGE")
		if !network() || !strings.HasPrefix(image, "sha256:") || len(image) != 71 || !project.MatchString(j.Project) {
			emit("", "Enable workbox networking and configure a trusted local runner image on this host.", "")
			return fail
		}
		dir := filepath.Join(root, j.Project)
		resolved, err := filepath.EvalSymlinks(dir)
		if err != nil || resolved != dir || !filepath.IsAbs(dir) || strings.Contains(dir, ":") {
			emit("", "Choose an existing plain project directory in Workspace.", "")
			return fail
		}
		bin := os.Getenv("RAYGENT_PODMAN")
		if bin == "" {
			bin = "podman"
		}
		info, err := exec.CommandContext(ctx, bin, "info", "--format", "{{.Host.Security.Rootless}}").Output()
		if err != nil || strings.TrimSpace(string(info)) != "true" {
			emit("", "Rootless Podman unavailable.", "")
			return fail
		}
		name := "raygent-code-" + j.ID
		args := []string{"run", "--pull=never", "--rm", "-i", "--name", name, "--userns=keep-id", "--cap-drop=all", "--security-opt", "no-new-privileges", "--pids-limit=1024", "--memory=2g", "--network=pasta", "--workdir=/project", "-v", dir + ":/project:rw,Z", "-v", "raygent-" + j.Runner + "-" + j.Project + ":/native:rw", "--env", "HOME=/native", "--env", "DISABLE_TELEMETRY=1", "--env", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "--entrypoint", j.Runner, image}
		args = append(args, providerArgs(j)...)
		cmd := exec.CommandContext(ctx, bin, args...)
		cmd.Stdin = strings.NewReader(prompt + "\n")
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			return err
		}
		if err = cmd.Start(); err != nil {
			return err
		}
		scan := bufio.NewScanner(stdout)
		scan.Buffer(nil, 4<<20)
		failed, finished := false, false
		for scan.Scan() {
			var terminal struct{ Type string }
			if json.Unmarshal(scan.Bytes(), &terminal) == nil && (terminal.Type == "turn.completed" || terminal.Type == "result") {
				finished = true
			}
			if !consume(scan.Bytes(), emit) {
				failed = true
			}
		}
		if scan.Err() != nil {
			stdout.Close()
			failed = true
		}
		err = cmd.Wait()
		if ctx.Err() != nil || scan.Err() != nil {
			stop, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if exec.CommandContext(stop, bin, "rm", "-f", name).Run() != nil {
				return ErrUnknown
			}
			return fail
		}
		if err != nil || failed || !finished {
			return fail
		}
		return nil
	}
}

func providerArgs(j Job) []string {
	if j.Runner == "codex" {
		a := []string{"exec"}
		if j.Native != "" {
			a = append(a, "resume", "--json", j.Native)
		} else {
			a = append(a, "--json", "--sandbox", "workspace-write")
		}
		return append(a, "-")
	}
	a := []string{"-p", "--verbose", "--output-format", "stream-json"}
	if j.Native != "" {
		a = append(a, "--resume", j.Native)
	}
	return a
}

// Discard tool inputs, environment, raw events and usage. Only agent text is shown.
func consume(line []byte, emit func(string, string, string)) bool {
	var e struct {
		Type    string
		Session string            `json:"session_id"`
		Thread  string            `json:"thread_id"`
		IsError bool              `json:"is_error"`
		Denied  []json.RawMessage `json:"permission_denials"`
		Item    struct{ Type, Text string }
		Message struct{ Content []struct{ Type, Text string } }
	}
	if json.Unmarshal(line, &e) != nil {
		return false
	}
	switch e.Type {
	case "thread.started":
		emit(e.Thread, "", "")
	case "system":
		if e.Session != "" {
			emit(e.Session, "", "")
		}
	case "item.completed":
		if e.Item.Type == "agent_message" {
			emit("", e.Item.Text, "")
		}
	case "assistant":
		for _, c := range e.Message.Content {
			if c.Type == "text" {
				emit("", c.Text, "")
			}
		}
	case "result":
		if len(e.Denied) > 0 {
			emit("", "Review permissions in the native runner before resuming.", "blocked")
		}
		return !e.IsError
	case "error", "turn.failed":
		return false
	}
	return true
}
