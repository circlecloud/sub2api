//go:build slow

package service

import (
	"fmt"
	"testing"
)

func TestSlowExcelFirstByteSelectedRetry(t *testing.T) {
	for _, ingress := range []string{"responses", "chat", "messages"} {
		for _, stream := range []bool{false, true} {
			for _, outcome := range []string{"success", "empty", "http_error", "transport_error"} {
				t.Run(fmt.Sprintf("%s/stream=%v/%s", ingress, stream, outcome), func(t *testing.T) {
					excelTestFirstByteSelectedRetry(t, ingress, stream, outcome)
				})
			}
		}
	}
}
