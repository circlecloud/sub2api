package service

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/kiro"
)

type kiroModelFetcherStub struct {
	token    string
	opts     kiro.RequestOptions
	proxyURL string
	models   []kiro.Model
	err      error
}

func (s *kiroModelFetcherStub) FetchAvailableModels(_ context.Context, accessToken string, opts kiro.RequestOptions) ([]kiro.Model, error) {
	s.token = accessToken
	s.opts = opts
	return s.models, s.err
}

func (s *kiroModelFetcherStub) FetchAvailableModelsWithProxy(_ context.Context, accessToken string, opts kiro.RequestOptions, proxyURL string) ([]kiro.Model, error) {
	s.token = accessToken
	s.opts = opts
	s.proxyURL = proxyURL
	return s.models, s.err
}

func TestKiroModelServiceFetchAvailableModelsForAccount_APIKey(t *testing.T) {
	fetcher := &kiroModelFetcherStub{models: []kiro.Model{{ID: "claude-sonnet-4.6", Object: "model", OwnedBy: "kiro"}}}
	svc := NewKiroModelService(nil, fetcher, nil)
	account := &Account{
		ID:       701,
		Platform: PlatformKiro,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":     "kiro-api-key",
			"api_region":  "eu-west-1",
			"profile_arn": "arn:aws:codewhisperer:eu-west-1:123456789012:profile/test",
		},
	}

	models, err := svc.FetchAvailableModelsForAccount(context.Background(), account)
	if err != nil {
		t.Fatalf("FetchAvailableModelsForAccount returned error: %v", err)
	}
	if len(models) != 1 || models[0].ID != "claude-sonnet-4.6" {
		t.Fatalf("models = %+v", models)
	}
	if fetcher.token != "kiro-api-key" {
		t.Fatalf("token = %q, want api key", fetcher.token)
	}
	if !fetcher.opts.IsAPIKey || fetcher.opts.APIRegion != "eu-west-1" || fetcher.opts.ProfileARN != "arn:aws:codewhisperer:eu-west-1:123456789012:profile/test" {
		t.Fatalf("opts = %+v", fetcher.opts)
	}
}

func TestKiroModelServiceFetchAvailableModelsForAccount_ResolvesProxyPool(t *testing.T) {
	fetcher := &kiroModelFetcherStub{models: []kiro.Model{{ID: "claude-sonnet-4.6", Object: "model", OwnedBy: "kiro"}}}
	resolver := NewProxyResolver(&proxyResolverMemberRepoStub{members: []ProxyPoolMember{{
		ID:            81,
		ProxyID:       91,
		NormalizedURL: "http://pool-member.example:8080",
		Scheme:        ProxyProtocolHTTP,
		Status:        ProxyPoolMemberStatusActive,
		Enabled:       true,
	}}})
	svc := NewKiroModelService(nil, fetcher, resolver)
	account := &Account{
		ID:       703,
		Platform: PlatformKiro,
		Type:     AccountTypeAPIKey,
		Proxy:    &Proxy{ID: 91, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyStickyAccount},
		Credentials: map[string]any{
			"api_key":    "kiro-api-key",
			"api_region": "eu-west-1",
		},
	}

	models, err := svc.FetchAvailableModelsForAccount(context.Background(), account)
	if err != nil {
		t.Fatalf("FetchAvailableModelsForAccount returned error: %v", err)
	}
	if len(models) != 1 || models[0].ID != "claude-sonnet-4.6" {
		t.Fatalf("models = %+v", models)
	}
	if fetcher.proxyURL != "http://pool-member.example:8080" {
		t.Fatalf("proxyURL = %q", fetcher.proxyURL)
	}
}

func TestKiroModelServiceFetchAvailableModelsForAccount_OAuth(t *testing.T) {
	fetcher := &kiroModelFetcherStub{models: []kiro.Model{{ID: "claude-opus-4-6", Object: "model", OwnedBy: "kiro"}}}
	svc := NewKiroModelService(NewKiroTokenProvider(nil, nil), fetcher, nil)
	account := &Account{
		ID:       702,
		Platform: PlatformKiro,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"access_token": "oauth-access-token",
			"expires_at":   time.Now().Add(time.Hour).Format(time.RFC3339),
			"api_region":   "us-west-2",
		},
	}

	models, err := svc.FetchAvailableModelsForAccount(context.Background(), account)
	if err != nil {
		t.Fatalf("FetchAvailableModelsForAccount returned error: %v", err)
	}
	if len(models) != 1 || models[0].ID != "claude-opus-4-6" {
		t.Fatalf("models = %+v", models)
	}
	if fetcher.token != "oauth-access-token" {
		t.Fatalf("token = %q, want oauth access token", fetcher.token)
	}
	if fetcher.opts.IsAPIKey || fetcher.opts.APIRegion != "us-west-2" {
		t.Fatalf("opts = %+v", fetcher.opts)
	}
}
