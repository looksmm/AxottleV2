package agenttasks

import "context"

// Only an in-process Flow request may initiate a change of site ownership.
type flowSiteKey struct{}

func WithFlowSite(ctx context.Context) context.Context {
	return context.WithValue(ctx, flowSiteKey{}, true)
}
func IsFlowSite(ctx context.Context) bool { return ctx.Value(flowSiteKey{}) == true }
