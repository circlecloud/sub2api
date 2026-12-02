//go:build slow

package service

import (
	"fmt"
	"strings"
	"testing"
)

func TestSlowAccountTestCompleteHTTPErrorBodies(t *testing.T) {
	for _, excel := range []bool{false, true} {
		t.Run(fmt.Sprintf("long text/excel=%t", excel), func(t *testing.T) {
			body := "  first line\n\t" + strings.Repeat("界", (1<<20)/3+100) + "\r\nlast line <details> parent-token  "
			runAccountTestCompleteHTTPErrorBody(t, body, excel)
		})
	}
}

func TestSlowAccountTestCompleteStreamErrorBodies(t *testing.T) {
	for _, tc := range []struct{ name, payload, event string }{
		{"long JSON", `{"type":"error","custom":{"details":["` + strings.Repeat("x", (1<<20)+100) + `","tail"]},"trace":"last-field"}`, ""},
		{"bridge-size JSON", `{"type":"response.failed","custom":"` + strings.Repeat("x", (8<<20)+100) + `","trace":"last-field"}`, ""},
	} {
		for _, excel := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/excel=%t", tc.name, excel), func(t *testing.T) {
				runAccountTestCompleteStreamErrorBody(t, tc.payload, tc.event, excel)
			})
		}
	}
}
