package service

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

const excelTestPNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR4nGP4z8DwHwAFAAH/iZk9HQAAAABJRU5ErkJggg=="

func excelTestImage(seed byte) map[string]any {
	data, _ := base64.StdEncoding.DecodeString(excelTestPNG)
	if seed != 0 {
		data = append(data, seed)
	}
	return map[string]any{"type": "input_image", "image_url": "data:image/png;base64," + base64.StdEncoding.EncodeToString(data), "detail": "high"}
}

func excelTestBody(kind string, images ...map[string]any) map[string]any {
	parts := []any{map[string]any{"type": "input_text", "text": "retain unrelated text"}}
	for _, image := range images {
		parts = append(parts, image)
	}
	item := map[string]any{"type": kind}
	if kind == "function_call_output" {
		item["call_id"] = "call_test"
		item["output"] = parts
	} else {
		item["role"] = "user"
		item["content"] = parts
	}
	return map[string]any{"model": "sol", "metadata": map[string]any{"task_id": "task_test", "turn_id": "turn_test"}, "input": []any{item}}
}

func excelTestParts(body map[string]any) []any {
	item := body["input"].([]any)[0].(map[string]any)
	if item["type"] == "function_call_output" {
		return item["output"].([]any)
	}
	return item["content"].([]any)
}

func excelTestResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func excelTestUploadCounter(calls *atomic.Int32) func(*http.Request) (*http.Response, error) {
	return func(req *http.Request) (*http.Response, error) {
		n := calls.Add(1)
		return excelTestResponse(200, fmt.Sprintf(`{"openai_file_id":"file-test-%d"}`, n)), nil
	}
}

func TestExcelPicturesUploadFirstAndOriginalIdentity(t *testing.T) {
	for _, kind := range []string{"message", "function_call_output", "custom_output"} {
		t.Run(kind, func(t *testing.T) {
			p := newExcelPictures(config.DefaultExcelConfig())
			body := excelTestBody(kind, excelTestImage(0))
			before, err := json.Marshal(body)
			require.NoError(t, err)
			var calls atomic.Int32
			sent, err := p.Rewrite(context.Background(), body, 10, nil, excelTestUploadCounter(&calls), excelPictureOptions{})
			require.NoError(t, err)
			require.True(t, sent.HasPictures())
			require.Empty(t, sent.Degraded)
			require.Contains(t, sent.Uploaded, "file-test-1")
			require.EqualValues(t, 1, calls.Load())
			image := excelTestParts(sent.Body)[1].(map[string]any)
			require.Equal(t, "file-test-1", image["file_id"])
			require.NotContains(t, image, "image_url")
			require.Equal(t, "high", image["detail"])
			require.Equal(t, body["metadata"], sent.Body["metadata"])
			require.Equal(t, excelTestParts(body)[0], excelTestParts(sent.Body)[0])
			opts, retry := p.NextRetry(10, sent, 400, 0, false)
			require.True(t, retry)
			require.NotEmpty(t, opts.OmitReason)
			sent, err = p.Rewrite(context.Background(), body, 10, nil, excelTestUploadCounter(&calls), opts)
			require.NoError(t, err)
			require.False(t, sent.HasPictures())
			require.Len(t, sent.Degraded, 1)
			require.Equal(t, body["metadata"], sent.Body["metadata"])
			after, err := json.Marshal(body)
			require.NoError(t, err)
			require.Equal(t, string(before), string(after), "original identityInput is immutable across every rewrite")
		})
	}
}

func TestExcelPicturesNormalizedIdentity(t *testing.T) {
	parentID := int64(10)
	account := &Account{ID: 11, ParentAccountID: &parentID, UpstreamProtocol: UpstreamProtocolExcel, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"model_mapping": map[string]any{"sol": "gpt-5.6-sol"}}}
	body := excelTestBody("message", excelTestImage(0))
	identityInput := body["input"]
	before, err := json.Marshal(identityInput)
	require.NoError(t, err)
	p := newExcelPictures(config.DefaultExcelConfig())
	var calls atomic.Int32
	opts := excelPictureOptions{}
	var taskID, turnID string
	for attempt, name := range []string{"attachment", "omitted"} {
		t.Run(name, func(t *testing.T) {
			sent, err := p.Rewrite(context.Background(), body, parentID, nil, excelTestUploadCounter(&calls), opts)
			require.NoError(t, err)
			raw, err := json.Marshal(sent.Body)
			require.NoError(t, err)
			normalized, err := normalizeExcelResponsesBody(context.Background(), account, raw, identityInput, false)
			require.NoError(t, err)
			var output map[string]any
			require.NoError(t, json.Unmarshal(normalized, &output))
			metadata := output["metadata"].(map[string]any)
			if attempt == 0 {
				taskID = metadata["task_id"].(string)
				turnID = metadata["turn_id"].(string)
				require.NotEmpty(t, taskID)
				require.NotEmpty(t, turnID)
			} else {
				require.Equal(t, taskID, metadata["task_id"])
				require.Equal(t, turnID, metadata["turn_id"])
			}
			if attempt == 0 {
				var retry bool
				opts, retry = p.NextRetry(parentID, sent, 422, attempt, false)
				require.True(t, retry)
			}
		})
	}
	after, err := json.Marshal(identityInput)
	require.NoError(t, err)
	require.Equal(t, string(before), string(after))
	require.EqualValues(t, 1, calls.Load())
}

func TestExcelPicturesRejectionIsRequestLocal(t *testing.T) {
	for _, status := range []int{http.StatusBadRequest, http.StatusUnprocessableEntity} {
		for _, uploadEnabled := range []bool{false, true} {
			t.Run(fmt.Sprintf("status_%d_upload_%t", status, uploadEnabled), func(t *testing.T) {
				cfg := config.DefaultExcelConfig()
				cfg.AttachmentUploadEnabled = uploadEnabled
				p := newExcelPictures(cfg)
				body := excelTestBody("message", excelTestImage(0))
				var calls atomic.Int32
				upload := excelTestUploadCounter(&calls)
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				sent, err := p.Rewrite(ctx, body, 10, nil, upload, excelPictureOptions{})
				require.NoError(t, err)
				opts, retry := p.NextRetry(10, sent, status, 0, false)
				require.Equal(t, uploadEnabled, retry)
				cancel()
				_, err = p.Rewrite(ctx, body, 10, nil, upload, opts)
				require.ErrorIs(t, err, context.Canceled)
				for _, request := range []struct {
					name   string
					parent int64
					model  string
				}{
					{"other_parent", 20, "sol"},
					{"other_model", 10, "other-model"},
					{"same_parent_new_request", 10, "sol"},
					{"replacement_parent", 30, "sol"},
				} {
					t.Run(request.name, func(t *testing.T) {
						next := excelTestBody("message", excelTestImage(0))
						next["model"] = request.model
						result, err := p.Rewrite(context.Background(), next, request.parent, nil, upload, excelPictureOptions{})
						require.NoError(t, err)
						if uploadEnabled {
							require.True(t, result.HasPictures())
							require.NotContains(t, excelTestParts(result.Body)[1], "image_url")
							require.Empty(t, result.Degraded)
						} else {
							require.False(t, result.HasPictures())
							require.Equal(t, "attachment_upload_disabled", result.Degraded[0].Reason)
							require.Zero(t, calls.Load())
						}
					})
				}
			})
		}
	}
}

func TestExcelPicturesRetryStateCopies(t *testing.T) {
	p := newExcelPictures(config.DefaultExcelConfig())
	body := excelTestBody("message", excelTestImage(0))
	var calls atomic.Int32
	sent, err := p.Rewrite(context.Background(), body, 10, nil, excelTestUploadCounter(&calls), excelPictureOptions{})
	require.NoError(t, err)
	opts, retry := p.NextRetry(10, sent, 422, 0, false)
	require.True(t, retry)
	require.Equal(t, "upstream_rejected_image", opts.OmitReason)
	require.Contains(t, opts.Fresh, "file-test-1")
	delete(opts.Fresh, "file-test-1")
	require.Contains(t, sent.Fresh, "file-test-1", "retry decisions must not mutate the previous attempt")
	opts.Fresh["file-test-1"] = struct{}{}
	retried, err := p.Rewrite(context.Background(), body, 10, nil, excelTestUploadCounter(&calls), opts)
	require.NoError(t, err)
	require.False(t, retried.HasPictures())
	require.Len(t, retried.Degraded, 1)
	require.EqualValues(t, 1, calls.Load())
	delete(opts.Fresh, "file-test-1")
	require.Contains(t, retried.Fresh, "file-test-1", "result owns its retry-state snapshot")
	_, retry = p.NextRetry(10, retried, 400, 1, false)
	require.False(t, retry)
}

func TestExcelPicturesRetryBudgetAndRequestLifetime(t *testing.T) {
	for _, status := range []int{http.StatusBadRequest, http.StatusUnprocessableEntity} {
		for _, limit := range []int{0, 1, 2, 3, 4} {
			t.Run(fmt.Sprintf("status_%d_limit_%d", status, limit), func(t *testing.T) {
				cfg := config.DefaultExcelConfig()
				cfg.PictureRetryLimit = limit
				p := newExcelPictures(cfg)
				body := excelTestBody("message", excelTestImage(0))
				for index, kind := range []string{"custom_output", "function_call_output"} {
					body["input"] = append(body["input"].([]any), excelTestBody(kind, excelTestImage(byte(index+1)))["input"].([]any)...)
				}
				var calls atomic.Int32
				upload := excelTestUploadCounter(&calls)
				opts := excelPictureOptions{}
				for attempt := 0; attempt <= limit; attempt++ {
					sent, err := p.Rewrite(context.Background(), body, 10, nil, upload, opts)
					require.NoError(t, err)
					require.EqualValues(t, 3, calls.Load())
					if attempt == 0 {
						require.Len(t, sent.FileIDs, 3)
						require.Len(t, sent.Uploaded, 3)
						require.Empty(t, sent.Reused)
					} else {
						require.False(t, sent.HasPictures())
						require.Len(t, sent.Degraded, 3)
					}
					_, retryAfterFirstByte := p.NextRetry(10, sent, status, attempt, true)
					require.False(t, retryAfterFirstByte)
					var retry bool
					opts, retry = p.NextRetry(10, sent, status, attempt, false)
					require.Equal(t, attempt == 0 && limit > 0, retry)
					if !retry {
						break
					}
				}
				// A completed retry chain must not change the next request's mode.
				for _, parent := range []int64{10, 20} {
					sent, err := p.Rewrite(context.Background(), body, parent, nil, upload, excelPictureOptions{})
					require.NoError(t, err)
					require.Len(t, sent.FileIDs, 3)
					require.Empty(t, sent.Degraded)
				}
			})
		}
	}
}

func TestExcelPicturesMultimodalBatchReplay(t *testing.T) {
	p := newExcelPictures(config.DefaultExcelConfig())
	body := excelTestBody("function_call_output", excelTestImage(0))
	item := body["input"].([]any)[0].(map[string]any)
	file := map[string]any{"type": "input_file", "file_id": "file-document", "filename": "report.pdf"}
	tail := map[string]any{"type": "input_text", "text": "second batch result"}
	item["output"] = append(item["output"].([]any), file, tail, excelTestImage(1))
	before, err := json.Marshal(body)
	require.NoError(t, err)
	var calls atomic.Int32
	opts := excelPictureOptions{}
	for attempt, mode := range []string{"attachment", "omitted"} {
		sent, err := p.Rewrite(context.Background(), body, 10, nil, excelTestUploadCounter(&calls), opts)
		require.NoError(t, err)
		parts := excelTestParts(sent.Body)
		require.Len(t, parts, 5)
		require.Equal(t, excelTestParts(body)[0], parts[0])
		require.Equal(t, file, parts[2])
		require.Equal(t, tail, parts[3])
		require.Equal(t, item["call_id"], sent.Body["input"].([]any)[0].(map[string]any)["call_id"])
		for index, position := range []int{1, 4} {
			image := parts[position].(map[string]any)
			switch mode {
			case "attachment":
				require.Equal(t, fmt.Sprintf("file-test-%d", index+1), image["file_id"])
				require.Equal(t, "high", image["detail"])
				require.NotContains(t, image, "image_url")
			case "omitted":
				require.Equal(t, "input_text", image["type"])
				require.Contains(t, image["text"], "upstream_rejected_image")
			}
		}
		if attempt == 0 {
			var retry bool
			opts, retry = p.NextRetry(10, sent, 422, attempt, false)
			require.True(t, retry)
		} else {
			require.Len(t, sent.Degraded, 2)
			for _, degradation := range sent.Degraded {
				require.Equal(t, "function_call_output", degradation.Kind)
			}
		}
	}
	after, err := json.Marshal(body)
	require.NoError(t, err)
	require.Equal(t, string(before), string(after))
	require.EqualValues(t, 2, calls.Load())
}

func TestExcelPicturesUploadFirstAcrossItemKinds(t *testing.T) {
	p := newExcelPictures(config.DefaultExcelConfig())
	body := excelTestBody("message", excelTestImage(0))
	for _, kind := range []string{"function_call_output", "custom_output"} {
		body["input"] = append(body["input"].([]any), excelTestBody(kind, excelTestImage(0))["input"].([]any)...)
	}
	var calls atomic.Int32
	sent, err := p.Rewrite(context.Background(), body, 1, nil, excelTestUploadCounter(&calls), excelPictureOptions{})
	require.NoError(t, err)
	require.EqualValues(t, 1, calls.Load())
	require.Len(t, sent.Uploaded, 1)
	require.Empty(t, sent.Degraded)
	for _, item := range sent.Body["input"].([]any) {
		image := excelTestParts(map[string]any{"input": []any{item}})[1].(map[string]any)
		require.Equal(t, "file-test-1", image["file_id"])
		require.NotContains(t, image, "image_url")
	}
}

func TestExcelPicturesParentCacheAndInvalidation(t *testing.T) {
	p := newExcelPictures(config.DefaultExcelConfig())
	body := excelTestBody("message", excelTestImage(0), excelTestImage(0))
	var calls atomic.Int32
	upload := excelTestUploadCounter(&calls)
	for _, tt := range []struct {
		parent int64
		want   int32
		reused bool
	}{{10, 1, false}, {10, 1, true}, {20, 2, false}, {20, 2, true}} {
		sent, err := p.Rewrite(context.Background(), body, tt.parent, nil, upload, excelPictureOptions{})
		require.NoError(t, err)
		require.Equal(t, tt.want, calls.Load())
		require.Equal(t, tt.reused, len(sent.Reused) > 0)
		require.Equal(t, excelTestParts(sent.Body)[1], excelTestParts(sent.Body)[2])
	}
	sent, err := p.Rewrite(context.Background(), body, 10, nil, upload, excelPictureOptions{})
	require.NoError(t, err)
	opts, retry := p.NextRetry(10, sent, 422, 0, false)
	require.True(t, retry)
	require.Empty(t, opts.OmitReason)
	sent, err = p.Rewrite(context.Background(), body, 10, nil, upload, opts)
	require.NoError(t, err)
	require.EqualValues(t, 3, calls.Load())
	require.Contains(t, sent.Uploaded, "file-test-3")
	_, err = p.Rewrite(context.Background(), body, 20, nil, upload, excelPictureOptions{})
	require.NoError(t, err)
	require.EqualValues(t, 3, calls.Load(), "parent 20 cache survives parent 10 invalidation")
}

func TestExcelPicturesCachedRejectionKeepsFreshFilesAndBudget(t *testing.T) {
	for _, status := range []int{http.StatusBadRequest, http.StatusUnprocessableEntity} {
		for _, limit := range []int{0, 1, 2, 3} {
			t.Run(fmt.Sprintf("status_%d_limit_%d", status, limit), func(t *testing.T) {
				cfg := config.DefaultExcelConfig()
				cfg.PictureRetryLimit = limit
				p := newExcelPictures(cfg)
				var calls atomic.Int32
				upload := excelTestUploadCounter(&calls)
				_, err := p.Rewrite(context.Background(), excelTestBody("message", excelTestImage(0)), 10, nil, upload, excelPictureOptions{})
				require.NoError(t, err)
				body := excelTestBody("message", excelTestImage(0), excelTestImage(1))
				sent, err := p.Rewrite(context.Background(), body, 10, nil, upload, excelPictureOptions{})
				require.NoError(t, err)
				require.Contains(t, sent.Reused, "file-test-1")
				require.Contains(t, sent.Fresh, "file-test-2")
				require.EqualValues(t, 2, calls.Load())
				opts, retry := p.NextRetry(10, sent, status, 0, false)
				require.Equal(t, limit > 0, retry)
				if !retry {
					require.Len(t, p.cache, 2)
					return
				}
				if limit > 1 {
					require.Empty(t, opts.OmitReason)
					sent, err = p.Rewrite(context.Background(), body, 10, nil, upload, opts)
					require.NoError(t, err)
					require.EqualValues(t, 3, calls.Load())
					require.Contains(t, sent.Uploaded, "file-test-3")
					require.Contains(t, sent.FileIDs, "file-test-2")
					require.Empty(t, sent.Reused, "the other image remains fresh across this retry chain")
					opts, retry = p.NextRetry(10, sent, status, 1, false)
					require.True(t, retry)
				}
				require.Equal(t, "upstream_rejected_image", opts.OmitReason)
				before := calls.Load()
				sent, err = p.Rewrite(context.Background(), body, 10, nil, upload, opts)
				require.NoError(t, err)
				require.False(t, sent.HasPictures())
				require.Len(t, sent.Degraded, 2)
				require.Equal(t, before, calls.Load())
				require.Empty(t, p.cache)
				_, retry = p.NextRetry(10, sent, status, 2, false)
				require.False(t, retry)
			})
		}
	}
}

func TestExcelPicturesInvalidationIsScopedEvenForEqualFileIDs(t *testing.T) {
	p := newExcelPictures(config.DefaultExcelConfig())
	body := excelTestBody("message", excelTestImage(0))
	var calls atomic.Int32
	upload := func(*http.Request) (*http.Response, error) {
		calls.Add(1)
		return excelTestResponse(200, `{"openai_file_id":"file-same"}`), nil
	}
	for _, parent := range []int64{1, 2} {
		_, err := p.Rewrite(context.Background(), body, parent, nil, upload, excelPictureOptions{})
		require.NoError(t, err)
	}
	sent, err := p.Rewrite(context.Background(), body, 1, nil, upload, excelPictureOptions{})
	require.NoError(t, err)
	_, retry := p.NextRetry(1, sent, 422, 0, false)
	require.True(t, retry)
	sent, err = p.Rewrite(context.Background(), body, 2, nil, upload, excelPictureOptions{})
	require.NoError(t, err)
	require.Contains(t, sent.Reused, "file-same")
	require.EqualValues(t, 2, calls.Load())
	require.Len(t, p.cache, 1)
}

func TestExcelPicturesPartialFailurePreservesOtherImages(t *testing.T) {
	p := newExcelPictures(config.DefaultExcelConfig())
	var calls atomic.Int32
	body := excelTestBody("message", excelTestImage(0), excelTestImage(1))
	sent, err := p.Rewrite(context.Background(), body, 1, nil, func(*http.Request) (*http.Response, error) {
		if calls.Add(1) == 1 {
			return excelTestResponse(422, `{"error":{"type":"server_error"}}`), nil
		}
		return excelTestResponse(200, `{"openai_file_id":"file-good"}`), nil
	}, excelPictureOptions{})
	require.NoError(t, err)
	require.Len(t, sent.Degraded, 1)
	require.Equal(t, "upload_http_error", sent.Degraded[0].Reason)
	require.Equal(t, 422, sent.Degraded[0].StatusCode)
	require.Contains(t, sent.Uploaded, "file-good")
	require.Equal(t, excelTestParts(body)[0], excelTestParts(sent.Body)[0])
	require.Equal(t, "file-good", excelTestParts(sent.Body)[2].(map[string]any)["file_id"])
}

func TestExcelPicturesEncodingFailurePreservesOtherImages(t *testing.T) {
	p := newExcelPictures(config.DefaultExcelConfig())
	broken := excelTestImage(0)
	broken["image_url"] = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAusB9Wl6VBcAAAAASUVORK5CYII="
	var calls atomic.Int32
	sent, err := p.Rewrite(context.Background(), excelTestBody("message", broken, excelTestImage(1)), 1, nil, func(*http.Request) (*http.Response, error) {
		calls.Add(1)
		return excelTestResponse(200, `{"openai_file_id":"file-good"}`), nil
	}, excelPictureOptions{})
	require.NoError(t, err)
	require.Len(t, sent.Degraded, 1)
	require.Equal(t, "upload_encoding_failed", sent.Degraded[0].Reason)
	require.Contains(t, sent.Uploaded, "file-good")
	require.EqualValues(t, 1, calls.Load())
}

func TestExcelPicturesLRUAndDisabledCache(t *testing.T) {
	for _, size := range []int{0, 2} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			cfg := config.DefaultExcelConfig()
			cfg.UploadCacheSize = size
			p := newExcelPictures(cfg)
			var calls atomic.Int32
			for _, parent := range []int64{1, 2, 1, 3, 2} {
				_, err := p.Rewrite(context.Background(), excelTestBody("message", excelTestImage(0), excelTestImage(0)), parent, nil, excelTestUploadCounter(&calls), excelPictureOptions{})
				require.NoError(t, err)
			}
			if size == 0 {
				require.EqualValues(t, 5, calls.Load())
			} else {
				require.EqualValues(t, 4, calls.Load())
			}
			require.Len(t, p.cache, size)
			require.Equal(t, size, p.lru.Len())
		})
	}
}

func TestExcelPicturesInputLimits(t *testing.T) {
	tests := []struct {
		name   string
		image  map[string]any
		change func(*config.ExcelConfig)
		reason string
	}{
		{"not-base64", map[string]any{"type": "input_image", "image_url": "data:image/png,raw"}, nil, "invalid_image_data"},
		{"invalid-base64", map[string]any{"type": "input_image", "image_url": "data:image/png;base64,???"}, nil, "invalid_image_data"},
		{"empty", map[string]any{"type": "input_image", "image_url": "data:image/png;base64,"}, nil, "invalid_image_data"},
		{"newline", map[string]any{"type": "input_image", "image_url": "data:image/png;base64,\n" + excelTestPNG}, nil, "invalid_image_data"},
		{"svg", map[string]any{"type": "input_image", "image_url": "data:image/svg+xml;base64,PHN2Zz4="}, nil, "unsupported_image_mime"},
		{"mime-mismatch", map[string]any{"type": "input_image", "image_url": "data:image/jpeg;base64," + excelTestPNG}, nil, "image_mime_mismatch"},
		{"remote", map[string]any{"type": "input_image", "image_url": "https://127.0.0.1/private"}, nil, "unsupported_image_source"},
		{"missing-source", map[string]any{"type": "input_image"}, nil, "unsupported_image_source"},
		{"oversize", excelTestImage(0), func(c *config.ExcelConfig) { c.MaxImageBytes = 8 }, "image_byte_limit"},
		{"disabled", excelTestImage(0), func(c *config.ExcelConfig) { c.AttachmentUploadEnabled = false }, "attachment_upload_disabled"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := config.DefaultExcelConfig()
			if tt.change != nil {
				tt.change(&cfg)
			}
			p := newExcelPictures(cfg)
			opts := excelPictureOptions{}
			var calls atomic.Int32
			body := excelTestBody("message", tt.image)
			sent, err := p.Rewrite(context.Background(), body, 1, nil, excelTestUploadCounter(&calls), opts)
			require.NoError(t, err)
			require.Zero(t, calls.Load())
			require.Equal(t, []excelPictureDegradation{{Kind: "message", Reason: tt.reason}}, sent.Degraded)
			require.Equal(t, excelTestParts(body)[0], excelTestParts(sent.Body)[0])
			require.Contains(t, excelTestParts(sent.Body)[1].(map[string]any)["text"], tt.reason)
		})
	}
	cfg := config.DefaultExcelConfig()
	cfg.MaxImagesPerRequest = 1
	p := newExcelPictures(cfg)
	var calls atomic.Int32
	sent, err := p.Rewrite(context.Background(), excelTestBody("message", excelTestImage(0), excelTestImage(1)), 1, nil, excelTestUploadCounter(&calls), excelPictureOptions{})
	require.NoError(t, err)
	require.Len(t, sent.Degraded, 1)
	require.Equal(t, "image_count_limit", sent.Degraded[0].Reason)
	require.Contains(t, sent.FileIDs, "file-test-1")
	require.EqualValues(t, 1, calls.Load())
}

func TestExcelPicturesAcceptedMIME(t *testing.T) {
	png, _ := base64.StdEncoding.DecodeString(excelTestPNG)
	for _, tt := range []struct {
		mime string
		data []byte
	}{
		{"image/png", png},
		{"image/jpeg", []byte{0xff, 0xd8, 0xff, 0xe0}},
		{"image/gif", []byte("GIF89a\x01\x00\x01\x00")},
		{"image/webp", []byte("RIFF\x00\x00\x00\x00WEBPVP8 ")},
	} {
		t.Run(tt.mime, func(t *testing.T) {
			media, data, reason := decodeExcelPicture("data:"+tt.mime+";base64,"+base64.StdEncoding.EncodeToString(tt.data), int64(len(tt.data)))
			require.Empty(t, reason)
			require.Equal(t, tt.mime, media)
			require.Equal(t, tt.data, data)
		})
	}
}

func TestUploadExcelPictureMultipartAndHeaders(t *testing.T) {
	data, _ := base64.StdEncoding.DecodeString(excelTestPNG)
	headers := http.Header{"Authorization": {"Bearer synthetic-token"}, "Chatgpt-Account-Id": {"parent-test"}, "X-Openai-Account-Id": {"parent-test"}, "accept": {"text/event-stream"}, "Content-Type": {"application/json"}, "content-length": {"999999"}, "X-Excel-Test": {"keep"}}
	before := headers.Clone()
	id, err := uploadExcelPicture(context.Background(), "image/png", data, sha256.Sum256(data), headers, func(req *http.Request) (*http.Response, error) {
		require.Equal(t, excelAttachmentsURL, req.URL.String())
		require.True(t, HTTPUpstreamRedirectsDisabled(req.Context()))
		require.Equal(t, HTTPUpstreamProfileOpenAI, HTTPUpstreamProfileFromContext(req.Context()))
		require.Equal(t, http.MethodPost, req.Method)
		require.Equal(t, "application/json", req.Header.Get("Accept"))
		require.Equal(t, "Bearer synthetic-token", req.Header.Get("Authorization"))
		require.Equal(t, "parent-test", req.Header.Get("Chatgpt-Account-Id"))
		require.Equal(t, "parent-test", req.Header.Get("X-Openai-Account-Id"))
		require.Equal(t, "keep", req.Header.Get("X-Excel-Test"))
		require.Empty(t, req.Header.Get("Content-Length"))
		raw, err := io.ReadAll(req.Body)
		require.NoError(t, err)
		require.EqualValues(t, len(raw), req.ContentLength)
		media, params, err := mime.ParseMediaType(req.Header.Get("Content-Type"))
		require.NoError(t, err)
		require.Equal(t, "multipart/form-data", media)
		r := multipart.NewReader(strings.NewReader(string(raw)), params["boundary"])
		part, err := r.NextPart()
		require.NoError(t, err)
		require.Equal(t, "file", part.FormName())
		require.True(t, strings.HasPrefix(part.FileName(), "picture-"))
		require.True(t, strings.HasSuffix(part.FileName(), ".webp"))
		require.Equal(t, "image/webp", part.Header.Get("Content-Type"))
		got, err := io.ReadAll(part)
		require.NoError(t, err)
		require.Equal(t, "image/webp", http.DetectContentType(got))
		_, err = r.NextPart()
		require.ErrorIs(t, err, io.EOF)
		return excelTestResponse(200, `{"openai_file_id":" file-test "}`), nil
	})
	require.NoError(t, err)
	require.Equal(t, "file-test", id)
	require.Equal(t, before, headers)
}

type excelTestReadCloser struct {
	reader io.Reader
	closed bool
}

func (r *excelTestReadCloser) Read(p []byte) (int, error) { return r.reader.Read(p) }
func (r *excelTestReadCloser) Close() error               { r.closed = true; return nil }

type excelTestErrorReader struct{}

func (excelTestErrorReader) Read([]byte) (int, error) {
	return 0, errors.New("private transport details")
}

func TestUploadExcelPictureResponseBoundsAndClose(t *testing.T) {
	data, _ := base64.StdEncoding.DecodeString(excelTestPNG)
	for _, tt := range []struct {
		name   string
		reader io.Reader
		reason string
	}{
		{"oversize-body", strings.NewReader(strings.Repeat(" ", (1<<20)+1)), "upload_invalid_response"},
		{"oversize-id", strings.NewReader(`{"openai_file_id":"` + strings.Repeat("x", 1025) + `"}`), "upload_invalid_response"},
		{"read-error", excelTestErrorReader{}, "upload_transport_error"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			body := &excelTestReadCloser{reader: tt.reader}
			_, err := uploadExcelPicture(context.Background(), "image/png", data, sha256.Sum256(data), nil, func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 200, Body: body}, nil
			})
			require.ErrorContains(t, err, tt.reason)
			require.True(t, body.closed)
			require.NotContains(t, err.Error(), "private")
		})
	}
	_, err := uploadExcelPicture(context.Background(), "image/png", data, sha256.Sum256(data), nil, nil)
	require.ErrorContains(t, err, "upload_unavailable")
	_, err = uploadExcelPicture(context.Background(), "image/png", data, sha256.Sum256(data), nil, func(*http.Request) (*http.Response, error) { return nil, nil })
	require.ErrorContains(t, err, "upload_invalid_response")
}

func TestExcelPicturesUploadFailureDegradation(t *testing.T) {
	tests := []struct {
		name      string
		status    int
		body      string
		transport bool
		reason    string
		calls     int32
	}{
		{"bad-request", 400, `{"error":{"message":"secret"}}`, false, "upload_http_error", 2},
		{"422-server-error-type", 422, `{"error":{"type":"server_error"}}`, false, "upload_http_error", 2},
		{"unauthorized", 401, "secret", false, "upload_auth_error", 1},
		{"forbidden", 403, "secret", false, "upload_auth_error", 1},
		{"proxy-auth", 407, "secret", false, "upload_proxy_auth_error", 1},
		{"rate-limit", 429, "secret", false, "upload_rate_limited", 1},
		{"server", 500, "secret", false, "upload_http_error", 1},
		{"redirect", 302, "secret", false, "upload_redirect_rejected", 1},
		{"invalid-json", 200, "not-json", false, "upload_invalid_response", 2},
		{"missing-id", 200, `{"file_id":"wrong-field"}`, false, "upload_invalid_response", 2},
		{"empty-id", 200, `{"openai_file_id":" "}`, false, "upload_invalid_response", 2},
		{"wrong-id-type", 200, `{"openai_file_id":3}`, false, "upload_invalid_response", 2},
		{"transport", 0, "", true, "upload_transport_error", 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newExcelPictures(config.DefaultExcelConfig())
			var calls atomic.Int32
			body := excelTestBody("message", excelTestImage(0), excelTestImage(1))
			sent, err := p.Rewrite(context.Background(), body, 1, nil, func(req *http.Request) (*http.Response, error) {
				calls.Add(1)
				if tt.transport {
					return nil, errors.New("proxy with secret credential unavailable")
				}
				return excelTestResponse(tt.status, tt.body), nil
			}, excelPictureOptions{})
			require.NoError(t, err)
			require.Equal(t, tt.calls, calls.Load())
			require.Len(t, sent.Degraded, 2)
			for _, degraded := range sent.Degraded {
				require.Equal(t, tt.reason, degraded.Reason)
				require.NotContains(t, degraded.Reason, "secret")
			}
			require.Equal(t, excelTestParts(body)[0], excelTestParts(sent.Body)[0])
			require.Empty(t, p.cache)
		})
	}
}

func TestExcelPicturesRetryGateAndOrder(t *testing.T) {
	for _, tt := range []struct {
		name            string
		status, retries int
		started, want   bool
	}{
		{"400", 400, 0, false, true}, {"422", 422, 0, false, true}, {"401", 401, 0, false, false}, {"403", 403, 0, false, false}, {"429", 429, 0, false, false}, {"500", 500, 0, false, false}, {"stream-started", 422, 0, true, false}, {"at-limit", 422, 3, false, false}, {"invalid-counter", 422, -1, false, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := newExcelPictures(config.DefaultExcelConfig())
			sent := &excelPictureResult{FileIDs: map[string]struct{}{"file-test": {}}}
			_, ok := p.NextRetry(1, sent, tt.status, tt.retries, tt.started)
			require.Equal(t, tt.want, ok)
		})
	}
	p := newExcelPictures(config.DefaultExcelConfig())
	sent := &excelPictureResult{FileIDs: map[string]struct{}{"file-old": {}, "file-fresh": {}}, Reused: map[string]struct{}{"file-old": {}}, Fresh: map[string]struct{}{"file-fresh": {}}}
	opts, ok := p.NextRetry(1, sent, 422, 0, false)
	require.True(t, ok)
	require.Empty(t, opts.OmitReason)
	require.Contains(t, opts.Fresh, "file-fresh")
	sent.Reused = nil
	opts, ok = p.NextRetry(1, sent, 422, 1, false)
	require.True(t, ok)
	require.Equal(t, "upstream_rejected_image", opts.OmitReason)
	require.Len(t, sent.FileIDs, 2, "retry decisions must not mutate the previous attempt")
	opts, ok = p.NextRetry(1, sent, 422, 2, false)
	require.True(t, ok)
	require.NotEmpty(t, opts.OmitReason)
	_, ok = p.NextRetry(1, sent, 422, 3, false)
	require.False(t, ok)
	cfg := config.DefaultExcelConfig()
	cfg.PictureRetryLimit = 0
	_, ok = newExcelPictures(cfg).NextRetry(1, sent, 422, 0, false)
	require.False(t, ok)
	_, ok = p.NextRetry(1, nil, 422, 0, false)
	require.False(t, ok)
}

func TestExcelPicturesExistingFileIDAndNoPictures(t *testing.T) {
	p := newExcelPictures(config.DefaultExcelConfig())
	body := excelTestBody("message", map[string]any{"type": "input_image", "file_id": "file-existing"})
	sent, err := p.Rewrite(context.Background(), body, 1, nil, nil, excelPictureOptions{})
	require.NoError(t, err)
	require.Contains(t, sent.FileIDs, "file-existing")
	require.Equal(t, body, sent.Body)
	opts, ok := p.NextRetry(1, sent, 422, 0, false)
	require.True(t, ok)
	require.NotEmpty(t, opts.OmitReason)
	for _, input := range []any{"just text", []any{}, nil} {
		sent, err = p.Rewrite(context.Background(), map[string]any{"input": input}, 0, nil, nil, excelPictureOptions{})
		require.NoError(t, err)
		require.False(t, sent.HasPictures())
		require.Empty(t, sent.Degraded)
	}
	_, err = p.Rewrite(context.Background(), body, 0, nil, nil, excelPictureOptions{})
	require.ErrorContains(t, err, "parent account")
}

func waitExcelPictureWaiters(t *testing.T, p *excelPictures, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		p.mu.Lock()
		got := 0
		for _, f := range p.flights {
			got += f.waiters
		}
		p.mu.Unlock()
		if got == n {
			return
		}
		runtime.Gosched()
	}
	t.Fatalf("upload never reached %d waiters", n)
}

func TestExcelPicturesSingleflightAndCallerCancellation(t *testing.T) {
	p := newExcelPictures(config.DefaultExcelConfig())
	var calls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	upload := func(req *http.Request) (*http.Response, error) {
		calls.Add(1)
		once.Do(func() { close(started) })
		select {
		case <-release:
			return excelTestResponse(200, `{"openai_file_id":"file-shared"}`), nil
		case <-req.Context().Done():
			return nil, req.Context().Err()
		}
	}
	body := excelTestBody("message", excelTestImage(0))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	first := make(chan error, 1)
	second := make(chan error, 1)
	go func() { _, err := p.Rewrite(ctx, body, 1, nil, upload, excelPictureOptions{}); first <- err }()
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("picture upload did not start")
	}
	go func() {
		_, err := p.Rewrite(context.Background(), body, 1, nil, upload, excelPictureOptions{})
		second <- err
	}()
	waitExcelPictureWaiters(t, p, 2)
	cancel()
	require.ErrorIs(t, <-first, context.Canceled)
	waitExcelPictureWaiters(t, p, 1)
	close(release)
	require.NoError(t, <-second)
	require.EqualValues(t, 1, calls.Load())
	p.mu.Lock()
	require.Len(t, p.cache, 1)
	require.Empty(t, p.flights)
	p.mu.Unlock()
}

func TestExcelPicturesLastCancellationCancelsUpload(t *testing.T) {
	p := newExcelPictures(config.DefaultExcelConfig())
	started := make(chan struct{})
	stopped := make(chan struct{})
	finished := make(chan error, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		_, err := p.Rewrite(ctx, excelTestBody("message", excelTestImage(0)), 1, nil, func(req *http.Request) (*http.Response, error) {
			close(started)
			<-req.Context().Done()
			close(stopped)
			return nil, req.Context().Err()
		}, excelPictureOptions{})
		finished <- err
	}()
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("picture upload did not start")
	}
	cancel()
	require.ErrorIs(t, <-finished, context.Canceled)
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("shared upload context not canceled")
	}
	p.mu.Lock()
	require.Empty(t, p.cache)
	require.Empty(t, p.flights)
	p.mu.Unlock()
	var calls atomic.Int32
	_, err := p.Rewrite(context.Background(), excelTestBody("message", excelTestImage(0)), 1, nil, excelTestUploadCounter(&calls), excelPictureOptions{})
	require.NoError(t, err)
	require.EqualValues(t, 1, calls.Load())
}

func TestExcelPicturesUploadTimeoutAndCanceledInput(t *testing.T) {
	cfg := config.DefaultExcelConfig()
	cfg.UploadTimeoutSeconds = 1
	p := newExcelPictures(cfg)
	var calls atomic.Int32
	sent, err := p.Rewrite(context.Background(), excelTestBody("message", excelTestImage(0), excelTestImage(1)), 1, nil, func(req *http.Request) (*http.Response, error) {
		calls.Add(1)
		<-req.Context().Done()
		return nil, req.Context().Err()
	}, excelPictureOptions{})
	require.NoError(t, err)
	require.Len(t, sent.Degraded, 2)
	require.Equal(t, "upload_timeout", sent.Degraded[0].Reason)
	require.EqualValues(t, 1, calls.Load())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = p.Rewrite(ctx, excelTestBody("message", excelTestImage(0)), 1, nil, excelTestUploadCounter(&calls), excelPictureOptions{})
	require.ErrorIs(t, err, context.Canceled)
	require.EqualValues(t, 1, calls.Load())
}
