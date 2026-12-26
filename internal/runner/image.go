package runner

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

//go:embed Containerfile
var recipe []byte

//go:embed Coderfile
var coderRecipe []byte

const coderImage = "localhost/raygent-coder:v1"

// The old python-only container and user-selected images are never removed
// or retagged. /work stays at the same host path across image generations.
const DefaultImage = "localhost/raygent-workbox:v1"

// Description tells the model, and the owner in Settings, what the box offers.
func (p *Podman) Description() string {
	image := "Custom image: check installed commands with command -v."
	if p.Image == "" {
		image = "Debian with git, ripgrep, curl, jq, make, node and Python 3 (an older container may lack some: command -v). You are root in a rootless container."
	}
	switch {
	case p.Layout != nil:
		return image + " Offline: internet dependencies need a Coder task."
	case p.Network:
		return image + " Networking enabled by the owner."
	}
	return image + " Offline: use local packages, or have the owner enable runner networking."
}

func missing(err error) bool {
	var ee *exec.ExitError
	return errors.As(err, &ee) && ee.ExitCode() == 1
}

// Build from a private, empty context. Never send /work or host configuration
// to the builder, and never pull a similarly named image as a fallback.
func (p *Podman) prepareImage(ctx context.Context) error {
	if p.Image != "" {
		return nil
	}
	contents := recipe
	if p.project != "" {
		contents = coderRecipe
	}
	out, err := p.podman(ctx, "image", "exists", p.image())
	if err == nil {
		return nil
	}
	if !missing(err) {
		return fmt.Errorf("%w: checking the workbox image: %s", ErrUnavailable, lastLine(out, err))
	}
	dir, err := os.MkdirTemp("", "raygent-build-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	if err = os.WriteFile(filepath.Join(dir, "Containerfile"), contents, 0600); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	out, err = p.podman(ctx, "build", "--http-proxy=false", "--tag", p.image(), dir)
	if err != nil {
		return fmt.Errorf("%w: building %s failed. Check rootless Podman, subordinate IDs, disk space and build access to Docker Hub and snapshot.debian.org, then retry: %s", ErrUnavailable, p.image(), lastLine(out, err))
	}
	return nil
}

// Don't execute in another container that happens to share our name.
func (p *Podman) checkBox(ctx context.Context) error {
	if p.Layout != nil {
		ms, err := p.layoutMounts(false)
		if err != nil {
			return err
		}
		return p.inspectLayout(ctx, p.name(), false, ms)
	}
	_, err := p.inspectBox(ctx)
	return err
}

// inspectBox also identifies the stock mapping on a container that never
// started. Unknown state or missing metadata must not divert an existing box.
func (p *Podman) inspectBox(ctx context.Context) (bool, error) {
	data, err := p.podman(ctx, "container", "inspect", p.name())
	return p.validateLaunch(data, err)
}

func (p *Podman) validateLaunch(data []byte, err error) (bool, error) {
	var boxes []struct {
		ID        string
		ImageName string
		Config    struct {
			Labels        map[string]string
			CreateCommand []string
		}
		State struct {
			Status    string
			StartedAt *time.Time
		}
		HostConfig struct {
			NetworkMode string
			Privileged  bool
		}
		Mounts []struct{ Source, Destination string }
	}
	if err != nil || json.Unmarshal(data, &boxes) != nil || len(boxes) != 1 {
		return false, fmt.Errorf("%w: cannot verify container %s", ErrUnavailable, p.name())
	}
	b := boxes[0]
	if p.containerID != "" && (!validID(p.containerID) || b.ID != p.containerID || b.Config.Labels["raygent.project"] != p.Name) {
		return false, errors.New("project container identity mismatch")
	}
	if b.Config.Labels["app"] != "raygent-workbox" || b.HostConfig.Privileged || len(b.Mounts) != 1 || b.Mounts[0].Destination != "/work" || filepath.Clean(b.Mounts[0].Source) != filepath.Clean(p.WorkDir) ||
		(!p.Network && b.HostConfig.NetworkMode != "none") || (p.Network && b.HostConfig.NetworkMode != "pasta") ||
		(p.Image == "" && b.ImageName != p.image()) {
		return false, fmt.Errorf("%w: %s has different isolation, workspace or image settings. Inspect it with podman container inspect and rename it to preserve it before retrying", ErrUnavailable, p.name())
	}
	return (b.State.Status == "created" || b.State.Status == "configured") && b.State.StartedAt != nil && b.State.StartedAt.IsZero() && slices.Contains(b.Config.CreateCommand, "--userns=keep-id:uid=0,gid=0"), nil
}

func (p *Podman) checkLegacy(ctx context.Context) error {
	if p.Image != "" || p.Name != "" {
		return nil
	}
	out, err := p.podman(ctx, "container", "exists", "raygent-workbox")
	if missing(err) {
		return nil
	}
	if err == nil {
		out, err = p.podman(ctx, "container", "inspect", "--format", "{{.ImageName}}", "raygent-workbox")
		if err == nil && strings.TrimSpace(string(out)) == "docker.io/library/python:3.13-slim" {
			return nil
		}
	}
	return fmt.Errorf("%w: could not identify the old raygent-workbox as the stock image. Keep its custom [runner] image configured or rename the container first", ErrUnavailable)
}
