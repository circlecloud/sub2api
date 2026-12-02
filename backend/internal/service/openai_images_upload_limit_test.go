package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image/color"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func buildImagesEditMultipartBody(t *testing.T, imageSize int) ([]byte, string, []byte) {
	t.Helper()
	image := excelCollageTestUpload(t, 1, 1, color.Black).Data
	require.GreaterOrEqual(t, imageSize, len(image))
	image = append(image, make([]byte, imageSize-len(image))...)
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	require.NoError(t, writer.WriteField("model", "gpt-image-2"))
	require.NoError(t, writer.WriteField("prompt", "replace background"))
	part, err := writer.CreateFormFile("image", "source.png")
	require.NoError(t, err)
	_, err = part.Write(image)
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	return body.Bytes(), writer.FormDataContentType(), image
}

func parseImagesEditMultipart(t *testing.T, body []byte, contentType string) (*OpenAIImagesRequest, error) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	req := httptest.NewRequest(http.MethodPost, "/v1/images/edits", bytes.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = req
	svc := &OpenAIGatewayService{}
	return svc.ParseOpenAIImagesRequest(c, body)
}

func TestParseOpenAIImagesRequest_MultipartKeepsUpload(t *testing.T) {
	runParseOpenAIImagesMultipartKeepsUpload(t, 1024)
}

func runParseOpenAIImagesMultipartKeepsUpload(t *testing.T, size int) {
	t.Helper()
	body, contentType, image := buildImagesEditMultipartBody(t, size)
	parsed, err := parseImagesEditMultipart(t, body, contentType)
	require.NoError(t, err)
	require.Len(t, parsed.Uploads, 1)
	require.Equal(t, image, parsed.Uploads[0].Data)
	require.Equal(t, "gpt-image-2", parsed.Model)
	require.Equal(t, "replace background", parsed.Prompt)
	require.NoError(t, validateOpenAIImageTaskReferenceByteLimits(&OpenAIImageTask{Uploads: parsed.Uploads}))
}

func TestParseOpenAIImagesRequest_MultipartPreservesImageForRouteSelection(t *testing.T) {
	runParseOpenAIImagesMultipartRouteSelection(t, 1024)
}

func runParseOpenAIImagesMultipartRouteSelection(t *testing.T, size int) {
	t.Helper()
	body, contentType, image := buildImagesEditMultipartBody(t, size)

	parsed, err := parseImagesEditMultipart(t, body, contentType)
	require.NoError(t, err)
	require.Len(t, parsed.Uploads, 1)
	require.Equal(t, image, parsed.Uploads[0].Data)
	if size <= openAIImageMaxUploadPartSize {
		require.NoError(t, validateOpenAIReferenceInputDataSize(image))
		require.NoError(t, validateOpenAIImageTaskReferenceByteLimits(&OpenAIImageTask{MaskUpload: &parsed.Uploads[0]}))
		strict := &OpenAIImagesRequest{Endpoint: openAIImagesEditsEndpoint}
		require.NoError(t, parseOpenAIImagesMultipartRequest(body, contentType, strict))
		require.NoError(t, validateOpenAIImagePreuploadByteLimits(&OpenAIImagePreuploadRequest{Uploads: parsed.Uploads}))
		return
	}
	require.NoError(t, validateOpenAIReferenceInputDataSize(image[:openAIImageMaxUploadPartSize]))
	require.ErrorContains(t, validateOpenAIReferenceInputDataSize(image), "50MB")
	require.ErrorContains(t, validateOpenAIImageTaskReferenceByteLimits(&OpenAIImageTask{MaskUpload: &parsed.Uploads[0]}), "50MB")

	_, err = (&OpenAIGatewayService{}).ForwardImages(context.Background(), nil, nil, body, parsed, "")
	require.ErrorContains(t, err, "50MB")
	strict := &OpenAIImagesRequest{Endpoint: openAIImagesEditsEndpoint}
	require.ErrorContains(t, parseOpenAIImagesMultipartRequest(body, contentType, strict), "50MB")

	preupload := &OpenAIImagePreuploadRequest{Uploads: parsed.Uploads}
	require.ErrorContains(t, validateOpenAIImagePreuploadByteLimits(preupload), "50MB")
	_, err = (&OpenAIGatewayService{}).CreateOpenAIImagePreupload(context.Background(), nil, "", preupload)
	require.ErrorContains(t, err, "50MB")
	preupload.Uploads = []OpenAIImagesUpload{{Data: image[:openAIImageMaxUploadPartSize]}}
	require.NoError(t, validateOpenAIImagePreuploadByteLimits(preupload))
}

func TestParseGrokMediaRequest_MultipartKeepsUpload(t *testing.T) {
	runParseGrokMediaMultipartKeepsUpload(t, 1024)
}

func runParseGrokMediaMultipartKeepsUpload(t *testing.T, size int) {
	t.Helper()
	body, contentType, image := buildImagesEditMultipartBody(t, size)

	info := ParseGrokMediaRequest(contentType, body)
	require.Len(t, info.Uploads, 1)
	require.Equal(t, len(image), len(info.Uploads[0].Data))
}

func TestOpenAIReferenceInputSizeBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name     string
		limit    int
		label    string
		validate func(int) error
	}{
		{name: "image", limit: 50 << 20, label: "50MB", validate: validateOpenAIReferenceInputSize},
		{name: "text", limit: 20 << 20, label: "20MB", validate: validateOpenAIReferenceTextInputSize},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, tc.validate(tc.limit))
			require.ErrorContains(t, tc.validate(tc.limit+1), tc.label)
		})
	}
}

func TestOpenAIReferenceInputTextLimitsUseContent(t *testing.T) {
	runOpenAIReferenceInputTextLimitsUseContent(t, 32)
}

func runOpenAIReferenceInputTextLimitsUseContent(t *testing.T, size int) {
	t.Helper()
	data := bytes.Repeat([]byte{'a'}, size)
	if size <= openAIImageMaxTextPartSize {
		require.False(t, isOpenAIReferenceInputImage(data))
		limit, label := openAIReferenceInputByteLimit(data)
		require.Equal(t, openAIImageMaxTextPartSize, limit)
		require.Equal(t, "20MB", label)
		require.NoError(t, validateOpenAIReferenceInputDataSize(data))
		for _, field := range []string{"image", "file", "mask"} {
			upload := OpenAIImagesUpload{FieldName: field, FileName: "notes.txt", ContentType: "image/png", Data: data}
			inputs := []openAIReferenceInput{{FieldName: field, Upload: &upload}}
			require.NoError(t, validateOpenAIImageTaskReferenceByteLimits(&OpenAIImageTask{referenceInputs: inputs}))
			decoded, err := (&OpenAIGatewayService{}).decodeOpenAIReferenceInputs(context.Background(), inputs)
			require.NoError(t, err)
			require.Len(t, decoded, 1)
			require.Equal(t, data, decoded[0].Data)
		}
		return
	}
	require.NoError(t, validateOpenAIReferenceInputDataSize(data[:openAIImageMaxTextPartSize]))
	require.ErrorContains(t, validateOpenAIReferenceInputDataSize(data), "20MB")
	for _, field := range []string{"image", "file", "mask"} {
		t.Run(field, func(t *testing.T) {
			upload := OpenAIImagesUpload{FieldName: field, FileName: "notes.txt", ContentType: "image/png", Data: data}
			inputs := []openAIReferenceInput{{FieldName: field, Upload: &upload}}
			task := &OpenAIImageTask{referenceInputs: inputs}
			require.ErrorContains(t, validateOpenAIImageTaskReferenceByteLimits(task), "20MB")
			_, err := (&OpenAIGatewayService{}).decodeOpenAIReferenceInputs(context.Background(), inputs)
			require.ErrorContains(t, err, "20MB")
			for _, unlimitedImages := range []bool{false, true} {
				_, _, err := classifyOpenAIResponsesImagesReferencesWithImagePolicy(task, unlimitedImages)
				require.ErrorContains(t, err, "20MB")
			}
		})
	}

	encoded := base64.StdEncoding.EncodeToString(data)
	dataURL := "data:image/png;base64," + encoded
	for _, unlimitedImages := range []bool{false, true} {
		_, _, err := decodeOpenAIReferenceInputDataURLWithImagePolicy(dataURL, false, unlimitedImages)
		require.ErrorContains(t, err, "20MB")
	}
	require.ErrorContains(t, validateOpenAIImageTaskReferenceByteLimits(&OpenAIImageTask{
		referenceInputs: []openAIReferenceInput{{FieldName: "file", Value: dataURL}},
	}), "20MB")

	preupload := &OpenAIImagePreuploadRequest{Files: []OpenAIImagesUpload{{ContentType: "image/png", Data: data}}}
	require.ErrorContains(t, validateOpenAIImagePreuploadByteLimits(preupload), "20MB")
	_, err := (&OpenAIGatewayService{}).CreateOpenAIImagePreupload(context.Background(), nil, "", preupload)
	require.ErrorContains(t, err, "20MB")
	body := []byte(fmt.Sprintf(`{"files":[{"content":%q}]}`, encoded))
	_, err = (&OpenAIGatewayService{}).ParseOpenAIImagePreuploadRequest(context.Background(), body, "application/json")
	require.ErrorContains(t, err, "20MB")
}

func TestOpenAIReferenceInputGIFSignatureTextLimits(t *testing.T) {
	runOpenAIReferenceInputGIFSignatureTextLimits(t, 1024)
}

func runOpenAIReferenceInputGIFSignatureTextLimits(t *testing.T, size int) {
	t.Helper()
	data := bytes.Repeat([]byte{'a'}, size)
	copy(data, "GIF89a")
	require.Equal(t, "image/gif", http.DetectContentType(data))
	if size <= openAIImageMaxTextPartSize {
		// Small inputs use signature classification; full decoding remains stricter.
		require.True(t, isOpenAIReferenceInputImage(data))
		limit, label := openAIReferenceInputByteLimit(data)
		require.Equal(t, openAIImageMaxUploadPartSize, limit)
		require.Equal(t, "50MB", label)
		require.NoError(t, validateOpenAIReferenceInputDataSize(data))
		_, err := validateExcelReferenceImageBytes(data)
		require.Error(t, err)
		copy(data, "GIF89a\x01\x00\x01\x00\x00\x00\x00")
		require.NoError(t, validateOpenAIReferenceInputDataSize(data))
		_, err = validateExcelReferenceImageBytes(data)
		require.Error(t, err)
		copy(data, excelCollageTestUpload(t, 1, 1, color.Black).Data)
		_, err = validateExcelReferenceImageBytes(data)
		require.NoError(t, err)
		require.True(t, isOpenAIReferenceInputImage(data))
		require.NoError(t, validateOpenAIReferenceInputDataSize(data))
		body := []byte(fmt.Sprintf(`{"files":[{"content":%q}]}`, base64.StdEncoding.EncodeToString(data)))
		_, err = (&OpenAIGatewayService{}).ParseOpenAIImagePreuploadRequest(context.Background(), body, "application/json")
		require.NoError(t, err)
		return
	}
	require.ErrorContains(t, validateOpenAIReferenceInputDataSize(data), "20MB")

	for _, field := range []string{"image", "file"} {
		t.Run("multipart_"+field, func(t *testing.T) {
			body, contentType := buildOpenAIImagesMultipartTestBody(t,
				map[string]string{"model": "gpt-image-2", "prompt": "draw"},
				[]openAIImagesMultipartTestFile{{fieldName: field, fileName: "notes.txt", contentType: "image/gif", data: data}},
			)
			_, err := parseImagesEditMultipart(t, body, contentType)
			require.ErrorContains(t, err, "20MB")
			_, err = (&OpenAIGatewayService{}).ParseOpenAIImagePreuploadRequest(context.Background(), body, contentType)
			require.ErrorContains(t, err, "20MB")
		})
	}

	encoded := base64.StdEncoding.EncodeToString(data)
	dataURL := "data:image/gif;base64," + encoded
	for _, unlimitedImages := range []bool{false, true} {
		_, _, err := decodeOpenAIReferenceInputDataURLWithImagePolicy(dataURL, false, unlimitedImages)
		require.ErrorContains(t, err, "20MB")
		_, err = normalizeOpenAIImageDataURLWithImagePolicy(dataURL, unlimitedImages)
		require.ErrorContains(t, err, "20MB")
	}
	require.ErrorContains(t, validateOpenAIImageTaskReferenceByteLimits(&OpenAIImageTask{
		referenceInputs: []openAIReferenceInput{{FieldName: "file", Value: dataURL}},
	}), "20MB")
	body := []byte(fmt.Sprintf(`{"model":"gpt-image-2","prompt":"draw","image":%q}`, dataURL))
	_, err := parseImagesEditMultipart(t, body, "application/json")
	require.ErrorContains(t, err, "20MB")

	body = []byte(fmt.Sprintf(`{"files":[{"content":%q}]}`, encoded))
	_, err = (&OpenAIGatewayService{}).ParseOpenAIImagePreuploadRequest(context.Background(), body, "application/json")
	require.ErrorContains(t, err, "20MB")

	// A bounded, plausible GIF header still needs a valid compressed payload.
	copy(data, "GIF89a\x01\x00\x01\x00\x00\x00\x00")
	require.ErrorContains(t, validateOpenAIReferenceInputDataSize(data), "20MB")

	// Inline content is a text field even when its bytes form a valid image.
	copy(data, excelCollageTestUpload(t, 1, 1, color.Black).Data)
	require.NoError(t, validateOpenAIReferenceInputDataSize(data))
	body = []byte(fmt.Sprintf(`{"files":[{"content":%q}]}`, base64.StdEncoding.EncodeToString(data)))
	_, err = (&OpenAIGatewayService{}).ParseOpenAIImagePreuploadRequest(context.Background(), body, "application/json")
	require.ErrorContains(t, err, "20MB")
}
