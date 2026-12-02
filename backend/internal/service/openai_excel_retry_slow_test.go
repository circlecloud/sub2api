//go:build slow

package service

import (
	"fmt"
	"testing"
)

func TestSlowExcelRetryExhaustionPublicOutputs(t *testing.T) {
	for _, ingress := range []string{"responses", "chat", "messages"} {
		for _, stream := range []bool{false, true} {
			for _, mode := range []string{"http", "sse", "failed", "http_sse", "sse_http", "unmatched", "disabled", "success", "final_unmatched"} {
				t.Run(fmt.Sprintf("%s/%t/%s", ingress, stream, mode), func(t *testing.T) {
					excelTestRetryExhaustionPublicOutputs(t, ingress, stream, mode)
				})
			}
		}
	}
}

func TestSlowExcelRetryImageRecoverySharedBudget(t *testing.T) {
	for _, status := range []int{400, 422} {
		for _, prelude := range []string{"http", "sse"} {
			for _, budget := range []string{"[1]", "[1,1]", "[1,1,1]"} {
				t.Run(fmt.Sprintf("%d/%s/%s", status, prelude, budget), func(t *testing.T) {
					excelTestRetryImageRecoverySharedBudget(t, status, prelude, budget)
				})
			}
		}
	}
}
