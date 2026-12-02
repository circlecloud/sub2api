//go:build unit

package service

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestSIWCAccountTestTextAttachmentsUsePublicInput(t *testing.T) {
	account := siwcProbeTestAccount(741)
	image := "data:image/png;base64,aW1hZ2U="
	service, upstream := newSIWCProbeTestService(t, newSIWCProbeTestRepo(account), func(w http.ResponseWriter, r *http.Request) {
		if serveSIWCProbeTestCatalog(w, r, siwcProbeTestCatalog()) {
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, siwcProbeTestCompleted("attachments received"))
	})
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/account-test", nil)
	err := service.TestAccountConnection(c, account.ID, "siwc-text", "describe these attachments", AccountTestModeDefault, AccountTestOptions{ImageDataURLs: []string{image}, TextFiles: []AccountTestTextFile{accountAttachmentText("notes.txt", "synthetic file content")}})
	require.NoError(t, err)
	require.Contains(t, recorder.Body.String(), `"success":true`)
	requests := upstream.inferenceRequests()
	require.Len(t, requests, 1)
	request := requests[0]
	assertSIWCProbeWire(t, request, account.GetCredential("access_token"), "siwc-text")
	require.Equal(t, image, gjson.GetBytes(request.body, `input.0.content.#(type=="input_image").image_url`).String())
	require.Contains(t, string(request.body), "notes.txt")
	require.Contains(t, string(request.body), "synthetic file content")
	require.Contains(t, string(request.body), "describe these attachments")
}
