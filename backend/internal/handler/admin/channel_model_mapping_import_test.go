package admin

import (

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)


func parseTestGroupFilter(raw string) map[int64]struct{} {
	out := map[int64]struct{}{}
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		id, err := strconv.ParseInt(part, 10, 64)
		if err == nil && id > 0 {
			out[id] = struct{}{}
		}
	}
	return out
}

func testAccountInAnyGroup(account service.Account, groupSet map[int64]struct{}) bool {
	for _, groupID := range account.GroupIDs {
		if _, ok := groupSet[groupID]; ok {
			return true
		}
	}
	return false
}
