package service

import "time"

type APIKeyGroupRoute struct {
	APIKeyID              int64
	GroupIDs              []int64
	Groups                []*Group
	UserGroupRPMOverrides map[int64]*int
	CreatedAt             time.Time
	UpdatedAt             time.Time
}
