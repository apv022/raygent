// Package secrets loads the node-local secrets file. It is never synced and never
// mounted into the sandbox (spec section 5).
//
// Format:
//
//	[keys]
//	openai = "sk-..."
package secrets

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/BurntSushi/toml"
)

// Secrets holds named credentials.
type Secrets struct {
	path string
	keys map[string]string
}

type file struct {
	Keys map[string]string `toml:"keys"`
}

// ErrNotFound is returned by Load when the file does not exist.
var ErrNotFound = errors.New("secrets file not found")

// Load reads the secrets file at path. It refuses a file that group or others can
// read or write, so a key is never left exposed by a careless copy.
func Load(path string) (*Secrets, error) {
	st, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, path)
	}
	if err != nil {
		return nil, err
	}
	if st.IsDir() {
		return nil, fmt.Errorf("secrets path %s is a directory", path)
	}
	if mode := st.Mode().Perm(); mode&0o077 != 0 {
		return nil, fmt.Errorf("secrets file %s has mode %04o; it must not be accessible to group or others (chmod 600 %s)", path, mode, path)
	}
	var f file
	md, err := toml.DecodeFile(path, &f)
	if err != nil {
		// The TOML error may quote the line it failed on, which may hold a key.
		return nil, fmt.Errorf("secrets file %s does not parse; check its syntax", path)
	}
	if und := md.Undecoded(); len(und) > 0 {
		return nil, fmt.Errorf("secrets file %s: unknown key %q (only [keys] is supported)", path, und[0].String())
	}
	if f.Keys == nil {
		f.Keys = map[string]string{}
	}
	return &Secrets{path: path, keys: f.Keys}, nil
}

// Empty returns a Secrets with no keys, for when no file exists yet.
func Empty() *Secrets { return &Secrets{keys: map[string]string{}} }

// Key returns the credential named name.
func (s *Secrets) Key(name string) (string, error) {
	v, ok := s.keys[name]
	if !ok || v == "" {
		where := s.path
		if where == "" {
			where = "the secrets file"
		}
		return "", fmt.Errorf("no key %q in [keys] of %s", name, where)
	}
	return v, nil
}

// Names lists the key names, sorted. It never returns values.
func (s *Secrets) Names() []string {
	out := make([]string, 0, len(s.keys))
	for k := range s.keys {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Values returns every secret value, for the redactor only.
func (s *Secrets) Values() []string {
	out := make([]string, 0, len(s.keys))
	for _, v := range s.keys {
		out = append(out, v)
	}
	return out
}

// SetKey sets [keys].name in the secrets file at path, creating the file (mode 600)
// if needed. The file is rewritten atomically; comments in it are not kept.
func SetKey(path, name, value string) error {
	s, err := Load(path)
	if errors.Is(err, ErrNotFound) {
		s, err = Empty(), nil
	}
	if err != nil {
		return err
	}
	s.keys[name] = value
	var buf bytes.Buffer
	buf.WriteString("# Node-local secrets. Never synced, never mounted into the sandbox.\n# Keep this file mode 600.\n\n")
	if err := toml.NewEncoder(&buf).Encode(file{Keys: s.keys}); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".secrets-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(buf.Bytes()); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
