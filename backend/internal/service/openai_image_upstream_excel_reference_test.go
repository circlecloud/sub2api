package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func excelReferenceProgressFixture(t *testing.T) (context.Context, *imageProgressReporter, *httptest.ResponseRecorder) {
	t.Helper()
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	writer := NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")
	writer.reasoningTokenCounter = func(string, string) (int, error) { return 0, nil }
	return WithOpenAIResponsesImageProgressWriter(context.Background(), writer), writer.imagesProgressReporter(), recorder
}

func TestExcelReferenceMaterializationNames(t *testing.T) {
	data, err := base64.StdEncoding.DecodeString(excelImageTestPNGBase64)
	require.NoError(t, err)
	for _, tc := range []struct {
		name, rawURL, filename, label, uploadName string
	}{
		{"basename", "https://cdn.example.invalid/photos/cat.png?signature=secret", "", "cat.png", "cat.png"},
		{"extension", "https://cdn.example.invalid/photos/cat?signature=secret", "", "cat", "cat.png"},
		{"root", "https://cdn.example.invalid/?signature=secret", "", "cdn.example.invalid", "reference_1.png"},
		{"encoded", "https://cdn.example.invalid/%E5%8F%82%E8%80%83%E5%9B%BE.png?signature=secret", "", "参考图.png", "参考图.png"},
		{"explicit", "https://cdn.example.invalid/cat.png?signature=secret", "custom.png", "custom.png", "custom.png"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, progress, recorder := excelReferenceProgressFixture(t)
			input := openAIReferenceInput{FieldName: "image", FileName: tc.filename, Value: tc.rawURL}
			task := excelImageTaskFixture()
			task.Endpoint = openAIImagesEditsEndpoint
			task.referenceInputs = []openAIReferenceInput{input}
			before := *task
			before.referenceInputs = append([]openAIReferenceInput(nil), task.referenceInputs...)
			tr := &excelTestHTTP{do: func(req *http.Request, proxy string, accountID int64, _ int) (*http.Response, error) {
				require.Equal(t, "正在下载 "+tc.label, progress.currentStageText)
				require.Equal(t, http.MethodGet, req.Method)
				require.Empty(t, proxy)
				require.Zero(t, accountID)
				require.Empty(t, req.Header.Get("Authorization"))
				require.Empty(t, req.Header.Get("Cookie"))
				require.True(t, HTTPUpstreamPublicHostsOnly(req.Context()))
				require.True(t, HTTPUpstreamPinnedPublicDownload(req.Context()))
				_, deadline := req.Context().Deadline()
				require.True(t, deadline)
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"image/png"}}, Body: io.NopCloser(bytes.NewReader(data))}, nil
			}}
			prepared, err := excelImageServiceFixture(tr).materializeExcelImageReferences(ctx, task, config.DefaultExcelConfig(), progress)
			require.NoError(t, err)
			require.Equal(t, 1, tr.calls)
			require.Equal(t, &before, task)
			require.Len(t, prepared.referenceInputs, 1)
			upload := prepared.referenceInputs[0].Upload
			require.NotNil(t, upload)
			require.Equal(t, tc.uploadName, upload.FileName)
			require.Equal(t, coalesceOpenAIFileName(input.FileName, buildOpenAIReferenceInputFileName(input.Value, "image/png", 1)), upload.FileName)
			require.Equal(t, "正在下载 "+openAIReferenceInputProgressLabel(input, 1), progress.currentStageText)
			require.Equal(t, "image/png", upload.ContentType)
			require.Equal(t, data, upload.Data)
			require.Empty(t, prepared.referenceInputs[0].Value)
			require.Len(t, progress.emittedStages, 1)
			require.NotContains(t, recorder.Body.String(), "secret")
			require.NotContains(t, recorder.Body.String(), "signature")
			require.NotContains(t, recorder.Body.String(), "response.reasoning_text.delta")
		})
	}
}

func TestExcelReferenceMaterializationCacheKeepsSlotNames(t *testing.T) {
	data, err := base64.StdEncoding.DecodeString(excelImageTestPNGBase64)
	require.NoError(t, err)
	ctx, progress, recorder := excelReferenceProgressFixture(t)
	task := excelImageTaskFixture()
	task.Endpoint = openAIImagesEditsEndpoint
	for _, name := range []string{"first.png", "second.png", "", ""} {
		task.referenceInputs = append(task.referenceInputs, openAIReferenceInput{FieldName: "image", FileName: name, Value: "https://cdn.example.invalid/?signature=secret"})
	}
	tr := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"image/png"}}, Body: io.NopCloser(bytes.NewReader(data))}, nil
	}}
	prepared, err := excelImageServiceFixture(tr).materializeExcelImageReferences(ctx, task, config.DefaultExcelConfig(), progress)
	require.NoError(t, err)
	require.Equal(t, 1, tr.calls)
	require.Len(t, prepared.referenceInputs, 4)
	for i, name := range []string{"first.png", "second.png", "reference_3.png", "reference_4.png"} {
		upload := prepared.referenceInputs[i].Upload
		require.Equal(t, name, upload.FileName)
		require.Equal(t, "image/png", upload.ContentType)
		require.Equal(t, data, upload.Data)
		if i > 0 {
			require.NotSame(t, prepared.referenceInputs[0].Upload, upload)
			require.Same(t, &prepared.referenceInputs[0].Upload.Data[0], &upload.Data[0])
		}
	}
	prepared.referenceInputs[0].Upload.FileName = "changed.png"
	require.Equal(t, "second.png", prepared.referenceInputs[1].Upload.FileName)
	require.Equal(t, "正在下载 first.png", progress.currentStageText)
	require.Len(t, progress.emittedStages, 1)
	require.NotContains(t, recorder.Body.String(), "secret")
}

func TestExcelReferenceMaterializationLocalInputsSkipDownload(t *testing.T) {
	data, err := base64.StdEncoding.DecodeString(excelImageTestPNGBase64)
	require.NoError(t, err)
	for _, inputs := range [][]openAIReferenceInput{
		nil,
		{{FieldName: "image", Value: "data:image/png;base64," + excelImageTestPNGBase64}},
		{{FieldName: "image", Upload: &OpenAIImagesUpload{FieldName: "image", FileName: "upload.png", ContentType: "image/png", Data: data}}},
	} {
		ctx, progress, recorder := excelReferenceProgressFixture(t)
		task := excelImageTaskFixture()
		if len(inputs) > 0 {
			task.Endpoint = openAIImagesEditsEndpoint
		}
		task.referenceInputs = inputs
		tr := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
			t.Fatal("local reference must not perform a download")
			return nil, nil
		}}
		prepared, err := excelImageServiceFixture(tr).materializeExcelImageReferences(ctx, task, config.DefaultExcelConfig(), progress)
		require.NoError(t, err)
		require.Len(t, prepared.referenceInputs, len(inputs))
		require.Zero(t, tr.calls)
		require.Empty(t, progress.currentStageText)
		require.Empty(t, recorder.Body.String())
	}
}

func TestExcelReferenceMaterializationSafety(t *testing.T) {
	for _, mode := range []string{"private", "credentials", "canceled", "transport", "MIME"} {
		t.Run(mode, func(t *testing.T) {
			ctx, progress, recorder := excelReferenceProgressFixture(t)
			rawURL := "https://cdn.example.invalid/cat.png?signature=secret"
			if mode == "private" {
				rawURL = "https://127.0.0.1/cat.png?signature=secret"
			}
			if mode == "credentials" {
				rawURL = "https://user:password@cdn.example.invalid/cat.png?signature=secret"
			}
			if mode == "canceled" {
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			}
			task := excelImageTaskFixture()
			task.Endpoint = openAIImagesEditsEndpoint
			task.referenceInputs = []openAIReferenceInput{{FieldName: "image", Value: rawURL}}
			tr := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				if mode == "canceled" {
					require.ErrorIs(t, req.Context().Err(), context.Canceled)
					return nil, req.Context().Err()
				}
				if mode == "MIME" {
					return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"image/png"}}, Body: io.NopCloser(bytes.NewBufferString("invalid image"))}, nil
				}
				return nil, fmt.Errorf("GET %s failed", req.URL)
			}}
			prepared, err := excelImageServiceFixture(tr).materializeExcelImageReferences(ctx, task, config.DefaultExcelConfig(), progress)
			require.Error(t, err)
			require.Nil(t, prepared)
			require.NotContains(t, err.Error(), "secret")
			require.NotContains(t, err.Error(), "password")
			require.NotContains(t, recorder.Body.String(), "secret")
			require.NotContains(t, recorder.Body.String(), "password")
			if mode == "private" || mode == "credentials" {
				require.Zero(t, tr.calls)
				require.Empty(t, recorder.Body.String())
			} else {
				require.Equal(t, 1, tr.calls)
			}
		})
	}
}
