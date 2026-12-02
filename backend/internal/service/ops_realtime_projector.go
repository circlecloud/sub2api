package service

import (
	"context"
)

type SchedulerSnapshotObserver interface {
	HandleSchedulerOutboxEvent(ctx context.Context, event SchedulerOutboxEvent) error
}
