package handler

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/exceldashboard"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

func TestExcelDashboardRecordsSelectedFunctionOutputValidation(t *testing.T) {
	for _, test := range []struct {
		name, body, path, message string
	}{
		{"missing call ID", `{"input":[{"type":"function_call_output","output":"hello"}]}`, "input[].call_id", "requires call_id"},
		{"missing item reference", `{"input":[{"type":"function_call_output","call_id":"call_1","output":"hello"}]}`, "input[].id", "requires item_reference"},
	} {
		t.Run(test.name, func(t *testing.T) {
			store, err := exceldashboard.Open(t.TempDir())
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, store.Close()) })
			router := gin.New()
			h := &OpenAIGatewayHandler{}
			router.POST("/v1/responses", store.Middleware(exceldashboard.CaptureText), func(c *gin.Context) {
				body, err := io.ReadAll(c.Request.Body)
				require.NoError(t, err)
				exceldashboard.SetClientRequest(c.Request.Context(), body, "application/json")
				exceldashboard.Start(c.Request.Context(), 21, "Excel shadow")
				require.False(t, h.validateFunctionCallOutputRequest(c, body, zap.NewNop()))
			})
			client := httptest.NewRecorder()
			router.ServeHTTP(client, httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(test.body)))
			require.Equal(t, http.StatusBadRequest, client.Code)
			require.Contains(t, client.Body.String(), test.message)
			page, err := store.List(t.Context(), false, "", 1, 10)
			require.NoError(t, err)
			require.Len(t, page.Items, 1)
			detail, err := store.Detail(t.Context(), page.Items[0].ID)
			require.NoError(t, err)
			require.EqualValues(t, 21, detail.AccountID)
			require.False(t, detail.HasError)
			errorsPage, err := store.List(t.Context(), true, "", 1, 10)
			require.NoError(t, err)
			require.Empty(t, errorsPage.Items)
			require.Empty(t, detail.Attempts)
			require.Len(t, detail.Errors, 1)
			require.Equal(t, "request.function_call_output", detail.Errors[0].Stage)
			require.Equal(t, test.path, detail.Errors[0].Path)
			require.Contains(t, detail.Errors[0].Message, test.message)
		})
	}
}
