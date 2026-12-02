package middleware

import (
	"context"
	"github.com/gin-gonic/gin"
)

func excelDashboardSyntaxContext(c *gin.Context) context.Context {
	ctx := c.Request.Context()
		return ctx
}

