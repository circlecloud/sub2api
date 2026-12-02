package service

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/imroc/req/v3"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestFetchOpenAIWebBackendChatRequirementsUsesPrepareFinalize(t *testing.T) {
	var prepareCalls atomic.Int32
	var finalizeCalls atomic.Int32
	var legacyCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/backend-api/sentinel/chat-requirements/prepare":
			prepareCalls.Add(1)
			require.Equal(t, http.MethodPost, r.Method)
			body, _ := io.ReadAll(r.Body)
			require.True(t, gjson.GetBytes(body, "p").Exists(), "prepare request must include sentinel p token")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"prepare_token":"prepare-token","arkose":{"required":false},"proofofwork":{"required":true,"seed":"seed","difficulty":"ff"},"turnstile":{"required":false}}`))
		case "/backend-api/sentinel/chat-requirements/finalize":
			finalizeCalls.Add(1)
			require.Equal(t, http.MethodPost, r.Method)
			body, _ := io.ReadAll(r.Body)
			require.Equal(t, "prepare-token", gjson.GetBytes(body, "prepare_token").String())
			require.NotEmpty(t, gjson.GetBytes(body, "proofofwork").String())
			require.False(t, gjson.GetBytes(body, "turnstile").Exists())
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"token":"final-chat-token"}`))
		case "/backend-api/sentinel/chat-requirements":
			legacyCalls.Add(1)
			t.Fatalf("legacy chat-requirements should not be called")
			w.WriteHeader(http.StatusInternalServerError)
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
	}))
	defer server.Close()

	restoreReq := overrideOpenAIWebBackendURLForTest(&openAIWebBackendChatRequirementsURL, server.URL+"/backend-api/sentinel/chat-requirements")
	defer restoreReq()
	restorePrepare := overrideOpenAIWebBackendURLForTest(&openAIWebBackendChatRequirementsPrepareURL, server.URL+"/backend-api/sentinel/chat-requirements/prepare")
	defer restorePrepare()
	restoreFinalize := overrideOpenAIWebBackendURLForTest(&openAIWebBackendChatRequirementsFinalizeURL, server.URL+"/backend-api/sentinel/chat-requirements/finalize")
	defer restoreFinalize()

	headers := http.Header{}
	headers.Set("User-Agent", "Mozilla/5.0 ChatRequirementsTest")
	result, err := fetchOpenAIWebBackendChatRequirements(context.Background(), req.C(), headers, openAIUpstreamErrorBodyReadLimit)

	require.NoError(t, err)
	require.Equal(t, "final-chat-token", result.Token)
	require.NotEmpty(t, result.ProofToken)
	require.Equal(t, int32(1), prepareCalls.Load())
	require.Equal(t, int32(1), finalizeCalls.Load())
	require.Equal(t, int32(0), legacyCalls.Load())
}

func TestFetchOpenAIWebBackendChatRequirementsIncludesTurnstileTokenWhenProvided(t *testing.T) {
	var finalizeCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/backend-api/sentinel/chat-requirements/prepare":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"prepare_token":"prepare-turnstile","arkose":{"required":false},"proofofwork":{"required":false},"turnstile":{"required":true,"token":"turnstile-token"}}`))
		case "/backend-api/sentinel/chat-requirements/finalize":
			finalizeCalls.Add(1)
			body, _ := io.ReadAll(r.Body)
			require.Equal(t, "prepare-turnstile", gjson.GetBytes(body, "prepare_token").String())
			require.Equal(t, "turnstile-token", gjson.GetBytes(body, "turnstile").String())
			require.False(t, gjson.GetBytes(body, "proofofwork").Exists())
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"chat_requirements_token":"final-turnstile-token"}`))
		case "/backend-api/sentinel/chat-requirements":
			t.Fatalf("legacy chat-requirements should not be called")
			w.WriteHeader(http.StatusInternalServerError)
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
	}))
	defer server.Close()

	restoreReq := overrideOpenAIWebBackendURLForTest(&openAIWebBackendChatRequirementsURL, server.URL+"/backend-api/sentinel/chat-requirements")
	defer restoreReq()
	restorePrepare := overrideOpenAIWebBackendURLForTest(&openAIWebBackendChatRequirementsPrepareURL, server.URL+"/backend-api/sentinel/chat-requirements/prepare")
	defer restorePrepare()
	restoreFinalize := overrideOpenAIWebBackendURLForTest(&openAIWebBackendChatRequirementsFinalizeURL, server.URL+"/backend-api/sentinel/chat-requirements/finalize")
	defer restoreFinalize()

	headers := http.Header{}
	headers.Set("User-Agent", "Mozilla/5.0 ChatRequirementsTurnstileTest")
	result, err := fetchOpenAIWebBackendChatRequirements(context.Background(), req.C(), headers, openAIUpstreamErrorBodyReadLimit)

	require.NoError(t, err)
	require.Equal(t, "final-turnstile-token", result.Token)
	require.Equal(t, "turnstile-token", result.TurnstileToken)
	require.Equal(t, int32(1), finalizeCalls.Load())
}

func TestFetchOpenAIWebBackendChatRequirementsRejectsTurnstileWithoutSolverAsStatusError(t *testing.T) {
	var finalizeCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/backend-api/sentinel/chat-requirements/prepare":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"prepare_token":"prepare-turnstile-challenge","arkose":{"required":false},"proofofwork":{"required":false},"turnstile":{"required":true,"dx":"challenge-dx","bytecode":"challenge-bytecode"}}`))
		case "/backend-api/sentinel/chat-requirements/finalize":
			finalizeCalls.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
	}))
	defer server.Close()

	restoreReq := overrideOpenAIWebBackendURLForTest(&openAIWebBackendChatRequirementsURL, server.URL+"/backend-api/sentinel/chat-requirements")
	defer restoreReq()
	restorePrepare := overrideOpenAIWebBackendURLForTest(&openAIWebBackendChatRequirementsPrepareURL, server.URL+"/backend-api/sentinel/chat-requirements/prepare")
	defer restorePrepare()
	restoreFinalize := overrideOpenAIWebBackendURLForTest(&openAIWebBackendChatRequirementsFinalizeURL, server.URL+"/backend-api/sentinel/chat-requirements/finalize")
	defer restoreFinalize()

	headers := http.Header{}
	headers.Set("User-Agent", "Mozilla/5.0 ChatRequirementsTurnstileChallengeTest")
	_, err := fetchOpenAIWebBackendChatRequirements(context.Background(), req.C(), headers, openAIUpstreamErrorBodyReadLimit)

	require.Error(t, err)
	var statusErr *openAIImageStatusError
	require.True(t, errors.As(err, &statusErr), "expected openAIImageStatusError, got %T", err)
	require.Equal(t, http.StatusForbidden, statusErr.StatusCode)
	require.Contains(t, statusErr.Error(), "turnstile")
	require.Contains(t, string(statusErr.ResponseBody), "turnstile")
	require.Contains(t, statusErr.URL, "/backend-api/sentinel/chat-requirements/prepare")
	require.Equal(t, int32(0), finalizeCalls.Load())
}

func TestFetchOpenAIWebBackendChatRequirementsRejectsArkose(t *testing.T) {
	var finalizeCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/backend-api/sentinel/chat-requirements/prepare":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"prepare_token":"prepare-arkose","arkose":{"required":true},"proofofwork":{"required":false},"turnstile":{"required":false}}`))
		case "/backend-api/sentinel/chat-requirements/finalize":
			finalizeCalls.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
	}))
	defer server.Close()

	restoreReq := overrideOpenAIWebBackendURLForTest(&openAIWebBackendChatRequirementsURL, server.URL+"/backend-api/sentinel/chat-requirements")
	defer restoreReq()
	restorePrepare := overrideOpenAIWebBackendURLForTest(&openAIWebBackendChatRequirementsPrepareURL, server.URL+"/backend-api/sentinel/chat-requirements/prepare")
	defer restorePrepare()
	restoreFinalize := overrideOpenAIWebBackendURLForTest(&openAIWebBackendChatRequirementsFinalizeURL, server.URL+"/backend-api/sentinel/chat-requirements/finalize")
	defer restoreFinalize()

	_, err := fetchOpenAIWebBackendChatRequirements(context.Background(), req.C(), http.Header{}, openAIUpstreamErrorBodyReadLimit)

	require.Error(t, err)
	var statusErr *openAIImageStatusError
	require.True(t, errors.As(err, &statusErr), "expected openAIImageStatusError, got %T", err)
	require.Equal(t, http.StatusForbidden, statusErr.StatusCode)
	require.Contains(t, statusErr.Message, "arkose")
	require.Contains(t, statusErr.URL, "/backend-api/sentinel/chat-requirements/prepare")
	require.Equal(t, int32(0), finalizeCalls.Load())
}

func TestFetchOpenAIWebBackendChatRequirementsFallsBackToLegacyOnMethodNotAllowed(t *testing.T) {
	var prepareCalls atomic.Int32
	var legacyCalls atomic.Int32
	var finalizeCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/backend-api/sentinel/chat-requirements/prepare":
			prepareCalls.Add(1)
			w.WriteHeader(http.StatusMethodNotAllowed)
		case "/backend-api/sentinel/chat-requirements":
			legacyCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"token":"legacy-method-not-allowed-token","arkose":{"required":false},"proofofwork":{"required":false}}`))
		case "/backend-api/sentinel/chat-requirements/finalize":
			finalizeCalls.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
	}))
	defer server.Close()

	restoreReq := overrideOpenAIWebBackendURLForTest(&openAIWebBackendChatRequirementsURL, server.URL+"/backend-api/sentinel/chat-requirements")
	defer restoreReq()
	restorePrepare := overrideOpenAIWebBackendURLForTest(&openAIWebBackendChatRequirementsPrepareURL, server.URL+"/backend-api/sentinel/chat-requirements/prepare")
	defer restorePrepare()
	restoreFinalize := overrideOpenAIWebBackendURLForTest(&openAIWebBackendChatRequirementsFinalizeURL, server.URL+"/backend-api/sentinel/chat-requirements/finalize")
	defer restoreFinalize()

	result, err := fetchOpenAIWebBackendChatRequirements(context.Background(), req.C(), http.Header{}, openAIUpstreamErrorBodyReadLimit)

	require.NoError(t, err)
	require.Equal(t, "legacy-method-not-allowed-token", result.Token)
	require.Equal(t, int32(1), prepareCalls.Load())
	require.Equal(t, int32(1), legacyCalls.Load())
	require.Equal(t, int32(0), finalizeCalls.Load())
}

func TestOpenAIWebBackendSearchUsesFinalizeTokensInConversationHeaders(t *testing.T) {
	resetOpenAIWebBootstrapCachesForTest(t)
	var conversationCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/", "/backend-api/conversation/init":
			writeOpenAIWebBackendValidBootstrapForTest(w)
		case "/backend-api/sentinel/chat-requirements/prepare":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"prepare_token":"prepare-finalize-tokens","arkose":{"required":false},"proofofwork":{"required":true,"seed":"seed","difficulty":"ff"},"turnstile":{"required":true,"token":"prepare-turnstile-token"}}`))
		case "/backend-api/sentinel/chat-requirements/finalize":
			body, _ := io.ReadAll(r.Body)
			require.Equal(t, "prepare-finalize-tokens", gjson.GetBytes(body, "prepare_token").String())
			require.NotEmpty(t, gjson.GetBytes(body, "proofofwork").String())
			require.Equal(t, "prepare-turnstile-token", gjson.GetBytes(body, "turnstile").String())
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"token":"final-chat-token","proof_token":"final-proof-token","turnstile_token":"final-turnstile-token","so_token":"final-so-token"}`))
		case "/backend-api/f/conversation":
			conversationCalls.Add(1)
			require.Equal(t, "final-chat-token", r.Header.Get("OpenAI-Sentinel-Chat-Requirements-Token"))
			require.Equal(t, "final-proof-token", r.Header.Get("OpenAI-Sentinel-Proof-Token"))
			require.Equal(t, "final-turnstile-token", r.Header.Get("OpenAI-Sentinel-Turnstile-Token"))
			require.Equal(t, "final-so-token", r.Header.Get("OpenAI-Sentinel-SO-Token"))
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte(`data: {"v":{"conversation_id":"conv-finalize-tokens"},"message":{"author":{"role":"assistant"},"content":{"parts":["finalize token answer"]}}}

` + "data: [DONE]\n\n"))
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
	}))
	defer server.Close()

	restoreStart := overrideOpenAIWebBackendURLForTest(&openAIWebBackendStartURL, server.URL+"/")
	defer restoreStart()
	restoreReq := overrideOpenAIWebBackendURLForTest(&openAIWebBackendChatRequirementsURL, server.URL+"/backend-api/sentinel/chat-requirements")
	defer restoreReq()
	restorePrepare := overrideOpenAIWebBackendURLForTest(&openAIWebBackendChatRequirementsPrepareURL, server.URL+"/backend-api/sentinel/chat-requirements/prepare")
	defer restorePrepare()
	restoreFinalize := overrideOpenAIWebBackendURLForTest(&openAIWebBackendChatRequirementsFinalizeURL, server.URL+"/backend-api/sentinel/chat-requirements/finalize")
	defer restoreFinalize()
	restoreConv := overrideOpenAIWebBackendURLForTest(&openAIWebBackendConversationURL, server.URL+"/backend-api/f/conversation")
	defer restoreConv()

	withOpenAIWebBackendAPIClientFactory(t, func(proxyURL string) (*req.Client, error) {
		return req.C(), nil
	})
	groupID := int64(778)
	svc, _ := newOpenAIWebBackendServiceWithSchedulerForTest(Account{
		ID:          1002,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeWeb,
		Status:      StatusActive,
		Schedulable: true,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{openAILoginCredentialAccessTokenKey: "login-access-token"},
	})

	result, err := svc.SearchOpenAIWebBackend(context.Background(), OpenAIWebSearchInput{GroupID: &groupID, Query: "use final tokens"})

	require.NoError(t, err)
	require.Equal(t, "finalize token answer", result.Answer)
	require.Equal(t, int32(1), conversationCalls.Load())
}

func TestOpenAIWebBackendSearchUsesFixedModelAndReturnsAssistantText(t *testing.T) {
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/", "/backend-api/conversation/init":
			writeOpenAIWebBackendValidBootstrapForTest(w)
		case "/backend-api/sentinel/chat-requirements/prepare":
			writeOpenAIWebBackendChatRequirementsPrepareForTest(t, w, r, "prepare-search")
		case "/backend-api/sentinel/chat-requirements/finalize":
			writeOpenAIWebBackendChatRequirementsFinalizeForTest(t, w, r, "prepare-search", "chat-token")
		case "/backend-api/sentinel/chat-requirements":
			t.Fatalf("legacy chat-requirements should not be called")
			w.WriteHeader(http.StatusInternalServerError)
		case "/backend-api/f/conversation":
			body, _ := io.ReadAll(r.Body)
			require.Equal(t, "gpt-5-5", gjson.GetBytes(body, "model").String())
			require.Equal(t, "text", gjson.GetBytes(body, "messages.0.content.content_type").String())
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte(`data: {"v":{"conversation_id":"conv-search"},"message":{"author":{"role":"assistant"},"content":{"parts":["search answer"]}}}

` + "data: [DONE]\n\n"))
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
	}))
	defer server.Close()

	restoreStart := overrideOpenAIWebBackendURLForTest(&openAIWebBackendStartURL, server.URL+"/")
	defer restoreStart()
	restoreReq := overrideOpenAIWebBackendURLForTest(&openAIWebBackendChatRequirementsURL, server.URL+"/backend-api/sentinel/chat-requirements")
	defer restoreReq()
	restoreChatReqPrepare := overrideOpenAIWebBackendURLForTest(&openAIWebBackendChatRequirementsPrepareURL, server.URL+"/backend-api/sentinel/chat-requirements/prepare")
	defer restoreChatReqPrepare()
	restoreChatReqFinalize := overrideOpenAIWebBackendURLForTest(&openAIWebBackendChatRequirementsFinalizeURL, server.URL+"/backend-api/sentinel/chat-requirements/finalize")
	defer restoreChatReqFinalize()
	restoreConv := overrideOpenAIWebBackendURLForTest(&openAIWebBackendConversationURL, server.URL+"/backend-api/f/conversation")

	defer restoreConv()
	var webFactoryCalls atomic.Int32
	withOpenAIWebBackendAPIClientFactory(t, func(proxyURL string) (*req.Client, error) {
		webFactoryCalls.Add(1)
		return req.C(), nil
	})

	groupID := int64(777)
	svc, scheduler := newOpenAIWebBackendServiceWithSchedulerForTest(Account{
		ID:          1001,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeWeb,
		Status:      StatusActive,
		Schedulable: true,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{
			openAILoginCredentialAccessTokenKey: "login-access-token",
		},
	})

	result, err := svc.SearchOpenAIWebBackend(context.Background(), OpenAIWebSearchInput{
		GroupID: &groupID,
		Query:   "find sources for async web tasks",
	})
	require.NoError(t, err)
	require.Equal(t, "search answer", result.Answer)
	require.Equal(t, "gpt-5-5", result.Model)
	require.Equal(t, int32(1), webFactoryCalls.Load())
	require.Equal(t, 1, scheduler.ReleaseCalls())

	reqs := scheduler.Requests()
	require.Len(t, reqs, 1)
	require.True(t, reqs[0].RequireOpenAIWebBackendEnabled)
	require.False(t, reqs[0].RequireOpenAIWebFileUploadAvailable)
	require.Empty(t, reqs[0].RequiredImageCapability)
	require.False(t, reqs[0].RequireOpenAIImagesBackendEnabled)
}

func TestOpenAIWebBackendSearchFailfastsAndSwitchesAccountOnBootstrapFailure(t *testing.T) {
	resetOpenAIWebBootstrapCachesForTest(t)
	const firstToken = "bootstrap-fails-token"
	const secondToken = "bootstrap-succeeds-token"
	var firstBootstrapCalls atomic.Int32
	var firstChatRequirementsCalls atomic.Int32
	var secondBootstrapCalls atomic.Int32
	var secondChatRequirementsCalls atomic.Int32
	var secondConversationCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("Authorization") {
		case "Bearer " + firstToken:
			switch r.URL.Path {
			case "/":
				firstBootstrapCalls.Add(1)
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte("bootstrap unavailable"))
			case "/backend-api/sentinel/chat-requirements", "/backend-api/sentinel/chat-requirements/prepare", "/backend-api/sentinel/chat-requirements/finalize":
				firstChatRequirementsCalls.Add(1)
				t.Fatalf("bootstrap-failed account should not request chat-requirements: %s", r.URL.Path)
			default:
				t.Fatalf("unexpected first-account request: %s %s", r.Method, r.URL.String())
			}
		case "Bearer " + secondToken:
			switch r.URL.Path {
			case "/":
				secondBootstrapCalls.Add(1)
				w.Header().Set("Content-Type", "text/html")
				_, _ = w.Write([]byte(`<html data-build="build-second"><head><script src="/_next/static/chunks/c/build-second/_chunk.js"></script></head></html>`))
			case "/backend-api/sentinel/chat-requirements/prepare":
				writeOpenAIWebBackendChatRequirementsPrepareForTest(t, w, r, "prepare-search-switch")
			case "/backend-api/sentinel/chat-requirements/finalize":
				secondChatRequirementsCalls.Add(1)
				writeOpenAIWebBackendChatRequirementsFinalizeForTest(t, w, r, "prepare-search-switch", "chat-token-second")
			case "/backend-api/sentinel/chat-requirements":
				t.Fatalf("legacy chat-requirements should not be called")
				w.WriteHeader(http.StatusInternalServerError)
			case "/backend-api/f/conversation":
				secondConversationCalls.Add(1)
				body, _ := io.ReadAll(r.Body)
				require.Equal(t, "gpt-5-5", gjson.GetBytes(body, "model").String())
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte(`data: {"v":{"conversation_id":"conv-switch"},"message":{"author":{"role":"assistant"},"content":{"parts":["switched account answer"]}}}

` + "data: [DONE]\n\n"))
			default:
				t.Fatalf("unexpected second-account request: %s %s", r.Method, r.URL.String())
			}
		default:
			t.Fatalf("unexpected authorization %q for %s %s", r.Header.Get("Authorization"), r.Method, r.URL.String())
		}
	}))
	defer server.Close()
	withOpenAIWebBackendTestURLs(t, server)
	withOpenAIWebBackendAPIClientFactory(t, func(proxyURL string) (*req.Client, error) {
		return req.C(), nil
	})

	groupID := int64(781)
	firstAccountID := int64(1101)
	excluded := map[int64]struct{}{9999: {}}
	svc, scheduler := newOpenAIWebBackendServiceWithSchedulerForAccountsForTest(
		Account{
			ID:          firstAccountID,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeWeb,
			Status:      StatusActive,
			Schedulable: true,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{
				openAILoginCredentialAccessTokenKey: firstToken,
			},
		},
		Account{
			ID:          1102,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeWeb,
			Status:      StatusActive,
			Schedulable: true,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{
				openAILoginCredentialAccessTokenKey: secondToken,
			},
		},
	)

	result, err := svc.SearchOpenAIWebBackend(context.Background(), OpenAIWebSearchInput{
		GroupID:     &groupID,
		Query:       "switch accounts after bootstrap failure",
		ExcludedIDs: excluded,
	})

	require.NoError(t, err)
	require.Equal(t, "switched account answer", result.Answer)
	require.Equal(t, int32(1), firstBootstrapCalls.Load())
	require.Equal(t, int32(0), firstChatRequirementsCalls.Load())
	require.Equal(t, int32(1), secondBootstrapCalls.Load())
	require.Equal(t, int32(1), secondChatRequirementsCalls.Load())
	require.Equal(t, int32(1), secondConversationCalls.Load())
	require.Equal(t, 2, scheduler.ReleaseCalls())
	require.NotContains(t, excluded, firstAccountID, "caller ExcludedIDs must not be mutated")

	reqs := scheduler.Requests()
	require.GreaterOrEqual(t, len(reqs), 2)
	require.NotContains(t, reqs[0].ExcludedIDs, firstAccountID)
	require.Contains(t, reqs[1].ExcludedIDs, firstAccountID)
}

func TestOpenAIWebBackendSearchReturnsLastBootstrapErrorWhenAllAccountsFail(t *testing.T) {
	resetOpenAIWebBootstrapCachesForTest(t)
	const firstToken = "bootstrap-all-fail-first-token"
	const secondToken = "bootstrap-all-fail-second-token"
	var firstBootstrapCalls atomic.Int32
	var secondBootstrapCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("Authorization") {
		case "Bearer " + firstToken:
			require.Equal(t, "/", r.URL.Path)
			firstBootstrapCalls.Add(1)
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("first bootstrap unavailable"))
		case "Bearer " + secondToken:
			require.Equal(t, "/", r.URL.Path)
			secondBootstrapCalls.Add(1)
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><head><title>missing bootstrap metadata</title></head></html>`))
		default:
			t.Fatalf("unexpected authorization %q for %s %s", r.Header.Get("Authorization"), r.Method, r.URL.String())
		}
	}))
	defer server.Close()
	withOpenAIWebBackendTestURLs(t, server)
	withOpenAIWebBackendAPIClientFactory(t, func(proxyURL string) (*req.Client, error) {
		return req.C(), nil
	})

	groupID := int64(782)
	firstAccountID := int64(1201)
	secondAccountID := int64(1202)
	excluded := map[int64]struct{}{9999: {}}
	svc, scheduler := newOpenAIWebBackendServiceWithSchedulerForAccountsForTest(
		Account{
			ID:          firstAccountID,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeWeb,
			Status:      StatusActive,
			Schedulable: true,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{
				openAILoginCredentialAccessTokenKey: firstToken,
			},
		},
		Account{
			ID:          secondAccountID,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeWeb,
			Status:      StatusActive,
			Schedulable: true,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{
				openAILoginCredentialAccessTokenKey: secondToken,
			},
		},
	)
	scheduler.noAvailableErr = errors.New("no available OpenAI accounts")

	result, err := svc.SearchOpenAIWebBackend(context.Background(), OpenAIWebSearchInput{
		GroupID:     &groupID,
		Query:       "all bootstrap attempts fail",
		ExcludedIDs: excluded,
	})

	require.Nil(t, result)
	require.Error(t, err)
	require.Contains(t, err.Error(), "bootstrap")
	require.Equal(t, int32(1), firstBootstrapCalls.Load())
	require.Equal(t, int32(1), secondBootstrapCalls.Load())
	require.Equal(t, 2, scheduler.ReleaseCalls())
	require.NotContains(t, excluded, firstAccountID, "caller ExcludedIDs must not be mutated")
	require.NotContains(t, excluded, secondAccountID, "caller ExcludedIDs must not be mutated")

	reqs := scheduler.Requests()
	require.Len(t, reqs, 3)
	require.NotContains(t, reqs[0].ExcludedIDs, firstAccountID)
	require.NotContains(t, reqs[0].ExcludedIDs, secondAccountID)
	require.Contains(t, reqs[1].ExcludedIDs, firstAccountID)
	require.NotContains(t, reqs[1].ExcludedIDs, secondAccountID)
	require.Contains(t, reqs[2].ExcludedIDs, firstAccountID)
	require.Contains(t, reqs[2].ExcludedIDs, secondAccountID)
}

func TestOpenAIWebBackendSearchWaitsForWaitPlanBeforeCallingUpstream(t *testing.T) {
	conversationStarted := make(chan struct{}, 1)
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/", "/backend-api/conversation/init":
			writeOpenAIWebBackendValidBootstrapForTest(w)
		case "/backend-api/sentinel/chat-requirements/prepare":
			writeOpenAIWebBackendChatRequirementsPrepareForTest(t, w, r, "prepare-wait")
		case "/backend-api/sentinel/chat-requirements/finalize":
			writeOpenAIWebBackendChatRequirementsFinalizeForTest(t, w, r, "prepare-wait", "chat-token")
		case "/backend-api/sentinel/chat-requirements":
			t.Fatalf("legacy chat-requirements should not be called")
			w.WriteHeader(http.StatusInternalServerError)
		case "/backend-api/f/conversation":
			select {
			case conversationStarted <- struct{}{}:
			default:
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte(`data: {"v":{"conversation_id":"conv-wait"},"message":{"author":{"role":"assistant"},"content":{"parts":["waited answer"]}}}

` + "data: [DONE]\n\n"))
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
	}))
	defer server.Close()

	restoreStart := overrideOpenAIWebBackendURLForTest(&openAIWebBackendStartURL, server.URL+"/")
	defer restoreStart()
	restoreReq := overrideOpenAIWebBackendURLForTest(&openAIWebBackendChatRequirementsURL, server.URL+"/backend-api/sentinel/chat-requirements")
	defer restoreReq()
	restoreChatReqPrepare := overrideOpenAIWebBackendURLForTest(&openAIWebBackendChatRequirementsPrepareURL, server.URL+"/backend-api/sentinel/chat-requirements/prepare")
	defer restoreChatReqPrepare()
	restoreChatReqFinalize := overrideOpenAIWebBackendURLForTest(&openAIWebBackendChatRequirementsFinalizeURL, server.URL+"/backend-api/sentinel/chat-requirements/finalize")
	defer restoreChatReqFinalize()
	restoreConv := overrideOpenAIWebBackendURLForTest(&openAIWebBackendConversationURL, server.URL+"/backend-api/f/conversation")

	defer restoreConv()
	withOpenAIWebBackendAPIClientFactory(t, func(proxyURL string) (*req.Client, error) {
		return req.C(), nil
	})

	groupID := int64(780)
	svc, scheduler := newOpenAIWebBackendServiceWithSchedulerForTest(Account{
		ID:          1004,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeWeb,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{openAILoginCredentialAccessTokenKey: "login-access-token"},
	})
	scheduler.acquired = false
	scheduler.waitPlan = &AccountWaitPlan{AccountID: 1004, MaxConcurrency: 1, MaxWaiting: 1, Timeout: 500 * time.Millisecond}
	cache := newOpenAIWebBackendConcurrencyCacheStub()
	svc.concurrencyService = NewConcurrencyService(cache)

	resultCh := make(chan struct {
		result *OpenAIWebSearchResult
		err    error
	}, 1)
	go func() {
		result, err := svc.SearchOpenAIWebBackend(context.Background(), OpenAIWebSearchInput{
			GroupID: &groupID,
			Query:   "wait for account slot before searching",
		})
		resultCh <- struct {
			result *OpenAIWebSearchResult
			err    error
		}{result: result, err: err}
	}()

	select {
	case <-conversationStarted:
		t.Fatal("conversation request started before account slot was acquired")
	case <-time.After(50 * time.Millisecond):
	}
	require.Equal(t, 1, cache.WaitIncrementCalls())
	require.Equal(t, 0, cache.ReleaseCalls())

	cache.AllowAcquire()
	select {
	case got := <-resultCh:
		require.NoError(t, got.err)
		require.Equal(t, "waited answer", got.result.Answer)
	case <-time.After(2 * time.Second):
		t.Fatal("search did not finish after account slot became available")
	}
	require.Equal(t, 1, cache.WaitDecrementCalls())
	require.Equal(t, 1, cache.ReleaseCalls())
	require.Equal(t, 0, scheduler.ReleaseCalls())
}

func TestOpenAIWebBackendAcquireAccountSlotHandlesNilDetachedContext(t *testing.T) {
	cache := newOpenAIWebBackendConcurrencyCacheStub()
	cache.AllowAcquire()
	svc := &OpenAIGatewayService{concurrencyService: NewConcurrencyService(cache)}
	selection := &AccountSelectionResult{
		Account: &Account{ID: 1005, Concurrency: 1},
		WaitPlan: &AccountWaitPlan{
			AccountID:                1005,
			MaxConcurrency:           1,
			MaxWaiting:               1,
			Timeout:                  time.Millisecond,
			DetachFromRequestContext: true,
		},
	}

	var release func()
	var err error
	require.NotPanics(t, func() {
		release, err = svc.acquireOpenAIWebBackendAccountSlot(nil, selection)
	})
	require.NoError(t, err)
	require.NotNil(t, release)

	release()
	require.Equal(t, 1, cache.ReleaseCalls())
}

func TestOpenAIWebBackendEditableFileGenerationQueuesAndDownloadsArtifacts(t *testing.T) {
	resetEditableFileTaskStoreRecoveryForTest()
	dataDir := t.TempDir()
	primaryPayload := sandboxPPTXForTest(t)
	zipPayload := sandboxZIPForTest(t, sandboxZIPEntryForTest{"result.pptx", primaryPayload, 0})
	var userMessageID atomic.Value
	conversationRelease := make(chan struct{})
	var releaseOnce sync.Once
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/", "/backend-api/conversation/init":
			writeOpenAIWebBackendValidBootstrapForTest(w)
		case "/backend-api/sentinel/chat-requirements/prepare":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"prepare_token":"prepare-edit-finalize-tokens","arkose":{"required":false},"proofofwork":{"required":true,"seed":"seed","difficulty":"ff"},"turnstile":{"required":true,"token":"prepare-edit-turnstile-token"}}`))
		case "/backend-api/sentinel/chat-requirements/finalize":
			body, _ := io.ReadAll(r.Body)
			require.Equal(t, "prepare-edit-finalize-tokens", gjson.GetBytes(body, "prepare_token").String())
			require.NotEmpty(t, gjson.GetBytes(body, "proofofwork").String())
			require.Equal(t, "prepare-edit-turnstile-token", gjson.GetBytes(body, "turnstile").String())
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"chat_requirements_token":"edit-final-chat-token","proof":"edit-final-proof-token","turnstile":"edit-final-turnstile-token","so":"edit-final-so-token"}`))
		case "/backend-api/sentinel/chat-requirements":
			t.Fatalf("legacy chat-requirements should not be called")
			w.WriteHeader(http.StatusInternalServerError)
		case "/backend-api/f/conversation/prepare":
			body, _ := io.ReadAll(r.Body)
			require.Equal(t, "edit-final-chat-token", r.Header.Get("OpenAI-Sentinel-Chat-Requirements-Token"))
			require.Equal(t, "edit-final-proof-token", r.Header.Get("OpenAI-Sentinel-Proof-Token"))
			require.Equal(t, "edit-final-turnstile-token", r.Header.Get("OpenAI-Sentinel-Turnstile-Token"))
			require.Equal(t, "edit-final-so-token", r.Header.Get("OpenAI-Sentinel-SO-Token"))
			require.Equal(t, "gpt-5-5-thinking", gjson.GetBytes(body, "model").String())
			require.Contains(t, gjson.GetBytes(body, "partial_query.content.parts.0").String(), "product pitch deck")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"conduit_token":"conduit-token"}`))
		case "/backend-api/f/conversation":
			body, _ := io.ReadAll(r.Body)
			userMessageID.Store(sandboxUserIDFromRequestForTest(body))
			require.Equal(t, "edit-final-chat-token", r.Header.Get("OpenAI-Sentinel-Chat-Requirements-Token"))
			require.Equal(t, "edit-final-proof-token", r.Header.Get("OpenAI-Sentinel-Proof-Token"))
			require.Equal(t, "edit-final-turnstile-token", r.Header.Get("OpenAI-Sentinel-Turnstile-Token"))
			require.Equal(t, "edit-final-so-token", r.Header.Get("OpenAI-Sentinel-SO-Token"))
			require.Equal(t, "gpt-5-5-thinking", gjson.GetBytes(body, "model").String())
			require.Equal(t, "extended", gjson.GetBytes(body, "thinking_effort").String())
			<-conversationRelease
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte(`data: {"v":{"conversation_id":"conv-edit"},"message":{"author":{"role":"assistant"},"content":{"parts":["assistant text must not become pptx"]}}}

` + "data: [DONE]\n\n"))
		case "/backend-api/conversation/conv-edit":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(sandboxEditableDetailForTest(t, "conv-edit", userMessageID.Load().(string), "file-service://primary-file", "result.pptx", "file-service://zip-file"))
		case "/backend-api/files/primary-file/download":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"download_url":"` + server.URL + `/backend-api/estuary/content?name=result.pptx"}`))
		case "/backend-api/files/zip-file/download":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"download_url":"` + server.URL + `/backend-api/estuary/content?name=result.zip"}`))
		case "/backend-api/estuary/content":
			if r.URL.Query().Get("name") == "result.zip" {
				_, _ = w.Write(zipPayload)
			} else {
				_, _ = w.Write(primaryPayload)
			}
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
	}))
	defer server.Close()
	defer releaseOnce.Do(func() { close(conversationRelease) })
	withOpenAIWebBackendTestURLs(t, server)
	var webFactoryCalls atomic.Int32
	withOpenAIWebBackendAPIClientFactory(t, func(proxyURL string) (*req.Client, error) {
		webFactoryCalls.Add(1)
		return req.C(), nil
	})
	withSandboxDownloaderServerForTest(t, server)

	groupID := int64(778)
	svc, scheduler := newOpenAIWebBackendServiceWithSchedulerForTest(Account{
		ID:          1002,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeWeb,
		Status:      StatusActive,
		Schedulable: true,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{
			openAILoginCredentialAccessTokenKey: "login-access-token",
		},
	})

	result, err := svc.GenerateOpenAIEditableFile(context.Background(), dataDir, EditableFileTaskKindPPT, OpenAIEditableFileGenerationInput{
		GroupID:      &groupID,
		OwnerID:      "owner-a",
		ClientTaskID: "client-ppt",
		Prompt:       "build a product pitch deck",
		Base64Images: []string{"aW1hZ2U="},
	})
	require.NoError(t, err)
	require.NotEmpty(t, result.Task.ID)
	require.Equal(t, result.Task.ID, result.Task.TaskID)
	require.Equal(t, "owner-a", result.Task.OwnerID)
	require.Equal(t, "client-ppt", result.Task.ClientTaskID)
	require.Equal(t, EditableFileTaskKindPPT, result.Task.Kind)
	require.Contains(t, []EditableFileTaskStatus{EditableFileTaskStatusQueued, EditableFileTaskStatusRunning}, result.Task.Status)
	require.Nil(t, result.Task.Result)
	require.Empty(t, result.Answer)

	releaseOnce.Do(func() { close(conversationRelease) })
	completed := waitEditableFileTaskStatusForTest(t, dataDir, "owner-a", result.Task.ID, EditableFileTaskStatusSuccess)
	require.Equal(t, "conv-edit", completed.Result.ConversationID)
	require.Equal(t, "/files/ppt/"+result.Task.ID+"/result.pptx", completed.Result.PrimaryURL)
	require.Equal(t, "/files/ppt/"+result.Task.ID+"/result.zip", completed.Result.ZipURL)
	require.Equal(t, int32(1), webFactoryCalls.Load())
	require.Equal(t, 1, scheduler.ReleaseCalls())

	primaryBytes, err := os.ReadFile(filepath.Join(dataDir, "files", "ppt", result.Task.ID, "result.pptx"))
	require.NoError(t, err)
	require.Equal(t, primaryPayload, primaryBytes)
	require.NotEqual(t, []byte("assistant text must not become pptx"), primaryBytes)
	zipBytes, err := os.ReadFile(filepath.Join(dataDir, "files", "ppt", result.Task.ID, "result.zip"))
	require.NoError(t, err)
	require.Equal(t, zipPayload, zipBytes)

	reqs := scheduler.Requests()
	require.NotEmpty(t, reqs)
	last := reqs[len(reqs)-1]
	require.True(t, last.RequireOpenAIWebBackendEnabled)
	require.True(t, last.RequireOpenAIWebFileUploadAvailable)
	require.Empty(t, last.RequiredImageCapability)
	require.Equal(t, int32(1), webFactoryCalls.Load())
}

func TestOpenAIWebBackendEditableFileGenerationMarksTaskErrorOnDownloadFailure(t *testing.T) {
	resetEditableFileTaskStoreRecoveryForTest()
	dataDir := t.TempDir()
	var userMessageID atomic.Value
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/", "/backend-api/conversation/init":
			writeOpenAIWebBackendValidBootstrapForTest(w)
		case "/backend-api/sentinel/chat-requirements/prepare":
			writeOpenAIWebBackendChatRequirementsPrepareForTest(t, w, r, "prepare-edit-download-failure")
		case "/backend-api/sentinel/chat-requirements/finalize":
			writeOpenAIWebBackendChatRequirementsFinalizeForTest(t, w, r, "prepare-edit-download-failure", "chat-token")
		case "/backend-api/sentinel/chat-requirements":
			t.Fatalf("legacy chat-requirements should not be called")
			w.WriteHeader(http.StatusInternalServerError)
		case "/backend-api/f/conversation/prepare":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"conduit_token":"conduit-token"}`))
		case "/backend-api/f/conversation":
			body, _ := io.ReadAll(r.Body)
			userMessageID.Store(sandboxUserIDFromRequestForTest(body))
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"v\":{\"conversation_id\":\"conv-psd\"}}\n\n" + "data: [DONE]\n\n"))
		case "/backend-api/conversation/conv-psd":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(sandboxEditableDetailForTest(t, "conv-psd", userMessageID.Load().(string), "file-service://primary-psd", "result.psd", "file-service://zip-psd"))
		case "/backend-api/files/primary-psd/download":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"download_url":"` + server.URL + `/backend-api/estuary/content?name=result.psd"}`))
		case "/backend-api/files/zip-psd/download":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"download_url":"` + server.URL + `/backend-api/estuary/content?name=result.zip"}`))
		case "/backend-api/estuary/content":
			if r.URL.Query().Get("name") == "result.psd" {
				w.WriteHeader(http.StatusBadGateway)
				_, _ = w.Write([]byte("download failed"))
			} else {
				_, _ = w.Write([]byte("ZIP"))
			}
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
	}))
	defer server.Close()
	withOpenAIWebBackendTestURLs(t, server)
	var webFactoryCalls atomic.Int32
	withOpenAIWebBackendAPIClientFactory(t, func(proxyURL string) (*req.Client, error) {
		webFactoryCalls.Add(1)
		return req.C(), nil
	})
	withSandboxDownloaderServerForTest(t, server)

	groupID := int64(779)
	svc, scheduler := newOpenAIWebBackendServiceWithSchedulerForTest(Account{
		ID:          1003,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeWeb,
		Status:      StatusActive,
		Schedulable: true,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{openAILoginCredentialAccessTokenKey: "login-access-token"},
	})

	result, err := svc.GenerateOpenAIEditableFile(context.Background(), dataDir, EditableFileTaskKindPSD, OpenAIEditableFileGenerationInput{
		GroupID:      &groupID,
		OwnerID:      "owner-a",
		ClientTaskID: "client-psd",
		Prompt:       "make a layered mockup",
		Base64Images: []string{"aW1hZ2U="},
	})
	require.NoError(t, err)
	require.Contains(t, []EditableFileTaskStatus{EditableFileTaskStatusQueued, EditableFileTaskStatusRunning}, result.Task.Status)

	failed := waitEditableFileTaskStatusForTest(t, dataDir, "owner-a", result.Task.ID, EditableFileTaskStatusError)
	require.Equal(t, 1, scheduler.ReleaseCalls())
	require.Contains(t, failed.Error, "download")
	require.Nil(t, failed.Result)

	reqs := scheduler.Requests()
	require.NotEmpty(t, reqs)
	last := reqs[len(reqs)-1]
	require.True(t, last.RequireOpenAIWebBackendEnabled)
	require.True(t, last.RequireOpenAIWebFileUploadAvailable)
	require.Empty(t, last.RequiredImageCapability)
	require.Equal(t, int32(1), webFactoryCalls.Load())
}

func waitEditableFileTaskStatusForTest(t *testing.T, dataDir, ownerID, taskID string, status EditableFileTaskStatus) EditableFileTask {
	t.Helper()
	var found EditableFileTask
	require.Eventually(t, func() bool {
		store := NewEditableFileTaskStore(dataDir)
		tasks, _, err := store.ListByOwner(context.Background(), ownerID, []string{taskID})
		if err != nil || len(tasks) != 1 {
			return false
		}
		found = tasks[0]
		return found.Status == status
	}, 2*time.Second, 10*time.Millisecond)
	return found
}

func writeOpenAIWebBackendChatRequirementsPrepareForTest(t *testing.T, w http.ResponseWriter, r *http.Request, prepareToken string) {
	t.Helper()
	require.Equal(t, http.MethodPost, r.Method)
	body, _ := io.ReadAll(r.Body)
	require.True(t, gjson.GetBytes(body, "p").Exists(), "prepare request must include sentinel p token")
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"prepare_token":"` + prepareToken + `","arkose":{"required":false},"proofofwork":{"required":false},"turnstile":{"required":false}}`))
}

func writeOpenAIWebBackendChatRequirementsFinalizeForTest(t *testing.T, w http.ResponseWriter, r *http.Request, prepareToken, finalToken string) {
	t.Helper()
	require.Equal(t, http.MethodPost, r.Method)
	body, _ := io.ReadAll(r.Body)
	require.Equal(t, prepareToken, gjson.GetBytes(body, "prepare_token").String())
	require.False(t, gjson.GetBytes(body, "proofofwork").Exists())
	require.False(t, gjson.GetBytes(body, "turnstile").Exists())
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"token":"` + finalToken + `"}`))
}

func writeOpenAIWebBackendValidBootstrapForTest(w http.ResponseWriter) {
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`<html data-build="test-build"><head><script src="/_next/static/chunks/c/test-build/_chunk.js"></script></head></html>`))
}

func withOpenAIWebBackendTestURLs(t *testing.T, server *httptest.Server) {
	t.Helper()
	restoreStart := overrideOpenAIWebBackendURLForTest(&openAIWebBackendStartURL, server.URL+"/")
	t.Cleanup(restoreStart)
	restoreReq := overrideOpenAIWebBackendURLForTest(&openAIWebBackendChatRequirementsURL, server.URL+"/backend-api/sentinel/chat-requirements")
	t.Cleanup(restoreReq)
	restoreChatReqPrepare := overrideOpenAIWebBackendURLForTest(&openAIWebBackendChatRequirementsPrepareURL, server.URL+"/backend-api/sentinel/chat-requirements/prepare")
	t.Cleanup(restoreChatReqPrepare)
	restoreChatReqFinalize := overrideOpenAIWebBackendURLForTest(&openAIWebBackendChatRequirementsFinalizeURL, server.URL+"/backend-api/sentinel/chat-requirements/finalize")
	t.Cleanup(restoreChatReqFinalize)
	restorePrepare := overrideOpenAIWebBackendURLForTest(&openAIWebBackendConversationPrepareURL, server.URL+"/backend-api/f/conversation/prepare")
	t.Cleanup(restorePrepare)
	restoreConv := overrideOpenAIWebBackendURLForTest(&openAIWebBackendConversationURL, server.URL+"/backend-api/f/conversation")
	t.Cleanup(restoreConv)
	restoreDetail := overrideOpenAIWebBackendURLForTest(&openAIWebBackendConversationDetailBaseURL, server.URL+"/backend-api/conversation")
	t.Cleanup(restoreDetail)
	restoreFiles := overrideOpenAIWebBackendURLForTest(&openAIWebBackendFilesURL, server.URL+"/backend-api/files")
	t.Cleanup(restoreFiles)
}

func withOpenAIWebBackendAPIClientFactory(t *testing.T, factory func(proxyURL string) (*req.Client, error)) {
	t.Helper()
	oldFactory := openAIWebBackendAPIClientFactory
	oldDownloaderFactory := openAIWebSandboxDownloaderFactory
	openAIWebBackendAPIClientFactory = factory
	openAIWebSandboxDownloaderFactory = func(client *req.Client, headers http.Header, budget *openAIWebSandboxBudget) *openAIWebSandboxDownloader {
		downloader := newOpenAIWebSandboxDownloader(client, headers, budget)
		if client != nil {
			// Full mock round-trippers intercept before dialing. Real transports
			// in these fixtures may reach only an explicitly local test server.
			client.GetTransport().DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
				host, _, err := net.SplitHostPort(address)
				if err != nil || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() {
					return nil, errors.New("external network disabled in backend fixture")
				}
				return (&net.Dialer{}).DialContext(ctx, network, address)
			}
			downloader.accountHTTP.Transport = client.GetTransport()
			downloader.publicHTTP.Transport = client.GetTransport()
		}
		// Tests keep the production URL allowlist and redirect/credential rules;
		// only DNS and transport are supplied by the local mock fixture.
		downloader.validateTarget = func(context.Context, *url.URL) error { return nil }
		return downloader
	}
	t.Cleanup(func() {
		openAIWebBackendAPIClientFactory = oldFactory
		openAIWebSandboxDownloaderFactory = oldDownloaderFactory
	})
}

func overrideOpenAIWebBackendURLForTest(target *string, value string) func() {
	old := *target
	*target = value
	return func() { *target = old }
}

func newOpenAIWebBackendServiceForTest(account Account) *OpenAIGatewayService {
	svc, _ := newOpenAIWebBackendServiceWithSchedulerForTest(account)
	return svc
}

func newOpenAIWebBackendServiceWithSchedulerForTest(account Account) (*OpenAIGatewayService, *openAIWebBackendSchedulerStub) {
	return newOpenAIWebBackendServiceWithSchedulerForAccountsForTest(account)
}

func newOpenAIWebBackendServiceWithSchedulerForAccountsForTest(accounts ...Account) (*OpenAIGatewayService, *openAIWebBackendSchedulerStub) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()
	scheduler := &openAIWebBackendSchedulerStub{acquired: true}
	for i := range accounts {
		account := accounts[i]
		if i == 0 {
			scheduler.account = &account
		}
		scheduler.accounts = append(scheduler.accounts, &account)
	}
	return &OpenAIGatewayService{
		rateLimitService: &RateLimitService{settingService: &SettingService{settingRepo: openAIWebBackendSettingRepoStub{}}},
		openaiScheduler:  scheduler,
	}, scheduler
}

type openAIWebBackendSchedulerStub struct {
	account        *Account
	accounts       []*Account
	mu             sync.Mutex
	requests       []OpenAIAccountScheduleRequest
	releases       int
	acquired       bool
	waitPlan       *AccountWaitPlan
	noAvailableErr error
}

func (s *openAIWebBackendSchedulerStub) Select(ctx context.Context, req OpenAIAccountScheduleRequest) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
	s.mu.Lock()
	s.requests = append(s.requests, req)
	s.mu.Unlock()
	if !req.RequireOpenAIWebBackendEnabled {
		return nil, OpenAIAccountScheduleDecision{FailureReason: "missing_web_backend_requirement"}, ErrNoAvailableAccounts
	}
	if s == nil {
		return nil, OpenAIAccountScheduleDecision{}, ErrNoAvailableAccounts
	}
	accounts := s.accounts
	if len(accounts) == 0 && s.account != nil {
		accounts = []*Account{s.account}
	}
	var account *Account
	for _, candidate := range accounts {
		if candidate == nil {
			continue
		}
		if _, excluded := req.ExcludedIDs[candidate.ID]; excluded {
			continue
		}
		account = candidate
		break
	}
	if account == nil {
		err := s.noAvailableErr
		if err == nil {
			err = ErrNoAvailableAccounts
		}
		return nil, OpenAIAccountScheduleDecision{FailureReason: "no_non_excluded_web_backend_account"}, err
	}
	result := &AccountSelectionResult{
		Account:  account,
		Acquired: s.acquired,
		WaitPlan: s.waitPlan,
	}
	if s.acquired {
		result.ReleaseFunc = func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.releases++
		}
	}
	return result, OpenAIAccountScheduleDecision{SelectedAccountID: account.ID}, nil
}

func (s *openAIWebBackendSchedulerStub) Requests() []OpenAIAccountScheduleRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]OpenAIAccountScheduleRequest, len(s.requests))
	copy(out, s.requests)
	return out
}

func (s *openAIWebBackendSchedulerStub) ReleaseCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.releases
}

func (s *openAIWebBackendSchedulerStub) ReportResult(accountID int64, success bool, firstTokenMs *int) {
}
func (s *openAIWebBackendSchedulerStub) ReportSwitch() {}
func (s *openAIWebBackendSchedulerStub) SnapshotMetrics() OpenAIAccountSchedulerMetricsSnapshot {
	return OpenAIAccountSchedulerMetricsSnapshot{}
}

type openAIWebBackendConcurrencyCacheStub struct {
	allowAcquire chan struct{}
	allowOnce    sync.Once
	mu           sync.Mutex
	waitIncr     int
	waitDecr     int
	releases     int
}

func newOpenAIWebBackendConcurrencyCacheStub() *openAIWebBackendConcurrencyCacheStub {
	return &openAIWebBackendConcurrencyCacheStub{allowAcquire: make(chan struct{})}
}

func (s *openAIWebBackendConcurrencyCacheStub) AllowAcquire() {
	s.allowOnce.Do(func() { close(s.allowAcquire) })
}

func (s *openAIWebBackendConcurrencyCacheStub) AcquireAccountSlot(ctx context.Context, accountID int64, maxConcurrency int, requestID string) (bool, error) {
	select {
	case <-s.allowAcquire:
		return true, nil
	default:
		return false, nil
	}
}

func (s *openAIWebBackendConcurrencyCacheStub) ReleaseAccountSlot(ctx context.Context, accountID int64, requestID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.releases++
	return nil
}

func (s *openAIWebBackendConcurrencyCacheStub) GetAccountConcurrency(ctx context.Context, accountID int64) (int, error) {
	return 0, nil
}

func (s *openAIWebBackendConcurrencyCacheStub) GetAccountConcurrencyBatch(ctx context.Context, accountIDs []int64) (map[int64]int, error) {
	out := make(map[int64]int, len(accountIDs))
	for _, accountID := range accountIDs {
		out[accountID] = 0
	}
	return out, nil
}

func (s *openAIWebBackendConcurrencyCacheStub) IncrementAccountWaitCount(ctx context.Context, accountID int64, maxWait int) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.waitIncr++
	return true, nil
}

func (s *openAIWebBackendConcurrencyCacheStub) DecrementAccountWaitCount(ctx context.Context, accountID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.waitDecr++
	return nil
}

func (s *openAIWebBackendConcurrencyCacheStub) GetAccountWaitingCount(ctx context.Context, accountID int64) (int, error) {
	return 0, nil
}

func (s *openAIWebBackendConcurrencyCacheStub) AcquireUserSlot(ctx context.Context, userID int64, maxConcurrency int, requestID string) (bool, error) {
	return true, nil
}

func (s *openAIWebBackendConcurrencyCacheStub) ReleaseUserSlot(ctx context.Context, userID int64, requestID string) error {
	return nil
}

func (s *openAIWebBackendConcurrencyCacheStub) GetUserConcurrency(ctx context.Context, userID int64) (int, error) {
	return 0, nil
}

func (s *openAIWebBackendConcurrencyCacheStub) GetUserWaitingCount(ctx context.Context, userID int64) (int, error) {
	return 0, nil
}

func (s *openAIWebBackendConcurrencyCacheStub) IncrementWaitCount(ctx context.Context, userID int64, maxWait int) (bool, error) {
	return true, nil
}

func (s *openAIWebBackendConcurrencyCacheStub) DecrementWaitCount(ctx context.Context, userID int64) error {
	return nil
}

func (s *openAIWebBackendConcurrencyCacheStub) GetAccountsLoadBatch(ctx context.Context, accounts []AccountWithConcurrency) (map[int64]*AccountLoadInfo, error) {
	out := make(map[int64]*AccountLoadInfo, len(accounts))
	for _, account := range accounts {
		out[account.ID] = &AccountLoadInfo{AccountID: account.ID}
	}
	return out, nil
}

func (s *openAIWebBackendConcurrencyCacheStub) GetUsersLoadBatch(ctx context.Context, users []UserWithConcurrency) (map[int64]*UserLoadInfo, error) {
	out := make(map[int64]*UserLoadInfo, len(users))
	for _, user := range users {
		out[user.ID] = &UserLoadInfo{UserID: user.ID}
	}
	return out, nil
}

func (s *openAIWebBackendConcurrencyCacheStub) CleanupExpiredActiveAccountSlots(ctx context.Context) error {
	return nil
}

func (s *openAIWebBackendConcurrencyCacheStub) CleanupExpiredAccountSlots(ctx context.Context, accountID int64) error {
	return nil
}

func (s *openAIWebBackendConcurrencyCacheStub) CleanupExpiredAccountSlotKeys(ctx context.Context) error {
	return nil
}

func (s *openAIWebBackendConcurrencyCacheStub) CleanupStaleProcessSlots(ctx context.Context, activeRequestPrefix string) error {
	return nil
}

func (s *openAIWebBackendConcurrencyCacheStub) WaitIncrementCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.waitIncr
}

func (s *openAIWebBackendConcurrencyCacheStub) WaitDecrementCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.waitDecr
}

func (s *openAIWebBackendConcurrencyCacheStub) ReleaseCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.releases
}

type openAIWebBackendSettingRepoStub struct{}

func (openAIWebBackendSettingRepoStub) Get(ctx context.Context, key string) (*Setting, error) {
	return &Setting{Key: key, Value: "true"}, nil
}
func (openAIWebBackendSettingRepoStub) GetValue(ctx context.Context, key string) (string, error) {
	if key == openAIAdvancedSchedulerSettingKey {
		return "true", nil
	}
	return "", ErrSettingNotFound
}
func (openAIWebBackendSettingRepoStub) Set(ctx context.Context, key, value string) error { return nil }
func (openAIWebBackendSettingRepoStub) GetMultiple(ctx context.Context, keys []string) (map[string]string, error) {
	out := make(map[string]string, len(keys))
	for _, key := range keys {
		out[key] = "true"
	}
	return out, nil
}
func (openAIWebBackendSettingRepoStub) SetMultiple(ctx context.Context, settings map[string]string) error {
	return nil
}
func (openAIWebBackendSettingRepoStub) GetAll(ctx context.Context) (map[string]string, error) {
	return map[string]string{openAIAdvancedSchedulerSettingKey: "true"}, nil
}
func (openAIWebBackendSettingRepoStub) Delete(ctx context.Context, key string) error { return nil }
