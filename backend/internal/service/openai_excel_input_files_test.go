package service

import (
	"context"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func excelInlineFile(data string) map[string]any {
	return map[string]any{"type": "input_file", "file_data": data}
}

func TestExcelInputFilesImageWebPUpload(t *testing.T) {
	file := excelInlineFile("data:image/png;base64," + excelTestPNG)
	file["filename"] = "reference.png"
	calls := 0
	_, err := rewriteExcelInputFiles(context.Background(), excelTestBody("message", file), 4096, time.Second, nil, func(req *http.Request) (*http.Response, error) {
		calls++
		_, params, err := mime.ParseMediaType(req.Header.Get("Content-Type"))
		require.NoError(t, err)
		part, err := multipart.NewReader(req.Body, params["boundary"]).NextPart()
		require.NoError(t, err)
		require.Equal(t, "reference.webp", part.FileName())
		require.Equal(t, "image/webp", part.Header.Get("Content-Type"))
		data, err := io.ReadAll(part)
		require.NoError(t, err)
		require.Equal(t, "image/webp", http.DetectContentType(data))
		require.LessOrEqual(t, int64(len(data)), excelUploadMaxBytes)
		return excelTestResponse(200, `{"openai_file_id":"file-image"}`), nil
	})
	require.NoError(t, err)
	require.Equal(t, 1, calls)
}

func TestExcelInputFilesPublicIdentityRetryAndFailure(t *testing.T) {
	for _, failUpload := range []bool{false, true} {
		parent := excelTestParent()
		parent.Proxy = &Proxy{ID: 7, Protocol: ProxyProtocolHTTP, Host: "parent.proxy", Port: 8080}
		parent.ProxyID = &parent.Proxy.ID
		child := excelTestAccount()
		child.Proxy = &Proxy{ID: 8, Protocol: ProxyProtocolHTTP, Host: "child.proxy", Port: 9090}
		child.ProxyID = &child.Proxy.ID
		uploads, responses := 0, 0
		transport := &excelTestHTTP{do: func(req *http.Request, proxy string, id int64, n int) (*http.Response, error) {
			require.Equal(t, parent.ID, id)
			require.Equal(t, parent.Concurrency, n)
			require.Equal(t, child.Proxy.URL(), proxy)
			require.Equal(t, "Bearer parent-token", req.Header.Get("Authorization"))
			require.Equal(t, "parent-account", req.Header.Get("ChatGPT-Account-ID"))
			require.True(t, HTTPUpstreamRedirectsDisabled(req.Context()))
			if req.URL.String() == excelAttachmentsURL {
				uploads++
				require.Zero(t, responses)
				deadline, ok := req.Context().Deadline()
				require.True(t, ok)
				require.LessOrEqual(t, time.Until(deadline), 30*time.Second)
				if failUpload {
					return excelTestResponse(503, "private-token-proxy"), nil
				}
				return excelTestResponse(200, `{"openai_file_id":"uploaded-reference"}`), nil
			}
			responses++
			raw, err := io.ReadAll(req.Body)
			require.NoError(t, err)
			require.NotContains(t, string(raw), "file_data")
			require.Contains(t, string(raw), `"file_id":"uploaded-reference"`)
			if responses == 1 {
				return excelTestResponse(400, `{"error":{"code":"invalid_encrypted_content"}}`), nil
			}
			if responses == 2 {
				require.NotContains(t, string(raw), "encrypted_content")
				return excelTestResponse(422, `{"error":{"message":"invalid image"}}`), nil
			}
			return excelTestSSE(t), nil
		}}
		svc := excelPublicTestService(t, transport)
		svc.accountRepo = &excelTestRepo{parent: parent, route: child}
		svc.cfg.Excel.UploadTimeoutSeconds = 30
		body := excelTestBody("message", excelInlineFile("YQ=="), map[string]any{"type": "input_image", "file_id": "existing-image"})
		body["model"] = "gpt-5.6-sol"
		body["input"] = append(excelReasoningHistory(), body["input"].([]any)...)
		raw := excelJSON(t, body)
		c, w := excelTestContext(string(raw))
		result, err := svc.forwardExcelResponses(context.Background(), c, child, raw, "responses", "")
		require.Equal(t, 1, uploads)
		if failUpload {
			require.Error(t, err)
			require.Nil(t, result)
			require.Zero(t, responses)
			require.NotContains(t, w.Body.String(), "private-token-proxy")
		} else {
			require.NoError(t, err)
			require.NotNil(t, result)
			require.Equal(t, 3, responses)
		}
	}
}

func TestExcelInputFilesPartialUploadFailureStopsBusinessRequest(t *testing.T) {
	uploads, responses := 0, 0
	transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
		if req.URL.String() != excelAttachmentsURL {
			responses++
			return excelTestSSE(t), nil
		}
		uploads++
		if uploads == 1 {
			return excelTestResponse(200, `{"openai_file_id":"first-upload-reference"}`), nil
		}
		return excelTestResponse(503, "private-parent-token proxy-password"), nil
	}}
	body := excelTestBody("message", excelInlineFile("YQ=="), excelInlineFile("Yg=="), excelInlineFile("Yw=="))
	body["model"] = "gpt-5.6-sol"
	raw := excelJSON(t, body)
	c, w := excelTestContext(string(raw))
	result, err := excelPublicForward(excelPublicTestService(t, transport), c, excelTestAccount(), raw, "responses")
	require.EqualError(t, err, "upload_http_error")
	require.Nil(t, result)
	require.Equal(t, 2, uploads)
	require.Zero(t, responses)
	require.Equal(t, http.StatusBadGateway, w.Code)
	require.NotContains(t, w.Body.String(), "private-parent-token")
	require.NotContains(t, w.Body.String(), "proxy-password")
	require.Equal(t, raw, excelJSON(t, body))
}

type excelInputFileBlockedBody struct {
	ctx          context.Context
	onRead       context.CancelFunc
	read, closed bool
}

func (b *excelInputFileBlockedBody) Read([]byte) (int, error) {
	b.read = true
	if b.onRead != nil {
		b.onRead()
	}
	// Bound the test even if upload cancellation is accidentally disconnected.
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	select {
	case <-b.ctx.Done():
	case <-timer.C:
	}
	return 0, errors.New("private-parent-token proxy-password response-read-error")
}

func (b *excelInputFileBlockedBody) Close() error { b.closed = true; return nil }

func TestExcelInputFilesResponseReadCancellationAndTimeout(t *testing.T) {
	for _, cancelDuringRead := range []bool{true, false} {
		name := "timeout"
		if cancelDuringRead {
			name = "cancel"
		}
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			responseBody := &excelInputFileBlockedBody{}
			uploadTimeout := 10 * time.Millisecond
			if cancelDuringRead {
				responseBody.onRead = cancel
				uploadTimeout = time.Second
			}
			calls := 0
			started := time.Now()
			result, err := rewriteExcelInputFiles(ctx, excelTestBody("message", excelInlineFile("YQ=="), excelInlineFile("Yg==")), 4096, uploadTimeout, nil, func(req *http.Request) (*http.Response, error) {
				calls++
				responseBody.ctx = req.Context()
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: responseBody}, nil
			})
			require.Less(t, time.Since(started), time.Second)
			require.Nil(t, result)
			require.Equal(t, 1, calls)
			require.True(t, responseBody.read)
			require.True(t, responseBody.closed)
			if cancelDuringRead {
				require.ErrorIs(t, err, context.Canceled)
			} else {
				require.EqualError(t, err, "upload_timeout")
			}
			require.NotContains(t, err.Error(), "private-parent-token")
			require.NotContains(t, err.Error(), "proxy-password")
			require.NotContains(t, err.Error(), "response-read-error")
		})
	}
}

func TestExcelInputFilesValidateBatchBeforeUpload(t *testing.T) {
	for _, part := range []map[string]any{
		excelInlineFile(""), excelInlineFile("YQ"), excelInlineFile("YR=="), excelInlineFile("YQ==\n"), excelInlineFile("data:text/plain,YQ=="), excelInlineFile("data:text/plain;bad=\r\n;base64,YQ=="),
		{"type": "input_file", "file_data": "YQ==", "file_url": "https://secret.invalid"},
		{"type": "input_file", "file_data": "YQ==", "filename": "bad\r\nname"},
		{"type": "input_file", "file_data": "YQ==", "file_id": 12},
		{"type": "input_file", "file_data": "YQ==", "file_id": " "},
	} {
		calls := 0
		body := excelTestBody("message", excelInlineFile("YQ=="), part)
		before := excelJSON(t, body)
		_, err := rewriteExcelInputFiles(context.Background(), body, 4096, time.Second, nil, func(*http.Request) (*http.Response, error) {
			calls++
			return excelTestResponse(200, `{"openai_file_id":"file-id"}`), nil
		})
		require.Error(t, err)
		require.Zero(t, calls)
		require.Equal(t, before, excelJSON(t, body))
	}
	for _, budget := range []int64{0, 3, 7} {
		_, err := rewriteExcelInputFiles(context.Background(), excelTestBody("message", excelInlineFile("YQ=="), excelInlineFile("Yg==")), budget, time.Second, nil, func(*http.Request) (*http.Response, error) {
			t.Fatal("must validate cumulative limit before uploading")
			return nil, nil
		})
		require.ErrorContains(t, err, "size limit")
	}
}

func TestExcelInputFilesGatewayRequestBudget(t *testing.T) {
	for _, serverLimit := range []bool{false, true} {
		transport := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
			t.Fatal("over-budget batch must not upload or forward")
			return nil, nil
		}}
		svc := excelPublicTestService(t, transport)
		svc.cfg.Gateway.MaxBodySize = 7
		if serverLimit {
			svc.cfg.Gateway.MaxBodySize = 4096
			svc.cfg.Server.MaxRequestBodySize = 7
		}
		body := excelTestBody("message", excelInlineFile("YQ=="), excelInlineFile("Yg=="))
		body["model"] = "gpt-5.6-sol"
		raw := excelJSON(t, body)
		c, w := excelTestContext(string(raw))
		_, err := svc.forwardExcelResponses(context.Background(), c, excelTestAccount(), raw, "responses", "")
		require.ErrorContains(t, err, "size limit")
		require.Equal(t, http.StatusBadRequest, w.Code)
		require.Zero(t, transport.calls)
	}
}

func TestExcelInputFilesMultipartAndReferences(t *testing.T) {
	for _, tc := range []struct{ name, data, media string }{
		{"attachment.bin", "YQ==", "application/octet-stream"},
		{`a"b\c.pdf`, "YQ==", "application/pdf"},
		{"é.csv", "data:text/csv;charset=utf-8;base64,YQ==", "text/csv;charset=utf-8"},
		{"a.pdf", "data:;base64,YQ==", "application/pdf"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			part := excelInlineFile(tc.data)
			if tc.name != "attachment.bin" {
				part["filename"] = tc.name
			}
			body := excelTestBody("message", part, map[string]any{"type": "input_file", "file_id": "existing", "filename": "omit", "file_data": "bad", "file_url": "omit"}, map[string]any{"type": "input_file", "file_url": "http://127.0.0.1/private"})
			before := excelJSON(t, body)
			calls := 0
			do := func(req *http.Request) (*http.Response, error) {
				calls++
				require.Equal(t, excelAttachmentsURL, req.URL.String())
				require.Equal(t, "Bearer current-parent", req.Header.Get("Authorization"))
				require.Equal(t, "application/json", req.Header.Get("Accept"))
				require.Empty(t, req.Header.Get("Content-Length"))
				_, params, err := mime.ParseMediaType(req.Header.Get("Content-Type"))
				require.NoError(t, err)
				reader := multipart.NewReader(req.Body, params["boundary"])
				file, err := reader.NextPart()
				require.NoError(t, err)
				_, disposition, err := mime.ParseMediaType(file.Header.Get("Content-Disposition"))
				require.NoError(t, err)
				require.Equal(t, tc.name, disposition["filename"])
				require.Equal(t, "file", file.FormName())
				require.Equal(t, tc.media, file.Header.Get("Content-Type"))
				data, err := io.ReadAll(file)
				require.NoError(t, err)
				require.Equal(t, "a", string(data))
				_, err = reader.NextPart()
				require.ErrorIs(t, err, io.EOF)
				return excelTestResponse(200, `{"openai_file_id":"file-uploaded"}`), nil
			}
			result, err := rewriteExcelInputFiles(context.Background(), body, 4096, time.Second, http.Header{"Authorization": {"Bearer current-parent"}, "content-length": {"999"}}, do)
			require.NoError(t, err)
			parts := excelTestParts(result)
			require.Equal(t, map[string]any{"type": "input_file", "file_id": "file-uploaded"}, parts[1])
			require.Equal(t, map[string]any{"type": "input_file", "file_id": "existing"}, parts[2])
			require.Equal(t, excelTestParts(body)[3], parts[3])
			require.Equal(t, before, excelJSON(t, body))
			_, err = rewriteExcelInputFiles(context.Background(), result, 4096, time.Second, nil, do)
			require.NoError(t, err)
			require.Equal(t, 1, calls, "prepared recovery body does not upload again")
			_, err = rewriteExcelInputFiles(context.Background(), body, 4096, time.Second, http.Header{"Authorization": {"Bearer current-parent"}}, do)
			require.NoError(t, err)
			require.Equal(t, 2, calls, "another request uploads independently")
		})
	}
}

func TestExcelInputFilesCancellationTimeoutAndSafeErrors(t *testing.T) {
	body := excelTestBody("message", excelInlineFile("YQ=="), excelInlineFile("Yg=="))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := rewriteExcelInputFiles(ctx, body, 4096, time.Second, nil, func(*http.Request) (*http.Response, error) { t.Fatal("canceled upload"); return nil, nil })
	require.ErrorIs(t, err, context.Canceled)
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	_, err = rewriteExcelInputFiles(ctx, body, 4096, time.Second, nil, func(req *http.Request) (*http.Response, error) {
		calls++
		cancel()
		return nil, errors.New("token proxy secret")
	})
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, 1, calls)
	_, err = rewriteExcelInputFiles(context.Background(), body, 4096, time.Millisecond, nil, func(req *http.Request) (*http.Response, error) {
		<-req.Context().Done()
		return nil, errors.New("token proxy secret")
	})
	require.EqualError(t, err, "upload_timeout")
	_, err = rewriteExcelInputFiles(context.Background(), body, 4096, time.Second, nil, func(*http.Request) (*http.Response, error) { return nil, errors.New("token proxy secret") })
	require.EqualError(t, err, "upload_transport_error")
	for _, tc := range []struct {
		status int
		body   string
	}{{401, "token proxy secret"}, {302, "redirect secret"}, {200, `{"openai_file_id":""}`}, {200, strings.Repeat("secret", 200000)}} {
		calls = 0
		result, err := rewriteExcelInputFiles(context.Background(), body, 4096, time.Second, nil, func(*http.Request) (*http.Response, error) {
			calls++
			return excelTestResponse(tc.status, tc.body), nil
		})
		require.Error(t, err)
		require.Nil(t, result)
		require.NotContains(t, err.Error(), "secret")
		require.Equal(t, 1, calls)
	}
}
