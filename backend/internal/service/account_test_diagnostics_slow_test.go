//go:build slow

package service

import (
	"fmt"
	"testing"
)

func TestSlowAccountTestDiagnosticsHTTP(t *testing.T) {
	for _, status := range []int{400, 401, 429, 500, 599} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			runAccountTestDiagnosticsHTTP(t, status, (2<<20)+123)
		})
	}
}

func TestSlowAccountTestDiagnosticsSharedExcelImage(t *testing.T) {
	for _, downstream := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
		for _, status := range []int{400, 401, 429, 500, 599} {
			t.Run(fmt.Sprintf("%s/%d", downstream, status), func(t *testing.T) {
				runAccountTestDiagnosticsSharedExcelImage(t, downstream, status, (512<<10)+1)
			})
		}
	}
}
