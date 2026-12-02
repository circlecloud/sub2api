package service

import (
	"strings"

	"github.com/tidwall/gjson"
)

func fireFlyMeaningfulSSEData(data []byte) bool {
	trimmed := strings.TrimSpace(string(data))
	return trimmed != "" && trimmed != "[DONE]" && !strings.HasPrefix(trimmed, ":") &&
		!strings.EqualFold(strings.TrimSpace(gjson.GetBytes(data, "type").String()), "response.created")
}
