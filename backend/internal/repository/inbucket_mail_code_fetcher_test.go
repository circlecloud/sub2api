package repository

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestInbucketMailCodeFetcherListMessagesAndGetMessage(t *testing.T) {
	requested := make(chan string, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requested <- r.Method + " " + r.URL.EscapedPath()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.EscapedPath() {
		case "/api/v1/mailbox/user%2Balias":
			_, _ = w.Write([]byte(`[
				{
					"id":"msg-1",
					"mailbox":"user+alias",
					"from":"OpenAI <noreply@openai.com>",
					"to":["user@example.com"],
					"subject":"Your OpenAI code is 123456",
					"date":"2026-05-02T12:34:56Z",
					"size":123,
					"seen":true,
					"header":{"x-test":"ok"}
				},
				{
					"ID":"msg-2",
					"To":"other@example.com",
					"Subject":"fallback fields",
					"Date":"Sat, 02 May 2026 12:35:00 +0000"
				}
			]`))
		case "/api/v1/mailbox/user%2Balias/msg-1":
			_, _ = w.Write([]byte(`{
				"id":"msg-1",
				"from":{"mailbox":"noreply","host":"openai.com","name":"OpenAI"},
				"to":[{"mailbox":"user","host":"example.com"}],
				"subject":"Login code",
				"date":1777725296000,
				"size":456,
				"body":{"text":"code is 123456","html":"<p>123456</p>"},
				"header":{"x-message-id":"abc"}
			}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	fetcher := NewInbucketMailCodeFetcher()
	provider := &service.MailCodeProvider{Type: service.MailCodeProviderTypeInbucket, Config: map[string]any{"base_url": srv.URL + "/"}}

	summaries, err := fetcher.ListMessages(context.Background(), provider, "user+alias")
	require.NoError(t, err)
	require.Len(t, summaries, 2)
	require.Equal(t, "msg-1", summaries[0].ID)
	require.Equal(t, "OpenAI <noreply@openai.com>", summaries[0].From)
	require.Equal(t, []string{"user@example.com"}, summaries[0].To)
	require.Equal(t, "Your OpenAI code is 123456", summaries[0].Subject)
	require.NotNil(t, summaries[0].Date)
	require.Equal(t, int64(123), summaries[0].Size)
	require.True(t, summaries[0].Seen)
	require.Equal(t, "ok", summaries[0].Raw["header"].(map[string]any)["x-test"])
	require.Equal(t, "msg-2", summaries[1].ID)
	require.Equal(t, []string{"other@example.com"}, summaries[1].To)
	require.NotNil(t, summaries[1].Date)

	message, err := fetcher.GetMessage(context.Background(), provider, "user+alias", "msg-1")
	require.NoError(t, err)
	require.Equal(t, "msg-1", message.ID)
	require.Equal(t, "OpenAI <noreply@openai.com>", message.From)
	require.Equal(t, []string{"user@example.com"}, message.To)
	require.Equal(t, "code is 123456", message.Text)
	require.Equal(t, "<p>123456</p>", message.HTML)
	require.NotNil(t, message.Date)
	require.Equal(t, int64(456), message.Size)
	require.Equal(t, "abc", message.RawMessage["header"].(map[string]any)["x-message-id"])

	require.Equal(t, "GET /api/v1/mailbox/user%2Balias", <-requested)
	require.Equal(t, "GET /api/v1/mailbox/user%2Balias/msg-1", <-requested)
}

func TestInbucketMailCodeFetcherParsesWrappedMessageLists(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/api/v1/mailbox/wrapped", r.URL.EscapedPath())
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"messages":[{"id":"wrapped-1","subject":"hello"}]}`))
	}))
	defer srv.Close()

	fetcher := NewInbucketMailCodeFetcher()
	messages, err := fetcher.ListMessages(context.Background(), inbucketTestProvider(srv.URL), "wrapped")
	require.NoError(t, err)
	require.Len(t, messages, 1)
	require.Equal(t, "wrapped-1", messages[0].ID)
	require.Equal(t, "hello", messages[0].Subject)
}

func TestInbucketMailCodeFetcherPreservesRawOnPartialParse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":123,"subject":{"unexpected":true},"body":{"text":777},"date":"not-a-date"}`))
	}))
	defer srv.Close()

	fetcher := NewInbucketMailCodeFetcher()
	message, err := fetcher.GetMessage(context.Background(), inbucketTestProvider(srv.URL), "box", "123")
	require.NoError(t, err)
	require.Equal(t, "123", message.ID)
	require.Empty(t, message.Subject)
	require.Empty(t, message.Text)
	require.Nil(t, message.Date)
	require.NotNil(t, message.RawMessage)
	require.Equal(t, float64(123), message.RawMessage["id"])
}

func TestInbucketMessageSummaryLooksLikeOpenAIOTP(t *testing.T) {
	tests := []struct {
		name    string
		summary service.MailCodeMessageSummary
		want    bool
	}{
		{name: "openai sender", summary: service.MailCodeMessageSummary{From: "OpenAI <noreply@openai.com>", Subject: "Your code"}, want: true},
		{name: "auth0 sign-in", summary: service.MailCodeMessageSummary{From: "Auth0 <no-reply@auth0.com>", Subject: "Your sign-in confirmation"}, want: true},
		{name: "chinese dynamic code", summary: service.MailCodeMessageSummary{Subject: "登录动态验证码"}, want: true},
		{name: "unrelated", summary: service.MailCodeMessageSummary{Subject: "invoice 123456"}, want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, inbucketMessageSummaryLooksLikeOpenAIOTP(tt.summary))
		})
	}
}

func TestInbucketExtractOpenAIOTP(t *testing.T) {
	tests := []struct {
		name string
		text string
		want string
	}{
		{name: "bare six digits", text: "123456", want: "123456"},
		{name: "generic code", text: "code is 123456", want: "123456"},
		{name: "openai code", text: "Your OpenAI code is 123456", want: "123456"},
		{name: "hyphenated words", text: "OpenAI login code: 654321.", want: "654321"},
		{name: "hyphenated sign in", text: "Use 654321 to sign-in to your account.", want: "654321"},
		{name: "five digits rejected", text: "code is 12345", want: ""},
		{name: "seven digits rejected", text: "code is 1234567", want: ""},
		{name: "long number rejected", text: "id 999123456000", want: ""},
		{name: "non openai six digits rejected", text: "invoice 123456", want: ""},
		{name: "prefer openai context", text: "tracking 111111. Your OpenAI code is 222222", want: "222222"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, inbucketExtractOpenAIOTP(tt.text))
		})
	}
}

func TestInbucketMailCodeFetcherWaitForOpenAICodePollsUntilFound(t *testing.T) {
	now := time.Now().UTC()
	var listCalls atomic.Int32
	var deletePath atomic.Value

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.EscapedPath() == "/api/v1/mailbox/login":
			call := listCalls.Add(1)
			if call == 1 {
				_, _ = w.Write([]byte(`[{"id":"old","subject":"Your OpenAI code is 111111","date":"` + now.Add(-time.Minute).Format(time.RFC3339) + `"}]`))
				return
			}
			_, _ = w.Write([]byte(`[
				{"id":"new","subject":"OpenAI login","date":"` + now.Add(time.Second).Format(time.RFC3339) + `"},
				{"id":"no-date","subject":"Your OpenAI code is 333333"}
			]`))
		case r.Method == http.MethodGet && r.URL.EscapedPath() == "/api/v1/mailbox/login/new":
			_, _ = w.Write([]byte(`{"id":"new","subject":"OpenAI login","text":"Your OpenAI code is 222222","date":"` + now.Add(time.Second).Format(time.RFC3339) + `"}`))
		case r.Method == http.MethodDelete && r.URL.EscapedPath() == "/api/v1/mailbox/login/new":
			deletePath.Store(r.URL.EscapedPath())
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	fetcher := NewInbucketMailCodeFetcher()
	provider := inbucketTestProvider(srv.URL)
	provider.Config["poll_interval_seconds"] = 0.01
	provider.Config["max_wait_seconds"] = 1
	provider.Config["delete_after_fetch"] = true

	result, err := fetcher.WaitForOpenAICode(context.Background(), provider, "login", now)
	require.NoError(t, err)
	require.Equal(t, "222222", result.Code)
	require.Equal(t, "new", result.MessageID)
	require.NotNil(t, result.Message)
	require.GreaterOrEqual(t, listCalls.Load(), int32(2))
	require.Eventually(t, func() bool { return deletePath.Load() == "/api/v1/mailbox/login/new" }, time.Second, 10*time.Millisecond)
}

func TestInbucketMailCodeFetcherWaitForOpenAICodePrefersNewestDatedMessage(t *testing.T) {
	since := time.Date(2026, 5, 3, 12, 0, 0, 0, time.UTC)
	older := since.Add(time.Second)
	newer := since.Add(2 * time.Second)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.EscapedPath() {
		case "/api/v1/mailbox/login":
			_, _ = w.Write([]byte(`[
				{"id":"older","subject":"Your OpenAI code is 111111","date":"` + older.Format(time.RFC3339) + `"},
				{"id":"newer","subject":"Your OpenAI code is 222222","date":"` + newer.Format(time.RFC3339) + `"}
			]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	fetcher := NewInbucketMailCodeFetcher()
	provider := inbucketTestProvider(srv.URL)
	provider.Config["poll_interval_seconds"] = 0.01
	provider.Config["max_wait_seconds"] = 0.03

	result, err := fetcher.WaitForOpenAICode(context.Background(), provider, "login", since)
	require.NoError(t, err)
	require.Equal(t, "222222", result.Code)
	require.Equal(t, "newer", result.MessageID)
}

func TestInbucketMailCodeFetcherWaitForOpenAICodePrefersHighestMessageIDOverDate(t *testing.T) {
	since := time.Date(2026, 5, 3, 12, 0, 0, 0, time.UTC)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.EscapedPath() {
		case "/api/v1/mailbox/login":
			_, _ = w.Write([]byte(`[
				{"id":"100","subject":"Your OpenAI code is 111111","date":"` + since.Add(time.Minute).Format(time.RFC3339) + `"},
				{"id":"101","subject":"Your OpenAI code is 222222","date":"` + since.Add(-time.Hour).Format(time.RFC3339) + `"}
			]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	fetcher := NewInbucketMailCodeFetcher()
	provider := inbucketTestProvider(srv.URL)
	provider.Config["poll_interval_seconds"] = 0.01
	provider.Config["max_wait_seconds"] = 0.03

	result, err := fetcher.WaitForOpenAICode(context.Background(), provider, "login", since)
	require.NoError(t, err)
	require.Equal(t, "222222", result.Code)
	require.Equal(t, "101", result.MessageID)
}

func TestInbucketMailCodeFetcherWaitForOpenAICodeWaitsForNextMessageWhenLatestHasNoCode(t *testing.T) {
	var listCalls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.EscapedPath() {
		case "/api/v1/mailbox/login":
			call := listCalls.Add(1)
			if call == 1 {
				_, _ = w.Write([]byte(`[
					{"id":"100","subject":"Your OpenAI code is 111111"},
					{"id":"101","subject":"OpenAI verification pending"}
				]`))
				return
			}
			_, _ = w.Write([]byte(`[
				{"id":"100","subject":"Your OpenAI code is 111111"},
				{"id":"101","subject":"OpenAI verification pending"},
				{"id":"102","subject":"OpenAI login","text":"Your OpenAI code is 222222"}
			]`))
		case "/api/v1/mailbox/login/101":
			_, _ = w.Write([]byte(`{"id":"101","subject":"OpenAI verification pending","text":"no code yet"}`))
		case "/api/v1/mailbox/login/102":
			_, _ = w.Write([]byte(`{"id":"102","subject":"OpenAI login","text":"Your OpenAI code is 222222"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	fetcher := NewInbucketMailCodeFetcher()
	provider := inbucketTestProvider(srv.URL)
	provider.Config["poll_interval_seconds"] = 0.01
	provider.Config["max_wait_seconds"] = 1

	result, err := fetcher.WaitForOpenAICode(context.Background(), provider, "login", time.Now().UTC())
	require.NoError(t, err)
	require.Equal(t, "222222", result.Code)
	require.Equal(t, "102", result.MessageID)
	require.GreaterOrEqual(t, listCalls.Load(), int32(2))
}

func TestInbucketMailCodeFetcherWaitForOpenAICodeSkipsPreviouslyReturnedNumericMessageID(t *testing.T) {
	var listCalls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.EscapedPath() {
		case "/api/v1/mailbox/login":
			call := listCalls.Add(1)
			if call == 1 {
				_, _ = w.Write([]byte(`[{"id":"100","subject":"Your OpenAI code is 111111"}]`))
				return
			}
			_, _ = w.Write([]byte(`[
				{"id":"100","subject":"Your OpenAI code is 111111"},
				{"id":"101","subject":"Your OpenAI code is 222222"}
			]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	fetcher := NewInbucketMailCodeFetcher()
	provider := inbucketTestProvider(srv.URL)
	provider.Config["poll_interval_seconds"] = 0.01
	provider.Config["max_wait_seconds"] = 1

	first, err := fetcher.WaitForOpenAICode(context.Background(), provider, "login", time.Now().UTC())
	require.NoError(t, err)
	require.Equal(t, "111111", first.Code)
	require.Equal(t, "100", first.MessageID)

	second, err := fetcher.WaitForOpenAICode(context.Background(), provider, "login", time.Now().UTC())
	require.NoError(t, err)
	require.Equal(t, "222222", second.Code)
	require.Equal(t, "101", second.MessageID)
	require.GreaterOrEqual(t, listCalls.Load(), int32(2))
}

func TestInbucketMailCodeFetcherWaitForOpenAICodeUsesFiveSecondLookback(t *testing.T) {
	since := time.Date(2026, 5, 3, 12, 0, 5, 750*int(time.Millisecond), time.UTC)
	messageDate := since.Add(-5 * time.Second)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.EscapedPath() {
		case "/api/v1/mailbox/login":
			_, _ = w.Write([]byte(`[{"id":"same-second","subject":"Your OpenAI code is 444555","date":"` + messageDate.Format(time.RFC3339) + `"}]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	fetcher := NewInbucketMailCodeFetcher()
	provider := inbucketTestProvider(srv.URL)
	provider.Config["poll_interval_seconds"] = 0.01
	provider.Config["max_wait_seconds"] = 0.03

	result, err := fetcher.WaitForOpenAICode(context.Background(), provider, "login", since)
	require.NoError(t, err)
	require.Equal(t, "444555", result.Code)
	require.Equal(t, "same-second", result.MessageID)
}

func TestInbucketMailCodeFetcherWaitForOpenAICodeAllowsUndatedMessages(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.EscapedPath() {
		case "/api/v1/mailbox/login":
			_, _ = w.Write([]byte(`[{"id":"no-date","subject":"Your OpenAI code is 333333"}]`))
		case "/api/v1/mailbox/login/no-date":
			_, _ = w.Write([]byte(`{"id":"no-date","subject":"Your OpenAI code is 333333"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	fetcher := NewInbucketMailCodeFetcher()
	provider := inbucketTestProvider(srv.URL)
	provider.Config["poll_interval_seconds"] = 0.01
	provider.Config["max_wait_seconds"] = 1

	result, err := fetcher.WaitForOpenAICode(context.Background(), provider, "login", time.Now().UTC())
	require.NoError(t, err)
	require.Equal(t, "333333", result.Code)
	require.Equal(t, "no-date", result.MessageID)
}

func TestInbucketMailCodeFetcherWaitForOpenAICodeTimeoutAndCancel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()

	fetcher := NewInbucketMailCodeFetcher()
	provider := inbucketTestProvider(srv.URL)
	provider.Config["poll_interval_seconds"] = 0.01
	provider.Config["max_wait_seconds"] = 0.02

	_, err := fetcher.WaitForOpenAICode(context.Background(), provider, "login", time.Now().UTC())
	require.Error(t, err)
	require.Contains(t, strings.ToLower(err.Error()), "timed out")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = fetcher.WaitForOpenAICode(ctx, provider, "login", time.Now().UTC())
	require.ErrorIs(t, err, context.Canceled)
}

func TestInbucketMailCodeFetcherConfigValidation(t *testing.T) {
	fetcher := NewInbucketMailCodeFetcher()

	_, err := fetcher.ListMessages(context.Background(), &service.MailCodeProvider{Config: map[string]any{}}, "box")
	require.Error(t, err)
	require.Contains(t, err.Error(), "base_url")

	_, err = fetcher.ListMessages(context.Background(), inbucketTestProvider("://bad-url"), "box")
	require.Error(t, err)
	require.Contains(t, err.Error(), "base_url")

	provider := inbucketTestProvider("http://example.test/")
	provider.Config["timeout_seconds"] = "0"
	_, err = fetcher.ListMessages(context.Background(), provider, "box")
	require.Error(t, err)
	require.Contains(t, err.Error(), "timeout_seconds")

	provider = inbucketTestProvider("http://example.test/")
	provider.Config["poll_interval_seconds"] = -1
	_, err = fetcher.WaitForOpenAICode(context.Background(), provider, "box", time.Now())
	require.Error(t, err)
	require.Contains(t, err.Error(), "poll_interval_seconds")

	provider = inbucketTestProvider("http://example.test/")
	provider.Config["max_wait_seconds"] = false
	_, err = fetcher.WaitForOpenAICode(context.Background(), provider, "box", time.Now())
	require.Error(t, err)
	require.Contains(t, err.Error(), "max_wait_seconds")
}

func TestInbucketMailCodeFetcherTestHealthCheck(t *testing.T) {
	tests := []struct {
		name   string
		status int
		wantOK bool
	}{
		{name: "ok", status: http.StatusOK, wantOK: true},
		{name: "not found reachable", status: http.StatusNotFound, wantOK: true},
		{name: "server error", status: http.StatusInternalServerError, wantOK: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var gotPath string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotPath = r.URL.EscapedPath()
				w.WriteHeader(tt.status)
			}))
			defer srv.Close()

			err := NewInbucketMailCodeFetcher().Test(context.Background(), inbucketTestProvider(srv.URL))
			if tt.wantOK {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
			require.Equal(t, "/api/v1/mailbox/__sub2api_healthcheck__", gotPath)
		})
	}

	err := NewInbucketMailCodeFetcher().Test(context.Background(), inbucketTestProvider("http://127.0.0.1:1"))
	require.Error(t, err)
}

func TestInbucketMailCodeFetcherEscapesMessageID(t *testing.T) {
	seen := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- r.URL.EscapedPath()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"a/b?c"}`))
	}))
	defer srv.Close()

	_, err := NewInbucketMailCodeFetcher().GetMessage(context.Background(), inbucketTestProvider(srv.URL), "box/name", "a/b?c")
	require.NoError(t, err)
	require.Equal(t, "/api/v1/mailbox/box%2Fname/a%2Fb%3Fc", <-seen)
}

func TestInbucketMailCodeFetcherPropagatesHTTPStatusAndInvalidJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("mode") {
		case "bad-json":
			_, _ = w.Write([]byte(`{"id":`))
		default:
			w.WriteHeader(http.StatusTeapot)
			_, _ = w.Write([]byte(`short and stout`))
		}
	}))
	defer srv.Close()

	provider := inbucketTestProvider(srv.URL)
	_, err := NewInbucketMailCodeFetcher().ListMessages(context.Background(), provider, "box")
	require.Error(t, err)
	require.Contains(t, err.Error(), "418")

	provider.Config["base_url"] = srv.URL + "?mode=bad-json"
	_, err = NewInbucketMailCodeFetcher().GetMessage(context.Background(), provider, "box", "id")
	require.Error(t, err)
}

func TestInbucketMailCodeFetcherReturnsContextDeadlineExceeded(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(100 * time.Millisecond)
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()

	_, err := NewInbucketMailCodeFetcher().ListMessages(ctx, inbucketTestProvider(srv.URL), "box")
	require.Error(t, err)
	require.True(t, errors.Is(err, context.DeadlineExceeded) || strings.Contains(strings.ToLower(err.Error()), "deadline"))
}

func inbucketTestProvider(baseURL string) *service.MailCodeProvider {
	if u, err := url.Parse(baseURL); err == nil && u.RawQuery != "" {
		return &service.MailCodeProvider{Type: service.MailCodeProviderTypeInbucket, Config: map[string]any{"base_url": baseURL}}
	}
	return &service.MailCodeProvider{Type: service.MailCodeProviderTypeInbucket, Config: map[string]any{"base_url": baseURL + "/"}}
}
