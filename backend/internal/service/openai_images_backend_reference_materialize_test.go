package service

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/imroc/req/v3"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestOpenAIImageBackendReferenceMaterialize_AllPreuploadSkipsUploadChain(t *testing.T) {
	var uploadChainCalls atomic.Int32
	client := newOpenAIImageTestReqClient(t, func(req *http.Request) (*http.Response, error) {
		uploadChainCalls.Add(1)
		return nil, fmt.Errorf("unexpected preupload materialize upload request: %s %s", req.Method, req.URL.String())
	})

	binding := &OpenAIImagePreuploadBinding{FilesByRefID: map[string]openAIUploadedImage{
		"imgref_source": {
			FieldName: "image",
			FileID:    "upstream-source-file",
			FileName:  "source.png",
			FileSize:  1234,
			MimeType:  "image/png",
			Width:     64,
			Height:    32,
		},
		"imgref_mask": {
			FieldName: "mask",
			FileID:    "upstream-mask-file",
			FileName:  "mask.png",
			FileSize:  4321,
			MimeType:  "image/png",
			Width:     64,
			Height:    32,
		},
	}}

	uploaded, err := (&OpenAIGatewayService{}).materializeOpenAIBackendReferenceInputs(context.Background(), client, http.Header{}, []openAIReferenceInput{
		{FieldName: "image", RefID: "imgref_source"},
		{FieldName: "mask", Value: openAIImagePreuploadRefScheme + "imgref_mask"},
	}, binding)
	require.NoError(t, err)
	require.Zero(t, uploadChainCalls.Load())
	require.Equal(t, []string{"upstream-source-file", "upstream-mask-file"}, collectOpenAIBackendMaterializedFileIDs(uploaded))
	require.Equal(t, "source.png", uploaded[0].FileName)
	require.Equal(t, "mask.png", uploaded[1].FileName)
}

func TestOpenAIImageBackendReferenceMaterialize_MixedPreuploadAndRawPreservesReferenceOrder(t *testing.T) {
	var createUploadCalls atomic.Int32
	client := newOpenAIImageTestReqClient(t, func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodPost && req.URL.String() == openAIChatGPTFilesURL:
			body, err := io.ReadAll(req.Body)
			require.NoError(t, err)
			createUploadCalls.Add(1)
			switch fileName := gjson.GetBytes(body, "file_name").String(); fileName {
			case "raw-one.png":
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"file_id":"raw-file-one","upload_url":"https://upload.example.com/raw-file-one"}`)), nil
			case "raw-two.png":
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"file_id":"raw-file-two","upload_url":"https://upload.example.com/raw-file-two"}`)), nil
			default:
				return nil, fmt.Errorf("unexpected upload slot file_name: %q", fileName)
			}
		case req.Method == http.MethodPut && req.URL.String() == "https://upload.example.com/raw-file-one":
			return newOpenAIImageTestHTTPResponse(req, http.StatusCreated, nil, []byte(`{"ok":true}`)), nil
		case req.Method == http.MethodPut && req.URL.String() == "https://upload.example.com/raw-file-two":
			return newOpenAIImageTestHTTPResponse(req, http.StatusCreated, nil, []byte(`{"ok":true}`)), nil
		case req.Method == http.MethodPost && req.URL.String() == openAIChatGPTFilesURL+"/raw-file-one/uploaded":
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{}`)), nil
		case req.Method == http.MethodPost && req.URL.String() == openAIChatGPTFilesURL+"/raw-file-two/uploaded":
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{}`)), nil
		default:
			return nil, fmt.Errorf("unexpected upload request: %s %s", req.Method, req.URL.String())
		}
	})

	binding := &OpenAIImagePreuploadBinding{FilesByRefID: map[string]openAIUploadedImage{
		"imgref_first": {
			FieldName: "image",
			FileID:    "upstream-first",
			FileName:  "first.png",
			FileSize:  100,
			MimeType:  "image/png",
		},
		"imgref_second": {
			FieldName: "image",
			FileID:    "upstream-second",
			FileName:  "second.png",
			FileSize:  200,
			MimeType:  "image/png",
		},
	}}

	uploaded, err := (&OpenAIGatewayService{}).materializeOpenAIBackendReferenceInputs(context.Background(), client, http.Header{"User-Agent": []string{"test-agent"}}, []openAIReferenceInput{
		{FieldName: "image", RefID: "imgref_first"},
		{FieldName: "image", Upload: &OpenAIImagesUpload{FieldName: "image", FileName: "raw-one.png", ContentType: "image/png", Data: []byte("raw-one"), Width: 1, Height: 1}},
		{FieldName: "image", Value: openAIImagePreuploadRefScheme + "imgref_second"},
		{FieldName: "image", Upload: &OpenAIImagesUpload{FieldName: "image", FileName: "raw-two.png", ContentType: "image/png", Data: []byte("raw-two"), Width: 1, Height: 1}},
	}, binding)
	require.NoError(t, err)
	require.Equal(t, int32(2), createUploadCalls.Load())
	require.Equal(t, []string{"upstream-first", "raw-file-one", "upstream-second", "raw-file-two"}, collectOpenAIBackendMaterializedFileIDs(uploaded))
}

func TestOpenAIImageBackendReferenceMaterialize_UploadDecodeCacheUsesUploadData(t *testing.T) {
	req := &OpenAIImagesRequest{}
	svc := &OpenAIGatewayService{}

	firstDecoded, err := svc.decodeOpenAIReferenceInputsForRequest(context.Background(), req, []openAIReferenceInput{
		{FieldName: "image", Upload: &OpenAIImagesUpload{FieldName: "image", FileName: "same.png", ContentType: "image/png", Data: []byte("first-data")}},
	})
	require.NoError(t, err)
	secondDecoded, err := svc.decodeOpenAIReferenceInputsForRequest(context.Background(), req, []openAIReferenceInput{
		{FieldName: "image", Upload: &OpenAIImagesUpload{FieldName: "image", FileName: "same.png", ContentType: "image/png", Data: []byte("second-data")}},
	})
	require.NoError(t, err)
	require.Len(t, firstDecoded, 1)
	require.Len(t, secondDecoded, 1)
	require.Equal(t, []byte("first-data"), firstDecoded[0].Data)
	require.Equal(t, []byte("second-data"), secondDecoded[0].Data)
}

func TestOpenAIImageBackendReferenceMaterialize_RemoteURLDecodeWithNilContext(t *testing.T) {
	referenceServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodGet, r.Method)
		w.Header().Set("Content-Type", "image/png")
		_, err := w.Write([]byte("remote-reference-png"))
		require.NoError(t, err)
	}))
	t.Cleanup(referenceServer.Close)

	svc := &OpenAIGatewayService{httpUpstream: openAIImageMaterializeTestHTTPUpstream{client: referenceServer.Client()}}

	var decoded []OpenAIImagesUpload
	require.NotPanics(t, func() {
		var err error
		decoded, err = svc.decodeOpenAIReferenceInputsForRequest(nil, &OpenAIImagesRequest{}, []openAIReferenceInput{{FieldName: "image", Value: referenceServer.URL + "/reference.png"}})
		require.NoError(t, err)
	})
	require.Len(t, decoded, 1)
	require.Equal(t, []byte("remote-reference-png"), decoded[0].Data)
	require.Equal(t, "image/png", decoded[0].ContentType)
}

func TestOpenAIImageBackendReferenceMaterialize_RemoteURLReuseDecodedInputAcrossSameRequest(t *testing.T) {
	var referenceDownloadCalls atomic.Int32
	referenceServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodGet, r.Method)
		referenceDownloadCalls.Add(1)
		w.Header().Set("Content-Type", "image/png")
		_, err := w.Write([]byte("remote-reference-png"))
		require.NoError(t, err)
	}))
	t.Cleanup(referenceServer.Close)

	var createUploadCalls atomic.Int32
	client := newOpenAIImageTestReqClient(t, func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodPost && req.URL.String() == openAIChatGPTFilesURL:
			call := createUploadCalls.Add(1)
			fileID := fmt.Sprintf("remote-file-%d", call)
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(fmt.Sprintf(`{"file_id":%q,"upload_url":"https://upload.example.com/%s"}`, fileID, fileID))), nil
		case req.Method == http.MethodPut && (req.URL.String() == "https://upload.example.com/remote-file-1" || req.URL.String() == "https://upload.example.com/remote-file-2"):
			return newOpenAIImageTestHTTPResponse(req, http.StatusCreated, nil, []byte(`{"ok":true}`)), nil
		case req.Method == http.MethodPost && (req.URL.String() == openAIChatGPTFilesURL+"/remote-file-1/uploaded" || req.URL.String() == openAIChatGPTFilesURL+"/remote-file-2/uploaded"):
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{}`)), nil
		default:
			return nil, fmt.Errorf("unexpected upload request: %s %s", req.Method, req.URL.String())
		}
	})

	parsed := &OpenAIImagesRequest{InputImageURLs: []string{referenceServer.URL + "/reference.png"}}
	svc := &OpenAIGatewayService{httpUpstream: openAIImageMaterializeTestHTTPUpstream{client: referenceServer.Client()}}

	firstUploaded, err := svc.buildOpenAIBackendReferenceUploadedImages(context.Background(), client, http.Header{"User-Agent": []string{"test-agent"}}, parsed, 0)
	require.NoError(t, err)
	secondUploaded, err := svc.buildOpenAIBackendReferenceUploadedImages(context.Background(), client, http.Header{"User-Agent": []string{"test-agent"}}, parsed, 0)
	require.NoError(t, err)

	require.Equal(t, int32(1), referenceDownloadCalls.Load())
	require.Equal(t, int32(2), createUploadCalls.Load())
	require.Equal(t, []string{"remote-file-1"}, collectOpenAIBackendMaterializedFileIDs(firstUploaded))
	require.Equal(t, []string{"remote-file-2"}, collectOpenAIBackendMaterializedFileIDs(secondUploaded))
}

func TestOpenAIImageBackendReferenceMaterialize_ConversationRequestUsesPreuploadAttachmentMetadata(t *testing.T) {
	conversationRequest := buildOpenAIImageConversationRequest(&OpenAIImagesRequest{Prompt: "edit the reference"}, "parent-msg", []openAIUploadedImage{{
		FieldName: "image",
		FileID:    "upstream-preupload-file",
		FileName:  "source.png",
		FileSize:  1234,
		MimeType:  "image/png",
		Width:     640,
		Height:    480,
	}}, "auto")
	conversationBody := marshalOpenAIImagesTestJSON(t, conversationRequest)

	require.Equal(t, "file-service://upstream-preupload-file", gjson.GetBytes(conversationBody, "messages.0.content.parts.0.asset_pointer").String())
	require.Equal(t, "upstream-preupload-file", gjson.GetBytes(conversationBody, "messages.0.metadata.attachments.0.id").String())
	require.Equal(t, "upstream-preupload-file", gjson.GetBytes(conversationBody, "messages.0.metadata.attachments.0.upstream_file_id").String())
	require.Equal(t, "image/png", gjson.GetBytes(conversationBody, "messages.0.metadata.attachments.0.mimeType").String())
	require.Equal(t, "source.png", gjson.GetBytes(conversationBody, "messages.0.metadata.attachments.0.name").String())
	require.Equal(t, int64(1234), gjson.GetBytes(conversationBody, "messages.0.metadata.attachments.0.size").Int())
}

func TestOpenAIImageBackendReferenceMaterialize_BareBase64UsesDecodedUploadBytes(t *testing.T) {
	encoded := openAIImagesTestPNGBase64
	task, err := ParseOpenAIResponsesImageTask([]byte(`{"model":"gpt-image-2","input":[{"role":"user","content":[{"type":"input_image","image_url":"` + encoded + `"},{"type":"input_text","text":"edit"}]}]}`))
	require.NoError(t, err)
	require.Equal(t, "data:image/png;base64,"+encoded, task.InputImageURLs[0])

	req := task.ToImagesRequest()
	references, err := collectOpenAIReferenceInputs(req)
	require.NoError(t, err)
	decoded, err := (&OpenAIGatewayService{}).decodeOpenAIReferenceInputsForRequest(context.Background(), req, references)
	require.NoError(t, err)
	require.Len(t, decoded, 1)
	want, err := base64.StdEncoding.DecodeString(encoded)
	require.NoError(t, err)
	require.Equal(t, want, decoded[0].Data)
	require.NotEqual(t, encoded, string(decoded[0].Data))
}

func TestForwardOpenAIImageToBackend_PreuploadReferencesSkipUploadChainAndUseUpstreamIDs(t *testing.T) {
	var conversationBody []byte
	var conversationUserID string
	var inputUploadChainCalls atomic.Int32
	client := newOpenAIImageTestReqClient(t, func(req *http.Request) (*http.Response, error) {
		switch req.URL.String() {
		case openAIChatGPTStartURL:
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/html"}}, nil), nil
		case openAIChatGPTChatRequirementsURL:
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"token":"chat-token","arkose":{"required":false},"proofofwork":{"required":false}}`)), nil
		case openAIChatGPTConversationPrepareURL:
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"conduit_token":"conduit-token"}`)), nil
		case openAIChatGPTFilesURL:
			inputUploadChainCalls.Add(1)
			return nil, fmt.Errorf("preuploaded references must not create backend upload slots")
		case openAIChatGPTConversationURL:
			conversationUserID = openAIImageBackendTestRequestUserID(t, req)
			body, err := io.ReadAll(req.Body)
			require.NoError(t, err)
			conversationBody = body
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/event-stream"}}, openAIImageBackendTestConversationSSE(false, "conv_preupload", conversationUserID)), nil
		case "https://chatgpt.com/backend-api/conversation/conv_preupload":
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, openAIImageBackendTestConversationDetail("conv_preupload", conversationUserID)), nil
		case openAIChatGPTFilesURL + "/output-image/download":
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"download_url":"https://files.oaiusercontent.com/generated-preupload.png"}`)), nil
		case "https://files.oaiusercontent.com/generated-preupload.png":
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"image/png"}}, openAIImageBackendTestPNG(t)), nil
		default:
			return nil, fmt.Errorf("unexpected backend request: %s %s", req.Method, req.URL.String())
		}
	})
	withOpenAIWebBackendAPIClientFactory(t, func(proxyURL string) (*req.Client, error) {
		return client, nil
	})

	task := &OpenAIImageTask{
		Downstream:       OpenAIImageProtocolImages,
		Model:            "gpt-image-2",
		Prompt:           "edit the reference",
		Endpoint:         openAIImagesEditsEndpoint,
		InputImageURLs:   []string{openAIImagePreuploadRefScheme + "imgref_source", openAIImagePreuploadRefScheme + "imgref_style"},
		ResponseFormat:   "b64_json",
		ImagesCapability: OpenAIImagesCapabilityBasic,
		N:                1,
	}
	task.SetOpenAIImagePreuploadBinding(&OpenAIImagePreuploadBinding{AccountID: 120, FilesByRefID: map[string]openAIUploadedImage{
		"imgref_source": {
			FieldName: "image",
			FileID:    "upstream-source-file",
			FileName:  "source.png",
			FileSize:  111,
			MimeType:  "image/png",
		},
		"imgref_style": {
			FieldName: "image",
			FileID:    "upstream-style-file",
			FileName:  "style.png",
			FileSize:  222,
			MimeType:  "image/png",
		},
	}})

	result, err := (&OpenAIGatewayService{}).ForwardOpenAIImageToBackend(context.Background(), testOpenAIImageBackendAccount(), task, "")
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Zero(t, inputUploadChainCalls.Load())
	require.Equal(t, "file-service://upstream-source-file", gjson.GetBytes(conversationBody, "messages.0.content.parts.0.asset_pointer").String())
	require.Equal(t, "file-service://upstream-style-file", gjson.GetBytes(conversationBody, "messages.0.content.parts.1.asset_pointer").String())
	require.Equal(t, "upstream-source-file", gjson.GetBytes(conversationBody, "messages.0.metadata.attachments.0.upstream_file_id").String())
	require.Equal(t, "source.png", gjson.GetBytes(conversationBody, "messages.0.metadata.attachments.0.name").String())
	require.Equal(t, int64(111), gjson.GetBytes(conversationBody, "messages.0.metadata.attachments.0.size").Int())
	require.Equal(t, "image/png", gjson.GetBytes(conversationBody, "messages.0.metadata.attachments.0.mimeType").String())
	require.Equal(t, "upstream-style-file", gjson.GetBytes(conversationBody, "messages.0.metadata.attachments.1.upstream_file_id").String())
	require.Equal(t, openAIImageBackendTestPNGBase64, result.Images[0].B64JSON)
}

type openAIImageMaterializeTestHTTPUpstream struct {
	client *http.Client
}

func (u openAIImageMaterializeTestHTTPUpstream) Do(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	return u.client.Do(req)
}

func (u openAIImageMaterializeTestHTTPUpstream) DoWithTLS(req *http.Request, proxyURL string, accountID int64, accountConcurrency int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(req, proxyURL, accountID, accountConcurrency)
}

func collectOpenAIBackendMaterializedFileIDs(uploaded []openAIUploadedImage) []string {
	ids := make([]string, 0, len(uploaded))
	for _, item := range uploaded {
		ids = append(ids, item.FileID)
	}
	return ids
}
