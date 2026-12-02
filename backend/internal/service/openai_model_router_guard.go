package service

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"mime/multipart"
	"net/http"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// IsModelRouterBlocked identifies a terminal policy failure across wrapping layers.
func IsModelRouterBlocked(err error) bool {
	var blocked *ModelRouterBlockedError
	return errors.As(err, &blocked)
}

func checkOpenAIModelRouterPayload(snapshot *ModelRouterBlockSnapshot, model string, payload []byte, event bool, requestID string) error {
	if snapshot == nil || len(snapshot.pairs) == 0 {
		return nil
	}
	if event {
		switch gjson.GetBytes(payload, "type").String() {
		case "response.created", "response.in_progress", "response.queued", "response.completed", "response.done", "response.failed", "response.incomplete", "response.cancelled":
		default:
			return nil
		}
	}
	raw, ok := ExtractOpenAIRawResponseModel(payload, event)
	if !ok {
		return nil
	}
	id := gjson.GetBytes(payload, "id").String()
	if event {
		id = gjson.GetBytes(payload, "response.id").String()
	}
	return snapshot.Check(model, raw, requestID, id)
}

const opsModelRouterBlockedKey = "ops_model_router_blocked"

// GetOpenAIModelRouterBlocked exposes only safe failure metadata to the ops logger.
func GetOpenAIModelRouterBlocked(c *gin.Context) *ModelRouterBlockedError {
	value, _ := c.Get(opsModelRouterBlockedKey)
	blocked, _ := value.(*ModelRouterBlockedError)
	return blocked
}

// RecordOpenAIModelRouterBlocked records a failed request without touching account health.
// Call on the forwarding/writer goroutine, never on the HTTP body reader goroutine.
func RecordOpenAIModelRouterBlocked(c *gin.Context, err error, transport string) {
	var blocked *ModelRouterBlockedError
	if c == nil || !errors.As(err, &blocked) {
		return
	}
	if GetOpenAIModelRouterBlocked(c) != nil {
		return
	}
	c.Set(opsModelRouterBlockedKey, blocked)
	setOpsUpstreamError(c, http.StatusBadGateway, blocked.Error(), "")
	accountID, _ := c.Get("ops_account_id")
	slog.Warn("OpenAI model router blocked", "account_id", accountID, "request_id", blocked.RequestID, "response_id", blocked.ResponseID, "request_model", blocked.RequestModel, "response_model", blocked.ResponseModel, "type", ModelRouterBlockedErrorType, "code", ModelRouterBlockedErrorCode, "transport", transport, "committed", c.Writer != nil && c.Writer.Written())
}

// The guard releases only complete, checked events. It buffers one bounded SSE
// event, never the entire stream; JSON retains the existing response size limit.
// No downstream writes occur on its reader goroutine. Confirmed blocks may
// persist the dedicated account/model cooldown before returning the same error.
type openAIModelRouterBody struct {
	source                 io.ReadCloser
	reader                 *bufio.Reader
	snapshot               *ModelRouterBlockSnapshot
	model, requestID       string
	responses              bool
	maxBytes               int64
	initialized, streaming bool
	pending                []byte
	terminal               error
	cancel                 context.CancelFunc
	closeOnce              sync.Once
	closeErr               error
	onBlocked              func(error)
}

func (b *openAIModelRouterBody) Close() error {
	b.closeOnce.Do(func() {
		if b.cancel != nil {
			b.cancel()
		}
		b.closeErr = b.source.Close()
	})
	return b.closeErr
}

func (b *openAIModelRouterBody) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for len(b.pending) == 0 {
		if b.terminal != nil {
			return 0, b.terminal
		}
		if !b.initialized {
			b.initialized = true
			// Sniff the first non-whitespace byte as well as Content-Type: compatible
			// upstreams sometimes return SSE with a JSON or missing content type.
			for {
				prefix, err := b.reader.Peek(1)
				if err != nil {
					b.terminal = err
					return 0, err
				}
				if !bytes.ContainsAny(prefix, " \t\r\n") {
					break
				}
				c, _ := b.reader.ReadByte()
				b.pending = append(b.pending, c)
				if int64(len(b.pending)) > b.maxBytes {
					b.terminal = ErrUpstreamResponseBodyTooLarge
					return 0, b.terminal
				}
			}
			prefix, _ := b.reader.Peek(1)
			b.streaming = (b.streaming || prefix[0] == ':' || prefix[0] == 'd' || prefix[0] == 'e' || prefix[0] == 'i' || prefix[0] == 'r') && prefix[0] != '{' && prefix[0] != '['
			if !b.streaming {
				data, err := readUpstreamResponseBodyLimited(b.reader, b.maxBytes-int64(len(b.pending)))
				if err == nil {
					err = checkOpenAIModelRouterPayload(b.snapshot, b.model, data, false, b.requestID)
					if err != nil && b.onBlocked != nil {
						b.onBlocked(err)
					}
				}
				if err != nil {
					b.pending = nil
					b.terminal = err
					_ = b.Close()
					return 0, err
				}
				b.pending = append(b.pending, data...)
				b.terminal = io.EOF
				break
			}
			// Leading whitespace is safe framing and is retained in the first event.
		}
		frame := b.pending
		b.pending = nil
		var data []byte
		var eventType string
		for {
			var line []byte
			var err error
			for {
				var part []byte
				part, err = b.reader.ReadSlice('\n')
				line = append(line, part...)
				if int64(len(frame)+len(line)) > b.maxBytes {
					b.terminal = ErrUpstreamResponseBodyTooLarge
					_ = b.Close()
					return 0, b.terminal
				}
				if err != bufio.ErrBufferFull {
					break
				}
			}
			frame = append(frame, line...)
			text := bytes.TrimSuffix(bytes.TrimSuffix(line, []byte{'\n'}), []byte{'\r'})
			if bytes.HasPrefix(text, []byte("event:")) {
				eventType = strings.TrimPrefix(string(text[6:]), " ")
			}
			if bytes.HasPrefix(text, []byte("data:")) {
				value := text[5:]
				if len(value) > 0 && value[0] == ' ' {
					value = value[1:]
				}
				if len(data) > 0 {
					data = append(data, '\n')
				}
				data = append(data, value...)
			}
			if len(text) == 0 || err != nil {
				if len(data) > 0 {
					checkData := data
					if b.responses && eventType != "" {
						checkData = []byte(openAICompatPayloadWithEventType(string(data), eventType))
					}
					checkErr := checkOpenAIModelRouterPayload(b.snapshot, b.model, checkData, b.responses, b.requestID)
					if checkErr != nil {
						if b.onBlocked != nil {
							b.onBlocked(checkErr)
						}
						b.terminal = checkErr
						_ = b.Close()
						return 0, checkErr
					}
				}
				b.pending = frame
				if err != nil {
					b.terminal = err
				}
				break
			}
		}
	}
	n := copy(p, b.pending)
	b.pending = b.pending[n:]
	return n, nil
}

func openAIOutboundRequestModel(req *http.Request) string {
	if req == nil || req.GetBody == nil {
		return ""
	}
	body, err := req.GetBody()
	if err != nil {
		return ""
	}
	defer body.Close()
	media, params, _ := mime.ParseMediaType(req.Header.Get("Content-Type"))
	if media == "multipart/form-data" {
		r := multipart.NewReader(body, params["boundary"])
		for {
			part, err := r.NextPart()
			if err != nil {
				return ""
			}
			if part.FormName() == "model" {
				v, _ := io.ReadAll(io.LimitReader(part, 257))
				return string(v)
			}
			_ = part.Close()
		}
	}
	var payload struct {
		Model string `json:"model"`
	}
	if json.NewDecoder(body).Decode(&payload) != nil {
		return ""
	}
	return payload.Model
}

func (s *OpenAIGatewayService) guardOpenAIModelRouterResponse(req *http.Request, resp *http.Response, account *Account, snapshot *ModelRouterBlockSnapshot, model string) {
	if account == nil || account.Platform != PlatformOpenAI || resp == nil || resp.Body == nil || resp.StatusCode >= 400 || snapshot == nil || len(snapshot.pairs) == 0 {
		return
	}
	responses := strings.Contains(req.URL.Path, "/responses")
	resp.Body = &openAIModelRouterBody{source: resp.Body, reader: bufio.NewReader(resp.Body), snapshot: snapshot, model: model, onBlocked: s.newModelRouterBlockCooldown(req.Context(), account, snapshot, model), requestID: resp.Header.Get("x-request-id"), responses: responses, maxBytes: resolveUpstreamResponseReadLimit(s.cfg), streaming: isEventStreamResponse(resp.Header)}
}
