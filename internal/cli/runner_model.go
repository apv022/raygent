package cli

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/secrets"
)

// The brain's config.toml can sync. A runner configured from another device
// gets a node-local main table, including when switching models afterwards.
func runnerFile(p config.Paths) string { return filepath.Join(p.ConfigDir, "runner-model.toml") }
func planFile(p config.Paths) string   { return filepath.Join(p.ConfigDir, "runner-plan.toml") }

func modelFile(p config.Paths, role string) string {
	if role == config.RoleMain {
		if _, err := os.Stat(planFile(p)); !errors.Is(err, os.ErrNotExist) {
			return planFile(p)
		}
		if _, err := os.Stat(runnerFile(p)); !errors.Is(err, os.ErrNotExist) {
			return runnerFile(p)
		}
	}
	return p.ConfigFile()
}

func loadConfig(p config.Paths) (*config.Config, error) {
	c, err := config.Load(p.ConfigFile())
	if err != nil || modelFile(p, config.RoleMain) == p.ConfigFile() {
		return c, err
	}
	local, err := config.Load(modelFile(p, config.RoleMain))
	if err != nil {
		return nil, err
	}
	m, err := local.Model(config.RoleMain)
	if err != nil {
		return nil, err
	}
	if c.Models == nil {
		c.Models = map[string]config.ModelConfig{}
	}
	c.Models[config.RoleMain] = m
	return c, nil
}

// Reject a misplaced secrets directory even when reached through a symlink.
func inside(root, path string) bool {
	if root == "" {
		return false
	}
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	if resolved, err := filepath.EvalSymlinks(filepath.Dir(path)); err == nil {
		path = filepath.Join(resolved, filepath.Base(path))
	}
	rel, err := filepath.Rel(root, path)
	return err != nil || filepath.IsLocal(rel)
}

// SetupRunnerModel stores a typed credential only on this runner. Explicit
// reuse can reference only its current credential at exactly the same URL.
func SetupRunnerModel(ctx context.Context, p config.Paths, base, model, key string, reuse bool) bool {
	return SetupRunnerModelOptions(ctx, p, base, model, key, reuse, ModelOptions{})
}

func SetupRunnerModelOptions(ctx context.Context, p config.Paths, base, model, key string, reuse bool, o ModelOptions) bool {
	p, err := config.ResolvePaths(p)
	if err != nil {
		return false
	}
	base, model, key = strings.TrimSpace(base), strings.TrimSpace(model), strings.TrimSpace(key)
	u, err := url.Parse(base)
	if err != nil || u.User != nil || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" || u.Hostname() == "" ||
		len(base) > 2048 || model == "" || len(model) > 512 || len(key) > 8192 || strings.IndexFunc(base+model+key, unicode.IsControl) >= 0 ||
		(key != "" && (reuse || strings.Contains(base, key) || strings.Contains(model, key))) {
		return false
	}
	if err := os.MkdirAll(p.ConfigDir, 0700); err != nil {
		return false
	}
	if inside(config.SolDrive(), runnerFile(p)) || inside(config.SolDrive(), p.Secrets) || inside(p.AgentDir, p.Secrets) {
		return false
	}
	o.runner = true
	extra, err := o.table(p, config.RoleMain, base, model)
	if err != nil {
		return false
	}
	ref := ""
	if reuse {
		m, ok := ModelOf(p, config.RoleMain)
		if !ok || m.Provider == config.ProviderChatGPT || m.Key == "" || m.BaseURL != base {
			return false
		}
		ref = m.Key
		if VaultReference(ref) {
			// Never switch to an arbitrary vault item or silently prefer a stale local key.
			if hasKey(p.Secrets, config.RoleMain) {
				return false
			}
			if v, e := RaypassKey(ctx, strings.SplitN(ref, ":", 2)[1]); e != nil || v == "" {
				return false
			}
		} else if !hasKey(p.Secrets, ref) {
			return false
		}
	} else if key != "" {
		// Changing endpoint must not overwrite the old endpoint's credential.
		ref = fmt.Sprintf("runner-%x", sha256.Sum256([]byte(base)))
	}
	tmp, err := os.CreateTemp(p.ConfigDir, ".runner-model-*")
	if err != nil {
		return false
	}
	defer os.Remove(tmp.Name())
	_, err = fmt.Fprintf(tmp, "[models.main]\nbase_url = %q\nmodel = %q\nkey = %q\n%s", base, model, ref, extra)
	if tmp.Close() != nil || err != nil {
		return false
	}
	if _, err = config.Load(tmp.Name()); err != nil || ctx.Err() != nil {
		return false
	}
	if key != "" && secrets.SetKey(p.Secrets, ref, key) != nil {
		return false
	}
	if os.Rename(tmp.Name(), runnerFile(p)) != nil {
		return false
	}
	// Only an explicit API save may supersede the plan without Restore.
	err = os.Remove(planFile(p))
	return err == nil || errors.Is(err, os.ErrNotExist)
}

// RunnerMain reports the effective Main and whether an earlier configuration
// can be restored. The shared brain and any existing API references stay put.
func RunnerMain(p config.Paths) (m config.ModelConfig, source string, restore bool) {
	p, err := config.ResolvePaths(p)
	if err != nil {
		return
	}
	m, _ = ModelOf(p, config.RoleMain)
	switch modelFile(p, config.RoleMain) {
	case planFile(p):
		source = "plan"
		previous := runnerFile(p)
		if _, err := os.Stat(previous); errors.Is(err, os.ErrNotExist) {
			previous = p.ConfigFile()
		}
		if cfg, err := config.Load(previous); err == nil {
			_, restore = cfg.Models[config.RoleMain]
		}
	case runnerFile(p):
		source = "runner"
	default:
		source = "shared"
	}
	return
}

// ChangeRunnerPlan writes only a node-local Main override. Restore is an
// explicit operator choice. A failed rebuild puts back the previous file.
func ChangeRunnerPlan(ctx context.Context, p config.Paths, model string, rebuild func() error) bool {
	p, err := config.ResolvePaths(p)
	if err != nil || ctx.Err() != nil || os.MkdirAll(p.ConfigDir, 0700) != nil {
		return false
	}
	path := planFile(p)
	if inside(config.SolDrive(), path) || inside(p.AgentDir, path) {
		return false
	}
	if fi, err := os.Lstat(path); err == nil && !fi.Mode().IsRegular() {
		return false
	}
	old, err := os.ReadFile(path)
	absent := errors.Is(err, os.ErrNotExist)
	if err != nil && !absent {
		return false
	}
	write := func(body []byte) bool {
		f, e := os.CreateTemp(p.ConfigDir, ".plan-*")
		if e != nil {
			return false
		}
		defer os.Remove(f.Name())
		_, e = f.Write(body)
		if f.Close() != nil || e != nil {
			return false
		}
		if _, e = config.Load(f.Name()); e != nil {
			return false
		}
		return os.Rename(f.Name(), path) == nil
	}
	if model == "" {
		_, _, restore := RunnerMain(p)
		if !restore || os.Remove(path) != nil {
			return false
		}
	} else {
		body := fmt.Sprintf("[models.main]\nprovider = %q\nmodel = %q\nbase_url = %q\n", config.ProviderChatGPT, model, RunnerPlanAPI)
		if !write([]byte(body)) {
			return false
		}
	}
	if ctx.Err() == nil && rebuild() == nil {
		return true
	}
	if absent {
		_ = os.Remove(path)
	} else {
		write(old)
	}
	_ = rebuild()
	return false
}
