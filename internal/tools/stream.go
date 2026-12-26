package tools

import "context"

type outputKey struct{}

// WithOutput gives a running tool a sink for live output. The sink is safe for concurrent use,
// may drop pieces when clients lag and is only for display: the Result stays authoritative.
func WithOutput(ctx context.Context, sink func(chunk string)) context.Context {
	return context.WithValue(ctx, outputKey{}, sink)
}

// Output returns the live output sink, never nil.
func Output(ctx context.Context) func(string) {
	if f, ok := ctx.Value(outputKey{}).(func(string)); ok && f != nil {
		return f
	}
	return func(string) {}
}
