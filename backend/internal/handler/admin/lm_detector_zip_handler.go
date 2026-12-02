package admin

import (
	"mime"
	"net/http"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

const lmZIPMaxBytes int64 = 128 << 20

func (h *LMDetectorBankHandler) importReferenceZIP(c *gin.Context) {
	if c.Request.URL.RawQuery != "" {
		response.Error(c, http.StatusBadRequest, "Reference package import does not accept parameters")
		return
	}
	contentType, _, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
	if err != nil || contentType != "multipart/form-data" {
		response.Error(c, http.StatusUnsupportedMediaType, "Reference package import requires a ZIP file")
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, lmZIPMaxBytes+(1<<20))
	if err = c.Request.ParseMultipartForm(8 << 20); err != nil {
		response.Error(c, http.StatusRequestEntityTooLarge, "Reference ZIP exceeds the 128 MiB limit or is invalid")
		return
	}
	defer c.Request.MultipartForm.RemoveAll()
	if len(c.Request.MultipartForm.File) != 1 || len(c.Request.MultipartForm.File["file"]) != 1 || len(c.Request.MultipartForm.Value) != 0 {
		response.Error(c, http.StatusBadRequest, "Reference package import expects one file")
		return
	}
	file := c.Request.MultipartForm.File["file"][0]
	if file.Size <= 0 || file.Size > lmZIPMaxBytes {
		response.Error(c, http.StatusRequestEntityTooLarge, "Reference ZIP exceeds the 128 MiB limit")
		return
	}
	reader, err := file.Open()
	if err != nil {
		response.Error(c, http.StatusBadRequest, "Could not read reference ZIP")
		return
	}
	defer reader.Close()
	status, err := h.settings.UpdateLMDetectorBank(c.Request.Context(), reader, file.Size)
	if err != nil {
		bankError(c, http.StatusBadRequest, service.LMDetectorBankErrorCode(err))
		return
	}
	response.Success(c, publicBankStatus(status))
}
