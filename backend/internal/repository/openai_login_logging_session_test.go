package repository

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestOpenAILoginLoggingSessionEmitsRequestAndResponse(t *testing.T) {
	base := newFakeOpenAILoginHTTPSession(t)
	base.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		require.Equal(t, "https://example.test/path", req.URL)
		return &openAILoginHTTPResponse{
			StatusCode: http.StatusFound,
			URL:        "https://example.test/next",
			Headers:    http.Header{"Location": []string{"/done"}, "Set-Cookie": []string{"secret=1"}},
			Body:       "abcdefghijklmnopqrstuvwxyz0123456789",
			JSON:       map[string]any{"access_token": "secret-token", "ok": true},
		}, nil
	}

	var events []service.OpenAILoginFlowLogEvent
	ctx := service.WithOpenAILoginFlowLogger(context.Background(), service.OpenAILoginFlowLoggerFunc(func(_ context.Context, event service.OpenAILoginFlowLogEvent) {
		events = append(events, event)
	}))
	session := newOpenAILoginLoggingSession(ctx, base, "create")

	resp, err := session.Get(ctx, openAILoginHTTPRequest{
		URL:   "https://example.test/path",
		Query: url.Values{"code": []string{"123456"}, "safe": []string{"value"}},
		Headers: http.Header{
			"Authorization": []string{"Bearer secret"},
			"Accept":        []string{"application/json"},
		},
	})

	require.NoError(t, err)
	require.Equal(t, http.StatusFound, resp.StatusCode)
	require.Len(t, events, 2)
	require.Equal(t, "request", events[0].Type)
	require.Equal(t, "GET", events[0].Method)
	require.Equal(t, "https://example.test/path", events[0].URL)
	require.Equal(t, "http", events[0].Phase)
	require.Equal(t, "create", events[0].Metadata["flow"])
	request := events[0].Request.(map[string]any)
	require.Equal(t, "[REDACTED]", request["query"].(map[string]any)["code"])
	require.Equal(t, "value", request["query"].(map[string]any)["safe"])
	require.Equal(t, "[REDACTED]", request["headers"].(map[string]any)["Authorization"])
	require.Equal(t, "application/json", request["headers"].(map[string]any)["Accept"])

	require.Equal(t, "response", events[1].Type)
	require.Equal(t, http.StatusFound, *events[1].Status)
	response := events[1].Response.(map[string]any)
	require.Equal(t, "https://example.test/next", response["url"])
	require.Equal(t, "/done", response["location"])
	require.Equal(t, "[REDACTED]", response["headers"].(map[string]any)["Set-Cookie"])
	require.Equal(t, "[REDACTED]", response["json"].(map[string]any)["access_token"])
	require.Contains(t, response["body_snippet"], "abcdefghijklmnopqrstuvwxyz")
}

func TestOpenAILoginLoggingSessionRedactsSensitiveURLAndBodySnippet(t *testing.T) {
	base := newFakeOpenAILoginHTTPSession(t)
	base.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		return &openAILoginHTTPResponse{
			StatusCode: http.StatusOK,
			URL:        "https://example.test/callback?code=secret-code&state=ok",
			Body:       "token=secret-token&safe=value",
		}, nil
	}

	var events []service.OpenAILoginFlowLogEvent
	ctx := service.WithOpenAILoginFlowLogger(context.Background(), service.OpenAILoginFlowLoggerFunc(func(_ context.Context, event service.OpenAILoginFlowLogEvent) {
		events = append(events, event)
	}))
	session := newOpenAILoginLoggingSession(ctx, base, "oauth")
	_, err := session.Get(ctx, openAILoginHTTPRequest{URL: "https://example.test/start?access_token=secret-token&safe=value"})

	require.NoError(t, err)
	require.Len(t, events, 2)
	require.Equal(t, "https://example.test/start?access_token=%5BREDACTED%5D&safe=value", events[0].URL)
	request := events[0].Request.(map[string]any)
	require.Equal(t, "https://example.test/start?access_token=%5BREDACTED%5D&safe=value", request["url"])
	response := events[1].Response.(map[string]any)
	require.Equal(t, "https://example.test/callback?code=%5BREDACTED%5D&state=%5BREDACTED%5D", response["url"])
	require.Equal(t, "[REDACTED]", response["body_snippet"])
}

func TestOpenAILoginFlowPhaseRedactsSensitiveMetadataURLs(t *testing.T) {
	var events []service.OpenAILoginFlowLogEvent
	ctx := service.WithOpenAILoginFlowLogger(context.Background(), service.OpenAILoginFlowLoggerFunc(func(_ context.Context, event service.OpenAILoginFlowLogEvent) {
		events = append(events, event)
	}))

	emitOpenAILoginFlowPhase(ctx, "oauth", "callback", "callback reached", map[string]string{
		"current_url":  "https://example.test/callback?code=secret-code&state=ok",
		"continue_url": "/callback?access_token=secret-token&safe=value",
		"safe":         "value",
	})

	require.Len(t, events, 1)
	metadata := events[0].Metadata
	require.Equal(t, "https://example.test/callback?code=%5BREDACTED%5D&state=%5BREDACTED%5D", metadata["current_url"])
	require.Equal(t, "/callback?access_token=%5BREDACTED%5D&safe=value", metadata["continue_url"])
	require.Equal(t, "value", metadata["safe"])
}

func TestOpenAILoginLoggingSessionPreservesDiagnosticOTPErrorResponse(t *testing.T) {
	base := newFakeOpenAILoginHTTPSession(t)
	base.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		return fakeOpenAILoginJSONResponse(req.URL, http.StatusUnauthorized, map[string]any{
			"error": map[string]any{
				"code":    "wrong_email_otp_code",
				"message": "Wrong code. Please check it and try again.",
			},
		}), nil
	}

	var events []service.OpenAILoginFlowLogEvent
	ctx := service.WithOpenAILoginFlowLogger(context.Background(), service.OpenAILoginFlowLoggerFunc(func(_ context.Context, event service.OpenAILoginFlowLogEvent) {
		events = append(events, event)
	}))
	session := newOpenAILoginLoggingSession(ctx, base, "create")

	_, err := session.PostJSON(ctx, openAILoginHTTPRequest{URL: "https://auth.openai.com/api/accounts/email-otp/validate"})

	require.NoError(t, err)
	require.Len(t, events, 2)
	response := events[1].Response.(map[string]any)
	responseJSON := response["json"].(map[string]any)
	errorJSON := responseJSON["error"].(map[string]any)
	require.Equal(t, "wrong_email_otp_code", errorJSON["code"])
	require.Equal(t, "Wrong code. Please check it and try again.", errorJSON["message"])
	require.Contains(t, response["body_snippet"], "wrong_email_otp_code")
}

func TestOpenAILoginLoggingSessionRedactsFormJSONAndErrors(t *testing.T) {
	base := newFakeOpenAILoginHTTPSession(t)
	base.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		return nil, errors.New("network down with token secret")
	}

	var events []service.OpenAILoginFlowLogEvent
	ctx := service.WithOpenAILoginFlowLogger(context.Background(), service.OpenAILoginFlowLoggerFunc(func(_ context.Context, event service.OpenAILoginFlowLogEvent) {
		events = append(events, event)
	}))
	session := newOpenAILoginLoggingSession(ctx, base, "oauth")
	_, err := session.PostJSON(ctx, openAILoginHTTPRequest{
		URL:  "https://example.test/login",
		Form: url.Values{"password": []string{"p@ss"}},
		JSON: map[string]any{"otp": "123456", "nested": map[string]any{"refresh_token": "secret", "name": "safe"}},
	})

	require.Error(t, err)
	require.Len(t, events, 2)
	request := events[0].Request.(map[string]any)
	require.Equal(t, "[REDACTED]", request["form"].(map[string]any)["password"])
	jsonBody := request["json"].(map[string]any)
	require.Equal(t, "[REDACTED]", jsonBody["otp"])
	require.Equal(t, "[REDACTED]", jsonBody["nested"].(map[string]any)["refresh_token"])
	require.Equal(t, "safe", jsonBody["nested"].(map[string]any)["name"])
	require.Equal(t, "error", events[1].Type)
	require.Equal(t, "error", events[1].Level)
	require.NotContains(t, events[1].Message, "secret")
}
