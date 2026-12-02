package admin

import (

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type bulkIdentityAdminStub struct {
	*stubAdminService
	accounts []*service.Account
	ids      []int64
}
