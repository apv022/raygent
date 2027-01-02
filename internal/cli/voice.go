package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/localcli"
	"github.com/apv022/raygent/internal/voice"
	"github.com/apv022/raygent/internal/voice/phonon"
)

// Use the running app's selected runner and device settings, even over
// SSH. An explicit config directory selects an isolated standalone setup.
func speechEndpoint(ctx context.Context, g globals) (func(context.Context, voice.Request) (voice.Result, error), error) {
	if g.paths.ConfigDir == "" && os.Getenv("RAYGENT_CONFIG_DIR") == "" {
		call, err := localcli.ConnectVoice(ctx)
		if err != nil || call != nil {
			return call, err
		}
	}
	p, err := config.ResolvePaths(g.paths)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, q voice.Request) (voice.Result, error) {
		if q.Op == "select" {
			q.Op = "validate"
		}
		out, err := voice.Local(ctx, q)
		if err != nil || !out.Ready || out.Error != "" {
			return out, err
		}
		switch q.Op {
		case "status":
			out.Selection, err = phonon.Selected(out.Packs, phonon.Load(p.ConfigDir))
		case "validate":
			if out.Playback != voice.Playback || out.Selection != q.Selection {
				return voice.Result{}, phonon.ErrSelection
			}
			if err = ctx.Err(); err == nil {
				err = phonon.Save(p.ConfigDir, q.Selection)
			}
		}
		return out, err
	}, nil
}

func cmdVoice(ctx context.Context, g globals, args []string, env Env) error {
	if len(args) == 0 || !(args[0] == "list" && len(args) == 1 ||
		args[0] == "set" && (len(args) == 2 || len(args) == 3) ||
		args[0] == "sample" && len(args) == 2 && voice.ValidText(args[1])) {
		return usageError{"usage: raygent voice list | set [MODEL] VOICE | sample TEXT"}
	}
	call, err := speechEndpoint(ctx, g)
	if err != nil {
		return err
	}
	st, err := call(ctx, voice.Request{Op: "status"})
	if err != nil {
		return err
	}
	if st.Error != "" {
		return errors.New(st.Error)
	}
	if !st.Ready || st.Playback != voice.Playback || !st.Selection.Known() {
		return errors.New("Phonon is unavailable on the selected runner")
	}
	active := st.Selection
	if args[0] == "sample" {
		_, err := call(ctx, voice.Request{Op: "speak", Text: args[1], Selection: active, Binding: st.Binding,
			PCM: func(b []byte) error {
				n, err := env.Stdout.Write(b)
				if n < len(b) && err == nil {
					return io.ErrShortWrite
				}
				return err
			}})
		return err
	}
	if args[0] == "list" {
		for _, pack := range st.Packs {
			fmt.Fprintf(env.Stdout, "Phonon %s (%s, %s)\n", pack.ID, pack.Language, pack.License)
			for _, v := range pack.Voices {
				flag := " "
				if active.Model == pack.ID && active.Voice == v.ID {
					flag = "*"
				}
				fmt.Fprintf(env.Stdout, "%s %s  %-10s %s\n", flag, v.ID, v.Locale, v.Name)
			}
		}
		return nil
	}
	model := phonon.English
	if len(args) == 3 {
		model = args[1]
	}
	name := args[len(args)-1]
	var matches []phonon.Preset
	for _, pack := range st.Packs {
		if pack.ID != model {
			continue
		}
		for _, v := range pack.Voices {
			if v.ID == name || strings.EqualFold(v.Name, name) {
				matches = append(matches, v)
			}
		}
	}
	if len(matches) == 0 {
		return phonon.ErrSelection
	}
	if len(matches) != 1 {
		return errors.New("More than one voice has this name. Use the catalog ID from raygent voice list.")
	}
	v := matches[0]
	next := phonon.Selection{Model: model, Voice: v.ID}
	out, err := call(ctx, voice.Request{Op: "select", Selection: next, Binding: st.Binding})
	if err != nil {
		return err
	}
	if out.Error != "" {
		return errors.New(out.Error)
	}
	if !out.Ready || out.Selection != next || out.Binding != st.Binding {
		return phonon.ErrSelection
	}
	fmt.Fprintf(env.Stdout, "Phonon %s · %s (%s)\n", model, v.Name, v.Locale)
	return nil
}
