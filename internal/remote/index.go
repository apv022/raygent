package remote

import (
	"context"
	"errors"
	"time"

	"github.com/apv022/raygent/internal/learn"
	"github.com/apv022/sol/sdk/go/sol"
)

type indexHost interface {
	SharedIndex(context.Context, sol.Caller) (learn.Index, error)
}

func (c *Client) Index(ctx context.Context) (learn.Index, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var idx learn.Index
	err := c.call(ctx, request{M: "shared-index"}, &idx)
	return idx, err
}

type correctionHost interface {
	ReceiveCorrection(context.Context, sol.Caller, learn.Correction) bool
}

func (c *Client) CorrectMemory(ctx context.Context, in learn.Correction) error {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	var accepted bool
	if err := c.call(ctx, request{M: "memory-correct", Correction: &in}, &accepted); err != nil {
		return err
	}
	if !accepted {
		return errors.New("memory correction refused")
	}
	return nil
}
