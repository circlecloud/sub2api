//go:build slow

package service

import (
	"strings"
	"testing"
)

func TestSlowOpenAITextRenderBudgets(t *testing.T) {
	runOpenAITextRenderPageBudget(t, strings.Repeat("a\n", openAITextLinesPerPage*4-1), 12, 4)
}
