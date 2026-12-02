//go:build unit && slow

package service

import (
	"strings"
	"testing"
)

func TestSlowImageTextRouteMatrix(t *testing.T) {
	runImageTextRouteMatrix(t, []imageTextRouteFormat{
		{"brief.json", "application/json", `{"颜色":"蓝色"}`},
		{"brief.md", "text/markdown", "# 蓝色海报"},
		{"brief.txt", "text/plain", "绘制蓝色海报"},
		{"brief.yaml", "application/yaml", "color: blue"},
		{"brief.yml", "application/x-yaml", "color: blue"},
	})
}

func TestSlowSeedreamTextReferenceResponsesForwardAndRetry(t *testing.T) {
	// Preserve the complete two-page text, including the distinct final line.
	text := strings.Repeat("商品材料说明，颜色为蓝色，使用完整附件内容。\n", 42) + "最后一行必须保留"
	runSeedreamTextReferenceResponsesForwardAndRetry(t, text, 2, []bool{false, true})
}

func TestSlowImageTextMultipartRouteMatrix(t *testing.T) {
	runImageTextMultipartRouteMatrix(t, []openAIImagesMultipartTestFile{
		{fieldName: "file[]", fileName: "brief.json", contentType: "application/json", data: []byte(`{"颜色":"蓝色"}`)},
		{fieldName: "file[]", fileName: "brief.md", contentType: "text/markdown", data: []byte("# 海报资料")},
		{fieldName: "file[]", fileName: "brief.txt", contentType: "text/plain", data: []byte("中文说明")},
	})
}
