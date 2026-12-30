package core

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/llm"
)

// Only an explicitly selected local chat can consume an image. The context
// does not cross the runner protocol. Keep pixels off durable session types.
type pictureKey struct{}
type picture struct{ url, scope string }

func WithPicture(ctx context.Context, url string) context.Context {
	return context.WithValue(ctx, pictureKey{}, url)
}
func HasPicture(ctx context.Context) bool { return ctx.Value(pictureKey{}) != nil }

type visionClient interface{ PictureScope(string) string }

func pictureScope(m Model) string {
	if c, ok := m.Client.(visionClient); ok {
		return c.PictureScope(m.Name)
	}
	return ""
}

func (a *Agent) picture(ctx context.Context, mode Mode, override string) (*picture, error) {
	url, ok := ctx.Value(pictureKey{}).(string)
	if !ok {
		return nil, nil
	}
	if mode != ModeChat || url == "" {
		return nil, errors.New("pictures require Chat")
	}
	m, err := a.models(config.RoleMain)
	if err != nil {
		return nil, err
	}
	if override != "" {
		m.Name = override
	}
	scope := pictureScope(m)
	supported := llm.VisionModel(m.Name)
	// A configured compatible endpoint can advertise its own model IDs.
	// Only metadata travels during capability lookup, never the image.
	if scope != "" && a.modelMenu != nil {
		lookup, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		choices, err := a.modelMenu(lookup)
		if err == nil {
			for _, choice := range choices {
				if choice.ID == m.Name && choice.InputModalities != nil {
					supported = slices.Contains(choice.InputModalities, "image")
					break
				}
			}
		}
	}
	if scope == "" || !supported {
		return nil, errors.New("this model does not have verified image support. Choose a vision model or remove the picture")
	}
	return &picture{url, scope}, nil
}

func (a *Agent) LocalPictures() bool { return true }
