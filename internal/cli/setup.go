package cli

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"

	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/secrets"
)

// SetupModel points [models.main] in config.toml at baseURL and model, and stores key (when
// not empty) as [keys].main in the secrets file. Other tables in config.toml are kept; the
// file is checked after the edit and restored if it no longer loads.
func SetupModel(p config.Paths, baseURL, model, key string) error {
	p, err := config.ResolvePaths(p)
	if err != nil {
		return err
	}
	baseURL, model = strings.TrimSpace(baseURL), strings.TrimSpace(model)
	u, err := url.Parse(baseURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return errors.New("the endpoint must be an http(s) URL, such as https://openrouter.ai/api/v1")
	}
	if model == "" || strings.ContainsAny(model, "\"\n\\") {
		return errors.New("give a model name, such as meta-llama/llama-3.3-70b-instruct:free")
	}
	if _, err := os.Stat(p.ConfigFile()); errors.Is(err, os.ErrNotExist) {
		if err := cmdInit(globals{paths: p}, Env{Stdout: discard{}, Stderr: discard{}}); err != nil {
			return err
		}
	}
	old, err := os.ReadFile(p.ConfigFile())
	if err != nil {
		return err
	}
	// Drop the existing [models.main] table: from its header to the next table header.
	var out []string
	skip := false
	for _, line := range strings.Split(string(old), "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "[") && !strings.HasPrefix(t, "#") {
			skip = t == "[models.main]"
		}
		if !skip {
			out = append(out, line)
		}
	}
	body := strings.TrimRight(strings.Join(out, "\n"), "\n") + "\n\n[models.main]\n" +
		fmt.Sprintf("base_url = %q\nmodel = %q\n", baseURL, model)
	keyed := key != "" || hasMainKey(p.Secrets)
	if keyed {
		body += "key = \"main\"\n"
	}
	if err := os.WriteFile(p.ConfigFile(), []byte(body), 0o644); err != nil {
		return err
	}
	if _, err := config.Load(p.ConfigFile()); err != nil {
		_ = os.WriteFile(p.ConfigFile(), old, 0o644)
		return fmt.Errorf("config.toml would not load after the change, so it was left as it was: %w", err)
	}
	if key != "" {
		return secrets.SetKey(p.Secrets, "main", strings.TrimSpace(key))
	}
	return nil
}

func hasMainKey(path string) bool {
	s, err := secrets.Load(path)
	if err != nil {
		return false
	}
	_, err = s.Key("main")
	return err == nil
}

type discard struct{}

func (discard) Write(b []byte) (int, error) { return len(b), nil }
