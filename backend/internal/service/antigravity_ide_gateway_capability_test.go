//go:build unit

package service

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravityide"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type ideGatewayCapabilities struct {
	ideGatewayTokens
	descriptors map[int64]*antigravityide.ModelDescriptor
	requested   []string
}

func (p *ideGatewayCapabilities) GetModelDescriptor(_ context.Context, account *Account, model string) (*antigravityide.ModelDescriptor, error) {
	p.requested = append(p.requested, fmt.Sprintf("%d:%s", account.ID, model))
	return p.descriptors[account.ID], nil
}

func TestAntigravityIDEGatewayDynamicAccountCapabilities(t *testing.T) {
	for _, native := range []bool{false, true} {
		provider := &ideGatewayCapabilities{descriptors: map[int64]*antigravityide.ModelDescriptor{
			1: {PhysicalModel: "gemini-future-physical", Family: "gemini", ThinkingCapable: true, ThinkingLevel: "HIGH", MaxOutputTokens: 7777, ModelEnum: "FUTURE_HIGH"},
			2: {PhysicalModel: "gemini-future-physical", Family: "gemini", ThinkingCapable: true, ThinkingLevel: "LOW", MaxOutputTokens: 8888, ModelEnum: "FUTURE_LOW"},
			3: {PhysicalModel: "unrelated-model", Family: "gemini", ThinkingCapable: true, ThinkingLevel: "HIGH", MaxOutputTokens: 9999},
		}}
		var bodies [][]byte
		upstream := &ideGatewayUpstream{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
			body, _ := io.ReadAll(req.Body)
			bodies = append(bodies, body)
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(ideGatewayFrame2))}, nil
		}}
		s := NewAntigravityIDEGatewayService(provider, upstream, nil)
		for _, id := range []int64{1, 2, 3, 4} {
			c := ideGatewayContext(httptest.NewRecorder())
			var result *ForwardResult
			var err error
			if native {
				result, err = s.ForwardGemini(context.Background(), c, ideGatewayAccount(id), "gemini-future-physical", "generateContent", false, []byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`), false)
			} else {
				result, err = s.Forward(context.Background(), c, ideGatewayAccount(id), []byte(`{"model":"gemini-future-physical","max_tokens":1024,"messages":[{"role":"user","content":"hi"}]}`), false)
			}
			require.NoError(t, err, "native=%v account=%d", native, id)
			wire := bodies[len(bodies)-1]
			if id == 1 || id == 2 {
				level, limit := "HIGH", int64(7777)
				if id == 2 {
					level, limit = "LOW", 8888
				}
				require.Equal(t, level, gjson.GetBytes(wire, "request.generationConfig.thinkingConfig.thinkingLevel").String())
				require.Equal(t, limit, gjson.GetBytes(wire, "request.generationConfig.maxOutputTokens").Int())
				require.NotNil(t, result.ReasoningEffort)
				require.Equal(t, strings.ToLower(level), *result.ReasoningEffort)
			} else {
				require.False(t, gjson.GetBytes(wire, "request.generationConfig.thinkingConfig.thinkingLevel").Exists())
				require.Nil(t, result.ReasoningEffort)
			}
		}
		require.Equal(t, []string{"1:gemini-future-physical", "2:gemini-future-physical", "3:gemini-future-physical", "4:gemini-future-physical"}, provider.requested)
	}
}

type ideGatewayChannelPolicy struct {
	channel    *Channel
	restricted bool
	group      int64
	model      string
}

func (p *ideGatewayChannelPolicy) GetChannelForGroup(_ context.Context, group int64) (*Channel, error) {
	p.group = group
	return p.channel, nil
}
func (p *ideGatewayChannelPolicy) IsModelRestricted(_ context.Context, group int64, model string) bool {
	p.group, p.model = group, model
	return p.restricted
}

func TestAntigravityIDEGatewayFinalPhysicalModelAdmission(t *testing.T) {
	for _, restricted := range []bool{false, true} {
		var requests int
		upstream := &ideGatewayUpstream{do: func(*http.Request, string, int64, int) (*http.Response, error) {
			requests++
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(ideGatewayFrame2))}, nil
		}}
		s := NewAntigravityIDEGatewayService(&ideGatewayTokens{}, upstream, nil)
		policy := &ideGatewayChannelPolicy{channel: &Channel{RestrictModels: true, BillingModelSource: BillingModelSourceUpstream}, restricted: restricted}
		s.channelPolicy = policy
		w := httptest.NewRecorder()
		c := ideGatewayContext(w)
		originalGroup, currentGroup := int64(1), int64(2)
		c.Set("api_key", &APIKey{GroupID: &originalGroup})
		ctx := WithAntigravityIDEGroupID(context.Background(), &currentGroup)
		_, err := s.Forward(ctx, c, ideGatewayAccount(1), []byte(`{"model":"gemini-4-hydrogen-low","request_type":"web_search","messages":[{"role":"user","content":"hello"}]}`), false)
		require.Equal(t, "gemini-3.5-flash-lite", policy.model)
		require.Equal(t, currentGroup, policy.group)
		if restricted {
			require.Error(t, err)
			require.Equal(t, 403, w.Code)
			require.Zero(t, requests)
		} else {
			require.NoError(t, err)
			require.Equal(t, 1, requests)
		}
	}
}

func TestAntigravityIDEGatewayExplicitNoGroupSkipsChannelPolicy(t *testing.T) {
	s := NewAntigravityIDEGatewayService(&ideGatewayTokens{}, &ideGatewayUpstream{do: func(*http.Request, string, int64, int) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(ideGatewayFrame2))}, nil
	}}, nil)
	policy := &ideGatewayChannelPolicy{channel: &Channel{RestrictModels: true, BillingModelSource: BillingModelSourceUpstream}, restricted: true}
	s.channelPolicy = policy
	c := ideGatewayContext(httptest.NewRecorder())
	group := int64(3)
	c.Set("api_key", &APIKey{GroupID: &group})
	_, err := s.Forward(WithAntigravityIDEGroupID(context.Background(), nil), c, ideGatewayAccount(1), []byte(`{"model":"gemini-4-hydrogen-low","messages":[{"role":"user","content":"hello"}]}`), false)
	require.NoError(t, err)
	require.Zero(t, policy.group)
}

func TestAntigravityIDEGatewayTransportRoleTimeouts(t *testing.T) {
	for _, finite := range []bool{false, true} {
		for _, explicit := range []bool{false, true} {
			upstream := &ideGatewayUpstream{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				headerTimeout, ok := HTTPUpstreamResponseHeaderTimeoutFromContext(req.Context())
				require.True(t, ok)
				want := 120 * time.Second
				if finite {
					want = 10 * time.Minute
				}
				if explicit {
					want = 17 * time.Second
				}
				require.Equal(t, want, headerTimeout)
				deadline, hasDeadline := req.Context().Deadline()
				if finite {
					require.True(t, hasDeadline)
					require.InDelta(t, 600, time.Until(deadline).Seconds(), 2)
				} else {
					require.False(t, hasDeadline)
				}
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(ideGatewayFrame2))}, nil
			}}
			s := NewAntigravityIDEGatewayService(&ideGatewayTokens{}, upstream, nil)
			ctx := context.Background()
			if explicit {
				ctx = WithHTTPUpstreamResponseHeaderTimeout(ctx, 17*time.Second)
			}
			c := ideGatewayContext(httptest.NewRecorder())
			intent := "agent"
			if finite {
				intent = "web_search"
			}
			_, err := s.Forward(ctx, c, ideGatewayAccount(1), []byte(fmt.Sprintf(`{"model":"gemini-4-hydrogen-low","request_type":%q,"messages":[{"role":"user","content":"hi"}]}`, intent)), false)
			require.NoError(t, err)
		}
	}
}
