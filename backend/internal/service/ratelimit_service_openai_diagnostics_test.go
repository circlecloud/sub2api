package service

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type openAI403DiagnosticAccountRepo struct {
	AccountRepository
	setErrorMsg string
}

func (r *openAI403DiagnosticAccountRepo) SetError(_ context.Context, _ int64, msg string) error {
	r.setErrorMsg = msg
	return nil
}

func (r *openAI403DiagnosticAccountRepo) SetTempUnschedulable(_ context.Context, _ int64, _ time.Time, reason string) error {
	r.setErrorMsg = reason
	return nil
}

func TestRateLimitService_HandleUpstreamError_403LogsUpstreamDiagnostics(t *testing.T) {
	sink, cleanup := captureStructuredLog(t)
	t.Cleanup(cleanup)

	repo := &openAI403DiagnosticAccountRepo{}
	rateLimitService := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
	gateway := &OpenAIGatewayService{rateLimitService: rateLimitService}
	account := &Account{ID: 9301, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	statusErr := &openAIImageStatusError{
		StatusCode: http.StatusForbidden,
		Message:    "upstream forbidden",
		ResponseHeaders: http.Header{
			"x-request-id": []string{"upstream-request-1"},
		},
		ResponseBody: []byte(`{"error":{"message":"upstream forbidden"}}`),
		URL:          "https://chatgpt.com/backend-api/conversation?signature=secret#frag",
		Phase:        "chat_requirements",
	}

	_ = gateway.wrapOpenAIImageBackendError(context.Background(), nil, account, statusErr)

	var diagnosticMessage string
	sink.mu.Lock()
	for _, event := range sink.events {
		if event != nil && strings.Contains(event.Message, "[HandleUpstreamErrorRaw]") {
			diagnosticMessage = event.Message
			break
		}
	}
	sink.mu.Unlock()
	require.NotEmpty(t, diagnosticMessage)
	require.Contains(t, diagnosticMessage, "status=403")
	require.Contains(t, diagnosticMessage, "upstream_url=https://chatgpt.com/backend-api/conversation")
	require.NotContains(t, diagnosticMessage, "signature=secret")
	require.NotContains(t, diagnosticMessage, "#frag")
	require.Contains(t, diagnosticMessage, "phase=chat_requirements")
}
