package service

import "context"

type queueNotifierContextKey struct{}

const (
	QueueUpdateReasonWaiting  = "waiting"
	QueueUpdateReasonHead     = "head"
	QueueUpdateReasonGate     = "start_interval"
	QueueUpdateReasonBusy     = "busy"
	QueueUpdateReasonAcquired = "acquired"
)

// QueueUpdate is a transport-agnostic queue progress notification.
type QueueUpdate struct {
	PositionAhead int
	QueueLength   int
	Reason        string
}

// QueueNotifier receives queue progress updates from service-layer limiters.
type QueueNotifier func(context.Context, QueueUpdate)

func WithQueueNotifier(ctx context.Context, notifier QueueNotifier) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if notifier == nil {
		return ctx
	}
	return context.WithValue(ctx, queueNotifierContextKey{}, notifier)
}

func QueueNotifierFromContext(ctx context.Context) QueueNotifier {
	if ctx == nil {
		return nil
	}
	notifier, _ := ctx.Value(queueNotifierContextKey{}).(QueueNotifier)
	return notifier
}

func NotifyQueueUpdate(ctx context.Context, update QueueUpdate) bool {
	notifier := QueueNotifierFromContext(ctx)
	if notifier == nil {
		return false
	}
	notifier(ctx, update)
	return true
}
