package exceldashboard

import (
	"bufio"
	"compress/gzip"
	"compress/zlib"
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/gin-gonic/gin"
	"github.com/klauspost/compress/zstd"
)

const maxRequestDisplayZstdWindow = 8 << 20

// These slots are independent of the gateway's request body budget and cover
// the full lifetime of each preview or attachment response.
var requestDisplaySlots = make(chan struct{}, 2)

var (
	errRequestDisplayLimit      = errors.New("Excel request body exceeds the preview limit")
	errRequestDisplayIncomplete = errors.New("Excel request body is incomplete")
	errRequestDisplayEncoding   = errors.New("Excel request body encoding is unsupported")
	errRequestDisplayDecode     = errors.New("could not decode Excel request body")
)

func (s *Store) requestDisplayHTTP(c *gin.Context) {
	kind := c.Param("kind")
	if kind != ClientRequest && kind != UpstreamRequest {
		response.NotFound(c, "Excel request body not found")
		return
	}
	attempt, err := strconv.Atoi(c.DefaultQuery("attempt", "0"))
	if err != nil || attempt < 0 {
		response.BadRequest(c, "invalid Excel request attempt")
		return
	}
	attachmentID := c.Param("attachment")
	if attachmentID != "" {
		id, err := strconv.ParseUint(attachmentID, 10, 64)
		if err != nil || id == 0 || strconv.FormatUint(id, 10) != attachmentID {
			response.NotFound(c, "Excel request attachment not found")
			return
		}
	}

	ctx := c.Request.Context()
	select {
	case requestDisplaySlots <- struct{}{}:
		defer func() { <-requestDisplaySlots }()
	case <-ctx.Done():
		return
	}
	if ctx.Err() != nil {
		return
	}
	body, stream, err := s.OpenBody(ctx, c.Param("id"), kind, attempt)
	if err != nil {
		switch {
		case ctx.Err() != nil:
			return
		case errors.Is(err, ErrNotFound):
			response.NotFound(c, "Excel request body not found")
		default:
			response.InternalError(c, "could not open Excel request body")
		}
		return
	}
	defer stream.Close()

	source, err := readRequestDisplayBody(ctx, body, stream)
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		if errors.Is(err, errRequestDisplayLimit) {
			response.Error(c, http.StatusRequestEntityTooLarge, errRequestDisplayLimit.Error())
		} else {
			response.Error(c, http.StatusUnprocessableEntity, err.Error())
		}
		return
	}
	display, attachment, err := parseRequestDisplay(ctx, source, attachmentID)
	if ctx.Err() != nil {
		return
	}
	switch {
	case errors.Is(err, ErrNotFound):
		response.NotFound(c, "Excel request attachment not found")
	case errors.Is(err, errRequestDisplayLimit):
		response.Error(c, http.StatusRequestEntityTooLarge, errRequestDisplayLimit.Error())
	case err != nil:
		response.Error(c, http.StatusUnprocessableEntity, "Excel request body cannot be shown as JSON")
	case attachmentID == "":
		response.Success(c, display)
	default:
		for _, item := range display.Attachments {
			if item.ID == attachmentID && item.Status == "ready" {
				writeRequestDisplayAttachment(c, item.Filename, attachmentID, attachment)
				return
			}
		}
		response.NotFound(c, "Excel request attachment not found")
	}
}

// Apply the same encodings as httputil's ingress reader, with independent
// limits on both the archived bytes and the decoder output.
func readRequestDisplayBody(ctx context.Context, body Body, stream io.Reader) ([]byte, error) {
	if body.State != StateComplete || body.StoredSize < 0 || body.StoredSize != body.Size {
		return nil, errRequestDisplayIncomplete
	}
	if body.StoredSize > maxRequestDisplayInputBytes {
		return nil, errRequestDisplayLimit
	}
	wire := &io.LimitedReader{R: requestDisplayTokenReader{ctx, stream}, N: maxRequestDisplayInputBytes + 1}
	raw := bufio.NewReader(wire)
	var reader io.Reader = raw
	switch strings.ToLower(strings.TrimSpace(body.ContentEncoding)) {
	case "", "identity":
	case "gzip", "x-gzip":
		decoder, err := gzip.NewReader(raw)
		if err != nil {
			return nil, errRequestDisplayDecode
		}
		defer decoder.Close()
		reader = decoder
	case "deflate":
		decoder, err := zlib.NewReader(raw)
		if err != nil {
			return nil, errRequestDisplayDecode
		}
		defer decoder.Close()
		reader = decoder
	case "zstd":
		decoder, err := zstd.NewReader(raw,
			zstd.WithDecoderConcurrency(1),
			zstd.WithDecoderMaxWindow(maxRequestDisplayZstdWindow),
			zstd.WithDecoderMaxMemory(maxRequestDisplayInputBytes))
		if err != nil {
			return nil, errRequestDisplayDecode
		}
		defer decoder.Close()
		reader = decoder
	default:
		return nil, errRequestDisplayEncoding
	}

	source, err := io.ReadAll(io.LimitReader(requestDisplayTokenReader{ctx, reader}, maxRequestDisplayInputBytes+1))
	if len(source) > maxRequestDisplayInputBytes || wire.N == 0 ||
		errors.Is(err, zstd.ErrWindowSizeExceeded) || errors.Is(err, zstd.ErrDecoderSizeExceeded) {
		return nil, errRequestDisplayLimit
	}
	if err != nil {
		return nil, errRequestDisplayDecode
	}
	if _, err := raw.Peek(1); err != io.EOF || maxRequestDisplayInputBytes+1-wire.N != body.StoredSize {
		return nil, errRequestDisplayIncomplete
	}
	return source, nil
}

func writeRequestDisplayAttachment(c *gin.Context, filename, id string, data []byte) {
	filename = requestDisplayFilename(safeRequestDisplayFilename(filename), id, "")
	contentType := requestDisplayRasterMediaType(data)
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	c.Header("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filename}))
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Length", strconv.Itoa(len(data)))
	c.Data(http.StatusOK, contentType, data)
}

func requestDisplayRasterMediaType(data []byte) string {
	contentType := http.DetectContentType(data)
	switch contentType {
	case "image/png", "image/jpeg", "image/gif", "image/webp", "image/bmp", "image/x-icon":
		return contentType
	default:
		return ""
	}
}
