package appcore

import (
	"context"
	"errors"
	"time"

	"github.com/apv022/raygent/internal/cli"
	"github.com/apv022/raygent/internal/learn"
	"github.com/apv022/raygent/internal/remote"
	"github.com/apv022/sol/sdk/go/sol"
)

// Resolve memory independently of an explicit execution override. Device
// changes and failed discovery must never redirect a pending edit.
func (h *hotCore) memoryOwner(ctx context.Context) (sol.Device, *remote.Client, error) {
	if h.sol == nil {
		return sol.Device{}, nil, errors.New("Sol unavailable")
	}
	me, err := h.sol.API().WhoAmI(ctx)
	if err != nil {
		return sol.Device{}, nil, err
	}
	d, err := cli.Anchor(ctx, h.sol)
	if err != nil {
		return sol.Device{}, nil, err
	}
	if d.ID != "" {
		if !d.Online {
			return d, nil, errors.New("Anchor offline")
		}
		return d, remote.NewClient(remote.Dialer(h.sol.API(), me.Person.ID, d.ID), d.Name), nil
	}
	if c, ok := h.cur().(*remote.Client); ok && !me.Device.Anchor {
		st := cli.LoadSettings(h.paths)
		if st.Host == "" {
			return sol.Device{}, nil, errors.New("runner changed")
		}
		return sol.Device{ID: st.Host, Name: st.HostName}, c, nil
	}
	if h.learner() == nil {
		return sol.Device{}, nil, errNoModel
	}
	return me.Device, nil, nil
}

func (h *hotCore) MemoryView(ctx context.Context) (map[string]any, error) {
	if h.sol == nil {
		sk, ms := h.List()
		return map[string]any{"skills": append([]learn.Skill{}, sk...), "memories": append([]learn.Memory{}, ms...)}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	d, client, err := h.memoryOwner(ctx)
	if err != nil {
		return nil, err
	}
	skills := []learn.Skill{}
	memories := []learn.Memory{}
	if client != nil {
		idx, err := client.Index(ctx)
		if err != nil {
			return nil, err
		}
		for _, s := range idx.Skills {
			skills = append(skills, learn.Skill{Name: s.Name, State: "active", Description: s.Description})
		}
		memories = append(memories, idx.Memories...)
	} else {
		b := h.learner()
		if b == nil {
			return nil, errNoModel
		}
		sk, ms := b.Learner.List()
		skills = append(skills, sk...)
		memories = append(memories, ms...)
	}
	return map[string]any{"skills": skills, "memories": memories, "memory_device": d.ID, "memory_name": d.Name, "shared": client != nil}, nil
}

func (h *hotCore) CorrectMemory(ctx context.Context, c learn.Correction) bool {
	h.settingsMu.Lock()
	defer h.settingsMu.Unlock()
	d, client, err := h.memoryOwner(ctx)
	if err != nil || c.Device == "" || c.Device != d.ID || learn.Sensitive(c.Name+" "+c.Before+" "+c.After) {
		return false
	}
	if client != nil {
		return client.CorrectMemory(ctx, c) == nil
	}
	b := h.learner()
	return b != nil && b.Learner.Correct(c) == nil
}

func (h *hotCore) ReceiveCorrection(ctx context.Context, caller sol.Caller, c learn.Correction) bool {
	if !h.AllowModel(ctx, caller, c.Device) {
		return false
	}
	return h.CorrectMemory(ctx, c)
}
