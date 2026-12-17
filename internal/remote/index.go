package remote

import (
	"context"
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
