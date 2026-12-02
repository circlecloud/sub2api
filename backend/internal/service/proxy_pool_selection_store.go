package service

import (
	"context"
	"time"
)

const (
	DefaultProxyPoolSelectionTTL   = 30 * 24 * time.Hour
	proxyPoolSelectionStoreTimeout = 100 * time.Millisecond
	proxyPoolSelectionLogInterval  = time.Minute
)

type ProxyPoolSelection struct {
	PoolID          int64
	MemberID        int64
	TotalSelections int64
	LastSelectedAt  time.Time
	LastTargetURL   string
	LastTargetHost  string
}

type ProxyPoolSelectionStore interface {
	RecordSelection(ctx context.Context, selection ProxyPoolSelection) error
	ListSelections(ctx context.Context, poolID int64) (map[int64]ProxyPoolSelection, error)
	DeleteSelection(ctx context.Context, poolID, memberID int64) error
}
