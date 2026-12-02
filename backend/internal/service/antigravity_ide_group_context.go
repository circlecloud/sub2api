package service

import "context"

type antigravityIDEGroupContextKey struct{}
type antigravityIDEGroupContext struct{ groupID *int64 }

// WithAntigravityIDEGroupID records the group actually used for account admission.
func WithAntigravityIDEGroupID(ctx context.Context, groupID *int64) context.Context {
	var snapshot *int64
	if groupID != nil {
		value := *groupID
		snapshot = &value
	}
	return context.WithValue(ctx, antigravityIDEGroupContextKey{}, antigravityIDEGroupContext{groupID: snapshot})
}
func AntigravityIDEGroupIDFromContext(ctx context.Context) (*int64, bool) {
	if ctx == nil {
		return nil, false
	}
	value, ok := ctx.Value(antigravityIDEGroupContextKey{}).(antigravityIDEGroupContext)
	return value.groupID, ok
}
