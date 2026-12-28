package llm

import (
	"context"
	"iter"
)

// purposeKey tags a context with the reason a model call is being made
// (main, compaction, handoff, fork, test, ...). Callers that record per-call
// usage can read it with PurposeFrom; it never changes wire behaviour.
type purposeKey struct{}

// WithPurpose returns a context carrying the given call purpose tag.
func WithPurpose(ctx context.Context, purpose string) context.Context {
	if purpose == "" {
		return ctx
	}
	return context.WithValue(ctx, purposeKey{}, purpose)
}

// PurposeFrom returns the purpose tag stored in ctx, or "".
func PurposeFrom(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if v, ok := ctx.Value(purposeKey{}).(string); ok {
		return v
	}
	return ""
}

// TagProvider wraps p so every Stream call carries the purpose tag in its
// context. When p is nil it returns nil.
func TagProvider(p Provider, purpose string) Provider {
	if p == nil {
		return nil
	}
	return &purposeProvider{inner: p, purpose: purpose}
}

type purposeProvider struct {
	inner   Provider
	purpose string
}

func (t *purposeProvider) Stream(ctx context.Context, req Request) iter.Seq2[StreamEvent, error] {
	return t.inner.Stream(WithPurpose(ctx, t.purpose), req)
}
