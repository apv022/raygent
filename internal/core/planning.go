package core

import "context"

// Only the runner can attach a planning snapshot to a new Chat. There is
// deliberately no new prompt, grant or session field in the wire protocol.
type planningKey struct{}

func WithPlanning(ctx context.Context, brief string) context.Context {
	return context.WithValue(ctx, planningKey{}, brief)
}
