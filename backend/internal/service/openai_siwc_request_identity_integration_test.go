package service

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type siwcIdentityWireRequest struct {
	body    []byte
	headers http.Header
}

func siwcIdentityHTTPFixture(t *testing.T) (*OpenAIGatewayService, *siwcHTTPFixtureRepo, *[]siwcIdentityWireRequest) {
	t.Helper()
	svc, repo, _ := siwcHTTPFixture(t, siwcCompletedTextSSE())
	wire := &[]siwcIdentityWireRequest{}
	svc.httpUpstream = &codexModelsHTTPUpstreamStub{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
		if req.Method == http.MethodGet && req.URL.String() == OpenAISiwcModelsURL {
			return ordinaryModelsUpstreamResponse(`{"models":[{"slug":"visible","visibility":"list"}]}`), nil
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		*wire = append(*wire, siwcIdentityWireRequest{body: bytes.Clone(body), headers: req.Header.Clone()})
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(siwcCompletedTextSSE()))}, nil
	}}
	return svc, repo, wire
}

func siwcIdentityHTTPBody(protocol, key string, stream bool) []byte {
	if protocol == "responses" || protocol == "responses-shaped-chat" {
		return []byte(fmt.Sprintf(`{"model":"alias","input":[{"role":"user","content":"hello"}],"stream":%t%s}`, stream, key))
	}
	return []byte(fmt.Sprintf(`{"model":"alias","messages":[{"role":"user","content":"hello"}],"max_tokens":16,"stream":%t%s}`, stream, key))
}

func siwcIdentityRunHTTP(t *testing.T, svc *OpenAIGatewayService, account *Account, apiKeyID int64, protocol string, body []byte, headers http.Header) error {
	t.Helper()
	c, _ := siwcHTTPContext(body, "/v1/"+protocol)
	c.Request.Header = headers.Clone()
	if apiKeyID != 0 {
		c.Set("api_key", &APIKey{ID: apiKeyID})
	}
	if protocol == "responses-shaped-chat" {
		protocol = "chat"
	}
	_, err := runSIWCHTTP(t, svc, c, account, body, protocol)
	return err
}

const siwcIdentityStructuredSchema = `{
	"type":"object",
	"properties":{
		"counter":{"type":"integer","minimum":-9007199254740993,"maximum":9007199254740993},
		"nested":{"type":"object","properties":{"ids":{"type":"array","items":{"type":"integer","enum":[9007199254740993,9007199254740995]}}},"required":["ids"],"additionalProperties":false}
	},
	"required":["counter","nested"],
	"additionalProperties":false
}`

func siwcIdentityStructuredTools(protocol string) string {
	switch protocol {
	case "chat":
		return `,"tools":[{"type":"function","function":{"name":"store","parameters":` + siwcIdentityStructuredSchema + `}}]`
	case "messages":
		return `,"tools":[{"name":"store","input_schema":` + siwcIdentityStructuredSchema + `}]`
	default:
		return `,"tools":[{"type":"namespace","name":"precision","tools":[{"type":"function","name":"store","parameters":` + siwcIdentityStructuredSchema + `}]}]`
	}
}

func requireSIWCIdentityStructuredSchema(t *testing.T, body []byte) {
	t.Helper()
	parameters := gjson.GetBytes(body, "tools.0.tools.0.parameters")
	if !parameters.Exists() {
		parameters = gjson.GetBytes(body, "input.0.tools.0.parameters")
	}
	require.True(t, parameters.IsObject(), "the supported function-tool parameters must reach the upstream")
	require.Equal(t, "9007199254740993", parameters.Get("properties.counter.maximum").Raw)
	require.Equal(t, "-9007199254740993", parameters.Get("properties.counter.minimum").Raw)
	require.Equal(t, "9007199254740995", parameters.Get("properties.nested.properties.ids.items.enum.1").Raw)
	// JSONEq decodes interface numbers as float64 and could hide the precision
	// regression this assertion is intended to catch.
	var expected, actual any
	require.NoError(t, decodeOpenAIJSONUseNumber([]byte(siwcIdentityStructuredSchema), &expected))
	require.NoError(t, decodeOpenAIJSONUseNumber([]byte(parameters.Raw), &actual))
	require.Equal(t, expected, actual)
}

func TestSIWCRequestIdentityIntegration_HTTPStructuredToolSchema(t *testing.T) {
	for _, protocol := range []string{"responses", "chat", "messages", "responses-shaped-chat"} {
		t.Run(protocol, func(t *testing.T) {
			svc, repo, wire := siwcIdentityHTTPFixture(t)
			body := siwcIdentityHTTPBody(protocol, `,"prompt_cache_key":"schema-cache"`+siwcIdentityStructuredTools(protocol), false)
			before := bytes.Clone(body)
			headers := http.Header{"Session-Id": {"schema-session"}}
			require.NoError(t, siwcIdentityRunHTTP(t, svc, repo.account, 7, protocol, body, headers))
			require.Len(t, *wire, 1)
			got := (*wire)[0]
			requireSIWCIdentityStructuredSchema(t, got.body)
			identity := newOpenAISiwcRequestIdentity(7, siwcRequestIdentityTestSnapshot(repo.account.ID, OpenAISiwcCredentialEpoch(repo.account)))
			require.Equal(t, siwcRequestIdentityTestCacheKey(t, identity, "schema-cache"), gjson.GetBytes(got.body, "prompt_cache_key").String())
			require.Equal(t, identity.sessionID(headers), got.headers.Get("Session-Id"))
			require.Equal(t, before, body)
		})
	}
}

func TestSIWCRequestIdentityIntegration_HTTPProtocols(t *testing.T) {
	for _, protocol := range []string{"responses", "chat", "messages", "responses-shaped-chat"} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stream=%t", protocol, stream), func(t *testing.T) {
				svc, repo, wire := siwcIdentityHTTPFixture(t)
				body := siwcIdentityHTTPBody(protocol, `,"prompt_cache_key":"client-cache"`, stream)
				before := bytes.Clone(body)
				headers := http.Header{"session-id": {"client-session"}, "X-Client-Request-Id": {"trace-identity"}, "Cookie": {"private"}}
				originalHeaders := headers.Clone()
				identity := newOpenAISiwcRequestIdentity(7, siwcRequestIdentityTestSnapshot(repo.account.ID, OpenAISiwcCredentialEpoch(repo.account)))
				require.NoError(t, siwcIdentityRunHTTP(t, svc, repo.account, 7, protocol, body, headers))
				require.Len(t, *wire, 1)
				got := (*wire)[0]
				require.Equal(t, siwcRequestIdentityTestCacheKey(t, identity, "client-cache"), gjson.GetBytes(got.body, "prompt_cache_key").String())
				require.Equal(t, identity.sessionID(headers), got.headers.Get("Session-Id"))
				require.Empty(t, got.headers.Get("session_id"))
				require.Empty(t, got.headers.Get("Cookie"))
				require.Equal(t, "trace-identity", got.headers.Get("X-Client-Request-Id"))
				require.Equal(t, "visible", gjson.GetBytes(got.body, "model").String())
				require.Equal(t, before, body)
				require.Equal(t, originalHeaders, headers)
			})
		}
	}
}

func TestSIWCRequestIdentityIntegration_HTTPAuthoritativeIdentityAndRetry(t *testing.T) {
	svc, repo, wire := siwcIdentityHTTPFixture(t)
	body := siwcIdentityHTTPBody("responses", `,"prompt_cache_key":"siwc:v1:caller-forged"`, false)
	before := bytes.Clone(body)
	headers := http.Header{"Session-Id": {"siwc:v1:caller-forged"}}
	for _, step := range []struct {
		keyID  int64
		change string
	}{{7, ""}, {7, ""}, {8, ""}, {7, "account"}, {7, "epoch"}} {
		selected := *repo.account
		if step.change == "account" {
			repo.account.ID++
			selected.ID = repo.account.ID
		}
		if step.change == "epoch" {
			// The scheduler keeps its old credential map while the authority rotates.
			selected.Credentials = map[string]any{}
			for k, v := range repo.account.Credentials {
				selected.Credentials[k] = v
			}
			repo.account.Credentials["access_token"] = "synthetic-authoritative-rotated"
		}
		expected := newOpenAISiwcRequestIdentity(step.keyID, siwcRequestIdentityTestSnapshot(repo.account.ID, OpenAISiwcCredentialEpoch(repo.account)))
		require.NoError(t, siwcIdentityRunHTTP(t, svc, &selected, step.keyID, "responses", body, headers))
		got := (*wire)[len(*wire)-1]
		require.Equal(t, siwcRequestIdentityTestCacheKey(t, expected, "siwc:v1:caller-forged"), gjson.GetBytes(got.body, "prompt_cache_key").String())
		require.Equal(t, expected.sessionID(headers), got.headers.Get("Session-Id"))
	}
	require.Equal(t, (*wire)[0].body, (*wire)[1].body, "the next attempt must derive from original input, not a previous hash")
	require.Equal(t, (*wire)[0].headers.Get("Session-Id"), (*wire)[1].headers.Get("Session-Id"))
	seenCache, seenSession := map[string]bool{}, map[string]bool{}
	for _, index := range []int{0, 2, 3, 4} {
		got := (*wire)[index]
		cache, session := gjson.GetBytes(got.body, "prompt_cache_key").String(), got.headers.Get("Session-Id")
		require.False(t, seenCache[cache])
		seenCache[cache] = true
		require.False(t, seenSession[session])
		seenSession[session] = true
	}
	require.Equal(t, before, body)
}

func TestSIWCRequestIdentityIntegration_HTTPHeaderBoundaries(t *testing.T) {
	for _, protocol := range []string{"responses", "chat", "messages"} {
		for _, tt := range []struct {
			name    string
			keyID   int64
			headers http.Header
		}{
			{"internal", 0, http.Header{"session_id": {"caller"}}},
			{"negative key", -1, http.Header{"Session-Id": {"caller"}}},
			{"duplicate values", 7, http.Header{"session_id": {"caller", "caller"}}},
			{"duplicate aliases", 7, http.Header{"session_id": {"caller"}, "Session-Id": {"caller"}}},
			{"noncanonical duplicates", 7, http.Header{"session-id": {"caller"}, "SESSION-ID": {"caller"}}},
			{"invalid", 7, http.Header{"Session-Id": {"caller\t"}}},
			{"oversized", 7, http.Header{"session_id": {strings.Repeat("a", 257)}}},
		} {
			t.Run(protocol+"/"+tt.name, func(t *testing.T) {
				svc, repo, wire := siwcIdentityHTTPFixture(t)
				body := siwcIdentityHTTPBody(protocol, `,"prompt_cache_key":"caller-cache"`, false)
				require.NoError(t, siwcIdentityRunHTTP(t, svc, repo.account, tt.keyID, protocol, body, tt.headers))
				require.Len(t, *wire, 1)
				got := (*wire)[0]
				require.Empty(t, got.headers.Get("Session-Id"))
				require.Empty(t, got.headers.Get("session_id"))
				if tt.keyID <= 0 {
					require.False(t, gjson.GetBytes(got.body, "prompt_cache_key").Exists())
				}
			})
		}
	}
}

func TestSIWCRequestIdentityIntegration_HTTPPromptCacheTypes(t *testing.T) {
	for _, protocol := range []string{"responses", "chat", "messages", "responses-shaped-chat"} {
		for _, value := range []string{"absent", `""`, "null", "42", "false", "{}", "[]"} {
			t.Run(protocol+"/"+value, func(t *testing.T) {
				svc, repo, wire := siwcIdentityHTTPFixture(t)
				field := ""
				if value != "absent" {
					field = `,"prompt_cache_key":` + value
				}
				body := siwcIdentityHTTPBody(protocol, field, false)
				err := siwcIdentityRunHTTP(t, svc, repo.account, 7, protocol, body, nil)
				if value == "absent" || value == `""` {
					require.NoError(t, err)
					require.Len(t, *wire, 1)
					require.False(t, gjson.GetBytes((*wire)[0].body, "prompt_cache_key").Exists())
				} else {
					require.Error(t, err)
					require.Empty(t, *wire, "an invalid cache marker must not be repaired by a converter")
				}
			})
		}
	}
}

func TestSIWCRequestIdentityIntegration_FinalTransportWhitelist(t *testing.T) {
	for _, usePlugin := range []bool{false, true} {
		for _, authenticated := range []bool{false, true} {
			t.Run(fmt.Sprintf("plugin=%t/authenticated=%t", usePlugin, authenticated), func(t *testing.T) {
				svc, repo, wire := siwcIdentityHTTPFixture(t)
				body := siwcIdentityHTTPBody("responses", `,"prompt_cache_key":"caller-cache"`, false)
				c, _ := siwcHTTPContext(body, "/v1/responses")
				c.Request.Header = http.Header{"Session-Id": {"caller-session"}}
				keyID := int64(0)
				if authenticated {
					keyID = 7
					c.Set("api_key", &APIKey{ID: keyID})
				}
				type localIdentityContextKey struct{}
				ctx := context.WithValue(context.Background(), localIdentityContextKey{}, "fixed-request-lease")
				req, err := svc.buildUpstreamRequest(ctx, c, repo.account, body, "ignored-scheduler-token", true, "caller-cache", false)
				require.NoError(t, err)
				require.Equal(t, "fixed-request-lease", req.Context().Value(localIdentityContextKey{}))
				require.Nil(t, c.Request.Context().Value(localIdentityContextKey{}))
				expected := newOpenAISiwcRequestIdentity(keyID, siwcRequestIdentityTestSnapshot(repo.account.ID, OpenAISiwcCredentialEpoch(repo.account))).sessionID(c.Request.Header)
				req.Header.Set("Session-Id", "00000000-0000-4000-8000-000000000001")
				req.Header["session-id"] = []string{"raw-injected"}
				req.Header["session_id"] = []string{"raw-injected"}
				req.Header.Set("Cookie", "injected-cookie")
				req.Header.Set("OpenAI-Beta", "injected-beta")
				var resp *http.Response
				if usePlugin {
					resp, err = svc.doOpenAIUpstream(req, "", repo.account)
				} else {
					resp, err = svc.doOpenAIHTTPUpstream(req, "", repo.account)
				}
				require.NoError(t, err)
				require.NoError(t, resp.Body.Close())
				require.Len(t, *wire, 1)
				got := (*wire)[0].headers
				require.Equal(t, expected, got.Get("Session-Id"))
				require.Empty(t, got.Get("session_id"))
				require.Empty(t, got.Get("Cookie"))
				require.Empty(t, got.Get("OpenAI-Beta"))
				require.NotContains(t, got, "session-id")
			})
		}
	}
	t.Run("an unstamped request cannot supply a UUID", func(t *testing.T) {
		svc, repo, wire := siwcIdentityHTTPFixture(t)
		req, err := NewOpenAISiwcRequest(context.Background(), "synthetic-access", []byte(`{"input":"hello","prompt_cache_key":"internal-caller-cache"}`), nil, OpenAISiwcResponsesRequest)
		require.NoError(t, err)
		req.Header.Set("Session-Id", "00000000-0000-4000-8000-000000000001")
		resp, err := svc.doOpenAIUpstream(req, "", repo.account)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		require.Empty(t, (*wire)[0].headers.Get("Session-Id"))
		require.False(t, gjson.GetBytes((*wire)[0].body, "prompt_cache_key").Exists())
	})
}

func TestSIWCRequestIdentityIntegration_BuilderRetryUsesOriginalContext(t *testing.T) {
	svc, repo, wire := siwcIdentityHTTPFixture(t)
	original := siwcIdentityHTTPBody("responses", `,"prompt_cache_key":"original-cache"`, false)
	before := bytes.Clone(original)
	c, _ := siwcHTTPContext(original, "/v1/responses")
	c.Set("api_key", &APIKey{ID: 7})
	markOpenAISiwcRequest(c, OpenAISiwcResponsesRequest, original)
	type fixedLeaseKey struct{}
	ctx, cancel := context.WithCancel(context.WithValue(context.Background(), fixedLeaseKey{}, "request-local-lease"))
	defer cancel()
	ctx, err := withOpenAISiwcOriginalPromptCacheKey(ctx, original)
	require.NoError(t, err)
	body := original
	for attempt := 0; attempt < 2; attempt++ {
		req, err := svc.buildUpstreamRequest(ctx, c, repo.account, body, "unused-scheduler-token", true, "unused-hint", false)
		require.NoError(t, err)
		require.Equal(t, "request-local-lease", req.Context().Value(fixedLeaseKey{}))
		require.Equal(t, ctx.Done(), req.Context().Done())
		resp, err := svc.doOpenAIHTTPUpstream(req, "", repo.account)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		body = (*wire)[attempt].body
	}
	identity := newOpenAISiwcRequestIdentity(7, siwcRequestIdentityTestSnapshot(repo.account.ID, OpenAISiwcCredentialEpoch(repo.account)))
	require.Equal(t, siwcRequestIdentityTestCacheKey(t, identity, "original-cache"), gjson.GetBytes((*wire)[0].body, "prompt_cache_key").String())
	require.Equal(t, (*wire)[0].body, (*wire)[1].body)
	require.Equal(t, before, original)
}

func TestSIWCRequestIdentityIntegration_WebSocketSecondTurnCacheKeys(t *testing.T) {
	for _, tt := range []struct {
		name        string
		secondField string
		secondRaw   string
		rejected    bool
	}{
		{name: "changed", secondField: `,"prompt_cache_key":"second-cache"`, secondRaw: "second-cache"},
		{name: "absent"},
		{name: "non-string", secondField: `,"prompt_cache_key":42`, rejected: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			account := siwcWSAccount(71)
			identity := newOpenAISiwcRequestIdentity(7, siwcRequestIdentityTestSnapshot(account.ID, OpenAISiwcCredentialEpoch(account)))
			headers := http.Header{"Session-Id": {"second-turn-session"}}
			wire := make(chan siwcIdentityWireRequest, 4)
			upstreamDone := make(chan struct{})
			var sends atomic.Int32
			svc, _, _, _ := newSIWCWSService(t, func(w http.ResponseWriter, r *http.Request) {
				defer close(upstreamDone)
				conn, err := coderws.Accept(w, r, nil)
				if err != nil {
					return
				}
				defer conn.CloseNow()
				for {
					_, payload, err := conn.Read(r.Context())
					if err != nil {
						return
					}
					turn := sends.Add(1)
					wire <- siwcIdentityWireRequest{body: bytes.Clone(payload), headers: r.Header.Clone()}
					event := fmt.Sprintf(`{"type":"response.completed","response":{"id":"resp_cache_%d","status":"completed","model":"siwc-model","output":[],"usage":{"input_tokens":1,"output_tokens":1}}}`, turn)
					if conn.Write(r.Context(), coderws.MessageText, []byte(event)) != nil {
						return
					}
				}
			}, account)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			server, done := startPassthroughLifecycleServerWithHooks(t, ctx, svc, account, func(c *gin.Context) *OpenAIWSIngressHooks {
				c.Set("api_key", &APIKey{ID: 7})
				c.Request.Header = headers.Clone()
				return nil
			})
			t.Cleanup(server.Close)
			client, _, err := coderws.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), nil)
			require.NoError(t, err)
			t.Cleanup(func() { _ = client.CloseNow() })
			first := []byte(`{"type":"response.create","model":"siwc-model","input":[],"prompt_cache_key":"first-cache"}`)
			require.NoError(t, client.Write(ctx, coderws.MessageText, first))
			require.Equal(t, "resp_cache_1", gjson.GetBytes(readSIWCWSEvent(t, ctx, client), "response.id").String())
			firstWire := <-wire
			firstCache := siwcRequestIdentityTestCacheKey(t, identity, "first-cache")
			require.Equal(t, firstCache, gjson.GetBytes(firstWire.body, "prompt_cache_key").String())

			second := []byte(`{"type":"response.create","model":"siwc-model","input":[],"previous_response_id":"resp_cache_1"` + tt.secondField + `}`)
			require.NoError(t, client.Write(ctx, coderws.MessageText, second))
			event := readSIWCWSEvent(t, ctx, client)
			if tt.rejected {
				require.Equal(t, "response.failed", gjson.GetBytes(event, "type").String())
				require.Equal(t, "prompt_cache_key", gjson.GetBytes(event, "response.error.param").String())
			} else {
				require.Equal(t, "response.completed", gjson.GetBytes(event, "type").String())
				require.Equal(t, "resp_cache_2", gjson.GetBytes(event, "response.id").String())
				secondWire := <-wire
				require.Equal(t, "resp_cache_1", gjson.GetBytes(secondWire.body, "previous_response_id").String())
				if tt.secondRaw == "" {
					require.False(t, gjson.GetBytes(secondWire.body, "prompt_cache_key").Exists())
				} else {
					secondCache := gjson.GetBytes(secondWire.body, "prompt_cache_key").String()
					require.Equal(t, siwcRequestIdentityTestCacheKey(t, identity, tt.secondRaw), secondCache)
					require.NotEqual(t, firstCache, secondCache)
				}
				require.Equal(t, firstWire.headers.Get("Session-Id"), secondWire.headers.Get("Session-Id"))
				require.Equal(t, identity.sessionID(headers), secondWire.headers.Get("Session-Id"))
			}
			_ = client.CloseNow()
			select {
			case <-done:
			case <-ctx.Done():
				t.Fatal("SIWC relay did not finish")
			}
			select {
			case <-upstreamDone:
			case <-ctx.Done():
				t.Fatal("SIWC fake upstream did not close")
			}
			if tt.rejected {
				require.EqualValues(t, 1, sends.Load(), "an invalid second frame must not reach the upstream")
			} else {
				require.EqualValues(t, 2, sends.Load())
			}
			select {
			case unexpected := <-wire:
				t.Fatalf("unexpected upstream send: %s", unexpected.body)
			default:
			}
		})
	}
}

func TestSIWCRequestIdentityIntegration_WebSocketTwoTurns(t *testing.T) {
	for _, tt := range []struct {
		name             string
		keyID, accountID int64
		rotate           bool
		headers          http.Header
	}{
		{"base", 7, 71, false, http.Header{"Session-Id": {"caller-session"}}},
		{"different key", 8, 71, false, http.Header{"session_id": {"caller-session"}}},
		{"different account", 7, 72, false, http.Header{"session-id": {"caller-session"}}},
		{"different epoch", 7, 71, true, http.Header{"SESSION-ID": {"caller-session"}}},
		{"internal", 0, 71, false, http.Header{"Session-Id": {"caller-session"}}},
		{"duplicates", 7, 71, false, http.Header{"session-id": {"same"}, "SESSION-ID": {"same"}}},
		{"invalid", 7, 71, false, http.Header{"Session-Id": {"caller\t"}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			account := siwcWSAccount(tt.accountID)
			if tt.rotate {
				account.Credentials["access_token"] = "synthetic-other-epoch"
			}
			identity := newOpenAISiwcRequestIdentity(tt.keyID, siwcRequestIdentityTestSnapshot(account.ID, OpenAISiwcCredentialEpoch(account)))
			wire := make(chan siwcIdentityWireRequest, 2)
			svc, _, _, _ := newSIWCWSService(t, func(w http.ResponseWriter, r *http.Request) {
				conn, err := coderws.Accept(w, r, nil)
				if err != nil {
					return
				}
				defer conn.CloseNow()
				for turn := 1; turn <= 2; turn++ {
					_, payload, err := conn.Read(r.Context())
					if err != nil {
						return
					}
					wire <- siwcIdentityWireRequest{body: bytes.Clone(payload), headers: r.Header.Clone()}
					event := fmt.Sprintf(`{"type":"response.completed","response":{"id":"resp_identity_%d","status":"completed","model":"siwc-model","output":[],"usage":{"input_tokens":1,"output_tokens":1}}}`, turn)
					if conn.Write(r.Context(), coderws.MessageText, []byte(event)) != nil {
						return
					}
				}
				_, _, _ = conn.Read(r.Context())
			}, account)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			server, done := startPassthroughLifecycleServerWithHooks(t, ctx, svc, account, func(c *gin.Context) *OpenAIWSIngressHooks {
				if tt.keyID != 0 {
					c.Set("api_key", &APIKey{ID: tt.keyID})
				}
				c.Request.Header = tt.headers.Clone()
				return &OpenAIWSIngressHooks{BeforeRequest: func(turn int, _ []byte, _ string) error {
					if turn == 2 {
						c.Set("api_key", &APIKey{ID: 999})
					}
					return nil
				}}
			})
			t.Cleanup(server.Close)
			client, _, err := coderws.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), nil)
			require.NoError(t, err)
			t.Cleanup(func() { _ = client.CloseNow() })
			for turn := 1; turn <= 2; turn++ {
				previous := ""
				if turn == 2 {
					previous = `,"previous_response_id":"resp_identity_1"`
				}
				body := []byte(`{"type":"response.create","model":"siwc-model","input":[],"prompt_cache_key":"caller-cache"` + siwcIdentityStructuredTools("responses") + previous + `}`)
				require.NoError(t, client.Write(ctx, coderws.MessageText, body))
				completed := readSIWCWSEvent(t, ctx, client)
				require.Equal(t, "response.completed", gjson.GetBytes(completed, "type").String())
				got := <-wire
				requireSIWCIdentityStructuredSchema(t, got.body)
				if tt.keyID > 0 {
					require.Equal(t, siwcRequestIdentityTestCacheKey(t, identity, "caller-cache"), gjson.GetBytes(got.body, "prompt_cache_key").String())
				} else {
					require.False(t, gjson.GetBytes(got.body, "prompt_cache_key").Exists())
				}
				require.Equal(t, identity.sessionID(tt.headers), got.headers.Get("Session-Id"))
				require.Empty(t, got.headers.Get("session_id"))
				if turn == 2 {
					require.Equal(t, "resp_identity_1", gjson.GetBytes(got.body, "previous_response_id").String())
				}
			}
			_ = client.CloseNow()
			select {
			case <-done:
			case <-ctx.Done():
				t.Fatal("SIWC relay did not release its connection")
			}
		})
	}
}
