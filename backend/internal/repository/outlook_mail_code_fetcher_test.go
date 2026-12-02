package repository

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func localOutlookFetcher(repo *receiveMailboxRepo, server *httptest.Server) *mailCodeFetcher {
	fetcher := NewMailCodeFetcher(repo).(*mailCodeFetcher)
	fetcher.outlook.graphBaseURL = server.URL + "/v1.0"
	fetcher.outlook.graphTokenURL = server.URL + "/graph-token"
	fetcher.outlook.imapTokenURL = server.URL + "/imap-token"
	fetcher.outlook.httpClient = server.Client()
	return fetcher
}

func TestOutlookGraphPaginationFullBodyAndTokenRotation(t *testing.T) {
	repo := newReceiveMailboxRepo(service.MailCodeProviderTypeOutlook)
	var tokens atomic.Int32
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/graph-token" {
			tokens.Add(1)
			_ = request.ParseForm()
			require.Equal(t, "client-one", request.Form.Get("client_id"))
			require.Equal(t, "refresh-one", request.Form.Get("refresh_token"))
			require.Equal(t, "https://graph.microsoft.com/.default", request.Form.Get("scope"))
			require.Empty(t, request.Form.Get("client_secret"))
			_, _ = w.Write([]byte(`{"access_token":"access-one","expires_in":3600,"refresh_token":"refresh-two"}`))
			return
		}
		require.Equal(t, "Bearer access-one", request.Header.Get("Authorization"))
		require.Contains(t, request.Header.Get("Prefer"), `IdType="ImmutableId"`)
		switch request.URL.Path {
		case "/v1.0/me/mailFolders/inbox/messages":
			require.Contains(t, request.URL.Query().Get("$select"), "body")
			if request.URL.Query().Get("page") == "2" {
				_, _ = w.Write([]byte(`{"value":[{"id":"second-id","subject":"OpenAI verification code","from":{"emailAddress":{"address":"noreply@openai.com"}},"receivedDateTime":"2026-10-24T12:00:00Z","body":{"contentType":"html","content":"<p>OpenAI verification code <b>654321</b></p>"}}]}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"value": []any{}, "@odata.nextLink": server.URL + "/v1.0/me/mailFolders/inbox/messages?page=2&$select=body"})
		case "/v1.0/me/mailFolders/junkemail/messages":
			_, _ = w.Write([]byte(`{"value":[]}`))
		case "/v1.0/me/messages/second-id":
			_, _ = w.Write([]byte(`{"id":"second-id","body":{"contentType":"text","content":"full body, not preview"}}`))
		default:
			http.NotFound(w, request)
		}
	}))
	defer server.Close()
	fetcher := localOutlookFetcher(repo, server)
	provider := receiveProvider(service.MailCodeProviderTypeOutlook)
	result, err := fetcher.WaitForOpenAICode(context.Background(), provider, "box+tag@example.com", time.Date(2026, 10, 24, 11, 59, 59, 0, time.UTC))
	require.NoError(t, err)
	require.Equal(t, "654321", result.Code)
	require.Contains(t, result.Message.HTML, "654321")
	message, err := fetcher.GetMessage(context.Background(), provider, "box+tag@example.com", result.MessageID)
	require.NoError(t, err)
	require.Equal(t, "full body, not preview", message.Text)
	require.Equal(t, int32(1), tokens.Load())
	repo.mu.Lock()
	require.Equal(t, "refresh-two", repo.mailboxes[1].Credentials["refresh_token"])
	require.Equal(t, 1, repo.refreshWrites)
	repo.mu.Unlock()
}

func TestOutlookRefreshDoesNotOverwriteEditedCredentials(t *testing.T) {
	repo := newReceiveMailboxRepo(service.MailCodeProviderTypeOutlook)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		_ = request.ParseForm()
		if calls.Add(1) == 1 {
			require.Equal(t, "refresh-one", request.Form.Get("refresh_token"))
			require.NoError(t, repo.UpdateCredentials(context.Background(), 11, 1, map[string]any{"client_id": "edited-client", "refresh_token": "edited-refresh"}))
			_, _ = w.Write([]byte(`{"access_token":"old-access","expires_in":3600,"refresh_token":"stale-rotation"}`))
			return
		}
		require.Equal(t, "edited-client", request.Form.Get("client_id"))
		require.Equal(t, "edited-refresh", request.Form.Get("refresh_token"))
		_, _ = w.Write([]byte(`{"access_token":"edited-access","expires_in":3600,"refresh_token":"current-rotation"}`))
	}))
	defer server.Close()
	fetcher := localOutlookFetcher(repo, server)
	mailbox, _ := repo.GetByProviderAndID(context.Background(), 11, 1)
	cfg, err := parseMailReceiveConfig(receiveProvider(service.MailCodeProviderTypeOutlook))
	require.NoError(t, err)
	token, err := fetcher.outlook.accessToken(context.Background(), receiveProvider(service.MailCodeProviderTypeOutlook), mailbox, cfg, outlookGraphResource, false)
	require.NoError(t, err)
	require.Equal(t, "edited-access", token.value)
	require.Equal(t, int32(2), calls.Load())
	repo.mu.Lock()
	require.Equal(t, "edited-client", repo.mailboxes[1].Credentials["client_id"])
	require.Equal(t, "current-rotation", repo.mailboxes[1].Credentials["refresh_token"])
	require.Equal(t, 1, repo.refreshWrites)
	repo.mu.Unlock()
}

func TestOutlookAccessTokenCacheSeparatesMailboxResourceAndCredentials(t *testing.T) {
	repo := newReceiveMailboxRepo(service.MailCodeProviderTypeOutlook)
	second := cloneReceiveMailbox(repo.mailboxes[1])
	second.ID = 2
	second.Email = "box@example.com"
	second.Mailbox = second.Email
	second.Credentials["refresh_token"] = "second-refresh"
	repo.mailboxes[2] = second
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		calls.Add(1)
		_ = request.ParseForm()
		if request.URL.Path == "/imap-token" {
			require.Equal(t, "https://outlook.office.com/IMAP.AccessAsUser.All offline_access", request.Form.Get("scope"))
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": request.Form.Get("refresh_token") + request.URL.Path, "expires_in": 3600})
	}))
	defer server.Close()
	r := localOutlookFetcher(repo, server).outlook
	provider := receiveProvider(service.MailCodeProviderTypeOutlook)
	cfg, _ := parseMailReceiveConfig(provider)
	one, _ := repo.GetByProviderAndID(context.Background(), 11, 1)
	two, _ := repo.GetByProviderAndID(context.Background(), 11, 2)
	for _, mailbox := range []*service.MailCodeMailbox{one, two} {
		for _, resource := range []string{outlookGraphResource, outlookIMAPResource} {
			first, err := r.accessToken(context.Background(), provider, mailbox, cfg, resource, false)
			require.NoError(t, err)
			cached, err := r.accessToken(context.Background(), provider, mailbox, cfg, resource, false)
			require.NoError(t, err)
			require.Equal(t, first.value, cached.value)
		}
	}
	require.Equal(t, int32(4), calls.Load())
	require.NoError(t, repo.UpdateCredentials(context.Background(), 11, 1, map[string]any{"client_id": "changed", "refresh_token": "changed-refresh"}))
	token, err := r.accessToken(context.Background(), provider, one, cfg, outlookGraphResource, false)
	require.NoError(t, err)
	require.Equal(t, "changed-refresh/graph-token", token.value)
	require.Equal(t, int32(5), calls.Load())
}

func TestOutlookConcurrentRefreshUsesSingleflight(t *testing.T) {
	repo := newReceiveMailboxRepo(service.MailCodeProviderTypeOutlook)
	var calls atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-release
		_, _ = w.Write([]byte(`{"access_token":"shared-access","expires_in":3600,"refresh_token":"shared-refresh"}`))
	}))
	defer server.Close()
	r := localOutlookFetcher(repo, server).outlook
	provider := receiveProvider(service.MailCodeProviderTypeOutlook)
	cfg, _ := parseMailReceiveConfig(provider)
	mailbox, _ := repo.GetByProviderAndID(context.Background(), 11, 1)
	var wait sync.WaitGroup
	errors := make(chan error, 12)
	for i := 0; i < 12; i++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			token, err := r.accessToken(context.Background(), provider, mailbox, cfg, outlookGraphResource, false)
			if err == nil && token.value != "shared-access" {
				err = fmt.Errorf("unexpected token")
			}
			errors <- err
		}()
	}
	<-started
	close(release)
	wait.Wait()
	close(errors)
	for err := range errors {
		require.NoError(t, err)
	}
	require.Equal(t, int32(1), calls.Load())
}

func TestOutlookSharedRefreshSurvivesLeaderCancellation(t *testing.T) {
	repo := newReceiveMailboxRepo(service.MailCodeProviderTypeOutlook)
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	var releaseOnce sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		_, _ = io.Copy(io.Discard, request.Body)
		_ = request.Body.Close()
		if calls.Add(1) == 1 {
			close(started)
		}
		select {
		case <-release:
			_, _ = w.Write([]byte(`{"access_token":"shared-access","expires_in":3600,"refresh_token":"shared-refresh"}`))
		case <-request.Context().Done():
		}
	}))
	defer func() { releaseOnce.Do(func() { close(release) }); server.Close() }()
	r := localOutlookFetcher(repo, server).outlook
	provider := receiveProvider(service.MailCodeProviderTypeOutlook)
	cfg, err := parseMailReceiveConfig(provider)
	require.NoError(t, err)
	mailbox, err := repo.GetByProviderAndID(context.Background(), provider.ID, 1)
	require.NoError(t, err)
	leaderCtx, cancelLeader := context.WithCancel(context.Background())
	defer cancelLeader()
	leaderDone := make(chan error, 1)
	go func() {
		_, err := r.accessToken(leaderCtx, provider, mailbox, cfg, outlookGraphResource, false)
		leaderDone <- err
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("shared refresh did not start")
	}
	type tokenResult struct {
		token outlookAccessToken
		err   error
	}
	waiterDone := make(chan tokenResult, 1)
	waiterStarted := make(chan struct{})
	waiterCtx, cancelWaiter := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancelWaiter()
	go func() {
		close(waiterStarted)
		token, err := r.accessToken(waiterCtx, provider, mailbox, cfg, outlookGraphResource, false)
		waiterDone <- tokenResult{token, err}
	}()
	<-waiterStarted
	cancelLeader()
	select {
	case err := <-leaderDone:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(3 * time.Second):
		t.Fatal("leader did not observe cancellation")
	}
	releaseOnce.Do(func() { close(release) })
	select {
	case result := <-waiterDone:
		require.NoError(t, result.err)
		require.Equal(t, "shared-access", result.token.value)
	case <-time.After(3 * time.Second):
		t.Fatal("remaining waiter did not finish")
	}
	require.Equal(t, int32(1), calls.Load())
	repo.mu.Lock()
	defer repo.mu.Unlock()
	require.Equal(t, "shared-refresh", repo.mailboxes[1].Credentials["refresh_token"])
	require.Equal(t, 1, repo.refreshWrites)
}

func TestOutlookGraphFallbackIsLimited(t *testing.T) {
	for _, test := range []struct {
		name     string
		status   int
		payload  string
		fallback bool
		terminal bool
	}{
		{"empty", 200, `{"value":[]}`, false, false},
		{"network-status", 502, `{}`, false, false},
		{"rate-limit", 429, `{}`, false, false},
		{"invalid-grant", 400, `{"error":"invalid_grant","error_description":"secret-refresh-token"}`, false, true},
		{"scope", 400, `{"error":"invalid_scope"}`, true, false},
		{"permission", 403, `{"error":{"code":"ErrorAccessDenied","message":"secret-access-token"}}`, true, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			repo := newReceiveMailboxRepo(service.MailCodeProviderTypeOutlook)
			var imapTokens atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
				if request.URL.Path == "/imap-token" {
					imapTokens.Add(1)
					_, _ = w.Write([]byte(`{"access_token":"imap-access","expires_in":3600}`))
					return
				}
				if request.URL.Path == "/graph-token" {
					if test.name == "scope" || test.name == "invalid-grant" {
						w.WriteHeader(test.status)
						_, _ = w.Write([]byte(test.payload))
						return
					}
					_, _ = w.Write([]byte(`{"access_token":"graph-access","expires_in":3600}`))
					return
				}
				w.WriteHeader(test.status)
				_, _ = w.Write([]byte(test.payload))
			}))
			defer server.Close()
			fetcher := localOutlookFetcher(repo, server)
			imap := startReceiveIMAP(t)
			imap.empty = true
			fetcher.outlook.imap = imap.receiver()
			messages, err := fetcher.ListMessages(context.Background(), receiveProvider(service.MailCodeProviderTypeOutlook), "box+tag@example.com")
			if test.fallback || test.name == "empty" {
				require.NoError(t, err)
				require.Empty(t, messages)
			} else {
				require.Error(t, err)
				require.NotContains(t, err.Error(), "secret-")
			}
			require.Equal(t, test.terminal, service.IsTerminalMailCodeError(err))
			if test.fallback {
				require.Equal(t, int32(1), imapTokens.Load())
			} else {
				require.Zero(t, imapTokens.Load())
			}
		})
	}
}

func TestOutlookGraph401RefreshesOnceAndRedacts(t *testing.T) {
	repo := newReceiveMailboxRepo(service.MailCodeProviderTypeOutlook)
	var tokens, requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/graph-token" {
			tokens.Add(1)
			_, _ = w.Write([]byte(`{"access_token":"secret-access","expires_in":3600}`))
			return
		}
		requests.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"code":"InvalidAuthenticationToken","message":"secret-access"}}`))
	}))
	defer server.Close()
	fetcher := localOutlookFetcher(repo, server)
	_, err := fetcher.ListMessages(context.Background(), receiveProvider(service.MailCodeProviderTypeOutlook), "box+tag@example.com")
	require.True(t, service.IsTerminalMailCodeError(err))
	require.Equal(t, int32(2), tokens.Load())
	require.Equal(t, int32(2), requests.Load())
	require.NotContains(t, err.Error(), "secret-access")
}

func TestOutlookRejectsForeignNextLinkAndRedirect(t *testing.T) {
	for _, redirect := range []bool{false, true} {
		t.Run(fmt.Sprint(redirect), func(t *testing.T) {
			var foreignCalls atomic.Int32
			foreign := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) { foreignCalls.Add(1) }))
			defer foreign.Close()
			repo := newReceiveMailboxRepo(service.MailCodeProviderTypeOutlook)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
				if request.URL.Path == "/graph-token" {
					_, _ = w.Write([]byte(`{"access_token":"access","expires_in":3600}`))
					return
				}
				if redirect {
					http.Redirect(w, request, foreign.URL, http.StatusFound)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"value": []any{}, "@odata.nextLink": foreign.URL})
			}))
			defer server.Close()
			fetcher := localOutlookFetcher(repo, server)
			_, err := fetcher.ListMessages(context.Background(), receiveProvider(service.MailCodeProviderTypeOutlook), "box+tag@example.com")
			require.Error(t, err)
			require.Zero(t, foreignCalls.Load())
		})
	}
}

func TestOutlookIMAPLocatorKeepsProtocolAndXOAUTH2(t *testing.T) {
	repo := newReceiveMailboxRepo(service.MailCodeProviderTypeOutlook)
	var graphRequests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/imap-token" {
			_, _ = w.Write([]byte(`{"access_token":"imap-access","expires_in":3600}`))
			return
		}
		graphRequests.Add(1)
		w.WriteHeader(400)
		_, _ = w.Write([]byte(`{"error":"invalid_scope"}`))
	}))
	defer server.Close()
	fetcher := localOutlookFetcher(repo, server)
	imap := startReceiveIMAP(t)
	fetcher.outlook.imap = imap.receiver()
	provider := receiveProvider(service.MailCodeProviderTypeOutlook)
	messages, err := fetcher.ListMessages(context.Background(), provider, "box+tag@example.com")
	require.NoError(t, err)
	require.Len(t, messages, 1)
	before := graphRequests.Load()
	message, err := fetcher.GetMessage(context.Background(), provider, "box+tag@example.com", messages[0].ID)
	require.NoError(t, err)
	require.Contains(t, message.Text, "123456")
	require.Equal(t, before, graphRequests.Load())
	imap.mu.Lock()
	commands := append([]string(nil), imap.commands...)
	imap.mu.Unlock()
	foundXOAUTH2 := false
	for _, command := range commands {
		if !strings.Contains(command, " AUTHENTICATE XOAUTH2 ") {
			continue
		}
		foundXOAUTH2 = true
		parts := strings.Split(command, " ")
		decoded, err := base64.StdEncoding.DecodeString(parts[len(parts)-1])
		require.NoError(t, err)
		require.Equal(t, "user=box+tag@example.com\x01auth=Bearer imap-access\x01\x01", string(decoded))
	}
	require.True(t, foundXOAUTH2)
	locator, err := decodeMailLocator(message.ID, provider, repo.mailboxes[1])
	require.NoError(t, err)
	locator.Host = "evil.example.com:993"
	_, err = fetcher.GetMessage(context.Background(), provider, "box+tag@example.com", encodeMailLocator(locator))
	require.Error(t, err)
}

func TestOutlookCancellationBoundsHTTPRetries(t *testing.T) {
	repo := newReceiveMailboxRepo(service.MailCodeProviderTypeOutlook)
	started, release := make(chan struct{}), make(chan struct{})
	var startedOnce sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		_, _ = io.Copy(io.Discard, request.Body)
		_ = request.Body.Close()
		startedOnce.Do(func() { close(started) })
		select {
		case <-request.Context().Done():
		case <-release:
		}
		_, _ = w.Write([]byte(`{"access_token":"released-access","expires_in":3600}`))
	}))
	defer func() {
		close(release)
		server.Close()
	}()
	fetcher := localOutlookFetcher(repo, server)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := fetcher.ListMessages(ctx, receiveProvider(service.MailCodeProviderTypeOutlook), "box+tag@example.com")
		done <- err
	}()
	<-started
	cancel()
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(3 * time.Second):
		t.Fatal("HTTP cancellation exceeded deadline")
	}
}

func TestOutlookWaitDeadlineAndEmptyMailboxTest(t *testing.T) {
	repo := newReceiveMailboxRepo(service.MailCodeProviderTypeOutlook)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/graph-token":
			_, _ = w.Write([]byte(`{"access_token":"access","expires_in":3600}`))
		case "/v1.0/me/mailFolders/inbox":
			_, _ = w.Write([]byte(`{"id":"inbox"}`))
		default:
			_, _ = w.Write([]byte(`{"value":[]}`))
		}
	}))
	defer server.Close()
	fetcher := localOutlookFetcher(repo, server)
	provider := receiveProvider(service.MailCodeProviderTypeOutlook)
	require.NoError(t, fetcher.TestMailbox(context.Background(), provider, "box+tag@example.com"))
	provider.Config["max_wait_seconds"] = 0.05
	provider.Config["poll_interval_seconds"] = 0.01
	_, err := fetcher.WaitForOpenAICode(context.Background(), provider, "box+tag@example.com", time.Now())
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Empty(t, fetcher.returned)
}

func TestOutlookInvalidGrantReloadsConcurrentAuthorization(t *testing.T) {
	repo := newReceiveMailboxRepo(service.MailCodeProviderTypeOutlook)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if calls.Add(1) == 1 {
			require.NoError(t, repo.UpdateCredentials(context.Background(), 11, 1, map[string]any{"client_id": "updated-client", "refresh_token": "updated-refresh"}))
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
			return
		}
		_ = request.ParseForm()
		require.Equal(t, "updated-refresh", request.Form.Get("refresh_token"))
		_, _ = w.Write([]byte(`{"access_token":"updated-access","expires_in":3600}`))
	}))
	defer server.Close()
	fetcher := localOutlookFetcher(repo, server)
	provider := receiveProvider(service.MailCodeProviderTypeOutlook)
	cfg, _ := parseMailReceiveConfig(provider)
	mailbox, _ := repo.GetByProviderAndID(context.Background(), 11, 1)
	token, err := fetcher.outlook.accessToken(context.Background(), provider, mailbox, cfg, outlookGraphResource, false)
	require.NoError(t, err)
	require.Equal(t, "updated-access", token.value)
	require.Equal(t, int32(2), calls.Load())
}

func TestTrustedMailURLRejectsOriginAndUserInfo(t *testing.T) {
	origin, _ := url.Parse("https://graph.microsoft.com/v1.0")
	for _, value := range []string{"https://graph.microsoft.com.evil.test/v1.0", "http://graph.microsoft.com/v1.0", "https://user@graph.microsoft.com/v1.0", "https://graph.microsoft.com/v1.0#fragment"} {
		parsed, err := url.Parse(value)
		require.NoError(t, err)
		require.False(t, trustedMailURL(parsed, origin))
	}
}
