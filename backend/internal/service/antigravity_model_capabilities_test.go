package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func antigravityCapabilityProtocolPath(protocol string) string {
	if protocol == "responses" {
		return "/v1/responses"
	}
	return "/v1/chat/completions"
}

func TestAntigravityCompatForwardRequestsFixedThinking(t *testing.T) {
	for _, protocol := range []string{"responses", "chat"} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stream=%v", protocol, stream), func(t *testing.T) {
				upstream := &queuedHTTPUpstreamStub{responses: []*http.Response{antigravityCompatSuccessResponse()}}
				svc := newAntigravityCompatService(config.GatewayConfig{MaxLineSize: defaultMaxLineSize}, upstream)
				account := newAntigravityCompatAccount(AccountTypeOAuth)
				account.Credentials["model_mapping"] = map[string]any{"public-alias": "gemini-3.8-flash-high"}
				body := []byte(fmt.Sprintf(`{"model":"public-alias","stream":%v,"input":"ok","messages":[{"role":"user","content":"ok"}]}`, stream))
				upstream.onCall = func(req *http.Request, _ *queuedHTTPUpstreamStub) {
					require.Equal(t, http.MethodPost, req.Method)
					require.Equal(t, "/v1internal:streamGenerateContent", req.URL.Path)
					require.Equal(t, "alt=sse", req.URL.RawQuery)
					captured, err := io.ReadAll(req.Body)
					require.NoError(t, err)
					require.Equal(t, "project-3757", gjson.GetBytes(captured, "project").String())
					require.Equal(t, "gemini-3.8-flash-high", gjson.GetBytes(captured, "model").String())
					require.True(t, gjson.GetBytes(captured, "request.contents").IsArray())
					require.True(t, gjson.GetBytes(captured, "request.generationConfig.thinkingConfig.includeThoughts").Bool())
					require.Equal(t, int64(-1), gjson.GetBytes(captured, "request.generationConfig.thinkingConfig.thinkingBudget").Int())
					require.Equal(t, int64(8192), gjson.GetBytes(captured, "request.generationConfig.maxOutputTokens").Int())
				}
				c, recorder := newAntigravityCompatContext(http.MethodPost, antigravityCapabilityProtocolPath(protocol), body)
				var err error
				if protocol == "responses" {
					_, err = svc.ForwardAsResponses(context.Background(), c, account, body, nil)
				} else {
					_, err = svc.ForwardAsChatCompletions(context.Background(), c, account, body, nil)
				}
				require.NoError(t, err)
				require.Equal(t, http.StatusOK, recorder.Code)
				if stream {
					if protocol == "responses" {
						require.Contains(t, recorder.Body.String(), `"type":"response.completed"`)
					} else {
						require.Contains(t, recorder.Body.String(), `"object":"chat.completion.chunk"`)
						require.Contains(t, recorder.Body.String(), "data: [DONE]")
					}
				} else if protocol == "responses" {
					require.Equal(t, "response", gjson.Get(recorder.Body.String(), "object").String())
					require.Equal(t, "completed", gjson.Get(recorder.Body.String(), "status").String())
				} else {
					require.Equal(t, "chat.completion", gjson.Get(recorder.Body.String(), "object").String())
					require.Equal(t, "assistant", gjson.Get(recorder.Body.String(), "choices.0.message.role").String())
				}
			})
		}
	}
}

func TestAntigravityCompatThinkingCapabilityRules(t *testing.T) {
	const model = "gemini-hydrogen-high"
	for _, tc := range []struct {
		name, capability, original, physical string
		requested, wantOutput, wantBudget    int64
		want, mismatch                       bool
	}{
		{name: "unknown Hydrogen", requested: 8192},
		{name: "dynamic", capability: `{"supportsThinking":true,"thinkingBudget":-1,"maxOutputTokens":16384}`, requested: 8192, want: true, wantBudget: -1},
		{name: "zero budget", capability: `{"supportsThinking":true,"thinkingBudget":0,"maxOutputTokens":16384}`, requested: 8192, want: true},
		{name: "positive enough room", capability: `{"supportsThinking":true,"thinkingBudget":1000,"maxOutputTokens":16384}`, requested: 8192, want: true, wantBudget: 1000},
		{name: "positive expands", capability: `{"supportsThinking":true,"thinkingBudget":4000,"maxOutputTokens":16384}`, requested: 2000, want: true, wantOutput: 6000, wantBudget: 4000},
		{name: "equal expands", capability: `{"supportsThinking":true,"thinkingBudget":4000,"maxOutputTokens":16384}`, requested: 4000, want: true, wantOutput: 8000, wantBudget: 4000},
		{name: "expansion capped", capability: `{"supportsThinking":true,"thinkingBudget":4000,"maxOutputTokens":5000}`, requested: 4000, want: true, wantOutput: 5000, wantBudget: 4000},
		{name: "dynamic no expansion", capability: `{"supportsThinking":true,"thinkingBudget":-1,"maxOutputTokens":5000}`, requested: 1, want: true, wantBudget: -1},
		{name: "missing supports", capability: `{"thinkingBudget":4000,"maxOutputTokens":16384}`, requested: 2000},
		{name: "missing budget", capability: `{"supportsThinking":true,"maxOutputTokens":16384}`, requested: 2000},
		{name: "missing safe limit", capability: `{"supportsThinking":true,"thinkingBudget":4000}`, requested: 2000},
		{name: "false support", capability: `{"supportsThinking":false,"thinkingBudget":4000,"maxOutputTokens":16384}`, requested: 2000},
		{name: "zero limit", capability: `{"supportsThinking":true,"thinkingBudget":4000,"maxOutputTokens":0}`, requested: 2000},
		{name: "negative limit", capability: `{"supportsThinking":true,"thinkingBudget":-1,"maxOutputTokens":-1}`, requested: 2000},
		{name: "budget below dynamic", capability: `{"supportsThinking":true,"thinkingBudget":-2,"maxOutputTokens":16384}`, requested: 2000},
		{name: "budget above supported range", capability: `{"supportsThinking":true,"thinkingBudget":65536,"maxOutputTokens":70000}`, requested: 2000},
		{name: "limit equal budget", capability: `{"supportsThinking":true,"thinkingBudget":4000,"maxOutputTokens":4000}`, requested: 2000},
		{name: "request exceeds limit", capability: `{"supportsThinking":true,"thinkingBudget":1000,"maxOutputTokens":4000}`, requested: 8192},
		{name: "zero request", capability: `{"supportsThinking":true,"thinkingBudget":1000,"maxOutputTokens":4000}`},
		{name: "host mismatch", capability: `{"supportsThinking":true,"thinkingBudget":-1,"maxOutputTokens":16384}`, requested: 8192, mismatch: true},
		{name: "fixed high", physical: "gemini-3.8-flash-high", requested: 8192, want: true, wantBudget: -1},
		{name: "fixed medium", physical: "gemini-3.7-flash-medium", requested: 2000, want: true, wantOutput: 6000, wantBudget: 4000},
		{name: "fixed false support conflict", physical: "gemini-3.7-flash-medium", capability: `{"supportsThinking":false,"thinkingBudget":4000,"maxOutputTokens":16384}`, requested: 2000},
		{name: "fixed budget conflict", physical: "gemini-3.7-flash-medium", capability: `{"supportsThinking":true,"thinkingBudget":1000,"maxOutputTokens":16384}`, requested: 2000},
		{name: "fixed unknown live fields", physical: "gemini-3.7-flash-medium", capability: `{}`, requested: 2000, want: true, wantOutput: 6000, wantBudget: 4000},
		{name: "fixed other host facts ignored", physical: "gemini-3.7-flash-medium", capability: `{"supportsThinking":false,"thinkingBudget":1000,"maxOutputTokens":0}`, mismatch: true, requested: 2000, want: true, wantOutput: 6000, wantBudget: 4000},
		{name: "fixed matching budget live limit", physical: "gemini-3.7-flash-medium", capability: `{"supportsThinking":true,"thinkingBudget":4000,"maxOutputTokens":5000}`, requested: 2000, want: true, wantOutput: 5000, wantBudget: 4000},
		{name: "fixed contradictory live limit", physical: "gemini-3.7-flash-medium", capability: `{"maxOutputTokens":4000}`, requested: 2000},
		{name: "arbitrary suffix", physical: "gemini-new-xhigh", requested: 8192},
		{name: "fixed disabled", physical: "gemini-3.8-flash-high", original: `{"thinking":{"type":"disabled"}}`, requested: 8192},
		{name: "fixed responses none", physical: "gemini-3.8-flash-high", original: `{"reasoning":{"effort":"none"}}`, requested: 8192},
		{name: "fixed chat none", physical: "gemini-3.8-flash-high", original: `{"reasoning_effort":"none"}`, requested: 8192},
		{name: "malformed capability", capability: `{"supportsThinking":true,"thinkingBudget":"4000","maxOutputTokens":16384}`, requested: 2000},
		{name: "image model", physical: "gemini-3-pro-image", capability: `{"supportsThinking":true,"thinkingBudget":-1,"maxOutputTokens":16384}`, requested: 8192},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := newAntigravityCompatAccount(AccountTypeOAuth)
			physical := tc.physical
			if physical == "" {
				physical = model
			}
			if tc.capability != "" {
				source := resolveAntigravityForwardBaseURL(account)
				if tc.mismatch {
					source = "https://another-host.example"
				}
				account.Extra = map[string]any{AntigravityModelCapabilitiesExtraKey: json.RawMessage(fmt.Sprintf(`{"source_base_url":%q,"synced_at":"2026-11-13T00:00:00Z","models":{%q:%s}}`, source, physical, tc.capability))}
			}
			body := []byte(fmt.Sprintf(`{"model":%q,"request":{"generationConfig":{"maxOutputTokens":%d}}}`, physical, tc.requested))
			got, err := applyAntigravityCompatThinking(body, account, physical, []byte(tc.original), 0)
			require.NoError(t, err)
			if !tc.want {
				require.Equal(t, string(body), string(got))
				return
			}
			require.True(t, gjson.GetBytes(got, "request.generationConfig.thinkingConfig.includeThoughts").Bool())
			require.Equal(t, tc.wantBudget, gjson.GetBytes(got, "request.generationConfig.thinkingConfig.thinkingBudget").Int())
			if tc.wantOutput == 0 {
				tc.wantOutput = tc.requested
			}
			require.Equal(t, tc.wantOutput, gjson.GetBytes(got, "request.generationConfig.maxOutputTokens").Int())
		})
	}
}

func TestAntigravityCompatForwardCapabilityScope(t *testing.T) {
	for _, protocol := range []string{"responses", "chat"} {
		for _, stream := range []bool{false, true} {
			for _, tc := range []struct {
				name, physical, extra, capability string
				want                              bool
				mismatch, aliasOnly, otherAccount bool
				omitResponsesLimit                bool
			}{
				{name: "dynamic physical", physical: "gemini-hydrogen", capability: `{"supportsThinking":true,"thinkingBudget":4000,"maxOutputTokens":5000}`, want: true},
				{name: "dynamic host mismatch", physical: "gemini-hydrogen", capability: `{"supportsThinking":true,"thinkingBudget":4000,"maxOutputTokens":5000}`, mismatch: true},
				{name: "dynamic other account", physical: "gemini-hydrogen", capability: `{"supportsThinking":true,"thinkingBudget":4000,"maxOutputTokens":5000}`, otherAccount: true},
				{name: "alias facts not physical", physical: "gemini-hydrogen", capability: `{"supportsThinking":true,"thinkingBudget":4000,"maxOutputTokens":5000}`, aliasOnly: true},
				{name: "unknown Hydrogen", physical: "gemini-hydrogen"},
				{name: "unknown high suffix", physical: "gemini-hydrogen-high"},
				{name: "fixed none nested", physical: "gemini-3.8-flash-high", extra: `,"reasoning":{"effort":"none"}`},
				{name: "fixed none nested default limit", physical: "gemini-3.8-flash-high", extra: `,"reasoning":{"effort":"none"}`, omitResponsesLimit: true},
				{name: "fixed none flat", physical: "gemini-3.8-flash-high", extra: `,"reasoning_effort":"none"`},
				{name: "fixed disabled", physical: "gemini-3.8-flash-high", extra: `,"thinking":{"type":"disabled"}`},
			} {
				t.Run(fmt.Sprintf("%s/stream=%v/%s", protocol, stream, tc.name), func(t *testing.T) {
					upstream := &queuedHTTPUpstreamStub{responses: []*http.Response{antigravityCompatSuccessResponse()}}
					svc := newAntigravityCompatService(config.GatewayConfig{MaxLineSize: defaultMaxLineSize}, upstream)
					account := newAntigravityCompatAccount(AccountTypeOAuth)
					account.Credentials["model_mapping"] = map[string]any{"public-alias": tc.physical}
					if tc.capability != "" {
						source, key := resolveAntigravityForwardBaseURL(account), tc.physical
						if tc.mismatch {
							source = "https://other-origin.example"
						}
						if tc.aliasOnly {
							key = "public-alias"
						}
						snapshot := extractAntigravityModelCapabilities([]byte(fmt.Sprintf(`{"models":{%q:%s}}`, key, tc.capability)), source, "2026-11-13T00:00:00Z")
						require.NotNil(t, snapshot)
						owner := account
						if tc.otherAccount {
							owner = newAntigravityCompatAccount(AccountTypeOAuth)
							owner.ID++
						}
						owner.SetAntigravityModelCapabilitiesSnapshot(*snapshot)
					}
					responsesLimit := `,"max_output_tokens":2000`
					wantUnpaddedOutput := int64(2000)
					if tc.omitResponsesLimit {
						responsesLimit = ""
						if protocol == "responses" {
							wantUnpaddedOutput = 8192
						}
					}
					body := []byte(fmt.Sprintf(`{"model":"public-alias","stream":%v,"max_tokens":2000,"input":"ok","messages":[{"role":"user","content":"ok"}]%s%s}`, stream, responsesLimit, tc.extra))
					upstream.onCall = func(req *http.Request, _ *queuedHTTPUpstreamStub) {
						require.Equal(t, "/v1internal:streamGenerateContent", req.URL.Path, "hot path must not fetch a catalog")
						captured, err := io.ReadAll(req.Body)
						require.NoError(t, err)
						require.Equal(t, tc.physical, gjson.GetBytes(captured, "model").String())
						thinking := gjson.GetBytes(captured, "request.generationConfig.thinkingConfig")
						require.Equal(t, tc.want, thinking.Exists())
						if tc.want {
							require.True(t, thinking.Get("includeThoughts").Bool())
							require.Equal(t, int64(4000), thinking.Get("thinkingBudget").Int())
							require.Equal(t, int64(5000), gjson.GetBytes(captured, "request.generationConfig.maxOutputTokens").Int())
						} else {
							require.Equal(t, wantUnpaddedOutput, gjson.GetBytes(captured, "request.generationConfig.maxOutputTokens").Int())
						}
					}
					c, _ := newAntigravityCompatContext(http.MethodPost, antigravityCapabilityProtocolPath(protocol), body)
					var err error
					if protocol == "responses" {
						_, err = svc.ForwardAsResponses(context.Background(), c, account, body, nil)
					} else {
						_, err = svc.ForwardAsChatCompletions(context.Background(), c, account, body, nil)
					}
					require.NoError(t, err)
					require.Equal(t, 1, upstream.callCount)
				})
			}
		}
	}
}

func TestAntigravityCompatBareModelExplicitDisabledSelectsLow(t *testing.T) {
	for _, protocol := range []string{"responses", "chat"} {
		for _, stream := range []bool{false, true} {
			for _, tc := range []struct {
				name, extra, physical string
				thinking              bool
			}{
				{"default", "", "gemini-3.8-flash-high", true},
				{"none nested", `,"reasoning":{"effort":"none"}`, "gemini-3.8-flash-low", false},
				{"none flat", `,"reasoning_effort":"none"`, "gemini-3.8-flash-low", false},
				{"disabled", `,"thinking":{"type":"disabled"}`, "gemini-3.8-flash-low", false},
			} {
				t.Run(fmt.Sprintf("%s/stream=%v/%s", protocol, stream, tc.name), func(t *testing.T) {
					upstream := &queuedHTTPUpstreamStub{responses: []*http.Response{antigravityCompatSuccessResponse()}}
					svc := newAntigravityCompatService(config.GatewayConfig{MaxLineSize: defaultMaxLineSize}, upstream)
					account := newAntigravityCompatAccount(AccountTypeOAuth)
					account.Credentials["model_mapping"] = map[string]any{"gemini-3.8-flash": "gemini-3.8-flash", "gemini-3.8-flash-low": "gemini-3.8-flash-low", "gemini-3.8-flash-high": "gemini-3.8-flash-high"}
					body := []byte(fmt.Sprintf(`{"model":"gemini-3.8-flash","stream":%v,"input":"ok","messages":[{"role":"user","content":"ok"}]%s}`, stream, tc.extra))
					upstream.onCall = func(req *http.Request, _ *queuedHTTPUpstreamStub) {
						captured, err := io.ReadAll(req.Body)
						require.NoError(t, err)
						require.Equal(t, tc.physical, gjson.GetBytes(captured, "model").String())
						require.Equal(t, tc.thinking, gjson.GetBytes(captured, "request.generationConfig.thinkingConfig").Exists())
					}
					c, _ := newAntigravityCompatContext(http.MethodPost, antigravityCapabilityProtocolPath(protocol), body)
					var err error
					if protocol == "responses" {
						_, err = svc.ForwardAsResponses(context.Background(), c, account, body, nil)
					} else {
						_, err = svc.ForwardAsChatCompletions(context.Background(), c, account, body, nil)
					}
					require.NoError(t, err)
				})
			}
		}
	}
}

func TestAntigravityCompatDisabledBareDoesNotFallbackToHigherTier(t *testing.T) {
	for _, protocol := range []string{"responses", "chat"} {
		for _, stream := range []bool{false, true} {
			for _, explicitAlias := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/stream=%v/explicit-alias=%v", protocol, stream, explicitAlias), func(t *testing.T) {
					upstream := &queuedHTTPUpstreamStub{responses: []*http.Response{antigravityCompatSuccessResponse()}}
					svc := newAntigravityCompatService(config.GatewayConfig{MaxLineSize: defaultMaxLineSize}, upstream)
					account := newAntigravityCompatAccount(AccountTypeOAuth)
					bareTarget := "gemini-3.8-flash"
					if explicitAlias {
						bareTarget = "gemini-3.8-flash-high"
					}
					account.Credentials["model_mapping"] = map[string]any{"gemini-3.8-flash": bareTarget, "gemini-3.8-flash-high": "gemini-3.8-flash-high"}
					body := []byte(fmt.Sprintf(`{"model":"gemini-3.8-flash","stream":%v,"input":"ok","messages":[{"role":"user","content":"ok"}],"reasoning":{"effort":"none"}}`, stream))
					upstream.onCall = func(req *http.Request, _ *queuedHTTPUpstreamStub) {
						captured, err := io.ReadAll(req.Body)
						require.NoError(t, err)
						require.Equal(t, "gemini-3.8-flash-high", gjson.GetBytes(captured, "model").String(), "explicit operator alias remains intentional")
						require.False(t, gjson.GetBytes(captured, "request.generationConfig.thinkingConfig").Exists())
					}
					c, recorder := newAntigravityCompatContext(http.MethodPost, antigravityCapabilityProtocolPath(protocol), body)
					var err error
					if protocol == "responses" {
						_, err = svc.ForwardAsResponses(context.Background(), c, account, body, nil)
					} else {
						_, err = svc.ForwardAsChatCompletions(context.Background(), c, account, body, nil)
					}
					if explicitAlias {
						require.NoError(t, err)
						require.Equal(t, 1, upstream.callCount)
					} else {
						require.Error(t, err)
						require.Equal(t, http.StatusForbidden, recorder.Code)
						require.Zero(t, upstream.callCount)
					}
				})
			}
		}
	}
}

func TestAntigravityCompatImageSelectionKeepsExistingMapping(t *testing.T) {
	for _, protocol := range []string{"responses", "chat"} {
		for _, stream := range []bool{false, true} {
			for _, disabled := range []bool{false, true} {
				for _, tc := range []struct {
					name, requested, target, physical string
					mapping                           map[string]any
				}{
					{name: "image variant", requested: "gemini-3-pro-image", target: "gemini-3-pro-image", physical: "gemini-3-pro-image-high"},
					{name: "image alias", requested: "public-image-alias", target: "gemini-3-pro-image", physical: "gemini-3-pro-image"},
					{name: "old tier targets image", requested: "gemini-3.8-flash", physical: "gemini-3-pro-image", mapping: map[string]any{"gemini-3.8-flash": "gemini-3.8-flash", "gemini-3.8-flash-high": "gemini-3-pro-image"}},
					{name: "low candidate targets image", requested: "gemini-3.8-flash", physical: "gemini-3.8-flash-high", mapping: map[string]any{"gemini-3.8-flash": "gemini-3.8-flash", "gemini-3.8-flash-high": "gemini-3.8-flash-high", "gemini-3.8-flash-low": "gemini-3-pro-image"}},
				} {
					t.Run(fmt.Sprintf("%s/stream=%v/disabled=%v/%s", protocol, stream, disabled, tc.name), func(t *testing.T) {
						upstream := &queuedHTTPUpstreamStub{responses: []*http.Response{antigravityCompatSuccessResponse()}}
						svc := newAntigravityCompatService(config.GatewayConfig{MaxLineSize: defaultMaxLineSize}, upstream)
						account := newAntigravityCompatAccount(AccountTypeOAuth)
						mapping := tc.mapping
						if mapping == nil {
							mapping = map[string]any{tc.requested: tc.target, "gemini-3-pro-image-high": "gemini-3-pro-image-high"}
						}
						account.Credentials["model_mapping"] = mapping
						snapshot := extractAntigravityModelCapabilities([]byte(fmt.Sprintf(`{"models":{%q:{"supportsThinking":true,"thinkingBudget":-1,"maxOutputTokens":65536}}}`, tc.physical)), resolveAntigravityForwardBaseURL(account), "2026-11-13T00:00:00Z")
						account.SetAntigravityModelCapabilitiesSnapshot(*snapshot)
						extra := ""
						if disabled {
							extra = `,"reasoning":{"effort":"none"},"reasoning_effort":"none"`
						}
						body := []byte(fmt.Sprintf(`{"model":%q,"stream":%v,"input":"ok","messages":[{"role":"user","content":"ok"}]%s}`, tc.requested, stream, extra))
						upstream.onCall = func(req *http.Request, _ *queuedHTTPUpstreamStub) {
							captured, err := io.ReadAll(req.Body)
							require.NoError(t, err)
							require.Equal(t, tc.physical, gjson.GetBytes(captured, "model").String())
							wantThinking := !disabled && !isGeminiImageOutputModel(tc.physical)
							require.Equal(t, wantThinking, gjson.GetBytes(captured, "request.generationConfig.thinkingConfig").Exists())
						}
						c, recorder := newAntigravityCompatContext(http.MethodPost, antigravityCapabilityProtocolPath(protocol), body)
						var err error
						if protocol == "responses" {
							_, err = svc.ForwardAsResponses(context.Background(), c, account, body, nil)
						} else {
							_, err = svc.ForwardAsChatCompletions(context.Background(), c, account, body, nil)
						}
						require.NoError(t, err)
						require.Equal(t, http.StatusOK, recorder.Code)
						require.Equal(t, 1, upstream.callCount)
					})
				}
			}
		}
	}
}

func TestAntigravityThinkingScopeLeavesExistingBranches(t *testing.T) {
	body := []byte(`{"request":{"generationConfig":{"maxOutputTokens":8192}}}`)
	for _, platform := range []string{PlatformOpenAI, PlatformGemini, PlatformAnthropic, PlatformAntigravity} {
		for _, accountType := range []string{AccountTypeAPIKey, AccountTypeUpstream} {
			account := &Account{Platform: platform, Type: accountType}
			got, err := applyAntigravityCompatThinking(body, account, "gemini-3.8-flash-high", nil, 0)
			require.NoError(t, err)
			require.Equal(t, string(body), string(got))
		}
	}
	converted, err := convertClaudeMessagesToGeminiGenerateContent([]byte(`{"max_tokens":1024,"thinking":{"type":"enabled","budget_tokens":1000},"messages":[{"role":"user","content":"ok"}]}`), "gemini-3.8-flash-high")
	require.NoError(t, err)
	require.False(t, gjson.GetBytes(converted, "generationConfig.thinkingConfig").Exists(), "shared converter keeps its existing behavior")

	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("Messages/stream=%v", stream), func(t *testing.T) {
			upstream := &queuedHTTPUpstreamStub{responses: []*http.Response{antigravityCompatSuccessResponse()}}
			svc := newAntigravityCompatService(config.GatewayConfig{MaxLineSize: defaultMaxLineSize}, upstream)
			account := newAntigravityCompatAccount(AccountTypeOAuth)
			account.Credentials["model_mapping"] = map[string]any{"public-alias": "gemini-3.8-flash-high"}
			body := []byte(fmt.Sprintf(`{"model":"public-alias","stream":%v,"max_tokens":8192,"thinking":{"type":"enabled","budget_tokens":1234},"messages":[{"role":"user","content":"ok"}]}`, stream))
			upstream.onCall = func(req *http.Request, _ *queuedHTTPUpstreamStub) {
				require.Equal(t, http.MethodPost, req.Method)
				require.Equal(t, "/v1internal:streamGenerateContent", req.URL.Path)
				require.Equal(t, "alt=sse", req.URL.RawQuery)
				captured, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				require.Equal(t, "project-3757", gjson.GetBytes(captured, "project").String())
				require.Equal(t, "gemini-3.8-flash-high", gjson.GetBytes(captured, "model").String())
				require.True(t, gjson.GetBytes(captured, "request.generationConfig.thinkingConfig.includeThoughts").Bool())
				require.Equal(t, int64(1234), gjson.GetBytes(captured, "request.generationConfig.thinkingConfig.thinkingBudget").Int(), "Messages explicit budget is not replaced by fixed physical tiers")
			}
			c, recorder := newAntigravityCompatContext(http.MethodPost, "/v1/messages", body)
			_, err := svc.Forward(context.Background(), c, account, body, false)
			require.NoError(t, err)
			if stream {
				require.Contains(t, recorder.Body.String(), "message_start")
				require.Contains(t, recorder.Body.String(), "message_stop")
			} else {
				require.Equal(t, "message", gjson.Get(recorder.Body.String(), "type").String())
			}
		})
	}
}

func TestAntigravityNativeGeminiLeavesThinkingConfiguration(t *testing.T) {
	for _, model := range []string{"gemini-3.8-flash-high", "gemini-3-pro-image"} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stream=%v", model, stream), func(t *testing.T) {
				upstream := &queuedHTTPUpstreamStub{responses: []*http.Response{antigravityCompatSuccessResponse()}}
				svc := newAntigravityCompatService(config.GatewayConfig{MaxLineSize: defaultMaxLineSize}, upstream)
				account := newAntigravityCompatAccount(AccountTypeOAuth)
				account.Credentials["model_mapping"] = map[string]any{model: model}
				body := []byte(`{"contents":[{"role":"user","parts":[{"text":"ok"}]}],"generationConfig":{"maxOutputTokens":8192}}`)
				upstream.onCall = func(req *http.Request, _ *queuedHTTPUpstreamStub) {
					captured, err := io.ReadAll(req.Body)
					require.NoError(t, err)
					require.False(t, gjson.GetBytes(captured, "request.generationConfig.thinkingConfig").Exists())
					require.Equal(t, int64(8192), gjson.GetBytes(captured, "request.generationConfig.maxOutputTokens").Int())
				}
				c, _ := newAntigravityCompatContext(http.MethodPost, "/v1beta/models/"+model+":generateContent", body)
				_, err := svc.ForwardGemini(context.Background(), c, account, model, "generateContent", stream, body, false)
				require.NoError(t, err)
			})
		}
	}
	upstream := &queuedHTTPUpstreamStub{}
	svc := newAntigravityCompatService(config.GatewayConfig{MaxLineSize: defaultMaxLineSize}, upstream)
	body := []byte(`{"contents":[{"parts":[{"text":"ok"}]}]}`)
	c, recorder := newAntigravityCompatContext(http.MethodPost, "/v1beta/models/gemini-3.8-flash-high:countTokens", body)
	_, err := svc.ForwardGemini(context.Background(), c, newAntigravityCompatAccount(AccountTypeOAuth), "gemini-3.8-flash-high", "countTokens", false, body, false)
	require.NoError(t, err)
	require.Zero(t, upstream.callCount)
	require.JSONEq(t, `{"totalTokens":0}`, recorder.Body.String())
}

func TestAntigravityResponsesNonStreamingPreservesContentOrder(t *testing.T) {
	for _, parts := range []string{
		`{"text":"A"},{"text":"B","thought":true},{"text":"C"},{"text":"D","thought":true},{"text":"E"}`,
		`{"text":"A"},{"text":"B","thought":true},{"functionCall":{"id":"call_order","name":"lookup","args":{"key":"value"}}},{"text":"C"},{"text":"D","thought":true},{"text":"E"}`,
	} {
		t.Run(parts, func(t *testing.T) {
			sse := `data: {"response":{"responseId":"ordered","candidates":[{"content":{"parts":[` + parts + `]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":8,"candidatesTokenCount":3,"thoughtsTokenCount":2}}}` + "\n\n"
			upstream := &queuedHTTPUpstreamStub{responses: []*http.Response{{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(sse))}}}
			svc := newAntigravityCompatService(config.GatewayConfig{MaxLineSize: defaultMaxLineSize}, upstream)
			account := newAntigravityCompatAccount(AccountTypeOAuth)
			body := []byte(`{"model":"gemini-3.1-pro-high","input":"ok","stream":false}`)
			c, recorder := newAntigravityCompatContext(http.MethodPost, "/v1/responses", body)
			result, err := svc.ForwardAsResponses(context.Background(), c, account, body, nil)
			require.NoError(t, err)
			require.NotNil(t, result)
			require.Equal(t, 2, result.Usage.ThinkingTokens)
			require.Equal(t, "completed", gjson.Get(recorder.Body.String(), "status").String())
			var sequence []string
			for _, item := range gjson.Get(recorder.Body.String(), "output").Array() {
				switch item.Get("type").String() {
				case "message":
					sequence = append(sequence, "text:"+item.Get("content.0.text").String())
				case "reasoning":
					sequence = append(sequence, "thought:"+item.Get("summary.0.text").String())
				case "function_call":
					sequence = append(sequence, "tool:"+item.Get("name").String())
				default:
					t.Fatalf("unexpected output item: %s", item.Raw)
				}
			}
			want := []string{"text:A", "thought:B", "text:C", "thought:D", "text:E"}
			if strings.Contains(parts, "functionCall") {
				want = []string{"text:A", "thought:B", "tool:lookup", "text:C", "thought:D", "text:E"}
			}
			require.Equal(t, want, sequence)
		})
	}
}

func TestAntigravityResponsesStreamingOrderedThinkingDone(t *testing.T) {
	parts := `{"text":"A"},{"text":"B","thought":true},{"functionCall":{"id":"call_order","name":"lookup","args":{"key":"value"}}},{"text":"C"},{"text":"D","thought":true},{"text":"E"}`
	sse := `data: {"response":{"responseId":"ordered","candidates":[{"content":{"parts":[` + parts + `]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":8,"candidatesTokenCount":3,"thoughtsTokenCount":2}}}` + "\n\n"
	upstream := &queuedHTTPUpstreamStub{responses: []*http.Response{{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(sse))}}}
	svc := newAntigravityCompatService(config.GatewayConfig{MaxLineSize: defaultMaxLineSize}, upstream)
	body := []byte(`{"model":"gemini-3.1-pro-high","input":"ok","stream":true}`)
	c, recorder := newAntigravityCompatContext(http.MethodPost, "/v1/responses", body)
	result, err := svc.ForwardAsResponses(context.Background(), c, newAntigravityCompatAccount(AccountTypeOAuth), body, nil)
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, 2, result.Usage.ThinkingTokens)
	var sequence, thoughtDone []string
	completed := 0
	for _, line := range strings.Split(recorder.Body.String(), "\n") {
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		data := gjson.Parse(strings.TrimPrefix(line, "data: "))
		switch data.Get("type").String() {
		case "response.output_text.delta":
			sequence = append(sequence, "text:"+data.Get("delta").String())
		case "response.reasoning_summary_text.delta":
			sequence = append(sequence, "thought:"+data.Get("delta").String())
		case "response.output_item.added":
			if data.Get("item.type").String() == "function_call" {
				sequence = append(sequence, "tool:"+data.Get("item.name").String())
			}
		case "response.reasoning_summary_text.done":
			thoughtDone = append(thoughtDone, data.Get("text").String())
		case "response.completed":
			completed++
			require.Equal(t, "completed", data.Get("response.status").String())
			require.Equal(t, int64(5), data.Get("response.usage.output_tokens").Int())
		}
	}
	require.Equal(t, []string{"text:A", "thought:B", "tool:lookup", "text:C", "thought:D", "text:E"}, sequence)
	require.Equal(t, []string{"B", "D"}, thoughtDone)
	require.Equal(t, 1, completed)
}

func TestAntigravityCompatThinkingBlocksMatrix(t *testing.T) {
	for _, protocol := range []string{"responses", "chat"} {
		for _, stream := range []bool{false, true} {
			for _, tc := range []struct{ name, parts, text, thought, tool string }{
				{"thought and text", `{"text":"B","thought":true},{"text":"A"}`, "A", "B", ""},
				{"signed thought", `{"text":"B","thought":true,"thoughtSignature":"opaque-thought"},{"text":"A"}`, "A", "B", ""},
				{"independent thought signature", `{"text":"B","thought":true},{"thought":true,"thoughtSignature":"opaque-thought"},{"text":"A"}`, "A", "B", ""},
				{"independent text signature EOF", `{"text":"A"},{"thoughtSignature":"opaque-text"}`, "A", "", ""},
				{"independent signature then visible", `{"thoughtSignature":"opaque-text"},{"text":"A"}`, "A", "", ""},
				{"text thought tool interleaving", `{"text":"A"},{"text":"B","thought":true},{"functionCall":{"id":"call_matrix","name":"lookup","args":{}}},{"text":"C"},{"text":"D","thought":true},{"text":"E"}`, "ACE", "BD", "lookup"},
			} {
				t.Run(fmt.Sprintf("%s/stream=%v/%s", protocol, stream, tc.name), func(t *testing.T) {
					sse := `data: {"response":{"responseId":"matrix","candidates":[{"content":{"parts":[` + tc.parts + `]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":8,"candidatesTokenCount":3,"thoughtsTokenCount":2}}}` + "\n\n"
					upstream := &queuedHTTPUpstreamStub{responses: []*http.Response{{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(sse))}}}
					svc := newAntigravityCompatService(config.GatewayConfig{MaxLineSize: defaultMaxLineSize}, upstream)
					body := []byte(fmt.Sprintf(`{"model":"gemini-3.1-pro-high","input":"ok","messages":[{"role":"user","content":"ok"}],"stream":%v}`, stream))
					c, recorder := newAntigravityCompatContext(http.MethodPost, antigravityCapabilityProtocolPath(protocol), body)
					var result *ForwardResult
					var err error
					if protocol == "responses" {
						result, err = svc.ForwardAsResponses(context.Background(), c, newAntigravityCompatAccount(AccountTypeOAuth), body, nil)
					} else {
						result, err = svc.ForwardAsChatCompletions(context.Background(), c, newAntigravityCompatAccount(AccountTypeOAuth), body, nil)
					}
					require.NoError(t, err)
					require.NotNil(t, result)
					require.Equal(t, 2, result.Usage.ThinkingTokens)
					require.NotContains(t, recorder.Body.String(), "opaque-")
					require.NotContains(t, recorder.Body.String(), "anthropic-thinking-v1:")
					var text, thought, tool, doneThought string
					if stream {
						completed := 0
						for _, line := range strings.Split(recorder.Body.String(), "\n") {
							if !strings.HasPrefix(line, "data: ") || line == "data: [DONE]" {
								continue
							}
							data := gjson.Parse(strings.TrimPrefix(line, "data: "))
							if protocol == "responses" {
								switch data.Get("type").String() {
								case "response.output_text.delta":
									text += data.Get("delta").String()
								case "response.reasoning_summary_text.delta":
									thought += data.Get("delta").String()
								case "response.reasoning_summary_text.done":
									doneThought += data.Get("text").String()
								case "response.output_item.added":
									if data.Get("item.type").String() == "function_call" {
										tool += data.Get("item.name").String()
									}
								case "response.completed":
									completed++
								}
							} else {
								text += data.Get("choices.0.delta.content").String()
								thought += data.Get("choices.0.delta.reasoning_content").String()
								tool += data.Get("choices.0.delta.tool_calls.0.function.name").String()
								if data.Get("choices.0.finish_reason").String() != "" {
									completed++
								}
							}
						}
						require.Equal(t, 1, completed)
						if protocol == "responses" {
							require.Equal(t, tc.thought, doneThought)
						}
					} else if protocol == "responses" {
						for _, item := range gjson.Get(recorder.Body.String(), "output").Array() {
							switch item.Get("type").String() {
							case "message":
								for _, part := range item.Get("content").Array() {
									text += part.Get("text").String()
								}
							case "reasoning":
								for _, part := range item.Get("summary").Array() {
									thought += part.Get("text").String()
								}
							case "function_call":
								tool += item.Get("name").String()
							}
						}
					} else {
						text = gjson.Get(recorder.Body.String(), "choices.0.message.content").String()
						thought = gjson.Get(recorder.Body.String(), "choices.0.message.reasoning_content").String()
						tool = gjson.Get(recorder.Body.String(), "choices.0.message.tool_calls.0.function.name").String()
					}
					require.Equal(t, tc.text, text)
					require.Equal(t, tc.thought, thought)
					require.Equal(t, tc.tool, tool)
				})
			}
		}
	}
}

func TestAntigravityCapabilitySnapshotPreservesRawFacts(t *testing.T) {
	body := []byte(`{"models":{"zero":{"supportsThinking":true,"thinkingBudget":0,"maxOutputTokens":0},"dynamic":{"supportsThinking":true,"thinkingBudget":-1,"maxOutputTokens":16384},"disabled":{"supportsThinking":false,"thinkingBudget":0},"missing":{},"metadata-only":{"reasoning":true,"supported_reasoning_levels":["high"],"max_output_tokens":65536},"broken":{"supportsThinking":true,"thinkingBudget":1.5,"maxOutputTokens":16384}}}`)
	snapshot := extractAntigravityModelCapabilities(body, "https://daily.example.test/", "2026-11-13T00:00:00Z")
	require.NotNil(t, snapshot)
	require.Len(t, snapshot.Models, 6)
	require.Equal(t, AntigravityModelCapability{}, snapshot.Models["broken"])
	require.NotNil(t, snapshot.Models["zero"].ThinkingBudget)
	require.Zero(t, *snapshot.Models["zero"].ThinkingBudget)
	require.Zero(t, *snapshot.Models["zero"].MaxOutputTokens)
	require.Equal(t, int64(-1), *snapshot.Models["dynamic"].ThinkingBudget)
	require.False(t, *snapshot.Models["disabled"].SupportsThinking)
	require.Nil(t, snapshot.Models["disabled"].MaxOutputTokens)
	require.Equal(t, AntigravityModelCapability{}, snapshot.Models["missing"])
	require.Equal(t, AntigravityModelCapability{}, snapshot.Models["metadata-only"], "general reasoning and models.dev fields are not original AG facts")
	account := &Account{}
	require.Nil(t, account.GetAntigravityModelCapabilitiesSnapshot())
	account.SetAntigravityModelCapabilitiesSnapshot(*snapshot)
	serialized, err := json.Marshal(account.Extra)
	require.NoError(t, err)
	var roundTrip Account
	require.NoError(t, json.Unmarshal([]byte(`{"extra":`+string(serialized)+`}`), &roundTrip))
	require.Equal(t, snapshot, roundTrip.GetAntigravityModelCapabilitiesSnapshot())
	_, ok := roundTrip.GetAntigravityModelCapability("dynamic", "https://DAILY.example.test")
	require.True(t, ok)
	for _, mismatch := range []string{"https://production.example.test", "http://daily.example.test", "https://daily.example.test:8443", ""} {
		_, ok := roundTrip.GetAntigravityModelCapability("dynamic", mismatch)
		require.False(t, ok)
	}
}

func TestAntigravityCapabilitySyncClearsOmittedFactsAndRetainsCompleteMetadata(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"models":{"gemini-hydrogen":{}}}`)
	}))
	defer server.Close()
	t.Setenv(antigravityForwardBaseURLEnv, "")
	withAntigravityModelSyncEndpoints(t, server.URL, server.URL)
	account := antigravityModelSyncAccount("Ultra")
	account.Credentials["model_mapping"] = map[string]any{"gemini-hydrogen": "gemini-hydrogen"}
	previous := extractAntigravityModelCapabilities([]byte(`{"models":{"gemini-hydrogen":{"supportsThinking":true,"thinkingBudget":4000,"maxOutputTokens":16384}}}`), server.URL, "2026-11-13T00:00:00Z")
	account.SetAntigravityModelCapabilitiesSnapshot(*previous)
	reasoning := false
	metadata := UpstreamModelMetadataSnapshot{Source: "upstream", SyncedAt: "2026-11-13T00:00:00Z", Models: map[string]UpstreamModelMetadata{"gemini-prior": {ID: "gemini-prior", Reasoning: &reasoning, InputModalities: []string{"text"}, ContextWindow: 100000, MaxOutputTokens: 16384}}}
	require.True(t, upstreamModelMetadataIsComplete(metadata.Models["gemini-prior"]))
	account.SetUpstreamModelMetadataSnapshot(metadata)
	svc := antigravityModelSyncService()
	repo := &upstreamModelMetadataRepoStub{}
	svc.accountRepo = repo
	svc.httpUpstream = &httpUpstreamRecorder{resp: &http.Response{StatusCode: http.StatusBadGateway, Body: io.NopCloser(strings.NewReader(`{}`))}}
	catalog, err := svc.SyncUpstreamModelCatalog(context.Background(), account)
	require.NoError(t, err)
	require.Equal(t, []string{"gemini-hydrogen"}, catalog.Models)
	require.Len(t, repo.updates, 1)
	require.Contains(t, repo.updates, AntigravityModelCapabilitiesExtraKey)
	require.Equal(t, &metadata, account.GetUpstreamModelMetadataSnapshot())
	capability, ok := account.GetAntigravityModelCapability("gemini-hydrogen", server.URL)
	require.True(t, ok)
	require.Equal(t, AntigravityModelCapability{}, capability)
	body := []byte(`{"request":{"generationConfig":{"maxOutputTokens":8192}}}`)
	got, err := applyAntigravityCompatThinking(body, account, "gemini-hydrogen", nil, 0)
	require.NoError(t, err)
	require.Equal(t, string(body), string(got))
}

func TestAntigravityCapabilitySyncUsesGenerationProjectFallback(t *testing.T) {
	for _, tc := range []struct{ name, primary, credentialFallback, extraFallback, want string }{
		{"primary", " mock-primary-project ", "mock-credential-project", "mock-extra-project", "mock-primary-project"},
		{"credentials fallback", " ", " mock-credential-project ", "mock-extra-project", "mock-credential-project"},
		{"extra fallback", "", "", " mock-extra-project ", "mock-extra-project"},
		{"missing project keeps discovery", "", "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(antigravityForwardBaseURLEnv, "")
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, http.MethodPost, r.Method)
				require.Equal(t, "/v1internal:fetchAvailableModels", r.URL.Path)
				body, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				require.Equal(t, tc.want, gjson.GetBytes(body, "project").String())
				_, _ = io.WriteString(w, `{"models":{"gemini-hydrogen":{"supportsThinking":true,"thinkingBudget":-1,"maxOutputTokens":16384}}}`)
			}))
			defer server.Close()
			withAntigravityModelSyncEndpoints(t, server.URL, server.URL)
			account := antigravityModelSyncAccount("Ultra")
			account.Credentials["project_id"] = tc.primary
			account.Credentials[antigravityProjectIDFallbackCredentialKey] = tc.credentialFallback
			account.Credentials["model_mapping"] = map[string]any{"gemini-hydrogen": "gemini-hydrogen"}
			account.Extra = map[string]any{antigravityProjectIDFallbackCredentialKey: tc.extraFallback}
			svc := antigravityModelSyncService()
			svc.accountRepo = &upstreamModelMetadataRepoStub{}
			svc.httpUpstream = &httpUpstreamRecorder{resp: &http.Response{StatusCode: http.StatusBadGateway, Body: io.NopCloser(strings.NewReader(`{}`))}}
			catalog, err := svc.SyncUpstreamModelCatalog(context.Background(), account)
			require.NoError(t, err)
			require.Equal(t, []string{"gemini-hydrogen"}, catalog.Models)
			require.NotNil(t, account.GetAntigravityModelCapabilitiesSnapshot())
			serialized, err := json.Marshal(catalog.AntigravityCapabilities)
			require.NoError(t, err)
			if tc.want != "" {
				require.NotContains(t, string(serialized), tc.want)
			}
		})
	}
}

func TestAntigravityCapabilitySyncSaveFailurePreservesAccount(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"models":{"gemini-hydrogen":{"supportsThinking":true,"thinkingBudget":1000,"maxOutputTokens":16384}}}`)
	}))
	defer server.Close()
	t.Setenv(antigravityForwardBaseURLEnv, "")
	withAntigravityModelSyncEndpoints(t, server.URL, server.URL)
	account := antigravityModelSyncAccount("Ultra")
	account.Credentials["model_mapping"] = map[string]any{"gemini-hydrogen": "gemini-hydrogen"}
	account.Extra = map[string]any{"unrelated": "keep", AntigravityModelCapabilitiesExtraKey: "previous-invalid-snapshot"}
	before, err := json.Marshal(account.Extra)
	require.NoError(t, err)
	svc := antigravityModelSyncService()
	svc.accountRepo = &upstreamModelMetadataRepoStub{err: errors.New("mock save failure")}
	svc.httpUpstream = &httpUpstreamRecorder{resp: &http.Response{StatusCode: http.StatusBadGateway, Body: io.NopCloser(strings.NewReader(`{}`))}}
	_, err = svc.SyncUpstreamModelCatalog(context.Background(), account)
	require.ErrorContains(t, err, "mock save failure")
	after, err := json.Marshal(account.Extra)
	require.NoError(t, err)
	require.JSONEq(t, string(before), string(after))
}

func TestAntigravityCapabilityOnlySyncPersistsIndependently(t *testing.T) {
	t.Setenv(antigravityForwardBaseURLEnv, "")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "/v1internal:fetchAvailableModels", r.URL.Path)
		_, _ = io.WriteString(w, `{"models":{"gemini-hydrogen":{"supportsThinking":true,"thinkingBudget":-1,"maxOutputTokens":16384}}}`)
	}))
	defer server.Close()
	withAntigravityModelSyncEndpoints(t, server.URL, server.URL)
	account := antigravityModelSyncAccount("Ultra")
	account.Credentials["model_mapping"] = map[string]any{"gemini-hydrogen": "gemini-hydrogen"}
	repo := &upstreamModelMetadataRepoStub{}
	svc := antigravityModelSyncService()
	svc.accountRepo = repo
	svc.httpUpstream = &httpUpstreamRecorder{resp: &http.Response{StatusCode: http.StatusBadGateway, Body: io.NopCloser(strings.NewReader(`{}`))}}

	catalog, err := svc.SyncUpstreamModelCatalog(context.Background(), account)
	require.NoError(t, err)
	require.Equal(t, []string{"gemini-hydrogen"}, catalog.Models)
	require.Nil(t, account.GetUpstreamModelMetadataSnapshot(), "thinking facts must not weaken the complete Models metadata contract")
	require.Equal(t, UpstreamModelMetadataIncompleteCode, catalog.Warnings[0].Code)
	require.Contains(t, repo.updates, "antigravity_model_capabilities")
	body, err := json.Marshal(catalog)
	require.NoError(t, err)
	require.Equal(t, int64(-1), gjson.GetBytes(body, "antigravity_capabilities.models.gemini-hydrogen.thinkingBudget").Int())
	require.Equal(t, server.URL, gjson.GetBytes(body, "antigravity_capabilities.source_base_url").String())
}
