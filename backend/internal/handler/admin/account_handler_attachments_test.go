package admin

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestAccountRequestImageSize(t *testing.T) {
	var req TestAccountRequest
	require.NoError(t, json.Unmarshal([]byte(`{"image_size":"3000x2000","mode":"image_responses"}`), &req))
	require.Equal(t, "3000x2000", req.ImageSize)
	var legacy TestAccountRequest
	require.NoError(t, json.Unmarshal([]byte(`{}`), &legacy))
	require.Empty(t, legacy.ImageSize)
}

func TestAccountImageSizeRejectsInvalidRequest(t *testing.T) {
	for _, size := range []string{"large", "0x1024", "1024x-1"} {
		t.Run(size, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest("POST", "/1/test", strings.NewReader(`{"mode":"image","image_size":"`+size+`"}`))
			c.Params = gin.Params{{Key: "id", Value: "1"}}
			(&AccountHandler{}).Test(c)
			require.Equal(t, 400, recorder.Code)
			require.Contains(t, recorder.Body.String(), "invalid image_size")
		})
	}
}

func TestAccountRequestImageOutput(t *testing.T) {
	var req TestAccountRequest
	require.NoError(t, json.Unmarshal([]byte(`{"quality":"max","output_format":"webp"}`), &req))
	require.Equal(t, "max", req.Quality)
	require.Equal(t, "webp", req.OutputFormat)
	var legacy TestAccountRequest
	require.NoError(t, json.Unmarshal([]byte(`{}`), &legacy))
	require.Empty(t, legacy.Quality)
	require.Empty(t, legacy.OutputFormat)
	for _, body := range []string{`{"quality":"ultra"}`, `{"output_format":"jpg"}`, `{"quality":42}`, `{"output_format":false}`} {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest("POST", "/1/test", strings.NewReader(body))
		c.Params = gin.Params{{Key: "id", Value: "1"}}
		(&AccountHandler{}).Test(c)
		require.Equal(t, 400, recorder.Code)
	}
}

func TestAccountRequestAttachmentFields(t *testing.T) {
	var req TestAccountRequest
	require.NoError(t, json.Unmarshal([]byte(`{"image_data_url":"legacy","image_data_urls":["first","second"],"text_files":[{"filename":"资料.md","file_data":"data:text/plain;base64,YQ=="}]}`), &req))
	require.Equal(t, "legacy", req.ImageDataURL)
	require.Equal(t, []string{"first", "second"}, req.ImageDataURLs)
	require.Len(t, req.TextFiles, 1)
	require.Equal(t, "资料.md", req.TextFiles[0].Filename)
	require.Equal(t, "data:text/plain;base64,YQ==", req.TextFiles[0].FileData)
	var legacy TestAccountRequest
	require.NoError(t, json.Unmarshal([]byte(`{"image_data_url":"legacy"}`), &legacy))
	require.Equal(t, "legacy", legacy.ImageDataURL)
	require.Empty(t, legacy.ImageDataURLs)
	require.Empty(t, legacy.TextFiles)
}
